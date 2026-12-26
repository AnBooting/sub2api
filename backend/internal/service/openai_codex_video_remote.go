package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

// 本文件是 ChatGPT 文件上传与托管视频工具（MCP）的客户端。这些接口没有公开文档，协议参考
// 上游 internal/pkg/openaivideo（LGPL，同一项目）。
//
// 这里的发送不是模型推理，不占用请求的推理发送预算，已登记在 budgetHookExcludedFiles。

const (
	codexVideoFilesURL = "https://chatgpt.com/backend-api/files"
	codexVideoMCPURL   = "https://chatgpt.com/backend-api/ps/mcp"

	codexVideoConnector   = "connector_openai_video_tool"
	codexVideoRemoteTool  = "video_understanding.video_view"
	codexVideoResourceURI = "/connector_openai_video_tool/implicit_link::connector_openai_video_tool/video_view"
	codexVideoMCPProtocol = "2025-06-18"

	codexVideoMaxToolPages     = 8
	codexVideoMaxPageBytes     = 32 << 20
	codexVideoMaxResultBytes   = 32 << 20
	codexVideoMaxJSONBytes     = 8 << 20
	codexVideoTransportRetries = 2
)

var (
	codexVideoRetryDelay    = 300 * time.Millisecond
	codexVideoFinalizeDelay = 500 * time.Millisecond

	codexVideoUploadHostSuffixes = []string{".blob.core.windows.net", ".oaiusercontent.com"}
	// 上传头由后端下发；凭据与逐跳头一律不接受。
	codexVideoBlockedUploadHeaders = map[string]bool{
		"authorization": true, "proxy-authorization": true, "cookie": true, "chatgpt-account-id": true,
		"x-openai-fedramp": true, "host": true, "content-length": true, "transfer-encoding": true, "connection": true,
	}

	codexVideoFileIDPattern    = regexp.MustCompile(`^file[-_][A-Za-z0-9_-]{1,200}$`)
	codexVideoErrorCodePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	codexVideoMIMEPattern      = regexp.MustCompile(`^(image|audio)/[A-Za-z0-9.+-]{1,40}$`)
	codexVideoURLPattern       = regexp.MustCompile(`(?i)\b(https?|sediment)://\S+`)
	// 只匹配明确说明文件不存在的文字。临时错误不得算作失效：重新上传的文件无法删除。
	codexVideoFileGonePattern  = regexp.MustCompile(`(?i)sediment:// pointer or the exact source_ref|\b(file|source_ref|upload)( (sediment://)?file[-_]\S+| video)? (was |is |has been |has |could )?(not found|not be found|does not exist|no longer exists|no longer available|deleted|expired)\b`)
	codexVideoAnyFileIDPattern = regexp.MustCompile(`\bfile[-_][A-Za-z0-9_-]*[0-9][A-Za-z0-9_-]*`)
)

// codexVideoError 的文本会交给模型并写入日志，因此只由步骤名、状态码和经过筛选的短文本组成，
// 不包含 URL、凭据或文件标识。
type codexVideoError struct {
	message  string
	fileGone bool
	resend   bool   // 需要模型重新调用；不缓存
	limit    string // 起作用的参数名
	blocked  bool   // 画面未通过内容审核
}

func (e *codexVideoError) Error() string { return e.message }

type codexVideoRemote struct {
	service  *OpenAIGatewayService
	account  *Account
	model    string
	settings config.CodexVideoViewSettings
	proxyURL string
	headers  http.Header // 已含账号凭据，只发往 chatgpt.com

	sessionID   string
	protocol    string
	resourceURI string
	properties  gjson.Result // 托管工具 inputSchema.properties
	nextID      int
}

func (s *OpenAIGatewayService) newCodexVideoRemote(ctx context.Context, account *Account, model string, settings config.CodexVideoViewSettings) (*codexVideoRemote, error) {
	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, &codexVideoError{message: "account credentials are unavailable"}
	}
	headers, err := s.buildOpenAIAuthenticationHeaders(ctx, account, token)
	if err != nil {
		return nil, &codexVideoError{message: "account credentials are unavailable"}
	}
	if err := resolveAndSetOpenAIChatGPTAccountHeaders(ctx, s.accountRepo, headers, account); err != nil {
		return nil, &codexVideoError{message: "account credentials are unavailable"}
	}
	overrideUA := s.codexIdentityOverrideUA(account)
	identity := resolveCodexOutboundIdentity(overrideUA)
	headers.Set("originator", identity.originator)
	headers.Set("user-agent", identity.userAgent)
	headers.Set("version", identity.version)
	enforceCodexIdentityHeadersWithUA(headers, overrideUA)
	remote := &codexVideoRemote{service: s, account: account, model: model, settings: settings, headers: headers}
	if account.ProxyID != nil && account.Proxy != nil {
		remote.proxyURL = account.Proxy.URL()
	}
	return remote, nil
}

type codexVideoRequest struct {
	stage   string
	method  string
	url     string
	headers http.Header
	body    func() io.Reader
	size    int64
	timeout time.Duration
	limit   int64
	once    bool // body 只能读一次，不能重发
}

type codexVideoResponse struct {
	headers http.Header
	body    []byte
}

// send 发出一次请求；连接层失败最多重试两次。这里的请求都可以安全重发：重复创建只会留下一个空的
// 文件记录，其余操作幂等。
func (r *codexVideoRemote) send(ctx context.Context, request codexVideoRequest) (*codexVideoResponse, error) {
	for attempt := 0; ; attempt++ {
		response, err := r.sendOnce(ctx, request)
		var stageErr *codexVideoError
		if err == nil || errors.As(err, &stageErr) {
			return response, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if request.once || attempt >= codexVideoTransportRetries {
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, &codexVideoError{message: request.stage + ": timed out"}
			}
			return nil, &codexVideoError{message: request.stage + ": connection failed"}
		}
		if err := sleepCodexVideo(ctx, codexVideoRetryDelay<<attempt); err != nil {
			return nil, err
		}
	}
}

func (r *codexVideoRemote) sendOnce(ctx context.Context, request codexVideoRequest) (*codexVideoResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, request.timeout)
	defer cancel()
	ctx = WithHTTPUpstreamRedirectsDisabled(WithHTTPUpstreamProfile(ctx, HTTPUpstreamProfileOpenAI))
	req, err := http.NewRequestWithContext(ctx, request.method, request.url, request.body())
	if err != nil {
		return nil, &codexVideoError{message: request.stage + ": invalid request"}
	}
	req.ContentLength = request.size
	if !request.once {
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(request.body()), nil }
	}
	req.Header = request.headers.Clone()
	resp, err := r.service.httpUpstream.Do(req, r.proxyURL, r.account.ID, r.account.Concurrency)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, request.limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(payload)) > request.limit {
		return nil, &codexVideoError{message: request.stage + ": response is too large"}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		message := request.stage + ": HTTP " + strconv.Itoa(resp.StatusCode)
		for _, path := range []string{"error.code", "detail.code", "error.type"} {
			if code := gjson.GetBytes(payload, path).String(); codexVideoErrorCodePattern.MatchString(code) {
				message += " (" + code + ")"
				break
			}
		}
		return nil, &codexVideoError{message: message}
	}
	return &codexVideoResponse{headers: resp.Header, body: payload}, nil
}

func sleepCodexVideo(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// postJSON 向 chatgpt.com 发送带账号凭据的 JSON 请求。
func (r *codexVideoRemote) postJSON(ctx context.Context, stage, target string, payload any, extra map[string]string, timeout time.Duration, limit int64) (*codexVideoResponse, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, &codexVideoError{message: stage + ": invalid request"}
	}
	headers := r.headers.Clone()
	headers.Set("content-type", "application/json")
	for name, value := range extra {
		headers.Set(name, value)
	}
	return r.send(ctx, codexVideoRequest{
		stage: stage, method: http.MethodPost, url: target, headers: headers,
		body: func() io.Reader { return bytes.NewReader(body) }, size: int64(len(body)),
		timeout: timeout, limit: limit,
	})
}

func validCodexVideoUploadURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Opaque != "" {
		return false
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	for _, suffix := range codexVideoUploadHostSuffixes {
		if label, ok := strings.CutSuffix(host, suffix); ok && label != "" && !strings.ContainsAny(label, "%/\\@") {
			return true
		}
	}
	return false
}

// codexVideoContent 是一次上传的内容。verified 非空时表示内容来自只能读一次的流，读完并核对无误后返回 true。
type codexVideoContent struct {
	size     int64
	body     func() io.Reader
	timeout  time.Duration
	verified func() bool
}

// upload 把视频上传到账号的 ChatGPT 后端并返回文件标识。
func (r *codexVideoRemote) upload(ctx context.Context, file *codexVideoFile) (string, error) {
	fileID, err := r.uploadFile(ctx, codexVideoContent{
		size: file.size, body: func() io.Reader { return file.Reader() }, timeout: time.Duration(r.settings.UploadTimeoutSeconds) * time.Second,
	})
	var stageErr *codexVideoError
	if errors.As(err, &stageErr) {
		return "", &codexVideoError{message: stageErr.message + codexVideoOptions}
	}
	return fileID, err
}

func (r *codexVideoRemote) uploadFile(ctx context.Context, content codexVideoContent) (string, error) {
	create := map[string]any{
		"file_name": "video.mp4", "file_size": content.size, "use_case": "codex",
		"codex_connector_id": codexVideoConnector, "codex_action_name": codexVideoToolName, "codex_model": r.model,
	}
	response, err := r.postJSON(ctx, "upload create", codexVideoFilesURL, create, nil, 30*time.Second, codexVideoMaxJSONBytes)
	if err != nil {
		return "", err
	}
	var created struct {
		FileID        string            `json:"file_id"`
		UploadURL     string            `json:"upload_url"`
		UploadHeaders map[string]string `json:"upload_headers"`
		Reservation   any               `json:"pdf_c2pa_reservation"`
	}
	if json.Unmarshal(response.body, &created) != nil || !codexVideoFileIDPattern.MatchString(created.FileID) {
		return "", &codexVideoError{message: "upload create: unexpected response"}
	}
	if !validCodexVideoUploadURL(created.UploadURL) {
		return "", &codexVideoError{message: "upload create: the upload host is not allowed"}
	}

	headers := http.Header{}
	headers.Set("user-agent", r.headers.Get("user-agent"))
	headers.Set("content-type", "application/octet-stream")
	headers.Set("x-ms-blob-type", "BlockBlob")
	headers.Set("x-ms-client-request-id", uuid.NewString())
	for name, value := range created.UploadHeaders {
		if !codexVideoBlockedUploadHeaders[strings.ToLower(strings.TrimSpace(name))] {
			headers.Set(name, value)
		}
	}
	if _, err := r.send(ctx, codexVideoRequest{
		stage: "upload", method: http.MethodPut, url: created.UploadURL, headers: headers,
		body: content.body, size: content.size, timeout: content.timeout, limit: 1 << 20, once: content.verified != nil,
	}); err != nil {
		return "", err
	}
	if content.verified != nil && !content.verified() {
		return "", &codexVideoError{message: "upload: the upload host answered before the whole file was sent"}
	}

	finish := map[string]any{}
	if reserved, ok := created.Reservation.(bool); created.Reservation != nil && (!ok || reserved) {
		finish["pdf_c2pa_create_request"] = create
	}
	deadline := time.Now().Add(time.Minute)
	for {
		response, err := r.postJSON(ctx, "upload finish", codexVideoFilesURL+"/"+created.FileID+"/uploaded", finish, nil, 30*time.Second, codexVideoMaxJSONBytes)
		if err != nil {
			return "", err
		}
		switch status := gjson.GetBytes(response.body, "status").String(); {
		case status == "success":
			return created.FileID, nil
		case status != "retry":
			return "", &codexVideoError{message: "upload finish: the file was not accepted"}
		case time.Now().After(deadline):
			return "", &codexVideoError{message: "upload finish: timed out"}
		}
		if err := sleepCodexVideo(ctx, codexVideoFinalizeDelay); err != nil {
			return "", err
		}
	}
}

// rpc 发送一条 MCP 消息并返回匹配的 result；notify 为 true 时不等待结果。
func (r *codexVideoRemote) rpc(ctx context.Context, method string, params any, notify bool) (gjson.Result, error) {
	stage := "video tool " + method
	message := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		message["params"] = params
	}
	id := r.nextID
	if !notify {
		message["id"] = id
		r.nextID++
	}
	extra := map[string]string{"accept": "text/event-stream, application/json", "x-openai-product-sku": "codex"}
	if r.sessionID != "" {
		extra["mcp-session-id"] = r.sessionID
	}
	if r.protocol != "" {
		extra["mcp-protocol-version"] = r.protocol
	}
	response, err := r.postJSON(ctx, stage, codexVideoMCPURL, message, extra, time.Duration(r.settings.ViewTimeoutSeconds)*time.Second, codexVideoMaxPageBytes)
	if err != nil {
		return gjson.Result{}, err
	}
	if session := response.headers.Get("Mcp-Session-Id"); session != "" {
		r.sessionID = session
	}
	if notify {
		return gjson.Result{}, nil
	}
	reply, ok := findCodexVideoReply(response.body, int64(id))
	if !ok {
		return gjson.Result{}, &codexVideoError{message: stage + ": no matching reply"}
	}
	if rpcErr := reply.Get("error"); rpcErr.Exists() && rpcErr.Type != gjson.Null {
		text := rpcErr.Get("message").String()
		return gjson.Result{}, &codexVideoError{
			message:  stage + ": " + redactCodexVideoText(text),
			fileGone: codexVideoFileGonePattern.MatchString(text),
		}
	}
	return reply.Get("result"), nil
}

// findCodexVideoReply 从 JSON 或 SSE 响应中取出指定 id 的 JSON-RPC 回复。
func findCodexVideoReply(body []byte, id int64) (gjson.Result, bool) {
	match := func(data []byte) (gjson.Result, bool) {
		if !gjson.ValidBytes(data) {
			return gjson.Result{}, false
		}
		reply := parseRawJSONView(data)
		return reply, reply.Get("id").Type == gjson.Number && reply.Get("id").Int() == id && !reply.Get("method").Exists()
	}
	if reply, ok := match(bytes.TrimSpace(body)); ok {
		return reply, true
	}
	var data []byte
	for len(body) > 0 {
		line, rest, _ := bytes.Cut(body, []byte("\n"))
		body = rest
		line = bytes.TrimSuffix(line, []byte("\r"))
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, bytes.TrimPrefix(value, []byte(" "))...)
		}
		if len(line) == 0 || len(body) == 0 {
			if reply, ok := match(data); ok {
				return reply, true
			}
			data = nil
		}
	}
	return gjson.Result{}, false
}

func redactCodexVideoText(text string) string {
	text = codexVideoURLPattern.ReplaceAllString(text, "<url>")
	text = codexVideoAnyFileIDPattern.ReplaceAllString(text, "video")
	return codexVideoReason(sanitizeUpstreamErrorMessage(text))
}

func (r *codexVideoRemote) connect(ctx context.Context) error {
	if r.resourceURI != "" {
		return nil
	}
	r.sessionID, r.protocol = "", ""
	result, err := r.rpc(ctx, "initialize", map[string]any{
		"protocolVersion": codexVideoMCPProtocol, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "codex-mcp-client", "title": "Codex", "version": CodexCanonicalClientVersion()},
	}, false)
	if err != nil {
		return err
	}
	r.protocol = result.Get("protocolVersion").String()
	if _, err := r.rpc(ctx, "notifications/initialized", nil, true); err != nil {
		return err
	}
	cursor := ""
	for range codexVideoMaxToolPages {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		result, err := r.rpc(ctx, "tools/list", params, false)
		if err != nil {
			return err
		}
		for _, tool := range result.Get("tools").Array() {
			if tool.Get("name").String() == codexVideoRemoteTool {
				if r.resourceURI = tool.Get("_meta._codex_apps.resource_uri").String(); r.resourceURI == "" {
					r.resourceURI = codexVideoResourceURI
				}
				r.properties = tool.Get("inputSchema.properties")
				return nil
			}
		}
		if cursor = result.Get("nextCursor").String(); cursor == "" {
			break
		}
	}
	return &codexVideoError{message: "the video tool is not available for this account"}
}

// codexVideoPart 是 function_call_output 中的一个内容块。
type codexVideoPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
	AudioURL string `json:"audio_url,omitempty"`
}

type codexVideoView struct {
	parts         []codexVideoPart
	pages         int
	frames, audio int
	audioSeconds  float64
	bytes         int
	reserved      int64 // 已计入内存预算的字节数
	incomplete    bool  // 缺少的内容已写入 parts；不供其他调用复用
}

// codexVideoCallTool 调用一次托管工具；工具报告的错误也以 error 返回。
func (r *codexVideoRemote) callTool(ctx context.Context, fileID string, arguments map[string]any) (gjson.Result, error) {
	result, err := r.rpc(ctx, "tools/call", map[string]any{
		"name": codexVideoRemoteTool, "arguments": arguments,
		"_meta": map[string]any{"_codex_apps": map[string]any{
			"resource_uri": r.resourceURI, "contains_mcp_source": true, "call_id": "call_" + uuid.NewString(),
		}},
	}, false)
	if err != nil || !result.Get("isError").Bool() {
		return result, err
	}
	var texts []string
	for _, block := range result.Get("content").Array() {
		texts = append(texts, block.Get("text").String())
	}
	text := strings.Join(texts, " ")
	return gjson.Result{}, &codexVideoError{
		message:  redactCodexVideoText(strings.ReplaceAll(text, fileID, "video")),
		fileGone: codexVideoFileGonePattern.MatchString(text),
	}
}

// take 先把一页结果计入请求的内存预算，再追加到 view。
func (v *codexVideoView) take(ctx context.Context, result gjson.Result, fileID string) (skipped bool, err error) {
	size := int64(len(result.Raw))
	if err := httputil.ReserveRequestBodyMemory(ctx, size); err != nil {
		return false, err
	}
	v.reserved += size
	return v.add(result, fileID), nil
}

// add 把一页结果追加到 view，返回是否有无法使用的内容块。
func (v *codexVideoView) add(result gjson.Result, fileID string) (skipped bool) {
	v.pages++
	for _, block := range result.Get("content").Array() {
		part := codexVideoPart{}
		switch kind := block.Get("type").String(); kind {
		case "text":
			// 只替换文件标识，使对话中不出现账号内的文件引用；其余文字原样保留。
			text := strings.ReplaceAll(block.Get("text").String(), "sediment://"+fileID, "video")
			part.Type, part.Text = "input_text", strings.ReplaceAll(text, fileID, "video")
			if part.Text == "" {
				continue
			}
		case "image", "audio":
			mimeType, data := block.Get("mimeType").String(), block.Get("data").String()
			if !codexVideoMIMEPattern.MatchString(mimeType) || data == "" {
				skipped = true
				continue
			}
			media := "data:" + mimeType + ";base64," + data
			if kind == "image" {
				part.Type, part.ImageURL = "input_image", media
				v.frames++
			} else {
				part.Type, part.AudioURL = "input_audio", media
				v.audio++
				v.audioSeconds += codexVideoWAVSeconds(data)
			}
		default:
			continue
		}
		v.bytes += len(part.Text) + len(part.ImageURL) + len(part.AudioURL)
		v.parts = append(v.parts, part)
	}
	return skipped
}

// view 调用托管工具，并沿 next_cursor 取完所有分页。每页最多 12 帧，声音只在最后一页给出，之前各页的
// audio_status 为 pending；分页提前结束时单独再取一次声音，因此画面分页的上限或中途失败不会丢掉声音。
func (r *codexVideoRemote) view(ctx context.Context, fileID string, plan codexVideoPlan) (*codexVideoView, error) {
	var stageErr *codexVideoError
	if err := r.connect(ctx); err != nil {
		if errors.As(err, &stageErr) { // 握手阶段的错误与文件无关
			return nil, &codexVideoError{message: stageErr.message}
		}
		return nil, err
	}
	arguments, notes, err := r.arguments(fileID, plan)
	if err != nil {
		return nil, err
	}
	view := &codexVideoView{}
	seen := map[string]bool{}
	var missing []string
	audioStatus, hasAudio := "", gjson.Result{}
	for {
		result, err := r.callTool(ctx, fileID, arguments)
		if err != nil {
			if view.pages == 0 || !errors.As(err, &stageErr) {
				return nil, err
			}
			missing = append(missing, "a later result page failed: "+stageErr.message)
			break
		}
		skipped, err := view.take(ctx, result, fileID)
		if err != nil {
			return nil, err
		}
		if skipped {
			missing = append(missing, "a result block could not be used")
		}
		if status := codexVideoMetadata(result, "audio_status"); status.Exists() {
			audioStatus = status.String()
		}
		if has := codexVideoMetadata(result, "has_audio"); has.Exists() {
			hasAudio = has
		}
		next := codexVideoMetadata(result, "next_cursor")
		if !next.Exists() || next.String() == "" {
			break
		}
		if int64(view.pages) >= r.settings.MaxResultPages || view.bytes >= codexVideoMaxResultBytes || seen[next.Raw] {
			missing = append(missing, fmt.Sprintf("the frames have more pages than the current limit of %d allows; request a shorter range or a lower fps", r.settings.MaxResultPages))
			break
		}
		seen[next.Raw] = true
		arguments["cursor"] = json.RawMessage(strings.Clone(next.Raw))
	}
	if plan.audio && view.audio == 0 {
		switch {
		case hasAudio.Type == gjson.False:
			notes = append(notes, "This video has no soundtrack.")
		case audioStatus == "pending" || hasAudio.Bool() || len(missing) > 0:
			reason, err := r.recoverAudio(ctx, fileID, arguments, view)
			if err != nil {
				return nil, err
			}
			if reason != "" {
				missing = append(missing, "the audio could not be retrieved ("+reason+"); call video_view again with modalities [\"audio\"] if it is needed")
			}
		default:
			notes = append(notes, "No audio was returned for this range.")
		}
	}
	if len(view.parts) == 0 {
		return nil, &codexVideoError{message: "the video tool returned nothing"}
	}
	if view.pages > 1 {
		notes = append(notes, fmt.Sprintf("The %d result pages above were fetched automatically; next_cursor and audio_status values need no action.", view.pages))
	}
	if len(missing) > 0 {
		view.incomplete = true
		notes = append(notes, "This result is incomplete: "+strings.Join(missing, "; ")+".")
	}
	if len(notes) > 0 {
		view.parts = append(view.parts, codexVideoPart{Type: "input_text", Text: strings.Join(notes, " ")})
	}
	return view, nil
}

// recoverAudio 对同一范围只请求声音。工具层面的失败以 reason 返回，由调用方告知模型。
func (r *codexVideoRemote) recoverAudio(ctx context.Context, fileID string, arguments map[string]any, view *codexVideoView) (reason string, err error) {
	result, err := r.callTool(ctx, fileID, map[string]any{
		"source_ref": arguments["source_ref"], "start": arguments["start"], "end": arguments["end"], "modalities": []string{"audio"},
	})
	var stageErr *codexVideoError
	if errors.As(err, &stageErr) {
		return stageErr.message, nil
	}
	if err != nil {
		return "", err
	}
	if _, err := view.take(ctx, result, fileID); err != nil {
		return "", err
	}
	if view.audio == 0 {
		return "the video tool returned none", nil
	}
	return "", nil
}

// arguments 按托管工具公布的 schema 生成调用参数。schema 没有给出的约束不做假设；与请求不同之处写入 notes。
func (r *codexVideoRemote) arguments(fileID string, plan codexVideoPlan) (map[string]any, []string, error) {
	arguments := map[string]any{"source_ref": "sediment://" + fileID, "start": plan.start, "end": plan.end}
	notes := slices.Clone(plan.notes)
	supported := func(name string) bool { return !r.properties.IsObject() || r.properties.Get(name).Exists() }
	unsupported := func(name string) {
		notes = append(notes, "The video tool does not support "+name+" for this account, so it was not applied.")
	}

	var modalities []string
	allowed := map[string]bool{}
	for _, value := range r.properties.Get("modalities.items.enum").Array() {
		allowed[value.String()] = true
	}
	for _, modality := range []struct {
		name   string
		wanted bool
	}{{"frames", plan.frames}, {"audio", plan.audio}} {
		if modality.wanted && (len(allowed) == 0 || allowed[modality.name]) {
			modalities = append(modalities, modality.name)
		} else if modality.wanted {
			unsupported(modality.name)
		}
	}
	if len(modalities) == 0 {
		return nil, nil, &codexVideoError{message: "the video tool does not support the requested modalities"}
	}
	if supported("modalities") {
		arguments["modalities"] = modalities
	} else {
		unsupported("modalities")
	}
	if !plan.frames {
		return arguments, notes, nil
	}
	for _, option := range []struct {
		name  string
		value float64
	}{{"fps", plan.fps}, {"resolution", float64(plan.resolution)}} {
		if !supported(option.name) {
			unsupported(option.name)
			continue
		}
		raw, value := fitCodexVideoOption(r.properties.Get(option.name), option.value)
		if value != option.value {
			notes = append(notes, fmt.Sprintf("The video tool does not accept %s %g; %g was used.", option.name, option.value, value))
		}
		arguments[option.name] = raw
	}
	return arguments, notes, nil
}

// fitCodexVideoOption 把数值调整到 schema 允许的范围。枚举取不超过请求值的最大项，没有则取最小项；
// 枚举项可以是数字，也可以是 "360p" 这样的字符串，按原样发送。
func fitCodexVideoOption(schema gjson.Result, value float64) (any, float64) {
	branches := []gjson.Result{schema}
	branches = append(branches, schema.Get("anyOf").Array()...)
	branches = append(branches, schema.Get("oneOf").Array()...)
	for _, branch := range branches {
		var best gjson.Result
		bestValue := 0.0
		for _, item := range branch.Get("enum").Array() {
			number, err := strconv.ParseFloat(strings.TrimRight(item.String(), "pP"), 64)
			if err != nil {
				continue
			}
			better := number > bestValue && number <= value || bestValue > value && number < bestValue
			if !best.Exists() || better {
				best, bestValue = item, number
			}
		}
		if best.Exists() {
			return json.RawMessage(best.Raw), bestValue
		}
	}
	for _, branch := range branches {
		if highest := branch.Get("maximum"); highest.Type == gjson.Number && value > highest.Float() {
			value = highest.Float()
		}
		if lowest := branch.Get("minimum"); lowest.Type == gjson.Number && value < lowest.Float() {
			value = lowest.Float()
		}
	}
	return value, value
}

// codexVideoWAVSeconds 由 WAV 头估算声音时长，仅用于度量；不是标准 PCM WAV 时返回 0。
func codexVideoWAVSeconds(data string) float64 {
	head, err := base64.StdEncoding.DecodeString(data[:min(len(data)/4*4, 60)])
	if err != nil || len(head) < 44 || string(head[:4]) != "RIFF" {
		return 0
	}
	rate := binary.LittleEndian.Uint32(head[28:32])
	if rate == 0 {
		return 0
	}
	return float64(len(data)/4*3-44) / float64(rate)
}

// codexVideoMetadata 读取分页信息（next_cursor、audio_status、has_audio）。实测它们在一个 JSON 文本块中；
// 也接受 structuredContent 与顶层字段。null 视为没有。
func codexVideoMetadata(result gjson.Result, name string) gjson.Result {
	candidates := []gjson.Result{result, result.Get("structuredContent")}
	for _, block := range result.Get("content").Array() {
		if text := block.Get("text").String(); block.Get("type").String() == "text" && strings.Contains(text, name) && gjson.Valid(text) {
			candidates = append(candidates, gjson.Parse(text))
		}
	}
	for _, candidate := range candidates {
		if value := candidate.Get(name); value.Exists() && value.Type != gjson.Null {
			return value
		}
	}
	return gjson.Result{}
}
