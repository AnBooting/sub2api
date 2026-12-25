package service

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

const (
	// OpenAIFileMaxBytes 是 OpenAI 的单文件上限，也是运行时设置不能越过的硬上限。
	OpenAIFileMaxBytes = 512 << 20

	openAIFileFieldMaxBytes    = 1 << 10
	openAIFileMetadataMaxBytes = 1 << 20
	// 请求体发完后等待上游受理结果的上限。客户端断开不会取消这段等待。
	openAIFileUploadResponseTimeout = 5 * time.Minute
	// 落库与孤儿清理各自的时限，独立于客户端连接。
	openAIFileFinalizeTimeout = 30 * time.Second
	// 上游已经结束后，给仍在发送的客户端的收尾时间。
	openAIFileAbortGrace = time.Second
	// 每个 upload_stall_timeout_seconds 窗口内至少要收到的字节数。
	openAIFileStallMinBytes = 64 << 10
)

var (
	errOpenAIFileUploadStopped = errors.New("upstream stopped reading the upload")
	errOpenAIFileUploadTimeout = errors.New("upload time limit reached")

	errOpenAIFileFormMalformed  = errors.New("malformed")
	errOpenAIFileFormTruncated  = errors.New("unexpected_eof")
	errOpenAIFileFormReadFailed = errors.New("connection_error")

	openAIFileIDPattern = regexp.MustCompile(`^file[-_][A-Za-z0-9_-]{1,200}$`)
)

// OpenAIFileOwner 是上传者身份，由认证结果填入。
type OpenAIFileOwner struct {
	UserID   int64
	APIKeyID int64
	GroupID  *int64
}

// openAIFileUploadRelay 逐段把客户端 multipart 重新编码给上游，边转发边计算大小与摘要。
// 结束边界只在全部字段校验通过后写出：校验失败时上游收到的始终是不完整请求，不会产生文件。
type openAIFileUploadRelay struct {
	src *multipart.Reader
	dst *multipart.Writer

	maxBytes int64
	// 按用户的字节配额；quotaMax 为 0 表示不限。
	quotaMax, quotaLeft int64
	// 客户端没有指定 expires_after 时补上的秒数，0 表示不补。
	defaultExpiresAfter int64
	// reserve 在写出结束边界之前以确切大小占用配额。
	reserve func(size int64) error
	relayed *atomic.Int64

	stall    *openAIFileBody
	filename string
	mime     string
	bytes    int64
	sha256   string
}

func (r *openAIFileUploadRelay) run() error {
	seen := make(map[string]bool, 4)
	for {
		part, err := r.src.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return r.clientReadError(err)
		}
		name := part.FormName()
		if seen[name] {
			return openAIFileInvalidRequest(name, "", fmt.Sprintf("Duplicate form field %q", name))
		}
		seen[name] = true
		switch name {
		case "file":
			err = r.relayFile(part)
		case "purpose", "expires_after[anchor]", "expires_after[seconds]":
			err = r.relayField(name, part)
		default:
			// 不回显字段名：它来自未经校验的分段头，可能是错位的正文。
			err = openAIFileInvalidRequest("", "unknown_parameter", "Unknown form field; only file, purpose, expires_after[anchor] and expires_after[seconds] are supported")
		}
		if err != nil {
			return err
		}
	}
	for _, name := range []string{"file", "purpose"} {
		if !seen[name] {
			return openAIFileInvalidRequest(name, "missing_required_parameter", fmt.Sprintf("Missing required form field %q", name))
		}
	}
	if r.defaultExpiresAfter > 0 && !seen["expires_after[anchor]"] && !seen["expires_after[seconds]"] {
		if err := r.dst.WriteField("expires_after[anchor]", "created_at"); err != nil {
			return err
		}
		if err := r.dst.WriteField("expires_after[seconds]", strconv.FormatInt(r.defaultExpiresAfter, 10)); err != nil {
			return err
		}
	}
	if err := r.reserve(r.bytes); err != nil {
		return err
	}
	return r.dst.Close()
}

func (r *openAIFileUploadRelay) relayField(name string, part *multipart.Part) error {
	value, err := io.ReadAll(io.LimitReader(part, openAIFileFieldMaxBytes+1))
	if err != nil {
		return r.clientReadError(err)
	}
	if len(value) > openAIFileFieldMaxBytes {
		return openAIFileInvalidRequest(name, "", fmt.Sprintf("Form field %q is too long", name))
	}
	if name == "purpose" && string(value) != OpenAIFilePurposeUserData {
		return openAIFileInvalidRequest("purpose", "unsupported_purpose", "Only purpose=user_data is supported")
	}
	return r.dst.WriteField(name, string(value))
}

func (r *openAIFileUploadRelay) relayFile(part *multipart.Part) error {
	r.filename = part.FileName()
	if r.filename == "" {
		return openAIFileInvalidRequest("file", "", "The file field must include a filename")
	}
	r.mime = strings.TrimSpace(part.Header.Get("Content-Type"))
	if r.mime == "" {
		r.mime = "application/octet-stream"
	}
	dst, err := r.dst.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {multipart.FileContentDisposition("file", r.filename)},
		"Content-Type":        {r.mime},
	})
	if err != nil {
		return err
	}
	digest := sha256.New()
	limit := r.maxBytes
	if r.quotaMax > 0 {
		limit = min(limit, r.quotaLeft)
	}
	src := &openAIFileSourceReader{src: io.LimitReader(part, limit+1), relayed: r.relayed}
	r.bytes, err = io.Copy(io.MultiWriter(dst, digest), src)
	if src.err != nil {
		return r.clientReadError(src.err)
	}
	if err != nil {
		return err
	}
	if r.bytes > r.maxBytes {
		return openAIFileTooLarge(r.maxBytes)
	}
	if r.bytes > limit {
		return openAIFileUserBytesError(r.quotaMax)
	}
	r.sha256 = hex.EncodeToString(digest.Sum(nil))
	return nil
}

// openAIFileSourceReader 记住读取侧错误，用来区分「客户端中断」与「上游停止接收」。
type openAIFileSourceReader struct {
	src     io.Reader
	relayed *atomic.Int64
	err     error
}

func (r *openAIFileSourceReader) Read(p []byte) (int, error) {
	n, err := r.src.Read(p)
	r.relayed.Add(int64(n))
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

func (r *openAIFileUploadRelay) clientReadError(err error) error {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return openAIFileTooLarge(r.maxBytes)
	case r.stall != nil && r.stall.stalled.Load():
		return openAIFileLimitError(http.StatusRequestTimeout, openAIFileLimitStall,
			fmt.Sprintf("The upload was too slow: at least %d bytes must arrive every %d seconds", openAIFileStallMinBytes, int64(r.stall.window/time.Second)))
	case pkghttputil.IsRequestBodyReadTimeout(err):
		return &OpenAIFileError{Status: http.StatusRequestTimeout, Type: "invalid_request_error", Code: "request_timeout",
			Message: "Timed out while reading the upload", cause: err}
	}
	// 只保留固定分类：标准库的解析错误会引用出错的原文，也就是上传正文，而日志会入库。
	invalid := openAIFileInvalidRequest("", "", "The multipart body is malformed or incomplete")
	invalid.cause = errOpenAIFileFormMalformed
	var netErr net.Error
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF):
		invalid.cause = errOpenAIFileFormTruncated
	case errors.As(err, &netErr):
		invalid.cause = errOpenAIFileFormReadFailed
	}
	return invalid
}

// openAIFileBody 读取客户端请求体，并要求每等待满一个 window 至少收到 openAIFileStallMinBytes。
// 只累计阻塞在读取上的时间：上游接收得慢不会算到客户端头上。它不依赖
// gateway.request_body_read_timeout_seconds，该值为 0 时仍然有效。
type openAIFileBody struct {
	src     io.Reader
	abort   func() // 让正在阻塞的读取立即返回；重复调用无副作用
	window  time.Duration
	stalled atomic.Bool
	waited  time.Duration
	got     int
}

func (b *openAIFileBody) Read(p []byte) (int, error) {
	watchdog := time.AfterFunc(b.window-b.waited, func() {
		b.stalled.Store(true)
		b.abort()
	})
	start := time.Now()
	n, err := b.src.Read(p)
	watchdog.Stop()
	b.waited += time.Since(start)
	if b.got += n; b.got >= openAIFileStallMinBytes {
		b.waited, b.got = 0, 0
	} else if b.waited >= b.window && err == nil {
		b.stalled.Store(true)
		return n, os.ErrDeadlineExceeded
	}
	return n, err
}

// openAIFileReadAborter 返回中止函数：持续把连接的读超时设为过去，直到 done 关闭。
// 外层的逐次读超时可能随后覆盖一次设置，因此需要重复。
func openAIFileReadAborter(control *http.ResponseController, done <-chan struct{}, aborted *atomic.Bool) func() {
	var once sync.Once
	return func() {
		if control == nil {
			return
		}
		once.Do(func() {
			aborted.Store(true)
			go func() {
				for {
					if err := control.SetReadDeadline(time.Unix(1, 0)); err != nil {
						return
					}
					select {
					case <-done:
						return
					case <-time.After(100 * time.Millisecond):
					}
				}
			}()
		})
	}
}

// Send 把 multipart 请求体流式转发给已选定的账号，返回上游的文件对象 JSON。
//
// 只有上游返回 id 且归属已落库才算成功。请求体一旦开始发送就不会换账号重试。
// 上游请求与落库都脱离客户端连接：客户端在上游受理后断开，文件仍会被登记。
func (u *OpenAIFileUpload) Send(ctx context.Context, c *gin.Context, account *Account, contentType string, body io.Reader) ([]byte, error) {
	respBody, err := u.send(ctx, c, account, contentType, body)
	u.service.openAIFilesLoad.observe(err)
	return respBody, err
}

func (u *OpenAIFileUpload) send(ctx context.Context, c *gin.Context, account *Account, contentType string, body io.Reader) ([]byte, error) {
	s, owner := u.service, u.owner
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		return nil, openAIFileInvalidRequest("", "", "Content-Type must be multipart/form-data with a boundary")
	}

	uploadCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	defer cancel(nil)
	bodyTimer := time.AfterFunc(time.Duration(u.settings.UploadTimeoutSeconds)*time.Second, func() { cancel(errOpenAIFileUploadTimeout) })
	defer bodyTimer.Stop()
	abortRead := u.abortRead
	if abortRead == nil {
		abortRead = func() {}
	}
	client := &openAIFileBody{src: body, abort: abortRead, window: time.Duration(u.settings.UploadStallTimeoutSeconds) * time.Second}
	pipeReader, pipeWriter := io.Pipe()
	relay := &openAIFileUploadRelay{
		stall: client,
		src:   multipart.NewReader(client, params["boundary"]), dst: multipart.NewWriter(pipeWriter),
		maxBytes: u.settings.MaxFileBytes, quotaMax: u.settings.MaxActiveBytesPerUser, quotaLeft: u.quotaLeft,
		defaultExpiresAfter: u.settings.DefaultExpiresAfterSeconds,
		reserve:             func(size int64) error { return u.reserve(ctx, size) },
		relayed:             &s.openAIFilesLoad.uploadBytes,
	}
	relayed := make(chan error, 1)
	go func() {
		relayErr := relay.run()
		if relayErr == nil && bodyTimer.Stop() {
			time.AfterFunc(openAIFileUploadResponseTimeout, func() { cancel(nil) })
		}
		_ = pipeWriter.CloseWithError(relayErr)
		relayed <- relayErr
	}()

	resp, sendErr := s.doOpenAIFileRequest(uploadCtx, openAIFileTransferAccount(account), http.MethodPost, openAIFilesEndpoint, pipeReader, relay.dst.FormDataContentType())
	// 上游可能没读完请求体就返回；关闭读端让转发协程退出，之后才能安全结束 handler。
	_ = pipeReader.CloseWithError(errOpenAIFileUploadStopped)
	// 仍在发送的客户端会立刻让转发协程因写入失败而结束；停住的客户端则要中止读取。
	abortTimer := time.AfterFunc(openAIFileAbortGrace, abortRead)
	relayErr := <-relayed
	abortTimer.Stop()
	log := logger.L().With(
		zap.String("component", "service.openai_files"),
		zap.Int64("user_id", owner.UserID), zap.Int64("api_key_id", owner.APIKeyID), zap.Int64("account_id", account.ID),
		zap.Int64("bytes", relay.bytes), zap.String("sha256", relay.sha256),
	)

	accepted := sendErr == nil && resp.StatusCode >= 200 && resp.StatusCode < 300
	if sendErr != nil && relayErr != nil && errors.Is(context.Cause(uploadCtx), errOpenAIFileUploadTimeout) {
		return nil, openAIFileLimitError(http.StatusRequestTimeout, openAIFileLimitTimeout,
			fmt.Sprintf("The upload did not finish within the limit of %d seconds", u.settings.UploadTimeoutSeconds))
	}
	var clientErr *OpenAIFileError
	// 上游已经应答、只是为了结束等待才由本站中止读取时，以上游的应答为准。
	refusedFirst := sendErr == nil && u.ReadAborted() && !client.stalled.Load()
	if !accepted && !refusedFirst && errors.As(relayErr, &clientErr) {
		// 请求体因客户端原因中断，上游的失败只是它的后果。
		if resp != nil {
			_ = resp.Body.Close()
		}
		return nil, clientErr
	}
	if sendErr != nil {
		if relayErr == nil {
			s.openAIFilesLoad.unrecorded.Add(1)
			// 请求体已完整发出但没有拿到响应：上游可能已存下文件，而 id 无从得知。
			log.Error("openai_files.upload_outcome_unknown", zap.String("error", sanitizeUpstreamErrorMessage(sendErr.Error())))
		}
		return nil, openAIFileTransportError(c, sendErr)
	}
	defer func() { _ = resp.Body.Close() }()
	if !accepted {
		return nil, openAIFileUpstreamError(c, resp, "")
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, openAIFileMetadataMaxBytes))
	if err != nil {
		err = openAIFileTransportFailure(err)
	}
	fileID := gjson.GetBytes(respBody, "id").String()
	if err != nil || !gjson.ValidBytes(respBody) || !openAIFileIDPattern.MatchString(fileID) {
		s.openAIFilesLoad.unrecorded.Add(1)
		log.Error("openai_files.upload_response_invalid", zap.Int("upstream_status", resp.StatusCode), zap.Error(err))
		return nil, openAIFileTransportError(c, errors.New("upstream returned an unusable file object"))
	}
	log = log.With(zap.String("file_id", fileID))
	if relayErr != nil {
		s.removeOrphanOpenAIFile(ctx, log, account, fileID)
		return nil, relayErr
	}

	file := &OpenAIFile{
		UserID: owner.UserID, APIKeyID: owner.APIKeyID, GroupID: owner.GroupID, AccountID: account.ID,
		UpstreamFileID: fileID, Filename: relay.filename, MIME: relay.mime, Bytes: relay.bytes,
		Purpose: OpenAIFilePurposeUserData, SHA256: relay.sha256,
		Status:    firstNonEmptyString(gjson.GetBytes(respBody, "status").String(), "uploaded"),
		CreatedAt: time.Now(),
	}
	if created := gjson.GetBytes(respBody, "created_at").Int(); created > 0 {
		file.CreatedAt = time.Unix(created, 0)
	}
	if expires := gjson.GetBytes(respBody, "expires_at").Int(); expires > 0 {
		at := time.Unix(expires, 0)
		file.ExpiresAt = &at
	}
	storeCtx, cancelStore := context.WithTimeout(context.WithoutCancel(ctx), openAIFileFinalizeTimeout)
	defer cancelStore()
	if err := s.openAIFileRepo.Create(storeCtx, file, u.leaseID); err != nil {
		log.Error("openai_files.record_failed", zap.Error(err))
		s.removeOrphanOpenAIFile(ctx, log, account, fileID)
		return nil, &OpenAIFileError{Status: http.StatusInternalServerError, Type: "server_error", Code: "file_record_failed",
			Message: "The file could not be recorded and was not kept; upload it again", cause: err}
	}
	u.leaseID = 0
	return respBody, nil
}

// removeOrphanOpenAIFile 删除上游已受理但没有登记的文件。失败时日志带 file_id 与账号供人工清理。
func (s *OpenAIGatewayService) removeOrphanOpenAIFile(ctx context.Context, log *zap.Logger, account *Account, fileID string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAIFileFinalizeTimeout)
	defer cancel()
	resp, err := s.doOpenAIFileRequest(cleanupCtx, account, http.MethodDelete, openAIFilesEndpoint+"/"+fileID, nil, "")
	if err != nil {
		s.openAIFilesLoad.unrecorded.Add(1)
		log.Error("openai_files.orphan_cleanup_failed", zap.String("error", sanitizeUpstreamErrorMessage(err.Error())))
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		s.openAIFilesLoad.unrecorded.Add(1)
		log.Error("openai_files.orphan_cleanup_failed", zap.Int("upstream_status", resp.StatusCode))
	}
}

// ForgetOpenAIFile 用于持有文件的账号已不存在的情况：没有凭据可以删除上游副本，只标记本地行，
// 并记下 id 供人工核对。
func (s *OpenAIGatewayService) ForgetOpenAIFile(ctx context.Context, file *OpenAIFile) error {
	markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAIFileFinalizeTimeout)
	defer cancel()
	if err := s.openAIFileRepo.MarkDeleted(markCtx, file.ID, time.Now()); err != nil {
		return openAIFileStoreError(err)
	}
	s.openAIFilesLoad.unrecorded.Add(1)
	logger.L().Warn("openai_files.upstream_copy_orphaned", zap.String("file_id", file.UpstreamFileID),
		zap.Int64("user_id", file.UserID), zap.Int64("account_id", file.AccountID))
	return nil
}

// FetchOpenAIFile 返回上游的文件对象 JSON。
func (s *OpenAIGatewayService) FetchOpenAIFile(ctx context.Context, c *gin.Context, account *Account, file *OpenAIFile) ([]byte, error) {
	resp, err := s.openAIFileOperation(ctx, c, account, http.MethodGet, file, "")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, openAIFileMetadataMaxBytes))
	if err != nil {
		return nil, openAIFileTransportError(c, openAIFileTransportFailure(err))
	}
	return body, nil
}

// OpenOpenAIFileContent 打开上游内容流；调用方负责关闭 Body。
func (s *OpenAIGatewayService) OpenOpenAIFileContent(ctx context.Context, c *gin.Context, account *Account, file *OpenAIFile) (*http.Response, error) {
	return s.openAIFileOperation(ctx, c, openAIFileTransferAccount(account), http.MethodGet, file, "/content")
}

// DeleteOpenAIFile 先删上游，成功或上游已不存在时才标记本地行。
// 上游删除后若标记失败，重试会得到上游 404 并补上标记。账号换成另一个项目的 Key 后上游同样
// 回答 404，而副本可能还在原项目里，因此 404 时记下 id 供人工核对。
func (s *OpenAIGatewayService) DeleteOpenAIFile(ctx context.Context, c *gin.Context, account *Account, file *OpenAIFile) error {
	resp, err := s.openAIFileOperation(ctx, c, account, http.MethodDelete, file, "")
	if err != nil {
		var fileErr *OpenAIFileError
		if !errors.As(err, &fileErr) || fileErr.Status != http.StatusNotFound {
			return err
		}
		logger.L().Warn("openai_files.upstream_copy_missing", zap.String("file_id", file.UpstreamFileID),
			zap.Int64("user_id", file.UserID), zap.Int64("account_id", file.AccountID))
	} else {
		_ = resp.Body.Close()
	}
	markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAIFileFinalizeTimeout)
	defer cancel()
	if err := s.openAIFileRepo.MarkDeleted(markCtx, file.ID, time.Now()); err != nil {
		return openAIFileStoreError(err)
	}
	return nil
}

func (s *OpenAIGatewayService) openAIFileOperation(
	ctx context.Context, c *gin.Context, account *Account, method string, file *OpenAIFile, suffix string,
) (*http.Response, error) {
	resp, err := s.doOpenAIFileRequest(ctx, account, method, openAIFilesEndpoint+"/"+url.PathEscape(file.UpstreamFileID)+suffix, nil, "")
	if err != nil {
		return nil, openAIFileTransportError(c, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer func() { _ = resp.Body.Close() }()
		return nil, openAIFileUpstreamError(c, resp, file.UpstreamFileID)
	}
	return resp, nil
}

// openAIFileRelayContextKey 标记 Files API 自身的请求：请求体是流式的文件内容，不含文件引用。
type openAIFileRelayContextKey struct{}

// doOpenAIFileRequest 向账号的 Files API 发一次请求。文件操作不是推理：调用方的 ctx 不挂
// 请求发送预算，因此 doOpenAIUpstream 内的预算闸门不计数也不拦截（与 count_tokens 相同）。
func (s *OpenAIGatewayService) doOpenAIFileRequest(
	ctx context.Context, account *Account, method, path string, body io.Reader, contentType string,
) (*http.Response, error) {
	// 账号配置可能在选号之后变化；文件与密钥只能发往官方域名。
	if !account.HostsOpenAIFiles() {
		return nil, fmt.Errorf("account %d no longer points to %s", account.ID, openAIFilesHost)
	}
	apiKey := strings.TrimSpace(account.GetOpenAIProtocolAPIKey())
	if apiKey == "" {
		return nil, fmt.Errorf("account %d missing api_key", account.ID)
	}
	baseURL, err := s.validateUpstreamBaseURL(account.GetOpenAIFormatBaseURL())
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, openAIFileRelayContextKey{}, true)
	req, err := http.NewRequestWithContext(WithHTTPUpstreamProfile(ctx, HTTPUpstreamProfileOpenAI), method, buildOpenAIEndpointURL(baseURL, path), body)
	if err != nil {
		return nil, fmt.Errorf("build upstream request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if customUA := account.GetOpenAIUserAgent(); customUA != "" {
		req.Header.Set("User-Agent", customUA)
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header)
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	resp, err := s.doOpenAIUpstream(req, proxyURL, account)
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return nil, openAIFileTransportFailure(err)
	}
	return resp, err
}

// openAIFileTransferAccount 返回传输文件内容时使用的账号副本：它对应独立的连接池条目。账号隔离
// 模式下每账号的连接数等于其并发数，长时间的传输不能占掉推理请求的连接。
func openAIFileTransferAccount(account *Account) *Account {
	transfer := *account
	transfer.ID, transfer.Concurrency = -account.ID, 0 // 0 = 使用全局的连接数上限
	return &transfer
}

// openAIFileTransportFailure 只放行内容固定的传输错误。net/http 解析应答失败时会引用收到的
// 原文，此时改为只报告错误类型。
func openAIFileTransportFailure(err error) error {
	inner := err
	var urlErr *url.Error // 它自身实现了 net.Error，必须看被包装的错误
	if errors.As(err, &urlErr) {
		inner = urlErr.Err
	}
	var (
		netErr  net.Error
		certErr *tls.CertificateVerificationError
		fileErr *OpenAIFileError
	)
	if errors.Is(inner, context.Canceled) || errors.Is(inner, context.DeadlineExceeded) ||
		errors.Is(inner, io.EOF) || errors.Is(inner, io.ErrUnexpectedEOF) ||
		errors.As(inner, &netErr) || errors.As(inner, &certErr) || errors.As(inner, &fileErr) {
		return err
	}
	return fmt.Errorf("upstream transport failure (%T)", inner)
}

func openAIFileTransportError(c *gin.Context, err error) *OpenAIFileError {
	setOpsUpstreamError(c, 0, sanitizeUpstreamErrorMessage(err.Error()), "")
	return &OpenAIFileError{Status: http.StatusBadGateway, Type: "upstream_error", Message: "Upstream file request failed", cause: err}
}

// openAIFileUpstreamError 保留上游拒绝的状态码与含义。401/403 说明的是网关账号的凭据，
// 不是客户端的 Key，改为 502 且不回显上游文案。
func openAIFileUpstreamError(c *gin.Context, resp *http.Response, fileID string) *OpenAIFileError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	upstream := gjson.GetBytes(body, "error")
	message := sanitizeUpstreamErrorMessage(strings.TrimSpace(upstream.Get("message").String()))
	setOpsUpstreamError(c, resp.StatusCode, message, "")
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return &OpenAIFileError{Status: http.StatusBadGateway, Type: "upstream_error", Message: "The OpenAI account for this file rejected the request"}
	case resp.StatusCode == http.StatusNotFound && fileID != "":
		return OpenAIFileNotFound(fileID)
	case resp.StatusCode < 400:
		return &OpenAIFileError{Status: http.StatusBadGateway, Type: "upstream_error", Message: "Unexpected upstream response"}
	}
	return &OpenAIFileError{
		Status:     resp.StatusCode,
		Type:       firstNonEmptyString(upstream.Get("type").String(), "upstream_error"),
		Code:       upstream.Get("code").String(),
		Param:      upstream.Get("param").String(),
		Message:    firstNonEmptyString(message, "Upstream file request failed"),
		RetryAfter: resp.Header.Get("Retry-After"),
	}
}
