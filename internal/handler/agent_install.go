package handler

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/logger"
	"noder/internal/model"
)

const (
	bootstrapTokenTTLDefault = 15 * time.Minute
	bootstrapTokenTTLMin     = time.Minute
	bootstrapTokenTTLMax     = time.Hour
)

type agentInstallEndpoint struct {
	EndpointID int64  `json:"endpoint_id"`
	InboundTag string `json:"inbound_tag"`
}

type agentInstallParams struct {
	BaseURL        string                 `json:"base_url"`
	ReleaseChannel string                 `json:"release_channel"`
	Mode           string                 `json:"mode"`
	Endpoints      []agentInstallEndpoint `json:"endpoints"`
}

type agentBootstrapStatus string

const (
	bootstrapActive   agentBootstrapStatus = "active"
	bootstrapConsumed agentBootstrapStatus = "consumed"
	bootstrapExpired  agentBootstrapStatus = "expired"
	bootstrapRevoked  agentBootstrapStatus = "revoked"
)

// RegisterAgentInstallRoutes registers the public bootstrap/install endpoints.
// The admin token issuance routes live with RegisterAgentAdminRoutes; these
// public endpoints intentionally do not use AdminAuth.
func RegisterAgentInstallRoutes(r chi.Router) {
	r.Get("/api/agent/install.sh", AgentInstallScript)
	r.Get("/api/agent/install/{token}", AgentInstallScriptWithToken)
	r.Post("/api/agent/bootstrap/exchange", AgentBootstrapExchange)
	r.Post("/api/agent/bootstrap/complete", AgentBootstrapComplete)
}

func bootstrapTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newBootstrapToken() string {
	return "agt_boot_" + agentRandomHex(32)
}

func bootstrapTokenPrefix(token string) string {
	if len(token) <= len("agt_boot_")+12 {
		return token
	}
	return token[:len("agt_boot_")+12]
}

func requestBaseURL(r *http.Request) string {
	if configured := strings.TrimRight(strings.TrimSpace(config.AgentPublicBaseURL), "/"); configured != "" {
		return configured
	}
	scheme := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	if scheme != "http" && scheme != "https" {
		if r.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	host := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0])
	if host == "" {
		host = r.Host
	}
	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + host
}

func validateBaseURL(raw string) (string, error) {
	value := strings.TrimRight(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("base_url must be an absolute http(s) URL without query or fragment")
	}
	return value, nil
}

func decodeInstallParams(raw string) (agentInstallParams, error) {
	var params agentInstallParams
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	if err := json.Unmarshal([]byte(raw), &params); err != nil {
		return params, err
	}
	if params.Endpoints == nil {
		params.Endpoints = []agentInstallEndpoint{}
	}
	return params, nil
}

func installEndpointList(ctx context.Context, agentID string) ([]agentInstallEndpoint, error) {
	var rows []struct {
		EndpointID int64  `bun:"endpoint_id"`
		InboundTag string `bun:"inbound_tag"`
		Tag        string `bun:"tag"`
	}
	if err := db.DB.NewSelect().TableExpr("endpoint_agent_bindings AS b").
		Join("JOIN endpoints AS n ON n.id = b.endpoint_id").
		ColumnExpr("b.endpoint_id, COALESCE(n.inbound_tag, n.tag) AS inbound_tag, n.tag").
		Where("b.agent_node_id = ? AND b.status = ?", agentID, "active").
		OrderExpr("b.endpoint_id ASC").Scan(ctx, &rows); err != nil {
		return nil, err
	}
	items := make([]agentInstallEndpoint, 0, len(rows))
	for _, row := range rows {
		tag := row.InboundTag
		if tag == "" {
			tag = row.Tag
		}
		items = append(items, agentInstallEndpoint{EndpointID: row.EndpointID, InboundTag: tag})
	}
	return items, nil
}

func CreateAgentInstallToken(w http.ResponseWriter, r *http.Request) {
	agentID := strings.TrimSpace(chi.URLParam(r, "id"))
	var agent model.AgentNode
	if err := db.DB.NewSelect().Model(&agent).Where("id = ?", agentID).Scan(r.Context()); err != nil {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}
	if agent.Status == "disabled" {
		RespondJSON(w, http.StatusConflict, map[string]any{"code": 40905, "error": "AGENT_DISABLED", "message": "cannot issue install token for disabled agent"})
		return
	}

	var req struct {
		TTLSeconds     int                    `json:"ttl_seconds"`
		Endpoints      []agentInstallEndpoint `json:"endpoints"`
		BaseURL        string                 `json:"base_url"`
		ReleaseChannel string                 `json:"release_channel"`
		Mode           string                 `json:"mode"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			RespondError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
	}
	ttl := bootstrapTokenTTLDefault
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
	}
	if ttl < bootstrapTokenTTLMin || ttl > bootstrapTokenTTLMax {
		RespondError(w, http.StatusBadRequest, "ttl_seconds must be between 60 and 3600")
		return
	}
	baseURL := strings.TrimSpace(req.BaseURL)
	if baseURL == "" {
		baseURL = requestBaseURL(r)
	}
	var err error
	if baseURL, err = validateBaseURL(baseURL); err != nil {
		RespondError(w, http.StatusBadRequest, err.Error())
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "systemd"
	}
	if mode != "systemd" && mode != "binary" {
		RespondError(w, http.StatusBadRequest, "mode must be systemd or binary")
		return
	}
	channel := strings.TrimSpace(req.ReleaseChannel)
	if channel == "" {
		channel = "stable"
	}

	endpoints := req.Endpoints
	if endpoints == nil {
		endpoints, err = installEndpointList(r.Context(), agentID)
		if err != nil {
			RespondError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	seen := make(map[int64]bool)
	normalizedEndpoints := make([]agentInstallEndpoint, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if endpoint.EndpointID <= 0 || seen[endpoint.EndpointID] {
			continue
		}
		seen[endpoint.EndpointID] = true
		var node model.Endpoint
		if err := db.DB.NewSelect().Model(&node).Where("id = ?", endpoint.EndpointID).Scan(r.Context()); err != nil {
			RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40401, "error": "ENDPOINT_NOT_FOUND", "message": fmt.Sprintf("endpoint %d not found", endpoint.EndpointID)})
			return
		}
		if !endpointAllowMultiAgent(r.Context()) {
			conflict, _ := db.DB.NewSelect().Model((*model.EndpointAgentBinding)(nil)).
				Where("endpoint_id = ? AND status = ? AND agent_node_id != ?", endpoint.EndpointID, "active", agentID).
				Exists(r.Context())
			if conflict {
				RespondJSON(w, http.StatusConflict, map[string]any{"code": 40904, "error": "MULTI_AGENT_NOT_ALLOWED", "message": eidConflictMessage(endpoint.EndpointID)})
				return
			}
		}
		tag := strings.TrimSpace(endpoint.InboundTag)
		if tag == "" {
			tag = node.EffectiveInboundTag()
		}
		if len(tag) > 255 || strings.ContainsAny(tag, "\r\n") {
			RespondError(w, http.StatusBadRequest, "inbound_tag is invalid")
			return
		}
		normalizedEndpoints = append(normalizedEndpoints, agentInstallEndpoint{EndpointID: endpoint.EndpointID, InboundTag: tag})
	}

	params := agentInstallParams{
		BaseURL: baseURL, ReleaseChannel: channel, Mode: mode, Endpoints: normalizedEndpoints,
	}
	paramsJSON, _ := json.Marshal(params)
	plaintextToken := newBootstrapToken()
	now := time.Now().UTC()
	token := &model.AgentBootstrapToken{
		ID:            "abst_" + uuid.NewString(),
		AgentNodeID:   agentID,
		TokenHash:     bootstrapTokenHash(plaintextToken),
		TokenPrefix:   bootstrapTokenPrefix(plaintextToken),
		Status:        string(bootstrapActive),
		ExpiresAt:     now.Add(ttl),
		CreatedBy:     nil,
		InstallParams: string(paramsJSON),
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	tx, err := db.DB.BeginTx(r.Context(), nil)
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = tx.Rollback() }()
	if len(normalizedEndpoints) > 0 {
		for _, endpoint := range normalizedEndpoints {
			var nd model.Endpoint
			_ = tx.NewSelect().Model(&nd).Where("id = ?", endpoint.EndpointID).Scan(r.Context())
			needsVerification := nd.ID != 0 && !nd.IsAgentless && !strings.EqualFold(nd.Protocol, "socks") && !strings.EqualFold(nd.Protocol, "socks5")
			// 已验证的绑定不应被重签 install-token 降级为 pending
			if needsVerification {
				var existing model.EndpointAgentBinding
				if err := tx.NewSelect().Model(&existing).Where("endpoint_id = ? AND agent_node_id = ?", endpoint.EndpointID, agentID).Scan(r.Context()); err == nil && isBindingVerified(&existing) {
					// 保持已验证状态，仅激活
					_, _ = tx.NewUpdate().Model((*model.EndpointAgentBinding)(nil)).
						Set("status = ?", "active").
						Where("endpoint_id = ? AND agent_node_id = ?", endpoint.EndpointID, agentID).Exec(r.Context())
					continue
				}
			}
			verificationStatus := model.VerificationStatusActive
			var claimHash *string
			var claimExpires *time.Time
			if needsVerification {
				verificationStatus = model.VerificationStatusPending
				plain := newBindingClaimToken()
				hash := bindingClaimHash(plain)
				exp := now.Add(bindingClaimTokenTTL)
				claimHash = &hash
				claimExpires = &exp
			}
			binding := &model.EndpointAgentBinding{
				EndpointID: endpoint.EndpointID, AgentNodeID: agentID, Status: "active", CreatedAt: now,
				VerificationStatus: verificationStatus, ClaimTokenHash: claimHash, ClaimTokenExpiresAt: claimExpires,
			}
			if verificationStatus == model.VerificationStatusActive {
				t := now
				binding.VerifiedAt = &t
				binding.VerifiedBy = &agentID
			}
			if _, err := tx.NewInsert().Model(binding).
				On("CONFLICT (endpoint_id, agent_node_id) DO UPDATE").
				Set("status = ?", "active").
				Set("verification_status = EXCLUDED.verification_status").
				Set("claim_token_hash = EXCLUDED.claim_token_hash").
				Set("claim_token_expires_at = EXCLUDED.claim_token_expires_at").
				Set("verified_at = EXCLUDED.verified_at").
				Set("verified_by = EXCLUDED.verified_by").Exec(r.Context()); err != nil {
				RespondError(w, http.StatusInternalServerError, err.Error())
				return
			}
			if needsVerification && verificationStatus == model.VerificationStatusPending {
				_, _ = tx.NewUpdate().Model((*model.Endpoint)(nil)).
					Set("verification_status = ?", model.EndpointVerificationPending).
					Where("id = ? AND verification_status != ?", endpoint.EndpointID, model.EndpointVerificationVerified).Exec(r.Context())
			}
		}
	}
	if _, err := tx.NewInsert().Model(token).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := tx.Commit(); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	logger.InfoContext(r.Context(), "agent bootstrap token issued",
		"agent_id", agentID, "bootstrap_id", token.ID, "token_prefix", token.TokenPrefix,
		"expires_at", token.ExpiresAt)

	scriptURL := baseURL + "/api/agent/install.sh"
	command := "curl -fsSL " + shellQuote(scriptURL) + " | sudo bash -s -- --token " + shellQuote(plaintextToken)
	commandURL := "curl -fsSL " + shellQuote(baseURL+"/api/agent/install/"+plaintextToken) + " | sudo bash"
	RespondJSON(w, http.StatusOK, map[string]any{
		"code": 0, "message": "success",
		"data": map[string]any{
			"bootstrap_id": token.ID,
			"expires_at":   token.ExpiresAt,
			"command":      command,
			"command_url":  commandURL,
			"script_url":   scriptURL,
			"token_prefix": token.TokenPrefix,
		},
	})
}

func ListAgentInstallTokens(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	var rows []model.AgentBootstrapToken
	if err := db.DB.NewSelect().Model(&rows).Where("agent_node_id = ?", agentID).
		OrderExpr("created_at DESC").Scan(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	now := time.Now().UTC()
	items := make([]map[string]any, 0, len(rows))
	for _, token := range rows {
		status := token.Status
		if status == string(bootstrapActive) && !token.ExpiresAt.After(now) {
			status = string(bootstrapExpired)
			_, _ = db.DB.NewUpdate().Model((*model.AgentBootstrapToken)(nil)).
				Set("status = ?", status).Set("updated_at = ?", now).
				Where("id = ? AND status = ?", token.ID, string(bootstrapActive)).Exec(r.Context())
		}
		items = append(items, map[string]any{
			"id": token.ID, "token_prefix": token.TokenPrefix, "status": status,
			"expires_at": token.ExpiresAt, "consumed_at": token.ConsumedAt,
			"consumed_ip": token.ConsumedIP, "created_at": token.CreatedAt,
		})
	}
	RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success", "data": items})
}

func RevokeAgentInstallToken(w http.ResponseWriter, r *http.Request) {
	tokenID := strings.TrimSpace(chi.URLParam(r, "tokenID"))
	if tokenID == "" {
		RespondError(w, http.StatusBadRequest, "tokenID is required")
		return
	}
	query := db.DB.NewUpdate().Model((*model.AgentBootstrapToken)(nil)).
		Set("status = ?", string(bootstrapRevoked)).Set("updated_at = ?", time.Now().UTC()).
		Where("id = ? AND status = ?", tokenID, string(bootstrapActive))
	if agentID := strings.TrimSpace(chi.URLParam(r, "id")); agentID != "" {
		query = query.Where("agent_node_id = ?", agentID)
	}
	res, err := query.Exec(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40403, "error": "BOOTSTRAP_NOT_FOUND", "message": "active install token not found"})
		return
	}
	RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "revoked"})
}

func AgentInstallScript(w http.ResponseWriter, r *http.Request) {
	baseURL := requestBaseURL(r)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(renderAgentInstallScript(baseURL, "")))
}

func AgentInstallScriptWithToken(w http.ResponseWriter, r *http.Request) {
	baseURL := requestBaseURL(r)
	token := strings.TrimSpace(chi.URLParam(r, "token"))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(renderAgentInstallScript(baseURL, token)))
}

func AgentBootstrapExchange(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token        string `json:"token"`
		Hostname     string `json:"hostname"`
		OS           string `json:"os"`
		Arch         string `json:"arch"`
		AgentVersion string `json:"agent_version"`
		XrayGRPCAddr string `json:"xray_grpc_addr"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondBootstrapError(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "invalid JSON body")
		return
	}
	req.Token = strings.TrimSpace(req.Token)
	if req.Token == "" {
		RespondBootstrapError(w, http.StatusUnauthorized, "ERR_INVALID_BOOTSTRAP_TOKEN", "token is required")
		return
	}
	arch := normalizeAgentArch(req.Arch)
	if arch == "" {
		RespondBootstrapError(w, http.StatusBadRequest, "ERR_UNSUPPORTED_ARCH", "arch must be amd64 or arm64")
		return
	}
	now := time.Now().UTC()
	tx, err := db.DB.BeginTx(r.Context(), nil)
	if err != nil {
		RespondBootstrapError(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to begin exchange")
		return
	}
	defer func() { _ = tx.Rollback() }()

	var bootstrap model.AgentBootstrapToken
	err = tx.NewSelect().Model(&bootstrap).Where("token_hash = ?", bootstrapTokenHash(req.Token)).Scan(r.Context())
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			RespondBootstrapError(w, http.StatusUnauthorized, "ERR_INVALID_BOOTSTRAP_TOKEN", "invalid bootstrap token")
		} else {
			RespondBootstrapError(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to load bootstrap token")
		}
		return
	}
	if bootstrap.Status == string(bootstrapConsumed) {
		RespondBootstrapError(w, http.StatusConflict, "TOKEN_CONSUMED", "bootstrap token has already been consumed")
		return
	}
	if bootstrap.Status == string(bootstrapRevoked) {
		RespondBootstrapError(w, http.StatusGone, "TOKEN_REVOKED", "bootstrap token has been revoked")
		return
	}
	if bootstrap.Status != string(bootstrapActive) || !bootstrap.ExpiresAt.After(now) {
		if bootstrap.Status == string(bootstrapActive) {
			_, _ = tx.NewUpdate().Model((*model.AgentBootstrapToken)(nil)).
				Set("status = ?", string(bootstrapExpired)).Set("updated_at = ?", now).
				Where("id = ? AND status = ?", bootstrap.ID, string(bootstrapActive)).Exec(r.Context())
		}
		RespondBootstrapError(w, http.StatusGone, "TOKEN_EXPIRED", "bootstrap token has expired")
		return
	}

	var params agentInstallParams
	if params, err = decodeInstallParams(bootstrap.InstallParams); err != nil {
		RespondBootstrapError(w, http.StatusInternalServerError, "ERR_INTERNAL", "invalid install parameters")
		return
	}
	var agent model.AgentNode
	if err := tx.NewSelect().Model(&agent).Where("id = ?", bootstrap.AgentNodeID).Scan(r.Context()); err != nil {
		RespondBootstrapError(w, http.StatusNotFound, "AGENT_NOT_FOUND", "agent not found")
		return
	}
	if agent.Status == "disabled" {
		RespondBootstrapError(w, http.StatusConflict, "AGENT_DISABLED", "agent is disabled")
		return
	}

	// CAS is the replay/concurrency guard. The transaction contains the
	// control-token rotation, so a failed exchange cannot leave half a result.
	consumedIP := callerIPFromRequest(r)
	res, err := tx.NewUpdate().Model((*model.AgentBootstrapToken)(nil)).
		Set("status = ?", string(bootstrapConsumed)).
		Set("consumed_at = ?", now).Set("consumed_ip = ?", consumedIP).
		Set("updated_at = ?", now).
		Where("id = ? AND status = ? AND expires_at > ?", bootstrap.ID, string(bootstrapActive), now).Exec(r.Context())
	if err != nil {
		RespondBootstrapError(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to consume bootstrap token")
		return
	}
	affected, _ := res.RowsAffected()
	if affected != 1 {
		RespondBootstrapError(w, http.StatusConflict, "TOKEN_CONSUMED", "bootstrap token has already been consumed")
		return
	}

	controlToken := "agt_live_" + agentRandomHex(32)
	controlTokenHash := bootstrapTokenHash(controlToken)
	if _, err := tx.NewUpdate().Model((*model.AgentNode)(nil)).
		Set("control_token_ciphertext = ?", controlToken).
		Set("updated_at = ?", now).Where("id = ?", agent.ID).Exec(r.Context()); err != nil {
		RespondBootstrapError(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to issue agent token")
		return
	}
	if _, err := tx.NewUpdate().Model((*model.AgentBootstrapToken)(nil)).
		Set("issued_control_token_hash = ?", controlTokenHash).
		Set("updated_at = ?", now).Where("id = ?", bootstrap.ID).Exec(r.Context()); err != nil {
		RespondBootstrapError(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to record issued token")
		return
	}
	if err := tx.Commit(); err != nil {
		RespondBootstrapError(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to commit exchange")
		return
	}
	logger.InfoContext(r.Context(), "agent bootstrap token exchanged",
		"agent_id", agent.ID, "bootstrap_id", bootstrap.ID, "token_prefix", bootstrap.TokenPrefix,
		"consumed_ip", consumedIP)

	grpcAddr := strings.TrimSpace(req.XrayGRPCAddr)
	if grpcAddr == "" {
		grpcAddr = "127.0.0.1:8900"
	}
	downloadURL, downloadSHA := agentReleaseForArch(arch)
	version := config.AgentReleaseVersion
	if version == "" {
		version = "configured"
	}
	RespondJSON(w, http.StatusOK, map[string]any{
		"code": 0, "message": "success",
		"data": map[string]any{
			"agent_id": agent.ID, "agent_name": agent.Name, "control_token": controlToken,
			"bootstrap_id": bootstrap.ID, "noder_base_url": params.BaseURL, "sync_interval_sec": config.AgentSyncIntervalSec,
			"xray_grpc_addr": grpcAddr, "endpoints": params.Endpoints,
			"download": map[string]any{"url": downloadURL, "sha256": downloadSHA, "version": version},
			"service":  map[string]any{"name": "xray-agent", "config_path": "/etc/xray-agent/config.yaml", "state_path": "/var/lib/xray-agent/state.json"},
		},
	})
}

func AgentBootstrapComplete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BootstrapID string `json:"bootstrap_id"`
		Status      string `json:"status"`
		Version     string `json:"version"`
		Message     string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.BootstrapID) == "" {
		RespondBootstrapError(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "bootstrap_id is required")
		return
	}
	if req.Status == "" {
		req.Status = "unknown"
	}
	var bootstrap model.AgentBootstrapToken
	if err := db.DB.NewSelect().Model(&bootstrap).Where("id = ?", req.BootstrapID).Scan(r.Context()); err != nil {
		RespondBootstrapError(w, http.StatusNotFound, "BOOTSTRAP_NOT_FOUND", "bootstrap token not found")
		return
	}
	params, _ := decodeInstallParams(bootstrap.InstallParams)
	result := map[string]any{"status": req.Status, "version": req.Version, "message": req.Message, "reported_at": time.Now().UTC()}
	paramsJSON, _ := json.Marshal(map[string]any{"base_url": params.BaseURL, "release_channel": params.ReleaseChannel, "mode": params.Mode, "endpoints": params.Endpoints, "result": result})
	if _, err := db.DB.NewUpdate().Model((*model.AgentBootstrapToken)(nil)).
		Set("install_params = ?", string(paramsJSON)).Set("updated_at = ?", time.Now().UTC()).
		Where("id = ?", bootstrap.ID).Exec(r.Context()); err != nil {
		RespondBootstrapError(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to record install result")
		return
	}
	RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success"})
}

func RespondBootstrapError(w http.ResponseWriter, status int, code, message string) {
	RespondJSON(w, status, map[string]any{"code": status, "error": code, "message": message})
}

func normalizeAgentArch(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "amd64", "x86_64":
		return "amd64"
	case "arm64", "aarch64":
		return "arm64"
	default:
		return ""
	}
}

func agentReleaseForArch(arch string) (string, string) {
	var releaseURL, releaseSHA string
	if arch == "arm64" {
		releaseURL, releaseSHA = config.AgentReleaseURLARM64, config.AgentReleaseSHA256ARM64
	} else {
		releaseURL, releaseSHA = config.AgentReleaseURLAMD64, config.AgentReleaseSHA256AMD64
	}
	if releaseURL == "" && config.AgentReleaseBaseURL != "" {
		releaseURL = strings.TrimRight(config.AgentReleaseBaseURL, "/") + "/xray-agent_linux_" + arch + ".tar.gz"
	}
	return releaseURL, releaseSHA
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func renderAgentInstallScript(baseURL, token string) string {
	return strings.NewReplacer(
		"__NODER_BASE_URL__", shellQuote(strings.TrimRight(baseURL, "/")),
		"__DEFAULT_TOKEN__", shellQuote(token),
	).Replace(agentInstallScriptTemplate)
}

const agentInstallScriptTemplate = `#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

DEFAULT_NODER_BASE_URL=__NODER_BASE_URL__
DEFAULT_TOKEN=__DEFAULT_TOKEN__
TOKEN=""
NODER_BASE_URL="$DEFAULT_NODER_BASE_URL"
XRAY_GRPC_ADDR="127.0.0.1:8900"
AGENT_VERSION=""
MODE="systemd"
NO_START=0
FORCE=0

usage() {
  echo "Usage: $0 --token TOKEN [--noder URL] [--xray-grpc HOST:PORT] [--version VERSION] [--mode systemd|binary] [--no-start] [--force]" >&2
}
while [ "$#" -gt 0 ]; do
  case "$1" in
    --token) TOKEN="${2:-}"; shift 2 ;;
    --noder) NODER_BASE_URL="${2:-}"; shift 2 ;;
    --xray-grpc) XRAY_GRPC_ADDR="${2:-}"; shift 2 ;;
    --version) AGENT_VERSION="${2:-}"; shift 2 ;;
    --mode) MODE="${2:-}"; shift 2 ;;
    --no-start) NO_START=1; shift ;;
    --force) FORCE=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage; exit 2 ;;
  esac
done
if [ -z "$TOKEN" ]; then TOKEN="$DEFAULT_TOKEN"; fi
if [ -z "$TOKEN" ] || [ -z "$NODER_BASE_URL" ]; then
  echo "token and noder URL are required" >&2; exit 2
fi
case "$MODE" in systemd|binary) ;; *) echo "mode must be systemd or binary" >&2; exit 2 ;; esac
if [ "$(id -u)" -ne 0 ]; then
  echo "run as root (for example: curl ... | sudo bash -s -- --token ...)" >&2; exit 2
fi
for command_name in curl python3 sha256sum tar install; do
  command -v "$command_name" >/dev/null 2>&1 || { echo "missing required command: $command_name" >&2; exit 2; }
done
if [ "$MODE" = "systemd" ] && ! command -v systemctl >/dev/null 2>&1; then
  echo "systemd is not available; rerun with --mode binary" >&2; exit 2
fi

NODER_BASE_URL="${NODER_BASE_URL%/}"
WORK_DIR="$(mktemp -d /tmp/xray-agent-install.XXXXXX)"
trap 'rm -rf "$WORK_DIR"' EXIT
REQUEST_FILE="$WORK_DIR/request.json"
RESPONSE_FILE="$WORK_DIR/exchange.json"
python3 - "$TOKEN" "$(hostname 2>/dev/null || echo unknown)" "$XRAY_GRPC_ADDR" "$AGENT_VERSION" > "$REQUEST_FILE" <<'PY'
import json, sys, platform
print(json.dumps({
  "token": sys.argv[1],
  "hostname": sys.argv[2],
  "os": platform.system().lower(),
  "arch": platform.machine().lower(),
  "agent_version": sys.argv[4],
  "xray_grpc_addr": sys.argv[3],
}))
PY
curl -fsSL --retry 3 --connect-timeout 10 -H 'Content-Type: application/json' \
  --data-binary @"$REQUEST_FILE" "$NODER_BASE_URL/api/agent/bootstrap/exchange" -o "$RESPONSE_FILE" ||
  { echo "bootstrap exchange failed (token may be expired or already consumed)" >&2; exit 1; }

META_FILE="$WORK_DIR/meta.sh"
CONFIG_TMP="$WORK_DIR/config.yaml"
python3 "$RESPONSE_FILE" "$NODER_BASE_URL" "$XRAY_GRPC_ADDR" "$META_FILE" "$CONFIG_TMP" <<'PY'
import json, os, shlex, sys
data = json.load(open(sys.argv[1], encoding="utf-8")).get("data") or {}
download = data.get("download") or {}
service = data.get("service") or {}
def q(value): return shlex.quote(str(value or ""))
with open(sys.argv[4], "w", encoding="utf-8") as f:
    for key, value in {
      "AGENT_ID": data.get("agent_id"),
      "AGENT_NAME": data.get("agent_name"),
      "BOOTSTRAP_ID": data.get("bootstrap_id"),
      "CONTROL_TOKEN": data.get("control_token"),
      "DOWNLOAD_URL": download.get("url"),
      "DOWNLOAD_SHA256": download.get("sha256"),
      "DOWNLOAD_VERSION": download.get("version"),
      "CONFIG_PATH": service.get("config_path") or "/etc/xray-agent/config.yaml",
      "STATE_PATH": service.get("state_path") or "/var/lib/xray-agent/state.json",
      "SYNC_INTERVAL": data.get("sync_interval_sec") or 15,
      "GRPC_ADDR": sys.argv[3] or data.get("xray_grpc_addr") or "127.0.0.1:8900",
    }.items():
        f.write("%s=%s\n" % (key, q(value)))
endpoints = data.get("endpoints") or []
with open(sys.argv[5], "w", encoding="utf-8") as f:
    f.write('agent_id: %s\n' % json.dumps(data.get("agent_id") or ""))
    f.write('hostname: %s\n' % json.dumps(os.uname().nodename))
    f.write('state_file: %s\n' % json.dumps(service.get("state_path") or "/var/lib/xray-agent/state.json"))
    f.write('log:\n  level: "info"\n  format: "text"\n')
    f.write('noder:\n  base_url: %s\n  token: %s\n  sync_interval_sec: %s\n  timeout_sec: 10\n' %
            (json.dumps(sys.argv[2]), json.dumps(data.get("control_token") or ""), int(data.get("sync_interval_sec") or 15)))
    f.write('xray:\n  grpc_addr: %s\n  health_check_sec: 5\n' %
            json.dumps(sys.argv[3] or data.get("xray_grpc_addr") or "127.0.0.1:8900"))
    f.write('traffic:\n  enabled: true\n  interval_sec: 60\nendpoints:\n')
    for endpoint in endpoints:
        f.write('  - endpoint_id: %s\n    inbound_tag: %s\n' %
                (int(endpoint.get("endpoint_id") or 0), json.dumps(endpoint.get("inbound_tag") or "")))
PY
. "$META_FILE"
# BOOTSTRAP_ID comes from exchange response (best-effort reporting only,
# never fails the install). xray-core itself is provisioned by xray-agent
# supervisor on first start, no need to pre-install xray on the machine.
BOOTSTRAP_REPORTED=0
report_complete() {
  [ "${BOOTSTRAP_REPORTED:-0}" -eq 1 ] && return 0
  BOOTSTRAP_REPORTED=1
  [ -z "${BOOTSTRAP_ID:-}" ] && return 0
  [ -z "${NODER_BASE_URL:-}" ] && return 0
  python3 - "$NODER_BASE_URL" "$BOOTSTRAP_ID" "${1:-unknown}" "${DOWNLOAD_VERSION:-}" "${2:-}" <<'PY' 2>/dev/null || true
import json, sys, urllib.request
base, bid, status, version, message = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4], sys.argv[5]
body = json.dumps({"bootstrap_id": bid, "status": status, "version": version, "message": message[:500]}).encode()
req = urllib.request.Request(base.rstrip("/") + "/api/agent/bootstrap/complete",
    data=body, headers={"Content-Type": "application/json"}, method="POST")
try:
    urllib.request.urlopen(req, timeout=10).read()
except Exception:
    pass
PY
}
report_failure() {
  report_complete "failed" "${1:-install failed}"
}
trap 'report_failure "install failed (line $LINENO, exit $?)"' ERR
if [ -z "${DOWNLOAD_URL:-}" ]; then echo "Noder has no xray-agent release URL for this architecture" >&2; exit 1; fi
if [ -z "${DOWNLOAD_SHA256:-}" ]; then echo "Noder has no SHA256 for this xray-agent release" >&2; exit 1; fi
if [ -e "$CONFIG_PATH" ] && [ "$FORCE" -ne 1 ]; then
  echo "$CONFIG_PATH already exists; use --force to replace it" >&2; exit 1
fi

ARCHIVE="$WORK_DIR/agent.download"
curl -fsSL --retry 3 --connect-timeout 10 "$DOWNLOAD_URL" -o "$ARCHIVE" ||
  { report_failure "xray-agent download failed"; echo "xray-agent download failed" >&2; exit 1; }
printf '%s  %s\n' "$DOWNLOAD_SHA256" "$ARCHIVE" | sha256sum -c - >/dev/null ||
  { report_failure "SHA256 verification failed"; echo "xray-agent SHA256 verification failed" >&2; exit 1; }
AGENT_BINARY="$WORK_DIR/xray-agent"
if tar -tzf "$ARCHIVE" >/dev/null 2>&1; then
  tar -xzf "$ARCHIVE" -C "$WORK_DIR"
  FOUND_BINARY="$(find "$WORK_DIR" -type f -name xray-agent -perm -u+x | head -n 1)"
  [ -n "$FOUND_BINARY" ] || { report_failure "archive has no xray-agent binary"; echo "archive does not contain executable xray-agent" >&2; exit 1; }
  cp "$FOUND_BINARY" "$AGENT_BINARY"
else
  cp "$ARCHIVE" "$AGENT_BINARY"
fi
chmod 0755 "$AGENT_BINARY"
mkdir -p /usr/local/bin /var/lib/xray-agent "$(dirname "$CONFIG_PATH")"
if [ -e /usr/local/bin/xray-agent ] && [ "$FORCE" -ne 1 ]; then
  cp /usr/local/bin/xray-agent "/usr/local/bin/xray-agent.backup.$(date +%s)"
fi
install -m 0755 "$AGENT_BINARY" /usr/local/bin/xray-agent
install -m 0600 "$CONFIG_TMP" "$CONFIG_PATH"
chmod 0750 /var/lib/xray-agent
if [ "$MODE" = "systemd" ]; then
  cat > /etc/systemd/system/xray-agent.service <<'UNIT'
[Unit]
Description=Xray Agent Daemon for Noder Data Plane
After=network.target xray.service
Wants=xray.service
[Service]
Type=simple
User=root
WorkingDirectory=/var/lib/xray-agent
ExecStart=/usr/local/bin/xray-agent -config /etc/xray-agent/config.yaml
Restart=always
RestartSec=5s
LimitNOFILE=65535
[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  if [ "$NO_START" -ne 1 ]; then
    systemctl enable --now xray-agent
    systemctl is-active --quiet xray-agent || { report_failure "xray-agent service failed to start"; echo "xray-agent service failed to start" >&2; exit 1; }
  fi
fi
trap - ERR
report_complete "success" "installed mode=$MODE"
echo "xray-agent installed: agent_id=$AGENT_ID version=$DOWNLOAD_VERSION mode=$MODE"
echo "xray-core will be provisioned automatically by xray-agent supervisor on first start"
echo "verify: systemctl is-active xray-agent && journalctl -u xray-agent -n 50 --no-pager"
if [ "$MODE" = "binary" ]; then
  echo "start manually: /usr/local/bin/xray-agent -config $CONFIG_PATH"
elif [ "$NO_START" -eq 1 ]; then
  echo "service installed but not started (systemctl enable --now xray-agent)"
else
  echo "service is active"
fi
`
