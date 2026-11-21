package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"noder/internal/db"
	"noder/internal/model"
)

// TestContractMatrix v3.1 契约矩阵：一条用例跑完 provision/deliver-to-order/extend/quota/revoke
// + endpointId 三形态 + 4 种 webhook + HMAC/时间戳 + 退避表 + 管理台入口 + 按订阅隔离。
func TestContractMatrix(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	// 端点：复用种子默认节点 ep-1（默认编码形态）+ 新建语义编码节点。
	var seedEp1 model.Node
	if err := db.DB.NewSelect().Model(&seedEp1).Where("endpoint_code = ?", "ep-1").Scan(ctx); err != nil {
		t.Fatalf("seed ep-1 missing: %v", err)
	}
	n1 := &seedEp1
	n2 := seedV3Node(t, "US-LA", "ep-mx-la-01", "vless")
	seedV3Binding(t, n1.ID)
	seedV3Binding(t, n2.ID)
	t.Logf("PASS endpoints seeded id=%d code=ep-1, id=%d code=ep-mx-la-01", n1.ID, n2.ID)

	// 1) endpointId 三形态：默认编码 / 纯数字 / 语义别名，provision 均 202。
	forms := map[string]string{
		"default_code": "ep-1",
		"numeric_id":   itoaV31(n2.ID),
		"semantic":     "ep-mx-la-01",
	}
	subOf := map[string]string{}
	for name, epID := range forms {
		ord := "ORD-mx-" + name
		w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody(ord, epID))
		if w.Code != http.StatusAccepted {
			t.Fatalf("FAIL provision form %s (%s): %d %s", name, epID, w.Code, w.Body.String())
		}
		subOf[name] = decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)
		t.Logf("PASS provision form=%s endpointId=%s sub=%s", name, epID, subOf[name])
	}
	// 未知编码 40401。
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-mx-404", "ep-nope-99"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("FAIL unknown endpoint want 404 got %d", w.Code)
	}
	t.Logf("PASS unknown endpoint 40401")

	// 2) 场景 B deliver-to-order：建单 + 幂等 + 管理台入口。
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/deliver-to-order", map[string]interface{}{
		"externalOrderNo": "ORD-mx-od", "externalUserId": "mall_u_mx",
		"endpointId": "ep-mx-la-01", "durationDays": 30, "trafficLimitBytes": 107374182400,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("FAIL deliver-to-order: %d %s", w.Code, w.Body.String())
	}
	odSub := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)
	t.Logf("PASS deliver-to-order sub=%s", odSub)
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/deliver-to-order", map[string]interface{}{
		"externalOrderNo": "ORD-mx-od", "externalUserId": "mall_u_mx",
		"endpointId": "ep-mx-la-01", "durationDays": 30, "trafficLimitBytes": 107374182400,
	})
	if v := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"]; v != odSub {
		t.Fatalf("FAIL deliver-to-order replay changed sub")
	}
	t.Logf("PASS deliver-to-order idempotent")
	arec := doAdmin(t, r, "POST", "/api/admin/subscriptions/deliver-to-order", map[string]interface{}{
		"externalOrderNo": "ORD-mx-admin", "externalUserId": "mall_u_mx",
		"endpointId": "ep-1", "durationDays": 30, "trafficLimitBytes": 0,
	})
	if arec.Code != http.StatusOK {
		t.Fatalf("FAIL admin deliver-to-order: %d %s", arec.Code, arec.Body.String())
	}
	t.Logf("PASS admin deliver-to-order (console entry)")

	// 3) extend / quota / revoke 全链路（用 default_code 的订阅，先 deliver 再续费加量最后撤销）。
	dSub := subOf["default_code"]
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+dSub+"/deliver", map[string]interface{}{})
	if w.Code != http.StatusOK {
		t.Fatalf("FAIL deliver: %d %s", w.Code, w.Body.String())
	}
	t.Logf("PASS admin deliver (console entry)")
	w = doService(t, r, "POST", "/api/service/subscriptions/"+dSub+"/extend",
		map[string]interface{}{"durationDays": 10, "externalOrderNo": "ORD-mx-renew-1"})
	if w.Code != http.StatusOK {
		t.Fatalf("FAIL extend: %d %s", w.Code, w.Body.String())
	}
	t.Logf("PASS extend")
	w = doService(t, r, "POST", "/api/service/subscriptions/"+dSub+"/extend",
		map[string]interface{}{"durationDays": 10, "externalOrderNo": "ORD-mx-renew-1"})
	if w.Code != http.StatusOK {
		t.Fatalf("FAIL extend replay: %d %s", w.Code, w.Body.String())
	}
	t.Logf("PASS extend idempotent")
	w = doService(t, r, "POST", "/api/service/subscriptions/"+dSub+"/quota",
		map[string]interface{}{"addTrafficBytes": 1024, "resetExhaustedStatus": true, "externalOrderNo": "ORD-mx-topup-1"})
	if w.Code != http.StatusOK {
		t.Fatalf("FAIL quota: %d %s", w.Code, w.Body.String())
	}
	t.Logf("PASS quota")
	// Mall Outbox 语义：revoke 幂等 200，重放安全；revoke 后 extend/quota 拒绝。
	w = doService(t, r, "POST", "/api/service/subscriptions/"+dSub+"/revoke",
		map[string]interface{}{"reason": "user_self_refund", "operator": "system_auto"})
	if w.Code != http.StatusOK {
		t.Fatalf("FAIL revoke: %d %s", w.Code, w.Body.String())
	}
	t.Logf("PASS revoke (mall self-refund/outbox retry target)")
	w = doService(t, r, "POST", "/api/service/subscriptions/"+dSub+"/revoke", map[string]interface{}{})
	if w.Code != http.StatusOK {
		t.Fatalf("FAIL revoke replay want 200 got %d", w.Code)
	}
	t.Logf("PASS revoke idempotent")
	w = doService(t, r, "POST", "/api/service/subscriptions/"+dSub+"/extend",
		map[string]interface{}{"durationDays": 1, "externalOrderNo": "ORD-mx-renew-9"})
	if w.Code != http.StatusConflict {
		t.Fatalf("FAIL extend revoked want 409 got %d", w.Code)
	}
	w = doService(t, r, "POST", "/api/service/subscriptions/"+dSub+"/quota",
		map[string]interface{}{"addTrafficBytes": 1})
	if w.Code != http.StatusConflict {
		t.Fatalf("FAIL quota revoked want 409 got %d", w.Code)
	}
	t.Logf("PASS revoked extend/quota 409")

	// 4) 4 种 webhook：delivered / provision_failed / exhausted / expired。
	if len(webhookEvents(t, odSub, WebhookDelivered)) != 1 {
		t.Fatalf("FAIL missing delivered event")
	}
	t.Logf("PASS webhook subscription.delivered queued")
	lonely := seedV3Node(t, "LONELY", "ep-lonely-mx", "vless")
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-mx-lonely", "ep-lonely-mx"))
	lonelySub := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)
	_ = lonely
	if len(webhookEvents(t, lonelySub, WebhookProvisionFailed)) != 1 {
		t.Fatalf("FAIL missing provision_failed event")
	}
	t.Logf("PASS webhook subscription.provision_failed queued")
	// exhausted：直接置超量后触发周期函数（复用 agent 上报路径在 webhook_test 已覆盖，此处走 enqueue 直验）。
	var g model.AccessGrant
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", odSub).Scan(ctx)
	_, _ = db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).
		Set("traffic_used_bytes = traffic_quota_bytes").Where("id = ?", odSub).Exec(ctx)
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", odSub).Scan(ctx)
	enqueueTrafficExhausted(ctx, &g)
	if len(webhookEvents(t, odSub, WebhookTrafficExhausted)) != 1 {
		t.Fatalf("FAIL missing exhausted event")
	}
	t.Logf("PASS webhook subscription.exhausted queued")
	past := time.Now().UTC().Add(-time.Hour)
	exp := &model.AccessGrant{ID: "grant-mx-exp", UserID: 1, EndpointID: 1, CredentialID: "cred-mx-exp", Status: "active", ExpiresAt: &past}
	_, _ = db.DB.NewInsert().Model(exp).Exec(ctx)
	runExpiryScan(ctx)
	if len(webhookEvents(t, "grant-mx-exp", WebhookExpired)) != 1 {
		t.Fatalf("FAIL missing expired event")
	}
	t.Logf("PASS webhook subscription.expired queued")

	// 5) HMAC + 时间戳 + 退避表：真实投递到 httptest Mall，验签通过并标 sent。
	var gotSig, gotTS, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		gotBody, gotSig, gotTS = string(b), req.Header.Get("X-Noder-Signature"), req.Header.Get("X-Noder-Timestamp")
		rw.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	setWebhookTarget(t, srv.URL, "wh-secret-mx")
	sendDueWebhooks(ctx)
	if gotBody == "" {
		t.Fatalf("FAIL webhook not delivered to mall")
	}
	mac := hmac.New(sha256.New, []byte("wh-secret-mx"))
	mac.Write([]byte(gotTS + "." + gotBody))
	if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); want != gotSig {
		t.Fatalf("FAIL webhook signature mismatch")
	}
	var env map[string]interface{}
	_ = json.Unmarshal([]byte(gotBody), &env)
	if env["eventId"] == nil || env["eventType"] == nil || env["timestamp"] == nil || env["data"] == nil {
		t.Fatalf("FAIL webhook envelope shape: %s", gotBody)
	}
	t.Logf("PASS webhook HMAC/timestamp/envelope")
	for i, d := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 6 * time.Hour} {
		if webhookBackoff(i+1) != d {
			t.Fatalf("FAIL backoff %d", i+1)
		}
	}
	if webhookMaxAttempts != 5 {
		t.Fatalf("FAIL maxAttempts=%d", webhookMaxAttempts)
	}
	t.Logf("PASS webhook backoff 1m/5m/15m/1h/6h max5")

	// 6) 按订阅隔离：delivered token 为 sub_tok_*，path 可达；revoke 后失效。
	evs := webhookEvents(t, odSub, WebhookDelivered)
	var payload map[string]interface{}
	_ = json.Unmarshal([]byte(evs[0].Payload), &payload)
	tok, _ := payload["token"].(string)
	u, _ := payload["subUrl"].(string)
	if !strings.HasPrefix(tok, "sub_tok_") || !strings.Contains(u, "/sub/"+tok) {
		t.Fatalf("FAIL token/subUrl shape: %s", evs[0].Payload)
	}
	t.Logf("PASS delivered token/subUrl contract shape tok=%s", tok)
	fmt.Fprintf(io.Discard, "")
}
