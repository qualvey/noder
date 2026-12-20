package handler

import (
	"context"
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
		r.Post("/", CreateCredential)
		r.Put("/{id}", UpdateCredential)
		r.Delete("/{id}", DeleteCredential)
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

// 商城来源 grant 的方案 A 锁定：external_ref 非空即 Mall 所有，Node 管理台的
// 通用写接口（PUT/DELETE access-grants、PUT credentials）不得修改；变更必须走
// Mall 管理后台（extend/quota/revoke 等服务契约）。服务契约、assign/deliver、
// 周期重置与流量上报走各自专用路径，不经过这里的通用更新入口。
func isMallManagedGrant(g *model.AccessGrant) bool {
	return g != nil && g.ExternalRef != nil && strings.TrimSpace(*g.ExternalRef) != ""
}

func credentialHasMallGrant(ctx context.Context, credentialID string) (bool, error) {
	var grants []*model.AccessGrant
	if err := db.DB.NewSelect().Model(&grants).Where("credential_id = ?", credentialID).Scan(ctx); err != nil {
		return false, err
	}
	for _, g := range grants {
		if isMallManagedGrant(g) {
			return true, nil
		}
	}
	return false, nil
}

func stringPtrDiffers(current, next *string) bool {
	if current == nil || next == nil {
		return (current == nil) != (next == nil)
	}
	return *current != *next
}

func timePtrChanged(current, next *time.Time, clear *bool) bool {
	if clear != nil && *clear {
		return current != nil
	}
	if next == nil {
		return false
	}
	if current == nil {
		return true
	}
	return !current.Equal(*next)
}

func mallGrantLockMessage(fields []string) string {
	if len(fields) == 0 {
		return "Mall-managed access grant is locked in Noder; modify it in the Mall admin backend"
	}
	return fmt.Sprintf("Mall-managed access grant is locked in Noder; modify it in the Mall admin backend (locked fields: %s)", strings.Join(fields, ", "))
}

func mallCredentialLockMessage(fields []string) string {
	if len(fields) == 0 {
		return "Mall-managed credential is locked in Noder; modify it in the Mall admin backend"
	}
	return fmt.Sprintf("Mall-managed credential is locked in Noder; modify it in the Mall admin backend (locked fields: %s)", strings.Join(fields, ", "))
}

// mallLockedGrantChanges 按语义比较请求与现值：全量回填但值未变的字段不算修改。
func mallLockedGrantChanges(grant *model.AccessGrant, req *AccessGrantUpdate) []string {
	var changed []string
	if req.Status != nil && *req.Status != grant.Status {
		changed = append(changed, "status")
	}
	if req.DisplayName != nil && stringPtrDiffers(grant.DisplayName, req.DisplayName) {
		changed = append(changed, "display_name")
	}
	if req.TagOverride != nil && stringPtrDiffers(grant.TagOverride, req.TagOverride) {
		changed = append(changed, "tag_override")
	}
	if req.IsURLTest != nil && *req.IsURLTest != grant.IsURLTest {
		changed = append(changed, "is_urltest")
	}
	if req.SortOrder != nil && *req.SortOrder != grant.SortOrder {
		changed = append(changed, "sort_order")
	}
	if req.Remark != nil && stringPtrDiffers(grant.Remark, req.Remark) {
		changed = append(changed, "remark")
	}
	if timePtrChanged(grant.StartsAt, req.StartsAt, req.ClearStartsAt) {
		changed = append(changed, "starts_at")
	}
	if timePtrChanged(grant.ExpiresAt, req.ExpiresAt, req.ClearExpiresAt) {
		changed = append(changed, "expires_at")
	}
	if timePtrChanged(grant.TrafficResetAt, req.TrafficResetAt, req.ClearTrafficResetAt) {
		changed = append(changed, "traffic_reset_at")
	}
	if req.CycleSeconds != nil && *req.CycleSeconds != grant.CycleSeconds {
		changed = append(changed, "cycle_seconds")
	}
	if req.CycleQuotaBytes != nil && *req.CycleQuotaBytes != grant.CycleQuotaBytes {
		changed = append(changed, "cycle_quota_bytes")
	}
	if req.TrafficQuotaBytes != nil && *req.TrafficQuotaBytes != grant.TrafficQuotaBytes {
		changed = append(changed, "traffic_quota_bytes")
	}
	if req.ResetTraffic != nil && *req.ResetTraffic {
		changed = append(changed, "reset_traffic")
	} else if req.TrafficUsedBytes != nil && *req.TrafficUsedBytes != grant.TrafficUsedBytes {
		changed = append(changed, "traffic_used_bytes")
	}
	if req.SpeedLimitMbps != nil && *req.SpeedLimitMbps != grant.SpeedLimitMbps {
		changed = append(changed, "speed_limit_mbps")
	}
	if req.ClientLimit != nil && *req.ClientLimit != grant.ClientLimit {
		changed = append(changed, "client_limit")
	}
	if req.PlanType != nil && stringPtrDiffers(grant.PlanType, req.PlanType) {
		changed = append(changed, "plan_type")
	}
	return changed
}

func normalizedOptionalString(v *string) *string {
	if v == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*v)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// mallLockedCredentialChanges 与 UpdateCredential 的归一化规则保持一致：
// 空字符串归一化为 nil 后再比较。
func mallLockedCredentialChanges(credential *model.Credential, req *CredentialUpdate) []string {
	var changed []string
	if req.Status != nil && *req.Status != credential.Status {
		changed = append(changed, "status")
	}
	if req.ExpiresAt != nil && (credential.ExpiresAt == nil || !credential.ExpiresAt.Equal(*req.ExpiresAt)) {
		changed = append(changed, "expires_at")
	}
	materialPresent := false
	if req.UUIDValue != nil {
		materialPresent = true
		if stringPtrDiffers(credential.UUIDValue, normalizedOptionalString(req.UUIDValue)) {
			changed = append(changed, "uuid_value")
		}
	}
	if req.Username != nil {
		materialPresent = true
		if stringPtrDiffers(credential.Username, normalizedOptionalString(req.Username)) {
			changed = append(changed, "username")
		}
	}
	if req.Password != nil {
		materialPresent = true
		if stringPtrDiffers(credential.PasswordCiphertext, normalizedOptionalString(req.Password)) {
			changed = append(changed, "password")
		}
	}
	// 同值回填材料会触发既有逻辑把 pending_binding 翻成 active，也视为修改。
	if len(changed) == 0 && materialPresent && credential.Status == model.CredentialStatusPendingBinding {
		changed = append(changed, "status")
	}
	return changed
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
	if hasMall, err := credentialHasMallGrant(r.Context(), credential.ID); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	} else if hasMall {
		if changed := mallLockedCredentialChanges(&credential, &req); len(changed) > 0 {
			RespondError(w, http.StatusConflict, mallCredentialLockMessage(changed))
			return
		}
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

// DeleteCredential 删除孤立凭证（已无任何 AccessGrant）。删除实例只删 grant 行、
// 不删凭证，删完最后一个实例后凭证会留作孤立卡片；本接口是它的清理入口。
// 仍有实例时拒绝（先走删除实例逐个删）；含商城 grant 时按方案 A 锁定 409。
func DeleteCredential(w http.ResponseWriter, r *http.Request) {
	credentialID := chi.URLParam(r, "id")
	var credential model.Credential
	if err := db.DB.NewSelect().Model(&credential).Where("id = ?", credentialID).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "Credential not found")
		return
	}
	var grants []*model.AccessGrant
	if err := db.DB.NewSelect().Model(&grants).Where("credential_id = ?", credential.ID).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, g := range grants {
		if isMallManagedGrant(g) {
			RespondError(w, http.StatusConflict, mallCredentialLockMessage(nil))
			return
		}
	}
	if len(grants) > 0 {
		RespondError(w, http.StatusConflict, "Credential still has access grants; delete instances first")
		return
	}

	tx, err := db.DB.BeginTx(r.Context(), nil)
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.NewDelete().Model((*model.CredentialDeployment)(nil)).
		Where("credential_id = ?", credential.ID).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	res, err := tx.NewDelete().Model((*model.Credential)(nil)).Where("id = ?", credential.ID).Exec(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		RespondError(w, http.StatusNotFound, "Credential not found")
		return
	}
	if err := tx.Commit(); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, map[string]string{"message": "Credential deleted"})
}

// CredentialCreateInput 独立创建凭证入参（P2-A）：无入口机、无 grant，
// 建出 pending_binding 孤立凭证，后续经 credential_mode=existing 绑定接入点。
// Email 为部署邮箱（派生邮箱）：可手输（含 @，非 socks 时同时作为 username，
// 部署期 credentialEmail 优先采用），留空自动生成 c_<credential_id>@manual。
// 手输邮箱无自动派生的全局唯一保证，故服务端做全局唯一校验，重复 409。
type CredentialCreateInput struct {
	UserID    int64   `json:"user_id"`
	Scheme    string  `json:"scheme"`
	Email     *string `json:"email"`
	UUIDValue *string `json:"uuid_value"`
	Username  *string `json:"username"`
	Password  *string `json:"password"`
}

func CreateCredential(w http.ResponseWriter, r *http.Request) {
	var req CredentialCreateInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if req.UserID <= 0 {
		RespondError(w, http.StatusBadRequest, "user_id is required")
		return
	}
	scheme := strings.ToLower(strings.TrimSpace(req.Scheme))
	if scheme != "vless" && scheme != "tuic" && scheme != "socks" {
		RespondError(w, http.StatusBadRequest, "invalid scheme: expected vless, tuic or socks")
		return
	}
	var owner model.User
	if err := db.DB.NewSelect().Model(&owner).Where("id = ?", req.UserID).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "User not found")
		return
	}
	isSocks := scheme == "socks"
	isTuic := scheme == "tuic"

	credID := uuid.NewString()
	email := ""
	if req.Email != nil {
		email = strings.TrimSpace(*req.Email)
	}
	if email != "" {
		local, domain, ok := strings.Cut(email, "@")
		if !ok || local == "" || domain == "" || strings.Contains(domain, "@") {
			RespondError(w, http.StatusBadRequest, "invalid email: must be in form name@domain")
			return
		}
		if n, err := db.DB.NewSelect().Model((*model.Credential)(nil)).
			Where("username = ? OR display_name = ?", email, email).Count(r.Context()); err == nil && n > 0 {
			RespondError(w, http.StatusConflict, "email already in use by another credential")
			return
		}
	} else {
		// 无入口机场景的自动派生：后缀 manual 只保证全局唯一（credID 唯一），
		// 不参与出口路由匹配；手输邮箱时由运营者自选后缀并承担其语义。
		email = fmt.Sprintf("c_%s@manual", credID)
	}

	uuidVal := uuid.NewString()
	if req.UUIDValue != nil && strings.TrimSpace(*req.UUIDValue) != "" {
		trimmed := strings.TrimSpace(*req.UUIDValue)
		if _, err := uuid.Parse(trimmed); err != nil {
			RespondError(w, http.StatusBadRequest, "invalid uuid_value: must be a UUID")
			return
		}
		uuidVal = trimmed
	}
	username := email
	if isSocks {
		username = fmt.Sprintf("u%d_%s", req.UserID, strings.ReplaceAll(credID[:8], "-", ""))
		if req.Username != nil && strings.TrimSpace(*req.Username) != "" {
			username = strings.TrimSpace(*req.Username)
		}
	}
	var password *string
	if isSocks || isTuic {
		pwd := "pwd_" + randomHex(12)
		if req.Password != nil && strings.TrimSpace(*req.Password) != "" {
			pwd = strings.TrimSpace(*req.Password)
		}
		password = &pwd
	} else if req.Password != nil && strings.TrimSpace(*req.Password) != "" {
		pwd := strings.TrimSpace(*req.Password)
		password = &pwd
	}
	isDefault := false
	if n, err := db.DB.NewSelect().Model((*model.Credential)(nil)).Where("user_id = ?", req.UserID).Count(r.Context()); err == nil && n == 0 {
		isDefault = true
	}
	cred := &model.Credential{
		ID:                 credID,
		UserID:             req.UserID,
		Scheme:             scheme,
		DisplayName:        &email,
		Username:           &username,
		UUIDValue:          &uuidVal,
		PasswordCiphertext: password,
		SecretConfig:       "{}",
		Status:             model.CredentialStatusPendingBinding,
		IsDefault:          isDefault,
	}
	if _, err := db.DB.NewInsert().Model(cred).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, fmt.Sprintf("create credential: %v", err))
		return
	}
	RespondJSON(w, http.StatusCreated, cred)
}

type AccessGrantInput struct {
	UserID       int64  `json:"user_id"`
	EndpointID   int64  `json:"endpoint_id"`
	CredentialID string `json:"credential_id"`
	// CredentialMode: "existing"（默认，复用 credential_id 的凭证）或 "new"
	//（原子新建凭证并绑定，手工开户用；字段 uuid_value/username/password 可选，
	// 缺省按端点协议自动生成，规则与商城 provision 一致）。
	CredentialMode    *string        `json:"credential_mode"`
	UUIDValue         *string        `json:"uuid_value"`
	Username          *string        `json:"username"`
	Password          *string        `json:"password"`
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

// expectedSchemeForProtocol 与 buildManualCredential / 商城 provision 的 scheme
// 派生规则保持一致：socks5/socks→socks、tuic→tuic、其余（vless/anytls）→vless。
func expectedSchemeForProtocol(protocol string) string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "socks5", "socks":
		return "socks"
	case "tuic":
		return "tuic"
	default:
		return "vless"
	}
}

// credentialSchemeCompatible 判断已存凭证的 scheme 能否绑到目标协议入口机
// （P1-B3）：按 R8 材料映射校验协议兼容。anytls 入口机由 provision 建出的是
// vless scheme 凭证，故同时接受 vless 与 anytls 两种 scheme；未知协议或空
// scheme 不拦截（无从判断），仅靠其余材料校验兜底。
func credentialSchemeCompatible(scheme, protocol string) bool {
	s := strings.ToLower(strings.TrimSpace(scheme))
	if s == "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "socks5", "socks":
		return s == "socks"
	case "tuic":
		return s == "tuic"
	case "vless":
		return s == "vless"
	case "anytls":
		return s == "vless" || s == "anytls"
	default:
		return true
	}
}

// buildManualCredential 按端点协议生成手工开通的新凭证，规则与商城 provision
// 一致：vless=UUID（可指定）、tuic=UUID+密码、socks=用户名+密码；调用方显式
// 传入的 uuid_value/username/password 优先，缺省自动生成。邮箱派生沿用
// c_<credential_id>@<endpoint_code|tag>，保证 Agent 部署与计量键唯一。
func buildManualCredential(ctx context.Context, userID int64, endpoint *model.Endpoint, req *AccessGrantInput) (*model.Credential, error) {
	credID := uuid.NewString()
	proto := strings.ToLower(strings.TrimSpace(endpoint.Protocol))
	isSocks := proto == "socks5" || proto == "socks"
	isTuic := proto == "tuic"
	scheme := "vless"
	if isSocks {
		scheme = "socks"
	} else if isTuic {
		scheme = "tuic"
	}
	suffix := strVal(endpoint.EndpointCode)
	if suffix == "" {
		suffix = strings.TrimSpace(endpoint.Tag)
	}
	if suffix == "" {
		suffix = fmt.Sprintf("%d", endpoint.ID)
	}
	email := fmt.Sprintf("c_%s@%s", credID, suffix)

	uuidVal := uuid.NewString()
	if req.UUIDValue != nil && strings.TrimSpace(*req.UUIDValue) != "" {
		trimmed := strings.TrimSpace(*req.UUIDValue)
		if _, err := uuid.Parse(trimmed); err != nil {
			return nil, fmt.Errorf("invalid uuid_value: must be a UUID")
		}
		uuidVal = trimmed
	}
	username := email
	if isSocks {
		username = fmt.Sprintf("u%d_%s", userID, strings.ReplaceAll(credID[:8], "-", ""))
		if req.Username != nil && strings.TrimSpace(*req.Username) != "" {
			username = strings.TrimSpace(*req.Username)
		}
	} else if req.Username != nil && strings.TrimSpace(*req.Username) != "" {
		username = strings.TrimSpace(*req.Username)
	}
	var password *string
	if isSocks || isTuic {
		pwd := "pwd_" + randomHex(12)
		if req.Password != nil && strings.TrimSpace(*req.Password) != "" {
			pwd = strings.TrimSpace(*req.Password)
		}
		password = &pwd
	} else if req.Password != nil && strings.TrimSpace(*req.Password) != "" {
		pwd := strings.TrimSpace(*req.Password)
		password = &pwd
	}
	isDefault := false
	if n, err := db.DB.NewSelect().Model((*model.Credential)(nil)).Where("user_id = ?", userID).Count(ctx); err == nil && n == 0 {
		isDefault = true
	}
	return &model.Credential{
		ID:                 credID,
		UserID:             userID,
		Scheme:             scheme,
		DisplayName:        &email,
		Username:           &username,
		UUIDValue:          &uuidVal,
		PasswordCiphertext: password,
		SecretConfig:       "{}",
		Status:             model.CredentialStatusPendingBinding,
		IsDefault:          isDefault,
	}, nil
}

func CreateAccessGrant(w http.ResponseWriter, r *http.Request) {
	var req AccessGrantInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if req.UserID <= 0 || req.EndpointID <= 0 {
		RespondError(w, http.StatusBadRequest, "user_id, endpoint_id and credential_id are required")
		return
	}
	mode := "existing"
	if req.CredentialMode != nil && strings.TrimSpace(*req.CredentialMode) != "" {
		mode = strings.ToLower(strings.TrimSpace(*req.CredentialMode))
	}
	if mode != "existing" && mode != "new" {
		RespondError(w, http.StatusBadRequest, "invalid credential_mode")
		return
	}
	newMode := mode == "new"
	if newMode && strings.TrimSpace(req.CredentialID) != "" {
		RespondError(w, http.StatusBadRequest, "credential_mode=new must not include credential_id")
		return
	}
	if !newMode && strings.TrimSpace(req.CredentialID) == "" {
		RespondError(w, http.StatusBadRequest, "user_id, endpoint_id and credential_id are required")
		return
	}

	var endpoint model.Endpoint
	if err := db.DB.NewSelect().Model(&endpoint).Where("id = ?", req.EndpointID).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "Endpoint not found")
		return
	}

	var credential model.Credential
	if newMode {
		// 原子手工开户：先校验用户存在，凭证在 grant 入库前创建、失败回滚，
		// 与商城 provision 的建凭证规则同源（scheme/邮箱派生/自动生成材料）。
		var owner model.User
		if err := db.DB.NewSelect().Model(&owner).Where("id = ?", req.UserID).Scan(r.Context()); err != nil {
			RespondError(w, http.StatusNotFound, "User not found")
			return
		}
		built, err := buildManualCredential(r.Context(), req.UserID, &endpoint, &req)
		if err != nil {
			RespondError(w, http.StatusBadRequest, err.Error())
			return
		}
		credential = *built
	} else {
		if err := db.DB.NewSelect().Model(&credential).Where("id = ?", req.CredentialID).Scan(r.Context()); err != nil {
			RespondError(w, http.StatusNotFound, "Credential not found")
			return
		}
		if credential.UserID != req.UserID {
			RespondError(w, http.StatusBadRequest, "credential does not belong to user")
			return
		}
		if !credentialSchemeCompatible(credential.Scheme, endpoint.Protocol) {
			RespondError(w, http.StatusBadRequest, fmt.Sprintf("credential scheme %q is incompatible with endpoint protocol %q: expected scheme %q", strings.ToLower(strings.TrimSpace(credential.Scheme)), strings.ToLower(strings.TrimSpace(endpoint.Protocol)), expectedSchemeForProtocol(endpoint.Protocol)))
			return
		}
		if strings.EqualFold(strings.TrimSpace(endpoint.Protocol), "tuic") &&
			(credential.PasswordCiphertext == nil || strings.TrimSpace(*credential.PasswordCiphertext) == "") {
			RespondError(w, http.StatusBadRequest, "TUIC credential requires a password")
			return
		}
		// 方案 A：含商城 grant 的 credential 已锁定，不再向其 existing 模式绑新实例；
		// 手工开通请用 credential_mode=new 建独立凭证（材料与生命周期互不牵连）。
		if hasMall, err := credentialHasMallGrant(r.Context(), credential.ID); err != nil {
			RespondError(w, http.StatusInternalServerError, err.Error())
			return
		} else if hasMall {
			RespondError(w, http.StatusConflict, "credential contains Mall-managed grants and is locked in Noder; create a separate credential with credential_mode=new or modify it in the Mall admin backend")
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
	if newMode && req.OverrideConfig == nil {
		// 与商城 provision 同源：手工新建订阅同样持有按订阅 subToken。
		override = `{"subToken":"` + newSubToken() + `"}`
	}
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
	if newMode {
		if _, err := db.DB.NewInsert().Model(&credential).Exec(r.Context()); err != nil {
			RespondError(w, http.StatusInternalServerError, fmt.Sprintf("create credential: %v", err))
			return
		}
	}
	if _, err := db.DB.NewInsert().Model(grant).Exec(r.Context()); err != nil {
		if newMode {
			// 原子开户：grant 落库失败回滚刚建的凭证，避免幽灵凭证。
			_, _ = db.DB.NewDelete().Model((*model.Credential)(nil)).Where("id = ?", credential.ID).Exec(r.Context())
		}
		RespondError(w, http.StatusInternalServerError, fmt.Sprintf("create access grant: %v", err))
		return
	}
	if credential.Status == model.CredentialStatusPendingBinding && grant.Status == model.AccessGrantStatusActive {
		_, _ = db.DB.NewUpdate().Model(&credential).Set("status = ?", model.CredentialStatusActive).WherePK().Exec(r.Context())
	}
	// 手工开通同样要下发期望部署：socks 直连/免 Agent 端点读 grant 即生效，
	// 其余端点经 Agent 部署。手工路径不入队商城 delivered webhook（无订单）。
	proto := strings.ToLower(strings.TrimSpace(endpoint.Protocol))
	if grant.Status == model.AccessGrantStatusActive && proto != "socks5" && proto != "socks" && !endpoint.IsAgentless {
		createDesiredDeployments(r.Context(), credential.ID, endpoint.ID, model.CredentialStatusActive)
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
	if isMallManagedGrant(&grant) {
		if changed := mallLockedGrantChanges(&grant, &req); len(changed) > 0 {
			RespondError(w, http.StatusConflict, mallGrantLockMessage(changed))
			return
		}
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
	if isMallManagedGrant(&grant) {
		RespondError(w, http.StatusConflict, mallGrantLockMessage(nil))
		return
	}
	if _, err := db.DB.NewDelete().Model(&grant).WherePK().Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, map[string]string{"message": "AccessGrant deleted"})
}
