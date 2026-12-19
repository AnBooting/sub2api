# CI 修复记录：develop 首次 CI 运行失败（2026-12-19）

## 背景

- 失败 run：[50498631804](https://github.com/AnBooting/sub2api/actions/runs/50498631804)，分支 `develop`，head `73fb63dc7`，事件 `workflow_dispatch`。
- 失败作业：`golangci-lint`、`test`；通过作业：`shell`、`stats-postgres`、`frontend`、`release-helpers`。
- 背景：Actions 自 2026-10-22 起停摆（见 `AGENTS.md`），这批测试在停摆期间从未在 CI 执行；PR #32 恢复 `workflow_dispatch` 后第一次运行把积压问题全部暴露。

## 根因与修复

| # | 现象（CI 证据） | 根因 | 修复 |
|---|---|---|---|
| 1 | `golangci-lint` typecheck：`internal/service/openai_account_scheduler_upstream_cost_test.go:880:16: undefined: newGatewayRecordUsageServiceForTest`（该作业唯一 issue）；`test` 作业 `internal/handler`、`internal/service` 整包 `[build failed]` | 这些测试文件使用了 unit-tagged 文件里定义的辅助函数，却没有 `//go:build unit`；`make test-integration`（`-tags=integration`）与 golangci-lint 的默认标签构建都会排除辅助函数所在文件 | 按 `AGENTS.md`「测试文件的 build tag」约定为 48 个文件补 `//go:build unit`（纯机械变更，每文件 +2 行；这些文件原本无标签 = 两种模式都编译，补标签只是把它们移出 integration 构建，unit 覆盖不变） |
| 2 | `TestUsageLogRepoSuite/TestDashboardAggregationConsistency`、`TestUsageLogRepoSuite/TestDashboardStats_TodayTotalsAndPerformance`：`cannot aggregate usage statistics without a database transaction` | `AggregateRange` 在 2026-10-29 的重写（`f9d8bc855`）后只接受 `*sql.DB`；而这两个用例自 2026-01-11 引入该功能起就以 ent 事务 `s.tx` 调用，旧实现允许直接复用调用方执行器 | `AggregateRange` 复用调用方事务：`*sql.DB` 自建事务并由本方法提交/回滚，`*sql.Tx` / `ent.Tx` 直接复用（提交回滚由调用方负责），其它执行器（如 `ent.Client`）仍报错。4 个聚合辅助函数参数由 `*sql.Tx` 放宽为 `sqlExecutor`，2 处 `QueryRowContext` 改用 `scanSingleRow`（该函数注释即写明为兼容 `ent.Tx` 而设计） |
| 3 | `TestUsageLogRepoSuite/TestDashboardStatsWithRange_Fallback`：`TotalRequests` 期望 2 实得 4 | 该用例断言全局窗口内的绝对计数，而同包更早的用例（`usage_billing_*` 等）会向 `usage_logs` 提交不回滚的近期记录 | 用例先在被测事务内清空统计窗口（`DELETE FROM usage_logs WHERE created_at >= $1 AND created_at < $2`），再写入自身数据；事务结束回滚，数据库内容不变。生产查询本身正确 |
| 4 | `TestAuthRegisterRateLimitThresholdHitReturns429`：第 6 次请求期望 429 实得 400 | 用例请求体是 `{}`；`middleware.AccountKeyFromJSONBodyField` 对缺失 email 直接 `Abort 400`（响应已写出），限流中间件在 `rateLimitDimensions` 之前就返回，IP 维度从未计数 | 请求体改为 `{"email":"a@example.com"}`（只给 email 不给 password：绑定校验先失败 → 业务校验 400），第 6 次由 IP 阈值（5）返回 429。**生产中间件未改动** |

## 本地验证（命令 → 退出码）

环境：`GOTOOLCHAIN=auto`（go1.27.5，模块缓存已存在），`GOPROXY=https://goproxy.cn,direct`，工作树 `F:\sub2-cifix`（分支 `fix/ci-develop-green`，基于 `origin/develop` 73fb63dc7）。

| 命令 | 结果 |
|---|---|
| `go build -o bin/server.exe ./cmd/server` | exit 0 |
| `go vet ./...`（默认标签，等价 golangci-lint 的 typecheck 面） | exit 0 |
| `go test -tags=integration -run=^$ -gcflags=all=-e ./...` | exit 0（修复前：`internal/handler`、`internal/service` 整包 build failed） |
| `go test -p 1 -tags=unit ./...` | 见「单元测试结果」一节 |
| `git diff --check` / `gofmt -l <改动文件>` | 无输出（干净） |
| 本地 miniredis 复现（第 4 项） | 修复前：6 次 `{}` 请求全部 400；修复后：前 5 次 400（绑定校验）、第 6 次 429 |

### 单元测试结果

`go test -p 1 -tags=unit ./...` → **exit 1**，但失败只有 2 个包，且都与本 diff 无关：

| 失败包 | 失败用例 | 判定 |
|---|---|---|
| `internal/pkg/sysutil` | `TestCgroupMemoryLimit/cgroup_path_cannot_escape_the_mount` | 本机 Windows 无法创建符号链接（`symlink ... A required privilege is not held by the client`），该测试没有 `GOOS` 跳过；已在**未改动的 `origin/develop` 干净工作树**上复跑，同样失败（`base-sysutil-exit=1`）→ 既有环境失败，与本 diff 无关。本 diff 未触碰 `internal/pkg/**` |
| `internal/repository` | `TestPgDumperHoldsMigrationLockThroughReaderClose`、`TestPgDumperReleasesMigrationLockWhenProcessFails`、`TestPgDumperReportsUnlockFailureAndDiscardsConnection` | `tools/pre-push-check.ps1` 自己列为「已知环境失败：本机没有 sh」 |

其余包全部 `ok`，其中关键的两个大包：`internal/handler` 160.7s、`internal/service` **373.8s** —— 即补 48 个 `//go:build unit` 之后，unit 模式仍然全绿。

## 未执行 / 环境限制（不得视为通过）

- `pwsh -File tools/pre-push-check.ps1 -Mode full` **本机无法执行**：脚本内部固定 `GOTOOLCHAIN=local`，而本机 Go 为 1.27.3（`F:\tools\go1.27.3`，User GOROOT/PATH），`backend/go.mod` 要求 1.27.5。上面各项用 `GOTOOLCHAIN=auto` 手工等价执行；要恢复门禁脚本需把本机 Go 升到 1.27.5 并同步 User GOROOT/PATH。
- `internal/repository`、`internal/server/routes` 的 testcontainers 集成用例本机无 Docker，无法本地执行，最终以 CI（ubuntu-latest + Docker）判定。
- 前端未改动；`frontend` 作业在本次失败 run 中已通过，本 PR 会再次触发。
