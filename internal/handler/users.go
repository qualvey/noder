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
		r.Get("/{id}/endpoints", ListUserEndpoints)
		r.Post("/{id}/endpoints", AddUserEndpoint)
		r.Put("/{id}/endpoints/{epId}", UpdateUserEndpoint)
		r.Delete("/{id}/endpoints/{epId}", DeleteUserEndpoint)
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

type EndpointInput struct {
	ID        *int64  `json:"id,omitempty"`
	NodeID    *int64  `json:"node_id,omitempty"`
	Tag       string  `json:"tag"`
	UUID      *string `json:"uuid,omitempty"`
	Username  *string `json:"username,omitempty"`
	Password  *string `json:"password,omitempty"`
	Status    *string `json:"status,omitempty"`
	Country   *string `json:"country,omitempty"`
	IsActive  *bool   `json:"is_active,omitempty"`
	IsURLTest *bool   `json:"is_urltest,omitempty"`
	SortOrder *int    `json:"sort_order,omitempty"`
	Remark    *string `json:"remark,omitempty"`
}

type EndpointReadResp struct {
	ID        int64       `json:"id"`
	UserID    int64       `json:"user_id"`
	NodeID    *int64      `json:"node_id"`
	Tag       string      `json:"tag"`
	UUID      string      `json:"uuid"`
	Username  *string     `json:"username,omitempty"`
	Password  *string     `json:"password,omitempty"`
	Status    string      `json:"status"`
	Country   *string     `json:"country,omitempty"`
	IsActive  bool        `json:"is_active"`
	IsURLTest bool        `json:"is_urltest"`
	SortOrder int         `json:"sort_order"`
	Remark    *string     `json:"remark,omitempty"`
	Node      *model.Node `json:"node,omitempty"`
}

func isValidUUID(s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	_, err := uuid.Parse(strings.TrimSpace(s))
	return err == nil
}

func resolveEndpointUUID(rawUUID *string, defaultUUID string) string {
	if rawUUID != nil && strings.TrimSpace(*rawUUID) != "" {
		trimmed := strings.TrimSpace(*rawUUID)
		if isValidUUID(trimmed) {
			return trimmed
		}
		// 非法 UUID 不透传（否则 Xray 会 invalid UUID 拒绝上机），降级生成新 UUID。
		return uuid.New().String()
	}
	if isValidUUID(defaultUUID) {
		return strings.TrimSpace(defaultUUID)
	}
	// 注意：user.Token 是 64 hex（randomHex(32)），绝不能当 UUID 用。
	return uuid.New().String()
}

func validateEndpointCredential(ctx context.Context, nodeID int64, password *string) error {
	if nodeID <= 0 {
		return nil
	}
	var node model.Node
	if err := db.DB.NewSelect().Model(&node).Where("id = ?", nodeID).Scan(ctx); err != nil {
		return fmt.Errorf("Node %d not found", nodeID)
	}
	if strings.EqualFold(strings.TrimSpace(node.Protocol), "tuic") &&
		(password == nil || strings.TrimSpace(*password) == "") {
		return fmt.Errorf("TUIC endpoint requires a password")
	}
	return nil
}

func toEndpointRead(ep *model.Endpoint) EndpointReadResp {
	status := ep.Status
	if status == "" {
		status = "active"
	}
	return EndpointReadResp{
		ID:        ep.ID,
		UserID:    ep.UserID,
		NodeID:    ep.NodeID,
		Tag:       ep.Tag,
		UUID:      ep.UUID,
		Username:  ep.Username,
		Password:  ep.Password,
		Status:    status,
		Country:   ep.Country,
		IsActive:  ep.IsActive,
		IsURLTest: endpointUsesURLTest(ep),
		SortOrder: ep.SortOrder,
		Remark:    ep.Remark,
		Node:      ep.Node,
	}
}

func endpointUsesURLTest(ep *model.Endpoint) bool {
	return ep == nil || ep.IsURLTest == nil || *ep.IsURLTest
}

func endpointURLTestValue(input *bool, independentNodeIDs map[int64]bool, nodeID *int64) *bool {
	value := true
	if input != nil {
		value = *input
	} else if nodeID != nil && independentNodeIDs[*nodeID] {
		value = false
	}
	return &value
}

type UserCreateReq struct {
	Name               string          `json:"name"`
	ExternalID         *string         `json:"external_id"`
	IsActive           *bool           `json:"is_active"`
	Token              *string         `json:"token"`
	UUID               *string         `json:"uuid"`
	Password           *string         `json:"password"`
	LoginPassword      *string         `json:"login_password"`
	Remark             *string         `json:"remark"`
	ConfigOverride     *string         `json:"config_override"`
	NodeIDs            []int64         `json:"node_ids"`
	Endpoints          []EndpointInput `json:"endpoints"`
	TemplateBranchID   *int64          `json:"template_branch_id"`
	IndependentNodeIDs []int64         `json:"independent_node_ids"`
}

type UserReadResp struct {
	ID                 int64              `json:"id"`
	ExternalID         *string            `json:"external_id,omitempty"`
	Name               string             `json:"name"`
	IsActive           bool               `json:"is_active"`
	Status             string             `json:"status"`
	Token              string             `json:"token"`
	UUID               *string            `json:"uuid"`
	Password           *string            `json:"password"`
	HasLoginPassword   bool               `json:"has_login_password"`
	Remark             *string            `json:"remark"`
	ConfigOverride     *string            `json:"config_override"`
	NodeOrder          *string            `json:"node_order"`
	NodeIDs            []int64            `json:"node_ids"`
	Endpoints          []EndpointReadResp `json:"endpoints"`
	TemplateBranchID   *int64             `json:"template_branch_id,omitempty"`
	DownloadCount      int                `json:"download_count"`
	LastDownloadAt     *time.Time         `json:"last_download_at,omitempty"`
	IndependentNodeIDs []int64            `json:"independent_node_ids"`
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

func toUserRead(u *model.User) UserReadResp {
	sortedIDs := u.GetSortedNodeIDs()
	if sortedIDs == nil {
		sortedIDs = []int64{}
	}
	var epResps []EndpointReadResp
	for _, ep := range u.Endpoints {
		epResps = append(epResps, toEndpointRead(ep))
	}
	if epResps == nil {
		epResps = []EndpointReadResp{}
	}
	return UserReadResp{
		ID:                 u.ID,
		ExternalID:         u.ExternalID,
		Name:               u.Name,
		IsActive:           u.IsActive,
		Status:             effectiveUserStatus(u),
		Token:              u.Token,
		UUID:               u.UUID,
		Password:           u.Password,
		HasLoginPassword:   u.PasswordHash != nil && strings.TrimSpace(*u.PasswordHash) != "",
		Remark:             u.Remark,
		ConfigOverride:     u.ConfigOverride,
		NodeOrder:          u.NodeOrder,
		NodeIDs:            sortedIDs,
		Endpoints:          epResps,
		TemplateBranchID:   u.TemplateBranchID,
		IndependentNodeIDs: parseIDList(u.IndependentNodeIDs),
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

func parseIDList(raw *string) []int64 {
	if raw == nil {
		return []int64{}
	}
	var ids []int64
	if json.Unmarshal([]byte(*raw), &ids) != nil || ids == nil {
		return []int64{}
	}
	return ids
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

// syncManualUserDeployments 人工建号/改号后的 best-effort 下发：
// 先投影 legacy endpoint -> credential/grant，再按每条 endpoint 的启用状态，
// 为有 Agent 绑定的 endpoint 建期望部署，让手填的 uuid/password 自动上机。
// 只是人工介入的快捷方式（非必经之路）：socks/免 Agent 跳过，无绑定跳过，
// 失败不阻塞管理口返回。
func syncManualUserDeployments(ctx context.Context, userID int64) {
	_ = db.ProjectLegacyUser(ctx, userID)
	_ = db.SyncLegacyUserCredentials(ctx, userID)
	removed, _ := db.SyncLegacyUserGrants(ctx, userID)
	for _, item := range removed {
		if item.CredentialID == "" || item.EndpointID <= 0 {
			continue
		}
		var node model.Node
		if err := db.DB.NewSelect().Model(&node).Where("id = ?", item.EndpointID).Scan(ctx); err == nil {
			if strings.EqualFold(strings.TrimSpace(node.Protocol), "socks5") || node.IsAgentless {
				continue
			}
		}
		createDesiredDeployments(ctx, item.CredentialID, item.EndpointID, model.CredentialStatusRevoked)
	}
	var u model.User
	userDisabled := false
	if err := db.DB.NewSelect().Model(&u).Where("id = ?", userID).Scan(ctx); err == nil {
		userDisabled = !u.IsActive || u.Status == "disabled"
	}
	var endpoints []*model.Endpoint
	if err := db.DB.NewSelect().Model(&endpoints).Relation("Node").
		Where("endpoint.user_id = ?", userID).Scan(ctx); err != nil {
		return
	}
	if len(endpoints) == 0 {
		return
	}
	var maps []*model.LegacyMigrationMap
	_ = db.DB.NewSelect().Model(&maps).Where("legacy_user_id = ?", userID).Scan(ctx)
	credByEp := make(map[int64]string, len(maps))
	for _, m := range maps {
		if m != nil && m.LegacyEndpointID > 0 && m.CredentialID != "" {
			credByEp[m.LegacyEndpointID] = m.CredentialID
		}
	}
	for _, ep := range endpoints {
		if ep == nil || ep.NodeID == nil {
			continue
		}
		credID, ok := credByEp[ep.ID]
		if !ok || credID == "" {
			continue
		}
		if ep.Node != nil {
			if strings.EqualFold(strings.TrimSpace(ep.Node.Protocol), "socks5") || ep.Node.IsAgentless {
				continue
			}
		}
		desired := model.CredentialStatusActive
		if userDisabled || !ep.IsActive || (ep.Status != "" && ep.Status != model.AccessGrantStatusActive) {
			desired = model.CredentialStatusDisabled
		}
		createDesiredDeployments(ctx, credID, *ep.NodeID, desired)
	}
}

func CreateUser(w http.ResponseWriter, r *http.Request) {
	var req UserCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	if strings.TrimSpace(req.Name) == "" {
		RespondError(w, http.StatusBadRequest, "User name is required")
		return
	}

	token := uuid.New().String()
	if req.Token != nil && strings.TrimSpace(*req.Token) != "" {
		token = strings.TrimSpace(*req.Token)
	}

	// 检查 token 唯一性
	exists, _ := db.DB.NewSelect().Model((*model.User)(nil)).Where("token = ?", token).Exists(r.Context())
	if exists {
		RespondError(w, http.StatusBadRequest, "Token already exists")
		return
	}

	if req.ExternalID != nil && strings.TrimSpace(*req.ExternalID) != "" {
		extID := strings.TrimSpace(*req.ExternalID)
		req.ExternalID = &extID
		exists, _ := db.DB.NewSelect().Model((*model.User)(nil)).Where("external_id = ?", extID).Exists(r.Context())
		if exists {
			RespondError(w, http.StatusBadRequest, fmt.Sprintf("external_id '%s' already exists", extID))
			return
		}
	}

	userUUID := uuid.New().String()
	if req.UUID != nil && strings.TrimSpace(*req.UUID) != "" {
		trimmed := strings.TrimSpace(*req.UUID)
		if !isValidUUID(trimmed) {
			RespondError(w, http.StatusBadRequest, "invalid uuid: must be a UUID")
			return
		}
		userUUID = trimmed
	}

	userPassword := randomHex(8)
	if req.Password != nil && strings.TrimSpace(*req.Password) != "" {
		userPassword = strings.TrimSpace(*req.Password)
	}

	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}

	var configOverride *string
	if req.ConfigOverride != nil {
		norm, err := parseAndValidateConfigOverride(*req.ConfigOverride)
		if err != nil {
			RespondError(w, http.StatusBadRequest, err.Error())
			return
		}
		configOverride = norm
	}
	for _, epIn := range req.Endpoints {
		if epIn.NodeID != nil {
			if err := validateEndpointCredential(r.Context(), *epIn.NodeID, epIn.Password); err != nil {
				RespondError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
	}

	var nodeOrder *string
	if req.NodeIDs != nil && len(req.NodeIDs) > 0 {
		b, _ := json.Marshal(req.NodeIDs)
		s := string(b)
		nodeOrder = &s
	}
	var independentNodeIDs *string
	if req.IndependentNodeIDs != nil {
		b, _ := json.Marshal(req.IndependentNodeIDs)
		s := string(b)
		independentNodeIDs = &s
	}

	user := &model.User{
		Name:               req.Name,
		ExternalID:         req.ExternalID,
		Token:              token,
		IsActive:           isActive,
		Status:             map[bool]string{true: "active", false: "disabled"}[isActive],
		UUID:               &userUUID,
		Password:           &userPassword,
		Remark:             req.Remark,
		ConfigOverride:     configOverride,
		NodeOrder:          nodeOrder,
		TemplateBranchID:   req.TemplateBranchID,
		IndependentNodeIDs: independentNodeIDs,
	}
	if req.LoginPassword != nil && strings.TrimSpace(*req.LoginPassword) != "" {
		if hash, err := hashLoginPassword(strings.TrimSpace(*req.LoginPassword)); err == nil {
			user.PasswordHash = &hash
		} else {
			RespondError(w, http.StatusBadRequest, "login_password 哈希失败")
			return
		}
	}

	if _, err := db.DB.NewInsert().Model(user).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// 绑定节点与端点
	if req.Endpoints != nil && len(req.Endpoints) > 0 {
		var endpoints []*model.Endpoint
		var nodeIDs []int64
		nodeSeen := make(map[int64]bool)
		independentNodeIDs := user.GetIndependentNodeIDs()
		for idx, epIn := range req.Endpoints {
			var epNodeID *int64
			if epIn.NodeID != nil && *epIn.NodeID > 0 {
				epNodeID = epIn.NodeID
			}
			tag := strings.TrimSpace(epIn.Tag)
			if tag == "" && epNodeID != nil {
				var n model.Node
				if err := db.DB.NewSelect().Model(&n).Where("id = ?", *epNodeID).Scan(r.Context()); err == nil {
					tag = n.Tag
					if tag == "" {
						tag = n.NodeName
					}
				}
			}
			epUUID := resolveEndpointUUID(epIn.UUID, userUUID)
			epActive := true
			if epIn.IsActive != nil {
				epActive = *epIn.IsActive
			}
			sortOrder := idx
			if epIn.SortOrder != nil {
				sortOrder = *epIn.SortOrder
			}
			epStatus := "active"
			if epIn.Status != nil && *epIn.Status != "" {
				epStatus = *epIn.Status
			} else if epNodeID == nil {
				epStatus = "pending_binding"
			}
			endpoints = append(endpoints, &model.Endpoint{
				UserID:    user.ID,
				NodeID:    epNodeID,
				Tag:       tag,
				UUID:      epUUID,
				Username:  epIn.Username,
				Password:  epIn.Password,
				Status:    epStatus,
				Country:   epIn.Country,
				IsActive:  epActive,
				IsURLTest: endpointURLTestValue(epIn.IsURLTest, independentNodeIDs, epNodeID),
				SortOrder: sortOrder,
				Remark:    epIn.Remark,
			})
			if epNodeID != nil && !nodeSeen[*epNodeID] {
				nodeIDs = append(nodeIDs, *epNodeID)
				nodeSeen[*epNodeID] = true
			}
		}
		if len(endpoints) > 0 {
			_, _ = db.DB.NewInsert().Model(&endpoints).Exec(r.Context())
		}
		if len(nodeIDs) > 0 {
			var links []*model.UserNodeLink
			for _, nid := range nodeIDs {
				links = append(links, &model.UserNodeLink{UserID: user.ID, NodeID: nid})
			}
			_, _ = db.DB.NewInsert().Model(&links).Exec(r.Context())
			b, _ := json.Marshal(nodeIDs)
			s := string(b)
			user.NodeOrder = &s
			_, _ = db.DB.NewUpdate().Model(user).Column("node_order").Where("id = ?", user.ID).Exec(r.Context())
		}
	} else if req.NodeIDs != nil && len(req.NodeIDs) > 0 {
		var links []*model.UserNodeLink
		var endpoints []*model.Endpoint
		independentNodeIDs := user.GetIndependentNodeIDs()
		for idx, nid := range req.NodeIDs {
			links = append(links, &model.UserNodeLink{UserID: user.ID, NodeID: nid})
			var n model.Node
			tag := fmt.Sprintf("Node-%d", nid)
			if err := db.DB.NewSelect().Model(&n).Where("id = ?", nid).Scan(r.Context()); err == nil {
				tag = n.Tag
				if tag == "" {
					tag = n.NodeName
				}
			}
			nidCopy := nid
			endpoints = append(endpoints, &model.Endpoint{
				UserID:    user.ID,
				NodeID:    &nidCopy,
				Tag:       tag,
				UUID:      userUUID,
				Password:  &userPassword,
				Status:    "active",
				IsActive:  true,
				IsURLTest: endpointURLTestValue(nil, independentNodeIDs, &nidCopy),
				SortOrder: idx,
			})
		}
		_, _ = db.DB.NewInsert().Model(&links).Exec(r.Context())
		_, _ = db.DB.NewInsert().Model(&endpoints).Exec(r.Context())
	}

	// 人工建号同步走正表投影 + Agent 下发（手填 uuid 也能自动上机）。
	syncManualUserDeployments(r.Context(), user.ID)

	// 重新加载节点与端点用于组装返回值
	_ = db.DB.NewSelect().Model(user).
		Relation("Nodes").
		Relation("Endpoints", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.Order("endpoint.sort_order ASC", "endpoint.id ASC")
		}).
		Relation("Endpoints.Node").
		Where("id = ?", user.ID).
		Scan(r.Context())

	RespondJSON(w, http.StatusOK, toUserRead(user))
}

func ListUsers(w http.ResponseWriter, r *http.Request) {
	var users []*model.User
	err := db.DB.NewSelect().Model(&users).
		Relation("Nodes").
		Relation("Endpoints", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.Order("endpoint.sort_order ASC", "endpoint.id ASC")
		}).
		Relation("Endpoints.Node").
		Scan(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var res []UserReadResp
	for _, u := range users {
		res = append(res, toUserRead(u))
	}
	if res == nil {
		res = []UserReadResp{}
	}
	attachDownloadStats(r.Context(), users, res)
	RespondJSON(w, http.StatusOK, res)
}

func GetUser(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}

	var user model.User
	err = db.DB.NewSelect().Model(&user).
		Relation("Nodes").
		Relation("Endpoints", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.Order("endpoint.sort_order ASC", "endpoint.id ASC")
		}).
		Relation("Endpoints.Node").
		Where("?TableAlias.id = ?", id).
		Scan(r.Context())
	if err != nil {
		RespondError(w, http.StatusNotFound, "User not found")
		return
	}

	response := []UserReadResp{toUserRead(&user)}
	attachDownloadStats(r.Context(), []*model.User{&user}, response)
	RespondJSON(w, http.StatusOK, response[0])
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
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}

	var user model.User
	if err := db.DB.NewSelect().Model(&user).Relation("Nodes").Where("?TableAlias.id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "User not found")
		return
	}

	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	if tok, ok := body["token"].(string); ok && tok != "" && tok != user.Token {
		exists, _ := db.DB.NewSelect().Model((*model.User)(nil)).Where("token = ? AND id != ?", tok, id).Exists(r.Context())
		if exists {
			RespondError(w, http.StatusBadRequest, "Token already exists")
			return
		}
		user.Token = tok
	}

	if name, ok := body["name"].(string); ok {
		user.Name = name
	}
	if active, ok := body["is_active"].(bool); ok {
		user.IsActive = active
		user.Status = map[bool]string{true: "active", false: "disabled"}[active]
	}
	if status, ok := body["status"].(string); ok && (status == "active" || status == "disabled") {
		user.Status = status
		user.IsActive = status == "active"
	}
	if u, ok := body["uuid"].(string); ok {
		trimmed := strings.TrimSpace(u)
		if trimmed == "" {
			user.UUID = nil
		} else {
			if !isValidUUID(trimmed) {
				RespondError(w, http.StatusBadRequest, "invalid uuid: must be a UUID")
				return
			}
			user.UUID = &trimmed
		}
	}
	if p, ok := body["password"].(string); ok {
		user.Password = &p
	}
	if lp, ok := body["login_password"].(string); ok {
		trimmed := strings.TrimSpace(lp)
		if trimmed == "" {
			user.PasswordHash = nil
		} else if hash, err := hashLoginPassword(trimmed); err == nil {
			user.PasswordHash = &hash
		} else {
			RespondError(w, http.StatusBadRequest, "login_password 哈希失败")
			return
		}
	}
	if r, ok := body["remark"].(string); ok {
		user.Remark = &r
	}
	if raw, exists := body["independent_node_ids"]; exists {
		var ids []int64
		if list, ok := raw.([]any); ok {
			for _, item := range list {
				if f, ok := item.(float64); ok {
					ids = append(ids, int64(f))
				}
			}
		}
		if len(ids) == 0 {
			user.IndependentNodeIDs = nil
		} else {
			b, _ := json.Marshal(ids)
			s := string(b)
			user.IndependentNodeIDs = &s
		}
	}

	if rawExtID, exists := body["external_id"]; exists {
		if rawExtID == nil {
			user.ExternalID = nil
		} else if extStr, ok := rawExtID.(string); ok {
			trimmed := strings.TrimSpace(extStr)
			if trimmed == "" {
				user.ExternalID = nil
			} else {
				exists, _ := db.DB.NewSelect().Model((*model.User)(nil)).Where("external_id = ? AND id != ?", trimmed, id).Exists(r.Context())
				if exists {
					RespondError(w, http.StatusBadRequest, fmt.Sprintf("external_id '%s' already exists", trimmed))
					return
				}
				user.ExternalID = &trimmed
			}
		}
	}

	if rawOverride, exists := body["config_override"]; exists {
		if rawOverride == nil {
			user.ConfigOverride = nil
		} else if str, ok := rawOverride.(string); ok {
			norm, err := parseAndValidateConfigOverride(str)
			if err != nil {
				RespondError(w, http.StatusBadRequest, err.Error())
				return
			}
			user.ConfigOverride = norm
		}
	}

	// 模板分支更新
	if rawBranchID, exists := body["template_branch_id"]; exists {
		if rawBranchID == nil {
			user.TemplateBranchID = nil
		} else if f, ok := rawBranchID.(float64); ok {
			id := int64(f)
			if id > 0 {
				// 验证分支存在
				exists, _ := db.DB.NewSelect().Model((*model.TemplateBranch)(nil)).Where("id = ?", id).Exists(r.Context())
				if !exists {
					RespondError(w, http.StatusBadRequest, "Template branch not found")
					return
				}
				user.TemplateBranchID = &id
			} else {
				user.TemplateBranchID = nil
			}
		}
	}

	// 端点与节点更新
	if rawEndpoints, exists := body["endpoints"]; exists {
		// Validate before deleting the old endpoint rows. A TUIC endpoint
		// without its credential password is not a valid configuration.
		if epList, ok := rawEndpoints.([]any); ok {
			for _, item := range epList {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				var nodeID int64
				if f, ok := m["node_id"].(float64); ok {
					nodeID = int64(f)
				}
				var password *string
				if raw, present := m["password"]; present {
					if value, ok := raw.(string); ok {
						password = &value
					}
				}
				if err := validateEndpointCredential(r.Context(), nodeID, password); err != nil {
					RespondError(w, http.StatusBadRequest, err.Error())
					return
				}
			}
		}
		_, _ = db.DB.NewDelete().Model((*model.Endpoint)(nil)).Where("user_id = ?", id).Exec(r.Context())
		_, _ = db.DB.NewDelete().Model((*model.UserNodeLink)(nil)).Where("user_id = ?", id).Exec(r.Context())
		user.NodeOrder = nil

		if epList, ok := rawEndpoints.([]any); ok && len(epList) > 0 {
			var endpoints []*model.Endpoint
			var nodeIDs []int64
			nodeSeen := make(map[int64]bool)
			independentNodeIDs := user.GetIndependentNodeIDs()

			for idx, item := range epList {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				var nodeID int64
				if f, ok := m["node_id"].(float64); ok {
					nodeID = int64(f)
				}
				if nodeID <= 0 {
					continue
				}

				tag, _ := m["tag"].(string)
				tag = strings.TrimSpace(tag)
				if tag == "" {
					var n model.Node
					if err := db.DB.NewSelect().Model(&n).Where("id = ?", nodeID).Scan(r.Context()); err == nil {
						tag = n.Tag
						if tag == "" {
							tag = n.NodeName
						}
					}
				}

				var rawUUID *string
				if uStr, ok := m["uuid"].(string); ok && strings.TrimSpace(uStr) != "" {
					trimmed := strings.TrimSpace(uStr)
					rawUUID = &trimmed
				}
				uuidDefault := user.Token
				if user.UUID != nil && strings.TrimSpace(*user.UUID) != "" {
					uuidDefault = *user.UUID
				}
				epUUID := resolveEndpointUUID(rawUUID, uuidDefault)

				var epPwd *string
				if pStr, ok := m["password"].(string); ok && strings.TrimSpace(pStr) != "" {
					trimmed := strings.TrimSpace(pStr)
					epPwd = &trimmed
				}

				isActive := true
				if act, ok := m["is_active"].(bool); ok {
					isActive = act
				}
				var isURLTestInput *bool
				if value, ok := m["is_urltest"].(bool); ok {
					isURLTestInput = &value
				}

				sortOrder := idx
				if so, ok := m["sort_order"].(float64); ok {
					sortOrder = int(so)
				}

				var epRemark *string
				if rm, ok := m["remark"].(string); ok && strings.TrimSpace(rm) != "" {
					trimmed := strings.TrimSpace(rm)
					epRemark = &trimmed
				}

				var epNodeID *int64
				if nodeID > 0 {
					epNodeID = &nodeID
				}
				endpoints = append(endpoints, &model.Endpoint{
					UserID:    id,
					NodeID:    epNodeID,
					Tag:       tag,
					UUID:      epUUID,
					Password:  epPwd,
					Status:    "active",
					IsActive:  isActive,
					IsURLTest: endpointURLTestValue(isURLTestInput, independentNodeIDs, epNodeID),
					SortOrder: sortOrder,
					Remark:    epRemark,
				})

				if !nodeSeen[nodeID] {
					nodeIDs = append(nodeIDs, nodeID)
					nodeSeen[nodeID] = true
				}
			}

			if len(endpoints) > 0 {
				_, _ = db.DB.NewInsert().Model(&endpoints).Exec(r.Context())
			}
			if len(nodeIDs) > 0 {
				var links []*model.UserNodeLink
				for _, nid := range nodeIDs {
					links = append(links, &model.UserNodeLink{UserID: id, NodeID: nid})
				}
				_, _ = db.DB.NewInsert().Model(&links).Exec(r.Context())
				b, _ := json.Marshal(nodeIDs)
				s := string(b)
				user.NodeOrder = &s
			}
		}
	} else if rawNodeIDs, exists := body["node_ids"]; exists {
		if idsList, ok := rawNodeIDs.([]any); ok {
			for _, item := range idsList {
				if f, ok := item.(float64); ok {
					if err := validateEndpointCredential(r.Context(), int64(f), user.Password); err != nil {
						RespondError(w, http.StatusBadRequest, err.Error())
						return
					}
				}
			}
		}
		if rawNodeIDs == nil {
			_, _ = db.DB.NewDelete().Model((*model.UserNodeLink)(nil)).Where("user_id = ?", id).Exec(r.Context())
			_, _ = db.DB.NewDelete().Model((*model.Endpoint)(nil)).Where("user_id = ?", id).Exec(r.Context())
			user.NodeOrder = nil
		} else if idsList, ok := rawNodeIDs.([]any); ok {
			var newIDs []int64
			for _, item := range idsList {
				if f, ok := item.(float64); ok {
					newIDs = append(newIDs, int64(f))
				}
			}

			// 重建 UserNodeLink 与 Endpoint
			_, _ = db.DB.NewDelete().Model((*model.UserNodeLink)(nil)).Where("user_id = ?", id).Exec(r.Context())
			_, _ = db.DB.NewDelete().Model((*model.Endpoint)(nil)).Where("user_id = ?", id).Exec(r.Context())
			if len(newIDs) > 0 {
				var links []*model.UserNodeLink
				var endpoints []*model.Endpoint
				independentNodeIDs := user.GetIndependentNodeIDs()
				uUUID := ""
				if user.UUID != nil && isValidUUID(*user.UUID) {
					uUUID = strings.TrimSpace(*user.UUID)
				}
				if uUUID == "" {
					uUUID = uuid.New().String()
				}
				for idx, nid := range newIDs {
					links = append(links, &model.UserNodeLink{UserID: id, NodeID: nid})
					var n model.Node
					tag := fmt.Sprintf("Node-%d", nid)
					if err := db.DB.NewSelect().Model(&n).Where("id = ?", nid).Scan(r.Context()); err == nil {
						tag = n.Tag
						if tag == "" {
							tag = n.NodeName
						}
					}
					nidCopy := nid
					endpoints = append(endpoints, &model.Endpoint{
						UserID:    id,
						NodeID:    &nidCopy,
						Tag:       tag,
						UUID:      uUUID,
						Password:  user.Password,
						Status:    "active",
						IsActive:  true,
						IsURLTest: endpointURLTestValue(nil, independentNodeIDs, &nidCopy),
						SortOrder: idx,
					})
				}
				_, _ = db.DB.NewInsert().Model(&links).Exec(r.Context())
				_, _ = db.DB.NewInsert().Model(&endpoints).Exec(r.Context())
				b, _ := json.Marshal(newIDs)
				s := string(b)
				user.NodeOrder = &s
			} else {
				user.NodeOrder = nil
			}
		}
	}

	if _, err := db.DB.NewUpdate().Model(&user).Where("id = ?", id).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// 兼容管理口写 legacy endpoints，正表投影 + Agent 下发同步跟上，
	// 让手填的 uuid/password 也能自动上机（best-effort，不阻塞返回）。
	syncManualUserDeployments(r.Context(), id)

	// 重新拉取关系
	_ = db.DB.NewSelect().Model(&user).
		Relation("Nodes").
		Relation("Endpoints", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.Order("endpoint.sort_order ASC", "endpoint.id ASC")
		}).
		Relation("Endpoints.Node").
		Where("?TableAlias.id = ?", id).
		Scan(r.Context())
	response := []UserReadResp{toUserRead(&user)}
	attachDownloadStats(r.Context(), []*model.User{&user}, response)
	RespondJSON(w, http.StatusOK, response[0])
}

func DeleteUser(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}

	var creds []*model.Credential
	_ = db.ProjectLegacyUser(r.Context(), id)
	_ = db.DB.NewSelect().Model(&creds).Column("id").Where("user_id = ?", id).Scan(r.Context())

	res, err := db.DB.NewDelete().Model((*model.User)(nil)).Where("id = ?", id).Exec(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	rows, _ := res.RowsAffected()
	if rows == 0 {
		RespondError(w, http.StatusNotFound, "User not found")
		return
	}

	_, _ = db.DB.NewDelete().Model((*model.UserNodeLink)(nil)).Where("user_id = ?", id).Exec(r.Context())
	_, _ = db.DB.NewDelete().Model((*model.Endpoint)(nil)).Where("user_id = ?", id).Exec(r.Context())
	for _, c := range creds {
		if c != nil && c.ID != "" {
			_ = db.RevokeCredential(r.Context(), c.ID)
		}
	}
	RespondJSON(w, http.StatusOK, map[string]string{
		"message": fmt.Sprintf("User %d deleted successfully", id),
	})
}

func ListUserEndpoints(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}
	var endpoints []*model.Endpoint
	err = db.DB.NewSelect().Model(&endpoints).
		Relation("Node").
		Where("user_id = ?", id).
		Order("sort_order ASC", "id ASC").
		Scan(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var res []EndpointReadResp
	for _, ep := range endpoints {
		res = append(res, toEndpointRead(ep))
	}
	if res == nil {
		res = []EndpointReadResp{}
	}
	RespondJSON(w, http.StatusOK, res)
}

func AddUserEndpoint(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	userID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}

	var user model.User
	if err := db.DB.NewSelect().Model(&user).Where("id = ?", userID).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "User not found")
		return
	}

	var req EndpointInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	var nodeIDPtr *int64
	var defaultTag string
	if req.NodeID != nil && *req.NodeID > 0 {
		var node model.Node
		if err := db.DB.NewSelect().Model(&node).Where("id = ?", *req.NodeID).Scan(r.Context()); err != nil {
			RespondError(w, http.StatusBadRequest, "Node not found")
			return
		}
		nodeIDPtr = req.NodeID
		defaultTag = node.Tag
		if defaultTag == "" {
			defaultTag = node.NodeName
		}
	}

	tag := strings.TrimSpace(req.Tag)
	if tag == "" {
		tag = defaultTag
	}
	if tag == "" {
		RespondError(w, http.StatusBadRequest, "tag is required")
		return
	}

	if req.UUID != nil && strings.TrimSpace(*req.UUID) != "" && !isValidUUID(*req.UUID) {
		RespondError(w, http.StatusBadRequest, "invalid uuid: must be a UUID")
		return
	}
	uuidDefault := user.Token
	if user.UUID != nil && strings.TrimSpace(*user.UUID) != "" {
		uuidDefault = *user.UUID
	}
	epUUID := resolveEndpointUUID(req.UUID, uuidDefault)
	isURLTest := endpointURLTestValue(req.IsURLTest, user.GetIndependentNodeIDs(), nodeIDPtr)
	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}
	sortOrder := 0
	if req.SortOrder != nil {
		sortOrder = *req.SortOrder
	} else {
		count, _ := db.DB.NewSelect().Model((*model.Endpoint)(nil)).Where("user_id = ?", userID).Count(r.Context())
		sortOrder = count
	}
	if nodeIDPtr != nil {
		if err := validateEndpointCredential(r.Context(), *nodeIDPtr, req.Password); err != nil {
			RespondError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	status := "active"
	if req.Status != nil && *req.Status != "" {
		status = *req.Status
	} else if nodeIDPtr == nil {
		status = "pending_binding"
	}

	ep := &model.Endpoint{
		UserID:    userID,
		NodeID:    nodeIDPtr,
		Tag:       tag,
		UUID:      epUUID,
		Username:  req.Username,
		Password:  req.Password,
		Status:    status,
		Country:   req.Country,
		IsActive:  isActive,
		IsURLTest: isURLTest,
		SortOrder: sortOrder,
		Remark:    req.Remark,
	}

	if _, err := db.DB.NewInsert().Model(ep).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	syncManualUserDeployments(r.Context(), userID)

	_ = db.DB.NewSelect().Model(ep).Relation("Node").Where("endpoint.id = ?", ep.ID).Scan(r.Context())
	RespondJSON(w, http.StatusOK, toEndpointRead(ep))
}

func UpdateUserEndpoint(w http.ResponseWriter, r *http.Request) {
	epIDStr := chi.URLParam(r, "epId")
	epID, err := strconv.ParseInt(epIDStr, 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid endpoint ID")
		return
	}

	var ep model.Endpoint
	if err := db.DB.NewSelect().Model(&ep).Where("id = ?", epID).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "Endpoint not found")
		return
	}

	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	if nidVal, exists := body["node_id"]; exists {
		if nidVal == nil {
			ep.NodeID = nil
		} else if f, ok := nidVal.(float64); ok {
			nid := int64(f)
			if nid > 0 {
				ep.NodeID = &nid
			} else {
				ep.NodeID = nil
			}
		}
	}
	if status, ok := body["status"].(string); ok && status != "" {
		ep.Status = status
	}
	if uname, ok := body["username"].(string); ok {
		ep.Username = &uname
	}
	if ctry, ok := body["country"].(string); ok {
		ep.Country = &ctry
	}
	if tag, ok := body["tag"].(string); ok && strings.TrimSpace(tag) != "" {
		ep.Tag = strings.TrimSpace(tag)
	}
	if u, ok := body["uuid"].(string); ok && strings.TrimSpace(u) != "" {
		trimmed := strings.TrimSpace(u)
		if !isValidUUID(trimmed) {
			RespondError(w, http.StatusBadRequest, "invalid uuid: must be a UUID")
			return
		}
		ep.UUID = trimmed
	}
	if value, ok := body["is_urltest"].(bool); ok {
		ep.IsURLTest = &value
	}
	if pwd, ok := body["password"].(string); ok {
		ep.Password = &pwd
	}
	if active, ok := body["is_active"].(bool); ok {
		ep.IsActive = active
	}
	if so, ok := body["sort_order"].(float64); ok {
		ep.SortOrder = int(so)
	}
	if r, ok := body["remark"].(string); ok {
		ep.Remark = &r
	}
	if ep.NodeID != nil {
		if err := validateEndpointCredential(r.Context(), *ep.NodeID, ep.Password); err != nil {
			RespondError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	if _, err := db.DB.NewUpdate().Model(&ep).Where("id = ?", epID).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	syncManualUserDeployments(r.Context(), ep.UserID)

	_ = db.DB.NewSelect().Model(&ep).Relation("Node").Where("endpoint.id = ?", epID).Scan(r.Context())
	RespondJSON(w, http.StatusOK, toEndpointRead(&ep))
}

func DeleteUserEndpoint(w http.ResponseWriter, r *http.Request) {
	epIDStr := chi.URLParam(r, "epId")
	epID, err := strconv.ParseInt(epIDStr, 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid endpoint ID")
		return
	}

	var doomed model.Endpoint
	_ = db.DB.NewSelect().Model(&doomed).Where("id = ?", epID).Scan(r.Context())

	res, err := db.DB.NewDelete().Model((*model.Endpoint)(nil)).Where("id = ?", epID).Exec(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		RespondError(w, http.StatusNotFound, "Endpoint not found")
		return
	}
	if doomed.NodeID != nil {
		var m model.LegacyMigrationMap
		if err := db.DB.NewSelect().Model(&m).Where("legacy_endpoint_id = ?", epID).Scan(r.Context()); err == nil && m.CredentialID != "" {
			createDesiredDeployments(r.Context(), m.CredentialID, *doomed.NodeID, model.CredentialStatusRevoked)
		}
	}
	if doomed.UserID > 0 {
		_, _ = db.SyncLegacyUserGrants(r.Context(), doomed.UserID)
	}

	RespondJSON(w, http.StatusOK, map[string]string{
		"message": fmt.Sprintf("Endpoint %d deleted successfully", epID),
	})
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
	ID         string     `json:"id"`
	EndpointID int64      `json:"endpointId"`
	EndpointTag string    `json:"endpointTag,omitempty"`
	Status     string     `json:"status"`
	Format     *string    `json:"format,omitempty"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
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
	_ = db.DB.NewSelect().Model(&grants).
		Relation("Endpoint").
		Where("ag.user_id = ?", userID).
		Order("ag.endpoint_id ASC", "ag.id ASC").
		Scan(r.Context())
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

	nodeByID := map[int64]*model.Node{}
	if len(endpointIDs) > 0 {
		ids := make([]int64, 0, len(endpointIDs))
		for id := range endpointIDs {
			ids = append(ids, id)
		}
		var nodes []*model.Node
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
				ID:          g.ID,
				EndpointID:  g.EndpointID,
				EndpointTag: tag,
				Status:      g.Status,
				Format:      g.Format,
				ExpiresAt:   g.ExpiresAt,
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
	// expired or other non-usable active
	if c.Status == model.CredentialStatusActive && !c.IsUsable(time.Now().UTC()) {
		if hasAppliedActiveAny {
			return "expired_online"
		}
		return "expired_offline"
	}
	return "unknown"
}
