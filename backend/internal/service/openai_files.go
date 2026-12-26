package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	coderws "github.com/coder/websocket"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

const (
	openAIFilesEndpoint = "/v1/files"
	openAIFilesHost     = "api.openai.com"

	// OpenAIFilePurposeUserData 是目前唯一放行的 purpose。
	OpenAIFilePurposeUserData = "user_data"
	// OpenAIFileStatusDeleted 标记已删除的行；行本身保留，旧 id 仍能认出归属。
	OpenAIFileStatusDeleted = "deleted"

	OpenAIFileListMaxLimit = 10000

	// 官方线型的文件引用不超过 6 层；含 file_id 的请求嵌套超过上限时直接拒绝。
	openAIFileReferenceMaxDepth = 64
)

// ErrOpenAIFileStoreNotConfigured 表示归属表不可用；调用方必须拒绝请求，不得按「未知 id」放行。
var ErrOpenAIFileStoreNotConfigured = errors.New("openai file store is not configured")

// OpenAIFile 是一条文件归属记录。只含元数据，不含文件内容与凭据。
type OpenAIFile struct {
	ID             int64
	UserID         int64
	APIKeyID       int64
	GroupID        *int64
	AccountID      int64
	UpstreamFileID string
	Filename       string
	MIME           string
	Bytes          int64
	Purpose        string
	SHA256         string
	Status         string
	CreatedAt      time.Time
	ExpiresAt      *time.Time
	DeletedAt      *time.Time
}

func (f *OpenAIFile) deleted() bool { return f.DeletedAt != nil || f.Status == OpenAIFileStatusDeleted }

func (f *OpenAIFile) expired(now time.Time) bool {
	return f.ExpiresAt != nil && !f.ExpiresAt.After(now)
}

// OpenAIFileListQuery 是 GET /v1/files 的查询条件；UserID 由认证结果填入。
type OpenAIFileListQuery struct {
	UserID    int64
	Purpose   string
	Ascending bool
	Limit     int
	// After 是上一页最后一个文件，已由服务层确认属于同一用户。
	After *OpenAIFile
	Now   time.Time
}

type OpenAIFileRepository interface {
	// Create 登记文件并在同一条语句里删除上传占位，配额统计不会重复或遗漏。
	Create(ctx context.Context, file *OpenAIFile, leaseID int64) error
	// GetByUpstreamIDs 返回已登记的行（含已删除、已过期），不按用户过滤：
	// 调用方需要区分「别人的文件」与「未登记的 id」。
	GetByUpstreamIDs(ctx context.Context, ids []string) ([]*OpenAIFile, error)
	ListByUser(ctx context.Context, query OpenAIFileListQuery) ([]*OpenAIFile, error)
	MarkDeleted(ctx context.Context, id int64, deletedAt time.Time) error
	// LatestActiveAccountID 返回该用户在该分组内最近一个未删除、未过期文件所在的账号，没有则为 0。
	LatestActiveAccountID(ctx context.Context, userID int64, groupID *int64, now time.Time) (int64, error)
	// AcquireUploadLease 在用户级锁内检查配额并占位，返回占位 id 与剩余字节配额（不限时为 0）。
	AcquireUploadLease(ctx context.Context, req OpenAIFileUploadLeaseRequest) (leaseID, quotaLeft int64, err error)
	// ReserveUploadBytes 在用户级锁内把占位更新为确切大小，超出 MaxBytes 时返回 ErrOpenAIFileUserBytes。
	ReserveUploadBytes(ctx context.Context, leaseID int64, req OpenAIFileUploadLeaseRequest) error
	ReleaseUploadLease(ctx context.Context, leaseID int64) error
	// ActiveFileAccountIDs 返回该用户有效文件所在的全部账号。
	ActiveFileAccountIDs(ctx context.Context, userID int64, now time.Time) ([]int64, error)
}

// OpenAIFileError 是可直接按 OpenAI 错误形状返回给客户端的错误。
type OpenAIFileError struct {
	Status     int
	Type       string
	Code       string
	Param      string
	Message    string
	RetryAfter string
	// limit 是触发拒绝的限制名，供负载统计使用。
	limit string
	cause error
}

func (e *OpenAIFileError) Error() string {
	if e.cause != nil {
		return e.Message + ": " + e.cause.Error()
	}
	return e.Message
}

func (e *OpenAIFileError) Unwrap() error { return e.cause }

func openAIFileInvalidRequest(param, code, message string) *OpenAIFileError {
	return &OpenAIFileError{Status: http.StatusBadRequest, Type: "invalid_request_error", Code: code, Param: param, Message: message}
}

// OpenAIFileNotFound 同时用于「不存在」与「属于其他用户」，两者对客户端必须一致。
func OpenAIFileNotFound(id string) *OpenAIFileError {
	return &OpenAIFileError{Status: http.StatusNotFound, Type: "invalid_request_error", Param: "id", Message: "No such File object: " + id}
}

func openAIFileStoreError(err error) *OpenAIFileError {
	return &OpenAIFileError{Status: http.StatusServiceUnavailable, Type: "server_error", Code: "file_store_unavailable",
		Message: "File ownership could not be verified; retry later", cause: err}
}

func openAIFilesDisabledError() *OpenAIFileError {
	return openAIFileInvalidRequest("file_id", "openai_files_disabled", "OpenAI Files is disabled; this file reference cannot be used")
}

// HostsOpenAIFiles 报告账号是否直连 OpenAI 官方 Files API：仅 API Key 账号，且实际
// base_url 指向 api.openai.com。OAuth 与第三方中转没有可用或可信的文件存储。
func (a *Account) HostsOpenAIFiles() bool {
	if a == nil || !a.IsOpenAIApiKey() {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(a.GetOpenAIFormatBaseURL()))
	return err == nil && strings.EqualFold(parsed.Scheme, "https") && strings.EqualFold(parsed.Hostname(), openAIFilesHost)
}

// SetOpenAIFileRepository 注入文件归属表。
func (s *OpenAIGatewayService) SetOpenAIFileRepository(repo OpenAIFileRepository) {
	s.openAIFileRepo = repo
}

func (s *OpenAIGatewayService) lookupOpenAIFiles(ctx context.Context, ids []string) ([]*OpenAIFile, error) {
	if s.openAIFileRepo == nil {
		return nil, openAIFileStoreError(ErrOpenAIFileStoreNotConfigured)
	}
	files, err := s.openAIFileRepo.GetByUpstreamIDs(ctx, ids)
	if err != nil {
		return nil, openAIFileStoreError(err)
	}
	return files, nil
}

// ownedOpenAIFile 返回该用户的文件记录（含已删除），其余一律 404。
func (s *OpenAIGatewayService) ownedOpenAIFile(ctx context.Context, userID int64, fileID string) (*OpenAIFile, error) {
	files, err := s.lookupOpenAIFiles(ctx, []string{fileID})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 || files[0].UserID != userID {
		return nil, OpenAIFileNotFound(fileID)
	}
	return files[0], nil
}

// ListOpenAIFiles 只读归属表。上游列表包含同账号下其他租户的文件，绝不转发。
func (s *OpenAIGatewayService) ListOpenAIFiles(ctx context.Context, query OpenAIFileListQuery, after string) (files []*OpenAIFile, hasMore bool, err error) {
	if after != "" {
		if query.After, err = s.ownedOpenAIFile(ctx, query.UserID, after); err != nil {
			return nil, false, err
		}
	}
	if s.openAIFileRepo == nil {
		return nil, false, openAIFileStoreError(ErrOpenAIFileStoreNotConfigured)
	}
	limit := query.Limit
	query.Limit++
	query.Now = time.Now()
	files, err = s.openAIFileRepo.ListByUser(ctx, query)
	if err != nil {
		return nil, false, openAIFileStoreError(err)
	}
	if len(files) > limit {
		return files[:limit], true, nil
	}
	return files, false, nil
}

// ResolveOpenAIFileAccount 返回文件记录与持有它的账号，供单文件操作使用。账号不可用时仍返回
// 文件记录；账号已不存在时错误包含 ErrAccountNotFound。
// 不经过调度：限流或不可调度的账号仍要能读取、删除自己名下的文件。
func (s *OpenAIGatewayService) ResolveOpenAIFileAccount(ctx context.Context, userID int64, fileID string) (*OpenAIFile, *AccountSelectionResult, error) {
	file, err := s.ownedOpenAIFile(ctx, userID, fileID)
	if err != nil {
		return nil, nil, err
	}
	if file.deleted() {
		return file, nil, nil
	}
	account, err := s.accountRepo.GetByID(ctx, file.AccountID)
	if err == nil && account == nil {
		err = ErrAccountNotFound
	}
	if err != nil || !account.IsActive() || !account.HostsOpenAIFiles() {
		return file, nil, &OpenAIFileError{Status: http.StatusServiceUnavailable, Type: "server_error", Code: "file_account_unavailable",
			Message: "The OpenAI account that stores this file is currently unavailable", cause: err}
	}
	scheduling := s.schedulingConfig()
	return file, &AccountSelectionResult{Account: account, WaitPlan: &AccountWaitPlan{
		AccountID:      account.ID,
		MaxConcurrency: account.Concurrency,
		Timeout:        scheduling.FallbackWaitTimeout,
		MaxWaiting:     scheduling.FallbackMaxWaiting,
	}}, nil
}

// SelectOpenAIFileUploadAccount 从 Key 所在分组选出可托管文件的账号。
//
// 优先沿用该用户最近一个有效文件所在的账号：分散在不同账号上的文件不能在同一请求里引用。
// 该账号不再合格或不可调度时按常规选号。
//
// 只选号，不占用账号的推理并发槽位：上传可能持续很久，由上传自己的并发限制约束。
func (s *OpenAIGatewayService) SelectOpenAIFileUploadAccount(ctx context.Context, userID int64, groupID *int64) (*Account, error) {
	selection, err := s.selectOpenAIFileUploadAccount(ctx, userID, groupID)
	if err != nil {
		return nil, err
	}
	if selection.ReleaseFunc != nil {
		selection.ReleaseFunc()
	}
	return selection.Account, nil
}

func (s *OpenAIGatewayService) selectOpenAIFileUploadAccount(ctx context.Context, userID int64, groupID *int64) (*AccountSelectionResult, error) {
	if s.openAIFileRepo == nil {
		return nil, openAIFileStoreError(ErrOpenAIFileStoreNotConfigured)
	}
	preferred, err := s.openAIFileRepo.LatestActiveAccountID(ctx, userID, groupID, time.Now())
	if err != nil {
		return nil, openAIFileStoreError(err)
	}
	if preferred > 0 {
		if selection, _, err := s.selectOpenAIFilePinnedAccount(ctx, preferred, groupID, "", "", nil, false, PlatformOpenAI); err == nil {
			return selection, nil
		}
	}
	selection, _, err := s.SelectAccountWithSchedulerForCapability(
		ctx, groupID, "", "", "", nil, OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityFiles, false, false, false, PlatformOpenAI)
	if err == nil && selection != nil && selection.Account != nil {
		return selection, nil
	}
	return nil, &OpenAIFileError{Status: http.StatusServiceUnavailable, Type: "server_error", Code: "no_file_account",
		Message: "No available account in this group can store files: the Files API needs an OpenAI API-key account whose base URL is api.openai.com",
		cause:   err}
}

type openAIFilePinContextKey struct{}

type openAIFilePin struct{ userID, accountID int64 }

// WithOpenAIFilePin 把本请求的选号固定到持有文件的账号，并允许把该用户的文件发给这个账号。
// 固定后选号只会返回该账号或报错。
func WithOpenAIFilePin(ctx context.Context, userID, accountID int64) context.Context {
	return context.WithValue(ctx, openAIFilePinContextKey{}, openAIFilePin{userID: userID, accountID: accountID})
}

func openAIFilePinFromContext(ctx context.Context) int64 {
	pin, _ := ctx.Value(openAIFilePinContextKey{}).(openAIFilePin)
	return pin.accountID
}

// checkOpenAIFileUpstreamBody 是发往官方 API Key 账号之前的最后一道检查：最终请求体里凡是
// 已登记的文件，都必须属于本请求固定的用户与账号。入口检查漏掉的写法（例如协议转换改写出的
// file_id）在这里被拦下；错误文案与文件不存在时相同。
func (s *OpenAIGatewayService) checkOpenAIFileUpstreamBody(ctx context.Context, account *Account, contentType string, body []byte) error {
	if !account.HostsOpenAIFiles() {
		return nil
	}
	ids, err := s.openAIFileReferenceIDs(ctx, contentType, body)
	if err != nil || len(ids) == 0 {
		return err
	}
	files, err := s.lookupOpenAIFiles(ctx, ids)
	if err != nil {
		return err
	}
	pin, _ := ctx.Value(openAIFilePinContextKey{}).(openAIFilePin)
	for _, file := range files {
		if file.UserID != pin.userID || file.AccountID != pin.accountID || pin.accountID != account.ID {
			logger.L().Error("openai_files.unverified_reference_blocked", zap.Int64("account_id", account.ID), zap.String("file_id", file.UpstreamFileID))
			return OpenAIFileNotFound(file.UpstreamFileID)
		}
	}
	if len(files) > 0 && !s.OpenAIFilesEnabled(ctx) {
		return openAIFilesDisabledError()
	}
	return nil
}

// refuseOpenAIFileUpstreamRequest 对即将发出的 HTTP 请求执行上述检查。拒绝时返回一个合成的
// 上游 400：各协议路径都会把它当作终态的客户端错误处理，不换号，也不影响账号健康。
func (s *OpenAIGatewayService) refuseOpenAIFileUpstreamRequest(request *http.Request, account *Account) (*http.Response, error) {
	ctx := request.Context()
	if request.Body == nil || request.Body == http.NoBody || ctx.Value(openAIFileRelayContextKey{}) != nil ||
		!account.HostsOpenAIFiles() {
		return nil, nil
	}
	if request.GetBody != nil {
		// 绝大多数请求不含 file_id：先分块查找，避免为检查复制整个请求体。
		probe, err := request.GetBody()
		if err != nil {
			return nil, fmt.Errorf("read upstream request body: %w", err)
		}
		found, err := streamMayReferenceOpenAIFiles(probe)
		_ = probe.Close()
		if err != nil {
			return nil, fmt.Errorf("read upstream request body: %w", err)
		}
		if !found {
			return nil, nil
		}
	}
	body, err := io.ReadAll(request.Body)
	_ = request.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("read upstream request body: %w", err)
	}
	request.Body = io.NopCloser(bytes.NewReader(body))
	refusal := s.checkOpenAIFileUpstreamBody(ctx, account, request.Header.Get("Content-Type"), body)
	if refusal == nil {
		return nil, nil
	}
	message := "File references could not be verified"
	var fileErr *OpenAIFileError
	if errors.As(refusal, &fileErr) {
		message = fileErr.Message
	}
	payload, err := json.Marshal(map[string]any{"error": map[string]any{"message": message, "type": "invalid_request_error", "param": "file_id", "code": nil}})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		Status: "400 Bad Request", StatusCode: http.StatusBadRequest, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(payload)), ContentLength: int64(len(payload)), Request: request,
	}, nil
}

func streamMayReferenceOpenAIFiles(body io.Reader) (bool, error) {
	const overlap = 16 // 大于 file_id 与 \u00XX 的长度，跨块的匹配不会漏
	buf := make([]byte, 64<<10)
	kept := 0
	for {
		n, err := body.Read(buf[kept:])
		window := buf[:kept+n]
		if containsOpenAIFileKey(window) || JSONMayEscapePlainASCII(window) {
			return true, nil
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		tail := window
		if len(tail) > overlap {
			tail = tail[len(tail)-overlap:]
		}
		kept = copy(buf, tail)
	}
}

// openAIFileWSCloseError 把检查失败转成关闭错误；关闭原因会发给客户端，不能带上内部错误。
func openAIFileWSCloseError(err error) error {
	reason := "File references could not be verified"
	var fileErr *OpenAIFileError
	if errors.As(err, &fileErr) {
		reason = fileErr.Message
	}
	return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, reason, err)
}

// writeOpenAIWSUpstreamPayload 是向上游 WebSocket 写入请求帧的唯一入口，先执行同一项检查。
func (s *OpenAIGatewayService) writeOpenAIWSUpstreamPayload(ctx context.Context, account *Account, lease *openAIWSConnLease, payload any) error {
	if account.HostsOpenAIFiles() {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if err := s.checkOpenAIFileUpstreamBody(ctx, account, "", raw); err != nil {
			return err
		}
	}
	return lease.WriteJSONWithContextTimeout(ctx, payload, s.openAIWSWriteTimeout())
}

// collectOpenAIFileIDs 收集请求体或 WebSocket 帧中的全部 file_id / file_ids。
//
// 按键名扫描整个请求，而不是按字段或 item 类型：白名单会漏掉 prompt.variables、
// 嵌套的 response 信封与 response.steer 之类的位置，漏掉的 id 会绕过归属校验。
// 只跳过上游不会据此读取文件的内容：请求级 metadata，以及模型输出里的引用说明
// （annotations、results 数组），否则历史里引用过的文件被删除后整段对话无法继续。
func collectOpenAIFileIDs(body []byte) ([]string, error) {
	if !containsOpenAIFileKey(body) && !JSONMayEscapePlainASCII(body) {
		return nil, nil
	}
	tooDeep := false
	seen := make(map[string]struct{})
	var ids []string
	add := func(value gjson.Result) {
		id := strings.TrimSpace(value.Str)
		if value.Type != gjson.String || id == "" {
			return
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	var walk func(node gjson.Result, depth int)
	walk = func(node gjson.Result, depth int) {
		if !node.IsObject() && !node.IsArray() {
			return
		}
		if depth > openAIFileReferenceMaxDepth {
			tooDeep = true
			return
		}
		isObject := node.IsObject()
		node.ForEach(func(key, value gjson.Result) bool {
			if isObject {
				// 协议转换用 encoding/json 解码，它按 Unicode 简单折叠忽略键的大小写；
				// EqualFold 与它的规则相同。跳过名单必须精确匹配，不能跟着放宽。
				switch {
				case strings.EqualFold(key.Str, "file_id"):
					add(value)
				case strings.EqualFold(key.Str, "file_ids"):
					value.ForEach(func(_, id gjson.Result) bool { add(id); return true })
				}
				switch key.Str {
				case "annotations", "results":
					// 引用说明总是数组；同名的 prompt 变量是对象，仍要检查。
					if value.IsArray() {
						return true
					}
				case "metadata", "client_metadata":
					if depth <= 1 {
						return true
					}
				}
			}
			walk(value, depth+1)
			return true
		})
	}
	walk(parseRawJSONView(body), 0)
	if tooDeep {
		return nil, openAIFileInvalidRequest("", "", "The request references files and is nested too deeply to be checked")
	}
	return ids, nil
}

// containsOpenAIFileKey 在任意大小写下查找 file_id，不做分配。
func containsOpenAIFileKey(body []byte) bool {
	const prefix, suffix = "file", "id"
	for offset := 0; ; {
		i := bytes.IndexByte(body[offset:], '_')
		if i < 0 {
			return false
		}
		i += offset
		if i >= len(prefix) && i+len(suffix) < len(body) &&
			strings.EqualFold(string(body[i-len(prefix):i]), prefix) && strings.EqualFold(string(body[i+1:i+1+len(suffix)]), suffix) {
			return true
		}
		offset = i + 1
	}
}

// collectOpenAIFileFormIDs 收集 multipart 表单里的 file_id：名称含 file_id 的字段
// （如 mask[file_id]），以及值为 JSON 的普通字段。图片等文件内容不解析。
func collectOpenAIFileFormIDs(contentType string, body []byte) ([]string, error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") || params["boundary"] == "" {
		return nil, nil
	}
	var ids []string
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for {
		part, err := reader.NextPart()
		if err != nil {
			return ids, nil // 残缺的表单由 handler 自己拒绝
		}
		named := containsOpenAIFileKey([]byte(part.FormName()))
		if !named && part.FileName() != "" {
			continue
		}
		value, err := io.ReadAll(part)
		if err != nil {
			return ids, nil
		}
		if named {
			ids = append(ids, strings.TrimSpace(string(value)))
		}
		nested, err := collectOpenAIFileIDs(value)
		if err != nil {
			return nil, err
		}
		ids = append(ids, nested...)
	}
}

// openAIFileReferenceIDs 返回请求引用的全部文件 id。有归属表时即使功能关闭也解析引用，
// 以便检查已登记文件的归属；设置读不出来时，带 file_id 的请求一律 503。没有归属表且
// 功能关闭时没有可检查的记录，跳过扫描。
func (s *OpenAIGatewayService) openAIFileReferenceIDs(ctx context.Context, contentType string, body []byte) ([]string, error) {
	if !s.OpenAIFileChecksActive(ctx) {
		return nil, nil
	}
	ids, err := collectOpenAIFileIDs(body)
	if err != nil {
		return nil, err
	}
	formIDs, err := collectOpenAIFileFormIDs(contentType, body)
	if err != nil {
		return nil, err
	}
	ids = append(ids, formIDs...)
	if len(ids) > 0 && s.openAIFilesSettings(ctx).Unreadable {
		return nil, openAIFileStoreError(errOpenAIFilesSettingsUnreadable)
	}
	return ids, nil
}

// ownedOpenAIFileReferences 返回这些 id 中已登记的文件；任何一个属于其他用户即 404。
func (s *OpenAIGatewayService) ownedOpenAIFileReferences(ctx context.Context, userID int64, ids []string) ([]*OpenAIFile, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	files, err := s.lookupOpenAIFiles(ctx, ids)
	if err != nil {
		return nil, err
	}
	// 归属先于其他判断：不得用「已删除」「跨账号」之类的回答泄漏别人的文件状态。
	for _, file := range files {
		if file.UserID != userID {
			return nil, OpenAIFileNotFound(file.UpstreamFileID)
		}
	}
	return files, nil
}

// RejectOpenAIFileReferences 用于不能固定账号的入口：引用已登记的文件一律报错，
// 别人的文件与不存在相同（404）；自有文件返回 unsupported 或 Files disabled 错误。
func (s *OpenAIGatewayService) RejectOpenAIFileReferences(ctx context.Context, userID int64, contentType string, body []byte, unsupported string) error {
	ids, err := s.openAIFileReferenceIDs(ctx, contentType, body)
	if err != nil {
		return err
	}
	files, err := s.ownedOpenAIFileReferences(ctx, userID, ids)
	if err != nil {
		return err
	}
	if len(files) > 0 {
		if !s.OpenAIFilesEnabled(ctx) {
			return openAIFilesDisabledError()
		}
		return openAIFileInvalidRequest("file_id", "file_reference_unsupported", unsupported)
	}
	return nil
}

// ResolveOpenAIFileReferences 校验请求引用的文件归属，返回必须使用的账号。
// 返回 0 表示没有引用已登记的文件；未知 id 保持上游原有处理。
func (s *OpenAIGatewayService) ResolveOpenAIFileReferences(ctx context.Context, userID int64, body []byte) (int64, error) {
	ids, err := s.openAIFileReferenceIDs(ctx, "", body)
	if err != nil {
		return 0, err
	}
	files, err := s.ownedOpenAIFileReferences(ctx, userID, ids)
	if err != nil {
		return 0, err
	}
	if len(files) > 0 && !s.OpenAIFilesEnabled(ctx) {
		return 0, openAIFilesDisabledError()
	}
	now := time.Now()
	accountID := int64(0)
	for _, file := range files {
		switch {
		case file.deleted():
			return 0, openAIFileInvalidRequest("input", "file_deleted", fmt.Sprintf("File %s has been deleted", file.UpstreamFileID))
		case file.expired(now):
			return 0, openAIFileInvalidRequest("input", "file_expired", fmt.Sprintf("File %s has expired", file.UpstreamFileID))
		case accountID != 0 && accountID != file.AccountID:
			return 0, openAIFileInvalidRequest("input", "file_account_conflict",
				"The referenced files are stored on different OpenAI accounts and cannot be used in one request; upload them again and retry")
		}
		accountID = file.AccountID
	}
	return accountID, nil
}

// CheckOpenAIFilePinContinuation 拒绝 previous_response_id 与文件分属不同账号的请求。
func (s *OpenAIGatewayService) CheckOpenAIFilePinContinuation(ctx context.Context, groupID *int64, previousResponseID string, accountID int64) error {
	bound, err := s.previousResponseAccountID(ctx, groupID, previousResponseID)
	if err != nil || bound <= 0 || bound == accountID {
		// 绑定缺失或已过期时无从比较：仍固定到文件账号，由上游判断该响应是否存在。
		return nil
	}
	return openAIFileInvalidRequest("previous_response_id", "file_account_conflict",
		"previous_response_id and the referenced files belong to different OpenAI accounts and cannot be used in one request")
}

func (s *OpenAIGatewayService) previousResponseAccountID(ctx context.Context, groupID *int64, previousResponseID string) (int64, error) {
	previousResponseID = strings.TrimSpace(previousResponseID)
	if previousResponseID == "" {
		return 0, nil
	}
	return s.getOpenAIWSStateStore().GetResponseAccount(ctx, derefGroupID(groupID), previousResponseID)
}

// selectOpenAIFilePinnedAccount 只会返回被固定的账号：不可用、不在分组内或已被排除时报错，
// 不回落到其他候选。
func (s *OpenAIGatewayService) selectOpenAIFilePinnedAccount(
	ctx context.Context, accountID int64, groupID *int64, previousResponseID, requestedModel string,
	excludedIDs map[int64]struct{}, requireCompact bool, platform string,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	decision := OpenAIAccountScheduleDecision{Layer: openAIAccountScheduleLayerSessionSticky}
	if NormalizeOpenAICompatiblePlatform(platform) != PlatformOpenAI || s.checkChannelPricingRestriction(ctx, groupID, requestedModel) {
		return nil, decision, ErrNoAvailableAccounts
	}
	ctx = s.withOpenAIGroupPrivacyRequirement(s.withOpenAIQuotaAutoPauseContext(ctx), groupID)
	// 没有替代账号，代理隔离只能降级为放行。
	ctx = withOpenAIProxyStreamQuarantineBypass(s.withOpenAIProfitControlGate(ctx, groupID))
	scheduler := &defaultOpenAIAccountScheduler{service: s, stats: newOpenAIAccountRuntimeStats()}
	selection, _, err := scheduler.selectBySessionHash(ctx, OpenAIAccountScheduleRequest{
		GroupID: groupID, Platform: PlatformOpenAI, SessionHash: "openai-file-pin",
		StickyAccountID: accountID, PreserveStickyBinding: true, DisableStickyEscape: true,
		RequestedModel: requestedModel, RequiredTransport: OpenAIUpstreamTransportHTTPSSE,
		// Files 能力含 Responses 支持：请求不会被降级成丢失文件引用的 Chat Completions。
		RequiredCapability: OpenAIEndpointCapabilityFiles, RequireCompact: requireCompact,
		ExcludedIDs: excludedIDs, RequirePrivacySet: s.openAIGroupRequiresPrivacySet(ctx, groupID),
	})
	if err != nil {
		return nil, decision, err
	}
	if selection == nil || selection.Account == nil {
		return nil, decision, ErrNoAvailableAccounts
	}
	bound, _ := s.previousResponseAccountID(ctx, groupID, previousResponseID)
	decision.StickyPreviousHit = bound == accountID
	decision.StickySessionHit = true
	decision.SelectedAccountID = selection.Account.ID
	decision.SelectedAccountType = selection.Account.Type
	return selection, decision, nil
}
