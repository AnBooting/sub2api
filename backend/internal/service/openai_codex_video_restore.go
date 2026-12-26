package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
)

// 本文件把历史中的 video_view 调用换成托管工具的结果。
//
// 历史中的调用要么带有视频内容，要么只有摘要。摘要来自客户端，不可信：它只在同一次请求已有的文件，
// 或同一用户在同一账号上的映射中查找，查不到就请模型重新调用。

const (
	codexVideoDefaultFPS        = 1 // 与托管工具的默认值一致
	codexVideoDefaultResolution = 360
	codexVideoMinResolution     = 16
	codexVideoFallbackRange     = 10.0
	codexVideoMaxKnownFiles     = 32
	codexVideoRedisCallTimeout  = 2 * time.Second
	// codexVideoMaxLoadedBytes 是一次请求中全部视频结果的总量上限。
	codexVideoMaxLoadedBytes = 64 << 20

	codexVideoResendMessage = "the gateway no longer has this video. Call video_view again with the same arguments; the file will then be sent again"
)

// codexVideoMapping 是某用户的某个视频在某账号上的记录，保存在 Redis。只含元数据。
type codexVideoMapping struct {
	FileID   string  `json:"id"`
	Size     int64   `json:"size"`
	Duration float64 `json:"duration"`
	// Unread 表示文件由直传得到，还没有成功读取过。旧记录与内联上传没有这一项。
	Unread bool `json:"unread,omitempty"`
}

// codexVideoSource 是一个视频文件。file 为空表示内容不在本次请求中，只能依靠映射。
type codexVideoSource struct {
	digest   string
	file     *codexVideoFile
	size     int64
	duration float64
}

type codexVideoRestorer struct {
	service  *OpenAIGatewayService
	state    *codexVideoState
	c        *gin.Context
	account  *Account
	settings config.CodexVideoViewSettings
	userID   int64
	model    string
	audio    bool // 模型接受音频输入
	stream   bool // 客户端请求流式响应，等待期间可以发送 SSE 心跳
	history  *codexVideoHistory
	slot     *codexVideoSlot
	remote   *codexVideoRemote
	sources  map[string]*codexVideoSource
	order    []string                      // sources 的出现顺序
	mappings map[string]*codexVideoMapping // 本次尝试已查过的映射；nil 值表示没有
}

func newCodexVideoRestorer(s *OpenAIGatewayService, c *gin.Context, account *Account, settings config.CodexVideoViewSettings, userID int64, model string, audio, stream bool) *codexVideoRestorer {
	r := &codexVideoRestorer{
		service: s, state: s.codexVideoState(), c: c, account: account, settings: settings, userID: userID,
		model: model, audio: audio, stream: stream, history: codexVideoHistoryFromContext(c),
		sources: map[string]*codexVideoSource{}, mappings: map[string]*codexVideoMapping{},
	}
	r.state.applyLimits(settings)
	if r.history != nil && !r.history.counted {
		r.history.counted = true
		for _, limit := range r.history.rejected {
			r.state.reject(limit)
		}
	}
	return r
}

// known 返回之后可以只回传摘要的文件：内容仍在本次请求的历史中，或映射仍然有效。
func (r *codexVideoRestorer) known(ctx context.Context) []string {
	digests := make([]string, 0, len(r.order))
	for _, digest := range r.order {
		if r.sources[digest].file != nil || r.mapping(ctx, digest) != nil {
			digests = append(digests, digest)
		}
	}
	return digests[max(0, len(digests)-codexVideoMaxKnownFiles):]
}

// owner 是所有键的前缀，取自已认证的用户和实际服务的账号。
func (r *codexVideoRestorer) owner(digest string) string {
	return fmt.Sprintf("%d:%d:%s", r.userID, r.account.ID, digest)
}

func (r *codexVideoRestorer) load(key string) (json.RawMessage, bool) {
	value, ok := r.state.results.Load(key)
	if !ok {
		return nil, false
	}
	cached, ok := value.(codexVideoCached)
	return cached.output, ok
}

func (r *codexVideoRestorer) store(key string, output json.RawMessage, ttlSeconds int64) {
	r.state.results.Store(key, codexVideoCached{output: output, expiresAt: time.Now().Add(time.Duration(ttlSeconds) * time.Second)})
}

// ---- 文件映射 ----

func (r *codexVideoRestorer) redis(ctx context.Context, op func(context.Context, CodexVideoFileCache) error) error {
	files, ok := r.service.cache.(CodexVideoFileCache)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, codexVideoRedisCallTimeout)
	defer cancel()
	err := op(ctx, files)
	if err != nil {
		logger.FromContext(ctx).Warn("openai.codex_video_file_cache_failed", zap.Error(err))
	}
	return err
}

func (r *codexVideoRestorer) mapping(ctx context.Context, digest string) *codexVideoMapping {
	if mapping, seen := r.mappings[digest]; seen {
		return mapping
	}
	r.mappings[digest] = r.readMapping(ctx, digest)
	return r.mappings[digest]
}

// readMapping 不使用本次尝试的记录，因此可以看到其他请求刚保存的映射。
func (r *codexVideoRestorer) readMapping(ctx context.Context, digest string) *codexVideoMapping {
	raw, ok := r.load("file:" + r.owner(digest))
	if !ok {
		_ = r.redis(ctx, func(ctx context.Context, files CodexVideoFileCache) error {
			value, err := files.GetCodexVideoFile(ctx, r.userID, r.account.ID, digest)
			raw = json.RawMessage(value)
			return err
		})
	}
	mapping := &codexVideoMapping{}
	if json.Unmarshal(raw, mapping) != nil || !codexVideoFileIDPattern.MatchString(mapping.FileID) {
		return nil
	}
	return mapping
}

// saveMapping 在本实例记录映射并写入 Redis，返回写入 Redis 的错误。
func (r *codexVideoRestorer) saveMapping(ctx context.Context, digest string, mapping *codexVideoMapping) error {
	raw, _ := json.Marshal(mapping)
	ttl := r.settings.FileMappingTTLSeconds
	r.store("file:"+r.owner(digest), raw, ttl)
	return r.redis(ctx, func(ctx context.Context, files CodexVideoFileCache) error {
		return files.SetCodexVideoFile(ctx, r.userID, r.account.ID, digest, string(raw), time.Duration(ttl)*time.Second)
	})
}

func (r *codexVideoRestorer) dropMapping(ctx context.Context, digest string) {
	r.state.results.Delete("file:" + r.owner(digest))
	_ = r.redis(ctx, func(ctx context.Context, files CodexVideoFileCache) error {
		return files.DeleteCodexVideoFile(ctx, r.userID, r.account.ID, digest)
	})
}

// ---- 还原 ----

// codexVideoQuery 是模型请求的读取范围，尚未套用任何上限，因此修改上限不会改变缓存键。
type codexVideoQuery struct {
	start, end    float64
	fps           float64 // 0 表示未指定
	resolution    int64   // 0 表示未指定
	frames, audio bool
	assumedEnd    bool // 时长未知且没有给出 end，只读取开头一段
}

func (q codexVideoQuery) key() string {
	return fmt.Sprintf("%g:%g:%g:%d:%t:%t:%t", q.start, q.end, q.fps, q.resolution, q.frames, q.audio, q.assumedEnd)
}

type codexVideoJob struct {
	call      *codexVideoCall
	source    *codexVideoSource
	query     codexVideoQuery
	resultKey string
	failedKey string // 只属于这一次调用：失败或不完整的结果
}

func roundCodexVideo(v float64) float64 { return math.Round(v*1000) / 1000 }

func parseCodexVideoQuery(arguments string, duration float64) (codexVideoQuery, error) {
	args := gjson.Parse(arguments)
	number := func(name string, fallback float64) float64 {
		if value := args.Get(name); value.Type == gjson.Number {
			return value.Float()
		}
		return fallback
	}
	query := codexVideoQuery{start: math.Max(0, number("start", 0))}
	query.end = number("end", query.start+codexVideoFallbackRange)
	query.assumedEnd = duration <= 0 && args.Get("end").Type != gjson.Number
	lasts := "an unknown time"
	if duration > 0 {
		query.end = math.Min(number("end", duration), duration)
		lasts = strconv.FormatFloat(math.Round(duration*100)/100, 'f', -1, 64) + " seconds"
	}
	query.start, query.end = roundCodexVideo(query.start), roundCodexVideo(query.end)
	if query.end <= query.start {
		return query, fmt.Errorf("empty range; the video lasts %s", lasts)
	}
	query.fps = roundCodexVideo(math.Max(0, number("fps", 0)))
	if height := number("resolution", 0); height >= 1 && height <= 1<<20 {
		query.resolution = int64(height)
	}
	for _, modality := range args.Get("modalities").Array() {
		query.frames = query.frames || modality.String() == "frames"
		query.audio = query.audio || modality.String() == "audio"
	}
	if !query.frames && !query.audio {
		query.frames, query.audio = true, true
	}
	return query, nil
}

// restore 用托管工具的结果替换 body 中的说明文字。缓存保存的是序列化后的字节，因此缓存有效期内
// 每次重放都完全一致。
func (r *codexVideoRestorer) restore(ctx context.Context, body []byte) ([]byte, func(), error) {
	input := parseRawJSONView(body).Get("input")
	var calls []*codexVideoCall
	input.ForEach(func(_, item gjson.Result) bool {
		if call := r.pendingCall(item); call != nil {
			calls = append(calls, call)
		}
		return true
	})
	if len(calls) == 0 {
		return body, func() {}, nil
	}
	copies := r.collectSources(calls)

	outputs := make(map[string]json.RawMessage, len(calls))
	var jobs []codexVideoJob
	hits := 0
	for _, call := range calls {
		output, job := r.lookup(ctx, call)
		if job != nil {
			jobs = append(jobs, *job)
			continue
		}
		outputs[call.callID] = output
		hits++
	}
	r.state.cacheHits.Add(int64(hits))
	restored := int64(0)
	for _, source := range r.sources {
		if source.file != nil {
			restored += source.size
		}
	}
	r.state.bytesRestored.Add(restored)
	logger.FromContext(ctx).Info("openai.codex_video_history",
		zap.String("component", "service.openai_codex_video"),
		zap.Int64("user_id", r.userID), zap.Int64("account_id", r.account.ID),
		zap.Int("calls", len(calls)), zap.Int("without_view", hits), zap.Int("files", len(r.sources)),
		zap.Int("copies", copies), zap.Int64("bytes_restored", restored))
	memoryCtx, release := httputil.WithRequestBodyMemoryScope(ctx)
	if len(jobs) > 0 {
		if err := r.fetch(memoryCtx, jobs, outputs); err != nil {
			release()
			return body, func() {}, err
		}
	}

	loaded := int64(0)
	for _, call := range slices.Backward(calls) { // 最近的结果优先，且至少保留一个
		id := call.callID
		if !r.audio {
			outputs[id] = dropCodexVideoAudio(outputs[id])
		}
		if loaded > 0 && loaded+int64(len(outputs[id])) > codexVideoMaxLoadedBytes {
			outputs[id] = r.tooManyBytes()
		}
		loaded += int64(len(outputs[id]))
	}
	total := int64(len(body)) + loaded
	if err := httputil.ReserveRequestBodyMemory(memoryCtx, total); err != nil {
		release()
		return body, func() {}, err
	}
	items := make([]string, 0, 64)
	var setErr error
	input.ForEach(func(_, item gjson.Result) bool {
		raw := item.Raw
		if call := r.pendingCall(item); call != nil {
			raw, setErr = sjson.SetRaw(raw, "output", string(outputs[call.callID]))
		}
		items = append(items, raw)
		return setErr == nil
	})
	if setErr != nil {
		release()
		return body, func() {}, fmt.Errorf("restore video_view output: %w", setErr)
	}
	return replaceOpenAIRawInput(body, input, items), release, nil
}

// pendingCall 返回该输出项对应的、仍是说明文字的 video_view 调用。
func (r *codexVideoRestorer) pendingCall(item gjson.Result) *codexVideoCall {
	if item.Get("type").String() != "function_call_output" || item.Get("output").String() != codexVideoUnavailableOutput {
		return nil
	}
	return r.history.calls[item.Get("call_id").String()]
}

// collectSources 按内容摘要归并本次请求中的文件，返回请求中携带的视频份数。摘要由网关计算并记在
// call 上，换号重试时不重复计算。
func (r *codexVideoRestorer) collectSources(calls []*codexVideoCall) (copies int) {
	for _, call := range calls {
		if call.file != nil && call.digest == "" && !call.damaged {
			hash := sha256.New()
			if n, err := io.Copy(hash, call.file.Reader()); err != nil || n != call.file.size {
				call.damaged = true
				continue
			}
			call.digest = hex.EncodeToString(hash.Sum(nil))
			call.duration = codexVideoDuration(call.file.Reader())
		}
		if call.digest == "" {
			continue
		}
		source := r.sources[call.digest]
		if source == nil {
			source = &codexVideoSource{digest: call.digest}
			r.sources[call.digest] = source
			r.order = append(r.order, call.digest)
		}
		if call.file != nil {
			copies++
			source.file, source.size, source.duration = call.file, call.file.size, call.duration
		}
	}
	return copies
}

func (r *codexVideoRestorer) tooManyBytes() json.RawMessage {
	r.state.reject("max_loaded_bytes")
	return codexVideoNotLoaded("the video results of one request may total at most " + codexVideoSize(codexVideoMaxLoadedBytes))
}

// codexVideoNotLoaded 明确告诉模型这里缺少内容，避免把它当成空结果。
func codexVideoNotLoaded(reason string) json.RawMessage {
	raw, _ := marshalOpenAIUpstreamJSON("NOT LOADED: the frames and audio of this earlier video_view call are missing from this request, " +
		"because " + reason + ". Do not draw conclusions from their absence. " +
		"They may be loaded with a later request; call video_view again if they are needed now.")
	return raw
}

func codexVideoFailure(message string) json.RawMessage {
	raw, _ := marshalOpenAIUpstreamJSON(codexVideoFailedPrefix + message)
	return raw
}

// lookup 能直接得出输出时返回输出，否则返回需要访问后端的任务。
func (r *codexVideoRestorer) lookup(ctx context.Context, call *codexVideoCall) (json.RawMessage, *codexVideoJob) {
	source := r.sources[call.digest]
	if source == nil {
		return codexVideoFailure("damaged transfer"), nil
	}
	if source.file == nil {
		mapping := r.mapping(ctx, source.digest)
		if mapping == nil {
			// 应当上传文件的那个调用失败了（例如用户拒绝）：沿用它的原因，不能请模型再试一次。
			if call.first != nil && call.first.failure != "" {
				return codexVideoFailure(call.first.failure), nil
			}
			return codexVideoFailure(codexVideoResendMessage), nil
		}
		source.size, source.duration = mapping.Size, mapping.Duration
	}
	query, err := parseCodexVideoQuery(call.arguments, source.duration)
	if err != nil {
		return codexVideoFailure(err.Error()), nil
	}
	job := &codexVideoJob{call: call, source: source, query: query}
	// 画面审核的范围取决于分组与模型，因此结果按两者分开缓存，不会绕过另一分组的审核。
	scope := r.owner(source.digest) + ":" + r.moderationScope(ctx)
	job.resultKey = "result:" + scope + ":" + query.key()
	job.failedKey = "failed:" + scope + ":" + query.key() + ":" + call.callID
	for _, key := range []string{job.resultKey, job.failedKey} {
		if output, ok := r.load(key); ok {
			return output, nil
		}
	}
	return nil, job
}

// fetch 访问 ChatGPT 后端取得未缓存的结果；期间用现有的 SSE 心跳保持客户端连接。单个视频失败只
// 影响它自己的输出，只有客户端断开或内存预算不足才返回错误。
func (r *codexVideoRestorer) fetch(ctx context.Context, jobs []codexVideoJob, outputs map[string]json.RawMessage) error {
	if r.stream {
		defer r.keepalive()()
	}
	stepCtx, cancel := context.WithTimeout(ctx, codexVideoStepTimeout)
	defer cancel()
	waitStarted := time.Now()
	waitCtx, stopWaiting := context.WithTimeout(stepCtx, codexVideoSlotWait)
	release, busy := r.state.limiter.acquire(waitCtx, r.userID, r.settings)
	stopWaiting()
	if release != nil {
		r.slot = &codexVideoSlot{release: release}
		defer r.slot.hold()()
	}
	waited := time.Since(waitStarted)
	views, loaded := int64(0), 0
	// 从最近的调用开始：时间或次数不够时，优先保证模型正在等待的结果。
	for _, job := range slices.Backward(jobs) {
		id := job.call.callID
		if output, ok := r.load(job.resultKey); ok { // 同一请求内的重复调用
			outputs[id] = output
			r.state.cacheHits.Add(1)
			continue
		}
		if release == nil && ctx.Err() == nil {
			limit := r.settings.MaxConcurrentPerInstance
			if busy == "max_concurrent_per_user" {
				limit = r.settings.MaxConcurrentPerUser
			}
			r.state.reject(busy)
			outputs[id] = codexVideoFailure(fmt.Sprintf("the gateway is busy; the current limit is %d video steps at a time (%s). Try again later", limit, busy))
			continue
		}
		if views >= r.settings.MaxViewsPerRequest {
			r.state.reject("max_views_per_request")
			// 不缓存：下一次请求会继续补齐。
			outputs[id] = codexVideoNotLoaded(fmt.Sprintf("the current limit is %d views per request", r.settings.MaxViewsPerRequest))
			continue
		}
		if loaded >= codexVideoMaxLoadedBytes {
			outputs[id] = r.tooManyBytes()
			continue
		}
		if views > 0 && stepCtx.Err() != nil && ctx.Err() == nil {
			outputs[id] = codexVideoNotLoaded("the time for loading videos in one request ran out") // 尚未尝试，同样不缓存
			continue
		}
		views++
		step := &codexVideoStep{}
		err := stepCtx.Err()
		if err == nil {
			err = r.view(stepCtx, job, step)
		}
		if err == nil {
			err = r.moderate(stepCtx, step)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, httputil.ErrRequestBodyMemoryBudget) {
			return err
		}
		fields := []zap.Field{
			zap.String("component", "service.openai_codex_video"),
			zap.Int64("user_id", r.userID), zap.Int64("account_id", r.account.ID), zap.Int64("bytes", job.source.size),
			zap.Bool("cache_hit", false), zap.Bool("uploaded", step.uploaded), zap.Int64("waited_ms", waited.Milliseconds()),
			zap.Int64("upload_ms", step.upload.Milliseconds()), zap.Int64("view_ms", step.view.Milliseconds()),
		}
		if err != nil {
			r.fail(ctx, job, err, outputs, fields)
			continue
		}
		output, err := marshalOpenAIUpstreamJSON(step.result.parts)
		if err != nil {
			return fmt.Errorf("serialize video_view output: %w", err)
		}
		if err := httputil.ReserveRequestBodyMemory(ctx, int64(len(output))); err != nil {
			return err
		}
		httputil.ReleaseRequestBodyMemory(ctx, step.result.reserved) // parts 不再使用
		loaded += len(output)
		outputs[id] = output
		key := job.resultKey
		if step.result.incomplete {
			key = job.failedKey // 只供原调用重放；同样参数的新调用重新读取
		}
		r.store(key, output, r.settings.ResultCacheTTLSeconds)
		logger.FromContext(ctx).Info("openai.codex_video_view", append(fields,
			zap.Int("pages", step.result.pages), zap.Int("frames", step.result.frames),
			zap.Float64("audio_seconds", step.result.audioSeconds))...)
	}
	return nil
}

func (r *codexVideoRestorer) fail(ctx context.Context, job codexVideoJob, err error, outputs map[string]json.RawMessage, fields []zap.Field) {
	message := "timed out"
	var stageErr *codexVideoError
	if errors.As(err, &stageErr) {
		message = stageErr.message
	}
	r.state.failures.Add(1)
	if stageErr != nil && stageErr.limit != "" {
		r.state.reject(stageErr.limit)
	}
	outputs[job.call.callID] = codexVideoFailure(message)
	if stageErr == nil || !stageErr.resend {
		ttl := r.settings.ResultCacheTTLSeconds
		if stageErr != nil && stageErr.blocked {
			ttl = codexVideoBlockedTTLSeconds // 避免重放时反复审核、反复计违规
		}
		r.store(job.failedKey, outputs[job.call.callID], ttl)
	}
	logger.FromContext(ctx).Warn("openai.codex_video_view_failed", append(fields, zap.String("reason", message))...)
}

func (r *codexVideoRestorer) keepalive() (stop func()) {
	interval := time.Duration(r.service.cfg.Gateway.StreamKeepaliveInterval) * time.Second
	stopBeats := startOpenAISSEKeepalive(r.c, interval)
	return func() {
		if interval > 0 && StopOpenAICompactSSEKeepaliveCommitted(r.c) {
			r.c.Set(codexVideoCommittedKey, true)
		}
		stopBeats()
	}
}

// codexVideoStep 收集一次读取的结果与度量。
type codexVideoStep struct {
	result       *codexVideoView
	uploaded     bool
	upload, view time.Duration
}

// view 取得一次读取的结果，必要时先上传。已记录的文件若被后端报告不存在：内容还在则重新上传一次，
// 否则请模型重新调用。
func (r *codexVideoRestorer) view(ctx context.Context, job codexVideoJob, step *codexVideoStep) error {
	plan, err := planCodexVideoView(job.query, r.settings)
	if err != nil {
		return err
	}
	if plan.limit != "" {
		r.state.reject(plan.limit)
	}
	if r.remote == nil {
		if r.remote, err = r.service.newCodexVideoRemote(ctx, r.account, r.model, r.settings); err != nil {
			return err
		}
	}
	call := func(fileID string) error {
		started := time.Now()
		defer func() { step.view += time.Since(started) }()
		r.state.viewCalls.Add(1)
		step.result, err = r.remote.view(ctx, fileID, plan)
		return err
	}
	digest, gone := job.source.digest, ""
	if mapping := r.mapping(ctx, digest); mapping != nil {
		err := call(mapping.FileID)
		if err == nil && mapping.Unread {
			read := *mapping
			read.Unread = false
			r.mappings[digest] = &read
			_ = r.saveMapping(ctx, digest, &read) // 写入失败只会使文件过期后不能自动重传，直到映射到期
		}
		var stageErr *codexVideoError
		if err == nil || !errors.As(err, &stageErr) || !stageErr.fileGone {
			return err
		}
		// 刚直传的文件从未读取成功，再传一次也不会有用：保留映射，使脚本不再重传。本实例的记录可能已经
		// 过时（其他实例读取成功过），以 Redis 为准。
		if mapping.Unread && job.source.file == nil {
			r.state.results.Delete("file:" + r.owner(digest))
			if current := r.readMapping(ctx, digest); current != nil && current.Unread {
				return errCodexVideoUnreadable()
			}
		}
		gone = mapping.FileID
	}
	mapping, err := r.upload(ctx, job.source, gone, step)
	r.mappings[digest] = mapping
	if err != nil {
		return err
	}
	err = call(mapping.FileID)
	var stageErr *codexVideoError
	if errors.As(err, &stageErr) && stageErr.fileGone {
		// 后端的原文提到模型没有的参数，换成模型能理解的说明。
		return errCodexVideoUnreadable()
	}
	return err
}

func errCodexVideoUnreadable() error {
	return &codexVideoError{message: "the video tool does not recognize the uploaded file" + codexVideoOptions}
}

// upload 取得可用的文件标识：其他请求刚上传过就直接使用，否则上传。上传后的文件无法删除，因此同一用户、
// 同一账号、同一内容的并发上传合并为一次，并且不随某个客户端断开而中止。gone 是已失效的标识。
func (r *codexVideoRestorer) upload(ctx context.Context, source *codexVideoSource, gone string, step *codexVideoStep) (*codexVideoMapping, error) {
	remote, started := r.remote, time.Now()
	uploaded := false // 只由执行者写入，读取发生在收到结果之后
	flight := r.state.uploads.DoChan(r.owner(source.digest), func() (any, error) {
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codexVideoStepTimeout)
		defer cancel()
		if current := r.readMapping(flightCtx, source.digest); current != nil {
			if current.FileID != gone {
				return current, nil
			}
			r.dropMapping(flightCtx, source.digest)
		}
		if source.file == nil {
			return nil, &codexVideoError{message: codexVideoResendMessage, resend: true}
		}
		fileID, err := remote.upload(flightCtx, source.file)
		if err != nil {
			return nil, err
		}
		uploaded = true
		r.state.uploaded.Add(1)
		r.state.bytesUploaded.Add(source.size)
		mapping := &codexVideoMapping{FileID: fileID, Size: source.size, Duration: source.duration}
		_ = r.saveMapping(flightCtx, source.digest, mapping) // 文件内容仍在会话历史中，映射丢失时会重新上传
		return mapping, nil
	})
	select {
	case <-ctx.Done():
		r.holdUntilDone(ctx, flight)
		return nil, ctx.Err()
	case result := <-flight:
		step.upload, step.uploaded = time.Since(started), uploaded
		mapping, _ := result.Val.(*codexVideoMapping)
		return mapping, result.Err
	}
}

// holdUntilDone 在请求先于上传结束时调用：上传仍引用整个请求体，因此继续占用名额，并把请求体另行计入
// 内存预算，直到上传结束。预算不足以另行计入时，由请求等到上传结束，其原有的计入在此期间不会释放。
func (r *codexVideoRestorer) holdUntilDone(ctx context.Context, flight <-chan singleflight.Result) {
	releaseSlot := r.slot.hold()
	memoryCtx, releaseMemory := httputil.WithRequestBodyMemoryScope(ctx)
	wait := func() {
		<-flight
		releaseMemory()
		releaseSlot()
	}
	if r.history != nil && httputil.ReserveRequestBodyMemory(memoryCtx, r.history.bodyBytes) != nil {
		wait()
		return
	}
	go wait()
}

// ---- 上限 ----

// codexVideoPlan 是套用上限之后实际请求的内容。notes 会附在结果后面，说明与模型请求的差别。
type codexVideoPlan struct {
	start, end    float64
	fps           float64
	resolution    int64
	frames, audio bool
	notes         []string
	limit         string // 使结果缺少内容的上限
}

func planCodexVideoView(query codexVideoQuery, settings config.CodexVideoViewSettings) (codexVideoPlan, error) {
	plan := codexVideoPlan{start: query.start, end: query.end, frames: query.frames, audio: query.audio}
	length := query.end - query.start
	if query.assumedEnd {
		plan.notes = append(plan.notes, fmt.Sprintf("The length of the video is unknown, so only %g to %g seconds were read; give end to read further.", query.start, query.end))
	}
	if plan.audio && length > float64(settings.MaxAudioSeconds) {
		message := fmt.Sprintf("the range lasts %g seconds and the current audio limit is %d seconds per view; request a shorter range", roundCodexVideo(length), settings.MaxAudioSeconds)
		if !plan.frames {
			return plan, &codexVideoError{message: message, limit: "max_audio_seconds"}
		}
		plan.audio, plan.limit = false, "max_audio_seconds"
		plan.notes = append(plan.notes, "Audio was left out: "+message+".")
	}
	if plan.frames {
		wanted := query.fps
		if wanted <= 0 {
			wanted = codexVideoDefaultFPS
		}
		plan.fps = math.Min(wanted, math.Min(float64(settings.MaxFPS), float64(settings.MaxFramesPerView)/length))
		plan.fps = math.Max(math.Floor(plan.fps*1000)/1000, 0.001)
		if plan.fps < wanted {
			plan.notes = append(plan.notes, fmt.Sprintf("Frames were sampled at %g fps instead of %g; the current limits are %d fps and %d frames per view, so a shorter range gives denser frames.",
				plan.fps, wanted, settings.MaxFPS, settings.MaxFramesPerView))
		}
		plan.resolution = query.resolution
		if plan.resolution == 0 {
			plan.resolution = min(codexVideoDefaultResolution, settings.MaxResolution)
		} else if plan.resolution > settings.MaxResolution {
			plan.notes = append(plan.notes, fmt.Sprintf("Resolution was reduced from %d to the current limit of %d.", plan.resolution, settings.MaxResolution))
			plan.resolution = settings.MaxResolution
		} else if plan.resolution < codexVideoMinResolution {
			plan.notes = append(plan.notes, fmt.Sprintf("Resolution was raised from %d to the minimum of %d.", plan.resolution, codexVideoMinResolution))
			plan.resolution = codexVideoMinResolution
		}
	}
	return plan, nil
}

// dropCodexVideoAudio 去掉声音，供不接受音频输入的模型使用（例如用户中途切换了模型）。
func dropCodexVideoAudio(output json.RawMessage) json.RawMessage {
	var parts []codexVideoPart
	if json.Unmarshal(output, &parts) != nil {
		return output // 失败说明是字符串
	}
	kept := slices.DeleteFunc(slices.Clone(parts), func(part codexVideoPart) bool { return part.Type == "input_audio" })
	if len(kept) == len(parts) {
		return output
	}
	kept = append(kept, codexVideoPart{Type: "input_text", Text: "The soundtrack was omitted: this model does not accept audio."})
	raw, err := marshalOpenAIUpstreamJSON(kept)
	if err != nil {
		return codexVideoFailure("the result could not be prepared")
	}
	return raw
}

func codexVideoSize(bytes int64) string {
	if bytes < 1<<20 {
		return fmt.Sprintf("%d bytes", bytes)
	}
	return strconv.FormatFloat(math.Floor(float64(bytes)/(1<<20)*10)/10, 'f', -1, 64) + " MiB"
}
