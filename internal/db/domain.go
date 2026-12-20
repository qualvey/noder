package db

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"noder/internal/model"
)

// GetActiveResolvedNodes 按权威的 AccessGrant + Endpoint + Credential 实时组装
// 用户的动态节点列表（不落库）。仅返回已绑定端点、未过期、未耗尽流量、
// 且 Credential 与 Endpoint 均处于可用状态的条目。
func GetActiveResolvedNodes(ctx context.Context, userID int64) ([]*model.ResolvedNode, error) {
	var grants []*model.AccessGrant
	if err := DB.NewSelect().Model(&grants).
		Relation("Endpoint").
		Relation("Credential").
		Where("access_grant.user_id = ?", userID).
		Where("access_grant.endpoint_id > 0").
		Where("access_grant.status = ?", model.AccessGrantStatusActive).
		Where("(access_grant.expires_at IS NULL OR access_grant.expires_at > CURRENT_TIMESTAMP)").
		Order("access_grant.sort_order ASC", "access_grant.id ASC").
		Scan(ctx); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	result := make([]*model.ResolvedNode, 0, len(grants))
	for _, grant := range grants {
		if grant == nil || grant.Endpoint == nil || grant.Credential == nil {
			continue
		}
		if !grant.IsUsable(now) || !grant.Credential.IsUsable(now) || !endpointIsActive(grant.Endpoint) {
			continue
		}
		if grant.TrafficQuotaBytes > 0 && grant.TrafficUsedBytes >= grant.TrafficQuotaBytes {
			continue
		}
		result = append(result, BuildResolvedNode(grant))
	}
	return result, nil
}

// BuildResolvedNode 将已预加载 Endpoint 和 Credential 的 AccessGrant 组装为动态节点。
func BuildResolvedNode(grant *model.AccessGrant) *model.ResolvedNode {
	credential := grant.Credential
	uuidValue := ""
	if credential.UUIDValue != nil {
		uuidValue = *credential.UUIDValue
	}
	tag := grant.Endpoint.Tag
	if grant.DisplayName != nil && strings.TrimSpace(*grant.DisplayName) != "" {
		tag = *grant.DisplayName
	}
	if grant.TagOverride != nil && strings.TrimSpace(*grant.TagOverride) != "" {
		tag = *grant.TagOverride
	}
	epID := grant.EndpointID
	isURLTest := grant.IsURLTest
	return &model.ResolvedNode{
		ID:         grant.EndpointID,
		GrantID:    grant.ID,
		UserID:     grant.UserID,
		EndpointID: &epID,
		Endpoint:   grant.Endpoint,
		Tag:        tag,
		UUID:       uuidValue,
		Username:   credential.Username,
		Password:   credential.EffectivePassword(),
		Status:     model.AccessGrantStatusActive,
		Country:    grant.Country,
		IsActive:   true,
		IsURLTest:  &isURLTest,
		SortOrder:  grant.SortOrder,
		Remark:     grant.Remark,
	}
}

// RevokeCredential changes control-plane state first, then creates an
// explicit revocation desired-state record for every bound AgentNode. Without
// an AgentNode there is no false claim of remote completion; an operator
// warning is emitted instead.
func RevokeCredential(ctx context.Context, credentialID string) error {
	now := time.Now().UTC()
	if _, err := DB.NewUpdate().Model((*model.Credential)(nil)).
		Set("status = ?", model.CredentialStatusRevoked).
		Set("revoked_at = ?", now).
		Set("updated_at = ?", now).
		Where("id = ?", credentialID).Exec(ctx); err != nil {
		return err
	}

	var grants []*model.AccessGrant
	if err := DB.NewSelect().Model(&grants).
		Where("credential_id = ? AND endpoint_id > 0", credentialID).
		Scan(ctx); err != nil {
		return err
	}
	createdDeployment := false
	rev := strconv.FormatInt(now.UnixMilli(), 10)
	for _, grant := range grants {
		var bindings []*model.EndpointAgentBinding
		if err := DB.NewSelect().Model(&bindings).
			Where("endpoint_id = ? AND status = ?", grant.EndpointID, "active").
			Scan(ctx); err != nil {
			return err
		}
		for _, binding := range bindings {
			deployment := &model.CredentialDeployment{
				CredentialID: credentialID,
				EndpointID:   grant.EndpointID,
				AgentNodeID:  binding.AgentNodeID,
				DesiredState: model.CredentialStatusRevoked,
				AppliedState: "unknown",
				Revision:     rev,
			}
			if _, err := DB.NewInsert().Model(deployment).
				On("CONFLICT (credential_id, endpoint_id, agent_node_id) DO UPDATE").
				Set("desired_state = ?", model.CredentialStatusRevoked).
				Set("revision = ?", rev).
				Exec(ctx); err != nil {
				return err
			}
			createdDeployment = true
		}
	}
	if !createdDeployment {
		log.Printf("warning: credential %s revoked without an AgentNode; manual proxy revocation is required", credentialID)
	}
	return nil
}

func endpointIsActive(ep *model.Endpoint) bool {
	return ep != nil && ep.IsActive && (ep.Status == "" || ep.Status == model.AccessGrantStatusActive) && ep.Protocol != "socks5"
}

func nullableString(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}

//go:fix inline
func stringPtr(value string) *string { return new(value) }

//go:fix inline
func boolPtr(value bool) *bool { return new(value) }
