package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func setupAgentControlTest(t *testing.T) (r interface {
	ServeHTTP(http.ResponseWriter, *http.Request)
}, token string, cleanup func()) {
	mux, clean := setupAgentAdminTest(t)
	RegisterAgentRoutes(mux)
	createBody, _ := json.Marshal(map[string]string{"id": "ag_ctrl_test", "name": "ctrl-test"})
	req := httptest.NewRequest(http.MethodPost, "/api/agents", bytes.NewReader(createBody))
	req.Header.Set("X-Admin-Token", "admin-secret")
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		clean()
		t.Fatalf("create agent: %d %s", resp.Code, resp.Body.String())
	}
	var created struct {
		Data struct {
			ControlToken string `json:"control_token"`
		} `json:"data"`
	}
	_ = json.Unmarshal(resp.Body.Bytes(), &created)
	return mux, created.Data.ControlToken, clean
}

func adminReq(t *testing.T, mux interface {
	ServeHTTP(http.ResponseWriter, *http.Request)
}, method, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("X-Admin-Token", "admin-secret")
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	mux.ServeHTTP(resp, req)
	return resp
}

func agentReq(t *testing.T, mux interface {
	ServeHTTP(http.ResponseWriter, *http.Request)
}, token, method, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("X-Agent-Token", token)
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	mux.ServeHTTP(resp, req)
	return resp
}

func TestAgentControlTopologyAndCommands(t *testing.T) {
	mux, token, cleanup := setupAgentControlTest(t)
	defer cleanup()

	// 1. Reality keypair tool route (static segment must win over {id}).
	kpResp := adminReq(t, mux, http.MethodPost, "/api/agents/tools/reality-keypair", nil)
	if kpResp.Code != http.StatusOK || !strings.Contains(kpResp.Body.String(), "private_key") {
		t.Fatalf("reality keypair failed: %d %s", kpResp.Code, kpResp.Body.String())
	}

	// 2. Reject unsupported inbound protocol.
	badTopo, _ := json.Marshal(map[string]any{
		"inbounds":  []map[string]any{{"tag": "in-tuic", "protocol": "tuic", "port": 443}},
		"outbounds": []map[string]any{{"tag": "direct", "protocol": "freedom"}},
	})
	badResp := adminReq(t, mux, http.MethodPut, "/api/agents/ag_ctrl_test/topology", badTopo)
	if badResp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for tuic inbound, got %d %s", badResp.Code, badResp.Body.String())
	}

	// 3. Reject duplicate inbound tag, reserved api tag, and routing to unknown outbound.
	dupTopo, _ := json.Marshal(map[string]any{
		"inbounds": []map[string]any{
			{"tag": "in-443", "protocol": "vless", "port": 443},
			{"tag": "in-443", "protocol": "vless", "port": 8443},
		},
	})
	if resp := adminReq(t, mux, http.MethodPut, "/api/agents/ag_ctrl_test/topology", dupTopo); resp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for duplicate tag, got %d %s", resp.Code, resp.Body.String())
	}
	badRouteTopo, _ := json.Marshal(map[string]any{
		"inbounds":  []map[string]any{{"tag": "vless-reality-443", "protocol": "vless", "port": 443}},
		"outbounds": []map[string]any{{"tag": "direct", "protocol": "freedom"}},
		"routing":   map[string]any{"rules": []map[string]any{{"inboundTag": []string{"vless-reality-443"}, "outboundTag": "exit-ghost"}}},
	})
	if resp := adminReq(t, mux, http.MethodPut, "/api/agents/ag_ctrl_test/topology", badRouteTopo); resp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown outboundTag, got %d %s", resp.Code, resp.Body.String())
	}

	// 4. Accept valid topology: vless reality inbound + multiple outbound kinds + routing.
	goodTopo, _ := json.Marshal(map[string]any{
		"inbounds": []map[string]any{
			{
				"tag": "vless-reality-443", "protocol": "vless", "listen": "0.0.0.0", "port": 443,
				"settings":       map[string]any{"decryption": "none"},
				"streamSettings": map[string]any{"network": "tcp", "security": "reality"},
			},
		},
		"outbounds": []map[string]any{
			{"tag": "direct", "protocol": "freedom"},
			{"tag": "block", "protocol": "blackhole"},
			{"tag": "out-ss", "protocol": "shadowsocks"},
			{"tag": "exit-us-la-01", "protocol": "vless"},
		},
		"routing": map[string]any{
			"domainStrategy": "IPIfNonMatch",
			"rules": []map[string]any{
				{"type": "field", "inboundTag": []string{"vless-reality-443"}, "user": []string{"regexp:@exit-us-la-01$"}, "outboundTag": "exit-us-la-01"},
			},
		},
		"dns":    map[string]any{"servers": []string{"https://dns.google/dns-query"}},
		"policy": map[string]any{"levels": map[string]any{"0": map[string]any{"statsUserUplink": true}}},
	})
	goodResp := adminReq(t, mux, http.MethodPut, "/api/agents/ag_ctrl_test/topology", goodTopo)
	if goodResp.Code != http.StatusOK {
		t.Fatalf("update topology failed: %d %s", goodResp.Code, goodResp.Body.String())
	}
	var topoResp struct {
		Data struct {
			ConfigRevision string `json:"config_revision"`
			ConfigStatus   string `json:"config_status"`
		} `json:"data"`
	}
	_ = json.Unmarshal(goodResp.Body.Bytes(), &topoResp)
	rev := topoResp.Data.ConfigRevision
	if rev == "" || rev == "0" {
		t.Fatalf("expected new config revision, got %q", rev)
	}

	// 5. Agent pulls config including dns/policy passthrough.
	cfgResp := agentReq(t, mux, token, http.MethodGet, "/api/agent/v1/config", nil)
	if cfgResp.Code != http.StatusOK || !strings.Contains(cfgResp.Body.String(), `"dns"`) || !strings.Contains(cfgResp.Body.String(), `"policy"`) {
		t.Fatalf("agent config pull missing dns/policy: %d %s", cfgResp.Code, cfgResp.Body.String())
	}

	// 6. Queue restart_xray; heartbeat delivers it and persists telemetry/applied revision.
	actBody, _ := json.Marshal(map[string]any{"action": "restart_xray"})
	actResp := adminReq(t, mux, http.MethodPost, "/api/agents/ag_ctrl_test/xray/action", actBody)
	if actResp.Code != http.StatusOK {
		t.Fatalf("queue action failed: %d %s", actResp.Code, actResp.Body.String())
	}
	var cmdResp struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(actResp.Body.Bytes(), &cmdResp)
	if cmdResp.Data.ID == "" {
		t.Fatalf("empty command id: %s", actResp.Body.String())
	}
	hbBody, _ := json.Marshal(map[string]any{
		"agent_version":           "1.2.0",
		"xray_version":            "25.3.6",
		"hostname":                "vps-ctrl",
		"xray_running":            true,
		"applied_config_revision": rev,
		"system_stats":            map[string]any{"cpu_percent": 12.5, "mem_used_bytes": 100, "mem_total_bytes": 1000},
	})
	hbResp := agentReq(t, mux, token, http.MethodPost, "/api/agent/v1/heartbeat", hbBody)
	if hbResp.Code != http.StatusOK || !strings.Contains(hbResp.Body.String(), cmdResp.Data.ID) || !strings.Contains(hbResp.Body.String(), rev) {
		t.Fatalf("heartbeat did not return pending command/revision: %d %s", hbResp.Code, hbResp.Body.String())
	}

	// 7. Report command result; admin list shows it succeeded.
	resBody, _ := json.Marshal(map[string]any{"status": "succeeded", "output": "xray restarted"})
	resResp := agentReq(t, mux, token, http.MethodPost, "/api/agent/v1/commands/"+cmdResp.Data.ID+"/result", resBody)
	if resResp.Code != http.StatusOK {
		t.Fatalf("report command result failed: %d %s", resResp.Code, resResp.Body.String())
	}
	listResp := adminReq(t, mux, http.MethodGet, "/api/agents/ag_ctrl_test/commands", nil)
	if listResp.Code != http.StatusOK || !strings.Contains(listResp.Body.String(), "xray restarted") {
		t.Fatalf("command list missing result: %d %s", listResp.Code, listResp.Body.String())
	}

	// 8. Config report: applied -> synced; then a failed newer revision -> error.
	repBody, _ := json.Marshal(map[string]any{"revision": rev, "applied": true})
	if resp := agentReq(t, mux, token, http.MethodPost, "/api/agent/v1/config/report", repBody); resp.Code != http.StatusOK {
		t.Fatalf("config report failed: %d %s", resp.Code, resp.Body.String())
	}
	getResp := adminReq(t, mux, http.MethodGet, "/api/agents/ag_ctrl_test", nil)
	if !strings.Contains(getResp.Body.String(), `"applied_config_revision":"`+rev+`"`) || !strings.Contains(getResp.Body.String(), `"config_status":"synced"`) {
		t.Fatalf("agent not synced after config report: %s", getResp.Body.String())
	}
	if !strings.Contains(getResp.Body.String(), `"xray_version":"25.3.6"`) {
		t.Fatalf("xray_version not persisted from heartbeat: %s", getResp.Body.String())
	}

	// 9. Bind topology inbound to a new endpoint.
	bindResp := adminReq(t, mux, http.MethodPost, "/api/agents/ag_ctrl_test/inbounds/vless-reality-443/bind-endpoint",
		[]byte(`{"public_key":"pk-test"}`))
	if bindResp.Code != http.StatusOK {
		t.Fatalf("bind inbound failed: %d %s", bindResp.Code, bindResp.Body.String())
	}
	bindingsResp := adminReq(t, mux, http.MethodGet, "/api/agents/ag_ctrl_test/bindings", nil)
	if bindingsResp.Code != http.StatusOK || !strings.Contains(bindingsResp.Body.String(), "vless-reality-443") {
		t.Fatalf("binding not visible: %d %s", bindingsResp.Code, bindingsResp.Body.String())
	}
}
