package middleware

import (
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// APIKeyUsable 报告已加载的 Key 能否用于来自该客户端的请求：状态、有效期、IP 限制、用户与分组，判断与
// API Key 鉴权中间件相同。供不携带 Key、但代表某个 Key 行事的端点使用。不检查余额、额度与订阅限额。
func APIKeyUsable(c *gin.Context, apiKey *service.APIKey, cfg *config.Config) bool {
	if apiKey == nil || !apiKey.IsActive() || apiKey.IsExpired() || apiKey.User == nil || !apiKey.User.IsActive() {
		return false
	}
	if len(apiKey.IPWhitelist) > 0 || len(apiKey.IPBlacklist) > 0 {
		clientIP := ip.GetSecurityClientIP(c, cfg.TrustForwardedIPForAPIKeyACL())
		if allowed, _ := ip.CheckIPRestrictionWithCompiledRules(clientIP, apiKey.CompiledIPWhitelist, apiKey.CompiledIPBlacklist); !allowed {
			return false
		}
	}
	_, _, available := validateAPIKeyGroupAvailable(apiKey)
	return available && validateAPIKeyGroupAllowed(apiKey)
}
