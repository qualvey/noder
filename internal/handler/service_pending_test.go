package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", map[string]any{
		"externalUserId": "mall_u_pp", "externalOrderNo": "ORD-pp-001",
		"endpointId": "", "onDemand": true,
		"planType": "exclusive", "durationDays": 30, "trafficLimitBytes": 107374182400,
		"countryCode": "us", "landingGroup": "us-la", "nodeRef": "node_us_01",
		"productTitle": "美国洛杉矶独享 100M",
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("ondemand %d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)

	// 2. 待采购池 GET
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/pending?page=1&limit=20", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("pending list %d %s", w.Code, w.Body.String())
	}
	got := decodeData(t, w)
	// RespondServiceSuccess 包络：{code:0,data:{items...}}
	var items []map[string]any
	if d, ok := got["data"].(map[string]any); ok {
		if it, ok := d["items"].([]any); ok {
			for _, v := range it {
				if m, ok := v.(map[string]any); ok {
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
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/assign", map[string]any{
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
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/assign", map[string]any{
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

func TestPendingListFilterByExternalOrderNo(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()

	for _, orderNo := range []string{"ORD-filter-a", "ORD-filter-b"} {
		w := doService(t, r, "POST", "/api/service/subscriptions/provision", map[string]any{
			"externalUserId": "mall_u_filter", "externalOrderNo": orderNo,
			"endpointId": "", "onDemand": true,
			"planType": "exclusive", "durationDays": 30, "trafficLimitBytes": 0,
		})
		if w.Code != http.StatusAccepted {
			t.Fatalf("provision %s status=%d %s", orderNo, w.Code, w.Body.String())
		}
	}

	// 按 externalOrderNo 精确过滤：仅返回匹配项。
	w := doAdmin(t, r, "GET", "/api/admin/subscriptions/pending?externalOrderNo=ORD-filter-b", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("filter list %d %s", w.Code, w.Body.String())
	}
	got := decodeData(t, w)
	data := got["data"].(map[string]any)
	if data["total"] != float64(1) {
		t.Fatalf("want 1 filtered item, got total=%v: %s", data["total"], w.Body.String())
	}
	items := data["items"].([]any)
	item := items[0].(map[string]any)
	if item["externalOrderNo"] != "ORD-filter-b" {
		t.Fatalf("wrong filtered item: %v", item)
	}

	// 不存在的业务单 → 空列表（供运营确认孤儿单已不在池中）。
	w = doAdmin(t, r, "GET", "/api/admin/subscriptions/pending?externalOrderNo=ORD-not-exist", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("missing filter %d %s", w.Code, w.Body.String())
	}
	data = decodeData(t, w)["data"].(map[string]any)
	if data["total"] != float64(0) {
		t.Fatalf("want empty filtered list, got total=%v: %s", data["total"], w.Body.String())
	}
}

// 待分配池出路一：对 awaiting-dispatch 状态单指派在线 Agent 节点 -> 重新派发，Agent 上报 applied 后自动激活并 Webhook 交付
func TestAssign_AwaitingDispatch_RebindOnlineAgent_DeliveredOnSync(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterAgentRoutes(r)
	ctx := t.Context()

	// 1. 创建节点 1 (初始无 binding)
	_ = seedV3Node(t, "STALL-01", "ep-stall-01", "vless")
	// 下单 -> 无绑定直接进入 awaiting-dispatch 卡单池
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-rebind-001", "ep-stall-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision status=%d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)

	var g model.AccessGrant
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.Status != model.AccessGrantStatusPending {
		t.Fatalf("grant should be pending, got %s", g.Status)
	}

	// 2. 创建可用目标端点 2 并绑定在线 Agent
	nodeTarget := seedV3Node(t, "TARGET-02", "ep-target-02", "vless")
	now := time.Now().UTC()
	agentToken := "tok_agent_rebind_02"
	agent := &model.AgentNode{
		ID:                     "ag_target_02",
		Name:                   "agent_target_02",
		ControlTokenCiphertext: &agentToken,
		Status:                 "online",
		LastHeartbeatAt:        &now,
		XrayStatus:             "online",
		XrayUpdatedAt:          &now,
	}
	_, _ = db.DB.NewInsert().Model(agent).Exec(ctx)
	_, _ = db.DB.NewInsert().Model(&model.EndpointAgentBinding{
		EndpointID:  nodeTarget.ID,
		AgentNodeID: agent.ID,
		Status:      "active",
	}).Exec(ctx)

	// 3. 运维在管理后台从待分配池指派该端点 (出路一)
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/assign", map[string]any{
		"endpointId": "ep-target-02",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("assign status=%d %s", w.Code, w.Body.String())
	}
	assignData := decodeData(t, w)["data"].(map[string]any)
	if assignData["status"] != "pending" || assignData["agentOnline"] != true {
		t.Fatalf("assign should enter pending awaiting agent, got: %v", assignData)
	}

	// 校验 grant endpoint 已更新，desired deployment 已生成
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.EndpointID != nodeTarget.ID || g.Status != model.AccessGrantStatusPending {
		t.Fatalf("grant endpoint not updated or status changed: %+v", g)
	}
	var dep model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&dep).
		Where("credential_id = ? AND endpoint_id = ? AND desired_state = ?",
			g.CredentialID, nodeTarget.ID, model.CredentialStatusActive).Scan(ctx); err != nil {
		t.Fatalf("desired deployment not found: %v", err)
	}

	// 4. Agent 执行配置并上报 applied=active
	reportBody, _ := json.Marshal(map[string]any{
		"items": []map[string]any{
			{"credential_id": g.CredentialID, "endpoint_id": nodeTarget.ID, "applied_state": "active", "revision": dep.Revision},
		},
	})
	req := httptest.NewRequest("POST", "/api/agent/v1/deployments/report", bytes.NewReader(reportBody))
	req.Header.Set("X-Agent-Token", agentToken)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("report status=%d %s", rec.Code, rec.Body.String())
	}

	// 5. 校验 grant 已自动翻为 active 并入队 delivered webhook
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.Status != model.AccessGrantStatusActive {
		t.Fatalf("grant should be active after agent sync, got %s", g.Status)
	}
	if len(webhookEvents(t, subID, WebhookDelivered)) != 1 {
		t.Fatalf("expected delivered event after agent applied")
	}
}

// 待分配池出路二：对 awaiting-dispatch 状态单指派免 Agent / 静态端点 -> 即时激活 (instant deliver)
func TestAssign_AwaitingDispatch_BindStaticAgentless_InstantDelivered(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := t.Context()

	// 1. 下单到一个无绑定的卡单节点
	_ = seedV3Node(t, "STALL-STATIC-01", "ep-stall-static-01", "vless")
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-rebind-static-002", "ep-stall-static-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision status=%d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)

	// 2. 创建一个免 Agent 静态节点 (IsAgentless=true)
	staticNode := seedV3Node(t, "STATIC-02", "ep-static-02", "vless")
	_, _ = db.DB.NewUpdate().Model((*model.Endpoint)(nil)).
		Set("is_agentless = true").
		Where("id = ?", staticNode.ID).Exec(ctx)

	// 3. 运维指派该静态端点 (出路二)
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/assign", map[string]any{
		"endpointId": "ep-static-02",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("assign static status=%d %s", w.Code, w.Body.String())
	}
	assignData := decodeData(t, w)["data"].(map[string]any)
	if assignData["status"] != "active" {
		t.Fatalf("static assign should be active immediately, got: %v", assignData)
	}

	// 4. 校验 grant 已当场 active 并发送 delivered 事件
	var g model.AccessGrant
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.Status != model.AccessGrantStatusActive || g.EndpointID != staticNode.ID {
		t.Fatalf("grant should be active and bound to static node: %+v", g)
	}
	if len(webhookEvents(t, subID, WebhookDelivered)) != 1 {
		t.Fatalf("expected delivered event after static assign")
	}
}

// 离线检测：端点有 binding 但 Agent 离线时，provision 受理后立即入队 provision_failed 并进入卡单池
func TestProvision_OfflineAgent_EnqueuesProvisionFailed(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := t.Context()

	node := seedV3Node(t, "OFFLINE-01", "ep-offline-01", "vless")
	// 绑定离线 Agent
	oldTime := time.Now().UTC().Add(-10 * time.Minute)
	agent := &model.AgentNode{
		ID:              "ag_offline_01",
		Name:            "ag_offline",
		Status:          "offline",
		LastHeartbeatAt: &oldTime,
		XrayStatus:      "offline",
	}
	_, _ = db.DB.NewInsert().Model(agent).Exec(ctx)
	_, _ = db.DB.NewInsert().Model(&model.EndpointAgentBinding{
		EndpointID:  node.ID,
		AgentNodeID: agent.ID,
		Status:      "active",
	}).Exec(ctx)

	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-off-001", "ep-offline-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision status=%d %s", w.Code, w.Body.String())
	}
	disp := decodeData(t, w)["data"].(map[string]any)["dispatch"].(map[string]any)
	if disp["agentOnline"] != false {
		t.Fatalf("agentOnline should be false, got: %v", disp)
	}
	subID := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)

	failedEvs := webhookEvents(t, subID, WebhookProvisionFailed)
	if len(failedEvs) != 1 {
		t.Fatalf("expected 1 provision_failed event, got %d", len(failedEvs))
	}
	if !strings.Contains(failedEvs[0].Payload, "AGENT_OFFLINE") {
		t.Fatalf("expected AGENT_OFFLINE error code, got %s", failedEvs[0].Payload)
	}
}

// 待采购池指派离线/无绑定 Agent 端点：严防幽灵交付，不得直接 deliver，应置 pending 并向 Mall 发送 provision_failed
func TestAssign_PendingProcurement_AssignOfflineAgent_EnqueuesProvisionFailed(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := t.Context()

	// 1. 下单 onDemand 空单进入 pending_procurement
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", map[string]any{
		"externalUserId": "mall_u_offline_assign", "externalOrderNo": "ORD-off-assign-001",
		"endpointId": "", "onDemand": true,
		"planType": "exclusive", "durationDays": 30, "trafficLimitBytes": 107374182400,
	})
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision status=%d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)

	// 2. 创建一个绑定了离线 Agent 的端点
	node := seedV3Node(t, "OFF-EP-01", "ep-off-assign-01", "vless")
	oldTime := time.Now().UTC().Add(-15 * time.Minute)
	agent := &model.AgentNode{
		ID:              "ag_off_assign_01",
		Name:            "ag_offline",
		Status:          "offline",
		LastHeartbeatAt: &oldTime,
		XrayStatus:      "offline",
	}
	_, _ = db.DB.NewInsert().Model(agent).Exec(ctx)
	_, _ = db.DB.NewInsert().Model(&model.EndpointAgentBinding{
		EndpointID:  node.ID,
		AgentNodeID: agent.ID,
		Status:      "active",
	}).Exec(ctx)

	// 3. 运维指派该端点
	w = doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/assign", map[string]any{
		"endpointId": "ep-off-assign-01",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("assign status=%d %s", w.Code, w.Body.String())
	}
	assignData := decodeData(t, w)["data"].(map[string]any)
	if assignData["status"] != "pending" || assignData["warning"] != "AGENT_OFFLINE" {
		t.Fatalf("expected pending status with AGENT_OFFLINE warning, got: %v", assignData)
	}

	// 4. 校验 grant 决不能翻为 active，且必须入队 provision_failed Webhook
	var g model.AccessGrant
	_ = db.DB.NewSelect().Model(&g).Where("id = ?", subID).Scan(ctx)
	if g.Status != model.AccessGrantStatusPending {
		t.Fatalf("grant should stay pending awaiting agent, got %s", g.Status)
	}

	failedEvs := webhookEvents(t, subID, WebhookProvisionFailed)
	if len(failedEvs) != 1 {
		t.Fatalf("expected 1 provision_failed event, got %d", len(failedEvs))
	}
	if !strings.Contains(failedEvs[0].Payload, "AGENT_OFFLINE") {
		t.Fatalf("expected AGENT_OFFLINE error payload: %s", failedEvs[0].Payload)
	}
	if len(webhookEvents(t, subID, WebhookDelivered)) != 0 {
		t.Fatalf("never deliver grant when agent is offline")
	}
}
