package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"noder/internal/db"
	"noder/internal/model"
)

// Mall 侧全量请求审计：所有 /api/service 请求落库（除 GOST 热同步），
// 控制台可查；{token} 等凭证永不入库。
func TestServiceRequestLogMiddleware(t *testing.T) {
	r, cleanup := setupServiceTest(t)
	defer cleanup()
	RegisterServiceRequestLogRoutes(r)
	ctx := context.Background()

	// 1. register + provision(202) + 对账 + revoke：一串 Mall 典型调用
	w := doService(t, r, "POST", "/api/service/users/register", map[string]interface{}{
		"external_id": "mall_u_srl", "name": "mall_u_srl",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("register %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("X-Request-ID") == "" {
		t.Fatalf("X-Request-ID should be echoed back")
	}

	node := seedV3Node(t, "SRL-HK-01", "ep-srl-hk-01", "vless")
	seedV3Binding(t, node.ID)
	w = doService(t, r, "POST", "/api/service/subscriptions/provision", provisionBody("ORD-srl-001", "ep-srl-hk-01"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("provision %d %s", w.Code, w.Body.String())
	}
	subID := decodeData(t, w)["data"].(map[string]interface{})["subscriptionId"].(string)

	w = doService(t, r, "GET", "/api/service/subscriptions/"+subID, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get subscription %d %s", w.Code, w.Body.String())
	}
	w = doService(t, r, "POST", "/api/service/subscriptions/"+subID+"/revoke", map[string]interface{}{"reason": "test"})
	if w.Code != http.StatusOK {
		t.Fatalf("revoke %d %s", w.Code, w.Body.String())
	}

	var rows []model.ServiceRequestLog
	if err := db.DB.NewSelect().Model(&rows).Order("id ASC").Scan(ctx); err != nil {
		t.Fatalf("query request logs: %v", err)
	}
	if len(rows) < 4 {
		t.Fatalf("want >=4 request logs, got %d", len(rows))
	}
	byRoute := map[string]model.ServiceRequestLog{}
	for _, row := range rows {
		byRoute[row.Route] = row
	}
	for _, want := range []string{
		"POST /api/service/users/register",
		"POST /api/service/subscriptions/provision",
		"GET /api/service/subscriptions/{id}",
		"POST /api/service/subscriptions/{id}/revoke",
	} {
		row, ok := byRoute[want]
		if !ok {
			t.Fatalf("missing log for %s (have %v)", want, keysOf(byRoute))
		}
		if row.RequestID == nil || *row.RequestID == "" {
			t.Fatalf("request_id missing for %s", want)
		}
		if row.CallerIP == "" || row.LatencyMs < 0 {
			t.Fatalf("bad log row for %s: %+v", want, row)
		}
	}
	// {id} 非敏感参数可查；provision 202 正常记录
	if got := byRoute["POST /api/service/subscriptions/provision"]; got.HttpStatus != http.StatusAccepted {
		t.Fatalf("provision log status should be 202: %+v", got)
	}
	if got := byRoute["GET /api/service/subscriptions/{id}"]; got.Resource == nil || *got.Resource != subID {
		t.Fatalf("resource should carry subscription id: %+v", got)
	}

	// 2. {token} 凭证路由：记模板，不记原文
	w = doService(t, r, "POST", "/api/service/users/some-secret-token/credentials", map[string]interface{}{"node_tag": "x"})
	_ = w
	for _, row := range mustRequestLogs(t) {
		if strings.Contains(row.Route, "some-secret-token") {
			t.Fatalf("user token leaked into route: %+v", row)
		}
		if row.Resource != nil && strings.Contains(*row.Resource, "some-secret-token") {
			t.Fatalf("user token leaked into resource: %+v", row)
		}
	}

	// 3. GOST 母机热同步排除在外（高频轮询，不淹没 Mall 日志）
	before := countRequestLogs(t)
	w = doService(t, r, "GET", "/api/service/socks5/nodes/1/auth-list", nil)
	_ = w
	if after := countRequestLogs(t); after != before {
		t.Fatalf("gost auth-list should be skipped, before=%d after=%d", before, after)
	}

	// 4. 控制台可查：列表 + route 过滤 + stats
	w = doAdmin(t, r, "GET", "/api/admin/service-request-logs?route=provision", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("admin list %d %s", w.Code, w.Body.String())
	}
	if total := decodeData(t, w)["data"].(map[string]interface{})["total"].(float64); total < 1 {
		t.Fatalf("route filter should match provision: %s", w.Body.String())
	}
	w = doAdmin(t, r, "GET", "/api/admin/service-request-logs/stats", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("admin stats %d %s", w.Code, w.Body.String())
	}
	st := decodeData(t, w)["data"].(map[string]interface{})
	if st["total"].(float64) < 4 || st["success_2xx"].(float64) < 4 {
		t.Fatalf("bad stats: %s", w.Body.String())
	}
}

func mustRequestLogs(t *testing.T) []model.ServiceRequestLog {
	t.Helper()
	var rows []model.ServiceRequestLog
	if err := db.DB.NewSelect().Model(&rows).Order("id ASC").Scan(context.Background()); err != nil {
		t.Fatalf("query request logs: %v", err)
	}
	return rows
}

func countRequestLogs(t *testing.T) int {
	t.Helper()
	n, err := db.DB.NewSelect().Model((*model.ServiceRequestLog)(nil)).Count(context.Background())
	if err != nil {
		t.Fatalf("count request logs: %v", err)
	}
	return n
}

func keysOf(m map[string]model.ServiceRequestLog) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}
