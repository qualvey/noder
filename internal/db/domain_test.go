package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"noder/internal/config"
	"noder/internal/model"
)

func initTestDB(t *testing.T) {
	t.Helper()
	config.Init(t.TempDir())
	database, err := InitDB()
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
}

func TestActiveEndpointCredentialUniquenessAndReuse(t *testing.T) {
	initTestDB(t)
	ctx := t.Context()

	user := &model.User{Name: "alice", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := DB.NewInsert().Model(user).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	ep1 := &model.Endpoint{Tag: "ep1", NodeName: "ep1", Protocol: "vless", ServerAddress: "1.1.1.1", ServerPort: 443, Security: "tls", Status: "active", IsActive: true}
	ep2 := &model.Endpoint{Tag: "ep2", NodeName: "ep2", Protocol: "vless", ServerAddress: "2.2.2.2", ServerPort: 443, Security: "tls", Status: "active", IsActive: true}
	for _, ep := range []*model.Endpoint{ep1, ep2} {
		if _, err := DB.NewInsert().Model(ep).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	cred := &model.Credential{
		ID:           uuid.NewString(),
		UserID:       user.ID,
		Scheme:       "vless",
		UUIDValue:    new(uuid.NewString()),
		SecretConfig: "{}",
		Status:       model.CredentialStatusActive,
	}
	if _, err := DB.NewInsert().Model(cred).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	// 同一凭证绑定不同 Endpoint 应允许
	g1 := &model.AccessGrant{ID: uuid.NewString(), UserID: user.ID, EndpointID: ep1.ID, CredentialID: cred.ID, Status: model.AccessGrantStatusActive, OverrideConfig: "{}"}
	g2 := &model.AccessGrant{ID: uuid.NewString(), UserID: user.ID, EndpointID: ep2.ID, CredentialID: cred.ID, Status: model.AccessGrantStatusActive, OverrideConfig: "{}"}
	if _, err := DB.NewInsert().Model(g1).Exec(ctx); err != nil {
		t.Fatalf("insert g1 failed: %v", err)
	}
	if _, err := DB.NewInsert().Model(g2).Exec(ctx); err != nil {
		t.Fatalf("reusing credential across different endpoints should succeed: %v", err)
	}

	// 同一 (Endpoint, Credential) 重复插入活跃 grant 必须被唯一索引拒绝
	dup := &model.AccessGrant{ID: uuid.NewString(), UserID: user.ID, EndpointID: ep1.ID, CredentialID: cred.ID, Status: model.AccessGrantStatusActive, OverrideConfig: "{}"}
	if _, err := DB.NewInsert().Model(dup).Exec(ctx); err == nil {
		t.Fatalf("expected unique index violation for duplicate active (endpoint_id, credential_id)")
	}

	// g1 到期后，g2 仍应正常解析出来
	past := time.Now().UTC().Add(-time.Hour)
	if _, err := DB.NewUpdate().Model((*model.AccessGrant)(nil)).Set("expires_at = ?", past).Where("id = ?", g1.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	resolved, err := GetActiveResolvedNodes(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 1 || resolved[0].GrantID != g2.ID {
		t.Fatalf("expected only g2 active after g1 expires, got %+v", resolved)
	}
}

func TestPendingProcurementExcludedFromResolvedNodes(t *testing.T) {
	initTestDB(t)
	ctx := t.Context()

	user := &model.User{Name: "bob", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := DB.NewInsert().Model(user).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	cred := &model.Credential{
		ID:           uuid.NewString(),
		UserID:       user.ID,
		Scheme:       "vless",
		UUIDValue:    new(uuid.NewString()),
		SecretConfig: "{}",
		Status:       model.CredentialStatusPendingBinding,
	}
	if _, err := DB.NewInsert().Model(cred).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	placeholder := &model.AccessGrant{
		ID:             uuid.NewString(),
		UserID:         user.ID,
		EndpointID:     0,
		CredentialID:   cred.ID,
		Status:         model.AccessGrantStatusPendingProcurement,
		OverrideConfig: "{}",
	}
	if _, err := DB.NewInsert().Model(placeholder).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	resolved, err := GetActiveResolvedNodes(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 0 {
		t.Fatalf("pending_procurement placeholder must not be exported, got %d", len(resolved))
	}
}

func TestRevokeCredentialCreatesDeployment(t *testing.T) {
	initTestDB(t)
	ctx := t.Context()

	user := &model.User{Name: "carol", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := DB.NewInsert().Model(user).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	ep := &model.Endpoint{Tag: "domain-ep", NodeName: "domain-ep", Protocol: "vless", ServerAddress: "example.com", ServerPort: 443, Security: "tls", Status: "active", IsActive: true}
	if _, err := DB.NewInsert().Model(ep).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	cred := &model.Credential{
		ID:           uuid.NewString(),
		UserID:       user.ID,
		Scheme:       "vless",
		UUIDValue:    new(uuid.NewString()),
		SecretConfig: "{}",
		Status:       model.CredentialStatusActive,
	}
	if _, err := DB.NewInsert().Model(cred).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	grant := &model.AccessGrant{
		ID:             uuid.NewString(),
		UserID:         user.ID,
		EndpointID:     ep.ID,
		CredentialID:   cred.ID,
		Status:         model.AccessGrantStatusActive,
		OverrideConfig: "{}",
	}
	if _, err := DB.NewInsert().Model(grant).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	agent := &model.AgentNode{ID: uuid.NewString(), Name: "agent-1", Status: "online", Metadata: "{}"}
	if _, err := DB.NewInsert().Model(agent).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := DB.NewInsert().Model(&model.EndpointAgentBinding{EndpointID: ep.ID, AgentNodeID: agent.ID, Status: "active"}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := RevokeCredential(ctx, cred.ID); err != nil {
		t.Fatalf("RevokeCredential failed: %v", err)
	}
	var deployment model.CredentialDeployment
	if err := DB.NewSelect().Model(&deployment).Where("credential_id = ? AND endpoint_id = ? AND agent_node_id = ?", cred.ID, ep.ID, agent.ID).Scan(ctx); err != nil {
		t.Fatalf("expected revocation deployment: %v", err)
	}
	if deployment.DesiredState != model.CredentialStatusRevoked {
		t.Fatalf("expected revoked desired state, got %q", deployment.DesiredState)
	}
	resolved, err := GetActiveResolvedNodes(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 0 {
		t.Fatalf("expected no active nodes after credential revoke, got %d", len(resolved))
	}
}
