package handler

// 方案 A：商城来源 grant/credential 在 Node 管理台默认锁定；
// 手工（external_ref 为空）credential 仍可经 PUT /api/credentials/:id 换料。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"noder/internal/db"
	"noder/internal/model"
)

func TestUpdateCredentialRotateUUID(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "cred-rot-vless", "ep-cred-rot", "vless")
	seedV3Binding(t, node.ID)

	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-CRED-001", "ep-cred-rot"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision status=%d body=%s", w.Code, w.Body.String())
	}
	var g model.AccessGrant
	if err := db.DB.NewSelect().Model(&g).Where("external_ref = ?", "ORD-CRED-001").Scan(ctx); err != nil {
		t.Fatalf("grant not found: %v", err)
	}
	var before model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&before).Where("credential_id = ?", g.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("expected deployment after provision: %v", err)
	}

	newUUID := uuid.NewString()
	// 商城来源 credential 默认锁定：管理台换料返回 409，且材料不变。
	var credBefore model.Credential
	if err := db.DB.NewSelect().Model(&credBefore).Where("id = ?", g.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("load credential before lock check: %v", err)
	}
	wLocked := doAdmin(t, r, "PUT", "/api/credentials/"+g.CredentialID, map[string]any{"uuid_value": newUUID})
	if wLocked.Code != http.StatusConflict || !strings.Contains(wLocked.Body.String(), "Mall-managed credential is locked") {
		t.Fatalf("expected 409 locked for mall credential, got %d %s", wLocked.Code, wLocked.Body.String())
	}
	var credLocked model.Credential
	if err := db.DB.NewSelect().Model(&credLocked).Where("id = ?", g.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("reload locked credential: %v", err)
	}
	if credLocked.UUIDValue == nil || credBefore.UUIDValue == nil || *credLocked.UUIDValue != *credBefore.UUIDValue {
		t.Fatalf("mall credential uuid must be unchanged after locked rotate: %+v", credLocked)
	}
	// 清掉商城来源标记后按手工凭证继续验证轮换与部署下发链路。
	if _, err := db.DB.NewUpdate().Model((*model.AccessGrant)(nil)).
		Set("external_ref = NULL").Where("id = ?", g.ID).Exec(ctx); err != nil {
		t.Fatalf("clear external_ref for manual rotate case: %v", err)
	}
	w2 := doAdmin(t, r, "PUT", "/api/credentials/"+g.CredentialID, map[string]any{"uuid_value": newUUID})
	if w2.Code != http.StatusOK {
		t.Fatalf("rotate status=%d body=%s", w2.Code, w2.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w2.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode rotate resp: %v", err)
	}
	if ids, _ := resp["affected_grant_ids"].([]any); len(ids) != 1 {
		t.Fatalf("expected 1 affected grant, got %v", resp)
	}
	var cred model.Credential
	if err := db.DB.NewSelect().Model(&cred).Where("id = ?", g.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("reload cred: %v", err)
	}
	if cred.UUIDValue == nil || *cred.UUIDValue != newUUID {
		t.Fatalf("uuid not rotated: %+v", cred)
	}
	var after model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&after).Where("credential_id = ?", g.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("deployment missing after rotate: %v", err)
	}
	if after.Revision == before.Revision {
		t.Fatalf("expected revision bump, before=%q after=%q", before.Revision, after.Revision)
	}

	// 非法 uuid → 400
	w3 := doAdmin(t, r, "PUT", "/api/credentials/"+g.CredentialID, map[string]any{"uuid_value": "not-a-uuid"})
	if w3.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad uuid, got %d %s", w3.Code, w3.Body.String())
	}
	// 清空 uuid（vless 必填）→ 400
	w4 := doAdmin(t, r, "PUT", "/api/credentials/"+g.CredentialID, map[string]any{"uuid_value": "  "})
	if w4.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty uuid, got %d %s", w4.Code, w4.Body.String())
	}
}

// 方案 A：商城来源 grant 在 Node 管理台默认锁定。通用 PUT/DELETE 与 credential
// 轮换一律 409；值未变的全量回填放行；Mall 服务契约 extend 仍可正常变更。
func TestMallManagedAccessGrantLocked(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "mall-lock-vless", "ep-mall-lock", "vless")
	seedV3Binding(t, node.ID)

	w := doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-LOCK-001", "ep-mall-lock"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision status=%d body=%s", w.Code, w.Body.String())
	}
	var grant model.AccessGrant
	if err := db.DB.NewSelect().Model(&grant).Where("external_ref = ?", "ORD-LOCK-001").Scan(ctx); err != nil {
		t.Fatalf("mall grant not found: %v", err)
	}
	var credBefore model.Credential
	if err := db.DB.NewSelect().Model(&credBefore).Where("id = ?", grant.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("load mall credential: %v", err)
	}

	attempts := []struct {
		name string
		path string
		body any
	}{
		{"cycle", "/api/access-grants/" + grant.ID, map[string]any{"cycle_seconds": int64(86400)}},
		{"quota", "/api/access-grants/" + grant.ID, map[string]any{"traffic_quota_bytes": int64(1)}},
		{"expires", "/api/access-grants/" + grant.ID, map[string]any{"expires_at": "2030-01-01T00:00:00Z"}},
		{"clear_expires", "/api/access-grants/" + grant.ID, map[string]any{"clear_expires_at": true}},
		{"status", "/api/access-grants/" + grant.ID, map[string]any{"status": "revoked"}},
		{"reset_traffic", "/api/access-grants/" + grant.ID, map[string]any{"reset_traffic": true}},
		{"remark", "/api/access-grants/" + grant.ID, map[string]any{"remark": "node-side edit"}},
	}
	for _, tc := range attempts {
		wUpd := doAdmin(t, r, "PUT", tc.path, tc.body)
		if wUpd.Code != http.StatusConflict || !strings.Contains(wUpd.Body.String(), "Mall-managed access grant is locked") {
			t.Fatalf("%s: expected 409 locked, got %d %s", tc.name, wUpd.Code, wUpd.Body.String())
		}
	}

	wDel := doAdmin(t, r, "DELETE", "/api/access-grants/"+grant.ID, nil)
	if wDel.Code != http.StatusConflict || !strings.Contains(wDel.Body.String(), "Mall-managed access grant is locked") {
		t.Fatalf("delete: expected 409 locked, got %d %s", wDel.Code, wDel.Body.String())
	}

	wCred := doAdmin(t, r, "PUT", "/api/credentials/"+grant.CredentialID, map[string]any{"uuid_value": uuid.NewString()})
	if wCred.Code != http.StatusConflict || !strings.Contains(wCred.Body.String(), "Mall-managed credential is locked") {
		t.Fatalf("credential rotate: expected 409 locked, got %d %s", wCred.Code, wCred.Body.String())
	}
	wCredStatus := doAdmin(t, r, "PUT", "/api/credentials/"+grant.CredentialID, map[string]any{"status": "revoked"})
	if wCredStatus.Code != http.StatusConflict {
		t.Fatalf("credential revoke: expected 409 locked, got %d %s", wCredStatus.Code, wCredStatus.Body.String())
	}
	wCredDelete := doAdmin(t, r, "DELETE", "/api/credentials/"+grant.CredentialID, nil)
	if wCredDelete.Code != http.StatusConflict || !strings.Contains(wCredDelete.Body.String(), "Mall-managed credential is locked") {
		t.Fatalf("credential delete: expected 409 locked, got %d %s", wCredDelete.Code, wCredDelete.Body.String())
	}
	// 含商城 grant 的 credential 不再以 existing 模式绑新手工实例；手工开通走 new 模式。
	wBind := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":       grant.UserID,
		"endpoint_id":   node.ID,
		"credential_id": grant.CredentialID,
	})
	if wBind.Code != http.StatusConflict || !strings.Contains(wBind.Body.String(), "locked in Noder") {
		t.Fatalf("bind to mall credential: expected 409 locked, got %d %s", wBind.Code, wBind.Body.String())
	}

	// 值未变的全量回填不算修改，放行。
	wSame := doAdmin(t, r, "PUT", "/api/access-grants/"+grant.ID, map[string]any{
		"status":        grant.Status,
		"cycle_seconds": grant.CycleSeconds,
	})
	if wSame.Code != http.StatusOK {
		t.Fatalf("same-value update should pass, got %d %s", wSame.Code, wSame.Body.String())
	}

	// 锁的是 Node 管理台通用入口，不冻 Mall 服务契约：extend 仍可顺延。
	wExtend := doService(t, r, "POST", "/api/service/subscriptions/"+grant.ID+"/extend", map[string]any{
		"durationDays":    int64(1),
		"externalOrderNo": "ORD-LOCK-EXTEND-001",
	})
	if wExtend.Code != http.StatusOK {
		t.Fatalf("mall extend should still work, got %d %s", wExtend.Code, wExtend.Body.String())
	}

	var after model.AccessGrant
	if err := db.DB.NewSelect().Model(&after).Where("id = ?", grant.ID).Scan(ctx); err != nil {
		t.Fatalf("reload mall grant after locked attempts: %v", err)
	}
	if after.TrafficQuotaBytes != grant.TrafficQuotaBytes || after.ExpiresAt == nil {
		t.Fatalf("mall grant must keep original quota/expiry after locked attempts: %+v", after)
	}
	var credAfter model.Credential
	if err := db.DB.NewSelect().Model(&credAfter).Where("id = ?", grant.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("reload mall credential after locked attempts: %v", err)
	}
	if credAfter.UUIDValue == nil || credBefore.UUIDValue == nil || *credAfter.UUIDValue != *credBefore.UUIDValue {
		t.Fatalf("mall credential uuid must be unchanged: %+v", credAfter)
	}
}

// 删除实例只删 AccessGrant 行，凭证会留作孤立卡片；DELETE /api/credentials/{id}
// 是孤立凭证的清理入口：仍有实例时拒绝，删完实例后可整卡删除（含部署行）。
func TestDeleteOrphanCredential(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "orphan-vless", "ep-orphan", "vless")
	seedV3Binding(t, node.ID)
	u := &model.User{Name: "orphan-user", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := db.DB.NewInsert().Model(u).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	credID := uuid.NewString()
	credUUID := uuid.NewString()
	if _, err := db.DB.NewInsert().Model(&model.Credential{
		ID: credID, UserID: u.ID, Scheme: "vless", UUIDValue: &credUUID,
		SecretConfig: "{}", Status: model.CredentialStatusActive,
	}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	grantID := uuid.NewString()
	if _, err := db.DB.NewInsert().Model(&model.AccessGrant{
		ID: grantID, UserID: u.ID, EndpointID: node.ID, CredentialID: credID,
		Status: model.AccessGrantStatusActive, OverrideConfig: "{}",
	}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.NewInsert().Model(&model.CredentialDeployment{
		CredentialID: credID, EndpointID: node.ID, AgentNodeID: "ag_v3_" + itoa64(node.ID),
		DesiredState: model.CredentialStatusActive, AppliedState: "unknown", Revision: "1",
	}).Exec(ctx); err != nil {
		t.Fatalf("insert deployment: %v", err)
	}

	// 仍有实例时拒绝删凭证。
	wEarly := doAdmin(t, r, "DELETE", "/api/credentials/"+credID, nil)
	if wEarly.Code != http.StatusConflict {
		t.Fatalf("delete credential with grants: expected 409, got %d %s", wEarly.Code, wEarly.Body.String())
	}

	// 删除实例（grant）后凭证变孤立，此时可整卡删除。
	wDelGrant := doAdmin(t, r, "DELETE", "/api/access-grants/"+grantID, nil)
	if wDelGrant.Code != http.StatusOK {
		t.Fatalf("delete grant: expected 200, got %d %s", wDelGrant.Code, wDelGrant.Body.String())
	}
	wDelCred := doAdmin(t, r, "DELETE", "/api/credentials/"+credID, nil)
	if wDelCred.Code != http.StatusOK {
		t.Fatalf("delete orphan credential: expected 200, got %d %s", wDelCred.Code, wDelCred.Body.String())
	}
	var checkCred model.Credential
	if err := db.DB.NewSelect().Model(&checkCred).Where("id = ?", credID).Scan(ctx); err == nil {
		t.Fatalf("expected orphan credential to be deleted")
	}
	var checkDep model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&checkDep).Where("credential_id = ?", credID).Scan(ctx); err == nil {
		t.Fatalf("expected deployments of orphan credential to be deleted")
	}

	// 再删一次 → 404。
	wAgain := doAdmin(t, r, "DELETE", "/api/credentials/"+credID, nil)
	if wAgain.Code != http.StatusNotFound {
		t.Fatalf("delete again: expected 404, got %d %s", wAgain.Code, wAgain.Body.String())
	}
}

func TestUpdateCredentialLegacyMappedRejected(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	RegisterUserRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "cred-leg-vless", "ep-cred-leg", "vless")
	u := &model.User{Name: "cred-user", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := db.DB.NewInsert().Model(u).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	credID := uuid.NewString()
	cred := &model.Credential{
		ID: credID, UserID: u.ID, Scheme: "vless", UUIDValue: new(uuid.NewString()),
		SecretConfig: "{}", Status: model.CredentialStatusActive,
	}
	if _, err := db.DB.NewInsert().Model(cred).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.NewInsert().Model(&model.AccessGrant{
		ID: uuid.NewString(), UserID: u.ID, EndpointID: node.ID, CredentialID: credID,
		Status: model.AccessGrantStatusActive, OverrideConfig: "{}",
	}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	newUUID := uuid.NewString()
	w2 := doAdmin(t, r, "PUT", "/api/credentials/"+credID, map[string]any{"uuid_value": newUUID})
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 rotating credential without legacy lock, got %d %s", w2.Code, w2.Body.String())
	}
}

func TestAccessGrantLifecycleAndTrafficManagement(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	RegisterUserRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "grant-mgmt-vless", "ep-grant-mgmt", "vless")
	u := &model.User{Name: "grant-user", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := db.DB.NewInsert().Model(u).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	credID := uuid.NewString()
	cred := &model.Credential{
		ID: credID, UserID: u.ID, Scheme: "vless", UUIDValue: new(uuid.NewString()),
		SecretConfig: "{}", Status: model.CredentialStatusActive,
	}
	if _, err := db.DB.NewInsert().Model(cred).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	// Create grant with cycle, quota, and lifecycle
	wCreate := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":             u.ID,
		"endpoint_id":         node.ID,
		"credential_id":       credID,
		"cycle_seconds":       86400 * 7,
		"cycle_quota_bytes":   int64(10737418240),
		"traffic_quota_bytes": int64(10737418240),
		"expires_at":          "2027-01-01T00:00:00Z",
		"traffic_reset_at":    "2026-12-27T00:00:00Z",
	})
	if wCreate.Code != http.StatusOK {
		t.Fatalf("create grant status=%d body=%s", wCreate.Code, wCreate.Body.String())
	}
	var created model.AccessGrant
	if err := json.Unmarshal(wCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created grant: %v", err)
	}
	if created.CycleSeconds != 86400*7 || created.TrafficQuotaBytes != 10737418240 || created.ExpiresAt == nil {
		t.Fatalf("unexpected created grant: %+v", created)
	}

	// Reject negative cycle_seconds
	wBad := doAdmin(t, r, "PUT", "/api/access-grants/"+created.ID, map[string]any{"cycle_seconds": -1})
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative cycle_seconds, got %d", wBad.Code)
	}

	// Update cycle, traffic used, and clear expires_at
	wUpd := doAdmin(t, r, "PUT", "/api/access-grants/"+created.ID, map[string]any{
		"cycle_seconds":      3600 * 12,
		"traffic_used_bytes": int64(2048),
		"clear_expires_at":   true,
	})
	if wUpd.Code != http.StatusOK {
		t.Fatalf("update grant status=%d body=%s", wUpd.Code, wUpd.Body.String())
	}
	var updated model.AccessGrant
	if err := json.Unmarshal(wUpd.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated grant: %v", err)
	}
	if updated.CycleSeconds != 3600*12 || updated.TrafficUsedBytes != 2048 || updated.ExpiresAt != nil {
		t.Fatalf("unexpected updated grant: %+v", updated)
	}

	// Reset traffic used
	wReset := doAdmin(t, r, "PUT", "/api/access-grants/"+created.ID, map[string]any{
		"reset_traffic": true,
	})
	if wReset.Code != http.StatusOK {
		t.Fatalf("reset traffic status=%d body=%s", wReset.Code, wReset.Body.String())
	}
	var afterReset model.AccessGrant
	if err := json.Unmarshal(wReset.Body.Bytes(), &afterReset); err != nil {
		t.Fatalf("decode reset grant: %v", err)
	}
	if afterReset.TrafficUsedBytes != 0 {
		t.Fatalf("expected traffic_used_bytes=0, got %d", afterReset.TrafficUsedBytes)
	}

	// Verify GET /api/admin/users/:id/credentials returns grant cycle & traffic fields
	wOverview := doAdmin(t, r, "GET", "/api/admin/users/"+itoa64(u.ID)+"/credentials", nil)
	if wOverview.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", wOverview.Code, wOverview.Body.String())
	}
	var overview []CredentialOverview
	if err := json.Unmarshal(wOverview.Body.Bytes(), &overview); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if len(overview) != 1 || len(overview[0].Grants) != 1 {
		t.Fatalf("expected 1 cred with 1 grant, got %+v", overview)
	}
	gv := overview[0].Grants[0]
	if gv.CycleSeconds != 3600*12 || gv.TrafficQuotaBytes != 10737418240 || gv.CycleQuotaBytes != 10737418240 {
		t.Fatalf("unexpected overview grant view: %+v", gv)
	}

	// Delete grant
	wDel := doAdmin(t, r, "DELETE", "/api/access-grants/"+created.ID, nil)
	if wDel.Code != http.StatusOK {
		t.Fatalf("delete grant status=%d body=%s", wDel.Code, wDel.Body.String())
	}
	var check model.AccessGrant
	if err := db.DB.NewSelect().Model(&check).Where("id = ?", created.ID).Scan(ctx); err == nil {
		t.Fatalf("expected grant to be deleted")
	}
}

// 手工原子开户：credential_mode=new 一步建凭证+授权，材料按协议自动生成，
// 并下发期望部署（与商城 provision 同一下发面，但不带 external_ref）。
func TestCreateAccessGrantNewCredentialManual(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	RegisterUserRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "manual-vless", "ep-manual-vless", "vless")
	seedV3Binding(t, node.ID)
	u := &model.User{Name: "manual-open-user", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := db.DB.NewInsert().Model(u).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	w := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":             u.ID,
		"endpoint_id":         node.ID,
		"credential_mode":     "new",
		"cycle_seconds":       86400 * 30,
		"traffic_quota_bytes": int64(10737418240),
	})
	if w.Code != http.StatusOK {
		t.Fatalf("manual create status=%d body=%s", w.Code, w.Body.String())
	}
	var created model.AccessGrant
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created grant: %v", err)
	}
	if created.CredentialID == "" {
		t.Fatalf("expected generated credential_id, got %+v", created)
	}
	if created.ExternalRef != nil {
		t.Fatalf("manual grant must have nil external_ref, got %v", *created.ExternalRef)
	}
	if created.CycleSeconds != 86400*30 {
		t.Fatalf("cycle not persisted: %+v", created)
	}

	var cred model.Credential
	if err := db.DB.NewSelect().Model(&cred).Where("id = ?", created.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("generated credential not found: %v", err)
	}
	if cred.Scheme != "vless" || cred.Status != model.CredentialStatusActive {
		t.Fatalf("unexpected credential scheme/status: %+v", cred)
	}
	if cred.UUIDValue == nil {
		t.Fatalf("vless credential missing uuid")
	}
	if _, err := uuid.Parse(*cred.UUIDValue); err != nil {
		t.Fatalf("generated uuid invalid: %v", err)
	}
	if !cred.IsDefault {
		t.Fatalf("first manual credential should be default")
	}

	// 部署下发：有 binding 的端点应生成 desired=active 部署行。
	var dep model.CredentialDeployment
	if err := db.DB.NewSelect().Model(&dep).Where("credential_id = ? AND endpoint_id = ?", cred.ID, node.ID).Scan(ctx); err != nil {
		t.Fatalf("expected deployment after manual create: %v", err)
	}
	if dep.DesiredState != model.CredentialStatusActive {
		t.Fatalf("unexpected desired state: %q", dep.DesiredState)
	}

	// 总览：手工 grant 的 externalRef 为空。
	wOverview := doAdmin(t, r, "GET", "/api/admin/users/"+itoa64(u.ID)+"/credentials", nil)
	if wOverview.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", wOverview.Code, wOverview.Body.String())
	}
	var overview []CredentialOverview
	if err := json.Unmarshal(wOverview.Body.Bytes(), &overview); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if len(overview) != 1 || len(overview[0].Grants) != 1 || overview[0].Grants[0].ExternalRef != nil {
		t.Fatalf("unexpected overview for manual grant: %+v", overview)
	}

	// 同端点再以 new 模式开第二份独立实例：允许，凭证互不相同。
	w2 := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":         u.ID,
		"endpoint_id":     node.ID,
		"credential_mode": "new",
	})
	if w2.Code != http.StatusOK {
		t.Fatalf("second manual create status=%d body=%s", w2.Code, w2.Body.String())
	}
	var created2 model.AccessGrant
	if err := json.Unmarshal(w2.Body.Bytes(), &created2); err != nil {
		t.Fatalf("decode second grant: %v", err)
	}
	if created2.CredentialID == created.CredentialID {
		t.Fatalf("new-mode instances must have distinct credentials")
	}

	// TUIC 端点：自动生成 password。
	tuicNode := seedV3Node(t, "manual-tuic", "ep-manual-tuic", "tuic")
	w3 := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":         u.ID,
		"endpoint_id":     tuicNode.ID,
		"credential_mode": "new",
	})
	if w3.Code != http.StatusOK {
		t.Fatalf("tuic manual create status=%d body=%s", w3.Code, w3.Body.String())
	}
	var created3 model.AccessGrant
	if err := json.Unmarshal(w3.Body.Bytes(), &created3); err != nil {
		t.Fatalf("decode tuic grant: %v", err)
	}
	var tuicCred model.Credential
	if err := db.DB.NewSelect().Model(&tuicCred).Where("id = ?", created3.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("tuic credential not found: %v", err)
	}
	if tuicCred.Scheme != "tuic" || tuicCred.PasswordCiphertext == nil || *tuicCred.PasswordCiphertext == "" {
		t.Fatalf("tuic credential missing generated password: %+v", tuicCred)
	}
}

func TestCreateAccessGrantNewCredentialValidation(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "manual-invalid", "ep-manual-invalid", "vless")
	u := &model.User{Name: "manual-invalid-user", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := db.DB.NewInsert().Model(u).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	// 非法 uuid → 400，且不留孤儿凭证（凭证只在校验通过后落库）。
	w := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":         u.ID,
		"endpoint_id":     node.ID,
		"credential_mode": "new",
		"uuid_value":      "not-a-uuid",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad uuid, got %d %s", w.Code, w.Body.String())
	}
	n, _ := db.DB.NewSelect().Model((*model.Credential)(nil)).Where("user_id = ?", u.ID).Count(ctx)
	if n != 0 {
		t.Fatalf("expected no orphan credential after 400, got %d", n)
	}

	// new 模式不允许同时传 credential_id。
	w2 := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":         u.ID,
		"endpoint_id":     node.ID,
		"credential_mode": "new",
		"credential_id":   uuid.NewString(),
	})
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for new+credential_id, got %d %s", w2.Code, w2.Body.String())
	}

	// 未知模式 → 400。
	w3 := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":         u.ID,
		"endpoint_id":     node.ID,
		"credential_mode": "bogus",
	})
	if w3.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bogus mode, got %d %s", w3.Code, w3.Body.String())
	}

	// 用户不存在 → 404。
	w4 := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":         999999,
		"endpoint_id":     node.ID,
		"credential_mode": "new",
	})
	if w4.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing user, got %d %s", w4.Code, w4.Body.String())
	}
}

// P1-B3：existing 模式绑定须校验凭证 scheme 与入口机协议兼容（R8 映射），
// 不兼容返回 400 并说明期望 scheme；anytls 入口机接受 provision 建出的
// vless scheme 凭证；TUIC 入口机额外要求凭证带密码（既有校验）。
func TestCreateAccessGrantExistingSchemeCompatibility(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	ctx := context.Background()

	u := &model.User{Name: "scheme-compat-user", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := db.DB.NewInsert().Model(u).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	vlessEP := seedV3Node(t, "scheme-vless", "ep-scheme-vless", "vless")
	anytlsEP := seedV3Node(t, "scheme-anytls", "ep-scheme-anytls", "anytls")
	tuicEP := seedV3Node(t, "scheme-tuic", "ep-scheme-tuic", "tuic")
	socksEP := seedV3Node(t, "scheme-socks", "ep-scheme-socks", "socks5")

	strPtr := func(s string) *string { return &s }
	mkCred := func(scheme string, password *string) string {
		id := uuid.NewString()
		credUUID := uuid.NewString()
		if _, err := db.DB.NewInsert().Model(&model.Credential{
			ID: id, UserID: u.ID, Scheme: scheme, UUIDValue: &credUUID,
			Username: strPtr("u-" + scheme), PasswordCiphertext: password,
			SecretConfig: "{}", Status: model.CredentialStatusActive,
		}).Exec(ctx); err != nil {
			t.Fatalf("insert %s credential: %v", scheme, err)
		}
		return id
	}
	vlessCred := mkCred("vless", nil)
	tuicCred := mkCred("tuic", strPtr("pwd-tuic"))
	tuicNoPwdCred := mkCred("tuic", nil)
	socksCred := mkCred("socks", strPtr("pwd-socks"))

	bind := func(endpointID int64, credID string) *httptest.ResponseRecorder {
		return doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
			"user_id":       u.ID,
			"endpoint_id":   endpointID,
			"credential_id": credID,
		})
	}

	// 协议不匹配 → 400 且提示期望 scheme，不留 grant。
	cases := []struct {
		name       string
		endpointID int64
		credID     string
		wantScheme string
	}{
		{"vless cred on tuic endpoint", tuicEP.ID, vlessCred, "tuic"},
		{"tuic cred on vless endpoint", vlessEP.ID, tuicCred, "vless"},
		{"socks cred on vless endpoint", vlessEP.ID, socksCred, "vless"},
		{"vless cred on socks endpoint", socksEP.ID, vlessCred, "socks"},
	}
	for _, tc := range cases {
		w := bind(tc.endpointID, tc.credID)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "incompatible with endpoint protocol") || !strings.Contains(w.Body.String(), tc.wantScheme) {
			t.Fatalf("%s: expected 400 expected scheme %q, got %d %s", tc.name, tc.wantScheme, w.Code, w.Body.String())
		}
	}
	// TUIC 凭证无密码 → 既有 400（密码必填）。
	wNoPwd := bind(tuicEP.ID, tuicNoPwdCred)
	if wNoPwd.Code != http.StatusBadRequest || !strings.Contains(wNoPwd.Body.String(), "TUIC credential requires a password") {
		t.Fatalf("tuic credential without password: expected 400 password required, got %d %s", wNoPwd.Code, wNoPwd.Body.String())
	}

	// 兼容组合放行：vless→anytls（provision 即建 vless scheme）、tuic→tuic、socks→socks5。
	if w := bind(anytlsEP.ID, vlessCred); w.Code != http.StatusOK {
		t.Fatalf("vless cred on anytls endpoint: expected 200, got %d %s", w.Code, w.Body.String())
	}
	if w := bind(vlessEP.ID, vlessCred); w.Code != http.StatusOK {
		t.Fatalf("vless cred on vless endpoint: expected 200, got %d %s", w.Code, w.Body.String())
	}
	if w := bind(tuicEP.ID, tuicCred); w.Code != http.StatusOK {
		t.Fatalf("tuic cred on tuic endpoint: expected 200, got %d %s", w.Code, w.Body.String())
	}
	if w := bind(socksEP.ID, socksCred); w.Code != http.StatusOK {
		t.Fatalf("socks cred on socks5 endpoint: expected 200, got %d %s", w.Code, w.Body.String())
	}

	// 上述 400 不应留下任何 grant：仅 4 条成功绑定。
	n, err := db.DB.NewSelect().Model((*model.AccessGrant)(nil)).Where("user_id = ?", u.ID).Count(ctx)
	if err != nil || n != 4 {
		t.Fatalf("expected exactly 4 grants after compatibility cases, got n=%d err=%v", n, err)
	}
}

// 场景 10：socks 入口机 new 模式手输用户名/密码以手输为准；留空自动生成，
// 且密码不出现在总览响应中。
func TestCreateAccessGrantNewCredentialSocksManual(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	RegisterUserRoutes(r)
	ctx := context.Background()

	node := seedV3Node(t, "manual-socks", "ep-manual-socks", "socks5")
	u := &model.User{Name: "socks-manual-user", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := db.DB.NewInsert().Model(u).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	w := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":         u.ID,
		"endpoint_id":     node.ID,
		"credential_mode": "new",
		"username":        "alice-socks",
		"password":        "alice-secret-pw",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("socks manual create status=%d body=%s", w.Code, w.Body.String())
	}
	var created model.AccessGrant
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode socks grant: %v", err)
	}
	var cred model.Credential
	if err := db.DB.NewSelect().Model(&cred).Where("id = ?", created.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("socks credential not found: %v", err)
	}
	if cred.Scheme != "socks" || cred.Username == nil || *cred.Username != "alice-socks" ||
		cred.PasswordCiphertext == nil || *cred.PasswordCiphertext != "alice-secret-pw" {
		t.Fatalf("manual socks material not persisted: %+v", cred)
	}

	// 留空则自动生成用户名/密码。
	w2 := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id":         u.ID,
		"endpoint_id":     node.ID,
		"credential_mode": "new",
	})
	if w2.Code != http.StatusOK {
		t.Fatalf("socks auto create status=%d body=%s", w2.Code, w2.Body.String())
	}
	var created2 model.AccessGrant
	if err := json.Unmarshal(w2.Body.Bytes(), &created2); err != nil {
		t.Fatalf("decode socks auto grant: %v", err)
	}
	var cred2 model.Credential
	if err := db.DB.NewSelect().Model(&cred2).Where("id = ?", created2.CredentialID).Scan(ctx); err != nil {
		t.Fatalf("socks auto credential not found: %v", err)
	}
	if cred2.Username == nil || *cred2.Username == "" || cred2.PasswordCiphertext == nil || *cred2.PasswordCiphertext == "" {
		t.Fatalf("auto socks material missing: %+v", cred2)
	}

	// 总览不回显密码。
	wOverview := doAdmin(t, r, "GET", "/api/admin/users/"+itoa64(u.ID)+"/credentials", nil)
	if wOverview.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", wOverview.Code, wOverview.Body.String())
	}
	if strings.Contains(wOverview.Body.String(), "alice-secret-pw") || strings.Contains(wOverview.Body.String(), *cred2.PasswordCiphertext) {
		t.Fatalf("overview must not echo credential passwords: %s", wOverview.Body.String())
	}
}

// P2-A：独立创建凭证（无入口机）——手输部署邮箱落 username/display_name，
// 留空自动生成 c_<id>@manual；建出 pending_binding 孤立凭证，可经 existing
// 模式绑定接入点；跨用户绑定、重复邮箱、非法入参分别被拒。
func TestCreateStandaloneCredential(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterDomainRoutes(r)
	RegisterUserRoutes(r)
	ctx := context.Background()

	u := &model.User{Name: "standalone-user", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := db.DB.NewInsert().Model(u).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	other := &model.User{Name: "standalone-other", Token: uuid.NewString(), IsActive: true, Status: "active"}
	if _, err := db.DB.NewInsert().Model(other).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	node := seedV3Node(t, "standalone-vless", "ep-standalone-vless", "vless")

	// 手输邮箱 + UUID 的 vless 孤立凭证。
	manualUUID := uuid.NewString()
	w := doAdmin(t, r, "POST", "/api/credentials", map[string]any{
		"user_id":     u.ID,
		"scheme":      "vless",
		"email":       "alice@hk-01",
		"uuid_value":  manualUUID,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("standalone vless create status=%d body=%s", w.Code, w.Body.String())
	}
	var cred model.Credential
	if err := json.Unmarshal(w.Body.Bytes(), &cred); err != nil {
		t.Fatalf("decode standalone credential: %v", err)
	}
	if cred.Scheme != "vless" || cred.Status != model.CredentialStatusPendingBinding || !cred.IsDefault {
		t.Fatalf("unexpected standalone credential: %+v", cred)
	}
	if cred.Username == nil || *cred.Username != "alice@hk-01" || cred.DisplayName == nil || *cred.DisplayName != "alice@hk-01" {
		t.Fatalf("manual email must land in username/display_name: %+v", cred)
	}
	if cred.UUIDValue == nil || *cred.UUIDValue != manualUUID {
		t.Fatalf("manual uuid not persisted: %+v", cred)
	}

	// 总览：孤立可见（1 凭证 0 grant）。
	wOverview := doAdmin(t, r, "GET", "/api/admin/users/"+itoa64(u.ID)+"/credentials", nil)
	var overview []CredentialOverview
	if err := json.Unmarshal(wOverview.Body.Bytes(), &overview); err != nil || len(overview) != 1 || len(overview[0].Grants) != 0 {
		t.Fatalf("expected 1 orphan credential in overview, got %d %v body=%s", len(overview), err, wOverview.Body.String())
	}

	// 跨用户绑定被拒；本用户 existing 绑定成功。
	wCross := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id": other.ID, "endpoint_id": node.ID, "credential_id": cred.ID,
	})
	if wCross.Code != http.StatusBadRequest {
		t.Fatalf("cross-user bind: expected 400, got %d %s", wCross.Code, wCross.Body.String())
	}
	wBind := doAdmin(t, r, "POST", "/api/access-grants", map[string]any{
		"user_id": u.ID, "endpoint_id": node.ID, "credential_id": cred.ID,
	})
	if wBind.Code != http.StatusOK {
		t.Fatalf("bind standalone credential: expected 200, got %d %s", wBind.Code, wBind.Body.String())
	}

	// 留空邮箱/材料自动生成（tuic 自动邮箱带 @manual、自动密码；非首个凭证不默认）。
	w2 := doAdmin(t, r, "POST", "/api/credentials", map[string]any{"user_id": u.ID, "scheme": "tuic"})
	if w2.Code != http.StatusCreated {
		t.Fatalf("standalone tuic create status=%d body=%s", w2.Code, w2.Body.String())
	}
	var cred2 model.Credential
	if err := json.Unmarshal(w2.Body.Bytes(), &cred2); err != nil {
		t.Fatalf("decode tuic standalone: %v", err)
	}
	if cred2.Username == nil || !strings.Contains(*cred2.Username, "@manual") || cred2.IsDefault {
		t.Fatalf("auto email/default wrong for tuic standalone: %+v", cred2)
	}
	var cred2DB model.Credential
	if err := db.DB.NewSelect().Model(&cred2DB).Where("id = ?", cred2.ID).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if cred2DB.PasswordCiphertext == nil || *cred2DB.PasswordCiphertext == "" {
		t.Fatalf("tuic standalone must auto-generate password: %+v", cred2DB)
	}

	// socks：手输用户名/密码，邮箱只落 display_name。
	w3 := doAdmin(t, r, "POST", "/api/credentials", map[string]any{
		"user_id":  u.ID,
		"scheme":   "socks",
		"email":    "socks-user@manual",
		"username": "bob-socks",
		"password": "bob-secret",
	})
	if w3.Code != http.StatusCreated {
		t.Fatalf("standalone socks create status=%d body=%s", w3.Code, w3.Body.String())
	}
	var cred3 model.Credential
	if err := json.Unmarshal(w3.Body.Bytes(), &cred3); err != nil {
		t.Fatalf("decode socks standalone: %v", err)
	}
	if cred3.Username == nil || *cred3.Username != "bob-socks" || cred3.DisplayName == nil || *cred3.DisplayName != "socks-user@manual" {
		t.Fatalf("socks standalone username/email wrong: %+v", cred3)
	}
	if strings.Contains(w3.Body.String(), "bob-secret") {
		t.Fatalf("create response must not echo password: %s", w3.Body.String())
	}

	// 重复手输邮箱 → 409；非法邮箱/UUID/scheme → 400；用户不存在 → 404。
	wDup := doAdmin(t, r, "POST", "/api/credentials", map[string]any{
		"user_id": other.ID, "scheme": "vless", "email": "alice@hk-01",
	})
	if wDup.Code != http.StatusConflict {
		t.Fatalf("duplicate manual email: expected 409, got %d %s", wDup.Code, wDup.Body.String())
	}
	for name, body := range map[string]map[string]any{
		"bad email":  {"user_id": u.ID, "scheme": "vless", "email": "not-an-email"},
		"bad uuid":   {"user_id": u.ID, "scheme": "vless", "uuid_value": "not-a-uuid"},
		"bad scheme": {"user_id": u.ID, "scheme": "bogus"},
	} {
		wBad := doAdmin(t, r, "POST", "/api/credentials", body)
		if wBad.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400, got %d %s", name, wBad.Code, wBad.Body.String())
		}
	}
	wMissing := doAdmin(t, r, "POST", "/api/credentials", map[string]any{"user_id": 999999, "scheme": "vless"})
	if wMissing.Code != http.StatusNotFound {
		t.Fatalf("missing user: expected 404, got %d %s", wMissing.Code, wMissing.Body.String())
	}
}

// 用户写接口严格校验：已废弃字段（endpoints/uuid 等）明确 400 而非静默丢弃。
func TestUserWriteRejectsDeprecatedFields(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterUserRoutes(r)

	w := doAdmin(t, r, "POST", "/api/users/", map[string]any{
		"name": "legacy-create",
		"uuid": uuid.NewString(),
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for deprecated uuid on create, got %d %s", w.Code, w.Body.String())
	}

	wOK := doAdmin(t, r, "POST", "/api/users/", map[string]any{"name": "strict-user"})
	if wOK.Code != http.StatusCreated {
		t.Fatalf("clean create failed: %d %s", wOK.Code, wOK.Body.String())
	}
	var created UserReadResp
	if err := json.Unmarshal(wOK.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created user: %v", err)
	}

	w2 := doAdmin(t, r, "PUT", "/api/users/"+itoa64(created.ID), map[string]any{
		"endpoints": []any{map[string]any{"node_id": 1}},
	})
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for deprecated endpoints on update, got %d %s", w2.Code, w2.Body.String())
	}
}
