# Kimi K3.2 Flash 自动取价与请求锁价复核

基于 `develop` 的 `ff45e3147`。验证范围为本地解析、预检、费用计算和管理员界面。未使用生产账号，未验证供应商是否开放推理。

## 复现与结果

| 场景 | 观察 |
|---|---|
| 默认人民币主源和补充源 | 2026-12-28 的两份快照分别解析出 42 和 45 个条目，均缺少可计费的 `kimi-k3.2-flash`。增加[核验价](https://platform.kimi.com/docs/pricing/chat)后，100 输入、25 输出、1 倍的费用为 0.0004 元。 |
| `kimi-custom-flash` 映射到 `kimi-k3.2-flash` | 原版锁价后仍要求别名有价。修复后按映射目标计费，1000 输入、100 输出、500 缓存读、1.5 倍合计 0.00423 元。若切回按请求名计费，缺价别名仍被拒绝。 |
| 规则优先级与缺价 | 分组自动规则和通配符保持优先。未知目标、缺价的上游候选、不完整的手工人民币规则及无法补齐通用缓存写价的美元规则仍会被拒绝。 |
| 管理端 | 逐模型探测区分美元缓存价缺失与显式零价。人民币参考价和 1 小时写价均不能补齐通用美元写价。 |

## 可重复验证

在 `backend/` 运行 `go test -tags=unit ./internal/service -run 'TestVerifiedNativeCNY|TestNativeTokenPreflightUsesFrozenBillingModel|TestNativeDefaultReportsIndependentUSDCachePresence'`。在 `frontend/` 运行 `pnpm exec vitest run src/components/admin/pricing/__tests__/pricingAudit.spec.ts`。

上述测试均通过。保留测试并分别回退核验价、原生预检及美元缓存字段判定后，对应用例均能捕获错误。另用两份价格源快照回放 17 种配置，结果符合预期。首次全量测试发现 5 个本地预热用例提前触发了预检，将改动限定到原生人民币相关的 Token 请求后，原有预热用例全部通过。
