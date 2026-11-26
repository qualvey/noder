package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"noder/internal/db"
	"noder/internal/model"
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

func TestUpdateUserAndDeleteEndpointPropagateToSubscriptions(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterUserRoutes(r)
	ctx := context.Background()

	n1 := seedV3Node(t, "node-one", "ep-sub-1", "vless")
	n2 := seedV3Node(t, "node-two", "ep-sub-2", "vless")
	n3 := seedV3Node(t, "node-three", "ep-sub-3", "vless")
	for _, n := range []*model.Node{n1, n2, n3} {
		if _, err := db.DB.NewUpdate().Model((*model.Node)(nil)).Set("security = ?", "tls").Where("id = ?", n.ID).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	seedV3Binding(t, n1.ID)
	seedV3Binding(t, n2.ID)
	seedV3Binding(t, n3.ID)

	// Create user with 3 active, urltest-enabled endpoints.
	createResp := doAdmin(t, r, http.MethodPost, "/api/users/", map[string]any{
		"name":  "sub-sync-user",
		"token": "sub-sync-token",
		"endpoints": []map[string]any{
			{"node_id": n1.ID, "tag": "ep-1", "is_active": true, "is_urltest": true, "sort_order": 0},
			{"node_id": n2.ID, "tag": "ep-2", "is_active": true, "is_urltest": true, "sort_order": 1},
			{"node_id": n3.ID, "tag": "ep-3", "is_active": true, "is_urltest": true, "sort_order": 2},
		},
	})
	if createResp.Code != http.StatusOK {
		t.Fatalf("create user status=%d body=%s", createResp.Code, createResp.Body.String())
	}
	var created UserReadResp
	if err := json.Unmarshal(createResp.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode user: %v", err)
	}

	// Prime subscription read (triggers ProjectLegacyUser).
	initSubW := httptest.NewRecorder()
	r.ServeHTTP(initSubW, httptest.NewRequest(http.MethodGet, "/sub?token=sub-sync-token", nil))
	if initSubW.Code != http.StatusOK {
		t.Fatalf("initial /sub failed: %d %s", initSubW.Code, initSubW.Body.String())
	}

	// Update user:
	// - ep-1: keep active, uncheck is_urltest
	// - ep-2: uncheck is_active
	// - ep-3: deleted from endpoints list
	updateResp := doAdmin(t, r, http.MethodPut, "/api/users/"+userTestFormatID(created.ID), map[string]any{
		"endpoints": []map[string]any{
			{"node_id": n1.ID, "tag": "ep-1", "is_active": true, "is_urltest": false, "sort_order": 0},
			{"node_id": n2.ID, "tag": "ep-2", "is_active": false, "is_urltest": true, "sort_order": 1},
		},
	})
	if updateResp.Code != http.StatusOK {
		t.Fatalf("update user status=%d body=%s", updateResp.Code, updateResp.Body.String())
	}

	// Verify /sub: only ep-1 in outbounds, and urltest.outbounds must NOT contain ep-1.
	subW := httptest.NewRecorder()
	r.ServeHTTP(subW, httptest.NewRequest(http.MethodGet, "/sub?token=sub-sync-token", nil))
	if subW.Code != http.StatusOK {
		t.Fatalf("/sub after update status=%d body=%s", subW.Code, subW.Body.String())
	}
	var sbCfg map[string]any
	if err := json.Unmarshal(subW.Body.Bytes(), &sbCfg); err != nil {
		t.Fatalf("decode /sub: %v", err)
	}
	outbounds, _ := sbCfg["outbounds"].([]any)
	var tags []string
	var urltestTags []any
	for _, raw := range outbounds {
		ob, _ := raw.(map[string]any)
		tag, _ := ob["tag"].(string)
		tags = append(tags, tag)
		if tag == "urltest" {
			urltestTags, _ = ob["outbounds"].([]any)
		}
	}
	for _, forbidden := range []string{"ep-2", "ep-3"} {
		for _, got := range tags {
			if got == forbidden {
				t.Fatalf("unexpected outbound %q in /sub after update: %v", forbidden, tags)
			}
		}
	}
	if len(urltestTags) != 0 {
		t.Fatalf("expected empty urltest outbounds when is_urltest=false, got %v", urltestTags)
	}

	// Verify /xray: only ep-1 in outbounds; ep-2 and ep-3 must be absent.
	xrayW := httptest.NewRecorder()
	r.ServeHTTP(xrayW, httptest.NewRequest(http.MethodGet, "/xray?token=sub-sync-token", nil))
	if xrayW.Code != http.StatusOK {
		t.Fatalf("/xray after update status=%d body=%s", xrayW.Code, xrayW.Body.String())
	}
	var xrayCfg map[string]any
	if err := json.Unmarshal(xrayW.Body.Bytes(), &xrayCfg); err != nil {
		t.Fatalf("decode /xray: %v", err)
	}
	xrayOutbounds, _ := xrayCfg["outbounds"].([]any)
	for _, raw := range xrayOutbounds {
		ob, _ := raw.(map[string]any)
		tag, _ := ob["tag"].(string)
		if tag == "ep-2" || tag == "ep-3" {
			t.Fatalf("unexpected outbound %q in /xray after update", tag)
		}
	}

	// Verify CredentialDeployment for removed ep-3 was marked revoked.
	var revokedDeps []model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&revokedDeps).
		Where("endpoint_id = ? AND desired_state = ?", n3.ID, model.CredentialStatusRevoked).
		Scan(ctx); err != nil || len(revokedDeps) == 0 {
		t.Fatalf("expected revoked CredentialDeployment for deleted ep-3, got len=%d err=%v", len(revokedDeps), err)
	}

	// Also test DELETE /api/users/{id}/endpoints/{epId} on ep-1 -> /sub and /xray return 404 (no active nodes).
	var updated UserReadResp
	if err := json.Unmarshal(updateResp.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated user: %v", err)
	}
	var ep1ID int64
	for _, ep := range updated.Endpoints {
		if ep.Tag == "ep-1" {
			ep1ID = ep.ID
			break
		}
	}
	if ep1ID == 0 {
		t.Fatalf("ep-1 not found in updated endpoints: %#v", updated.Endpoints)
	}
	delW := doAdmin(t, r, http.MethodDelete, "/api/users/"+userTestFormatID(created.ID)+"/endpoints/"+userTestFormatID(ep1ID), nil)
	if delW.Code != http.StatusOK {
		t.Fatalf("delete endpoint status=%d body=%s", delW.Code, delW.Body.String())
	}
	subAfterDel := httptest.NewRecorder()
	r.ServeHTTP(subAfterDel, httptest.NewRequest(http.MethodGet, "/sub?token=sub-sync-token", nil))
	if subAfterDel.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after deleting last active endpoint, got %d: %s", subAfterDel.Code, subAfterDel.Body.String())
	}
}
