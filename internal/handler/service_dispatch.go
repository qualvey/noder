package handler

// 等待 Agent 派发的可观测性：
// 1. GET /api/admin/subscriptions/awaiting-dispatch：查 access_grants
//    status=pending 且已绑定端点（endpoint_id>0）的单子。包含已下发 desired
//    deployment 等 agent applied 的，也包含未派发/未绑定 agent 的异常卡单，
//    避免盲区。区别于 pending_procurement（待采购池，无端点、等人肉采购）。
// 2. GET /api/service/subscriptions/{id} 与 provision 202 的 dispatch 对象：让 Mall
//    通过轮询知道“为什么还是 pending”（agent 是否在线、等了多久）。
// 3. StartDispatchWatchdog：周期扫尾，pending 超过 DispatchStallThreshold 仍未
//    applied 且绑定的 agent 全离线时，入队 provision_failed(AGENT_OFFLINE)
//    推送 Mall（enqueueProvisionFailed 内置幂等 event_id + admin 告警抄送）。

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"noder/internal/db"
	"noder/internal/logger"
	"noder/internal/model"
)

// DispatchStallThreshold 派发卡住判定阈值：provision 承诺 estimatedDeliverySeconds=60s，
// 给 agent 抖动/离线恢复留余量，超过此阈值仍未 applied 即视为卡住并通知 Mall。
const DispatchStallThreshold = 10 * time.Minute

// dispatch 状态（Mall 可见的派发维度，与 grant.Status 存储态互补）。
const (
	DispatchStateWaitingAgent = "waiting_agent"       // 已绑定端点，等 Agent 上报 applied
	DispatchStateDelivered    = "delivered"           // 已交付（grant active）
	DispatchStateNoBinding    = "no_binding"          // 无可用 agent 绑定（已入队 provision_failed）
	DispatchStateProcurement  = "pending_procurement" // 待采购（无端点占位，人在环内）
)

// dispatchStateOf 由 grant 存储态 + 端点绑定推导派发态（纯读，不触发流量周期重置）。
func dispatchStateOf(grant *model.AccessGrant, now time.Time) string {
	if grant == nil {
		return ""
	}
	switch effectiveGrantStatus(grant, now) {
	case model.AccessGrantStatusActive:
		return DispatchStateDelivered
	case model.AccessGrantStatusPendingProcurement:
		return DispatchStateProcurement
	case model.AccessGrantStatusRevoked,
		model.AccessGrantStatusExpired,
		model.AccessGrantStatusExhausted:
		return effectiveGrantStatus(grant, now)
	default:
		if grant.EndpointID > 0 {
			return DispatchStateWaitingAgent
		}
		return DispatchStateNoBinding
	}
}

// dispatchAgent 描述绑定 agent 的在线快照（管理台展示 + Mall 对账用，不含敏感字段）。
// agentOnline=就绪（连接在线 && xray 在线，unknown 按离线）；xray 维度拆开展示供定位事故。
func dispatchAgents(ctx context.Context, endpointID int64) ([]map[string]any, bool) {
	agents := make([]map[string]any, 0)
	anyReady := false
	if endpointID <= 0 {
		return agents, false
	}
	var bindings []model.EndpointAgentBinding
	if err := db.DB.NewSelect().Model(&bindings).
		Where("endpoint_id = ? AND status = ?", endpointID, "active").Scan(ctx); err != nil {
		return agents, false
	}
	for _, b := range bindings {
		var a model.AgentNode
		if err := db.DB.NewSelect().Model(&a).Where("id = ?", b.AgentNodeID).Scan(ctx); err != nil {
			continue
		}
		ready := isAgentOnline(&a)
		xray := isXrayOnline(&a)
		if ready {
			anyReady = true
		}
		var hb any
		if a.LastHeartbeatAt != nil {
			hb = a.LastHeartbeatAt.UTC().Format(time.RFC3339)
		}
		var xu any
		if a.XrayUpdatedAt != nil {
			xu = a.XrayUpdatedAt.UTC().Format(time.RFC3339)
		}
		agents = append(agents, map[string]any{
			"agentId":         a.ID,
			"agentName":       a.Name,
			"agentOnline":     ready,
			"xrayOnline":      xray,
			"xrayStatus":      a.XrayStatus,
			"xrayUpdatedAt":   xu,
			"state":           agentDisplayState(&a),
			"lastHeartbeatAt": hb,
		})
	}
	return agents, anyReady
}

// dispatchAppliedState 聚合期望部署的回执态：active（全部回执）/ failed（有失败）/
// unknown（等回执）/ none（无期望部署，不在派发路径上）。
func dispatchAppliedState(ctx context.Context, grant *model.AccessGrant) string {
	state, _ := dispatchAppliedStateAndError(ctx, grant)
	return state
}

func dispatchAppliedStateAndError(ctx context.Context, grant *model.AccessGrant) (string, string) {
	var deps []model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&deps).
		Where("credential_id = ? AND endpoint_id = ? AND desired_state = ?",
			grant.CredentialID, grant.EndpointID, model.CredentialStatusActive).Scan(ctx); err != nil {
		return "unknown", ""
	}
	if len(deps) == 0 {
		return "none", ""
	}
	anyFailed := false
	lastErr := ""
	for _, d := range deps {
		switch normalizeAppliedState(d.AppliedState) {
		case "active":
		case "failed":
			anyFailed = true
			if d.LastError != nil && strings.TrimSpace(*d.LastError) != "" {
				lastErr = strings.TrimSpace(*d.LastError)
			}
		default:
			if d.LastError != nil && strings.TrimSpace(*d.LastError) != "" && lastErr == "" {
				lastErr = strings.TrimSpace(*d.LastError)
			}
			return "unknown", lastErr
		}
	}
	if anyFailed {
		return "failed", lastErr
	}
	return "active", ""
}

// buildDispatchInfo 组装 grant 的派发快照（admin 列表 / service 对账 / provision 202 共用）。
func buildDispatchInfo(ctx context.Context, grant *model.AccessGrant) map[string]any {
	now := time.Now().UTC()
	waiting := max(int64(now.Sub(grant.CreatedAt.UTC()).Seconds()), 0)
	state := dispatchStateOf(grant, now)
	info := map[string]any{
		"state":          state,
		"waitingSeconds": waiting,
		"stalled": state == DispatchStateWaitingAgent &&
			waiting >= int64(DispatchStallThreshold.Seconds()),
	}
	if grant.EndpointID > 0 {
		var ep model.Endpoint
		if err := db.DB.NewSelect().Model(&ep).Where("id = ?", grant.EndpointID).Scan(ctx); err == nil {
			if ep.EndpointCode != nil {
				info["endpointId"] = *ep.EndpointCode
			}
			name := strings.TrimSpace(ep.NodeName)
			if name == "" {
				name = strings.TrimSpace(ep.Tag)
			}
			info["endpointName"] = name
		}
	}
	if state == DispatchStateWaitingAgent || state == DispatchStateNoBinding {
		agents, anyOnline := dispatchAgents(ctx, grant.EndpointID)
		xrayOnline := false
		for _, a := range agents {
			if x, _ := a["xrayOnline"].(bool); x {
				xrayOnline = true
				break
			}
		}
		info["agents"] = agents
		info["agentOnline"] = anyOnline
		info["xrayOnline"] = xrayOnline
		appliedState, lastErr := dispatchAppliedStateAndError(ctx, grant)
		info["appliedState"] = appliedState
		if lastErr != "" {
			info["lastError"] = lastErr
		}
	}
	return info
}

// ListAwaitingDispatch GET /api/admin/subscriptions/awaiting-dispatch（X-Admin-Token）
// 等待 Agent 派发池：access_grants WHERE status=pending AND endpoint_id>0，
// 按创建时间升序（等最久的在前）。stalled 标记超过 DispatchStallThreshold 的单子。
func ListAwaitingDispatch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 20
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	country := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("country")))

	var grants []model.AccessGrant
	// 入池条件 = 已绑定端点的 pending grant。
	// 包含等 agent 回执的单子，也包含未生成 desired deployment / 未绑定 agent 的卡单，
	// 避免"看起来卡住但不在任何池子里"的盲区。
	qry := db.DB.NewSelect().Model(&grants).
		Where("status = ? AND endpoint_id > ?", model.AccessGrantStatusPending, 0)
	if q != "" {
		like := "%" + q + "%"
		qry = qry.Where("(external_ref LIKE ? OR country LIKE ? OR plan_type LIKE ? OR node_ref LIKE ? OR product_title LIKE ?)", like, like, like, like, like)
	}
	if country != "" {
		qry = qry.Where("country = ?", country)
	}
	total, err := qry.Count(ctx)
	if err != nil {
		RespondServiceError(w, http.StatusInternalServerError, "failed to count awaiting dispatch subscriptions")
		return
	}
	if err := qry.Order("created_at ASC").Offset((page - 1) * limit).Limit(limit).Scan(ctx); err != nil {
		RespondServiceError(w, http.StatusInternalServerError, "failed to list awaiting dispatch subscriptions")
		return
	}
	items := make([]map[string]any, 0, len(grants))
	for i := range grants {
		g := &grants[i]
		var userID string
		var u model.User
		if err := db.DB.NewSelect().Model(&u).Where("id = ?", g.UserID).Scan(ctx); err == nil && u.ExternalID != nil {
			userID = *u.ExternalID
		}
		d := buildDispatchInfo(ctx, g)
		durationDays := g.CycleSeconds / 86400
		items = append(items, map[string]any{
			"subscriptionId":    g.ID,
			"externalOrderNo":   strVal(g.ExternalRef),
			"externalUserId":    userID,
			"country":           strVal(g.Country),
			"countryCode":       strVal(g.Country),
			"landingGroup":      strVal(g.LandingGroup),
			"nodeRef":           strVal(g.NodeRef),
			"productTitle":      strVal(g.ProductTitle),
			"planType":          strVal(g.PlanType),
			"durationDays":      durationDays,
			"trafficLimitBytes": g.TrafficQuotaBytes,
			"waitingSeconds":    d["waitingSeconds"],
			"createdAt":         g.CreatedAt.UTC().Format(time.RFC3339),
			"endpointId":        d["endpointId"],
			"endpointName":      d["endpointName"],
			"agentOnline":       d["agentOnline"],
			"agents":            d["agents"],
			"appliedState":      d["appliedState"],
			"lastError":         d["lastError"],
			"stalled":           d["stalled"],
		})
	}
	totalPages := 0
	if limit > 0 {
		totalPages = (total + limit - 1) / limit
	}
	RespondServiceSuccess(w, map[string]any{
		"items": items, "total": total, "page": page, "limit": limit, "total_pages": totalPages,
	})
}

// GetAwaitingDispatchStats GET /api/admin/subscriptions/awaiting-dispatch/stats
// 侧边栏徽标 + 轮询用：total=等待派发单数，agent_offline=绑定 agent 全离线
// （含无绑定的边缘单）的单数，stalled=超 DispatchStallThreshold 的单数，
// failed=agent 已回报 applied_state=failed 的单数。
// 等待池通常很小，直接逐单算派生快照，不做 SQL 聚合。
func GetAwaitingDispatchStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var grants []model.AccessGrant
	if err := db.DB.NewSelect().Model(&grants).
		Where("status = ? AND endpoint_id > ?", model.AccessGrantStatusPending, 0).
		Scan(ctx); err != nil {
		RespondServiceError(w, http.StatusInternalServerError, "failed to count awaiting dispatch subscriptions")
		return
	}
	agentOffline := 0
	stalled := 0
	failed := 0
	for i := range grants {
		d := buildDispatchInfo(ctx, &grants[i])
		if online, _ := d["agentOnline"].(bool); !online {
			agentOffline++
		}
		if s, _ := d["stalled"].(bool); s {
			stalled++
		}
		if as, _ := d["appliedState"].(string); as == "failed" {
			failed++
		}
	}
	RespondServiceSuccess(w, map[string]any{
		"total": len(grants), "agent_offline": agentOffline, "stalled": stalled, "failed": failed,
	})
}

// checkDispatchStall 扫尾一次：pending + 有端点 + 超过阈值仍未 applied 的单子。
// 绑定的 agent 全未就绪 → 入队 provision_failed 推送 Mall（幂等 event_id，
// 重复扫不会重发）。区分 AGENT_OFFLINE（连接断）与 XRAY_OFFLINE（连接活但
// xray 不活/unknown，事故态）；agent 就绪但迟迟无回执 → 仅 admin 告警
// （仍可能交付，不误发 failed）。
// 返回本次命中的单数（供日志/单测断言）。
func checkDispatchStall(ctx context.Context) int {
	cutoff := time.Now().UTC().Add(-DispatchStallThreshold)
	var grants []model.AccessGrant
	if err := db.DB.NewSelect().Model(&grants).
		Where("status = ? AND endpoint_id > ? AND created_at < ?",
			model.AccessGrantStatusPending, 0, cutoff).Scan(ctx); err != nil {
		logger.ErrorContext(ctx, "dispatch watchdog: query stalled grants failed", "error", err)
		return 0
	}
	flagged := 0
	for i := range grants {
		g := &grants[i]
		if dispatchAppliedState(ctx, g) == "active" {
			// Agent 已回执，下次 sync 上报即翻 active；watchdog 不插手。
			continue
		}
		agents, anyOnline := dispatchAgents(ctx, g.EndpointID)
		waiting := int64(time.Now().UTC().Sub(g.CreatedAt.UTC()).Seconds())
		agentIDs := make([]string, 0, len(agents))
		for _, a := range agents {
			if id, _ := a["agentId"].(string); id != "" {
				agentIDs = append(agentIDs, id)
			}
		}
		technical := fmt.Sprintf("endpoint %d waiting agent applied for %ds (threshold %ds); agents=[%s]",
			g.EndpointID, waiting, int64(DispatchStallThreshold.Seconds()), strings.Join(agentIDs, ","))
		data := map[string]any{
			"subscriptionId":  g.ID,
			"externalOrderNo": strVal(g.ExternalRef),
			"endpointId":      g.EndpointID,
			"waitingSeconds":  waiting,
			"agents":          agents,
		}
		if !anyOnline {
			code := "AGENT_OFFLINE"
			publicReason := "专线节点暂时离线，正在恢复中，请稍候"
			if isAgentConnOnlineForEndpoint(ctx, g.EndpointID) {
				code = "XRAY_OFFLINE"
				publicReason = "节点服务异常，正在恢复中，请稍候"
			}
			enqueueProvisionFailed(ctx, g, code,
				publicReason, technical)
			flagged++
			continue
		}
		logger.WarnContext(ctx, "dispatch stalled but agent online",
			"subscription_id", g.ID, "external_order_no", orderNoOf(g),
			"endpoint_id", g.EndpointID, "waiting_seconds", waiting,
			"agents", strings.Join(agentIDs, ","))
		sendAdminAlert(ctx, "dispatch_stalled", technical, data)
		flagged++
	}
	return flagged
}

// StartDispatchWatchdog 周期扫尾（main 里与 StartWebhookWorker 并排启动）。
func StartDispatchWatchdog(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if n := checkDispatchStall(ctx); n > 0 {
				logger.InfoContext(ctx, "dispatch watchdog flagged stalled subscriptions", "count", n)
			}
		}
	}
}
