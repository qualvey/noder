package handler

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/uptrace/bun"
	"noder/internal/contract"
	"noder/internal/db"
	"noder/internal/logger"
	"noder/internal/model"
)

// RecordRequestLog  best-effort 入库一条请求审计日志，不影响主流程。
// source: mall | agent | noder；direction: inbound | outbound。
func RecordRequestLog(source, direction, method, route string, resource *string, callerIP string, requestID *string, httpStatus int, latencyMs int64, requestBody, responseBody *string) {
	rec := &model.RequestLog{
		Source:       source,
		Direction:    direction,
		Method:       method,
		Route:        route,
		Resource:     resource,
		CallerIP:     callerIP,
		RequestID:    requestID,
		HttpStatus:   httpStatus,
		LatencyMs:    latencyMs,
		RequestBody:  requestBody,
		ResponseBody: responseBody,
		CreatedAt:    time.Now().UTC(),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := db.DB.NewInsert().Model(rec).Exec(ctx); err != nil {
		logger.WarnContext(ctx, "request log insert failed",
			"source", source, "direction", direction, "route", route, "http_status", httpStatus, "error", err)
	}
}

// requestLogItem 对外返回的精简项（不暴露敏感信息）。
type requestLogItem struct {
	ID           int64   `json:"id"`
	Source       string  `json:"source"`
	Direction    string  `json:"direction"`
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

// RegisterRequestLogRoutes 管理台读取统一请求审计日志（X-Admin-Token）。
// 支持 source/direction/method/route/resource/http_status/caller_ip/request_id/since/until 筛选。
func RegisterRequestLogRoutes(r chi.Router) {
	r.Route("/api/admin/request-logs", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Get("/", ListRequestLogs)
		r.Get("/stats", GetRequestLogStats)
	})
}

// buildRequestLogSelector 将查询参数应用到选择器，返回 (selector, page, limit, offset)。
func buildRequestLogSelector(q url.Values, sel *bun.SelectQuery) (*bun.SelectQuery, int, int, int, error) {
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

	source := strings.TrimSpace(q.Get("source"))
	direction := strings.TrimSpace(q.Get("direction"))
	method := strings.TrimSpace(q.Get("method"))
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
			return nil, 0, 0, 0, &contract.APIError{StatusCode: http.StatusBadRequest, Detail: "invalid http_status"}
		}
	}
	since := parseReleaseLogTime(sinceStr, true)
	until := parseReleaseLogTime(untilStr, false)
	if sinceStr != "" && since == nil {
		return nil, 0, 0, 0, &contract.APIError{StatusCode: http.StatusBadRequest, Detail: "invalid since (expect RFC3339 or YYYY-MM-DD or epoch)"}
	}
	if untilStr != "" && until == nil {
		return nil, 0, 0, 0, &contract.APIError{StatusCode: http.StatusBadRequest, Detail: "invalid until (expect RFC3339 or YYYY-MM-DD or epoch)"}
	}
	if since != nil && until != nil && since.After(*until) {
		return nil, 0, 0, 0, &contract.APIError{StatusCode: http.StatusBadRequest, Detail: "since must be <= until"}
	}

	if source != "" {
		sel = sel.Where("request_log.source = ?", source)
	}
	if direction != "" {
		sel = sel.Where("request_log.direction = ?", direction)
	}
	if method != "" {
		sel = sel.Where("request_log.method = ?", method)
	}
	if route != "" {
		sel = sel.Where("request_log.route LIKE ?", "%"+route+"%")
	}
	if resource != "" {
		sel = sel.Where("request_log.resource LIKE ?", "%"+resource+"%")
	}
	if callerIP != "" {
		sel = sel.Where("request_log.caller_ip LIKE ?", "%"+callerIP+"%")
	}
	if requestID != "" {
		sel = sel.Where("request_log.request_id = ?", requestID)
	}
	if hasStatus {
		sel = sel.Where("request_log.http_status = ?", httpStatus)
	}
	if since != nil {
		sel = sel.Where("request_log.created_at >= ?", *since)
	}
	if until != nil {
		sel = sel.Where("request_log.created_at <= ?", *until)
	}
	return sel, page, limit, offset, nil
}

// buildRequestLogCountSelector 为 count 查询应用相同的过滤条件。
func buildRequestLogCountSelector(q url.Values, sel *bun.SelectQuery) *bun.SelectQuery {
	if v := strings.TrimSpace(q.Get("source")); v != "" {
		sel = sel.Where("request_log.source = ?", v)
	}
	if v := strings.TrimSpace(q.Get("direction")); v != "" {
		sel = sel.Where("request_log.direction = ?", v)
	}
	if v := strings.TrimSpace(q.Get("method")); v != "" {
		sel = sel.Where("request_log.method = ?", v)
	}
	if v := strings.TrimSpace(q.Get("route")); v != "" {
		sel = sel.Where("request_log.route LIKE ?", "%"+v+"%")
	}
	if v := strings.TrimSpace(q.Get("resource")); v != "" {
		sel = sel.Where("request_log.resource LIKE ?", "%"+v+"%")
	}
	if v := strings.TrimSpace(q.Get("caller_ip")); v != "" {
		sel = sel.Where("request_log.caller_ip LIKE ?", "%"+v+"%")
	}
	if v := strings.TrimSpace(q.Get("request_id")); v != "" {
		sel = sel.Where("request_log.request_id = ?", v)
	}
	if v := strings.TrimSpace(q.Get("http_status")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			sel = sel.Where("request_log.http_status = ?", n)
		}
	}
	if v := strings.TrimSpace(q.Get("since")); v != "" {
		if t := parseReleaseLogTime(v, true); t != nil {
			sel = sel.Where("request_log.created_at >= ?", *t)
		}
	}
	if v := strings.TrimSpace(q.Get("until")); v != "" {
		if t := parseReleaseLogTime(v, false); t != nil {
			sel = sel.Where("request_log.created_at <= ?", *t)
		}
	}
	return sel
}

// ListRequestLogs GET /api/admin/request-logs
func ListRequestLogs(w http.ResponseWriter, r *http.Request) {
	var rows []model.RequestLog
	sel, page, limit, offset, err := buildRequestLogSelector(r.URL.Query(), db.DB.NewSelect().Model(&rows))
	if err != nil {
		RespondServiceError(w, err.(*contract.APIError).StatusCode, err.(*contract.APIError).Detail)
		return
	}
	ctx := r.Context()
	countSel := buildRequestLogCountSelector(r.URL.Query(), db.DB.NewSelect().Model((*model.RequestLog)(nil)).Column("id"))
	var total int
	if n, err := countSel.Count(ctx); err != nil {
		RespondServiceError(w, http.StatusInternalServerError, "failed to count request logs")
		return
	} else {
		total = n
	}
	sel = sel.Order("created_at DESC", "id DESC").Offset(offset).Limit(limit)
	if err := sel.Scan(ctx); err != nil {
		RespondServiceError(w, http.StatusInternalServerError, "failed to list request logs")
		return
	}
	items := make([]requestLogItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, requestLogItem{
			ID: row.ID, Source: row.Source, Direction: row.Direction, Method: row.Method, Route: row.Route,
			Resource: row.Resource, CallerIP: row.CallerIP, RequestID: row.RequestID,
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

// GetRequestLogStats GET /api/admin/request-logs/stats
func GetRequestLogStats(w http.ResponseWriter, r *http.Request) {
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
	if since != nil && until != nil && since.After(*until) {
		RespondError(w, http.StatusBadRequest, "since must be <= until")
		return
	}

	ctx := r.Context()
	count := func(extra string, args ...any) int {
		sel := db.DB.NewSelect().Model((*model.RequestLog)(nil)).Column("id")
		if since != nil {
			sel = sel.Where("request_log.created_at >= ?", *since)
		}
		if until != nil {
			sel = sel.Where("request_log.created_at <= ?", *until)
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

	RespondServiceSuccess(w, map[string]any{
		"total":       count(""),
		"mall_in":     count("request_log.source = ? AND request_log.direction = ?", "mall", "inbound"),
		"agent_in":    count("request_log.source = ? AND request_log.direction = ?", "agent", "inbound"),
		"noder_out":   count("request_log.source = ? AND request_log.direction = ?", "noder", "outbound"),
		"success_2xx": count("request_log.http_status >= ? AND request_log.http_status < ?", 200, 300),
		"client_4xx":  count("request_log.http_status >= ? AND request_log.http_status < ?", 400, 500),
		"server_5xx":  count("request_log.http_status >= ? AND request_log.http_status < ?", 500, 600),
	})
}
