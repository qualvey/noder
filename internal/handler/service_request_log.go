package handler

// Mall 侧全量请求审计：/api/service/* 经 ServiceRequestLogMiddleware 落库到
// service_request_logs，控制台经 /api/admin/service-request-logs 可见。
// 设计取舍：
//   - 只记 HTTP 层事实（method/route/status/latency/IP），不记请求体（体积+敏感信息）；
//     业务语义仍由 service_release_logs（logReleaseAttempt）承载；
//   - 只记路由模板 + 非敏感路径参数（{id}/{nodeId}），{token} 等用户凭证永不入库；
//   - GOST 母机热同步（auth-list）高频轮询，排除在外以免淹没 Mall 请求；
//   - best-effort：入库失败只记 WARN，不影响主流程；
//   - 留存由 StartServiceRequestLogJanitor 按天清扫（默认 30 天，app_settings 可配）。

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/uptrace/bun"
	"noder/internal/db"
	"noder/internal/logger"
	"noder/internal/model"
)

// serviceRequestLogSkip 跳过审计的高频机器同步路由（非 Mall 业务请求）。
var serviceRequestLogSkip = map[string]bool{
	"/api/service/socks5/nodes/{nodeId}/auth-list": true,
}

const serviceRequestLogBodyLimit = 16 * 1024

type statusCaptureWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
	limit  int
}

func (w *statusCaptureWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCaptureWriter) Write(p []byte) (int, error) {
	if w.limit > 0 {
		remain := w.limit - w.body.Len()
		if remain > 0 {
			if len(p) <= remain {
				_, _ = w.body.Write(p)
			} else {
				_, _ = w.body.Write(p[:remain])
			}
		}
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusCaptureWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func captureRequestBody(r *http.Request, limit int) (*string, error) {
	if r.Body == nil {
		return nil, nil
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "multipart/form-data") || strings.Contains(ct, "application/octet-stream") {
		s := "[binary body omitted]"
		return &s, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(limit+1)))
	if err != nil {
		return nil, err
	}
	// Restore consumed bytes for downstream handler; keep remaining stream unread.
	orig := r.Body
	r.Body = struct {
		io.Reader
		io.Closer
	}{Reader: io.MultiReader(bytes.NewReader(body), orig), Closer: orig}
	return sanitizeCapturedBody(body, limit, ct), nil
}

func sanitizeCapturedBody(body []byte, limit int, contentType string) *string {
	if len(body) == 0 {
		return nil
	}
	truncated := len(body) > limit
	if truncated {
		body = body[:limit]
	}
	s := string(body)
	if strings.Contains(contentType, "json") || json.Valid([]byte(s)) {
		s = redactSensitiveJSON([]byte(s))
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if truncated {
		s += "\n...[truncated]"
	}
	return &s
}

func redactSensitiveJSON(body []byte) string {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return string(body)
	}
	redactSensitiveValue(v)
	out, err := json.Marshal(v)
	if err != nil {
		return string(body)
	}
	return string(out)
}

func redactSensitiveValue(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			lk := strings.ToLower(k)
			if strings.Contains(lk, "password") || strings.Contains(lk, "secret") || strings.Contains(lk, "authorization") || strings.Contains(lk, "cookie") || strings.Contains(lk, "private_key") || strings.Contains(lk, "privatekey") || lk == "token" || lk == "access_token" || lk == "refresh_token" || lk == "api_key" || lk == "apikey" {
				x[k] = "[REDACTED]"
				continue
			}
			redactSensitiveValue(val)
		}
	case []any:
		for _, it := range x {
			redactSensitiveValue(it)
		}
	}
}



// ServiceRequestLogMiddleware 审计 /api/service 全量请求。挂在
// RegisterServiceRoutes 的 /api/service 分组上（鉴权与否都记）。
func ServiceRequestLogMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// X-Request-ID：Mall 自带则透传，否则复用全局 RequestID 中间件的，
		// 都没有则生成并回给调用方，便于双边对账。
		rid := requestIDFromRequest(r)
		if rid == nil {
			if v := strings.TrimSpace(middleware.GetReqID(r.Context())); v != "" {
				rid = &v
			} else {
				v := "req_" + randomHex(8)
				rid = &v
			}
		}
		w.Header().Set("X-Request-ID", *rid)
		ip := callerIPFromRequest(r)

		reqBody, reqBodyErr := captureRequestBody(r, serviceRequestLogBodyLimit)
		if reqBodyErr != nil {
			logger.WarnContext(r.Context(), "service request log capture request body failed", "error", reqBodyErr)
		}

		start := time.Now()
		cw := &statusCaptureWriter{ResponseWriter: w, status: http.StatusOK, limit: serviceRequestLogBodyLimit}
		next.ServeHTTP(cw, r)
		latency := time.Since(start).Milliseconds()
		status := cw.status

		// 注意：chi 嵌套路由的完整 pattern 要在 handler 执行后才就绪，
		// 此处取值才能拿到 /api/service/subscriptions/{id} 而非挂载前缀。
		route := ""
		if rc := chi.RouteContext(r.Context()); rc != nil {
			route = rc.RoutePattern()
		}
		if serviceRequestLogSkip[route] {
			return
		}
		if route == "" {
			route = r.Method + " /api/service/*unmatched"
		} else {
			route = r.Method + " " + route
		}
		// 非敏感资源标识：订阅/订单号、节点；{token} 是用户凭证，绝不入库。
		var resource *string
		for _, k := range []string{"id", "nodeId", "externalOrderNo"} {
			if v := strings.TrimSpace(chi.URLParam(r, k)); v != "" {
				resource = &v
				break
			}
		}

		respCT := strings.ToLower(cw.Header().Get("Content-Type"))
		respBody := sanitizeCapturedBody(cw.body.Bytes(), serviceRequestLogBodyLimit, respCT)

		rec := &model.ServiceRequestLog{
			Method:       r.Method,
			Route:        route,
			Resource:     resource,
			CallerIP:     ip,
			RequestID:    rid,
			HttpStatus:   status,
			LatencyMs:    latency,
			RequestBody:  reqBody,
			ResponseBody: respBody,
			CreatedAt:    time.Now().UTC(),
		}
		// 响应已发出：用独立 ctx + 短超时入库，入库失败不影响主流程。
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := db.DB.NewInsert().Model(rec).Exec(ctx); err != nil {
			logger.WarnContext(ctx, "service request log insert failed",
				"route", route, "http_status", status, "error", err)
		}
	})
}

// RegisterServiceRequestLogRoutes 管理台读取 Mall 请求审计日志（X-Admin-Token）。
func RegisterServiceRequestLogRoutes(r chi.Router) {
	r.Route("/api/admin/service-request-logs", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Get("/", ListServiceRequestLogs)
		r.Get("/stats", GetServiceRequestLogStats)
	})
}

type serviceRequestLogItem struct {
	ID           int64   `json:"id"`
	Method       string  `json:"method"`
	Route        string  `json:"route"`
	Resource     *string `json:"resource,omitempty"`
	CallerIP     string  `json:"caller_ip"`
	RequestID    *string `json:"request_id,omitempty"`
	HttpStatus   int     `json:"http_status"`
	LatencyMs    int64   `json:"latency_ms"`
	RequestBody  *string `json:"request_body,omitempty"`
	ResponseBody *string `json:"response_body,omitempty"`
	CreatedAt    string  `json:"created_at"`
}

// ListServiceRequestLogs GET /api/admin/service-request-logs
// Query: page, limit|page_size, route, resource, http_status, caller_ip, request_id,
// since, until。since/until 复用发放日志的时间解析（RFC3339/YYYY-MM-DD/epoch）。
func ListServiceRequestLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	page, _ := strconv.Atoi(strings.TrimSpace(q.Get("page")))
	limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
	if limit == 0 {
		if v := strings.TrimSpace(q.Get("page_size")); v != "" {
			limit, _ = strconv.Atoi(v)
		}
	}
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := (page - 1) * limit

	route := strings.TrimSpace(q.Get("route"))
	resource := strings.TrimSpace(q.Get("resource"))
	callerIP := strings.TrimSpace(q.Get("caller_ip"))
	requestID := strings.TrimSpace(q.Get("request_id"))
	httpStatusStr := strings.TrimSpace(q.Get("http_status"))
	sinceStr := strings.TrimSpace(q.Get("since"))
	untilStr := strings.TrimSpace(q.Get("until"))

	var httpStatus int
	hasStatus := false
	if httpStatusStr != "" {
		if v, err := strconv.Atoi(httpStatusStr); err == nil {
			httpStatus = v
			hasStatus = true
		} else {
			RespondError(w, http.StatusBadRequest, "invalid http_status")
			return
		}
	}
	since := parseReleaseLogTime(sinceStr, true)
	until := parseReleaseLogTime(untilStr, false)
	if sinceStr != "" && since == nil {
		RespondError(w, http.StatusBadRequest, "invalid since (expect RFC3339 or YYYY-MM-DD or epoch)")
		return
	}
	if untilStr != "" && until == nil {
		RespondError(w, http.StatusBadRequest, "invalid until (expect RFC3339 or YYYY-MM-DD or epoch)")
		return
	}
	if since != nil && until != nil && since.After(*until) {
		RespondError(w, http.StatusBadRequest, "since must be <= until")
		return
	}

	applyFilters := func(sel *bun.SelectQuery) *bun.SelectQuery {
		if route != "" {
			sel = sel.Where("service_request_log.route LIKE ?", "%"+route+"%")
		}
		if resource != "" {
			sel = sel.Where("service_request_log.resource LIKE ?", "%"+resource+"%")
		}
		if callerIP != "" {
			sel = sel.Where("service_request_log.caller_ip LIKE ?", "%"+callerIP+"%")
		}
		if requestID != "" {
			sel = sel.Where("service_request_log.request_id = ?", requestID)
		}
		if hasStatus {
			sel = sel.Where("service_request_log.http_status = ?", httpStatus)
		}
		if since != nil {
			sel = sel.Where("service_request_log.created_at >= ?", *since)
		}
		if until != nil {
			sel = sel.Where("service_request_log.created_at <= ?", *until)
		}
		return sel
	}

	ctx := r.Context()
	var total int
	countSel := db.DB.NewSelect().Model((*model.ServiceRequestLog)(nil)).Column("id")
	if n, err := applyFilters(countSel).Count(ctx); err != nil {
		RespondServiceError(w, http.StatusInternalServerError, "failed to count service request logs")
		return
	} else {
		total = n
	}
	var rows []model.ServiceRequestLog
	sel := db.DB.NewSelect().Model(&rows).Order("created_at DESC", "id DESC").Offset(offset).Limit(limit)
	if err := applyFilters(sel).Scan(ctx); err != nil {
		RespondServiceError(w, http.StatusInternalServerError, "failed to list service request logs")
		return
	}
	items := make([]serviceRequestLogItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, serviceRequestLogItem{
			ID: row.ID, Method: row.Method, Route: row.Route, Resource: row.Resource,
			CallerIP: row.CallerIP, RequestID: row.RequestID,
			HttpStatus: row.HttpStatus, LatencyMs: row.LatencyMs,
			RequestBody: row.RequestBody, ResponseBody: row.ResponseBody,
			CreatedAt: row.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	totalPages := 0
	if limit > 0 {
		totalPages = (total + limit - 1) / limit
	}
	RespondServiceSuccess(w, map[string]any{
		"items": items, "total": total, "page": page, "limit": limit, "total_pages": totalPages,
	})
}

// GetServiceRequestLogStats GET /api/admin/service-request-logs/stats
// 返回总量 + 按状态族计数（2xx/4xx/5xx），支持 since/until。
func GetServiceRequestLogStats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sinceStr := strings.TrimSpace(q.Get("since"))
	untilStr := strings.TrimSpace(q.Get("until"))
	since := parseReleaseLogTime(sinceStr, true)
	until := parseReleaseLogTime(untilStr, false)
	if sinceStr != "" && since == nil {
		RespondError(w, http.StatusBadRequest, "invalid since (expect RFC3339 or YYYY-MM-DD or epoch)")
		return
	}
	if untilStr != "" && until == nil {
		RespondError(w, http.StatusBadRequest, "invalid until (expect RFC3339 or YYYY-MM-DD or epoch)")
		return
	}

	ctx := r.Context()
	count := func(extra string, args ...any) int {
		sel := db.DB.NewSelect().Model((*model.ServiceRequestLog)(nil)).Column("id")
		if since != nil {
			sel = sel.Where("service_request_log.created_at >= ?", *since)
		}
		if until != nil {
			sel = sel.Where("service_request_log.created_at <= ?", *until)
		}
		if extra != "" {
			sel = sel.Where(extra, args...)
		}
		n, err := sel.Count(ctx)
		if err != nil {
			return 0
		}
		return n
	}
	total := count("")
	RespondServiceSuccess(w, map[string]any{
		"total":       total,
		"success_2xx": count("service_request_log.http_status >= ? AND service_request_log.http_status < ?", 200, 300),
		"client_4xx":  count("service_request_log.http_status >= ? AND service_request_log.http_status < ?", 400, 500),
		"server_5xx":  count("service_request_log.http_status >= ? AND service_request_log.http_status < ?", 500, 600),
	})
}

// serviceRequestLogRetentionDays 留存天数（app_settings 可配，默认 30 天）。
func serviceRequestLogRetentionDays(ctx context.Context) int {
	var s model.AppSetting
	if err := db.DB.NewSelect().Model(&s).Where("key = ?", "service_request_log_retention_days").Scan(ctx); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(s.Value)); err == nil && n >= 1 {
			return n
		}
	}
	return 30
}

// StartServiceRequestLogJanitor 按天清扫过期审计日志（main 里与其他 worker 并排启动）。
func StartServiceRequestLogJanitor(ctx context.Context) {
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	purge := func() {
		days := serviceRequestLogRetentionDays(ctx)
		cutoff := time.Now().UTC().AddDate(0, 0, -days)
		res, err := db.DB.NewDelete().Model((*model.ServiceRequestLog)(nil)).
			Where("created_at < ?", cutoff).Exec(ctx)
		if err != nil {
			logger.WarnContext(ctx, "service request log purge failed", "error", err)
			return
		}
		if n, _ := res.RowsAffected(); n > 0 {
			logger.InfoContext(ctx, "service request log purged", "deleted", n, "retention_days", days)
		}
	}
	purge()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			purge()
		}
	}
}
