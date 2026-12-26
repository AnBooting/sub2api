package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// OpenAIFilesEnabled 报告 Files 中继当前是否开启。
func (h *OpenAIGatewayHandler) OpenAIFilesEnabled(c *gin.Context) bool {
	return h != nil && h.gatewayService.OpenAIFilesEnabled(c.Request.Context())
}

// RequireOpenAIFiles 是 Files 路由的第一个中间件：关闭时的应答与路由未注册时相同。
func (h *OpenAIGatewayHandler) RequireOpenAIFiles(c *gin.Context) {
	if !h.OpenAIFilesEnabled(c) {
		c.Data(http.StatusNotFound, "text/plain", []byte("404 page not found"))
		c.Abort()
		return
	}
	// 后面的中间件会换掉 c.Writer 并遮住底层连接，因此在这里取得连接的控制器。
	c.Set(openAIFileConnControlKey, http.NewResponseController(c.Writer))
}

const openAIFileConnControlKey = "openai_file_conn_control"

// RedirectOpenAIFilesTrailingSlash 取代 gin 对尾斜杠的自动重定向：路由始终注册，自动重定向在
// 功能关闭时也会生效。
func (h *OpenAIGatewayHandler) RedirectOpenAIFilesTrailingSlash(c *gin.Context) {
	code := http.StatusMovedPermanently
	if c.Request.Method != http.MethodGet {
		code = http.StatusTemporaryRedirect
	}
	target := *c.Request.URL
	target.Path, target.RawPath = strings.TrimSuffix(target.Path, "/"), ""
	c.Redirect(code, target.RequestURI())
}

func openAIFileErrorBody(err *service.OpenAIFileError) gin.H {
	nullable := func(value string) any {
		if value == "" {
			return nil
		}
		return value
	}
	return gin.H{"message": err.Message, "type": err.Type, "param": nullable(err.Param), "code": nullable(err.Code)}
}

func asOpenAIFileError(err error) *service.OpenAIFileError {
	var fileErr *service.OpenAIFileError
	if errors.As(err, &fileErr) {
		return fileErr
	}
	return &service.OpenAIFileError{Status: http.StatusInternalServerError, Type: "server_error", Message: "File request failed"}
}

func writeOpenAIFileError(c *gin.Context, reqLog *zap.Logger, err error) {
	if failoverClientGone(c) {
		return
	}
	sendOpenAIFileError(c, reqLog, err)
}

func sendOpenAIFileError(c *gin.Context, reqLog *zap.Logger, err error) {
	fileErr := asOpenAIFileError(err)
	reqLog.Warn("openai_files.request_failed", zap.Int("status", fileErr.Status), zap.String("code", fileErr.Code), zap.Error(err))
	// /responses 的 compact 心跳可能已提交 200，此时只能以流内事件结束。
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		service.MarkOpsStreamError(c, fileErr.Type, fileErr.Message, fileErr.Status)
		if writeResponsesFailedSSE(c, fileErr.Type, fileErr.Code, fileErr.Message) {
			return
		}
	}
	if fileErr.RetryAfter != "" {
		c.Header("Retry-After", fileErr.RetryAfter)
	}
	envelope := gin.H{"error": openAIFileErrorBody(fileErr)}
	if strings.Contains(c.Request.URL.Path, "/messages") {
		envelope["type"] = "error" // Anthropic 协议入口的错误信封
	}
	c.JSON(fileErr.Status, envelope)
}

func (h *OpenAIGatewayHandler) beginOpenAIFileRequest(c *gin.Context, operation string) (*service.APIKey, middleware2.AuthSubject, *zap.Logger, bool) {
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return nil, middleware2.AuthSubject{}, nil, false
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return nil, middleware2.AuthSubject{}, nil, false
	}
	reqLog := requestLogger(c, "handler.openai_gateway.files",
		zap.String("operation", operation),
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	if !h.ensureResponsesDependencies(c, reqLog) {
		return nil, middleware2.AuthSubject{}, nil, false
	}
	setOpsRequestContext(c, "", false)
	setOpsEndpointContext(c, "", int16(service.RequestTypeSync))
	// 文件操作没有 token 收入，不参与分组利润门。
	c.Request = c.Request.WithContext(service.WithOpenAIProfitControlSuppressed(c.Request.Context()))
	return apiKey, subject, reqLog, true
}

func (h *OpenAIGatewayHandler) acquireOpenAIFileAccountSlot(c *gin.Context, apiKey *service.APIKey, selection *service.AccountSelectionResult, reqLog *zap.Logger) (func(), bool) {
	setOpsSelectedAccount(c, selection.Account.ID, selection.Account.Platform)
	streamStarted := false
	release, result := h.acquireResponsesAccountSlot(c, apiKey.GroupID, "", selection, false, &streamStarted, reqLog)
	if release == nil {
		release = func() {}
	}
	return release, result == openAISlotAcquireOK
}

// UploadFile 处理 POST /v1/files。请求体从不整体读入内存或落盘。上传可能持续很久，因此不占用
// 用户与账号的推理并发槽位，只受上传自己的实例与用户并发限制约束。
func (h *OpenAIGatewayHandler) UploadFile(c *gin.Context) {
	apiKey, subject, reqLog, ok := h.beginOpenAIFileRequest(c, "upload")
	if !ok {
		return
	}
	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai_files.billing_check_failed", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.errorResponse(c, status, code, message)
		return
	}
	value, _ := c.Get(openAIFileConnControlKey)
	control, _ := value.(*http.ResponseController)
	upload, err := h.gatewayService.BeginOpenAIFileUpload(c.Request.Context(),
		service.OpenAIFileOwner{UserID: subject.UserID, APIKeyID: apiKey.ID, GroupID: apiKey.GroupID}, c.Request.ContentLength, control)
	if err != nil {
		writeOpenAIFileError(c, reqLog, err)
		return
	}
	defer upload.Close(c.Request.Context())
	// net/http 在发出响应头之前会排空未读的请求体。必须在 Close 之前发出：中止读取只在
	// Close 之前有效，否则停住的客户端会让响应与连接一直等待。
	fail := func(respond func(*gin.Context, *zap.Logger, error), err error) {
		upload.Fail()
		respond(c, reqLog, err)
		if c.Writer.Written() {
			c.Writer.Flush()
		}
	}
	account, err := h.gatewayService.SelectOpenAIFileUploadAccount(c.Request.Context(), subject.UserID, apiKey.GroupID)
	if err != nil {
		markOpsRoutingCapacityLimited(c)
		fail(writeOpenAIFileError, err)
		return
	}
	setOpsSelectedAccount(c, account.ID, account.Platform)

	body, err := upload.Send(c.Request.Context(), c, account, c.GetHeader("Content-Type"), c.Request.Body)
	if err != nil {
		var fileErr *service.OpenAIFileError
		if upload.ReadAborted() || (errors.As(err, &fileErr) && fileErr.Status == http.StatusRequestTimeout) {
			fail(sendOpenAIFileError, err)
			return
		}
		fail(writeOpenAIFileError, err)
		return
	}
	c.Data(http.StatusOK, "application/json", body)
}

// ListFiles 处理 GET /v1/files，只返回归属表中该用户自己的文件。
func (h *OpenAIGatewayHandler) ListFiles(c *gin.Context) {
	_, subject, reqLog, ok := h.beginOpenAIFileRequest(c, "list")
	if !ok {
		return
	}
	query := service.OpenAIFileListQuery{UserID: subject.UserID, Purpose: c.Query("purpose"), Limit: service.OpenAIFileListMaxLimit}
	if raw := c.Query("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > service.OpenAIFileListMaxLimit {
			writeOpenAIFileError(c, reqLog, &service.OpenAIFileError{Status: http.StatusBadRequest, Type: "invalid_request_error", Param: "limit",
				Message: fmt.Sprintf("limit must be between 1 and %d", service.OpenAIFileListMaxLimit)})
			return
		}
		query.Limit = limit
	}
	switch c.DefaultQuery("order", "desc") {
	case "asc":
		query.Ascending = true
	case "desc":
	default:
		writeOpenAIFileError(c, reqLog, &service.OpenAIFileError{Status: http.StatusBadRequest, Type: "invalid_request_error", Param: "order",
			Message: "order must be asc or desc"})
		return
	}
	files, hasMore, err := h.gatewayService.ListOpenAIFiles(c.Request.Context(), query, c.Query("after"))
	if err != nil {
		writeOpenAIFileError(c, reqLog, err)
		return
	}
	data := make([]gin.H, 0, len(files))
	firstID, lastID := "", ""
	for _, file := range files {
		item := gin.H{
			"id": file.UpstreamFileID, "object": "file", "bytes": file.Bytes, "created_at": file.CreatedAt.Unix(),
			"expires_at": nil, "filename": file.Filename, "purpose": file.Purpose, "status": file.Status,
		}
		if file.ExpiresAt != nil {
			item["expires_at"] = file.ExpiresAt.Unix()
		}
		data = append(data, item)
	}
	if len(files) > 0 {
		firstID, lastID = files[0].UpstreamFileID, files[len(files)-1].UpstreamFileID
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": data, "first_id": firstID, "last_id": lastID, "has_more": hasMore})
}

// withOwnedOpenAIFile 校验归属、取得并发槽位后在持有文件的账号上执行单文件操作。
// 文件已删除时 selection 为 nil，account 传 nil，由 run 决定如何应答。
// run 可以提前调用 releaseAccount 让出账号槽位；没有调用时在返回后释放，只会释放一次。
func (h *OpenAIGatewayHandler) withOwnedOpenAIFile(c *gin.Context, operation string, run func(file *service.OpenAIFile, account *service.Account, releaseAccount func()) error) {
	apiKey, subject, reqLog, ok := h.beginOpenAIFileRequest(c, operation)
	if !ok {
		return
	}
	file, selection, err := h.gatewayService.ResolveOpenAIFileAccount(c.Request.Context(), subject.UserID, c.Param("file_id"))
	if operation == "delete" && file != nil && errors.Is(err, service.ErrAccountNotFound) {
		if err = h.gatewayService.ForgetOpenAIFile(c.Request.Context(), file); err == nil {
			// 上游副本无法删除，如实告知。
			c.JSON(http.StatusOK, gin.H{"id": file.UpstreamFileID, "object": "file", "deleted": true, "upstream_deleted": false})
			return
		}
	}
	if err != nil {
		writeOpenAIFileError(c, reqLog, err)
		return
	}
	var account *service.Account
	releaseAccount := func() {}
	if selection != nil {
		streamStarted := false
		releaseUser, acquired := h.acquireResponsesUserSlot(c, subject.UserID, subject.Concurrency, false, &streamStarted, reqLog)
		if !acquired {
			return
		}
		if releaseUser != nil {
			defer releaseUser()
		}
		release, ok := h.acquireOpenAIFileAccountSlot(c, apiKey, selection, reqLog)
		if !ok {
			return
		}
		releaseAccount = release // 可重复调用，只释放一次
		defer releaseAccount()
		account = selection.Account
	}
	if err := run(file, account, releaseAccount); err != nil {
		writeOpenAIFileError(c, reqLog, err)
	}
}

// GetFile 处理 GET /v1/files/{file_id}。
func (h *OpenAIGatewayHandler) GetFile(c *gin.Context) {
	h.withOwnedOpenAIFile(c, "retrieve", func(file *service.OpenAIFile, account *service.Account, _ func()) error {
		if account == nil {
			return service.OpenAIFileNotFound(file.UpstreamFileID)
		}
		body, err := h.gatewayService.FetchOpenAIFile(c.Request.Context(), c, account, file)
		if err == nil {
			c.Data(http.StatusOK, "application/json", body)
		}
		return err
	})
}

// GetFileContent 处理 GET /v1/files/{file_id}/content，内容流式转发。
func (h *OpenAIGatewayHandler) GetFileContent(c *gin.Context) {
	h.withOwnedOpenAIFile(c, "content", func(file *service.OpenAIFile, account *service.Account, releaseAccount func()) error {
		if account == nil {
			return service.OpenAIFileNotFound(file.UpstreamFileID)
		}
		resp, err := h.gatewayService.OpenOpenAIFileContent(c.Request.Context(), c, account, file)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		// 传输速度取决于客户端，不能让慢速下载占住账号的推理槽位；用户槽位保持到结束。
		releaseAccount()
		for _, name := range []string{"Content-Type", "Content-Disposition"} {
			if value := resp.Header.Get(name); value != "" {
				c.Header(name, value)
			}
		}
		if resp.ContentLength >= 0 {
			c.Header("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
		}
		c.Status(http.StatusOK)
		written, err := io.Copy(c.Writer, resp.Body)
		h.gatewayService.AddOpenAIFileDownloadBytes(written)
		// 正常结束会让客户端把截断的内容当成完整文件：HTTP/2 重置流；HTTP/1 长度未知时断开连接，
		// 长度已知时 net/http 会自行断开。
		if err != nil && c.Request.ProtoMajor >= 2 {
			// 写期限已过会使 HTTP/2 服务端立即发送 RST_STREAM。
			value, _ := c.Get(openAIFileConnControlKey)
			if control, ok := value.(*http.ResponseController); ok {
				_ = control.SetWriteDeadline(time.Unix(1, 0))
			}
		} else if err != nil && resp.ContentLength < 0 {
			if conn, _, hijackErr := c.Writer.Hijack(); hijackErr == nil {
				_ = conn.Close()
			}
		}
		return nil
	})
}

// DeleteFile 处理 DELETE /v1/files/{file_id}；重复删除返回同样的成功结果。
func (h *OpenAIGatewayHandler) DeleteFile(c *gin.Context) {
	h.withOwnedOpenAIFile(c, "delete", func(file *service.OpenAIFile, account *service.Account, _ func()) error {
		if account != nil {
			if err := h.gatewayService.DeleteOpenAIFile(c.Request.Context(), c, account, file); err != nil {
				return err
			}
		}
		c.JSON(http.StatusOK, gin.H{"id": file.UpstreamFileID, "object": "file", "deleted": true})
		return nil
	})
}

// pinOpenAIFileReferences 校验 /responses 请求引用的文件，并把选号固定到持有它们的账号。
// 返回 pinned=false 时请求行为不变；ok=false 时错误响应已写出。
func (h *OpenAIGatewayHandler) pinOpenAIFileReferences(c *gin.Context, reqLog *zap.Logger, groupID *int64, userID int64, previousResponseID string, body []byte) (pinned, ok bool) {
	accountID, err := h.gatewayService.ResolveOpenAIFileReferences(c.Request.Context(), userID, body)
	if err == nil && accountID > 0 {
		err = h.gatewayService.CheckOpenAIFilePinContinuation(c.Request.Context(), groupID, previousResponseID, accountID)
	}
	if err != nil {
		writeOpenAIFileError(c, reqLog, err)
		return false, false
	}
	if accountID == 0 {
		return false, true
	}
	c.Request = c.Request.WithContext(service.WithOpenAIFilePin(c.Request.Context(), userID, accountID))
	return true, true
}

const openAIFilePinnedUnavailableMessage = "The OpenAI account that stores the referenced files is unavailable, does not serve this model, or is not in this API key's group; the request was not sent to another account"

const openAIFileOnlyResponsesMessage = "Uploaded files are only supported on POST /v1/responses"

// RejectOpenAIFileReferences 是 /v1/responses（含 compact、input_tokens）以外全部推理入口共用的检查：这些入口不固定账号，
// 引用已登记的文件会绕过归属校验，因此在选号与转发之前拒绝。挂在统一中间件链上，
// 新增入口自动受保护。关闭时仍查已登记引用的归属；请求不含 file_id 时不查表。
func (h *OpenAIGatewayHandler) RejectOpenAIFileReferences() gin.HandlerFunc {
	return func(c *gin.Context) {
		if h == nil || !h.gatewayService.OpenAIFileChecksActive(c.Request.Context()) {
			c.Next()
			return
		}
		switch c.FullPath() {
		case "/v1/responses", "/responses", "/backend-api/codex/responses":
			c.Next() // 由 handler 校验并固定账号；WebSocket 逐帧检查
			return
		}
		switch strings.Trim(c.Param("subpath"), "/") {
		case "compact", "input_tokens":
			c.Next() // 引用文件的长对话要能压缩与计数，规则与 /responses 相同
			return
		}
		if c.Request.Body == nil || c.Request.Body == http.NoBody {
			c.Next()
			return
		}
		subject, ok := middleware2.GetAuthSubjectFromContext(c)
		if !ok {
			h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
			c.Abort()
			return
		}
		reqLog := requestLogger(c, "handler.openai_gateway.files", zap.String("operation", "reject_reference"), zap.Int64("user_id", subject.UserID))
		body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
		if err != nil {
			if !handleRequestBodyReadError(c, reqLog, err) {
				status, message := requestBodyReadFailure(reqLog, c.Request, err)
				h.errorResponse(c, status, "invalid_request_error", message)
			}
			c.Abort()
			return
		}
		requestmodel.ResetRequestBody(c.Request, body)
		if err := h.gatewayService.RejectOpenAIFileReferences(c.Request.Context(), subject.UserID, c.GetHeader("Content-Type"), body, openAIFileOnlyResponsesMessage); err != nil {
			writeOpenAIFileError(c, reqLog, err)
			c.Abort()
			return
		}
		c.Next()
	}
}

// rejectOpenAIFileReferencesWS 在 WebSocket 入口拒绝已登记的文件引用。
//
// 连接的账号在首帧就已选定并跨 turn 复用，还带有 turn 级换号与换组重放；后续帧引用的文件
// 可能属于另一个账号，无法在同一连接上满足「固定且不换号」，因此这里只拒绝、不固定。
func (h *OpenAIGatewayHandler) rejectOpenAIFileReferencesWS(ctx context.Context, conn *coderws.Conn, userID int64, payload []byte) *service.OpenAIFileError {
	err := h.gatewayService.RejectOpenAIFileReferences(ctx, userID, "", payload, "Uploaded files are not supported over WebSocket; send this request with HTTP POST /v1/responses")
	if err == nil {
		return nil
	}
	fileErr := asOpenAIFileError(err)
	if event, marshalErr := json.Marshal(gin.H{"type": "error", "status": fileErr.Status, "error": openAIFileErrorBody(fileErr)}); marshalErr == nil {
		writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_ = conn.Write(writeCtx, coderws.MessageText, event)
	}
	return fileErr
}
