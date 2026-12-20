package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"noder/internal/db"
	"noder/internal/model"
)

func TestManualUserCreateAndBindExternalID(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterUserRoutes(r)

	// 1. 创建手动用户（无 external_id）
	w := doAdmin(t, r, http.MethodPost, "/api/users/", map[string]any{
		"name": "manual-alice",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create manual user failed: %d %s", w.Code, w.Body.String())
	}
	var created UserReadResp
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ExternalID != nil {
		t.Fatalf("expected nil external_id for manual user, got %v", *created.ExternalID)
	}

	// 2. 绑定商城 external_id 成功
	w2 := doAdmin(t, r, http.MethodPut, "/api/users/"+itoa64(created.ID), map[string]any{
		"external_id": "mall-user-1001",
	})
	if w2.Code != http.StatusOK {
		t.Fatalf("bind external_id failed: %d %s", w2.Code, w2.Body.String())
	}

	// 3. 另一用户尝试绑定同一 external_id 应返回 409
	w3 := doAdmin(t, r, http.MethodPost, "/api/users/", map[string]any{
		"name":        "manual-bob",
		"external_id": "mall-user-1001",
	})
	if w3.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate external_id, got %d %s", w3.Code, w3.Body.String())
	}
}

func TestCreateAccessGrantRejectsDuplicateEndpointCredential(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	RegisterUserRoutes(r)

	u := &model.User{Name: "grant-user", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := db.DB.NewInsert().Model(u).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	ep1 := seedV3Node(t, "ep-uniq-1", "ep-uniq-1", "vless")
	ep2 := seedV3Node(t, "ep-uniq-2", "ep-uniq-2", "vless")
	cred := &model.Credential{
		ID:           uuid.NewString(),
		UserID:       u.ID,
		Scheme:       "vless",
		UUIDValue:    new(uuid.NewString()),
		SecretConfig: "{}",
		Status:       model.CredentialStatusActive,
	}
	if _, err := db.DB.NewInsert().Model(cred).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}

	// 同一凭证绑定 ep1 成功
	w1 := doAdmin(t, r, http.MethodPost, "/api/access-grants/", map[string]any{
		"user_id":       u.ID,
		"endpoint_id":   ep1.ID,
		"credential_id": cred.ID,
	})
	if w1.Code != http.StatusOK && w1.Code != http.StatusCreated {
		t.Fatalf("first grant failed: %d %s", w1.Code, w1.Body.String())
	}
	// 同一凭证复用在 ep2 成功
	w2 := doAdmin(t, r, http.MethodPost, "/api/access-grants/", map[string]any{
		"user_id":       u.ID,
		"endpoint_id":   ep2.ID,
		"credential_id": cred.ID,
	})
	if w2.Code != http.StatusOK && w2.Code != http.StatusCreated {
		t.Fatalf("cross-endpoint credential reuse failed: %d %s", w2.Code, w2.Body.String())
	}
	// 同一 (ep1, cred) 重复绑定必须返回 409
	w3 := doAdmin(t, r, http.MethodPost, "/api/access-grants/", map[string]any{
		"user_id":       u.ID,
		"endpoint_id":   ep1.ID,
		"credential_id": cred.ID,
	})
	if w3.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate (endpoint_id, credential_id), got %d %s", w3.Code, w3.Body.String())
	}
}

func itoa64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
