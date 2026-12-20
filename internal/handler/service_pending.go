package handler

// 待采购池 + 内转交付 assign + 保活对账查询。
// 2. GET /api/admin/subscriptions/pending：查 access_grants status=pending_procurement，
//    返回 externalOrderNo / country / planType / 等待时长。
// 3. POST /api/admin/subscriptions/{id}/assign：只传 subscriptionId + endpointId，
//    把 deliver-to-order 里的绑定逻辑搬过来，成功后走 Agent 下发 + delivered webhook，
//    失败 enqueueProvisionFailed。
// 4. GET /api/service/subscriptions/{id}：对账查询，不泄露 token。

import (
	"context"
	"encoding/json"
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

// bindPendingGrant 回填空单占位 grant 的端点 + 端点域凭证名。
// 抽自 deliver-to-order 内联绑定逻辑（service_provision.go），供 assign 与 deliver-to-order 复用。
func bindPendingGrant(ctx context.Context, grant *model.AccessGrant, endpoint *model.Endpoint, endpointCode string) error {
	grant.EndpointID = endpoint.ID
	if _, err := db.DB.NewUpdate().Model(grant).
		Column("endpoint_id", "updated_at").WherePK().Exec(ctx); err != nil {
		return fmt.Errorf("update endpoint: %w", err)
	}
	scopedEmail := fmt.Sprintf("c_%s@%s", grant.CredentialID, endpointCode)
	if _, err := db.DB.NewUpdate().Model((*model.Credential)(nil)).
		Set("display_name = ?", scopedEmail).
		Set("username = ?", scopedEmail).
		Set("updated_at = ?", time.Now().UTC()).
		Where("id = ?", grant.CredentialID).Exec(ctx); err != nil {
		return fmt.Errorf("scope credential: %w", err)
	}
	// 占位单建凭证时尚无端点（scheme 恒 vless、无 password）；若实际绑定的是
	// TUIC 端点，在此补齐 scheme + password，否则 /sub 渲染直接 400。
	if strings.EqualFold(strings.TrimSpace(endpoint.Protocol), "tuic") {
		var cred model.Credential
		if err := db.DB.NewSelect().Model(&cred).Where("id = ?", grant.CredentialID).Scan(ctx); err == nil {
			needScheme := !strings.EqualFold(strings.TrimSpace(cred.Scheme), "tuic")
			needPwd := cred.PasswordCiphertext == nil || strings.TrimSpace(*cred.PasswordCiphertext) == ""
			if needPwd {
				pwd := "pwd_" + randomHex(12)
				cred.PasswordCiphertext = &pwd
			}
			if needScheme || needPwd {
				upd := db.DB.NewUpdate().Model((*model.Credential)(nil)).
					Set("updated_at = ?", time.Now().UTC()).
					Where("id = ?", grant.CredentialID)
				if needScheme {
					upd = upd.Set("scheme = ?", "tuic")
				}
				if needPwd {
					upd = upd.Set("password_ciphertext = ?", *cred.PasswordCiphertext)
				}
				if _, err := upd.Exec(ctx); err != nil {
					return fmt.Errorf("scope tuic credential: %w", err)
				}
			}
		}
	}
	return nil
}

func endpointUsable(ep *model.Endpoint) bool {
	return ep != nil && ep.IsActive && (ep.Status == "" || ep.Status == model.AccessGrantStatusActive)
}

// ListPendingSubscriptions GET /api/admin/subscriptions/pending（X-Admin-Token）
// 待采购池：access_grants WHERE status=pending_procurement，按创建时间升序（等最久的在前）。
func ListPendingSubscriptions(w http.ResponseWriter, r *http.Request) {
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
	landingGroup := strings.TrimSpace(r.URL.Query().Get("landingGroup"))
	externalOrderNo := strings.TrimSpace(r.URL.Query().Get("externalOrderNo"))

	var grants []model.AccessGrant
	qry := db.DB.NewSelect().Model(&grants).
		Where("status = ?", model.AccessGrantStatusPendingProcurement)
	if q != "" {
		like := "%" + q + "%"
		qry = qry.Where("(external_ref LIKE ? OR country LIKE ? OR plan_type LIKE ? OR landing_group LIKE ? OR node_ref LIKE ? OR product_title LIKE ?)", like, like, like, like, like, like)
	}
	if externalOrderNo != "" {
		qry = qry.Where("external_ref = ?", externalOrderNo)
	}
	if country != "" {
		qry = qry.Where("country = ?", country)
	}
	if landingGroup != "" {
		qry = qry.Where("landing_group = ?", landingGroup)
	}
	total, err := qry.Count(ctx)
	if err != nil {
		RespondServiceError(w, http.StatusInternalServerError, "failed to count pending subscriptions")
		return
	}
	if err := qry.Order("created_at ASC").Offset((page - 1) * limit).Limit(limit).Scan(ctx); err != nil {
		RespondServiceError(w, http.StatusInternalServerError, "failed to list pending subscriptions")
		return
	}
	now := time.Now().UTC()
	items := make([]map[string]any, 0, len(grants))
	for i := range grants {
		g := &grants[i]
		var userID string
		var u model.User
		if err := db.DB.NewSelect().Model(&u).Where("id = ?", g.UserID).Scan(ctx); err == nil && u.ExternalID != nil {
			userID = *u.ExternalID
		}
		waiting := max(now.Sub(g.CreatedAt.UTC()), 0)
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
			"waitingSeconds":    int64(waiting.Seconds()),
			"createdAt":         g.CreatedAt.UTC().Format(time.RFC3339),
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

type assignReq struct {
	EndpointId   *string `json:"endpointId"`
	WaitForAgent *bool   `json:"waitForAgent,omitempty"`
}

// AssignSubscriptionEndpoint POST /api/admin/subscriptions/{id}/assign（X-Admin-Token）
// 内转交付：pending_procurement 绑定 endpointId 后走 Agent 下发 + delivered webhook；
// 无可用绑定时仍置 active 并入队 provision_failed（复用 deliverGrant/enqueueProvisionFailed）。
// {id} 支持 subscriptionId 或 externalOrderNo。已 active 且端点一致时幂等返回。
func AssignSubscriptionEndpoint(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	var req assignReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondServiceError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	endpointCode := strVal(req.EndpointId)
	if id == "" || endpointCode == "" {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "id and endpointId are required")
		return
	}
	if len(endpointCode) > 64 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "endpointId/max64")
		return
	}
	grant, err := loadGrantByIDOrRef(r.Context(), id)
	if err != nil {
		RespondServiceCodedError(w, http.StatusNotFound, 40402, "SUBSCRIPTION_NOT_FOUND", "subscription not found")
		return
	}
	if grant.Status == model.AccessGrantStatusRevoked {
		logReleaseAttempt(r, start, grant, grant.EndpointID, http.StatusConflict, 40901, "SUBSCRIPTION_REVOKED", "subscription is revoked", false)
		RespondServiceCodedError(w, http.StatusConflict, 40901, "SUBSCRIPTION_REVOKED", "subscription is revoked")
		return
	}
	now := time.Now().UTC()
	if status := effectiveGrantStatus(grant, now); status == model.AccessGrantStatusExpired ||
		status == model.AccessGrantStatusExhausted {
		logReleaseAttempt(r, start, grant, grant.EndpointID, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", fmt.Sprintf("cannot assign subscription in state %s", status), false)
		RespondServiceCodedError(w, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", fmt.Sprintf("cannot assign subscription in state %s", status))
		return
	}
	endpoint, err := resolveEndpoint(r.Context(), endpointCode)
	if err != nil {
		logger.WarnContext(r.Context(), "assign: endpoint not found", "subscription_id", grant.ID, "endpoint_code", endpointCode)
		logReleaseAttempt(r, start, grant, 0, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode), false)
		RespondServiceCodedError(w, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode))
		return
	}
	if !endpointUsable(endpoint) {
		logger.WarnContext(r.Context(), "assign: endpoint inactive", "subscription_id", grant.ID, "endpoint_code", endpointCode)
		logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode), false)
		RespondServiceCodedError(w, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode))
		return
	}
	// 幂等：已 active 且端点一致 → 直接返回（运维重复点击安全）。
	if grant.Status == model.AccessGrantStatusActive {
		if grant.EndpointID == endpoint.ID {
			markMallOrderDelivered(r.Context(), strVal(grant.ExternalRef), grant.ID, endpointCode)
			logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusOK, 0, "", "assigned", true)
			RespondServiceJSON(w, http.StatusOK, map[string]any{
				"code": 200, "message": "assigned",
				"data": map[string]any{
					"subscriptionId":  grant.ID,
					"externalOrderNo": strVal(grant.ExternalRef),
					"status":          "active",
					"endpointId":      endpointCode,
				},
			})
			return
		}
		logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", "subscription already assigned to another endpoint", false)
		RespondServiceCodedError(w, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", "subscription already assigned to another endpoint")
		return
	}
	if grant.Status != model.AccessGrantStatusPendingProcurement && grant.Status != model.AccessGrantStatusPending {
		logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", fmt.Sprintf("cannot assign subscription in state %s", grant.Status), false)
		RespondServiceCodedError(w, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", fmt.Sprintf("cannot assign subscription in state %s", grant.Status))
		return
	}
	if err := bindPendingGrant(r.Context(), grant, endpoint, endpointCode); err != nil {
		logger.ErrorContext(r.Context(), "assign: bind endpoint failed", "subscription_id", grant.ID, "error", err)
		logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusInternalServerError, 500, "BIND_FAILED", "failed to bind endpoint", false)
		RespondServiceError(w, http.StatusInternalServerError, "failed to bind endpoint")
		return
	}
	// 前置门禁：assign 会入队 delivered 事件，回调发不出去就别动状态（绑定已落库，保持 pending 可重试）。
	if err := requireWebhookDelivery(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "assign rejected: webhook delivery not configured",
			"subscription_id", grant.ID, "external_order_no", orderNoOf(grant), "error", err)
		w.Header().Set("Retry-After", "60")
		logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusServiceUnavailable, 50301, "WEBHOOK_NOT_CONFIGURED", "mall webhook callback not configured", false)
		RespondServiceCodedError(w, http.StatusServiceUnavailable, 50301, "WEBHOOK_NOT_CONFIGURED",
			"mall webhook callback not configured (mall_webhook_url / noder_webhook_secret); configure delivery callback before assigning mall orders")
		return
	}

	isSocks := strings.EqualFold(endpoint.Protocol, "socks5")
	isStatic := isSocks || endpoint.IsAgentless

	// 出路二：绑定手动静态端点 (Agentless/Socks5) -> 直接激活 (instant deliver)
	if isStatic {
		if _, err := deliverGrant(r.Context(), r, grant); err != nil {
			logger.ErrorContext(r.Context(), "assign: deliver failed", "subscription_id", grant.ID, "error", err)
			logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusInternalServerError, 500, "DELIVER_FAILED", "failed to deliver subscription", false)
			RespondServiceError(w, http.StatusInternalServerError, "failed to deliver subscription")
			return
		}
		markMallOrderDelivered(r.Context(), strVal(grant.ExternalRef), grant.ID, endpointCode)
		logger.InfoContext(r.Context(), "subscription assigned (instant deliver static endpoint)",
			"subscription_id", grant.ID, "external_order_no", orderNoOf(grant),
			"endpoint_id", endpoint.ID, "endpoint_code", endpointCode)
		logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusOK, 0, "", "assigned", true)
		RespondServiceJSON(w, http.StatusOK, map[string]any{
			"code": 200, "message": "assigned",
			"data": map[string]any{
				"subscriptionId":  grant.ID,
				"externalOrderNo": strVal(grant.ExternalRef),
				"status":          "active",
				"endpointId":      endpointCode,
				"agentBound":      false,
			},
		})
		return
	}

	// 出路一：绑定有 Agent 端点
	n := createDesiredDeployments(r.Context(), grant.CredentialID, grant.EndpointID, model.CredentialStatusActive)
	agentOnline := isAgentOnlineForEndpoint(r.Context(), grant.EndpointID)
	agentBound := n > 0

	// 严防幽灵交付：无可用在线 Agent 时，不可直接激活，必须进入卡单池并通知 Mall
	if !agentBound || !agentOnline {
		if grant.Status != model.AccessGrantStatusPending {
			grant.Status = model.AccessGrantStatusPending
			grant.UpdatedAt = time.Now().UTC()
			_, _ = db.DB.NewUpdate().Model(grant).Column("status", "updated_at").WherePK().Exec(r.Context())
		}
		code := "NO_AGENT_BINDING"
		if agentBound {
			code = "AGENT_OFFLINE"
		}
		enqueueProvisionFailed(r.Context(), grant, code,
			"专线网络正在建立安全隧道，请稍候",
			fmt.Sprintf("endpoint %d (%s) has no active online agent", endpoint.ID, endpointCode))
		logger.WarnContext(r.Context(), "subscription assigned with offline/unbound agent",
			"subscription_id", grant.ID, "external_order_no", orderNoOf(grant),
			"endpoint_id", endpoint.ID, "endpoint_code", endpointCode,
			"agent_bound", agentBound, "agent_online", agentOnline)
		resp := map[string]any{
			"code":    200,
			"message": "assigned_provision_pending",
			"data": map[string]any{
				"subscriptionId":  grant.ID,
				"externalOrderNo": strVal(grant.ExternalRef),
				"status":          "pending",
				"endpointId":      endpointCode,
				"agentBound":      agentBound,
				"agentOnline":     agentOnline,
				"warning":         code,
			},
		}
		logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusOK, 0, "", "assigned", true)
		RespondServiceJSON(w, http.StatusOK, resp)
		return
	}

	// 若来自 awaiting-dispatch 卡单池重试，或显式要求 waitForAgent：进入 Agent 派发调度，等待 Agent 同步
	waitForAgent := grant.Status == model.AccessGrantStatusPending
	if req.WaitForAgent != nil {
		waitForAgent = *req.WaitForAgent
	}

	if waitForAgent {
		if grant.Status != model.AccessGrantStatusPending {
			grant.Status = model.AccessGrantStatusPending
			grant.UpdatedAt = time.Now().UTC()
			_, _ = db.DB.NewUpdate().Model(grant).Column("status", "updated_at").WherePK().Exec(r.Context())
		}
		logger.InfoContext(r.Context(), "subscription assigned (re-dispatched to agent)",
			"subscription_id", grant.ID, "external_order_no", orderNoOf(grant),
			"endpoint_id", endpoint.ID, "endpoint_code", endpointCode,
			"agent_bound", agentBound, "agent_online", agentOnline)
		resp := map[string]any{
			"code": 200, "message": "assigned",
			"data": map[string]any{
				"subscriptionId":  grant.ID,
				"externalOrderNo": strVal(grant.ExternalRef),
				"status":          "pending",
				"endpointId":      endpointCode,
				"agentBound":      agentBound,
				"agentOnline":     agentOnline,
			},
		}
		logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusOK, 0, "", "assigned", true)
		RespondServiceJSON(w, http.StatusOK, resp)
		return
	}

	// 存量兼容：来自 pending_procurement 且未指定 waitForAgent 且 Agent 在线时直接 deliver
	if _, err := deliverGrant(r.Context(), r, grant); err != nil {
		logger.ErrorContext(r.Context(), "assign: deliver failed", "subscription_id", grant.ID, "error", err)
		logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusInternalServerError, 500, "DELIVER_FAILED", "failed to deliver subscription", false)
		RespondServiceError(w, http.StatusInternalServerError, "failed to deliver subscription")
		return
	}
	markMallOrderDelivered(r.Context(), strVal(grant.ExternalRef), grant.ID, endpointCode)
	logger.InfoContext(r.Context(), "subscription assigned (instant delivered)",
		"subscription_id", grant.ID, "external_order_no", orderNoOf(grant),
		"endpoint_id", endpoint.ID, "endpoint_code", endpointCode, "agent_bound", agentBound)
	resp := map[string]any{
		"code": 200, "message": "assigned",
		"data": map[string]any{
			"subscriptionId":  grant.ID,
			"externalOrderNo": strVal(grant.ExternalRef),
			"status":          "active",
			"endpointId":      endpointCode,
			"agentBound":      agentBound,
		},
	}
	logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusOK, 0, "", "assigned", true)
	RespondServiceJSON(w, http.StatusOK, resp)
}

// timeStrOrNil nil-safe 时间别名：nil → JSON null（老 Mall *time.Time 可解析），
// 非 nil → RFC3339 字符串。区别于 timePtrStr（nil → ""，time.Time 值类型解析会炸）。
func timeStrOrNil(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

// GetServiceSubscription GET /api/service/subscriptions/{id}（X-Service-Token）
// 保活/对账查询：返回存储态 + 推导态 + 流量 + 到期，不泄露 token/subUrl/账密。
func GetServiceSubscription(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "id is required")
		return
	}
	grant, err := loadGrantByIDOrRef(r.Context(), id)
	if err != nil {
		RespondServiceCodedError(w, http.StatusNotFound, 40402, "SUBSCRIPTION_NOT_FOUND", "subscription not found")
		return
	}
	now := time.Now().UTC()
	CheckAndResetTrafficCycle(r.Context(), grant, now)
	effective := effectiveGrantStatus(grant, now)
	var endpointCode string
	var ep model.Endpoint
	if err := db.DB.NewSelect().Model(&ep).Where("id = ?", grant.EndpointID).Scan(r.Context()); err == nil {
		if ep.EndpointCode != nil {
			endpointCode = *ep.EndpointCode
		}
	}
	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code": 200, "message": "ok",
		"data": map[string]any{
			"subscriptionId":    grant.ID,
			"externalOrderNo":   strVal(grant.ExternalRef),
			"status":            grant.Status,
			"effectiveStatus":   effective,
			"endpointId":        endpointCode,
			"planType":          strVal(grant.PlanType),
			"country":           strVal(grant.Country),
			"countryCode":       strVal(grant.Country),
			"landingGroup":      strVal(grant.LandingGroup),
			"nodeRef":           strVal(grant.NodeRef),
			"productTitle":      strVal(grant.ProductTitle),
			"expiresAt":         timePtrStr(grant.ExpiresAt),
			"trafficQuotaBytes": grant.TrafficQuotaBytes,
			"trafficUsedBytes":  grant.TrafficUsedBytes,
			"deliveredAt":       timePtrStr(grant.DeliveredAt),
			"startsAt":          timePtrStr(grant.StartsAt),
			// 派发快照：Mall 轮询可知“为什么还是 pending”（agent 是否在线、等了多久）。
			"dispatch": buildDispatchInfo(r.Context(), grant),
			// 向后兼容：老 Mall 按 snake_case + 嵌套 traffic 解析，补无害别名
			//（token/subUrl 等敏感字段仍不下发，以 Webhook delivered 为准）。
			"expires_at": timeStrOrNil(grant.ExpiresAt),
			"traffic": map[string]any{
				"quota_bytes": grant.TrafficQuotaBytes,
				"used_bytes":  grant.TrafficUsedBytes,
				"updated_at":  timeStrOrNil(grant.TrafficUpdatedAt),
			},
		},
	})
}

// timeStrOrNil nil-safe 时间别名：nil → JSON null（老 Mall *time.Time 可解析），
// 非 nil → RFC3339 字符串。区别于 timePtrStr（nil → ""，time.Time 值类型解析会炸）。
