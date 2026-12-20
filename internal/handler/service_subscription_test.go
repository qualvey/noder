package handler

// v3.0 Mall↔Noder 通信契约测试：provision / deliver / extend / quota / revoke + Webhook 外发箱。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"noder/internal/db"
	"noder/internal/model"
)

func doService(t *testing.T, r *chi.Mux, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("X-Service-Token", "test-service-token")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// doAdmin 调用 Noder 控制台运维接口（X-Admin-Token）。交付动作已从
// /api/service 契约移除，只应通过这里触发。
func doAdmin(t *testing.T, r *chi.Mux, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("X-Admin-Token", "admin-secret")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeData(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON response %d: %s", w.Code, w.Body.String())
	}
	data, _ := resp["data"].(map[string]any)
	return map[string]any{"code": resp["code"], "message": resp["message"], "data": data, "error": resp["error"]}
}

func seedV3Node(t *testing.T, tag, code, protocol string) *model.Endpoint {
	t.Helper()
	n := &model.Endpoint{
		Tag: tag, NodeName: tag, Protocol: protocol,
		ServerAddress: "198.51.100.1", ServerPort: 443,
		EndpointCode: &code, IsActive: true, Status: "active",
	}
	if _, err := db.DB.NewInsert().Model(n).Exec(context.Background()); err != nil {
		t.Fatalf("insert node: %v", err)
	}
	return n
}

func seedV3Binding(t *testing.T, nodeID int64) {
	t.Helper()
	now := time.Now().UTC()
	agent := &model.AgentNode{ID: "ag_v3_" + fmt.Sprint(nodeID), Name: "ag", Status: "online", LastHeartbeatAt: &now, XrayStatus: "online", XrayUpdatedAt: &now}
	_, _ = db.DB.NewInsert().Model(agent).Exec(context.Background())
	_, _ = db.DB.NewInsert().Model(&model.EndpointAgentBinding{EndpointID: nodeID, AgentNodeID: agent.ID, Status: "active"}).Exec(context.Background())
}

func provisionBody(orderNo, code string) map[string]any {
	return map[string]any{
		"externalUserId":    "mall_u_v3",
		"externalOrderNo":   orderNo,
		"endpointId":        code,
		"planType":          "exclusive",
		"durationDays":      30,
		"trafficLimitBytes": 107374182400,
		"speedLimitMbps":    100,
		"clientLimit":       2,
	}
}

func webhookEvents(t *testing.T, subID, eventType string) []model.WebhookEvent {
	t.Helper()
	var evs []model.WebhookEvent
	if err := db.DB.NewSelect().Model(&evs).
		Where("subscription_id = ? AND event_type = ?", subID, eventType).
		Scan(context.Background()); err != nil {
		t.Fatalf("query webhook events: %v", err)
	}
	return evs
}

func TestV3ProvisionDeliverExtendQuotaRevoke(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	node := seedV3Node(t, "US-LA-Vless-01", "ep-us-la-01", "vless")
	seedV3Binding(t, node.ID)

	// 1. provision → 202
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-v3-001", "ep-us-la-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision status=%d body=%s", w.Code, w.Body.String())
	}
	got := decodeData(t, w)
	if got["code"] != float64(202) || got["message"] != "provisioning_accepted" {
		t.Fatalf("bad provision envelope: %s", w.Body.String())
	}
	data := got["data"].(map[string]any)
	subID := data["subscriptionId"].(string)
	if data["status"] != "pending" || data["externalOrderNo"] != "ORD-v3-001" {
		t.Fatalf("bad provision data: %v", data)
	}
	var g model.AccessGrant
	if err := db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx); err != nil {
		t.Fatalf("grant not found: %v", err)
	}
	if g.PlanType == nil || *g.PlanType != "exclusive" || g.SpeedLimitMbps != 100 || g.ClientLimit != 2 {
		t.Fatalf("plan fields not stored: %+v", g)
	}
	if g.TagOverride != nil {
		t.Fatalf("first sub should have no tag override, got %q", *g.TagOverride)
	}
	// agent-bound：应已下发期望部署，尚无 delivered 事件
	var dep model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&dep).Where("credential_id = ?", g.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("expected desired deployment: %v", err)
	}
	if len(webhookEvents(t, subID, WebhookDelivered)) != 0 {
		t.Fatalf("should not deliver before agent applied")
	}

	// 2. 幂等重放 → 200 already_provisioned，同 ID，不新建
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-v3-001", "ep-us-la-01"))
	if w.Code != http.StatusOK {
		t.Fatalf("replay status=%d body=%s", w.Code, w.Body.String())
	}
	got = decodeData(t, w)
	if got["message"] != "already_provisioned" || got["data"].(map[string]any)["subscriptionId"] != subID {
		t.Fatalf("bad replay: %s", w.Body.String())
	}
	n, _ := db.DB.NewSelect().Model((*model.AccessGrant)(nil)).Where("external_ref = ?", "ORD-v3-001").Count(ctx)
	if n != 1 {
		t.Fatalf("idempotency broken, grants=%d", n)
	}

	// 3. 同用户同端点第二份 → 自动 #2
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-v3-002", "ep-us-la-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision #2 status=%d %s", w.Code, w.Body.String())
	}
	subID2 := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)
	var g2 model.AccessGrant
	_ = db.DB.NewSelect().Model(&g2).Where("id = ?", subID2).Scan(ctx)
	if g2.TagOverride == nil || *g2.TagOverride != "US-LA-Vless-01 #2" {
		t.Fatalf("expected auto tag #2, got %+v", g2.TagOverride)
	}

	// 4. deliver → 200，grant/credential active，startsAt 落库，delivered 事件入队
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/deliver", map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("deliver status=%d %s", w.Code, w.Body.String())
	}
	got = decodeData(t, w)
	if got["message"] != "delivered" {
		t.Fatalf("bad deliver: %s", w.Body.String())
	}
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.Status != "active" || g.StartsAt == nil {
		t.Fatalf("grant not delivered: %+v", g)
	}
	evs := webhookEvents(t, subID, WebhookDelivered)
	if len(evs) != 1 {
		t.Fatalf("expected 1 delivered event, got %d", len(evs))
	}
	var payload map[string]any
	_ = json.Unmarshal([]byte(evs[0].Payload), &payload)
	if payload["externalOrderNo"] != "ORD-v3-001" || payload["nodeTitle"] != "US-LA-Vless-01" {
		t.Fatalf("bad delivered payload: %s", evs[0].Payload)
	}
	if subURL, _ := payload["subUrl"].(string); !strings.Contains(subURL, "/sub/") {
		t.Fatalf("delivered payload missing contract subUrl path form: %s", evs[0].Payload)
	}
	if tok, _ := payload["token"].(string); !strings.HasPrefix(tok, "sub_tok_") {
		t.Fatalf("delivered token should be sub_tok_* per contract: %s", evs[0].Payload)
	}
	if _, ok := payload["subUrlLegacy"]; !ok {
		t.Fatalf("delivered payload missing subUrlLegacy compat: %s", evs[0].Payload)
	}
	// 重复 deliver 幂等
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/deliver", map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("repeat deliver status=%d", w.Code)
	}

	// 5. extend → newExpiresAt = old + 10d；重放同单号返回同一快照
	oldExp := *g.ExpiresAt
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/extend",
		map[string]any{"durationDays": 10, "externalOrderNo": "ORD-v3-renew-01"})
	if w.Code != http.StatusOK {
		t.Fatalf("extend status=%d %s", w.Code, w.Body.String())
	}
	got = decodeData(t, w)
	if got["message"] != "extended" {
		t.Fatalf("bad extend: %s", w.Body.String())
	}
	newExpStr := got["data"].(map[string]any)["newExpiresAt"].(string)
	newExp, _ := time.Parse(time.RFC3339, newExpStr)
	if newExp.Sub(oldExp) < 10*24*time.Hour-time.Minute || newExp.Sub(oldExp) > 10*24*time.Hour+time.Minute {
		t.Fatalf("expected +10d, old=%v new=%v", oldExp, newExp)
	}
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/extend",
		map[string]any{"durationDays": 10, "externalOrderNo": "ORD-v3-renew-01"})
	if v := decodeData(t, w)["data"].(map[string]any)["newExpiresAt"]; v != newExpStr {
		t.Fatalf("extend replay changed expires: %v vs %v", v, newExpStr)
	}

	// 6. 过期救回：expires 置过去 → extend → active 且用量清零
	past := time.Now().UTC().Add(-time.Hour)
	_, _ = db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).
		Set("expires_at = ?", past).Set("traffic_used_bytes = ?", 5000).Where("id = ?", subID).Exec(ctx)
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/extend",
		map[string]any{"durationDays": 30, "externalOrderNo": "ORD-v3-renew-02"})
	if w.Code != http.StatusOK {
		t.Fatalf("extend expired status=%d %s", w.Code, w.Body.String())
	}
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.Status != "active" || g.TrafficUsedBytes != 0 || !g.ExpiresAt.After(time.Now().UTC()) {
		t.Fatalf("expired rescue failed: %+v", g)
	}

	// 7. extend 超量态 → 40902（需走 quota）
	_, _ = db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).
		Set("traffic_used_bytes = traffic_quota_bytes").Where("id = ?", subID).Exec(ctx)
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/extend",
		map[string]any{"durationDays": 30, "externalOrderNo": "ORD-v3-renew-03"})
	if w.Code != http.StatusConflict {
		t.Fatalf("extend exhausted should 409, got %d %s", w.Code, w.Body.String())
	}
	// quota 解封
	before := g.TrafficQuotaBytes
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/quota",
		map[string]any{"addTrafficBytes": 10737418240, "resetExhaustedStatus": true, "externalOrderNo": "ORD-v3-topup-01"})
	if w.Code != http.StatusOK {
		t.Fatalf("quota status=%d %s", w.Code, w.Body.String())
	}
	got = decodeData(t, w)
	if got["message"] != "quota_added" {
		t.Fatalf("bad quota: %s", w.Body.String())
	}
	if total := got["data"].(map[string]any)["totalQuotaBytes"].(float64); int64(total) != before+10737418240 {
		t.Fatalf("quota not accumulated: %v", got["data"])
	}
	// quota 重放不二次累加
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/quota",
		map[string]any{"addTrafficBytes": 10737418240, "resetExhaustedStatus": true, "externalOrderNo": "ORD-v3-topup-01"})
	if v := decodeData(t, w)["data"].(map[string]any)["totalQuotaBytes"].(float64); int64(v) != before+10737418240 {
		t.Fatalf("quota replay double-added: %v", v)
	}

	// 8. revoke → 200 releasedAt；重放 200；revoke 后 extend/quota 均 40901
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/revoke",
		map[string]any{"reason": "user_self_refund", "operator": "system_auto"})
	if w.Code != http.StatusOK {
		t.Fatalf("revoke status=%d %s", w.Code, w.Body.String())
	}
	got = decodeData(t, w)
	if got["message"] != "revoked" || got["data"].(map[string]any)["releasedAt"] == "" {
		t.Fatalf("bad revoke: %s", w.Body.String())
	}
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/revoke", map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("repeat revoke status=%d", w.Code)
	}
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/extend",
		map[string]any{"durationDays": 1, "externalOrderNo": "ORD-v3-renew-99"})
	if w.Code != http.StatusConflict {
		t.Fatalf("extend revoked should 409, got %d", w.Code)
	}
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/quota",
		map[string]any{"addTrafficBytes": 1, "resetExhaustedStatus": false})
	if w.Code != http.StatusConflict {
		t.Fatalf("quota revoked should 409, got %d", w.Code)
	}

	// 9. 错误码
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", map[string]any{"externalUserId": "x"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("provision missing fields should 400, got %d", w.Code)
	}
	bad := provisionBody("ORD-v3-err", "ep-no-such")
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", bad)
	if w.Code != http.StatusNotFound {
		t.Fatalf("provision unknown endpoint should 404, got %d %s", w.Code, w.Body.String())
	}
	badPlan := provisionBody("ORD-v3-err2", "ep-us-la-01")
	badPlan["planType"] = "nope"
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", badPlan)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("provision bad planType should 400, got %d", w.Code)
	}
	w = doService(t, r, "POST", "/api/service/subscriptions/no-such-id/revoke", map[string]any{})
	if w.Code != http.StatusNotFound {
		t.Fatalf("revoke unknown should 404, got %d", w.Code)
	}
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID2+"/quota",
		map[string]any{"addTrafficBytes": 0, "resetExhaustedStatus": false})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("quota delta 0 should 400, got %d", w.Code)
	}
	// 按 externalOrderNo 回查式调用（双键兼容）
	w = doService(t, r, "POST", "/api/service/subscriptions/ORD-v3-002/revoke", map[string]any{"reason": "t"})
	if w.Code != http.StatusOK {
		t.Fatalf("revoke by orderNo should 200, got %d %s", w.Code, w.Body.String())
	}
}

func TestV3ProvisionOnDemandPendingProcurement(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	// 1. 吃空单：endpointId:"" + onDemand:true → 202 pending_procurement，不部署、无事件。
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", map[string]any{
		"externalUserId": "mall_u_od", "externalOrderNo": "ORD-od-001",
		"endpointId": "", "onDemand": true,
		"planType": "exclusive", "durationDays": 30, "trafficLimitBytes": 107374182400,
		"country": "us",
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("ondemand provision status=%d body=%s", w.Code, w.Body.String())
	}
	got := decodeData(t, w)
	data := got["data"].(map[string]any)
	if data["status"] != model.AccessGrantStatusPendingProcurement {
		t.Fatalf("want pending_procurement, got %v", data)
	}
	if data["externalOrderNo"] != "ORD-od-001" || data["externalUserId"] != "mall_u_od" {
		t.Fatalf("bad ondemand data: %v", data)
	}
	subID := data["subscriptionId"].(string)
	var g model.AccessGrant
	if err := db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx); err != nil {
		t.Fatalf("grant not found: %v", err)
	}
	if g.Status != model.AccessGrantStatusPendingProcurement || g.EndpointID != 0 {
		t.Fatalf("grant should be endpoint-less pending_procurement: %+v", g)
	}
	if g.Country == nil || *g.Country != "US" {
		t.Fatalf("country not stored/normalized: %+v", g.Country)
	}
	n, _ := db.DB.NewSelect().Model((*model.CredentialDeployment)(nil)).
		Where("credential_id = ?", g.CredentialID).Count(ctx)
	if n != 0 {
		t.Fatalf("ondemand must not deploy, found %d deployments", n)
	}
	if len(webhookEvents(t, subID, WebhookDelivered)) != 0 ||
		len(webhookEvents(t, subID, WebhookProvisionFailed)) != 0 {
		t.Fatalf("ondemand must not enqueue webhook events")
	}

	// 2. 幂等重放 → 200 already_provisioned，同 ID。
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", map[string]any{
		"externalUserId": "mall_u_od", "externalOrderNo": "ORD-od-001",
		"endpointId": "", "onDemand": true,
		"planType": "exclusive", "durationDays": 30, "trafficLimitBytes": 107374182400,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("ondemand replay status=%d %s", w.Code, w.Body.String())
	}
	if v := decodeData(t, w)["data"].(map[string]any)["subscriptionId"]; v != subID {
		t.Fatalf("replay changed sub: %v vs %v", v, subID)
	}

	// 3. 空 endpoint 不带 onDemand → 仍 400（去人肉桥只认 onDemand）。
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", map[string]any{
		"externalUserId": "mall_u_od", "externalOrderNo": "ORD-od-002",
		"planType": "exclusive", "durationDays": 30, "trafficLimitBytes": 0,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("empty endpoint without onDemand should 400, got %d %s", w.Code, w.Body.String())
	}

	// 4. 空单直接放行 → 409（必须先内转交付绑定端点）。
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/deliver", map[string]any{})
	if w.Code != http.StatusConflict {
		t.Fatalf("deliver pending_procurement should 409, got %d %s", w.Code, w.Body.String())
	}

	// 5. 内转交付：deliver-to-order 绑定端点后 active + delivered 事件。
	node := seedV3Node(t, "OD-UK-01", "ep-od-uk-01", "vless")
	seedV3Binding(t, node.ID)
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/deliver-to-order", map[string]any{
		"externalOrderNo": "ORD-od-001", "externalUserId": "mall_u_od",
		"endpointId": "ep-od-uk-01",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("deliver-to-order bind status=%d %s", w.Code, w.Body.String())
	}
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.Status != model.AccessGrantStatusActive || g.EndpointID != node.ID {
		t.Fatalf("grant should be bound+active: %+v", g)
	}
	evs := webhookEvents(t, subID, WebhookDelivered)
	if len(evs) != 1 {
		t.Fatalf("expected 1 delivered event after bind, got %d", len(evs))
	}
	var payload map[string]any
	_ = json.Unmarshal([]byte(evs[0].Payload), &payload)
	if payload["subscriptionId"] != subID || payload["externalOrderNo"] != "ORD-od-001" {
		t.Fatalf("bad delivered payload: %s", evs[0].Payload)
	}
	if tok, _ := payload["token"].(string); !strings.HasPrefix(tok, "sub_tok_") {
		t.Fatalf("delivered token should be sub_tok_*: %s", evs[0].Payload)
	}
	if subURL, _ := payload["subUrl"].(string); !strings.Contains(subURL, "/sub/") {
		t.Fatalf("delivered subUrl should be path form: %s", evs[0].Payload)
	}
	if _, ok := payload["expiresAt"]; !ok {
		t.Fatalf("delivered payload missing expiresAt: %s", evs[0].Payload)
	}
}

func TestV3ProvisionSocksInstantDeliver(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	country := "US"
	s5 := &model.Endpoint{
		Tag: "US-Socks-01", NodeName: "US-Socks-01", Protocol: "socks5",
		ServerAddress: "198.51.100.99", ServerPort: 1080, Country: &country,
		EndpointCode: new("ep-socks-us-01"), IsActive: true, Status: "active",
	}
	if _, err := db.DB.NewInsert().Model(s5).Exec(ctx); err != nil {
		t.Fatalf("insert socks node: %v", err)
	}

	w := doService(t, r, "POST", "/api/service/subscriptions/provision", map[string]any{
		"externalUserId": "mall_u_socks", "externalOrderNo": "ORD-socks-001",
		"endpointId": "ep-socks-us-01", "planType": "light_share",
		"durationDays": 30, "trafficLimitBytes": 0,
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision socks status=%d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)
	var g model.AccessGrant
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.Status != "active" || g.StartsAt == nil {
		t.Fatalf("socks should deliver instantly: %+v", g)
	}
	if len(webhookEvents(t, subID, WebhookDelivered)) != 1 {
		t.Fatalf("expected delivered event for socks")
	}

	// GOST 名单与用户列表可用
	var u model.User
	_ = db.DB.NewSelect().Model(&u).Where("id = ?", g.UserID).Scan(ctx)
	req := httptest.NewRequest("GET", fmt.Sprintf("/api/service/socks5/nodes/%d/auth-list", s5.ID), nil)
	req.Header.Set("X-Service-Token", "test-service-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), fmt.Sprintf("u%d_", u.ID)) {
		t.Fatalf("gost list bad: %d %s", rec.Code, rec.Body.String())
	}
}

func TestV3ProvisionNoBindingFailedEvent(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()

	seedV3Node(t, "Lonely-01", "ep-lonely-01", "vless")
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-lonely-001", "ep-lonely-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision status=%d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)
	evs := webhookEvents(t, subID, WebhookProvisionFailed)
	if len(evs) != 1 {
		t.Fatalf("expected provision_failed event, got %d", len(evs))
	}
	if !strings.Contains(evs[0].Payload, "NO_AGENT_BINDING") {
		t.Fatalf("bad failed payload: %s", evs[0].Payload)
	}
}

func TestV3AgentAppliedTriggersDelivered(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterAgentRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "HK-Ap-01", "ep-hk-ap-01", "vless")
	token := "agent-report-token"
	_, _ = db.DB.NewInsert().Model(&model.AgentNode{ID: "ag_ap_01", Name: "ap", Status: "online", ControlTokenCiphertext: &token}).Exec(ctx)
	_, _ = db.DB.NewInsert().Model(&model.EndpointAgentBinding{EndpointID: node.ID, AgentNodeID: "ag_ap_01", Status: "active"}).Exec(ctx)

	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-ap-001", "ep-hk-ap-01"))
	subID := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)
	var g model.AccessGrant
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	var dep model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&dep).Where("credential_id = ?", g.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("expected deployment: %v", err)
	}

	// Agent 上报 applied=active（同 revision）
	reportBody := map[string]any{"items": []map[string]any{
		{"credential_id": g.CredentialID, "endpoint_id": node.ID, "applied_state": "active", "revision": dep.Revision},
	}}
	body, _ := json.Marshal(reportBody)
	req := httptest.NewRequest("POST", "/api/agent/v1/deployments/report", bytes.NewReader(body))
	req.Header.Set("X-Agent-Token", token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("report status=%d %s", rec.Code, rec.Body.String())
	}
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.Status != "active" {
		t.Fatalf("grant should be active after applied, got %s", g.Status)
	}
	if len(webhookEvents(t, subID, WebhookDelivered)) != 1 {
		t.Fatalf("expected delivered event after applied")
	}
}

func TestV3CancelByExternalOrderNo(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	node := seedV3Node(t, "US-CA-01", "ep-us-ca-01", "vless")
	seedV3Binding(t, node.ID)

	// 1. provision → pending，externalOrderNo 已关联（item 2：provision 须落库业务单号）。
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-cancel-001", "ep-us-ca-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision status=%d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)
	var g model.AccessGrant
	if err := db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx); err != nil {
		t.Fatalf("grant not found: %v", err)
	}
	if strVal(g.ExternalRef) != "ORD-cancel-001" {
		t.Fatalf("external_ref should be provision orderNo, got %v", g.ExternalRef)
	}

	// 2. 首次撤销 → 200 cancelled，凭证与部署期望均被撤销。
	w = doService(t, r, "POST", "/api/service/subscriptions/cancel-by-external-order-no", map[string]any{
		"externalOrderNo": "ORD-cancel-001",
		"reason":          "buyer_refund",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("cancel status=%d %s", w.Code, w.Body.String())
	}
	got := decodeData(t, w)
	if got["code"] != float64(200) || got["message"] != "cancelled" {
		t.Fatalf("bad cancel envelope: %s", w.Body.String())
	}
	data := got["data"].(map[string]any)
	if data["externalOrderNo"] != "ORD-cancel-001" || data["subscriptionId"] != subID ||
		data["status"] != "cancelled" || data["releasedAt"] == "" {
		t.Fatalf("bad cancel data: %v", data)
	}
	if err := db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx); err != nil {
		t.Fatalf("grant not found after cancel: %v", err)
	}
	if g.Status != model.AccessGrantStatusRevoked {
		t.Fatalf("grant should be revoked after cancel, got %s", g.Status)
	}
	var cred model.Credential
	if err := db.DB.NewSelect().Model(&cred).Where("id = ?", g.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("credential not found: %v", err)
	}
	if cred.Status != model.CredentialStatusRevoked {
		t.Fatalf("credential should be revoked, got %s", cred.Status)
	}
	var dep model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&dep).Where("credential_id = ? AND endpoint_id = ?", g.CredentialID, g.EndpointID).Scan(ctx); err != nil {
		t.Fatalf("revoked deployment not created: %v", err)
	}
	if dep.DesiredState != model.CredentialStatusRevoked {
		t.Fatalf("deployment desired_state should be revoked, got %s", dep.DesiredState)
	}

	// 3. 幂等重放 → 200 already_cancelled，同一 subscriptionId，不二次释放、不报错。
	w = doService(t, r, "POST", "/api/service/subscriptions/cancel-by-external-order-no", map[string]any{
		"externalOrderNo": "ORD-cancel-001",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("replay cancel status=%d %s", w.Code, w.Body.String())
	}
	got = decodeData(t, w)
	if got["code"] != float64(200) || got["message"] != "already_cancelled" {
		t.Fatalf("bad replay envelope: %s", w.Body.String())
	}
	data = got["data"].(map[string]any)
	if data["subscriptionId"] != subID || data["status"] != "cancelled" || data["releasedAt"] == "" {
		t.Fatalf("bad replay data: %v", data)
	}

	// 4. 找不到业务单 → 200 not_found，Mall 可忽略。
	w = doService(t, r, "POST", "/api/service/subscriptions/cancel-by-external-order-no", map[string]any{
		"externalOrderNo": "ORD-never-exists",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("missing cancel status=%d %s", w.Code, w.Body.String())
	}
	got = decodeData(t, w)
	if got["code"] != float64(200) || got["message"] != "not_found" {
		t.Fatalf("bad not_found envelope: %s", w.Body.String())
	}
	data = got["data"].(map[string]any)
	if data["subscriptionId"] != "" || data["status"] != "not_found" {
		t.Fatalf("bad not_found data: %v", data)
	}

	// 5. 缺 externalOrderNo → 400。
	w = doService(t, r, "POST", "/api/service/subscriptions/cancel-by-external-order-no", map[string]any{"reason": "x"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing externalOrderNo should 400, got %d %s", w.Code, w.Body.String())
	}
}
