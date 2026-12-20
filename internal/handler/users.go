package handler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"golang.org/x/crypto/bcrypt"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/jsonutil"
	"noder/internal/model"
)

func RegisterUserRoutes(r chi.Router) {
	r.Route("/api/users", func(r chi.Router) {
		r.Post("/", CreateUser)
		r.Get("/", ListUsers)
		r.Get("/{id}/downloads", ListUserDownloads)
		r.Get("/{id}", GetUser)
		r.Put("/{id}", UpdateUser)
		r.Delete("/{id}", DeleteUser)
	})
	// Credential observability route (under /api/admin)
	r.Route("/api/admin/users", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Get("/{id}/credentials", GetUserCredentials)
	})
}

func parseAndValidateConfigOverride(raw string) (*string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}

	var data map[string]any
	if err := jsonutil.Unmarshal([]byte(trimmed), &data); err != nil {
		return nil, fmt.Errorf("config_override 必须是合法 JSON: %v", err)
	}

	var invalidKeys []string
	for k := range data {
		if !config.AllowedOverrideKeys[k] {
			invalidKeys = append(invalidKeys, k)
		}
	}
	if len(invalidKeys) > 0 {
		var allowed []string
		for k := range config.AllowedOverrideKeys {
			allowed = append(allowed, k)
		}
		sort.Strings(allowed)
		return nil, fmt.Errorf("config_override 不允许覆盖字段 '%s'。允许的字段: %s", strings.Join(invalidKeys, ", "), strings.Join(allowed, ", "))
	}

	normalized, _ := json.Marshal(data)
	normStr := string(normalized)
	return &normStr, nil
}

type EndpointReadResp struct {
	ID        int64           `json:"id"`
	GrantID   string          `json:"grant_id,omitempty"`
	UserID    int64           `json:"user_id"`
	NodeID    *int64          `json:"node_id"`
	Tag       string          `json:"tag"`
	UUID      string          `json:"uuid"`
	Username  *string         `json:"username,omitempty"`
	Password  *string         `json:"password,omitempty"`
	Status    string          `json:"status"`
	Country   *string         `json:"country,omitempty"`
	IsActive  bool            `json:"is_active"`
	IsURLTest bool            `json:"is_urltest"`
	SortOrder int             `json:"sort_order"`
	Remark    *string         `json:"remark,omitempty"`
	Node      *model.Endpoint `json:"node,omitempty"`
}

func isValidUUID(s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	_, err := uuid.Parse(strings.TrimSpace(s))
	return err == nil
}

type UserCreateReq struct {
	Name             string  `json:"name"`
	ExternalID       *string `json:"external_id"`
	IsActive         *bool   `json:"is_active"`
	Token            *string `json:"token"`
	LoginPassword    *string `json:"login_password"`
	Remark           *string `json:"remark"`
	ConfigOverride   *string `json:"config_override"`
	TemplateBranchID *int64  `json:"template_branch_id"`
}

type UserUpdateReq struct {
	Name             *string `json:"name"`
	ExternalID       *string `json:"external_id"`
	IsActive         *bool   `json:"is_active"`
	Status           *string `json:"status"`
	Token            *string `json:"token"`
	LoginPassword    *string `json:"login_password"`
	Remark           *string `json:"remark"`
	ConfigOverride   *string `json:"config_override"`
	TemplateBranchID *int64  `json:"template_branch_id"`
}

type UserReadResp struct {
	ID               int64              `json:"id"`
	ExternalID       *string            `json:"external_id,omitempty"`
	Name             string             `json:"name"`
	IsActive         bool               `json:"is_active"`
	Status           string             `json:"status"`
	Token            string             `json:"token"`
	HasLoginPassword bool               `json:"has_login_password"`
	Remark           *string            `json:"remark"`
	ConfigOverride   *string            `json:"config_override"`
	NodeIDs          []int64            `json:"node_ids"`
	Endpoints        []EndpointReadResp `json:"endpoints"`
	TemplateBranchID *int64             `json:"template_branch_id,omitempty"`
	DownloadCount    int                `json:"download_count"`
	LastDownloadAt   *time.Time         `json:"last_download_at,omitempty"`
}

type UserDownloadReadResp struct {
	ID           int64     `json:"id"`
	FileID       int64     `json:"file_id"`
	FileName     string    `json:"file_name"`
	DownloadedAt time.Time `json:"downloaded_at"`
}

type userDownloadStats struct {
	Count int
	Last  *time.Time
}

func loadUserDownloadStats(ctx context.Context, userIDs []int64) map[int64]userDownloadStats {
	stats := make(map[int64]userDownloadStats, len(userIDs))
	if len(userIDs) == 0 {
		return stats
	}
	type downloadStatRow struct {
		UserID int64     `bun:"user_id"`
		Count  int       `bun:"count"`
		Last   time.Time `bun:"last"`
	}
	var rows []downloadStatRow
	if err := db.DB.NewSelect().TableExpr("user_download_log").
		ColumnExpr("user_id").
		ColumnExpr("COUNT(*) AS count").
		ColumnExpr("MAX(downloaded_at) AS last").
		Where("user_id IN (?)", bun.In(userIDs)).
		Group("user_id").Scan(ctx, &rows); err != nil {
		return stats
	}
	for _, row := range rows {
		last := row.Last
		stats[row.UserID] = userDownloadStats{Count: row.Count, Last: &last}
	}
	return stats
}

func attachDownloadStats(ctx context.Context, users []*model.User, responses []UserReadResp) {
	ids := make([]int64, 0, len(users))
	for _, user := range users {
		ids = append(ids, user.ID)
	}
	stats := loadUserDownloadStats(ctx, ids)
	for i, user := range users {
		stat := stats[user.ID]
		responses[i].DownloadCount = stat.Count
		responses[i].LastDownloadAt = stat.Last
	}
}

func loadUserGrantViews(ctx context.Context, userIDs []int64) (map[int64][]EndpointReadResp, map[int64][]int64) {
	epsByUser := make(map[int64][]EndpointReadResp, len(userIDs))
	idsByUser := make(map[int64][]int64, len(userIDs))
	if len(userIDs) == 0 {
		return epsByUser, idsByUser
	}
	var grants []*model.AccessGrant
	if err := db.DB.NewSelect().Model(&grants).
		Relation("Endpoint").
		Relation("Credential").
		Where("access_grant.user_id IN (?)", bun.In(userIDs)).
		Where("access_grant.endpoint_id > 0").
		Order("access_grant.sort_order ASC", "access_grant.id ASC").
		Scan(ctx); err != nil {
		return epsByUser, idsByUser
	}
	now := time.Now().UTC()
	seenNode := make(map[int64]map[int64]bool)
	for _, g := range grants {
		if g == nil {
			continue
		}
		epID := g.EndpointID
		tag := ""
		if g.Endpoint != nil {
			tag = g.Endpoint.Tag
		}
		if g.DisplayName != nil && strings.TrimSpace(*g.DisplayName) != "" {
			tag = *g.DisplayName
		}
		if g.TagOverride != nil && strings.TrimSpace(*g.TagOverride) != "" {
			tag = *g.TagOverride
		}
		uuidVal := ""
		var username, password *string
		if g.Credential != nil {
			if g.Credential.UUIDValue != nil {
				uuidVal = *g.Credential.UUIDValue
			}
			username = g.Credential.Username
			password = g.Credential.EffectivePassword()
		}
		status := effectiveGrantStatus(g, now)
		epsByUser[g.UserID] = append(epsByUser[g.UserID], EndpointReadResp{
			ID:        g.EndpointID,
			GrantID:   g.ID,
			UserID:    g.UserID,
			NodeID:    &epID,
			Tag:       tag,
			UUID:      uuidVal,
			Username:  username,
			Password:  password,
			Status:    status,
			Country:   g.Country,
			IsActive:  status == model.AccessGrantStatusActive,
			IsURLTest: g.IsURLTest,
			SortOrder: g.SortOrder,
			Remark:    g.Remark,
			Node:      g.Endpoint,
		})
		if seenNode[g.UserID] == nil {
			seenNode[g.UserID] = make(map[int64]bool)
		}
		if !seenNode[g.UserID][g.EndpointID] {
			seenNode[g.UserID][g.EndpointID] = true
			idsByUser[g.UserID] = append(idsByUser[g.UserID], g.EndpointID)
		}
	}
	return epsByUser, idsByUser
}

func toUserRead(u *model.User, eps []EndpointReadResp, nodeIDs []int64) UserReadResp {
	if eps == nil {
		eps = []EndpointReadResp{}
	}
	if nodeIDs == nil {
		nodeIDs = []int64{}
	}
	return UserReadResp{
		ID:               u.ID,
		ExternalID:       u.ExternalID,
		Name:             u.Name,
		IsActive:         u.IsActive,
		Status:           effectiveUserStatus(u),
		Token:            u.Token,
		HasLoginPassword: u.PasswordHash != nil && strings.TrimSpace(*u.PasswordHash) != "",
		Remark:           u.Remark,
		ConfigOverride:   u.ConfigOverride,
		NodeIDs:          nodeIDs,
		Endpoints:        eps,
		TemplateBranchID: u.TemplateBranchID,
	}
}

func effectiveUserStatus(u *model.User) string {
	if u != nil && u.Status != "" {
		return u.Status
	}
	if u != nil && u.IsActive {
		return "active"
	}
	return "disabled"
}

func randomHex(bytesLen int) string {
	b := make([]byte, bytesLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func hashLoginPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// decodeUserRequest 严格解码用户创建/更新请求：未知字段（尤其已废弃的
// endpoints/node_ids/uuid/password，它们只在读投影中存在）直接 400，
// 杜绝前端旧入口静默丢弃写入的假成功。
func decodeUserRequest(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func CreateUser(w http.ResponseWriter, r *http.Request) {
	var req UserCreateReq
	if err := decodeUserRequest(r, &req); err != nil {
		RespondError(w, http.StatusBadRequest, fmt.Sprintf("invalid request body: %v", err))
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		RespondError(w, http.StatusBadRequest, "name is required")
		return
	}

	var extID *string
	if req.ExternalID != nil && strings.TrimSpace(*req.ExternalID) != "" {
		trimmed := strings.TrimSpace(*req.ExternalID)
		exists, _ := db.DB.NewSelect().Model((*model.User)(nil)).Where("external_id = ?", trimmed).Exists(r.Context())
		if exists {
			RespondError(w, http.StatusConflict, "external_id already bound to another user")
			return
		}
		extID = &trimmed
	}

	token := randomHex(16)
	if req.Token != nil && strings.TrimSpace(*req.Token) != "" {
		token = strings.TrimSpace(*req.Token)
		exists, _ := db.DB.NewSelect().Model((*model.User)(nil)).Where("token = ?", token).Exists(r.Context())
		if exists {
			RespondError(w, http.StatusConflict, "Token already exists")
			return
		}
	}

	var cfgOverride *string
	if req.ConfigOverride != nil {
		parsed, err := parseAndValidateConfigOverride(*req.ConfigOverride)
		if err != nil {
			RespondError(w, http.StatusBadRequest, err.Error())
			return
		}
		cfgOverride = parsed
	}

	var pwdHash *string
	if req.LoginPassword != nil && strings.TrimSpace(*req.LoginPassword) != "" {
		h, err := hashLoginPassword(*req.LoginPassword)
		if err != nil {
			RespondError(w, http.StatusInternalServerError, "failed to hash password")
			return
		}
		pwdHash = &h
	}

	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}
	status := "active"
	if !isActive {
		status = "disabled"
	}

	user := &model.User{
		ExternalID:       extID,
		Name:             req.Name,
		Token:            token,
		IsActive:         isActive,
		Status:           status,
		PasswordHash:     pwdHash,
		Remark:           req.Remark,
		ConfigOverride:   cfgOverride,
		TemplateBranchID: req.TemplateBranchID,
	}

	if _, err := db.DB.NewInsert().Model(user).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	RespondJSON(w, http.StatusCreated, toUserRead(user, nil, nil))
}

func ListUsers(w http.ResponseWriter, r *http.Request) {
	var users []*model.User
	if err := db.DB.NewSelect().Model(&users).Order("id ASC").Scan(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ids := make([]int64, 0, len(users))
	for _, u := range users {
		ids = append(ids, u.ID)
	}
	epsByUser, idsByUser := loadUserGrantViews(r.Context(), ids)
	responses := make([]UserReadResp, 0, len(users))
	for _, u := range users {
		responses = append(responses, toUserRead(u, epsByUser[u.ID], idsByUser[u.ID]))
	}
	attachDownloadStats(r.Context(), users, responses)
	RespondJSON(w, http.StatusOK, responses)
}

func GetUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}
	var user model.User
	if err := db.DB.NewSelect().Model(&user).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "User not found")
		return
	}
	epsByUser, idsByUser := loadUserGrantViews(r.Context(), []int64{user.ID})
	resp := []UserReadResp{toUserRead(&user, epsByUser[user.ID], idsByUser[user.ID])}
	attachDownloadStats(r.Context(), []*model.User{&user}, resp)
	RespondJSON(w, http.StatusOK, resp[0])
}

func ListUserDownloads(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}

	exists, err := db.DB.NewSelect().Model((*model.User)(nil)).Where("id = ?", id).Exists(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !exists {
		RespondError(w, http.StatusNotFound, "User not found")
		return
	}

	var logs []model.UserDownloadLog
	err = db.DB.NewSelect().Model(&logs).Where("user_id = ?", id).
		OrderExpr("downloaded_at DESC, id DESC").Limit(100).Scan(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	responses := make([]UserDownloadReadResp, 0, len(logs))
	for _, entry := range logs {
		responses = append(responses, UserDownloadReadResp{
			ID:           entry.ID,
			FileID:       entry.FileID,
			FileName:     entry.FileName,
			DownloadedAt: entry.DownloadedAt,
		})
	}
	RespondJSON(w, http.StatusOK, responses)
}

func UpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}
	var user model.User
	if err := db.DB.NewSelect().Model(&user).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "User not found")
		return
	}

	var req UserUpdateReq
	if err := decodeUserRequest(r, &req); err != nil {
		RespondError(w, http.StatusBadRequest, fmt.Sprintf("invalid request body: %v", err))
		return
	}

	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			RespondError(w, http.StatusBadRequest, "name cannot be empty")
			return
		}
		user.Name = trimmed
	}
	if req.ExternalID != nil {
		trimmed := strings.TrimSpace(*req.ExternalID)
		if trimmed == "" {
			user.ExternalID = nil
		} else {
			exists, _ := db.DB.NewSelect().Model((*model.User)(nil)).
				Where("external_id = ? AND id != ?", trimmed, user.ID).Exists(r.Context())
			if exists {
				RespondError(w, http.StatusConflict, "external_id already bound to another user")
				return
			}
			user.ExternalID = &trimmed
		}
	}
	if req.Token != nil {
		trimmed := strings.TrimSpace(*req.Token)
		if trimmed == "" {
			RespondError(w, http.StatusBadRequest, "token cannot be empty")
			return
		}
		if trimmed != user.Token {
			exists, _ := db.DB.NewSelect().Model((*model.User)(nil)).
				Where("token = ? AND id != ?", trimmed, user.ID).Exists(r.Context())
			if exists {
				RespondError(w, http.StatusConflict, "Token already exists")
				return
			}
			user.Token = trimmed
		}
	}
	if req.IsActive != nil {
		user.IsActive = *req.IsActive
		if *req.IsActive {
			user.Status = "active"
		} else {
			user.Status = "disabled"
		}
	}
	if req.Status != nil {
		st := strings.TrimSpace(*req.Status)
		if st != "active" && st != "disabled" {
			RespondError(w, http.StatusBadRequest, "status must be active or disabled")
			return
		}
		user.Status = st
		user.IsActive = st == "active"
	}
	if req.LoginPassword != nil && strings.TrimSpace(*req.LoginPassword) != "" {
		h, err := hashLoginPassword(*req.LoginPassword)
		if err != nil {
			RespondError(w, http.StatusInternalServerError, "failed to hash password")
			return
		}
		user.PasswordHash = &h
	}
	if req.Remark != nil {
		user.Remark = req.Remark
	}
	if req.ConfigOverride != nil {
		parsed, err := parseAndValidateConfigOverride(*req.ConfigOverride)
		if err != nil {
			RespondError(w, http.StatusBadRequest, err.Error())
			return
		}
		user.ConfigOverride = parsed
	}
	if req.TemplateBranchID != nil {
		if *req.TemplateBranchID <= 0 {
			user.TemplateBranchID = nil
		} else {
			user.TemplateBranchID = req.TemplateBranchID
		}
	}

	if _, err := db.DB.NewUpdate().Model(&user).WherePK().Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	epsByUser, idsByUser := loadUserGrantViews(r.Context(), []int64{user.ID})
	resp := []UserReadResp{toUserRead(&user, epsByUser[user.ID], idsByUser[user.ID])}
	attachDownloadStats(r.Context(), []*model.User{&user}, resp)
	RespondJSON(w, http.StatusOK, resp[0])
}

func DeleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}

	tx, err := db.DB.BeginTx(r.Context(), nil)
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = tx.Rollback() }()

	_, _ = tx.NewDelete().Model((*model.AccessGrant)(nil)).Where("user_id = ?", id).Exec(r.Context())
	_, _ = tx.NewDelete().Model((*model.Credential)(nil)).Where("user_id = ?", id).Exec(r.Context())
	res, err := tx.NewDelete().Model((*model.User)(nil)).Where("id = ?", id).Exec(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		RespondError(w, http.StatusNotFound, "User not found")
		return
	}
	if err := tx.Commit(); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, map[string]string{"message": fmt.Sprintf("User %d deleted successfully", id)})
}

/* ==========================================================================
   Credential Observability API (GET /api/admin/users/{id}/credentials)
   ========================================================================== */

type CredentialDeploymentView struct {
	CredentialID string     `json:"credentialId"`
	EndpointID   int64      `json:"endpointId"`
	EndpointTag  string     `json:"endpointTag,omitempty"`
	AgentNodeID  string     `json:"agentNodeId"`
	AgentName    string     `json:"agentName,omitempty"`
	DesiredState string     `json:"desiredState"`
	AppliedState string     `json:"appliedState"`
	Revision     string     `json:"revision"`
	LastSyncAt   *time.Time `json:"lastSyncAt,omitempty"`
	LastError    *string    `json:"lastError,omitempty"`
	AgentOnline  bool       `json:"agentOnline"`
	XrayOnline   bool       `json:"xrayOnline"`
	AgentState   string     `json:"agentState"`
}

type CredentialTargetAgentView struct {
	EndpointID  int64  `json:"endpointId"`
	EndpointTag string `json:"endpointTag,omitempty"`
	AgentNodeID string `json:"agentNodeId"`
	AgentName   string `json:"agentName,omitempty"`
	AgentOnline bool   `json:"agentOnline"`
	AgentState  string `json:"agentState"`
}

type CredentialGrantView struct {
	ID                string     `json:"id"`
	EndpointID        int64      `json:"endpointId"`
	EndpointTag       string     `json:"endpointTag,omitempty"`
	DisplayName       *string    `json:"displayName,omitempty"`
	Status            string     `json:"status"`
	Format            *string    `json:"format,omitempty"`
	Remark            *string    `json:"remark,omitempty"`
	StartsAt          *time.Time `json:"startsAt,omitempty"`
	ExpiresAt         *time.Time `json:"expiresAt,omitempty"`
	TrafficResetAt    *time.Time `json:"trafficResetAt,omitempty"`
	CycleSeconds      int64      `json:"cycleSeconds"`
	CycleQuotaBytes   int64      `json:"cycleQuotaBytes"`
	TrafficQuotaBytes int64      `json:"trafficQuotaBytes"`
	TrafficUsedBytes  int64      `json:"trafficUsedBytes"`
	TrafficUpdatedAt  *time.Time `json:"trafficUpdatedAt,omitempty"`
	SpeedLimitMbps    int64      `json:"speedLimitMbps"`
	ClientLimit       int64      `json:"clientLimit"`
	PlanType          *string    `json:"planType,omitempty"`
	// ExternalRef 为商城订单引用（管理台展示来源用）；空 = 手工开通。
	ExternalRef *string `json:"externalRef,omitempty"`
}

type CredentialOverview struct {
	CredentialID  string                      `json:"credentialId"`
	Scheme        string                      `json:"scheme"`
	DisplayName   *string                     `json:"displayName,omitempty"`
	UUIDValue     *string                     `json:"uuidValue,omitempty"`
	Username      *string                     `json:"username,omitempty"`
	Status        string                      `json:"status"`
	RevokedAt     *time.Time                  `json:"revokedAt,omitempty"`
	ExpiresAt     *time.Time                  `json:"expiresAt,omitempty"`
	DesiredState  string                      `json:"desiredState"`
	AppliedState  string                      `json:"appliedState"`
	AgentOnline   bool                        `json:"agentOnline"`
	EndpointBound bool                        `json:"endpointBound"`
	CombinedState string                      `json:"combinedState"`
	Grants        []CredentialGrantView       `json:"grants,omitempty"`
	Deployments   []CredentialDeploymentView  `json:"deployments,omitempty"`
	TargetAgents  []CredentialTargetAgentView `json:"targetAgents,omitempty"`
}

func GetUserCredentials(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	userID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}

	var creds []*model.Credential
	if err := db.DB.NewSelect().Model(&creds).Where("user_id = ?", userID).Order("created_at ASC", "id ASC").Scan(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(creds) == 0 {
		RespondJSON(w, http.StatusOK, []CredentialOverview{})
		return
	}

	credIDs := make([]string, 0, len(creds))
	for _, c := range creds {
		credIDs = append(credIDs, c.ID)
	}

	var grants []*model.AccessGrant
	if err := db.DB.NewSelect().Model(&grants).
		Relation("Endpoint").
		Where("access_grant.user_id = ?", userID).
		Order("access_grant.endpoint_id ASC", "access_grant.id ASC").
		Scan(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	grantsByCred := make(map[string][]*model.AccessGrant)
	for _, g := range grants {
		grantsByCred[g.CredentialID] = append(grantsByCred[g.CredentialID], g)
	}

	var deps []*model.CredentialDeployment
	_ = db.DB.NewSelect().Model(&deps).
		Where("credential_id IN (?)", bun.In(credIDs)).
		Order("endpoint_id ASC", "agent_node_id ASC").
		Scan(r.Context())
	depsByCred := make(map[string][]*model.CredentialDeployment)
	agentIDs := make(map[string]struct{})
	endpointIDs := make(map[int64]struct{})
	for _, d := range deps {
		depsByCred[d.CredentialID] = append(depsByCred[d.CredentialID], d)
		agentIDs[d.AgentNodeID] = struct{}{}
		endpointIDs[d.EndpointID] = struct{}{}
	}
	for _, g := range grants {
		if g.EndpointID > 0 {
			endpointIDs[g.EndpointID] = struct{}{}
		}
	}

	bindingsByEndpoint := map[int64][]*model.EndpointAgentBinding{}
	if len(endpointIDs) > 0 {
		epIDs := make([]int64, 0, len(endpointIDs))
		for id := range endpointIDs {
			epIDs = append(epIDs, id)
		}
		var bindings []*model.EndpointAgentBinding
		if err := db.DB.NewSelect().Model(&bindings).
			Where("endpoint_id IN (?)", bun.In(epIDs)).
			Where("status = ?", "active").
			Scan(r.Context()); err == nil {
			for _, b := range bindings {
				bindingsByEndpoint[b.EndpointID] = append(bindingsByEndpoint[b.EndpointID], b)
				agentIDs[b.AgentNodeID] = struct{}{}
			}
		}
	}

	agentByID := map[string]*model.AgentNode{}
	if len(agentIDs) > 0 {
		ids := make([]string, 0, len(agentIDs))
		for id := range agentIDs {
			ids = append(ids, id)
		}
		var agents []*model.AgentNode
		if err := db.DB.NewSelect().Model(&agents).Where("id IN (?)", bun.In(ids)).Scan(r.Context()); err == nil {
			for _, a := range agents {
				agentByID[a.ID] = a
			}
		}
	}

	nodeByID := map[int64]*model.Endpoint{}
	if len(endpointIDs) > 0 {
		ids := make([]int64, 0, len(endpointIDs))
		for id := range endpointIDs {
			ids = append(ids, id)
		}
		var nodes []*model.Endpoint
		if err := db.DB.NewSelect().Model(&nodes).Where("id IN (?)", bun.In(ids)).Scan(r.Context()); err == nil {
			for _, n := range nodes {
				nodeByID[n.ID] = n
			}
		}
	}

	overview := make([]CredentialOverview, 0, len(creds))
	for _, c := range creds {
		gs := grantsByCred[c.ID]
		ds := depsByCred[c.ID]

		grantViews := make([]CredentialGrantView, 0, len(gs))
		endpointBound := false
		for _, g := range gs {
			if g.EndpointID > 0 {
				endpointBound = true
			}
			tag := ""
			if g.Endpoint != nil {
				tag = g.Endpoint.Tag
			} else if n, ok := nodeByID[g.EndpointID]; ok {
				tag = n.Tag
			}
			grantViews = append(grantViews, CredentialGrantView{
				ID:                g.ID,
				EndpointID:        g.EndpointID,
				EndpointTag:       tag,
				DisplayName:       g.DisplayName,
				Status:            g.Status,
				Format:            g.Format,
				Remark:            g.Remark,
				StartsAt:          g.StartsAt,
				ExpiresAt:         g.ExpiresAt,
				TrafficResetAt:    g.TrafficResetAt,
				CycleSeconds:      g.CycleSeconds,
				CycleQuotaBytes:   g.CycleQuotaBytes,
				TrafficQuotaBytes: g.TrafficQuotaBytes,
				TrafficUsedBytes:  g.TrafficUsedBytes,
				TrafficUpdatedAt:  g.TrafficUpdatedAt,
				SpeedLimitMbps:    g.SpeedLimitMbps,
				ClientLimit:       g.ClientLimit,
				PlanType:          g.PlanType,
				ExternalRef:       g.ExternalRef,
			})
		}

		depViews := make([]CredentialDeploymentView, 0, len(ds))
		desiredState, appliedState, agentOnline, hasAppliedActiveOnReady, hasAppliedActiveAny := summarizeCredentialDeployments(ds, agentByID)
		for _, d := range ds {
			ag := agentByID[d.AgentNodeID]
			ready := isAgentOnline(ag)
			agentName := ""
			xrayOnline := false
			agentState := "unknown"
			if ag != nil {
				agentName = ag.Name
				xrayOnline = isXrayOnline(ag)
				agentState = agentDisplayState(ag)
			}
			epTag := ""
			if n, ok := nodeByID[d.EndpointID]; ok {
				epTag = n.Tag
			}
			depViews = append(depViews, CredentialDeploymentView{
				CredentialID: d.CredentialID,
				EndpointID:   d.EndpointID,
				EndpointTag:  epTag,
				AgentNodeID:  d.AgentNodeID,
				AgentName:    agentName,
				DesiredState: normalizeDesiredState(d.DesiredState),
				AppliedState: normalizeAppliedState(d.AppliedState),
				Revision:     d.Revision,
				LastSyncAt:   d.LastSyncAt,
				LastError:    d.LastError,
				AgentOnline:  ready,
				XrayOnline:   xrayOnline,
				AgentState:   agentState,
			})
		}

		targetAgents := make([]CredentialTargetAgentView, 0)
		seenTarget := make(map[string]struct{})
		for _, g := range gs {
			if g.EndpointID <= 0 {
				continue
			}
			epTag := ""
			if g.Endpoint != nil {
				epTag = g.Endpoint.Tag
			} else if n, ok := nodeByID[g.EndpointID]; ok {
				epTag = n.Tag
			}
			for _, b := range bindingsByEndpoint[g.EndpointID] {
				k := fmt.Sprintf("%d:%s", g.EndpointID, b.AgentNodeID)
				if _, ok := seenTarget[k]; ok {
					continue
				}
				seenTarget[k] = struct{}{}
				ag := agentByID[b.AgentNodeID]
				name := ""
				online := false
				state := "unknown"
				if ag != nil {
					name = ag.Name
					online = isAgentOnline(ag)
					state = agentDisplayState(ag)
				}
				targetAgents = append(targetAgents, CredentialTargetAgentView{
					EndpointID:  g.EndpointID,
					EndpointTag: epTag,
					AgentNodeID: b.AgentNodeID,
					AgentName:   name,
					AgentOnline: online,
					AgentState:  state,
				})
			}
		}

		combined := credentialCombinedState(c, endpointBound, hasAppliedActiveOnReady, hasAppliedActiveAny, desiredState, appliedState)
		overview = append(overview, CredentialOverview{
			CredentialID:  c.ID,
			Scheme:        c.Scheme,
			DisplayName:   c.DisplayName,
			UUIDValue:     c.UUIDValue,
			Username:      c.Username,
			Status:        c.Status,
			RevokedAt:     c.RevokedAt,
			ExpiresAt:     c.ExpiresAt,
			DesiredState:  desiredState,
			AppliedState:  appliedState,
			AgentOnline:   agentOnline,
			EndpointBound: endpointBound,
			CombinedState: combined,
			Grants:        grantViews,
			Deployments:   depViews,
			TargetAgents:  targetAgents,
		})
	}

	RespondJSON(w, http.StatusOK, overview)
}

func summarizeCredentialDeployments(deps []*model.CredentialDeployment, agentByID map[string]*model.AgentNode) (desiredState, appliedState string, agentOnline, hasAppliedActiveOnReady, hasAppliedActiveAny bool) {
	if len(deps) == 0 {
		return "none", "none", false, false, false
	}
	desiredState = "none"
	appliedState = "none"
	for _, d := range deps {
		ds := normalizeDesiredState(d.DesiredState)
		as := normalizeAppliedState(d.AppliedState)
		ag := agentByID[d.AgentNodeID]
		ready := isAgentOnline(ag)
		if ready {
			agentOnline = true
		}
		if as == "active" {
			hasAppliedActiveAny = true
			if ready && ds == "active" {
				hasAppliedActiveOnReady = true
			}
		}
		desiredState = mergeDesiredState(desiredState, ds)
		appliedState = mergeAppliedState(appliedState, as)
	}
	return desiredState, appliedState, agentOnline, hasAppliedActiveOnReady, hasAppliedActiveAny
}

func mergeDesiredState(current, next string) string {
	rank := map[string]int{"none": 0, "disabled": 1, "revoked": 2, "active": 3}
	if rank[next] > rank[current] {
		return next
	}
	return current
}

func mergeAppliedState(current, next string) string {
	rank := map[string]int{"none": 0, "unknown": 1, "disabled": 2, "revoked": 3, "failed": 4, "active": 5}
	if rank[next] > rank[current] {
		return next
	}
	return current
}

func credentialCombinedState(c *model.Credential, endpointBound, hasAppliedActiveOnReady, hasAppliedActiveAny bool, desiredState, appliedState string) string {
	if c == nil {
		return "unknown"
	}
	credActive := c.Status == model.CredentialStatusActive && c.IsUsable(time.Now().UTC())
	credRevoked := c.Status == model.CredentialStatusRevoked
	credPending := c.Status == model.CredentialStatusPendingBinding
	credDisabled := c.Status == model.CredentialStatusDisabled

	if credRevoked {
		if hasAppliedActiveAny {
			return "revoked_online"
		}
		return "revoked_offline"
	}

	if credActive {
		if hasAppliedActiveOnReady {
			return "active_online"
		}
		if !endpointBound && desiredState == "none" && appliedState == "none" {
			return "active_unbound"
		}
		return "active_offline"
	}

	if credPending {
		if !endpointBound {
			return "pending_unbound"
		}
		return "pending_bound"
	}
	if credDisabled {
		return "disabled"
	}
	if c.Status == model.CredentialStatusActive && !c.IsUsable(time.Now().UTC()) {
		if hasAppliedActiveAny {
			return "expired_online"
		}
		return "expired_offline"
	}
	return "unknown"
}
