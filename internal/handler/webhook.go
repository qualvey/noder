package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/logger"
	"noder/internal/model"
)

// v3.0 Noder→Mall 事件类型（状态收口后：exhausted 替代 traffic_exhausted）。
const (
	WebhookDelivered        = "subscription.delivered"
	WebhookProvisionFailed  = "subscription.provision_failed"
	WebhookTrafficExhausted = "subscription.exhausted"
	WebhookExpired          = "subscription.expired"
)

const (
	webhookMaxAttempts = 5
	webhookSendTimeout = 10 * time.Second
	// P0: 缺 webhook 投递配置时的告警节流，避免 worker 每 15s 刷一条 WARN。
	missingWebhookWarnInterval = 5 * time.Minute
)

var (
	missingWebhookWarnMu   sync.Mutex
	lastMissingWebhookWarn time.Time
)

// orderNoOf 统一从 grant 取 external_order_no（structured log 用，空返回 ""）。
func orderNoOf(grant *model.AccessGrant) string {
	if grant == nil || grant.ExternalRef == nil {
		return ""
	}
	return strings.TrimSpace(*grant.ExternalRef)
}

// throttleMissingWebhookWarn 缺配置告警节流：首轮必打，之后每 5 分钟最多一条。
func throttleMissingWebhookWarn() bool {
	now := time.Now()
	missingWebhookWarnMu.Lock()
	defer missingWebhookWarnMu.Unlock()
	if lastMissingWebhookWarn.IsZero() || now.Sub(lastMissingWebhookWarn) >= missingWebhookWarnInterval {
		lastMissingWebhookWarn = now
		return true
	}
	return false
}

func webhookSetting(ctx context.Context, key string) string {
	var s model.AppSetting
	if err := db.DB.NewSelect().Model(&s).Where("key = ?", key).Scan(ctx); err == nil {
		if v := strings.TrimSpace(s.Value); v != "" {
			return v
		}
	}
	// DB 为空时回落到环境变量（config.Cfg），运维可用 MALL_WEBHOOK_URL 等注入默认值。
	switch key {
	case "mall_webhook_url":
		return strings.TrimSpace(config.Cfg.MallWebhookURL)
	case "noder_webhook_secret":
		return strings.TrimSpace(config.Cfg.NoderWebhookSecret)
	case "admin_alert_webhook_url":
		return strings.TrimSpace(config.Cfg.AdminAlertWebhookURL)
	default:
		return ""
	}
}

func signWebhookPayload(secret, timestamp, rawBody string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "." + rawBody))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// enqueueWebhookEvent 写入外发箱，eventID 全局唯一（幂等键），已存在则直接返回 false。
// P0 可观测：成功入队打 INFO（grep external_order_no 可见），幂等命中打 DEBUG。
func enqueueWebhookEvent(ctx context.Context, eventID, eventType, subscriptionID string, externalOrderNo *string, data map[string]any) (bool, error) {
	payloadBytes, _ := json.Marshal(data)
	now := time.Now().UTC()
	orderNo := ""
	if externalOrderNo != nil {
		orderNo = strings.TrimSpace(*externalOrderNo)
	}
	ev := &model.WebhookEvent{
		EventID:         eventID,
		EventType:       eventType,
		SubscriptionID:  subscriptionID,
		ExternalOrderNo: externalOrderNo,
		Payload:         string(payloadBytes),
		Status:          "pending",
		NextRetryAt:     &now,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	res, err := db.DB.NewInsert().Model(ev).On("CONFLICT (event_id) DO NOTHING").Exec(ctx)
	if err != nil {
		logger.ErrorContext(ctx, "webhook enqueue failed",
			"event_id", eventID, "event_type", eventType,
			"subscription_id", subscriptionID, "external_order_no", orderNo, "error", err)
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		logger.DebugContext(ctx, "webhook enqueue duplicate ignored",
			"event_id", eventID, "event_type", eventType,
			"subscription_id", subscriptionID, "external_order_no", orderNo)
		return false, nil
	}
	logger.InfoContext(ctx, "webhook event queued",
		"event_id", eventID, "event_type", eventType,
		"subscription_id", subscriptionID, "external_order_no", orderNo)
	return true, nil
}

// grantSubToken 从 grant.OverrideConfig 解析按订阅凭证 token（v3.1 契约形态 sub_tok_*）。
// 缺失返回 ""，调用方用 ensureGrantSubToken 补齐。
func grantSubToken(grant *model.AccessGrant) string {
	if grant == nil || strings.TrimSpace(grant.OverrideConfig) == "" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(grant.OverrideConfig), &m); err != nil {
		return ""
	}
	if v, _ := m["subToken"].(string); strings.HasPrefix(strings.TrimSpace(v), "sub_tok_") {
		return strings.TrimSpace(v)
	}
	return ""
}

// newSubToken 生成按订阅凭证 token。
func newSubToken() string {
	return "sub_tok_" + randomHex(8)
}

// ensureGrantSubToken 保证 grant 持有 subToken 并落库（历史行补齐，幂等）。
func ensureGrantSubToken(ctx context.Context, grant *model.AccessGrant) string {
	if tok := grantSubToken(grant); tok != "" {
		return tok
	}
	tok := newSubToken()
	var m map[string]any
	if strings.TrimSpace(grant.OverrideConfig) != "" {
		_ = json.Unmarshal([]byte(grant.OverrideConfig), &m)
	}
	if m == nil {
		m = map[string]any{}
	}
	m["subToken"] = tok
	raw, _ := json.Marshal(m)
	grant.OverrideConfig = string(raw)
	_, _ = db.DB.NewUpdate().Model(grant).Column("override_config").WherePK().Exec(ctx)
	return tok
}

// buildDeliveredData 组装 subscription.delivered 的 data 段。
// v3.1 契约：token 为按订阅凭证（sub_tok_*），subUrl 为 path 形态 /sub/<token>；
// 同时保留 userToken/subUrlLegacy 供存量 Mall 兼容。
func buildDeliveredData(r *http.Request, grant *model.AccessGrant, user *model.User, node *model.Endpoint) map[string]any {
	baseURL := getBaseURL(r)
	subToken := grantSubToken(grant)
	if subToken == "" {
		subToken = newSubToken()
	}
	userToken := ""
	if user != nil {
		userToken = user.Token
	}
	nodeTitle := ""
	protocol := ""
	if node != nil {
		nodeTitle = node.Tag
		if nodeTitle == "" {
			nodeTitle = node.NodeName
		}
		protocol = node.Protocol
	}
	startsAt := ""
	if grant.StartsAt != nil {
		startsAt = grant.StartsAt.UTC().Format(time.RFC3339)
	} else if grant.DeliveredAt != nil {
		startsAt = grant.DeliveredAt.UTC().Format(time.RFC3339)
	}
	expiresAt := ""
	if grant.ExpiresAt != nil {
		expiresAt = grant.ExpiresAt.UTC().Format(time.RFC3339)
	}
	data := map[string]any{
		"subscriptionId": grant.ID,
		"status":         "active",
		"startsAt":       startsAt,
		"expiresAt":      expiresAt,
		"token":          subToken,
		"subUrl":         fmt.Sprintf("%s/sub/%s", baseURL, subToken),
		"nodeTitle":      nodeTitle,
		"protocol":       protocol,
		// 透明化计费/管控参数（v3.1 契约修正：仅接纳+透出，限速/设备数执行状态见 docs/api.md §5.6）。
		"planType":       strVal(grant.PlanType),
		"speedLimitMbps": grant.SpeedLimitMbps,
		"clientLimit":    grant.ClientLimit,
		// 存量兼容：老 Mall 按 userToken 拉取 /sub?token= 仍可用。
		"userToken": userToken,
	}
	if userToken != "" {
		data["subUrlLegacy"] = fmt.Sprintf("%s/sub?token=%s", baseURL, userToken)
	}
	if grant.ExternalRef != nil {
		data["externalOrderNo"] = *grant.ExternalRef
	}
	if user != nil && user.ExternalID != nil {
		data["externalUserId"] = *user.ExternalID
	}
	return data
}

// loadGrantParties 加载 grant 关联的 user 与 node（webhook payload 用）。
func loadGrantParties(ctx context.Context, grant *model.AccessGrant) (*model.User, *model.Endpoint) {
	var user model.User
	_ = db.DB.NewSelect().Model(&user).Where("id = ?", grant.UserID).Scan(ctx)
	var node model.Endpoint
	_ = db.DB.NewSelect().Model(&node).Where("id = ?", grant.EndpointID).Scan(ctx)
	return &user, &node
}

// deliverGrant 将 pending 订阅置为 active 并入队 delivered 事件（幂等：已 active 直接返回）。
// baseURL 为空时调用方需保证仅用于非 delivered 路径；delivered payload 需要 subUrl。
// P0 可观测：delivered 成功打 INFO（含 subscription_id/external_order_no/event_id），失败打 ERROR。
func deliverGrant(ctx context.Context, r *http.Request, grant *model.AccessGrant) (bool, error) {
	if grant.Status == model.AccessGrantStatusActive {
		logger.DebugContext(ctx, "deliverGrant: already active, skip",
			"subscription_id", grant.ID, "external_order_no", orderNoOf(grant))
		return false, nil
	}
	if grant.Status == model.AccessGrantStatusRevoked {
		logger.WarnContext(ctx, "deliverGrant: subscription revoked",
			"subscription_id", grant.ID, "external_order_no", orderNoOf(grant))
		return false, fmt.Errorf("subscription is revoked")
	}
	now := time.Now().UTC()
	grant.Status = model.AccessGrantStatusActive
	grant.StartsAt = &now
	grant.UpdatedAt = now
	if _, err := db.DB.NewUpdate().Model(grant).
		Column("status", "starts_at", "updated_at").WherePK().Exec(ctx); err != nil {
		return false, err
	}
	if _, err := db.DB.NewUpdate().Model((*model.Credential)(nil)).
		Set("status = ?", model.CredentialStatusActive).
		Set("updated_at = ?", now).
		Where("id = ? AND status <> ?", grant.CredentialID, model.CredentialStatusRevoked).Exec(ctx); err != nil {
		logger.WarnContext(ctx, "deliverGrant: activate credential failed",
			"subscription_id", grant.ID, "external_order_no", orderNoOf(grant),
			"credential_id", grant.CredentialID, "error", err)
	}
	// socks 直连 / 免 Agent 节点无需下发部署。
	var ep model.Endpoint
	needDeploy := false
	if err := db.DB.NewSelect().Model(&ep).Where("id = ?", grant.EndpointID).Scan(ctx); err == nil {
		isSocks := grant.Format != nil && *grant.Format == "socks"
		if !isSocks && ep.Protocol != "socks5" && !ep.IsAgentless {
			needDeploy = true
		}
	}
	if needDeploy {
		createDesiredDeployments(ctx, grant.CredentialID, grant.EndpointID, model.CredentialStatusActive)
	}
	user, node := loadGrantParties(ctx, grant)
	ensureGrantSubToken(ctx, grant)
	_, err := enqueueWebhookEvent(ctx, grant.ID+":delivered", WebhookDelivered, grant.ID, grant.ExternalRef, buildDeliveredData(r, grant, user, node))
	if err != nil {
		logger.ErrorContext(ctx, "deliverGrant: enqueue delivered event failed",
			"subscription_id", grant.ID, "external_order_no", orderNoOf(grant), "error", err)
		return true, err
	}
	logger.InfoContext(ctx, "subscription delivered",
		"subscription_id", grant.ID, "external_order_no", orderNoOf(grant),
		"endpoint_id", grant.EndpointID, "credential_id", grant.CredentialID,
		"event_type", WebhookDelivered, "event_id", grant.ID+":delivered")
	return true, nil
}

func enqueueProvisionFailed(ctx context.Context, grant *model.AccessGrant, code, publicReason, technical string) {
	data := map[string]any{
		"subscriptionId":  grant.ID,
		"errorCode":       code,
		"publicReason":    publicReason,
		"technicalDetail": technical,
	}
	if grant.ExternalRef != nil {
		data["externalOrderNo"] = *grant.ExternalRef
	}
	_, _ = enqueueWebhookEvent(ctx, grant.ID+":failed:"+code, WebhookProvisionFailed, grant.ID, grant.ExternalRef, data)
	logger.WarnContext(ctx, "subscription provision failed",
		"subscription_id", grant.ID, "external_order_no", orderNoOf(grant),
		"endpoint_id", grant.EndpointID, "error_code", code, "technical", technical)
	// v3.1 §5.2/§6：technicalDetail 同步抄送管理员告警通道（买家仅见 publicReason）。
	sendAdminAlert(ctx, WebhookProvisionFailed, technical, data)
}

func enqueueTrafficExhausted(ctx context.Context, grant *model.AccessGrant) {
	data := map[string]any{
		"subscriptionId": grant.ID,
		"usedBytes":      grant.TrafficUsedBytes,
		"quotaBytes":     grant.TrafficQuotaBytes,
		"exhaustedAt":    time.Now().UTC().Format(time.RFC3339),
	}
	if grant.ExternalRef != nil {
		data["externalOrderNo"] = *grant.ExternalRef
	}
	_, _ = enqueueWebhookEvent(ctx,
		fmt.Sprintf("%s:exhausted:%d", grant.ID, grant.TrafficQuotaBytes),
		WebhookTrafficExhausted, grant.ID, grant.ExternalRef, data)
}

func enqueueExpired(ctx context.Context, grant *model.AccessGrant) {
	if grant.ExpiresAt == nil {
		return
	}
	data := map[string]any{
		"subscriptionId": grant.ID,
		"expiredAt":      grant.ExpiresAt.UTC().Format(time.RFC3339),
	}
	if grant.ExternalRef != nil {
		data["externalOrderNo"] = *grant.ExternalRef
	}
	_, _ = enqueueWebhookEvent(ctx,
		fmt.Sprintf("%s:expired:%d", grant.ID, grant.ExpiresAt.Unix()),
		WebhookExpired, grant.ID, grant.ExternalRef, data)
}

func webhookBackoff(attempts int) time.Duration {
	// v3.1 契约：1分钟、5分钟、15分钟、1小时、6小时，最多重试 5 次。
	switch attempts {
	case 1:
		return time.Minute
	case 2:
		return 5 * time.Minute
	case 3:
		return 15 * time.Minute
	case 4:
		return time.Hour
	default:
		return 6 * time.Hour
	}
}

// sendAdminAlert 将 technicalDetail 发送至管理员告警通道（best-effort）。
// 配置键 admin_alert_webhook_url（可选）；未配置时记 WARN 日志，不影响主流程。
func sendAdminAlert(ctx context.Context, eventType, technical string, data map[string]any) {
	url := webhookSetting(ctx, "admin_alert_webhook_url")
	if url == "" {
		logger.WarnContext(ctx, "admin alert (no webhook configured)",
			"event_type", eventType, "technical", technical)
		return
	}
	body, _ := json.Marshal(map[string]any{
		"eventType":       eventType,
		"technicalDetail": technical,
		"data":            data,
		"at":              time.Now().UTC().Format(time.RFC3339),
	})
	go func() {
		client := &http.Client{Timeout: 5 * time.Second}
		req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			logger.ErrorContext(context.Background(), "admin alert build request failed",
				"event_type", eventType, "error", err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			logger.ErrorContext(context.Background(), "admin alert delivery failed",
				"event_type", eventType, "error", err)
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
}

// webhookDeliveryConfigured 检查 Mall 回调投递配置是否齐全。
// 缺任何一项，外发箱事件都只能堆积为 pending，永远发不出去。
func webhookDeliveryConfigured(ctx context.Context) (urlSet, secretSet bool) {
	return webhookSetting(ctx, "mall_webhook_url") != "", webhookSetting(ctx, "noder_webhook_secret") != ""
}

// requireWebhookDelivery 是 Mall 同步入口的前置门禁：承诺了异步回调的口子
// （provision / deliver / deliver-to-order）在产生事件前必须先确认回调可达，
// 否则直接报错，让 Mall 侧立刻可见，而不是 202 受理后石沉大海。
func requireWebhookDelivery(ctx context.Context) error {
	urlSet, secretSet := webhookDeliveryConfigured(ctx)
	if urlSet && secretSet {
		return nil
	}
	missing := "mall_webhook_url"
	if urlSet {
		missing = "noder_webhook_secret"
	} else if secretSet {
		missing = "mall_webhook_url"
	} else {
		missing = "mall_webhook_url, noder_webhook_secret"
	}
	return fmt.Errorf("mall webhook callback not configured (missing %s)", missing)
}

// sendDueWebhooks 发送到期的外发事件，worker 每轮调用。
// P0 可观测：缺投递配置时节流 WARN（首轮必打，之后 5 分钟一条）；无到期事件打 DEBUG。
func sendDueWebhooks(ctx context.Context) {
	url := webhookSetting(ctx, "mall_webhook_url")
	secret := webhookSetting(ctx, "noder_webhook_secret")
	if url == "" || secret == "" {
		if throttleMissingWebhookWarn() {
			logger.WarnContext(ctx, "webhook sender skipped: mall_webhook_url or noder_webhook_secret not configured",
				"mall_url_set", url != "", "secret_set", secret != "")
		}
		return
	}
	now := time.Now().UTC()
	var events []model.WebhookEvent
	if err := db.DB.NewSelect().Model(&events).
		Where("status IN ('pending','retry')").
		Where("(next_retry_at IS NULL OR next_retry_at <= ?)", now).
		Order("created_at ASC").Limit(20).Scan(ctx); err != nil {
		logger.WarnContext(ctx, "webhook sender: query due events failed", "error", err)
		return
	} else if len(events) == 0 {
		logger.DebugContext(ctx, "webhook sender: no due events")
		return
	}
	client := &http.Client{Timeout: webhookSendTimeout}
	for i := range events {
		ev := &events[i]
		body := ev.Payload
		// 事件信封：v3.0 {eventId, eventType, timestamp, data}。
		envelope, _ := json.Marshal(map[string]any{
			"eventId":   ev.EventID,
			"eventType": ev.EventType,
			"timestamp": time.Now().UTC().UnixMilli(),
			"data":      json.RawMessage(body),
		})
		raw := string(envelope)
		timestamp := strconv.FormatInt(time.Now().UTC().UnixMilli(), 10)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBufferString(raw))
		if err != nil {
			markWebhookResult(ctx, ev, false, "build request: "+err.Error())
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Noder-Timestamp", timestamp)
		req.Header.Set("X-Noder-Signature", signWebhookPayload(secret, timestamp, raw))
		start := time.Now()
		resp, err := client.Do(req)
		latency := time.Since(start).Milliseconds()
		httpStatus := 0
		var respBody *string
		if resp != nil {
			httpStatus = resp.StatusCode
			respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, int64(serviceRequestLogBodyLimit+1)))
			_ = resp.Body.Close()
			respCT := strings.ToLower(resp.Header.Get("Content-Type"))
			respBody = sanitizeCapturedBody(respBytes, serviceRequestLogBodyLimit, respCT)
		}
		// Noder→Mall 出站请求审计（best-effort）。
		eventID := ev.EventID
		reqBody := sanitizeCapturedBody([]byte(raw), serviceRequestLogBodyLimit, "application/json")
		RecordRequestLog("noder", "outbound", http.MethodPost, url, &ev.SubscriptionID,
			"", &eventID, httpStatus, latency, reqBody, respBody)
		if err != nil {
			markWebhookResult(ctx, ev, false, err.Error())
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			markWebhookResult(ctx, ev, true, "")
		} else {
			markWebhookResult(ctx, ev, false, fmt.Sprintf("mall responded %d", resp.StatusCode))
		}
	}
}

func markWebhookResult(ctx context.Context, ev *model.WebhookEvent, ok bool, errMsg string) {
	now := time.Now().UTC()
	orderNo := ""
	if ev.ExternalOrderNo != nil {
		orderNo = strings.TrimSpace(*ev.ExternalOrderNo)
	}
	if ok {
		_, _ = db.DB.NewUpdate().Model((*model.WebhookEvent)(nil)).
			Set("status = ?", "sent").
			Set("last_error = NULL").
			Set("updated_at = ?", now).
			Where("id = ?", ev.ID).Exec(ctx)
		logger.InfoContext(ctx, "webhook delivered",
			"event_id", ev.EventID, "event_type", ev.EventType,
			"subscription_id", ev.SubscriptionID, "external_order_no", orderNo)
		return
	}
	attempts := ev.Attempts + 1
	status := "retry"
	next := now.Add(webhookBackoff(attempts))
	if attempts >= webhookMaxAttempts {
		status = "failed"
	}
	var lastErr *string
	if errMsg != "" {
		s := errMsg
		if len(s) > 1024 {
			s = s[:1024]
		}
		lastErr = &s
	}
	_, _ = db.DB.NewUpdate().Model((*model.WebhookEvent)(nil)).
		Set("status = ?", status).
		Set("attempts = ?", attempts).
		Set("next_retry_at = ?", next).
		Set("last_error = ?", lastErr).
		Set("updated_at = ?", now).
		Where("id = ?", ev.ID).Exec(ctx)
	logger.WarnContext(ctx, "webhook delivery failed",
		"event_id", ev.EventID, "event_type", ev.EventType,
		"subscription_id", ev.SubscriptionID, "external_order_no", orderNo,
		"attempts", attempts, "status", status, "error", errMsg,
	)
}

// StartWebhookWorker 周期投递外发箱。
func StartWebhookWorker(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sendDueWebhooks(ctx)
		}
	}
}
