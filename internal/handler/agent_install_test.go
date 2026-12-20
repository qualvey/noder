package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"noder/internal/db"
	"noder/internal/model"
)

func setupAgentInstallTest(t *testing.T) (*chi.Mux, func()) {
	t.Helper()
	r, cleanup := setupAgentAdminTest(t)
	RegisterAgentInstallRoutes(r)
	return r, cleanup
}

func TestAgentInstallScriptSyntax(t *testing.T) {
	path := t.TempDir() + "/install.sh"
	if err := os.WriteFile(path, []byte(renderAgentInstallScript("https://noder.example.test", "agt_boot_test")), 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("bash", "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("generated install script is invalid: %v\n%s", err, output)
	}
}

func TestAgentBootstrapTokenExchangeIsOneTime(t *testing.T) {
	r, cleanup := setupAgentInstallTest(t)
	defer cleanup()

	createBody, _ := json.Marshal(map[string]string{"id": "ag_install_test", "name": "install-test"})
	createReq := httptest.NewRequest(http.MethodPost, "/api/agents", bytes.NewReader(createBody))
	createReq.Header.Set("X-Admin-Token", "admin-secret")
	createReq.Header.Set("Content-Type", "application/json")
	createResp := httptest.NewRecorder()
	r.ServeHTTP(createResp, createReq)
	if createResp.Code != http.StatusOK {
		t.Fatalf("create agent: %d %s", createResp.Code, createResp.Body.String())
	}

	node := &model.Endpoint{
		Tag: "in-443", NodeName: "install endpoint", Protocol: "vless",
		ServerAddress: "127.0.0.1", ServerPort: 443, IsActive: true, Status: "active",
	}
	if _, err := db.DB.NewInsert().Model(node).Exec(t.Context()); err != nil {
		t.Fatalf("insert endpoint: %v", err)
	}

	installBody, _ := json.Marshal(map[string]any{
		"ttl_seconds": 900,
		"base_url":    "https://noder.example.test",
		"endpoints":   []map[string]any{{"endpoint_id": node.ID, "inbound_tag": "in-443"}},
	})
	installReq := httptest.NewRequest(http.MethodPost, "/api/agents/ag_install_test/install-token", bytes.NewReader(installBody))
	installReq.Header.Set("X-Admin-Token", "admin-secret")
	installReq.Header.Set("Content-Type", "application/json")
	installResp := httptest.NewRecorder()
	r.ServeHTTP(installResp, installReq)
	if installResp.Code != http.StatusOK {
		t.Fatalf("issue bootstrap: %d %s", installResp.Code, installResp.Body.String())
	}
	var issued struct {
		Data struct {
			BootstrapID string `json:"bootstrap_id"`
			Command     string `json:"command"`
		} `json:"data"`
	}
	if err := json.Unmarshal(installResp.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	parts := strings.Fields(issued.Data.Command)
	if len(parts) == 0 {
		t.Fatal("missing install command")
	}
	token := strings.Trim(issued.Data.Command[strings.LastIndex(issued.Data.Command, "--token ")+len("--token "):], "'")
	if token == "" || !strings.HasPrefix(token, "agt_boot_") {
		t.Fatalf("unexpected token in command %q", issued.Data.Command)
	}

	exchange := func() *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{
			"token": token, "hostname": "line-01", "os": "linux", "arch": "amd64",
			"xray_grpc_addr": "127.0.0.1:8900",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/agent/bootstrap/exchange", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		r.ServeHTTP(resp, req)
		return resp
	}
	first := exchange()
	if first.Code != http.StatusOK {
		t.Fatalf("first exchange: %d %s", first.Code, first.Body.String())
	}
	var exchanged struct {
		Data struct {
			AgentID      string `json:"agent_id"`
			ControlToken string `json:"control_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &exchanged); err != nil {
		t.Fatal(err)
	}
	if exchanged.Data.AgentID != "ag_install_test" || exchanged.Data.ControlToken == "" {
		t.Fatalf("invalid exchange response: %+v", exchanged.Data)
	}
	second := exchange()
	if second.Code != http.StatusConflict || !strings.Contains(second.Body.String(), "TOKEN_CONSUMED") {
		t.Fatalf("expected one-time conflict, got %d %s", second.Code, second.Body.String())
	}
}
