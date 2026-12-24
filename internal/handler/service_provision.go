package handler

// v3.0 Mall↔Noder 通信契约：原子化预留开通（provision）与控制台放行（deliver）。
// provision 一律 202 异步受理；就绪后经 Webhook（webhook.go）回调 Mall 结案。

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
	"noder/internal/db"
	"noder/internal/logger"
	"noder/internal/model"
)

// v3.0 请求体（camelCase）。
// onDemand（吃空单）：endpointId 为空时必须为 true，此时建 pending_procurement
// 占位 grant（无端点、无部署、无 webhook），等运维内转交付；202 直接返回。
type provisionReq struct {
	ExternalUserId    *string `json:"externalUserId"`
	ExternalOrderNo   *string `json:"externalOrderNo"`
	EndpointId        *string `json:"endpointId"`
	OnDemand          *bool   `json:"onDemand"`
	Country           *string `json:"country"`
	CountryCode       *string `json:"countryCode"`
	LandingGroup      *string `json:"landingGroup"`
	NodeRef           *string `json:"nodeRef"`
	ProductTitle      *string `json:"productTitle"`
	PlanType          *string `json:"planType"`
	DurationDays      *int64  `json:"durationDays"`
	CycleDays         *int64  `json:"cycleDays,omitempty"` // 流量重置周期天数（任意月数新路径）；nil=整段一个周期（旧行为）
	TrafficLimitBytes *int64  `json:"trafficLimitBytes"`
	SpeedLimitMbps    *int64  `json:"speedLimitMbps"`
	ClientLimit       *int64  `json:"clientLimit"`
}

// resolveCycleSeconds 流量重置周期秒数：带 cycleDays 时按重置周期计，否则整段 DurationDays（旧行为）。
func resolveCycleSeconds(durationDays int64, cycleDays *int64) int64 {
	if cycleDays != nil {
		return *cycleDays * 86400
	}
	return durationDays * 86400
}

// initialTrafficResetAt 首次重置点 = 基准时刻 + 一个周期，钳到到期时刻；
// cycleDays 缺省时恰为 expiresAt，与旧行为一致。
func initialTrafficResetAt(base time.Time, cycleSeconds int64, expiresAt time.Time) time.Time {
	resetAt := base.Add(time.Duration(cycleSeconds) * time.Second)
	if resetAt.After(expiresAt) {
		resetAt = expiresAt
	}
	return resetAt
}

// resolveEndpoint v3.1 端点寻址三形态兼容：
// 1) Noder 默认编码（如 ep-1)；2) 纯数字节点 ID（如 "1"）；3) 语义化业务编码（如 ep-us-la-01）。
// 统一按 endpoint_code 精确匹配优先，失败时回退按数字 ID 查找。
func resolveEndpoint(ctx context.Context, endpointCode string) (*model.Endpoint, error) {
	code := strings.TrimSpace(endpointCode)
	var ep model.Endpoint
	if err := db.DB.NewSelect().Model(&ep).Where("endpoint_code = ?", code).Scan(ctx); err == nil {
		return &ep, nil
	}
	if id, err := strconv.ParseInt(code, 10, 64); err == nil && id > 0 {
		var byID model.Endpoint
		if err2 := db.DB.NewSelect().Model(&byID).Where("id = ?", id).Scan(ctx); err2 == nil {
			return &byID, nil
		}
	}
	return nil, fmt.Errorf("endpoint '%s' not found", code)
}

// ProvisionSubscription v3.1 原子化预留开通。
// 统一返回 202 异步受理；秒开路径（socks/免 Agent）当场交付并入队 delivered 事件，
// 需 Agent 部署的等待 applied 上报后交付，无绑定的入队 provision_failed。
func ProvisionSubscription(w http.ResponseWriter, r *http.Request) {
	var req provisionReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondServiceError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	externalUserID := strVal(req.ExternalUserId)
	externalOrderNo := strVal(req.ExternalOrderNo)
	endpointCode := strVal(req.EndpointId)
	onDemand := req.OnDemand != nil && *req.OnDemand
	planType := strings.ToLower(strVal(req.PlanType))
	if externalUserID == "" || externalOrderNo == "" || (endpointCode == "" && !onDemand) {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "externalUserId, externalOrderNo and endpointId are required (or onDemand:true to accept without endpoint)")
		return
	}
	if len(externalUserID) > 64 || len(externalOrderNo) > 128 || len(endpointCode) > 64 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "externalUserId/max64, externalOrderNo/max128, endpointId/max64")
		return
	}
	country := strings.ToUpper(strings.TrimSpace(strVal(req.Country)))
	if cc := strings.ToUpper(strings.TrimSpace(strVal(req.CountryCode))); cc != "" {
		country = cc
	}
	if len(country) > 16 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "country/max16")
		return
	}
	landingGroup := strings.TrimSpace(strVal(req.LandingGroup))
	nodeRef := strings.TrimSpace(strVal(req.NodeRef))
	productTitle := strings.TrimSpace(strVal(req.ProductTitle))
	if len(landingGroup) > 64 || len(nodeRef) > 64 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "landingGroup/max64, nodeRef/max64")
		return
	}
	if len(productTitle) > 128 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "productTitle/max128")
		return
	}
	if planType != "exclusive" && planType != "light_share" {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "planType must be exclusive|light_share")
		return
	}
	if req.DurationDays == nil || *req.DurationDays <= 0 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "durationDays must be > 0")
		return
	}
	if req.CycleDays != nil && *req.CycleDays <= 0 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "cycleDays must be > 0")
		return
	}
	if req.TrafficLimitBytes == nil || *req.TrafficLimitBytes < 0 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "trafficLimitBytes must be >= 0")
		return
	}
	var speedLimit, clientLimit int64
	if req.SpeedLimitMbps != nil {
		if *req.SpeedLimitMbps < 0 {
			RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "speedLimitMbps must be >= 0")
			return
		}
		speedLimit = *req.SpeedLimitMbps
	}
	if req.ClientLimit != nil {
		if *req.ClientLimit < 0 {
			RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "clientLimit must be >= 0")
			return
		}
		clientLimit = *req.ClientLimit
	}

	// 幂等：externalOrderNo 已存在直接返回当前订阅（重放不重建）。
	var existing model.AccessGrant
	if err := db.DB.NewSelect().Model(&existing).
		Where("access_grant.external_ref = ?", externalOrderNo).Scan(r.Context()); err == nil {
		RespondServiceJSON(w, http.StatusOK, map[string]any{
			"code": 200, "message": "already_provisioned",
			"data": map[string]any{
				"subscriptionId": existing.ID,
				"status":         effectiveGrantStatus(&existing, time.Now().UTC()),
			},
		})
		return
	}

	// 吃空单（onDemand）：无端点占位，建 pending_procurement grant 后直接 202。
	// 不解析端点、不下发部署、不入队 webhook（交付时由内转交付补齐）。
	// 去人肉桥的关键：Mall 一空不再吃 404/400，而是拿到 subscriptionId 去展示“采购中”。
	if endpointCode == "" {
		user, err := findOrCreateServiceUser(r.Context(), externalUserID, externalUserID, "")
		if err != nil {
			logger.ErrorContext(r.Context(), "provision ondemand: find/create user failed", "external_order_no", externalOrderNo, "error", err)
			RespondServiceError(w, http.StatusInternalServerError, "failed to resolve user")
			return
		}

		now := time.Now().UTC()
		expiresAt := now.Add(time.Duration(*req.DurationDays) * 24 * time.Hour)
		cycleSeconds := resolveCycleSeconds(*req.DurationDays, req.CycleDays)
		resetAt := initialTrafficResetAt(now, cycleSeconds, expiresAt)

		credID := uuid.NewString()
		credUUID := uuid.NewString()
		// 用户名/展示名故意不带 endpoint 后缀：部署期 credentialEmail 会按
		// 实际绑定的 endpoint tag 派生 c_<credential_id>@<tag>。
		displayName := "c_" + credID
		cred := &model.Credential{
			ID:           credID,
			UserID:       user.ID,
			Scheme:       "vless",
			DisplayName:  &displayName,
			UUIDValue:    &credUUID,
			Status:       model.CredentialStatusPendingBinding,
			SecretConfig: "{}",
		}
		if _, err := db.DB.NewInsert().Model(cred).Exec(r.Context()); err != nil {
			logger.ErrorContext(r.Context(), "provision ondemand: create credential failed", "external_order_no", externalOrderNo, "error", err)
			RespondServiceError(w, http.StatusInternalServerError, "failed to create credential")
			return
		}

		grant := &model.AccessGrant{
			ID:                uuid.NewString(),
			UserID:            user.ID,
			EndpointID:        0, // 占位：无端点，内转交付时回填
			CredentialID:      credID,
			ExternalRef:       &externalOrderNo,
			Status:            model.AccessGrantStatusPendingProcurement,
			IsURLTest:         true,
			OverrideConfig:    `{"subToken":"` + newSubToken() + `"}`,
			ExpiresAt:         &expiresAt,
			TrafficResetAt:    &resetAt,
			CycleSeconds:      cycleSeconds,
			CycleQuotaBytes:   *req.TrafficLimitBytes,
			TrafficQuotaBytes: *req.TrafficLimitBytes,
			PlanType:          &planType,
			SpeedLimitMbps:    speedLimit,
			ClientLimit:       clientLimit,
		}
		if country != "" {
			grant.Country = &country
		}
		if landingGroup != "" {
			grant.LandingGroup = &landingGroup
		}
		if nodeRef != "" {
			grant.NodeRef = &nodeRef
		}
		if productTitle != "" {
			grant.ProductTitle = &productTitle
		}
		if _, err := db.DB.NewInsert().Model(grant).Exec(r.Context()); err != nil {
			// 幂等竞态：DB 唯一约束兜底，重放返回现 grant。
			if err2 := db.DB.NewSelect().Model(&existing).
				Where("access_grant.external_ref = ?", externalOrderNo).Scan(r.Context()); err2 == nil {
				RespondServiceJSON(w, http.StatusOK, map[string]any{
					"code": 200, "message": "already_provisioned",
					"data": map[string]any{
						"subscriptionId": existing.ID,
						"status":         effectiveGrantStatus(&existing, time.Now().UTC()),
					},
				})
				return
			}
			logger.ErrorContext(r.Context(), "provision ondemand: create grant failed", "external_order_no", externalOrderNo, "error", err)
			if _, delErr := db.DB.NewDelete().Model((*model.Credential)(nil)).Where("id = ?", credID).Exec(r.Context()); delErr != nil {
				logger.WarnContext(r.Context(), "provision ondemand: rollback credential failed", "credential_id", credID, "error", delErr)
			}
			RespondServiceError(w, http.StatusInternalServerError, "failed to create subscription")
			return
		}

		logger.InfoContext(r.Context(), "provision accepted",
			"external_order_no", externalOrderNo, "subscription_id", grant.ID,
			"credential_id", credID, "user_id", user.ID,
			"branch", "on_demand_pending", "plan_type", planType, "country", country)
		RespondServiceJSON(w, http.StatusAccepted, map[string]any{
			"code": 202, "message": "provisioning_accepted",
			"data": map[string]any{
				"subscriptionId":  grant.ID,
				"externalOrderNo": externalOrderNo,
				"externalUserId":  externalUserID,
				"status":          model.AccessGrantStatusPendingProcurement,
				"dispatch": map[string]any{
					"state":          DispatchStateProcurement,
					"agentOnline":    false,
					"waitingSeconds": 0,
				},
			},
		})
		return
	}

	// 前置门禁：回调发不出去就别接单。缺 mall_webhook_url / noder_webhook_secret
	// 时直接 503，让 Mall 立刻可见（可重试），而不是 202 后事件永久 pending。
	if err := requireWebhookDelivery(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "provision rejected: webhook delivery not configured",
			"external_order_no", externalOrderNo, "endpoint_code", endpointCode, "error", err)
		w.Header().Set("Retry-After", "60")
		RespondServiceCodedError(w, http.StatusServiceUnavailable, 50301, "WEBHOOK_NOT_CONFIGURED",
			"mall webhook callback not configured (mall_webhook_url / noder_webhook_secret); configure delivery callback before accepting mall orders")
		return
	}

	user, err := findOrCreateServiceUser(r.Context(), externalUserID, externalUserID, "")
	if err != nil {
		logger.ErrorContext(r.Context(), "provision: find/create user failed", "external_order_no", externalOrderNo, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to resolve user")
		return
	}

	endpoint, err := resolveEndpoint(r.Context(), endpointCode)
	if err != nil {
		logger.WarnContext(r.Context(), "provision: endpoint not found", "external_order_no", externalOrderNo, "endpoint_code", endpointCode)
		RespondServiceCodedError(w, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode))
		return
	}
	endpointActive := endpoint.IsActive && (endpoint.Status == "" || endpoint.Status == model.AccessGrantStatusActive)
	if !endpointActive {
		logger.WarnContext(r.Context(), "provision: endpoint inactive", "external_order_no", externalOrderNo, "endpoint_code", endpointCode)
		RespondServiceCodedError(w, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode))
		return
	}

	now := time.Now().UTC()
	expiresAt := now.Add(time.Duration(*req.DurationDays) * 24 * time.Hour)
	cycleSeconds := resolveCycleSeconds(*req.DurationDays, req.CycleDays)
	resetAt := initialTrafficResetAt(now, cycleSeconds, expiresAt)

	credID := uuid.NewString()
	credUUID := uuid.NewString()
	isSocks := strings.EqualFold(endpoint.Protocol, "socks5")
	emailSuffix := endpointCode
	if endpoint.Tag != "" {
		// 路由规则按后缀匹配出口；编码即销售单元标识。
		emailSuffix = endpointCode
	}
	email := fmt.Sprintf("c_%s@%s", credID, emailSuffix)
	scheme := "vless"
	isTuic := strings.EqualFold(strings.TrimSpace(endpoint.Protocol), "tuic")
	if isSocks {
		scheme = "socks"
	} else if isTuic {
		scheme = "tuic"
	}
	cred := &model.Credential{
		ID:           credID,
		UserID:       user.ID,
		Scheme:       scheme,
		DisplayName:  &email,
		Username:     &email,
		UUIDValue:    &credUUID,
		Status:       model.CredentialStatusPendingBinding,
		SecretConfig: "{}",
		ExpiresAt:    &expiresAt,
	}
	if isSocks {
		uname := fmt.Sprintf("u%d_%s", user.ID, strings.ReplaceAll(credID[:8], "-", ""))
		pwd := "pwd_" + randomHex(12)
		cred.Username = &uname
		cred.PasswordCiphertext = &pwd
	} else if isTuic {
		// TUIC 出参要求 uuid + password（contract.go），缺 password 则 /sub 直接 400。
		pwd := "pwd_" + randomHex(12)
		cred.PasswordCiphertext = &pwd
	}
	if _, err := db.DB.NewInsert().Model(cred).Exec(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "provision: create credential failed", "external_order_no", externalOrderNo, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to create credential")
		return
	}

	grant := &model.AccessGrant{
		ID:                uuid.NewString(),
		UserID:            user.ID,
		EndpointID:        endpoint.ID,
		CredentialID:      credID,
		ExternalRef:       &externalOrderNo,
		Status:            model.AccessGrantStatusPending,
		IsURLTest:         true,
		OverrideConfig:    `{"subToken":"` + newSubToken() + `"}`,
		DeliveredAt:       &now,
		ExpiresAt:         &expiresAt,
		TrafficResetAt:    &resetAt,
		CycleSeconds:      cycleSeconds,
		CycleQuotaBytes:   *req.TrafficLimitBytes,
		TrafficQuotaBytes: *req.TrafficLimitBytes,
		PlanType:          &planType,
		SpeedLimitMbps:    speedLimit,
		ClientLimit:       clientLimit,
	}
	if country != "" {
		grant.Country = &country
	}
	if landingGroup != "" {
		grant.LandingGroup = &landingGroup
	}
	if nodeRef != "" {
		grant.NodeRef = &nodeRef
	}
	if productTitle != "" {
		grant.ProductTitle = &productTitle
	}
	// 同端点多订阅展示区分：历史 grant 数 +1，首份无后缀，永不重用。
	histCount, err := db.DB.NewSelect().Model((*model.AccessGrant)(nil)).
		Where("user_id = ? AND endpoint_id = ?", user.ID, endpoint.ID).
		Count(r.Context())
	if err == nil && histCount > 0 {
		tag := fmt.Sprintf("%s #%d", endpoint.Tag, histCount+1)
		grant.TagOverride = &tag
	}
	if _, err := db.DB.NewInsert().Model(grant).Exec(r.Context()); err != nil {
		// 幂等竞态：DB 唯一约束兜底，重放返回现 grant。
		if err2 := db.DB.NewSelect().Model(&existing).
			Where("access_grant.external_ref = ?", externalOrderNo).Scan(r.Context()); err2 == nil {
			RespondServiceJSON(w, http.StatusOK, map[string]any{
				"code": 200, "message": "already_provisioned",
				"data": map[string]any{
					"subscriptionId": existing.ID,
					"status":         effectiveGrantStatus(&existing, time.Now().UTC()),
				},
			})
			return
		}
		logger.ErrorContext(r.Context(), "provision: create grant failed", "external_order_no", externalOrderNo, "error", err)
		// 避免幽灵凭证：grant 创建失败时回滚刚创建的 credential。
		if _, delErr := db.DB.NewDelete().Model((*model.Credential)(nil)).Where("id = ?", credID).Exec(r.Context()); delErr != nil {
			logger.WarnContext(r.Context(), "provision: rollback credential failed", "credential_id", credID, "error", delErr)
		}
		RespondServiceError(w, http.StatusInternalServerError, "failed to create subscription")
		return
	}

	// 异步路由：秒开路径当场交付；需 Agent 的先下发期望部署；无绑定的入队失败事件。
	// P0 可观测：每个分支都打一条 provision_accepted，grep external_order_no 即可回答“然后呢”。
	// dispatch 透出派发快照：Mall 下单瞬间即知道目标 agent 是否在线。
	branch := ""
	dispatch := map[string]any{"waitingSeconds": 0}
	if isSocks || endpoint.IsAgentless {
		branch = "instant"
		dispatch["state"] = DispatchStateDelivered
		dispatch["agentOnline"] = true
		if _, err := deliverGrant(r.Context(), r, grant); err != nil {
			branch = "instant_failed"
			dispatch["state"] = "deliver_failed"
			logger.ErrorContext(r.Context(), "provision: instant deliver failed",
				"external_order_no", externalOrderNo, "subscription_id", grant.ID,
				"endpoint_id", endpoint.ID, "credential_id", credID, "branch", branch, "error", err)
		} else {
			logger.InfoContext(r.Context(), "provision accepted",
				"external_order_no", externalOrderNo, "subscription_id", grant.ID,
				"endpoint_id", endpoint.ID, "credential_id", credID,
				"user_id", user.ID, "branch", branch, "plan_type", planType)
		}
	} else {
		n := createDesiredDeployments(r.Context(), grant.CredentialID, grant.EndpointID, model.CredentialStatusActive)
		if n == 0 {
			branch = "no_binding"
			dispatch["state"] = DispatchStateNoBinding
			dispatch["agentOnline"] = false
			enqueueProvisionFailed(r.Context(), grant, "NO_AGENT_BINDING",
				"专线网络正在建立安全隧道，请稍候",
				fmt.Sprintf("endpoint %d (%s) has no active agent binding", endpoint.ID, endpointCode))
			logger.WarnContext(r.Context(), "provision accepted",
				"external_order_no", externalOrderNo, "subscription_id", grant.ID,
				"endpoint_id", endpoint.ID, "credential_id", credID,
				"user_id", user.ID, "branch", branch, "plan_type", planType)
		} else {
			branch = "deferred"
			agentOnline := isAgentOnlineForEndpoint(r.Context(), grant.EndpointID)
			dispatch["state"] = DispatchStateWaitingAgent
			dispatch["agentOnline"] = agentOnline
			if !agentOnline {
				enqueueProvisionFailed(r.Context(), grant, "AGENT_OFFLINE",
					"专线网络正在建立安全隧道，请稍候",
					fmt.Sprintf("endpoint %d (%s) agent is offline", endpoint.ID, endpointCode))
			}
			logger.InfoContext(r.Context(), "provision accepted",
				"external_order_no", externalOrderNo, "subscription_id", grant.ID,
				"endpoint_id", endpoint.ID, "credential_id", credID,
				"user_id", user.ID, "branch", branch, "bindings", n,
				"agent_online", agentOnline,
				"agent_node_ids", strings.Join(activeAgentNodeIDs(r.Context(), endpoint.ID), ","),
				"plan_type", planType,
				"next", "waiting_agent_applied")
		}
	}

	RespondServiceJSON(w, http.StatusAccepted, map[string]any{
		"code": 202, "message": "provisioning_accepted",
		"data": map[string]any{
			"subscriptionId":           grant.ID,
			"externalOrderNo":          externalOrderNo,
			"status":                   model.AccessGrantStatusPending,
			"estimatedDeliverySeconds": 60,
			"dispatch":                 dispatch,
		},
	})
}

// DeliverSubscription 控制台放行（Noder 侧管理操作）：pending → active
// 并入队 delivered 事件。v3.0 人工节点即经此（控制台按钮调用）完成交付结案。
func DeliverSubscription(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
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
	if grant.Status == model.AccessGrantStatusRevoked {
		logReleaseAttempt(r, start, grant, grant.EndpointID, http.StatusConflict, 40901, "SUBSCRIPTION_REVOKED", "subscription is revoked", false)
		RespondServiceCodedError(w, http.StatusConflict, 40901, "SUBSCRIPTION_REVOKED", "subscription is revoked")
		return
	}
	// 空单（onDemand 占位）尚未绑定端点：必须先经内转交付绑定 endpointId，
	// 直接放行会产生无出口的 active 订阅。
	if grant.Status == model.AccessGrantStatusPendingProcurement {
		logReleaseAttempt(r, start, grant, grant.EndpointID, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", "subscription pending procurement, assign endpoint first", false)
		RespondServiceCodedError(w, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", "subscription pending procurement, assign endpoint first")
		return
	}
	now := time.Now().UTC()
	if grant.Status == model.AccessGrantStatusActive {
		logReleaseAttempt(r, start, grant, grant.EndpointID, http.StatusOK, 0, "", "delivered", true)
		RespondServiceJSON(w, http.StatusOK, map[string]any{
			"code": 200, "message": "delivered",
			"data": map[string]any{
				"subscriptionId": grant.ID,
				"status":         "active",
			},
		})
		return
	}
	if status := effectiveGrantStatus(grant, now); status == model.AccessGrantStatusExpired ||
		status == model.AccessGrantStatusExhausted {
		logReleaseAttempt(r, start, grant, grant.EndpointID, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", fmt.Sprintf("cannot deliver subscription in state %s", status), false)
		RespondServiceCodedError(w, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", fmt.Sprintf("cannot deliver subscription in state %s", status))
		return
	}
	// 前置门禁：deliver 会入队 delivered 事件，回调发不出去就别置 active。
	if err := requireWebhookDelivery(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "deliver rejected: webhook delivery not configured",
			"subscription_id", grant.ID, "external_order_no", orderNoOf(grant), "error", err)
		w.Header().Set("Retry-After", "60")
		logReleaseAttempt(r, start, grant, grant.EndpointID, http.StatusServiceUnavailable, 50301, "WEBHOOK_NOT_CONFIGURED", "mall webhook callback not configured", false)
		RespondServiceCodedError(w, http.StatusServiceUnavailable, 50301, "WEBHOOK_NOT_CONFIGURED",
			"mall webhook callback not configured (mall_webhook_url / noder_webhook_secret); configure delivery callback before delivering mall orders")
		return
	}
	delivered, err := deliverGrant(r.Context(), r, grant)
	if err != nil {
		logger.ErrorContext(r.Context(), "deliver: failed", "subscription_id", grant.ID, "error", err)
		logReleaseAttempt(r, start, grant, grant.EndpointID, http.StatusInternalServerError, 500, "DELIVER_FAILED", "failed to deliver subscription", false)
		RespondServiceError(w, http.StatusInternalServerError, "failed to deliver subscription")
		return
	}
	_ = delivered
	logReleaseAttempt(r, start, grant, grant.EndpointID, http.StatusOK, 0, "", "delivered", true)
	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code": 200, "message": "delivered",
		"data": map[string]any{
			"subscriptionId": grant.ID,
			"status":         "active",
			"startsAt":       timePtrStr(grant.StartsAt),
		},
	})
}

// deliver-to-order 请求体（v3.1 场景 B：按需采购后运维按订单交付）。
type deliverToOrderReq struct {
	ExternalOrderNo   *string `json:"externalOrderNo"`
	ExternalUserId    *string `json:"externalUserId"`
	EndpointId        *string `json:"endpointId"`
	DurationDays      *int64  `json:"durationDays"`
	CycleDays         *int64  `json:"cycleDays,omitempty"` // 流量重置周期天数（任意月数新路径）；nil=整段一个周期（旧行为）
	TrafficLimitBytes *int64  `json:"trafficLimitBytes"`
	PlanType          *string `json:"planType"`
	Country           *string `json:"country"`
	CountryCode       *string `json:"countryCode"`
	LandingGroup      *string `json:"landingGroup"`
	NodeRef           *string `json:"nodeRef"`
	ProductTitle      *string `json:"productTitle"`
	SpeedLimitMbps    *int64  `json:"speedLimitMbps"`
	ClientLimit       *int64  `json:"clientLimit"`
}

// DeliverToOrder v3.1 运维按订单完成交付。
// Mall 一律先调 provision（无货时 onDemand:true 建 pending_procurement 占位），
// 运维采购 VPS 并在 Noder 录入新节点后，用本接口（或待采购池 assign）绑定端点交付。
// 若订单曾经 Noder 侧留过历史收件箱（orders/notify，已废弃），仍会用它补齐缺字段；
// 新单以请求参数为准，调用方须传全 externalUserId/durationDays 等规格。
func DeliverToOrder(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var req deliverToOrderReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondServiceError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}
	externalOrderNo := strVal(req.ExternalOrderNo)
	externalUserID := strVal(req.ExternalUserId)
	endpointCode := strVal(req.EndpointId)

	// 若存在历史订单收件箱行（orders/notify 已废弃，仅读历史），用它补齐运维不必手输的字段；
	// 新单以请求参数为准，调用方须传全规格。端点仍由运维在控制台选择（Mall 不感知 endpoint）。
	if order, err := loadMallOrder(r.Context(), externalOrderNo); err == nil {
		if externalUserID == "" {
			externalUserID = order.ExternalUserID
		}
		if req.DurationDays == nil && order.DurationDays > 0 {
			v := order.DurationDays
			req.DurationDays = &v
		}
		if req.TrafficLimitBytes == nil {
			v := order.TrafficLimitBytes
			req.TrafficLimitBytes = &v
		}
		if strVal(req.PlanType) == "" {
			v := order.PlanType
			req.PlanType = &v
		}
		if req.SpeedLimitMbps == nil && order.SpeedLimitMbps > 0 {
			v := order.SpeedLimitMbps
			req.SpeedLimitMbps = &v
		}
		if req.ClientLimit == nil && order.ClientLimit > 0 {
			v := order.ClientLimit
			req.ClientLimit = &v
		}
		if strVal(req.Country) == "" && strVal(req.CountryCode) == "" && order.Country != nil {
			v := strVal(order.Country)
			req.Country = &v
		}
		if strVal(req.LandingGroup) == "" && order.LandingGroup != nil {
			v := strVal(order.LandingGroup)
			req.LandingGroup = &v
		}
		if strVal(req.NodeRef) == "" && order.NodeRef != nil {
			v := strVal(order.NodeRef)
			req.NodeRef = &v
		}
		if strVal(req.ProductTitle) == "" && order.ProductTitle != nil {
			v := strVal(order.ProductTitle)
			req.ProductTitle = &v
		}
	}

	if externalOrderNo == "" || externalUserID == "" || endpointCode == "" {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "externalOrderNo, externalUserId and endpointId are required")
		return
	}
	if len(externalOrderNo) > 128 || len(externalUserID) > 64 || len(endpointCode) > 64 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "externalOrderNo/max128, externalUserId/max64, endpointId/max64")
		return
	}
	durationDays := int64(30)
	if req.DurationDays != nil {
		if *req.DurationDays <= 0 {
			RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "durationDays must be > 0")
			return
		}
		durationDays = *req.DurationDays
	}
	if req.CycleDays != nil && *req.CycleDays <= 0 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "cycleDays must be > 0")
		return
	}
	var trafficLimit int64
	if req.TrafficLimitBytes != nil {
		if *req.TrafficLimitBytes < 0 {
			RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "trafficLimitBytes must be >= 0")
			return
		}
		trafficLimit = *req.TrafficLimitBytes
	}
	planType := strings.ToLower(strVal(req.PlanType))
	if planType == "" {
		planType = "exclusive"
	}
	if planType != "exclusive" && planType != "light_share" {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "planType must be exclusive|light_share")
		return
	}
	country := strings.ToUpper(strings.TrimSpace(strVal(req.Country)))
	if cc := strings.ToUpper(strings.TrimSpace(strVal(req.CountryCode))); cc != "" {
		country = cc
	}
	landingGroup := strings.TrimSpace(strVal(req.LandingGroup))
	nodeRef := strings.TrimSpace(strVal(req.NodeRef))
	productTitle := strings.TrimSpace(strVal(req.ProductTitle))
	if len(country) > 16 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "country/max16")
		return
	}
	if len(landingGroup) > 64 || len(nodeRef) > 64 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "landingGroup/max64, nodeRef/max64")
		return
	}
	if len(productTitle) > 128 {
		RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "productTitle/max128")
		return
	}
	var speedLimit, clientLimit int64
	if req.SpeedLimitMbps != nil {
		if *req.SpeedLimitMbps < 0 {
			RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "speedLimitMbps must be >= 0")
			return
		}
		speedLimit = *req.SpeedLimitMbps
	}
	if req.ClientLimit != nil {
		if *req.ClientLimit < 0 {
			RespondServiceCodedError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "clientLimit must be >= 0")
			return
		}
		clientLimit = *req.ClientLimit
	}

	// 幂等：该订单已交付过则直接返回现订阅（运维重复点击安全）。
	if existing, err := loadGrantByIDOrRef(r.Context(), externalOrderNo); err == nil {
		now := time.Now().UTC()
		if existing.Status == model.AccessGrantStatusRevoked {
			RespondServiceCodedError(w, http.StatusConflict, 40901, "SUBSCRIPTION_REVOKED", "subscription is revoked")
			return
		}
		if existing.Status != model.AccessGrantStatusActive {
			if status := effectiveGrantStatus(existing, now); status == model.AccessGrantStatusExpired ||
				status == model.AccessGrantStatusExhausted {
				RespondServiceCodedError(w, http.StatusConflict, 40902, "INVALID_SUBSCRIPTION_STATE", fmt.Sprintf("cannot deliver subscription in state %s", status))
				return
			}
			// 空单内转交付：onDemand 占位 grant 尚无端点，先用本次传入的
			// endpointId 绑定（回填 endpoint_id + 端点域凭证名），再走正常交付。
			// 绑定逻辑已抽为 bindPendingGrant（与 assign 共用）。
			if existing.Status == model.AccessGrantStatusPendingProcurement {
				bindEndpoint, err := resolveEndpoint(r.Context(), endpointCode)
				if err != nil {
					logger.WarnContext(r.Context(), "deliver-to-order: bind endpoint not found", "external_order_no", externalOrderNo, "endpoint_code", endpointCode)
					logReleaseAttempt(r, start, existing, 0, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode), false)
					RespondServiceCodedError(w, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode))
					return
				}
				if !endpointUsable(bindEndpoint) {
					logger.WarnContext(r.Context(), "deliver-to-order: bind endpoint inactive", "external_order_no", externalOrderNo, "endpoint_code", endpointCode)
					logReleaseAttempt(r, start, existing, bindEndpoint.ID, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode), false)
					RespondServiceCodedError(w, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode))
					return
				}
				if err := bindPendingGrant(r.Context(), existing, bindEndpoint, endpointCode); err != nil {
					logger.ErrorContext(r.Context(), "deliver-to-order: bind endpoint failed", "external_order_no", externalOrderNo, "subscription_id", existing.ID, "error", err)
					RespondServiceError(w, http.StatusInternalServerError, "failed to bind endpoint")
					return
				}
				// 采购信息回填：存量空单建时若缺字段，用本次请求/收件箱补齐（供后续对账展示）。
				backfillCols := map[string]string{}
				if strVal(existing.Country) == "" && country != "" {
					existing.Country = &country
					backfillCols["country"] = country
				}
				if strVal(existing.LandingGroup) == "" && landingGroup != "" {
					existing.LandingGroup = &landingGroup
					backfillCols["landing_group"] = landingGroup
				}
				if strVal(existing.NodeRef) == "" && nodeRef != "" {
					existing.NodeRef = &nodeRef
					backfillCols["node_ref"] = nodeRef
				}
				if strVal(existing.ProductTitle) == "" && productTitle != "" {
					existing.ProductTitle = &productTitle
					backfillCols["product_title"] = productTitle
				}
				if len(backfillCols) > 0 {
					cols := []string{"updated_at"}
					for k := range backfillCols {
						cols = append(cols, k)
					}
					existing.UpdatedAt = time.Now().UTC()
					if _, err := db.DB.NewUpdate().Model(existing).Column(cols...).WherePK().Exec(r.Context()); err != nil {
						logger.WarnContext(r.Context(), "deliver-to-order: backfill procurement fields failed", "external_order_no", externalOrderNo, "error", err)
					}
				}
			}
			// 前置门禁：补交付会入队 delivered 事件，回调发不出去就别动状态。
			if err := requireWebhookDelivery(r.Context()); err != nil {
				logger.ErrorContext(r.Context(), "deliver-to-order rejected: webhook delivery not configured",
					"external_order_no", externalOrderNo, "subscription_id", existing.ID, "error", err)
				w.Header().Set("Retry-After", "60")
				logReleaseAttempt(r, start, existing, existing.EndpointID, http.StatusServiceUnavailable, 50301, "WEBHOOK_NOT_CONFIGURED", "mall webhook callback not configured", false)
				RespondServiceCodedError(w, http.StatusServiceUnavailable, 50301, "WEBHOOK_NOT_CONFIGURED",
					"mall webhook callback not configured (mall_webhook_url / noder_webhook_secret); configure delivery callback before delivering mall orders")
				return
			}
			if _, err := deliverGrant(r.Context(), r, existing); err != nil {
				logger.ErrorContext(r.Context(), "deliver-to-order: deliver existing failed", "external_order_no", externalOrderNo, "error", err)
				logReleaseAttempt(r, start, existing, existing.EndpointID, http.StatusInternalServerError, 500, "DELIVER_FAILED", "failed to deliver subscription", false)
				RespondServiceError(w, http.StatusInternalServerError, "failed to deliver subscription")
				return
			}
		}
		markMallOrderDelivered(r.Context(), externalOrderNo, existing.ID, endpointCode)
		logReleaseAttempt(r, start, existing, existing.EndpointID, http.StatusOK, 0, "", "delivered_and_webhook_queued", true)
		RespondServiceJSON(w, http.StatusOK, map[string]any{
			"code": 200, "message": "delivered_and_webhook_queued",
			"data": map[string]any{
				"subscriptionId":  existing.ID,
				"externalOrderNo": externalOrderNo,
				"status":          "active",
			},
		})
		return
	}

	// 前置门禁：新建交付必入队 delivered 事件，回调发不出去就别建权益。
	if err := requireWebhookDelivery(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "deliver-to-order rejected: webhook delivery not configured",
			"external_order_no", externalOrderNo, "endpoint_code", endpointCode, "error", err)
		w.Header().Set("Retry-After", "60")
		RespondServiceCodedError(w, http.StatusServiceUnavailable, 50301, "WEBHOOK_NOT_CONFIGURED",
			"mall webhook callback not configured (mall_webhook_url / noder_webhook_secret); configure delivery callback before delivering mall orders")
		return
	}

	endpoint, err := resolveEndpoint(r.Context(), endpointCode)
	if err != nil {
		logger.WarnContext(r.Context(), "deliver-to-order: endpoint not found", "external_order_no", externalOrderNo, "endpoint_code", endpointCode)
		RespondServiceCodedError(w, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode))
		return
	}
	endpointActive := endpoint.IsActive && (endpoint.Status == "" || endpoint.Status == model.AccessGrantStatusActive)
	if !endpointActive {
		logger.WarnContext(r.Context(), "deliver-to-order: endpoint inactive", "external_order_no", externalOrderNo, "endpoint_code", endpointCode)
		RespondServiceCodedError(w, http.StatusNotFound, 40401, "ENDPOINT_NOT_FOUND", fmt.Sprintf("endpoint '%s' not found", endpointCode))
		return
	}

	user, err := findOrCreateServiceUser(r.Context(), externalUserID, externalUserID, "")
	if err != nil {
		logger.ErrorContext(r.Context(), "deliver-to-order: find/create user failed", "external_order_no", externalOrderNo, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to resolve user")
		return
	}

	now := time.Now().UTC()
	expiresAt := now.Add(time.Duration(durationDays) * 24 * time.Hour)
	cycleSeconds := resolveCycleSeconds(durationDays, req.CycleDays)
	resetAt := initialTrafficResetAt(now, cycleSeconds, expiresAt)
	credID := uuid.NewString()
	credUUID := uuid.NewString()
	isSocks := strings.EqualFold(endpoint.Protocol, "socks5")
	email := fmt.Sprintf("c_%s@%s", credID, endpointCode)
	scheme := "vless"
	isTuic := strings.EqualFold(strings.TrimSpace(endpoint.Protocol), "tuic")
	if isSocks {
		scheme = "socks"
	} else if isTuic {
		scheme = "tuic"
	}
	cred := &model.Credential{
		ID:           credID,
		UserID:       user.ID,
		Scheme:       scheme,
		DisplayName:  &email,
		Username:     &email,
		UUIDValue:    &credUUID,
		Status:       model.CredentialStatusPendingBinding,
		SecretConfig: "{}",
		ExpiresAt:    &expiresAt,
	}
	if isSocks {
		uname := fmt.Sprintf("u%d_%s", user.ID, strings.ReplaceAll(credID[:8], "-", ""))
		pwd := "pwd_" + randomHex(12)
		cred.Username = &uname
		cred.PasswordCiphertext = &pwd
	} else if isTuic {
		// TUIC 出参要求 uuid + password（contract.go），缺 password 则 /sub 直接 400。
		pwd := "pwd_" + randomHex(12)
		cred.PasswordCiphertext = &pwd
	}
	if _, err := db.DB.NewInsert().Model(cred).Exec(r.Context()); err != nil {
		logger.ErrorContext(r.Context(), "deliver-to-order: create credential failed", "external_order_no", externalOrderNo, "error", err)
		RespondServiceError(w, http.StatusInternalServerError, "failed to create credential")
		return
	}
	grant := &model.AccessGrant{
		ID:                uuid.NewString(),
		UserID:            user.ID,
		EndpointID:        endpoint.ID,
		CredentialID:      credID,
		ExternalRef:       &externalOrderNo,
		Status:            model.AccessGrantStatusPending,
		IsURLTest:         true,
		OverrideConfig:    `{"subToken":"` + newSubToken() + `"}`,
		DeliveredAt:       &now,
		ExpiresAt:         &expiresAt,
		TrafficResetAt:    &resetAt,
		CycleSeconds:      cycleSeconds,
		CycleQuotaBytes:   trafficLimit,
		TrafficQuotaBytes: trafficLimit,
		PlanType:          &planType,
		SpeedLimitMbps:    speedLimit,
		ClientLimit:       clientLimit,
	}
	if country != "" {
		grant.Country = &country
	}
	if landingGroup != "" {
		grant.LandingGroup = &landingGroup
	}
	if nodeRef != "" {
		grant.NodeRef = &nodeRef
	}
	if productTitle != "" {
		grant.ProductTitle = &productTitle
	}
	histCount, err := db.DB.NewSelect().Model((*model.AccessGrant)(nil)).
		Where("user_id = ? AND endpoint_id = ?", user.ID, endpoint.ID).
		Count(r.Context())
	if err == nil && histCount > 0 {
		tag := fmt.Sprintf("%s #%d", endpoint.Tag, histCount+1)
		grant.TagOverride = &tag
	}
	if _, err := db.DB.NewInsert().Model(grant).Exec(r.Context()); err != nil {
		if existing, err2 := loadGrantByIDOrRef(r.Context(), externalOrderNo); err2 == nil {
			markMallOrderDelivered(r.Context(), externalOrderNo, existing.ID, endpointCode)
			logReleaseAttempt(r, start, existing, existing.EndpointID, http.StatusOK, 0, "", "delivered_and_webhook_queued", true)
			RespondServiceJSON(w, http.StatusOK, map[string]any{
				"code": 200, "message": "delivered_and_webhook_queued",
				"data": map[string]any{
					"subscriptionId":  existing.ID,
					"externalOrderNo": externalOrderNo,
					"status":          "active",
				},
			})
			return
		}
		logger.ErrorContext(r.Context(), "deliver-to-order: create grant failed", "external_order_no", externalOrderNo, "error", err)
		if _, delErr := db.DB.NewDelete().Model((*model.Credential)(nil)).Where("id = ?", credID).Exec(r.Context()); delErr != nil {
			logger.WarnContext(r.Context(), "deliver-to-order: rollback credential failed", "credential_id", credID, "error", delErr)
		}
		RespondServiceError(w, http.StatusInternalServerError, "failed to create subscription")
		return
	}

	if isSocks || endpoint.IsAgentless {
		if _, err := deliverGrant(r.Context(), r, grant); err != nil {
			logger.ErrorContext(r.Context(), "deliver-to-order: instant deliver failed", "external_order_no", externalOrderNo, "subscription_id", grant.ID, "error", err)
			logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusInternalServerError, 500, "DELIVER_FAILED", "failed to deliver subscription", false)
			RespondServiceError(w, http.StatusInternalServerError, "failed to deliver subscription")
			return
		}
	} else {
		n := createDesiredDeployments(r.Context(), grant.CredentialID, grant.EndpointID, model.CredentialStatusActive)
		if n == 0 {
			// 无 Agent 绑定：仍置 active 由控制台/自动流程补发，失败事件照常通知 Mall。
			if _, err := deliverGrant(r.Context(), r, grant); err != nil {
				logger.ErrorContext(r.Context(), "deliver-to-order: deliver without binding failed", "external_order_no", externalOrderNo, "error", err)
			}
			enqueueProvisionFailed(r.Context(), grant, "NO_AGENT_BINDING",
				"专线网络正在建立安全隧道，请稍候",
				fmt.Sprintf("endpoint %d (%s) has no active agent binding", endpoint.ID, endpointCode))
		} else {
			if _, err := deliverGrant(r.Context(), r, grant); err != nil {
				logger.ErrorContext(r.Context(), "deliver-to-order: deliver failed", "external_order_no", externalOrderNo, "error", err)
				logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusInternalServerError, 500, "DELIVER_FAILED", "failed to deliver subscription", false)
				RespondServiceError(w, http.StatusInternalServerError, "failed to deliver subscription")
				return
			}
		}
	}

	markMallOrderDelivered(r.Context(), externalOrderNo, grant.ID, endpointCode)
	logReleaseAttempt(r, start, grant, endpoint.ID, http.StatusOK, 0, "", "delivered_and_webhook_queued", true)
	RespondServiceJSON(w, http.StatusOK, map[string]any{
		"code": 200, "message": "delivered_and_webhook_queued",
		"data": map[string]any{
			"subscriptionId":  grant.ID,
			"externalOrderNo": externalOrderNo,
			"status":          "active",
		},
	})
}

// RegisterServiceAdminRoutes 管理台运维入口（X-Admin-Token）。
// 交付动作是 Noder 侧运维事实：运维采购录机/放行后才触发，Mall 不感知节点，
// 因此 deliver / deliver-to-order 只挂在这里，不暴露给 /api/service 服务契约。
func RegisterServiceAdminRoutes(r chi.Router) {
	r.Route("/api/admin/subscriptions", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Get("/pending", ListPendingSubscriptions)
		r.Get("/awaiting-dispatch", ListAwaitingDispatch)
		r.Get("/awaiting-dispatch/stats", GetAwaitingDispatchStats)
		r.Post("/deliver-to-order", DeliverToOrder)
		r.Post("/{id}/deliver", DeliverSubscription)
		r.Post("/{id}/assign", AssignSubscriptionEndpoint)
	})
	// 待履约订单列表（Mall 推送的收入收件箱），供控制台查看/分配。
	r.Route("/api/admin/orders", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Get("/", ListMallOrders)
	})
}

func strVal(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}
