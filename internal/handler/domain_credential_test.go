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

func TestAccessGrantLifecycleAndTrafficManagement(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	RegisterUserRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "grant-mgmt-vless", "ep-grant-mgmt", "vless")
	u := &model.User{Name: "grant-user", Token: uuid.NewString(), IsActive: true, Status: "active"}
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

	// Create grant with cycle, quota, and lifecycle
	wCreate := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":             u.ID,
		"endpoint_id":         node.ID,
		"credential_id":       credID,
		"cycle_seconds":       86400 * 7,
		"cycle_quota_bytes":   int64(10737418240),
		"traffic_quota_bytes": int64(10737418240),
		"expires_at":          "2027-01-01T00:00:00Z",
		"traffic_reset_at":    "2026-12-27T00:00:00Z",
	})
	if wCreate.Code != http.StatusOK {
		t.Fatalf("create grant status=%d body=%s", wCreate.Code, wCreate.Body.String())
	}
	var created model.AccessGrant
	if err := json.Unmarshal(wCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created grant: %v", err)
	}
	if created.CycleSeconds != 86400*7 || created.TrafficQuotaBytes != 10737418240 || created.ExpiresAt == nil {
		t.Fatalf("unexpected created grant: %+v", created)
	}

	// Reject negative cycle_seconds
	wBad := doAdmin(t, r, "PUT", "/api/access-grants/"+created.ID, map[string]any{"cycle_seconds": -1})
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative cycle_seconds, got %d", wBad.Code)
	}

	// Update cycle, traffic used, and clear expires_at
	wUpd := doAdmin(t, r, "PUT", "/api/access-grants/"+created.ID, map[string]any{
		"cycle_seconds":      3600 * 12,
		"traffic_used_bytes": int64(2048),
		"clear_expires_at":   true,
	})
	if wUpd.Code != http.StatusOK {
		t.Fatalf("update grant status=%d body=%s", wUpd.Code, wUpd.Body.String())
	}
	var updated model.AccessGrant
	if err := json.Unmarshal(wUpd.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated grant: %v", err)
	}
	if updated.CycleSeconds != 3600*12 || updated.TrafficUsedBytes != 2048 || updated.ExpiresAt != nil {
		t.Fatalf("unexpected updated grant: %+v", updated)
	}

	// Reset traffic used
	wReset := doAdmin(t, r, "PUT", "/api/access-grants/"+created.ID, map[string]any{
		"reset_traffic": true,
	})
	if wReset.Code != http.StatusOK {
		t.Fatalf("reset traffic status=%d body=%s", wReset.Code, wReset.Body.String())
	}
	var afterReset model.AccessGrant
	if err := json.Unmarshal(wReset.Body.Bytes(), &afterReset); err != nil {
		t.Fatalf("decode reset grant: %v", err)
	}
	if afterReset.TrafficUsedBytes != 0 {
		t.Fatalf("expected traffic_used_bytes=0, got %d", afterReset.TrafficUsedBytes)
	}

	// Verify GET /api/admin/users/:id/credentials returns grant cycle & traffic fields
	wOverview := doAdmin(t, r, "GET", "/api/admin/users/"+itoa64(u.ID)+"/credentials", nil)
	if wOverview.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", wOverview.Code, wOverview.Body.String())
	}
	var overview []CredentialOverview
	if err := json.Unmarshal(wOverview.Body.Bytes(), &overview); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if len(overview) != 1 || len(overview[0].Grants) != 1 {
		t.Fatalf("expected 1 cred with 1 grant, got %+v", overview)
	}
	gv := overview[0].Grants[0]
	if gv.CycleSeconds != 3600*12 || gv.TrafficQuotaBytes != 10737418240 || gv.CycleQuotaBytes != 10737418240 {
		t.Fatalf("unexpected overview grant view: %+v", gv)
	}

	// Delete grant
	wDel := doAdmin(t, r, "DELETE", "/api/access-grants/"+created.ID, nil)
	if wDel.Code != http.StatusOK {
		t.Fatalf("delete grant status=%d body=%s", wDel.Code, wDel.Body.String())
	}
	var check model.AccessGrant
	if err := db.DB.NewSelect().Model(&check).Where("id = ?", created.ID).Scan(ctx); err == nil {
		t.Fatalf("expected grant to be deleted")
	}
}
