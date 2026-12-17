package handler

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	probeBlockedCode    = "probe_blocked"
	probeBlockedMessage = "Standalone probe requests are not supported. Please send a substantive prompt."
)

func rejectGatewayProbe(c *gin.Context, cfg *config.Config, protocol string, body []byte, writeErr gatewayPayloadErrorWriter) bool {
	if !service.IsGatewayProbe(cfg, protocol, body) {
		return false
	}
	service.SetOpsLocalErrorType(c, "invalid_request_error", probeBlockedCode)
	writeErr(c, http.StatusBadRequest, probeBlockedCode, probeBlockedMessage)
	return true
}

func writeGeminiProbeError(c *gin.Context, status int, code, message string) {
	googleErrorWithType(c, status, "invalid_request_error", code, code+": "+message)
}
