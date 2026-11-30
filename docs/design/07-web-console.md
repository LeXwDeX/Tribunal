# 07 Web 控制台

> 平台内部使用的管理控制台。页面原型见设计画布「GitLab CE 评审平台原型」；本文定义页面、每页用到的 API 和前端技术选型。

> 实现状态：控制台已实现，构建产物由 Go 服务 embed。页面行为、字段和 API 见下文各节与 [HTTP API](03-http-api.md)。
>
> 以下字段/页面存在降级，界面用占位符显示：
> - 工作区 `index_status` 按已存储 SHA 显示 `ready` / `stale` / `unknown`；这是检查点状态，不是实时索引健康证明，历史 SHA 的限制见 [HTTP API](03-http-api.md)。
> - 统计页、总览和项目详情将 `stats.runs` 统一标为「运行次数」，注明含评审与 onboarding。`blocking_ratio` 的分母仍是全部 workflow，onboarding 会稀释该比例；不能解释为仅评审的阻断比例。
>
> 项目设置写接口（`PATCH /projects/{id}`、`PUT .../token`、`POST .../webhook`）已实现，平台配置视图仍为只读。

---

## 1. 技术选型（建议默认）

| 项 | 选择 | 理由 |
|---|---|---|
| 形态 | SPA，构建产物用 `embed.FS` 打进 Go 二进制 | 保持单二进制部署 |
| 框架 | Vite + React + TypeScript | 生态成熟，GPT 生成代码质量稳定 |
| 数据 | TanStack Query（请求缓存与轮询）、原生 `EventSource`（SSE） | 评审详情页需要实时刷新 |
| 路由 | TanStack Router 或 React Router | 二选一即可 |
| 样式 | CSS Modules + CSS 变量（亮色 / 暗色两套 token） | 依赖少，不绑定组件库 |
| 字体 | 自托管 IBM Plex Sans（400/500/600）与 JetBrains Mono（400/500/600）的 latin 子集，来自固定版本的 `@fontsource/*` 生产依赖 | 与设计稿一致，不依赖外部字体服务；中文回退系统字体 |
| DAG 视图 | 自己按拓扑分层布局（列 = 层，行 = 节点），SVG 画连线 | 节点数 ≤ 30，不需要图布局库 |
| 代码与 diff 展示 | `<pre>` + 行号；后续可换 Shiki | 首版够用 |
| API 类型 | 从 Go 结构体生成 OpenAPI，再生成 TS 类型（可选） | 前后端字段一致 |

目录：

```
web/
  index.html
  src/
    main.tsx  app.tsx  api/  pages/  components/  styles/
  vite.config.ts
```

开发时 Vite dev server 代理 `/api` 和 `/auth` 到 Go 服务；生产构建输出到 `web/dist`，由 `internal/server/web.go` embed。

---

## 2. 导航结构

```
总览
评审
项目
  └ 项目详情（概览 / 工作区与上下文 / 设置 / 扩展绑定）
扩展（MCP 服务器 / Skill / 块绑定）
模型与档位
统计与反馈
系统（API Token / 平台配置只读视图 / 用户与账号 / 项目授权）
```

`admin`/`viewer` 是平台标签，项目业务写操作由 API 返回的 `access` 控制：只有 `manage` 才显示按钮；平台管理员对全部已登记项目隐式拥有 `manage`，项目列表的来源列显示「管理员」。平台配置、用户与账号、项目授权标签只对平台管理员显示；模型与档位页面导航仍可见，但 provider/profile 数据只允许平台管理员读取，非管理员会看到权限错误。后端仍逐请求校验。已登录用户都能注册项目，但普通用户的访问 Key 必须能识别出该项目至少 Reporter 的成员，平台管理员免成员检查；已登录用户也都能在“系统 → API Token”自助管理自己的 token。

---

## 3. 页面

### 3.1 总览

| 区块 | 内容 | API |
|---|---|---|
| 运行中 | 正在运行的评审：项目、MR、当前阶段、已用时 | `GET /reviews?status=running` + SSE |
| 近 7 天 | 运行次数（含评审与 onboarding）、BLOCKING 比例、发布条目数、规则丢弃比例、平均/P95 耗时 | `GET /stats` |
| 需要处理 | 工作区异常、token 30 天内过期、发布失败，或带 `publication_error` 的 pending 重试；普通 pending 不告警；provider 连续错误只对平台管理员加载。另含 `completed + verdict=INCOMPLETE` 与含 failed/skipped 节点的 completed 评审：INCOMPLETE 用服务端过滤取首页，有下一页时显示 `N+`；失败/跳过节点没有服务端过滤参数，按已加载的最近评审计数并在文案中标注条数。两类合并为聚合告警 | `GET /projects`、`GET /providers`、`GET /reviews?publication_state=failed`、`GET /reviews?publication_state=pending`、`GET /reviews?status=completed&verdict=INCOMPLETE`、`GET /reviews`（已加载的近期评审） |
| 最近评审 | 最近 50 条（服务端默认 `limit=50`） | `GET /reviews` |

「需要处理」面板的已读（[#656](https://github.com/LeXwDeX/Tribunal/issues/656)）：

- 每条告警行末有「已读」按钮（无障碍名称「标记已读：<标签>」，`aria-describedby` 指向告警正文）。点击后按钮文字变为「保存中…」，无障碍名称同步改为「正在保存：<标签>」，标记 `aria-busy` 与 `aria-disabled` 并忽略重复点击（不用 `disabled`，以免丢失键盘焦点），先取消正在进行的已读记录读取，再等 `PUT /api/v1/alert-acks/{key}` 成功，写入返回后、更新本地缓存前再取消一次，然后才隐藏该行，这样写入前或写入期间发起、写入后才返回的旧读取不会把已隐藏的行带回来；失败时用 toast 提示，行保留。写入结束时若焦点仍在该行按钮上，则焦点回到该行按钮；行被隐藏时移到下一行的已读按钮，没有下一行时移到上一行，都没有时移到「显示已读」切换按钮，不会落到页面 body。例外：写入进行中已读记录读取失败时，已读按钮随「已读记录加载失败」状态整体移除，焦点无处可去，会留在页面 body。写入期间用户已把焦点移走（例如点了页面空白处）时，不再抢回焦点。
- 面板 aside 的「N 项」只统计未读告警；全部已读时显示「无未读告警」（没有任何告警时仍显示「无异常」）。有已读项时 aside 显示「显示已读（N）」切换按钮（带 `aria-pressed`）；展开后已读行以弱化颜色显示，按钮变为「撤销已读」，调用 `DELETE /api/v1/alert-acks/{key}`。不提供「全部已读」。
- 已读记录（`GET /api/v1/alert-acks`）加载完成前不渲染告警行；加载失败（包括已有缓存后的重新读取失败）时不使用缓存的已读记录，显示全部告警、不显示已读按钮，并以 `role="status"` 提示「已读记录加载失败」。宁可多显示，不少显示。写入若恰在读取失败之后才完成，只保存到服务端，不改写本地缓存，失败提示保持到下一次读取成功。
- 已读按用户保存在服务端，换设备或浏览器后仍有效；不同用户互不影响。
- 单对象告警在指纹不变时保持已读，指纹变化即重新出现。项目类指纹都包含项目 `created_at`，项目删除后用同一 ID 重新注册不会被旧记录隐藏；错误文本只以 FNV-1a 哈希进入指纹。
- 告警键由前缀和对象 ID 组成。ID 只含服务端允许的字符（`A-Za-z0-9._:-`）时原样使用，因此已有记录不受影响；含其他字符（例如 provider ID 里的 `/` 或空格）或以 `x:`、`u:` 开头时，ID 改为 `x:` 加其 UTF-8 字节的十六进制；含孤立代理项（没有 UTF-8 形式）的 ID 改为 `u:` 加其 UTF-16 码元的十六进制。两者都是合法键，且不会撞键。编码后仍超过 128 个字符的告警不显示已读按钮，行内显示「标识过长，无法标记已读」。

| 告警键 | 指纹 | 重新出现的条件 |
|---|---|---|
| `token-<项目>` | `created_at\|token_expires_at\|档位`，档位只分 warn（30 天内）/ danger（已过期） | 进入已过期、轮换后再次临近过期 |
| `workspace-<项目>` | `created_at\|hash(last_error)\|last_refresh_at\|base_sha` | 错误分类变化；恢复后再次出错且期间 `base_sha` 或 `last_refresh_at` 有变化。失败的操作两者都不改；普通的成功刷新推进 `base_sha`，onboarding 与成功的上下文生成推进 `last_refresh_at`。已知缺口：恢复时两者都没变（例如刷新得到同一 base 且未重新生成上下文），随后又以同一分类错误失败，告警保持已读 |
| `disabled-<项目>` | `created_at\|revision`（旧服务端无 `revision` 时用 `updated_at`） | 设置或启停状态被修改 |
| `provider-<ID>` | `UTC 日期\|errors` | 同一 UTC 日内错误数上升，或次日仍有错误（近似规则：provider 只有滚动 24 小时计数） |
| `review-<评审>` | `failed` | 不会重新出现；重跑会产生新的评审 ID |
| `publication-<评审>` | `failed\|hash(publication_error)` | 失败原因变化 |
| `retry-<评审>` | `hash(publication_error 或 error)` | 重试原因变化 |

- 聚合告警（「评审未完成」`reviews-incomplete`、「评审节点异常」`reviews-node-issues`）的指纹是已读时所见命中集的 `max(finished_at)` 水位（缺少 `finished_at` 时用 `created_at`），且只增不减。两个时间都缺失或无法解析的命中项不参与水位，并始终计为新增：这类告警会一直保持未读，不会因水位退化为 1970 年而被误当作已读。若一个聚合告警的全部命中项都没有可解析的时间，就没有水位可存，该行不显示「已读」按钮，行内说明「命中项缺少时间信息，无法标记已读」。之后只统计 `finished_at` 晚于水位的命中项，有新增时告警以「自上次已读后新增 N 个…」重新出现；没有新增时视为已读，展开「显示已读」看到的是完整计数。不用 `created_at`（先创建、后结束的评审会被漏掉），也不用已读时间（加载后、点击前才结束的评审会被误算为已读）。只比较已加载的数据，不给 `/reviews` 增加时间过滤；「评审未完成」只有在已加载的命中项全部晚于水位且还有下一页时才保留 `+`；列表按 `created_at` 分页，未加载的较早创建的评审可能在水位之后才结束，这是接受的近似。撤销最后一条已读后「显示已读」自动收起。

### 3.2 评审列表

过滤：项目、状态、结论、档位、触发方式、时间。列：合并请求（标题；下方元信息行依次为 `!iid`、项目、档位）、执行状态、发布、结论、P0 · P1 · P2、时间 / 用时（相对时间在上、用时在下）；档位不单独成列。

未创建评审任务的结果（API 中 `kind: "status_only"`，如 MR diff 为空）也出现在此列表以及概览、项目页的最近评审表中：该行不可点击，合并请求单元格显示 `!iid`、项目和短 head SHA，执行状态列是中性徽标「未创建评审任务」，原因（如「没有可评审的变更（empty diff）」）以中文放在该徽标的 Tooltip 中并通过 `aria-describedby` 关联，不另占一行；另有结论徽标，发布与 P0 · P1 · P2 显示「—」。这类行没有评审详情页。

本页以及概览、项目页共用同一个评审表，其「发布」列只放一个发布状态徽标，原因不单独占一行：发布原因（`publication_error`）以中文放在徽标的 Tooltip 中（已收录的原因码显示中文，未收录的按存储原文显示），完整原因见评审详情的发布区块（3.3）。表格通用约定见 [4.3 表格规范](#43-表格规范)。

### 3.3 评审详情（核心页面）

| 区块 | 内容 | API |
|---|---|---|
| 头部 | MR 标题与链接、head sha、档位、触发方式、状态、结论、项目 `access`；操作按 `manage` 显示取消、重新发布、在 GitLab 中打开 | `GET /reviews/{id}` |
| 未完成原因/评审诊断 | INCOMPLETE 评审或存在警告/未解决信号时显示「未完成原因」/「评审诊断」面板，展示 review 级摘要（优先用 `summary_text`，缺失时用 `summary`）、告警（优先用 `warnings_text`，缺失时用 `warnings`）、`unresolved` 与 dossier 的 `material_warnings`（评审材料降级：受限 ignore、上下文未校验、base 不可用、背景截断）。未解决信号按 `category` 带徽标：「工具不可用」（中性色）、「证据缺口」「评审阻断」，未知分类显示「未解决信号」；分类与中文说明（`text`，缺失时用 `message`）相同的信号合并为一行，列出涉及的节点 ID（节点列表前有读屏标签「涉及节点」），存储的原始 `message` 收在该行折叠的「技术详情」中（仅当原文与显示文字不同时出现）。`warnings_text` 为空数组表示告警都已由未解决信号显示，此时不显示「告警」区；响应缺少这些字段时按 `kind`、`message`、`summary`、`warnings` 显示。结论卡片区分未评审、评审失败与已审范围 | `GET /reviews/{id}` |
| 评审范围 | 有 `scope` 时显示全量/增量、上次→本次 head、覆盖文件数、无法定位问题数；`generated_files > 0` 时显示跳过的生成文件数量与路径（最多 12 条）。只展示 API 返回的字段，旧评审没有 `scope` 时不推断为全量 | `GET /reviews/{id}` |
| DAG 视图 | 按层排列节点，颜色表示状态，点击打开节点抽屉 | `GET /reviews/{id}/graph` + SSE |
| Findings | 表格：级别、标题、文件:行、来源（节点 / provider）、挑战结果、处置、处置理由；可按处置和级别过滤；展开看正文、证据和人工标注 | `GET /reviews/{id}/findings`、`PUT .../findings/{finding_id}/annotation` |
| 发布 | `publication_state`、脱敏的 `publication_error`、汇总评论链接、行内讨论数量、commit status；failed 可重试，pending 等待发布完成（启动恢复或手动重试），skipped 显示原因且不重发 | 详情中的 `publication_state`、`publication_error`、`publications` |
| 节点抽屉 | 参数、输出 JSON、错误、节点 `reason`/`token_free`、每轮 LLM 调用（用量、耗时、stop reason，可展开请求和响应）；skipped 节点显示 `reason` 而不显示红色错误框；节点 `reason` 显示为中文提示并在括号内保留原因代码（如 `unsafe_model_response`、`unsatisfied` 和各类取消原因），未收录的原因显示「节点未完成（原因代码：…）」；空调用列表区分代码节点与「明细已按保留策略删除」，并显示保留小时数与截止时间 | `GET /reviews/{id}/nodes/{node}`、`.../calls` |

`publications.commit_status` 仅含 `success`/`failed`；旧发布键没有状态时为 unknown，界面显示不可用。

人工标注显示已保存结论、操作者和时间。项目 `manage` 选择有效、无效、未确定或未标注后点击「保存标注」，`read` 只读；保存中禁用操作，失败保留旧结论并提供重试。成功后刷新当前评审的 finding 缓存和统计缓存，保留筛选。旧响应没有标注字段时显示未标注。被丢弃条目也可标注。标注不改变发布结果或评审结论，不提供历史记录或并发冲突提示。

### 3.4 项目列表与注册

列表列：项目路径、工作区状态、最近评审、token 过期时间、启用开关（评审档位只有 `default`，列表不再显示档位列）。平台管理员看到全部已登记项目，来源列显示「管理员」；其他用户只看到自己有 grant 或 `global_read` 可见的项目。已登录用户都可看到“注册项目”入口，普通用户填写的访问 Key 需能识别出该项目至少 Reporter 的成员，平台管理员免此检查；注册成功后注册人自动获得该项目 `manage`。

注册分两步：输入仓库完整网址、路径或 ID 和访问 Key，先执行只读「校验连接」，展示项目、身份、角色、scope、有效期和 Git HEAD，并明确「校验通过，尚未保存」。校验按 token 所有者在项目中的成员角色判定：普通用户需至少 Reporter，否则提示权限不足；平台管理员跳过成员检查，但仍需 token 有效、scope 正确且 HEAD 可读。修改地址或 Key 后校验失效，保存按钮再次禁用；校验通过前不能保存。

「保存并初始化」才登记项目、加密保存 Key 并入队后台初始化，会调用模型并消耗 token；注册人自动成为该项目的 `manage` 持有者。高级设置保留分支、跳过 Draft 和自动 webhook，没有档位选择（项目固定使用 `default`）；自动 webhook 默认关闭。Key 仅保存在对话框局部状态，不写入 URL、查询缓存或浏览器持久存储；关闭对话框会清除 Key 和校验结果。

### 3.5 项目详情

| 标签 | 内容 | API |
|---|---|---|
| 概览 | 基本信息、最近评审、本项目统计 | `GET /projects/{id}`、`GET /stats?project_id=` |
| 工作区与上下文 | 工作区状态、base sha、索引状态、最近刷新；操作：刷新、重建索引、重新生成上下文；上下文文档查看与编辑、锁定开关、历史版本 | `/workspace`、`/context-docs` |
| 设置 | 项目 `manage` 可编辑项目设置（没有档位选择）、更新访问 Key、重建 webhook；`read` 只读。`POST /projects/validate` 已认证用户可调用，普通调用方的 token 需能识别出该项目至少 Reporter 的成员（平台管理员免检）；项目 `manage`（平台管理员隐式具备）保存 Key 时直接 `PUT .../token`，由后端校验凭据 | `PATCH /projects/{id}`、`POST /projects/validate`、`PUT .../token` |
| 扩展绑定 | 项目 `read` 可查看项目级 MCP、Skill 和块绑定；写入宿主执行配置仍仅平台管理员，项目 scope 不再要求逐项目 `manage` grant（管理员隐式具备） | `/mcp-servers`、`/skills`、`/block-bindings` |

平台管理员更新访问 Key 时可先做只读校验，返回的项目 ID 必须与当前项目一致；项目 `manage` 不要求调用 validate 端点，直接保存时由服务端校验凭据。该操作只更新平台保存的凭据，不在 GitLab 创建或撤销 token，也不自动初始化或触发评审。

项目概览对 `index: blocked by ignore policy` 复用工作区页的安全中文文案，不显示原始错误；只有工作区 `state=error` 使用红色错误样式，索引降级不算错误。

### 3.6 扩展

- **MCP 服务器**：列表（作用域、名称、命令、状态、工具数）；已有自定义服务器的编辑、删除、启停；「测试」列出工具。平台管理员可新增或粘贴 Claude Code 配置导入。
    - 新增支持 stdio（command、args、env）和 http（url、headers），可设置创建后启用或从单个服务器 JSON 填入表单；测试为草稿测试，不写库。
    - 导入粘贴 `mcpServers` 文档，可逐项或全部测试；任一项校验失败时整批不写入，错误只显示字段路径与固定类别，不回显配置值。
    - 测试结果显示连接状态、延迟、工具总数与截断状态，以及每个工具的名称、描述、只读/破坏性/可绑定注解；失败按固定类别显示并提供重试。工具总数是去重后的数量；服务器公布重复工具名或无效 `inputSchema` 时相应条目不可绑定。固定类别与 HTTP 状态码的映射以 [03-http-api](03-http-api.md) 为准（例如 `too_many_tools` 为 `422`），控制台按错误 `code` 映射。
    - 测试发现的工具以 `mcp__<server>__<tool>` 进入块绑定矩阵；`bindable=false` 的列不可新增授权，已绑定工具仍可取消。停用服务器的测试结果只展示，不进入矩阵；会话内结果不持久化，切换 scope 后清空。
- **Skill**：列表（作用域、名称、描述、来源目录）；已有自定义 Skill 的启停和删除。平台管理员可上传 zip 或登记服务端目录。zip 必须包含 `SKILL.md`，服务端限制归档大小、解压总量和条目数。目录登记要求服务端绝对路径，读取服务端文件系统路径并复制到受管目录，源目录不会被修改或删除；这是高级选项，推荐 zip。成功后列表刷新；同名或非法 manifest 的 400/409 错误保持对话框可重试。内置 Skill 始终启用，不提供替换或删除入口。
- **块绑定**：矩阵视图，行是块（explore / code-review / review / reasoner / validate / verify / synthesize / onboarding），列是可用 MCP 工具和 Skill，勾选即绑定。项目 scope 读取需要该项目 grant 或 `global_read`；写入仍要求平台管理员。矩阵工具来自已保存绑定、当前会话测试结果和 API 返回的 `server.tools`；`bindable=false` 阻止新增授权，已绑定工具仍可取消。

后端立即生效：MCP、Skill 和块绑定保存成功后，下一次评审在本进程内使用新配置；平台 scope 影响全部项目，项目 scope 只影响当前项目；恢复默认的 `restart_required` 为 `false` 时不显示重启提示。多实例部署的其他进程不会收到失效通知。配置文件中的扩展声明仍需重启，控制台不提供文件编辑。

### 3.7 模型与档位

- 用户管理：用户列表的列为用户（显示名在上、用户名在下）、角色（徽标加来源）、全局模式、项目授权数（平台管理员显示「全部」）、状态 / 最近登录（上下堆叠）、操作（管理、停用/启用、撤销凭据）；管理抽屉可提升/降级管理员、开关全局模式、增删用户维度项目授权。新增项目授权默认 `manage`（可读、可写、可删除），也可改为 `read` 只读共享；平台管理员的项目数据访问不依赖这些授权。配置来源与自我降级不可操作。全局用户在页头显示标识，项目列表标记“只读（全局）”，评审页可切换“全部评审/我的项目”。
- 模型列表：显示名、来源标签（配置/用户）、协议、上游 model、base_url host、参数摘要、API key 状态、可用性与原因、被引用节点、近 24 小时调用数/错误率/P50 延迟；同名模型显示短 ID。参数摘要对显式 0/false 给出语义标签；当字段来源为全局默认时显示实际生效值，不再显示未生效的零值标签。配置模型卡片显示逐字段来源徽标、YAML 字段路径和重启生效说明，平台管理员可通过「编辑配置」抽屉写回 overlay（见下）。文件快照已加载但不再包含该 provider（例如对只存在于 overlay 的 provider 执行「重置为 base」）时，卡片显示「已从配置移除，重启后消失」并隐藏编辑入口，直到重启后运行期目录刷新。非平台管理员看到只读提示，不显示编辑入口或管理员故障文案。
- 「全局默认参数」面板：位于「模型」区块之前，只对平台管理员渲染，模型或档位 Drawer 打开时隐藏；隐藏期间未保存的草稿提升到页面状态保留。面板显示 `revision`，按参数分组编辑；「保存全局默认」整体 PUT 当前表单值与 revision；「重置」经确认后按当前 revision DELETE，尚无默认参数或 `revision=0` 时禁用。非指针字段的 0、false 或留空不提交；`temperature` 填 0 会覆盖默认；`reasoning.effort: none` 要求同时勾选 `allow_reasoning_effort_none`。400 的 `details[].field` 显示在对应控件下方，跨模型不兼容项显示在表单级错误中；409 `stale_revision` 显示提示与「重新加载」。重置会让现有可用模型不可用时返回 409 `defaults_in_use`，确认对话框保持打开并列出受影响模型与 `models.<id>.<字段>`，确认按钮变为「仍然重置」；服务端未返回 `details` 时显示兜底提示。再次确认以 `force=true` 强制重置，成功后关闭对话框、刷新模型与配置并提示检查受影响模型。确认文案说明依赖默认值的模型会恢复为只使用自身参数与内置/协议默认，依赖默认 `max_tokens` 的 anthropic 等模型可能变为不可用；进入强制模式后改为提示依赖当前默认值的模型将不可用、需要补充模型参数或重新设置默认值。面板说明明确只对 `user:` 模型生效，`config:` 模型由配置文件负责，并提示保存与重置都会对现有 `user:` 模型做协议交叉校验。保存或重置还会复校已存的 `review_profile_overrides`，失效字段以 `overrides.<节点>.params.<字段>` 路径显示：会让覆盖失效时，保存返回 400 `validation_failed`，重置未强制时返回 409 `overrides_in_use`；强制重置会提示审计记录受影响字段。用户模型卡片在参数下方列出「全局默认」继承项。
- 「评审档位」区块顶部是「全局默认」卡片（`default` slot），显示生效模型（显示名与短 ID）、来源、配置值和生效参数（`effective_params`）及参数来源；下方 6 个可配置节点（explore、四路 lanes、challenge）逐项显示生效模型、来源标签（覆盖/全局默认/配置/配置默认/派生，以 API 返回的 `source` 为准）和生效参数/参数来源。多个节点的 `vote_identity` 相同时提示「这些节点会被计为同一模型」并列出节点（含全局默认）。
- 管理员在 Drawer 中编辑两层：顶部「全局默认」卡片可设置模型与 `max_tokens`、`temperature`、`reasoning.effort`（含 `max`）、`thinking.budget_tokens`、`thinking.type`；下方 6 个节点用相同控件逐项覆盖。每个输入下方显示继承值与来源：未填写时显示「继承值 … · 来源 模型/全局默认」，已填写时显示「覆盖中」及清除后的继承值；修改全局默认会立即更新节点下方的继承提示。`thinking` 覆盖按对象整体生效：本层只要填写任一子字段，未填写的子字段不继承，界面提示整体覆盖；只有本层没有 thinking 覆盖时才显示继承的整个 thinking 对象。不能解析模型目录时继承值显示「未知」，不把已清除的旧值或节点自身的覆盖当成继承值。不可用模型禁用并显示原因。
- 保存时只重建并提交实际填写了值的覆盖项（整体 PUT overrides 文档的协议不变），没有填写任何值的节点不会出现在文档中，已保存的覆盖会原样回填并保留；「清除<节点>覆盖」或「清除全局默认覆盖」清空表单后保存即恢复继承；「恢复为配置」调用 DELETE 清除全部覆盖。保存和恢复都带当前 revision：400 的 `details[].field` 路径显示在对应输入旁，错误与 409 刷新提示显示在全部字段集下方（409 提供重新加载）。非管理员只读，不渲染写控件。
- 管理员可通过 Drawer 新增或编辑用户模型；表单按连接、采样、推理和限流分组。API key 三态（保持不变/替换/清除）只存在抽屉局部状态，关闭即清空；保存前测试调用草稿测试端点，编辑且 key 不变时不发送 key。预设入口只在新建模型时显示，从 `GET /api/v1/model-presets` 拉取，点击只填入本地表单，不立即写库；404 视为旧服务端并静默隐藏，非 404 失败显示可重试提示。`max_tokens` 留空表示模型默认（DeepSeek 默认 8K/64K/128K，不是最大输出），anthropic 留空时前端直接报错；`max_concurrency` 新建时默认留空，填 0 显示不限制本地并发的警告。anthropic 的 `thinking.budget_tokens` 为 0 或留空表示不设置，启用时必须不小于 1024 且小于生效的 `max_tokens`：模型显式填 0 或留空但继承全局默认时，按继承后的生效值校验。删除被引用模型显示 409 引用位置；revision 冲突提示重新加载；出站被拒显示专门说明。配置模型仍只读，模型级参数改用「编辑配置模型」抽屉写回 overlay。本页只允许平台管理员读取，其他用户看到权限错误，写入口隐藏。
- 模型测试分为「连通性测试」与「工具调用测试」：前者验证端点可达；后者调用 `POST /api/v1/models/{id}/probe`，要求模型返回真实的 `submit_result` 工具调用，只返回文本时提示不支持。用户模型抽屉保留「保存前连通性测试」的草稿测试；「工具调用测试」只针对已保存模型。`config:` 模型的「连通性测试」与「工具调用测试」都针对已保存的文件生效配置，不测试抽屉中未保存的参数；保存并重启后新参数才参与运行。
- 「编辑配置模型」抽屉：平台管理员在 `config:` 模型卡片点「编辑配置」打开，按连接、采样、推理与能力、限流与窗口分组；每个字段的说明文字显示来源（内置默认/基础配置/overlay），卡片上的来源标签才是徽标。`base_url` 可为空，留空时沿用协议适配器默认端点；非空时要求绝对 http(s) URL，且不含凭据、查询或片段。`reasoning.effort: none` 要求同时开启 `allow_reasoning_effort_none`。`max_concurrency` 与 `rpm` 的显式 0 显示为 0，`max_tokens` 与 `context_window` 的 0 显示为空。保存只提交实际变化的 `providers.<名称>.*` 叶子并带 `base_revision`、`overlay_revision`；保存后以保存前的 `overlay_revision` 为基线，按约 1 秒间隔轮询 `GET /api/v1/config`，快照出现任何不同的 revision（包括其他管理员写入导致的更高 revision）即结束并重新启用编辑；15 秒仍未更新或快照请求失败时显示提示并恢复编辑。无变化时不写文件。抽屉打开期间 revision 变化会重建表单并提示，避免静默丢弃草稿。「重置为 base」经确认后删除整个 `providers.<名称>` 覆盖；仍被 `profiles`（含 `profiles.default`）或 0028 节点覆盖引用时，一次 409 `provider_in_use` 同时列出两类引用，不修改数据库或档位。卡片与抽屉列出 0028 节点覆盖；「在评审档位中清除」打开既有档位抽屉。API key 只显示是否配置（只读），不回显凭据。仅平台管理员渲染写入口，服务端同样拒绝非管理员。overlay 不热替换，重启后未终态评审可能以 `profile_hash_changed` 取消。
- 评审档位：只显示 `default`，标题为「评审档位」，按固定的八步拓扑列出各步骤及其 provider：探索（`explore`）、提出（`code-review`、`review`、`reasoner`、`validate`）、挑战（`verify`）、裁决（`adjudicate`）、汇报（`synthesize`），并展示预算。`onboarding` 单独标为「项目接入」，不是评审档位。
- 手动触发评审的对话框也没有档位选择；评审详情的 DAG 阶段轨道中，`explore` 和 `plan` 归入「规划」，`code-review`、`review`、`reasoner` 和 `validate` 归入「提出」。「模型与档位」页的「项目接入」一行在 onboarding 没有配置 provider 时显示「未配置」。

### 3.8 统计与反馈

- 当前页面展示总体及按项目、provider、块的运行数、平均/P95 耗时、有效耗时样本数与 UTC 日趋势。项目统计工作流；provider/块统计已启动节点，每个当前节点行只计一次，不按 LLM 调用轮次或重试次数累加，无 provider 的代码节点只进入块统计。
- 「评审口径」面板读取 `GET /api/v1/stats/reviews`，只统计 `kind=review`：`blocking_ratio` 以评审为分母，`all_*` 提供含 onboarding 的并列分母，便于和总体统计对照。`model_details_purged=true` 时提示模型明细已删除、零值不代表模型未被使用；该字段与总体统计同为数据驱动，没有调用时为 `false`。
- 「反馈采集健康」面板展示 `feedback_collection.last_collected_at`、`last_error_class`、`last_error_at`；有错误类别时用 `role="alert"`，成功后清除。字段缺失显示“不可用”，不显示为健康。
- 「工作区容量」面板展示 `workspace_capacity.measured_at`、`total_bytes`、`limit_bytes`、`over_limit`；`over_limit=true` 时用 `role="alert"` 告警，`limit_bytes=0` 显示“未配置”而不是零容量。回收默认禁用。
- 「按模型」表展示 `by_model[].calls`、`errors`、`error_rate`、token、平均延迟和 `errors_by_kind` 固定类别徽标；不显示上游错误正文。
- 趋势用日期表格：宽屏下不横向滚动，仅视口宽度不超过 720px 时在表格自己的容器内横向滚动（见 [4.3 表格规范](#43-表格规范)）；每个项目/provider/块可展开每日明细。筛选和日桶按 workflow 创建时间，日桶用 UTC；只返回有记录的日，不补零。节点指标仅表示最新一次尝试，不代表完整重试历史。
- 运行次数含评审和 onboarding；`overturned_ratio` 标为「规则丢弃比例」，是规则裁决 `drop` 的占比，不是「被挑战推翻」或模型准确率。
- 旧响应缺字段显示不可用，已知空数组显示空状态，非法趋势不显示部分合计。
- 反馈原始计数、provider/角色归因、人工质量指标的定义与样本口径见 [HTTP API](03-http-api.md#45-系统)；界面只展示接口返回值，不显示部分或伪造的百分比。

### 3.9 系统

- 标签：API Token、Webhook 投递、平台配置（只读）、用户与账号、项目授权；平台配置、用户与账号、项目授权只对平台管理员显示。「Webhook 投递」对已登录用户可见，只读展示按项目与 MR 聚合的投递数量、最后投递时间、入队/忽略/拒绝计数与忽略原因；无 MR 的投递归入“未知 MR”。数据来自 `GET /api/v1/webhook-deliveries`，按调用者项目访问权限过滤。
- API Token 标签在到期前 14 天显示提示；「续期」按同名签发新明文并立即让旧明文失效，新明文只显示一次。
- 会话签名有效且未过期、但存储行已被每账号最多 10 个会话的上限淘汰时，控制台提示「已在其他登录中被替换」，需要重新登录。
- 用户与账号列表中，配置来源账号（`role_source=config`）和当前登录账号的「停用」按钮（可访问名称「停用账号」）用 `aria-disabled` 禁用并保持可聚焦，原因放在按钮的 Tooltip 中并通过 `aria-describedby` 关联；服务端拒绝时使用 `protected_user` 专门文案。
- 平台配置（只读）标签顶部有「配置来源与待重启」面板，约每 5 秒轮询 `GET /api/v1/config/status` 与 `GET /api/v1/config`，显示 applied / 待重启徽标、base 与 overlay 的短 revision（overlay 缺失时显示「未挂载」）、`last_error`（`role="alert"`）和 `warnings`（`role="status"`）。
- 面板以表格列出文件生效的标量配置项：路径、值、来源徽标（内置默认/基础配置/overlay）。数组和映射只通过标量叶子显示；本页不提供编辑。配置模型的编辑入口在「模型与档位」页。
- revision 变化时，前端让 settings、providers、profiles、models 和配置快照相关查询失效并重新拉取。
- 文件生效值按内置默认、`--config`、overlay 依次合并，不含数据库覆盖；运行中的服务使用启动快照，待重启项在重启后生效。

---

## 4. 交互约定

- 所有破坏性操作（注销项目、删除 MCP、取消评审）二次确认。
- 长操作（注册、刷新、触发评审）返回 job ID，页面用 toast 提示并跳转到对应详情。
- 分页列表的「重试加载更多」复用失败请求的同一 cursor，保留已加载项；「刷新」重新加载已加载页并从第一页开始。
- 时间显示为相对时间，悬停显示绝对时间（本地时区）。
- 表格超出宽度时在容器内横向滚动（宽度、滚动、分页与单元格约定见 [4.3 表格规范](#43-表格规范)）；窄屏下侧边导航收起为顶部菜单。

### 4.1 说明文字位置

| 类型 | 组件 | 位置与关联 |
| --- | --- | --- |
| 字段说明 | `Field` 的 `hint` | 控件下方；id 为 `<htmlFor>-hint`，仅在包裹单个控件子元素时由 `Field` 自动并入 `aria-describedby`，多控件字段（如 select + input）需手动设置；错误在 hint 之后，保持 `role="alert"` |
| 页面说明 | `PageHeader` 的 `description` | 标题下方 |
| 面板说明 | `Panel` 的 `note`、`TableNote` | 内容之后，即面板底部；非 flush 用 `.panelNote`，flush 用 `.tableNote` |
| 工具栏状态 | `Toolbar` 的 `status` | `role="toolbar"` 元素之后，不放进 `actions`；传空字符串仍保留 live region 节点，需要可靠播报时不要用 `undefined` 卸载 |
| 操作说明 | `ActionHint` | 按钮组下方 |

`Panel` 的 `aside` 只放计数、状态、来源短标签、链接和操作，长说明不放在这里。警示与错误保持 `role="alert"` / `role="status"`，不降级为普通说明。

### 4.2 UI-KIT 表单与控制原语

`web/src/components/ui.tsx` 提供以下原语，新页面和新表单优先复用。

| 原语 | 约定 |
| --- | --- |
| `Select` | 单选 combobox；空值显示 `emptyLabel`，默认「继承」；空值语义为「全部」等其它含义时显式传入 `emptyLabel`。键盘、ARIA（`aria-activedescendant`）与点外关闭由原语负责。 |
| `Checkbox` | 视觉隐藏原生 `input`，保留 label 点击、Space 与 `focus-visible`。组件自带 label，不要再包在 `Field` 里，避免重复关联 label；需要说明文字时用 `FieldHint` 并手动设置 `aria-describedby`。 |
| `DatePicker` | 值格式 `YYYY-MM-DD`，按本地日历日处理；支持 `min`/`max`、手动输入、清空、Esc 与点外关闭。不得用 `new Date('YYYY-MM-DD')`（按 UTC 解析会使日期偏移）。模态（`Dialog`/`Drawer`）内弹层 portal 到最近的模态容器，其余场景仍 portal 到 `document.body`，无需页面传参。模态内日历处于 `aria-modal="true"` 子树中，焦点陷阱会包含日历控件：日历内按 Tab/Shift+Tab 会关闭日历并把焦点交回输入框，点击月份标题、星期行或弹层留白等不可聚焦区域不会关闭，只有焦点真正离开控件与弹层或点击真实外部区域才关闭；月份导航按钮保持焦点，disabled 关闭且焦点位于日历时，焦点不落到 `<body>`，极矮视口下弹层留在视口内、保留最小可用高度并内部滚动。限制：只识别本库的 `Dialog`/`Drawer`，自建模态容器收不到该能力，弹层回落到 `document.body`，可能与其焦点陷阱冲突；弹层为 `position: fixed`，模态容器或祖先使用 `transform`/`filter` 等会改变 fixed 包含块，导致定位偏移，因此应复用 UI-KIT 的 `Dialog`/`Drawer`。 |
| `NumberField` / `SearchField` / `Textarea` | 保留原生可访问语义（`spinbutton`、`searchbox`、文本域），隐藏浏览器默认 spinner/清除叉；`Textarea` 传 `code` 使用代码变体。 |
| `Tooltip` | hover 与 focus 显示、Esc 关闭，通过 `aria-describedby` 关联；不使用 DOM `title`。 |
| `Disclosure` | 保留 `<details>` / `<summary>` 语义，隐藏原生 marker，使用自定义 chevron。 |

例外：移动端原生日期滚轮、滚动条、密码管理器、textarea resize、焦点与选区仍保留浏览器行为；这些原语不新增 npm 依赖。

### 4.3 表格规范

控制台所有数据表都通过 `web/src/components/ui.tsx` 的 `DataTable` 渲染。页面不直接写 `<table>`，页面样式模块也不设置 `table`、`thead`、`tbody`、`tr`、`th`、`td` 元素选择器；列宽等差异用单元格（表头）上的 class 设置。

| 原语 | 约定 |
| --- | --- |
| `DataTable` | `label` 必填，是表格的可访问名称，使用中文。`minWidth` 取 `none` / `sm` / `md` / `lg` / `xl`（缺省 `md`），分别为不设最小宽度或 480 / 640 / 760 / 920px，仅在视口宽度不超过 720px 时生效。`fixed` 启用固定布局，列宽由表头 class 决定。`isEmpty`（没有数据行）时不渲染空表：`loading` 显示共享的 `LoadingState`，`error` 显示 `ErrorState`（传 `onRetry` 时带「重试」按钮，`errorTitle` 改标题），都没有则显示 `empty`（缺省为标题「暂无数据」的 `EmptyState`）。已有数据行时刷新失败，错误显示在表格上方，表格保留。 |
| `tableCell` | `num`（右对齐、`tabular-nums`、不换行）、`mono`（等宽小字）、`nowrap`（不换行）、`muted`（弱化文字色）、`actions`（右对齐、不换行，用于操作列）。同一列的 `<th>` 和 `<td>` 都加同一个 class，表头与单元格共用同一种对齐。 |
| `TableActions` / `TableAction` | `TableActions` 把一行的操作按钮右对齐排列。`TableAction` 是行内唯一允许的按钮：紧凑尺寸、统一的次要视觉权重，`tone="danger"` 为描边危险样式；破坏性操作仍用 `ConfirmDialog` 二次确认。 |
| `ReasonBadge` | 状态徽标。可选的 `reason` 显示在 `Tooltip` 中并通过 `aria-describedby` 关联，徽标的锚点可用键盘聚焦；没有 `reason` 时只渲染徽标。 |
| `TablePager` / `useClientPage` | 数据已在客户端时的分页：`useClientPage`（`web/src/lib/hooks.ts`）按每页 20 行（`TABLE_PAGE_SIZE`）切出当前页，`TablePager` 显示「第 x / y 页 · 共 N 条」与「上一页」「下一页」，只有一页时不渲染。游标 API 不用它们，沿用共享的 `Pagination`「加载更多」。 |

- **垂直居中与尺寸**：所有 `th`、`td` 都是 `vertical-align: middle`。表头行高 36px，数据行最小高度 44px，数据单元格内边距 8px × 12px（`--space-sm` × `--space-md`），表头左右内边距同为 12px；悬停行底色用 `--surface-2`。
- **滚动与分页**：表格没有内部纵向滚动：不设 `max-height`，不出现内部纵向滚动条，每一行都显示；长列表靠分页，客户端已有的数据超过 20 行用 `TablePager`，游标 API 用「加载更多」。桌面宽度（视口宽度超过 720px）下表格必须放得下，不出现任何横向滚动条：表格宽度 100%，列宽自适应，长文本换行；徽标必须完整显示，不得被裁切（`Badge` 本身对溢出内容会截断，列宽要为它留足）。放不下时从设计上解决，不得用宽屏滚动兜底：把相关数值合并进同一个单元格并上主下次堆叠（如「按模型」表的「模型 / 提供方」「错误 / 错误率」「输入 / 输出 token」「平均 / P50 延迟」）、删掉价值低的列，或把次要字段移入 Tooltip 或可展开行。目前唯一的例外是扩展页的「块绑定」矩阵：列数随工具数量增长，在自己的容器内横向滚动。其余表格只有在视口宽度不超过 720px 时才按 `minWidth` 保持最小宽度并在自己的容器内横向滚动；页面本身始终不横向滚动。
- **数字**：数字列的 `th` 与 `td` 都用 `tableCell.num`。整数用 `formatNumber`（千分位），比例用 `formatPercent`（1% 以下最多 2 位小数，其余最多 1 位，如 0.14%、25%），延迟用 `formatLatency`（如 412ms、6.8s、1m 30s），耗时用 `formatDuration`，均在 `web/src/lib/format.ts`。不显示原始浮点数。
- **状态列**：一个状态单元格只放一个徽标（如「已发布」「已跳过」「失败」）。原因放进徽标的 Tooltip（`ReasonBadge`）并用中文表述，例如原始值 `review cancelled` 显示为「评审已取消」，不在单元格里另起一行；详情页可以展示完整原因。
- **表头**：表头用中文，原始字段名只允许出现在 Tooltip 中；合并了相关值的列在表头里用斜杠连接各项，主值在前。例如「按模型」表的表头是「模型 / 提供方」「调用数」「错误 / 错误率」「输入 / 输出 token」「平均 / P50 延迟」「错误类别」。
- **重复说明**：每一行都会重复的说明（例如某个操作为什么被禁用）不写进每一行，放进控件上的 Tooltip（`aria-describedby`），或表格下方的一条说明（`TableNote` 或 `Panel` 的 `note`，位置见 4.1）。
- **操作列**：放在最后一列并右对齐，`th` 与 `td` 都用 `tableCell.actions`，表头文字为「操作」。
- **回归检查**：`web/tests/table-primitive.test.tsx` 随 `npm test` 运行，拒绝 `ui.tsx` 之外的 `<table>`、源码中残留的旧 `dataTable` / `tableWrap` 类、`styles/ui.module.css` 与 `styles/global.css` 以外样式里的 `table` / `thead` / `tbody` / `tr` / `th` / `td` 元素选择器，以及共享样式中 `.tableScroll` 上的 `max-height` 或内部纵向滚动、`th` / `td` 丢失 `vertical-align: middle`。
- **视觉检查**：改动表格的页面，按 `AGENTS.md` §6 在 1440 与 390 宽度、亮色与暗色主题下检查。

### 4.4 字体、字号刻度、触控尺寸与无障碍检查

- **字体打包**：`web/src/styles/fonts.css`（由 `web/src/main.tsx` 引入）手写 `@font-face`，直接引用 `@fontsource/ibm-plex-sans` 与 `@fontsource/jetbrains-mono` 包内的 latin 子集 woff2 文件，`unicode-range` 沿用 Fontsource 的 latin 子集，但去掉 U+2000-206F（通用标点）：中文界面文字里的引号、破折号、省略号都在这个区段，必须和前后的中文一起用系统中文字体显示，否则会混入拉丁字体的字宽。字重只取样式实际用到的 400（`--fw-regular`）、500（`--fw-medium`、`--fw-semibold`）和 600（`--fw-bold`），共 6 个 woff2 文件，构建时打进 `web/dist`，不请求外部字体服务；不打包 woff 回退文件，控制台支持的浏览器都能读取 woff2。每个 `@font-face` 都设置 `font-display: swap`，字体加载完成前先用回退字体显示文字。中文字形不打包，按 `--font-sans` 字体栈回退到系统中文字体。字体许可证为 SIL OFL 1.1，两个包仍是 npm 生产依赖，由 `scripts/licensebundle` 写入 `licenses/THIRD_PARTY_NOTICES.txt`。`web/tests/fonts-657.test.ts` 检查字体声明，并确认 `web/dist` 里只有 woff2。
- **字号刻度**：`npm run check:styles`（`web/scripts/stylecheck.mjs`）每次运行都从 `web/src/styles/tokens.css` 的 `--fs-*` 变量解析允许的字号，不再维护一份写死的列表，改 token 后守卫自动跟随。`font-size` 和 `font` 简写里的 px 字号不在刻度内时报 `font-scale` 错误；在刻度内但写成字面值时报 `scale-literal` 错误，并提示对应的 `var(--fs-*)`。`em`、`%`、`inherit` 等非 px 写法不受限制。
- **触控尺寸**：视口宽度不超过 900px 时，`--control-h` 为 44px。日历（`DatePicker`）的日期格、翻月按钮和底部操作按钮都按 `--control-h` 设置宽高，可点区域不小于 44px。弹层按触控尺寸改为 340px 宽、最高 432px，四周内边距收窄为 8px，视口不窄于 360px 时能完整放下七列 44px 的日期格。视口窄于 360px 时，弹层宽度为视口宽度减 16px（320px 宽的手机上为 304px），此时日期格之间不留间隙、内边距收窄为 4px，日期格改为平分列宽，每列不小于 40px，高度仍为 44px。日历打开期间会监听这个断点，旋转屏幕或调整窗口跨过 900px 时，弹层随之换成对应尺寸。桌面尺寸不变（日期格 32px 高、弹层 292×360px）。`web/tests/controls-a11y-601.test.ts` 和 `web/tests/ui-controls.test.tsx` 锁定这套样式契约、弹层尺寸和断点切换。
- **控件描边**：`--control-border` 用于输入框、下拉、复选框、次要按钮和日历「今天」标记的描边，这些描边用来识别控件，在两套主题下对所有底色的对比度都不低于 3:1。`--border`、`--border-strong` 只用于分隔线和容器边缘，不受这条约束。
- **axe 自动化**：`web/tests/a11y-axe.test.tsx` 在 jsdom 中用 `axe-core`（开发依赖）检查总览、评审列表、评审详情、项目列表、项目设置、注册项目对话框（校验通过状态）、扩展、模型与档位、统计与反馈、系统页面。页面都放在应用外壳里渲染并使用 mock 数据，亮色和暗色主题各跑一遍，出现 serious 或 critical 违规即失败；另有一项用例确认 axe 在 jsdom 中能报出违规，防止检查空转。唯一排除的规则是 `color-contrast`：jsdom 不做布局和绘制，axe 无法得到实际的前景色和背景色。
- **颜色对比度**：`web/tests/contrast-tokens.test.ts` 解析 `tokens.css` 的亮色（`:root`）与暗色（`:root[data-theme="dark"]`）token，带透明度的颜色先叠加到所在底色上再计算 WCAG 对比度。正文、次级与弱化文字、链接、导航、按钮、徽标、代码文字和状态色文字不低于 4.5:1。评审结论标记是 18px、字重 600，达不到 WCAG 大字的标准（24px，或粗体 18.66px），因此也按 4.5:1 校验，测试中没有任何组合使用大字的 3:1 放宽。控件描边、焦点轮廓、输入框聚焦边框（`--accent`）和状态圆点不低于 3:1。`--accent-ring` 是聚焦边框外侧的光晕，聚焦状态由 `--accent` 边框和轮廓标示，因此不单独校验。
- 以上是 mock 数据和 token 层面的自动化检查，不代替真实部署环境下的目测验收。
