package admin

import (
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

// UpstreamAudit reads local snapshots only. It never probes or syncs rates.
func (h *UsageHandler) UpstreamAudit(c *gin.Context) {
	page, _ := response.ParsePagination(c)
	const size = 12
	items, total, err := h.usageService.UpstreamAudit(c.Request.Context(), strings.TrimSpace(c.Query("search")), page, size, time.Now())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	response.Paginated(c, items, total, page, size)
}

func (h *UsageHandler) SaveUpstreamAuditPrices(c *gin.Context) {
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
