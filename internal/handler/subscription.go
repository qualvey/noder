package handler

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/uptrace/bun"
	"noder/internal/contract"
	"noder/internal/db"
	"noder/internal/model"
	"noder/internal/service/mihomo"
	"noder/internal/service/singbox"
	"noder/internal/service/template"
	"noder/internal/service/xray"
)

func RegisterSubscriptionRoutes(r chi.Router) {
	r.Get("/sub", GetSingboxConfig)
	r.Get("/sub/{token}", GetSingboxConfigByPath)
	r.Get("/node", GetUserNodes)
	r.Get("/mihomo", GetMihomoConfig)
	r.Get("/xray", GetXrayConfig)
	r.Get("/api/user/verify", VerifyUserToken)
	r.Get("/api/user/nodes", GetNodesForUser)
}

// resolveSubGrant 将按订阅凭证 sub_tok_* 解析到所属用户与单份授权。
// 语义：token 与 grant 同生命周期——revoked/expired/超量关断的订阅拒绝服务，
// 即使同用户名下仍有其他有效订阅（按订单隔离）。
func resolveSubGrant(ctx context.Context, subToken string) (*model.User, *model.AccessGrant, error) {
	var grants []model.AccessGrant
	if err := db.DB.NewSelect().Model(&grants).
		Relation("Endpoint").
		Relation("Credential").
		Where("override_config LIKE ?", "%"+subToken+"%").Scan(ctx); err != nil {
		return nil, nil, err
	}
	for i := range grants {
		if grantSubToken(&grants[i]) != subToken {
			continue
		}
		g := &grants[i]
		if g.Status == model.AccessGrantStatusRevoked {
			return nil, nil, &contract.APIError{StatusCode: http.StatusUnauthorized, Detail: "subscription revoked"}
		}
		if g.ExpiresAt != nil && !g.ExpiresAt.After(time.Now().UTC()) {
			return nil, nil, &contract.APIError{StatusCode: http.StatusUnauthorized, Detail: "subscription expired"}
		}
		if g.TrafficQuotaBytes > 0 && g.TrafficUsedBytes >= g.TrafficQuotaBytes {
			return nil, nil, &contract.APIError{StatusCode: http.StatusForbidden, Detail: "traffic exhausted"}
		}
		var user model.User
		if err := db.DB.NewSelect().Model(&user).Where("id = ? AND is_active = true", g.UserID).Scan(ctx); err != nil {
			return nil, nil, &contract.APIError{StatusCode: http.StatusUnauthorized, Detail: "Invalid or inactive user token"}
		}
		return &user, g, nil
	}
	return nil, nil, &contract.APIError{StatusCode: http.StatusUnauthorized, Detail: "Invalid or inactive user token"}
}

// resolveSubToken 将按订阅凭证 sub_tok_* 解析到所属用户（生命周期闸门同 resolveSubGrant）。
func resolveSubToken(ctx context.Context, subToken string) (*model.User, error) {
	user, _, err := resolveSubGrant(ctx, subToken)
	return user, err
}

// ensureTuicCredentialPassword 存量自愈：TUIC 出参要求 uuid + password，
// 旧 provision 逻辑建的 TUIC 凭据无 password，在此补生成并落库（幂等）。
// 新单由 provision 直接带 password，走不到这里。
func ensureTuicCredentialPassword(ctx context.Context, grant *model.AccessGrant) {
	if grant == nil || grant.Credential == nil {
		return
	}
	proto := ""
	if grant.Endpoint != nil {
		proto = strings.TrimSpace(grant.Endpoint.Protocol)
	}
	if !strings.EqualFold(proto, "tuic") {
		return
	}
	if pw := grant.Credential.EffectivePassword(); pw != nil && strings.TrimSpace(*pw) != "" {
		return
	}
	pwd := "pwd_" + randomHex(12)
	if _, err := db.DB.NewUpdate().Model((*model.Credential)(nil)).
		Set("password_ciphertext = ?", pwd).
		Set("updated_at = ?", time.Now().UTC()).
		Where("id = ?", grant.CredentialID).Exec(ctx); err != nil {
		return
	}
	grant.Credential.PasswordCiphertext = &pwd
}

// singleGrantEndpoint 将单份授权投影为订阅出参（与 GetActiveDomainEndpoints 单条语义一致）。
// revoked/expired/超量/凭证不可用返回对应闸门错误；socks5 无 sing-box 出参返回 404。
func singleGrantEndpoint(grant *model.AccessGrant) (*model.Endpoint, error) {
	if grant == nil {
		return nil, &contract.APIError{StatusCode: http.StatusUnauthorized, Detail: "Invalid or inactive user token"}
	}
	now := time.Now()
	if grant.Status == model.AccessGrantStatusRevoked {
		return nil, &contract.APIError{StatusCode: http.StatusUnauthorized, Detail: "subscription revoked"}
	}
	if grant.ExpiresAt != nil && !grant.ExpiresAt.After(now) {
		return nil, &contract.APIError{StatusCode: http.StatusUnauthorized, Detail: "subscription expired"}
	}
	if grant.TrafficQuotaBytes > 0 && grant.TrafficUsedBytes >= grant.TrafficQuotaBytes {
		return nil, &contract.APIError{StatusCode: http.StatusForbidden, Detail: "traffic exhausted"}
	}
	if grant.Credential == nil || !grant.Credential.IsUsable(now) {
		return nil, &contract.APIError{StatusCode: http.StatusUnauthorized, Detail: "subscription credential unavailable"}
	}
	ep := grant.Endpoint
	if ep == nil || !ep.IsActive || (ep.Status != "" && ep.Status != model.AccessGrantStatusActive) {
		return nil, &contract.APIError{StatusCode: http.StatusNotFound, Detail: "No active nodes associated with this subscription"}
	}
	if ep.Protocol == "socks5" {
		return nil, &contract.APIError{StatusCode: http.StatusNotFound, Detail: "No sing-box nodes associated with this subscription"}
	}
	uuidValue := ""
	if grant.Credential.UUIDValue != nil {
		uuidValue = *grant.Credential.UUIDValue
	}
	tag := ep.Tag
	if grant.DisplayName != nil && strings.TrimSpace(*grant.DisplayName) != "" {
		tag = *grant.DisplayName
	}
	if grant.TagOverride != nil && strings.TrimSpace(*grant.TagOverride) != "" {
		tag = *grant.TagOverride
	}
	urlTest := grant.IsURLTest
	return &model.Endpoint{
		ID:        grant.EndpointID,
		UserID:    grant.UserID,
		NodeID:    &grant.EndpointID,
		Node:      ep,
		Tag:       tag,
		UUID:      uuidValue,
		Username:  grant.Credential.Username,
		Password:  grant.Credential.EffectivePassword(),
		Status:    model.AccessGrantStatusActive,
		IsActive:  true,
		IsURLTest: &urlTest,
		SortOrder: grant.SortOrder,
		Remark:    grant.Remark,
	}, nil
}

// subscriptionEndpoints 按 token 解析订阅出参：sub_tok_* 收窄到单份授权，
// 普通 user token 走整户出参。返回用户与出参列表。
func subscriptionEndpoints(ctx context.Context, token string) (*model.User, []*model.Endpoint, error) {
	if strings.HasPrefix(strings.TrimSpace(token), "sub_tok_") {
		user, grant, err := resolveSubGrant(ctx, strings.TrimSpace(token))
		if err != nil {
			return nil, nil, err
		}
		// 存量自愈：TUIC 订单建凭证时缺 password（provision 旧逻辑），在此补齐并落库，
		// 否则已交付的 TUIC 订阅 /sub 永远 400。新单由 provision 直接带 password。
		ensureTuicCredentialPassword(ctx, grant)
		ep, err := singleGrantEndpoint(grant)
		if err != nil {
			return nil, nil, err
		}
		return user, []*model.Endpoint{ep}, nil
	}
	user, err := getActiveUser(ctx, token)
	if err != nil {
		return nil, nil, err
	}
	return user, getUserActiveEndpoints(user), nil
}

func getActiveUser(ctx context.Context, token string) (*model.User, error) {
	if token == "" {
		return nil, &contract.APIError{StatusCode: http.StatusUnauthorized, Detail: "Invalid or inactive user token"}
	}
	// v3.1 按订阅凭证优先：sub_tok_* 走 grant 生命周期闸门。
	if strings.HasPrefix(strings.TrimSpace(token), "sub_tok_") {
		return resolveSubToken(ctx, strings.TrimSpace(token))
	}

	var user model.User
	err := db.DB.NewSelect().
		Model(&user).
		Relation("Endpoints", func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.Order("endpoint.sort_order ASC", "endpoint.id ASC")
		}).
		Relation("Endpoints.Node").
		Relation("Nodes").
		Where("?TableAlias.token = ?", token).
		Scan(ctx)
	if err != nil || !user.IsActive || user.Status == "disabled" {
		return nil, &contract.APIError{StatusCode: http.StatusUnauthorized, Detail: "Invalid or inactive user token"}
	}
	return &user, nil
}

func getUserActiveEndpoints(user *model.User) []*model.Endpoint {
	// Resolve the refactored domain first. The projection call is additive and
	// makes legacy admin bindings visible without allowing them to overwrite an
	// existing canonical grant.
	if user != nil && user.ID > 0 && db.DB != nil {
		_ = db.ProjectLegacyUser(context.Background(), user.ID)
		if endpoints, found, err := db.GetActiveDomainEndpoints(context.Background(), user.ID); err == nil && found {
			return endpoints
		}
	}

	// Once endpoint records exist, they are the source of truth. Do not fall
	// back to the legacy user-node links when all endpoints are disabled:
	// an explicitly disabled endpoint must not be rendered.
	if len(user.Endpoints) > 0 {
		var res []*model.Endpoint
		for _, ep := range user.Endpoints {
			if ep.IsActive && ep.Node != nil && ep.Node.IsActive && ep.Node.Protocol != "socks5" {
				res = append(res, ep)
			}
		}
		return res
	}

	// 兜底：兼容只有 usernodelink 的存量情况
	nodes := getUserOrderedActiveNodes(user)
	userUUID := user.Token
	if user.UUID != nil && *user.UUID != "" {
		userUUID = *user.UUID
	}
	var pwd *string
	if user.Password != nil && *user.Password != "" {
		pwd = user.Password
	} else if user.Token != "" {
		pwd = &user.Token
	}

	var res []*model.Endpoint
	for i, n := range nodes {
		if n.Protocol == "socks5" {
			continue
		}
		tag := n.Tag
		if tag == "" {
			tag = n.NodeName
		}
		res = append(res, &model.Endpoint{
			Node:      n,
			Tag:       tag,
			UUID:      userUUID,
			Password:  pwd,
			IsActive:  n.IsActive,
			SortOrder: i,
		})
	}
	return res
}

func rejectXHTTPForCore(w http.ResponseWriter, endpoints []*model.Endpoint, core string) bool {
	for _, ep := range endpoints {
		if ep != nil && ep.Node != nil && contract.NormalizeTransportType(ep.Node.TransportType) == "xhttp" {
			HandleAPIError(w, contract.NewBadRequest(fmt.Sprintf("%s 暂不支持 xhttp 传输层，请使用 Xray 渲染", core)))
			return true
		}
	}
	return false
}

func getUserOrderedActiveNodes(user *model.User) []*model.Node {
	orderedIDs := user.GetSortedNodeIDs()
	activeMap := make(map[int64]*model.Node)
	for _, n := range user.Nodes {
		if n.IsActive && n.Protocol != "socks5" {
			activeMap[n.ID] = n
		}
	}

	var res []*model.Node
	for _, id := range orderedIDs {
		if n, ok := activeMap[id]; ok {
			res = append(res, n)
		}
	}
	return res
}

// getKnownTokens 收集节点中已存在的 token，用于模板渲染时的兜底替换
func getKnownTokens(endpoints []*model.Endpoint) []string {
	var tokens []string
	for _, ep := range endpoints {
		if ep == nil || ep.Node == nil {
			continue
		}
		switch ep.Node.Protocol {
		case "vless":
			if ep.Node.Flow != nil && *ep.Node.Flow != "" {
				tokens = append(tokens, *ep.Node.Flow)
			}
		case "tuic":
			// TUIC 节点没有独立 token，使用用户的 uuid/password
		}
	}
	return tokens
}

func GetSingboxConfig(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	user, activeEndpoints, err := subscriptionEndpoints(r.Context(), token)
	if err != nil {
		HandleAPIError(w, err)
		return
	}
	if len(activeEndpoints) == 0 {
		RespondError(w, http.StatusNotFound, "No active nodes associated with this user")
		return
	}
	if rejectXHTTPForCore(w, activeEndpoints, "sing-box") {
		return
	}

	// 如果用户有关联的模板分支，使用分支内容渲染
	if user.TemplateBranchID != nil && *user.TemplateBranchID > 0 {
		var branch model.TemplateBranch
		if err := db.DB.NewSelect().Model(&branch).Where("id = ? AND is_active = ?", *user.TemplateBranchID, true).Scan(r.Context()); err == nil && branch.ID > 0 {
			// 使用模板分支渲染
			knownTokens := getKnownTokens(activeEndpoints)
			rendered := template.RenderTemplateTextFromEndpoints(branch.Content, user, activeEndpoints, knownTokens)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(rendered))
			return
		}
	}

	cfg, err := singbox.GenerateSingboxConfigFromEndpoints(activeEndpoints, user)
	if err != nil {
		HandleAPIError(w, err)
		return
	}

	RespondJSON(w, http.StatusOK, cfg)
}

// GetSingboxConfigByPath 契约 path 形态：GET /sub/{token}（v3.1 subUrl）。
// sub_tok_* 收窄到单份授权的单个出参；普通 token 行为与 /sub?token= 一致。
func GetSingboxConfigByPath(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	user, activeEndpoints, err := subscriptionEndpoints(r.Context(), token)
	if err != nil {
		HandleAPIError(w, err)
		return
	}
	if len(activeEndpoints) == 0 {
		RespondError(w, http.StatusNotFound, "No active nodes associated with this user")
		return
	}
	if rejectXHTTPForCore(w, activeEndpoints, "sing-box") {
		return
	}
	cfg, err := singbox.GenerateSingboxConfigFromEndpoints(activeEndpoints, user)
	if err != nil {
		HandleAPIError(w, err)
		return
	}
	RespondJSON(w, http.StatusOK, cfg)
}

func GetUserNodes(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	user, err := getActiveUser(r.Context(), token)
	if err != nil {
		HandleAPIError(w, err)
		return
	}

	activeEndpoints := getUserActiveEndpoints(user)
	if len(activeEndpoints) == 0 {
		RespondError(w, http.StatusNotFound, "No active nodes associated with this user")
		return
	}
	if rejectXHTTPForCore(w, activeEndpoints, "sing-box") {
		return
	}

	var items []map[string]interface{}
	for _, ep := range activeEndpoints {
		ob, err := singbox.BuildSingboxEndpointOutbound(ep)
		if err != nil {
			HandleAPIError(w, err)
			return
		}
		items = append(items, map[string]interface{}{
			"id":             ep.ID,
			"node_id":        ep.NodeID,
			"tag":            ep.Tag,
			"node_name":      ep.Node.NodeName,
			"protocol":       ep.Node.Protocol,
			"server_address": ep.Node.ServerAddress,
			"server_port":    ep.Node.ServerPort,
			"outbound":       ob,
		})
	}

	RespondJSON(w, http.StatusOK, items)
}

func GetMihomoConfig(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	user, err := getActiveUser(r.Context(), token)
	if err != nil {
		HandleAPIError(w, err)
		return
	}

	activeEndpoints := getUserActiveEndpoints(user)
	if len(activeEndpoints) == 0 {
		RespondError(w, http.StatusNotFound, "No active nodes associated with this user")
		return
	}
	if rejectXHTTPForCore(w, activeEndpoints, "Mihomo") {
		return
	}

	// 如果用户有关联的模板分支，使用分支内容渲染
	if user.TemplateBranchID != nil && *user.TemplateBranchID > 0 {
		var branch model.TemplateBranch
		if err := db.DB.NewSelect().Model(&branch).Where("id = ? AND is_active = ?", *user.TemplateBranchID, true).Scan(r.Context()); err == nil && branch.ID > 0 {
			// 使用模板分支渲染
			knownTokens := getKnownTokens(activeEndpoints)
			rendered := template.RenderTemplateTextFromEndpoints(branch.Content, user, activeEndpoints, knownTokens)
			w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(rendered))
			return
		}
	}

	yamlBytes, err := mihomo.BuildMihomoConfigYAMLFromEndpoints(activeEndpoints, user)
	if err != nil {
		HandleAPIError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(yamlBytes)
}

func GetXrayConfig(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	user, err := getActiveUser(r.Context(), token)
	if err != nil {
		HandleAPIError(w, err)
		return
	}

	activeEndpoints := getUserActiveEndpoints(user)
	if len(activeEndpoints) == 0 {
		RespondError(w, http.StatusNotFound, "No active nodes associated with this user")
		return
	}

	cfg, err := xray.GenerateXrayConfigFromEndpoints(activeEndpoints, user)
	if err != nil {
		HandleAPIError(w, err)
		return
	}

	RespondJSON(w, http.StatusOK, cfg)
}

func VerifyUserToken(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	user, err := getActiveUser(r.Context(), token)
	if err != nil {
		HandleAPIError(w, err)
		return
	}

	activeEndpoints := getUserActiveEndpoints(user)
	if len(activeEndpoints) == 0 {
		RespondError(w, http.StatusNotFound, "用户绑定的节点不存在或已被禁用")
		return
	}
	if rejectXHTTPForCore(w, activeEndpoints, "sing-box") {
		return
	}

	cfg, err := singbox.GenerateSingboxConfigFromEndpoints(activeEndpoints, user)
	if err != nil {
		HandleAPIError(w, err)
		return
	}

	var endpointIDs []int64
	var endpointsSummary []map[string]interface{}
	for _, ep := range activeEndpoints {
		endpointIDs = append(endpointIDs, ep.ID)
		endpointsSummary = append(endpointsSummary, map[string]interface{}{
			"id":        ep.ID,
			"node_id":   ep.NodeID,
			"tag":       ep.Tag,
			"node_name": ep.Node.NodeName,
			"protocol":  ep.Node.Protocol,
		})
	}

	res := map[string]interface{}{
		"valid":          true,
		"user_name":      user.Name,
		"token":          user.Token,
		"endpoint_ids":   endpointIDs,
		"endpoints":      endpointsSummary,
		"singbox_config": cfg,
	}

	RespondJSON(w, http.StatusOK, res)
}

func GetNodesForUser(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	user, err := getActiveUser(r.Context(), token)
	if err != nil {
		HandleAPIError(w, err)
		return
	}

	activeEndpoints := getUserActiveEndpoints(user)
	if len(activeEndpoints) == 0 {
		RespondError(w, http.StatusNotFound, "No active nodes associated with this user")
		return
	}
	if rejectXHTTPForCore(w, activeEndpoints, "sing-box") {
		return
	}

	var outbounds []map[string]interface{}
	for _, ep := range activeEndpoints {
		ob, err := singbox.BuildSingboxEndpointOutbound(ep)
		if err != nil {
			HandleAPIError(w, err)
			return
		}
		outbounds = append(outbounds, ob)
	}

	RespondJSON(w, http.StatusOK, outbounds)
}
