package handler

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"noder/internal/db"
	"noder/internal/model"
)

// RegisterWebhookEventRoutes exposes admin-facing read + retry APIs for webhook_events.
// webhook_events 有写无读是当前盲区：sendDueWebhooks 只打日志，控制台看不到 pending/retry/failed。
func RegisterWebhookEventRoutes(r chi.Router) {
	r.Route("/api/admin/webhook-events", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Get("/", ListWebhookEvents)
		r.Get("/stats", GetWebhookEventStats)
		r.Get("/{id}", GetWebhookEvent)
		r.Post("/{id}/retry", RetryWebhookEvent)
		r.Post("/retry", BulkRetryWebhookEvents)
	})
}

type webhookEventItem struct {
	ID              int64      `json:"id"`
	EventID         string     `json:"event_id"`
	EventType       string     `json:"event_type"`
	SubscriptionID  string     `json:"subscription_id"`
	ExternalOrderNo *string    `json:"external_order_no,omitempty"`
	Status          string     `json:"status"`
	Attempts        int        `json:"attempts"`
	NextRetryAt     *time.Time `json:"next_retry_at,omitempty"`
	LastError       *string    `json:"last_error,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type webhookEventDetail struct {
	webhookEventItem
	Payload string `json:"payload"`
}

func toWebhookItem(ev *model.WebhookEvent) webhookEventItem {
	return webhookEventItem{
		ID:              ev.ID,
		EventID:         ev.EventID,
		EventType:       ev.EventType,
		SubscriptionID:  ev.SubscriptionID,
		ExternalOrderNo: ev.ExternalOrderNo,
		Status:          ev.Status,
		Attempts:        ev.Attempts,
		NextRetryAt:     ev.NextRetryAt,
		LastError:       ev.LastError,
		CreatedAt:       ev.CreatedAt,
		UpdatedAt:       ev.UpdatedAt,
	}
}

// ListWebhookEvents GET /api/admin/webhook-events
// Query: page, limit, status, event_type, subscription_id, external_order_no, q
func ListWebhookEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(strings.TrimSpace(q.Get("page")))
	limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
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

	status := strings.TrimSpace(q.Get("status"))
	eventType := strings.TrimSpace(q.Get("event_type"))
	subscriptionID := strings.TrimSpace(q.Get("subscription_id"))
	externalOrderNo := strings.TrimSpace(q.Get("external_order_no"))
	keyword := strings.TrimSpace(q.Get("q"))

	buildFiltered := func() (int, []*model.WebhookEvent, error) {
		countSel := db.DB.NewSelect().Model((*model.WebhookEvent)(nil))
		listSel := db.DB.NewSelect().Model((*model.WebhookEvent)(nil))
		if status != "" {
			countSel = countSel.Where("webhook_event.status = ?", status)
			listSel = listSel.Where("webhook_event.status = ?", status)
		}
		if eventType != "" {
			countSel = countSel.Where("webhook_event.event_type = ?", eventType)
			listSel = listSel.Where("webhook_event.event_type = ?", eventType)
		}
		if subscriptionID != "" {
			countSel = countSel.Where("webhook_event.subscription_id = ?", subscriptionID)
			listSel = listSel.Where("webhook_event.subscription_id = ?", subscriptionID)
		}
		if externalOrderNo != "" {
			countSel = countSel.Where("webhook_event.external_order_no = ?", externalOrderNo)
			listSel = listSel.Where("webhook_event.external_order_no = ?", externalOrderNo)
		}
		if keyword != "" {
			kw := "%" + keyword + "%"
			cond := "(webhook_event.event_id LIKE ? OR webhook_event.subscription_id LIKE ? OR webhook_event.external_order_no LIKE ? OR webhook_event.last_error LIKE ?)"
			countSel = countSel.Where(cond, kw, kw, kw, kw)
			listSel = listSel.Where(cond, kw, kw, kw, kw)
		}
		total, err := countSel.Count(r.Context())
		if err != nil {
			return 0, nil, err
		}
		var rows []*model.WebhookEvent
		if err := listSel.OrderExpr("webhook_event.created_at DESC, webhook_event.id DESC").Limit(limit).Offset(offset).Scan(r.Context(), &rows); err != nil {
			return 0, nil, err
		}
		return total, rows, nil
	}

	total, rows, err := buildFiltered()
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	items := make([]webhookEventItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, toWebhookItem(row))
	}
	if items == nil {
		items = []webhookEventItem{}
	}
	totalPages := 0
	if limit > 0 {
		totalPages = (total + limit - 1) / limit
	}
	RespondJSON(w, http.StatusOK, map[string]interface{}{
		"code": 0, "message": "success",
		"data": map[string]interface{}{
			"items": items, "total": total, "page": page, "limit": limit, "total_pages": totalPages,
		},
	})
}

// GetWebhookEventStats GET /api/admin/webhook-events/stats
func GetWebhookEventStats(w http.ResponseWriter, r *http.Request) {
	countBy := func(status string) int {
		sel := db.DB.NewSelect().Model((*model.WebhookEvent)(nil))
		if status != "" {
			sel = sel.Where("webhook_event.status = ?", status)
		}
		n, _ := sel.Count(r.Context())
		return n
	}
	RespondJSON(w, http.StatusOK, map[string]interface{}{
		"code": 0, "message": "success",
		"data": map[string]interface{}{
			"total":   countBy(""),
			"pending": countBy("pending"),
			"retry":   countBy("retry"),
			"sent":    countBy("sent"),
			"failed":  countBy("failed"),
		},
	})
}

// GetWebhookEvent GET /api/admin/webhook-events/{id}（数字 id 或 event_id 都可）
func GetWebhookEvent(w http.ResponseWriter, r *http.Request) {
	idStr := strings.TrimSpace(chi.URLParam(r, "id"))
	if idStr == "" {
		RespondError(w, http.StatusBadRequest, "invalid id")
		return
	}
	var row model.WebhookEvent
	if id, err := strconv.ParseInt(idStr, 10, 64); err == nil {
		if err := db.DB.NewSelect().Model(&row).Where("id = ?", id).Scan(r.Context()); err != nil {
			RespondJSON(w, http.StatusNotFound, map[string]interface{}{"code": 40402, "error": "EVENT_NOT_FOUND", "message": "event not found"})
			return
		}
	} else {
		if err := db.DB.NewSelect().Model(&row).Where("event_id = ?", idStr).Scan(r.Context()); err != nil {
			RespondJSON(w, http.StatusNotFound, map[string]interface{}{"code": 40402, "error": "EVENT_NOT_FOUND", "message": "event not found"})
			return
		}
	}
	RespondJSON(w, http.StatusOK, map[string]interface{}{
		"code": 0, "message": "success",
		"data": webhookEventDetail{webhookEventItem: toWebhookItem(&row), Payload: row.Payload},
	})
}

// RetryWebhookEvent POST /api/admin/webhook-events/{id}/retry
// 将 retry/failed 事件复活为 pending（attempts 清零，下一轮 worker 即投递）。
func RetryWebhookEvent(w http.ResponseWriter, r *http.Request) {
	idStr := strings.TrimSpace(chi.URLParam(r, "id"))
	if idStr == "" {
		RespondError(w, http.StatusBadRequest, "invalid id")
		return
	}
	var row model.WebhookEvent
	if id, err := strconv.ParseInt(idStr, 10, 64); err == nil {
		if err := db.DB.NewSelect().Model(&row).Where("id = ?", id).Scan(r.Context()); err != nil {
			RespondJSON(w, http.StatusNotFound, map[string]interface{}{"code": 40402, "error": "EVENT_NOT_FOUND", "message": "event not found"})
			return
		}
	} else {
		if err := db.DB.NewSelect().Model(&row).Where("event_id = ?", idStr).Scan(r.Context()); err != nil {
			RespondJSON(w, http.StatusNotFound, map[string]interface{}{"code": 40402, "error": "EVENT_NOT_FOUND", "message": "event not found"})
			return
		}
	}
	if row.Status == "sent" || row.Status == "pending" {
		RespondJSON(w, http.StatusOK, map[string]interface{}{
			"code": 0, "message": "already_" + row.Status,
			"data": toWebhookItem(&row),
		})
		return
	}
	now := time.Now().UTC()
	_, err := db.DB.NewUpdate().Model((*model.WebhookEvent)(nil)).
		Set("status = ?", "pending").
		Set("attempts = ?", 0).
		Set("next_retry_at = ?", now).
		Set("last_error = NULL").
		Set("updated_at = ?", now).
		Where("id = ?", row.ID).Exec(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = db.DB.NewSelect().Model(&row).Where("id = ?", row.ID).Scan(r.Context())
	RespondJSON(w, http.StatusOK, map[string]interface{}{
		"code": 0, "message": "retried",
		"data": toWebhookItem(&row),
	})
}

type bulkRetryReq struct {
	IDs    []int64 `json:"ids"`
	Status string  `json:"status"`
}

// BulkRetryWebhookEvents POST /api/admin/webhook-events/retry
// body {"ids":[...]} 按 id 批量复活；不传 ids 则复活全部 status=failed（或 body.status 指定）。
func BulkRetryWebhookEvents(w http.ResponseWriter, r *http.Request) {
	var req bulkRetryReq
	_ = json.NewDecoder(r.Body).Decode(&req)
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "failed"
	}
	now := time.Now().UTC()
	upd := db.DB.NewUpdate().Model((*model.WebhookEvent)(nil)).
		Set("status = ?", "pending").
		Set("attempts = ?", 0).
		Set("next_retry_at = ?", now).
		Set("last_error = NULL").
		Set("updated_at = ?", now)
	if len(req.IDs) > 0 {
		upd = upd.Where("id IN (?)", req.IDs).Where("status IN ('retry','failed')")
	} else {
		if status != "all" {
			upd = upd.Where("status = ?", status)
		} else {
			upd = upd.Where("status IN ('retry','failed')")
		}
	}
	res, err := upd.Exec(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	n, _ := res.RowsAffected()
	RespondJSON(w, http.StatusOK, map[string]interface{}{
		"code": 0, "message": "retried",
		"data": map[string]interface{}{"retried": n},
	})
}
