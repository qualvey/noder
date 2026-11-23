package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestResolveEndpointUUIDUsesUserUUIDByDefault(t *testing.T) {
	validDefault := "8fe41f3f-7bae-47d2-85d5-29d8a06613fc"
	if got := resolveEndpointUUID(nil, validDefault); got != validDefault {
		t.Fatalf("resolveEndpointUUID(nil, ...) = %q, want user UUID", got)
	}

	blank := "  "
	if got := resolveEndpointUUID(&blank, validDefault); got != validDefault {
		t.Fatalf("resolveEndpointUUID(blank, ...) = %q, want user UUID", got)
	}

	custom := "  c0f58e45-1aad-4241-9994-e6d4351a426b  "
	if got := resolveEndpointUUID(&custom, validDefault); got != "c0f58e45-1aad-4241-9994-e6d4351a426b" {
		t.Fatalf("resolveEndpointUUID(custom, ...) = %q, want trimmed custom UUID", got)
	}

	// 非法 default（比如 64 hex token）绝不能透传，必须生成新 UUID。
	if got := resolveEndpointUUID(nil, "601142a211c51b9c0cb0bd29199417ae102ee7537cf98cefe527da0596055418"); !isValidUUID(got) {
		t.Fatalf("resolveEndpointUUID(nil, invalid) = %q, want generated UUID", got)
	}
	if got := resolveEndpointUUID(nil, "user-uuid"); !isValidUUID(got) {
		t.Fatalf("resolveEndpointUUID(nil, non-uuid) = %q, want generated UUID", got)
	}
}

func TestCreateUserRejectsTuicEndpointWithoutPassword(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterUserRoutes(r)

	body, _ := json.Marshal(map[string]any{
		"name": "tuic-without-password",
		"endpoints": []map[string]any{
			{"node_id": 1, "tag": "invalid-tuic"},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/users/", bytes.NewReader(body))
	req.Header.Set("X-Admin-Token", "admin-secret")
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for TUIC without password, got %d: %s", resp.Code, resp.Body.String())
	}
}

func TestUserEndpointsDefaultToUserUUID(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterUserRoutes(r)

	createBody, _ := json.Marshal(map[string]any{
		"name": "endpoint-uuid-default-test",
		"uuid": "11111111-1111-4111-8111-111111111111",
		"endpoints": []map[string]any{
			{"node_id": 1, "tag": "default-endpoint", "password": "tuic-password", "is_active": false, "is_urltest": false, "sort_order": 0},
			{"node_id": 1, "tag": "urltest-endpoint", "password": "tuic-password", "is_active": true, "is_urltest": true, "sort_order": 1},
		},
	})
	createReq := httptest.NewRequest(http.MethodPost, "/api/users/", bytes.NewReader(createBody))
	createReq.Header.Set("X-Admin-Token", "admin-secret")
	createResp := httptest.NewRecorder()
	r.ServeHTTP(createResp, createReq)
	if createResp.Code != http.StatusOK {
		t.Fatalf("create user returned %d: %s", createResp.Code, createResp.Body.String())
	}

	var created UserReadResp
	if err := json.Unmarshal(createResp.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created user: %v", err)
	}
	if len(created.Endpoints) != 2 || created.Endpoints[0].UUID != "11111111-1111-4111-8111-111111111111" || created.Endpoints[1].UUID != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("created endpoint did not inherit user UUID: %#v", created.Endpoints)
	}
	if created.Endpoints[0].IsURLTest || !created.Endpoints[1].IsURLTest {
		t.Fatalf("endpoint-level urltest flags were not preserved: %#v", created.Endpoints)
	}
	if created.Endpoints[0].IsActive || !created.Endpoints[1].IsActive {
		t.Fatalf("endpoint-level active flags were not preserved: %#v", created.Endpoints)
	}
	if created.Endpoints[0].SortOrder != 0 || created.Endpoints[1].SortOrder != 1 {
		t.Fatalf("endpoint sort order was not preserved: %#v", created.Endpoints)
	}

	updateBody, _ := json.Marshal(map[string]any{
		"endpoints": []map[string]any{
			{"node_id": 1, "tag": "default-endpoint", "password": "tuic-password", "is_active": false, "is_urltest": false, "sort_order": 0},
			{"node_id": 2, "tag": "enabled-endpoint", "is_active": true, "is_urltest": true, "sort_order": 1},
		},
	})
	updateReq := httptest.NewRequest(http.MethodPut, "/api/users/"+userTestFormatID(created.ID), bytes.NewReader(updateBody))
	updateReq.Header.Set("X-Admin-Token", "admin-secret")
	updateResp := httptest.NewRecorder()
	r.ServeHTTP(updateResp, updateReq)
	if updateResp.Code != http.StatusOK {
		t.Fatalf("update user returned %d: %s", updateResp.Code, updateResp.Body.String())
	}
	var updated UserReadResp
	if err := json.Unmarshal(updateResp.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated user: %v", err)
	}
	if len(updated.Endpoints) != 2 || updated.Endpoints[0].IsActive || !updated.Endpoints[1].IsActive {
		t.Fatalf("updated endpoint active flags were not preserved: %#v", updated.Endpoints)
	}
	if updated.Endpoints[0].SortOrder != 0 || updated.Endpoints[1].SortOrder != 1 {
		t.Fatalf("updated endpoint sort order was not preserved: %#v", updated.Endpoints)
	}

	addBody, _ := json.Marshal(map[string]any{"node_id": 2, "tag": "added-endpoint"})
	addReq := httptest.NewRequest(http.MethodPost, "/api/users/"+userTestFormatID(created.ID)+"/endpoints", bytes.NewReader(addBody))
	addReq.Header.Set("X-Admin-Token", "admin-secret")
	addResp := httptest.NewRecorder()
	r.ServeHTTP(addResp, addReq)
	if addResp.Code != http.StatusOK {
		t.Fatalf("add endpoint returned %d: %s", addResp.Code, addResp.Body.String())
	}

	var added EndpointReadResp
	if err := json.Unmarshal(addResp.Body.Bytes(), &added); err != nil {
		t.Fatalf("decode added endpoint: %v", err)
	}
	if added.UUID != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("added endpoint UUID = %q, want user UUID", added.UUID)
	}
	if !added.IsURLTest {
		t.Fatal("new endpoint should join urltest by default")
	}

	if added.UserID != created.ID || added.Node == nil {
		t.Fatalf("unexpected endpoint relation: %#v", added)
	}
}

func userTestFormatID(id int64) string {
	return strconv.FormatInt(id, 10)
}
