package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"noder/internal/db"
	"noder/internal/model"
)

// 等待派发可观测：awaiting-dispatch 列表 + service 对账 dispatch 字段 +
// watchdog 卡单推送 provision_failed(AGENT_OFFLINE，幂等）。
func TestAwaitingDispatchListAndStall(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	node := seedV3Node(t, "DW-HK-01", "ep-dw-hk-01", "vless")
	seedV3Binding(t, node.ID)

	// 1. 有端点 provision → deferred 202，dispatch 即透出 waiting_agent + 在线
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-dw-001", "ep-dw-hk-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision %d %s", w.Code, w.Body.String())
	}
	got := decodeData(t, w)
	subID := got["data"].(map[string]interface{})["subscriptionId"].(string)
	disp, _ := got["data"].(map[string]interface{})["dispatch"].(map[string]interface{})
	if disp["state"] != DispatchStateWaitingAgent {
		t.Fatalf("202 dispatch.state should be waiting_agent: %s", w.Body.String())
	}
	if disp["agentOnline"] != true {
		t.Fatalf("202 dispatch.agentOnline should be true (agent heartbeat now): %s", w.Body.String())
	}

	// 2. onDemand 占位单（pending_procurement）不应出现在等待派发池
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", map[string]interface{}{
		"externalUserId": "mall_u_dw", "externalOrderNo": "ORD-dw-ondemand",
		"endpointId": "", "onDemand": true,
		"planType": "exclusive", "durationDays": 30, "trafficLimitBytes": 107374182400,
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("ondemand %d %s", w.Code, w.Body.String())
	}

	// 3. awaiting-dispatch 列表：只有 deferred 的 1 单
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/awaiting-dispatch", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("awaiting-dispatch %d %s", w.Code, w.Body.String())
	}
	items := decodeData(t, w)["data"].(map[string]interface{})["items"].([]interface{})
	if len(items) != 1 {
		t.Fatalf("want 1 awaiting dispatch, got %d: %s", len(items), w.Body.String())
	}
	it := items[0].(map[string]interface{})
	if it["externalOrderNo"] != "ORD-dw-001" {
		t.Fatalf("bad item: %v", it)
	}
	if it["agentOnline"] != true || it["appliedState"] != "unknown" || it["stalled"] != false {
		t.Fatalf("bad dispatch fields: %v", it)
	}
	agents, _ := it["agents"].([]interface{})
	if len(agents) != 1 {
		t.Fatalf("want 1 bound agent, got %v", it["agents"])
	}

	// 4. service 对账同样透出 dispatch（Mall 轮询可见为什么 pending）
	w = doService(t, r, "GET", "/api/service/subscriptions/"+subID, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get subscription %d %s", w.Code, w.Body.String())
	}
	sd, _ := decodeData(t, w)["data"].(map[string]interface{})["dispatch"].(map[string]interface{})
	if sd["state"] != DispatchStateWaitingAgent || sd["agentOnline"] != true {
		t.Fatalf("bad service dispatch: %s", w.Body.String())
	}

	// 5. agent 掉线（心跳 1 小时前）→ 列表 agentOnline=false，但未超阈值不触发 watchdog
	stale := time.Now().UTC().Add(-time.Hour)
	if _, err := db.DB.NewUpdate().Model((*model.AgentNode)(nil)).
		Set("last_heartbeat_at = ?", stale).Where("id = ?", "ag_v3_"+strconv.FormatInt(node.ID, 10)).Exec(ctx); err != nil {
		t.Fatalf("backdate heartbeat: %v", err)
	}
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/awaiting-dispatch", nil)
	it = decodeData(t, w)["data"].(map[string]interface{})["items"].([]interface{})[0].(map[string]interface{})
	if it["agentOnline"] != false {
		t.Fatalf("agent should be offline after stale heartbeat: %v", it)
	}
	if n := checkDispatchStall(ctx); n != 0 {
		t.Fatalf("fresh grant should not be flagged, got %d", n)
	}
	if len(webhookEvents(t, subID, WebhookProvisionFailed)) != 0 {
		t.Fatalf("no failed event expected before threshold")
	}

	// 6. 回填建单时间到 11 分钟前（超 10min 阈值）→ watchdog 入队 AGENT_OFFLINE
	old := time.Now().UTC().Add(-11 * time.Minute)
	if _, err := db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).
		Set("created_at = ?", old).Where("id = ?", subID).Exec(ctx); err != nil {
		t.Fatalf("backdate grant: %v", err)
	}
	if n := checkDispatchStall(ctx); n != 1 {
		t.Fatalf("want 1 stalled, got %d", n)
	}
	failed := webhookEvents(t, subID, WebhookProvisionFailed)
	if len(failed) != 1 {
		t.Fatalf("want 1 provision_failed, got %d", len(failed))
	}
	// 7. 重复扫幂等：event_id 去重，不重发
	if n := checkDispatchStall(ctx); n != 1 {
		t.Fatalf("repeat sweep should still flag 1, got %d", n)
	}
	if len(webhookEvents(t, subID, WebhookProvisionFailed)) != 1 {
		t.Fatalf("duplicate failed event enqueued on repeat sweep")
	}
	// 8. 列表 stalled=true
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/awaiting-dispatch", nil)
	it = decodeData(t, w)["data"].(map[string]interface{})["items"].([]interface{})[0].(map[string]interface{})
	if it["stalled"] != true {
		t.Fatalf("stalled should be true after threshold: %v", it)
	}
}

// stats 供侧边栏徽标轮询：total / agent_offline / stalled。
func TestAwaitingDispatchStats(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	node := seedV3Node(t, "DW-ST-01", "ep-dw-st-01", "vless")
	seedV3Binding(t, node.ID)
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-dw-st-001", "ep-dw-st-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision %d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)

	// agent 在线：total=1，offline=0，stalled=0
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/awaiting-dispatch/stats", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stats %d %s", w.Code, w.Body.String())
	}
	st := decodeData(t, w)["data"].(map[string]interface{})
	if st["total"].(float64) != 1 || st["agent_offline"].(float64) != 0 || st["stalled"].(float64) != 0 {
		t.Fatalf("bad stats online: %s", w.Body.String())
	}

	// agent 掉线 + 建单超阈值：offline=1，stalled=1
	stale := time.Now().UTC().Add(-time.Hour)
	if _, err := db.DB.NewUpdate().Model((*model.AgentNode)(nil)).
		Set("last_heartbeat_at = ?", stale).Where("id = ?", "ag_v3_"+strconv.FormatInt(node.ID, 10)).Exec(ctx); err != nil {
		t.Fatalf("backdate heartbeat: %v", err)
	}
	old := time.Now().UTC().Add(-11 * time.Minute)
	if _, err := db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).
		Set("created_at = ?", old).Where("id = ?", subID).Exec(ctx); err != nil {
		t.Fatalf("backdate grant: %v", err)
	}
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/awaiting-dispatch/stats", nil)
	st = decodeData(t, w)["data"].(map[string]interface{})
	if st["total"].(float64) != 1 || st["agent_offline"].(float64) != 1 || st["stalled"].(float64) != 1 {
		t.Fatalf("bad stats offline+stalled: %s", w.Body.String())
	}

	// 交付后出池：total=0
	if _, err := db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).
		Set("status = ?", model.AccessGrantStatusActive).Where("id = ?", subID).Exec(ctx); err != nil {
		t.Fatalf("activate grant: %v", err)
	}
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/awaiting-dispatch/stats", nil)
	if total := decodeData(t, w)["data"].(map[string]interface{})["total"].(float64); total != 0 {
		t.Fatalf("want 0 after deliver, got %v", total)
	}
}

// agent 在线但迟迟无回执：只 admin 告警，不给 Mall 发 failed（仍可能交付）。
func TestDispatchStallAgentOnlineOnlyAlerts(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	node := seedV3Node(t, "DW-HK-02", "ep-dw-hk-02", "vless")
	seedV3Binding(t, node.ID) // 心跳 now，在线
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-dw-002", "ep-dw-hk-02"))
	subID := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)
	old := time.Now().UTC().Add(-11 * time.Minute)
	if _, err := db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).
		Set("created_at = ?", old).Where("id = ?", subID).Exec(ctx); err != nil {
		t.Fatalf("backdate grant: %v", err)
	}
	if n := checkDispatchStall(ctx); n != 1 {
		t.Fatalf("want 1 flagged, got %d", n)
	}
	if len(webhookEvents(t, subID, WebhookProvisionFailed)) != 0 {
		t.Fatalf("online agent should not trigger failed webhook to mall")
	}
}

// xray 离线（连接活、xray 不活）→ 派发门禁 false，watchdog 入队 XRAY_OFFLINE（事故态）。
func TestDispatchStallXrayOffline(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	node := seedV3Node(t, "DW-HK-03", "ep-dw-hk-03", "vless")
	seedV3Binding(t, node.ID)
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-dw-004", "ep-dw-hk-03"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision %d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)

	// 连接保持新鲜，仅 xray 翻 offline
	if _, err := db.DB.NewUpdate().Model((*model.AgentNode)(nil)).
		Set("xray_status = ?", "offline").Where("id = ?", "ag_v3_"+strconv.FormatInt(node.ID, 10)).Exec(ctx); err != nil {
		t.Fatalf("set xray offline: %v", err)
	}
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/awaiting-dispatch", nil)
	it := decodeData(t, w)["data"].(map[string]interface{})["items"].([]interface{})[0].(map[string]interface{})
	if it["agentOnline"] != false {
		t.Fatalf("xray offline should block dispatch agentOnline: %v", it)
	}
	old := time.Now().UTC().Add(-11 * time.Minute)
	if _, err := db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).
		Set("created_at = ?", old).Where("id = ?", subID).Exec(ctx); err != nil {
		t.Fatalf("backdate grant: %v", err)
	}
	if n := checkDispatchStall(ctx); n != 1 {
		t.Fatalf("want 1 stalled, got %d", n)
	}
	failed := webhookEvents(t, subID, WebhookProvisionFailed)
	if len(failed) != 1 {
		t.Fatalf("want 1 provision_failed, got %d", len(failed))
	}
	if !strings.Contains(failed[0].Payload, "XRAY_OFFLINE") {
		t.Fatalf("want XRAY_OFFLINE code, got %s", failed[0].Payload)
	}
}

// 无绑定 provision：202 即带 no_binding + 当场入队 NO_AGENT_BINDING。
func TestProvisionNoBindingDispatch(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()

	seedV3Node(t, "DW-LONELY-01", "ep-dw-lonely-01", "vless") // 无 binding
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-dw-003", "ep-dw-lonely-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision %d %s", w.Code, w.Body.String())
	}
	disp, _ := decodeData(t, w)["data"].(map[string]interface{})["dispatch"].(map[string]interface{})
	if disp["state"] != DispatchStateNoBinding || disp["agentOnline"] != false {
		t.Fatalf("bad no_binding dispatch: %s", w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)
	if len(webhookEvents(t, subID, WebhookProvisionFailed)) != 1 {
		t.Fatalf("want NO_AGENT_BINDING failed event")
	}
	// 无期望部署 → 不在派发池
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/awaiting-dispatch", nil)
	items := decodeData(t, w)["data"].(map[string]interface{})["items"].([]interface{})
	for _, v := range items {
		if v.(map[string]interface{})["subscriptionId"] == subID {
			t.Fatalf("no_binding grant should not be in awaiting-dispatch")
		}
	}
}
