package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// 本文件实现大文件直传：脚本用 curl 把文件发到网关，网关边收边转发到承载账号的 ChatGPT 后端，不落盘，也不
// 整体进内存。完成后脚本只在会话中留下摘要，之后的查看与小文件相同。
//
// 上传许可是一次性的随机令牌，放在请求头中而不是地址里，因此网关与反向代理的访问日志都不会记录它。

const (
	// CodexVideoUploadPath 是直传地址的路径。只有它的 PUT 请求不受全局请求体上限约束。
	CodexVideoUploadPath = "/v1/codex-video-uploads"

	CodexVideoUploadTokenHeader  = "X-Video-Upload-Token"
	CodexVideoUploadDigestHeader = "X-Video-Sha256"

	// 脚本在此之前不会把控制权交还模型；其中包含等待用户批准的时间。
	codexVideoDirectYieldMillis = 4 * 3600 * 1000

	codexVideoDirectChunk     = 32 << 10
	codexVideoStallBytes      = 64 << 10
	codexVideoMoovWindow      = 64 << 10
	codexVideoContainerPrefix = 200
	// 计时器总会睡过头，最多补回这么久；也是空闲之后突发的上限。
	codexVideoPacerCatchUp = 20 * time.Millisecond

	codexVideoApprovalLimit = "direct_upload_approval"
	codexVideoDirectFailed  = "direct_upload"
	codexVideoNoRepeat      = ". Do not request this upload again unless the user asks for it"

	// 用户在审批中选择取消，或在上传途中按下 Esc 时，Codex 结束本轮并以这段文字作为脚本输出。
	codexVideoAbortedOutput = "aborted by user"
	codexVideoAbortedReason = "the user stopped this call before the upload finished" + codexVideoNoRepeat + codexVideoOptions
)

var codexVideoTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// CodexVideoUploadPermits 是 GatewayCache 的可选能力：保存一次性上传许可，供任一实例使用。
type CodexVideoUploadPermits interface {
	SetCodexVideoUpload(ctx context.Context, tokenDigest, permit string, ttl time.Duration) error
	GetCodexVideoUpload(ctx context.Context, tokenDigest string, take bool) (string, error)
}

// codexVideoPermit 是保存在 Redis 中的许可内容。
type codexVideoPermit struct {
	UserID    int64  `json:"user"`
	APIKeyID  int64  `json:"key"`
	AccountID int64  `json:"account"`
	Model     string `json:"model"`
	MaxBytes  int64  `json:"max"`
}

// ---- 脚本 ----

// codexVideoDirect 是写入脚本的直传参数。Token 为空表示许可未能保存，脚本会说明原因。
type codexVideoDirect struct {
	Max     int64  `json:"max"`
	URL     string `json:"url"`
	Token   string `json:"token"`
	Seconds int64  `json:"seconds"`
	Small   string `json:"small"` // 不需要直传的大小
}

const codexVideoTooLargeLine = "if(n>max){text("

// codexVideoDirectScript 插在脚本的大小判断之前（反引号写作 ~）。
//
// 先在沙箱内试探能否连到网关：能连通就直接上传，不打扰用户；连不上时申请在沙箱外运行 curl，由 Codex 询问
// 用户。不是由网关回答的 403 与 407 也算连不上：Codex 的沙箱代理用 403 拦下不允许的 http:// 请求。其他不是
// 网关的响应说明地址或反向代理有问题，联网权限解决不了，直接报告。
// 用户拒绝或模式不允许申请时 exec_command 抛出异常，脚本据此结束，不再尝试。路径、地址都经单引号转义，
// 相对路径加上 ./，因此不会被 curl 当成选项或标准输入；-g 关闭 curl 对文件名和地址的通配展开。
var codexVideoDirectScript = strings.ReplaceAll(`const up=__UP__;
const stop=(m,l)=>{text(JSON.stringify({video_view_error:m,limit:l}));exit()};
if(n>up.max)stop("file too large: "+n+" bytes; the current limit is "+up.max+" bytes ("+Math.floor(up.max/1048576*10)/10+" MiB)","direct_max_bytes");
if(n>max){
const sq=s=>"'"+s.replaceAll("'","'\\''")+"'";
const end=async r=>{let o=r.output;while(r.session_id!==undefined&&r.exit_code===undefined){r=await tools.write_stdin({session_id:r.session_id,chars:"",yield_time_ms:300000});o+=r.output}return{o,code:r.exit_code}};
const reply=o=>{for(const l of o.trim().split("\n").reverse()){try{const v=JSON.parse(l);if(v&&typeof v==="object")return v}catch{}}return{}};
const h=((await end(await run(~{ sha256sum < ${q} || shasum -a 256 < ${q}; } 2>/dev/null~))).o.match(/\b[0-9a-f]{64}\b/)||[])[0];
if(!h)stop("sha256sum or shasum is needed to send a file of this size","direct_upload");
if(dup||known.includes(h)){text(JSON.stringify({video_view_sha256:h,bytes:n}));exit()}
if(!up.token)stop("the gateway cannot accept large uploads at the moment","direct_upload");
const auth=~-H 'X-Video-Upload-Token: ${up.token}'~;
let probe,sent,refused,why="";
try{probe=await end(await run(~curl -gsS -m 10 -w '\\nHTTP %{http_code}\\n' ${auth} ${sq(up.url)}~))}catch(e){refused=String(e)}
if(probe){
if(probe.code===127)stop("curl is needed to send a file of this size and is not installed","direct_upload");
const ready=reply(probe.o);
if(ready.video_view_error)stop(ready.video_view_error,"direct_upload");
const status=(probe.o.match(/^HTTP ([1-9]\d\d)$/m)||[])[1];
const ok=ready.video_view_upload==="ready",answer="HTTP "+status+" "+(ready.message||probe.o.replace(/^HTTP \d+$/m,"").trim());
if(status&&!ok&&status!=="403"&&status!=="407")stop("the upload address did not answer like this gateway: "+answer.slice(0,160),"direct_upload");
if(!ok)why="; without approval: "+(status?answer:(probe.o.match(/curl: .*/)||[])[0]||"curl exit code "+probe.code).trim().slice(0,80);
const ask=ok?{}:{sandbox_permissions:"require_escalated",justification:"Upload "+f.split("/").pop()+" ("+Math.ceil(n/1048576)+" MiB) to OpenAI through your API gateway "+up.url.split("/")[2]+", so that the model can watch it?"};
try{sent=await end(await tools.exec_command({cmd:~curl -gsS -m ${up.seconds} ${auth} -H 'X-Video-Sha256: ${h}' -T ${sq(f.startsWith("/")?f:"./"+f)} ${sq(up.url)}~,yield_time_ms:30000,max_output_tokens:2000,...ask}))}catch(e){refused=String(e)}
}
if(refused)stop((/rejected by user/i.test(refused)?"the user declined the upload":"this Codex session does not allow the upload command: "+refused.slice(0,90))+"; files up to "+up.small+" can be viewed without it"+why,"direct_upload_approval");
const done=reply(sent.o);
if(done.video_view_sha256!==h)stop(done.video_view_error||"the upload failed: "+(sent.o.trim().slice(0,200)||"curl exit code "+sent.code),"direct_upload");
text(JSON.stringify({video_view_sha256:h,bytes:n}));exit()}
`, "~", "`")

// codexVideoDirectOffer 返回为单次调用签发许可的函数；不能提供直传时返回 nil。
func (s *OpenAIGatewayService) codexVideoDirectOffer(ctx context.Context, c *gin.Context, account *Account, model string, settings config.CodexVideoViewSettings) func() codexVideoDirect {
	permits, shared := s.cache.(CodexVideoUploadPermits)
	apiKey := getAPIKeyFromContext(c)
	if !shared || apiKey == nil || !settings.DirectUploadEnabled || settings.DirectUploadURL == "" || settings.DirectMaxBytes <= settings.InlineMaxBytes {
		return nil
	}
	permit, err := json.Marshal(codexVideoPermit{
		UserID: apiKey.UserID, APIKeyID: apiKey.ID, AccountID: account.ID, Model: model, MaxBytes: settings.DirectMaxBytes,
	})
	if err != nil {
		return nil
	}
	return func() codexVideoDirect {
		direct := codexVideoDirect{
			Max: settings.DirectMaxBytes, URL: settings.DirectUploadURL, Small: codexVideoSize(settings.InlineMaxBytes),
			// 比网关自己的时限略长，使超时由网关报告。
			Seconds: settings.DirectUploadTimeoutSeconds + int64(codexVideoSlotWait/time.Second) + 15,
		}
		var random [32]byte
		_, _ = rand.Read(random[:]) // 不会失败，见 crypto/rand
		token := base64.RawURLEncoding.EncodeToString(random[:])
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codexVideoRedisCallTimeout)
		defer cancel()
		if err := permits.SetCodexVideoUpload(ctx, codexVideoTokenDigest(token), string(permit), time.Duration(settings.UploadURLTTLSeconds)*time.Second); err != nil {
			logger.FromContext(ctx).Warn("openai.codex_video_upload_permit_failed", zap.Error(err))
			return direct
		}
		direct.Token = token
		return direct
	}
}

func codexVideoTokenDigest(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

// ---- 接收 ----

// CodexVideoUploadError 的文本会经脚本交给模型，不含令牌、地址或上游标识。
type CodexVideoUploadError struct {
	Status  int
	Message string
	limit   string // 起作用的参数名
}

func (e *CodexVideoUploadError) Error() string { return e.Message }

// CodexVideoUpload 是一次直传请求。
type CodexVideoUpload struct {
	Token   string
	Digest  string // 脚本声明的 SHA-256
	Size    int64  // Content-Length
	Body    io.Reader
	Unblock func() // 使正在阻塞的 Body.Read 立即返回
	// Authorize 确认签发许可的 API Key 现在仍然可以使用。
	Authorize func(ctx context.Context, userID, apiKeyID int64) bool
}

// CodexVideoUploadEnabled 报告直传当前是否开放。
func (s *OpenAIGatewayService) CodexVideoUploadEnabled(ctx context.Context) bool {
	settings := s.codexVideoSettings(ctx)
	return settings.Enabled && settings.DirectUploadEnabled && settings.DirectUploadURL != ""
}

// CheckCodexVideoUpload 确认许可存在，但不使用它。
func (s *OpenAIGatewayService) CheckCodexVideoUpload(ctx context.Context, token string) error {
	_, err := s.codexVideoPermit(ctx, token, false)
	return err
}

func (s *OpenAIGatewayService) codexVideoPermit(ctx context.Context, token string, take bool) (codexVideoPermit, error) {
	var permit codexVideoPermit
	raw := ""
	if permits, ok := s.cache.(CodexVideoUploadPermits); ok && codexVideoTokenPattern.MatchString(token) {
		redisCtx, cancel := context.WithTimeout(ctx, codexVideoRedisCallTimeout)
		defer cancel()
		var err error
		if raw, err = permits.GetCodexVideoUpload(redisCtx, codexVideoTokenDigest(token), take); err != nil {
			logger.FromContext(ctx).Warn("openai.codex_video_upload_permit_failed", zap.Error(err))
			return permit, &CodexVideoUploadError{Status: http.StatusServiceUnavailable, Message: "the gateway cannot accept large uploads at the moment"}
		}
	}
	if json.Unmarshal([]byte(raw), &permit) != nil || permit.UserID <= 0 || permit.AccountID <= 0 {
		s.codexVideoState().reject("upload_url_ttl_seconds")
		return permit, &CodexVideoUploadError{Status: http.StatusGone, Message: "the one-time upload permission has expired or was already used; call video_view again"}
	}
	return permit, nil
}

// ReceiveCodexVideoUpload 接收一个视频并转发到许可所属的账号。大小、文件头与摘要全部核对无误后才登记文件。
func (s *OpenAIGatewayService) ReceiveCodexVideoUpload(ctx context.Context, in CodexVideoUpload) error {
	settings, state := s.codexVideoSettings(ctx), s.codexVideoState()
	permit, err := s.codexVideoPermit(ctx, in.Token, false)
	if err != nil {
		return err
	}
	switch limit := min(permit.MaxBytes, settings.DirectMaxBytes); {
	case in.Size <= 0:
		return &CodexVideoUploadError{Status: http.StatusLengthRequired, Message: "the upload does not state its size"}
	case in.Size > limit:
		state.reject("direct_max_bytes")
		return &CodexVideoUploadError{Status: http.StatusRequestEntityTooLarge, Message: fmt.Sprintf("file too large: %d bytes; the current limit is %d bytes", in.Size, limit)}
	case !codexVideoDigestPattern.MatchString(in.Digest):
		return &CodexVideoUploadError{Status: http.StatusBadRequest, Message: "the upload does not state its SHA-256"}
	}

	// Consume the one-time permit before entering the limiter queue. Otherwise
	// concurrent uses of one valid token can create unbounded waiting requests.
	if permit, err = s.codexVideoPermit(ctx, in.Token, true); err != nil {
		return err
	}

	limits := settings
	limits.MaxConcurrentPerInstance, limits.MaxConcurrentPerUser = settings.DirectMaxConcurrentPerInstance, settings.DirectMaxConcurrentPerUser
	waitCtx, stopWaiting := context.WithTimeout(ctx, codexVideoSlotWait)
	release, busy := state.direct.acquire(waitCtx, permit.UserID, limits)
	stopWaiting()
	if release == nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		state.reject("direct_" + busy)
		return &CodexVideoUploadError{Status: http.StatusTooManyRequests, Message: "the one-time upload permission was consumed while waiting for capacity; call video_view again to get a new permission"}
	}
	defer release()
	if !in.Authorize(ctx, permit.UserID, permit.APIKeyID) {
		return &CodexVideoUploadError{Status: http.StatusForbidden, Message: "the API key that requested this upload is no longer valid"}
	}
	account, err := s.accountRepo.GetByID(ctx, permit.AccountID)
	if err != nil || !account.IsOpenAIOAuth() || !account.IsActive() {
		return &CodexVideoUploadError{Status: http.StatusConflict, Message: "the account for this upload is no longer available; call video_view again"}
	}

	started := time.Now()
	err = s.relayCodexVideo(ctx, in, permit, account, settings)
	fields := []zap.Field{
		zap.String("component", "service.openai_codex_video"),
		zap.Int64("user_id", permit.UserID), zap.Int64("account_id", permit.AccountID), zap.Int64("bytes", in.Size),
		zap.Int64("upload_ms", time.Since(started).Milliseconds()),
	}
	if err != nil {
		state.directFailures.Add(1)
		message := "the client disconnected"
		var uploadErr *CodexVideoUploadError
		if errors.As(err, &uploadErr) {
			message = uploadErr.Message
			if uploadErr.limit != "" {
				state.reject(uploadErr.limit)
			}
		}
		logger.FromContext(ctx).Warn("openai.codex_video_direct_upload_failed", append(fields, zap.String("reason", message))...)
		return err
	}
	state.directUploads.Add(1)
	logger.FromContext(ctx).Info("openai.codex_video_direct_upload", fields...)
	return nil
}

func (s *OpenAIGatewayService) relayCodexVideo(ctx context.Context, in CodexVideoUpload, permit codexVideoPermit, account *Account, settings config.CodexVideoViewSettings) (err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	ctx, stop := context.WithTimeoutCause(ctx, time.Duration(settings.DirectUploadTimeoutSeconds)*time.Second, &CodexVideoUploadError{
		Status: http.StatusRequestTimeout, limit: "direct_upload_timeout_seconds",
		Message: fmt.Sprintf("the upload took longer than the current limit of %d seconds", settings.DirectUploadTimeoutSeconds),
	})
	defer stop()

	receiver := newCodexVideoReceiver(ctx, cancel, in, s.codexVideoState(), settings)
	defer receiver.stall.Stop()

	// 上传中止时，转发一侧可能正阻塞在客户端的数据上。返回之后连接归还给 HTTP 服务器，因此必须先等读取结束。
	idle := make(chan struct{})
	keepReading := context.AfterFunc(ctx, func() { defer close(idle); receiver.interrupt() })
	defer func() {
		if err != nil {
			cancel(err)
		}
		if !keepReading() {
			<-idle
		}
	}()
	fileID, err := s.sendCodexVideo(ctx, receiver, permit, account, settings)
	if err == nil {
		mapping := &codexVideoMapping{FileID: fileID, Size: in.Size, Duration: receiver.movie.duration(), Unread: true}
		files := &codexVideoRestorer{service: s, state: s.codexVideoState(), account: account, settings: settings, userID: permit.UserID}
		// 会话中只有摘要，映射写不进 Redis 时其他实例就找不到这个文件，因此算作失败。
		if files.saveMapping(ctx, in.Digest, mapping) != nil && ctx.Err() == nil {
			return &CodexVideoUploadError{Status: http.StatusServiceUnavailable, Message: "the gateway could not record the uploaded file"}
		}
	}
	if ctx.Err() != nil {
		return context.Cause(ctx) // 真正的原因，而不是由它引起的连接错误
	}
	var stageErr *codexVideoError
	if errors.As(err, &stageErr) {
		return &CodexVideoUploadError{Status: http.StatusBadGateway, Message: stageErr.message}
	}
	return err
}

func (s *OpenAIGatewayService) sendCodexVideo(ctx context.Context, receiver *codexVideoReceiver, permit codexVideoPermit, account *Account, settings config.CodexVideoViewSettings) (string, error) {
	// 先看文件头，不是视频就不联系上游。
	body := bufio.NewReaderSize(receiver, codexVideoDirectChunk)
	head, err := body.Peek(codexVideoContainerPrefix)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if !isCodexVideoContainer(head) {
		return "", &CodexVideoUploadError{Status: http.StatusBadRequest, Message: "the file is not a recognized video"}
	}
	remote, err := s.newCodexVideoRemote(ctx, account, permit.Model, settings)
	if err != nil {
		return "", err
	}
	return remote.uploadFile(ctx, codexVideoContent{
		size: receiver.in.Size, body: func() io.Reader { return body }, verified: receiver.verified.Load,
		timeout: time.Duration(settings.DirectUploadTimeoutSeconds) * time.Second,
	})
}

// codexVideoReceiver 逐段读取客户端的数据，同时计算摘要、限速并监视停滞。最后一段在摘要核对无误之后才交出，
// 因此内容不符时上游收不到完整的文件。
type codexVideoReceiver struct {
	ctx      context.Context
	cancel   context.CancelCauseFunc
	in       CodexVideoUpload
	state    *codexVideoState
	settings config.CodexVideoViewSettings
	left     int64
	hash     hash.Hash
	movie    codexVideoMovie // 读完之前只由 Read 使用
	stall    *time.Timer     // 只在等待客户端数据时运行
	patience time.Duration   // 收满下一段 codexVideoStallBytes 之前还可以等待客户端多久
	moved    int             // 这一段已收到的字节
	reading  sync.Mutex      // 读取请求体期间持有
	verified atomic.Bool
}

func newCodexVideoReceiver(ctx context.Context, cancel context.CancelCauseFunc, in CodexVideoUpload, state *codexVideoState, settings config.CodexVideoViewSettings) *codexVideoReceiver {
	r := &codexVideoReceiver{ctx: ctx, cancel: cancel, in: in, state: state, settings: settings, left: in.Size, hash: sha256.New()}
	r.patience = r.stallTimeout()
	r.stall = time.AfterFunc(r.patience, func() {
		cancel(&CodexVideoUploadError{
			Status: http.StatusRequestTimeout, limit: "direct_stall_timeout_seconds",
			Message: fmt.Sprintf("the upload stalled for %d seconds", settings.DirectStallTimeoutSeconds),
		})
	})
	r.stall.Stop()
	return r
}

func (r *codexVideoReceiver) stallTimeout() time.Duration {
	return time.Duration(r.settings.DirectStallTimeoutSeconds) * time.Second
}

func (r *codexVideoReceiver) fail(message string) error {
	err := &CodexVideoUploadError{Status: http.StatusBadRequest, Message: message}
	r.cancel(err)
	return err
}

// interrupt 在 ctx 结束后调用，直到没有进行中的读取才返回。读取开始时会重新设置截止时间，可能恰好覆盖
// Unblock 的效果，因此需要重复。
func (r *codexVideoReceiver) interrupt() {
	for !r.reading.TryLock() {
		r.in.Unblock()
		time.Sleep(5 * time.Millisecond)
	}
	r.reading.Unlock()
}

func (r *codexVideoReceiver) Read(p []byte) (int, error) {
	n, err := r.receive(p)
	if err != nil {
		return n, err
	}
	if r.left == 0 {
		return n, nil
	}
	return n, r.state.pacer.wait(r.ctx, n, r.settings.DirectMaxBytesPerSecond)
}

func (r *codexVideoReceiver) receive(p []byte) (int, error) {
	r.reading.Lock()
	defer r.reading.Unlock()
	if r.left == 0 {
		return 0, io.EOF
	}
	if err := r.ctx.Err(); err != nil { // 上传已结束，不得再碰请求体
		return 0, err
	}
	// 停滞只针对客户端。等待上游创建文件、读取数据或确认的时间由总时限约束。
	waiting := time.Now()
	r.stall.Reset(r.patience)
	n, err := r.in.Body.Read(p[:min(int64(len(p)), codexVideoDirectChunk, r.left)])
	r.stall.Stop()
	r.patience -= time.Since(waiting)
	r.left -= int64(n)
	r.state.directBytes.Add(int64(n))
	_, _ = r.hash.Write(p[:n])
	r.movie.write(p[:n])
	if r.left == 0 {
		if hex.EncodeToString(r.hash.Sum(nil)) != r.in.Digest {
			return 0, r.fail("the received file does not match its SHA-256; it may have changed during the upload")
		}
		r.verified.Store(true)
		return n, nil
	}
	if err != nil {
		return 0, r.fail("the connection closed before the whole file arrived")
	}
	if r.moved += n; r.moved >= codexVideoStallBytes {
		r.moved, r.patience = 0, r.stallTimeout()
	}
	return n, nil
}

// codexVideoPacer 让一个实例上的全部直传共用一个带宽上限。
type codexVideoPacer struct {
	mu   sync.Mutex
	next time.Time
}

func (p *codexVideoPacer) wait(ctx context.Context, n int, perSecond int64) error {
	p.mu.Lock()
	now := time.Now()
	if earliest := now.Add(-codexVideoPacerCatchUp); p.next.Before(earliest) {
		p.next = earliest
	}
	p.next = p.next.Add(time.Duration(int64(n) * int64(time.Second) / perSecond))
	delay := p.next.Sub(now)
	p.mu.Unlock()
	if delay < time.Millisecond { // 不为更短的间隔设置计时器；欠下的时间会累积到下一次
		return nil
	}
	return sleepCodexVideo(ctx, delay)
}

// codexVideoMovie 在数据流经时找出 MP4/MOV 顶层的 moov，只保留它开头的一段用来读取时长。
type codexVideoMovie struct {
	head []byte
	skip int64 // 到下一个顶层 box 还要跳过的字节
	size int64 // moov 的长度；0 表示还没有找到
	done bool
}

func (m *codexVideoMovie) write(p []byte) {
	for len(p) > 0 && !m.done {
		if m.skip > 0 {
			n := min(m.skip, int64(len(p)))
			m.skip, p = m.skip-n, p[n:]
			continue
		}
		want := int64(8)
		if m.size > 0 {
			want = min(m.size, codexVideoMoovWindow)
		} else if len(m.head) >= 8 {
			want = 16 // 64 位长度
		}
		n := min(want-int64(len(m.head)), int64(len(p)))
		m.head, p = append(m.head, p[:n]...), p[n:]
		if int64(len(m.head)) < want {
			return
		}
		if m.size > 0 {
			m.done = true
			return
		}
		size := int64(binary.BigEndian.Uint32(m.head))
		if size == 1 {
			if len(m.head) == 8 {
				continue
			}
			size = int64(binary.BigEndian.Uint64(m.head[8:]))
		}
		switch {
		case size < int64(len(m.head)): // 不是 MP4，或最后一个 box 延伸到文件末尾
			m.done = true
		case string(m.head[4:8]) == "moov":
			m.size = size
		default:
			m.skip, m.head = size-int64(len(m.head)), m.head[:0]
		}
	}
}

func (m *codexVideoMovie) duration() float64 {
	if m.size == 0 {
		return 0
	}
	return codexVideoDuration(io.NewSectionReader(bytes.NewReader(m.head), 0, m.size))
}
