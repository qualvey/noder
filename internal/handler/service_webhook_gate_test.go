package handler

// P0 门禁单测：Mall 回调三口子在投递配置缺失时必须 fail-fast（503），
// 而不是 202 受理后让事件在外发箱里永久 pending。

import (
	"context"
	"net/http"
	"testing"

	"noder/internal/db"
	"noder/internal/model"
)

func TestProvision_WebhookNotConfigured_Rejects(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	clearWebhookConfig(t)
	seedV3Node(t, "LONELY-GATE", "ep-lonely-gate", "vless")

	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-gate-001", "ep-lonely-gate"))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", w.Code, w.Body.String())
	}
	got := decodeData(t, w)
	if got["error"] != "WEBHOOK_NOT_CONFIGURED" {
		t.Fatalf("expected WEBHOOK_NOT_CONFIGURED, got %v", got)
	}
	// 门禁拦在任何落库之前：该订单不应留下 grant。
	n, _ := db.DB.NewSelect().Model((*model.AccessGrant)(nil)).
		Where("external_ref = ?", "ORD-gate-001").Count(context.Background())
	if n != 0 {
		t.Fatalf("rejected provision must not create grant, found %d", n)
	}
}

func TestProvision_WebhookConfigured_Accepts(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	seedV3Node(t, "LONELY-OK", "ep-lonely-ok", "vless")

	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-gate-002", "ep-lonely-ok"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", w.Code, w.Body.String())
	}
}

func TestDeliver_WebhookNotConfigured_Rejects(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	seedV3Node(t, "GATE-D", "ep-gate-d", "vless")

	// 先 provision 拿到一个待交付订阅（无绑定走 no_binding 分支，grant 保持 pending）。
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-gate-003", "ep-gate-d"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("setup provision expected 202, got %d: %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)

	// 断掉回调配置后再调 deliver，必须 503 且订阅状态不动。
	clearWebhookConfig(t)
	w2 := doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/deliver", nil)
	if w2.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", w2.Code, w2.Body.String())
	}
	if decodeData(t, w2)["error"] != "WEBHOOK_NOT_CONFIGURED" {
		t.Fatalf("expected WEBHOOK_NOT_CONFIGURED, got %s", w2.Body.String())
	}
	var grant model.AccessGrant
	if err := db.DB.NewSelect().Model(&grant).Where("id = ?", subID).Scan(context.Background()); err != nil {
		t.Fatalf("grant missing: %v", err)
	}
	if grant.Status == model.AccessGrantStatusActive {
		t.Fatalf("rejected deliver must not activate grant")
	}
	// 恢复配置后同一单可正常交付（门禁不破坏后续流程）。
	seedWebhookConfig(t)
	w3 := doAdmin(t, r, "POST", "/api/admin/subscriptions/"+subID+"/deliver", nil)
	if w3.Code != http.StatusOK {
		t.Fatalf("expected 200 after reconfig, got %d: %s", w3.Code, w3.Body.String())
	}
}
