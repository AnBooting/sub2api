package admin

import (
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// UpstreamAudit reads local snapshots only. Simple mode can record nonzero costs
// even when no balance was deducted. Use the configured account handler’s mode.
func (h *UsageHandler) UpstreamAudit(accounts *AccountHandler) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		ctx := c.Request.Context()
		role, _ := middleware.GetUserRoleFromContext(c)
		subject, ok := middleware.GetAuthSubjectFromContext(c)
		if !ok || subject.UserID <= 0 || role != service.RoleAdmin || accounts == nil || accounts.cfg == nil || accounts.cfg.RunMode != config.RunModeStandard {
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

func (h *UsageHandler) SaveUpstreamAuditPrices(c *gin.Context) {
	role, _ := middleware.GetUserRoleFromContext(c)
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 || role != service.RoleAdmin {
		response.Forbidden(c, "Audit prices require unrestricted admin access")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	var prices map[string]*float64
	if err := c.ShouldBindJSON(&prices); err != nil || len(prices) == 0 {
		response.BadRequest(c, "Invalid audit prices")
		return
	}
	for key, value := range prices {
		if (key != "purchase_price" && key != "sale_price") || (value != nil && *value < 0) {
			response.BadRequest(c, "Expected non-negative purchase_price or sale_price, or null to clear")
			return
		}
	}
	if err := h.usageService.SaveUpstreamAuditPrices(c.Request.Context(), id, prices); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"id": id})
}
