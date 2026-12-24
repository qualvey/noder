package handler

// cycleDays 契约补充测试（任意月数流量按月重置）：
// provision/extend 带 cycleDays 时 CycleSeconds=周期秒数、首次重置点=创建+一个周期（钳到到期）；
// 缺省完全保持旧行为（整段一个周期、重置点=到期时刻）。

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"noder/internal/db"
	"noder/internal/model"
)

func loadGrantByID(t *testing.T, id string) *model.AccessGrant {
	t.Helper()
	var g model.AccessGrant
	if err := db.DB.NewSelect().Model(&g).Where("id = ?", id).Scan(context.Background()); err != nil {
		t.Fatalf("load grant %s: %v", id, err)
	}
	return &g
}

func approxDuration(t *testing.T, got, want time.Duration, tol time.Duration, label string) {
	t.Helper()
	if got < want-tol || got > want+tol {
		t.Fatalf("%s: got %v want ~%v (±%v)", label, got, want, tol)
	}
}

func TestProvisionCycleDays(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	node := seedV3Node(t, "CD-CYCLE", "ep-cycle-01", "vless")
	seedV3Binding(t, node.ID)

	// 带 cycleDays=30、durationDays=365：重置周期 30 天、首个重置点=创建+30d。
	body := provisionBody("ORD-cd-365", "ep-cycle-01")
	body["durationDays"] = 365
	body["cycleDays"] = 30
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", body)
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision cycleDays: %d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)
	g := loadGrantByID(t, subID)
	if g.CycleSeconds != 30*86400 {
		t.Fatalf("CycleSeconds=%d want %d", g.CycleSeconds, 30*86400)
	}
	if g.ExpiresAt == nil || g.TrafficResetAt == nil {
		t.Fatalf("missing expires/reset: %+v", g)
	}
	approxDuration(t, g.ExpiresAt.Sub(g.CreatedAt), 365*24*time.Hour, 5*time.Second, "expires-created")
	approxDuration(t, g.TrafficResetAt.Sub(g.CreatedAt), 30*24*time.Hour, 5*time.Second, "reset-created")
	if !g.TrafficResetAt.Before(*g.ExpiresAt) {
		t.Fatalf("reset should be before expires: reset=%v expires=%v", g.TrafficResetAt, g.ExpiresAt)
	}
	t.Logf("PASS provision cycleDays sub=%s cycleSeconds=%d", subID, g.CycleSeconds)

	// 缺省 cycleDays：与旧行为一致（CycleSeconds=整段、重置点=到期）。
	body = provisionBody("ORD-cd-default", "ep-cycle-01") // durationDays=30
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", body)
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision default: %d %s", w.Code, w.Body.String())
	}
	subID = decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)
	g = loadGrantByID(t, subID)
	if g.CycleSeconds != 30*86400 {
		t.Fatalf("default CycleSeconds=%d want %d", g.CycleSeconds, 30*86400)
	}
	if g.TrafficResetAt == nil || g.ExpiresAt == nil || !g.TrafficResetAt.Equal(*g.ExpiresAt) {
		t.Fatalf("default reset should equal expires: reset=%v expires=%v", g.TrafficResetAt, g.ExpiresAt)
	}
	t.Logf("PASS provision default sub=%s", subID)

	// cycleDays=0 → 40001 拒绝。
	body = provisionBody("ORD-cd-zero", "ep-cycle-01")
	body["cycleDays"] = 0
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", body)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "40001") {
		t.Fatalf("cycleDays=0 should be 40001, got %d %s", w.Code, w.Body.String())
	}
	t.Logf("PASS provision cycleDays=0 rejected")
}

func TestExtendCycleDays(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	node := seedV3Node(t, "CD-EXT", "ep-cycle-ext-01", "vless")
	seedV3Binding(t, node.ID)
	ctx := context.Background()

	body := provisionBody("ORD-cd-ext", "ep-cycle-ext-01") // durationDays=30
	body["cycleDays"] = 30
	w := doService(t, r, "POST", "/api/service/subscriptions/provision", body)
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision: %d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]any)["subscriptionId"].(string)
	before := loadGrantByID(t, subID)
	if before.ExpiresAt == nil || before.TrafficResetAt == nil {
		t.Fatalf("provisioned grant missing expires/reset")
	}
	oldExpires := *before.ExpiresAt
	oldReset := *before.TrafficResetAt

	// active/pending 续费带 cycleDays：CycleSeconds 切子周期、已有重置点保持不动（保住存量周期）。
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/extend",
		map[string]any{"durationDays": 365, "cycleDays": 30, "externalOrderNo": "ORD-cd-ext-renew-1"})
	if w.Code != http.StatusOK {
		t.Fatalf("extend cycleDays: %d %s", w.Code, w.Body.String())
	}
	after := loadGrantByID(t, subID)
	if after.CycleSeconds != 30*86400 {
		t.Fatalf("extend CycleSeconds=%d want %d", after.CycleSeconds, 30*86400)
	}
	approxDuration(t, after.ExpiresAt.Sub(oldExpires), 365*24*time.Hour, 5*time.Second, "extend expires delta")
	if after.TrafficResetAt == nil || after.TrafficResetAt.Sub(oldReset) > 2*time.Second || oldReset.Sub(*after.TrafficResetAt) > 2*time.Second {
		t.Fatalf("active extend should keep reset point: before=%v after=%v", oldReset, after.TrafficResetAt)
	}
	t.Logf("PASS extend cycleDays active sub=%s", subID)

	// extend cycleDays=0 → 40001。
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/extend",
		map[string]any{"durationDays": 30, "cycleDays": 0, "externalOrderNo": "ORD-cd-ext-renew-bad"})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "40001") {
		t.Fatalf("extend cycleDays=0 should be 40001, got %d %s", w.Code, w.Body.String())
	}

	// 过期续费带 cycleDays：救回 active、用量清零、重置点=now+一个周期（base=now）。
	past := time.Now().UTC().Add(-time.Hour)
	created := past.Add(-30 * 24 * time.Hour)
	expired := &model.AccessGrant{
		ID: "grant-cd-expired", UserID: 1, EndpointID: node.ID, CredentialID: "cred-cd-expired",
		Status: "active", ExpiresAt: &past, TrafficResetAt: &past,
		CycleSeconds: 30 * 86400, CycleQuotaBytes: 1000000, TrafficQuotaBytes: 1000000,
		TrafficUsedBytes: 12345, CreatedAt: created, UpdatedAt: created,
	}
	if _, err := db.DB.NewInsert().Model(expired).Exec(ctx); err != nil {
		t.Fatalf("insert expired grant: %v", err)
	}
	callStart := time.Now().UTC()
	w = doService(t, r, "POST", "/api/service/subscriptions/grant-cd-expired/extend",
		map[string]any{"durationDays": 365, "cycleDays": 30, "externalOrderNo": "ORD-cd-expired-renew-1"})
	if w.Code != http.StatusOK {
		t.Fatalf("extend expired cycleDays: %d %s", w.Code, w.Body.String())
	}
	callEnd := time.Now().UTC()
	g := loadGrantByID(t, "grant-cd-expired")
	if g.Status != model.AccessGrantStatusActive {
		t.Fatalf("expired extend status=%s want active", g.Status)
	}
	if g.TrafficUsedBytes != 0 {
		t.Fatalf("expired extend used=%d want 0", g.TrafficUsedBytes)
	}
	if g.CycleSeconds != 30*86400 {
		t.Fatalf("expired extend CycleSeconds=%d want %d", g.CycleSeconds, 30*86400)
	}
	if g.TrafficResetAt == nil || g.TrafficResetAt.Before(callStart.Add(30*24*time.Hour).Add(-2*time.Second)) || g.TrafficResetAt.After(callEnd.Add(30*24*time.Hour).Add(2*time.Second)) {
		t.Fatalf("expired extend reset=%v want ~call+30d", g.TrafficResetAt)
	}
	if g.ExpiresAt == nil || g.ExpiresAt.Before(callStart.Add(365*24*time.Hour).Add(-2*time.Second)) || g.ExpiresAt.After(callEnd.Add(365*24*time.Hour).Add(2*time.Second)) {
		t.Fatalf("expired extend expires=%v want ~call+365d", g.ExpiresAt)
	}
	t.Logf("PASS extend cycleDays expired grant-cd-expired")
}

func TestGrantDurationDaysDisplay(t *testing.T) {
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	long := created.Add(365 * 24 * time.Hour)
	if got := grantDurationDays(&model.AccessGrant{CreatedAt: created, ExpiresAt: &long, CycleSeconds: 30 * 86400}); got != 365 {
		t.Fatalf("cycleDays grant display=%d want 365", got)
	}
	if got := grantDurationDays(&model.AccessGrant{CreatedAt: created, CycleSeconds: 30 * 86400}); got != 30 {
		t.Fatalf("fallback display=%d want 30", got)
	}
	past := created.Add(-time.Hour)
	if got := grantDurationDays(&model.AccessGrant{CreatedAt: created, ExpiresAt: &past, CycleSeconds: 7 * 86400}); got != 7 {
		t.Fatalf("anomaly fallback display=%d want 7", got)
	}
}
