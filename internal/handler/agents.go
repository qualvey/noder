package handler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/model"
)

var agentIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func agentRandomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func isAgentOnline(agent *model.AgentNode) bool {
	// 就绪语义（决定3：阻塞）：连接在线 && xray 在线。
	// unknown 按离线处理，即 xray_status 非 online 或 xray_updated_at 超期都视为未就绪。
	return isAgentConnOnline(agent) && isXrayOnline(agent)
}

func isAgentConnOnline(agent *model.AgentNode) bool {
	if agent == nil || agent.Status == "disabled" || agent.LastHeartbeatAt == nil {
		return false
	}
	cutoff := time.Now().UTC().Add(-90 * time.Second)
	return agent.LastHeartbeatAt.After(cutoff)
}

func isXrayOnline(agent *model.AgentNode) bool {
	if agent == nil || agent.Status == "disabled" {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(agent.XrayStatus), "online") {
		return false
	}
	if agent.XrayUpdatedAt == nil {
		return false
	}
	cutoff := time.Now().UTC().Add(-90 * time.Second)
	return agent.XrayUpdatedAt.After(cutoff)
}

// agentDisplayState 三态（+ disabled 管理态）：
// disabled > offline（连接不存活） > xray_offline（连接活、xray 不活/unknown） > online
func agentDisplayState(agent *model.AgentNode) string {
	if agent != nil && agent.Status == "disabled" {
		return "disabled"
	}
	if !isAgentConnOnline(agent) {
		return "offline"
	}
	if !isXrayOnline(agent) {
		return "xray_offline"
	}
	return "online"
}

func RegisterAgentAdminRoutes(r chi.Router) {
	r.Route("/api/agents", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Get("/", ListAgents)
		r.Post("/", CreateAgent)
		r.Get("/{id}", GetAgent)
		r.Put("/{id}", UpdateAgent)
		r.Delete("/{id}", DeleteAgent)
		r.Post("/{id}/token/rotate", RotateAgentToken)
		r.Get("/{id}/bindings", ListAgentBindings)
		r.Post("/{id}/bindings", AddAgentBindings)
		r.Delete("/{id}/bindings/{endpointId}", RemoveAgentBinding)
		r.Get("/{id}/deployments", ListAgentDeployments)
		r.Post("/{id}/install-token", CreateAgentInstallToken)
		r.Get("/{id}/install-tokens", ListAgentInstallTokens)
		r.Delete("/{id}/install-tokens/{tokenID}", RevokeAgentInstallToken)
		r.Delete("/install-tokens/{tokenID}", RevokeAgentInstallToken)
	})
	r.Route("/api/endpoints", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Get("/{id}/bindings", ListEndpointBindings)
		r.Post("/{id}/bindings", AddEndpointBindings)
		r.Delete("/{id}/bindings/{agentId}", RemoveEndpointBinding)
	})
}

type agentListItem struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	Status           string     `json:"status"`
	State            string     `json:"state"`
	OverallStatus    string     `json:"overall_status"`
	HealthDimensions string     `json:"health_dimensions"`
	ConfigRevision   string     `json:"config_revision"`
	TopologyConfig   string     `json:"topology_config,omitempty"`
	LastHeartbeatAt  *time.Time `json:"last_heartbeat_at,omitempty"`
	IsOnline         bool       `json:"is_online"`
	XrayStatus       string     `json:"xray_status"`
	XrayOnline       bool       `json:"xray_online"`
	XrayUpdatedAt    *time.Time `json:"xray_updated_at,omitempty"`
	Metadata         string     `json:"metadata"`
	BindingCount     int        `json:"binding_count"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

func ListAgents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	statusFilter := strings.TrimSpace(q.Get("status"))
	stateFilter := strings.ToLower(strings.TrimSpace(q.Get("state")))
	keyword := strings.TrimSpace(q.Get("q"))
	page, _ := strconv.Atoi(q.Get("page"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := (page - 1) * limit

	buildItems := func(agents []*model.AgentNode, bindingCounts map[string]int) []agentListItem {
		items := make([]agentListItem, 0, len(agents))
		for _, a := range agents {
			items = append(items, agentListItem{
				ID:               a.ID,
				Name:             a.Name,
				Status:           a.Status,
				State:            agentDisplayState(a),
				OverallStatus:    a.OverallStatus,
				HealthDimensions: a.HealthDimensions,
				ConfigRevision:   a.ConfigRevision,
				TopologyConfig:   a.TopologyConfig,
				LastHeartbeatAt:  a.LastHeartbeatAt,
				IsOnline:         isAgentOnline(a),
				XrayStatus:       a.XrayStatus,
				XrayOnline:       isXrayOnline(a),
				XrayUpdatedAt:    a.XrayUpdatedAt,
				Metadata:         a.Metadata,
				BindingCount:     bindingCounts[a.ID],
				CreatedAt:        a.CreatedAt,
				UpdatedAt:        a.UpdatedAt,
			})
		}
		if items == nil {
			items = []agentListItem{}
		}
		return items
	}
	loadBindingCounts := func() map[string]int {
		bindingCounts := make(map[string]int)
		type row struct {
			AgentID string `bun:"agent_node_id"`
			Cnt     int    `bun:"cnt"`
		}
		var rows []row
		_ = db.DB.NewSelect().TableExpr("endpoint_agent_bindings").
			ColumnExpr("agent_node_id").
			ColumnExpr("COUNT(*) AS cnt").
			Where("status = ?", "active").
			Group("agent_node_id").
			Scan(r.Context(), &rows)
		for _, row := range rows {
			bindingCounts[row.AgentID] = row.Cnt
		}
		return bindingCounts
	}

	// ?state=online|xray_offline|offline|disabled 按派生三态过滤。
	// 派生值无法下推 SQL，fleet 很小（admin 列表 limit<=100），全量拉回内存过滤再分页。
	if stateFilter != "" {
		var agents []*model.AgentNode
		sel := db.DB.NewSelect().Model(&agents)
		if statusFilter != "" {
			sel = sel.Where("status = ?", statusFilter)
		}
		if keyword != "" {
			sel = sel.Where("(id LIKE ? OR name LIKE ?)", "%"+keyword+"%", "%"+keyword+"%")
		}
		sel = sel.OrderExpr("CASE status WHEN 'online' THEN 0 WHEN 'offline' THEN 1 WHEN 'disabled' THEN 2 ELSE 3 END ASC, updated_at DESC, id ASC")
		if err := sel.Scan(r.Context()); err != nil {
			RespondError(w, http.StatusInternalServerError, err.Error())
			return
		}
		filtered := agents[:0]
		for _, a := range agents {
			if agentDisplayState(a) == stateFilter {
				filtered = append(filtered, a)
			}
		}
		total := len(filtered)
		end := offset + limit
		if offset > total {
			offset = total
		}
		if end > total {
			end = total
		}
		items := buildItems(filtered[offset:end], loadBindingCounts())
		RespondJSON(w, http.StatusOK, map[string]any{
			"code":    0,
			"message": "success",
			"data": map[string]any{
				"total": total,
				"items": items,
				"page":  page,
				"limit": limit,
			},
		})
		return
	}

	var agents []*model.AgentNode
	sel := db.DB.NewSelect().Model(&agents)
	if statusFilter != "" {
		sel = sel.Where("status = ?", statusFilter)
	}
	if keyword != "" {
		sel = sel.Where("(id LIKE ? OR name LIKE ?)", "%"+keyword+"%", "%"+keyword+"%")
	}
	// status online first, then updated_at desc, id asc
	sel = sel.OrderExpr("CASE status WHEN 'online' THEN 0 WHEN 'offline' THEN 1 WHEN 'disabled' THEN 2 ELSE 3 END ASC, updated_at DESC, id ASC").
		Limit(limit).Offset(offset)
	if err := sel.Scan(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	total, _ := db.DB.NewSelect().Model((*model.AgentNode)(nil)).Count(r.Context())
	// binding counts per agent
	bindingCounts := loadBindingCounts()
	items := buildItems(agents, bindingCounts)
	RespondJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"total": total,
			"items": items,
			"page":  page,
			"limit": limit,
		},
	})
}

func CreateAgent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID             *string          `json:"id"`
		Name           *string          `json:"name"`
		TopologyConfig *json.RawMessage `json:"topology_config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	name := ""
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
	}
	if name == "" {
		RespondError(w, http.StatusBadRequest, "name is required (1..64)")
		return
	}
	if len(name) > 64 {
		RespondError(w, http.StatusBadRequest, "name too long (max 64)")
		return
	}
	id := ""
	if req.ID != nil && strings.TrimSpace(*req.ID) != "" {
		id = strings.TrimSpace(*req.ID)
		if !agentIDPattern.MatchString(id) {
			RespondError(w, http.StatusBadRequest, "id must match ^[a-zA-Z0-9_-]{1,64}$")
			return
		}
		exists, _ := db.DB.NewSelect().Model((*model.AgentNode)(nil)).Where("id = ?", id).Exists(r.Context())
		if exists {
			RespondJSON(w, http.StatusConflict, map[string]any{"code": 40901, "error": "AGENT_ID_CONFLICT", "message": fmt.Sprintf("agent id '%s' already exists", id)})
			return
		}
	} else {
		id = uuid.NewString()
	}

	topoCfgStr := "{}"
	configRev := "0"
	if req.TopologyConfig != nil && len(*req.TopologyConfig) > 0 {
		raw := *req.TopologyConfig
		var rawStr string
		if err := json.Unmarshal(raw, &rawStr); err == nil {
			var test any
			if err := json.Unmarshal([]byte(rawStr), &test); err != nil {
				RespondError(w, http.StatusBadRequest, "invalid topology_config JSON")
				return
			}
			topoCfgStr = rawStr
		} else {
			var test any
			if err := json.Unmarshal(raw, &test); err != nil {
				RespondError(w, http.StatusBadRequest, "invalid topology_config JSON")
				return
			}
			topoCfgStr = string(raw)
		}
		if topoCfgStr != "{}" && strings.TrimSpace(topoCfgStr) != "" {
			configRev = strconv.FormatInt(time.Now().UnixMilli(), 10)
		}
	}

	token := "agt_live_" + agentRandomHex(16)
	now := time.Now().UTC()
	agent := &model.AgentNode{
		ID:                     id,
		Name:                   name,
		ControlTokenCiphertext: &token,
		Status:                 "offline",
		TopologyConfig:         topoCfgStr,
		ConfigRevision:         configRev,
		OverallStatus:          "unknown",
		HealthDimensions:       "{}",
		XrayStatus:             "unknown",
		Metadata:               "{}",
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if _, err := db.DB.NewInsert().Model(agent).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"id":                agent.ID,
			"name":              agent.Name,
			"status":            agent.Status,
			"control_token":     token,
			"topology_config":   agent.TopologyConfig,
			"config_revision":   agent.ConfigRevision,
			"overall_status":    agent.OverallStatus,
			"health_dimensions": agent.HealthDimensions,
			"created_at":        agent.CreatedAt,
			"updated_at":        agent.UpdatedAt,
		},
	})
}

func GetAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if strings.TrimSpace(id) == "" {
		RespondError(w, http.StatusBadRequest, "id is required")
		return
	}
	var agent model.AgentNode
	if err := db.DB.NewSelect().Model(&agent).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}
	bindingCount, _ := db.DB.NewSelect().Model((*model.EndpointAgentBinding)(nil)).Where("agent_node_id = ? AND status = ?", id, "active").Count(r.Context())
	RespondJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"id":                agent.ID,
			"name":              agent.Name,
			"status":            agent.Status,
			"state":             agentDisplayState(&agent),
			"overall_status":    agent.OverallStatus,
			"health_dimensions": agent.HealthDimensions,
			"config_revision":   agent.ConfigRevision,
			"topology_config":   agent.TopologyConfig,
			"last_heartbeat_at": agent.LastHeartbeatAt,
			"is_online":         isAgentOnline(&agent),
			"xray_status":       agent.XrayStatus,
			"xray_online":       isXrayOnline(&agent),
			"xray_updated_at":   agent.XrayUpdatedAt,
			"metadata":          agent.Metadata,
			"binding_count":     bindingCount,
			"created_at":        agent.CreatedAt,
			"updated_at":        agent.UpdatedAt,
		},
	})
}

func UpdateAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var agent model.AgentNode
	if err := db.DB.NewSelect().Model(&agent).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}
	var req struct {
		Name           *string          `json:"name"`
		Status         *string          `json:"status"`
		TopologyConfig *json.RawMessage `json:"topology_config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	updated := false
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			RespondError(w, http.StatusBadRequest, "name cannot be empty")
			return
		}
		if len(name) > 64 {
			RespondError(w, http.StatusBadRequest, "name too long (max 64)")
			return
		}
		agent.Name = name
		updated = true
	}
	if req.Status != nil {
		s := strings.ToLower(strings.TrimSpace(*req.Status))
		if s != "online" && s != "offline" && s != "disabled" {
			RespondError(w, http.StatusBadRequest, "status must be online|offline|disabled")
			return
		}
		agent.Status = s
		updated = true
	}
	if req.TopologyConfig != nil {
		raw := *req.TopologyConfig
		var topoCfgStr string
		var rawStr string
		if err := json.Unmarshal(raw, &rawStr); err == nil {
			var test any
			if err := json.Unmarshal([]byte(rawStr), &test); err != nil {
				RespondError(w, http.StatusBadRequest, "invalid topology_config JSON")
				return
			}
			topoCfgStr = rawStr
		} else {
			var test any
			if err := json.Unmarshal(raw, &test); err != nil {
				RespondError(w, http.StatusBadRequest, "invalid topology_config JSON")
				return
			}
			topoCfgStr = string(raw)
		}
		agent.TopologyConfig = topoCfgStr
		nowMilli := time.Now().UnixMilli()
		if prev, err := strconv.ParseInt(agent.ConfigRevision, 10, 64); err == nil && nowMilli <= prev {
			nowMilli = prev + 1
		}
		agent.ConfigRevision = strconv.FormatInt(nowMilli, 10)
		updated = true
	}
	if !updated {
		RespondError(w, http.StatusBadRequest, "no fields to update")
		return
	}
	agent.UpdatedAt = time.Now().UTC()
	if _, err := db.DB.NewUpdate().Model(&agent).Where("id = ?", id).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"id":                agent.ID,
			"name":              agent.Name,
			"status":            agent.Status,
			"state":             agentDisplayState(&agent),
			"overall_status":    agent.OverallStatus,
			"health_dimensions": agent.HealthDimensions,
			"config_revision":   agent.ConfigRevision,
			"topology_config":   agent.TopologyConfig,
			"last_heartbeat_at": agent.LastHeartbeatAt,
			"is_online":         isAgentOnline(&agent),
			"xray_status":       agent.XrayStatus,
			"xray_online":       isXrayOnline(&agent),
			"xray_updated_at":   agent.XrayUpdatedAt,
			"metadata":          agent.Metadata,
			"created_at":        agent.CreatedAt,
			"updated_at":        agent.UpdatedAt,
		},
	})
}

func DeleteAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var agent model.AgentNode
	if err := db.DB.NewSelect().Model(&agent).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}
	force := r.URL.Query().Get("force") == "true"
	count, _ := db.DB.NewSelect().Model((*model.EndpointAgentBinding)(nil)).Where("agent_node_id = ? AND status = ?", id, "active").Count(r.Context())
	if count > 0 && !force {
		RespondJSON(w, http.StatusConflict, map[string]any{"code": 40903, "error": "BINDING_NOT_EMPTY", "message": fmt.Sprintf("agent has %d active bindings, use ?force=true to remove", count)})
		return
	}
	if force && count > 0 {
		_, _ = db.DB.NewDelete().Model((*model.EndpointAgentBinding)(nil)).Where("agent_node_id = ?", id).Exec(r.Context())
		// also clean deployments? keep history but remove future deployments
		_, _ = db.DB.NewDelete().Model((*model.CredentialDeployment)(nil)).Where("agent_node_id = ?", id).Exec(r.Context())
	}
	_, _ = db.DB.NewUpdate().Model((*model.AgentBootstrapToken)(nil)).
		Set("status = ?", string(bootstrapRevoked)).
		Set("updated_at = ?", time.Now().UTC()).
		Where("agent_node_id = ? AND status = ?", id, string(bootstrapActive)).Exec(r.Context())
	if _, err := db.DB.NewDelete().Model((*model.AgentNode)(nil)).Where("id = ?", id).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success"})
}

func RotateAgentToken(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var agent model.AgentNode
	if err := db.DB.NewSelect().Model(&agent).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}
	newToken := "agt_live_" + agentRandomHex(16)
	now := time.Now().UTC()
	agent.ControlTokenCiphertext = &newToken
	agent.UpdatedAt = now
	if _, err := db.DB.NewUpdate().Model(&agent).Column("control_token_ciphertext", "updated_at").Where("id = ?", id).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"id":            agent.ID,
			"control_token": newToken,
			"updated_at":    now,
		},
	})
}

// endpointAllowMultiAgent 全局开关（默认 false）：是否允许一个 endpoint 绑定多个 agent。
// 优先级：app_settings.endpoint_allow_multi_agent（true/1/yes/on）> 环境变量 ENDPOINT_ALLOW_MULTI_AGENT。
func endpointAllowMultiAgent(ctx context.Context) bool {
	var s model.AppSetting
	if err := db.DB.NewSelect().Model(&s).Where("key = ?", "endpoint_allow_multi_agent").Scan(ctx); err == nil {
		switch strings.TrimSpace(strings.ToLower(s.Value)) {
		case "true", "1", "yes", "on":
			return true
		default:
			return false
		}
	}
	return config.EndpointAllowMultiAgent
}

func eidConflictMessage(eid int64) string {
	return fmt.Sprintf("endpoint %d already bound to another agent (multi-agent disabled, set endpoint_allow_multi_agent=true to allow)", eid)
}

// bindings: agent -> endpoints

func ListAgentBindings(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	exists, _ := db.DB.NewSelect().Model((*model.AgentNode)(nil)).Where("id = ?", agentID).Exists(r.Context())
	if !exists {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}
	type row struct {
		EndpointID int64      `bun:"endpoint_id"`
		Status     string     `bun:"status"`
		LastSyncAt *time.Time `bun:"last_sync_at"`
		LastError  *string    `bun:"last_error"`
		Tag        string     `bun:"tag"`
		NodeName   string     `bun:"node_name"`
		Protocol   string     `bun:"protocol"`
		IsActive   bool       `bun:"is_active"`
	}
	var rows []row
	err := db.DB.NewSelect().
		TableExpr("endpoint_agent_bindings AS b").
		Join("JOIN node AS n ON n.id = b.endpoint_id").
		ColumnExpr("b.endpoint_id, b.status, b.last_sync_at, b.last_error").
		ColumnExpr("n.tag, n.node_name, n.protocol, n.is_active").
		Where("b.agent_node_id = ? AND b.status = ?", agentID, "active").
		OrderExpr("b.endpoint_id ASC").
		Scan(r.Context(), &rows)
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, map[string]any{
			"endpoint_id":   row.EndpointID,
			"endpoint_tag":  row.Tag,
			"endpoint_name": row.NodeName,
			"protocol":      row.Protocol,
			"is_active":     row.IsActive,
			"status":        row.Status,
			"last_sync_at":  row.LastSyncAt,
			"last_error":    row.LastError,
		})
	}
	RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success", "data": items})
}

func AddAgentBindings(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	exists, _ := db.DB.NewSelect().Model((*model.AgentNode)(nil)).Where("id = ?", agentID).Exists(r.Context())
	if !exists {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}
	var req struct {
		EndpointID  *int64  `json:"endpoint_id"`
		EndpointIDs []int64 `json:"endpoint_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	var ids []int64
	if req.EndpointID != nil && *req.EndpointID > 0 {
		ids = append(ids, *req.EndpointID)
	}
	ids = append(ids, req.EndpointIDs...)
	if len(ids) == 0 {
		RespondError(w, http.StatusBadRequest, "endpoint_id or endpoint_ids is required")
		return
	}
	// dedup
	seen := make(map[int64]bool)
	var uniq []int64
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		uniq = append(uniq, id)
	}
	if !endpointAllowMultiAgent(r.Context()) {
		for _, eid := range uniq {
			conflict, _ := db.DB.NewSelect().Model((*model.EndpointAgentBinding)(nil)).
				Where("endpoint_id = ? AND status = ? AND agent_node_id != ?", eid, "active", agentID).
				Exists(r.Context())
			if conflict {
				RespondJSON(w, http.StatusConflict, map[string]any{"code": 40904, "error": "MULTI_AGENT_NOT_ALLOWED", "message": eidConflictMessage(eid)})
				return
			}
		}
	}
	for _, eid := range uniq {
		exists, _ := db.DB.NewSelect().Model((*model.Node)(nil)).Where("id = ?", eid).Exists(r.Context())
		if !exists {
			RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40401, "error": "ENDPOINT_NOT_FOUND", "message": fmt.Sprintf("endpoint %d not found", eid)})
			return
		}
		binding := &model.EndpointAgentBinding{
			EndpointID:  eid,
			AgentNodeID: agentID,
			Status:      "active",
		}
		_, _ = db.DB.NewInsert().Model(binding).
			On("CONFLICT (endpoint_id, agent_node_id) DO UPDATE").
			Set("status = ?", "active").
			Exec(r.Context())
	}
	// return updated list
	ListAgentBindings(w, r)
}

func RemoveAgentBinding(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	endpointIDStr := chi.URLParam(r, "endpointId")
	eid, err := strconv.ParseInt(endpointIDStr, 10, 64)
	if err != nil || eid <= 0 {
		RespondError(w, http.StatusBadRequest, "invalid endpointId")
		return
	}
	_, _ = db.DB.NewDelete().Model((*model.EndpointAgentBinding)(nil)).Where("endpoint_id = ? AND agent_node_id = ?", eid, agentID).Exec(r.Context())
	RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success"})
}

// endpoint perspective

func ListEndpointBindings(w http.ResponseWriter, r *http.Request) {
	endpointIDStr := chi.URLParam(r, "id")
	eid, err := strconv.ParseInt(endpointIDStr, 10, 64)
	if err != nil || eid <= 0 {
		RespondError(w, http.StatusBadRequest, "invalid endpoint id")
		return
	}
	exists, _ := db.DB.NewSelect().Model((*model.Node)(nil)).Where("id = ?", eid).Exists(r.Context())
	if !exists {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40401, "error": "ENDPOINT_NOT_FOUND", "message": "endpoint not found"})
		return
	}
	type row struct {
		AgentID         string     `bun:"agent_id"`
		AgentName       string     `bun:"agent_name"`
		AgentStatus     string     `bun:"agent_status"`
		LastHeartbeatAt *time.Time `bun:"last_heartbeat_at"`
		XrayStatus      string     `bun:"xray_status"`
		XrayUpdatedAt   *time.Time `bun:"xray_updated_at"`
		Status          string     `bun:"status"`
		LastSyncAt      *time.Time `bun:"last_sync_at"`
		LastError       *string    `bun:"last_error"`
	}
	var rows []row
	err = db.DB.NewSelect().
		TableExpr("endpoint_agent_bindings AS b").
		Join("JOIN agent_nodes AS a ON a.id = b.agent_node_id").
		ColumnExpr("a.id AS agent_id, a.name AS agent_name, a.status AS agent_status, a.last_heartbeat_at, a.xray_status, a.xray_updated_at").
		ColumnExpr("b.status, b.last_sync_at, b.last_error").
		Where("b.endpoint_id = ? AND b.status = ?", eid, "active").
		OrderExpr("a.id ASC").
		Scan(r.Context(), &rows)
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		tmp := &model.AgentNode{
			Status:          row.AgentStatus,
			XrayStatus:      row.XrayStatus,
			XrayUpdatedAt:   row.XrayUpdatedAt,
			LastHeartbeatAt: row.LastHeartbeatAt,
		}
		items = append(items, map[string]any{
			"agent_id":          row.AgentID,
			"agent_name":        row.AgentName,
			"agent_status":      row.AgentStatus,
			"state":             agentDisplayState(tmp),
			"is_online":         isAgentOnline(tmp),
			"xray_status":       row.XrayStatus,
			"xray_online":       isXrayOnline(tmp),
			"xray_updated_at":   row.XrayUpdatedAt,
			"last_heartbeat_at": row.LastHeartbeatAt,
			"status":            row.Status,
			"last_sync_at":      row.LastSyncAt,
			"last_error":        row.LastError,
		})
	}
	RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success", "data": items})
}

func AddEndpointBindings(w http.ResponseWriter, r *http.Request) {
	endpointIDStr := chi.URLParam(r, "id")
	eid, err := strconv.ParseInt(endpointIDStr, 10, 64)
	if err != nil || eid <= 0 {
		RespondError(w, http.StatusBadRequest, "invalid endpoint id")
		return
	}
	exists, _ := db.DB.NewSelect().Model((*model.Node)(nil)).Where("id = ?", eid).Exists(r.Context())
	if !exists {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40401, "error": "ENDPOINT_NOT_FOUND", "message": "endpoint not found"})
		return
	}
	var req struct {
		AgentID  *string  `json:"agent_id"`
		AgentIDs []string `json:"agent_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	var ids []string
	if req.AgentID != nil && strings.TrimSpace(*req.AgentID) != "" {
		ids = append(ids, strings.TrimSpace(*req.AgentID))
	}
	for _, id := range req.AgentIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		RespondError(w, http.StatusBadRequest, "agent_id or agent_ids is required")
		return
	}
	seen := make(map[string]bool)
	var uniq []string
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		uniq = append(uniq, id)
	}
	if !endpointAllowMultiAgent(r.Context()) {
		type idRow struct {
			AgentNodeID string `bun:"agent_node_id"`
		}
		var rows []idRow
		_ = db.DB.NewSelect().Model((*model.EndpointAgentBinding)(nil)).
			Column("agent_node_id").
			Where("endpoint_id = ? AND status = ?", eid, "active").
			Scan(r.Context(), &rows)
		union := make(map[string]bool, len(rows)+len(uniq))
		for _, row := range rows {
			union[row.AgentNodeID] = true
		}
		for _, id := range uniq {
			union[id] = true
		}
		if len(union) > 1 {
			RespondJSON(w, http.StatusConflict, map[string]any{"code": 40904, "error": "MULTI_AGENT_NOT_ALLOWED", "message": eidConflictMessage(eid)})
			return
		}
	}
	for _, aid := range uniq {
		exists, _ := db.DB.NewSelect().Model((*model.AgentNode)(nil)).Where("id = ?", aid).Exists(r.Context())
		if !exists {
			RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": fmt.Sprintf("agent %s not found", aid)})
			return
		}
		binding := &model.EndpointAgentBinding{
			EndpointID:  eid,
			AgentNodeID: aid,
			Status:      "active",
		}
		_, _ = db.DB.NewInsert().Model(binding).
			On("CONFLICT (endpoint_id, agent_node_id) DO UPDATE").
			Set("status = ?", "active").
			Exec(r.Context())
	}
	ListEndpointBindings(w, r)
}

func RemoveEndpointBinding(w http.ResponseWriter, r *http.Request) {
	endpointIDStr := chi.URLParam(r, "id")
	agentID := chi.URLParam(r, "agentId")
	eid, err := strconv.ParseInt(endpointIDStr, 10, 64)
	if err != nil || eid <= 0 {
		RespondError(w, http.StatusBadRequest, "invalid endpoint id")
		return
	}
	if strings.TrimSpace(agentID) == "" {
		RespondError(w, http.StatusBadRequest, "agentId is required")
		return
	}
	_, _ = db.DB.NewDelete().Model((*model.EndpointAgentBinding)(nil)).Where("endpoint_id = ? AND agent_node_id = ?", eid, agentID).Exec(r.Context())
	RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success"})
}

type AgentDeploymentView struct {
	CredentialID   string     `json:"credential_id"`
	CredentialName *string    `json:"credential_name,omitempty"`
	Username       *string    `json:"username,omitempty"`
	CredentialStat string     `json:"credential_status"`
	EndpointID     int64      `json:"endpoint_id"`
	EndpointTag    string     `json:"endpoint_tag,omitempty"`
	AgentNodeID    string     `json:"agent_node_id"`
	DesiredState   string     `json:"desired_state"`
	AppliedState   string     `json:"applied_state"`
	Revision       string     `json:"revision"`
	LastSyncAt     *time.Time `json:"last_sync_at,omitempty"`
	LastError      *string    `json:"last_error,omitempty"`
	GrantID        *string    `json:"grant_id,omitempty"`
	GrantStatus    *string    `json:"grant_status,omitempty"`
	GrantExpiresAt *time.Time `json:"grant_expires_at,omitempty"`
	AgentOnline    bool       `json:"agent_online"`
	XrayOnline     bool       `json:"xray_online"`
	AgentState     string     `json:"agent_state"`
	Online         bool       `json:"online"`
}

func ListAgentDeployments(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	var agent model.AgentNode
	if err := db.DB.NewSelect().Model(&agent).Where("id = ?", agentID).Scan(r.Context()); err != nil {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}

	var deps []*model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&deps).
		Where("agent_node_id = ?", agentID).
		Order("endpoint_id ASC", "credential_id ASC").
		Scan(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(deps) == 0 {
		RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success", "data": []AgentDeploymentView{}})
		return
	}

	credIDs := make([]string, 0, len(deps))
	endpointIDs := make([]int64, 0, len(deps))
	credSeen := map[string]struct{}{}
	epSeen := map[int64]struct{}{}
	for _, d := range deps {
		if _, ok := credSeen[d.CredentialID]; !ok {
			credSeen[d.CredentialID] = struct{}{}
			credIDs = append(credIDs, d.CredentialID)
		}
		if _, ok := epSeen[d.EndpointID]; !ok {
			epSeen[d.EndpointID] = struct{}{}
			endpointIDs = append(endpointIDs, d.EndpointID)
		}
	}

	credByID := map[string]*model.Credential{}
	if len(credIDs) > 0 {
		var creds []*model.Credential
		if err := db.DB.NewSelect().Model(&creds).Where("id IN (?)", bun.In(credIDs)).Scan(r.Context()); err == nil {
			for _, c := range creds {
				credByID[c.ID] = c
			}
		}
	}

	nodeByID := map[int64]*model.Node{}
	if len(endpointIDs) > 0 {
		var nodes []*model.Node
		if err := db.DB.NewSelect().Model(&nodes).Where("id IN (?)", bun.In(endpointIDs)).Scan(r.Context()); err == nil {
			for _, n := range nodes {
				nodeByID[n.ID] = n
			}
		}
	}

	grantByKey := map[string]*model.AccessGrant{}
	if len(credIDs) > 0 && len(endpointIDs) > 0 {
		var grants []*model.AccessGrant
		if err := db.DB.NewSelect().Model(&grants).
			Where("credential_id IN (?)", bun.In(credIDs)).
			Where("endpoint_id IN (?)", bun.In(endpointIDs)).
			Order("id DESC").
			Scan(r.Context()); err == nil {
			for _, g := range grants {
				k := fmt.Sprintf("%s:%d", g.CredentialID, g.EndpointID)
				if _, exists := grantByKey[k]; !exists {
					grantByKey[k] = g
				}
			}
		}
	}

	agentOnline := isAgentOnline(&agent)
	xrayOnline := isXrayOnline(&agent)
	agentState := agentDisplayState(&agent)
	items := make([]AgentDeploymentView, 0, len(deps))
	for _, d := range deps {
		cred := credByID[d.CredentialID]
		node := nodeByID[d.EndpointID]
		grant := grantByKey[fmt.Sprintf("%s:%d", d.CredentialID, d.EndpointID)]

		desired := normalizeDesiredState(d.DesiredState)
		applied := normalizeAppliedState(d.AppliedState)
		online := desired == "active" && applied == "active" && agentOnline

		item := AgentDeploymentView{
			CredentialID: d.CredentialID,
			EndpointID:   d.EndpointID,
			AgentNodeID:  d.AgentNodeID,
			DesiredState: desired,
			AppliedState: applied,
			Revision:     d.Revision,
			LastSyncAt:   d.LastSyncAt,
			LastError:    d.LastError,
			AgentOnline:  agentOnline,
			XrayOnline:   xrayOnline,
			AgentState:   agentState,
			Online:       online,
		}
		if cred != nil {
			item.CredentialName = cred.DisplayName
			item.Username = cred.Username
			item.CredentialStat = cred.Status
		}
		if node != nil {
			item.EndpointTag = node.Tag
		}
		if grant != nil {
			gid := grant.ID
			gs := grant.Status
			item.GrantID = &gid
			item.GrantStatus = &gs
			item.GrantExpiresAt = grant.ExpiresAt
		}
		items = append(items, item)
	}

	RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success", "data": items})
}
