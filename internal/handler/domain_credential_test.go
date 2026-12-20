package handler

// 方案 B：PUT /api/credentials/:id 只给商城原生 credential 换料，
// legacy 映射的一律 409 指去用户页。

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"noder/internal/db"
	"noder/internal/model"
)

func TestUpdateCredentialRotateUUID(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "cred-rot-vless", "ep-cred-rot", "vless")
	seedV3Binding(t, node.ID)

	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-CRED-001", "ep-cred-rot"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision status=%d body=%s", w.Code, w.Body.String())
	}
	var g model.AccessGrant
	if err := db.DB.NewSelect().Model(&g).Where("external_ref = ?", "ORD-CRED-001").Scan(ctx); err != nil {
		t.Fatalf("grant not found: %v", err)
	}
	var before model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&before).Where("credential_id = ?", g.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("expected deployment after provision: %v", err)
	}

	newUUID := uuid.NewString()
	w2 := doAdmin(t, r, "PUT", "/api/credentials/"+g.CredentialID, map[string]any{"uuid_value": newUUID})
	if w2.Code != http.StatusOK {
		t.Fatalf("rotate status=%d body=%s", w2.Code, w2.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w2.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode rotate resp: %v", err)
	}
	if ids, _ := resp["affected_grant_ids"].([]any); len(ids) != 1 {
		t.Fatalf("expected 1 affected grant, got %v", resp)
	}
	var cred model.Credential
	if err := db.DB.NewSelect().Model(&cred).Where("id = ?", g.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("reload cred: %v", err)
	}
	if cred.UUIDValue == nil || *cred.UUIDValue != newUUID {
		t.Fatalf("uuid not rotated: %+v", cred)
	}
	var after model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&after).Where("credential_id = ?", g.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("deployment missing after rotate: %v", err)
	}
	if after.Revision == before.Revision {
		t.Fatalf("expected revision bump, before=%q after=%q", before.Revision, after.Revision)
	}

	// 非法 uuid → 400
	w3 := doAdmin(t, r, "PUT", "/api/credentials/"+g.CredentialID, map[string]any{"uuid_value": "not-a-uuid"})
	if w3.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad uuid, got %d %s", w3.Code, w3.Body.String())
	}
	// 清空 uuid（vless 必填）→ 400
	w4 := doAdmin(t, r, "PUT", "/api/credentials/"+g.CredentialID, map[string]any{"uuid_value": "  "})
	if w4.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty uuid, got %d %s", w4.Code, w4.Body.String())
	}
}

func TestUpdateCredentialLegacyMappedRejected(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	RegisterUserRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "cred-leg-vless", "ep-cred-leg", "vless")
	u := &model.User{Name: "cred-user", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := db.DB.NewInsert().Model(u).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	credID := uuid.NewString()
	cred := &model.Credential{
		ID: credID, UserID: u.ID, Scheme: "vless", UUIDValue: new(uuid.NewString()),
		SecretConfig: "{}", Status: model.CredentialStatusActive,
	}
	if _, err := db.DB.NewInsert().Model(cred).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.NewInsert().Model(&model.AccessGrant{
		ID: uuid.NewString(), UserID: u.ID, EndpointID: node.ID, CredentialID: credID,
		Status: model.AccessGrantStatusActive, OverrideConfig: "{}",
	}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	newUUID := uuid.NewString()
	w2 := doAdmin(t, r, "PUT", "/api/credentials/"+credID, map[string]any{"uuid_value": newUUID})
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 rotating credential without legacy lock, got %d %s", w2.Code, w2.Body.String())
	}
}
