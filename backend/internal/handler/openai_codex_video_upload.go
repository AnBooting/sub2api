package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// CodexVideoUpload 处理 video_view 的大文件直传：GET 只确认网关可达且许可有效，PUT 上传文件。
// 凭请求头中的一次性令牌鉴权，请求不带 API Key；PUT 会重新检查签发令牌的那个 Key。
func (h *OpenAIGatewayHandler) CodexVideoUpload(c *gin.Context) {
	ctx := c.Request.Context()
	if !h.gatewayService.CodexVideoUploadEnabled(ctx) {
		c.Data(http.StatusNotFound, "text/plain", []byte("404 page not found")) // 状态与正文同 gin 对未知路径的默认回答
		return
	}
	token := c.GetHeader(service.CodexVideoUploadTokenHeader)
	if c.Request.Method == http.MethodGet {
		if err := h.gatewayService.CheckCodexVideoUpload(ctx, token); err != nil {
			writeCodexVideoUploadError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"video_view_upload": "ready"})
		return
	}

	controller := http.NewResponseController(c.Writer)
	digest := c.GetHeader(service.CodexVideoUploadDigestHeader)
	if err := h.gatewayService.ReceiveCodexVideoUpload(ctx, service.CodexVideoUpload{
		Token: token, Digest: digest, Size: c.Request.ContentLength, Body: c.Request.Body,
		Unblock: func() { _ = controller.SetReadDeadline(time.Unix(1, 0)) },
		Authorize: func(_ context.Context, userID, apiKeyID int64) bool {
			return h.codexVideoUploadAuthorized(c, userID, apiKeyID)
		},
	}); err != nil {
		writeCodexVideoUploadError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"video_view_sha256": digest})
}

// codexVideoUploadAuthorized 按 API Key 鉴权的规则重新检查签发令牌的 Key。有意不检查余额与额度：上传本身不
// 计费，之后查看视频的请求会经过完整的鉴权与计费检查。（已被标记为额度耗尽的 Key 状态不是 active，仍会被拒。）
func (h *OpenAIGatewayHandler) codexVideoUploadAuthorized(c *gin.Context, userID, apiKeyID int64) bool {
	ctx := c.Request.Context()
	stored, err := h.apiKeyService.GetByID(ctx, apiKeyID)
	if err == nil && stored.UserID == userID {
		// GetByID 不带用户获准使用的专属分组，因此再按鉴权的方式读取一次。
		var apiKey *service.APIKey
		if apiKey, err = h.apiKeyService.GetByKey(ctx, stored.Key); err == nil {
			return apiKey.ID == apiKeyID && middleware2.APIKeyUsable(c, apiKey, h.cfg)
		}
	}
	if err != nil && !errors.Is(err, service.ErrAPIKeyNotFound) {
		logger.FromContext(ctx).Warn("openai.codex_video_upload_key_lookup_failed", zap.Error(err))
	}
	return false
}

func writeCodexVideoUploadError(c *gin.Context, err error) {
	status, message := http.StatusInternalServerError, "the upload failed"
	var uploadErr *service.CodexVideoUploadError
	switch {
	case errors.As(err, &uploadErr):
		status, message = uploadErr.Status, uploadErr.Message
	case errors.Is(err, context.Canceled): // 客户端已断开，状态码只用于日志
		status, message = statusClientClosedRequest, "the client disconnected"
	}
	c.JSON(status, gin.H{"video_view_error": message})
}
