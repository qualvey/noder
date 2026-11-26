package db

import (
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"noder/internal/config"
	"noder/internal/model"
)

func TestGetActiveDomainEndpointsEnforcesLifecycle(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "noder-domain-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	config.Init(tmpDir)
	database, err := InitDB()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if report, err := AuditLegacyData(t.Context()); err != nil {
		t.Fatalf("legacy audit failed: %v", err)
	} else if report.UserNodeLinkCount == 0 || report.EndpointCount == 0 {
		t.Fatalf("expected seeded legacy records in audit: %+v", report)
	}

	user := &model.User{Name: "domain-user", Token: "domain-token", IsActive: true}
	if _, err := DB.NewInsert().Model(user).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	node := &model.Node{Tag: "domain-node", NodeName: "domain-node", Protocol: "vless", ServerAddress: "example.com", ServerPort: 443, Security: "tls", IsActive: true}
	if _, err := DB.NewInsert().Model(node).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	credential := &model.Credential{
		ID:           uuid.NewString(),
		UserID:       user.ID,
		Scheme:       "vless",
		UUIDValue:    new("00000000-0000-0000-0000-000000000001"),
		Status:       model.CredentialStatusActive,
		SecretConfig: "{}",
	}
	if _, err := DB.NewInsert().Model(credential).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	grant := &model.AccessGrant{
		ID:             uuid.NewString(),
		UserID:         user.ID,
		EndpointID:     node.ID,
		CredentialID:   credential.ID,
		Status:         model.AccessGrantStatusActive,
		IsURLTest:      true,
		OverrideConfig: "{}",
	}
	if _, err := DB.NewInsert().Model(grant).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}

	endpoints, found, err := GetActiveDomainEndpoints(t.Context(), user.ID)
	if err != nil || !found || len(endpoints) != 1 {
		t.Fatalf("expected one active domain endpoint, found=%v endpoints=%d err=%v", found, len(endpoints), err)
	}
	if endpoints[0].UUID != *credential.UUIDValue {
		t.Fatalf("credential was not resolved into node: %q", endpoints[0].UUID)
	}

	if _, err := DB.NewUpdate().Model(credential).Set("status = ?", model.CredentialStatusRevoked).WherePK().Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	endpoints, found, err = GetActiveDomainEndpoints(t.Context(), user.ID)
	if err != nil || !found || len(endpoints) != 0 {
		t.Fatalf("revoked credential must not be exported: found=%v endpoints=%d err=%v", found, len(endpoints), err)
	}

	if _, err := DB.NewUpdate().Model(credential).Set("status = ?", model.CredentialStatusActive).Set("expires_at = ?", time.Now().Add(-time.Minute)).WherePK().Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	endpoints, _, err = GetActiveDomainEndpoints(t.Context(), user.ID)
	if err != nil || len(endpoints) != 0 {
		t.Fatalf("expired credential must not be exported: endpoints=%d err=%v", len(endpoints), err)
	}

	if _, err := DB.NewUpdate().Model(credential).Set("status = ?", model.CredentialStatusActive).Set("expires_at = NULL").WherePK().Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	agent := &model.AgentNode{ID: uuid.NewString(), Name: "agent-01", Status: "online", Metadata: "{}"}
	if _, err := DB.NewInsert().Model(agent).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := DB.NewInsert().Model(&model.EndpointAgentBinding{EndpointID: node.ID, AgentNodeID: agent.ID, Status: "active"}).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := RevokeCredential(t.Context(), credential.ID); err != nil {
		t.Fatal(err)
	}
	deploymentCount, err := DB.NewSelect().Model((*model.CredentialDeployment)(nil)).Where("credential_id = ?", credential.ID).Count(t.Context())
	if err != nil || deploymentCount != 1 {
		t.Fatalf("expected one revocation deployment, count=%d err=%v", deploymentCount, err)
	}
}

func TestProjectLegacyEndpointMatchesCredentialWithoutPassword(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "noder-domain-password-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	config.Init(tmpDir)
	database, err := InitDB()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	user := &model.User{Name: "credential-password-user", Token: "credential-password-token", IsActive: true}
	if _, err := DB.NewInsert().Model(user).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	node := &model.Node{Tag: "tuic-password-node", NodeName: "tuic-password-node", Protocol: "tuic", ServerAddress: "example.com", ServerPort: 443, Security: "tls", IsActive: true}
	if _, err := DB.NewInsert().Model(node).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	password := "first-password"
	ep := &model.Endpoint{
		UserID: user.ID, NodeID: &node.ID, Tag: "tuic-password", UUID: "same-uuid",
		Password: &password, Status: "active", IsActive: true, IsURLTest: new(true),
	}
	if _, err := DB.NewInsert().Model(ep).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}

	if err := ProjectLegacyUser(t.Context(), user.ID); err != nil {
		t.Fatal(err)
	}
	var credential model.Credential
	if err := DB.NewSelect().Model(&credential).Where("user_id = ?", user.ID).Scan(t.Context()); err != nil {
		t.Fatal(err)
	}

	password = "changed-password"
	if _, err := DB.NewUpdate().Model(ep).Column("password").WherePK().Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := SyncLegacyUserCredentials(t.Context(), user.ID); err != nil {
		t.Fatal(err)
	}

	var credentials []model.Credential
	if err := DB.NewSelect().Model(&credentials).Where("user_id = ?", user.ID).Scan(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(credentials) != 1 {
		t.Fatalf("password change must not create a second credential: got %d", len(credentials))
	}
	if credentials[0].PasswordCiphertext == nil || *credentials[0].PasswordCiphertext != password {
		t.Fatalf("credential password was not updated: %#v", credentials[0].PasswordCiphertext)
	}
}

func TestSyncLegacyUserGrantsUpdatesFlagsAndRemovesDeleted(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "noder-domain-sync-grants-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)
	config.Init(tmpDir)
	database, err := InitDB()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	user := &model.User{Name: "sync-grants-user", Token: "sync-grants-token", IsActive: true}
	if _, err := DB.NewInsert().Model(user).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	node1 := &model.Node{Tag: "n1", NodeName: "n1", Protocol: "vless", ServerAddress: "1.1.1.1", ServerPort: 443, Security: "tls", IsActive: true}
	node2 := &model.Node{Tag: "n2", NodeName: "n2", Protocol: "vless", ServerAddress: "2.2.2.2", ServerPort: 443, Security: "tls", IsActive: true}
	nodeMall := &model.Node{Tag: "nmall", NodeName: "nmall", Protocol: "vless", ServerAddress: "3.3.3.3", ServerPort: 443, Security: "tls", IsActive: true}
	for _, n := range []*model.Node{node1, node2, nodeMall} {
		if _, err := DB.NewInsert().Model(n).Exec(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	ep1 := &model.Endpoint{UserID: user.ID, NodeID: &node1.ID, Tag: "ep-1", UUID: uuid.NewString(), Status: "active", IsActive: true, IsURLTest: new(true), SortOrder: 0}
	ep2 := &model.Endpoint{UserID: user.ID, NodeID: &node2.ID, Tag: "ep-2", UUID: uuid.NewString(), Status: "active", IsActive: true, IsURLTest: new(true), SortOrder: 1}
	for _, ep := range []*model.Endpoint{ep1, ep2} {
		if _, err := DB.NewInsert().Model(ep).Exec(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if err := ProjectLegacyUser(t.Context(), user.ID); err != nil {
		t.Fatal(err)
	}

	// Add a Mall-provisioned grant (external_ref IS NOT NULL) that must not be touched by legacy sync.
	mallCred := &model.Credential{ID: uuid.NewString(), UserID: user.ID, Scheme: "vless", UUIDValue: new(uuid.NewString()), Status: model.CredentialStatusActive, SecretConfig: "{}"}
	if _, err := DB.NewInsert().Model(mallCred).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	mallGrant := &model.AccessGrant{ID: uuid.NewString(), UserID: user.ID, EndpointID: nodeMall.ID, CredentialID: mallCred.ID, ExternalRef: new("ORD-KEEP-1"), Status: model.AccessGrantStatusActive, IsURLTest: true, OverrideConfig: "{}"}
	if _, err := DB.NewInsert().Model(mallGrant).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}

	// 1. Deactivate ep1, disable urltest on ep2, and delete ep1 -> wait: first test deactivating ep1 and disabling urltest on ep2.
	if _, err := DB.NewUpdate().Model((*model.Endpoint)(nil)).Set("is_active = ?", false).Where("id = ?", ep1.ID).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := DB.NewUpdate().Model((*model.Endpoint)(nil)).Set("is_urltest = ?", false).Set("tag = ?", "ep-2-renamed").Where("id = ?", ep2.ID).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	removed, err := SyncLegacyUserGrants(t.Context(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 0 {
		t.Fatalf("expected 0 removed grants, got %d", len(removed))
	}

	active, found, err := GetActiveDomainEndpoints(t.Context(), user.ID)
	if err != nil || !found || len(active) != 2 {
		t.Fatalf("expected 2 active endpoints (ep2 + mall), got len=%d found=%v err=%v", len(active), found, err)
	}
	var gotEp2 *model.Endpoint
	for _, a := range active {
		if a.NodeID != nil && *a.NodeID == node2.ID {
			gotEp2 = a
		}
		if a.NodeID != nil && *a.NodeID == node1.ID {
			t.Fatalf("deactivated ep1 must not appear in GetActiveDomainEndpoints")
		}
	}
	if gotEp2 == nil || gotEp2.Tag != "ep-2-renamed" || (gotEp2.IsURLTest != nil && *gotEp2.IsURLTest) {
		t.Fatalf("expected ep2 renamed with is_urltest=false, got %#v", gotEp2)
	}

	// 2. Delete ep1 and ep2 from endpoint table and sync -> both legacy grants removed, mall grant untouched.
	if _, err := DB.NewDelete().Model((*model.Endpoint)(nil)).Where("user_id = ?", user.ID).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	removed, err = SyncLegacyUserGrants(t.Context(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 {
		t.Fatalf("expected 2 removed legacy grants, got %d", len(removed))
	}
	active, found, err = GetActiveDomainEndpoints(t.Context(), user.ID)
	if err != nil || !found || len(active) != 1 || *active[0].NodeID != nodeMall.ID {
		t.Fatalf("expected only mall grant to remain, got len=%d found=%v err=%v", len(active), found, err)
	}
}
