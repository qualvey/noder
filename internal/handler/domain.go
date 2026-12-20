package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"noder/internal/db"
	"noder/internal/model"
)

// RegisterDomainRoutes exposes the canonical resource-boundary API for
// credentials and access grants.
func RegisterDomainRoutes(r chi.Router) {
	r.Route("/api/credentials", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Get("/", ListCredentials)
		r.Put("/{id}", UpdateCredential)
	})
	r.Route("/api/access-grants", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Post("/", CreateAccessGrant)
		r.Get("/", ListAccessGrants)
		r.Put("/{id}", UpdateAccessGrant)
		r.Delete("/{id}", DeleteAccessGrant)
	})
}

func ListCredentials(w http.ResponseWriter, r *http.Request) {
	query := db.DB.NewSelect().Model((*model.Credential)(nil)).Order("id ASC")
	if raw := strings.TrimSpace(r.URL.Query().Get("user_id")); raw != "" {
		userID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			RespondError(w, http.StatusBadRequest, "invalid user_id")
			return
		}
		query = query.Where("user_id = ?", userID)
	}
	var credentials []*model.Credential
	if err := query.Scan(r.Context(), &credentials); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if credentials == nil {
		credentials = []*model.Credential{}
	}
	RespondJSON(w, http.StatusOK, credentials)
}

type CredentialUpdate struct {
	Status    *string    `json:"status"`
	ExpiresAt *time.Time `json:"expires_at"`
	UUIDValue *string    `json:"uuid_value"`
	Username  *string    `json:"username"`
	Password  *string    `json:"password"`
}

func UpdateCredential(w http.ResponseWriter, r *http.Request) {
	credentialID := chi.URLParam(r, "id")
	var credential model.Credential
	if err := db.DB.NewSelect().Model(&credential).Where("id = ?", credentialID).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "Credential not found")
		return
	}
	var req CredentialUpdate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	materialChange := req.UUIDValue != nil || req.Username != nil || req.Password != nil
	if materialChange && req.Status != nil && *req.Status == model.CredentialStatusRevoked {
		RespondError(w, http.StatusConflict, "cannot rotate credential material and revoke in one call: restore status first")
		return
	}
	if materialChange && credential.Status == model.CredentialStatusRevoked {
		RespondError(w, http.StatusConflict, "credential is revoked: restore status before rotating material")
		return
	}
	if materialChange {
		var grants []*model.AccessGrant
		_ = db.DB.NewSelect().Model(&grants).Where("credential_id = ?", credential.ID).Scan(r.Context())
		endpointIDs := make([]int64, 0, len(grants))
		seenEp := make(map[int64]bool)
		for _, g := range grants {
			if g == nil || g.EndpointID <= 0 || seenEp[g.EndpointID] {
				continue
			}
			seenEp[g.EndpointID] = true
			endpointIDs = append(endpointIDs, g.EndpointID)
		}
		needUUID := false
		needPassword := false
		needUsername := false
		scheme := strings.ToLower(strings.TrimSpace(credential.Scheme))
		if scheme == "vless" || scheme == "tuic" {
			needUUID = true
		}
		if scheme == "tuic" {
			needPassword = true
		}
		if scheme == "socks" {
			needUsername = true
			needPassword = true
		}
		if len(endpointIDs) > 0 {
			var endpoints []*model.Endpoint
			_ = db.DB.NewSelect().Model(&endpoints).Where("id IN (?)", bun.In(endpointIDs)).Scan(r.Context())
			for _, ep := range endpoints {
				if ep == nil {
					continue
				}
				proto := strings.ToLower(strings.TrimSpace(ep.Protocol))
				if proto == "vless" || proto == "tuic" {
					needUUID = true
				}
				if proto == "tuic" {
					needPassword = true
				}
				if proto == "socks5" || proto == "socks" {
					needUsername = true
					needPassword = true
				}
			}
		}
		newUUID := credential.UUIDValue
		if req.UUIDValue != nil {
			if trimmed := strings.TrimSpace(*req.UUIDValue); trimmed == "" {
				newUUID = nil
			} else {
				if _, err := uuid.Parse(trimmed); err != nil {
					RespondError(w, http.StatusBadRequest, "invalid uuid_value: must be a UUID")
					return
				}
				newUUID = &trimmed
			}
		}
		newUsername := credential.Username
		if req.Username != nil {
			if trimmed := strings.TrimSpace(*req.Username); trimmed == "" {
				newUsername = nil
			} else {
				newUsername = &trimmed
			}
		}
		newPassword := credential.PasswordCiphertext
		if req.Password != nil {
			if trimmed := strings.TrimSpace(*req.Password); trimmed == "" {
				newPassword = nil
			} else {
				newPassword = &trimmed
			}
		}
		if needUUID && (newUUID == nil || strings.TrimSpace(*newUUID) == "") {
			RespondError(w, http.StatusBadRequest, "uuid_value is required for vless/tuic credential")
			return
		}
		if needPassword && (newPassword == nil || strings.TrimSpace(*newPassword) == "") {
			RespondError(w, http.StatusBadRequest, "password is required for tuic/socks credential")
			return
		}
		if needUsername && (newUsername == nil || strings.TrimSpace(*newUsername) == "") {
			RespondError(w, http.StatusBadRequest, "username is required for socks credential")
			return
		}
		credential.UUIDValue = newUUID
		credential.Username = newUsername
		credential.PasswordCiphertext = newPassword
		if credential.Status == model.CredentialStatusPendingBinding {
			credential.Status = model.CredentialStatusActive
		}
	}
	if req.Status != nil {
		switch *req.Status {
		case model.CredentialStatusPendingBinding, model.CredentialStatusActive, model.CredentialStatusDisabled, model.CredentialStatusRevoked:
			credential.Status = *req.Status
		default:
			RespondError(w, http.StatusBadRequest, "invalid credential status")
			return
		}
	}
	if req.ExpiresAt != nil {
		credential.ExpiresAt = req.ExpiresAt
	}
	if credential.Status == model.CredentialStatusRevoked {
		if err := db.RevokeCredential(r.Context(), credential.ID); err != nil {
			RespondError(w, http.StatusInternalServerError, err.Error())
			return
		}
		_ = db.DB.NewSelect().Model(&credential).Where("id = ?", credential.ID).Scan(r.Context())
	} else if _, err := db.DB.NewUpdate().Model(&credential).WherePK().Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if materialChange && credential.Status != model.CredentialStatusRevoked {
		var grants []*model.AccessGrant
		_ = db.DB.NewSelect().Model(&grants).Where("credential_id = ?", credential.ID).Scan(r.Context())
		grantIDs := make([]string, 0, len(grants))
		epSet := make(map[int64]bool)
		var epIDs []int64
		for _, g := range grants {
			if g == nil {
				continue
			}
			grantIDs = append(grantIDs, g.ID)
			if g.EndpointID > 0 && !epSet[g.EndpointID] {
				epSet[g.EndpointID] = true
				epIDs = append(epIDs, g.EndpointID)
			}
		}
		if len(epIDs) > 0 {
			var endpoints []*model.Endpoint
			_ = db.DB.NewSelect().Model(&endpoints).Where("id IN (?)", bun.In(epIDs)).Scan(r.Context())
			epByID := make(map[int64]*model.Endpoint, len(endpoints))
			for _, ep := range endpoints {
				if ep != nil {
					epByID[ep.ID] = ep
				}
			}
			desired := model.CredentialStatusActive
			if credential.Status == model.CredentialStatusDisabled {
				desired = model.CredentialStatusDisabled
			}
			for _, epID := range epIDs {
				if ep := epByID[epID]; ep != nil {
					if strings.EqualFold(strings.TrimSpace(ep.Protocol), "socks5") || ep.IsAgentless {
						continue
					}
				}
				createDesiredDeployments(r.Context(), credential.ID, epID, desired)
			}
		}
		raw, _ := json.Marshal(credential)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		out["affected_grant_ids"] = grantIDs
		out["affected_endpoint_ids"] = epIDs
		if out["affected_grant_ids"] == nil {
			out["affected_grant_ids"] = []string{}
		}
		if out["affected_endpoint_ids"] == nil {
			out["affected_endpoint_ids"] = []int64{}
		}
		RespondJSON(w, http.StatusOK, out)
		return
	}
	RespondJSON(w, http.StatusOK, credential)
}

type AccessGrantInput struct {
	UserID            int64          `json:"user_id"`
	EndpointID        int64          `json:"endpoint_id"`
	CredentialID      string         `json:"credential_id"`
	DisplayName       *string        `json:"display_name"`
	TagOverride       *string        `json:"tag_override"`
	Status            *string        `json:"status"`
	IsURLTest         *bool          `json:"is_urltest"`
	SortOrder         *int           `json:"sort_order"`
	OverrideConfig    map[string]any `json:"override_config"`
	Remark            *string        `json:"remark"`
	StartsAt          *time.Time     `json:"starts_at"`
	ExpiresAt         *time.Time     `json:"expires_at"`
	TrafficResetAt    *time.Time     `json:"traffic_reset_at"`
	CycleSeconds      *int64         `json:"cycle_seconds"`
	CycleQuotaBytes   *int64         `json:"cycle_quota_bytes"`
	TrafficQuotaBytes *int64         `json:"traffic_quota_bytes"`
	SpeedLimitMbps    *int64         `json:"speed_limit_mbps"`
	ClientLimit       *int64         `json:"client_limit"`
	PlanType          *string        `json:"plan_type"`
}

func CreateAccessGrant(w http.ResponseWriter, r *http.Request) {
	var req AccessGrantInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if req.UserID <= 0 || req.EndpointID <= 0 || strings.TrimSpace(req.CredentialID) == "" {
		RespondError(w, http.StatusBadRequest, "user_id, endpoint_id and credential_id are required")
		return
	}

	var credential model.Credential
	if err := db.DB.NewSelect().Model(&credential).Where("id = ?", req.CredentialID).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "Credential not found")
		return
	}
	if credential.UserID != req.UserID {
		RespondError(w, http.StatusBadRequest, "credential does not belong to user")
		return
	}
	var endpoint model.Endpoint
	if err := db.DB.NewSelect().Model(&endpoint).Where("id = ?", req.EndpointID).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "Endpoint not found")
		return
	}
	if strings.EqualFold(strings.TrimSpace(endpoint.Protocol), "tuic") &&
		(credential.PasswordCiphertext == nil || strings.TrimSpace(*credential.PasswordCiphertext) == "") {
		RespondError(w, http.StatusBadRequest, "TUIC credential requires a password")
		return
	}

	// Core invariant: reject duplicate active/pending grant for the same (endpoint_id, credential_id).
	var existing model.AccessGrant
	if err := db.DB.NewSelect().Model(&existing).
		Where("endpoint_id = ? AND credential_id = ? AND status IN ('pending', 'active')", req.EndpointID, req.CredentialID).
		Scan(r.Context()); err == nil {
		RespondError(w, http.StatusConflict, "an active or pending access grant already exists for this (endpoint_id, credential_id); create a new credential for another instance on the same endpoint")
		return
	}

	status := model.AccessGrantStatusActive
	if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
		switch strings.TrimSpace(*req.Status) {
		case model.AccessGrantStatusActive, model.AccessGrantStatusPending:
			status = strings.TrimSpace(*req.Status)
		default:
			RespondError(w, http.StatusBadRequest, "invalid access grant status")
			return
		}
	}
	if req.CycleSeconds != nil && *req.CycleSeconds < 0 {
		RespondError(w, http.StatusBadRequest, "cycle_seconds must be >= 0")
		return
	}
	if req.CycleQuotaBytes != nil && *req.CycleQuotaBytes < 0 {
		RespondError(w, http.StatusBadRequest, "cycle_quota_bytes must be >= 0")
		return
	}
	if req.TrafficQuotaBytes != nil && *req.TrafficQuotaBytes < 0 {
		RespondError(w, http.StatusBadRequest, "traffic_quota_bytes must be >= 0")
		return
	}
	if req.SpeedLimitMbps != nil && *req.SpeedLimitMbps < 0 {
		RespondError(w, http.StatusBadRequest, "speed_limit_mbps must be >= 0")
		return
	}
	if req.ClientLimit != nil && *req.ClientLimit < 0 {
		RespondError(w, http.StatusBadRequest, "client_limit must be >= 0")
		return
	}
	isURLTest := true
	if req.IsURLTest != nil {
		isURLTest = *req.IsURLTest
	}
	sortOrder := 0
	if req.SortOrder != nil {
		sortOrder = *req.SortOrder
	}
	override := "{}"
	if req.OverrideConfig != nil {
		data, err := json.Marshal(req.OverrideConfig)
		if err != nil {
			RespondError(w, http.StatusBadRequest, "override_config must be valid JSON")
			return
		}
		override = string(data)
	}
	grant := &model.AccessGrant{
		ID:             uuid.NewString(),
		UserID:         req.UserID,
		EndpointID:     req.EndpointID,
		CredentialID:   credential.ID,
		DisplayName:    req.DisplayName,
		TagOverride:    req.TagOverride,
		Status:         status,
		IsURLTest:      isURLTest,
		SortOrder:      sortOrder,
		OverrideConfig: override,
		Remark:         req.Remark,
		StartsAt:       req.StartsAt,
		ExpiresAt:      req.ExpiresAt,
		TrafficResetAt: req.TrafficResetAt,
		PlanType:       req.PlanType,
	}
	if req.CycleSeconds != nil {
		grant.CycleSeconds = *req.CycleSeconds
	}
	if req.CycleQuotaBytes != nil {
		grant.CycleQuotaBytes = *req.CycleQuotaBytes
	}
	if req.TrafficQuotaBytes != nil {
		grant.TrafficQuotaBytes = *req.TrafficQuotaBytes
	}
	if req.SpeedLimitMbps != nil {
		grant.SpeedLimitMbps = *req.SpeedLimitMbps
	}
	if req.ClientLimit != nil {
		grant.ClientLimit = *req.ClientLimit
	}
	if _, err := db.DB.NewInsert().Model(grant).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, fmt.Sprintf("create access grant: %v", err))
		return
	}
	if credential.Status == model.CredentialStatusPendingBinding {
		_, _ = db.DB.NewUpdate().Model(&credential).Set("status = ?", model.CredentialStatusActive).WherePK().Exec(r.Context())
	}
	RespondJSON(w, http.StatusOK, grant)
}

func ListAccessGrants(w http.ResponseWriter, r *http.Request) {
	query := db.DB.NewSelect().Model((*model.AccessGrant)(nil)).Order("id ASC")
	if raw := strings.TrimSpace(r.URL.Query().Get("user_id")); raw != "" {
		userID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			RespondError(w, http.StatusBadRequest, "invalid user_id")
			return
		}
		query = query.Where("user_id = ?", userID)
	}
	var grants []*model.AccessGrant
	if err := query.Scan(r.Context(), &grants); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if grants == nil {
		grants = []*model.AccessGrant{}
	}
	RespondJSON(w, http.StatusOK, grants)
}

type AccessGrantUpdate struct {
	Status              *string    `json:"status"`
	DisplayName         *string    `json:"display_name"`
	TagOverride         *string    `json:"tag_override"`
	IsURLTest           *bool      `json:"is_urltest"`
	SortOrder           *int       `json:"sort_order"`
	Remark              *string    `json:"remark"`
	StartsAt            *time.Time `json:"starts_at"`
	ClearStartsAt       *bool      `json:"clear_starts_at"`
	ExpiresAt           *time.Time `json:"expires_at"`
	ClearExpiresAt      *bool      `json:"clear_expires_at"`
	TrafficResetAt      *time.Time `json:"traffic_reset_at"`
	ClearTrafficResetAt *bool      `json:"clear_traffic_reset_at"`
	CycleSeconds        *int64     `json:"cycle_seconds"`
	CycleQuotaBytes     *int64     `json:"cycle_quota_bytes"`
	TrafficQuotaBytes   *int64     `json:"traffic_quota_bytes"`
	TrafficUsedBytes    *int64     `json:"traffic_used_bytes"`
	ResetTraffic        *bool      `json:"reset_traffic"`
	SpeedLimitMbps      *int64     `json:"speed_limit_mbps"`
	ClientLimit         *int64     `json:"client_limit"`
	PlanType            *string    `json:"plan_type"`
}

func UpdateAccessGrant(w http.ResponseWriter, r *http.Request) {
	var grant model.AccessGrant
	if err := db.DB.NewSelect().Model(&grant).Where("id = ?", chi.URLParam(r, "id")).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "AccessGrant not found")
		return
	}
	var req AccessGrantUpdate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	prevStatus := grant.Status
	if req.Status != nil {
		switch *req.Status {
		case model.AccessGrantStatusActive, model.AccessGrantStatusPending, model.AccessGrantStatusPendingProcurement, model.AccessGrantStatusRevoked:
			grant.Status = *req.Status
		default:
			RespondError(w, http.StatusBadRequest, "invalid access grant status")
			return
		}
	}
	if req.DisplayName != nil {
		grant.DisplayName = req.DisplayName
	}
	if req.TagOverride != nil {
		grant.TagOverride = req.TagOverride
	}
	if req.IsURLTest != nil {
		grant.IsURLTest = *req.IsURLTest
	}
	if req.SortOrder != nil {
		grant.SortOrder = *req.SortOrder
	}
	if req.Remark != nil {
		grant.Remark = req.Remark
	}
	if req.ClearStartsAt != nil && *req.ClearStartsAt {
		grant.StartsAt = nil
	} else if req.StartsAt != nil {
		grant.StartsAt = req.StartsAt
	}
	if req.ClearExpiresAt != nil && *req.ClearExpiresAt {
		grant.ExpiresAt = nil
	} else if req.ExpiresAt != nil {
		grant.ExpiresAt = req.ExpiresAt
	}
	if req.ClearTrafficResetAt != nil && *req.ClearTrafficResetAt {
		grant.TrafficResetAt = nil
	} else if req.TrafficResetAt != nil {
		grant.TrafficResetAt = req.TrafficResetAt
	}
	if req.CycleSeconds != nil {
		if *req.CycleSeconds < 0 {
			RespondError(w, http.StatusBadRequest, "cycle_seconds must be >= 0")
			return
		}
		grant.CycleSeconds = *req.CycleSeconds
	}
	if req.CycleQuotaBytes != nil {
		if *req.CycleQuotaBytes < 0 {
			RespondError(w, http.StatusBadRequest, "cycle_quota_bytes must be >= 0")
			return
		}
		grant.CycleQuotaBytes = *req.CycleQuotaBytes
	}
	if req.TrafficQuotaBytes != nil {
		if *req.TrafficQuotaBytes < 0 {
			RespondError(w, http.StatusBadRequest, "traffic_quota_bytes must be >= 0")
			return
		}
		grant.TrafficQuotaBytes = *req.TrafficQuotaBytes
	}
	now := time.Now().UTC()
	if req.ResetTraffic != nil && *req.ResetTraffic {
		grant.TrafficUsedBytes = 0
		grant.TrafficUpdatedAt = &now
	} else if req.TrafficUsedBytes != nil {
		if *req.TrafficUsedBytes < 0 {
			RespondError(w, http.StatusBadRequest, "traffic_used_bytes must be >= 0")
			return
		}
		grant.TrafficUsedBytes = *req.TrafficUsedBytes
		grant.TrafficUpdatedAt = &now
	}
	if req.SpeedLimitMbps != nil {
		if *req.SpeedLimitMbps < 0 {
			RespondError(w, http.StatusBadRequest, "speed_limit_mbps must be >= 0")
			return
		}
		grant.SpeedLimitMbps = *req.SpeedLimitMbps
	}
	if req.ClientLimit != nil {
		if *req.ClientLimit < 0 {
			RespondError(w, http.StatusBadRequest, "client_limit must be >= 0")
			return
		}
		grant.ClientLimit = *req.ClientLimit
	}
	if req.PlanType != nil {
		grant.PlanType = req.PlanType
	}
	grant.UpdatedAt = now
	if _, err := db.DB.NewUpdate().Model(&grant).WherePK().Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Sync Agent desired state when status toggles between active and revoked on a real endpoint.
	if prevStatus != grant.Status && grant.EndpointID > 0 {
		var ep model.Endpoint
		if err := db.DB.NewSelect().Model(&ep).Where("id = ?", grant.EndpointID).Scan(r.Context()); err == nil {
			if !strings.EqualFold(strings.TrimSpace(ep.Protocol), "socks5") && !ep.IsAgentless {
				if grant.Status == model.AccessGrantStatusRevoked {
					createDesiredDeployments(r.Context(), grant.CredentialID, grant.EndpointID, model.CredentialStatusRevoked)
				} else if grant.Status == model.AccessGrantStatusActive {
					createDesiredDeployments(r.Context(), grant.CredentialID, grant.EndpointID, model.CredentialStatusActive)
				}
			}
		}
	}
	RespondJSON(w, http.StatusOK, grant)
}

func DeleteAccessGrant(w http.ResponseWriter, r *http.Request) {
	var grant model.AccessGrant
	if err := db.DB.NewSelect().Model(&grant).Where("id = ?", chi.URLParam(r, "id")).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "AccessGrant not found")
		return
	}
	if _, err := db.DB.NewDelete().Model(&grant).WherePK().Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, map[string]string{"message": "AccessGrant deleted"})
}
