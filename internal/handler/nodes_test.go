package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"noder/internal/db"
	"noder/internal/model"
)

func TestDeleteNodeRemovesUserEndpointsAndLinks(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterNodeRoutes(r)

	request := httptest.NewRequest(http.MethodDelete, "/api/nodes/1", nil)
	request.Header.Set("X-Admin-Token", "admin-secret")
	response := httptest.NewRecorder()
	r.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("delete node returned %d: %s", response.Code, response.Body.String())
	}

	var node model.Endpoint
	if err := db.DB.NewSelect().Model(&node).Where("id = ?", 1).Scan(t.Context()); err == nil {
		t.Fatal("deleted node is still present")
	}

	grantCount, err := db.DB.NewSelect().Model((*model.AccessGrant)(nil)).Where("endpoint_id = ?", 1).Count(t.Context())
	if err != nil {
		t.Fatalf("count access grants: %v", err)
	}
	if grantCount != 0 {
		t.Fatalf("expected no access grants for deleted endpoint, got %d", grantCount)
	}
}
