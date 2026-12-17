package handler

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const usageProbeBlockedMessage = "本站禁止测活探针"

func applyUsageProbePolicy(c *gin.Context, key *service.APIKey, body []byte) (*service.APIKey, bool) {
	if !service.IsUsageProbe(body) {
		return key, false
	}
	marked := *key
	marked.IsProbe = true
	c.Set("is_probe", true)
	if marked.Group == nil || !marked.Group.BlockProbes {
		return &marked, false
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"type": "error", "error": gin.H{"type": "permission_error", "code": "probe_blocked", "message": usageProbeBlockedMessage}})
	return &marked, true
}
