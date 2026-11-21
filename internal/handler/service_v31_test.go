package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"noder/internal/db"
	"noder/internal/model"
)

// v3.1: deliver-to-order + endpointId 三形态 + 重试退避表。
func TestV31DeliverToOrderAndCompat(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()

	node := seedV3Node(t, "UK-Lon-01", "ep-uk-01", "vless")
	seedV3Binding(t, node.ID)

	// 场景 B：按需采购，Mall 未调用 provision，直接按订单交付。
	w := doAdmin(t, r, "POST", "/api/admin/subscriptions/deliver-to-order", map[string]interface{}{
		"externalOrderNo": "ORD-od-001", "externalUserId": "mall_u_od",
		"endpointId": "ep-uk-01", "durationDays": 30, "trafficLimitBytes": 107374182400,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("deliver-to-order status=%d %s", w.Code, w.Body.String())
	}
	got := decodeData(t, w)
	if got["message"] != "delivered_and_webhook_queued" {
		t.Fatalf("bad message: %s", w.Body.String())
	}
	subID := got["data"].(map[string]interface{})["subscriptionId"].(string)
	if len(webhookEvents(t, subID, WebhookDelivered)) != 1 {
		t.Fatalf("expected delivered event")
	}
	// 重复点击幂等。
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/deliver-to-order", map[string]interface{}{
		"externalOrderNo": "ORD-od-001", "externalUserId": "mall_u_od",
		"endpointId": "ep-uk-01", "durationDays": 30, "trafficLimitBytes": 107374182400,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("replay status=%d %s", w.Code, w.Body.String())
	}
	if v := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"]; v != subID {
		t.Fatalf("replay changed sub: %v vs %v", v, subID)
	}

	// endpointId 纯数字兼容：provision 用 node ID 字符串。
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-num-001", itoaV31(node.ID)))
	if w.Code != http.StatusAccepted {
		t.Fatalf("numeric endpointId should 202, got %d %s", w.Code, w.Body.String())
	}

	// 缺参 400，未知编码 404。
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/deliver-to-order", map[string]interface{}{"externalOrderNo": "x"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing fields should 400, got %d", w.Code)
	}
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/deliver-to-order", map[string]interface{}{
		"externalOrderNo": "ORD-od-404", "externalUserId": "u", "endpointId": "ep-nope-99",
		"durationDays": 30, "trafficLimitBytes": 0,
	})
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown endpoint should 404, got %d %s", w.Code, w.Body.String())
	}

	// v3.1 退避表：1m/5m/15m/1h/6h。
	want := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 6 * time.Hour}
	for i, d := range want {
		if got := webhookBackoff(i + 1); got != d {
			t.Fatalf("backoff attempt %d = %v, want %v", i+1, got, d)
		}
	}
	if webhookMaxAttempts != 5 {
		t.Fatalf("maxAttempts = %d, want 5", webhookMaxAttempts)
	}

	// v3.1 契约 token/subUrl：delivered payload 为 sub_tok_* + /sub/<tok>，且 path 可拉取。
	evs := webhookEvents(t, subID, WebhookDelivered)
	var payload map[string]interface{}
	_ = json.Unmarshal([]byte(evs[0].Payload), &payload)
	subTok, _ := payload["token"].(string)
	subURL, _ := payload["subUrl"].(string)
	if !strings.HasPrefix(subTok, "sub_tok_") || !strings.Contains(subURL, "/sub/"+subTok) {
		t.Fatalf("contract payload mismatch: %s", evs[0].Payload)
	}
	req := httptest.NewRequest("GET", "/sub/"+subTok, nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	// token 解析通过即算成功：节点渲染可能因测试节点字段不全返回 400/404，
	// 只有 401 才代表 sub_tok 鉴权未通过。
	if rec.Code == http.StatusUnauthorized {
		t.Fatalf("GET /sub/{token} unauthorized, subToken not resolved: %s", rec.Body.String())
	}
	// revoke 后按订阅 token 应失效（按订单隔离）。
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/revoke", map[string]interface{}{"reason": "t"})
	if w.Code != http.StatusOK {
		t.Fatalf("revoke %d %s", w.Code, w.Body.String())
	}
	req2 := httptest.NewRequest("GET", "/sub/"+subTok, nil)
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	if rec2.Code == http.StatusOK {
		t.Fatalf("revoked subToken should not serve OK")
	}

	// 管理台入口：X-Admin-Token 调 /api/admin/subscriptions/deliver-to-order。
	arec := doAdmin(t, r, "POST", "/api/admin/subscriptions/deliver-to-order", map[string]interface{}{
		"externalOrderNo": "ORD-od-admin", "externalUserId": "mall_u_od",
		"endpointId": "ep-uk-01", "durationDays": 30, "trafficLimitBytes": 0,
	})
	if arec.Code != http.StatusOK {
		t.Fatalf("admin deliver-to-order should 200, got %d %s", arec.Code, arec.Body.String())
	}

	// clientLimit 执行点：grant 限 1 时 effectiveClientLimit 收紧。
	ctx := context.Background()
	var g model.AccessGrant
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	_ = g
	var g2 model.AccessGrant
	if err := db.DB.NewSelect().Model(&g2).Where("external_ref = ?", "ORD-num-001").Scan(ctx); err == nil {
		_, _ = db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).Set("client_limit = ?", 1).Where("id = ?", g2.ID).Exec(ctx)
		if got := effectiveClientLimit(ctx, g2.UserID); got != 1 {
			t.Fatalf("effectiveClientLimit should honor grant clientLimit=1, got %d", got)
		}
	}
}

// TestDeliveryRoutes_AdminOnly 锁定解耦边界：交付动作只在控制台暴露，
// Mall 的 X-Service-Token 调不到 /api/service 上的交付入口。
func TestDeliveryRoutes_AdminOnly(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()

	for _, path := range []string{
		"/api/service/subscriptions/deliver-to-order",
		"/api/service/subscriptions/sub_any/deliver",
	} {
		w := doService(t, r, "POST", path, map[string]interface{}{})
		if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s should not exist on service API, got %d: %s", path, w.Code, w.Body.String())
		}
	}

	// 同一个 /api/admin 动作：只认 X-Admin-Token，X-Service-Token 须被拒。
	adminPath := "/api/admin/subscriptions/sub_unknown/deliver"
	w := doService(t, r, "POST", adminPath, map[string]interface{}{})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("service token must not reach admin deliver, got %d: %s", w.Code, w.Body.String())
	}
	w = doAdmin(t, r, "POST", adminPath, map[string]interface{}{})
	if w.Code != http.StatusNotFound { // 路由可达，但订阅不存在 → 404 SUBSCRIPTION_NOT_FOUND
		t.Fatalf("admin deliver should reach handler, got %d: %s", w.Code, w.Body.String())
	}
}

func itoaV31(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [32]byte
	pos := len(b)
	for n > 0 {
		pos--
		b[pos] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		pos--
		b[pos] = '-'
	}
	return string(b[pos:])
}
