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

// validAgentlessVless seeding: 与种子 vless-02 同等齐备的 reality 参数，保证可渲染。
func seedValidAgentlessVless(t *testing.T, tag, code string) *model.Node {
	t.Helper()
	sni := "www.example.com"
	pk := "PUBLIC_KEY_0123456789abcdef0123456789ab"
	sid := "abcd1234"
	fp := "chrome"
	fl := "xtls-rprx-vision"
	n := &model.Node{
		Tag: tag, NodeName: tag, Protocol: "vless",
		ServerAddress: "198.51.100.10", ServerPort: 443,
		Security: "reality", SNI: &sni,
		PublicKey: &pk,
		ShortID:   &sid, Fingerprint: &fp,
		Flow: &fl,
		EndpointCode: &code, IsActive: true, Status: "active", IsAgentless: true,
	}
	if _, err := db.DB.NewInsert().Model(n).Exec(context.Background()); err != nil {
		t.Fatalf("insert node: %v", err)
	}
	return n
}


// TestSingleGrantSubIsolation 同一用户两份订阅：sub_tok 按单份授权收窄，revoke 后按订单隔离。
func TestSingleGrantSubIsolation(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	a := seedValidAgentlessVless(t, "ISO-A", "ep-iso-a")
	b := seedValidAgentlessVless(t, "ISO-B", "ep-iso-b")
	// 同一 Mall 用户两次按订单交付（场景 B），落在两个不同端点。
	mk := func(ord, code string) string {
		w := doAdmin(t, r, "POST", "/api/admin/subscriptions/deliver-to-order", map[string]interface{}{
			"externalOrderNo": ord, "externalUserId": "mall_u_iso",
			"endpointId": code, "durationDays": 30, "trafficLimitBytes": 0,
		})
		if w.Code != http.StatusOK {
			t.Fatalf("deliver-to-order %s: %d %s", ord, w.Code, w.Body.String())
		}
		return decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)
	}
	subA := mk("ORD-iso-a", "ep-iso-a")
	subB := mk("ORD-iso-b", "ep-iso-b")

	tokOf := func(subID string) string {
		evs := webhookEvents(t, subID, WebhookDelivered)
		if len(evs) != 1 {
			t.Fatalf("want 1 delivered event for %s, got %d", subID, len(evs))
		}
		var p map[string]interface{}
		_ = json.Unmarshal([]byte(evs[0].Payload), &p)
		tok, _ := p["token"].(string)
		if !strings.HasPrefix(tok, "sub_tok_") {
			t.Fatalf("bad sub token: %v", p["token"])
		}
		return tok
	}
	tokA, tokB := tokOf(subA), tokOf(subB)

	// 层断言：各 token 只解析出自己的单个出参。
	uA, epsA, err := subscriptionEndpoints(ctx, tokA)
	if err != nil || len(epsA) != 1 || epsA[0].NodeID == nil || *epsA[0].NodeID != a.ID {
		t.Fatalf("tokA endpoints=%v err=%v", epsA, err)
	}
	_, epsB, err := subscriptionEndpoints(ctx, tokB)
	if err != nil || len(epsB) != 1 || epsB[0].NodeID == nil || *epsB[0].NodeID != b.ID {
		t.Fatalf("tokB endpoints=%v err=%v", epsB, err)
	}
	_ = uA

	// HTTP 断言：/sub/{tok} 只含自己的 tag。
	get := func(tok string) (int, string) {
		req := httptest.NewRequest("GET", "/sub/"+tok, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	// HTTP 断言：/sub/{tok} 只含自己的节点出参（内建 direct/Proxy/urltest 除外）。
	outboundTags := func(body string) []string {
		var cfg map[string]interface{}
		if err := json.Unmarshal([]byte(body), &cfg); err != nil {
			t.Fatalf("invalid singbox json: %v", err)
		}
		obs, _ := cfg["outbounds"].([]interface{})
		var tags []string
		for _, o := range obs {
			m, _ := o.(map[string]interface{})
			if m == nil {
				continue
			}
			tag, _ := m["tag"].(string)
			tags = append(tags, tag)
		}
		return tags
	}
	nodeTags := func(tags []string) []string {
		var out []string
		for _, tg := range tags {
			if tg == "direct" || tg == "Proxy" || tg == "urltest" {
				continue
			}
			out = append(out, tg)
		}
		return out
	}
	code, bodyA := get(tokA)
	if code != http.StatusOK {
		t.Fatalf("GET /sub/tokA = %d %s", code, bodyA)
	}
	tagsA := nodeTags(outboundTags(bodyA))
	if len(tagsA) != 1 || tagsA[0] != "ISO-A" {
		t.Fatalf("tokA should render node [ISO-A], got %q", tagsA)
	}
	code, bodyB := get(tokB)
	if code != http.StatusOK {
		t.Fatalf("GET /sub/tokB = %d %s", code, bodyB)
	}
	if tagsB := nodeTags(outboundTags(bodyB)); len(tagsB) != 1 || tagsB[0] != "ISO-B" {
		t.Fatalf("tokB should render node [ISO-B], got %q", tagsB)
	}

	// revoke A 后 tokA 401，tokB 仍 200（按订单隔离；Mall 自助退款/Outbox 重试安全见矩阵）。
	w := doService(t, r, "POST", "/api/service/subscriptions/"+subA+"/revoke", map[string]interface{}{"reason": "user_self_refund"})
	if w.Code != http.StatusOK {
		t.Fatalf("revoke A: %d", w.Code)
	}
	if code, _ := get(tokA); code != http.StatusUnauthorized {
		t.Fatalf("revoked tokA should 401, got %d", code)
	}
	if code, _ := get(tokB); code != http.StatusOK {
		t.Fatalf("tokB should stay 200, got %d", code)
	}
	// revoke 重放 200：Mall Outbox 重试安全。
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subA+"/revoke", map[string]interface{}{})
	if w.Code != http.StatusOK {
		t.Fatalf("revoke replay should 200, got %d", w.Code)
	}
}

// TestPolicySurfacing planType/speed/client：落库 → delivered 透传 → Agent 部署携带 → 设备数执行。
func TestPolicySurfacing(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterAgentRoutes(r)
	ctx := context.Background()

	n := seedV3Node(t, "POL-01", "ep-pol-01", "vless")
	agentTok := "pol-agent-token"
	_, _ = db.DB.NewInsert().Model(&model.AgentNode{ID: "ag_pol_01", Name: "pol", Status: "online", ControlTokenCiphertext: &agentTok}).Exec(ctx)
	_, _ = db.DB.NewInsert().Model(&model.EndpointAgentBinding{EndpointID: n.ID, AgentNodeID: "ag_pol_01", Status: "active"}).Exec(ctx)

	w := doService(t, r, "POST", "/api/service/subscriptions/provision", map[string]interface{}{
		"externalUserId": "mall_u_pol", "externalOrderNo": "ORD-pol-001",
		"endpointId": "ep-pol-01", "planType": "light_share",
		"durationDays": 30, "trafficLimitBytes": 100,
		"speedLimitMbps": 50, "clientLimit": 2,
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision: %d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)

	// 落库。
	var g model.AccessGrant
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.PlanType == nil || *g.PlanType != "light_share" || g.SpeedLimitMbps != 50 || g.ClientLimit != 2 {
		t.Fatalf("policy not stored: %+v", g)
	}
	// delivered 透传（需 Agent 上报 applied 后交付；直接 deliver 走通即可验证透传字段）。
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/deliver", map[string]interface{}{})
	if w.Code != http.StatusOK {
		t.Fatalf("deliver: %d %s", w.Code, w.Body.String())
	}
	evs := webhookEvents(t, subID, WebhookDelivered)
	var p map[string]interface{}
	_ = json.Unmarshal([]byte(evs[0].Payload), &p)
	if p["planType"] != "light_share" || p["speedLimitMbps"] != float64(50) || p["clientLimit"] != float64(2) {
		t.Fatalf("delivered missing policy echo: %s", evs[0].Payload)
	}
	// Agent 部署携带。
	req := httptest.NewRequest("GET", "/api/agent/v1/deployments?limit=100", nil)
	req.Header.Set("X-Agent-Token", agentTok)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("deployments: %d %s", rec.Code, rec.Body.String())
	}
	var depResp map[string]interface{}
	_ = json.Unmarshal(rec.Body.Bytes(), &depResp)
	data, _ := depResp["data"].(map[string]interface{})
	items, _ := data["items"].([]interface{})
	found := false
	for _, it := range items {
		m, _ := it.(map[string]interface{})
		grant, _ := m["grant"].(map[string]interface{})
		if grant == nil || grant["grant_id"] != subID {
			continue
		}
		found = true
		if grant["plan_type"] != "light_share" || grant["speed_limit_mbps"] != float64(50) || grant["client_limit"] != float64(2) {
			t.Fatalf("deployment missing policy: %v", grant)
		}
	}
	if !found {
		t.Fatalf("deployment for %s not found: %s", subID, rec.Body.String())
	}
	// 设备数执行：grant clientLimit=2 收紧全局上限。
	if got := effectiveClientLimit(ctx, g.UserID); got != 2 {
		t.Fatalf("effectiveClientLimit=%d, want 2", got)
	}
}

// TestDesensitizationMatrix provision_failed：publicReason 可展示、technicalDetail 仅管理员。
func TestDesensitizationMatrix(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()
	_ = ctx

	seedV3Node(t, "LONELY-DS", "ep-lonely-ds", "vless") // 无 Agent 绑定 → provision_failed
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-ds-001", "ep-lonely-ds"))
	subID := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)
	evs := webhookEvents(t, subID, WebhookProvisionFailed)
	if len(evs) != 1 {
		t.Fatalf("want 1 provision_failed, got %d", len(evs))
	}
	var p map[string]interface{}
	_ = json.Unmarshal([]byte(evs[0].Payload), &p)
	pub, _ := p["publicReason"].(string)
	tech, _ := p["technicalDetail"].(string)
	code, _ := p["errorCode"].(string)
	if code == "" || pub == "" || tech == "" {
		t.Fatalf("missing fields: %s", evs[0].Payload)
	}
	// technicalDetail 含内部定位信息（endpoint 编码/id）。
	if !strings.Contains(tech, "ep-lonely-ds") {
		t.Fatalf("technicalDetail should locate endpoint: %q", tech)
	}
	// publicReason 不得泄漏内部信息：无 endpoint 编码/数字 id、IP、dial/ssh/端口原文。
	for _, leak := range []string{"ep-lonely-ds", "198.51", "dial ", "ssh", "connection timed out", "NO_AGENT_BINDING"} {
		if strings.Contains(pub, leak) {
			t.Fatalf("publicReason leaks %q: %q", leak, pub)
		}
	}
	// Mall 侧脱敏映射对同一技术串应给出买家文案（由 Mall 仓单测覆盖，此处断言 Noder 侧已分离）。
	if strings.Contains(strings.ToLower(pub), "trace") || strings.Contains(pub, "endpoint") {
		t.Fatalf("publicReason not buyer-safe: %q", pub)
	}
	_ = time.Now
}
