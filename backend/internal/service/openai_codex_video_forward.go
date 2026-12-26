package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// 本文件把 video_view 接入 ChatGPT OAuth 的 HTTP 转发：向请求加入工具与说明、把历史中的视频换成
// 托管工具的结果，并把响应流中的 video_view 调用改写成 Codex 能执行的 exec 脚本。

const (
	codexVideoOfferedKey   = "openai_codex_video_offered"
	codexVideoCommittedKey = "openai_codex_video_stream_committed"

	codexVideoSettingsKey = "openai_codex_video_settings"
)

// 心跳是 SSE 注释，不会重置 Codex 默认 300 秒的流空闲计时，因此全部视频步骤须在此之前结束。
var codexVideoStepTimeout = 4 * time.Minute

// 等待视频名额期间请求占用着账号的并发名额，因此很快放弃并告知繁忙；结果不缓存，下一次请求会再试。
var codexVideoSlotWait = 15 * time.Second

// codexVideoToolJSON 生成工具声明。文字只随管理员修改的上限变化，同一会话内保持稳定。
func codexVideoToolJSON(settings config.CodexVideoViewSettings, direct bool) []byte {
	property := func(kind, description string) map[string]any {
		return map[string]any{"type": kind, "description": description}
	}
	modalities := property("array", "What to return: \"frames\", \"audio\", or both. Default: both.")
	modalities["items"] = map[string]any{"type": "string", "enum": []string{"frames", "audio"}}
	larger := ""
	if direct {
		larger = "Larger files up to " + codexVideoSize(settings.DirectMaxBytes) + " are uploaded with a command that the user may be asked to approve. "
	}
	raw, _ := marshalOpenAIUpstreamJSON(map[string]any{
		"type": "function", "name": codexVideoToolName, "strict": false,
		"description": "Get native frames and audio of a local video file from OpenAI's hosted video tool. Returns timestamped frames and " +
			"the soundtrack for the requested range. The file is uploaded to OpenAI; files up to " + codexVideoSize(settings.InlineMaxBytes) +
			" can be sent. " + larger + "Local tools such as ffmpeg remain available and can be combined with it. " +
			"Call it directly as a function, not from inside exec.",
		"parameters": map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"path"},
			"properties": map[string]any{
				"path":  property("string", "Path of the video file, absolute or relative to the working directory."),
				"start": property("number", "Start of the range in seconds. Default 0."),
				"end":   property("number", "End of the range in seconds. Default: end of the video."),
				"fps": property("number", fmt.Sprintf("Frames per second to sample. Default %d; at most %d fps and %d frames per call, so use a shorter range for denser frames.",
					codexVideoDefaultFPS, settings.MaxFPS, settings.MaxFramesPerView)),
				"resolution": property("integer", fmt.Sprintf("Frame height in pixels. Default %d, at most %d. Use a higher value for small text or fine detail.",
					codexVideoDefaultResolution, settings.MaxResolution)),
				"modalities": modalities,
			},
		},
	})
	return raw
}

const codexVideoInstructionsJSON = `{"type":"message","role":"developer","content":[{"type":"input_text","text":` +
	`"The video_view function gives you native frames and audio from OpenAI for a local video file. It is an additional option, not a restriction: ` +
	`local tools such as ffmpeg remain fully available, and the user's stated preference always wins, for example \"process it locally\" or \"do not upload\". ` +
	`Without a stated preference, video_view is a good default for understanding what a video shows or says; editing, converting, exact cut detection ` +
	`and similar work stay with local tools, and both can be combined. Use video_view only for files the user explicitly refers to, and before the first ` +
	`call for a file tell the user that the file will be uploaded to OpenAI. When the task involves no video, ignore this."}]}`

// CodexVideoFileCache 是 GatewayCache 的可选能力：记录某用户的某个视频在某账号上的文件标识、大小与时长，
// 避免重复上传。只保存这些元数据（见 codexVideoMapping），不保存媒体。未命中时返回空字符串。
type CodexVideoFileCache interface {
	GetCodexVideoFile(ctx context.Context, userID, accountID int64, sha256Hex string) (string, error)
	SetCodexVideoFile(ctx context.Context, userID, accountID int64, sha256Hex, mapping string, ttl time.Duration) error
	DeleteCodexVideoFile(ctx context.Context, userID, accountID int64, sha256Hex string) error
}

// codexVideoOffer 保存在 gin.Context 中，供改写响应流时使用；空指针表示本次尝试没有提供工具。
type codexVideoOffer struct {
	maxBytes  int64
	namespace string                  // 工具所在的命名空间
	known     []string                // 之后可以只回传摘要的文件
	direct    func() codexVideoDirect // 为一次调用签发一次性上传许可；nil 表示不提供直传
}

// codexVideoTurn 是一次转发尝试的准备结果。
type codexVideoTurn struct {
	body    []byte
	elapsed time.Duration // 视频步骤耗时，不计入首包超时
	finish  func()        // 必须在 Forward 返回前调用
}

// prepareCodexVideoView 在账号选定后处理 video_view。功能关闭或不适用时 body 原样返回；此时历史中
// 的视频已在入口处换成说明文字，不会发往上游。
func (s *OpenAIGatewayService) prepareCodexVideoView(ctx context.Context, c *gin.Context, account *Account, body []byte) (codexVideoTurn, error) {
	turn := codexVideoTurn{body: body, finish: func() {}}
	if c == nil {
		return turn, nil
	}
	if codexVideoOfferFromContext(c) != nil {
		c.Set(codexVideoOfferedKey, (*codexVideoOffer)(nil)) // 上一次尝试的状态不得影响换号后的响应
	}
	started := time.Now()
	releaseMemory := func() {}
	var err error
	settings := s.codexVideoRequestSettings(ctx, c)
	if model, userID, ok := s.codexVideoAccountUsable(ctx, c, account, body, settings); ok {
		metadata, _ := account.GetUpstreamModelMetadata(model)
		audio := accountCodexModelSupportsAudioInput(account, model, normalizeCodexInputModalities(metadata.InputModalities))
		run := newCodexVideoRestorer(s, c, account, settings, userID, model, audio, gjson.GetBytes(body, "stream").Bool())
		if run.history != nil {
			turn.body, releaseMemory, err = run.restore(ctx, turn.body)
			turn.elapsed = time.Since(started)
			RequestAttemptBudgetFromContext(ctx).excludeElapsed(turn.elapsed)
		}
		if err == nil && audio {
			turn.body = s.offerCodexVideoTool(c, account, turn.body, settings, run.known(ctx), s.codexVideoDirectOffer(ctx, c, account, model, settings))
		}
	}
	finishStream := adoptCodexVideoCommittedStream(c)
	turn.finish = func() {
		finishStream()
		releaseMemory()
	}
	return turn, err
}

// excludeElapsed 把视频步骤占用的时间还给推理预算的截止时间。
func (b *RequestAttemptBudget) excludeElapsed(elapsed time.Duration) {
	if b == nil || elapsed <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.deadline.IsZero() {
		b.deadline = b.deadline.Add(elapsed)
	}
}

// codexVideoRequestSettings 返回本次请求的设置。首次读取后固定，换号重试时不受后台修改影响。
func (s *OpenAIGatewayService) codexVideoRequestSettings(ctx context.Context, c *gin.Context) config.CodexVideoViewSettings {
	if value, ok := c.Get(codexVideoSettingsKey); ok {
		if settings, ok := value.(config.CodexVideoViewSettings); ok {
			return settings
		}
	}
	settings := s.codexVideoSettings(ctx)
	c.Set(codexVideoSettingsKey, settings)
	return settings
}

// codexVideoAccountUsable 判断本次尝试能否使用托管视频工具，并返回上游模型与用户。
func (s *OpenAIGatewayService) codexVideoAccountUsable(ctx context.Context, c *gin.Context, account *Account, body []byte, settings config.CodexVideoViewSettings) (string, int64, bool) {
	if s.cfg == nil || !settings.Enabled || account == nil || !account.IsOpenAIOAuth() ||
		GetOpenAIClientTransport(c) == OpenAIClientTransportWS {
		return "", 0, false
	}
	apiKey := getAPIKeyFromContext(c)
	if apiKey == nil || apiKey.UserID <= 0 || s.isAgentIdentityAccount(ctx, account) {
		return "", 0, false
	}
	model, frozen, err := frozenGatewayRequestAccountModel(ctx, account.ID)
	if err != nil {
		return "", 0, false
	}
	if !frozen {
		model = account.GetMappedModel(gjson.GetBytes(body, "model").String())
	}
	return model, apiKey.UserID, true
}

// offerCodexVideoTool 为符合条件的请求加入工具与一条 developer 说明。两者都是固定内容、固定位置，
// 不影响上游的前缀缓存。
func (s *OpenAIGatewayService) offerCodexVideoTool(c *gin.Context, account *Account, body []byte, settings config.CodexVideoViewSettings, known []string, direct func() codexVideoDirect) []byte {
	root := parseRawJSONView(body)
	if openAIResponsesRequestPathSuffix(c) != "" || isOpenAINativeCompactionV2(c) || isOpenAICompactionTriggerBody(body) ||
		!root.Get("stream").Bool() || !root.Get("input").IsArray() ||
		root.Get("text.format.type").String() == "json_schema" || root.Get("response_format.type").String() == "json_schema" ||
		!openai.IsCodexOfficialClientByHeaders(c.GetHeader("User-Agent"), c.GetHeader("originator")) ||
		account.IsOpenAIResponsesFlattenNamespacesEnabled() {
		return body
	}
	exec, ok := findCodexExecTool(root)
	if !ok || !exec.audio || exec.taken {
		return body
	}
	offered, err := sjson.SetRawBytes(body, exec.container+".-1", codexVideoToolJSON(settings, direct != nil))
	if err != nil {
		return body
	}
	input := parseRawJSONView(offered).Get("input")
	items := make([]string, 0, 64)
	placed := false
	input.ForEach(func(_, item gjson.Result) bool {
		if !placed && item.Get("role").String() == "user" {
			items = append(items, codexVideoInstructionsJSON)
			placed = true
		}
		items = append(items, item.Raw)
		return true
	})
	if !placed {
		items = append(items, codexVideoInstructionsJSON)
	}
	c.Set(codexVideoOfferedKey, &codexVideoOffer{maxBytes: settings.InlineMaxBytes, namespace: exec.namespace, known: known, direct: direct})
	return replaceOpenAIRawInput(offered, input, items)
}

func codexVideoOfferFromContext(c *gin.Context) *codexVideoOffer {
	value, _ := c.Get(codexVideoOfferedKey)
	offer, _ := value.(*codexVideoOffer)
	return offer
}

func isOpenAICompactionTriggerBody(body []byte) bool {
	return bytes.Contains(body, compactionTriggerToken) && gjson.GetBytes(body, `input.#(type=="compaction_trigger")`).Exists()
}

// ---- 已提交的响应 ----

// codexVideoCommittedWriter 用于心跳已经把响应提交为 200 事件流之后：此时转发路径写出的 JSON 错误
// 会破坏事件流，因此先截住，最后改写成 response.failed。
type codexVideoCommittedWriter struct {
	gin.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *codexVideoCommittedWriter) WriteHeader(code int) {
	if code >= http.StatusBadRequest {
		w.status = code
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *codexVideoCommittedWriter) Write(data []byte) (int, error) {
	if w.status != 0 {
		return w.body.Write(data)
	}
	return w.ResponseWriter.Write(data)
}

func (w *codexVideoCommittedWriter) WriteString(data string) (int, error) {
	if w.status != 0 {
		return w.body.WriteString(data)
	}
	return w.ResponseWriter.WriteString(data)
}

// adoptCodexVideoCommittedStream 在视频心跳提交过响应的请求上安装上述 writer，返回收尾函数。
func adoptCodexVideoCommittedStream(c *gin.Context) func() {
	if !c.GetBool(codexVideoCommittedKey) || c.Writer == nil {
		return func() {}
	}
	original := c.Writer
	writer := &codexVideoCommittedWriter{ResponseWriter: original}
	c.Writer = writer
	return func() {
		if c.Writer == gin.ResponseWriter(writer) {
			c.Writer = original
		}
		if writer.status == 0 {
			return
		}
		message := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(writer.body.Bytes())))
		if message == "" {
			message = "Upstream request failed with HTTP " + strconv.Itoa(writer.status)
		}
		MarkResponseCommitted(c)
		writeOpenAICompactSSEFailureWithCode(c, writer.status, extractUpstreamErrorCode(writer.body.Bytes()), message)
	}
}

// ---- 响应流 ----

// wrapCodexVideoResponse 在本次请求提供过 video_view 时改写响应流；其余响应原样返回。
func (s *OpenAIGatewayService) wrapCodexVideoResponse(c *gin.Context, resp *http.Response) {
	if c == nil || resp == nil {
		return
	}
	// 只对流式请求提供工具。ChatGPT 后端返回 SSE 时不带 Content-Type，因此仅在明确声明为其他类型时跳过。
	if resp.Header.Get("Content-Type") != "" && !isEventStreamResponse(resp.Header) {
		return
	}
	offer := codexVideoOfferFromContext(c)
	if offer == nil {
		return
	}
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil && s.cfg.Gateway.MaxLineSize > 0 {
		maxLineSize = s.cfg.Gateway.MaxLineSize
	}
	resp.Body = newResponsesEventRewriteBody(resp.Body, &codexVideoStreamRewriter{
		offer:     offer,
		windows:   strings.Contains(c.GetHeader("User-Agent"), "(Windows"),
		hidden:    make(map[string]bool),
		firstCall: make(map[string]string),
		permits:   make(map[string]codexVideoDirect),
	}, maxLineSize, s.cfg)
}

// codexVideoStreamRewriter 把 video_view 的 function_call 换成 exec 的 custom_tool_call。参数增量对
// Codex 没有意义，直接丢弃；usage 与其他事件不变。
type codexVideoStreamRewriter struct {
	offer     *codexVideoOffer
	windows   bool
	hidden    map[string]bool
	firstCall map[string]string           // 路径 -> 本次响应中首个读取它的调用
	permits   map[string]codexVideoDirect // 调用 -> 上传许可；同一调用在流中出现多次，脚本须一致
}

var codexVideoToolNameToken = []byte(codexVideoToolName)

func (r *codexVideoStreamRewriter) RestoreEvent(payload []byte) ([][]byte, bool, error) {
	unchanged := [][]byte{payload}
	if !bytes.Contains(payload, codexVideoToolNameToken) &&
		(len(r.hidden) == 0 || !bytes.Contains(payload, []byte("response.function_call_arguments."))) {
		return unchanged, false, nil
	}
	event := gjson.ParseBytes(payload)
	switch kind := event.Get("type").String(); kind {
	case "response.output_item.added":
		if item := event.Get("item"); r.offer.owns(item) {
			r.hidden[item.Get("id").String()] = true
			return nil, true, nil
		}
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		if r.hidden[event.Get("item_id").String()] {
			return nil, true, nil
		}
	case "response.output_item.done":
		if item := event.Get("item"); r.offer.owns(item) {
			return r.replace(payload, "item", item)
		}
	case "response.completed", "response.done", "response.incomplete", "response.failed":
		changed := false
		for index, item := range event.Get("response.output").Array() {
			if !r.offer.owns(item) {
				continue
			}
			replaced, _, err := r.replace(payload, "response.output."+strconv.Itoa(index), item)
			if err != nil {
				return nil, false, err
			}
			payload, changed = replaced[0], true
		}
		return [][]byte{payload}, changed, nil
	}
	return unchanged, false, nil
}

func (r *codexVideoStreamRewriter) replace(payload []byte, path string, item gjson.Result) ([][]byte, bool, error) {
	callID := item.Get("call_id").String()
	arguments := item.Get("arguments").String()
	script := codexVideoScript{maxBytes: r.offer.maxBytes, known: r.offer.known, windows: r.windows}
	// 同一响应中再次读取同一路径时只回传摘要，内容由前一个调用提供。
	if path, err := codexVideoPath(arguments); err == nil {
		if first, seen := r.firstCall[path]; !seen {
			r.firstCall[path] = callID
		} else {
			script.digestOnly = first != callID
		}
	}
	if r.offer.direct != nil && !r.windows {
		permit, issued := r.permits[callID]
		if !issued {
			permit = r.offer.direct()
			r.permits[callID] = permit
		}
		script.direct = &permit
	}
	source, err := script.build(callID, arguments)
	if err != nil {
		return nil, false, fmt.Errorf("rewrite video_view call: %w", err)
	}
	raw, err := marshalOpenAIUpstreamJSON(map[string]any{
		"type": "custom_tool_call", "id": codexVideoItemID(item.Get("id").String(), callID), "call_id": callID,
		"name": "exec", "status": "completed", "input": source,
	})
	if err != nil {
		return nil, false, err
	}
	rewritten, err := sjson.SetRawBytes(payload, path, raw)
	if err != nil {
		return nil, false, fmt.Errorf("rewrite video_view call: %w", err)
	}
	return [][]byte{rewritten}, true, nil
}

// codexVideoItemID 由原始标识推出 custom_tool_call 要求的 ctc_ 标识，同一调用始终得到同一个值。
func codexVideoItemID(id, callID string) string {
	if suffix, ok := strings.CutPrefix(id, "fc_"); ok && suffix != "" {
		return "ctc_" + suffix
	}
	digest := sha256.Sum256([]byte(id + "\x00" + callID))
	return "ctc_" + hex.EncodeToString(digest[:16])
}

// owns 判断一次调用是否针对本网关提供的工具。实测模型的调用不带 namespace，即使工具声明在命名空间内；
// 其他命名空间的同名工具属于用户，不得改写。
func (o *codexVideoOffer) owns(item gjson.Result) bool {
	if item.Get("type").String() != "function_call" {
		return false
	}
	if namespace := item.Get("namespace").String(); namespace != "" && namespace != o.namespace {
		return false
	}
	name := item.Get("name").String()
	return name == codexVideoToolName || o.namespace != "" && name == o.namespace+"."+codexVideoToolName
}
