package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"noder/internal/db"
	"noder/internal/logger"
	"noder/internal/model"
)

// RegisterAgentRoutes registers /api/agent/v1 for xray-agent pull/report.
func RegisterAgentRoutes(r chi.Router) {
	r.Route("/api/agent/v1", func(r chi.Router) {
		r.Use(AgentAuth)
		r.Post("/heartbeat", AgentHeartbeat)
		r.Get("/config", AgentGetNodeConfig)
		r.Post("/config/report", AgentReportConfig)
		r.Post("/commands/{id}/result", AgentReportCommandResult)
		r.Post("/health/report", AgentReportHealth)
		r.Get("/deployments", AgentGetDeployments)
		r.Post("/deployments/report", AgentReportDeployments)
		r.Post("/traffic/report", AgentReportTraffic)
		r.Post("/state/sync", AgentSyncState)
		r.Post("/bindings/claim", AgentClaimBinding)
	})
	RegisterAgentInstallRoutes(r)
}

type agentHeartbeatReq struct {
	AgentVersion          string          `json:"agent_version"`
	XrayVersion           string          `json:"xray_version"`
	Hostname              string          `json:"hostname"`
	PublicIP              string          `json:"public_ip"`
	AppliedConfigRevision string          `json:"applied_config_revision"`
	SystemStats           json.RawMessage `json:"system_stats"`
	Capabilities          []string        `json:"capabilities"`
	// Xray 存活（Agent 三态的核心输入）：
	//  - xray_running: 主信号，true=online / false=offline；缺失表示老 Agent 未上报。
	//  - xray_status: 兼容字符串形态 healthy|online|running|up => online，
	//    degraded|down|offline|stopped|unhealthy|error => offline，unknown/空 => 不覆盖。
	// 两者同时出现时以 xray_running 为准。
	XrayRunning *bool   `json:"xray_running"`
	XrayStatus  *string `json:"xray_status"`
	Endpoints   []struct {
		EndpointID int64  `json:"endpoint_id"`
		InboundTag string `json:"inbound_tag"`
		Ready      bool   `json:"ready"`
		ClaimToken string `json:"claim_token"`
		ListenAddr string `json:"listen_addr"`
		ListenPort *int   `json:"listen_port"`
		ConfigHash string `json:"config_hash"`
	} `json:"endpoints"`
}

// normalizeHeartbeatXray 将心跳携带的 xray 存活映射为 online|offline，
// 返回 "" 表示“无有效输入，本次不覆盖”。unknown 按离线处理发生在读侧，
// 写侧不把 unknown 持久化覆盖已有值。
func normalizeHeartbeatXray(req *agentHeartbeatReq) string {
	if req == nil {
		return ""
	}
	if req.XrayRunning != nil {
		if *req.XrayRunning {
			return "online"
		}
		return "offline"
	}
	if req.XrayStatus != nil {
		switch strings.ToLower(strings.TrimSpace(*req.XrayStatus)) {
		case "healthy", "online", "running", "up", "ok":
			return "online"
		case "degraded", "down", "offline", "stopped", "unhealthy", "error", "failed":
			return "offline"
		default:
			return ""
		}
	}
	return ""
}

// AgentHeartbeat handles POST /api/agent/v1/heartbeat.
func AgentHeartbeat(w http.ResponseWriter, r *http.Request) {
	agent := AgentNodeFromContext(r.Context())
	if agent == nil {
		respondAgentErr(w, http.StatusUnauthorized, "ERR_INVALID_TOKEN", "unauthorized")
		return
	}
	var req agentHeartbeatReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondAgentErr(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "invalid JSON body")
		return
	}
	now := time.Now().UTC()
	meta := map[string]any{
		"agent_version": req.AgentVersion,
		"xray_version":  req.XrayVersion,
		"hostname":      req.Hostname,
		"capabilities":  req.Capabilities,
		"endpoints":     req.Endpoints,
	}
	metaJSON, _ := json.Marshal(meta)
	upd := db.DB.NewUpdate().Model((*model.AgentNode)(nil)).
		Set("status = ?", "online").
		Set("last_heartbeat_at = ?", now).
		Set("metadata = ?", string(metaJSON)).
		Set("updated_at = ?", now)
	if strings.TrimSpace(req.XrayVersion) != "" {
		upd = upd.Set("xray_version = ?", strings.TrimSpace(req.XrayVersion))
	}
	ip := strings.TrimSpace(req.PublicIP)
	if ip == "" {
		ip = callerIPFromRequest(r)
	}
	if ip != "" {
		upd = upd.Set("public_ip = ?", ip)
	}
	if len(req.SystemStats) > 0 && json.Valid(req.SystemStats) {
		upd = upd.Set("system_stats = ?", string(req.SystemStats))
	}
	if strings.TrimSpace(req.AppliedConfigRevision) != "" {
		upd = upd.Set("applied_config_revision = ?", strings.TrimSpace(req.AppliedConfigRevision))
	}
	if xray := normalizeHeartbeatXray(&req); xray != "" {
		upd = upd.Set("xray_status = ?", xray).Set("xray_updated_at = ?", now)
	}
	if _, err := upd.Where("id = ?", agent.ID).Exec(r.Context()); err != nil {
		respondAgentErr(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to update heartbeat")
		return
	}
	// Update last_sync_at on bound endpoints and handle verification via claim_token
	for _, ep := range req.Endpoints {
		if ep.InboundTag == "" && ep.EndpointID <= 0 {
			continue
		}
		if ep.EndpointID > 0 {
			if ep.Ready {
				// Attempt verification if claim_token provided and binding is pending
				if ep.ClaimToken != "" {
					var binding model.EndpointAgentBinding
					if err := db.DB.NewSelect().Model(&binding).Where("agent_node_id = ? AND endpoint_id = ?", agent.ID, ep.EndpointID).Scan(r.Context()); err == nil {
						if binding.VerificationStatus == model.VerificationStatusPending || binding.VerificationStatus == model.VerificationStatusVerifying {
							var node model.Endpoint
							if err := db.DB.NewSelect().Model(&node).Where("id = ?", ep.EndpointID).Scan(r.Context()); err == nil {
								lp := 0
								if ep.ListenPort != nil {
									lp = *ep.ListenPort
								}
								ok, errMsg := verifyBindingClaim(r.Context(), &binding, &node, ep.ClaimToken, ep.InboundTag, ep.ListenAddr, lp, ep.ConfigHash)
								if ok {
									_, _ = db.DB.NewUpdate().Model(&binding).
										Set("verification_status = ?", model.VerificationStatusActive).
										Set("verified_at = ?", now).
										Set("verified_by = ?", agent.ID).
										Set("last_verify_error = NULL").
										Set("claim_token_hash = NULL").
										Set("last_sync_at = ?", now).
										Set("last_error = NULL").
										Where("agent_node_id = ? AND endpoint_id = ?", agent.ID, ep.EndpointID).Exec(r.Context())
									_, _ = db.DB.NewUpdate().Model((*model.Endpoint)(nil)).
										Set("verification_status = ?", model.EndpointVerificationVerified).
										Set("last_verified_at = ?", now).
										Where("id = ?", ep.EndpointID).Exec(r.Context())
								} else {
									_, _ = db.DB.NewUpdate().Model(&binding).
										Set("verification_status = ?", model.VerificationStatusRejected).
										Set("last_verify_error = ?", errMsg).
										Where("agent_node_id = ? AND endpoint_id = ?", agent.ID, ep.EndpointID).Exec(r.Context())
								}
							}
						} else {
							_, _ = db.DB.NewUpdate().Model((*model.EndpointAgentBinding)(nil)).
								Set("last_sync_at = ?", now).
								Set("last_error = NULL").
								Where("agent_node_id = ? AND endpoint_id = ?", agent.ID, ep.EndpointID).
								Exec(r.Context())
						}
					}
				} else {
					_, _ = db.DB.NewUpdate().Model((*model.EndpointAgentBinding)(nil)).
						Set("last_sync_at = ?", now).
						Set("last_error = NULL").
						Where("agent_node_id = ? AND endpoint_id = ?", agent.ID, ep.EndpointID).
						Exec(r.Context())
				}
			}
			continue
		}
		// ep.EndpointID <= 0 and InboundTag != "": check if already bound to this agent
		var existing model.Endpoint
		err := db.DB.NewSelect().Model(&existing).
			Where("inbound_tag = ? OR (inbound_tag IS NULL AND tag = ?)", ep.InboundTag, ep.InboundTag).
			Where("id IN (SELECT endpoint_id FROM endpoint_agent_bindings WHERE agent_node_id = ?)", agent.ID).
			Scan(r.Context())
		if err == nil {
			if ep.Ready {
				_, _ = db.DB.NewUpdate().Model((*model.EndpointAgentBinding)(nil)).
					Set("last_sync_at = ?", now).
					Set("last_error = NULL").
					Where("agent_node_id = ? AND endpoint_id = ?", agent.ID, existing.ID).
					Exec(r.Context())
				projectInboundToEndpoint(r.Context(), agent, ep.InboundTag, req.Hostname, now)
			}
			continue
		}
		// Auto-project if ready
		if ep.Ready {
			projectInboundToEndpoint(r.Context(), agent, ep.InboundTag, req.Hostname, now)
		}
	}
	logger.DebugContext(r.Context(), "received agent heartbeat",
		"agent_id", agent.ID,
		"agent_ver", req.AgentVersion,
		"xray_ver", req.XrayVersion,
		"endpoints", len(req.Endpoints),
	)
	var pendingCmds []model.AgentCommand
	_ = db.DB.NewSelect().Model(&pendingCmds).Where("agent_node_id = ? AND status = ?", agent.ID, "pending").OrderExpr("created_at ASC").Limit(10).Scan(r.Context())
	cmdPayloads := make([]map[string]any, 0, len(pendingCmds))
	for _, cmd := range pendingCmds {
		payload := json.RawMessage(cmd.Payload)
		if len(payload) == 0 {
			payload = json.RawMessage("{}")
		}
		cmdPayloads = append(cmdPayloads, map[string]any{"id": cmd.ID, "action": cmd.Action, "payload": payload})
	}
	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"server_time":            now.Format(time.RFC3339),
			"sync_interval_sec":      15,
			"latest_config_revision": agent.ConfigRevision,
			"pending_commands":       cmdPayloads,
		},
	})
}

func projectInboundToEndpoint(ctx context.Context, agent *model.AgentNode, inboundTag, hostname string, now time.Time) {
	topoStr := agent.TopologyConfig
	var curAgent model.AgentNode
	if err := db.DB.NewSelect().Model(&curAgent).Where("id = ?", agent.ID).Scan(ctx); err == nil {
		topoStr = curAgent.TopologyConfig
	}

	var topo struct {
		Inbounds []struct {
			Tag         string   `json:"tag"`
			Protocol    string   `json:"protocol"`
			Listen      string   `json:"listen"`
			Port        int      `json:"port"`
			Network     string   `json:"network"`
			Security    string   `json:"security"`
			ServerNames []string `json:"server_names"`
			PublicKey   string   `json:"public_key"`
			ShortIDs    []string `json:"short_ids"`
		} `json:"inbounds"`
	}
	if strings.TrimSpace(topoStr) != "" && strings.TrimSpace(topoStr) != "{}" {
		_ = json.Unmarshal([]byte(topoStr), &topo)
	}

	proto := "vless"
	port := 443
	security := "none"
	transport := "tcp"
	var sni *string
	var pubKey *string
	var shortID *string

	for _, ib := range topo.Inbounds {
		if ib.Tag == inboundTag {
			if ib.Protocol != "" {
				proto = ib.Protocol
			}
			if ib.Port > 0 {
				port = ib.Port
			}
			if ib.Security != "" {
				security = ib.Security
			}
			if ib.Network != "" {
				transport = ib.Network
			}
			if len(ib.ServerNames) > 0 && ib.ServerNames[0] != "" {
				s := ib.ServerNames[0]
				sni = &s
			}
			if ib.PublicKey != "" {
				pk := ib.PublicKey
				pubKey = &pk
			}
			if len(ib.ShortIDs) > 0 && ib.ShortIDs[0] != "" {
				sid := ib.ShortIDs[0]
				shortID = &sid
			}
			break
		}
	}

	serverAddr := hostname
	if serverAddr == "" {
		serverAddr = "127.0.0.1"
	}

	var existingNode model.Endpoint
	err := db.DB.NewSelect().Model(&existingNode).
		Where("inbound_tag = ? OR (inbound_tag IS NULL AND tag = ?)", inboundTag, inboundTag).
		Where("id IN (SELECT endpoint_id FROM endpoint_agent_bindings WHERE agent_node_id = ?)", agent.ID).
		Order("id ASC").Limit(1).Scan(ctx)

	var endpointID int64
	if err == nil {
		endpointID = existingNode.ID
		if !existingNode.IsAgentless {
			_, _ = db.DB.NewUpdate().Model((*model.Endpoint)(nil)).
				Set("protocol = ?", proto).
				Set("server_address = ?", serverAddr).
				Set("server_port = ?", port).
				Set("security = ?", security).
				Set("transport_type = ?", transport).
				Set("sni = ?", sni).
				Set("public_key = ?", pubKey).
				Set("short_id = ?", shortID).
				Set("status = 'active'").
				Set("is_active = true").
				Where("id = ?", existingNode.ID).
				Exec(ctx)
		}
	} else {
		tagStr := inboundTag
		newNode := &model.Endpoint{
			Tag:                inboundTag,
			InboundTag:         &tagStr,
			NodeName:           inboundTag,
			Protocol:           proto,
			ServerAddress:      serverAddr,
			ServerPort:         port,
			Security:           security,
			TransportType:      transport,
			SNI:                sni,
			PublicKey:          pubKey,
			ShortID:            shortID,
			IsActive:           true,
			Status:             "active",
			IsAgentless:        false,
			NetworkMode:        "direct",
			VerificationStatus: model.EndpointVerificationPending,
		}
		if _, err := db.DB.NewInsert().Model(newNode).Exec(ctx); err != nil {
			logger.WarnContext(ctx, "failed to insert projected node", "inbound_tag", inboundTag, "err", err)
			return
		}
		endpointID = newNode.ID
	}

	exists, _ := db.DB.NewSelect().Model((*model.EndpointAgentBinding)(nil)).
		Where("endpoint_id = ? AND agent_node_id = ?", endpointID, agent.ID).
		Exists(ctx)
	if exists {
		// keep verification pending if not yet verified, otherwise keep active
		var existingBinding model.EndpointAgentBinding
		_ = db.DB.NewSelect().Model(&existingBinding).Where("endpoint_id = ? AND agent_node_id = ?", endpointID, agent.ID).Scan(ctx)
		if isBindingVerified(&existingBinding) {
			_, _ = db.DB.NewUpdate().Model((*model.EndpointAgentBinding)(nil)).
				Set("status = 'active'").
				Set("last_sync_at = ?", now).
				Set("last_error = NULL").
				Where("endpoint_id = ? AND agent_node_id = ?", endpointID, agent.ID).
				Exec(ctx)
		} else {
			_, _ = db.DB.NewUpdate().Model((*model.EndpointAgentBinding)(nil)).
				Set("status = 'active'").
				Set("verification_status = ?", model.VerificationStatusPending).
				Set("last_sync_at = ?", now).
				Set("last_error = NULL").
				Where("endpoint_id = ? AND agent_node_id = ?", endpointID, agent.ID).
				Exec(ctx)
		}
	} else {
		binding := &model.EndpointAgentBinding{
			EndpointID:         endpointID,
			AgentNodeID:        agent.ID,
			Status:             "active",
			VerificationStatus: model.VerificationStatusPending,
			LastSyncAt:         &now,
			CreatedAt:          now,
		}
		_, _ = db.DB.NewInsert().Model(binding).Exec(ctx)
	}
}

// AgentGetNodeConfig handles GET /api/agent/v1/config.
func AgentGetNodeConfig(w http.ResponseWriter, r *http.Request) {
	agent := AgentNodeFromContext(r.Context())
	if agent == nil {
		respondAgentErr(w, http.StatusUnauthorized, "ERR_INVALID_TOKEN", "unauthorized")
		return
	}

	var topoCfg struct {
		Inbounds  []json.RawMessage `json:"inbounds"`
		Outbounds []json.RawMessage `json:"outbounds"`
		Routing   json.RawMessage   `json:"routing"`
		DNS       json.RawMessage   `json:"dns,omitempty"`
		Policy    json.RawMessage   `json:"policy,omitempty"`
		Log       json.RawMessage   `json:"log,omitempty"`
	}

	topoStr := strings.TrimSpace(agent.TopologyConfig)
	if topoStr != "" && topoStr != "{}" {
		_ = json.Unmarshal([]byte(topoStr), &topoCfg)
	}
	if topoCfg.Inbounds == nil {
		topoCfg.Inbounds = []json.RawMessage{}
	}
	if topoCfg.Outbounds == nil {
		topoCfg.Outbounds = []json.RawMessage{}
	}
	if len(topoCfg.Routing) == 0 || string(topoCfg.Routing) == "null" {
		topoCfg.Routing = json.RawMessage(`{"domain_strategy":"AsIs","rules":[]}`)
	}

	revision := strings.TrimSpace(agent.ConfigRevision)
	if revision == "" {
		revision = "0"
	}

	data := map[string]any{
		"revision":  revision,
		"inbounds":  topoCfg.Inbounds,
		"outbounds": topoCfg.Outbounds,
		"routing":   topoCfg.Routing,
	}
	if len(topoCfg.DNS) > 0 && string(topoCfg.DNS) != "null" {
		data["dns"] = topoCfg.DNS
	}
	if len(topoCfg.Policy) > 0 && string(topoCfg.Policy) != "null" {
		data["policy"] = topoCfg.Policy
	}
	if len(topoCfg.Log) > 0 && string(topoCfg.Log) != "null" {
		data["log"] = topoCfg.Log
	}
	RespondServiceJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success", "data": data})
}

type agentHealthReportReq struct {
	AgentVersion  string            `json:"agent_version"`
	XrayVersion   string            `json:"xray_version"`
	Hostname      string            `json:"hostname"`
	OverallStatus string            `json:"overall_status"`
	Dimensions    map[string]string `json:"dimensions"`
	Anomalies     []map[string]any  `json:"anomalies"`
	ObservedAt    string            `json:"observed_at"`
}

// AgentReportHealth handles POST /api/agent/v1/health/report.
func AgentReportHealth(w http.ResponseWriter, r *http.Request) {
	agent := AgentNodeFromContext(r.Context())
	if agent == nil {
		respondAgentErr(w, http.StatusUnauthorized, "ERR_INVALID_TOKEN", "unauthorized")
		return
	}

	var req agentHealthReportReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondAgentErr(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "invalid JSON body")
		return
	}

	overallStatus := strings.ToLower(strings.TrimSpace(req.OverallStatus))
	if overallStatus == "" {
		overallStatus = "unknown"
	}
	if req.Dimensions == nil {
		req.Dimensions = map[string]string{}
	}
	if req.Anomalies == nil {
		req.Anomalies = []map[string]any{}
	}

	dimBytes, _ := json.Marshal(req.Dimensions)
	dimJSON := string(dimBytes)
	anomBytes, _ := json.Marshal(req.Anomalies)
	anomJSON := string(anomBytes)

	now := time.Now().UTC()
	observedAt := now
	if req.ObservedAt != "" {
		if t, err := time.Parse(time.RFC3339, req.ObservedAt); err == nil {
			observedAt = t
		}
	}

	var lastLog model.AgentHealthLog
	err := db.DB.NewSelect().Model(&lastLog).
		Where("agent_node_id = ?", agent.ID).
		Order("id DESC").
		Limit(1).
		Scan(r.Context())
	hasLog := err == nil
	shouldLog := !hasLog || lastLog.OverallStatus != overallStatus || lastLog.Dimensions != dimJSON || lastLog.Anomalies != anomJSON

	_, _ = db.DB.NewUpdate().Model((*model.AgentNode)(nil)).
		Set("overall_status = ?", overallStatus).
		Set("health_dimensions = ?", dimJSON).
		Set("updated_at = ?", now).
		Where("id = ?", agent.ID).
		Exec(r.Context())

	if shouldLog {
		log := &model.AgentHealthLog{
			AgentNodeID:   agent.ID,
			OverallStatus: overallStatus,
			Dimensions:    dimJSON,
			Anomalies:     anomJSON,
			AgentVersion:  req.AgentVersion,
			XrayVersion:   req.XrayVersion,
			Hostname:      req.Hostname,
			ObservedAt:    observedAt,
			CreatedAt:     now,
		}
		_, _ = db.DB.NewInsert().Model(log).Exec(r.Context())
	}

	cutoff := now.AddDate(0, 0, -30)
	_, _ = db.DB.NewDelete().Model((*model.AgentHealthLog)(nil)).
		Where("created_at < ?", cutoff).
		Exec(r.Context())

	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"accepted": true,
		},
	})
}

// AgentGetDeployments handles GET /api/agent/v1/deployments.
func AgentGetDeployments(w http.ResponseWriter, r *http.Request) {
	agent := AgentNodeFromContext(r.Context())
	if agent == nil {
		respondAgentErr(w, http.StatusUnauthorized, "ERR_INVALID_TOKEN", "unauthorized")
		return
	}
	q := r.URL.Query()
	var endpointFilter int64
	if v := strings.TrimSpace(q.Get("endpoint_id")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			endpointFilter = n
		}
	}
	if !requireAgentEndpointAccess(w, r, agent.ID, endpointFilter) {
		return
	}
	sinceRevision := strings.TrimSpace(q.Get("since_revision"))
	limit := 500
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = min(n, 2000)
		}
	}
	offset := 0
	if c := strings.TrimSpace(q.Get("cursor")); c != "" {
		if n, err := strconv.Atoi(c); err == nil && n >= 0 {
			offset = n
		}
	}

	var deps []*model.CredentialDeployment
	sel := db.DB.NewSelect().Model(&deps).
		Where("credential_deployment.agent_node_id = ?", agent.ID)
	if endpointFilter > 0 {
		sel = sel.Where("credential_deployment.endpoint_id = ?", endpointFilter)
	} else {
		// Only endpoints bound to this agent.
		sel = sel.Where("credential_deployment.endpoint_id IN (SELECT endpoint_id FROM endpoint_agent_bindings WHERE agent_node_id = ? AND status = ?)", agent.ID, "active")
	}
	if sinceRevision != "" {
		sel = sel.Where("CAST(COALESCE(NULLIF(credential_deployment.revision,''),'0') AS INTEGER) > CAST(? AS INTEGER)", sinceRevision)
	}
	sel = sel.OrderExpr("credential_deployment.endpoint_id ASC, CAST(COALESCE(NULLIF(credential_deployment.revision,''),'0') AS INTEGER) ASC, credential_deployment.credential_id ASC").
		Limit(limit + 1).Offset(offset)
	if err := sel.Scan(r.Context()); err != nil && !errors.Is(err, sql.ErrNoRows) {
		respondAgentErr(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to load deployments")
		return
	}

	hasMore := len(deps) > limit
	if hasMore {
		deps = deps[:limit]
	}
	items := make([]map[string]any, 0, len(deps))
	for _, d := range deps {
		item, err := buildDeploymentItem(r, agent, d)
		if err != nil {
			continue
		}
		items = append(items, item)
	}
	var nextCursor any
	if hasMore {
		nextCursor = strconv.Itoa(offset + limit)
	}
	logger.DebugContext(r.Context(), "agent pulled deployments",
		"agent_id", agent.ID,
		"endpoint_id", endpointFilter,
		"since_rev", sinceRevision,
		"count", len(items),
		"has_more", hasMore,
	)
	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"agent_id":     agent.ID,
			"generated_at": time.Now().UTC().Format(time.RFC3339),
			"has_more":     hasMore,
			"next_cursor":  nextCursor,
			"items":        items,
		},
	})
}

func buildDeploymentItem(r *http.Request, agent *model.AgentNode, d *model.CredentialDeployment) (map[string]any, error) {
	var cred model.Credential
	if err := db.DB.NewSelect().Model(&cred).Where("id = ?", d.CredentialID).Scan(r.Context()); err != nil {
		return nil, err
	}
	var ep model.Endpoint
	if err := db.DB.NewSelect().Model(&ep).Where("id = ?", d.EndpointID).Scan(r.Context()); err != nil {
		return nil, err
	}
	// 存量自愈：旧 provision 逻辑建的 TUIC 凭据无 password，在此补齐并落库，
	// 否则 Agent 下发的 TUIC 用户缺口令。幂等，新单不受影响。
	if strings.EqualFold(strings.TrimSpace(ep.Protocol), "tuic") &&
		(cred.PasswordCiphertext == nil || strings.TrimSpace(*cred.PasswordCiphertext) == "") {
		pwd := "pwd_" + randomHex(12)
		if _, err := db.DB.NewUpdate().Model((*model.Credential)(nil)).
			Set("password_ciphertext = ?", pwd).
			Set("updated_at = ?", time.Now().UTC()).
			Where("id = ?", cred.ID).Exec(r.Context()); err == nil {
			cred.PasswordCiphertext = &pwd
		}
	}
	// Core invariant: at most one active/pending grant per (endpoint_id, credential_id).
	var grantRow model.AccessGrant
	var grant *model.AccessGrant
	if err := db.DB.NewSelect().Model(&grantRow).
		Where("credential_id = ? AND endpoint_id = ? AND status IN ('pending', 'active')", d.CredentialID, d.EndpointID).
		Limit(1).Scan(r.Context()); err == nil {
		grant = &grantRow
	} else if err := db.DB.NewSelect().Model(&grantRow).
		Where("credential_id = ? AND endpoint_id = ?", d.CredentialID, d.EndpointID).
		OrderExpr("updated_at DESC, id DESC").
		Limit(1).Scan(r.Context()); err == nil {
		grant = &grantRow
	}

	desired := normalizeDesiredState(d.DesiredState)
	// If desired active but grant/credential not usable, report disabled (safety).
	// Exception: pending/pending_binding are the normal pre-delivery states in the
	// v3.0 flow (grant pending + credential pending_binding -> agent applies active
	// -> noder promotes grant to active). Downgrading them here deadlocks delivery.
	now := time.Now().UTC()
	if desired == "active" {
		if grant != nil && !grant.IsUsable(now) && grant.Status != model.AccessGrantStatusPending {
			desired = "disabled"
		}
		if !cred.IsUsable(now) && cred.Status == model.CredentialStatusRevoked {
			desired = "revoked"
		} else if !cred.IsUsable(now) && cred.Status != model.CredentialStatusPendingBinding && desired == "active" {
			desired = "disabled"
		}
	}

	email := credentialEmail(&cred, &ep)
	proto := strings.ToLower(strings.TrimSpace(cred.Scheme))
	if proto == "landing" {
		proto = "vless"
	}
	credPayload := map[string]any{
		"credential_id": cred.ID,
		"scheme":        proto,
		"email":         email,
		"uuid":          nil,
		"username":      nil,
		"password":      nil,
		"flow":          nil,
		"cipher":        nil,
	}
	if cred.UUIDValue != nil && *cred.UUIDValue != "" {
		credPayload["uuid"] = *cred.UUIDValue
	}
	if cred.Username != nil && *cred.Username != "" {
		credPayload["username"] = *cred.Username
	}
	// Password: needed for trojan/shadowsocks; for vless/vmess usually empty.
	if pw := cred.EffectivePassword(); pw != nil && *pw != "" {
		credPayload["password"] = *pw
	}
	if proto == "vless" && ep.Flow != nil && *ep.Flow != "" {
		credPayload["flow"] = *ep.Flow
	}
	// shadowsocks cipher from secret_config.method if present
	if proto == "shadowsocks" {
		var sc map[string]any
		if json.Unmarshal([]byte(cred.SecretConfig), &sc) == nil {
			if m, ok := sc["method"].(string); ok && m != "" {
				credPayload["cipher"] = m
			}
			if m, ok := sc["cipher"].(string); ok && m != "" && credPayload["cipher"] == nil {
				credPayload["cipher"] = m
			}
		}
		// fallback to endpoint method
		if credPayload["cipher"] == nil && ep.Method != nil && *ep.Method != "" {
			credPayload["cipher"] = *ep.Method
		}
	}

	grantPayload := map[string]any{
		"grant_id":            nil,
		"status":              "active",
		"format":              nil,
		"expires_at":          nil,
		"traffic_quota_bytes": int64(0),
		"traffic_used_bytes":  int64(0),
		"plan_type":           "",
		"speed_limit_mbps":    int64(0),
		"client_limit":        int64(0),
	}
	if grant != nil {
		CheckAndResetTrafficCycle(r.Context(), grant, now)
		grantPayload["grant_id"] = grant.ID
		grantPayload["status"] = effectiveGrantStatus(grant, now)
		if grant.Format != nil {
			grantPayload["format"] = *grant.Format
		}
		if grant.ExpiresAt != nil {
			grantPayload["expires_at"] = grant.ExpiresAt.UTC().Format(time.RFC3339)
		}
		grantPayload["traffic_quota_bytes"] = grant.TrafficQuotaBytes
		grantPayload["traffic_used_bytes"] = grant.TrafficUsedBytes
		// v3.1 策略透传（contract-amend）：planType/speedLimit/clientLimit 随部署下发，
		// Agent/网关据此执行 admission 与展示；包级限速排期见 docs/api.md §5.6。
		if grant.PlanType != nil {
			grantPayload["plan_type"] = *grant.PlanType
		} else {
			grantPayload["plan_type"] = ""
		}
		grantPayload["speed_limit_mbps"] = grant.SpeedLimitMbps
		grantPayload["client_limit"] = grant.ClientLimit
	}

	rev := d.Revision
	if rev == "" {
		rev = "0"
	}
	return map[string]any{
		"deployment_key": map[string]any{
			"credential_id": d.CredentialID,
			"endpoint_id":   d.EndpointID,
			"agent_node_id": d.AgentNodeID,
		},
		"desired_state": desired,
		"revision":      rev,
		"grant":         grantPayload,
		"endpoint": map[string]any{
			"endpoint_id":    ep.ID,
			"inbound_tag":    ep.EffectiveInboundTag(),
			"server_address": ep.ServerAddress,
			"server_port":    ep.ServerPort,
			"protocol":       strings.ToLower(strings.TrimSpace(ep.Protocol)),
		},
		"credential": credPayload,
	}, nil
}

func credentialEmail(cred *model.Credential, ep *model.Endpoint) string {
	if cred != nil && cred.Username != nil {
		u := strings.TrimSpace(*cred.Username)
		if strings.Contains(u, "@") {
			return u
		}
	}
	if cred != nil && cred.DisplayName != nil {
		dn := strings.TrimSpace(*cred.DisplayName)
		if strings.Contains(dn, "@") {
			return dn
		}
	}
	exit := "node"
	if ep != nil && ep.Tag != "" {
		exit = ep.Tag
	}
	if cred != nil {
		return fmt.Sprintf("c_%s@%s", cred.ID, exit)
	}
	return fmt.Sprintf("c_unknown@%s", exit)
}

func normalizeDesiredState(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "active":
		return "active"
	case "revoked":
		return "revoked"
	case "disabled":
		return "disabled"
	default:
		if s == "" {
			return "disabled"
		}
		return strings.ToLower(s)
	}
}

type agentReportReq struct {
	Items []struct {
		CredentialID string `json:"credential_id"`
		EndpointID   int64  `json:"endpoint_id"`
		AppliedState string `json:"applied_state"`
		Revision     string `json:"revision"`
		AppliedAt    string `json:"applied_at"`
		Error        string `json:"error"`
		XrayUserKey  string `json:"xray_user_key"`
	} `json:"items"`
}

// AgentReportDeployments handles POST /api/agent/v1/deployments/report.
func AgentReportDeployments(w http.ResponseWriter, r *http.Request) {
	agent := AgentNodeFromContext(r.Context())
	if agent == nil {
		respondAgentErr(w, http.StatusUnauthorized, "ERR_INVALID_TOKEN", "unauthorized")
		return
	}
	var req agentReportReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondAgentErr(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "invalid JSON body")
		return
	}
	accepted := 0
	conflicts := make([]map[string]any, 0)
	now := time.Now().UTC()
	deliveredCreds := make([][2]string, 0) // (credential_id, endpoint_id) applied=active
	for _, it := range req.Items {
		if it.CredentialID == "" || it.EndpointID <= 0 {
			continue
		}
		if !requireAgentEndpointAccess(w, r, agent.ID, it.EndpointID) {
			return
		}
		var dep model.CredentialDeployment
		err := db.DB.NewSelect().Model(&dep).
			Where("credential_id = ? AND endpoint_id = ? AND agent_node_id = ?",
				it.CredentialID, it.EndpointID, agent.ID).
			Scan(r.Context())
		if err != nil {
			conflicts = append(conflicts, map[string]any{
				"credential_id":    it.CredentialID,
				"endpoint_id":      it.EndpointID,
				"reason":           "not_found",
				"current_revision": nil,
			})
			continue
		}
		curRev := revInt(dep.Revision)
		repRev := revInt(it.Revision)
		if repRev < curRev {
			logger.WarnContext(r.Context(), "deployment revision conflict",
				"agent_id", agent.ID,
				"credential_id", it.CredentialID,
				"endpoint_id", it.EndpointID,
				"report_rev", it.Revision,
				"cur_rev", dep.Revision,
			)
			conflicts = append(conflicts, map[string]any{
				"credential_id":    it.CredentialID,
				"endpoint_id":      it.EndpointID,
				"reason":           "stale_revision",
				"current_revision": dep.Revision,
			})
			continue
		}
		appliedAt := now
		if it.AppliedAt != "" {
			if t, e := time.Parse(time.RFC3339, it.AppliedAt); e == nil {
				appliedAt = t.UTC()
			}
		}
		upd := db.DB.NewUpdate().Model((*model.CredentialDeployment)(nil)).
			Set("applied_state = ?", normalizeAppliedState(it.AppliedState)).
			Set("last_sync_at = ?", appliedAt).
			Where("credential_id = ? AND endpoint_id = ? AND agent_node_id = ?",
				it.CredentialID, it.EndpointID, agent.ID)
		if it.Error != "" {
			upd = upd.Set("last_error = ?", it.Error)
		} else {
			upd = upd.Set("last_error = NULL")
		}
		// Only advance revision tracking if report carries >= current (already checked).
		if it.Revision != "" {
			upd = upd.Set("revision = ?", it.Revision)
		}
		if _, err := upd.Exec(r.Context()); err != nil {
			conflicts = append(conflicts, map[string]any{
				"credential_id":    it.CredentialID,
				"endpoint_id":      it.EndpointID,
				"reason":           "update_failed",
				"current_revision": dep.Revision,
			})
			continue
		}
		accepted++
		newState := normalizeAppliedState(it.AppliedState)
		if newState == "active" {
			deliveredCreds = append(deliveredCreds, [2]string{it.CredentialID, strconv.FormatInt(it.EndpointID, 10)})
		}
		if newState == "failed" {
			oldState := normalizeAppliedState(dep.AppliedState)
			oldErr := ""
			if dep.LastError != nil {
				oldErr = *dep.LastError
			}
			if oldState != "failed" || oldErr != it.Error {
				logger.WarnContext(r.Context(), "agent deployment failed",
					"agent_id", agent.ID, "credential_id", it.CredentialID,
					"endpoint_id", it.EndpointID, "revision", it.Revision, "error", it.Error)
				sendAdminAlert(r.Context(), "deployment_failed", fmt.Sprintf(
					"agent %s reported deployment failed: credential=%s endpoint=%d revision=%s error=%s",
					agent.ID, it.CredentialID, it.EndpointID, it.Revision, it.Error,
				), map[string]any{
					"agentId":      agent.ID,
					"credentialId": it.CredentialID,
					"endpointId":   it.EndpointID,
					"revision":     it.Revision,
					"error":        it.Error,
					"appliedState": newState,
				})
				// 失败上报给 Mall 并进入卡单状态（待分配池）
				var failedGrants []model.AccessGrant
				if err := db.DB.NewSelect().Model(&failedGrants).
					Where("credential_id = ? AND endpoint_id = ? AND status = ?", it.CredentialID, it.EndpointID, model.AccessGrantStatusPending).
					Scan(r.Context()); err == nil {
					for fi := range failedGrants {
						enqueueProvisionFailed(r.Context(), &failedGrants[fi], "AGENT_DEPLOYMENT_FAILED",
							"专线网络正在建立安全隧道，请稍候",
							fmt.Sprintf("agent %s reported deployment failed: %s", agent.ID, it.Error))
					}
				}
			}
		}
	}
	// v3.0：Agent 上报 applied=active 后，若对应订阅仍为 pending，置 active 并入队 delivered。
	for _, dc := range deliveredCreds {
		epID, _ := strconv.ParseInt(dc[1], 10, 64)
		var grants []model.AccessGrant
		if err := db.DB.NewSelect().Model(&grants).
			Where("credential_id = ? AND endpoint_id = ? AND status = ?", dc[0], epID, model.AccessGrantStatusPending).
			Scan(r.Context()); err == nil {
			for i := range grants {
				if _, err := deliverGrant(r.Context(), r, &grants[i]); err != nil {
					logger.WarnContext(r.Context(), "auto deliver on applied failed",
						"credential_id", dc[0], "endpoint_id", epID, "error", err.Error(),
					)
				}
			}
		}
	}
	logger.InfoContext(r.Context(), "processed agent deployment reports",
		"agent_id", agent.ID,
		"accepted", accepted,
		"conflicts", len(conflicts),
	)
	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"accepted":  accepted,
			"conflicts": conflicts,
		},
	})
}

func revInt(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func normalizeAppliedState(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "active", "revoked", "disabled", "failed":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return "unknown"
	}
}

type agentTrafficReq struct {
	ReportID   string `json:"report_id"`
	EndpointID int64  `json:"endpoint_id"`
	ObservedAt string `json:"observed_at"`
	Items      []struct {
		CredentialID  string `json:"credential_id"`
		GrantID       string `json:"grant_id"`
		UplinkBytes   int64  `json:"uplink_bytes"`
		DownlinkBytes int64  `json:"downlink_bytes"`
	} `json:"items"`
}

// AgentReportTraffic handles POST /api/agent/v1/traffic/report (P1).
func AgentReportTraffic(w http.ResponseWriter, r *http.Request) {
	agent := AgentNodeFromContext(r.Context())
	if agent == nil {
		respondAgentErr(w, http.StatusUnauthorized, "ERR_INVALID_TOKEN", "unauthorized")
		return
	}
	var req agentTrafficReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondAgentErr(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "invalid JSON body")
		return
	}
	if req.ReportID == "" {
		respondAgentErr(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "report_id is required")
		return
	}
	if req.EndpointID > 0 && !requireAgentEndpointAccess(w, r, agent.ID, req.EndpointID) {
		return
	}
	// Idempotency: dedup by report_id (24h TTL handled by cleanup best-effort).
	now := time.Now().UTC()
	dedup := &model.AgentTrafficReport{ReportID: req.ReportID, AgentNodeID: agent.ID, CreatedAt: now}
	if _, err := db.DB.NewInsert().Model(dedup).Exec(r.Context()); err != nil {
		// Duplicate (PK conflict) or other - treat duplicate as already accepted.
		var exists model.AgentTrafficReport
		if e := db.DB.NewSelect().Model(&exists).Where("report_id = ?", req.ReportID).Scan(r.Context()); e == nil {
			logger.DebugContext(r.Context(), "duplicate agent traffic report ignored",
				"agent_id", agent.ID,
				"report_id", req.ReportID,
			)
			RespondServiceJSON(w, http.StatusOK, map[string]any{
				"code": 0, "message": "success", "data": map[string]any{"accepted": true},
			})
			return
		}
		respondAgentErr(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to record report")
		return
	}
	// Best-effort cleanup of old dedup rows.
	cutoff := now.Add(-24 * time.Hour)
	_, _ = db.DB.NewDelete().Model((*model.AgentTrafficReport)(nil)).Where("created_at < ?", cutoff).Exec(r.Context())

	for _, it := range req.Items {
		delta := it.UplinkBytes + it.DownlinkBytes
		if delta <= 0 {
			continue
		}
		if it.GrantID != "" {
			_, _ = db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).
				Set("traffic_used_bytes = traffic_used_bytes + ?", delta).
				Set("traffic_updated_at = ?", now).
				Where("id = ?", it.GrantID).
				Exec(r.Context())
			checkExhaustedGrant(r.Context(), it.GrantID)
			continue
		}
		if it.CredentialID != "" {
			// Fallback: update grants for this credential on endpoint (or all).
			q := db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).
				Set("traffic_used_bytes = traffic_used_bytes + ?", delta).
				Set("traffic_updated_at = ?", now).
				Where("credential_id = ?", it.CredentialID)
			if req.EndpointID > 0 {
				q = q.Where("endpoint_id = ?", req.EndpointID)
			}
			_, _ = q.Exec(r.Context())
			// v3.0：超量关断事件（去重键含配额，同配额只发一次）。
			sq := db.DB.NewSelect().Model((*model.AccessGrant)(nil)).Where("credential_id = ?", it.CredentialID)
			if req.EndpointID > 0 {
				sq = sq.Where("endpoint_id = ?", req.EndpointID)
			}
			var grants []model.AccessGrant
			if err := sq.Scan(r.Context(), &grants); err == nil {
				for i := range grants {
					if grants[i].TrafficQuotaBytes > 0 && grants[i].TrafficUsedBytes >= grants[i].TrafficQuotaBytes &&
						grants[i].Status == model.AccessGrantStatusActive {
						enqueueTrafficExhausted(r.Context(), &grants[i])
					}
				}
			}
		}
	}
	logger.InfoContext(r.Context(), "processed agent traffic report",
		"agent_id", agent.ID,
		"report_id", req.ReportID,
		"items_count", len(req.Items),
	)
	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code": 0, "message": "success", "data": map[string]any{"accepted": true},
	})
}

// checkExhaustedGrant 在流量累加后检查单条订阅是否耗尽，耗尽则入队 v3.0 事件
// （去重键含当前配额，同配额只发一次）。
func checkExhaustedGrant(ctx context.Context, grantID string) {
	var g model.AccessGrant
	if err := db.DB.NewSelect().Model(&g).Where("id = ?", grantID).Scan(ctx); err != nil {
		return
	}
	if g.TrafficQuotaBytes > 0 && g.TrafficUsedBytes >= g.TrafficQuotaBytes &&
		g.Status == model.AccessGrantStatusActive {
		enqueueTrafficExhausted(ctx, &g)
	}
}

type StateSyncPresentItem struct {
	CredentialID string `json:"credential_id"`
	EndpointID   int64  `json:"endpoint_id"`
	Revision     string `json:"revision"`
	AppliedState string `json:"applied_state"`
	XrayUserKey  string `json:"xray_user_key"`
}

type agentStateSyncReq struct {
	LastRevision string                 `json:"last_revision"`
	Present      []StateSyncPresentItem `json:"present"`
	Items        []struct {
		CredentialID string `json:"credential_id"`
		EndpointID   int64  `json:"endpoint_id"`
		AppliedState string `json:"applied_state"`
		Revision     string `json:"revision"`
		Present      *bool  `json:"present"`
	} `json:"items"`
}

func AgentSyncState(w http.ResponseWriter, r *http.Request) {
	agent := AgentNodeFromContext(r.Context())
	if agent == nil {
		respondAgentErr(w, http.StatusUnauthorized, "ERR_INVALID_TOKEN", "unauthorized")
		return
	}
	var req agentStateSyncReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondAgentErr(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "invalid JSON body")
		return
	}
	now := time.Now().UTC()
	conflicts := make([]map[string]any, 0)
	drift := make([]map[string]any, 0)

	// reportMap: key credential_id:endpoint_id -> item index, only for bound items
	type syncItem struct {
		CredentialID string
		EndpointID   int64
		AppliedState string
		Revision     string
		Present      bool
	}
	reportMap := make(map[string]syncItem)

	if len(req.Present) > 0 || (req.Present != nil && len(req.Items) == 0) {
		for _, it := range req.Present {
			credID := strings.TrimSpace(it.CredentialID)
			epID := it.EndpointID
			if credID == "" || epID <= 0 {
				conflicts = append(conflicts, map[string]any{
					"credential_id": it.CredentialID,
					"endpoint_id":   it.EndpointID,
					"reason":        "invalid_argument",
				})
				logger.WarnContext(r.Context(), "agent state sync invalid item",
					"agent_id", agent.ID,
					"credential_id", it.CredentialID,
					"endpoint_id", it.EndpointID,
				)
				continue
			}
			exists, err := db.DB.NewSelect().Model((*model.EndpointAgentBinding)(nil)).
				Where("agent_node_id = ? AND endpoint_id = ? AND status = ?", agent.ID, epID, "active").
				Exists(r.Context())
			if err != nil || !exists {
				conflicts = append(conflicts, map[string]any{
					"credential_id": credID,
					"endpoint_id":   epID,
					"reason":        "not_bound",
				})
				logger.WarnContext(r.Context(), "agent state sync not bound",
					"agent_id", agent.ID,
					"endpoint_id", epID,
					"credential_id", credID,
				)
				continue
			}
			key := fmt.Sprintf("%s:%d", credID, epID)
			reportMap[key] = syncItem{
				CredentialID: credID,
				EndpointID:   epID,
				AppliedState: normalizeAppliedState(it.AppliedState),
				Revision:     strings.TrimSpace(it.Revision),
				Present:      true,
			}
		}
	} else {
		for _, it := range req.Items {
			credID := strings.TrimSpace(it.CredentialID)
			epID := it.EndpointID
			if credID == "" || epID <= 0 {
				conflicts = append(conflicts, map[string]any{
					"credential_id": it.CredentialID,
					"endpoint_id":   it.EndpointID,
					"reason":        "invalid_argument",
				})
				logger.WarnContext(r.Context(), "agent state sync invalid item",
					"agent_id", agent.ID,
					"credential_id", it.CredentialID,
					"endpoint_id", it.EndpointID,
				)
				continue
			}
			// Reuse binding logic from requireAgentEndpointAccess (active binding check)
			exists, err := db.DB.NewSelect().Model((*model.EndpointAgentBinding)(nil)).
				Where("agent_node_id = ? AND endpoint_id = ? AND status = ?", agent.ID, epID, "active").
				Exists(r.Context())
			if err != nil || !exists {
				conflicts = append(conflicts, map[string]any{
					"credential_id": credID,
					"endpoint_id":   epID,
					"reason":        "not_bound",
				})
				logger.WarnContext(r.Context(), "agent state sync not bound",
					"agent_id", agent.ID,
					"endpoint_id", epID,
					"credential_id", credID,
				)
				continue
			}
			present := true
			if it.Present != nil {
				present = *it.Present
			}
			key := fmt.Sprintf("%s:%d", credID, epID)
			reportMap[key] = syncItem{
				CredentialID: credID,
				EndpointID:   epID,
				AppliedState: normalizeAppliedState(it.AppliedState),
				Revision:     strings.TrimSpace(it.Revision),
				Present:      present,
			}
		}
	}

	// Load desired deployments for this agent (all bound endpoints)
	var deps []*model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&deps).
		Where("agent_node_id = ?", agent.ID).
		Scan(r.Context()); err != nil && !errors.Is(err, sql.ErrNoRows) {
		respondAgentErr(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to load deployments")
		return
	}

	// For last_sync_at aggregation: primary endpoint_id for logging (first dep or first item)
	var primaryEndpointID int64
	if len(deps) > 0 {
		primaryEndpointID = deps[0].EndpointID
	} else if len(req.Present) > 0 {
		primaryEndpointID = req.Present[0].EndpointID
	} else if len(req.Items) > 0 {
		primaryEndpointID = req.Items[0].EndpointID
	}

	// Build drift by comparing desired vs reported
	for _, d := range deps {
		key := fmt.Sprintf("%s:%d", d.CredentialID, d.EndpointID)
		rep, ok := reportMap[key]
		desired := normalizeDesiredState(d.DesiredState)

		if !ok || !rep.Present {
			// Agent missing this deployment
			appliedMismatch := false
			if ok {
				appliedMismatch = rep.AppliedState != desired
			} else {
				appliedMismatch = d.AppliedState != desired
			}
			// Update last_sync_at/last_error
			upd := db.DB.NewUpdate().Model((*model.CredentialDeployment)(nil)).
				Set("last_sync_at = ?", now).
				Where("credential_id = ? AND endpoint_id = ? AND agent_node_id = ?", d.CredentialID, d.EndpointID, d.AgentNodeID)
			if appliedMismatch && !ok || (ok && !rep.Present && rep.AppliedState != desired) {
				upd = upd.Set("last_error = ?", "drift: present=false")
			} else if !ok && desired == "active" {
				upd = upd.Set("last_error = ?", "drift: missing on agent")
			} else if !rep.Present && desired == "active" {
				upd = upd.Set("last_error = ?", "drift: present=false")
			} else {
				upd = upd.Set("last_error = NULL")
			}
			_, _ = upd.Exec(r.Context())

			if desired == "active" {
				drift = append(drift, map[string]any{
					"credential_id":    d.CredentialID,
					"endpoint_id":      d.EndpointID,
					"action":           "add",
					"desired_state":    desired,
					"revision":         d.Revision,
					"current_revision": d.Revision,
					"reason":           "missing",
				})
			}
			continue
		}
		// present == true
		applied := rep.AppliedState
		if applied == "unknown" && rep.AppliedState == "" {
			applied = ""
		}
		needDrift := false
		action := "update"
		reason := ""
		if applied != desired {
			needDrift = true
			if desired == "revoked" || desired == "disabled" {
				action = "remove"
				reason = "state_mismatch"
			} else {
				action = "update"
				reason = "state_mismatch"
			}
		} else if rep.Revision != d.Revision {
			needDrift = true
			action = "update"
			reason = "revision_mismatch"
		}
		// Update DB sync markers
		upd := db.DB.NewUpdate().Model((*model.CredentialDeployment)(nil)).
			Set("last_sync_at = ?", now).
			Where("credential_id = ? AND endpoint_id = ? AND agent_node_id = ?", d.CredentialID, d.EndpointID, d.AgentNodeID)
		if needDrift && !rep.Present {
			upd = upd.Set("last_error = ?", "drift")
		} else {
			upd = upd.Set("last_error = NULL")
		}
		_, _ = upd.Exec(r.Context())

		if needDrift {
			entry := map[string]any{
				"credential_id":    d.CredentialID,
				"endpoint_id":      d.EndpointID,
				"action":           action,
				"desired_state":    desired,
				"revision":         d.Revision,
				"current_revision": d.Revision,
				"reason":           reason,
			}
			if applied != desired {
				entry["applied_state"] = applied
			}
			drift = append(drift, entry)
		}
	}

	// Detect extra items on agent that have no desired deployment -> need remove
	for key, rep := range reportMap {
		if !rep.Present {
			continue
		}
		found := false
		for _, d := range deps {
			if fmt.Sprintf("%s:%d", d.CredentialID, d.EndpointID) == key {
				found = true
				break
			}
		}
		if !found {
			drift = append(drift, map[string]any{
				"credential_id":    rep.CredentialID,
				"endpoint_id":      rep.EndpointID,
				"action":           "remove",
				"desired_state":    "revoked",
				"revision":         rep.Revision,
				"current_revision": rep.Revision,
				"reason":           "extra",
			})
			logger.WarnContext(r.Context(), "agent state sync extra deployment on agent",
				"agent_id", agent.ID,
				"credential_id", rep.CredentialID,
				"endpoint_id", rep.EndpointID,
			)
		}
	}

	logger.InfoContext(r.Context(), "agent state sync completed",
		"agent_id", agent.ID,
		"endpoint_id", primaryEndpointID,
		"drift_count", len(drift),
		"conflicts", len(conflicts),
	)

	if len(drift) > 0 {
		logger.WarnContext(r.Context(), "agent drift detected",
			"agent_id", agent.ID,
			"endpoint_id", primaryEndpointID,
			"drift_count", len(drift),
		)
	}

	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"drift":         drift,
			"conflicts":     conflicts,
			"next_sync_sec": 30,
			"server_time":   now.Format(time.RFC3339),
		},
	})
}

func AgentClaimBinding(w http.ResponseWriter, r *http.Request) {
	agent := AgentNodeFromContext(r.Context())
	if agent == nil {
		respondAgentErr(w, http.StatusUnauthorized, "ERR_INVALID_TOKEN", "unauthorized")
		return
	}
	var req struct {
		EndpointID int64  `json:"endpoint_id"`
		ClaimToken string `json:"claim_token"`
		InboundTag string `json:"inbound_tag"`
		ListenAddr string `json:"listen_addr"`
		ListenPort *int   `json:"listen_port"`
		ConfigHash string `json:"config_hash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondAgentErr(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "invalid JSON body")
		return
	}
	if req.EndpointID <= 0 {
		respondAgentErr(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "endpoint_id is required")
		return
	}
	if strings.TrimSpace(req.ClaimToken) == "" {
		respondAgentErr(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "claim_token is required")
		return
	}
	var binding model.EndpointAgentBinding
	if err := db.DB.NewSelect().Model(&binding).Where("endpoint_id = ? AND agent_node_id = ?", req.EndpointID, agent.ID).Scan(r.Context()); err != nil {
		respondAgentErr(w, http.StatusNotFound, "ERR_NOT_FOUND", "binding not found")
		return
	}
	var node model.Endpoint
	if err := db.DB.NewSelect().Model(&node).Where("id = ?", req.EndpointID).Scan(r.Context()); err != nil {
		respondAgentErr(w, http.StatusNotFound, "ERR_NOT_FOUND", "endpoint not found")
		return
	}
	lp := 0
	if req.ListenPort != nil {
		lp = *req.ListenPort
	}
	ok, errMsg := verifyBindingClaim(r.Context(), &binding, &node, req.ClaimToken, req.InboundTag, req.ListenAddr, lp, req.ConfigHash)
	now := time.Now().UTC()
	if !ok {
		_, _ = db.DB.NewUpdate().Model(&binding).
			Set("verification_status = ?", model.VerificationStatusRejected).
			Set("last_verify_error = ?", errMsg).
			Where("endpoint_id = ? AND agent_node_id = ?", req.EndpointID, agent.ID).Exec(r.Context())
		respondAgentErr(w, http.StatusBadRequest, "ERR_VERIFICATION_FAILED", errMsg)
		return
	}
	_, _ = db.DB.NewUpdate().Model(&binding).
		Set("verification_status = ?", model.VerificationStatusActive).
		Set("verified_at = ?", now).
		Set("verified_by = ?", agent.ID).
		Set("last_verify_error = NULL").
		Set("claim_token_hash = NULL").
		Set("last_sync_at = ?", now).
		Where("endpoint_id = ? AND agent_node_id = ?", req.EndpointID, agent.ID).Exec(r.Context())
	_, _ = db.DB.NewUpdate().Model((*model.Endpoint)(nil)).
		Set("verification_status = ?", model.EndpointVerificationVerified).
		Set("last_verified_at = ?", now).
		Where("id = ?", req.EndpointID).Exec(r.Context())
	RespondServiceJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success", "data": map[string]any{
		"endpoint_id": req.EndpointID, "verification_status": model.VerificationStatusActive, "verified_at": now,
	}})
}

func respondAgentErr(w http.ResponseWriter, status int, errCode, msg string) {
	RespondServiceJSON(w, status, map[string]any{
		"code":    status,
		"message": msg,
		"error":   errCode,
	})
}

// AgentReportConfig handles POST /api/agent/v1/config/report.
func AgentReportConfig(w http.ResponseWriter, r *http.Request) {
	agent := AgentNodeFromContext(r.Context())
	if agent == nil {
		respondAgentErr(w, http.StatusUnauthorized, "ERR_INVALID_TOKEN", "unauthorized")
		return
	}
	var req struct {
		Revision string `json:"revision"`
		Applied  bool   `json:"applied"`
		Error    string `json:"error"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondAgentErr(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "invalid JSON body")
		return
	}
	now := time.Now().UTC()
	upd := db.DB.NewUpdate().Model((*model.AgentNode)(nil)).Set("last_config_error = ?", strings.TrimSpace(req.Error)).Set("updated_at = ?", now)
	if req.Applied && strings.TrimSpace(req.Revision) != "" {
		upd = upd.Set("applied_config_revision = ?", strings.TrimSpace(req.Revision))
	}
	if _, err := upd.Where("id = ?", agent.ID).Exec(r.Context()); err != nil {
		respondAgentErr(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to record config report")
		return
	}
	RespondServiceJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success"})
}

// AgentReportCommandResult handles POST /api/agent/v1/commands/{id}/result.
func AgentReportCommandResult(w http.ResponseWriter, r *http.Request) {
	agent := AgentNodeFromContext(r.Context())
	if agent == nil {
		respondAgentErr(w, http.StatusUnauthorized, "ERR_INVALID_TOKEN", "unauthorized")
		return
	}
	cmdID := strings.TrimSpace(chi.URLParam(r, "id"))
	var req struct {
		Status string `json:"status"`
		Output string `json:"output"`
		Error  string `json:"error"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondAgentErr(w, http.StatusBadRequest, "ERR_BAD_REQUEST", "invalid JSON body")
		return
	}
	status := strings.TrimSpace(req.Status)
	if status != "succeeded" && status != "failed" {
		status = "succeeded"
		if strings.TrimSpace(req.Error) != "" {
			status = "failed"
		}
	}
	now := time.Now().UTC()
	res, err := db.DB.NewUpdate().Model((*model.AgentCommand)(nil)).Set("status = ?", status).Set("output = ?", req.Output).Set("error = ?", req.Error).Set("completed_at = ?", now).Where("id = ? AND agent_node_id = ?", cmdID, agent.ID).Exec(r.Context())
	if err != nil {
		respondAgentErr(w, http.StatusInternalServerError, "ERR_INTERNAL", "failed to update command")
		return
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		respondAgentErr(w, http.StatusNotFound, "ERR_NOT_FOUND", "command not found")
		return
	}
	RespondServiceJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success"})
}
