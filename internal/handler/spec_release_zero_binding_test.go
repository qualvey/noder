package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"noder/internal/db"
	"noder/internal/model"
)

// v3.0：无绑定的需 Agent 端点，provision 仍 202 受理，但入队 provision_failed（NO_AGENT_BINDING），
// 不产生期望部署，不静默成功。
func TestSpec_V3_Provision_ZeroBinding_FailedEvent(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()

	code := "ep-spec-zero-01"
	node := &model.Node{Tag: "spec-zero-tuic", Protocol: "tuic", ServerAddress: "127.0.0.1", ServerPort: 443, IsActive: true, Status: "active", EndpointCode: &code}
	if _, err := db.DB.NewInsert().Model(node).Exec(t.Context()); err != nil {
		t.Fatalf("insert node: %v", err)
	}
	body, _ := json.Marshal(map[string]interface{}{
		"externalUserId": "spec_u_zero", "externalOrderNo": "spec_ord_zero",
		"endpointId": code, "planType": "exclusive", "durationDays": 30, "trafficLimitBytes": 1073741824,
	})
	req := httptest.NewRequest("POST", "/api/service/subscriptions/provision", bytes.NewReader(body))
	req.Header.Set("X-Service-Token", "test-service-token")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			SubscriptionID string `json:"subscriptionId"`
			Status         string `json:"status"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Data.Status != "pending" {
		t.Fatalf("expected pending_activation, got %+v", resp.Data)
	}

	c, _ := db.DB.NewSelect().Model((*model.CredentialDeployment)(nil)).Where("endpoint_id=?", node.ID).Count(t.Context())
	if c != 0 {
		t.Fatalf("expected 0 deployments, got %d", c)
	}
	var evs []model.WebhookEvent
	if err := db.DB.NewSelect().Model(&evs).
		Where("subscription_id = ? AND event_type = ?", resp.Data.SubscriptionID, WebhookProvisionFailed).
		Scan(t.Context()); err != nil || len(evs) != 1 {
		t.Fatalf("expected 1 provision_failed event, got %d err=%v", len(evs), err)
	}
}
