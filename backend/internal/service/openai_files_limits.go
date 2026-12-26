package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// openAIFileMultipartOverhead 是文件之外的 multipart 头与小字段的余量。
	openAIFileMultipartOverhead = 1 << 20
	// OpenAIFileUploadMaxBodyBytes 是上传请求体的传输层上限，取代 server.max_request_body_size。
	OpenAIFileUploadMaxBodyBytes = OpenAIFileMaxBytes + openAIFileMultipartOverhead
	// 占位有效期在上传时限之外的余量，覆盖等待账号槽位、上游应答与落库。
	openAIFileLeaseMargin = 15 * time.Minute
)

// 限制名称同时用作错误码与 rejections 统计的键。
const (
	openAIFileLimitFileSize        = "file_too_large"
	openAIFileLimitInstanceUploads = "instance_upload_limit"
	openAIFileLimitUserUploads     = "user_upload_limit"
	openAIFileLimitUserFiles       = "user_file_limit"
	openAIFileLimitUserBytes       = "user_storage_limit"
	openAIFileLimitTimeout         = "upload_timeout"
	openAIFileLimitStall           = "upload_stalled"
	openAIFileLimitPaused          = "uploads_disabled"
)

var openAIFileLimitNames = []string{openAIFileLimitFileSize, openAIFileLimitInstanceUploads, openAIFileLimitUserUploads,
	openAIFileLimitUserFiles, openAIFileLimitUserBytes, openAIFileLimitTimeout, openAIFileLimitStall, openAIFileLimitPaused}

// 仓储在用户级锁内判定配额，以这些错误报告哪一项已满。
var (
	ErrOpenAIFileUserUploads = errors.New("user has too many uploads in progress")
	ErrOpenAIFileUserFiles   = errors.New("user has too many active files")
	ErrOpenAIFileUserBytes   = errors.New("user has too many active bytes")
)

// OpenAIFileUploadLeaseRequest 申请或更新一次上传的占位。占位在登记文件之前就计入该用户的
// 并发数、文件数与字节数，因此并发上传不会一起越过配额。上限为 0 表示不限。
type OpenAIFileUploadLeaseRequest struct {
	UserID     int64
	MaxUploads int64
	MaxFiles   int64
	MaxBytes   int64
	Bytes      int64 // 申请时是已知的最小文件大小，更新时是确切大小
	Now        time.Time
	ExpiresAt  time.Time // 进程崩溃时占位在此之后失效
	// IgnoredAccountIDs 上的文件已无法使用（账号停用、删除或改指第三方），不计入配额。
	IgnoredAccountIDs []int64
}

// OpenAIFilesLoadStats 是本实例自启动以来的负载数据。
type OpenAIFilesLoadStats struct {
	Since                time.Time        `json:"since"`
	UploadsInProgress    int64            `json:"uploads_in_progress"`
	UploadsCompleted     int64            `json:"uploads_completed"`
	UploadsFailed        int64            `json:"uploads_failed"`
	UploadBytesRelayed   int64            `json:"upload_bytes_relayed"`
	DownloadBytesRelayed int64            `json:"download_bytes_relayed"`
	Rejections           map[string]int64 `json:"rejections"`
	UnrecordedOutcomes   int64            `json:"unrecorded_outcomes"`
}

var openAIFilesProcessStart = time.Now()

type openAIFilesLoad struct {
	inProgress, completed, failed atomic.Int64
	uploadBytes, downloadBytes    atomic.Int64
	// unrecorded 统计上游可能存有、但本站没有登记的文件，需要人工核对。
	unrecorded atomic.Int64

	mu         sync.Mutex
	rejections map[string]int64
}

func (l *openAIFilesLoad) tryStart(limit int64) bool {
	if l.inProgress.Add(1) > limit {
		l.inProgress.Add(-1)
		return false
	}
	return true
}

// observe 记录一次上传的结果：因限制被拒绝的单独计数，不算失败。
func (l *openAIFilesLoad) observe(err error) {
	if err == nil {
		l.completed.Add(1)
		return
	}
	var fileErr *OpenAIFileError
	if !errors.As(err, &fileErr) || fileErr.limit == "" {
		l.failed.Add(1)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rejections == nil {
		l.rejections = map[string]int64{}
	}
	l.rejections[fileErr.limit]++
}

// OpenAIFilesLoadStats 返回本实例的负载数据。
func (s *OpenAIGatewayService) OpenAIFilesLoadStats() OpenAIFilesLoadStats {
	load := &s.openAIFilesLoad
	stats := OpenAIFilesLoadStats{
		Since: openAIFilesProcessStart, UploadsInProgress: load.inProgress.Load(),
		UploadsCompleted: load.completed.Load(), UploadsFailed: load.failed.Load(),
		UploadBytesRelayed: load.uploadBytes.Load(), DownloadBytesRelayed: load.downloadBytes.Load(),
		UnrecordedOutcomes: load.unrecorded.Load(), Rejections: make(map[string]int64, len(openAIFileLimitNames)),
	}
	load.mu.Lock()
	defer load.mu.Unlock()
	for _, name := range openAIFileLimitNames {
		stats.Rejections[name] = load.rejections[name]
	}
	return stats
}

// AddOpenAIFileDownloadBytes 累计 /content 转发的字节数。
func (s *OpenAIGatewayService) AddOpenAIFileDownloadBytes(n int64) {
	s.openAIFilesLoad.downloadBytes.Add(n)
}

// openAIFilesSettings 返回当前生效的设置；没有设置服务时只用配置文件。
func (s *OpenAIGatewayService) openAIFilesSettings(ctx context.Context) OpenAIFilesSettings {
	if s.settingService != nil && s.settingService.settingRepo != nil {
		return s.settingService.GetOpenAIFilesSettingsCached(ctx)
	}
	return DefaultOpenAIFilesSettings(s.cfg)
}

var errOpenAIFilesSettingsUnreadable = errors.New("openai files settings could not be read")

// OpenAIFileChecksActive 报告是否要扫描请求里的文件引用。生产环境始终注入归属表，
// 因此功能关闭时也要查出已登记的 id，避免关闭开关后绕过跨租户归属检查。没有归属表
// 且功能关闭时不存在可保护的登记文件，保持旧行为，不影响未接入 Files 的服务实例。
func (s *OpenAIGatewayService) OpenAIFileChecksActive(ctx context.Context) bool {
	if s == nil {
		return false
	}
	if s.openAIFileRepo != nil {
		return true
	}
	settings := s.openAIFilesSettings(ctx)
	return settings.Enabled || settings.Unreadable
}

// OpenAIFilesEnabled 报告 Files 中继当前是否开启，可在运行时改变。
func (s *OpenAIGatewayService) OpenAIFilesEnabled(ctx context.Context) bool {
	return s != nil && s.openAIFilesSettings(ctx).Enabled
}

func openAIFileLimitError(status int, limit, message string) *OpenAIFileError {
	err := &OpenAIFileError{Status: status, Type: "invalid_request_error", Code: limit, Message: message, limit: limit}
	switch {
	case status == http.StatusTooManyRequests:
		err.Type, err.RetryAfter = "rate_limit_error", "10"
	case status == http.StatusServiceUnavailable:
		err.Type, err.RetryAfter = "server_error", "10"
	case limit == openAIFileLimitFileSize:
		err.Param = "file"
	}
	return err
}

func openAIFileTooLarge(limit int64) *OpenAIFileError {
	return openAIFileLimitError(http.StatusRequestEntityTooLarge, openAIFileLimitFileSize, fmt.Sprintf("File exceeds the limit of %d bytes", limit))
}

func openAIFileUserBytesError(limit int64) *OpenAIFileError {
	return openAIFileLimitError(http.StatusBadRequest, openAIFileLimitUserBytes,
		fmt.Sprintf("This upload would exceed the limit of %d bytes of active files per user, including uploads in progress; delete files and retry", limit))
}

// OpenAIFileUpload 是一次已获准的上传。设置在开始时固定，之后的修改不影响它。
type OpenAIFileUpload struct {
	service  *OpenAIGatewayService
	settings OpenAIFilesSettings
	owner    OpenAIFileOwner
	leaseID  int64
	// control 作用于客户端连接，用来中止停住的读取。
	control     *http.ResponseController
	ignored     []int64
	readAborted atomic.Bool
	// abortRead 中止对客户端的读取，直到 closed 关闭；failTimer 在失败后延迟触发它。
	abortRead func()
	failTimer *time.Timer
	closed    chan struct{}
	// quotaLeft 是开始时剩余的字节配额，用来尽早停止；最终判定在 reserve 中进行。
	quotaLeft int64
}

// BeginOpenAIFileUpload 检查全部限制并占位；成功后调用方必须调用 Close。
func (s *OpenAIGatewayService) BeginOpenAIFileUpload(ctx context.Context, owner OpenAIFileOwner, contentLength int64, control *http.ResponseController) (*OpenAIFileUpload, error) {
	upload, err := s.beginOpenAIFileUpload(ctx, owner, contentLength)
	if err != nil {
		s.openAIFilesLoad.observe(err)
		return nil, err
	}
	upload.control, upload.closed = control, make(chan struct{})
	upload.abortRead = openAIFileReadAborter(control, upload.closed, &upload.readAborted)
	return upload, nil
}

func (s *OpenAIGatewayService) beginOpenAIFileUpload(ctx context.Context, owner OpenAIFileOwner, contentLength int64) (*OpenAIFileUpload, error) {
	if s.openAIFileRepo == nil {
		return nil, openAIFileStoreError(ErrOpenAIFileStoreNotConfigured)
	}
	settings := s.openAIFilesSettings(ctx)
	if !settings.UploadsEnabled {
		paused := openAIFileLimitError(http.StatusServiceUnavailable, openAIFileLimitPaused,
			"File uploads are temporarily disabled by the administrator; existing files remain available")
		paused.RetryAfter = ""
		return nil, paused
	}
	// 长度未知时 contentLength 为 -1，按 0 处理，由转发过程计数。
	knownBytes := contentLength - openAIFileMultipartOverhead
	if knownBytes < 0 {
		knownBytes = 0
	}
	if knownBytes > settings.MaxFileBytes {
		return nil, openAIFileTooLarge(settings.MaxFileBytes)
	}
	ignored, err := s.unusableOpenAIFileAccounts(ctx, owner.UserID, settings)
	if err != nil {
		return nil, openAIFileStoreError(err)
	}
	if !s.openAIFilesLoad.tryStart(settings.MaxConcurrentUploads) {
		return nil, openAIFileLimitError(http.StatusServiceUnavailable, openAIFileLimitInstanceUploads,
			fmt.Sprintf("The server is at its limit of %d concurrent uploads; retry later", settings.MaxConcurrentUploads))
	}
	now := time.Now()
	leaseID, quotaLeft, err := s.openAIFileRepo.AcquireUploadLease(ctx, OpenAIFileUploadLeaseRequest{
		UserID: owner.UserID, MaxUploads: settings.MaxConcurrentUploadsPerUser,
		MaxFiles: settings.MaxActiveFilesPerUser, MaxBytes: settings.MaxActiveBytesPerUser, Bytes: knownBytes, IgnoredAccountIDs: ignored,
		Now: now, ExpiresAt: now.Add(time.Duration(settings.UploadTimeoutSeconds)*time.Second + openAIFileLeaseMargin),
	})
	if err == nil {
		return &OpenAIFileUpload{service: s, settings: settings, owner: owner, leaseID: leaseID, quotaLeft: quotaLeft, ignored: ignored}, nil
	}
	s.openAIFilesLoad.inProgress.Add(-1)
	switch {
	case errors.Is(err, ErrOpenAIFileUserUploads):
		return nil, openAIFileLimitError(http.StatusTooManyRequests, openAIFileLimitUserUploads,
			fmt.Sprintf("You have reached the limit of %d concurrent uploads per user; wait for one to finish", settings.MaxConcurrentUploadsPerUser))
	case errors.Is(err, ErrOpenAIFileUserFiles):
		return nil, openAIFileLimitError(http.StatusBadRequest, openAIFileLimitUserFiles,
			fmt.Sprintf("You have reached the limit of %d active files per user, including uploads in progress; delete files and retry", settings.MaxActiveFilesPerUser))
	case errors.Is(err, ErrOpenAIFileUserBytes):
		return nil, openAIFileUserBytesError(settings.MaxActiveBytesPerUser)
	}
	return nil, openAIFileStoreError(err)
}

// unusableOpenAIFileAccounts 返回该用户的文件所在、但已停用、删除或不再指向官方域名的账号。
func (s *OpenAIGatewayService) unusableOpenAIFileAccounts(ctx context.Context, userID int64, settings OpenAIFilesSettings) ([]int64, error) {
	if settings.MaxActiveFilesPerUser == 0 && settings.MaxActiveBytesPerUser == 0 {
		return nil, nil
	}
	ids, err := s.openAIFileRepo.ActiveFileAccountIDs(ctx, userID, time.Now())
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	accounts, err := s.accountRepo.GetByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ids, func(id int64) bool {
		return slices.ContainsFunc(accounts, func(account *Account) bool {
			return account.ID == id && account.IsActive() && account.HostsOpenAIFiles()
		})
	}), nil
}

// reserve 在写出 multipart 结束边界之前登记确切大小。超出配额时上游只收到不完整的
// 请求，不会产生文件。
func (u *OpenAIFileUpload) reserve(ctx context.Context, size int64) error {
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAIFileFinalizeTimeout)
	defer cancel()
	now := time.Now()
	err := u.service.openAIFileRepo.ReserveUploadBytes(dbCtx, u.leaseID, OpenAIFileUploadLeaseRequest{
		UserID: u.owner.UserID, MaxBytes: u.settings.MaxActiveBytesPerUser, Bytes: size, IgnoredAccountIDs: u.ignored,
		Now: now, ExpiresAt: now.Add(openAIFileUploadResponseTimeout + openAIFileLeaseMargin),
	})
	if errors.Is(err, ErrOpenAIFileUserBytes) {
		return openAIFileUserBytesError(u.settings.MaxActiveBytesPerUser)
	}
	if err != nil {
		return openAIFileStoreError(err)
	}
	return nil
}

// ReadAborted 报告是否由本站中止了对客户端的读取。HTTP/1 的读超时会取消请求的 context，
// 看上去与客户端断开一样，但连接仍可写，调用方应照常返回错误。
func (u *OpenAIFileUpload) ReadAborted() bool { return u.readAborted.Load() }

// Fail 在上传失败、写出错误响应之前调用。net/http 写响应前会排空未读的请求体，读超时关闭时
// 停住的客户端会让这一步永远等待；宽限期后中止读取，名额得以释放。
func (u *OpenAIFileUpload) Fail() {
	if u.abortRead != nil && u.failTimer == nil {
		u.failTimer = time.AfterFunc(openAIFileAbortGrace, u.abortRead)
	}
}

// Close 释放并发名额与占位。文件登记成功时占位已随登记一并删除。
func (u *OpenAIFileUpload) Close(ctx context.Context) {
	defer u.service.openAIFilesLoad.inProgress.Add(-1)
	if u.failTimer != nil {
		u.failTimer.Stop()
	}
	if u.closed != nil {
		close(u.closed)
	}
	if u.leaseID == 0 {
		return
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAIFileFinalizeTimeout)
	defer cancel()
	// 删除失败时占位会在到期后失效。
	_ = u.service.openAIFileRepo.ReleaseUploadLease(dbCtx, u.leaseID)
}
