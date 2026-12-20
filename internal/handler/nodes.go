package handler

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"noder/internal/contract"
	"noder/internal/db"
	"noder/internal/model"
)

func RegisterNodeRoutes(r chi.Router) {
	r.Route("/api/nodes", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Post("/", CreateNode)
		r.Get("/", ListNodes)
		r.Get("/{id}", GetNode)
		r.Put("/{id}", UpdateNode)
		r.Delete("/{id}", DeleteNode)
	})
}

func CreateNode(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	proto, _ := body["protocol"].(string)
	if proto == "" {
		proto = "vless"
		body["protocol"] = proto
	}
	tag, _ := body["tag"].(string)
	nodeName, _ := body["node_name"].(string)
	if nodeName == "" && tag != "" {
		body["node_name"] = tag
	}
	if proto == "tuic" {
		body["security"] = "tls"
		delete(body, "transport_type")
		delete(body, "path")
		delete(body, "public_key")
		delete(body, "short_id")
		delete(body, "fingerprint")
		delete(body, "flow")
		if _, ok := body["congestion_control"]; !ok {
			body["congestion_control"] = "bbr"
		}
	} else if proto == "socks5" {
		delete(body, "congestion_control")
		delete(body, "transport_type")
		delete(body, "path")
		delete(body, "public_key")
		delete(body, "short_id")
		delete(body, "fingerprint")
		delete(body, "flow")
		delete(body, "security")
	} else {
		delete(body, "congestion_control")
		transport, _ := body["transport_type"].(string)
		body["transport_type"] = contract.NormalizeTransportType(transport)
		if _, ok := body["security"]; !ok {
			body["security"] = "tls"
		}
		if fp, _ := body["fingerprint"].(string); fp == "" {
			body["fingerprint"] = "chrome"
		}
		if _, ok := body["flow"]; !ok {
			if contract.NormalizeTransportType(transport) == "xhttp" {
				body["flow"] = ""
			} else {
				body["flow"] = "xtls-rprx-vision"
			}
		}
	}
	if _, ok := body["is_active"]; !ok {
		body["is_active"] = true
	}
	if _, ok := body["network_mode"]; !ok {
		body["network_mode"] = "direct"
	}
	// verification_status: agentless or socks goes verified, otherwise pending verification intent
	isAgentlessVal := false
	if v, ok := body["is_agentless"].(bool); ok {
		isAgentlessVal = v
	}
	if _, ok := body["verification_status"]; !ok {
		if isAgentlessVal || proto == "socks5" {
			body["verification_status"] = "verified"
		} else {
			body["verification_status"] = "pending"
		}
	}

	if err := contract.ValidateNodeContract(body, proto, true); err != nil {
		HandleAPIError(w, err)
		return
	}

	// v3.0 端点业务编码：提供时必须全局唯一；未提供时落库后自动生成 ep-<id>。
	if code, _ := body["endpoint_code"].(string); strings.TrimSpace(code) != "" {
		code = strings.TrimSpace(code)
		if len(code) > 64 {
			RespondError(w, http.StatusBadRequest, "endpoint_code 最长 64 字符")
			return
		}
		body["endpoint_code"] = code
		exists, _ := db.DB.NewSelect().Model((*model.Endpoint)(nil)).Where("endpoint_code = ?", code).Exists(r.Context())
		if exists {
			RespondError(w, http.StatusBadRequest, fmt.Sprintf("endpoint_code '%s' 已被使用", code))
			return
		}
	}

	nodeData, _ := json.Marshal(body)
	var node model.Endpoint
	_ = json.Unmarshal(nodeData, &node)

	if _, err := db.DB.NewInsert().Model(&node).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if node.EndpointCode == nil || strings.TrimSpace(*node.EndpointCode) == "" {
		gen := fmt.Sprintf("ep-%d", node.ID)
		_, _ = db.DB.NewUpdate().Model((*model.Endpoint)(nil)).Set("endpoint_code = ?", gen).Where("id = ?", node.ID).Exec(r.Context())
		node.EndpointCode = &gen
	}

	RespondJSON(w, http.StatusOK, node)
}

func ListNodes(w http.ResponseWriter, r *http.Request) {
	var nodes []*model.Endpoint
	err := db.DB.NewSelect().
		Model(&nodes).
		OrderExpr("sort_order ASC, id ASC").
		Scan(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if nodes == nil {
		nodes = []*model.Endpoint{}
	}
	RespondJSON(w, http.StatusOK, nodes)
}

func GetNode(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}

	var node model.Endpoint
	err = db.DB.NewSelect().Model(&node).Where("id = ?", id).Scan(r.Context())
	if err != nil {
		RespondError(w, http.StatusNotFound, "Node not found")
		return
	}

	RespondJSON(w, http.StatusOK, node)
}

func UpdateNode(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}

	var existing model.Endpoint
	if err := db.DB.NewSelect().Model(&existing).Where("id = ?", id).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusNotFound, "Node not found")
		return
	}

	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	existingBytes, _ := json.Marshal(existing)
	var merged map[string]any
	_ = json.Unmarshal(existingBytes, &merged)
	maps.Copy(merged, body)

	tag, _ := merged["tag"].(string)
	nodeName, _ := merged["node_name"].(string)
	if nodeName == "" && tag != "" {
		merged["node_name"] = tag
	}

	proto, _ := merged["protocol"].(string)
	if proto == "" {
		proto = existing.Protocol
	}

	if proto == "tuic" {
		merged["security"] = "tls"
		merged["transport_type"] = ""
		merged["path"] = nil
		merged["public_key"] = nil
		merged["short_id"] = nil
		merged["fingerprint"] = nil
		merged["flow"] = nil
	} else if proto == "socks5" {
		merged["congestion_control"] = nil
		merged["transport_type"] = ""
		merged["path"] = nil
		merged["public_key"] = nil
		merged["short_id"] = nil
		merged["fingerprint"] = nil
		merged["flow"] = nil
		merged["security"] = ""
	} else {
		merged["congestion_control"] = nil
		t, _ := merged["transport_type"].(string)
		merged["transport_type"] = contract.NormalizeTransportType(t)
	}

	if err := contract.ValidateNodeContract(merged, proto, true); err != nil {
		HandleAPIError(w, err)
		return
	}

	// v3.0 端点业务编码：修改时必须全局唯一（排除自身）。
	if rawCode, ok := merged["endpoint_code"]; ok && rawCode != nil {
		if code, isStr := rawCode.(string); isStr && strings.TrimSpace(code) != "" {
			code = strings.TrimSpace(code)
			if len(code) > 64 {
				RespondError(w, http.StatusBadRequest, "endpoint_code 最长 64 字符")
				return
			}
			merged["endpoint_code"] = code
			exists, _ := db.DB.NewSelect().Model((*model.Endpoint)(nil)).Where("endpoint_code = ? AND id != ?", code, id).Exists(r.Context())
			if exists {
				RespondError(w, http.StatusBadRequest, fmt.Sprintf("endpoint_code '%s' 已被使用", code))
				return
			}
		} else {
			merged["endpoint_code"] = nil
		}
	}

	mergedBytes, _ := json.Marshal(merged)
	_ = json.Unmarshal(mergedBytes, &existing)
	existing.ID = id

	if existing.EndpointCode == nil || strings.TrimSpace(*existing.EndpointCode) == "" {
		gen := fmt.Sprintf("ep-%d", id)
		merged["endpoint_code"] = gen
		mergedBytes, _ = json.Marshal(merged)
		_ = json.Unmarshal(mergedBytes, &existing)
		existing.ID = id
	}

	if _, err := db.DB.NewUpdate().Model(&existing).Where("id = ?", id).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	RespondJSON(w, http.StatusOK, existing)
}

func DeleteNode(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid node ID")
		return
	}

	tx, err := db.DB.BeginTx(r.Context(), nil)
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = tx.Rollback() }()

	// Delete dependent control-plane and grant records before the endpoint.
	if _, err := tx.NewDelete().Model((*model.AccessGrant)(nil)).Where("endpoint_id = ?", id).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := tx.NewDelete().Model((*model.EndpointAgentBinding)(nil)).Where("endpoint_id = ?", id).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := tx.NewDelete().Model((*model.CredentialDeployment)(nil)).Where("endpoint_id = ?", id).Exec(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	res, err := tx.NewDelete().Model((*model.Endpoint)(nil)).Where("id = ?", id).Exec(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	rows, _ := res.RowsAffected()
	if rows == 0 {
		RespondError(w, http.StatusNotFound, "Node not found")
		return
	}

	if err := tx.Commit(); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	RespondJSON(w, http.StatusOK, map[string]string{
		"message": fmt.Sprintf("Node %d deleted successfully", id),
	})
}
