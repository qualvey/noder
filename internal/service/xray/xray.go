package xray

import (
	"errors"
	"fmt"
	"log"
	"os"
	"strings"

	"noder/internal/config"
	"noder/internal/contract"
	"noder/internal/db"
	"noder/internal/jsonutil"
	"noder/internal/model"
)

const DefaultXrayTemplateJSON = `{"outbounds": []}`

func LoadXrayTemplate() (map[string]any, error) {
	var data []byte
	if content, ok := db.GetTemplateContentByTarget("xray"); ok {
		data = []byte(content)
	} else {
		var err error
		data, err = os.ReadFile(config.XrayTemplatePath)
		if err != nil || len(data) == 0 {
			var cfg map[string]any
			_ = jsonutil.Unmarshal([]byte(DefaultXrayTemplateJSON), &cfg)
			return cfg, nil
		}
	}
	var cfg map[string]any
	if err := jsonutil.Unmarshal(data, &cfg); err != nil {
		log.Printf("Failed to unmarshal xray template: %v", err)
		return nil, err
	}
	return cfg, nil
}

func BuildXrayEndpointOutbound(ep *model.Endpoint) (map[string]any, error) {
	if ep == nil || ep.Node == nil {
		return nil, errors.New("endpoint and node are required")
	}
	node := ep.Node
	if !strings.EqualFold(node.Protocol, "vless") {
		return nil, contract.NewBadRequest(fmt.Sprintf("Xray only supports vless, got '%s'", node.Protocol))
	}
	if node.ServerAddress == "" || node.ServerPort <= 0 {
		return nil, contract.NewBadRequest("Xray VLESS outbound requires server address and port")
	}
	if ep.UUID == "" {
		return nil, contract.NewBadRequest("Xray VLESS outbound requires user UUID")
	}
	tag := ep.Tag
	if tag == "" {
		tag = node.Tag
		if tag == "" {
			tag = node.NodeName
		}
	}
	if tag == "" {
		return nil, contract.NewBadRequest("Xray VLESS outbound requires node tag")
	}

	transportType := contract.NormalizeTransportType(node.TransportType)
	if transportType == "xhttp" {
		if node.Security != "tls" {
			return nil, contract.NewBadRequest("Xray xhttp outbound requires TLS security and does not support Reality")
		}
		if node.SNI == nil || *node.SNI == "" {
			return nil, contract.NewBadRequest("Xray xhttp outbound requires reverse-proxy SNI")
		}
		flow := ""
		if node.Flow != nil {
			flow = *node.Flow
		}
		path := "/"
		if node.Path != nil && *node.Path != "" {
			path = *node.Path
		}
		return map[string]any{
			"tag":      tag,
			"protocol": "vless",
			"settings": map[string]any{
				"vnext": []any{map[string]any{
					"address": node.ServerAddress,
					"port":    node.ServerPort,
					"users": []any{map[string]any{
						"id":         ep.UUID,
						"encryption": "none",
						"flow":       flow,
					}},
				}},
			},
			"streamSettings": map[string]any{
				"network":  "xhttp",
				"security": "tls",
				"sockopt": map[string]any{
					"mark": 1024,
				},
				"tlsSettings": map[string]any{
					"serverName":    *node.SNI,
					"allowInsecure": false,
				},
				"xhttpSettings": map[string]any{
					"path": path,
					"mode": "auto",
					"extra": map[string]any{
						"xPaddingBytes": "100-1000",
					},
				},
			},
		}, nil
	}

	if node.Security != "reality" && node.Security != "tls" {
		return nil, contract.NewBadRequest("Xray VLESS outbound requires TLS or Reality security")
	}

	settings := map[string]any{
		"address":    node.ServerAddress,
		"port":       node.ServerPort,
		"id":         ep.UUID,
		"encryption": "none",
	}
	if node.Flow != nil && *node.Flow != "" {
		settings["flow"] = *node.Flow
	}

	if node.Security == "tls" {
		stream := map[string]any{
			"method":   "raw",
			"security": "tls",
			"tlsSettings": map[string]any{
				"allowInsecure": false,
			},
		}
		if node.SNI != nil && *node.SNI != "" {
			stream["tlsSettings"].(map[string]any)["serverName"] = *node.SNI
		}
		return map[string]any{
			"protocol":       "vless",
			"tag":            tag,
			"settings":       settings,
			"streamSettings": stream,
		}, nil
	}

	if node.SNI == nil || *node.SNI == "" || node.PublicKey == nil || *node.PublicKey == "" ||
		node.ShortID == nil || *node.ShortID == "" || node.Fingerprint == nil || *node.Fingerprint == "" {
		return nil, contract.NewBadRequest("Xray VLESS Reality outbound requires sni, public_key, short_id and fingerprint")
	}

	return map[string]any{
		"protocol": "vless",
		"tag":      tag,
		"settings": settings,
		"streamSettings": map[string]any{
			"method":   "raw",
			"security": "reality",
			"realitySettings": map[string]any{
				"serverName":  *node.SNI,
				"fingerprint": *node.Fingerprint,
				"password":    *node.PublicKey,
				"shortId":     *node.ShortID,
			},
		},
	}, nil
}

func BuildXrayOutbound(node *model.Node, user *model.User) (map[string]any, error) {
	tag := node.Tag
	if tag == "" {
		tag = node.NodeName
	}
	userUUID := user.Token
	if user.UUID != nil && *user.UUID != "" {
		userUUID = *user.UUID
	}
	return BuildXrayEndpointOutbound(&model.Endpoint{
		Node: node,
		Tag:  tag,
		UUID: userUUID,
	})
}

func GenerateXrayConfigFromTemplate(cfg map[string]any, endpoints []*model.Endpoint, user *model.User) (map[string]any, error) {
	seenTags := make(map[string]bool)
	var templateOutbounds []any
	if raw, ok := cfg["outbounds"].([]any); ok {
		templateOutbounds = append(templateOutbounds, raw...)
		for _, rawOutbound := range raw {
			if outbound, ok := rawOutbound.(map[string]any); ok {
				if tag, ok := outbound["tag"].(string); ok && tag != "" {
					seenTags[tag] = true
				}
			}
		}
	}

	var generatedOutbounds []any
	for _, ep := range endpoints {
		if !ep.IsActive || ep.Node == nil || !ep.Node.IsActive || !strings.EqualFold(ep.Node.Protocol, "vless") {
			continue
		}
		outbound, err := BuildXrayEndpointOutbound(ep)
		if err != nil {
			return nil, err
		}
		tag := outbound["tag"].(string)
		if seenTags[tag] {
			return nil, contract.NewBadRequest(fmt.Sprintf("duplicate Xray outbound tag: %s", tag))
		}
		seenTags[tag] = true
		generatedOutbounds = append(generatedOutbounds, outbound)
	}

	// Render user nodes at the front, preserving project priority order (as passed in).
	outbounds := make([]any, 0, len(generatedOutbounds)+len(templateOutbounds))
	outbounds = append(outbounds, generatedOutbounds...)
	outbounds = append(outbounds, templateOutbounds...)
	cfg["outbounds"] = outbounds

	if len(generatedOutbounds) > 0 {
		if first, ok := generatedOutbounds[0].(map[string]any); ok {
			if tag, ok := first["tag"].(string); ok && tag != "" {
				reconcileXrayRoutingRules(cfg, tag)
			}
		}
	}

	return cfg, nil
}

func collectValidOutboundTags(cfg map[string]any) map[string]bool {
	validTags := make(map[string]bool)
	outbounds, ok := cfg["outbounds"].([]any)
	if !ok {
		return validTags
	}
	for _, raw := range outbounds {
		if outbound, ok := raw.(map[string]any); ok {
			if tag, ok := outbound["tag"].(string); ok {
				trimmed := strings.TrimSpace(tag)
				if trimmed != "" {
					validTags[trimmed] = true
				}
			}
		}
	}
	return validTags
}

func reconcileXrayRoutingRules(cfg map[string]any, primaryOutboundTag string) {
	if primaryOutboundTag == "" {
		return
	}
	routing, ok := cfg["routing"].(map[string]any)
	if !ok {
		return
	}
	rules, ok := routing["rules"].([]any)
	if !ok {
		return
	}

	validTags := collectValidOutboundTags(cfg)

	for _, raw := range rules {
		rule, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		// 1. dns-proxy queries must be routed through the primary proxy node
		if xrayRuleHasInboundTag(rule, "dns-proxy") {
			rule["outboundTag"] = primaryOutboundTag
			delete(rule, "balancerTag")
			continue
		}

		// Balancer rules route traffic via balancerTag rather than outboundTag
		if _, hasBalancer := rule["balancerTag"]; hasBalancer {
			continue
		}

		// 2. Rules pointing to invalid/placeholder tags (e.g. "usp", "proxy") are rewritten to primary node
		if rawTag, exists := rule["outboundTag"]; exists {
			curTag, _ := rawTag.(string)
			if !validTags[strings.TrimSpace(curTag)] {
				rule["outboundTag"] = primaryOutboundTag
			}
		}
	}
}

func xrayRuleHasInboundTag(rule map[string]any, want string) bool {
	switch v := rule["inboundTag"].(type) {
	case string:
		return strings.TrimSpace(v) == want
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) == want {
				return true
			}
		}
	case []string:
		for _, s := range v {
			if strings.TrimSpace(s) == want {
				return true
			}
		}
	}
	return false
}

func GenerateXrayConfigFromEndpoints(endpoints []*model.Endpoint, user *model.User) (map[string]any, error) {
	cfg, err := LoadXrayTemplate()
	if err != nil {
		return nil, err
	}
	return GenerateXrayConfigFromTemplate(cfg, endpoints, user)
}

func GenerateXrayConfig(nodes []*model.Node, user *model.User) (map[string]any, error) {
	var endpoints []*model.Endpoint
	userUUID := user.Token
	if user.UUID != nil && *user.UUID != "" {
		userUUID = *user.UUID
	}
	for i, n := range nodes {
		tag := n.Tag
		if tag == "" {
			tag = n.NodeName
		}
		endpoints = append(endpoints, &model.Endpoint{
			Node:      n,
			Tag:       tag,
			UUID:      userUUID,
			IsActive:  n.IsActive,
			SortOrder: i,
		})
	}
	return GenerateXrayConfigFromEndpoints(endpoints, user)
}
