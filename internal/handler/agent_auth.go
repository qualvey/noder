package handler

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"noder/internal/db"
	"noder/internal/logger"
	"noder/internal/model"
)

type agentNodeContextKey struct{}

func contextWithAgentNode(ctx context.Context, agent *model.AgentNode) context.Context {
	return context.WithValue(ctx, agentNodeContextKey{}, agent)
}

// AgentNodeFromContext returns the authenticated agent node.
func AgentNodeFromContext(ctx context.Context) *model.AgentNode {
	v := ctx.Value(agentNodeContextKey{})
	if v == nil {
		return nil
	}
	agent, _ := v.(*model.AgentNode)
	return agent
}

// logAgentRequest 记录 agent 入站请求审计（best-effort，不影响主流程）。
func logAgentRequest(r *http.Request, start time.Time, status int, agentID *string, requestBody, responseBody *string) {
	latency := time.Since(start).Milliseconds()
	route := r.Method + " " + r.URL.Path
	if rc := chi.RouteContext(r.Context()); rc != nil && rc.RoutePattern() != "" {
		route = r.Method + " " + rc.RoutePattern()
	}
	RecordRequestLog("agent", "inbound", r.Method, route, agentID, callerIPFromRequest(r),
		requestIDFromRequest(r), status, latency, requestBody, responseBody)
}

// AgentAuth authenticates /api/agent/v1 requests via X-Agent-Token and binds
// the resolved AgentNode to the request context.
func AgentAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqBody, reqBodyErr := captureRequestBody(r, serviceRequestLogBodyLimit)
		if reqBodyErr != nil {
			logger.WarnContext(r.Context(), "agent request log capture request body failed", "error", reqBodyErr)
		}
		token := r.Header.Get("X-Agent-Token")
		if token == "" {
			logAgentRequest(r, start, http.StatusUnauthorized, nil, reqBody, nil)
			RespondServiceJSON(w, http.StatusUnauthorized, map[string]any{
				"code":    401,
				"message": "missing X-Agent-Token",
				"error":   "ERR_INVALID_TOKEN",
			})
			return
		}

		var agent model.AgentNode
		if err := db.DB.NewSelect().Model(&agent).
			Where("control_token_ciphertext = ?", token).
			Where("status != ?", "disabled").
			Scan(r.Context()); err != nil {
			logAgentRequest(r, start, http.StatusUnauthorized, nil, reqBody, nil)
			RespondServiceJSON(w, http.StatusUnauthorized, map[string]any{
				"code":    401,
				"message": "invalid agent token",
				"error":   "ERR_INVALID_TOKEN",
			})
			return
		}

		cw := &statusCaptureWriter{ResponseWriter: w, status: http.StatusOK, limit: serviceRequestLogBodyLimit}
		next.ServeHTTP(cw, r.WithContext(contextWithAgentNode(r.Context(), &agent)))
		respBody := sanitizeCapturedBody(cw.body.Bytes(), serviceRequestLogBodyLimit, strings.ToLower(cw.Header().Get("Content-Type")))
		logAgentRequest(r, start, cw.status, &agent.ID, reqBody, respBody)
	})
}

// requireAgentEndpointAccess returns false (and writes 403) if the authenticated
// agent is not bound to endpointID. endpointID<=0 means "no specific endpoint".
func requireAgentEndpointAccess(w http.ResponseWriter, r *http.Request, agentID string, endpointID int64) bool {
	if endpointID <= 0 {
		return true
	}
	exists, err := db.DB.NewSelect().Model((*model.EndpointAgentBinding)(nil)).
		Where("agent_node_id = ? AND endpoint_id = ? AND status = ?", agentID, endpointID, "active").
		Exists(r.Context())
	if err != nil || !exists {
		RespondServiceJSON(w, http.StatusForbidden, map[string]any{
			"code":    403,
			"message": "agent not bound to endpoint",
			"error":   "ERR_FORBIDDEN",
		})
		return false
	}
	return true
}
