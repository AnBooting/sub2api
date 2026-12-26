package service

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// 本文件在入口处把历史中由本网关生成的 exec 调用还原成 video_view 调用，并取走其中的视频。
//
// 还原后的输出先是一段说明文字，只有 ChatGPT OAuth 转发路径（openai_codex_video_forward.go）会把它
// 换成真正的结果。因此内容审核、计费预估、日志，以及不支持本功能的平台都不会接触脚本或视频，
// 功能关闭时同样如此。

const (
	codexVideoHistoryKey = "openai_codex_video_history"

	codexVideoUnavailableOutput = "video_view result is not available for this request; the video was not forwarded."
	codexVideoFailedPrefix      = "video_view failed: "
	// codexVideoDefaultNamespace 是 Codex 声明 exec 的命名空间，仅在请求没有声明 exec 时使用。
	codexVideoDefaultNamespace = "functions"
	codexVideoMaxReasonRunes   = 300

	// 无法读取或上传时附上可行的做法，由模型或用户选择。
	codexVideoOptions = ". Options: trim or split the file locally if ffmpeg is available (stream copy keeps the original quality) " +
		"and call video_view on the part, or work on the file locally"
)

var codexVideoDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// codexVideoCall 是历史中一次等待还原的 video_view 调用。file 为空时 digest 来自客户端，不可信；
// 有 file 时 digest 与 duration 由网关计算。
type codexVideoCall struct {
	callID    string
	arguments string
	direct    bool            // 脚本可以直传
	first     *codexVideoCall // 同一响应中先读取同一路径的直传调用；本调用只回传摘要，文件由它上传
	failure   string          // 脚本报告的失败原因
	file      *codexVideoFile
	damaged   bool
	digest    string
	duration  float64
}

type codexVideoHistory struct {
	calls     map[string]*codexVideoCall
	bodyBytes int64    // 原请求体大小；calls 中的文件引用着整个请求体
	rejected  []string // 本次请求新报告的拒绝，值为起作用的参数名
	counted   bool     // rejected 已计入负载数据
}

// RestoreCodexVideoHistory 还原请求体中的 video_view 历史，并把视频留给后续转发使用。请求中没有
// 本网关生成的内容时原样返回同一份 body。所有接收 Responses 请求体的入口都必须在读取 body 后立即调用。
func RestoreCodexVideoHistory(c *gin.Context, body []byte) []byte {
	restored, history := restoreCodexVideoHistory(body)
	if c != nil && history != nil {
		c.Set(codexVideoHistoryKey, history)
	}
	return restored
}

func codexVideoHistoryFromContext(c *gin.Context) *codexVideoHistory {
	value, _ := c.Get(codexVideoHistoryKey)
	history, _ := value.(*codexVideoHistory)
	return history
}

func restoreCodexVideoHistory(body []byte) ([]byte, *codexVideoHistory) {
	if !bytes.Contains(body, []byte(codexVideoMarker)) && !bytes.Contains(body, []byte(codexVideoWAVSignature)) {
		return body, nil
	}
	if !gjson.ValidBytes(body) {
		return body, nil // 非法 JSON 由各入口自行拒绝
	}
	root := parseRawJSONView(body)
	input := root.Get("input")
	if !input.IsArray() {
		return body, nil
	}
	namespace := codexVideoDefaultNamespace
	if location, ok := findCodexExecTool(root); ok {
		namespace = location.namespace
	}

	marked := make(map[string]*codexVideoCall)
	senders := make(map[string]*codexVideoCall) // 路径 -> 最近一个负责上传它的直传调用
	history := &codexVideoHistory{calls: make(map[string]*codexVideoCall), bodyBytes: int64(len(body))}
	items := make([]string, 0, 64)
	changed := false
	replace := func(item map[string]any) {
		raw, err := marshalOpenAIUpstreamJSON(item)
		if err != nil { // 只含字符串，不会发生；即便发生也不能放行原内容
			raw = []byte(`{"type":"message","role":"developer","content":[]}`)
		}
		items = append(items, string(raw))
		changed = true
	}
	input.ForEach(func(_, item gjson.Result) bool {
		if !strings.HasSuffix(item.Get("type").String(), "_output") {
			history.rejected = nil // 只统计末尾连续的输出，即本次请求新带来的结果
		}
		callID := item.Get("call_id").String()
		switch item.Get("type").String() {
		case "custom_tool_call":
			if item.Get("name").String() != "exec" {
				break
			}
			header, isMarked, valid := parseCodexVideoScriptHeader(item.Get("input").String(), callID)
			if !isMarked {
				break
			}
			if !valid {
				marked[callID] = nil
				call := map[string]any{
					"type": "custom_tool_call", "call_id": callID, "name": "exec", "input": "// unreadable video_view record",
				}
				if ns := item.Get("namespace"); ns.Type == gjson.String {
					call["namespace"] = ns.String()
				}
				replace(call)
				return true
			}
			script := item.Get("input").String()
			current := &codexVideoCall{
				callID: strings.Clone(callID), arguments: header.Arguments, direct: strings.Contains(script, CodexVideoUploadPath),
			}
			if path, err := codexVideoPath(header.Arguments); err == nil && current.direct {
				if strings.Contains(script, codexVideoDuplicateLine) {
					current.first = senders[path]
				} else {
					senders[path] = current
				}
			}
			marked[callID] = current
			call := map[string]any{
				"type": "function_call", "call_id": callID, "name": codexVideoToolName, "arguments": header.Arguments,
			}
			if namespace != "" {
				call["namespace"] = namespace
			}
			replace(call)
			return true
		case "custom_tool_call_output", "function_call_output":
			call, isMarked := marked[callID]
			if !isMarked {
				if scrubbed, ok := scrubCodexVideoOutput(item); ok {
					items = append(items, scrubbed)
					changed = true
					return true
				}
				break
			}
			if call == nil {
				replace(map[string]any{
					"type": "custom_tool_call_output", "call_id": callID, "output": codexVideoUnavailableOutput,
				})
				return true
			}
			output := codexVideoUnavailableOutput
			result := parseCodexVideoOutput(item.Get("output"))
			if call.direct && strings.HasPrefix(item.Get("output").String(), codexVideoAbortedOutput) {
				result = codexVideoOutput{reason: codexVideoAbortedReason, limit: codexVideoApprovalLimit}
			}
			if result.reason == "" {
				call.file, call.digest = result.file, result.digest
				history.calls[call.callID] = call
			} else {
				call.failure = result.reason
				output = codexVideoFailedPrefix + result.reason
			}
			if result.limit != "" {
				history.rejected = append(history.rejected, result.limit)
			}
			replace(map[string]any{"type": "function_call_output", "call_id": callID, "output": output})
			return true
		}
		items = append(items, item.Raw)
		return true
	})
	if !changed {
		return body, nil
	}
	return replaceOpenAIRawInput(body, input, items), history
}

// codexVideoOutput 是对脚本输出的解析结果：视频内容、摘要或失败原因，三者恰有其一。
type codexVideoOutput struct {
	file   *codexVideoFile
	digest string
	reason string
	limit  string // 脚本自行拒绝时起作用的参数名
}

func parseCodexVideoOutput(output gjson.Result) codexVideoOutput {
	texts := make([]string, 0, 4)
	if output.Type == gjson.String {
		texts = append(texts, output.String())
	}
	damaged := false
	var file *codexVideoFile
	if output.IsArray() {
		output.ForEach(func(_, part gjson.Result) bool {
			switch part.Get("type").String() {
			case "input_audio":
				parsed, ok := parseCodexVideoFile(part.Get("audio_url").String())
				if ok {
					file = parsed
					return false
				}
				damaged = true
			case "input_text":
				texts = append(texts, part.Get("text").String())
			}
			return true
		})
	}
	if file != nil {
		if reason := file.rejection(); reason != "" {
			return codexVideoOutput{reason: reason}
		}
		return codexVideoOutput{file: file}
	}
	for _, text := range texts {
		at := strings.Index(text, `{"video_view_`)
		if at < 0 {
			continue
		}
		var record struct {
			Error  string `json:"video_view_error"`
			Limit  string `json:"limit"`
			Digest string `json:"video_view_sha256"`
		}
		if json.NewDecoder(strings.NewReader(text[at:])).Decode(&record) != nil {
			continue
		}
		if codexVideoDigestPattern.MatchString(record.Digest) {
			return codexVideoOutput{digest: record.Digest}
		}
		if record.Error != "" {
			result := codexVideoOutput{reason: codexVideoReason(record.Error)}
			switch record.Limit {
			case "inline_max_bytes", "direct_max_bytes":
				result.limit = record.Limit
				result.reason += codexVideoOptions
			case codexVideoApprovalLimit:
				result.limit = record.Limit
				result.reason += codexVideoNoRepeat + codexVideoOptions
			case codexVideoDirectFailed:
				result.reason += codexVideoOptions
			}
			return result
		}
	}
	if damaged {
		return codexVideoOutput{reason: "damaged transfer"}
	}
	return codexVideoOutput{reason: codexVideoReason("the file could not be read. "+strings.Join(texts, " ")) + codexVideoOptions}
}

// codexVideoReason 把客户端给出的文字压成一行短文本，且不带回脚本内容。
func codexVideoReason(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if strings.Contains(text, codexVideoMarker) || strings.Contains(text, codexVideoWAVDataURLPrefix) || text == "" {
		return "the file could not be read"
	}
	if runes := []rune(text); len(runes) > codexVideoMaxReasonRunes {
		text = string(runes[:codexVideoMaxReasonRunes])
	}
	return text
}

// scrubCodexVideoOutput 处理找不到对应调用的视频，例如脚本让出后由 wait 返回，或 WebSocket 增量
// 请求只带输出：把其中的视频换成说明文字，其余内容保留。
func scrubCodexVideoOutput(item gjson.Result) (string, bool) {
	output := item.Get("output")
	if !output.IsArray() || !strings.Contains(output.Raw, codexVideoWAVSignature) {
		return "", false
	}
	parts := make([]string, 0, 4)
	scrubbed := false
	output.ForEach(func(_, part gjson.Result) bool {
		if part.Get("type").String() == "input_audio" {
			if _, ok := parseCodexVideoFile(part.Get("audio_url").String()); ok {
				parts = append(parts, `{"type":"input_text","text":"`+codexVideoUnavailableOutput+`"}`)
				scrubbed = true
				return true
			}
		}
		parts = append(parts, part.Raw)
		return true
	})
	if !scrubbed {
		return "", false
	}
	raw, err := sjson.SetRaw(item.Raw, "output", "["+strings.Join(parts, ",")+"]")
	return raw, err == nil
}

// codexExecTool 是请求中 code-mode exec 工具的位置：container 为所在工具数组的 sjson 路径。
type codexExecTool struct {
	container string
	namespace string
	audio     bool // exec 是否提供 audio()
	taken     bool // 请求已声明同名工具
}

// findCodexExecTool 在 input[].additional_tools 与顶层 tools 中查找 exec。
func findCodexExecTool(root gjson.Result) (codexExecTool, bool) {
	var found codexExecTool
	ok, taken := false, false
	var scan func(tools gjson.Result, path, namespace string, insideNamespace bool)
	scan = func(tools gjson.Result, path, namespace string, insideNamespace bool) {
		if !tools.IsArray() {
			return
		}
		index := -1
		tools.ForEach(func(_, tool gjson.Result) bool {
			index++
			name := tool.Get("name").String()
			switch tool.Get("type").String() {
			case "namespace":
				if !insideNamespace {
					scan(tool.Get("tools"), path+"."+strconv.Itoa(index)+".tools", name, true)
				}
			case "custom":
				if name == "exec" && !ok {
					found = codexExecTool{
						container: path, namespace: strings.Clone(namespace),
						audio: strings.Contains(tool.Get("description").String(), "audio("),
					}
					ok = true
				}
			}
			taken = taken || name == codexVideoToolName
			return true
		})
	}
	index := -1
	root.Get("input").ForEach(func(_, item gjson.Result) bool {
		index++
		if item.Get("type").String() == "additional_tools" {
			scan(item.Get("tools"), "input."+strconv.Itoa(index)+".tools", "", false)
		} else if item.Get("type").String() == "tool_search_output" { // 按需载入的工具，只看是否同名
			taken = taken || declaresCodexVideoTool(item.Get("tools"))
		}
		return true
	})
	scan(root.Get("tools"), "tools", "", false)
	found.taken = taken
	return found, ok
}

// declaresCodexVideoTool 只看工具本身和一层 namespace。嵌套深度由客户端决定，不能逐层递归。
func declaresCodexVideoTool(tools gjson.Result) bool {
	found := false
	tools.ForEach(func(_, tool gjson.Result) bool {
		found = tool.Get("name").String() == codexVideoToolName
		if !found {
			tool.Get("tools").ForEach(func(_, nested gjson.Result) bool {
				found = nested.Get("name").String() == codexVideoToolName
				return !found
			})
		}
		return !found
	})
	return found
}
