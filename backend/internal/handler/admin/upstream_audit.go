package admin

import (
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// UpstreamAudit reads local snapshots only. Simple mode can record nonzero costs
// even when no balance was deducted. Use the configured account handler’s mode.
func (h *UsageHandler) UpstreamAudit(accounts *AccountHandler) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		ctx := c.Request.Context()
		if accounts == nil || accounts.cfg == nil || accounts.isSimpleMode() || adminaccess.RestrictedFromContext(ctx) != nil {
			response.Forbidden(c, "Upstream audit requires unrestricted admin access in standard mode")
			return
		}
		page, _ := response.ParsePagination(c)
		items, total, err := h.usageService.UpstreamAudit(ctx, strings.TrimSpace(c.Query("search")), page, time.Now())
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Paginated(c, items, total, page, service.UpstreamAuditPageSize)
	}
}
