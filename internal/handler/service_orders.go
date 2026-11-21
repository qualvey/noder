package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"noder/internal/db"
	"noder/internal/logger"
	"noder/internal/model"
)

// Mall 订单通知（Mall → Noder）只投递"订单已支付待采购"这一事实，
// 不是发货命令：Noder 收到后落收件箱，等运维在控制台选点/录机后自行决定交付。
// 这样 Mall 不需要知道 endpoint、机器就绪时机，也不直接驱动 Noder 下发配置。

// 注：POST /api/service/orders/notify 已废弃（410），其请求结构 mallOrderNotifyReq
// 已删除；历史字段定义见 git 记录。Mall 一律走 provision。

// NotifyMallOrder 已废弃（deprecated）：订单事实收件箱（场景 B）下线。
// Mall 一律调 POST /api/service/subscriptions/provision（无货时 endpointId 为空 +
// onDemand:true 占位），Noder 按参数判断自动交付还是进待采购池。
// 路由保留并回 410，避免调用方拿静默 404 难排查。
func NotifyMallOrder(w http.ResponseWriter, r *http.Request) {
	RespondServiceCodedError(w, http.StatusGone, 41001, "GONE",
		"orders/notify is deprecated; always call POST /api/service/subscriptions/provision (onDemand:true without endpoint for procurement) and let Noder decide auto vs manual delivery")
}

// ListMallOrders GET /api/admin/orders（X-Admin-Token）
// Noder 控制台待履约订单列表：运维据此挑选订单、分配端点并交付。
func ListMallOrders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 20
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	q := strings.TrimSpace(r.URL.Query().Get("q"))

	var orders []model.MallOrder
	qry := db.DB.NewSelect().Model(&orders)
	if status != "" {
		qry = qry.Where("status = ?", status)
	}
	if q != "" {
		like := "%" + q + "%"
		qry = qry.Where("(external_order_no LIKE ? OR external_user_id LIKE ?)", like, like)
	}
	total, err := qry.Count(ctx)
	if err != nil {
		RespondServiceError(w, http.StatusInternalServerError, "failed to count mall orders")
		return
	}
	if err := qry.Order("notified_at DESC").Offset((page - 1) * limit).Limit(limit).Scan(ctx); err != nil {
		RespondServiceError(w, http.StatusInternalServerError, "failed to list mall orders")
		return
	}
	totalPages := 0
	if limit > 0 {
		totalPages = (total + limit - 1) / limit
	}
	RespondServiceSuccess(w, map[string]interface{}{
		"items": orders, "total": total, "page": page, "limit": limit, "total_pages": totalPages,
	})
}

// loadMallOrder 按订单号读取 Mall 推送的订单事实（不存在时返回 error）。
func loadMallOrder(ctx context.Context, externalOrderNo string) (*model.MallOrder, error) {
	var order model.MallOrder
	if err := db.DB.NewSelect().Model(&order).Where("external_order_no = ?", externalOrderNo).Scan(ctx); err != nil {
		return nil, err
	}
	return &order, nil
}

// markMallOrderDelivered 交付成功后回写订单收件箱（幂等）。
func markMallOrderDelivered(ctx context.Context, externalOrderNo, subscriptionID, endpointCode string) {
	now := time.Now().UTC()
	sub := subscriptionID
	upd := db.DB.NewUpdate().Model((*model.MallOrder)(nil)).
		Set("status = ?", model.MallOrderStatusDelivered).
		Set("subscription_id = ?", sub).
		Set("delivered_at = ?", now).
		Set("updated_at = ?", now)
	if endpointCode != "" {
		upd = upd.Set("endpoint_code = ?", endpointCode)
	}
	if _, err := upd.Where("external_order_no = ?", externalOrderNo).
		Where("status = ?", model.MallOrderStatusPendingProcurement).
		Exec(ctx); err != nil {
		logger.WarnContext(ctx, "mark mall order delivered failed", "external_order_no", externalOrderNo, "error", err)
	}
}
