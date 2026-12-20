package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/model"
)

func setupClientTest(t *testing.T) (*chi.Mux, func()) {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "noder-client-test-*")
	if err != nil {
		t.Fatal(err)
	}
	config.Init(tmpDir)
	config.MallServiceSecret = "test-service-token"
	config.ClientJWTSecret = "test-client-jwt-secret"

	database, err := db.InitDB()
	if err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("InitDB failed: %v", err)
	}
	r := chi.NewRouter()
	RegisterClientRoutes(r)
	RegisterUserRoutes(r)
	return r, func() {
		_ = database.Close()
		_ = os.RemoveAll(tmpDir)
	}
}

func createClientUser(t *testing.T, name, password string, active bool) *model.User {
	t.Helper()
	hash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	hs := string(hash)
	u := &model.User{Name: name, Token: randomHex(16), IsActive: active, Status: "active", PasswordHash: &hs}
	if _, err := db.DB.NewInsert().Model(u).Exec(t.Context()); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return u
}

func createClientNode(t *testing.T, tag string) *model.Endpoint {
	t.Helper()
	n := &model.Endpoint{
		Tag: tag, NodeName: tag, Protocol: "vless",
		ServerAddress: "cdn.example.com", ServerPort: 443,
		Security: "reality", SNI: new("cdn.example.com"),
		PublicKey: new("MvYkWqSUKK"), ShortID: new("a854"),
		Fingerprint: new("chrome"), IsActive: true,
	}
	if _, err := db.DB.NewInsert().Model(n).Exec(t.Context()); err != nil {
		t.Fatalf("insert node: %v", err)
	}
	return n
}

//go:fix inline
func strPtr2(s string) *string { return new(s) }

func setClientLimit(t *testing.T, limit int) {
	t.Helper()
	val, _ := json.Marshal(map[string]int{"limit": limit})
	s := &model.AppSetting{Key: "client_device_limit", Value: string(val)}
	_, _ = db.DB.NewInsert().Model(s).
		On("CONFLICT (key) DO UPDATE").
		Set("value = EXCLUDED.value").
		Exec(t.Context())
}

func doClientJSON(t *testing.T, r *chi.Mux, method, path string, body any, token string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestClientLoginRefreshHeartbeatNodesDevicesKick(t *testing.T) {
	r, cleanup := setupClientTest(t)
	defer cleanup()
	u := createClientUser(t, "user1", "P@ssw0rd", true)
	n := createClientNode(t, "HK-01")
	credID := "11111111-1111-1111-1111-111111111111"
	_, _ = db.DB.NewInsert().Model(&model.Credential{
		ID: credID, UserID: u.ID, Scheme: "vless", UUIDValue: &credID,
		SecretConfig: "{}", Status: model.CredentialStatusActive,
	}).Exec(t.Context())
	_, _ = db.DB.NewInsert().Model(&model.AccessGrant{
		ID: "grant-client-1", UserID: u.ID, EndpointID: n.ID, CredentialID: credID,
		DisplayName: &n.Tag, Status: model.AccessGrantStatusActive, OverrideConfig: "{}",
	}).Exec(t.Context())

	// 1. login
	rec := doClientJSON(t, r, "POST", "/api/v1/client/auth/login", map[string]any{
		"username": "user1", "password": "P@ssw0rd",
		"device_id":   "550e8400-e29b-41d4-a716-446655440000",
		"device_name": "DESKTOP-ABC", "platform": "windows",
	}, "")
	if rec.Code != 200 {
		t.Fatalf("login status=%d body=%s", rec.Code, rec.Body.String())
	}
	var login struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &login)
	if login.AccessToken == "" || login.RefreshToken == "" || login.ExpiresIn != 900 {
		t.Fatalf("bad login payload %s", rec.Body.String())
	}

	// wrong password -> 401 AUTH_FAILED
	rec = doClientJSON(t, r, "POST", "/api/v1/client/auth/login", map[string]any{
		"username": "user1", "password": "wrong",
		"device_id": "other-dev", "platform": "windows",
	}, "")
	if rec.Code != 401 {
		t.Fatalf("wrong password status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. refresh (rotation)
	rec = doClientJSON(t, r, "POST", "/api/v1/client/auth/refresh", map[string]any{
		"refresh_token": login.RefreshToken, "device_id": "550e8400-e29b-41d4-a716-446655440000",
	}, "")
	if rec.Code != 200 {
		t.Fatalf("refresh status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ref struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ref)
	if ref.AccessToken == "" || ref.RefreshToken == "" {
		t.Fatalf("bad refresh payload %s", rec.Body.String())
	}
	// old refresh must be rejected
	rec = doClientJSON(t, r, "POST", "/api/v1/client/auth/refresh", map[string]any{
		"refresh_token": login.RefreshToken, "device_id": "550e8400-e29b-41d4-a716-446655440000",
	}, "")
	if rec.Code != 401 {
		t.Fatalf("reused refresh should 401, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. heartbeat connect -> allowed
	rec = doClientJSON(t, r, "POST", "/api/v1/client/heartbeat", map[string]any{
		"device_id":   "550e8400-e29b-41d4-a716-446655440000",
		"app_version": "1.0.0", "xray_version": "25.1.30", "intent": "connect",
	}, ref.AccessToken)
	if rec.Code != 200 {
		t.Fatalf("heartbeat status=%d body=%s", rec.Code, rec.Body.String())
	}
	var hb map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &hb)
	if hb["allowed"] != true || hb["reason"] != "OK" {
		t.Fatalf("bad heartbeat %+v", hb)
	}

	// 4. nodes
	req := httptest.NewRequest("GET", "/api/v1/client/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+ref.AccessToken)
	nrec := httptest.NewRecorder()
	r.ServeHTTP(nrec, req)
	if nrec.Code != 200 {
		t.Fatalf("nodes status=%d body=%s", nrec.Code, nrec.Body.String())
	}
	var nodesResp struct {
		TemplateVersion int              `json:"template_version"`
		Nodes           []map[string]any `json:"nodes"`
	}
	_ = json.Unmarshal(nrec.Body.Bytes(), &nodesResp)
	if len(nodesResp.Nodes) == 0 {
		t.Fatalf("expected nodes, got %s", nrec.Body.String())
	}

	// 5. devices
	req = httptest.NewRequest("GET", "/api/v1/client/devices", nil)
	req.Header.Set("Authorization", "Bearer "+ref.AccessToken)
	drec := httptest.NewRecorder()
	r.ServeHTTP(drec, req)
	if drec.Code != 200 {
		t.Fatalf("devices status=%d body=%s", drec.Code, drec.Body.String())
	}

	// 6. kick
	rec = doClientJSON(t, r, "POST", "/api/v1/client/devices/550e8400-e29b-41d4-a716-446655440000/kick", map[string]any{}, ref.AccessToken)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("kick status=%d body=%s", rec.Code, rec.Body.String())
	}
	// kicked device: heartbeat must be 401 DEVICE_KICKED
	rec = doClientJSON(t, r, "POST", "/api/v1/client/heartbeat", map[string]any{
		"device_id": "550e8400-e29b-41d4-a716-446655440000", "intent": "keepalive",
	}, ref.AccessToken)
	if rec.Code != 401 {
		t.Fatalf("kicked heartbeat should 401, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestClientDeviceLimit(t *testing.T) {
	r, cleanup := setupClientTest(t)
	defer cleanup()
	createClientUser(t, "user1", "P@ssw0rd", true)
	setClientLimit(t, 1)
	login := func(dev string) int {
		rec := doClientJSON(t, r, "POST", "/api/v1/client/auth/login", map[string]any{
			"username": "user1", "password": "P@ssw0rd", "device_id": dev, "platform": "windows",
		}, "")
		return rec.Code
	}
	if code := login("dev-1"); code != 200 {
		t.Fatalf("first login %d", code)
	}
	rec := doClientJSON(t, r, "POST", "/api/v1/client/auth/login", map[string]any{
		"username": "user1", "password": "P@ssw0rd", "device_id": "dev-2", "platform": "windows",
	}, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("second login should 409, got %d %s", rec.Code, rec.Body.String())
	}
}
