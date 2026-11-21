package handler

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/model"
)

func RegisterSettingsRoutes(r chi.Router) {
	r.Route("/api/settings", func(r chi.Router) {
		r.Use(AdminAuth)
		r.Get("/", GetAllSettings)
		r.Get("/effective", GetEffectiveSettings)
		r.Put("/", UpdateSettings)
		r.Get("/shared-token", GetSharedToken)
		r.Post("/shared-token/reset", ResetSharedToken)
	})
}

func GetAllSettings(w http.ResponseWriter, r *http.Request) {
	var settings []*model.AppSetting
	if err := db.DB.NewSelect().Model(&settings).Scan(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	res := make(map[string]string)
	for _, s := range settings {
		res[s.Key] = s.Value
	}
	RespondJSON(w, http.StatusOK, res)
}

func UpdateSettings(w http.ResponseWriter, r *http.Request) {
	var payload map[string]string
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	for k, v := range payload {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		v = strings.TrimSpace(v)
		if v == "" {
			// 清空 = 删除 DB 覆盖，回落到环境变量（MALL_WEBHOOK_URL 等）。
			_, _ = db.DB.NewDelete().Model((*model.AppSetting)(nil)).Where("key = ?", k).Exec(r.Context())
			continue
		}
		setting := &model.AppSetting{Key: k, Value: v}
		_, _ = db.DB.NewInsert().Model(setting).On("CONFLICT (key) DO UPDATE").Set("value = EXCLUDED.value").Exec(r.Context())
	}

	RespondJSON(w, http.StatusOK, map[string]string{"message": "Settings updated"})
}

// webhook 相关 key 的环境变量默认值（与 config.Cfg 对应）。
func envDefaultForSetting(key string) string {
	switch key {
	case "mall_webhook_url":
		return strings.TrimSpace(config.Cfg.MallWebhookURL)
	case "noder_webhook_secret":
		return strings.TrimSpace(config.Cfg.NoderWebhookSecret)
	case "admin_alert_webhook_url":
		return strings.TrimSpace(config.Cfg.AdminAlertWebhookURL)
	case "endpoint_allow_multi_agent":
		if config.Cfg.EndpointAllowMultiAgent {
			return "true"
		}
		return ""
	default:
		return ""
	}
}

// GetEffectiveSettings 返回 DB 覆盖 + 环境变量兜底后的生效值及来源。
// source: "db" | "env" | ""（未配置）。secret 类 key 同样原文返回（仅管理员可调）。
func GetEffectiveSettings(w http.ResponseWriter, r *http.Request) {
	keys := []string{"mall_webhook_url", "noder_webhook_secret", "admin_alert_webhook_url", "endpoint_allow_multi_agent"}
	dbVals := make(map[string]string, len(keys))
	var rows []*model.AppSetting
	if err := db.DB.NewSelect().Model(&rows).Where("key IN (?)", keys).Scan(r.Context()); err == nil {
		for _, s := range rows {
			if v := strings.TrimSpace(s.Value); v != "" {
				dbVals[s.Key] = s.Value
			}
		}
	}

	type item struct {
		Value  string `json:"value"`
		Source string `json:"source"`
	}
	res := make(map[string]item, len(keys))
	for _, k := range keys {
		if v, ok := dbVals[k]; ok {
			res[k] = item{Value: v, Source: "db"}
			continue
		}
		if v := envDefaultForSetting(k); v != "" {
			res[k] = item{Value: v, Source: "env"}
			continue
		}
		res[k] = item{Value: "", Source: ""}
	}
	RespondJSON(w, http.StatusOK, res)
}
