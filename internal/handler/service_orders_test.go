package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"noder/internal/db"
	"noder/internal/model"
)

// TestMallOrderNotify_Deprecated：orders/notify 已废弃（410）。
// Mall 一律走 provision（按需用 onDemand:true），不再推订单事实。
// 鉴权仍先生效：缺 X-Service-Token → 401；带 token → 410 且不落库。
func TestMallOrderNotify_Deprecated(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	body := map[string]interface{}{
		"externalOrderNo": "ORD-notify-001", "externalUserId": "mall_u_notify",
		"durationDays": 15, "trafficLimitBytes": 107374182400,
		"planType": "exclusive", "clientLimit": 2,
	}
	w := doService(t, r, "POST", "/api/service/orders/notify", body)
	if w.Code != http.StatusGone {
		t.Fatalf("notify status=%d %s, want 410 Gone", w.Code, w.Body.String())
	}
	n, _ := db.DB.NewSelect().Model((*model.MallOrder)(nil)).Where("external_order_no = ?", "ORD-notify-001").Count(ctx)
	if n != 0 {
		t.Fatalf("deprecated notify must not record orders, found %d", n)
	}

	// 服务接口鉴权：缺 X-Service-Token 应 401。
	req := httptest.NewRequest("POST", "/api/service/orders/notify", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("notify without service token should 401, got %d", rec.Code)
	}
}

// TestMallOrderList_AdminOnly：订单收件箱（历史数据）只在控制台可读。
func TestMallOrderList_AdminOnly(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()

	// 收件箱保留历史可读：直接落一条历史行（notify 已废弃，不再经接口写入）。
	if _, err := db.DB.NewInsert().Model(&model.MallOrder{
		ExternalOrderNo: "ORD-list-001", ExternalUserID: "mall_u_list",
		PlanType: "exclusive", DurationDays: 30,
		Status: model.MallOrderStatusPendingProcurement,
	}).Exec(context.Background()); err != nil {
		t.Fatal(err)
	}
	w := doAdmin(t, r, "GET", "/api/admin/orders", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("admin list status=%d %s", w.Code, w.Body.String())
	}
	w = doService(t, r, "GET", "/api/admin/orders/", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("service token must not read admin orders, got %d", w.Code)
	}
}

// TestDeliverToOrder_NoInboxNeeded：notify 下线后 deliver-to-order 不依赖收件箱，
// 运维传全参（订单号 + 用户 + 端点 + 规格）即可交付；收件箱无此订单是正常态。
func TestDeliverToOrder_ConsumesMallOrder(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	node := seedV3Node(t, "NOTIFY-DELIVER", "ep-notify-01", "vless")
	seedV3Binding(t, node.ID)

	// 运维传全参交付（不再依赖 notify 收件箱补齐）。
	w := doAdmin(t, r, "POST", "/api/admin/subscriptions/deliver-to-order", map[string]interface{}{
		"externalOrderNo": "ORD-fulfill-001", "externalUserId": "mall_u_fulfill",
		"endpointId": "ep-notify-01",
		"durationDays": 45, "trafficLimitBytes": 2147483648, "clientLimit": 3,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("deliver from order status=%d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)
	var grant model.AccessGrant
	if err := db.DB.NewSelect().Model(&grant).Where("id = ?", subID).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if grant.ClientLimit != 3 || grant.TrafficQuotaBytes != 2147483648 {
		t.Fatalf("grant not filled from request: clientLimit=%d quota=%d", grant.ClientLimit, grant.TrafficQuotaBytes)
	}
	if len(webhookEvents(t, subID, WebhookDelivered)) != 1 {
		t.Fatalf("delivered webhook missing for order fulfillment")
	}
}
