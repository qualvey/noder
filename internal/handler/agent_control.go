package handler

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"noder/internal/db"
	"noder/internal/model"
)

var allowedInboundProtocols = map[string]bool{
	"vless": true, "vmess": true, "trojan": true, "shadowsocks": true,
}

var allowedOutboundProtocols = map[string]bool{
	"vless": true, "vmess": true, "trojan": true, "shadowsocks": true,
	"socks": true, "http": true, "freedom": true, "blackhole": true,
}

// routing 中允许引用但未在 outbounds 里显式声明的内置出口标签。
var builtinOutboundTags = map[string]bool{
	"direct": true, "freedom": true, "blackhole": true, "api": true, "dns": true,
}

var allowedXrayActions = map[string]bool{
	"start_xray": true, "stop_xray": true, "restart_xray": true,
	"upgrade_xray": true, "fetch_logs": true,
}

// agentConfigStatus 派生配置生效态：error > synced > pending。
// 期望版本与已应用版本相等即 synced；last_config_error 非空且未追平期望版本为 error。
func agentConfigStatus(a *model.AgentNode) string {
	if a == nil {
		return "pending"
	}
	desired := strings.TrimSpace(a.ConfigRevision)
	if desired == "" {
		desired = "0"
	}
	applied := strings.TrimSpace(a.AppliedConfigRevision)
	if applied == "" {
		applied = "0"
	}
	if strings.TrimSpace(a.LastConfigError) != "" && applied != desired {
		return "error"
	}
	if applied == desired {
		return "synced"
	}
	return "pending"
}

// validateTopology 校验待下发的全量 Xray 拓扑（inbounds/outbounds/routing/dns/policy/log）。
// 只做结构校验（标签唯一、端口、路由引用存在性）；更深的合法性由 agent 侧 xray run -test 兜底。
func validateTopology(raw json.RawMessage) error {
	var topo struct {
		Inbounds  []map[string]any `json:"inbounds"`
		Outbounds []map[string]any `json:"outbounds"`
		Routing   map[string]any   `json:"routing"`
		DNS       json.RawMessage  `json:"dns"`
		Policy    json.RawMessage  `json:"policy"`
		Log       json.RawMessage  `json:"log"`
	}
	if err := json.Unmarshal(raw, &topo); err != nil {
		return fmt.Errorf("invalid topology object: %v", err)
	}
	for name, sec := range map[string]json.RawMessage{"dns": topo.DNS, "policy": topo.Policy, "log": topo.Log} {
		if len(sec) == 0 || string(sec) == "null" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal(sec, &obj); err != nil {
			return fmt.Errorf("%s must be an object", name)
		}
	}
	inTags := map[string]bool{}
	ports := map[int]bool{}
	for _, in := range topo.Inbounds {
		tag, _ := in["tag"].(string)
		tag = strings.TrimSpace(tag)
		if tag == "" {
			return fmt.Errorf("every inbound must have a non-empty tag")
		}
		if strings.EqualFold(tag, "api") {
			return fmt.Errorf("inbound tag %q is reserved for the agent api inbound", tag)
		}
		if inTags[tag] {
			return fmt.Errorf("duplicate inbound tag: %s", tag)
		}
		inTags[tag] = true
		proto, _ := in["protocol"].(string)
		proto = strings.ToLower(strings.TrimSpace(proto))
		if !allowedInboundProtocols[proto] {
			return fmt.Errorf("unsupported inbound protocol (allowed: vless, vmess, trojan, shadowsocks): %s", proto)
		}
		if pv, ok := in["port"]; ok && pv != nil {
			port := 0
			switch v := pv.(type) {
			case float64:
				port = int(v)
			case string:
				port, _ = strconv.Atoi(v)
			default:
				return fmt.Errorf("inbound %s: port must be a number", tag)
			}
			if port < 1 || port > 65535 {
				return fmt.Errorf("inbound %s: port out of range: %d", tag, port)
			}
			if ports[port] {
				return fmt.Errorf("duplicate inbound port: %d", port)
			}
			ports[port] = true
		}
	}
	outTags := map[string]bool{}
	for _, out := range topo.Outbounds {
		tag, _ := out["tag"].(string)
		tag = strings.TrimSpace(tag)
		if tag == "" {
			return fmt.Errorf("every outbound must have a non-empty tag")
		}
		if outTags[tag] {
			return fmt.Errorf("duplicate outbound tag: %s", tag)
		}
		outTags[tag] = true
		proto, _ := out["protocol"].(string)
		proto = strings.ToLower(strings.TrimSpace(proto))
		if !allowedOutboundProtocols[proto] {
			return fmt.Errorf("unsupported outbound protocol (allowed: vless, vmess, trojan, shadowsocks, socks, http, freedom, blackhole): %s", proto)
		}
	}
	if topo.Routing != nil {
		rulesRaw, _ := json.Marshal(topo.Routing["rules"])
		var rules []map[string]any
		if len(topo.Routing) > 0 && topo.Routing["rules"] != nil {
			if err := json.Unmarshal(rulesRaw, &rules); err != nil {
				return fmt.Errorf("routing.rules must be an array")
			}
		}
		for i, rule := range rules {
			if ot, ok := rule["outboundTag"].(string); ok && strings.TrimSpace(ot) != "" {
				ot = strings.TrimSpace(ot)
				if !outTags[ot] && !builtinOutboundTags[strings.ToLower(ot)] {
					return fmt.Errorf("routing rule %d references unknown outboundTag %q", i, ot)
				}
			}
			if iv, ok := rule["inboundTag"]; ok && iv != nil {
				var tags []string
				switch v := iv.(type) {
				case []any:
					for _, e := range v {
						if s, ok := e.(string); ok {
							tags = append(tags, s)
						}
					}
				case string:
					tags = append(tags, v)
				}
				for _, t := range tags {
					t = strings.TrimSpace(t)
					if t != "" && !inTags[t] && !strings.EqualFold(t, "api") {
						return fmt.Errorf("routing rule %d references unknown inboundTag %q", i, t)
					}
				}
			}
		}
	}
	return nil
}

// UpdateAgentTopology handles PUT /api/agents/{id}/topology.
// Validates the full Xray topology, bumps config_revision; the agent pulls
// the new revision on its next heartbeat/config fetch and reports apply result.
func UpdateAgentTopology(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	var agent model.AgentNode
	if err := db.DB.NewSelect().Model(&agent).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil || len(raw) == 0 || !json.Valid(raw) {
		RespondError(w, http.StatusBadRequest, "invalid topology JSON")
		return
	}
	if err := validateTopology(raw); err != nil {
		RespondError(w, http.StatusBadRequest, err.Error())
		return
	}
	prev, _ := strconv.ParseInt(strings.TrimSpace(agent.ConfigRevision), 10, 64)
	nextRev := time.Now().UTC().UnixMilli()
	if nextRev <= prev {
		nextRev = prev + 1
	}
	now := time.Now().UTC()
	if _, err := db.DB.NewUpdate().Model((*model.AgentNode)(nil)).
		Set("topology_config = ?", string(raw)).
		Set("config_revision = ?", strconv.FormatInt(nextRev, 10)).
		Set("last_config_error = ?", "").
		Set("updated_at = ?", now).
		Where("id = ?", agent.ID).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"id":                      agent.ID,
			"config_revision":         strconv.FormatInt(nextRev, 10),
			"applied_config_revision": agent.AppliedConfigRevision,
			"config_status":           agentConfigStatus(&model.AgentNode{ConfigRevision: strconv.FormatInt(nextRev, 10), AppliedConfigRevision: agent.AppliedConfigRevision}),
			"topology_config":         string(raw),
		},
	})
}

// QueueAgentXrayAction handles POST /api/agents/{id}/xray/action.
// The command is delivered to the agent via its next heartbeat response.
func QueueAgentXrayAction(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	var agent model.AgentNode
	if err := db.DB.NewSelect().Model(&agent).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}
	var req struct {
		Action  string          `json:"action"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Action = strings.TrimSpace(req.Action)
	if !allowedXrayActions[req.Action] {
		RespondError(w, http.StatusBadRequest, "unsupported xray action: "+req.Action)
		return
	}
	payloadStr := "{}"
	if len(req.Payload) > 0 && json.Valid(req.Payload) {
		payloadStr = string(req.Payload)
	}
	cmd := &model.AgentCommand{
		ID:          "cmd_" + uuid.NewString(),
		AgentNodeID: agent.ID,
		Action:      req.Action,
		Payload:     payloadStr,
		Status:      "pending",
		CreatedAt:   time.Now().UTC(),
	}
	if _, err := db.DB.NewInsert().Model(cmd).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success", "data": cmd})
}

// ListAgentCommands handles GET /api/agents/{id}/commands.
func ListAgentCommands(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	exists, _ := db.DB.NewSelect().Model((*model.AgentNode)(nil)).Where("id = ?", id).Exists(r.Context())
	if !exists {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}
	limit := 50
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 200 {
		limit = v
	}
	var cmds []model.AgentCommand
	_ = db.DB.NewSelect().Model(&cmds).
		Where("agent_node_id = ?", id).
		OrderExpr("created_at DESC").
		Limit(limit).
		Scan(r.Context())
	if cmds == nil {
		cmds = []model.AgentCommand{}
	}
	RespondJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "success", "data": cmds})
}

// GenerateRealityKeypair handles POST /api/agents/tools/reality-keypair.
func GenerateRealityKeypair(w http.ResponseWriter, r *http.Request) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		RespondError(w, http.StatusInternalServerError, "failed to generate keypair")
		return
	}
	shortRaw := make([]byte, 4)
	_, _ = rand.Read(shortRaw)
	shortRaw2 := make([]byte, 8)
	_, _ = rand.Read(shortRaw2)
	RespondJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"private_key": base64.RawURLEncoding.EncodeToString(priv.Bytes()),
			"public_key":  base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
			"short_ids":   []string{hex.EncodeToString(shortRaw), hex.EncodeToString(shortRaw2)},
		},
	})
}

// BindInboundToEndpoint handles POST /api/agents/{id}/inbounds/{tag}/bind-endpoint.
// Binds an existing endpoint or creates a new Endpoint from the inbound in the
// agent topology and links it via endpoint_agent_bindings (verified active).
func BindInboundToEndpoint(w http.ResponseWriter, r *http.Request) {
	agentID := strings.TrimSpace(chi.URLParam(r, "id"))
	inboundTag := strings.TrimSpace(chi.URLParam(r, "tag"))
	var agent model.AgentNode
	if err := db.DB.NewSelect().Model(&agent).Where("id = ?", agentID).Scan(r.Context()); err != nil {
		RespondJSON(w, http.StatusNotFound, map[string]any{"code": 40402, "error": "AGENT_NOT_FOUND", "message": "agent not found"})
		return
	}
	var req struct {
		EndpointID    int64  `json:"endpoint_id"`
		NodeName      string `json:"node_name"`
		ServerAddress string `json:"server_address"`
		PublicKey     string `json:"public_key"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	type inboundSpec struct {
		Tag            string         `json:"tag"`
		Protocol       string         `json:"protocol"`
		Port           int            `json:"port"`
		Network        string         `json:"network"`
		Security       string         `json:"security"`
		ServerNames    []string       `json:"server_names"`
		ShortIDs       []string       `json:"short_ids"`
		StreamSettings map[string]any `json:"streamSettings"`
	}
	var topo struct {
		Inbounds []inboundSpec `json:"inbounds"`
	}
	_ = json.Unmarshal([]byte(agent.TopologyConfig), &topo)
	var matched *inboundSpec
	for i := range topo.Inbounds {
		if topo.Inbounds[i].Tag == inboundTag {
			matched = &topo.Inbounds[i]
			break
		}
	}
	if matched == nil && req.EndpointID <= 0 {
		RespondError(w, http.StatusNotFound, "inbound tag not found in agent topology")
		return
	}
	now := time.Now().UTC()
	endpointID := req.EndpointID
	if endpointID <= 0 {
		addr := strings.TrimSpace(req.ServerAddress)
		if addr == "" {
			addr = strings.TrimSpace(agent.PublicIP)
		}
		if addr == "" {
			addr = "127.0.0.1"
		}
		nodeName := strings.TrimSpace(req.NodeName)
		if nodeName == "" {
			nodeName = agent.Name + "-" + inboundTag
		}
		proto := strings.ToLower(strings.TrimSpace(matched.Protocol))
		if proto == "" {
			proto = "vless"
		}
		netType := strings.TrimSpace(matched.Network)
		secType := strings.TrimSpace(matched.Security)
		sni := ""
		flow := ""
		shortID := ""
		stream := matched.StreamSettings
		if netType == "" {
			if v, ok := stream["network"].(string); ok {
				netType = v
			}
		}
		if secType == "" {
			if v, ok := stream["security"].(string); ok {
				secType = v
			}
		}
		if rs, ok := stream["realitySettings"].(map[string]any); ok {
			if sns, ok := rs["serverNames"].([]any); ok && len(sns) > 0 {
				sni, _ = sns[0].(string)
			}
			if sids, ok := rs["shortIds"].([]any); ok && len(sids) > 0 {
				shortID, _ = sids[0].(string)
			}
			if proto == "vless" {
				flow = "xtls-rprx-vision"
			}
		} else if ts, ok := stream["tlsSettings"].(map[string]any); ok {
			sni, _ = ts["serverName"].(string)
		}
		if sni == "" && len(matched.ServerNames) > 0 {
			sni = matched.ServerNames[0]
		}
		if shortID == "" && len(matched.ShortIDs) > 0 {
			shortID = matched.ShortIDs[0]
		}
		if netType == "" {
			netType = "tcp"
		}
		if secType == "" {
			secType = "none"
		}
		strPtr := func(v string) *string {
			v = strings.TrimSpace(v)
			if v == "" {
				return nil
			}
			return &v
		}
		port := matched.Port
		if port <= 0 {
			port = 443
		}
		ep := &model.Endpoint{
			Tag:                inboundTag,
			InboundTag:         strPtr(inboundTag),
			NodeName:           nodeName,
			Protocol:           proto,
			ServerAddress:      addr,
			ServerPort:         port,
			TransportType:      netType,
			Security:           secType,
			SNI:                strPtr(sni),
			Flow:               strPtr(flow),
			PublicKey:          strPtr(req.PublicKey),
			ShortID:            strPtr(shortID),
			IsActive:           true,
			Status:             "active",
			NetworkMode:        "direct",
			VerificationStatus: model.EndpointVerificationVerified,
		}
		if _, err := db.DB.NewInsert().Model(ep).Exec(r.Context()); err != nil {
			RespondError(w, http.StatusInternalServerError, "failed to create endpoint: "+err.Error())
			return
		}
		endpointID = ep.ID
	}
	binding := &model.EndpointAgentBinding{
		EndpointID:         endpointID,
		AgentNodeID:        agent.ID,
		Status:             "active",
		VerificationStatus: model.VerificationStatusActive,
		VerifiedAt:         &now,
		VerifiedBy:         &agent.ID,
		CreatedAt:          now,
	}
	if _, err := db.DB.NewInsert().Model(binding).
		On("CONFLICT (endpoint_id, agent_node_id) DO UPDATE").
		Set("status = ?", "active").
		Set("verification_status = ?", model.VerificationStatusActive).
		Set("verified_at = ?", now).
		Set("verified_by = ?", agent.ID).
		Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, "failed to bind endpoint: "+err.Error())
		return
	}
	RespondJSON(w, http.StatusOK, map[string]any{
		"code":    0,
		"message": "success",
		"data": map[string]any{
			"endpoint_id":   endpointID,
			"agent_node_id": agent.ID,
			"inbound_tag":   inboundTag,
		},
	})
}
