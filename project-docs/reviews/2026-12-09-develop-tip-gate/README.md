# 2026-12-09 develop 顶端 full 门禁

> 目的：给 develop 顶端留一份本机合并门禁的实测记录。CI 实测停摆，PR 级门禁只覆盖各自分支，
> #23 合并后的 develop 顶端此前没有单独的门禁记录。

## 对象

| 项 | 值 |
|---|---|
| 分支 / HEAD | `develop` @ `9b2ae8cf6`（#23 的合并提交 `5cf123a93` 加两个文档提交） |
| 与线上的关系 | 线上 `https://sub2.lansn.icu/` 运行 `0.2.17-fork.5cf123a93`（2026-12-09 实测）。`git diff --stat 5cf123a93 9b2ae8cf6` 只有 `project-docs/00-overview.md` 与 `project-docs/04-git-workflow.md`，所以本次门禁覆盖的代码就是线上代码 |
| 命令 | `pwsh -NoProfile -File tools/pre-push-check.ps1 -Mode full` |
| 时间 | 2026-12-09 01:05:09 → 01:28:26（+08:00），约 23 分钟 |
| 退出码 | **0**（13 项 PASS、1 项 WARN、0 项 FAIL） |

完整输出见 `pre-push-check-full.log`。
脚本只在步骤失败时打印该步骤输出的最后 8 行，所以这份日志里**没有用例通过数/总数**。

## 各项结果

| 步骤 | 结果 |
|---|---|
| whitespace: git diff --check | PASS |
| whitespace: git diff --cached --check | PASS |
| secrets: 敏感文件名扫描 | PASS |
| status: 00-overview §7 与远端一致 | PASS |
| backend: go version | PASS |
| backend: go.mod 与工具链一致 | PASS |
| backend: gofmt | PASS（本次改动不含 `.go` 文件） |
| backend: go build | PASS |
| backend: go test -tags=unit ./... | **WARN**（退出码 1，见下节） |
| frontend: vue-tsc -b | PASS |
| frontend: check:i18n | PASS |
| frontend: vitest run | PASS |
| frontend: vite build | PASS |
| frontend: e2e（默认跳过） | PASS（没有运行；需要时加 `-RunE2E`） |

## 唯一的 WARN：3 条 `TestPgDumper*`

`backend: go test -tags=unit ./...` 退出码为 1。
门禁脚本只在「输出里所有失败的用例都属于已知环境清单」时才把这一步降级为 WARN，清单就是
`internal/repository` 的 3 条 `TestPgDumper*`（`tools/pre-push-check.ps1` 的 `knownBackendEnv`）。
为核实这个判定，单独重跑了这 3 条：

```powershell
go test -tags=unit -run TestPgDumper ./internal/repository/
```

- 失败的恰好是这 3 条（`backup_pg_dumper_test.go:61` / `:109` / `:125`），每条下面都是同一个错误。输出摘录：

  ```text
  --- FAIL: TestPgDumperHoldsMigrationLockThroughReaderClose (0.01s)
  --- FAIL: TestPgDumperReleasesMigrationLockWhenProcessFails (0.01s)
  --- FAIL: TestPgDumperReportsUnlockFailureAndDiscardsConnection (0.01s)
  start pg_dump: exec: "sh": executable file not found in %PATH%
  FAIL    github.com/Wei-Shaw/sub2api/internal/repository    3.543s
  ```

  原始输出没有归档：Go 测试输出的行首缩进是「空格 + 制表符」，`git diff --check` 会报 `space before tab in indent`，所以只摘录关键行。
- 原因：这些用例通过 `sh` 启动假的 `pg_dump`，而本机 PATH 上没有 `sh`
- 属于本机环境限制；`04-git-workflow.md` §9 已把它记为已知环境问题，并注明 CI 的 Linux 环境不受影响

## 这次没有覆盖的

- 集成测试 `go test -tags=integration ./...`（需要 PostgreSQL 与 Redis）
- 前端浏览器 e2e（门禁脚本默认跳过）
- CI 的另外三个作业：golangci-lint、govulncheck、pnpm audit（本机门禁脚本不含）
- 线上服务端配置与 `08-runbook.md` §8 的限流绕过自检
