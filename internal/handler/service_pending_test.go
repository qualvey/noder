package handler

import (
	"net/http"
	"strings"
	"testing"

	"noder/internal/db"
	"noder/internal/model"
)

// 待采购池 + 内转交付 assign + 保活对账：2→3→4 件串行验证。
func TestPendingAssignGet(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := t.Context()

	node := seedV3Node(t, "PP-HK-01", "ep-pp-hk-01", "vless")
	seedV3Binding(t, node.ID)

	// onDemand 吃空单 → pending_procurement（带 Mall 采购信息）
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", map[string]interface{}{
		"externalUserId": "mall_u_pp", "externalOrderNo": "ORD-pp-001",
		"endpointId": "", "onDemand": true,
		"planType": "exclusive", "durationDays": 30, "trafficLimitBytes": 107374182400,
		"countryCode": "us", "landingGroup": "us-la", "nodeRef": "node_us_01",
		"productTitle": "美国洛杉矶独享 100M",
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("ondemand %d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)

	// 2. 待采购池 GET
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/pending?page=1&limit=20", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("pending list %d %s", w.Code, w.Body.String())
	}
	got := decodeData(t, w)
	// RespondServiceSuccess 包络：{code:0,data:{items...}}
	var items []map[string]interface{}
	if d, ok := got["data"].(map[string]interface{}); ok {
		if it, ok := d["items"].([]interface{}); ok {
			for _, v := range it {
				if m, ok := v.(map[string]interface{}); ok {
					items = append(items, m)
				}
			}
		}
	} else {
		// 兼容直接返回 data 为数组的包络
		t.Fatalf("bad pending envelope: %s", w.Body.String())
	}
	if len(items) != 1 {
		t.Fatalf("want 1 pending, got %d: %s", len(items), w.Body.String())
	}
	it := items[0]
	if it["externalOrderNo"] != "ORD-pp-001" || it["country"] != "US" || it["planType"] != "exclusive" {
		t.Fatalf("bad pending item: %v", it)
	}
	if it["countryCode"] != "US" || it["landingGroup"] != "us-la" || it["nodeRef"] != "node_us_01" || it["productTitle"] != "美国洛杉矶独享 100M" {
		t.Fatalf("procurement fields missing in pending item: %v", it)
	}
	if ws, _ := it["waitingSeconds"].(float64); ws < 0 {
		t.Fatalf("bad waitingSeconds: %v", it)
	}

	// 3. assign：只传 subscriptionId + endpointId
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/assign", map[string]interface{}{
		"endpointId": "ep-pp-hk-01",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("assign %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"status":"active"`) {
		t.Fatalf("assign should be active: %s", w.Body.String())
	}
	var g model.AccessGrant
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.Status != model.AccessGrantStatusActive || g.EndpointID != node.ID {
		t.Fatalf("grant should be bound+active: %+v", g)
	}
	if len(webhookEvents(t, subID, WebhookDelivered)) != 1 {
		t.Fatalf("expected delivered event after assign")
	}
	// 幂等：同端点再调 → 200
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/assign", map[string]interface{}{
		"endpointId": "ep-pp-hk-01",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("assign idempotent %d %s", w.Code, w.Body.String())
	}
	// 池已空
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/pending", nil)
	if !strings.Contains(w.Body.String(), `"total":0`) {
		t.Fatalf("pending should be empty after assign: %s", w.Body.String())
	}

	// 4. 保活对账 GET（X-Service-Token），不泄露 token
	w2 := doService(t, r, "GET", "/api/service/subscriptions/"+subID, nil)
	if w2.Code != http.StatusOK {
		t.Fatalf("get subscription %d %s", w2.Code, w2.Body.String())
	}
	body := w2.Body.String()
	for _, leak := range []string{"sub_tok_", "subUrl", "userToken", "password"} {
		if strings.Contains(body, leak) {
			t.Fatalf("reconciliation response leaks %q: %s", leak, body)
		}
	}
	if !strings.Contains(body, `"effectiveStatus":"active"`) {
		t.Fatalf("get should contain effectiveStatus active: %s", body)
	}
	for _, want := range []string{`"landingGroup":"us-la"`, `"nodeRef":"node_us_01"`, "美国洛杉矶独享 100M"} {
		if !strings.Contains(body, want) {
			t.Fatalf("get should contain procurement %q: %s", want, body)
		}
	}
	// externalOrderNo 双键可查
	w2 = doService(t, r, "GET", "/api/service/subscriptions/ORD-pp-001", nil)
	if w2.Code != http.StatusOK {
		t.Fatalf("get by orderNo %d %s", w2.Code, w2.Body.String())
	}
}
