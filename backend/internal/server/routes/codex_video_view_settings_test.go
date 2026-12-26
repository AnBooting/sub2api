//go:build unit

package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCodexVideoViewSettingsRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settings := newScopedRouteSettings(t, nil)
	audited := 0
	router := func(auth middleware.AdminAuthMiddleware) *gin.Engine {
		r := gin.New()
		RegisterAdminRoutes(r.Group("/api/v1"), &handler.Handlers{Admin: &handler.AdminHandlers{Setting: adminhandler.NewSettingHandler(settings, nil, nil, nil, nil, nil, nil)}}, auth,
			middleware.AuditLogMiddleware(func(c *gin.Context) { audited++; c.Next() }), middleware.StepUpAuthMiddleware(func(c *gin.Context) { c.Next() }), settings, nil)
		return r
	}
	call := func(r *gin.Engine, method, path, body string) (int, gjson.Result) {
		req := httptest.NewRequest(method, "/api/v1/admin/settings/codex-video-view"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, gjson.Parse(w.Body.String())
	}

	// 真实鉴权中间件：没有管理员凭据时两个端点都拒绝，且不会改动设置。
	denied := router(middleware.NewAdminAuthMiddleware(nil, service.NewUserService(&scopedRouteUsers{}, nil, nil, nil), settings, nil))
	for _, tc := range [][2]string{{"GET", ""}, {"PUT", ""}} {
		code, _ := call(denied, tc[0], tc[1], `{"enabled":true}`)
		require.Equal(t, http.StatusUnauthorized, code, tc)
	}
	require.Zero(t, audited)

	admin := router(func(c *gin.Context) {
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 9})
		c.Next()
	})
	code, got := call(admin, "GET", "", "")
	require.Equal(t, 200, code)
	require.False(t, got.Get(`data.settings.enabled.value`).Bool())
	require.JSONEq(t, `{"unit":"frames per second","value":30,"default":30,"min":1,"max":60,"overridden":false,"available":true,"description":"Highest sampling rate per call."}`, got.Get(`data.settings.max_fps`).Raw)
	require.False(t, got.Get(`data.settings.direct_upload_enabled.value`).Bool())
	require.JSONEq(t, `{"active":false,"reason":"enabled is false"}`, got.Get(`data.direct_upload`).Raw)

	code, got = call(admin, "PUT", "", `{"enabled":true,"max_fps":10}`)
	require.Equal(t, 200, code, got.Raw)
	require.Equal(t, int64(10), got.Get(`data.settings.max_fps.value`).Int())
	require.True(t, got.Get(`data.settings.max_fps.overridden`).Bool())
	for body, want := range map[string]string{`{"max_fps":100}`: "between 1 and 60", `{"direct_max_bytes":0}`: "between 1 and 536870912", `[1]`: "Invalid request"} {
		code, got = call(admin, "PUT", "", body)
		require.Equal(t, 400, code)
		require.Contains(t, got.Get("message").String(), want)
	}
	require.Equal(t, 5, audited, "修改经过审计中间件")

	// 打开直传但没有设置 API 端点地址：保存成功，同时说明为什么没有生效。
	code, got = call(admin, "PUT", "", `{"direct_upload_enabled":true}`)
	require.Equal(t, 200, code, got.Raw)
	require.False(t, got.Get(`data.direct_upload.active`).Bool())
	require.Contains(t, got.Get(`data.direct_upload.reason`).String(), "API base URL")

	code, got = call(admin, "GET", "", "")
	require.Equal(t, 200, code)
	for _, name := range []string{"instance", "in_progress", "waiting", "cache_bytes", "cache_entries", "bytes_restored", "bytes_uploaded", "uploads", "view_calls", "cache_hits", "failures", "rejections",
		"direct_in_progress", "direct_waiting", "direct_uploads", "direct_bytes", "direct_failures"} {
		require.True(t, got.Get("data.load."+name).Exists(), name)
	}
}
