# 工具返回音频保真验证

基线：AnBooting/sub2api develop b785c0975。改动限于 OpenAI API Key 账号的客户端工具降级及相关测试。仅推送功能分支；合并和部署是独立操作。

## 根因

`isResponsesToolOutputContent` 的白名单只有 `input_text`、`input_image`、`input_file`。`custom_tool_call_output` 降级为 `function_call_output` 时，数组里只要有一段 `input_audio`，`normalizeClientToolOutput` 就把整个数组（包括图片）编码成字符串。upstream/main 7c874acaf 有同样的白名单。

受影响的两个入口都只涉及 OpenAI API Key 账号：

- HTTP：账号开启透传，请求带顶层 `tools`，历史里有 `custom_tool_call_output`。
- WebSocket HTTP bridge：不要求开启透传；本轮声明 `tools`，或沿用前面轮次的工具映射。

不带顶层 `tools` 的 Codex CLI 0.180.0 HTTP 会话不进入降级，两段录制会话在 OAuth 和 API Key 账号上修复前后都保持结构化。

## 真实上游对照

2026-12-25 用官方 API Key 直连 `api.openai.com`，模型 `gpt-6.3-astra`，同一段 194,614 字节的合成 WAV。请求没有经过网关，只用来确认两种请求形状在上游的结果。

| 请求形状 | 输入 tokens | 转录 | 请求 ID |
|---|---|---|---|
| 用户消息 `input_audio` | 125 | 正确 | `req_1809df11d06149339eef0fa4e6b2aeeb` |
| `custom_tool_call_output` 数组 | 196 | 正确 | `req_5ea7cbd6d49d4da297125f0824f27234` |
| `function_call_output` 数组（修复后） | 192 | 正确 | `req_95c3d1c8b2404008ba8e9ddda9a8023e` |
| `function_call_output` 字符串（修复前） | 143,992 | 回答 INAUDIBLE | `req_9a2703fd4ddc494c83a09c03f3020392` |

OpenAI OpenAPI 规范（openai/openai-openapi@62d7cac5）中，两种工具输出引用同一个内容联合类型，均允许 `input_audio`。

## 独立评审

评审者未参与实现，在独立副本中对比 b785c0975 与 2926de055。

| 意见 | 处理 |
|---|---|
| WebSocket HTTP bridge 走继承映射入口，音频仍被字符串化（中） | 成立。先补失败用例，本轮声明 `tools` 与沿用映射两种情况均失败；给该入口增加选项后通过 |
| PR 描述的触发条件和未覆盖范围不准确（低） | 成立，已改写 |
| “其他平台不变”只有 DeepSeek 有测试保护（低） | 成立。增加默认选项、`file_id` 音频、混入未知类型和 Grok bridge 用例 |
| 缺少字段的 `input_audio` 现在原样透传（提示） | 保持现状，与 `input_image`、`input_file` 只看类型的做法一致，由上游明确报错 |

## 变异验证

- 关闭 HTTP 透传的选项：`TestOpenAIPassthroughAPIKeyPreservesToolOutputAudio` 失败。
- 对 DeepSeek 打开选项：`TestDeepSeekResponsesKeepsToolOutputAudioStringified` 失败。
- 修复 bridge 之前：`TestOpenAIWSHTTPBridgeToolOutputAudioByPlatform` 的两个 OpenAI 子用例失败。
- 对 Grok bridge 打开选项：测试不失败。Grok 输入清理在降级之前已把工具输出转成字符串，平台判断是第二层保护，这一点没有独立的失败用例。

## 未覆盖

- 没有经过网关的真实上游端到端请求。
- DeepSeek、Grok 和 Responses 转 Chat 仍会把工具音频写成文本；Responses 转 Anthropic 会丢弃或字符串化音频。这些目标协议不接受该内容，需要另行决定占位或报错。
- 本机没有 pwsh 和 golangci-lint，未运行 `tools/pre-push-check.ps1`；lint 与集成测试以 PR 的 CI 为准。
