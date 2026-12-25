# WebSocket 续链工具输出保真验证

基线：AnBooting/sub2api develop b785c0975。改动限于 OAuth 账号的 Responses WebSocket 后续轮次。仅推送功能分支；合并和部署是独立操作。

## 原则

真实的工具输出要么送达上游，要么以 1013 关闭并要求客户端重发。网关按连接记录上游发出过的 call_id（只存 ID，不存内容），据此区分真实输出与无主输出，后者仍丢弃。API Key 账号行为不变。

## 第一轮独立评审

评审者未参与实现，在独立副本中对比 b785c0975 与 1497eba24，对 OAuth / API Key、原生 / bridge 各跑 9 种序列。

| 意见 | 处理 |
|---|---|
| 原生：上一轮返回 previous_response_not_found 后重发增量，输出仍被删除（中） | 成立。另存最后一次成功应答为止的历史，据此重放；历史不完整时返回 1013 |
| 透传模式有同类缺陷（中） | 成立。回填最后一个响应 ID，没有可用 ID 时返回 1013 |
| bridge：并行调用分两轮回答时丢第二个输出（低） | 成立。未回答的调用不发往上游，但保留在历史里 |
| 原生：混合输入不回填，丢失有效输出（低） | 成立，已修 |
| bridge 历史丢失时，自包含请求夹带孤儿由成功变为 1013（低，首个提交引入的回归） | 成立，已恢复 |
| `allow_store_recovery` 且 `store:true` 时不回填（低，非默认配置，基线相同） | 现在按同一规则处理：能回填则回填，否则 1013 |
| 缺少 historyLost 条件的测试（低） | 已补 |

评审过程中，第一版透传探针配置有误，用假 token 向 chatgpt.com 和 api.openai.com 发起过 WebSocket 握手（4 次超时、4 次 401），没有发送请求内容或真实凭据，随后改为离线拨号器重跑。

## 检查结果

- `go test -tags=unit ./internal/service ./internal/handler` 整包通过（299 秒 / 133 秒），`go build ./cmd/server` → 0。
- 变异验证 14 项均被测试抓到。
- 相关用例 `-race` 无竞态报告。`TestOpenAIWSHTTPBridgeSharedItemsCountedOnceForLargeFrame` 在 `-race` 下因 30 秒时限失败，b785c0975 上同样失败；不开 `-race` 时两边均通过，耗时相同。

## 未覆盖

- 链路接自本连接没见过的响应，而本轮又自带工具调用时，未知输出仍按无主丢弃，因为无法判断真假。
- bridge 的并行调用只答了一半时发生账号切换，未回答的调用不会带到新会话；剩下的输出单独发送会返回 1013，和用户消息一起发送则会被丢弃（读代码得出，没有测试）。
- 没有用真实 OAuth 账号验证 WebSocket，也没有 Codex 的 WebSocket 录制。
- 本机没有 pwsh 和 golangci-lint；lint 与集成测试以 PR 的 CI 为准。
