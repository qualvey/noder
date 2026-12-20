package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/model"
)

func TestBindingVerificationFlow(t *testing.T) {
	tmpDir, _ := os.MkdirTemp("", "verify-flow-*")
	defer os.RemoveAll(tmpDir)
	config.Init(tmpDir)
	database, _ := db.InitDB()
	defer database.Close()
	r := chi.NewRouter()
	RegisterAgentAdminRoutes(r)
	RegisterNodeRoutes(r)
	RegisterAgentRoutes(r)
	// create endpoint direct
	body, _ := json.Marshal(map[string]any{"tag": "verify-ep", "node_name": "verify", "protocol": "vless", "server_address": "1.2.3.4", "server_port": 443})
	req := httptest.NewRequest("POST", "/api/nodes", bytes.NewReader(body))
	req.Header.Set("X-Admin-Token", "admin-secret")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("create node %d %s", w.Code, w.Body.String())
	}
	var node model.Endpoint
	if err := db.DB.NewSelect().Model(&node).Where("tag = ?", "verify-ep").Scan(t.Context()); err != nil {
		t.Fatalf("load node %v", err)
	}
	if node.VerificationStatus != "pending" {
		t.Fatalf("expected pending got %s", node.VerificationStatus)
	}
	// create agent
	body2, _ := json.Marshal(map[string]string{"id": "ag_verify_01", "name": "verify-agent"})
	req2 := httptest.NewRequest("POST", "/api/agents", bytes.NewReader(body2))
	req2.Header.Set("X-Admin-Token", "admin-secret")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != 200 {
		t.Fatalf("create agent %d %s", w2.Code, w2.Body.String())
	}
	// bind
	bindBody, _ := json.Marshal(map[string]any{"endpoint_id": node.ID})
	req3 := httptest.NewRequest("POST", "/api/agents/ag_verify_01/bindings", bytes.NewReader(bindBody))
	req3.Header.Set("X-Admin-Token", "admin-secret")
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req3)
	if w3.Code != 200 {
		t.Fatalf("bind %d %s", w3.Code, w3.Body.String())
	}
	var br map[string]any
	_ = json.Unmarshal(w3.Body.Bytes(), &br)
	claims, _ := br["claims"].([]any)
	if len(claims) == 0 {
		t.Fatalf("expected claims")
	}
	claim := claims[0].(map[string]any)["claim_token"].(string)
	// verify with correct listen
	claimBody, _ := json.Marshal(map[string]any{"claim_token": claim, "inbound_tag": "verify-ep", "listen_addr": "1.2.3.4", "listen_port": 443})
	req4 := httptest.NewRequest("POST", fmt.Sprintf("/api/agents/ag_verify_01/bindings/%d/claim", node.ID), bytes.NewReader(claimBody))
	req4.Header.Set("X-Admin-Token", "admin-secret")
	w4 := httptest.NewRecorder()
	r.ServeHTTP(w4, req4)
	if w4.Code != 200 {
		t.Fatalf("admin claim %d %s", w4.Code, w4.Body.String())
	}
	var b model.EndpointAgentBinding
	_ = db.DB.NewSelect().Model(&b).Where("endpoint_id = ? AND agent_node_id = ?", node.ID, "ag_verify_01").Scan(t.Context())
	if b.VerificationStatus != "active" {
		t.Fatalf("expected active got %s", b.VerificationStatus)
	}
	var n2 model.Endpoint
	_ = db.DB.NewSelect().Model(&n2).Where("id = ?", node.ID).Scan(t.Context())
	if n2.VerificationStatus != "verified" {
		t.Fatalf("expected verified got %s", n2.VerificationStatus)
	}
	// test mismatch: direct mode wrong port should fail
	body3, _ := json.Marshal(map[string]any{"tag": "verify-ep2", "node_name": "verify2", "protocol": "vless", "server_address": "5.5.5.5", "server_port": 443, "network_mode": "direct"})
	req5 := httptest.NewRequest("POST", "/api/nodes", bytes.NewReader(body3))
	req5.Header.Set("X-Admin-Token", "admin-secret")
	w5 := httptest.NewRecorder()
	r.ServeHTTP(w5, req5)
	if w5.Code != 200 {
		t.Fatalf("create 2 %d %s", w5.Code, w5.Body.String())
	}
	var node2 model.Endpoint
	_ = db.DB.NewSelect().Model(&node2).Where("tag = ?", "verify-ep2").Scan(t.Context())
	bindBody2, _ := json.Marshal(map[string]any{"endpoint_id": node2.ID})
	req6 := httptest.NewRequest("POST", "/api/agents/ag_verify_01/bindings", bytes.NewReader(bindBody2))
	req6.Header.Set("X-Admin-Token", "admin-secret")
	w6 := httptest.NewRecorder()
	r.ServeHTTP(w6, req6)
	var br2 map[string]any
	_ = json.Unmarshal(w6.Body.Bytes(), &br2)
	claims2, _ := br2["claims"].([]any)
	claim2 := claims2[0].(map[string]any)["claim_token"].(string)
	badBody, _ := json.Marshal(map[string]any{"claim_token": claim2, "inbound_tag": "verify-ep2", "listen_addr": "5.5.5.5", "listen_port": 8443})
	req7 := httptest.NewRequest("POST", fmt.Sprintf("/api/agents/ag_verify_01/bindings/%d/claim", node2.ID), bytes.NewReader(badBody))
	req7.Header.Set("X-Admin-Token", "admin-secret")
	w7 := httptest.NewRecorder()
	r.ServeHTTP(w7, req7)
	if w7.Code == 200 {
		t.Fatalf("expected mismatch fail got 200")
	}
	// agent heartbeat claim path
	// set agent online
	token := "secret-agent-token-verify"
	_, _ = db.DB.NewUpdate().Model((*model.AgentNode)(nil)).Set("control_token_ciphertext = ?", token).Where("id = ?", "ag_verify_01").Exec(t.Context())
	// need heartbeat with claim for node2 with correct port should succeed
	// re-issue verify
	reqRe := httptest.NewRequest("POST", fmt.Sprintf("/api/agents/ag_verify_01/bindings/%d/verify", node2.ID), nil)
	reqRe.Header.Set("X-Admin-Token", "admin-secret")
	wRe := httptest.NewRecorder()
	r.ServeHTTP(wRe, reqRe)
	var reResp map[string]any
	_ = json.Unmarshal(wRe.Body.Bytes(), &reResp)
	// heartbeat claim
	hb := map[string]any{"xray_running": true, "endpoints": []map[string]any{{"endpoint_id": node2.ID, "inbound_tag": "verify-ep2", "ready": true, "claim_token": claim2, "listen_addr": "5.5.5.5", "listen_port": 443}}}
	hbB, _ := json.Marshal(hb)
	reqHb := httptest.NewRequest("POST", "/api/agent/v1/heartbeat", bytes.NewReader(hbB))
	reqHb.Header.Set("X-Agent-Token", token)
	wHb := httptest.NewRecorder()
	r.ServeHTTP(wHb, reqHb)
	if wHb.Code != 200 {
		t.Fatalf("heartbeat %d %s", wHb.Code, wHb.Body.String())
	}
	_ = http.StatusOK
}

func TestServiceEndpointsVerificationFiltering(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	ctx := t.Context()
	// create verified and pending endpoints
	verifiedNode := &model.Endpoint{Tag: "verified-ep", NodeName: "verified", Protocol: "vless", ServerAddress: "10.0.0.1", ServerPort: 443, IsActive: true, Status: "active", VerificationStatus: "verified", NetworkMode: "direct"}
	pendingNode := &model.Endpoint{Tag: "pending-ep", NodeName: "pending", Protocol: "vless", ServerAddress: "10.0.0.2", ServerPort: 443, IsActive: true, Status: "active", VerificationStatus: "pending", NetworkMode: "direct"}
	for _, n := range []*model.Endpoint{verifiedNode, pendingNode} {
		if _, err := db.DB.NewInsert().Model(n).Exec(ctx); err != nil {
			t.Fatalf("insert node %v", err)
		}
	}
	now := time.Now().UTC()
	agent := &model.AgentNode{ID: "ag_verify_filter", Name: "filter-agent", Status: "online", LastHeartbeatAt: &now, XrayStatus: "online", XrayUpdatedAt: &now, ControlTokenCiphertext: func() *string { s := "tok"; return &s }()}
	if _, err := db.DB.NewInsert().Model(agent).Exec(ctx); err != nil {
		t.Fatalf("insert agent %v", err)
	}
	// verified binding for verifiedNode
	if _, err := db.DB.NewInsert().Model(&model.EndpointAgentBinding{EndpointID: verifiedNode.ID, AgentNodeID: agent.ID, Status: "active", VerificationStatus: "active", VerifiedAt: &now, VerifiedBy: &agent.ID}).Exec(ctx); err != nil {
		t.Fatalf("insert verified binding %v", err)
	}
	// pending binding for pendingNode
	if _, err := db.DB.NewInsert().Model(&model.EndpointAgentBinding{EndpointID: pendingNode.ID, AgentNodeID: agent.ID, Status: "active", VerificationStatus: "pending"}).Exec(ctx); err != nil {
		t.Fatalf("insert pending binding %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/service/endpoints", nil)
	req.Header.Set("X-Service-Token", "test-service-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("service endpoints %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Code int `json:"code"`
		Data []struct {
			ID           int64  `json:"id"`
			BindingCount int    `json:"binding_count"`
			IsVerified   bool   `json:"is_verified"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	// find our two nodes
	m := map[int64]struct{ bc int; verified bool }{}
	for _, d := range resp.Data {
		if d.ID == verifiedNode.ID || d.ID == pendingNode.ID {
			m[d.ID] = struct{ bc int; verified bool }{d.BindingCount, d.IsVerified}
		}
	}
	if v, ok := m[verifiedNode.ID]; !ok || v.bc != 1 || !v.verified {
		t.Fatalf("verified node expected bc 1 verified true got %+v", v)
	}
	if v, ok := m[pendingNode.ID]; !ok || v.bc != 0 || v.verified {
		t.Fatalf("pending node expected bc 0 verified false got %+v", v)
	}
}

func TestProvisionRequiresVerifiedBinding(t *testing.T) {
	tmpDir, _ := os.MkdirTemp("", "provision-verify-*")
	defer os.RemoveAll(tmpDir)
	origMallURL := os.Getenv("MALL_WEBHOOK_URL")
	origMallSecret := os.Getenv("NODER_WEBHOOK_SECRET")
	defer func() {
		if origMallURL == "" {
			_ = os.Unsetenv("MALL_WEBHOOK_URL")
		} else {
			_ = os.Setenv("MALL_WEBHOOK_URL", origMallURL)
		}
		if origMallSecret == "" {
			_ = os.Unsetenv("NODER_WEBHOOK_SECRET")
		} else {
			_ = os.Setenv("NODER_WEBHOOK_SECRET", origMallSecret)
		}
		config.Init(tmpDir)
		config.MallServiceSecret = "test-service-token"
	}()
	config.Init(tmpDir)
	config.MallServiceSecret = "test-service-token"
	if err := os.Setenv("MALL_WEBHOOK_URL", "http://example.com/hook"); err != nil {
		t.Fatalf("setenv %v", err)
	}
	if err := os.Setenv("NODER_WEBHOOK_SECRET", "secret"); err != nil {
		t.Fatalf("setenv %v", err)
	}
	// reload config to pick env
	config.Init(tmpDir)
	config.MallServiceSecret = "test-service-token"
	database, _ := db.InitDB()
	defer database.Close()
	r := chi.NewRouter()
	RegisterServiceRoutes(r)
	RegisterAgentAdminRoutes(r)
	ctx := t.Context()
	// create endpoint pending
	pendingNode := &model.Endpoint{Tag: "prov-pending", NodeName: "prov-pending", Protocol: "vless", ServerAddress: "10.0.0.10", ServerPort: 443, IsActive: true, Status: "active", VerificationStatus: "pending", NetworkMode: "direct", EndpointCode: func() *string { s := "ep-prov-pending"; return &s }()}
	if _, err := db.DB.NewInsert().Model(pendingNode).Exec(ctx); err != nil {
		t.Fatalf("insert pending %v", err)
	}
	// create agent and pending binding
	now := time.Now().UTC()
	agent := &model.AgentNode{ID: "ag_prov", Name: "prov-agent", Status: "online", LastHeartbeatAt: &now, XrayStatus: "online", XrayUpdatedAt: &now, ControlTokenCiphertext: func() *string { s := "tok"; return &s }()}
	if _, err := db.DB.NewInsert().Model(agent).Exec(ctx); err != nil {
		t.Fatalf("insert agent %v", err)
	}
	if _, err := db.DB.NewInsert().Model(&model.EndpointAgentBinding{EndpointID: pendingNode.ID, AgentNodeID: agent.ID, Status: "active", VerificationStatus: "pending"}).Exec(ctx); err != nil {
		t.Fatalf("insert binding %v", err)
	}
	// set webhook setting in DB to allow provision
	_, _ = db.DB.NewInsert().Model(&model.AppSetting{Key: "mall_webhook_url", Value: "http://example.com/hook"}).On("CONFLICT (key) DO UPDATE").Set("value = EXCLUDED.value").Exec(ctx)
	_, _ = db.DB.NewInsert().Model(&model.AppSetting{Key: "noder_webhook_secret", Value: "secret"}).On("CONFLICT (key) DO UPDATE").Set("value = EXCLUDED.value").Exec(ctx)
	body, _ := json.Marshal(map[string]any{"externalUserId": "u1", "externalOrderNo": "ord-verify-pending", "endpointId": "ep-prov-pending", "planType": "exclusive", "durationDays": 30, "trafficLimitBytes": 1000})
	req := httptest.NewRequest("POST", "/api/service/subscriptions/provision", bytes.NewReader(body))
	req.Header.Set("X-Service-Token", "test-service-token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 202 {
		t.Fatalf("provision pending expected 202 got %d %s", w.Code, w.Body.String())
	}
	// should have enqueued NO_AGENT_BINDING -> check webhook_events
	var evts []model.WebhookEvent
	_ = db.DB.NewSelect().Model(&evts).Where("subscription_id IN (SELECT id FROM access_grants WHERE external_ref = ?)", "ord-verify-pending").Scan(ctx)
	found := false
	for _, e := range evts {
		if e.EventType == "subscription.provision_failed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected provision_failed event for unverified binding, got %v", evts)
	}
}
