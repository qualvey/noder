package db

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"noder/internal/model"
)

// ProjectLegacyData creates the canonical credential/grant projection for
// records stored in the pre-refactor tables. It is intentionally additive:
// existing canonical rows are never overwritten, so a disabled or revoked
// canonical grant remains authoritative after migration.
func ProjectLegacyData(ctx context.Context) error {
	var users []*model.User
	if err := DB.NewSelect().Model(&users).Column("id", "uuid", "password").Scan(ctx); err != nil {
		return err
	}
	for _, user := range users {
		if err := ProjectLegacyUser(ctx, user.ID); err != nil {
			return err
		}
	}
	return nil
}

// ProjectLegacyUser is also used by compatibility management handlers after a
// legacy endpoint is bound to a resource.
func ProjectLegacyUser(ctx context.Context, userID int64) error {
	var user model.User
	if err := DB.NewSelect().Model(&user).Where("id = ?", userID).Scan(ctx); err != nil {
		return err
	}

	var endpoints []*model.Endpoint
	if err := DB.NewSelect().Model(&endpoints).Relation("Node").Where("endpoint.user_id = ?", userID).Order("endpoint.sort_order ASC", "endpoint.id ASC").Scan(ctx); err != nil {
		return err
	}
	for _, legacy := range endpoints {
		if err := projectLegacyEndpoint(ctx, &user, legacy); err != nil {
			return err
		}
	}

	// A legacy user-level UUID/password is only a fallback source. Keep it as a
	// pending default credential until an endpoint is actually bound.
	if len(endpoints) == 0 && user.UUID != nil && strings.TrimSpace(*user.UUID) != "" {
		var count int
		count, _ = DB.NewSelect().Model((*model.Credential)(nil)).Where("user_id = ?", userID).Count(ctx)
		if count == 0 {
			credential := &model.Credential{
				ID:                 uuid.NewString(),
				UserID:             userID,
				Scheme:             "legacy",
				UUIDValue:          user.UUID,
				PasswordCiphertext: user.Password,
				Status:             model.CredentialStatusPendingBinding,
				IsDefault:          true,
				SecretConfig:       "{}",
			}
			if _, err := DB.NewInsert().Model(credential).Exec(ctx); err != nil {
				return fmt.Errorf("create default credential for user %d: %w", userID, err)
			}
		}
	}
	return nil
}

func projectLegacyEndpoint(ctx context.Context, user *model.User, legacy *model.Endpoint) error {
	if legacy == nil {
		return nil
	}
	scheme := "legacy"
	if legacy.Node != nil && strings.TrimSpace(legacy.Node.Protocol) != "" {
		scheme = strings.ToLower(strings.TrimSpace(legacy.Node.Protocol))
	}

	var credential model.Credential
	query := DB.NewSelect().Model(&credential).
		Where("user_id = ?", user.ID)
	if legacy.UUID != "" {
		query = query.Where("uuid_value = ?", legacy.UUID)
	} else {
		query = query.Where("uuid_value IS NULL AND (scheme = ? OR scheme = 'generic')", scheme)
	}
	err := query.Scan(ctx)
	if err != nil {
		credential = model.Credential{
			ID:                 uuid.NewString(),
			UserID:             user.ID,
			Scheme:             scheme,
			DisplayName:        new(legacy.Tag),
			UUIDValue:          nullableString(legacy.UUID),
			Username:           legacy.Username,
			PasswordCiphertext: legacy.Password,
			Status:             model.CredentialStatusPendingBinding,
			SecretConfig:       "{}",
		}
		if _, insertErr := DB.NewInsert().Model(&credential).Exec(ctx); insertErr != nil {
			return fmt.Errorf("create credential for legacy endpoint %d: %w", legacy.ID, insertErr)
		}
	}

	if legacy.NodeID == nil {
		migration := &model.LegacyMigrationMap{
			LegacyUserID:     user.ID,
			LegacyEndpointID: legacy.ID,
			CredentialID:     credential.ID,
		}
		if _, err := DB.NewInsert().Model(migration).
			On("CONFLICT (legacy_endpoint_id) DO UPDATE").
			Set("credential_id = ?", credential.ID).
			Set("access_grant_id = NULL").Exec(ctx); err != nil {
			return err
		}
		return nil
	}

	var grant model.AccessGrant
	grantErr := DB.NewSelect().Model(&grant).
		Where("user_id = ? AND endpoint_id = ? AND external_ref IS NULL", user.ID, *legacy.NodeID).Scan(ctx)
	var grantID *string
	if grantErr == nil {
		// The compatibility endpoint can change its UUID while keeping the
		// physical node. Keep the existing access grant attached to the
		// credential resolved above; otherwise the canonical projection would
		// continue exporting the previous credential forever.
		if grant.CredentialID != credential.ID {
			if _, err := DB.NewUpdate().Model(&grant).
				Set("credential_id = ?", credential.ID).WherePK().Exec(ctx); err != nil {
				return err
			}
		}
		grantID = &grant.ID
		if credential.Status == model.CredentialStatusPendingBinding && grant.Status == model.AccessGrantStatusActive {
			if _, err := DB.NewUpdate().Model(&credential).
				Set("status = ?", model.CredentialStatusActive).WherePK().Exec(ctx); err != nil {
				return err
			}
			credential.Status = model.CredentialStatusActive
		}
	} else {
		status := model.AccessGrantStatusActive
		if legacy.Status != "" && legacy.Status != model.AccessGrantStatusActive || !legacy.IsActive {
			status = model.AccessGrantStatusRevoked
		}
		grant = model.AccessGrant{
			ID:             uuid.NewString(),
			UserID:         user.ID,
			EndpointID:     *legacy.NodeID,
			CredentialID:   credential.ID,
			DisplayName:    nullableString(legacy.Tag),
			Status:         status,
			IsURLTest:      legacy.IsURLTest == nil || *legacy.IsURLTest,
			SortOrder:      legacy.SortOrder,
			Remark:         legacy.Remark,
			OverrideConfig: "{}",
		}
		if _, err := DB.NewInsert().Model(&grant).Exec(ctx); err != nil {
			return fmt.Errorf("create access grant for legacy endpoint %d: %w", legacy.ID, err)
		}
		grantID = &grant.ID

		// A bound legacy endpoint activates only its own credential. Do not
		// revive an already disabled/revoked canonical credential.
		if credential.Status == model.CredentialStatusPendingBinding && status == model.AccessGrantStatusActive {
			_, err := DB.NewUpdate().Model((*model.Credential)(nil)).
				Set("status = ?", model.CredentialStatusActive).
				Where("id = ?", credential.ID).Exec(ctx)
			if err != nil {
				return err
			}
		}
	}

	// Keep the integer source IDs so a partial import can be diagnosed without
	// guessing which canonical UUID came from which legacy row.
	migration := &model.LegacyMigrationMap{
		LegacyUserID:     user.ID,
		LegacyNodeID:     legacy.NodeID,
		LegacyEndpointID: legacy.ID,
		CredentialID:     credential.ID,
		AccessGrantID:    grantID,
	}
	if _, err := DB.NewInsert().Model(migration).
		On("CONFLICT (legacy_endpoint_id) DO UPDATE").
		Set("credential_id = ?", credential.ID).
		Set("access_grant_id = ?", grantID).Exec(ctx); err != nil {
		return err
	}
	return nil
}

// SyncLegacyUserCredentials applies an explicit compatibility-management
// change to the canonical credentials. It is intentionally separate from
// ProjectLegacyUser: subscriptions call the latter as an additive migration,
// and must never overwrite a credential that was edited through the canonical
// credential API with stale values from a legacy endpoint.
func SyncLegacyUserCredentials(ctx context.Context, userID int64) error {
	var endpoints []*model.Endpoint
	if err := DB.NewSelect().Model(&endpoints).Relation("Node").
		Where("endpoint.user_id = ?", userID).Scan(ctx); err != nil {
		return err
	}
	for _, legacy := range endpoints {
		if legacy == nil || (legacy.Password == nil && legacy.Username == nil) {
			continue
		}
		scheme := "legacy"
		if legacy.Node != nil && strings.TrimSpace(legacy.Node.Protocol) != "" {
			scheme = strings.ToLower(strings.TrimSpace(legacy.Node.Protocol))
		}
		query := DB.NewSelect().Model((*model.Credential)(nil)).Where("user_id = ?", userID)
		if legacy.UUID != "" {
			query = query.Where("uuid_value = ?", legacy.UUID)
		} else {
			query = query.Where("uuid_value IS NULL AND (scheme = ? OR scheme = 'generic')", scheme)
		}
		var credential model.Credential
		if err := query.Scan(ctx, &credential); err != nil {
			// ProjectLegacyUser normally creates this row first. Ignore a missing
			// row here so this helper remains safe for partially migrated data.
			continue
		}

		columns := make([]string, 0, 2)
		if legacy.Password != nil {
			credential.PasswordCiphertext = legacy.Password
			columns = append(columns, "password_ciphertext")
		}
		if legacy.Username != nil {
			credential.Username = legacy.Username
			columns = append(columns, "username")
		}
		if _, err := DB.NewUpdate().Model(&credential).Column(columns...).WherePK().Exec(ctx); err != nil {
			return fmt.Errorf("update credential for legacy endpoint %d: %w", legacy.ID, err)
		}
	}
	return nil
}

// RemovedLegacyGrant identifies a legacy access grant that was removed during
// admin user-binding sync so callers can push revocation to bound Agents.
type RemovedLegacyGrant struct {
	CredentialID string
	EndpointID   int64
}

// SyncLegacyUserGrants synchronizes explicit admin changes on legacy endpoint
// bindings to legacy-owned AccessGrant rows (external_ref IS NULL), updating
// status/is_urltest/display_name/sort_order/remark and removing deleted grants.
// Mall-provisioned grants (external_ref IS NOT NULL) are never modified.
func SyncLegacyUserGrants(ctx context.Context, userID int64) ([]RemovedLegacyGrant, error) {
	var endpoints []*model.Endpoint
	if err := DB.NewSelect().Model(&endpoints).
		Where("endpoint.user_id = ?", userID).
		Order("endpoint.sort_order ASC", "endpoint.id ASC").
		Scan(ctx); err != nil {
		return nil, err
	}

	activeNodeIDs := make(map[int64]bool, len(endpoints))
	activeEpIDs := make([]int64, 0, len(endpoints))
	now := time.Now().UTC()

	for _, legacy := range endpoints {
		if legacy == nil {
			continue
		}
		if legacy.ID > 0 {
			activeEpIDs = append(activeEpIDs, legacy.ID)
		}
		if legacy.NodeID == nil || *legacy.NodeID <= 0 {
			continue
		}
		nodeID := *legacy.NodeID
		activeNodeIDs[nodeID] = true

		status := model.AccessGrantStatusActive
		if !legacy.IsActive || (legacy.Status != "" && legacy.Status != model.AccessGrantStatusActive) {
			status = model.AccessGrantStatusRevoked
		}
		isURLTest := legacy.IsURLTest == nil || *legacy.IsURLTest

		if _, err := DB.NewUpdate().Model((*model.AccessGrant)(nil)).
			Set("status = ?", status).
			Set("is_urltest = ?", isURLTest).
			Set("display_name = ?", nullableString(legacy.Tag)).
			Set("sort_order = ?", legacy.SortOrder).
			Set("remark = ?", legacy.Remark).
			Set("updated_at = ?", now).
			Where("user_id = ? AND endpoint_id = ? AND external_ref IS NULL", userID, nodeID).
			Exec(ctx); err != nil {
			return nil, fmt.Errorf("sync access grant for legacy endpoint %d: %w", legacy.ID, err)
		}
	}

	var existingGrants []*model.AccessGrant
	if err := DB.NewSelect().Model(&existingGrants).
		Where("user_id = ? AND external_ref IS NULL", userID).
		Scan(ctx); err != nil {
		return nil, err
	}

	var removed []RemovedLegacyGrant
	var doomedGrantIDs []string
	for _, g := range existingGrants {
		if g == nil || activeNodeIDs[g.EndpointID] {
			continue
		}
		doomedGrantIDs = append(doomedGrantIDs, g.ID)
		if g.CredentialID != "" && g.EndpointID > 0 {
			removed = append(removed, RemovedLegacyGrant{
				CredentialID: g.CredentialID,
				EndpointID:   g.EndpointID,
			})
		}
	}

	if len(doomedGrantIDs) > 0 {
		if _, err := DB.NewDelete().Model((*model.AccessGrant)(nil)).
			Where("id IN (?) AND external_ref IS NULL", bun.In(doomedGrantIDs)).
			Exec(ctx); err != nil {
			return nil, fmt.Errorf("delete removed legacy access grants: %w", err)
		}
	}

	mapDel := DB.NewDelete().Model((*model.LegacyMigrationMap)(nil)).Where("legacy_user_id = ?", userID)
	if len(activeEpIDs) > 0 {
		mapDel = mapDel.Where("legacy_endpoint_id NOT IN (?)", bun.In(activeEpIDs))
	}
	if _, err := mapDel.Exec(ctx); err != nil {
		return nil, fmt.Errorf("cleanup legacy migration map: %w", err)
	}

	return removed, nil
}

// GetActiveDomainEndpoints resolves the dynamic Node object from canonical
// AccessGrant + Credential rows. The bool distinguishes "no canonical rows"
// from "canonical rows exist but none are currently usable", which prevents a
// revoked grant from falling back to legacy data.
func GetActiveDomainEndpoints(ctx context.Context, userID int64) ([]*model.Endpoint, bool, error) {
	grantCount, err := DB.NewSelect().Model((*model.AccessGrant)(nil)).Where("user_id = ?", userID).Count(ctx)
	if err != nil {
		return nil, false, err
	} else if grantCount == 0 {
		return nil, false, nil
	}

	var grants []*model.AccessGrant
	if err := DB.NewSelect().Model(&grants).
		Relation("Endpoint").
		Relation("Credential").
		Where("access_grant.user_id = ?", userID).
		Where("access_grant.status = ?", model.AccessGrantStatusActive).
		Where("(access_grant.expires_at IS NULL OR access_grant.expires_at > CURRENT_TIMESTAMP)").
		Order("access_grant.sort_order ASC", "access_grant.id ASC").Scan(ctx); err != nil {
		return nil, true, err
	}

	now := time.Now()
	result := make([]*model.Endpoint, 0, len(grants))
	for _, grant := range grants {
		if grant == nil || grant.Endpoint == nil || grant.Credential == nil ||
			!grant.IsUsable(now) || !grant.Credential.IsUsable(now) ||
			!legacyNodeIsActive(grant.Endpoint) {
			continue
		}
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
		result = append(result, &model.Endpoint{
			// The compatibility response historically exposed an integer
			// endpoint ID. A user can have only one grant per endpoint, so the
			// resource ID is a stable substitute while the API migrates to UUIDs.
			ID:        grant.EndpointID,
			UserID:    userID,
			NodeID:    &grant.EndpointID,
			Node:      grant.Endpoint,
			Tag:       tag,
			UUID:      uuidValue,
			Username:  credential.Username,
			Password:  credential.EffectivePassword(),
			Status:    model.AccessGrantStatusActive,
			IsActive:  true,
			IsURLTest: new(grant.IsURLTest),
			SortOrder: grant.SortOrder,
			Remark:    grant.Remark,
		})
	}
	return result, true, nil
}

// RevokeCredential changes control-plane state first, then creates an
// explicit revocation desired-state record for every bound AgentNode. Without
// an AgentNode there is no false claim of remote completion; an operator
// warning is emitted instead.
func RevokeCredential(ctx context.Context, credentialID string) error {
	now := time.Now()
	if _, err := DB.NewUpdate().Model((*model.Credential)(nil)).
		Set("status = ?", model.CredentialStatusRevoked).
		Set("revoked_at = ?", now).
		Where("id = ?", credentialID).Exec(ctx); err != nil {
		return err
	}

	var grants []*model.AccessGrant
	if err := DB.NewSelect().Model(&grants).Where("credential_id = ?", credentialID).Scan(ctx); err != nil {
		return err
	}
	createdDeployment := false
	rev := strconv.FormatInt(time.Now().UnixMilli(), 10)
	for _, grant := range grants {
		var bindings []*model.EndpointAgentBinding
		if err := DB.NewSelect().Model(&bindings).Where("endpoint_id = ? AND status = ?", grant.EndpointID, "active").Scan(ctx); err != nil {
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
			if _, err := DB.NewInsert().Model(deployment).On("CONFLICT (credential_id, endpoint_id, agent_node_id) DO UPDATE").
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

func legacyNodeIsActive(node *model.Node) bool {
	return node != nil && node.IsActive && (node.Status == "" || node.Status == model.AccessGrantStatusActive) && node.Protocol != "socks5"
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
