package handler

// v3.0 Webhook 外发箱测试：签名投递、到期扫描、超量事件。

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"noder/internal/db"
	"noder/internal/model"
)

func setWebhookTarget(t *testing.T, url, secret string) {
	t.Helper()
	ctx := context.Background()
	for k, v := range map[string]string{"mall_webhook_url": url, "noder_webhook_secret": secret} {
		s := &model.AppSetting{Key: k, Value: v}
		_, _ = db.DB.NewInsert().Model(s).
			On("CONFLICT (key) DO UPDATE").Set("value = EXCLUDED.value").Exec(ctx)
	}
}

func TestWebhookSignedDelivery(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	var receivedBody string
	var receivedSig, receivedTS string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		receivedBody = string(b)
		receivedSig = req.Header.Get("X-Noder-Signature")
		receivedTS = req.Header.Get("X-Noder-Timestamp")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	setWebhookTarget(t, srv.URL, "wh-secret-123")

	node := seedV3Node(t, "WH-Node-01", "ep-wh-01", "vless")
	// 免 Agent 节点：provision 当场交付并入队 delivered
	_, _ = db.DB.NewUpdate().Model((*model.Node)(nil)).Set("is_agentless = ?", true).Where("id = ?", node.ID).Exec(ctx)
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-wh-001", "ep-wh-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision %d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)
	if len(webhookEvents(t, subID, WebhookDelivered)) != 1 {
		t.Fatalf("expected queued delivered event")
	}

	sendDueWebhooks(ctx)
	if receivedBody == "" {
		t.Fatalf("webhook not delivered")
	}
	var env map[string]interface{}
	if err := json.Unmarshal([]byte(receivedBody), &env); err != nil {
		t.Fatalf("bad envelope: %v", err)
	}
	if env["eventType"] != WebhookDelivered {
		t.Fatalf("bad eventType: %v", env["eventType"])
	}
	// 验签：HMAC(secret, ts + "." + rawBody)
	mac := hmac.New(sha256.New, []byte("wh-secret-123"))
	mac.Write([]byte(receivedTS + "." + receivedBody))
	if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); want != receivedSig {
		t.Fatalf("signature mismatch")
	}
	var evs []model.WebhookEvent
	_ = db.DB.NewSelect().Model(&evs).Where("subscription_id = ?", subID).Scan(ctx)
	if len(evs) != 1 || evs[0].Status != "sent" {
		t.Fatalf("event not marked sent: %+v", evs)
	}
}

func TestExpiryScanEnqueuesExpired(t *testing.T) {
	_, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := context.Background()

	past := time.Now().UTC().Add(-time.Hour)
	g := &model.AccessGrant{
		ID: "grant-exp-001", UserID: 1, EndpointID: 1, CredentialID: "cred-exp-001",
		Status: "active", ExpiresAt: &past,
	}
	_, _ = db.DB.NewInsert().Model(g).Exec(ctx)
	runExpiryScan(ctx)
	evs := webhookEvents(t, "grant-exp-001", WebhookExpired)
	if len(evs) != 1 {
		t.Fatalf("expected 1 expired event, got %d", len(evs))
	}
	// 重复扫描不重复入队（去重键含 expiresAt）
	runExpiryScan(ctx)
	if len(webhookEvents(t, "grant-exp-001", WebhookExpired)) != 1 {
		t.Fatalf("duplicate expired event enqueued")
	}
}

func TestTrafficReportEnqueuesExhausted(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterAgentRoutes(r)
	ctx := context.Background()

	token := "agent-exh-token"
	_, _ = db.DB.NewInsert().Model(&model.AgentNode{ID: "ag_exh_01", Name: "exh", Status: "online", ControlTokenCiphertext: &token}).Exec(ctx)
	g := &model.AccessGrant{
		ID: "grant-exh-001", UserID: 1, EndpointID: 9, CredentialID: "cred-exh-001",
		Status: "active", TrafficQuotaBytes: 1000, TrafficUsedBytes: 900,
	}
	_, _ = db.DB.NewInsert().Model(g).Exec(ctx)

	body, _ := json.Marshal(map[string]interface{}{
		"report_id": "rep-exh-001", "items": []map[string]interface{}{
			{"grant_id": "grant-exh-001", "uplink_bytes": 60, "downlink_bytes": 60},
		},
	})
	req := httptest.NewRequest("POST", "/api/agent/v1/traffic/report", jsonReader(body))
	req.Header.Set("X-Agent-Token", token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("traffic report %d %s", rec.Code, rec.Body.String())
	}
	evs := webhookEvents(t, "grant-exh-001", WebhookTrafficExhausted)
	if len(evs) != 1 {
		t.Fatalf("expected 1 exhausted event, got %d", len(evs))
	}
	if !strings.Contains(evs[0].Payload, "quotaBytes") {
		t.Fatalf("bad payload: %s", evs[0].Payload)
	}
}

func jsonReader(b []byte) *strings.Reader { return strings.NewReader(string(b)) }
