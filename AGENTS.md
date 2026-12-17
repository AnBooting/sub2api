# 项目规则（Sub2API 二开）

> 本文件是**本仓库**的代理工作规则。上游仓库自带的 `AGENTS.md` 不存在；
> 本文件被上游 `.gitignore` 忽略，提交需 `git add -f AGENTS.md`。

## 项目身份

- 上游：`Wei-Shaw/sub2api`（LGPL-3.0），基线 **v0.2.15 / 3a6fd1c9**
- 本仓库：团队 fork（`origin`），二开集成分支 **`develop`**
- 目标：按 `project-docs/prd/` 的 PRD 实现功能，并做 Docker 生产部署
- 文档索引：`project-docs/`（需求与规格见 `project-docs/prd/`）

## 开工前检查（每个任务开始前逐项确认，结论写进任务描述）

1. **目标与验收**：要改变的可观察行为是什么？哪条命令、哪个退出码或哪份证据能证明它变了。
2. **授权边界**：这一轮允许哪些 Git 写操作、**谁合并**。默认只提交与推送；合并 PR、直推 `develop`、删远端分支、回退已合并提交都要单独授权。
3. **写域**：动哪些文件、在哪个分支或 worktree；共享状态（Git 索引、构建目录、浏览器端口）谁先谁后。
4. **证据落位**：日志、截图、JSON 从第一次落盘就写进 `project-docs/reviews/<日期>-pr<N>-review/`，不放仓库根。
5. **门禁**：本轮要跑的真实命令，默认 `pwsh -File tools/pre-push-check.ps1 -Mode full`。

## 绝对红线

1. **不在 `main` 分支提交**。`main` 是从 `develop` 快进的基线，保持等于线上正在运行的提交（`project-docs/04-git-workflow.md` §2）；上游镜像是 `upstream/main`，只用于 `git fetch upstream`。
2. **不整文件覆盖上游共享文件**。参考材料是参考，不是补丁；必须按行号摘录逐段提取所需片段。
3. **不提交凭据**：`.env`、`data/`、`postgres_data/`、`redis_data/`、任何 API Key、密码、SSH 信息。
4. **不使用任何非本机的 SSH 构建机**；构建与验证一律在本地完成。
5. **不迁移无关功能**：支付不在本期范围内。用户已明确授权 PR #28 的渠道监控与 PR #29 的画布、门户、主题及文档功能，按对应 PR 范围交付。
6. **缺价不得放行**：未定价模型必须在上游请求前拒绝，不得按零价或回落 GPT 兜底价。

## 真实命令（本机实测）

### 后端（Go 便携版）
```powershell
cd F:\sub2\backend
go build -o bin/server.exe ./cmd/server
go test -tags=unit ./...
go test -tags=integration ./...      # 需 PostgreSQL + Redis
go generate ./ent                    # 改 ent schema 后必须执行
```
Go 环境：`GOROOT=F:\tools\go1.27.3\go`，`GOPATH=F:\tools\gopath`，`GOTOOLCHAIN=local`（1.27.2 带标准库公告 GO-2026-6809，2026-10-21 升到 1.27.3；backend/go.mod 的 go 指令、三个 workflow 的版本断言、两个 Dockerfile 同步改）。
首次拉依赖需 `GOPROXY=https://goproxy.cn,direct`。

### 前端（**必须 pnpm 9**）
```powershell
cd F:\sub2\frontend
corepack pnpm@9 install --frozen-lockfile --registry=https://registry.npmmirror.com
corepack pnpm@9 run typecheck
corepack pnpm@9 run test:run
corepack pnpm@9 run build
```
⚠️ 全局 pnpm 是 11.x，与上游锁文件**不兼容**（`ERR_PNPM_LOCKFILE_CONFIG_MISMATCH`）。**永远用 `corepack pnpm@9`**（实测 `corepack pnpm@9 --version` → 9.15.9，可用）。

代理会话里若不希望每次走 corepack 解析，可直接调用已安装的二进制（等价且更快）：
```powershell
cd F:\sub2\frontend
.\node_modules\.bin\vue-tsc.cmd -b        # typecheck（等价 run typecheck）
node node_modules/vitest/vitest.mjs run     # 测试（等价 run test:run）
```
两者都必须退出码 0；不要因为绕过 corepack 就跳过验证。

### 网络
GitHub 需代理：`git -C F:\sub2 config --local http.proxy http://127.0.0.1:7877`（Clash 端口变化时同步改）。

### 远端与分支

- `origin` = 团队 fork（可推送）；`upstream` = 上游，**只读**。
  `upstream` 的 push URL 已设为哨兵值 `DISABLED-upstream-is-read-only`，误推会**立即失败**而不是推到上游。
  若需恢复默认行为：`git remote set-url --push upstream https://github.com/Wei-Shaw/sub2api.git`。
- **提 PR 前必须先确认目标仓库**：`gh` 在本目录未设默认仓库，`gh pr view <n>` 会解析到上游同名 PR。
  一律显式传 `--repo AnBooting/sub2api`。
- **不要用本地分支是否「已合并」判断能否删除**：`git branch -d` 只比较当前 HEAD。
  用 `git rev-list --count --all --not --remotes` 判定是否存在**仅本地**的提交；为 0 才可删。

## 架构要点

| 层 | 位置 | 说明 |
|---|---|---|
| 入口 | `backend/cmd/server` | `-tags embed` 时内嵌 `internal/web/dist` 前端产物 |
| 路由 | `backend/internal/server/routes/` | `admin.go` 是管理路由 |
| 处理 | `backend/internal/handler/` | Gin handler；`dto/` 放请求/响应类型与 mapper |
| 服务 | `backend/internal/service/` | 业务逻辑；`wire.go` 是依赖装配 |
| 仓储 | `backend/internal/repository/` | 数据访问；`wire.go` 装配 |
| 模型 | `backend/ent/schema/` | Ent schema，改后必须 `go generate ./ent` |
| 迁移 | `backend/migrations/` | 顺序编号 SQL，**当前最新 260**（`259_live_settlements.sql`、`260_usage_stats_repair.sql`），新增从 **261** 起；0.2.17 同步时本 fork 的 243–250 因与上游 243–245 撞号，一次性重编号到 251–258（映射表见 `project-docs/上游同步说明.md`） |
| 前端 | `frontend/src/` | Vue 3 + Pinia + vue-i18n + Tailwind |

## 特殊边界

- **迁移编号**：新增必须接在上游最新编号之后，**不改写已存在的迁移**。
  一次性例外（2026-10-21 上游 0.2.17 同步）：本 fork 的 243–250 因与上游 243–245 撞号，重命名为 251–258，**只改文件名与注释里的编号引用，DDL 逐字未改**；重编号前这些迁移未在任何环境执行过。246–250 刻意留空给上游继续发号。
- **i18n**：前端 `build` 会先跑 `check:i18n`（locale key 完整性），新增文案必须同步 `zh` 与 `en`。
- **ent / wire 生成物不手改**：改 schema 或 ProviderSet 后重新生成。
- **API Key 鉴权缓存**：分组快照若新增字段（如 `domestic_provider`），必须同步缓存结构并使旧缓存失效。
- **定价口径**：以项目 ADR 与 PRD 的业务规则为准；界面说明、后端计费、测试三者必须一致。
- **`.gitignore` 陷阱**：`docs/*` 与 `AGENTS.md` 被忽略；项目文档放 `project-docs/`。

## CI（GitHub Actions：定义齐全，但实测已停摆）

工作流定义齐全，`push` 与 `pull_request` 都会触发，共四个作业：
- `test` = `make test-unit` + `make test-integration`；`frontend` = 前端 typecheck + 测试 + 构建
- `golangci-lint`（v2.14.0；本机同版本在 `F:\tools\golangci-lint\golangci-lint-2.14.0-windows-amd64\golangci-lint.exe`，在 `backend/` 目录下跑）
- `frontend-security` = `pnpm audit` + `.github/audit-exceptions.yml` 例外校验
- `backend-security` = `govulncheck`

**实测现状（2026-11-09）**：最近一次 Actions 运行是 **2026-10-22**；2026-11-08 的 push/PR 都没有产生 run，PR 的 `statusCheckRollup` 为空。**因此不能把 CI 当合并门禁**：合并结论以本机 `pwsh -File tools/pre-push-check.ps1 -Mode full` 的实际输出 + PR 模板中贴的结果 + 独立评审记录为准。Actions 为什么停需要 admin 在仓库 Settings/Billing 侧确认（本账号只有 maintain）。

**Go 工具链版本**：`backend/go.mod` 的 go 指令、三个 workflow 里的版本断言、两个 Dockerfile 必须与本机 Go 保持一致（当前 1.27.3，本机 `F:\tools\go1.27.3`）。`backend-security` 跑 `govulncheck`，**Go 标准库公告会直接让它红**（例如 1.27.2 的 GO-2026-6809，1.27.3 修复）——这类红灯不是业务代码问题，升级工具链与 go 指令即可解除，但 workflow 里的 `grep -q` 断言和 Dockerfile 要一起改。

**transitive 依赖的安全升级**：走 `frontend/package.json` 的 `pnpm.overrides`（仓库既有做法：`dompurify@<3.4.14`、`form-data@<4.0.6`、`postcss@<8.5.18`），改完同步 `frontend/pnpm-lock.yaml`，并用 `corepack pnpm@9 install --lockfile-only --frozen-lockfile` 验证锁文件与 package.json 一致。

**测试文件的 build tag**：仓库里大部分测试**没有** build tag（unit 与 integration 都会编译）。用了 unit-tagged 文件里的辅助函数（`newTestBillingService`、`fakeSchedulerCache` 等）的测试文件必须标 `//go:build unit`，否则 integration 构建整包编译失败，CI 的 `test` 与 `golangci-lint` 一起红。

## 验证标准

- 后端：`go build` 退出码 0 + `go test -tags=unit ./...` 通过
- 前端：`typecheck` 退出码 0 + `test:run` 通过 + `build` 成功
- 功能：按 PRD 的验收标准逐条给出证据
- 部署：`/health` 200 + 三容器 healthy + 端到端调用与扣费核对

## 验证纪律（本项目实测教训，务必遵守）

1. **测试全绿不等于正确。** 本项目已三次遇到「测试恰好把 bug 固定住」：新增 4k 档时三个既有测试断言 4k 非法；C-1 复算测试把渠道/推理倍率设为 1 因而绕过缺陷路径；`peek(true)` 的测试只断言纯函数、与入口无绑定。**修缺陷前先写能失败的测试。**
2. **测试必须调用生产代码，不能照抄被测逻辑。** 把 bug 的组合逻辑在测试里重写一遍，改坏生产代码测试仍然绿。应抽出生产函数（如 `mergeSearchSurcharge`）再断言它。
3. **修复后做变异验证。** 把修复回退，确认测试**失败**；再恢复。没通过这一步的修复不算验证过。
4. **先复现再修。** 对每个上报的缺陷，先用失败测试/真实 SQL 复现，避免「看起来对」的推测性修改。
5. **区分上游既有缺陷与本轮引入。** 用 `git blame` / `git merge-base --is-ancestor <sha> origin/develop` 判定；不在本 diff 内的问题不要顺手改，记录并留待后续轮次。
6. **不要为了让测试通过而放宽护栏。** 若测试与契约冲突，先确认契约，再改测试。
7. **审查者可能读到过期的工作树。** 审查结论中的行号/内容若与当前源码不符，以当前源码为准并复核实证（本项目两次遇到：`peek(true)` 已在后续提交修好、本地分支引用过期导致误判提交未推送）。
8. **测试构造的配置必须与生产默认一致，否则会测出一条生产走不到的分支。** 本项目实测：`gateway.openai_ws.sticky_session_ttl_seconds` 的 viper 默认值是 **3600（非零）**，而测试用 `config.Config{}`（值为 0），于是「配置 > 0 就覆盖」的写法在测试里走策略分支、在生产里永远走配置分支——**策略接线全绿但生产完全没生效**。凡是「未配置则回落」的分支，测试必须显式建模 viper 默认值；判定「是否配置」也不能用 `> 0` 这种会被默认值污染的哨兵。同类陷阱：`openAIWSSessionStickyTTL()` 的 `openaiStickySessionTTL` 兜底同样不可达（默认 3600 恒真），因两者数值都是 1h 故无行为差异，属既有缺陷未改。

### 已知 flaky（不要误判为自己引入）

- `TestInflightEstimate_AccountMappingNoDBAndBoundedMemory`（`billing_inflight_reservation_test.go`，8MB 堆上限）在**全量套件满载**时偶发失败；隔离运行稳定通过，且与 `origin/develop` 逐字相同。**非本 diff 引入，不要改它。**
- `panic: pricing network must be disabled`：上游 `UpdatePricingControls` 里的 `go func(){ syncNativeCNY(true) }()` 既没有绑定 ctx 也没有等待，goroutine 在测试进程里真正跑起来就 panic（整个测试二进制挂掉）。本 fork 的修复是 PR #8 的 `4e3fea21b`（定价控制生命周期契约）；**PR #8 合并之前**，满载全量跑时可能偶发命中。属**上游既有缺陷**，不要在别的分支上另写一份修法。

## 可用能力

| 能力 | 用途 |
|---|---|
| `ocr`（`F:\tools\ocr\opencodereview.exe`） | `ocr delegate preview/rule --from X --to Y`：**只选文件与取规则，不调用 LLM**，可安全用于大范围筛选。`ocr review` 走 LLM，端点限流严重（实测 454 次 HTTP 429、0 文件完成），**不要依赖它做整库审查**；深审请由代理自己读 diff |
| `skills/sub2api-admin` | 上游自带的管理 API CLI（`node scripts/sub2api-admin.js ...`） |
| skill `code-review-and-quality` / `differential-review` | 代码审查 |
| skill `security-audit` / `security-and-hardening` | 安全审查 |
| skill `git-workflow-and-versioning` | Git 流程 |
| skill `webapp-testing` | Playwright 端到端验证 |
| `project-docs/` | 项目文档（先读 00-overview） |
| `project-docs/04-git-workflow.md` | Git 流程主文档：分支/提交/PR/合并/撤销/门禁/红线 |
| `tools/pre-push-check.ps1` | 本地合并门禁：-Scope docs/backend/frontend/all，-Mode quick/full；CI 停摆时它就是门禁 |
| `.github/PULL_REQUEST_TEMPLATE.md` | PR 四段模板 + 自检清单（含 --repo、迁移编号、i18n、变异验证） |
| `tools/verify-deployed-build.ps1` | 线上后端版本/前端构建与本地 HEAD（或 `-ExpectedCommit` 指定的提交）比对 |

## 变更请求面板（forge 插件）绑定规范

「变更请求」面板只从**本会话前台 bash/pwsh 工具结果**派生 PR 绑定（`gh pr create` 输出的 URL、`gh pr view <编号> --repo 字面量`、`git push` 的分支）；后台任务、子代理会话、复合命令/变量仓库都不识别（2026-11-11 实测：PR #22 因此最初不显示）。为保证新 PR 自动出现在面板：

1. `gh pr create` 与 `git push` 一律前台执行，不得 `run_in_background`。
2. 创建 PR 后紧跟一条前台 `gh pr view <N> --repo AnBooting/sub2api`（数字编号 + 字面量仓库，双保险；与既有 --repo 红线一致）。
3. 评审/合并前会话保持在 PR 的 head 分支；合并后再切回 `develop`。
4. 子代理创建的 PR 不聚合到 Lead 面板——Lead 须自己跑一次第 2 条命令。
