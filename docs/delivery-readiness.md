# 交付就绪、升级/回退与验收记录

> 本文先列出 v1.2.0 候选批次（[#128](https://github.com/LeXwDeX/Tribunal/pull/128)）的本地修复验证，再记录版本与交付状态：
>
> 1. [v1.10.3 验证状态](#v1103-验证状态)：v1.10.2 之后合并的 #670、#676、#678–#682、#689 修复批次的 CI、阶段 2、开发环境冒烟、生产部署与发布记录。
> 2. [v1.10.2 验证状态](#v1102-验证状态)：v1.10.1 代码评审收尾（#667）的补丁版本的 CI、开发环境与生产部署验收记录。
> 3. [v1.10.1 验证状态](#v1101-验证状态)：总览告警已读边界问题与非管理员预检耗时侧信道修复（#662）的补丁版本的 CI、开发环境与生产部署验收记录。
> 4. [v1.10.0 验证状态](#v1100-验证状态)：总览告警已读、非管理员注册预检统一拒绝与控制台视觉缺口批次的 CI、开发环境与生产部署验收记录。
> 5. [v1.9.1 验证状态](#v191-验证状态)：修复 #618 的补丁版本的 CI、开发环境与生产部署验收记录。
> 6. [v1.9.0 验证状态](#v190-验证状态)：v1.8.0 之后合并的目标提交代码图谱、MCP 中断重试与控制台改版批次的 CI、开发环境验收、生产部署与验收记录。
> 7. [v1.8.0 验证状态](#v180-验证状态)：全系统审查修复批次（#510–#552 与后续跨 PR 复核修复）的 CI、生产部署与验收记录。
> 8. [v1.7.1 验证状态](#v171-验证状态)：Apache License 2.0 协议切换版本的发布、生产部署与验收记录。
> 9. [v1.7.0 验证状态](#v170-验证状态)：v1.6.1 与 v1.7.0 的生产部署与验收记录。
> 10. [v1.5.0 验证状态](#v150-验证状态)：v1.5.0 的 CI、迁移演练、DEV 回归、生产验收检查表与发布、清理记录。
> 11. [v1.2.0（待发布）验证状态](#v120待发布验证状态)：v1.2.0 实际做过哪些验证、还有哪些没做。
> 12. 升级、授权、验收矩阵与回退计划：与版本无关的操作模板，从[首次升级前记录](#首次升级前记录模板)到[放行与归档](#放行与归档)。
> 13. [v1.0.0 历史验收记录（f143，仅供追溯）](#v100-历史验收记录f143仅供追溯)：v1.0.0 在隔离测试实例上的验收结果，**不能**用来证明后续版本的改动。
>
> 本文不复制完整日志，也不把测试实例结果扩大为生产验收。

## 全局只读本地验证（#296，未提交工作区）

- 基于 `bb280c8278eac9cb1e933c98b2d1498af1ad85ef` 的工作区，相关 SQLite、server、app 包测试、局部 race 测试和 Staticcheck 已运行。十个项目的本地列表基准对比了全局只读与逐项目授权，不代表生产负载。
- 尚未运行该变更的 CI go job，也未验证真实部署升级或回滚。迁移 `0027` 不可逆，升级和回退要求见[运维文档](operations.md#项目授权用户停用和凭据撤销)。


## 用户模型存储本地验证（#288）

- 基于 `bb280c8278eac9cb1e933c98b2d1498af1ad85ef` 的未提交工作区，本地通过 `go build ./...`、`go vet ./...`、`go test ./internal/store/... ./internal/store/sqlite/... ./internal/config/... ./internal/secret/...`，以及上述 store、config、secret 包的 Staticcheck v0.8.2。模型存储相关 race 测试也通过；这不是完整 CI 结果。
- 空库和模拟 v1.2.0 schema 且带已有用户的临时 SQLite 库已覆盖迁移；未验证真实部署升级。模型引用约束留待 #291，模型目录和运行时接入留待后续工作。错误主密钥仍可能被既有 MCP 密钥校验拒绝。

## 模型目录与运行时刷新本地验证（#289）

- 基于 `feat/288-llm-models`（`8a909b3`）的未提交工作区，本地通过 `go build ./...`、`go vet ./...`、`go test -count=1 ./internal/llm/... ./internal/review/... ./internal/store/sqlite/... ./internal/app/... ./cmd/server/...`，以及 `go test -race -count=1 ./internal/llm/...` 和相关包的 Staticcheck v0.8.2。
- 覆盖 Catalog 刷新与并发读取、坏记录隔离、配置模型 client 保留、空 key、用户模型参数与署名；未验证真实部署升级、完整 CI 或真实模型调用。

## 模型管理 API 本地验证（#290）

- 基于 `feat/289-model-catalog`（`05b7704`）的工作区，本地通过 `go build ./...`、`go vet ./...`、`go test -count=1 ./internal/server/...`；覆盖端点权限与 CSRF。CRUD 校验、revision 409、只读 403 和泄露回归仍需补测；未验证真实部署。
## 工作流模型快照本地验证（#299）

- 基于 `feat/299-workflow-snapshot` 的工作区，本地通过 `go build ./...`、`go vet ./...`、`go test -count=1 ./internal/app/... ./internal/review/... ./internal/llm/...` 和 `-race ./internal/llm`。覆盖快照代次、Refresh 后旧 client 保留、profile hash 金丝雀与取消原因；未验证真实工作流刷新、跨重启恢复或完整 CI。

## 评审档位覆盖本地验证（#291）

- 基于 `feat/291-profile-overrides` 的工作区，本地通过 `go build ./...`、`go vet ./...`、`go test -count=1 ./internal/app/... ./internal/server/... ./internal/store/sqlite/...` 和相关包 Staticcheck。覆盖存储、revision、引用检查、API 读写与错误映射；参数覆盖、来源标注、`/profiles` 生效值和 HTTP 层 403/CSRF 测试尚未补齐。

## 模型管理界面本地验证（#292）

- 基于 `feat/292-models-ui` 的工作区，`npm test -- --coverage` 通过 62 个文件、518 项测试，整体覆盖率 85.01% statements / 80.41% branches / 82.51% functions / 88.33% lines；`npm run check:styles` 0 错误；`npm run build` 已刷新 `web/dist`。未做 1440/390 宽度和亮暗主题的浏览器截图。

## 评审档位覆盖界面本地验证（#293）

- 基于 `feat/293-profile-ui` 的工作区，`npm test -- --coverage` 通过 63 个文件、520 项测试，整体覆盖率 85.04% / 80.14% / 82.89% / 88.55%；`npm run check:styles` 0 错误；`npm run build` 已刷新 `web/dist`。覆盖来源显示、模型选择、保存与恢复请求；参数覆盖、同模型提示和浏览器截图未实现。

## 用户管理页与全局视图本地验证（#297）

- 基于 `feat/297-user-console` 的工作区，`go test -count=1 ./internal/store/sqlite/... ./internal/server/...` 通过；`npm test -- --coverage` 通过 64 个文件、524 项测试；`npm run build` 已刷新 `web/dist`。覆盖用户抽屉角色/全局/授权操作、配置来源与自我降级禁用。未做 1440/390 与亮暗主题浏览器截图，未验证真实部署。

## 成本移除本地验证（#407，PR #430）

- 本地通过 `go build ./...`、`go vet ./...`、gofmt、全仓 `go test -count=1 ./...`，以及受影响包的 `go test -race -count=1`（app 396–455s、server、sqlite）；Staticcheck v0.8.2、govulncheck、`scripts/loadtest_test.sh`（34 passed）通过。CI push run 的 `go`/`web`/`docker` 作业通过。
- 迁移 `0030_remove_cost` 在 0028 旧库与全新库上回归：重建 `workflows`/`workflow_nodes` 去掉 `cost_micros`，保留列、默认值、主键、索引和 `ON DELETE CASCADE` 外键，findings 未被级联删除；`llm_models.params_json` 的 legacy `price` 被剥离，无效 JSON 不变。
- 旧事件/节点 usage 的 `cost_micros` 仍可解码并丢弃，其他未知字段被拒绝；`params.price` 在模型创建、整记录修改和参数合并均返回 400（字段 `params.price`）；带 legacy `price` 的旧配置仍可启动并产生脱敏 WARN，provider identity JSON 逐字节不变。
- 引用带 legacy `price` 的 `user:` 模型的未终态工作流会因 `profile_hash_changed` 取消，已有回归测试；未保存 `price` 的 `user:` 模型和 config provider 不受影响。
- **BLOCKED**：未执行真实部署升级/回退演练（缺隔离部署环境）；升级前须按运维文档备份数据库及 WAL/SHM、工作区和密钥，回滚需恢复快照与匹配旧镜像。
- 控制台成本展示由 [#408](https://github.com/LeXwDeX/Tribunal/issues/408) 移除，本 PR 未改 `web/`；后端与前端需同批发布。

## user 模型全局默认参数本地验证（#413）

- 本地通过 `go build ./...`、`go vet ./...`、新增和修改文件的 gofmt、全仓 `go test -count=1 ./...`、改动包 staticcheck v0.8.2，以及 `go test -race -count=1 ./internal/store/sqlite ./internal/llm ./internal/server`（sqlite 251s、llm 6s、server 188s）。前端 `npx tsc -b`、`npm run check:styles`、`npm test -- --coverage --maxWorkers=2 --testTimeout=15000`（81 个文件、731 项测试，语句/分支/函数/行覆盖率 87.64% / 81.62% / 87.48% / 91.07%）、`npm run build` 通过，`web/dist` 已刷新。
- 迁移 `0029_model_param_defaults` 在 0028 旧库与全新库上回归：单行 `llm_model_defaults` 建表成功，旧模型、`tokens_in`/`tokens_out`/`usage_incomplete` 保持不变；store 测试覆盖 PUT/DELETE revision 冲突、清除后 revision 单调递增和重启持久化。
- HTTP 测试覆盖 `GET/PUT/DELETE /api/v1/model-defaults` 的平台管理员与 CSRF 校验、未知/非法字段与 `params.price` 的 400、409 `stale_revision`（含 `revision=0` 重置冲突）、`user:` 模型继承/显式覆盖、`config:` 模型不受影响、模型视图 `effective_params`/`param_sources`、创建/整记录修改/参数合并/草稿测试先合并默认、保存默认值时按现有 `user:` 模型协议交叉校验（anthropic budget 512 与 effort none 返回 400 并列出受影响模型）；档位覆盖校验使用生效参数（继承的 `allow_reasoning_effort_none` 与 `max_tokens`）。控制台测试覆盖面板展示、保存、确认重置、409 保存/重置后重新加载、布尔字段错误、`config:` 模型说明、非管理员与 403 隐藏、Drawer 打开时保留未保存草稿、无默认值时禁用重置、被默认覆盖的显式 0/false 不再显示为生效值、anthropic 模型在编辑器中留空 `max_tokens` 继承全局默认，以及 390/1440 宽度与亮暗主题契约。
- **BLOCKED**：未执行真实部署升级/回退演练（缺隔离部署环境）；升级前须按运维文档备份数据库及 WAL/SHM、工作区和密钥，回滚需恢复快照与匹配旧镜像。

## 全局默认重置跨模型校验本地验证（#439）

- 基于 `fix/439-model-defaults-reset` 的 rebase 后工作区，本地通过 `go build ./...`、`go vet ./...`、gofmt、`go test ./internal/server ./internal/store/... ./internal/llm -count=1`，以及 `go test -race ./internal/server ./internal/store/sqlite ./internal/llm -count=1`。前端 `npx tsc -b`、`npm run check:styles`、`npm test -- --coverage --maxWorkers=2 --testTimeout=20000`、`npm run build` 通过，`web/dist` 已重建。
- HTTP 回归覆盖：DELETE 会令 anthropic 模型不可用时返回 409 `defaults_in_use` 且不写库、`revision` 不变；`revision` 不匹配优先返回 `stale_revision`；`force` 只接受 `true` / `false`，强制重置审计 `force` 与受影响字段；强制重置后已无效模型不再阻塞无关 PUT，空默认重置为 no-op；PUT/DELETE 跳过已因当前默认无效的模型。
- 前端回归覆盖：409 时列出受影响字段与消息、确认按钮变为「仍然重置」、force 后刷新 models/config；无 `details` 时显示兜底提示；`ConfirmDialog` 无 children/error 时不渲染空 body；显式 `max_tokens=0` + 继承默认时 budget 校验报错；390/1440 宽度与亮暗主题契约。
- GitHub Actions 的 go/web/docker 在 PR head 通过；**BLOCKED**：未运行自建 CI 与真实部署验收。

## 同一 MR 串行化、状态表格与 legacy 注记收敛验证（#475）

- 基于 `fix/mr-serial-status` 的 `c3c0e08`（`62c2788` 实现 + `c3c0e08` 评审修复）。本轮只同步文档，未改代码与测试。本地通过 `go build ./...`、`go vet ./...`；`go test -race -timeout=40m -count=1 ./internal/app ./internal/gitlab ./internal/store/sqlite ./internal/server` 通过（app 545.135s、gitlab 2.006s、sqlite 270.891s、server 195.551s）；`go test ./scripts/ -count=1` 通过（114.245s，包含注册文档锁定测试）。文档改动另做只读链接/锚点检查：35 个 Markdown 文件共 257 个本地链接，除 `docs/design/06-config.md` 指向 `03-http-api.md#44-扩展mcp-skill块绑定` 的既有失效锚点外均可解析；该问题在本次改动前已存在，本轮未修改该文件。
- 首轮 `62c2788` 的自建 Linux CI（run `20261116T151805-62c27884374c`）：go / web / docker 全部 PASS，语句覆盖率 81.92%（33032/40324，门槛 70%），耗时 478s，RESULT PASS。修复轮 `c3c0e08` 的自建 Linux CI（run `20261116T174658-f9c323459e5a`）：go / web / docker 全部 PASS，语句覆盖率 81.91%，RESULT PASS。
- 单测覆盖：共享 per-MR 锁与锁内代次复核（`TestInFlightSummaryUpdateIsNotInterleavedByNewerGeneration`、`TestDispatcherStartReviewWaitsForMergeRequestLock`、`TestStatusWriterLockWaitHonorsCancellation`）、旧代次不得覆盖新代次（`TestOlderGenerationCannotRepublishAfterNewerGeneration`、`TestFailureSummaryCannotOverwriteNewerGeneration`）、ingress 不等待 MR 锁且守住 900ms 预算（`TestWebhookIngressDoesNotWaitForMergeRequestLock`）、v2 表格渲染与旧 bullet 解析（`TestReviewStatusBodyRendersMarkdownTable`、`TestParseStatusPhaseReadsLegacyBulletBody`）、单条注记原地编辑与删除后重建（`TestStatusWriterUpsertsSingleNote`、`TestStatusWriterIgnoresForeignNoteAndRecreatesAfterDelete`）、legacy 注记清理（`TestStatusWriterDeletesLegacyStatusNoteAfterMerge`、`TestPublishedSummaryDeletesLegacyStatusNote`）、终态写入（`TestStatusWriterSettlesMissingControl`、`TestStatusWriterSettlesHeadMismatch`、`TestStatusWriterSettlesCancelledCurrentGeneration`）、历史行不接管已发布 summary（`TestTerminalStatusVisitKeepsPublishedSummaryNote`、`TestStatusVerificationKeepsPreUpgradeSummaryNote`）、取消结算不采纳后继代次（`TestStatusWriterDoesNotAdoptSuccessorAfterCancelledWrite`）。
- 升级影响：不新增数据库迁移，无 schema 或配置变更。升级后下一次收敛写入把状态注记渲染为 v2 表格（历史行的旧 `:status` 注记同样使用表格，但不追加已发布正文）。已应用的终态行（PASS / BLOCKING / INCOMPLETE / failed / stale）由每小时自愈扫描按行最多每 24 小时复查一次，pending 行仍按 5 分钟对账；已应用的非终态行不会仅因升级被扫描改写，等待下一次状态版本变化。只有 `final_body_ready = 1` 的行会在收敛写入时删除本 bot 的 legacy `:status` 注记；升级时仍为 0 的历史行继续原地更新旧注记，直到该 MR 的评审发布正文、行变为 1 后才清理。
- 已知限制 F6：`applied_version >= version` 且仍非终态的状态行，如果 review control 缺失，不会进入终态写入：状态作业在自愈检查处直接短路，周期扫描也只取未应用行和待自愈的终态行。代码中没有在保留状态行的前提下删除 review control 的路径（项目删除会在同一事务中同时删除 `review_controls` 与 `review_status`），因此这条路径当前不可达；本轮不修，列为后续项。
- **BLOCKED**：未在真实 GitLab 上验证 `DeleteMRNote`（权限、删除后的列表可见性）与真实 MR 上的 legacy 注记收敛/单条注记效果，这些行为只有单测覆盖；未执行真实环境升级/回退演练。

## 实例级共享 bot 凭据与零 token 注册验证（#476，PR #482）

- 最终 head `7018638`，已 rebase 到含 #475/#477 的 `main`。本地通过 `go build ./...`、`go vet ./...`、gofmt；`go test -race -count=1` 通过：app 423.749s、config 4.680s、server 172.590s、store 1.324s、sqlite 222.189s、cmd/server 11.934s、cmd/tribunalctl 1.390s。`go test ./scripts/ -count=1` 通过（112.272s，含注册文档锁定测试）；前端 88 个文件、811 项测试通过，`npm run build` 成功且 `web/dist` 重建一致。
- 自建 Linux CI（run `20261116T194822-70186389e1d3`）：go / web / docker 全部 PASS，语句覆盖率 81.99%（33606/40990，门槛 70%），耗时 538s，RESULT PASS。无新增数据库迁移；零长度 BLOB 哨兵满足 `token_enc` 的 NOT NULL。
- 评审：正确性 + 对抗安全双评审二轮无 P1；11 项 P2/P3 修复均带回归（共享失效文案、scope 预检、CLI 零 token、config 变量名过滤、枚举 oracle 统一、Rewrap 哨兵、共享 Validate、前端展示、健康探针 403/并发/取消/TTL、部署文档）。组合 A 的凭据边界复审提出 1 个 P2（启动追赶扫描用评审凭据列 hook，403 误记为 provisioning 被拒）和 6 个 P3，修复轮 `28d3e6c` 闭合并经红→绿验证；provisioning 凭据只流向 hook 生命周期与注册代建，评审读写零接触，日志/API/前端/dist/文档无明文，`DeniedEnv` 变异探针有效。
- 回归覆盖：共享/项目级 token 优先级与零哨兵回退；URL-only 注册的 bot ≥ Reporter、注册人 ≥ Reporter、trusted 旁路与失败前置；共享 + `auto_webhook=true` 的 provisioning 预检；`auto_webhook` 省略默认 true；项目详情/列表/注册响应 `shared_credential`；`/api/v1/me` 能力位；settings 健康状态枚举与 5 分钟缓存；config API 只暴露 `bot_token_configured` / `provisioning_token_configured` 且过滤变量名；共享模式 commit status 跳过；CLI 共享模式省略 `--token-env`。
- 已知限制：共享模式强制跳过 commit status；共享凭据失效是平台级事件，不逐项目写 `webhook_state=failed`；健康为 5 分钟懒缓存，无后台监控，provisioning 只有「是否配置」布尔；共享自动建 hook 依赖 provisioning，`auto_webhook=false` 注册后启用/重建仍需 provisioning；已认证注册/校验端点可消耗 GitLab 配额，限流与预检短 TTL 缓存留后续 Issue；共享 bot 需 `api` + `read_repository`，provisioning 需 `api` + 项目 Maintainer；个人命名空间项目需逐项目加 Reporter。
- 本轮未记录真实 GitLab 上的零 token 注册、共享 bot 评审与 provisioning 代建 hook 验收，待开发环境验收（见文末占位）。

## MR 讨论 @ 唤醒与线程内回执验证（#477，PR #480 / #481）

### 一期：客户端 discussion 能力（PR #480）

- head `09d8e4c`（合并 `d0e332b`）。本地 `go build ./...`、`go vet ./...`、gofmt 通过；`go test -race -count=1 ./internal/gitlab/...` ok（2.455s）。自建 Linux CI（run `20261116T170537-09d8e4ca52ce`）：go / web / docker 全部 PASS，语句覆盖率 81.92%（32962/40238），耗时 248s，RESULT PASS。
- 覆盖 Note Hook 与 `Note` 的 `discussion_id`、`AddDiscussionNote` 端点与参数校验（空/空白/255 长度/字符集边界）、401/403/404/429 分类、上游错误不泄漏 token 或响应正文；独立评审无 P1/P2，三条 P3 已修。

### 二期：mention 触发与线程回执（PR #481）

- 最终 head `bcf8806`（合并 `8caad16`）。`go build ./...`、`go vet ./...`、gofmt 通过；`go test -race -count=1`：app 434.447s、server 174.289s、config 4.525s，全部 ok。自建 Linux CI（run `20261116T191304-bcf88066ea7b`）：go / web / docker 全部 PASS，语句覆盖率 81.97%（33298/40621），耗时 533s，RESULT PASS。
- 独立评审（正确性 + 对抗自触发/解析绕过）：首轮无 P1、1 个 P2（超线性剥离可拖垮 ingress）+ 7 个 P3；加固轮 `bcf8806` 全部修复后聚焦复核无 P1/P2 残留。实测 128 KiB 上限内最坏扫描 5.31ms，超限 5 MiB 短路 83ns/零分配（900ms 预算余量超过 150 倍）；变异探针证明关键测试能挡回归。
- 回归覆盖：mention 触发与 `discussion_id` 透传、编辑不触发、围栏/缩进/行内代码/链接/裸 URL/autolink/用户名前后缀不触发、`bot_usernames` 空禁用、作者 trim、本服务 marker 不自触发、第三方 bot 放行、门槛配置与非法值、线程内 `AddDiscussionNote` 端点断言、重试原地更新、显式线程缺失/已删除回落、旧 payload replay、回复持锁。
- 已知限制：真实 CE 19.5 Note Hook 的 `discussion_id` 与 `/notes` 可见的线程回复待开发环境实机确认；升级前顶层回执重放可能迁移一次位置；worker 侧过滤只用项目设置，仓库 `.gitlab-review.yml` 覆写（`skip_draft` / `labels_exclude`）的最终过滤仍发生在 `review.run`，可能 accepted 后置 stale（文档已写明）；缩进代码判定对 CommonMark 续行偏保守，只会漏触发，无自触发风险；`ResolveDiscussion` 的 discussionID 校验宽严与 `AddDiscussionNote` 不一致，留独立 Issue。

## 固定 GitLab 身份规程验证（#478，PR #483）

- 只改文档，未改代码与测试。`go test ./scripts/ -count=1` 通过（111.397s，含注册文档锁定测试）；新增内容的只读链接/锚点/表格校验通过。
- 自建 Linux CI（run `20261116T193930-c592d4962047`，head `c592d49`）：go / web / docker 全部 PASS，语句覆盖率 81.97%，耗时 230s，RESULT PASS。
- 事实核对：service account、PAT 代发、头像、成员、用户级 OAuth 应用、block 用户的端点与后果按 GitLab 19.5.5 官方文档与 v19.5.5-ee 源码核实（Auditor 属 EE Premium/Ultimate，custom roles 属 EE Ultimate，hook API 需 Maintainer，Reporter 可读与评论）；5 个官方链接实测 HTTP 200。公开文档 diff 复查无内网 IP、域名、主机别名、内部目录、实例 ID 或凭据值。
- 本 PR 只写规程与台账，不执行任何 GitLab 写操作；实际收敛动作已在用户授权下另行执行，具体账号/应用 ID 与回读结果只记内部台账，公开文档不写实例值。

## 开发环境验收（#484）

验收基线 `main` `4a943cd`，在开发环境沙箱项目上执行；以下只记录环境中性结果，不含主机、地址、内部项目路径、note ID 或 MR 编号。

- **部署**：用 `4a943cd` 构建镜像，仅重建开发环境评审容器，容器状态 `healthy`。`GET /api/v1/settings` 的共享凭据 `shared_bot_credential_state=ok`，`provisioning_credential=true`，启动日志解析出的 bot 用户名与配置一致。
- **零 token 注册**：只提交项目路径（不带 token）注册返回 `201`，响应 `shared_credential=true`；Webhook 自动创建为 `enabled`，事件含 push / merge request / note；数据库 `projects.token_enc` 为零长度哨兵。
- **自动评审**：评审只维护单条状态注记，正文为 Markdown 表格；跨阶段原地编辑时注记 ID 不变、`updated_at` 递增；注记作者为共享 bot；findings 以行内 discussion 发布；共享模式不写 commit status。
- **@ 唤醒**：第三方（人类）账号在讨论中 @ bot 后，`review.run` 一次成功，workflow `trigger=mention`、generation 递增；线程内 ack 含 head、代次和状态注记 permalink，permalink 指向的注记与当前单条状态注记一致。编辑该 note 不重触发；bot 自身含 @ 的 note 不自触发。
- **不穿插**：同一 MR 连续 push 时状态注记保持单条、代次递增；旧代次的写入先于新代次，`updated_at` 序列与持锁顺序一致。
- **终态收敛**：各代次均一次成功，没有停留在 running；关闭 MR 后新代次自动收敛为 `cancelled`。
- **凭据失效演练**：把共享凭据替换为无效值后，settings 健康位为 `expired`；注册返回 `422`，文案指向 `gitlab.bot_token_env` 对应的平台共享凭据，而不是项目 token。
- **缺陷闭环**：首轮验收发现三处缺陷——mention 触发被存储层拒绝、线程回执缺少 permalink、重试耗尽后卡在 running；评审另发现取消安全边界。以上均由 [#485](https://github.com/LeXwDeX/Tribunal/issues/485)（PR [#486](https://github.com/LeXwDeX/Tribunal/pull/486)）修复并在本轮复验通过。
- **遗留跟进**：跨代次的行内 finding discussion 会堆叠（既有行为，[#487](https://github.com/LeXwDeX/Tribunal/issues/487)）；迁移前老行从 legacy 注记切换到 merged 注记的窗口内，permalink 可能短暂死链（自愈，仅显示影响）。
- **投递结果**：本轮 webhook 投递聚合中没有 `failed` outcome。

本轮复验不扩大为生产验收；生产部署与验收按发布流程另行执行。

## 仓库 Skill 快照语义本地验证（#545）

- 基于 `main` `6b6ae70` 的未提交工作区，本地通过 `go test -count=1 ./internal/app ./internal/repo ./internal/skill`（2026-11-19；app 164.421s、repo 7.749s、skill 0.374s）。覆盖：与已授权 Skill 无关的忽略 rename 不再使整单失败；被授权 Skill 被剔除时 fail-closed，`error_class` 为 `repo_skill_excluded_by_mr` 且状态 detail 为专用文案；`repositorySkillRuntimeFiles` 表驱动规则；`FilterRepositorySkillFiles` 与 `ReadRepositorySkills` 等价；`RepositorySkillDirs` 重名、嵌套与无效 manifest；发布复核拒绝剔除已授权文件的 dossier；未授权排除不改变执行身份。
- **BLOCKED**：「旧二进制中断、新二进制恢复」的真实环境演练未执行（缺隔离部署环境）；单测覆盖恢复路径，不代替跨二进制升级演练。升级与回退边界见[设计文档](design/08-repository-skill-snapshot.md) §4.6。

## 控制台视觉改版本地验证（#601）

- 基于 `main` `51ea4fc` 的未提交工作区（2026-11-19）。改动只在前端样式层（含导航图标的尺寸与线宽），不涉及后端、API、配置、数据库迁移或依赖。`npm run check:styles` 0 错误、0 警告；`npm test -- --coverage` 通过 96 个文件、856 项测试，覆盖率高于 `web/vite.config.ts` 的阈值；`web/dist` 已重建。
- 文字对比度按新色板人工计算，正文与次级文字对比度不低于 4.5:1；这是人工计算，不是自动化检查结果。
- 在 mock 后端上对总览、评审列表、评审详情（含运行中与已完成）、项目列表与项目详情（概览、工作区、设置等标签）、扩展（三个标签）、模型与档位、统计与反馈、系统（五个标签）以及对话框、抽屉、下拉、Toast、移动端导航抽屉，在 1440 / 390 宽度与亮 / 暗主题下做了人工视觉核验与脚本化检查（横向滚动、最小字号、强调色分布、焦点环、控件高度），不是真实部署。
- **待验证**：真实部署环境下的视觉验收尚未执行；mock 后端上的核验不代替它。
- 新色板的 WCAG 2.1 AA 自动化复核已补齐（#657）：`web/tests/a11y-axe.test.tsx` 用 axe-core 检查主要页面和注册对话框，亮暗主题均无 serious 或 critical 违规（jsdom 不能计算对比度，只排除 `color-contrast` 规则）；`web/tests/contrast-tokens.test.ts` 按 token 校验文字（含评审结论标记）4.5:1、非文本元素 3:1。复核中发现控件描边（`--control-border`，两套主题）和亮色警告圆点（`--warn-dot`）低于 3:1，已调整 token。这些检查基于 mock 数据和 token 计算，不是真实部署验收。

## 目标提交代码图谱与默认分支同步本地验证（#604）

- 基于 `main` `8b6226a` 的分支。改动含后端（评审的目标图谱、默认分支同步、内置 wrapper 的运行时目录回退、run cleanup 的 `graphs/` 清理）、dossier 可选字段 `workspace_provenance.index_source` 和相应文档；无数据库迁移、无配置项变更，范围见 [CHANGELOG](../CHANGELOG.md) 的 1.9.0 段。随代码提交的单测覆盖：目标图谱的构建、降级、工具路由与清理（`internal/app`、`internal/workspace`），评审与恢复路径对目标图谱的使用，默认分支同步的比较更新与刷新入队，`index_source` 的合法性与旧 dossier 兼容，run cleanup 对 `graphs/` 的保护规则，`UpdateProjectDefaultBranch` 的比较更新，以及 wrapper 的运行时目录回退（`scripts`）。
- **待记录**：本地检查、自建 CI 的 `RESULT PASS` 摘要行（含被测提交 SHA）和 GitHub Actions 的 go / web / docker 结果在对应 PR 中记录，此处不预填；未运行的检查不计为 PASS。
- **BLOCKED（合并前）**：真实部署验收未执行。缺：一套隔离的测试部署（含真实 GitLab 测试项目，以及模型 provider 的凭据与端点），和一个目标分支不是默认分支的 MR。待验证的内容：该 MR 的评审得到目标图谱（没有 `target code graph unavailable; continuing without it` 告警，dossier 的 `workspace_provenance.index_source` 为 `run`，评审不因图谱工具缺口降为 INCOMPLETE），评审结束后 `graphs/<runID>` 已删除。在真实 GitLab 上改默认分支后的同步与刷新，以及进程重启后重建目标图谱的恢复，同样只有单测覆盖。
- **BLOCKED（合并前）**：用镜像内真实 codebase-memory-mcp 二进制对长 `HOME`（`graphs/<runID>/` 之下的深路径，走 wrapper 的 `/tmp/tcbm-<uid>/<hash>` 回退）建索引并经 MCP 调用的 Docker smoke 未执行（缺可运行 Docker smoke 的环境）。现有 Docker smoke 的索引 `HOME` 路径很短，`$HOME/run` 不超过 57 字节，没有走回退；wrapper 的回退只有替身二进制的单测，目标图谱的单测用注入的索引命令与 MCP 替身，没有运行真实索引命令。发布后已在生产容器内用真实二进制对长 `HOME` 做了手工索引回归，见 [v1.9.0 Stage 3](#v190-stage-3生产部署与验收2026-11-20)。
- **BLOCKED**：目标图谱在真实大型仓库上的索引耗时、内存和磁盘占用没有测量记录；等待名额 5 分钟、单次索引 10 分钟上限与进程内 2 个并发名额是代码常量，不能据此声称满足容量目标。
- 升级与回退：无迁移，升级后的行为变化见[运维文档](operations.md#目标提交代码图谱与默认分支同步604)。

<a id="v1103-验证状态"></a>

## v1.10.3 验证状态

v1.10.3 于 2026-12-03 定版，是只含修复的补丁版本，汇总 v1.10.2 之后合并的 #670、#676、#678–#682 与 #689，变更见 [CHANGELOG](../CHANGELOG.md)。发布候选是 `main` 提交 `1421789d76529382239dd2169394d8cd881df180`；生产镜像 tag 沿用 `v1.10.2` 前缀（先是 `tribunal:v1.10.2-a0f2062`，现为 `tribunal:v1.10.2-1421789`）。本版没有迁移、没有配置变更。#689（提示词收紧，PR #690，`240c4ee`）随 `1421789` 镜像部署，见下文「提示词收紧（#689）」。

### 合并清单

| Issue | 内容 | squash 提交 |
|---|---|---|
| [#676](https://github.com/LeXwDeX/Tribunal/issues/676) | validate 通道判 FAIL 但只对应 P2 时不再产生 `review_blocking`，改为一条警告 | `681b9a9` |
| [#670](https://github.com/LeXwDeX/Tribunal/issues/670) | 新增 `unverifiable_gaps`：沙箱无法验证的内容只警告、不阻塞 | `d80b64c` |
| [#682](https://github.com/LeXwDeX/Tribunal/issues/682) | 增量评审丢弃的范围外 P0/P1 在评审提示里披露 | `8f87cee` |
| [#681](https://github.com/LeXwDeX/Tribunal/issues/681) | 节点失败的错误列带失败类别 `node execution failed: <class>` | `8aa4d98` |
| [#680](https://github.com/LeXwDeX/Tribunal/issues/680) | MR 已前进而跳过发布时仍写入 verdict | `ef62858` |
| [#678](https://github.com/LeXwDeX/Tribunal/issues/678) | 状态自愈与反馈对永久 404 的目标收敛，不再每个周期重复告警 | `cc828be` |
| [#679](https://github.com/LeXwDeX/Tribunal/issues/679) | MR 打开后立刻合并时评审被取消而不是以 internal 错误永久失败；准备失败带 `prepare_*` 类别 | `a0f2062` |

均为 squash 合并，无迁移、无配置变更。

### 阶段 1：a0f2062 上的自建 CI

对 `a0f2062` 运行自建 Linux CI，go / web / docker 全部 PASS，语句覆盖率 82.44%，耗时 701s，汇总末行 `RESULT PASS`（run `20261203T181343-a0f2062fe84c`）。

### 阶段 2：a0f2062 上的 GitHub Actions

`main` push 运行 [`47083859789`](https://github.com/LeXwDeX/Tribunal/actions/runs/47083859789)（`a0f2062`，自托管 runner）：`go`、`web`、`docker` 三个作业全部 success，`go` 约 25 分钟。此前自托管 runner 上 `go` 作业的失败（[#671](https://github.com/LeXwDeX/Tribunal/issues/671)）没有复现，该 Issue 已按未复现关闭，根因仍未核实。同一时间窗内被后续合并取消的 push 运行不计入证据。

### a0f2062 的开发环境冒烟

用真实评审跑通：新开一个测试 MR，`mr_open` 评审结论 PASS（75s），评审提示里出现「评审沙箱无法验证」，说明 #670 生效；再推一个含 SQL 注入的提交，增量评审（只复核新文件）结论 BLOCKING，发布 8 条 finding（P0 2 / P1 3 / P2 3）；WARN/ERROR 为 0。冒烟 MR 与分支事后已关闭、删除。固定验收夹具的项目令牌已失效（返回 401），冒烟 MR 由维护者账号的命令行工具创建。

### a0f2062 的生产部署与验收（2026-12-03）

用户授权后，生产于 2026-12-03 10:25Z 升级到 `tribunal:v1.10.2-a0f2062`（开发机构建后传入生产）。只替换镜像并重启，切换前没有在途评审；本批没有迁移，不做数据库备份。

- **健康与接口**：容器 healthy，重启 0 次；公网 HTTPS 入口 200。
- **控制台资产**：`index-B2iyZc_l.js` 与仓库 `web/dist` 一致。
- **迁移与数据库**：只读核对，共 36 个，最大版本 37，`PRAGMA quick_check` 为 ok。
- **日志**：启动后 WARN/ERROR 为 0。

### 提示词收紧（#689）：开发冒烟与生产部署（2026-12-03）

- **候选**：`main` `1421789`（含 #690 的 `240c4ee`，其后只多一个文档提交）。自建 CI 对 `1421789` RESULT PASS（go / web / docker 全部 PASS，覆盖率 82.44%，715s）；GitHub Actions 的 `main` push 运行 `47092339036` 三个作业全部 success。
- **开发环境冒烟**：镜像 `tribunal:v1.10.2-1421789` 部署到开发环境，容器 healthy，WARN/ERROR 为 0。用与上一轮冒烟完全相同的 `lib/ratio.py`（`average([])` 与 `percent(x, 0)` 会除零）新开测试 MR：旧提示词下结论 PASS、0 条 finding；新提示词下结论仍为 PASS（只有 P2 与 info，不含 P0/P1），但发布了 9 条 finding，包含「零分母未处理，直接抛 ZeroDivisionError」（P2）与 `average` 空输入、`percent` 的 `whole` 为 0 的契约问题。冒烟 MR 与分支事后已关闭、删除。这是同一份代码一次对比，不是统计结论。
- **生产部署**：用户授权后，生产于 2026-12-03 12:46Z 升级到 `tribunal:v1.10.2-1421789`（开发机构建后传入生产），切换前没有在途评审与排队任务；只替换镜像并重启，没有迁移，不做数据库备份。容器 healthy，重启 0 次；公网入口 200，`/readyz` database ok、worker ready；`index-B2iyZc_l.js` 与仓库 `web/dist` 一致；迁移共 36 个，最大版本 37，`PRAGMA quick_check` 为 ok；启动后 5 分钟内 WARN/ERROR 为 0。
- **行为影响**：提示词包哈希变化，升级后对同一合并请求的下一次触发会按新指纹重新评审。
- **回退**：把生产 override 里的镜像 tag 改回 `tribunal:v1.10.2-a0f2062`（仍保留）并重启即可，数据库不受影响。

### 已知缺口

- **#670 的取舍**：开发冒烟里模型把读代码就能看出的除零写进了只警告的 `unverifiable_gaps`，该轮 PASS 且 0 条 finding。#689 用提示词约束缓解；开发环境同一份代码复测已改善（见下文），但生产上尚未观察到足够多的真实评审，需继续观察结论分布。
- **#678 反馈侧**：「已不存在」记忆只在进程内，重启后每个已消失的 MR 会再告警一次。
- **生产未观察到的文案**：生产上本批之后没有真实评审出现 `prepare_*` 类别和 P2 告警文案，只由单元测试覆盖。
- **#680**：按 verdict 计数的 Blocking/Incomplete 会略升，因为被跳过发布的评审现在也有 verdict。
- **阶段 3 的人工评审范围**：维护者授权发布并确认生产运行候选镜像，授权的是本批已验证的范围；没有对本批做独立的人工代码评审，各 PR 只有作者自审。

### 阶段 3：生产确认

维护者于 2026-12-03 授权发布 v1.10.3 并确认发布到生产。生产已经在运行候选 `1421789` 构建的镜像（`tribunal:v1.10.2-1421789`，2026-12-03 12:46Z 部署并完成验收，见上文）；定版提交与候选之间只有文档与 `CHANGELOG.md` 的差异，没有代码、提示词或前端产物变化，所以发布不需要再替换镜像或重启，生产保持不动。

### 阶段 4：tag 与 Release

本节随文档合并时尚未执行：`v1.10.3` tag 打在合并本文档的提交上，发布后以该 tag 的 GitHub Actions 结果和 Release 页面为准；该提交与阶段 2 的候选 `1421789` 之间只差文档与 `CHANGELOG.md`。

### 备份与回退

本批没有迁移，可只替换镜像回退：把生产 override 里的镜像 tag 改回 `tribunal:v1.10.2-681b9a9`（也保留 `tribunal:v1.10.1-81b85ae`）并重启，数据库不受影响。

<a id="v1102-验证状态"></a>

## v1.10.2 验证状态

v1.10.2 于 2026-11-30 定版，是只含修复的补丁版本，汇总 v1.10.1 之后合并的 [#667](https://github.com/LeXwDeX/Tribunal/issues/667)（PR [#668](https://github.com/LeXwDeX/Tribunal/pull/668)，squash `81b85ae`）：v1.10.1 代码评审遗留的 9 条非阻塞发现（告警已读与预检补时），其中修复 7 项，1 项待核对，1 项无需改动。完整清单见 [CHANGELOG](../CHANGELOG.md)。本版不新增数据库迁移（迁移文件仍为 `0001`、`0003`–`0037` 共 36 个），没有配置变更。发布候选为 `main` `81b85ae29fa5155c5dacba312d2cb5901bd339e5`；下述只记录环境中性结果。

### v1.10.2 Stage 1：候选上的自建 CI 与本机自测

- **候选提交的自建 CI**：对 `81b85ae29fa5155c5dacba312d2cb5901bd339e5` 运行自建 Linux CI，go / web / docker 全部 PASS，语句覆盖率 82.42%，耗时 270s，汇总末行 `RESULT PASS`。
- **PR 头上的自建 CI**（项目约定调整前执行）：PR #668 的 head `ae18ae8` 同样 `RESULT PASS`（覆盖率 82.42%，耗时 579s）。该 head 与候选 `81b85ae` 的提交树相同，squash 合并没有引入额外差异。
- **本机完整自测**（对 `ae18ae8`，发 CI 之前）：`web` 测试加覆盖率（108 个文件、1161 个用例）、`build`、`check:styles`、`web/dist` 无漂移、`go build`、`go vet`、staticcheck v0.8.2、govulncheck v1.9.0、`go test -race -count=1` 全量（整体覆盖率 82.42%）、`go mod verify`、licensecheck、licensebundle 检查，全部通过。本机没有 Docker，`docker compose config` 与 docker-smoke 只在自建 CI 的 docker 作业中执行。
- **回归证据**：3 条新增测试在还原 `web/src` 后失败；去掉全部 `cancelQueries` 会使两个 stale 读取测试失败，去掉读取失败保护会使「保留加载失败提示」测试失败。

### v1.10.2 评审记录

- 对 PR #664 的代码做了一轮 `/code-review`（high）：9 条发现，0 条 `important`。7 条已修、1 条跳过（`.alertNote` 在 390 宽与明暗主题下未核对，在已知缺口中标为待做）、1 条无需改动（补时只补不截的残余，文档已写明并保留）。
- 这些修复没有再做独立评审：维护者要求按最小改动应用这些发现、不重跑评审；验证靠回归测试、变异实验和上面的自测与 CI。

### v1.10.2 Stage 2：GitHub Actions

- **自托管 runner 上的 main push 运行**（run `46381445038`，`81b85ae`）：`web`、`docker` 作业成功，`go` 作业失败，按约定重跑一次仍失败。两次症状相同：`cmd/server` 的 7 个启动类测试报 `open storage: SQLite database is unavailable`，`internal/app` 与 `internal/server` 撞上 40 分钟的 `go test` 超时，`go` 作业内 `scripts` 包的 `TestDockerSmokeProjectIdentityDoesNotDependOnClockAndPID` 失败（与独立的 `docker` 作业无关）。同一棵树在本机、自建 CI 和此前 `ae18ae8` 的 Actions push 运行中都通过，在本机单独复现这些测试也通过。判断为该共享 runner 的环境问题；没能登录那台机器核实根因，失败发生在取消一条已合并分支的过期运行之后，不能排除相关。该问题由 [#671](https://github.com/LeXwDeX/Tribunal/issues/671) 跟踪。
- **GitHub 托管 runner 上的手动运行**：在 `81b85ae` 上用 `workflow_dispatch`（`self_hosted=false`，即 `ubuntu-latest`）运行 `ci.yml`，run `46401482689` 的 go / web / docker 三个作业全部 success（go 约 16 分钟）。阶段 2 以这次运行为准。

### v1.10.2 开发环境验收

开发环境部署镜像 `tribunal:v1.10.1-81b85ae`（Image ID 前缀 `ca6c55a4c773`），由 `main` `81b85ae` 在开发机构建，原地替换上一镜像。镜像 tag 沿用 `v1.10.1` 前缀，对应的发布版本是 v1.10.2。

- **健康与接口**：容器 healthy；`/healthz` 200；`/readyz` 中 database ok、worker ready。
- **迁移**：共 36 个，最大版本 37，与升级前一致。
- **控制台资产**：`index-B2iyZc_l.js` 与 `index-DTxVxVQe.css` 和仓库 `web/dist` 一致。
- **日志**：ERROR 0。

### v1.10.2 Stage 3：生产部署与验收（2026-11-30）

维护者授权后，生产于 2026-11-30 08:49Z 升级到镜像 `tribunal:v1.10.1-81b85ae`（与开发环境同一镜像，Image ID 前缀 `ca6c55a4c773`，由开发机构建后传入生产）。

- **升级方式**：只替换镜像并重启容器，不做数据库备份：本版没有迁移，回退只需改回旧镜像。生产上改动的只有 override 里的镜像 tag，配置文件未改；升级时留下的一份临时回退副本验收后已删除。
- **健康与接口**：容器 healthy，重启次数 0；`/healthz` 200；`/readyz` 中 database ok、worker ready；公网 HTTPS 入口 200，`/readyz` 200。
- **控制台资产**：`index-B2iyZc_l.js` 与 `index-DTxVxVQe.css` 和仓库 `web/dist` 一致。
- **迁移与数据库**：只读核对，共 36 个，最大版本 37，`PRAGMA quick_check` 为 ok。
- **日志**：启动后 3 分钟内 ERROR 0，WARN 0。

### v1.10.2 Stage 4：tag 与 Release

本节随文档合并时尚未执行：`v1.10.2` tag 打在合并本文档的提交上，发布后以该 tag 的 GitHub Actions 结果和 Release 页面为准；与 v1.10.1 的做法一致，tag 提交与阶段 2 的候选 `81b85ae` 之间只差 `CHANGELOG.md`、`README.md`、本文档与 `AGENTS.md` 的改动。tag 推送的 `go` 作业按 `ci.yml` 的条件在 GitHub 托管 runner 上运行（只有推送到 `main` 才用自托管 runner）。

### v1.10.2 已知缺口

- **未验证**：`.alertNote`（`flex: none`）在 390 宽度与明暗主题下的表现、是否产生水平滚动没有核对，评审中该条被跳过。
- **未验证**：真实 GitLab 上非管理员注册预检的耗时对比没有实测，补时只有注入时钟的单元测试覆盖；上游本身慢于 2 秒下限时耗时差仍可能显现，是已接受的残余，下限是代码常量，没有配置项。
- **未验证**：开发与生产环境都没有在真实浏览器中操作已读修复，也没有跑真实评审；真实读屏软件的播报也没有测试。验收只覆盖健康、迁移、资产与日志。
- 写入进行中已读记录读取失败时，焦点会留在页面 `body`，这是设计文档中写明的例外。
- 没有再做独立评审：见上节评审记录。
- 自托管 runner 上 `main` 的 push 运行 `go` 作业目前失败（见阶段 2），根因未核实，由 [#671](https://github.com/LeXwDeX/Tribunal/issues/671) 跟踪；本版阶段 2 的证据来自 GitHub 托管 runner 的手动运行。

### v1.10.2 备份与回退

- 本版没有迁移，可只替换镜像回退：把生产 override 里的镜像 tag 改回 `tribunal:v1.10.1-8b8cac7` 并重启，数据库不受影响。生产上仍保留该镜像以及 `tribunal:v1.10.0-b66a1d4`、`tribunal:v1.9.3-5aadef9`。
- 回退后，本版新增的无时间聚合告警处理、`u:` 键编码和焦点交接丢弃恢复为上一镜像的行为；已写入的 `alert_acks` 记录保持有效。

<a id="v1101-验证状态"></a>

## v1.10.1 验证状态

v1.10.1 于 2026-11-30 定版，是只含修复的补丁版本，汇总 v1.10.0 之后合并的 [#662](https://github.com/LeXwDeX/Tribunal/issues/662)（PR [#664](https://github.com/LeXwDeX/Tribunal/pull/664)，squash `8b8cac7`）：总览告警已读的 5 项边界问题，以及非管理员注册预检统一拒绝的耗时侧信道（补固定最短耗时，默认 2 秒）。完整清单见 [CHANGELOG](../CHANGELOG.md)。本版不新增数据库迁移（迁移文件仍为 `0001`、`0003`–`0037` 共 36 个），没有配置变更。Stage 1–3 的候选为 `main` `8b8cac7`；下述只记录环境中性结果。

### v1.10.1 Stage 1：自建 CI 与本机自测

- PR #664 的 head `65a8230` 已与当时最新 `main`（`c51b509`）对齐，自建 Linux CI 的 go / web / docker 全部 PASS：`RESULT PASS`，语句覆盖率 82.42%，耗时 575s。
- 发 CI 之前在本机对同一 head 跑完项目文档要求的完整自测：`web` 测试加覆盖率（108 个文件、1158 个用例）、`build`、`check:styles`、`web/dist` 无漂移、`go build`、`go vet`、staticcheck v0.8.2、govulncheck v1.9.0、`go test -race -count=1` 全量（整体覆盖率 82.42%）、`go mod verify`、licensecheck、licensebundle 检查，全部通过。本机没有 Docker，`docker compose config` 与 docker-smoke 只在自建 CI 的 docker 作业中执行。

### v1.10.1 评审记录

- **第一轮**（只读独立评审）：0 个 P1；1 个 P2（忙碌无反馈）已修；P3 中焦点目标残留、缓存重建、键编码可撞已修。
- **第二轮**（对抗评审，后端安全与并发、前端缓存语义与无障碍两个视角，互不知晓对方结论）：0 个 P1。已修：写入期间新发起的读取仍可覆盖缓存（P2，补第二次取消读取并加回归测试，去掉后测试失败）；忙碌时无障碍名称仍是旧文案（P2）；补时等待没有上限（时钟回拨会拉长）；runtime 接线没有测试守护默认补时下限；编码单射性的注释补充限定。
- **接受不修**：上游本身慢到超过 2 秒下限时耗时差仍可能显现（补时只补不截，已写入 CHANGELOG 与 HTTP API 设计文档）；读取在写入期间失败后焦点落回 `body`；写入成功后读取失败时焦点交接残留；全部命中项都无法解析时间时水位为 1970；项目级 token 模式的统一拒绝同样补时（有意）；`isPrecheckDenied` 用结构比对识别统一拒绝；并发写入的单槽焦点。

### v1.10.1 Stage 2：GitHub Actions

- GitHub Actions 在 `8b8cac7` 的 main push run `46364981501` 中 go / web / docker 三个作业全部 success。

### v1.10.1 开发环境验收

开发环境部署镜像 `tribunal:v1.10.1-8b8cac7`（Image ID 前缀 `11cffbc9bdf2`），由 `main` `8b8cac7` 在开发机构建，原地替换 v1.10.0 镜像。

- **健康与接口**：容器 healthy；`/healthz` 200；`/readyz` 中 database ok、worker ready。
- **迁移**：共 36 个，最大版本 0037，与升级前一致。
- **控制台资产**：`index-BGIbJLfV.js` 与 `index-DTxVxVQe.css` 和仓库 `web/dist` 一致，脚本包含新的「正在保存」文案。
- **日志**：ERROR 0。

### v1.10.1 Stage 3：生产部署与验收（2026-11-30）

维护者授权后，生产于 2026-11-30 07:46Z 升级到镜像 `tribunal:v1.10.1-8b8cac7`（与开发环境同一镜像，Image ID 前缀 `11cffbc9bdf2`，由开发机构建后传入生产）。

- **升级方式**：只替换镜像并重启容器，不做数据库备份：本版没有迁移，回退只需改回旧镜像。生产上改动的只有 override 里的镜像 tag，配置文件未改；升级时留下的一份临时回退副本验收后已删除。
- **健康与接口**：容器 healthy，重启次数 0；`/healthz` 200；`/readyz` 中 database ok、worker ready；公网 HTTPS 入口 200，`/readyz` 200。
- **控制台资产**：`index-BGIbJLfV.js` 与 `index-DTxVxVQe.css` 和仓库 `web/dist` 一致。
- **迁移与数据库**：只读核对，共 36 个，最大版本 37，`PRAGMA quick_check` 为 ok。
- **日志**：启动后 3 分钟内 ERROR 0，WARN 0。

### v1.10.1 Stage 4：tag 与 Release

本节随文档合并时尚未执行：`v1.10.1` tag 打在合并本文档的提交上，发布后以该 tag 的 GitHub Actions 结果和 Release 页面为准；与 v1.10.0 的做法一致，tag 提交与 Stage 2 的候选 `8b8cac7` 之间只差本文档的改动。

### v1.10.1 已知缺口

- **未验证**：真实 GitLab 上非管理员注册预检的耗时对比（可见与不可见项目的响应时间是否都落在补时下限）没有实测，补时只有注入时钟的单元测试覆盖；缺少非管理员测试账号与可复现的不可见项目。
- **未验证**：真实读屏软件对「保存中…」与「正在保存：…」的播报没有测试；可访问名称只用测试库的角色查询断言。
- **未验证**：开发与生产环境都没有在真实浏览器中操作已读修复，也没有跑真实评审；验收只覆盖健康、迁移、资产与日志。
- **未记录**：生产控制台没有人工浏览器核对记录，也没有各宽度与亮暗主题的截图。其中新增的行内说明 `.alertNote`（`flex: none`）在 390 宽度与明暗主题下的表现、不产生水平滚动，待核对（[#667](https://github.com/LeXwDeX/Tribunal/issues/667) 之后的版本补做）。
- 上节「接受不修」各项仍然存在，其中上游慢于 2 秒下限时耗时差仍可能显现，是已接受的残余。

### v1.10.1 备份与回退

- 本版没有迁移，可只替换镜像回退：把生产 override 里的镜像 tag 改回 `tribunal:v1.10.0-b66a1d4` 并重启，数据库不受影响。生产上仍保留旧镜像 `tribunal:v1.10.0-b66a1d4`（以及更早的 `tribunal:v1.9.3-5aadef9`）。
- 回退后，已读按钮的写入期间表现与预检补时恢复为 v1.10.0 的行为；已写入的 `alert_acks` 记录保持有效。

<a id="v1100-验证状态"></a>

## v1.10.0 验证状态

v1.10.0 于 2026-11-27 定版，汇总 v1.9.2 之后合并的修复与变更，完整清单见 [CHANGELOG](../CHANGELOG.md)。本批合并的 PR 包括：控制台视觉改版遗留缺口（[#657](https://github.com/LeXwDeX/Tribunal/issues/657)，PR [#658](https://github.com/LeXwDeX/Tribunal/pull/658)，squash `0cf6784`）、非管理员注册预检统一拒绝（[#655](https://github.com/LeXwDeX/Tribunal/issues/655)，PR [#659](https://github.com/LeXwDeX/Tribunal/pull/659)，squash `c5de022`）、总览告警「已读」（[#656](https://github.com/LeXwDeX/Tribunal/issues/656)，PR [#660](https://github.com/LeXwDeX/Tribunal/pull/660)，squash `b66a1d4`），以及 CHANGELOG 列出的更早合并项（例如 [#653](https://github.com/LeXwDeX/Tribunal/issues/653) 对应的 PR [#654](https://github.com/LeXwDeX/Tribunal/pull/654)）。本批新增迁移 `0037_alert_acks`（只追加 `alert_acks` 表，没有 down migration），迁移文件为 `0001`、`0003`–`0037` 共 36 个。Stage 1–3 的候选为 `main` `b66a1d4`（PR #660 的 squash 提交）；下述只记录环境中性结果。

### v1.10.0 Stage 1：自建 CI

各 PR 的 head 均已与当时最新 `main` 对齐后运行自建 Linux CI，go / web / docker 全部 PASS：

| PR | head | 结果 | 语句覆盖率 | 耗时 |
|---|---|---|---|---|
| #658 | `8fb7532` | `RESULT PASS` | 82.32% | 278s |
| #659 | `d17eee1` | `RESULT PASS` | 82.41% | 567s |
| #660 | `0e4d1a4` | `RESULT PASS` | 82.41% | 612s |

### v1.10.0 评审记录

- **#655（PR #659）**：对抗评审无 P1。一项 P2：校验超时与预检缓存的时延差异可能暴露共享 bot 对项目的可见性（既有行为，非本次引入），作为后续事项推迟处理。
- **#656（PR #660）**：两轮评审，修复后无 P1。5 项 P3 推迟处理：写入与进行中的重新拉取之间存在竞态（建议在写入前 `cancelQueries`）；写入成功会清除读取失败提示；命中项缺少时间戳时已读水位退化；provider ID 含有不符合 key 模式的字符时无法标记已读；写入后焦点会从正文移走。

### v1.10.0 Stage 2：GitHub Actions

- GitHub Actions 在 `b66a1d4` 的 main push run `45949391291` 中 go / web / docker 三个作业全部 success。

### v1.10.0 开发环境验收

开发环境部署镜像 `tribunal:v1.10.0-b66a1d4`（Image ID 前缀 `eb78e1654d6a`），由 `main` `5aadef9` 构建的未定版镜像原地升级。

- **健康与接口**：容器 healthy；`/healthz` 200；`/readyz` 中 database ok、worker ready。API token 冒烟：`/me`、`/projects`、`/reviews`、`/stats` 均 200。
- **迁移**：共 36 个，最大版本 0037，`alert_acks` 表存在。
- **控制台资产**：`index-BjHSnXmT.js` 与 `index-CMvUg5r5.css` 和仓库 `web/dist` 一致。
- **日志**：ERROR 0。
- **接口授权**：`/api/v1/alert-acks` 用 API token 访问返回 403，未认证返回 401，符合设计（仅限浏览器会话）。
- **浏览器核对**：控制台只能经 GitLab OAuth 由人登录，agent 未做浏览器核对；由维护者在生产部署上人工核对（见 Stage 3）。

### v1.10.0 Stage 3：生产部署与验收（2026-11-27）

生产于 2026-11-27 06:21Z 升级到镜像 `tribunal:v1.10.0-b66a1d4`。

- **升级前备份**：停服后做一致性备份（数据库与 overlay 压缩、工作区 tar、compose override、旧镜像 ID，并有校验和）；验收通过后按备份策略删除备份，不留长期备份。
- **健康与接口**：容器 healthy，重启次数 0；`/healthz` 200；`/readyz` ok；公网 HTTPS 入口 200。
- **控制台资产**：与仓库 `web/dist` 一致。
- **迁移**：只读核对，共 36 个，最大版本 0037，`alert_acks` 表存在。
- **启动日志**：ERROR 0；仅有既有的 `feedback collection failed`（`error_class=not_found`，针对一个旧 MR）WARN。
- **配置**：未改动。
- **人工核对**：维护者登录生产控制台目测，总览告警「已读」操作可点击、行为正常。未逐项记录 1440 / 390 / 320 宽度与亮暗主题的截图。

### v1.10.0 已知缺口

- #657 各宽度、亮暗主题的逐项视觉核对没有截图记录，只有维护者的人工目测结论。
- 推迟处理的 #655 的 P2 时延侧信道，以及 #656 的 5 项 P3，由 [#662](https://github.com/LeXwDeX/Tribunal/issues/662) 跟踪。

### v1.10.0 备份与回退

- 迁移 `0037` 没有 down migration。完整回退需要恢复升级前快照并启动匹配的旧镜像，按 [通用升级与回滚步骤](operations.md#通用升级与回滚步骤) 执行；`0037` 的回退行为见运维文档的迁移说明。
- 升级前生产运行的旧镜像仍保留，仅用于镜像级回退；只替换镜像时 `alert_acks` 表保留但不再被读取，总览告警恢复为全部显示。升级前的备份已按备份策略在验收后删除，因此需要完整回退时必须先重新取得一致性快照；这不是已有快照的回退。

<a id="v191-验证状态"></a>

## v1.9.1 验证状态

v1.9.1 于 2026-11-20 定版，是 v1.9.0 之后的补丁版本，只含一个修复：启动时自愈 [#457](https://github.com/LeXwDeX/Tribunal/issues/457)（v1.5.0）之前写入的过期 ignore 阻断状态（[#618](https://github.com/LeXwDeX/Tribunal/issues/618)，PR [#620](https://github.com/LeXwDeX/Tribunal/pull/620)），详见 [CHANGELOG](../CHANGELOG.md)。本版不新增迁移，生产 schema 仍为 36。Stage 1–3 的候选为 `main` `654059e`；下述只记录环境中性结果。

### v1.9.1 Stage 1：自建 CI

- 自建 Linux CI 在 PR head `95f24f2` 上 `RESULT PASS`：go / web / docker 全部 PASS，语句覆盖率 **82.30%**，耗时 648s（run `20261120T005320-95f24f2910ca`）。squash 合并后的 `654059e` 与 `95f24f2` 的文件树完全相同。

### v1.9.1 Stage 2：GitHub Actions

- GitHub Actions 在 `654059e` 的 main push run `44573194645` 中 go / web / docker 三个作业全部 success。

### v1.9.1 开发环境验收

开发环境部署镜像 `tribunal:v1.9.1-654059e7a008`（Image ID 前缀 `a73f2e045915`）。

- **健康与接口**：容器 healthy；`/readyz` ok。
- **启动自愈**：开发环境没有处于过期状态的项目，启动自愈按预期未排队任何刷新。

### v1.9.1 Stage 3：生产部署与验收（2026-11-20）

生产运行镜像 `tribunal:v1.9.1-654059e7a008`（Image ID 前缀 `a73f2e045915`，由提交 `654059e` 构建）。

- **健康与接口**：容器 healthy，未重启、无 OOM；`/readyz` ok；公网入口 HTTP 200。
- **控制台资产**：前端 `index.html` 与仓库 `web/dist` 一致。
- **启动日志**：ERROR 0；1 条既有 `feedback collection failed`（`error_class=not_found`）WARN，与 v1.9.0 记录的同类，不影响启动或评审。
- **自愈**：启动后 15 个项目中有 5 个记录了 `stale ignore block refresh enqueued`，这 5 次刷新全部完成：工作区 `index_sha` 与 `base_sha` 一致、`last_error` 已清空；没有排队任务残留。`last_refresh_at` 不变，因为自愈刷新不重新生成上下文（该时间戳记录的是上下文生成时间）。

### v1.9.1 已知缺口

- 沿用 [v1.9.0 已知缺口](#v190-已知缺口) 中尚未验证或未修复的项，本版没有处理：目标分支不是默认分支的 MR 的真实评审（BLOCKED）；两个目标图谱同时索引的并发成本与一次完整真实评审中的目标图谱路径（部分验证）；上游 codebase-memory-mcp 共享 daemon 的缺陷（未修复）。
- **部分验证**：手动刷新遇到过期状态时改为重建索引（不再改写成 `index: code graph indexing failed`），只有单测覆盖；真实部署中的 5 个过期项目都由启动自愈治愈，手动刷新路径没有实际触发。
- 仓库 `.gitlab-review.yml` 仍追加 ignore 规则（因而仍受限）的项目：启动自愈只看平台默认与项目设置、不访问 GitLab，所以每次启动都会为这类项目多排队一次不建索引的刷新。这是设计取舍，见 [ignore 策略与索引](operations.md#ignore-策略与索引)。

### v1.9.1 备份与回退

- 受支持的回退按 [通用升级与回滚步骤](operations.md#通用升级与回滚步骤) 执行：恢复升级前的数据库与全部工作区快照，并启动匹配的旧镜像；只替换镜像不是受支持的回退路径，本版没有迁移也不改变这一点。
- 本次生产升级前同样没有做停服一致性快照（本版无迁移，schema 仍为 36），因此没有可用的受支持回退路径。升级前生产运行的镜像 `tribunal:v1.9.0-cb8a7e8e42e0` 仍然保留，仅作参考。
- 代码层面的兼容性判断（不是回退流程）：自愈写入的是工作区 `index_sha` 与 `last_error`，v1.9.0 读取同样的字段、语义不变。

<a id="v190-验证状态"></a>

## v1.9.0 验证状态

v1.9.0 于 2026-11-20 定版，汇总 v1.8.0 之后合并的 8 个 PR，完整清单见 [CHANGELOG](../CHANGELOG.md)：控制台视觉改版（[#601](https://github.com/LeXwDeX/Tribunal/issues/601)，PR [#602](https://github.com/LeXwDeX/Tribunal/pull/602)）、普通轮次损坏工具调用可恢复（[#605](https://github.com/LeXwDeX/Tribunal/issues/605)，PR [#606](https://github.com/LeXwDeX/Tribunal/pull/606)）、索引身份缺口合并与中文未完成原因（[#603](https://github.com/LeXwDeX/Tribunal/issues/603)，PR [#607](https://github.com/LeXwDeX/Tribunal/pull/607)）、未完成摘要按结构化信号计数（[#608](https://github.com/LeXwDeX/Tribunal/issues/608)，PR [#609](https://github.com/LeXwDeX/Tribunal/pull/609)）、共享表格规范与用户详情抽屉重新设计（[#610](https://github.com/LeXwDeX/Tribunal/issues/610)，PR [#611](https://github.com/LeXwDeX/Tribunal/pull/611)）、评审的目标提交代码图谱、默认分支同步与 wrapper 运行时目录回退（[#604](https://github.com/LeXwDeX/Tribunal/issues/604)，PR [#612](https://github.com/LeXwDeX/Tribunal/pull/612)）、服务器连接被中断的 MCP 调用可重试（[#613](https://github.com/LeXwDeX/Tribunal/issues/613)，PR [#614](https://github.com/LeXwDeX/Tribunal/pull/614)）、默认配置为 `validate` 与 `verify` 授权 `list_projects`（[#615](https://github.com/LeXwDeX/Tribunal/issues/615)，PR [#616](https://github.com/LeXwDeX/Tribunal/pull/616)）。本批不新增迁移，生产 schema 仍为 36。Stage 1–3 的候选为 `main` `cb8a7e8`；下述只记录环境中性结果。

### v1.9.0 Stage 1：自建 CI

- 自建 Linux CI 在 `cb8a7e8` 上 `RESULT PASS`：go / web / docker 全部 PASS，语句覆盖率 **82.30%**，耗时 263s（run `20261120T000429-cb8a7e8e42e0`）。

### v1.9.0 Stage 2：GitHub Actions

- GitHub Actions 在 `cb8a7e8` 的 main push run `44551898867` 中 go / web / docker 三个作业全部 success。

### v1.9.0 开发环境验收

开发环境部署镜像 `tribunal:v1.9.0-cb8a7e8e42e0`（Image ID 前缀 `f833d339a02a`）。

- **健康与接口**：容器 healthy；`/healthz` 与 `/readyz` ok；启动日志无 ERROR。
- **#615 升级语义**：更新挂载配置后，`validate` 与 `verify` 的平台绑定含 `list_projects`，与 [CHANGELOG](../CHANGELOG.md) 对 #615 升级方式的描述一致。
- **BLOCKED**：目标分支不是默认分支的 MR 的真实评审（应得到目标图谱，dossier 的 `workspace_provenance.index_source` 为 `run`）未在开发环境执行。缺有效的测试凭据和可新开 MR 的账号，需人工补齐后补做。

### v1.9.0 Stage 3：生产部署与验收（2026-11-20）

生产运行镜像 `tribunal:v1.9.0-cb8a7e8e42e0`（Image ID 前缀 `f833d339a02a`，由提交 `cb8a7e8` 构建）。

- **健康与接口**：容器 healthy；`/healthz` 与 `/readyz` ok；公网入口 HTTP 200。
- **迁移与数据**：本版无新迁移，schema 仍为 36。
- **控制台资产**：前端资产（`index.html` 及其引用的 js/css）与仓库 `web/dist` 一致。
- **启动日志**：ERROR 0；1 条既有 `feedback collection failed`（`error_class=not_found`）WARN 为历史 publication 对应讨论已不存在的既有良性反馈采集行为（与 v1.8.0 记录的同类），不影响启动或评审。
- **配置**：生产挂载配置已更新，`validate` 与 `verify` 含 `list_projects`；其余沿用生产自己的本地配置选择。
- **平台回归**：配置状态 `applied`、无需重启；`primary` 提供方连通测试 ok（约 1s）；内置 `codebase-memory` 服务器与各块绑定按挂载配置生效。
- **目标图谱手工索引回归**：在生产容器内以服务用户、按目标图谱的目录深度（`$HOME/run` 为 111 字节，wrapper 回退到 `/tmp/tcbm-<uid>/<哈希>`），对三个真实项目的 base checkout 各做一次完整索引，均在 10 分钟上限内完成：约 260MB 工作区 5s（图谱 5.9MB），约 370MB 工作区 32s（图谱 193MB），最大的约 17GB 工作区（含镜像与上下文）137s（图谱 345MB）；索引后 `list_projects` 与 `search_graph` 正常返回。本回归只直接运行索引命令，没有走评审路径（`index_source`、`graphs/<runID>` 清理与降级告警），也未触及 10 分钟上限与 2 个并发名额。期间容器保持 healthy、无 OOM、无重启，索引结束时容器内存约 1.1GiB（上限 2GiB）。回归用的临时图谱目录与 `/tmp` 运行时目录在验证后已删除。

### v1.9.0 已知缺口

- **BLOCKED**：目标分支不是默认分支的 MR 的真实评审（`index_source` 为 `run`）未在开发环境执行；原因见上文「v1.9.0 开发环境验收」。
- **部分验证**：目标图谱的索引成本与长 `HOME` 的 `/tmp` 回退已在生产容器内对三个真实仓库手工测量（见上文 Stage 3）；两个目标图谱同时索引的并发成本，以及一次完整真实评审中的目标图谱路径，未在真实部署下测量。
- **已知缺陷（[#618](https://github.com/LeXwDeX/Tribunal/issues/618)，下一版本修复）**：[#457](https://github.com/LeXwDeX/Tribunal/issues/457)（v1.5.0）之前登记或刷新的项目，工作区可能仍留着旧规则写入的 `index: blocked by ignore policy`、没有共享索引，直到默认分支上有新的 push 才会恢复。生产回归中 15 个项目里有 5 个处于这种状态。v1.9.0 下这类项目的评审仍可用（每次评审为目标提交建立目标图谱），但每次都要付出完整索引的成本；控制台把它们显示为按 ignore 策略跳过索引。（已在 [v1.9.1](#v191-验证状态) 修复）
- **上游缺陷（未修复）**：codebase-memory-mcp 0.12.1 的共享 daemon 在并发负载下，客户端带着未完成的请求断开会使 daemon 退出并断开所有会话。缺陷在上游，本版没有修复；[#613](https://github.com/LeXwDeX/Tribunal/issues/613) 只通过模型重试与缺口推迟结算缓解。

### v1.9.0 备份与回退

- 受支持的回退按 [通用升级与回滚步骤](operations.md#通用升级与回滚步骤) 执行：把升级前的数据库与全部工作区快照恢复到新的空卷，隔离入站与出站，再用匹配的旧镜像、配置和原主密钥启动；只替换镜像不是受支持的回退路径，本版没有迁移也不改变这一点。
- 本次生产升级前没有做停服一致性快照（本版无迁移，schema 仍为 36），因此无法按上述流程回退到升级前的状态。升级前生产运行的镜像 `tribunal:v1.8.0-b440ffea67e0` 仍然保留（由 v1.8.0 之后的 `main` `b440ffe` 构建，即 #609 合并后的提交，在 v1.8.0 定版后部署）；需要回退时，先停服备份当前数据库与全部工作区，再按上述流程的隔离要求评估是否换回该镜像。
- 升级用的临时配置副本在验收通过后删除。

<a id="v180-验证状态"></a>

## v1.8.0 验证状态

v1.8.0 于 2026-11-19 定版，汇总 2026-11-18/19 的全系统审查修复（[#510](https://github.com/LeXwDeX/Tribunal/issues/510)–[#552](https://github.com/LeXwDeX/Tribunal/issues/552)）与后续跨 PR 复核修复，完整清单见 [CHANGELOG](../CHANGELOG.md)。本批新增迁移 `0035_project_revision`（[#517](https://github.com/LeXwDeX/Tribunal/issues/517)，项目设置 revision）与 `0036_stream_revisions`（[#531](https://github.com/LeXwDeX/Tribunal/issues/531)，评审事件流增量计数器），两者均为 append-only、没有 down migration，生产 schema 由 34 升至 36。Stage 1–3 的候选为 `main` `f886e59`；下述只记录环境中性结果。

### v1.8.0 Stage 1：自建 CI

- 自建 Linux CI 在 `f886e59` 上 `RESULT PASS`：go / web / docker 全部 PASS，语句覆盖率 **82.02%**，耗时 261s（run `20261119T122852-f886e5901e37`）。

### v1.8.0 Stage 2：GitHub Actions

- GitHub Actions 在 `f886e59` 的 main push run `44458453121` 中 go / web / docker 三个作业全部 success。

### v1.8.0 Stage 3：生产部署与验收（2026-11-19）

生产运行镜像 `tribunal:v1.8.0-f886e5901e37`（Image ID 前缀 `f95d5fa7d46e`，由提交 `f886e59` 构建）。

- **健康与接口**：容器 healthy；`/healthz` 与 `/readyz` ok；公网入口 HTTP 200。
- **迁移与数据**：迁移 `0035`/`0036` 应用后 schema 36；在线副本 `PRAGMA integrity_check` 为 ok。
- **控制台资产**：前端资产与仓库 `web/dist` 一致。
- **启动日志**：ERROR 0；5 条既有 `feedback collection failed`（`error_class=not_found`）WARN 为历史 publication 对应讨论已不存在的既有良性反馈采集行为，不影响启动或评审。

### v1.8.0 已知缺口

- **BLOCKED**：「旧二进制中断、新二进制恢复」的真实环境演练未执行（缺隔离部署环境）；恢复路径只有单测覆盖，不代替跨二进制升级演练。

### v1.8.0 备份与回退

- 升级前停服一致性备份在验收通过后按规则删除；旧镜像 v1.7.1（`tribunal:v1.7.1-440bdbf0f922`）保留，仅支持镜像级回滚。
- schema 36 不可逆（没有 down migration），完整回退需恢复升级前快照并启动匹配的旧镜像。

<a id="v150-验证状态"></a>

## v1.5.0 验证状态

Stage 1–3 的候选为 `main` `e2044ef`：Milestone 8 的 8 个 Issue（[#453](https://github.com/LeXwDeX/Tribunal/issues/453)–[#459](https://github.com/LeXwDeX/Tribunal/issues/459)、[#466](https://github.com/LeXwDeX/Tribunal/issues/466)）已全部合并。发布 tag `v1.5.0` 指向 `df8d08a`（在 `e2044ef` 之后合并 PR #471 的发布文档与 PR #472 的 opt-in 渲染测试夹具修正），生产部署镜像由该 tag commit 构建。下表按四个阶段记录 v1.5.0 的验证状态。DEV 回归共 9 项，8 项 PASS；第 9 项为真实 GitLab opt-in 渲染测试，结果为 4 个 FAIL、2 个 SKIP，不计 PASS。未执行、受限或待用户执行的项明确标为 **BLOCKED** 或 **待用户执行**，不写成 PASS。

### v1.5.0 四阶段检查表

| 检查项 | 状态 | 证据 / 原因 |
|---|---|---|
| Stage 1：8 个 PR 的自建 CI | PASS | 8 个 PR 的 head 各自 `go`/`web`/`docker` 全部 PASS，`summary.txt` 末行 `RESULT PASS`，覆盖率均不低于 70% |
| Stage 1：`main` `e2044ef` 全量自建 CI | PASS | run dir `ci/runs/20261114T190534-e2044ef8cfab`：`go`/`web`/`docker` 全部 PASS，go 语句覆盖率 **81.90%**（32935/40212，最低要求 70%），耗时 210s，`RESULT PASS` |
| Stage 2：8 个 PR 的 GitHub 必需检查 | PASS | 8 个 PR 的必需检查全部成功；合并历史见 `main` 线性历史与 CHANGELOG |
| Stage 2：#467 间歇失败复核 | PASS | 首跑 run `43579696989` 的 `go` job 有两个与本改动无关的负载型间歇失败：`cmd/server` 的 `TestStartupEphemeralSessionKeyWarning/legacy` 报 SQLite database is unavailable；`internal/llm` 的 `TestRegistryEnforcesMaxConcurrency` 报 max concurrency exceeded: 3。同 commit `e8bccdbe` 重跑 run `43579708691` 的 `go`/`web`/`docker` 全部成功。runner 上 `internal/app`/`internal/server` 耗时 609s/305s，远高于本地 403s/147s，符合负载下的间歇失败特征 |
| 迁移演练：脱敏生产副本顺序应用 `0031`→`0034` | PASS | schema 从 30/29 变为 **max=34 / 行数=33**（版本 2 历史缺失）；`PRAGMA integrity_check` 为 **ok**；7/7 历史行 `final_body_ready=0`；`publications` 19、`findings` 17、`workflows` 25 零变化；6 条已发布 summary note（103772/103779/103934/105145/105271/106713）保留；`llm_call_daily` 回填 12 行、sum 逐位无损（52,573,506 in / 842,343 out）；`webhook_deliveries` 167 行不变（11 行回填 `mr_iid`，156 行保持 0） |
| 升级后未接管已发布 summary（GitLab 回读） | BLOCKED | 副本凭据已清空，无法通过 GitLab 只读回读证明「没有对 6 条 summary note 发起更新」。可证明的是：本地无新 job、无 publication/status 变更（`max(updated_at)` 仍为 2026-11-13T08:53:22，早于启动）、无更新日志；自愈扫描为 1 小时 ticker，观察窗口内未运行 |
| Stage 3：DEV 回归 1/8，ignore 基线下索引、上下文与 MCP 真正生效 | PASS | 镜像 `tribunal:v1.5.0-e2044ef`、独立实例端口 18421。dossier `context_docs_len=2480`、`mcp_eligible=true`；workspace `state=ready` 且 `last_error=NULL`；MCP daemon 日志 11 次 `tools/call`（list_projects 3、search_graph 3、get_architecture/index_status/query_graph/trace_path/check_index_coverage 各 1）；无 `index: blocked by ignore policy` |
| Stage 3：DEV 回归 2/8，不再被 30 回合截断 | PASS | `budget={max_turns:0, deadline:30m, max_tokens:0}`；explore 实测 max(turn)=24（MR17）与 15（MR32），全部节点 completed 并提交；201 个变更文件的 MR32 整体 PASS，用时 232,041ms；无 `no_submit`/`budget_exhausted`。如实注明：真实运行未出现超过 30 回合的节点，「超过 30 后提交」分支未被真实触发，由 `internal/agent` 定向测试覆盖 |
| Stage 3：DEV 回归 3/8，评论无内部节点 ID 或英文诊断 | PASS | 扫描 MR17 的 96 条与 MR32 的 3 条 note，`cr.p1\|rv.p1\|verify.N\|did not complete\|lane \|executor_error` 命中 0 |
| Stage 3：DEV 回归 4/8，计数与截断呈现 | PASS | MR17 显示「共 33 条问题，裁决发布 33 条（行内 23 条，仅汇总 0 条，另有 10 条并入相关描述）」；MR32 显示「共 2 条问题，裁决发布 2 条（行内 1 条，仅汇总 1 条）」；MR32 出现 115 rune、以「…」结尾的截断标题 |
| Stage 3：DEV 回归 5/8，控制台配置保存 | PASS | `PATCH /api/v1/config/overlay` 返回 200、`changed=true`、`restart_required=true`；overlay 目录权限 700、文件 600 |
| Stage 3：DEV 回归 6/8，详情返回范围与降级字段 | PASS | 详情返回 `scope`、`generated_files=1`、`generated_paths=["package-lock.json"]`、`material_warnings`；无降级时按 `omitempty` 省略 |
| Stage 3：DEV 回归 7/8，webhook 投递聚合与访问过滤 | PASS | 错误 secret 的真实 webhook 返回 401 后聚合为 `deliveries=1, rejected=1, rejected_invalid_secret=1`；无授权 viewer 查询返回空列表，带他人 `project_id` 返回 404 |
| Stage 3：DEV 回归 8/8，终态 MR 不再每 5 分钟产生 status job | PASS | MR17 `version=applied_version=5`，完成后两个对账 tick 新增 0 个 status job；升级演练实例 7 条终态行启动后同样新增 0 个 |
| Stage 3：真实 GitLab opt-in 渲染测试（4 个 FAIL） | BLOCKED | `TestGitLabRenderedOneLineReferencesAndLiteralText`、`TestGitLabRenderedMalformedFencesCannotHideFindings`、`TestGitLabRenderedBodyAndSuggestionCannotHideLaterContent`、`TestGitLabRenderedNestedFenceAndEscapedBacktickAreSafe` 失败。判定为测试夹具陈旧（#456 本地化后，渲染器合法输出 `<details><summary>证据</summary>`，与 blanket `!Contains("<details>")` 判据冲突），**非运行时回归**；已开 [#470](https://github.com/LeXwDeX/Tribunal/issues/470) 跟踪修正。这些测试由 `TRIBUNAL_TEST_GITLAB_MARKDOWN=1` 门控，在 CI 中一律 skip，故长期未暴露 |
| Stage 3：真实 GitLab opt-in 渲染测试（2 个 SKIP） | BLOCKED | `TestGitLabRenderedUnmatchedTildesDoNotLink`（沙盒项目无 `bug` label）、`TestGitLabRenderedGLIssueReferenceIsLiteral`（缺 `TRIBUNAL_TEST_GITLAB_ISSUE_PROJECT`/`TRIBUNAL_TEST_GITLAB_ISSUE_IID`）。skip 不计 PASS |
| Stage 3：指定 GitLab 项目的真实依赖检查 | BLOCKED | `acceptance/gitlab.env` 的 `GITLAB_TEST_TOKEN` 已过期（401），指定项目 1350 的相关检查无法执行，需人类提供新 token；DEV 回归改用有效的 `sandbox.env`（沙盒项目 1353）完成 |
| Stage 3：DeepSeek thinking + tools 契约 | BLOCKED | 未用真实凭据验证；`docs/operations.md` 自身标为 BLOCKED |
| 全局：生产规模负载 | BLOCKED | 未压测 |
| Stage 4：生产部署 | PASS | 镜像 `tribunal:v1.5.0-df8d08a`，ID `sha256:0a526b39b7974bb75a1989b73615d2ba2ac20366f4fdef7cd23d2e987e5e465a`，在 DEV 机以 tag commit 干净 checkout 构建（`git describe --tags --exact-match` = `v1.5.0`、工作区干净、迁移到 `0034`、assets `index-BWWQ8olv.js`）；**生产未构建**。`docker save` 的 tar sha256 `29b841a6b2d2f634d9d829e00399b51a8066487f11b29fb7847be7712dc72d94`，生产 `sha256sum -c` **OK** 后 `docker load`，镜像 ID 与 DEV 一致。停容器后做一致性备份：`data.tar.gz` 2,914,610,911 字节、sha256 `eeea787cda300f8c0004d53263c0f16fd7f57aff1c8c17a6a52388014deaf686`，备份内 DB `integrity_check=ok`、schema 30/29、publications/findings/workflows = 19/17/25；另备份 server.docker.yaml / compose.override.yaml / compose.yaml / .env(0600) / old-image-id / old-container-labels。**双重防护消除静默降级陷阱**：① 部署目录 `src` 替换为 tag commit 干净 checkout（此前是 v1.2.0 源码，与运行镜像 v1.4.0 错配）；② 移除 compose override 的整个 `build:` 段（原指向仅存在于旧源码的 `Dockerfile.cache`），image 固定为 `v1.5.0-df8d08a`，保留 dns/logging/cpus 2.0/mem_limit 2g。`docker compose config --quiet` 通过，启动用 `up -d --no-build --pull never`。替换前把现配置复制进新 checkout，逐项核对保留 `auth.bootstrap_admins`、`providers.primary.max_tokens: 64000`、`reasoning.effort: max`、`profiles.default.budget {deadline: 30m, max_tokens: 0}`、skills `blocks: [code-review, review]`、MCP `verify: [get_code_snippet]`；未改动模型参数（`context_window`/`preserve_reasoning_content` 的建议需先确认网关行为，留作后续） |
| Stage 4：健康检查（`/healthz`、`/readyz`） | PASS | 容器 `Up (healthy)`，镜像 digest 与 DEV 一致；`/healthz` **200**，`/readyz` = `{"database":"ok","status":"ready","worker":"ready"}`，**公网 HTTPS 入口 200**；启动日志出现 `OAuth login is enabled` 与 `server listening`，**0 WARN / 0 ERROR**；资源 53.21MiB / 2GiB、CPU 0.47%。新端点已路由（未认证返回 **401 而非 404**）：`/api/v1/webhook-deliveries`、`/api/v1/stats/reviews`、`/api/v1/config/status`、`/api/v1/stats`；控制台 assets 与 tag commit 一致（`index-BWWQ8olv.js` / `index-DB_vx7uL.css`） |
| Stage 4：schema=34 回读 | PASS | `schema_migrations` **max=34、count=33**，版本集合 `1,3..34`（版本 2 历史缺失）；`PRAGMA integrity_check` = **ok**。业务数据零变化：publications 19 / findings 17 / workflows 25，7 个项目完好，历史 review verdicts 仍为 13 INCOMPLETE + 1 PASS。**`review_status` 7 行全部 `final_body_ready=0`**，state 分布 INCOMPLETE 1 + cancelled 6 不变，状态 worker 不会按 summary 标记接管已发布 summary（GitLab 只读回读仍受凭据限制，见上方 BLOCKED 行）；**6 条已发布 summary note 全部保留**：106713、105271、103934、105145、103779、103772。`llm_call_daily` 12 行，回填 `sum(input_tokens)=52,573,506`、`sum(output_tokens)=842,343`，与升级前 `llm_calls` 总量**逐位相同**；`llm_call_latency_daily` 1352 行、`llm_call_error_daily` 3 行、`feedback_collection_state` 1 行、`workspace_capacity` 1 行；`webhook_deliveries` 167 行不变，其中 11 行回填 `mr_iid`（有 job 的 enqueued）、156 行保持 0（历史 ignored/rejected 无 job，控制台显示「未知 MR」）。**`discussion_intents` 由 35 降为 13**：[#466](https://github.com/LeXwDeX/Tribunal/issues/466) 的孤儿清理在生产真实删除了已删项目遗留的 22 条。**对账降频生效**：启动后新增 `review.status` job = **0**（升级前每 5 分钟约 7 个） |
| Stage 4：沙盒项目端到端自测 | 待用户执行 | 部署与自动化验证已完成并通知用户；用户明确表示生产发布后由其本人测试，**不写成 PASS**。已完成的等价自动化证据（DEV 回归 8/9 PASS）：ignore 基线下 dossier `context_docs_len=2480`、`mcp_eligible=true`、MCP daemon **11 次 `tools/call`**；201 个变更文件的 MR 整体 PASS、232,041ms；扫描 99 条 note，内部节点 ID/英文诊断命中 **0**；终态 MR 完成后两个对账 tick 新增 **0** 个 status job |

状态口径：

- **PASS**：有可复核证据且通过。
- **BLOCKED**：未执行、环境或凭据受限，或结果为 FAIL/SKIP 而不能计为 PASS；均写明原因。
- **待用户执行**：部署与自动化验证已完成，端到端自测由用户执行；不计为 PASS。

**迁移与回退**：v1.5.0 新增 `0031`–`0034`，均为 append-only、没有 down migration；生产升级前 schema=30，升级后 max=34、行数=33（版本 2 历史缺失）。回滚需恢复升级前一致性快照并启动匹配的旧镜像，不能只回退镜像。通用边界见[迁移与回退边界](#迁移与回退边界)。

### v1.5.0 DEV 发布记录

持久 DEV 实例由 v1.3.0 原地升级到 v1.5.0（镜像 `tribunal:v1.5.0-df8d08a`）：schema **28/27 → 34/33**，`PRAGMA integrity_check` 为 **ok**，**77 个 workflows、3 个项目全部保留**。

- 停容器后做一致性备份（首次运行中打包可能不一致，已重做），备份内 DB `integrity_check=ok`、schema 28/27。
- 升级后 `/healthz` **200**、`/readyz` 全部 ok、未认证 API 返回 **401**；控制台 assets 为 `index-BWWQ8olv.js` / `index-DB_vx7uL.css`。
- 新表全部建立并回填：`llm_call_daily` 13 行、`llm_call_latency_daily` 2610 行、`llm_call_error_daily` 0 行、`feedback_collection_state` 1 行、`workspace_capacity` 1 行；`review_status` 含 `final_body`/`final_body_ready`/`last_verified_at`，`webhook_deliveries` 含 `mr_iid`。
- **新可观测性立即生效**：启动后日志出现 `WARN webhook health check failed project_id=1350 error_class=internal` 与 `catch-up could not list open merge requests`，对应 token 过期的项目；此前该类失败静默，不产生可见告警。

### v1.5.0 清理记录

- 生产机：删除已被取代的 `pre-v1.4.0` 备份（628M）与冗余旧源码副本 `src.pre-v1.5.0`（11M，v1.2.0，Git 中已有）；**保留最新一份 `pre-v1.5.0` 备份**（2.8G），它是不可逆迁移的唯一 DB 回滚路径，升级前备份只保留这一份。部署目录最终为 `backups/`、`compose.override.yaml`、`registration.json`、`scripts/`、`src/`。
- DEV 机：删除升级前备份（15M）、**脱敏生产库副本与演练目录**（7.6M，含生产业务数据，不应留在测试机）、临时构建 checkout（36M）、临时回归 compose/配置；保留证据日志。删除被取代的中间镜像 `tribunal:v1.5.0-e2044ef`，未执行全局 prune。
- 两端临时目录中的镜像 tar 与 bundle、本机临时 bundle 已删除。
- 回滚镜像保留：生产机 `v1.4.0-acbd90d`、`v1.3.0`×3、`v1.2.0`；DEV 机同集合加 `v1.5.0-df8d08a`。

本节只记录实际做过的验证，不把 DEV 回归或迁移演练结果扩大为生产验收；Stage 4 的部署、健康检查与 schema 回读已有生产实测结果，沙盒项目端到端自测待用户执行。

<a id="v171-验证状态"></a>

## v1.7.1 验证状态

v1.7.1 于 2026-11-17 发布，内容只有把项目协议切换为 Apache License 2.0（[#506](https://github.com/LeXwDeX/Tribunal/issues/506)，PR [#507](https://github.com/LeXwDeX/Tribunal/pull/507)），不改变代码行为、依赖、数据库 schema 或第三方许可证记录；已发布版本（含 v1.7.0 及更早）仍按其发布时的 MIT 条款授权。合并提交为 `440bdbf`（squash），发布 tag `v1.7.1` 指向本次文档提交。下述只记录环境中性结果。

### v1.7.1 本地与 CI 验证

- **许可证文件**：`LICENSE` 为 Apache License 2.0 官方全文，仅附录版权行填为 `Copyright 2026 Lex`；官方文本 sha256 前缀 `cfc7749b…23d30`；未新增 `NOTICE`。
- **本地检查**：`go build ./...`、`go vet ./...`、`licensecheck`（65 modules / 1 bundled skill / 1 bundled executable）、`licensebundle -check`（up to date）、`go test ./scripts/ -count=1`（ok，116.2s）通过。
- **文档检查**：全仓 Markdown 的相对链接与页内锚点校验通过，0 断链。
- **CI**：自建 Linux CI 在合并提交 `440bdbf` 上 `RESULT PASS`（go / web / docker 全部 PASS，语句覆盖率 81.91%，238s）；GitHub PR #507 的 6 项检查全部 SUCCESS；Issue #506 已关闭。

### v1.7.1 生产部署与验收（2026-11-17）

生产运行镜像 `tribunal:v1.7.1-440bdbf0f922`（Image ID 前缀 `eb9688269996`，由提交 `440bdbf` 构建）。

- **部署前基线**：旧镜像 `tribunal:v1.7.0-cbe2dca` healthy、重启 0、在途评审 0；compose 配置校验通过。
- **升级**：生产源码由 `b2532f5` 快进到 `440bdbf`；自定义配置 `config/server.docker.yaml` 的 SHA-256 前后一致、未被覆盖；compose 与 override 的 DNS / 日志 / CPU / 内存设置未改，仅切换镜像 tag。
- **停服备份**：对数据卷做一致性快照，`SHA256SUMS` 全部校验 OK；备份内 `PRAGMA integrity_check` 为 `ok`，schema max=34、count=33；关键计数为 7 个项目 / 34 个工作流 / 54 条 finding。
- **健康与接口**：容器 healthy、重启 0；`/healthz` 返回 `{"status":"ok"}`；`/readyz` 的 database、status、worker 均 ready；公网入口 HTTP 200。
- **凭据状态**：`GET /api/v1/settings` 回读 `shared_bot_credential_state=ok`、`provisioning_credential=true`、`provisioning_credential_state=ok`、`provisioning_credential_expires_at=2027-02-15`。
- **许可证**：镜像内 `/licenses/LICENSE` 为 Apache License 2.0 全文（与官方文本仅附录版权行不同），第三方 notices 存在。
- **启动日志**：无 panic、无 `review run failed permanently`、无 token budget unsafe；启动初期 6 条 `feedback collection failed`（`error_class=not_found`）WARN 为历史 publication 对应讨论已不存在的既有良性反馈采集行为，不影响启动或评审。
- **迁移与回滚**：本版无数据库迁移。回滚为纯镜像回滚：把 override 的镜像换回 `tribunal:v1.7.0-cbe2dca`，以 `--no-build --pull never` 重启即可，不需恢复数据库快照；旧镜像与既有回滚快照保留。
- **清理**：跨机传输的 tar / bundle、临时构建目录与临时 SQLite 校验工具已删除；验收后按「无迁移、纯镜像回滚」删除本轮的临时快照；生产保留既有两代快照与镜像回滚链。

<a id="v170-验证状态"></a>

## v1.7.0 验证状态

v1.7.0 汇总 v1.5.0 之后的条目：实例级共享 bot 凭据与零 token 注册、MR 讨论 @ 唤醒与线程内回执、存量项目共享凭据切换、`xhigh` reasoning effort、移除评审渲染层裁剪与 `final_body` 截断、行内 finding discussion 按位置收敛、注册/校验限流与预检缓存、provisioning 凭据健康状态及四项收尾，完整清单见 [CHANGELOG](../CHANGELOG.md)。本版不新增数据库迁移，schema 最大版本仍为 `0034`。v1.7.0 已于 2026-11-17 完成生产部署与实机验收，下述记录只写环境中性结果。

### v1.6.1 生产部署与验收记录（2026-11-17）

该次部署运行镜像 `tribunal:v1.6.1-f72279e`（由提交 `f72279e` 构建）。以下只记录环境中性结果，不含主机、地址、内部项目路径、note ID 或 MR 编号。

- **升级与快照**：升级前做一致性快照，并校验 integrity（`PRAGMA integrity_check` 为 ok）、schema 版本与关键表计数；升级后回读 integrity、schema 版本与关键表计数，与升级前记录对比校验。
- **模型参数按上游官方文档对齐**：上游模型别名 `deepseek`，`max_tokens` 64000、`context_window` 984576（1,048,576 上下文减去 64000 输出预留）、`reasoning.effort=max`、`forced_tool_choice=unsupported`、`preserve_reasoning_content=true`。
- **凭据状态**：`GET /api/v1/settings` 的共享凭据健康（`shared_bot_credential_state`）为 `ok`，`provisioning_credential=true`（provisioning 凭据已配置）。
- **临时验收 MR**：在专用验收项目上执行；验收 MR 已关闭，分支已删除。
    - 状态注记：单条状态注记以 Markdown 表格原地编辑，代次从 gen1 递增到 gen2，注记 ID 不变。
    - @ 唤醒：线程内 ack 包含状态注记 permalink，permalink 指向当前单条状态注记。
    - 渲染：评审输出未出现「内容已截断」提示。
    - commit status：计数为 0（共享凭据项目按设计跳过 commit status）。
- **范围**：本记录覆盖 v1.6.1 的改动，不覆盖 v1.7.0 新增的条目（[#487](https://github.com/LeXwDeX/Tribunal/issues/487)、[#495](https://github.com/LeXwDeX/Tribunal/issues/495)、[#496](https://github.com/LeXwDeX/Tribunal/issues/496)、[#497](https://github.com/LeXwDeX/Tribunal/issues/497)）；不把临时验收结果扩大为 v1.7.0 的生产验收。

### v1.7.0 生产部署（2026-11-17）

生产运行镜像 `tribunal:v1.7.0-cbe2dca`（Image ID 前缀 `fd5bf2c6`，由提交 `cbe2dca` 构建）；发布 tag `v1.7.0` 指向文档提交 `b2532f5`。

- **升级与快照**：升级前对生产数据库做一致性快照并校验：`PRAGMA integrity_check` 为 `ok`，`schema_migrations` max=34、count=33。升级后回读 `integrity_check` 仍为 `ok`，schema 版本不变，业务计数前后一致：7 个项目、7 个项目 webhook 全部 `enabled`、17885 个归档条目。旧镜像 `93420e8b`（v1.6.1）保留为回滚镜像。
- **模型参数**：沿用上游模型别名 `deepseek`，`context_window=984576`、`max_tokens=64000`、`reasoning.effort=max`、`forced_tool_choice=unsupported`、`preserve_reasoning_content=true`。
- **凭据状态**：`GET /api/v1/settings` 回读 `shared_bot_credential_state=ok`、`provisioning_credential=true`、`provisioning_credential_state=ok`、`provisioning_credential_expires_at=2027-02-15`。
- **临时验收 MR**：在专用验收项目上执行，验收后已关闭并删除分支。输出完整性（[#493](https://github.com/LeXwDeX/Tribunal/issues/493)）：状态注记保持 1 条 Markdown 表格并跨代次原地编辑，全部注记中「内容已截断」出现 **0** 次；共享模式 commit status 数为 **0**。逐项结果见下表。
- **回滚链**：保留成对回滚链——pre-v1.7.0 快照 ↔ v1.6.1 镜像，pre-v1.6.1 快照 ↔ v1.6.0 镜像；生产上遗留的镜像 tar/bundle 已清理。

### v1.7.0 验收结果

| 能力 | 验收要点 | 状态 | 证据 |
|---|---|---|---|
| 行内 finding discussion 按位置收敛（[#487](https://github.com/LeXwDeX/Tribunal/issues/487)） | 同一位置跨代次更新同一条讨论，不再因措辞变化堆叠；同一位置的多个问题合入一条 discussion；旧指纹行只读保留，收敛时 resolve 重复线程 | PASS | 临时 MR：gen1 两条行内 finding；`@tribunal` 唤醒 gen2 后，同一位置线程原地更新（正文含「代次 2」），另一位置新增一条 gen2 finding；gen2 仅进摘要的旧线程 `resolved=true`；未产生同位置重复讨论。 |
| 注册/校验限流与共享预检缓存（[#495](https://github.com/LeXwDeX/Tribunal/issues/495)） | 超过每用户限额返回 429 `rate_limited` 与 `Retry-After`；`limits.precheck_cache_ttl` 内相同校验不再调用 GitLab；项目级 token 校验不缓存 | PASS | 连续调用 `/api/v1/projects/validate`：前 30 次 200，第 31 次 429，响应 `rate_limited` 且 `Retry-After: 60`。预检缓存命中不调用 GitLab、项目级 token 校验不缓存由单元测试与代码路径覆盖，未单独在生产观测。 |
| provisioning 凭据健康状态（[#496](https://github.com/LeXwDeX/Tribunal/issues/496)） | `GET /api/v1/settings` 返回 `provisioning_credential_state` 与可选的 `provisioning_credential_expires_at`；401 / 403 / 网络错误分别映射为 `expired` / `insufficient_scope` / `unreachable` | PASS | 生产 settings 回读 `provisioning_credential_state=ok`、`provisioning_credential_expires_at=2027-02-15`；401/403/网络错误映射由单元测试覆盖，未在生产强制触发。 |
| 四项收尾（[#497](https://github.com/LeXwDeX/Tribunal/issues/497)） | mention permalink 不再有指向已删除注记的窗口；健康写回为 compare-and-set；hook-less 项目切换共享凭据只返回 `shared_credential_unverified`；终态 detail 沿用状态行 | PASS | 生产观测与代码/单测一致：新注记 id 在删除 legacy 注记前回写，无死链窗口；终态 detail 与状态行一致。健康写回 CAS 与 hook-less 切换返回 `shared_credential_unverified` 由代码与单元测试覆盖，未在生产单独构造。 |

升级影响：无数据库迁移；新增配置项 `limits.register_per_minute`、`limits.validate_per_minute`、`limits.precheck_cache_ttl`，不配置时使用默认值（每用户每分钟 10 / 30 次、预检缓存 45s），启动校验拒绝非正数限额与负 TTL。部署与验收已于 2026-11-17 完成，回滚按上节成对回滚链执行。

## v1.4.0 发布检查表

> 候选：`main` `acbd90d`（发布准备提交的 squash 合并）；v1.4.0 已于 2026-11-12 完成自建 CI、GitHub CI、生产部署验收与 tag/Release；tag 指向已验收的候选提交。

| 检查项 | 状态 | 证据 / 原因 |
|---|---|---|
| Stage 1 自建 CI（合并门禁） | PASS | 候选 `acbd90d` 的自建 CI `go`/`web`/`docker` 全部 PASS，`summary.txt` 末行 `RESULT PASS`；go 语句覆盖率 81.89%（最低要求 70%） |
| Stage 2 GitHub Runner | PASS | 同一候选 `acbd90d` 的 `ci.yml` `go`、`web`、`docker` 全部通过 |
| Stage 3 生产验收 | PASS | 部署镜像 digest `sha256:46687f2e…`；`/healthz` 与 `/readyz` 200；公网控制台加载新前端资源；迁移 `0029`、`0030` 已应用（29 条记录，最大 `0030`）；`workflows`/`workflow_nodes` 已无 `cost_micros`，`llm_model_defaults` 已建；21 个历史工作流、5 个项目可读，SQLite `integrity_check` 为 ok；启动日志无 ERROR/WARN，容器 0 重启；升级前停服一致性备份（数据库及 WAL/SHM、工作区、配置、镜像记录）已校验，旧镜像保留 |
| Stage 4 tag `v1.4.0` 与 GitHub Release | PASS | tag `v1.4.0` 指向 `acbd90d`，GitHub Release 已发布为 Latest |
| 关键迁移 | PASS | `0029_model_param_defaults`、`0030_remove_cost` 已在生产应用；`0030` 重建 `workflows`/`workflow_nodes` 并剥离模型参数中的 legacy `price`；均不可逆 |
| 升级影响 | PASS | 生产升级后 21 个历史工作流与 5 个项目可读；控制台成本展示已由 #408 移除；引用 legacy `price` 的 user 模型在途评审会以 `profile_hash_changed` 取消的语义已在文档与测试中锁定 |
| CHANGELOG 与发布文档 | PASS | `[1.4.0] - 2026-11-12` 发布摘要、检查表与运维说明已随 release candidate 合并 |

生产升级记录只写公开标识与结果，不含环境地址、主机名或内部路径。

本地验证记录见本文件上方“成本移除本地验证（#407，PR #430）”“user 模型全局默认参数本地验证（#413）”“全局默认重置跨模型校验本地验证（#439）”各节；迁移与回退边界见[迁移与回退边界](#迁移与回退边界)与[移除成本字段迁移](operations.md#移除成本字段迁移v140)。

## v1.3.0 发布检查表（#294）

| 检查项 | 状态 | 证据 / 原因 |
|---|---|---|
| 每个 Issue 的自建 CI（go/web/docker） | PASS | 各 PR head 的 `summary.txt` 末行 `RESULT PASS`，覆盖率 ≥ 70% |
| 本地构建、静态检查、scoped 测试、前端测试与 dist | PASS | 各 Issue 的本地验证记录与 PR |
| 带历史数据的 v1.2.0 → v1.3.0 原地升级 | PASS | 2026-11-05 在隔离测试实例上，从 v1.2.0 数据卷原地升级到候选 `85175b8`；27 条迁移应用到 `0028`；3 个项目与历史评审可读，healthz/readyz 200。升级前一致性快照已校验，回退演练见下 |
| 5 个终态 + 1 个中断工作流、effort 审计、pending publication 夹具 | PASS | 2026-11-06 在隔离实例上于 v1.2.0 构造夹具后升级到候选 `92f6895`：升级前 6 个终态工作流（4 个 completed BLOCKING 已发布、1 个 completed INCOMPLETE 已发布、1 个 cancelled/superseded 发布跳过）、1 个空 diff MR（无 workflow，状态 PASS）和 1 个被 SIGKILL 中断的工作流；升级后迁移 `0025`–`0028` 应用，readyz 200，6 个终态工作流的状态、结论和发布情况不变，日志无 ERROR/WARN；中断工作流因配置/提示词变化被取代并重建为新 workflow，完成并与 GitLab 状态评论一致（见下方升级夹具记录）。effort 审计已有真实记录；pending publication 夹具已在第 3、4 轮构造并核实：发布前、发布中 SIGKILL 后只发布一次，无重复讨论；发布中途崩溃后已发出的讨论被接管，计数一致 |
| 2 用户 / 2 项目授权矩阵 | PASS | U1=平台管理员、U2=仅 OAuth 注册的 viewer，P1/P2 交叉授权。执行了跨项目 404、read 写 403、manage 写 200、payload 403/200、平台扩展 403、CSRF 403/200、撤权后 SSE 关闭、停用后 token 401、重登后 grant 保留 |
| 真实评审、发布与 `model_id`/`wire` 审计 | PASS | 真实评审 `01a1ab42-c8d1` completed PASS，dossier 发布状态为 `published`；用户模型 lane `rv.p1` 记录 `provider=user:<uuid>`、`model=deepseek-flash`，其 `wire` 含 `max_tokens=1024` 与 `thinking_enabled=false`，没有 effort；`reasoning.effort=max` 出现在配置 provider 的调用中，未在该用户模型 lane 中证明；用户模型测试通过（历史操作记录）。第 2 轮补证：reasoner 节点覆盖为用户模型，参数 `{temperature:0.2, max_tokens:4096}`，默认 `reasoning.effort: high`；4 次调用审计均为 `model_id=<用户模型>`、`param_source=override`，wire 为 `{max_tokens:4096, temperature:0.2, reasoning:{effort:"high"}}`；cr.p1 审计为 `model_id=config:primary`、`param_source=override_default` |
| 中断工作流恢复 | PASS | 2026-11-05 两次 SIGKILL 均未续跑成功（#325）。第 1 轮 4 路并行 SIGKILL 仍失败（`unsafe_model_response`），由 #343 的单节点中断上限修复；第 2 轮 4 路运行中 SIGKILL 两次，同一 workflow 均完成并发布；第 3 轮 `usage_interruptions` API 在一次、两次中断后分别为 1、2 |
| 进行中修改模型、重启后身份取消 | PASS | 第 1 轮取消原因为 `profile_hash_changed`，但 GitLab 状态停在运行中（已由 #344 修复）；第 2 轮取消原因 `profile_hash_changed`，GitLab 状态为「评审已取消」 |
| link-local 422 `egress_denied` | PASS（部分） | 创建指向 link-local 的模型后，`POST /models/{id}/test` 返回 422；日志只保留状态码，未保留响应体，未独立证明 `egress_denied` 错误码。模型随后被删除 |
| 用户管理只读矩阵 | PASS | 全局模式开/关已验证（`/me.global_read` true/false）；U2 对 P1 read 时写 403、对 P2 manage 时项目 PATCH 200；跨项目 404；平台扩展 403；停用/启用/重登流程通过 |
| 错误 masterkey 启动与模型 unavailable | PASS | 期望（#332）：错误主密钥拒绝启动并给出明确、脱敏的错误，避免同库混用两套密钥；单条模型凭据不可解密时标记 unavailable。2026-11-05 旧行为：错误 masterkey 在 `migrate MCP secrets` 阶段失败并反复重启。第 1 轮复测：拒绝启动，错误为 `initialize secrets: master key does not match stored encrypted data`，日志无敏感信息 |
| 恢复默认后 hash/digest 等于升级前 | PASS | 升级夹具中，无覆盖、无用户模型时升级后新评审的默认 `profile_hash` 为 `1f2c8670c397…`，与 v1.2.0 基线相等（升级后 17 个工作流全部相等）。第 1 轮重置覆盖后已删除的模型要重启才消失（已由 #342 修复）；第 2 轮不重启即可删除覆盖，`nodes/effective` 与基线一致，过期 DELETE 返回 409 |
| 新 MR head 评审创建 workflow 前永久失败 | PASS | 2026-11-05 #327（根因：评审图校验使用启动时的模型列表，由 #337 修复）：MR 更新到新 head 后连续 3 次触发均 `review execution failed`，未创建 workflow。第 2–5 轮中新 head 均正常创建 workflow 并完成评审；第 4 轮重启后新 head 的 workflow 约 6 秒创建（此前约 4.5 分钟，#354） |
| 版本回退演练（恢复快照 + v1.2.0 镜像） | PASS | 升级前一致性快照恢复到新卷，用 v1.2.0 镜像与原 masterkey 启动，readyz 200，项目与评审可读。2026-11-06 在升级夹具上复测：终态工作流可读。副作用：快照时仍在途的工作流被 v1.2.0 续跑并以 `required node failed` 失败，覆盖了升级后实例已为该 MR 发布的 GitLab 汇总和状态评论；升级前应让在途评审结束或取消（见 [运维文档](operations.md#通用升级与回滚步骤)） |
| CHANGELOG、operations、data model、HTTP API、web console 文档 | PASS | 本次提交 |
| GitHub Runner（stage 2）三个 job | PASS | 发布候选 `dcc630f`：GitHub Actions run `42176135590`，`go`、`web`、`docker` 全部成功 |
| 生产人工 Review（stage 3） | PASS | 2026-11-06 经维护者批准部署候选镜像到生产环境：停服前无在途评审，一致性备份后升级，迁移至 `0028`，健康检查与公网入口通过；维护者人工 Review 通过 |
| tag `v1.3.0` 与 GitHub Release | PASS | 2026-11-06 经维护者授权，tag `v1.3.0` 指向 `dcc630f`，GitHub Release 为 Latest |

“发布前必须”项均已有真实实例结论；发布第 2–4 段均已完成，v1.3.0 已于 2026-11-06 发布。未用 mock 或 CI 结果替代真实验证。

### v1.3.0 真实实例验收记录（2026-11-06，第 1–5 轮）

均在开发/测试环境、固定 sandbox 项目上，使用真实 LLM provider；以下只写公开标识。

- **第 1 轮（`main` `81d70c3` 构建）**：错误 master key 拒绝启动，错误为 `initialize secrets: master key does not match stored encrypted data`（PASS）；4 路并行时 SIGKILL，恢复后节点以 `unsafe_model_response` 失败（FAIL，已由 #343 单节点中断上限修复）；重置覆盖后已删模型要重启才消失（FAIL，已由 #342 修复）；运行中改模型并重启，取消原因 `profile_hash_changed`（PASS），但 GitLab 状态停在运行中（已由 #344 修复）。
- **第 2 轮（`main`（含 #342–#344）+ PR #347 分支（#339））**：4 路运行中 SIGKILL，同一 workflow 完成并发布（PASS，两次）；运行时用户模型加节点覆盖（含参数），调用审计含 `model_id` / `param_source`，wire 参数与配置一致（PASS）；过期 DELETE 返回 409，重置覆盖无需重启（PASS）；草稿/已保存模型测试返回 `{ok, model, latency_ms}`，复用已存 key 指向不同 host 被拒（PASS）；运行中改模型并重启，取消原因 `profile_hash_changed`，GitLab 状态「评审已取消」（PASS）；空 diff MR 产生 `status_only` 条目 `empty diff`（PASS）。
- **第 3 轮（`main` `221abbb`）**：0 字节文件和纯重命名不再导致 INCOMPLETE，警告列出它们（PASS）；二进制文件评审行为不变；`usage_interruptions` API 在一次、两次 kill 后为 1、2（PASS）；发布前、发布中 SIGKILL 后只发布一次，无重复讨论（PASS）；回归冒烟（PASS）。观察项 #350、#351、#352、#353（quick actions）。
- **第 4 轮（`main` `b3a64e7`）**：含被忽略 lockfile 的 MR 仍发出行内讨论（PASS，#359）；近似重复项仅在展示层折叠，已存决定不变（PASS，#358）；发布中途崩溃后已发出的讨论被接管，计数一致（PASS，#355）；重启后新 head 的 workflow 约 6 秒创建，此前约 4.5 分钟（PASS，#354）；未触发任何 quick action（PASS，#356）。观察项 #360、#361、#362。
- **第 5 轮（`main` `92f6895`）**：服务停机期间推送的 head，启动补漏约 7 秒内完成评审，下次重启不再重复入队（PASS，#363）；相邻的不同问题分别发布（PASS，#364）；可比 MR 上无定位汇总条目由 18 降到 1，被折叠项显示在「相关描述」下（PASS，#365）；回归冒烟（PASS）。观察项 #366（同行跨 lane 重复；汇总计数措辞）。
- **安全**：GitLab 会把机器人评论中以 `/` 开头的行当作 quick action 执行（在测试 GitLab 上验证）；#356 已修复，包括列表项和 HTML 绕过（已验证）。
- **界面**：评审档位编辑页和评审列表在 1440 / 390 宽度下做过人工浏览器检查，未附截图文件。
- **2 用户 / 2 项目矩阵**：PASS（2026-11-05，PR #326），见下节。
- **未完成**：生产人工 Review（stage 3，需维护者批准）；候选 commit 上的 GitHub Actions（stage 2）。

### v1.2.0 → v1.3.0 升级夹具验收（2026-11-06）

开发/测试环境的隔离实例；已发布的 v1.2.0 镜像升级到由 `main` `92f6895` 构建的候选，两个版本接受同一份配置。

- **升级前（v1.2.0）**：6 个终态工作流（4 个 completed BLOCKING 已发布、1 个 completed INCOMPLETE 已发布、1 个 cancelled/superseded 发布跳过）；1 个空 diff MR（无 workflow，状态 PASS）；1 个被 SIGKILL 中断的工作流（2 个节点完成、4 个运行中、3 个待处理）。默认 `profile_hash` 基线 `1f2c8670c397…`，`schema_migrations` 最大 24。对整个数据卷做了一致性离线备份。
- **升级**：迁移 `0025`–`0028` 应用（最大 28）；readyz 200；6 个终态工作流可读，状态、结论、发布情况不变；日志无 ERROR/WARN。
- **中断工作流**：租约在启动时回收；由任务处理器（非启动恢复）发现该工作流因配置/提示词变化已过期（日志 `review workflow superseded by configuration or prompt change`），将其取消（`superseded`，发布跳过原因 `review superseded`），并立即为同一任务/代次创建新工作流；新工作流完成并发布，与 GitLab 状态评论一致。
- **默认 hash**：无覆盖、无用户模型时，升级后新评审的 `profile_hash` 为 `1f2c8670c397…`，与 v1.2.0 基线相等（升级后 17 个工作流全部相等）。
- **启动补漏**：首次启动的补漏扫描把该项目 10 个从未评审的 MR 入队（受每项目上限约束）并完成评审，属预期行为；生产升级若不希望如此，先设置 `gitlab.catch_up.enabled: false`。
- **回退演练**：备份恢复到新卷并启动 v1.2.0：readyz 200，终态工作流可读。副作用：快照时在途的工作流被 v1.2.0 续跑并以 `required node failed` 失败，覆盖了升级后实例已为该 MR 发布的 GitLab 汇总和状态评论。结论：升级前让在途评审结束或取消。

### v1.3.0 真实实例验收记录（2026-11-05）

候选为 `main` `85175b8`，镜像 tag `v1.3.0-85175b8`。以下记录只写公开标识，不含环境细节和凭据。

- 升级：从 v1.2.0 的现有数据卷原地升级，迁移 27 条至 `0028`；3 个已注册项目、历史评审和审计可读，healthz/readyz 200。
- 真实评审：固定 sandbox 项目上的 MR 由升级后的实例评审，workflow `01a1ab42-c8d1` 结论 `PASS`，dossier 发布状态为 `published`；此前同一 MR 的 `01a1ab1f-4bc1` 也为 `PASS`。后续同一 MR 的失败摘要更新了 GitLab 当前汇总评论，因此当前评论中已找不到这两个 workflow ID，发布结论以 dossier 持久化状态为依据。
- 用户模型：创建 `sandbox-user-model` 并测试通过（历史操作记录；模型随后删除）；绑定到 `lanes.review` 后，`rv.p1` 节点的 `provider` 为 `user:<uuid>`，`model` 为 `deepseek-flash`；删除后可继续使用配置 provider。
- effort 审计：配置 provider 的调用 `wire` 包含 `reasoning.effort=max`；`workflow_nodes` 和 `llm_calls` 同时记录用户模型 id 与 wire model 名。用户模型 lane 的 `wire` 是 `max_tokens=1024` 与 `thinking_enabled=false`，没有 effort，因此不能把该 lane 当作 effort=max 的证据。
- 出站限制：10:33:39 创建指向 link-local 地址的模型后，`POST /models/{id}/test` 返回 422，日志记录同一请求 ID；响应体未保留，未独立证明 `egress_denied` 错误码。模型随后删除。
- 全局模式：通过平台用户接口开启后 `/me.global_read=true`、项目列表返回 3 项；关闭后恢复 `false`。这是本次会话的执行记录，历史响应未附公开材料。
- 回退：升级前一致性快照恢复到新卷，使用 v1.2.0 镜像和原 masterkey 启动，readyz 200，项目与历史评审可读。恢复实例未保留，无法二次核对。
- 中断恢复（未通过）：两次真实 SIGKILL 中断测试均未完成续跑。第一次 workflow `01a1ab49-6f2c` 在重启后被标为 `cancelled/superseded`；第二次 workflow `01a1ab4e-df76` 恢复后 6 个节点以 `unsafe_model_response` 失败、3 个节点完成，工作流整体 failed；失败摘要随后发布为 `published`，但不是成功评审。该缺陷阻断“升级后续跑”发布条件。

### 2 用户 / 2 项目矩阵结果（2026-11-05）

- 夹具：U1 为平台管理员，对 P1/P2 均有 manage；U2 为仅通过 OAuth 登录创建的 viewer。U2 初始对 P1 read、对 P2 无 grant，随后临时对 P2 manage。
- 管理面：bootstrap 可列用户和管理项目；读取项目详情或评审 404；业务项目列表为空。
- 跨项目：U2 读 P2 项目详情和评审均为 404；项目列表只出现 P1。
- 只读边界：U2 对 P1 read 时，`POST /projects/{id}/webhook` 403；`include_payload=true` 403；P1 项目统计 200、P2 统计 404、bootstrap 统计 404；项目级扩展列表 200、平台级扩展 403；admin 用户列表 403。
- manage 授权：U2 对 P2 manage 时，`GET /projects` 同时返回 P1 read 与 P2 manage；`PATCH /projects/{id}` 200；项目级扩展列表 200；`include_payload=true` 200；项目块绑定写入 403（宿主配置仍需平台管理员）。
- 全局模式：U2 对 P2 无 grant 时开启 `global_read`，P1/P2 项目和评审均可读，P2 写 403；关闭后 P2 恢复 404。
- 管理员：U2 提升为平台管理员后 admin 用户列表 200，但仍无 P2 grant（404）；降级回 viewer 后 admin 接口 403。
- 宿主配置：U2 对 P2 manage 时项目块绑定写入 403；`POST /mcp-servers` 的 403 只证明创建入口已关闭，不作为权限边界证据。#399 已恢复 MCP 创建/导入，普通用户即使持有项目 `manage` 仍返回 403；该项需按当前版本复核。
- CSRF：U2 浏览器会话无 CSRF 的 PATCH 403，带 CSRF 200。
- session/token：U2 用浏览器 session 和 API token 读取 P1 均为 200，`access` 一致。
- 撤销/禁用：撤销 U2 的 P1 grant 后读取 404；重新授予 P1 read 后恢复；停用后 token 401、旧浏览器 session `/me` 401；启用后旧 token 仍 401；重新 OAuth 登录后 grant 保留。
- 停用期间登录：GitLab 登录完成后 callback 未建立会话，`/me` 401；启用后重登成功。
- 凭据撤销：`DELETE /admin/users/{id}/credentials` 返回 204 后旧 token 401。
- SSE：U2 在评审运行中打开 P1 评审流，撤 P1 grant 后流关闭；关闭发生在撤权之后，撤权前流仍保持。
- 豁免：webhook 归属、部分发布失败、stale、INCOMPLETE、升级会话（原浏览器 session 跨升级）在本次真实矩阵中未逐项执行；前四项仅由本地自动化测试覆盖。

当日未执行：pending publication 夹具、运行中修改模型后重启取消；错误 masterkey 按旧期望测试，恢复默认 hash 受阻。这些项的后续结果见 [2026-11-06 第 1–5 轮记录](#v130-真实实例验收记录2026-11-06第-15-轮)。

### 错误 masterkey 与 profile hash 测试记录（2026-11-05）

- 错误 masterkey：停服后把 `REVIEW_MASTER_KEY` 替换为合法但错误的 32 字节值。进程启动到 `storage opened` 后报 `migrate MCP secrets: storage update failed`，反复重启，readyz 未就绪；日志未出现敏感值。恢复正确 key 后 readyz 200，模型 available，项目列表 200。#332 之后错误信息改为 `initialize secrets: master key does not match stored encrypted data`，期望也调整为“拒绝启动并给出明确、脱敏的错误”，复测待进行。
- profile hash：无覆盖、无用户模型时，默认 workflow 的 `profile_hash` 为 `50495cdf…`。创建用户模型并写入 override 后，手动触发的评审未创建 workflow（`review execution failed`），无法取得 override 后的 hash；删除 override 与模型后，新触发仍被 #327 阻塞（已由 #337 修复，见 [2026-11-06 第 1–5 轮记录](#v130-真实实例验收记录2026-11-06第-15-轮)）。

## v1.2.0 候选批次本地修复验证（PR #128）

- 2026-10-28，在 `main` `e7c59ab` 加本地未提交改动的工作区，MCP 配置加密、旧库回填、错误密钥拒绝、事务回滚和项目坏字段容错已通过 `go test -race -count=1 -timeout=15m ./internal/secret ./internal/store/sqlite ./internal/app ./internal/server ./cmd/server`；`go build ./...`、`go vet ./...` 通过。此前无密钥创建/导入及明文存储回归已实测失败，修复后通过。
- 本批新增 `0017_mcp_config_seal`，API 响应统一隐藏完整配置。升级前备份、原主密钥、回退及历史明文残留边界见 [MCP 配置加密升级](operations.md#mcp-配置加密升级v120)。
- 补充通过真实临时 SQLite、app service 和 HTTP handler 的 MCP 生命周期集成测试，以及 `go test -race -count=1 -timeout=10m ./scripts`。前端 `npm test -- --coverage` 通过 40 个文件、288 项测试，语句覆盖率 74.68%；`npm run build` 已刷新 `web/dist`，随后 `go build ./...` 通过。
- 扩展页使用本地静态产物和合成 API，在 1440/390 宽度、亮/暗主题下检查：页面无横向滚动，窄屏表格在自身容器滚动；改名与停用的请求只含 `name`、`enabled`，未回写隐藏的 `config`。从桌面切换到窄屏时，原导航焦点触发了 `aria-hidden` 警告；本批未修改共享导航，也未完成全站无障碍检查。
- 2026-10-28，审查 1–20 项已分别完成本地修复及独立终审。项目删除的旧状态任务跨登记、取消恢复最多处理 150 条，以及上下文生成复用错误索引等复审发现，均补充失败回归后修复。此处的逐项通过不代替最终跨模块终审。
- 最终本地 Go 检查：`go test -race -count=1 -timeout=40m -coverprofile=<临时文件> ./...` 全部通过；`coveragecheck -min 70` 为 **79.05%（20503/25936）**。`go build ./...`、`go vet ./...`、Staticcheck v0.8.2、`go mod verify`、licensecheck 和 licensebundle `-check` 通过。govulncheck v1.9.0 报告 `No vulnerabilities found`；该扫描使用公共漏洞库，不是离线扫描或不存在所有安全问题的证明。
- 上下文及 token 页面使用独立 Chrome 155 headless 和本地合成 API 验证。1440/390 宽度、亮/暗主题下均无页面横向溢出；保存上下文的实际请求不含旧 `locked` 值，保留并发管理员锁定。token 请求关闭重开仍防重，迟到明文不回填；停止等待及卸载的 abort 不承诺服务端回滚。隔离前端构建与当前 `web/dist` 字节一致；前述 288 项测试及覆盖率仍通过。部分操作采用 DOM 事件，不是完整无障碍审计。
- 本批还新增 `0018_dossier_project`，将可信项目归属独立存入 dossier；历史未知孤儿保守保留。取消后 pending 的发布状态仅在本地收敛，不调用 GitLab。升级与保留边界见 [dossier 归属迁移](operations.md#dossier-归属迁移v120)。
- 最终跨模块独立终审为 **PASS**，覆盖来源隔离、密封与启动迁移、重试与队列、删除与清理、取消恢复、摘要对账及 UI 的直接交互。复审提出的配置解析失败文档不一致已修正。此结论不证明代码不存在其他未知缺陷。
- 最终逻辑对抗复核提出慢请求的授权跨登记窗口；已补充真实临时 SQLite、HTTP handler 和 Delete/Register 回归，并在四个 dispatch 入口的项目锁内重新校验当前授权。修复后重新执行上述全仓 race、覆盖率、build、vet 和 Staticcheck，检查通过；补丁独立终审 **PASS**，针对该反例的逻辑复核为 **CLEAN**。其他在途写请求及复核后撤权的边界见[项目授权](operations.md#项目授权用户停用和凭据撤销)，不承诺全站即时撤销。
- **部署验收仍未完成**：本机没有 Docker CLI，未运行实际 Compose/镜像冒烟；未使用真实 GitLab、模型、凭据或生产数据库，也未提交或触发本候选的 CI。以上是本地工作区证据，不是发布放行。

<a id="v120-验证状态"></a>

## v1.2.0（待发布）验证状态

v1.2.0 尚未发布：版本说明已合并到 `main`，尚未打 tag，也未发布 Release。变更清单见 [CHANGELOG](../CHANGELOG.md) 的 `[1.2.0] - 2026-10-29` 段；范围已扩大到当前 `main`，候选范围可用 [v1.1.0...main](https://github.com/LeXwDeX/Tribunal/compare/v1.1.0...main) 核对，包含 #143 与迁移 `0020`–`0024`。真实实例升级已验证迁移 `0016`–`0024` 的应用、健康检查、内置扩展和 #143 授权迁移；最近一次从 `a113e08` 升级到 `2621c44`。`0020`/`0022` 带历史数据回填、完整 2×2 矩阵和升级后新真实评审仍未验证，详见[真实实例升级验收](#v120-真实实例升级验收-20261103)。本节最初以 `main` `96e8081` 为发布候选基线，另列后续工作区的本地检查。发布前必须补齐未完成项。

**状态汇总（真实实例升级已验证迁移应用与 #143 授权迁移；`0020`/`0022` 带历史数据回填、完整 2 用户／2 项目矩阵和升级后的新真实评审仍未做；CI 以最终 tag commit 的 head 为准）**

- [x] **已核实的 CI 历史**：`0fe72b5` 和 `c7a3dde` 的 push run `go`、`web`、`docker` 全部 success（`c7a3dde` 为 run [41553674842](https://github.com/LeXwDeX/Tribunal/actions/runs/41553674842)）；`5371df6`（#217 合并后）的 run [41560091921](https://github.com/LeXwDeX/Tribunal/actions/runs/41560091921) 已 success。发布时以最终 tag commit 的当前 head 为准。
- [x] **修复提交 `0fe72b5` 的 GitHub Actions 已通过**：`go`、`web`、`docker` 全部 success；该修复把日期正则改为允许 `Z` 和时区偏移（#172）。
- [x] **验收基线 `a113e08` 的 CI 历史**：attempt 1 因账户额度未启动；attempt 2 的 `go` 因旧测试 `TestSandboxIgnoreGitLogStrictAndCompatibility` 失败，`web`、`docker` success。该失败已由 `0fe72b5` 修复，不再是当前阻塞。
- [x] **真实实例升级已验证 `0020`–`0024` 的应用与 #143 授权迁移**：从 `a113e08`（18 个迁移，最大 `0019`）升级到 `2621c44`，迁移 23 个，healthz/readyz 200；内置扩展启用，MCP 测试 13 个只读工具；#143 的默认授权迁移和二次重启幂等通过。
- [ ] **`0020`/`0022` 的带历史数据回填未验证**：本次升级实例没有评审记录，回填在空表上执行；完整 2 用户／2 项目矩阵和升级后新真实评审也未做。发布前需补做，或由维护者书面豁免。
- [ ] **完整 2 用户／2 项目验收矩阵和新真实评审未做**：本次只验证升级、迁移、扩展和绑定，没有触发新的真实评审；已有真实评审证据来自 `a113e08`。
- [x] **真实 GitLab 实例验收（历史）**：[#108](https://github.com/LeXwDeX/Tribunal/issues/108) 已于 2026-10-29 在 `main` `a113e08` 上执行；剩余 5 项全部通过；其中 `bootstrap_admins` 弃用告警首轮未复现，经 [#151](https://github.com/LeXwDeX/Tribunal/issues/151) 排查后在真实实例复现。详见[真实实例升级验收（#108）](#v120-真实实例升级验收)。真实实例验收与 GitHub Actions 是独立证据；v1.0.0 的 f143 结果不覆盖本版本，见[历史验收记录](#v100-历史验收记录f143仅供追溯)。

<a id="v120-真实实例升级验收"></a>

**真实实例升级验收（[#108](https://github.com/LeXwDeX/Tribunal/issues/108)，2026-10-29，`main` `a113e08`）**

环境是隔离真实实例上的回归实例，连接测试用 GitLab 实例和测试项目，不是生产环境。升级前做了一致性备份并保留到验收结束。逐项证据（时间、workflow ID、hook ID、GitLab event ID）见 [#108 评论](https://github.com/LeXwDeX/Tribunal/issues/108)，本文不重复。

已通过：

- 升级：镜像从已有数据卷原地升级到 `a113e08`，`0019_job_defer_window` 已应用，项目、dossier 和发布记录保留，healthz/readyz 200。数据卷升级前的 schema 已含 `0016`，所以实际验证的是 `0017`–`0019` 的升级。
- v1.0.0 数据卷原地升级：在隔离真实实例新建验收实例，从 `v1.0.0` tag 构建并启动，注册第一个测试项目、跑真实评审并发布；升级到 `v1.1.0` 后日志显示 `stored secrets migrated projects:1`，`0013`–`0015` 已应用，项目仍可 clone、评审、发布；再升级到 `a113e08`，`0016`–`0019` 已应用。
- 旧评审显示 `!iid`：v1.0.0/v1.1.0 产生的 dossier `mr_title=''`，控制台显示 `!1`；升级后的新评审 `mr_title='feat: add withdraw'`，列表显示标题（#101）。
- codebase-memory-mcp 实际调用：临时将验收实例 `review_defaults.ignore` 置空并重建索引，再用测试用项目 `custom_rules` 引导评审先调用图谱工具；按 `message.parts[].type == "tool_call"` 统计，第一个测试项目实际调用 `list_projects`、`get_architecture`，第二个测试项目调用 `list_projects`、`get_architecture`、`search_graph`。引导只用于验收，不改变产品默认行为。
- 多项目 MCP 隔离：注册第二个测试项目并跑真实评审；按 workflow 分别统计请求和响应：第一个测试项目的 workflow 中只出现第一个项目的标识 6 次、第二个项目的标识 0 次；第二个测试项目的 workflow 中只出现第二个项目的标识 5 次、第一个项目的标识 0 次。
- OAuth 登录；容器重启后会话保留；另用 v1.1.0 会话跨版本升级到 `a113e08`，同一浏览器 cookie 访问 `/api/v1/me` 仍返回 200。
- 升级后真实评审：MR !2 结论 `PASS`，MR !1、MR !3 结论 `BLOCKING`，均已发布到 GitLab。
- 停机续跑：评审运行中对容器发 SIGKILL，重启后 workflow 完成并发布（MR !3、MR !1）。
- Webhook 面板：停用、启用、外部删除后重建，GitLab 端 hook 状态与面板一致。
- 存储故障：SQLite 被独占锁定期间 webhook 返回 503，GitLab Recent events 记录失败；Resend 后返回 200 并被受理（#99）。
- 启动锁：同一数据卷启动第二个实例，以退出码 1 拒绝启动，第一个实例健康（#104）。
- 日志：故障日志使用 `error_class`，检查时段内没有 `error` 字段、token 或密码（#107）。
- 内置 `code-review` Skill：MR !3 的 LLM 调用均加载了该 Skill；4 条 findings 为 P1 concurrency、P2 logic、P1 concurrency、P1 standards，全部发布，汇总与明细一致，baseline smell 没有被单独升级为 BLOCKING。
- MR 标题：新评审的 dossier 都有 `mr_title`，列表显示标题（#101 新评审部分）。
- v2 控制台：在真实数据下检查 1440 和 390 宽度、亮色和暗色；总览、评审、项目工作区、扩展、模型与档位、统计与反馈、系统页面均无横向滚动（390 下逐页 `scrollWidth=390`）。
- 用户名写法的 `bootstrap_admins` 弃用告警（#103）：首轮两次尝试未观察到告警，另开 [#151](https://github.com/LeXwDeX/Tribunal/issues/151)。排查发现：按配置备份文件的修改时间，两次尝试中用户名写法只在宿主机文件里保留 10–30 秒，现存容器均在配置恢复为 `id:` 写法之后创建，验证窗口没有覆盖任何一次启动。2026-10-29 在隔离回归实例（镜像 `a113e08`）把配置改为用户名写法（`bootstrap_admins: ["<gitlab-username>"]`）后执行 `docker compose up -d --force-recreate`，新容器启动日志在 `storage opened` 之后出现 `auth.bootstrap_admins username entry is deprecated ...`，带 `index=0`、`binding=none`，不含用户名；随后恢复原配置。`cmd/server` 新增从 YAML 加载并展开 `${VAR}` 的启动回归测试。


<a id="v120-真实实例升级验收-20261103"></a>

**2026-11-03 补充升级（`a113e08` → `2621c44`，`0020`–`0024` 与 #143）**

在隔离真实实例的旧数据卷上升级，部署镜像标识为 `tribunal:v1.2.0-2621c44`。升级前备份数据库、WAL/SHM、全部工作区、挂载配置和密钥。

- 迁移：23 个已知版本，最大 `0024`；healthz/readyz 200，数据库和 worker ready。
- 内置扩展：`code-review` Skill 和 `codebase-memory` MCP 都保持启用；MCP 测试返回 13 个只读工具。
- 旧配置：升级后旧 `default_extensions` 下平台绑定保持原样，没有自动收窄。
- #143 迁移：把挂载配置更新为 v1.2.0 默认矩阵后重启，`verify` 从 1 个工具变为 4 个，新增 `onboarding` 2 个工具；`review` 的 Skill 移除但 MCP 工具保留，因为该行不再是完整默认快照。再次重启结果不变。
- 数据：已有项目可读取；该实例没有评审记录。
- 未做：没有触发新的真实评审；完整 2 用户／2 项目矩阵和升级后新评审仍待补做。已有真实评审证据来自 `a113e08`。

**历史本地预检（引用 PR #112 交接记录）**

- `main` `86c3a668` 对应的 PR #112 合并前 head 在本地通过：`go build ./...`、`go vet ./...`、`scripts/logcheck`、staticcheck v0.8.2、govulncheck v1.9.0、`go mod verify`、licensecheck、licensebundle `-check`、`go test -race -timeout 40m ./...`，Go 语句覆盖率 77.90%。
- 记录位置：[PR #112 评论](https://github.com/LeXwDeX/Tribunal/pull/112#issuecomment-6432897860)。该结果表明当时工作树通过本地预检，不代表 CI job 成功执行，也不覆盖之后未提交的改动。

**后续工作区本地检查（不属于 PR #112 或 CI）**

- 在 `main` `86c3a668` 加未提交改动的工作区，2026-10-27 复跑 `go test -race -count=1 -timeout=150s -run '^TestRepositoryLogsUseErrorClass$' -v ./scripts/logcheck` 并通过。这是一次针对日志检查的本地测试，不代表工作区完整验证或发布验收。
- 2026-10-28 针对停机资源收尾改动（`cmd/server/main.go`、`cmd/server/main_test.go`、`internal/app/runtime.go`、`internal/app/runtime_test.go`）运行 `go build ./...`、`go vet ./...`、staticcheck v0.8.2、govulncheck v1.9.0、`go test -race -timeout=40m ./...`，语句覆盖率 78.20%（18976/24266），并通过 `go mod verify`、licensecheck、licensebundle `-check` 和 `git diff --check`。独立 review 为 PASS，对抗推演确认 panic 路径的 handler/worker 屏障闭合。该结果只覆盖当前未提交工作区，不代表 CI 或真实实例验收；govulncheck 在本机读取了公共 Go 漏洞库元信息，不是离线扫描。
- 2026-10-28 在 PR #128 合并前 head `eb1e277` 运行 AGENTS.md 规定的全量检查，全部通过：`npm ci`、`npm test -- --coverage`、`npm run build`、`web/dist` 一致性、`go build ./...`、`go vet ./...`、staticcheck v0.8.2、govulncheck v1.9.0、`go test -race -timeout=40m ./...`、`coveragecheck` **79.07%**、`go mod verify`、licensecheck、licensebundle `-check`。GitHub Actions 未启动；该结果是本地预检，不是 CI 结果。来源见 [PR #128 评论](https://github.com/LeXwDeX/Tribunal/pull/128)。
- 2026-10-29 在隔离真实实例的临时目录按运维文档从零部署 `main` `96e8081`：`docker compose config --quiet`、`build`、`--check-config`、`up --wait` 通过；healthz/readyz 和控制台返回 200，未启用 OAuth 时 `/auth/login` 返回 503；容器以 uid 10001 运行，`/app/data` 为 0700，启动锁生效；内置 Skill 和 codebase-memory 已登记，MCP 配置 API 返回 `{}`，只暴露 13 个只读工具；`scripts/docker-smoke.sh` 通过且无残留。核对后已拆除该临时部署，不影响隔离回归实例和另一个测试实例。这是全新部署核对，不是 [#108](https://github.com/LeXwDeX/Tribunal/issues/108) 要求的真实数据升级验收。
- [#120](https://github.com/LeXwDeX/Tribunal/issues/120) 要求覆盖率不下降；尚未用可比的前后测量证明覆盖率严格不下降。PR #112 的 77.90% 和 PR #128 的 79.07% 不是同一候选上的前后对比，不证明后续工作区的覆盖率没有下降。

**v1.2.0 改动的自动化覆盖（测试代码存在；实际运行结果见上述记录）**

- 迁移文件 `0016_dossier_mr_title` 只追加列；接口层测试覆盖旧评审省略 `mr_title`、新 dossier 写入标题。
- 日志字段：`scripts/logcheck` 扫描非测试代码，禁止 logger 调用记录 `err` 或 `err.Error()`。
- 数据目录锁：独占锁在释放前阻止第二个持有者；启动时锁冲突以退出码 1 拒绝启动。
- 内置扩展始终启用和启动恢复：禁用请求返回 409；清空 `default_extensions` 后启动仍恢复历史禁用行。
- `bootstrap_admins` 用户名写法：启动告警含序号，已绑定时给出 `replacement=id:<N>`，未绑定或读取失败时给出 `binding=none` 或 `binding=unavailable`，不含用户名；`id:` 写法不产生此告警。
- 会话淘汰保留管理员；webhook 存储失败返回 503。
- 这些测试只证明代码路径的语义，不替代真实实例验收；上述后续工作区检查只覆盖所运行的测试，不代表本节所有测试或当前发布候选已完整验证。

**升级边界**

- 迁移 `0016` 只对 `workflow_dossiers` 追加 `mr_title TEXT NOT NULL DEFAULT ''`，不改写已有行，不回填旧评审；迁移没有 down migration。升级前必须做一致性备份，回退只能恢复该备份，不能只回退镜像。
- 迁移 `0017_mcp_config_seal` 在启动时把已存 MCP 配置加密到新列并清空旧明文列；错误密钥、损坏配置或写入失败会阻止启动。回退只能恢复升级前快照；当前列清空不保证历史 WAL、空闲页、快照或备份中的明文已擦除。详见 [MCP 配置加密升级](operations.md#mcp-配置加密升级v120)。
- 迁移 `0018_dossier_project` 只按已关联 workflow 回填 dossier 项目归属，未知孤儿保持未知，不改快照内容。回退须恢复升级前快照。详见 [dossier 归属迁移](operations.md#dossier-归属迁移v120)。
- 完整边界见[迁移与回退边界](#迁移与回退边界)，操作步骤见 [从 v1.1.0 升级到 v1.2.0](operations.md#从-v110-升级到-v120)。
- ignore 保护范围扩大：默认 ignore 非空时，MCP 工具和全量图谱索引不执行，属于安全降级，不记 `tool_gaps`，也不改变 PASS。缺少版本化策略的旧工作流不续跑或重发。详见 [ignore 安全边界](operations.md#ignore-安全边界)。
- 启动锁要求同一服务实例独占数据目录；平台和网络文件系统限制见 [部署与运维](operations.md#1-镜像内容与边界)。
- 日志 `error` 和任务结算日志的 `reason` 已改名为 `error_class`；按旧字段配置的检索和告警需要调整。

<a id="v110-验证状态"></a>
<a id="当前版本v11x验证状态"></a>

## v1.1.x 验证状态（已发布）

变更清单见 [CHANGELOG](../CHANGELOG.md)，发布页见 [v1.1.0 Release](https://github.com/LeXwDeX/Tribunal/releases/tag/v1.1.0)。本节只记录 v1.1.x 实际做过的验证；待发布版本的状态见 [v1.2.0 验证状态](#v120待发布验证状态)。

**已完成**

- 每个 PR 和 main 上的 CI 均已通过：go 包括 vet、race 测试和覆盖率门槛，web 包括测试、覆盖率阈值和构建，docker 包括镜像构建和 Compose 冒烟。
- Compose 冒烟（`scripts/docker-smoke.sh`）覆盖以下内容：
  - 镜像构建；
  - `docker compose config`；
  - 服务就绪；
  - 内置 codebase-memory-mcp 的版本、wrapper 和许可证文本；
  - 在隔离 HOME 中用 CLI 建索引，并确认另一个 HOME 看不到这份索引；
  - 默认服务器已登记，测试结果只列出只读工具。
- 各 PR 的单元和集成测试覆盖：
  - 停机后续跑、心跳遇到临时错误不取消；
  - 管理员 ID 绑定与改名防护、每用户会话上限；
  - 密文 AAD 与启动迁移，包括幂等、并发修改和单个字段损坏；
  - 默认扩展的登记、升级同步和禁用保持；
  - MCP 导入的事务性；
  - v2 各页面的布局与可访问性断言。
- v2 界面在 1440 和 390 宽度、亮色和暗色下，用 mock 数据截图并与原型对照过。

**未在真实实例上验证**（上线前建议补做；v1.2.0 候选上的真实实例结果见[真实实例升级验收（#108）](#v120-真实实例升级验收)，不回填为 v1.1.x 的结论）

- [ ] 用 v1.0.0 的数据卷原地升级：迁移 13、14、15 已应用；密文迁移后已有项目还能 clone、评论和发布；OAuth 会话保留。
- [ ] 内置 codebase-memory-mcp 在真实评审中被模型实际调用，并且只能看到本项目的索引。
- [ ] 内置 `code-review` Skill 被评审块加载，评审输出符合新的报告门槛。
- [ ] 停机时有评审正在运行，重启后能续跑并完成发布。
- [ ] 用新的 Webhook 面板启用、重建、停用 GitLab Webhook，并确认 GitLab 端的 hook 与之一致。
- [ ] 在真实数据下浏览 v2 控制台的各个页面。

**v1.1.0 的已知限制**：webhook 处理时如果存储出错，返回 200 加 `ignored: storage_error`，GitLab 不会重试。该限制已在 `main` 修复（[#99](https://github.com/LeXwDeX/Tribunal/issues/99)、[#100](https://github.com/LeXwDeX/Tribunal/pull/100)），随 v1.2.0 发布（待发布），见 CHANGELOG 的 `[1.2.0]` 段。

## 迁移与回退边界

- 迁移实现：`internal/store/sqlite/sqlite.go` 的 `migrate()`；迁移文件由 `internal/store/migrations/migrations.go` 通过 `//go:embed *.sql` 嵌入。截至当前版本，嵌入的迁移文件为 `0001`、`0003`–`0037`，共 36 个（没有 `0002`）。确认迁移结果时按嵌入文件集合核对，不把最大版本号当数量。v1.2.0 语境下，`0016`–`0024` 属于 v1.2.0，其升级基线为 `0001`、`0003`–`0024`，共 23 个。
- 每个未应用迁移单独开事务；没有 down migration。启动时只跳过 `schema_migrations` 已记录的版本；数据库中已记录、但不在当前嵌入文件列表的高版本会被忽略而不报错。
- v1.4.0 新增 `0030_remove_cost`：重建 `workflows`/`workflow_nodes` 去掉 `cost_micros`，迁移期间关闭外键检查、完成后恢复并执行 `foreign_key_check`；同时从模型参数剥离 legacy `price`。不可逆，旧库/新库迁移回归在本地通过；真实升级演练 BLOCKED（缺隔离部署环境）。
- v1.4.0 新增 `0029_model_param_defaults`：新建单行 `llm_model_defaults`，无数据转换；未保存时读取为空文档 `revision 0`。不可逆，0028 旧库/新库迁移回归在本地通过；真实升级演练 BLOCKED（缺隔离部署环境）。
- `migration_rollback_test` 只覆盖 `0004` 单文件在“建表完成、记录版本前”失败时的事务回滚及之后重试；不覆盖整批升级失败、跨版本回滚或降级。
- `0007` 给 `users` 增加 `disabled`，并新建空的 `project_grants`；升级不会给任何用户创建 grant。
- `0008` 增加 `publication_error`；`0009` 增加 webhook 状态/事件/错误，并把已有 `hook_id` 的行标为 `unknown`；`0010` 增加 deferred review candidate 序号；`0011` 增加状态 note 与逐 note 表情的持久化表；`0012` 增加 webhook 归属和时间戳，已有 `hook_id` 的行视为本服务所有。
- v1.1.0 新增 `0013_admin_bindings`、`0014_extension_defaults`、`0015_secret_migration`；启动时还会把已存项目凭据改写为新的加密格式，v1.0.0 读不了新格式。升级步骤见 [从 v1.0.0 升级到 v1.1.0](operations.md#从-v100-升级到-v110)。
- v1.2.0 新增 `0016_dossier_mr_title`，只对 `workflow_dossiers` 执行 `ALTER TABLE ... ADD COLUMN mr_title TEXT NOT NULL DEFAULT ''`。它不改写已有行，不回填旧评审，也不改变既有索引；升级前保存的 dossier 标题为空。
- v1.2.0 新增 `0017_mcp_config_seal`，追加 MCP 密文列和密钥校验表。启动时的数据回填另开事务，失败保留旧配置；成功后旧程序不再能读取这些配置。当前列清空不保证历史磁盘页、WAL 或备份中的明文已擦除。
- v1.2.0 新增 `0018_dossier_project`，只根据已关联 workflow 回填 dossier 项目归属，不改压缩快照内容。无关联证明的历史孤儿保持未知，不猜测删除。
- v1.2.0 新增 `0019_job_defer_window`，只追加 `jobs.defer_since`；连续执行权争用超过 15 分钟按失败结算，旧行保持 NULL 兼容。
- v1.2.0 新增 `0020_review_command_replay`。启动时在独立事务回填可证明的旧命令，隔离由旧命令 payload 或 reaction 标识但无法证明的旧 note，并与唯一回填标记一起提交；reaction 不证明受理或命令种类，保守隔离可能拦截实际上从未执行的命令。schema 迁移完成不代表回填完成。没有可识别历史的旧命令，以及 reaction 中已舍入的大 note ID，仍可能在新 UUID 重发时漏过隔离；操作和回退限制见[命令重放幂等迁移](operations.md#命令重放幂等迁移v120)。
- v1.2.0 新增 `0021_repository_skill_authorizations`、`0022_discussion_intents` 和 `0023_repository_skill_snapshot_sha256`：分别建立仓库 Skill 授权表、讨论意图表和授权快照 hash。仓库 Skill 在执行前复核目标 tip 和过滤快照 hash，不一致时 fail closed；讨论意图在发送前以局部 `FULL` 同步写入。
- v1.2.0 新增 `0024_workflow_usage_incomplete`，只追加 `usage_incomplete` 标记；历史 false 只表示未检测到缺失，不证明用量完整，旧二进制可能因严格解码拒绝新事件。
- 以上迁移均没有 down migration。
- 旧二进制可能打开已被新版本迁移的 schema，但它没有新权限逻辑，也读不了新格式密文，不能据此把“能启动”当作可安全回退。v1.2.0 迁移之后旧二进制读取新 schema 不受支持；回退只能恢复升级前的一致性备份。
- v1.2.0 升级前的一致性备份：核对生效的 `storage.dsn`、`workspace.root` 和全部实际挂载；停止旧服务后备份数据库、可能存在的 `-wal`/`-shm` 和所有工作区，并另存配置、镜像 digest 与 `REVIEW_MASTER_KEY`。只有符合默认路径和挂载前提时才能复制整个 `/app/data`；自定义路径、分离卷或额外/重叠挂载须按实际布局分别备份。运行中只复制数据库文件不是一致备份。恢复到匹配布局的新空位置，不覆盖旧数据、不混入旧 WAL，否则数据库与工作区可能来自不同时间点。操作步骤见 [SQLite 一致性备份与恢复](operations.md#7-sqlite-一致性备份与恢复)。

## 首次升级前记录（模板）

不假设旧测试机仍保持历史磁盘状态；以下字段必须在目标机现场读取，未知时保持空白。

| 字段 | 实际值 |
|---|---|
| 执行时间 / 操作人 / 变更单 |  |
| 旧镜像 tag@digest |  |
| 新镜像 tag@digest |  |
| 实际 Compose 项目名 |  |
| 全部数据挂载来源 / 容器内挂载点及覆盖关系 |  |
| 生效 `storage.dsn` 解析后的数据库路径 / `workspace.root`（不记录 secret） |  |
| 配置文件与 secret 注入方式 |  |
| 数据库及各工作区大小 |  |
| Docker 主机可用磁盘 |  |
| 备份目录 / 校验和 |  |
| SQLite `PRAGMA integrity_check` |  |
| 旧镜像可用性（本地/可拉取） |  |
| masterkey 是否仍在原安全位置（只记存在性） |  |

升级前必须同时满足：旧镜像可用、备份完整且已校验、主密钥可用、入口已隔离、目标机资源足够。任一不满足即停止，不进入迁移。

Tribunal 升级注意：镜像 tag 改为 `tribunal:*`；CLI 使用 `/app/tribunalctl`，旧 `/app/reviewctl` 兼容符号链接仍保留。环境变量主名 `TRIBUNAL_SESSION_KEY`、`TRIBUNAL_PUBLIC_URL`、`TRIBUNAL_HTTP_PORT` 优先，旧 `CRC_*` 名仍兼容。复用原 session key 的同一个值，不要重新生成。

## 入口隔离与备份

1. 暂停 GitLab webhook 或按项目禁用 hook，阻止人工触发、定时触发和 API 触发；如不能暂停，先在反向代理阻断 webhook 入口并记录 GitLab 侧可能的重试。
2. 记录旧实例停止时的 queued/running jobs、running/pending workflows 和 pending publications。新实例启动会由 worker/recover 接管并可能重放这些任务，不能假设队列为空；先人工核对 GitLab 已有评论/状态，避免重复副作用。
3. 按[第 7 节](operations.md#7-sqlite-一致性备份与恢复)先核对生效路径与全部挂载，停止旧服务并备份、核验数据库和所有工作区，同时备份实际配置和 secret；仅默认布局可使用其中的单目录命令。保持旧服务停止，不要把真实密钥写入仓库、本文或证据目录。
4. 保留旧镜像、旧卷和升级前快照，直到新实例验收完成；不要让两个实例共享同一 SQLite 卷。
5. 启动新实例会执行迁移、启动 worker、运行 recover/publish pending 和 cleanup，因此断网副本验证必须阻断对 GitLab、OAuth 和模型 provider 的出站访问，并使用占位配置；不得把真实库副本直接接到真实外部服务。
6. 恢复或离线验证使用匹配实际布局的新空卷或空目录，分别恢复并核验各数据部分；不把备份覆盖到旧数据目录，不混入旧 WAL。

## 升级操作（计划）

1. 完成前置记录和备份校验，确认旧镜像与备份均可恢复。
2. 隔离入口，停止旧服务，保存升级前全量快照。
3. 复制快照到隔离环境，启动新镜像；阻断外联，观察迁移、worker、recover 和 cleanup。按[迁移与回退边界](#迁移与回退边界)的已知版本集合核对迁移记录，清单从嵌入文件集合生成，不把最大版本号当数量；并核对本计划涉及的 v1.2.0 迁移 `0017_mcp_config_seal`、`0018_dossier_project` 和 `0020`–`0024`。
4. 隔离验证通过且已获部署授权后，在目标测试数据卷启动新镜像；等待 `/readyz` 200，检查日志和迁移错误。
5. 先完成阶段 A 管理面检查，再执行阶段 B 授权；授权完成前不向普通用户开放业务入口。
6. 按验收矩阵逐项记录；任何跨项目访问、误 PASS、数据损坏或迁移失败都触发回退评估。
7. 隔离外部调用、提交、推送、合并与 Release 都需要相应授权；验收不修改其他共享服务或生产数据。

## 两阶段授权

### 阶段 A：只开管理面

升级后 `project_grants` 为空，已有用户默认没有任何项目访问权。平台 `admin` 标签本身只表示管理面角色，`bootstrap` Bearer 的用户 ID 为 0，没有 grant，不能读取项目业务数据；`projects list` 对 bootstrap 通常为空，不能据此判断项目不存在。

先用管理员凭据列出本地用户和全部已登记项目，结合人工批准矩阵确定“本地用户 ID × 项目 ID × read/manage”：

```bash
docker compose exec -T review /app/tribunalctl users list
docker compose exec -T review /app/tribunalctl projects all
```

- `users list` 与 `projects all` 会自动跟随 `next_cursor` 汇总全部页。
- 未登录过 OAuth 的 GitLab 用户不在本地 `users` 表，无法预先授权；先让其完成一次登录。

### 阶段 B：按数字 ID 授权并验证

本地用户 ID 即 GitLab user id；项目 ID 使用 `projects all` 返回的数字 ID。按批准矩阵先向用户确认实际项目 ID、目标 GitLab 用户 ID 和本次唯一动作，再使用[部署与运维中的受保护单次授权步骤](operations.md#项目授权用户停用和凭据撤销)。每次都重新设置确认过的 ID 和动作，不沿用旧值；该步骤校验输入，只执行一个授权动作并列出结果。只通过管理面授权，不直接写 SQL。

- `projects grants list <项目 ID>` 只请求单页，默认 50 条、上限 200 条，CLI 不会自动翻页；超过 50 条时用管理 API 的 `GET /api/v1/admin/projects/{id}/grants?cursor=...` 继续读取。
- 每次 `set` 后重新 `list` 核对，再让用户用自己的 session/API token 验证业务读取。
- 授权矩阵先由人工批准；禁止用直接 SQL 插入 `project_grants` 代替审批和审计。

## 真实验收矩阵

使用 2 个用户、2 个项目，建议记为 U1/U2、P1/P2。本矩阵是每次升级都要用的模板；完整 2 用户／2 项目矩阵在 v1.1.x 尚无逐项结果，v1.2.0 的真实实例升级已验证迁移应用与 #143 授权迁移，但 `0020`/`0022` 带历史数据回填、完整 2 用户／2 项目矩阵和升级后的新真实评审仍未做。v1.0.0（f143）测试实例的结果见 [v1.0.0 历史验收矩阵结果](#v100-验收矩阵结果)。隔离外部调用会产生真实模型用量，需事先获得授权。「自动化覆盖」列是用 fake store、fake GitLab 和 fake provider 跑的本地回归测试（`internal/server`、`internal/app`），只证明代码路径的语义，不替代真实实例验收。

| 场景 | 操作 | 预期 | 自动化覆盖 |
|---|---|---|---|
| 管理面 | bootstrap 调 `users list`、`projects all` | 成功；项目业务接口仍不可读 | `TestBootstrapBearerIsManagementPlaneOnly`、`TestAdminAccessEndpoints` |
| 仅管理面 | bootstrap 读 P1 项目详情、指定评审、项目统计 | 404，不泄露存在性 | `TestBootstrapBearerIsManagementPlaneOnly` |
| 跨项目 | U1 仅授权 P1，读取 P2 | 404；列表不出现 P2 | `TestProjectAccessIsolationTwoUsersTwoProjects` |
| 只读边界 | U1 对 P1 执行 manage 写操作 | 403 | `TestProjectWritePermissions`、`TestViewerCannotUseUnsafeMethods` |
| 管理授权 | U2 对 P2 有 manage，执行允许的项目写操作 | 成功 | `TestProjectWebhookControlRequiresManageGrant`、`TestExtensionScopeAuthorization` |
| 宿主配置 | U2 用 manage 创建项目级 MCP/Skill/块绑定 | 403；宿主执行配置仍需平台管理员 + manage | `TestAcceptanceManageGrantCannotConfigureHostExtensions` |
| 会话/Token | 同一用户分别用当前 session 和 API token 读取 | 授权结果一致 | `TestAcceptanceSessionAndAPITokenAuthorizeAlike` |
| CSRF | 浏览器会话写操作缺少/带有效 CSRF token | 403 / 200 | `TestCSRFRequiredForUnsafeSessionRequests` |
| 撤销/禁用 | `users revoke` 后旧 token 失效；`users disable` 后 session/token 失效且 OAuth 被拒 | 旧凭据不可用 | `TestAdminRevocationInvalidatesOldCredentials`、`TestDisabledUserCannotLoginOrReuseCredentials` |
| 重新登录 | `enable` 后重新 OAuth；不恢复旧 token | 登录成功、旧凭据仍无效、grant 保留 | `TestAcceptanceReloginKeepsGrantWithoutOldCredentials` |
| 升级会话 | 在线升级后使用原浏览器会话 | 会话仍有效 | `TestSessionSurvivesRestartWithSameKey` |
| webhook 归属 | 启用/停用/重新启用/重建，并保留外部同 URL hook | 只操作持久化自有 hook；外部 hook 保留 | `TestCreateWebhookDoesNotAdoptMatchingURLHook`、`TestDisableWebhookDoesNotDeleteUnrecordedHook`、`TestDeleteProjectRemovesOnlyRecordedHook` |
| SSE | 打开已授权评审流，随后撤 grant 或禁用用户 | 下一轮询关闭，不继续泄露 | `TestReviewStreamClosesOnGrantRevocationAndDisabledUser` |
| 统计 | 有 read 的用户读取授权项目统计；bootstrap 读项目统计 | 仅授权范围可见；bootstrap 404 | `TestProjectAccessIsolationTwoUsersTwoProjects`、`TestBootstrapBearerIsManagementPlaneOnly` |
| Payload | read 用户请求 `include_payload=true` | 403；manage 才可读 | `TestProjectAccessIsolationTwoUsersTwoProjects` |
| 扩展 | read 用户列项目级扩展；访问平台级扩展 | 项目级按 grant；平台级 403 | `TestExtensionScopeAuthorization` |
| 正常发布 | 完成评审并发布 | `published`，汇总评论/状态与 MR 一致 | `TestReviewRunPublishesSummaryOnce`、`TestPublisherRecordsCommitStatusState` |
| 部分失败 | 模拟一项发布失败、其他项成功 | 可重试失败保持 `pending`；永久失败为 `failed`；不重复副作用 | `TestPublisherPartialFailureDoesNotRepeatSideEffects`、`TestPublisherPermanentFailureMarksFailed` |
| 重启恢复 | 发布 pending 或运行中断后重启 | recover 继续，状态最终一致 | `TestReviewRecoverRunsPendingAndPublishes`、`TestReviewShutdownResumesOnStartupRecovery` |
| stale | 发布前改变 MR head/base | `skipped` 并记录原因，不发布旧结果 | `TestPublisherStalePublicationStoresSkippedReason`、`TestPublisherBaseChangeMarksStaleSkipped` |
| INCOMPLETE | 评审结果为 INCOMPLETE | 明确显示 INCOMPLETE，不得写 PASS 或绿灯状态 | `TestReviewIncompleteVerdictPersistsAndNeverReportsSuccess`、`TestAcceptanceIncompleteReviewIsNeverShownAsPass` |

## 回退触发与操作计划

以下为 0 容忍触发，出现任一项即停止放行并评估回退：

- 任何跨项目读取或写入。
- 任何误 PASS，或 INCOMPLETE 被显示为通过。
- 数据损坏、SQLite integrity 失败、workspaces 与数据库不一致。
- 迁移失败、迁移记录不完整，或启动后 schema 与预期不符。

回退操作计划（本文不执行生产回退）：

1. 停止新实例并隔离入口；保存升级后新数据的只读事故快照，保留新卷、旧卷、旧镜像和日志。
2. 按记录的实际布局新建空卷或空目录，确认挂载覆盖关系后分别恢复并核验升级前的数据库和全部工作区，准备匹配的旧镜像、旧配置和原 masterkey；不覆盖旧数据，不混入新 WAL。**启动恢复副本之前必须阻断 GitLab/OAuth/provider 出站访问**，并确认入站维护隔离生效。不能先启动再补防火墙规则，也不能把停用 webhook 当作阻止后台发布。
3. 不使用 down SQL，不删除 `schema_migrations` 行来绕过旧二进制检查，不只回退镜像而保留已迁移数据库。
4. 保持旧服务停止，先在出站阻断下启动旧镜像的恢复副本，按同样的隔离要求处理未知的旧版 worker/recover/publish 行为；不假设旧版提供“仅启动管理面”开关。保留不可变的原始备份，因为副本启动也可能改写任务状态。核对旧数据、镜像 digest、queued/running jobs 和 pending publications，并逐项比对 GitLab 已有外部副作用；核对完成且获得授权前，不解除出站限制。
5. 数据库能打开只允许继续受控管理面/只读核对，不能据此开放普通业务；恢复访问必须满足下述安全边界。旧镜像不能满足项目隔离要求时维持维护状态，转向安全版本修复，不以恢复可用性覆盖授权要求。

### 回退后的安全边界

- 升级后新增的 grant、禁用、撤销、反馈等写入不在旧快照中，回退会丢失；需要重新审批和补录，不能盲目合并。
- 旧快照中的 session/token 可能随数据库恢复而复活。旧代码没有项目隔离，可能让用户看到超出范围的数据。
- 因此回退后保持维护状态：阻断 OAuth 登录、所有用户 token 及既有浏览器 session 的业务请求，仅保留受控运维/管理面通道，不直接对普通用户重新开放。只有在恢复撤销语义或部署安全修复版本后，才可重新开放业务访问。
- 维护入口默认全拒：对普通网络阻断 `/auth/*`、业务 `/api/v1/*`、SSE 和控制台页面；只通过运维独占的回环/受控隧道开放核对所需接口，使用 bootstrap Bearer。该通道拒绝浏览器 Cookie 和个人 API token，包括旧库中的 admin 会话；具体代理/网络规则必须在目标环境验证，不能依赖旧应用实现新 grant 策略。
- GitLab 外部 note、commit status 等副作用不会随数据库恢复自动回滚。恢复发布前必须人工核对已发布内容和状态，避免重复评论、重复状态或错误覆盖。

## 放行与归档

### 放行条件

每次在目标环境升级时逐项填写；下列勾选框针对目标环境，不由本文预先勾选。

- [ ] 前置记录完整，旧镜像和新镜像 digest 可追溯。
- [ ] 全量备份、配置/secret 备份和 masterkey 均可用，恢复演练成功。
- [ ] 入口隔离完成，GitLab 重试和 pending 发布已有人工核对方案。
- [ ] 断网副本完成迁移、worker、recover 和 cleanup 验证。
- [ ] 两阶段授权完成，2 用户/2 项目矩阵全部通过。
- [ ] publication 正常、部分失败、重启恢复、stale、INCOMPLETE 均有记录。
- [ ] 没有未处置的跨项目访问、误 PASS、数据损坏或迁移失败。

### 归档

- 归档内容建议按证据类别保存：前置记录、镜像 digest、备份校验、迁移/就绪日志、授权矩阵、验收结果、回退决策。
- 不得把真实密钥、token、数据库副本或含真实凭据的日志放入仓库。
- 本地证据目录不纳入仓库（根 `.gitignore` 排除）；需要对外引用的证据摘要写进对应 PR 或 Issue。

## v1.0.0 历史验收记录（f143，仅供追溯）

> 本节是 v1.0.0 发布前在隔离测试实例上的验收记录，对应 [PR #30](https://github.com/LeXwDeX/Tribunal/pull/30) 和 [v1.0.0 Release](https://github.com/LeXwDeX/Tribunal/releases/tag/v1.0.0)。它不覆盖后续版本的任何改动；待发布版本的状态见 [v1.2.0 验证状态](#v120待发布验证状态)。本节内容保持当时的事实，不随后续版本更新。

### 结论

- 目标：v1 M0–M6，对应 PR #30。
- 已验证运行时候选/源码快照 `f143e7a7835e1e99345b1df9b289bb499e3c67416598d30e6184a558374eb0ac`（402 文件）的检查通过：`go build ./...`、`go vet ./...`、`go test -race -count=1 ./...`；语句覆盖率 77.09%（17665/22916）；`go mod verify`、65 个模块的 `licensecheck`、许可证 bundle `-check`；Web 27 个测试文件、160 个测试及 `npm run build`；Responses race 20 次通过，`dist` 未变。更早的 `27c9b1c`（77.11%）仅历史。
- 实际镜像 `crc-v1-acceptance:candidate-f143e7a`（ID `sha256:1a20aa96065a24986990de94d0e2e6466df04a379ed2e6b50f076271ff52574e`）构建并通过配置检查；该 tag 是历史验收标识，刻意保留。
- 旧快照的本地 review ACCEPT 不覆盖新的 Responses header。较早的独立代码评审未发现 code blocker，但因缺少 f143 运行时 manifest 与 `12a62d1` 文档 manifest/source-equivalence 而记为 evidence BLOCKING；该缺口已关闭。最终独立 review 对 `12a62d1` 文档树给出 code/documentation PASS、0 blockers；`12a62d1` 相对 f143 只有 6 个 Markdown 文档不同，运行时输入未变。
- 连续两次实际无诊断代理 full deep 均为 0 call errors、0 failed nodes；MCP 成功/调用分别为 10/10 和 10/11（第二次一次模型工具错误已纠正），不能声称所有工具调用成功。两次均 BLOCKING/published；BLOCKING 是合成授权回归的预期结论，不是验收失败。实际镜像、离线恢复和在线替换均 PASS。

### PR #30 回读

- [x] PR #30 已于 2026-10-25T06:18:27Z squash 合并，合并 commit `73465ffde9e9a53b4301b08dff7ea4cf58810c4e`；PR 最终 head `0871450e6060962bcda1d251687bb1ef291832e1` 与合并 commit 上的 go、web、docker 三项 CI 均为 success。
- [x] [v1.0.0 Release](https://github.com/LeXwDeX/Tribunal/releases/tag/v1.0.0) 已发布（pre-release），tag `v1.0.0` 指向上述合并 commit。

### 隔离测试实例结果

- 管理面：bootstrap 可访问 admin 路由（200），项目业务路由返回 404；viewer 仅见第二个测试项目，跨第一个测试项目的项目/评审/SSE/统计均 404，admin users 403。
- OAuth/项目授权：管理员用户对第一个测试项目有 `manage`，viewer 用户对第二个测试项目有 `read`；CSRF 缺失返回 403、有效 token 返回 200；跨项目读取返回 404；viewer 写操作返回 403；既有两个 OAuth 会话跨升级保留。
- SSE/撤权：撤 grant 后已有 SSE 在 1986ms 内关闭；撤权后读取 404，恢复 grant 后读取 200。
- Webhook：真实启用并发幂等；停用、重新启用和重建都保留外部同 URL hook；归属只按持久化的自有 hook ID 判断，不做 URL 匹配。
- GitLab：真实 Note Hook、状态 note 与表情反应、commit status，以及应用新增行（added line）行内评论发布成功。最终回读显示 `ai-review` status 在当时目标 head 上为 failed；命令源 note 为 x、无 eyes，summary 与 status note 各一条。不同随机运行的 finding 集合和行内 diff key 可能不同，不能据此声称所有运行只有一条行内评论；幂等重放/重复发布结果以 PR #30 记录为准。
- 离线恢复与在线升级：应用了当时的全部迁移（1、3–12，共 11 个）；SQLite integrity、用户/授权/会话/任务/工作流/工作区保留。
- Deep：两次均使用 `deepseek-flash` 与 `gpt-6-astra`，两家 provider 均实际调用 MCP，完成 plan/fan-out/cross-verify/synthesis。
- Responses header：adapter 每次 Generate 发送请求级随机不透明 `X-Session-Id`，仅 Responses，无新配置/依赖/400 重试。它是网关兼容措施，不是 OpenAI 标准、会话认证或幂等保证；已部署网关内部根因未证实，缓存/握手成本可能存在。
- UI：f143 隔离实例在 1440 管理设置页和 390 viewer 设置页完成实际截图与 DOM 读取。390 视口为 390×844、scrollWidth 390，无横向溢出；viewer 页仅显示只读说明，无管理按钮。这不等同物理设备或完整 WCAG 验收。
- 范围外：生产部署、容量与计费认证、物理设备/完整 WCAG、Postgres、其他协议/其他 provider 和所有 MCP HTTP backend 不属于 v1 隔离验收范围。
- 上述结果只覆盖该隔离测试实例。

### v1.0.0 验收矩阵结果

按[真实验收矩阵](#真实验收矩阵)的场景记录；空白表示该测试实例未覆盖。

| 场景 | f143 测试实例结果 |
|---|---|
| 管理面 | 200 admin 路由；404 项目业务路由 |
| 仅管理面 | 已覆盖 |
| 跨项目 | 已覆盖 |
| 只读边界 | viewer 写操作返回 403 |
| 管理授权 | 管理员用户 manage 第一个测试项目 |
| 宿主配置 |  |
| 会话/Token |  |
| CSRF | 已覆盖 |
| 撤销/禁用 |  |
| 重新登录 |  |
| 升级会话 | 已覆盖；两个既有 OAuth 会话跨升级保留 |
| webhook 归属 | 已覆盖 |
| SSE | 已覆盖；撤 grant 后 1986ms 内关闭，读取 404，恢复 grant 后 200 |
| 统计 |  |
| Payload |  |
| 扩展 |  |
| 正常发布 | 两次 deep 均 BLOCKING/published；commit status failed；应用新增行行内评论存在 |
| 部分失败 |  |
| 重启恢复 |  |
| stale |  |
| INCOMPLETE |  |

完整 2 用户/2 项目矩阵仍有空白；该测试实例结果不授权向生产用户开放测试实例。

### 证据位置

- 交付证据、原始响应和最终回读以 [PR #30](https://github.com/LeXwDeX/Tribunal/pull/30) 为准。
- 当时的执行日志、运行时快照 manifest、`12a62d1` 文档快照 manifest 与 source-equivalence、f143 截图与 DOM 记录、GitLab 回读 JSON 只保存在当时执行环境的本地证据目录，未纳入仓库；本文不再引用这些本地路径。
