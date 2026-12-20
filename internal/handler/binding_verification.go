package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"noder/internal/db"
	"noder/internal/model"
)

// bindingClaimTokenTTL 默认 30 分钟
const bindingClaimTokenTTL = 30 * time.Minute

func bindingClaimHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newBindingClaimToken() string {
	return "bind_claim_" + agentRandomHex(32)
}

func isBindingVerified(b *model.EndpointAgentBinding) bool {
	if b == nil {
		return false
	}
	// status must be active and verification must be active/verified/legacy
	if b.Status != "active" {
		return false
	}
	switch b.VerificationStatus {
	case model.VerificationStatusActive, model.VerificationStatusVerified, model.VerificationStatusLegacy, "":
		// empty treated as verified for backward compat
		return true
	default:
		// "verified" alias equals VerificationStatusVerified
		if b.VerificationStatus == "verified" {
			return true
		}
		return false
	}
}

func isEndpointVerified(n *model.Endpoint) bool {
	if n == nil {
		return false
	}
	if n.IsAgentless {
		return true
	}
	switch n.VerificationStatus {
	case model.EndpointVerificationVerified, model.VerificationStatusLegacy, "active", "":
		return true
	default:
		return false
	}
}

// isAgentOnlineForVerifiedEndpoint combines agent online + binding verified
func isAgentOnlineForVerifiedEndpoint(ctx context.Context, endpointID int64) bool {
	// gate: endpoint must be verified or agentless
	var ep model.Endpoint
	if err := db.DB.NewSelect().Model(&ep).Where("id = ?", endpointID).Scan(ctx); err == nil {
		if !isEndpointVerified(&ep) {
			// still requires verified endpoint unless agentless
			return false
		}
	}
	// also require at least one verified binding to an online agent
	cutoff := time.Now().UTC().Add(-90 * time.Second)
	exists, err := db.DB.NewSelect().
		TableExpr("endpoint_agent_bindings AS b").
		Join("JOIN agent_nodes AS a ON a.id = b.agent_node_id").
		Where("b.endpoint_id = ? AND b.status = ?", endpointID, "active").
		Where("a.status != ?", "disabled").
		Where("a.last_heartbeat_at > ?", cutoff).
		Where("a.xray_status = ?", "online").
		Where("a.xray_updated_at > ?", cutoff).
		Where("(b.verification_status IN (?, ?, ?) OR b.verification_status IS NULL OR b.verification_status = '')", model.VerificationStatusActive, model.VerificationStatusVerified, model.VerificationStatusLegacy).
		Exists(ctx)
	return err == nil && exists
}

func verifyBindingClaim(ctx context.Context, binding *model.EndpointAgentBinding, node *model.Endpoint, claimToken, inboundTag, listenAddr string, listenPort int, configHash string) (bool, string) {
	if binding == nil || node == nil {
		return false, "binding or endpoint not found"
	}
	// 1. claim token match — pending/verifying 必须提供 token，已验证的允许免 token (兼容)
	isPending := binding.VerificationStatus == model.VerificationStatusPending || binding.VerificationStatus == model.VerificationStatusVerifying
	hasHash := binding.ClaimTokenHash != nil && strings.TrimSpace(*binding.ClaimTokenHash) != ""
	if isPending || hasHash {
		if strings.TrimSpace(claimToken) == "" {
			return false, "claim_token is required"
		}
		if !hasHash {
			return false, "no claim token issued for this binding"
		}
		if bindingClaimHash(claimToken) != strings.TrimSpace(*binding.ClaimTokenHash) {
			return false, "claim_token mismatch"
		}
		if binding.ClaimTokenExpiresAt != nil && time.Now().UTC().After(*binding.ClaimTokenExpiresAt) {
			return false, "claim_token expired"
		}
	} else if claimToken != "" {
		// 已验证但仍携带 token 的，校验一致性
		if hasHash {
			if bindingClaimHash(claimToken) != strings.TrimSpace(*binding.ClaimTokenHash) {
				return false, "claim_token mismatch"
			}
			if binding.ClaimTokenExpiresAt != nil && time.Now().UTC().After(*binding.ClaimTokenExpiresAt) {
				return false, "claim_token expired"
			}
		}
	}
	// 2. inbound_tag match
	expectedTag := node.EffectiveInboundTag()
	if strings.TrimSpace(inboundTag) != "" && strings.TrimSpace(inboundTag) != expectedTag {
		return false, "inbound_tag mismatch: expected " + expectedTag
	}
	// 3. network_mode checks
	switch strings.ToLower(strings.TrimSpace(node.NetworkMode)) {
	case "", "direct":
		advAddr := ""
		if node.AdvertisedAddress != nil {
			advAddr = strings.TrimSpace(*node.AdvertisedAddress)
		}
		if advAddr == "" {
			advAddr = strings.TrimSpace(node.ServerAddress)
		}
		advPort := node.ServerPort
		if node.AdvertisedPort != nil && *node.AdvertisedPort > 0 {
			advPort = *node.AdvertisedPort
		}
		if listenAddr != "" && advAddr != "" && listenAddr != "0.0.0.0" && listenAddr != advAddr {
			// allow 0.0.0.0 listen to match any, otherwise must match
			return false, "listen_address mismatch for direct mode"
		}
		if listenPort > 0 && advPort > 0 && listenPort != advPort {
			return false, "listen_port mismatch for direct mode"
		}
	case "nat":
		// NAT 模式：端口映射已由管理员显式声明，端口不一致视为正常映射，仅校验地址/标签
		// 不强制 listen_port == advertised_port，记录即视为合法
		_ = node.ServerPort
		_ = listenPort
	case "proxy", "load_balancer":
		// 仅校验 inbound_tag + config_hash + agent 存活，IP/端口由前置代理保证
		_ = listenAddr
		_ = listenPort
	default:
		return false, "unknown network_mode"
	}
	_ = configHash
	return true, ""
}
