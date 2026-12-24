package handler

// v3.0 Mall↔Noder 通信契约（对称解耦架构）：extend / quota / revoke。
// provision 与 deliver 见 service_provision.go；Webhook 外发见 webhook.go。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"noder/internal/db"
	"noder/internal/logger"
	"noder/internal/model"
)

// v3.0 请求体（camelCase）。
type extendReq struct {
	DurationDays    *int64  `json:"durationDays"`
	CycleDays       *int64  `json:"cycleDays,omitempty"` // 流量重置周期天数（任意月数新路径）；nil=整段一个周期（旧行为）
	ExternalOrderNo *string `json:"externalOrderNo"`
}

type quotaReq struct {
	AddTrafficBytes      *int64  `json:"addTrafficBytes"`
	ResetExhaustedStatus bool    `json:"resetExhaustedStatus"`
	ExternalOrderNo      *string `json:"externalOrderNo,omitempty"` // 可选幂等键
}

type revokeReq struct {
	Reason   *string `json:"reason"`
	Operator *string `json:"operator"`
}

func isAgentOnlineForEndpoint(ctx context.Context, endpointID int64) bool {
	// 就绪语义（决定3：阻塞）：连接心跳 90s 内 && xray_status=online && xray_updated_at 90s 内。
	// 同时要求绑定已验证、endpoint 已验证（agentless 除外）。
	cutoff := time.Now().UTC().Add(-90 * time.Second)
	// endpoint verification gate
	var ep model.Endpoint
	if err := db.DB.NewSelect().Model(&ep).Where("id = ?", endpointID).Scan(ctx); err == nil {
		if !isEndpointVerified(&ep) {
			return false
		}
	}
	exists, err := db.DB.NewSelect().
		TableExpr("endpoint_agent_bindings AS b").
		Join("JOIN agent_nodes AS a ON a.id = b.agent_node_id").
		Where("b.endpoint_id = ? AND b.status = ?", endpointID, "active").
		Where("(b.verification_status IN (?, ?, ?) OR b.verification_status IS NULL OR b.verification_status = '')", model.VerificationStatusActive, model.VerificationStatusVerified, model.VerificationStatusLegacy).
		Where("a.status != ?", "disabled").
		Where("a.last_heartbeat_at > ?", cutoff).
		Where("a.xray_status = ?", "online").
		Where("a.xray_updated_at > ?", cutoff).
		Exists(ctx)
	return err == nil && exists
}

// isAgentConnOnlineForEndpoint 仅连接在线（诊断用，不做派发门禁）。
func isAgentConnOnlineForEndpoint(ctx context.Context, endpointID int64) bool {
	cutoff := time.Now().UTC().Add(-90 * time.Second)
	exists, err := db.DB.NewSelect().
		TableExpr("endpoint_agent_bindings AS b").
		Join("JOIN agent_nodes AS a ON a.id = b.agent_node_id").
		Where("b.endpoint_id = ? AND b.status = ?", endpointID, "active").
		Where("a.status != ?", "disabled").
		Where("a.last_heartbeat_at > ?", cutoff).
		Exists(ctx)
	return err == nil && exists
}

// grantDurationDays 展示用整段时长（天）：优先 expires-created 推导；
// 带 cycleDays 的任意周期订阅 CycleSeconds 只是子周期，不能再当整段展示。无到期/创建时间异常时回退 CycleSeconds。
func grantDurationDays(grant *model.AccessGrant) int64 {
	if grant.ExpiresAt != nil && grant.ExpiresAt.After(grant.CreatedAt) {
		return int64(grant.ExpiresAt.Sub(grant.CreatedAt) / (24 * time.Hour))
	}
	return grant.CycleSeconds / 86400
}

func effectiveGrantStatus(grant *model.AccessGrant, now time.Time) string {
	if grant == nil {
		return ""
	}
	if grant.Status == model.AccessGrantStatusRevoked {
		return model.AccessGrantStatusRevoked
	}
	if grant.ExpiresAt != nil && !grant.ExpiresAt.After(now) {
		return model.AccessGrantStatusExpired
	}
	if grant.TrafficQuotaBytes > 0 && grant.TrafficUsedBytes >= grant.TrafficQuotaBytes {
		return model.AccessGrantStatusExhausted
	}
	return grant.Status
}

func findOrCreateServiceUser(ctx context.Context, externalID, name, remark string) (*model.User, error) {
	var existing model.User
	if err := db.DB.NewSelect().Model(&existing).Where("external_id = ?", externalID).Scan(ctx); err == nil {
		return &existing, nil
	}
	token := randomHex(32)
	if strings.TrimSpace(name) == "" {
		name = externalID
	}
	u := &model.User{ExternalID: &externalID, Name: name, Token: token, IsActive: true}
	if remark != "" {
		rmk := remark
		u.Remark = &rmk
	}
	if _, err := db.DB.NewInsert().Model(u).Exec(ctx); err != nil {
		// Race: retry lookup.
		if err2 := db.DB.NewSelect().Model(&existing).Where("external_id = ?", externalID).Scan(ctx); err2 == nil {
			return &existing, nil
		}
		return nil, err
	}
	return u, nil
}

// loadGrantByIDOrRef 按 subscriptionId 加载，失败时回退按 externalOrderNo 查找
// （兼容 Mall 侧仅持有订单号的调用）。
func loadGrantByIDOrRef(ctx context.Context, id string) (*model.AccessGrant, error) {
	var grant model.AccessGrant
	if err := db.DB.NewSelect().Model(&grant).Where("id = ?", id).Scan(ctx); err == nil {
		return &grant, nil
	}
	var byRef model.AccessGrant
	if err := db.DB.NewSelect().Model(&byRef).Where("external_ref = ?", id).Scan(ctx); err == nil {
		return &byRef, nil
	}
	return nil, fmt.Errorf("subscription not found")
}

var (
	lastRevMu sync.Mutex
	lastRevMs int64
)

func nextRevision() string {
	lastRevMu.Lock()
	defer lastRevMu.Unlock()
	now := time.Now().UnixMilli()
	if now <= lastRevMs {
		lastRevMs++
	} else {
		lastRevMs = now
	}
	return strconv.FormatInt(lastRevMs, 10)
}

func createDesiredDeployments(ctx context.Context, credentialID string, endpointID int64, desired string) int {
	var bindings []*model.EndpointAgentBinding
	if err := db.DB.NewSelect().Model(&bindings).
		Where("endpoint_id = ? AND status = ?", endpointID, "active").Scan(ctx); err != nil {
		logger.ErrorContext(ctx, "createDesiredDeployments: query bindings failed",
			"endpoint_id", endpointID, "desired", desired, "credential_id", credentialID, "error", err)
		return 0
	}
	// filter verified bindings (agentless bypass handled by caller)
	verified := make([]*model.EndpointAgentBinding, 0, len(bindings))
	for _, b := range bindings {
		if isBindingVerified(b) {
			verified = append(verified, b)
		}
	}
	// if endpoint is agentless, allow all (caller already checks); keep verified nonempty? for agentless provision instant already handled
	if len(verified) == 0 {
		// check if endpoint is agentless -> caller will not use this path; log and return 0 to trigger NO_AGENT_BINDING
		logger.WarnContext(ctx, "createDesiredDeployments: no verified active bindings",
			"endpoint_id", endpointID, "desired", desired, "credential_id", credentialID)
		return 0
	}
	bindings = verified
	rev := nextRevision()
	agentIDs := make([]string, 0, len(bindings))
	for _, b := range bindings {
		agentIDs = append(agentIDs, b.AgentNodeID)
		dep := &model.CredentialDeployment{
			CredentialID: credentialID, EndpointID: endpointID, AgentNodeID: b.AgentNodeID,
			DesiredState: desired, AppliedState: "unknown", Revision: rev,
		}
		_, _ = db.DB.NewInsert().Model(dep).
			On("CONFLICT (credential_id, endpoint_id, agent_node_id) DO UPDATE").
			Set("desired_state = ?", desired).
			Set("revision = ?", rev).
			Exec(ctx)
	}
	logger.InfoContext(ctx, "desired deployments created",
		"credential_id", credentialID, "endpoint_id", endpointID,
		"desired", desired, "bindings", len(bindings),
		"agent_node_ids", strings.Join(agentIDs, ","))
	return len(bindings)
}

// activeAgentNodeIDs 返回端点当前可用绑定的 agent 列表（仅 P0 日志用，失败返回空）。
func activeAgentNodeIDs(ctx context.Context, endpointID int64) []string {
	var bindings []*model.EndpointAgentBinding
	if err := db.DB.NewSelect().Model(&bindings).
		Where("endpoint_id = ? AND status = ?", endpointID, "active").Scan(ctx); err != nil {
		return nil
	}
	ids := make([]string, 0, len(bindings))
	for _, b := range bindings {
		if isBindingVerified(b) {
			ids = append(ids, b.AgentNodeID)
		}
	}
	return ids
}

// ExtendSubscription v3.0 订阅续期：只延时间。expired 可救回；revoked 拒绝；
// pending 保持 pending；exhausted 请走 quota（resetExhaustedStatus）解封。
func ExtendSubscription(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	var req extendReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondServiceError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if id == "" || req.ExternalOrderNo == nil || strings.TrimSpace(*req.ExternalOrderNo) == "" {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "id and externalOrderNo are required")
		return
	}
	orderNo := strings.TrimSpace(*req.ExternalOrderNo)
	if req.DurationDays == nil || *req.DurationDays <= 0 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "durationDays must be > 0")
		return
	}
	if req.CycleDays != nil && *req.CycleDays <= 0 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "cycleDays must be > 0")
		return
	}

	grant, err := loadGrantByIDOrRef(r.Context(), id)
	if err != nil {
		RespondServiceCodedError(w, http.StatusNotFound, 40402, "SUBSCRIPTION_NOT_FOUND", "subscription not found")
		return
	}
	now := time.Now().UTC()
	CheckAndResetTrafficCycle(r.Context(), grant, now)
	status := effectiveGrantStatus(grant, now)
	if grant.Status == model.AccessGrantStatusRevoked {
		RespondServiceCodedError(w, http.StatusConflict, 40901, "SUBSCRIPTION_REVOKED", "subscription is revoked")
		return
	}
	// v3.0 extend 无额度字段，无法解封超量关断。
	if status == model.AccessGrantStatusExhausted {
		RespondServiceCodedError(w, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", "traffic exhausted, use quota with resetExhaustedStatus to unblock")
		return
	}
	if status != model.AccessGrantStatusActive && status != model.AccessGrantStatusExpired &&
		status != model.AccessGrantStatusPending {
		RespondServiceCodedError(w, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", fmt.Sprintf("cannot extend subscription in state %s", status))
		return
	}

	op := &model.SubscriptionOperation{OrderItemID: orderNo, GrantID: grant.ID, Operation: "extend", Result: "{}"}
	res, err := db.DB.NewInsert().Model(op).On("CONFLICT (order_item_id) DO NOTHING").Exec(r.Context())
	if err != nil {
		logger.ErrorContext(r.Context(), "extend: record operation failed", "external_order_no", orderNo, "subscription_id", grant.ID, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to record operation")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// 幂等重放：返回当前快照。
		RespondServiceJSON(w, http.StatusOK, map[string]any{
			"code": 200, "message": "extended",
			"data": map[string]any{
				"subscriptionId": grant.ID,
				"newExpiresAt":   timePtrStr(grant.ExpiresAt),
			},
		})
		return
	}

	base := now
	if grant.ExpiresAt != nil && grant.ExpiresAt.After(base) {
		base = *grant.ExpiresAt
	}
	newExp := base.Add(time.Duration(*req.DurationDays) * 24 * time.Hour)
	cycleSeconds := resolveCycleSeconds(*req.DurationDays, req.CycleDays)
	grant.ExpiresAt = &newExp
	grant.CycleSeconds = cycleSeconds
	if status == model.AccessGrantStatusExpired {
		// 续费救回：用量清零，重置点 = 基准 + 一个周期（钳到新到期；缺省 cycleDays 时恰为 newExp，与旧行为一致）。
		grant.Status = model.AccessGrantStatusActive
		grant.TrafficUsedBytes = 0
		resetAt := initialTrafficResetAt(base, cycleSeconds, newExp)
		grant.TrafficResetAt = &resetAt
	} else if grant.TrafficResetAt == nil && req.CycleDays != nil {
		// 存量订阅从未设过重置点且本次续费带 cycleDays：补设首个重置点；已有重置点则保持不动（保住存量周期）。
		resetAt := initialTrafficResetAt(base, cycleSeconds, newExp)
		grant.TrafficResetAt = &resetAt
	}
	grant.UpdatedAt = now
	if _, err := db.DB.NewUpdate().Model(grant).
		Column("expires_at", "cycle_seconds", "traffic_used_bytes", "traffic_reset_at", "status", "updated_at").
		WherePK().Exec(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "extend: update grant failed", "external_order_no", orderNo, "subscription_id", grant.ID, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to extend subscription")
		return
	}

	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code": 200, "message": "extended",
		"data": map[string]any{
			"subscriptionId": grant.ID,
			"newExpiresAt":   newExp.UTC().Format(time.RFC3339),
		},
	})
}

func timePtrStr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// QuotaSubscription v3.0 追加流量包。resetExhaustedStatus=true 且当前超量关断时
// 自动解除网关流控恢复放行。externalOrderNo 可选幂等键。
func QuotaSubscription(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	var req quotaReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondServiceError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	if id == "" {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "id is required")
		return
	}
	if req.AddTrafficBytes == nil || *req.AddTrafficBytes <= 0 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40002, "INVALID_DELTA", "addTrafficBytes must be positive")
		return
	}

	grant, err := loadGrantByIDOrRef(r.Context(), id)
	if err != nil {
		RespondServiceCodedError(w, http.StatusNotFound, 40402, "SUBSCRIPTION_NOT_FOUND", "subscription not found")
		return
	}
	now := time.Now().UTC()
	if grant.Status == model.AccessGrantStatusRevoked {
		RespondServiceCodedError(w, http.StatusConflict, 40901, "SUBSCRIPTION_REVOKED", "subscription is revoked")
		return
	}

	if req.ExternalOrderNo != nil && strings.TrimSpace(*req.ExternalOrderNo) != "" {
		orderNo := strings.TrimSpace(*req.ExternalOrderNo)
		op := &model.SubscriptionOperation{OrderItemID: orderNo, GrantID: grant.ID, Operation: "quota", Result: "{}"}
		res, err := db.DB.NewInsert().Model(op).On("CONFLICT (order_item_id) DO NOTHING").Exec(r.Context())
		if err != nil {
			logger.ErrorContext(r.Context(), "quota: record operation failed", "external_order_no", orderNo, "subscription_id", grant.ID, "error", err)
			RespondServiceError(w, http.StatusInternalServerError, "failed to record operation")
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			RespondServiceJSON(w, http.StatusOK, map[string]any{
				"code": 200, "message": "quota_added",
				"data": map[string]any{
					"subscriptionId":  grant.ID,
					"totalQuotaBytes": grant.TrafficQuotaBytes,
					"status":          effectiveGrantStatus(grant, now),
				},
			})
			return
		}
	}

	wasExhausted := effectiveGrantStatus(grant, now) == model.AccessGrantStatusExhausted
	grant.TrafficQuotaBytes += *req.AddTrafficBytes
	grant.TrafficUpdatedAt = &now
	grant.UpdatedAt = now
	reactivated := false
	if req.ResetExhaustedStatus && wasExhausted {
		// 超量关断救回：配额已累加，恢复 active 并重新下发期望部署（Agent 重新 AddUser）。
		// 注：超量态为计算态（effective），存储态通常仍为 active；此处幂等置 active。
		grant.Status = model.AccessGrantStatusActive
		reactivated = true
	}
	if _, err := db.DB.NewUpdate().Model(grant).
		Column("traffic_quota_bytes", "traffic_updated_at", "status", "updated_at").
		WherePK().Exec(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "quota: update grant failed", "subscription_id", grant.ID, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to add quota")
		return
	}
	if reactivated {
		createDesiredDeployments(r.Context(), grant.CredentialID, grant.EndpointID, model.CredentialStatusActive)
	}

	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code": 200, "message": "quota_added",
		"data": map[string]any{
			"subscriptionId":  grant.ID,
			"totalQuotaBytes": grant.TrafficQuotaBytes,
			"status":          effectiveGrantStatus(grant, now),
		},
	})
}

// RevokeSubscription v3.0 强制撤销与销毁。已撤销再调返回 200（Outbox 重试安全）。
func RevokeSubscription(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	var req revokeReq
	_ = json.NewDecoder(r.Body).Decode(&req) // reason/operator 均可选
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
	if grant.Status == model.AccessGrantStatusRevoked {
		RespondServiceJSON(w, http.StatusOK, map[string]any{
			"code": 200, "message": "revoked",
			"data": map[string]any{
				"subscriptionId": grant.ID,
				"releasedAt":     now.UTC().Format(time.RFC3339),
			},
		})
		return
	}

	if _, err := db.DB.NewUpdate().Model(grant).
		Set("status = ?", model.AccessGrantStatusRevoked).
		Set("updated_at = ?", now).
		WherePK().Exec(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "revoke: update grant failed", "subscription_id", grant.ID, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to revoke subscription")
		return
	}
	if _, err := db.DB.NewUpdate().Model((*model.Credential)(nil)).
		Set("status = ?", model.CredentialStatusRevoked).
		Set("revoked_at = ?", now).
		Set("updated_at = ?", now).
		Where("id = ?", grant.CredentialID).Exec(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "revoke: update credential failed", "subscription_id", grant.ID, "credential_id", grant.CredentialID, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to revoke credential")
		return
	}
	createDesiredDeployments(r.Context(), grant.CredentialID, grant.EndpointID, model.CredentialStatusRevoked)
	orderRef := ""
	if grant.ExternalRef != nil {
		orderRef = *grant.ExternalRef
	}
	op := ""
	if req.Operator != nil {
		op = strings.TrimSpace(*req.Operator)
	}
	reason := ""
	if req.Reason != nil {
		reason = strings.TrimSpace(*req.Reason)
	}
	logger.InfoContext(r.Context(), "subscription revoked", "subscription_id", grant.ID, "external_order_no", orderRef, "reason", reason, "operator", op)

	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code": 200, "message": "revoked",
		"data": map[string]any{
			"subscriptionId": grant.ID,
			"releasedAt":     now.UTC().Format(time.RFC3339),
		},
	})
}

// cancelByExternalOrderNoReq POST /api/service/subscriptions/cancel-by-external-order-no
type cancelByExternalOrderNoReq struct {
	ExternalOrderNo *string `json:"externalOrderNo"`
	Reason          *string `json:"reason"`
}

// CancelByExternalOrderNo 按 Mall 业务单号撤销订阅（幂等）。
// Mall 退款链路在尚未拿到 subscriptionId 时使用：通过 externalOrderNo 反查
// access_grants.external_ref（provision 已落库并建唯一索引），将待采购/未交付
// 订阅标记 revoked，撤销凭证并下发撤销期望部署，释放占用的凭证与 Agent 出口资源。
// 相同 externalOrderNo 重复调用返回原撤销快照，不二次释放、不报 400/500；
// 找不到该业务单（从未存在或已被清理）返回 200 + not_found，Mall 可忽略。
func CancelByExternalOrderNo(w http.ResponseWriter, r *http.Request) {
	var req cancelByExternalOrderNoReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondServiceError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	externalOrderNo := strings.TrimSpace(strVal(req.ExternalOrderNo))
	if externalOrderNo == "" {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "externalOrderNo is required")
		return
	}
	if len(externalOrderNo) > 128 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "externalOrderNo/max128")
		return
	}

	var grant model.AccessGrant
	if err := db.DB.NewSelect().Model(&grant).
		Where("access_grant.external_ref = ?", externalOrderNo).Scan(r.Context()); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// 未找到：从未存在或已被清理，Mall 可忽略，不视为错误。
			RespondServiceJSON(w, http.StatusOK, map[string]any{
				"code": 200, "message": "not_found",
				"data": map[string]any{
					"externalOrderNo": externalOrderNo,
					"subscriptionId":  "",
					"status":          "not_found",
					"releasedAt":      "",
				},
			})
			return
		}
		logger.ErrorContext(r.Context(), "cancel by external order no: lookup failed",
			"external_order_no", externalOrderNo, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to query subscription")
		return
	}

	now := time.Now().UTC()
	if grant.Status == model.AccessGrantStatusRevoked {
		// 幂等重放：返回原撤销快照，不二次释放资源、不报错。
		RespondServiceJSON(w, http.StatusOK, map[string]any{
			"code": 200, "message": "already_cancelled",
			"data": map[string]any{
				"externalOrderNo": externalOrderNo,
				"subscriptionId":  grant.ID,
				"status":          "cancelled",
				"releasedAt":      grant.UpdatedAt.UTC().Format(time.RFC3339),
			},
		})
		return
	}

	reason := ""
	if req.Reason != nil {
		reason = strings.TrimSpace(*req.Reason)
	}

	// 标记订阅撤销（DB 规范态为 revoked，对外语义为 cancelled）。
	if _, err := db.DB.NewUpdate().Model(&grant).
		Set("status = ?", model.AccessGrantStatusRevoked).
		Set("updated_at = ?", now).
		WherePK().Exec(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "cancel by external order no: revoke grant failed",
			"external_order_no", externalOrderNo, "subscription_id", grant.ID, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to cancel subscription")
		return
	}
	// 撤销凭证，释放凭证层面的占用资源。
	if _, err := db.DB.NewUpdate().Model((*model.Credential)(nil)).
		Set("status = ?", model.CredentialStatusRevoked).
		Set("revoked_at = ?", now).
		Set("updated_at = ?", now).
		Where("id = ?", grant.CredentialID).Exec(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "cancel by external order no: revoke credential failed",
			"external_order_no", externalOrderNo, "subscription_id", grant.ID,
			"credential_id", grant.CredentialID, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to revoke credential")
		return
	}
	// 下发撤销期望部署，让已连接 Agent 从出口移除用户（互斥资源释放）。
	createDesiredDeployments(r.Context(), grant.CredentialID, grant.EndpointID, model.CredentialStatusRevoked)
	orderRef := strVal(grant.ExternalRef)
	logger.InfoContext(r.Context(), "subscription cancelled by external order no",
		"external_order_no", externalOrderNo, "subscription_id", grant.ID,
		"external_ref", orderRef, "credential_id", grant.CredentialID,
		"endpoint_id", grant.EndpointID, "reason", reason)

	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code": 200, "message": "cancelled",
		"data": map[string]any{
			"externalOrderNo": externalOrderNo,
			"subscriptionId":  grant.ID,
			"status":          "cancelled",
			"releasedAt":      now.UTC().Format(time.RFC3339),
		},
	})
}
