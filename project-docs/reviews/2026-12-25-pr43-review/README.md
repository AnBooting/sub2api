# 透传账号 Chat 锁价入账验证

基线：AnBooting/sub2api develop b785c0975，评审对象 bc2611e39。仅推送功能分支；合并和部署是独立操作。

## 独立评审结论

评审者未参与实现，在独立副本中用自写测试对照两个版本。结论：可以合并，没有阻塞问题。

- OpenAI Chat 共 120 组：OAuth、API Key（Responses 与 raw Chat 上游）× 4 种计费来源 × 按 token / 按次 × 普通、后缀改名、账号映射、渠道映射、两种映射叠加。旧版 56 组在透传开与关时结果不同，都是漏账；新版 0 组不同，实发模型、用量行数和费用一致。关闭透传的结果两版相同。
- 其中 raw Chat + response_model 的 10 组两版都是 0 行，因为模拟上游返回了未定价的模型名，只能说明行为没有变化。
- 共享网关 48 组：差异只有 12 组由 0 行变为 1 行，没有重复入账；Responses 无变化。
- PR 的 handler 测试放到旧版会失败，新版通过。

## 意见与处理

| 意见 | 处理 |
|---|---|
| 共享网关 Messages 仍有两种漏账，合并前后相同 | 成立，不在本 PR 修复，已更正 PR 描述，见下 |
| 渠道按上游模型计费且目标模型缺价时，由 200 变为 503 | 符合“缺价不得放行”，PR 已写明；账号残留的模型映射也要检查 |
| Messages、refreeze、共享 Responses 三处标记改反后，相关测试不失败 | 成立，属测试缺口，待补端到端用例 |

## 仍存在的漏账

场景：Anthropic ClaudeCodeOnly 分组降级到 composite 分组，选中 OpenAI API Key 账号，走共享网关 Messages。

- 请求 `gpt-5.2-high`：转发先去掉强度后缀，实发 `gpt-5.2`，冻结没有这一步，用量 0 行。与是否开启透传无关。
- composite 账号池、开启透传、无 `model_mapping`，请求 `claude-sonnet-4-5`：按分组调度映射实发 `gpt-5.3-codex`，冻结时没有传入该映射，用量 0 行。

## 未验证

HA 与 refreeze 端到端，Grok / Gemini / DeepSeek 实跑，真实上游，`tools/pre-push-check.ps1`（本机没有 pwsh）。
