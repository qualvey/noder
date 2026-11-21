package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/model"
)

const (
	clientAccessTTL  = 15 * time.Minute
	clientRefreshTTL = 30 * 24 * time.Hour
	clientHeartbeatTTL = 300
	clientOnlineWindow = 5 * time.Minute
)

func RegisterClientRoutes(r chi.Router) {
	r.Route("/api/v1/client", func(r chi.Router) {
		r.Post("/auth/login", ClientLogin)
		r.Post("/auth/refresh", ClientRefresh)
		r.With(ClientAuth).Post("/heartbeat", ClientHeartbeat)
		r.With(ClientAuth).Get("/nodes", ClientNodes)
		r.With(ClientAuth).Get("/devices", ClientListDevices)
		r.With(ClientAuth).Post("/devices/{id}/kick", ClientKickDevice)
	})
}

// ---------- error envelope ----------

func respondClientError(w http.ResponseWriter, httpStatus, code int, msg, detail string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(httpStatus)
	body := map[string]interface{}{"code": code, "msg": msg}
	if detail != "" {
		body["detail"] = detail
	}
	_ = json.NewEncoder(w).Encode(body)
}

// ---------- rate limit (login) ----------

var clientLoginAttempts = struct {
	sync.Mutex
	hits map[string][]time.Time
}{hits: map[string][]time.Time{}}

func clientLoginRateLimited(key string) bool {
	const limit = 20
	const window = time.Minute
	now := time.Now()
	clientLoginAttempts.Lock()
	defer clientLoginAttempts.Unlock()
	h := clientLoginAttempts.hits[key]
	kept := h[:0]
	for _, t := range h {
		if now.Sub(t) < window {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		clientLoginAttempts.hits[key] = kept
		return true
	}
	clientLoginAttempts.hits[key] = append(kept, now)
	return false
}

// ---------- JWT (HS256, stdlib only) ----------

func clientJWTSecret() string {
	if config.ClientJWTSecret != "" {
		return config.ClientJWTSecret
	}
	if config.AdminSecretToken != "" {
		return config.AdminSecretToken
	}
	return "service-secret"
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func signClientJWT(userID int64, username, deviceID string, ttl time.Duration) string {
	header := b64url([]byte(`{"alg":"HS256","typ":"JWT"}`))
	now := time.Now().UTC()
	payload, _ := json.Marshal(map[string]interface{}{
		"sub":       userID,
		"username":  username,
		"device_id": deviceID,
		"iat":       now.Unix(),
		"exp":       now.Add(ttl).Unix(),
	})
	p := b64url(payload)
	mac := hmac.New(sha256.New, []byte(clientJWTSecret()))
	mac.Write([]byte(header + "." + p))
	return header + "." + p + "." + b64url(mac.Sum(nil))
}

func verifyClientJWT(token string) (userID int64, deviceID string, ok bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0, "", false
	}
	mac := hmac.New(sha256.New, []byte(clientJWTSecret()))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return 0, "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0, "", false
	}
	var claims struct {
		Sub      int64  `json:"sub"`
		DeviceID string `json:"device_id"`
		Exp      int64  `json:"exp"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		return 0, "", false
	}
	if claims.Exp < time.Now().UTC().Unix() || claims.Sub == 0 {
		return 0, "", false
	}
	return claims.Sub, claims.DeviceID, true
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

type clientCtxKey struct{}

type clientAuthCtx struct {
	User   *model.User
	Device *model.ClientDevice
}

// ClientAuth verifies `Authorization: Bearer <access_token>` per
// docs/client-api-v1.md §0. Device kick revokes future calls with
// 401 DEVICE_KICKED so the client clears local tokens.
func ClientAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := ""
		if h := r.Header.Get("Authorization"); h != "" {
			parts := strings.Fields(h)
			if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
				token = parts[1]
			} else {
				token = h
			}
		}
		if token == "" {
			respondClientError(w, http.StatusUnauthorized, 40101, "TOKEN_EXPIRED", "missing Authorization Bearer token")
			return
		}
		uid, did, ok := verifyClientJWT(token)
		if !ok {
			respondClientError(w, http.StatusUnauthorized, 40101, "TOKEN_EXPIRED", "invalid or expired access_token")
			return
		}
		var user model.User
		if err := db.DB.NewSelect().Model(&user).Where("id = ?", uid).Scan(r.Context()); err != nil {
			respondClientError(w, http.StatusUnauthorized, 40101, "TOKEN_EXPIRED", "user not found")
			return
		}
		if !user.IsActive || strings.EqualFold(strings.TrimSpace(user.Status), "disabled") {
			respondClientError(w, http.StatusForbidden, 40301, "DISABLED", "user is disabled")
			return
		}
		var dev model.ClientDevice
		if err := db.DB.NewSelect().Model(&dev).Where("device_uuid = ? AND user_id = ?", did, uid).Scan(r.Context()); err != nil {
			respondClientError(w, http.StatusUnauthorized, 40101, "DEVICE_KICKED", "device not found or kicked")
			return
		}
		if dev.Kicked {
			respondClientError(w, http.StatusUnauthorized, 40101, "DEVICE_KICKED", "device was kicked")
			return
		}
		ctx := context.WithValue(r.Context(), clientCtxKey{}, &clientAuthCtx{User: &user, Device: &dev})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func clientFromCtx(r *http.Request) *clientAuthCtx {
	if v, ok := r.Context().Value(clientCtxKey{}).(*clientAuthCtx); ok {
		return v
	}
	return nil
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if s := strings.TrimSpace(strings.Split(xff, ",")[0]); s != "" {
			return s
		}
	}
	if xr := strings.TrimSpace(r.Header.Get("X-Real-IP")); xr != "" {
		return xr
	}
	if idx := strings.LastIndex(r.RemoteAddr, ":"); idx > 0 {
		return r.RemoteAddr[:idx]
	}
	return r.RemoteAddr
}

func clientDeviceLimit(ctx context.Context) int {
	var s model.AppSetting
	if err := db.DB.NewSelect().Model(&s).Where("key = ?", "client_device_limit").Scan(ctx); err == nil {
		var v struct {
			Limit int `json:"limit"`
		}
		_ = json.Unmarshal([]byte(s.Value), &v)
		if v.Limit > 0 {
			return v.Limit
		}
		// plain integer fallback
		n := 0
		for _, c := range strings.TrimSpace(s.Value) {
			if c < '0' || c > '9' {
				break
			}
			n = n*10 + int(c-'0')
		}
		if n > 0 {
			return n
		}
	}
	return 3
}

func clientActiveDeviceCount(ctx context.Context, userID int64) (int, error) {
	return db.DB.NewSelect().Model((*model.ClientDevice)(nil)).
		Where("user_id = ? AND kicked = false", userID).Count(ctx)
}

// effectiveClientLimit 全局上限与按订阅 clientLimit 取最小（v3.1 契约执行点）。
// grant.ClientLimit <= 0 视为不限；仅统计非 revoked 且未过期、未超量的 grant。
func effectiveClientLimit(ctx context.Context, userID int64) int {
	limit := clientDeviceLimit(ctx)
	var grants []model.AccessGrant
	if err := db.DB.NewSelect().Model(&grants).Where("user_id = ?", userID).Scan(ctx); err != nil {
		return limit
	}
	now := time.Now().UTC()
	for _, g := range grants {
		if g.Status == model.AccessGrantStatusRevoked {
			continue
		}
		if g.ExpiresAt != nil && !g.ExpiresAt.After(now) {
			continue
		}
		if g.TrafficQuotaBytes > 0 && g.TrafficUsedBytes >= g.TrafficQuotaBytes {
			continue
		}
		if g.ClientLimit > 0 && int(g.ClientLimit) < limit {
			limit = int(g.ClientLimit)
		}
	}
	if limit <= 0 {
		limit = 1
	}
	return limit
}

func verifyUserPassword(user *model.User, password string) bool {
	if user.PasswordHash != nil && strings.TrimSpace(*user.PasswordHash) != "" {
		if bcrypt.CompareHashAndPassword([]byte(*user.PasswordHash), []byte(password)) == nil {
			return true
		}
		return false
	}
	// legacy fallback: plaintext Password column (admin-created users)
	if user.Password != nil && *user.Password != "" {
		return subtleEq(*user.Password, password)
	}
	return false
}

func subtleEq(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	diff := 0
	for i := range a {
		diff |= int(a[i]) ^ int(b[i])
	}
	return diff == 0
}

// ---------- 1. login ----------

type clientLoginReq struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Platform   string `json:"platform"`
}

func ClientLogin(w http.ResponseWriter, r *http.Request) {
	var req clientLoginReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondClientError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "Invalid JSON body")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	req.DeviceID = strings.TrimSpace(req.DeviceID)
	if req.Username == "" || req.Password == "" || req.DeviceID == "" {
		respondClientError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "username, password and device_id are required")
		return
	}
	if clientLoginRateLimited(clientIP(r)+"|"+req.Username) {
		respondClientError(w, http.StatusTooManyRequests, 42901, "RATE_LIMITED", "too many login attempts, try later")
		return
	}
	platform := strings.ToLower(strings.TrimSpace(req.Platform))
	if platform == "" {
		platform = "windows"
	}

	var user model.User
	if err := db.DB.NewSelect().Model(&user).Where("name = ?", req.Username).Order("id ASC").Limit(1).Scan(r.Context()); err != nil {
		respondClientError(w, http.StatusUnauthorized, 40101, "AUTH_FAILED", "username or password incorrect")
		return
	}
	if !user.IsActive || strings.EqualFold(strings.TrimSpace(user.Status), "disabled") {
		respondClientError(w, http.StatusForbidden, 40301, "DISABLED", "user is disabled")
		return
	}
	if !verifyUserPassword(&user, req.Password) {
		respondClientError(w, http.StatusUnauthorized, 40101, "AUTH_FAILED", "username or password incorrect")
		return
	}

	now := time.Now().UTC()
	limit := effectiveClientLimit(r.Context(), user.ID)
	var dev model.ClientDevice
	devErr := db.DB.NewSelect().Model(&dev).Where("device_uuid = ?", req.DeviceID).Scan(r.Context())
	isNew := devErr != nil
	if !isNew && dev.UserID != user.ID {
		// device moved to another user: treat as new registration for this user
		isNew = true
		dev = model.ClientDevice{}
	}
	if isNew {
		cnt, _ := clientActiveDeviceCount(r.Context(), user.ID)
		if cnt >= limit {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 40901, "msg": "DEVICE_LIMIT_EXCEEDED", "detail": "已达设备上限，请先踢掉其他设备",
			})
			return
		}
	}
	refresh := "rt_" + randomHex(32)
	dev.DeviceUUID = req.DeviceID
	dev.UserID = user.ID
	dev.DeviceName = req.DeviceName
	dev.Platform = platform
	dev.IP = clientIP(r)
	dev.RefreshHash = sha256Hex(refresh)
	dev.RefreshExpiresAt = now.Add(clientRefreshTTL)
	dev.Kicked = false
	dev.LastSeenAt = now
	dev.LastHeartbeatAt = now
	dev.UpdatedAt = now
	if isNew {
		dev.CreatedAt = now
		if _, err := db.DB.NewInsert().Model(&dev).Exec(r.Context()); err != nil {
			// unique race: reload and continue
			_ = db.DB.NewSelect().Model(&dev).Where("device_uuid = ?", req.DeviceID).Scan(r.Context())
			dev.UserID = user.ID
			dev.DeviceName = req.DeviceName
			dev.Platform = platform
			dev.IP = clientIP(r)
			dev.RefreshHash = sha256Hex(refresh)
			dev.RefreshExpiresAt = now.Add(clientRefreshTTL)
			dev.Kicked = false
			dev.LastSeenAt = now
			dev.LastHeartbeatAt = now
			dev.UpdatedAt = now
			_, _ = db.DB.NewUpdate().Model(&dev).
				Column("user_id", "device_name", "platform", "ip", "refresh_hash", "refresh_expires_at", "kicked", "last_seen_at", "last_heartbeat_at", "updated_at").
				WherePK().Exec(r.Context())
		}
	} else {
		_, _ = db.DB.NewUpdate().Model(&dev).
			Column("user_id", "device_name", "platform", "ip", "refresh_hash", "refresh_expires_at", "kicked", "last_seen_at", "last_heartbeat_at", "updated_at").
			WherePK().Exec(r.Context())
	}
	count, _ := clientActiveDeviceCount(r.Context(), user.ID)
	access := signClientJWT(user.ID, user.Name, req.DeviceID, clientAccessTTL)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"access_token":  access,
		"refresh_token": refresh,
		"expires_in":    int(clientAccessTTL.Seconds()),
		"user":          map[string]interface{}{"id": user.ID, "username": user.Name},
		"device":        map[string]interface{}{"id": req.DeviceID, "limit": limit, "current_count": count},
	})
}

// ---------- 2. refresh ----------

type clientRefreshReq struct {
	RefreshToken string `json:"refresh_token"`
	DeviceID     string `json:"device_id"`
}

func ClientRefresh(w http.ResponseWriter, r *http.Request) {
	var req clientRefreshReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondClientError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "Invalid JSON body")
		return
	}
	req.DeviceID = strings.TrimSpace(req.DeviceID)
	req.RefreshToken = strings.TrimSpace(req.RefreshToken)
	if req.RefreshToken == "" || req.DeviceID == "" {
		respondClientError(w, http.StatusUnauthorized, 40101, "REFRESH_EXPIRED", "refresh_token and device_id are required")
		return
	}
	var dev model.ClientDevice
	if err := db.DB.NewSelect().Model(&dev).Where("device_uuid = ?", req.DeviceID).Scan(r.Context()); err != nil || dev.Kicked {
		respondClientError(w, http.StatusUnauthorized, 40101, "REFRESH_EXPIRED", "refresh token expired or device kicked")
		return
	}
	now := time.Now().UTC()
	if dev.RefreshHash == "" || dev.RefreshHash != sha256Hex(req.RefreshToken) || !dev.RefreshExpiresAt.After(now) {
		respondClientError(w, http.StatusUnauthorized, 40101, "REFRESH_EXPIRED", "refresh token expired")
		return
	}
	var user model.User
	if err := db.DB.NewSelect().Model(&user).Where("id = ?", dev.UserID).Scan(r.Context()); err != nil {
		respondClientError(w, http.StatusUnauthorized, 40101, "REFRESH_EXPIRED", "user not found")
		return
	}
	if !user.IsActive || strings.EqualFold(strings.TrimSpace(user.Status), "disabled") {
		respondClientError(w, http.StatusForbidden, 40301, "DISABLED", "user is disabled")
		return
	}
	refresh := "rt_" + randomHex(32)
	dev.RefreshHash = sha256Hex(refresh)
	dev.RefreshExpiresAt = now.Add(clientRefreshTTL)
	dev.LastSeenAt = now
	dev.IP = clientIP(r)
	dev.UpdatedAt = now
	_, _ = db.DB.NewUpdate().Model(&dev).
		Column("refresh_hash", "refresh_expires_at", "last_seen_at", "ip", "updated_at").
		WherePK().Exec(r.Context())
	access := signClientJWT(user.ID, user.Name, dev.DeviceUUID, clientAccessTTL)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"access_token": access, "refresh_token": refresh, "expires_in": int(clientAccessTTL.Seconds()),
	})
}

// ---------- 3. heartbeat ----------

type clientHeartbeatReq struct {
	DeviceID    string `json:"device_id"`
	AppVersion  string `json:"app_version"`
	XrayVersion string `json:"xray_version"`
	Intent      string `json:"intent"`
}

func heartbeatReasonMsg(reason string) string {
	switch reason {
	case "OK":
		return ""
	case "EXPIRED":
		return "订阅已到期，请续费"
	case "TRAFFIC_EXHAUSTED":
		return "流量已用尽，请续费"
	case "DEVICE_LIMIT":
		return "设备数量超限"
	case "KICKED":
		return "设备已被踢下线"
	case "REVOKED":
		return "订阅已被撤销"
	case "DISABLED":
		return "账号已被禁用"
	default:
		return reason
	}
}

func ClientHeartbeat(w http.ResponseWriter, r *http.Request) {
	auth := clientFromCtx(r)
	if auth == nil {
		respondClientError(w, http.StatusUnauthorized, 40101, "TOKEN_EXPIRED", "unauthorized")
		return
	}
	var req clientHeartbeatReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondClientError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "Invalid JSON body")
		return
	}
	intent := strings.ToLower(strings.TrimSpace(req.Intent))
	if intent == "" {
		intent = "keepalive"
	}
	if intent != "connect" && intent != "keepalive" {
		respondClientError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "intent must be connect|keepalive")
		return
	}
	now := time.Now().UTC()
	dev := auth.Device
	dev.LastSeenAt = now
	dev.LastHeartbeatAt = now
	dev.IP = clientIP(r)
	dev.UpdatedAt = now
	if req.AppVersion != "" {
		dev.AppVersion = req.AppVersion
	}
	if req.XrayVersion != "" {
		dev.XrayVersion = req.XrayVersion
	}
	_, _ = db.DB.NewUpdate().Model(dev).
		Column("last_seen_at", "last_heartbeat_at", "ip", "updated_at", "app_version", "xray_version").
		WherePK().Exec(r.Context())

	allowed, reason := evaluateClientAllowed(r.Context(), auth.User, dev)
	resp := map[string]interface{}{
		"allowed": allowed, "reason": reason, "reason_msg": heartbeatReasonMsg(reason),
		"server_time": now.Format(time.RFC3339),
	}
	if allowed {
		resp["ttl"] = clientHeartbeatTTL
	} else {
		resp["ttl"] = 0
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

func evaluateClientAllowed(ctx context.Context, user *model.User, dev *model.ClientDevice) (bool, string) {
	if user == nil || !user.IsActive || strings.EqualFold(strings.TrimSpace(user.Status), "disabled") {
		return false, "DISABLED"
	}
	if dev != nil && dev.Kicked {
		return false, "KICKED"
	}
	now := time.Now().UTC()
	var grants []*model.AccessGrant
	_ = db.DB.NewSelect().Model(&grants).Where("user_id = ?", user.ID).Scan(ctx)
	if len(grants) == 0 {
		// legacy fallback: active endpoints imply usable subscription
		var eps []*model.Endpoint
		_ = db.DB.NewSelect().Model(&eps).Relation("Node").Where("endpoint.user_id = ?", user.ID).Scan(ctx)
		for _, ep := range eps {
			if ep != nil && ep.IsActive && ep.Node != nil && ep.Node.IsActive {
				return true, "OK"
			}
		}
		return false, "EXPIRED"
	}
	hasActive, hasExpired, hasExhausted, hasRevoked := false, false, false, false
	for _, g := range grants {
		switch effectiveGrantStatus(g, now) {
		case model.AccessGrantStatusActive:
			hasActive = true
		case model.AccessGrantStatusExpired:
			hasExpired = true
		case model.AccessGrantStatusExhausted:
			hasExhausted = true
		case model.AccessGrantStatusRevoked:
			hasRevoked = true
		}
	}
	if hasActive {
		// device count gate（全局上限 ∩ 按订阅 clientLimit 最小值）
		limit := effectiveClientLimit(ctx, user.ID)
		if cnt, err := clientActiveDeviceCount(ctx, user.ID); err == nil && cnt > limit {
			return false, "DEVICE_LIMIT"
		}
		return true, "OK"
	}
	if hasExhausted {
		return false, "TRAFFIC_EXHAUSTED"
	}
	if hasRevoked && !hasExpired {
		return false, "REVOKED"
	}
	if hasExpired {
		return false, "EXPIRED"
	}
	return false, "REVOKED"
}

// ---------- 4. nodes ----------

func ClientNodes(w http.ResponseWriter, r *http.Request) {
	auth := clientFromCtx(r)
	if auth == nil {
		respondClientError(w, http.StatusUnauthorized, 40101, "TOKEN_EXPIRED", "unauthorized")
		return
	}
	endpoints := getUserActiveEndpoints(auth.User)
	nodes := make([]map[string]interface{}, 0, len(endpoints))
	for _, ep := range endpoints {
		if ep == nil || ep.Node == nil {
			continue
		}
		n := ep.Node
		transport := strings.TrimSpace(n.TransportType)
		if transport == "" || strings.EqualFold(transport, "direct") {
			if strings.EqualFold(strings.TrimSpace(n.Security), "reality") {
				transport = "reality"
			} else {
				transport = strings.TrimSpace(n.TransportType)
				if transport == "" {
					transport = "tcp"
				}
			}
		}
		item := map[string]interface{}{
			"id": n.ID, "tag": ep.Tag, "protocol": n.Protocol,
			"server_address": n.ServerAddress, "server_port": n.ServerPort,
			"transport": transport, "security": n.Security,
		}
		if n.SNI != nil && *n.SNI != "" {
			item["sni"] = *n.SNI
		} else {
			item["sni"] = nil
		}
		if n.PublicKey != nil {
			item["public_key"] = *n.PublicKey
		} else {
			item["public_key"] = nil
		}
		if n.ShortID != nil {
			item["short_id"] = *n.ShortID
		} else {
			item["short_id"] = nil
		}
		if n.Fingerprint != nil {
			item["fingerprint"] = *n.Fingerprint
		} else {
			item["fingerprint"] = nil
		}
		if n.Flow != nil {
			item["flow"] = *n.Flow
		} else {
			item["flow"] = nil
		}
		if n.Path != nil {
			item["path"] = *n.Path
		} else {
			item["path"] = nil
		}
		nodes = append(nodes, item)
	}
	templateVersion := 1
	var tpl model.Template
	if err := db.DB.NewSelect().Model(&tpl).Where("target = ?", "sing-box").Order("version DESC").Limit(1).Scan(r.Context()); err == nil && tpl.Version > 0 {
		templateVersion = tpl.Version
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"template_version": templateVersion, "nodes": nodes})
}

// ---------- 5/6. devices ----------

func ClientListDevices(w http.ResponseWriter, r *http.Request) {
	auth := clientFromCtx(r)
	if auth == nil {
		respondClientError(w, http.StatusUnauthorized, 40101, "TOKEN_EXPIRED", "unauthorized")
		return
	}
	limit := effectiveClientLimit(r.Context(), auth.User.ID)
	var devs []*model.ClientDevice
	_ = db.DB.NewSelect().Model(&devs).Where("user_id = ? AND kicked = false", auth.User.ID).Order("last_seen_at DESC").Scan(r.Context())
	now := time.Now().UTC()
	items := make([]map[string]interface{}, 0, len(devs))
	for _, d := range devs {
		online := false
		if !d.LastHeartbeatAt.IsZero() && now.Sub(d.LastHeartbeatAt) <= clientOnlineWindow {
			online = true
		}
		items = append(items, map[string]interface{}{
			"id": d.DeviceUUID, "device_name": d.DeviceName, "platform": d.Platform, "ip": d.IP,
			"last_heartbeat_at": d.LastHeartbeatAt.UTC().Format(time.RFC3339),
			"is_current":        d.DeviceUUID == auth.Device.DeviceUUID,
			"is_online":         online,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"limit": limit, "devices": items})
}

func ClientKickDevice(w http.ResponseWriter, r *http.Request) {
	auth := clientFromCtx(r)
	if auth == nil {
		respondClientError(w, http.StatusUnauthorized, 40101, "TOKEN_EXPIRED", "unauthorized")
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		respondClientError(w, http.StatusBadRequest, 40001, "INVALID_ARGUMENT", "device id is required")
		return
	}
	var dev model.ClientDevice
	if err := db.DB.NewSelect().Model(&dev).Where("device_uuid = ? AND user_id = ?", id, auth.User.ID).Scan(r.Context()); err != nil {
		respondClientError(w, http.StatusNotFound, 40401, "NOT_FOUND", "device not found")
		return
	}
	now := time.Now().UTC()
	dev.Kicked = true
	dev.RefreshHash = ""
	dev.RefreshExpiresAt = time.Time{}
	dev.UpdatedAt = now
	_, _ = db.DB.NewUpdate().Model(&dev).Column("kicked", "refresh_hash", "refresh_expires_at", "updated_at").WherePK().Exec(r.Context())
	w.WriteHeader(http.StatusNoContent)
}
