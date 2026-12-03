# 03 HTTP API

> 服务对外提供三类接口：GitLab webhook、管理 API（Web 控制台和 `tribunalctl` 共用）、健康检查。
> 管理 API 前缀 `/api/v1`，请求和响应都是 JSON（SSE 除外）。

> 主体接口已有本地实现，覆盖 webhook、健康检查、OAuth 持久会话、管理 API 和 API token，并补充项目/评审摘要与 `stats.feedback`（含 `by_provider` 归因）。`auth.bootstrap_token_env` 指向的管理员 Bearer token 仍可用于平台管理脚本，但不授予项目业务数据访问；浏览器登录需要配置 `auth.oauth`。已验证运行时候选/源码快照 `f143e7a7835e1e99345b1df9b289bb499e3c67416598d30e6184a558374eb0ac`（402 文件）的隔离实例覆盖 OAuth/项目授权、CSRF、webhook 归属保护、GitLab Note Hook/状态 note/commit status/应用新增行行内评论、升级恢复和 SSE 撤权关闭；连续两次无诊断代理 deep 均 0 call errors/0 failed nodes（MCP 10/10、10/11）。最终 commit/CI/Release 事实以 [PR #30](https://github.com/LeXwDeX/Tribunal/pull/30) 为准。实现差异见正文对应小节。

---

## 1. 通用约定

### 认证

| 调用方 | 方式 |
|---|---|
| GitLab webhook | `X-Gitlab-Token` 与项目的 webhook secret 比对（常量时间比较） |
| Web 控制台 | GitLab OAuth 登录后下发会话 cookie（`HttpOnly`、`Secure`、`SameSite=Lax`）；写操作要求 `X-CSRF-Token` |
| `tribunalctl` / 脚本 | `Authorization: Bearer <api_token>`；bootstrap Bearer 仅用于平台管理面 |

平台角色只有 `admin` / `viewer`，按请求合并当前 `auth.bootstrap_admins` 与数据库授予的平台角色：`id:<n>` 条目按 GitLab 用户 ID 匹配；用户名条目在首次以 admin 身份出现时绑定到当时的 GitLab 用户 ID（`admin_bindings`），之后同名但 ID 不同的账号只得到 `viewer` 并记录告警；数据库授予的角色由用户管理接口维护。`users.role` 只记录签发时标签，不作为已有 token 的权限来源。拥有本地用户 ID（`users.id > 0`）的平台管理员对全部已登记项目隐式拥有 `manage`：可读取项目、修改设置、轮换 token、管理 webhook、触发/取消/重发评审、管理工作区与项目扩展、删除项目，无需逐项目 grant。静态 bootstrap Bearer 没有用户 ID，不具备这一隐式权限。

非管理员的项目业务数据由本地 `project_grants` 的 `read` / `manage` 决定，默认没有授权；平台管理员的隐式 `manage` 不写入 grant，也不要求 `access_source=grant`。用户开启 `global_read` 后无需逐项目 grant 即可读取全部项目（含之后新登记的项目），但写操作仍要求对应项目的 `manage`；平台管理员不再依赖 `global_read`。无访问权限或项目不存在统一返回 404；只有 `read` 时执行写操作返回 403。列表、详情、统计、SSE、上下文和项目扩展在查询或流式读取时按同一访问规则过滤；删除 grant 后，若用户没有其他 grant 或有效的 `global_read`，已有 API token 会失去该项目访问并关闭已打开的 SSE，停用用户会撤销全部会话和 API token，其全局读取同时失效。

`auth.bootstrap_token_env` 指定的静态 Bearer 只用于平台管理面：没有本地用户 ID，也没有任何项目 grant，不能读取项目业务数据——带项目范围的读取（项目详情、带 `project_id` 的统计、评审详情/流、项目扩展）返回 404，不带项目过滤的业务列表（如 `GET /api/v1/projects`、`GET /api/v1/reviews`、`GET /api/v1/stats`）返回 200 空结果/空聚合；它仍可调用管理面接口并注册项目，注册后不产生 owner grant。它的轮换由部署方更新环境变量并重启；`bootstrap_admins` 变化同样在重启后生效。

浏览器会话保存在 SQLite `sessions` 表，cookie 保存随机 token 及其 HMAC 签名，数据库只保存 token 的 SHA-256。CSRF token 由会话 token 和 `TRIBUNAL_SESSION_KEY` 派生，不单独存储；无效 CSRF 返回 403 `csrf_invalid`，控制台收到后会重新读取 `/api/v1/me` 并自动重试一次写请求。固定 `TRIBUNAL_SESSION_KEY`（旧名 `CRC_SESSION_KEY` 仍兼容，新名优先）时，重启后未过期会话仍有效；未设置时进程内随机生成 key 并输出告警，旧 cookie 在重启后失效。

### 错误格式

```json
{ "error": { "code": "not_found", "message": "project 42 not registered", "request_id": "01J…" } }
```

| HTTP | code |
|---|---|
| 400 | `bad_request`、`validation_failed`（附 `details` 字段数组） |
| 401 | `unauthenticated`（无 session cookie，或 Bearer 凭据无效，含未知/已吊销）；`session_expired`（无 Authorization 且带 session cookie，但会话不可用）；`session_evicted`（会话签名有效且未过期，但存储行已被每用户会话上限淘汰）；`token_expired`（API token 已过期） |
| 403 | `forbidden`；`csrf_invalid`（浏览器会话的 CSRF token 无效） |
| 404 | `not_found` |
| 409 | `conflict`（如工作流已在运行、项目已注册） |
| 422 | `gitlab_rejected`（GitLab 返回错误，附原始状态码） |
| 429 | `rate_limited`（注册/校验端点按用户限流；带 `Retry-After`） |
| 500 | `internal` |
| 503 | `unavailable`（依赖未配置，或服务端内部超时且客户端仍在连接） |

### 分页

列表使用游标分页：`?limit=50&cursor=<opaque>`，响应带 `next_cursor`（没有更多时为空）。`limit` 默认 50，范围为 1–200；超出范围返回 `400`。当前覆盖评审、finding、节点调用、上下文文档，以及 projects、api-tokens、mcp-servers、skills、block-bindings，还包括管理面的 users、admin projects 和 grants。

上述管理列表的 cursor 绑定列表类型和筛选条件：projects 绑定 `q` / `enabled` 和访问范围，API token 绑定当前用户，扩展列表绑定 `scope` / `project_id`，users/grants 绑定各自列表类型和项目。跨列表、跨用户、跨访问范围或改变筛选后续用 cursor 返回 `400 bad_request`，不能复用。

兼容性：只请求一次列表的旧客户端现在只会看到第一页（最多 50 条），必须循环 `next_cursor` 才能取全。`tribunalctl projects list` 已自动遍历所有页；对没有 `next_cursor` 的旧服务，它按单页处理。

Web 控制台的“重试加载更多”复用失败请求的同一 cursor，不会跳到下一页；“刷新”会重新加载已加载页（从第一页开始）。首屏失败的重试同样从第一页发起。

---

## 2. Webhook

### `POST /webhooks/gitlab`

请求头：`X-Gitlab-Event`、`X-Gitlab-Token`、`X-Gitlab-Event-UUID`、`X-Gitlab-Instance`。

处理顺序：

1. 读取 body（上限 5 MB），解析出 `project.id`。
2. 查项目；未注册或已禁用 → `200 {"ignored":"project_not_registered"}`。
3. 校验 `X-Gitlab-Token`；不通过 → `401`。
4. `X-Gitlab-Event-UUID` 缺失或非法时忽略；同一项目内已存在于 `webhook_deliveries` → `200 {"ignored":"duplicate"}`。
5. 按事件类型过滤（见下表），命中则入队，返回 `200 {"accepted":true,"job_id":"…"}`；否则 `200 {"ignored":"<reason>"}`。

项目查找发生在创建进程内 workspace 条目之前：未注册或已禁用的项目不会留下条目；取得项目生命周期读锁后会再次读取项目，删除期间到达的 webhook 仍得到 `project_not_registered`。认证失败的投递按「项目 + 分钟桶」去重，同一项目同一分钟内的后续错误 secret 请求折叠为已有记录；其中只保存固定事件名，`Merge Request Hook`、`Note Hook`、`Push Hook` 之外的 `X-Gitlab-Event` 记为 `other`。

认证失败返回 401；请求体读取返回超时错误时返回 `503 {"ignored":"request_timeout","request_id":...}`，未读取完整的请求不会写投递记录或入队。存储处理失败返回 `503 {"ignored":"storage_error","request_id":...}`。请求体超限和其他非超时读取错误分别返回 `200 {"ignored":"body_too_large",...}` 和 `200 {"ignored":"bad_request",...}`；输入错误、未登记项目、重复投递等也返回 200。处理超时预算为 900 毫秒，不做任何 GitLab 或 LLM 调用；读取失败时保留读取期限并要求关闭连接，客户端断连时响应未必送达。ingress 也不持 per-MR 注记锁：它只记录投递、推进代次并在 DB 入队，同 MR 的远端注记全序由「所有写入方持同一把锁，需要代次栅栏的写入在锁内复核代次」保证；若让 ingress 等待长发布，push/note 事件会在 900 毫秒到期后返回 503 且不写投递记录，而 GitLab CE 不自动重试，事件会丢失。

| 事件 | 条件 | 入队 |
|---|---|---|
| `Merge Request Hook` | `action` 为 `open` / `reopen` | `review.run`，trigger=`mr_open` |
| `Merge Request Hook` | `action=update` 且带 `oldrev` | `review.run`，trigger=`mr_update` |
| `Merge Request Hook` | `action` 为 `close` / `merge` | `review.cancel` |
| `Merge Request Hook` | `draft=true` 且项目设置跳过 Draft；`allow_repo_config=true` 时延迟到 worker 最终判断 | 忽略：`draft`（或在 worker 过滤） |
| `Note Hook` | `noteable_type=MergeRequest`、`action` 为空或 `create`，且 MR 未关闭；正文首行是 `/review`，或正文包含对 `gitlab.bot_usernames` 的 @ 提及 | 斜杠命令按 §6 入队；mention 入队 `review.command`（`trigger=mention`、`command=run`）；编辑注记不触发 |
| `Push Hook` | `ref` 为目标分支（默认分支或设置中的分支） | `workspace.refresh` |

载荷里的 `project.default_branch` 是合法分支名且与存储值不同时，入口在处理事件前另入队一次 `workspace.refresh`（trigger `default_branch_changed`，投递事件 `Default Branch Refresh`，同一项目、同一报告分支每分钟至多一次），它只是提示，存储值仍由刷新读取 GitLab 后更新，事件自身的过滤结果不变，见[默认分支同步](../operations.md#默认分支同步)。

`catch_up` 不来自 webhook：服务启动恢复完成后，追赶扫描对每个打开的 MR 的当前 head 构造同样的合成事件，经上表相同的过滤与入队路径入队（投递事件为 `Catch Up`，UUID 由项目、MR 和 head 确定，同一 head 至多补评一次），见[运维文档](../operations.md#启动追赶扫描)。该值也出现在评审列表的 `trigger` 字段和筛选中。

`review.run` 的 job key：`review:<project_id>:<mr_iid>`。去重记录与入队在同一事务中提交，新 webhook 就地替换同 key、同 kind 的 queued 内容；running 内容不变，允许保留一个 queued 后继。取消任务使用独立 key `review.cancel:<project_id>:<mr_iid>`。工作流取消由评审处理器负责（见 05-flows.md F2）；webhook handler 本身不执行评审。

Note Hook 先入队 `review.command`，由 worker 请求 GitLab 校验身份、MR 状态和权限后入队 run/cancel；这样 webhook handler 不等待网络调用。job payload 携带源注记的 `discussion_id`（旧 payload 缺省为空）和触发来源 `trigger`（`command` 或 `mention`）。斜杠命令（正文首行 `/review`）与 @ 唤醒（`trigger=mention`）共用这个 job：mention 的权限门槛取 `gitlab.mention_min_access_level`（默认 30），斜杠命令固定 30；mention 与自动触发一样经过项目 `skip_draft`、标签和目标分支过滤，被排除时 worker 在源讨论线程内回 `kind=filtered` 回执且不创建评审，权限不足回 `kind=denied`。通过校验的 run 命令使用最新参数替换已有 queued run，保留 `full`、`profile` 和最新 `head_sha`；不覆盖 running 任务。`/review help`、拒绝和过滤同样各回一条 GitLab note；回执落在源讨论线程（`discussion_id` 缺失时先反查包含源 note 的线程，仍找不到才回落顶层），正文只含 ack、一行 head/代次与状态注记 permalink，不复制状态表格。回复正文以 `<!-- gitlab-ce-review:command-reply note=<note_id>` 隐藏 marker 开头，按源 note 幂等：重试更新同一条回复，显式线程已被删除（追加返回 404）时回落顶层。受理 run/cancel 时，入队事务记录源 note 的 eyes，终态由状态 worker 协调；help/拒绝/过滤不添加表情。Webhook 自身仍无网络调用，也会忽略机器人自己发出的 command-reply note、summary/legacy status/finding 标记注记和 `gitlab.bot_usernames` 中的作者；mention 允许第三方 bot 作者（agent 常用 access token 发注记）。编辑注记（`action != create`）不触发任何命令。数据库失败返回 `503 {"ignored":"storage_error"}`，不会写入去重记录或假报 accepted。不得假定 GitLab 自动重试；记录仍可用且版本支持时可在「Recent events」手动重发。如果重发保留原有效事件 UUID、此前没有去重记录且认证和过滤通过，则可再次入队。连续失败可能使 hook 临时或永久停用，条件随版本和功能开关而异，见 [Webhook 失败与恢复](../operations.md#webhook-失败与恢复)。

自动触发（`mr_open` / `mr_update` / `catch_up`）在 worker 合并配置后做最终 Draft、标签和目标分支过滤。`allow_repo_config=true` 时，Draft 检查不在 webhook 做，避免 webhook 调用 GitLab；标签仍可先用项目设置快速过滤，仓库配置只能追加排除；目标分支条件不被仓库配置覆盖。手动命令不受这些自动过滤限制。

---

## 3. 认证与当前用户

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/auth/status` | 公开；`{oauth_enabled}`，供控制台决定是否显示登录按钮 |
| GET | `/auth/login` | 跳转 GitLab OAuth（scope：`read_user`）；接受同源路径 `return_to`，写入签名 OAuth state；未启用时 API 客户端收到 503，浏览器跳回 `/?auth_error=oauth_disabled` |
| GET | `/auth/callback` | 回调；创建或更新 `users`，写会话；再次校验 `return_to` 后跳回原深链 |
| POST | `/auth/logout` | 删除会话 |
| GET | `/api/v1/me` | `{id, username, name, role, global_read, csrf_token, shared_bot_credential}`；`shared_bot_credential=true` 表示实例启用了共享 bot 凭据、注册时项目 token 可省略；CSRF 由会话派生，不保存到 localStorage |
| GET | `/api/v1/api-tokens` | 当前用户的 token 列表：`?limit=&cursor=`，响应 `{tokens, next_cursor}`，不含明文 |
| POST | `/api/v1/api-tokens` | `{name, expires_in_days}` → `{id, token}`，明文只返回这一次 |
| POST | `/api/v1/api-tokens/{id}/renew` | 浏览器会话 + CSRF：`{expires_in_days}`（1–365，默认 90）→ `{id, token}`；同名轮换明文，旧明文立即失效，只能操作本人的 token |
| DELETE | `/api/v1/api-tokens/{id}` | 吊销 |
| GET | `/api/v1/alert-acks` | 浏览器会话：当前用户的全部告警已读记录 `{acks: [{key, fingerprint, acked_at}]}`，不分页（每人最多 1000 条） |
| PUT | `/api/v1/alert-acks/{key}` | 浏览器会话 + CSRF：`{fingerprint}` → `200` 返回 `{key, fingerprint, acked_at}`；幂等，后写覆盖；`acked_at` 取服务端时间；超出 1000 条时淘汰最旧记录 |
| DELETE | `/api/v1/alert-acks/{key}` | 浏览器会话 + CSRF：撤销已读，记录不存在也返回 `204` |

浏览器导航请求（`Accept: text/html`）的登录和回调失败会以 303 跳回控制台，查询参数 `auth_error` 使用固定代码（`oauth_disabled`、`oauth_denied`、`oauth_state`、`oauth_forbidden`、`oauth_failed`）；API 客户端仍收到原有 JSON 错误。`/auth/login` 的 `return_to` 必须是同源路径，写入签名 OAuth state；`/auth/callback` 再次做同源校验（拒绝协议相对 URL、反斜杠、带 scheme/host 和 `/auth/*` 目标）后跳回原深链。`api-tokens` 接口都要求浏览器会话；静态 bootstrap Bearer 和其他 bearer 客户端不能创建、列出、续期或删除用户 token。新 token 的 `expires_in_days` 默认 90，范围 1–365；历史无过期时间的 token 可继续使用到撤销。续期按原名称轮换明文并立即失效旧明文，明文只返回这一次。过期 API token 的请求返回 401 `token_expired`；未知或已吊销的 Bearer 凭据仍返回 `unauthenticated`。普通用户只能管理自己的 token，不能停用账号或撤销他人凭据。`alert-acks` 接口同样只接受浏览器会话：静态 bootstrap Bearer 与用户 API token 一律返回 403 `forbidden`，写请求缺少或带错 CSRF token 返回 403 `csrf_invalid`。`key` 须匹配 `^[A-Za-z0-9._:-]{1,128}$`，`fingerprint` 须为 1–256 字节的可打印 ASCII，请求体上限 4 KiB、拒绝未知字段，不合法时返回 400 `validation_failed`（错误只指明字段，不回显输入）。服务端不解释 `key`，也不据此查询项目或评审；每个请求只读写调用者本人的记录，响应只含调用者自己的数据。`/api/v1/me` 只返回平台标签与 `global_read`，不返回逐项目授权；项目访问角色由项目或评审响应中的 `access` 字段给出。

---

## 4. 管理 API

### 4.1 项目

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/projects` | 当前用户可见的项目列表：平台管理员为全部已登记项目，其他用户为已授权或 `global_read` 可见的项目；`?q=&enabled=&limit=&cursor=`，响应 `{projects, next_cursor}`，每项带 `access`，平台管理员另带 `access_source=admin`，只读项目带 `access_source=grant\|global` |
| POST | `/api/v1/projects/validate` | 已认证用户只读连接校验：`{project, token}`；普通调用方的 token 需能识别出该项目至少 Reporter 的成员，平台管理员与静态 bootstrap Bearer 免检；启用共享凭据后 `token` 可省略，改用共享 bot 检查 scope、有效期、bot Reporter 与登录用户 Reporter；不保存项目或凭据。响应带 `shared_credential` 布尔值，表示本次校验使用的凭据来源。按用户每分钟限流（默认 30 次，`limits.validate_per_minute`），超限返回 429 + `Retry-After`；静态 bootstrap Bearer 使用独立桶；认证先于限流 |
| POST | `/api/v1/projects` | 已认证用户注册项目；普通调用方需至少 Reporter 成员，平台管理员与静态 bootstrap Bearer 免检；注册人自动获得该项目 `manage`（静态 Bearer 除外）。启用共享凭据后 `token` 可省略；`auto_webhook` 省略默认 `true`。按用户每分钟限流（默认 10 次，`limits.register_per_minute`），与校验端点各自独立计桶，超限返回 429 + `Retry-After`；静态 bootstrap Bearer 使用独立桶；认证先于限流 |
| GET | `/api/v1/projects/{id}` | 项目 `read`：详情（含工作区状态、最近评审和 `access`） |
| PATCH | `/api/v1/projects/{id}` | 项目 `manage`：修改 `profile`（只接受 `default`，其他值返回 400 `unknown profile`）、`settings`（其中 `profile_by_label` 的值不是 `default` 的映射在保存时被丢弃，不报错）、`enabled`。可选 `revision`：与项目当前 `revision` 不一致时返回 409 `stale_revision` 且不写入，省略时保持旧的直接写入语义；每次成功写入递增 `revision`，轮换 token 与 webhook 健康扫描不改变它 |
| PUT | `/api/v1/projects/{id}/token` | 项目 `manage`：轮换 token：`{token}`，字段必须存在。启用共享凭据时，显式空或纯空白 `token` 表示切换为共享 bot：写零长度哨兵、清空 `token_expires_at`/`token_scopes`/`webhook_error`；有 managed hook 时 `webhook_state` 置 `pending` 待健康扫描，无 hook 时置 `disabled`；不修改 hook；缺省字段或 `null` 仍返回 400。非空 token 恢复项目级凭据。切换不校验共享 bot 成员/有效期（`warnings` 提示先以空 token 调 `/api/v1/projects/validate`），未配置 provisioning 凭据时另提示 hook 健康不再被监控 |
| POST | `/api/v1/projects/{id}/webhook` | 项目 `manage`：显式启用 GitLab webhook；只复用仍存在的已记录 `hook_id`，沿用已存 secret |
| POST | `/api/v1/projects/{id}/webhook/rebuild` | 项目 `manage`：轮换 secret 并重建 GitLab webhook；只复用仍存在的已记录 `hook_id`，没有可复用 hook 时创建 |
| DELETE | `/api/v1/projects/{id}/webhook` | 项目 `manage`：停用 webhook，只删除已记录的 service hook，保留 secret 供再次启用 |
| DELETE | `/api/v1/projects/{id}` | 项目 `manage`：注销并删除 webhook（若由本服务创建）、清理工作区 |

`GET /api/v1/projects` 是业务列表：平台管理员看到全部已登记项目（`access=manage`、`access_source=admin`），非管理员按逐项目 grant 或有效的 `global_read` 过滤，没有这些权限时得到空列表；静态 bootstrap Bearer 仍得到空列表。选择授权对象时使用 §4.6 的 `/api/v1/admin/projects` 管理列表。列表中的 `access` 为 `read` 或 `manage`；访问权限在分页读取后被撤销的项目不会出现在结果中。

`project` 支持正整数 ID、`namespace/path` 或配置的 GitLab 根地址下的完整 HTTP(S) 仓库 URL，可带 `.git` 后缀和尾斜杠。拒绝外域、URL 用户信息、query/fragment 和路径穿越；不会按用户输入连接任意主机。注册和连接校验对所有已认证用户开放，浏览器会话需 CSRF；普通调用方的 token 必须能识别出该项目至少 Reporter 的成员，平台管理员（本地用户 ID 且 `role=admin`）与静态 bootstrap Bearer（用户 ID 0）跳过成员检查。项目详情读取需要 `read`，项目设置写入、Key 轮换、webhook 启用/重建/停用和注销需要 `manage`。平台管理员对已登记项目隐式拥有 `manage`；普通用户的 `manage` 来自注册人自动授权或管理员分配，同一项目可有多个 `manage` 持有者，任一持有者都可删除项目。

只读校验依次确认项目身份、当前用户及至少 Reporter 的项目权限、`api` 和 `read_repository` scope、有效期，以及 `git ls-remote ... HEAD`。普通调用方的 token 无法识别出该项目至少 Reporter 的成员时（成员查询 404 或返回更低角色）返回 `400 validation_failed`，字段 `access_level`；平台管理员与静态 bootstrap Bearer 跳过成员检查，此时 `access_level` 可能为 0。全程默认限时 30 秒。成功返回 `200 {project_id, path_with_namespace, web_url, default_branch, username, access_level, token_scopes, token_expires_at?, git_head}`；未配置可信 GitLab 根地址或 Git 探针时返回 503。校验不落库、不创建 webhook、不入队、不调用模型；读取 HEAD 不等于完整 clone 或评论写权限验证。注册仍独立复核凭据，不依赖先前校验结果。

共享凭据模式下，相同校验（项目输入串、调用者用户 ID、trusted 标志与凭据指纹一致）在 `limits.precheck_cache_ttl`（默认 45s，0 禁用缓存）内直接复用上次成功结果，TTL 内不产生任何 GitLab 调用。缓存键由项目、用户与凭据 SHA-256 指纹组合而成，分项保存共享 bot 身份与项目 access、注册人 Reporter 成员关系（仅缓存成功）和完整的共享模式校验结果；provisioning 凭据有效性与共享 token info 按凭据指纹全局缓存。缓存不保存凭据明文，且只缓存成功的预检，失败或拒绝每次重新探测。项目级 token 的校验从不缓存，撤销立即生效。注册成功、切换共享凭据、轮换 token、启停（`PATCH enabled`）和删除项目会使该项目的相关缓存失效；权限撤销、token 轮换和项目状态变化的可见延迟分两级：注册决策（成员资格与 provisioning 有效性）最迟在 TTL 后生效；一次校验可能复用接近 TTL 的分项缓存（共享 bot 成员、注册人成员、共享 token info），并把完整校验结果再缓存一个 TTL，因此校验响应中的成员/凭据事实最多可能滞后约 2×TTL。缓存与限流计数都在进程内存中，重启清零，多实例各自独立。

注册请求：

POST /api/v1/projects

```json
{
  "project": "group/backend-api",
  "token": "glpat-…",
  "profile": "default",
  "auto_webhook": true,
  "settings": { "skip_draft": true, "target_branches": ["main", "release/*"] }
}
```

`auto_webhook` 省略时默认为 `true`：注册同时创建 Webhook，响应不返回 secret；显式 `false` 时保持手工配置路径，只在响应中返回一次 `webhook_secret`。启用 `gitlab.bot_token_env` 后，`token` 可省略，注册只填项目地址即可（见步骤 2a）；共享模式自动建 hook 还要求 `gitlab.provisioning_token_env` 已配置且有效，`auto_webhook=false` 时不需要。

服务端校验步骤：

1. 用 token 调 `GET /projects/:id` 确认可访问；读出 `default_branch`、`web_url`。共享凭据模式下省略 token 时，改用共享 bot 调 GitLab。
2. 普通注册人（非平台管理员、非静态 bootstrap Bearer）先用该 token 调 `GET /user` 识别所有者，再调 `GET /projects/:id/members/all/:user_id` 要求至少 Reporter。成员查询返回 404（非成员或未继承成员）或角色低于 Reporter 时预检失败；成员查询的其他上游拒绝（如 403、5xx）同样视为预检失败。普通注册人看到的是下面 2a 所述的统一拒绝，GitLab 拒绝凭据本身（401）与请求取消、超时除外。平台管理员与静态 bootstrap Bearer 跳过此步。
2a. 共享凭据模式（注册请求省略 `token` 且已配置 `gitlab.bot_token_env`）改为：先把共享凭据按与项目 token 相同的规则检查 scope 和有效期（平台管理员失败时返回 `400 validation_failed`，字段 `shared_bot_credential`；非 trusted 注册人见下文统一规则）；再用共享 bot 调 `GET /user`，要求它在该项目至少 Reporter（字段 `shared_bot_access`）；普通注册人再用共享 bot 的读取权限按自己的 GitLab 用户 ID 要求至少 Reporter（字段 `access_level`）；注册人没有可核验的身份时同样按下文统一规则处理（平台管理员跳过注册人成员检查）。`auto_webhook=true` 时还要求 `gitlab.provisioning_token_env` 已配置，并检查 provisioning 凭据 active、未过期且带 `api` scope（失败字段 `provisioning_credential`）；`auto_webhook=false` 不要求 provisioning。上述检查都在落库前完成，任何一项失败都不落库、不创建 Webhook。对非 trusted 注册人，这些成员预检失败统一返回同一条 `400 validation_failed`（字段 `project`），与共享 bot 看不到项目时的响应完全一致（code、message、details 相同），细粒度原因只写审计日志，避免用可区分错误枚举 bot 可见项目和权限状态。统一范围包括：共享凭据自身检查失败（token 自查被 GitLab 拒绝或上游出错，scope 缺失、已过期或未激活），bot 或注册人成员查询被 GitLab 拒绝（403、5xx 等），共享 bot 身份查询失败，以及项目身份不一致（返回的项目 ID、路径与请求不符，例如路径大小写不同或项目已改名经重定向解析；或返回的 URL 不在可信 GitLab 根下）。共享凭据模式的只读校验、项目级 token 注册的成员预检（步骤 2），以及注册与只读校验中的项目身份检查，也按同一规则处理。两类例外保持原样：GitLab 返回 401 表示凭据本身被拒，在解析项目之前发生，对所有项目都一样，共享凭据模式仍返回字段 `shared_bot_credential`；请求取消或超时也不改写。共享凭据模式下，查询项目本身返回的 403、5xx 发生在得知项目是否可见之前，属于实例级或临时故障，不在统一范围内。平台管理员与静态 bootstrap Bearer 保留细粒度字段。非 trusted 调用者收到的统一拒绝（注册与只读校验）还带固定最短耗时（默认 2 秒，从请求进入服务层起算，不足时补齐，请求取消时提前结束且仍返回同一拒绝），用来抹平「项目不可见」只需一次 GitLab 往返、「项目可见但注册人非成员」需要多次往返以及预检缓存命中带来的耗时差；平台管理员、成功结果和上述例外不补时。剩余局限：上游本身慢到超过该下限时，耗时差仍可能显现；超时、取消、401 和项目查询的 403/5xx 等不在统一范围内的结果本身仍可区分。共享 bot 查询项目返回 404（项目地址错误，或 bot 不是私有项目的成员，含 Minimal Access 与未接受的邀请）时，平台管理员收到 `422 gitlab_rejected` 并附字段 `shared_bot_access`；只读校验同样如此。共享模式下创建 Webhook 返回 404（provisioning 凭据对应账号不是该项目成员）时附字段 `provisioning_credential`。项目级 token 存在时仍走步骤 2/3，项目级凭据优先，且其 hook 仍由项目 token 创建。
3. 调 `GET /personal_access_tokens/self` 读取 scope 和过期时间；缺少 `api` 或 `read_repository` → `400 validation_failed`。共享凭据模式且省略 token 时改查共享凭据本身（见步骤 2a），项目以零长度 token 哨兵落库。
4. `auto_webhook=true`（默认）时直接调 `POST /projects/:id/hooks` 创建新 hook，不列出或复用已有 hook；项目级 token 模式需要项目 token 具备 Maintainer，共享模式由 provisioning 凭据提供该权限（不要求共享 bot 具备 Maintainer）。新 hook 使用期望 URL，勾选 Merge request、Comments、Push 事件并写入生成的 secret。注册流程不会修改或删除已有 hook，即使存在同 URL hook 也只创建新 hook。创建成功但入库失败时会补偿删除刚创建的 hook；创建失败则注册失败且不落库。
5. 入库后入队 `workspace.onboard`。注册人是有用户 ID 的账号（浏览器会话或用户 API token）时，项目、工作区、onboarding 任务和注册人的 `manage` grant 在同一事务内写入；静态 bootstrap Bearer（用户 ID 0）不写 grant。

注册响应：`201 {project, job_id, webhook_secret?, shared_credential}`。`shared_credential=true` 表示项目没有项目级 token、GitLab 调用使用平台共享 bot（此时 `token_scopes` 为空、`token_expires_at` 缺省）。`auto_webhook=true` 时 `webhook_state=enabled` 且不返回 secret；显式 `false` 时返回一次 `webhook_secret`，`webhook_state=disabled`。项目详情与列表同样带 `shared_credential`。项目列表支持 `q` / `enabled` 筛选和游标分页；筛选值会绑定到 cursor。

项目 `webhook_state` / `webhook_events` / `webhook_error` 是安全字段，随项目详情和列表返回；secret 始终不返回。

- `disabled`：未启用自动 webhook。
- `pending`：显式启用已开始，GitLab 调用尚未完成。
- `enabled`：本服务管理的 hook 已确认，`webhook_events` 为 `["push_events","merge_requests_events","note_events"]`。
- `failed`：最近一次启用或重建失败，`webhook_error` 为有界脱敏文本（不含上游响应体或凭据）。
- `unknown`：升级前已有 `hook_id` 的项目；hook 可能存在但状态未验证。

`POST /api/v1/projects/{id}/webhook` 是显式幂等 provisioning：先将状态置为 `pending`，列出 hook 后只按持久化的 `hook_id` 查找已记录 hook；URL 不参与归属判断。已记录 hook 仍存在时，沿用已存 secret 并更新为期望的 URL 和事件；已记录 hook 已被外部删除时创建新 hook。同 URL 但未记录的 hook 从不复用、修改或删除。返回 `200 {project, hook_id, state, events, last_error, managed_by?, created_at?, updated_at?}`（`last_error` 为空字符串表示无错误），secret 永不返回。创建后本地持久化失败会补偿删除新建 hook；失败状态不报告为 `enabled`。重复启用不会重复创建 hook。

升级迁移 `0012_project_webhook_ownership.sql` 写入的持久化归属值仍为 `crc`；它是刻意保留的数据兼容值，不随产品改名，也不能用产品名替换。

`POST /api/v1/projects/{id}/webhook/rebuild` 使用同一归属规则并轮换 secret：已记录 hook 仍存在时更新为新 secret 和期望 URL/事件，已被外部删除时创建新 hook。`DELETE /api/v1/projects/{id}/webhook` 只删除已记录的 service hook 并把状态置为 `disabled`；上游返回 404 视为已停用。停用保留加密 secret 供再次启用。这些接口都不会修改或删除用户自建且未被记录的 hook。Key 轮换不隐式创建或修改 hook。

项目详情保留项目行的全部扁平字段，并附加 `access`、`workspace`（无工作区记录时省略）和 `recent_reviews`（仅 `kind=review`，按创建时间最新优先，最多 20 条）。项目列表同样保留扁平项目字段，并附加 `access`、`workspace` 和 `last_review`（仅最新一条 review，缺失时省略）。当前列表在分页结果上为每个项目额外读取工作区和最近评审（2 次/项目，属于 N+1）；分页默认 50、最大 200。

### 4.2 评审（工作流）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/reviews` | 列表：`?project_id=&mr_iid=&status=&verdict=&publication_state=&profile=&trigger=&since=&limit=&cursor=`；所有筛选和项目授权过滤在服务端分页前应用；每项带 `kind`：`review`（工作流）或 `status_only`（见下）；工作流项附 `nodes` 与 `findings_summary` |
| POST | `/api/v1/projects/{id}/merge_requests/{iid}/reviews` | 项目 `manage` 手动触发：`{profile?, full?}` → `202 {job_id}`；评审档位只有 `default`，控制台不再提供选择，`profile` 省略或不是评审档位时按项目档位、再按 `default` 处理 |
| GET | `/api/v1/reviews/{wf_id}` | 工作流详情：基本信息 + `access` + 节点 + finding 统计 + 发布状态 |
| GET | `/api/v1/reviews/{wf_id}/graph` | 节点和边，供 DAG 视图渲染 |
| GET | `/api/v1/reviews/{wf_id}/findings` | finding 列表：`?decision=&severity=&limit=&cursor=`；severity 按非空 `final_severity` 筛选，未裁决时回退原始 `severity`，与界面和汇总一致 |
| PUT | `/api/v1/reviews/{wf_id}/findings/{finding_id}/annotation` | 项目 `manage` 人工标注：`{annotation}`，返回完整 Finding |
| GET | `/api/v1/reviews/{wf_id}/nodes/{node_id}` | 节点详情：参数、输出、错误 |
| GET | `/api/v1/reviews/{wf_id}/nodes/{node_id}/calls` | 该节点的 LLM 调用：`?include_payload=&limit=&cursor=` |
| GET | `/api/v1/reviews/{wf_id}/stream` | SSE：节点状态变化、finding 新增、发布结果；并发超限返回 429 `stream_limit_exceeded` |
| POST | `/api/v1/reviews/{wf_id}/cancel` | 项目 `manage` 取消 |
| POST | `/api/v1/reviews/{wf_id}/republish` | 项目 `manage`：对 completed 工作流重新发布，或对 failed 工作流重新发布未完成摘要；fingerprint 失效仍会转为 skipped |

工作流详情示例：

```json
{
  "id": "0192f0c1-…",
  "project_id": 42,
  "mr_iid": 318,
  "mr_title": "feat: 支持批量导入",
  "head_sha": "9f3c2a1…",
  "profile": "default",
  "trigger": "mr_update",
  "status": "completed",
  "usage_incomplete": false,
  "usage_interruptions": 1,
  "verdict": "BLOCKING",
  "access": "manage",
  "publication_state": "published",
  "nodes": [
    { "id": "explore", "kind": "explore", "status": "completed", "provider": "claude", "duration_ms": 41200, "usage_incomplete": false },
    { "id": "plan", "kind": "plan", "status": "completed", "duration_ms": 35, "usage_incomplete": false },
    { "id": "cr.p1", "kind": "code-review", "status": "completed", "provider": "claude" },
    { "id": "rv.p1", "kind": "review", "status": "completed", "provider": "claude" },
    { "id": "reasoner", "kind": "reasoner", "status": "completed", "provider": "claude" },
    { "id": "validate", "kind": "validate", "status": "completed", "provider": "claude" },
    { "id": "verify.f7", "kind": "verify", "status": "completed", "provider": "gpt" }
  ],
  "findings_summary": { "published": 4, "marked": 1, "dropped": 3, "by_severity": { "P0": 0, "P1": 2, "P2": 3 } },
  "usage": { "tokens_in": 182340, "tokens_out": 12011 },
  "publications": { "summary_note_id": 99102, "discussions": 4, "commit_status": "failed" },
  "created_at": "…", "finished_at": "…"
}
```

SSE 事件（`event:` 字段）：`node`（`{id, status, attempt}`）、`finding`（`{id, decision}`）、`workflow`（`{status, verdict, publication_state?, publication_error?}`）、`published`（`{kind, gitlab_id}`）。`workflow` 事件同时传播执行状态和发布状态；只有在 workflow 终态且 `publication_state` 为 `published`、`skipped`、`failed` 或空（旧数据）时，服务端才结束流。同时打开的流按用户与总量设上限（`limits.stream_max_per_user` / `limits.stream_max_concurrent`，默认 4 / 64），超限在建立连接前返回 429 `stream_limit_exceeded`。轮询读取增量投影：空闲轮询只读工作流一行，节点、发现与发布数据仅在其变更（`workflow_stream_revisions` 计数前进）后重新读取。鉴权结论最多复用 10 秒；登出、会话轮换、token 删除、token 续期/轮换、用户停用/凭据撤销、grant 与角色变更即刻使缓存失效，并在下一次轮询关闭已打开的流，直接改库的吊销最迟 10 秒生效。首个轮询的复用还要求失效代次未在本次请求鉴权期间变化，因此吊销恰好与鉴权并发时不会被缓存吞掉。撤权、停用或 token 失效（含续期后的旧明文）都会关闭已打开的流。

`mr_title` 从该工作流已存储的 dossier 快照读取；没有 dossier、数据为空或标题为空时省略，不在详情请求中调用 GitLab。`publications.commit_status` 从成功发布写入的 `status:<head_sha>:<state>` 发布键解析，只接受 `success` 或 `failed`；旧格式 `status:<head_sha>` 没有状态记录，此时字段缺失（unknown），不根据 verdict 猜测。SSE 仍由服务端每 2 秒轮询数据库生成，不是事件推送。

评审列表响应为 `{reviews, next_cursor}`。每项保留工作流的扁平字段和 `duration_ms`，并附加 `nodes` 与 `findings_summary`，两者的形状和口径与详情完全一致：`nodes` 每项含 `id`、`kind`、`status`、`depends_on`（无依赖时省略），以及 `provider`、`attempt`、`duration_ms`，尚无节点时为 `[]`；`findings_summary` 的 `published`/`marked`/`dropped` 按 `decision` 计数，`by_severity` 按非空 `final_severity`、否则原始 `severity` 计数，并始终包含 `P0`、`P1`、`P2`、`info` 四个键。每项还带 `mr_title`：它在保存 dossier 时从 `mr.title` 去掉首尾空白后写入 `workflow_dossiers.mr_title`，列表只读这一列，不解压 dossier，也不请求 GitLab；没有 dossier、标题为空或是迁移 `0016` 之前保存的评审时省略该字段，控制台回退显示 `!iid`。列表不返回 `access`、`usage`、`publications`。服务端在已授权过滤并分页的结果上，按本页全部工作流 ID 各执行一次节点查询、一次 finding 分组计数查询和一次标题查询（不按行 N+1）；空页不发起这三次查询。

```json
{
  "reviews": [
    {
      "id": "0192f0c1-…", "project_id": 42, "mr_iid": 318, "status": "running",
      "nodes": [
        { "id": "plan", "kind": "plan", "status": "completed", "depends_on": ["explore"], "attempt": 1, "duration_ms": 35 },
        { "id": "cr.p1", "kind": "code-review", "status": "running", "depends_on": ["plan"], "provider": "claude", "attempt": 1 },
        { "id": "rv.p1", "kind": "review", "status": "running", "depends_on": ["plan"], "provider": "claude", "attempt": 1 }
      ],
      "findings_summary": { "published": 0, "marked": 0, "dropped": 0, "by_severity": { "P0": 0, "P1": 0, "P2": 0, "info": 0 } },
      "created_at": "…"
    }
  ],
  "next_cursor": ""
}
```

**未创建工作流的评审（`kind: "status_only"`）**：评审在创建工作流之前结束时，列表仍会返回一项 `{kind: "status_only", project_id, mr_iid, head_sha, verdict, reason, created_at}`，`verdict` 为 `INCOMPLETE` 或 `PASS`。这类项没有 `id`，不能请求详情、graph 等 `/reviews/{wf_id}` 端点，控制台也不链接到图页面。工作流项保持已有的 `kind: "review"`，其余字段不变。`reason` 有三种持久化取值：`empty diff`（MR diff 为空，INCOMPLETE）、`no reviewable files`（变更文件全被 ignore 规则过滤，PASS）、`snapshot omitted files`（材料快照遗漏了变更文件，INCOMPLETE）；同一原因也写入评审状态详情，GitLab 状态评论中显示为 `详情：<reason>`。

仅当同一项目、MR、head SHA 不存在评审工作流时才返回 status-only 项；`review_status` 每个 MR 只保留一行，因此仅当该 MR 当前评审状态就是这类结果时显示（后续运行会覆盖状态行；发布失败的此类运行不显示）。升级前写入的行详情为空，不显示。授权与工作流项相同（项目 read 授权、全局只读模式、平台管理员隐式 `manage`、`access=mine`；对平台管理员，`access=mine` 等同全部项目）；筛选未授权的 `project_id` 返回 404。`verdict`、`project_id`、`mr_iid`、`since` 对两类项都生效；`status`、`publication_state`、`profile`、`trigger` 会排除 status-only 项。分页把两类项按时间从新到旧合并（时间相同时工作流在前）。`next_cursor` 可能是以 `m1.` 开头的复合值；客户端必须把 cursor 当作不透明字符串，不得解析或构造。旧的工作流 cursor 仍被接受。

`GET /api/v1/reviews` 的 `publication_state` 只接受 `pending`、`published`、`skipped`、`failed`，其他值返回 `400`；筛选在分页前应用。`publication_state` 独立于 `status`，取值为 `pending`、`published`、`skipped`、`failed`。`pending` 表示评审执行已结束但 GitLab 发布尚未完成，启动恢复和运行期每 5 分钟的对账扫描会继续重试（同一工作流两次自动尝试至少间隔 15 分钟，讨论结果未知除外），也可手动 republish；`published` 表示汇总评论/失败摘要已成功写入；`skipped` 表示 stale（head、配置或 prompt 变化）、取消/被新代次替换，或关闭 failure note，不会自动重发；`failed` 是永久发布失败，需要手动 republish。`publication_error` 是有界、脱敏的失败或跳过原因，不含上游响应正文或凭据。发布状态与 GitLab commit status 不同：BLOCKING 的 `commit_status=failed` 是评审结论，不是发布失败；只有 PASS 会写 success，INCOMPLETE 也不会写 success。没有 dossier 的工作流和旧数据不返回 `publication_state`；界面把缺失值显示为“不表示发布成功”，不能当作 published。`verdict` 是评审自身的结论，不表示已发布：评审完成后因 MR 前进（head、base、目标分支或评审代次变化，或 MR 已关闭）被标记为 `skipped` 时，发布器先把 synthesize 节点的结论写入 `workflows.verdict`，`publication_state` 与 `publication_error` 仍说明已过期（#680）；配置、prompt、忽略策略、工作区证据等质疑结果本身的跳过原因不写结论，这类 `completed` 评审的 `verdict` 为空，升级前的同类历史记录也保持为空，不回填。

图响应为 `{nodes, edges}`。节点包含 `id`、`kind`、`status`、`depends_on`，以及可选的 `provider`、`attempt`；边为 `{from, to}`。节点 ID 允许点号，必须作为完整路径参数编码，不能按点号拆分。节点详情直接返回对象，不增加 `node` 包装层。

工作流详情和列表每项的顶层，以及详情/列表/图中的每个节点和节点详情，都有布尔值 `usage_incomplete`。`true` 表示检测到用量缺失或无法精确表示；`false` 只表示未检测到，特别是迁移前的历史行默认 false，不能证明用量完整。它不嵌入 `usage`。

工作流详情顶层、详情与图中的每个节点以及节点详情另有可选整数 `usage_interruptions`（增量字段，为 0 时省略）：顶层为任一单个节点被进程重启恢复中断的最大次数，节点上为该节点自身次数。它来自引擎对事件日志的投影，不是存储列；列表项不返回。控制台在评审详情的用量面板显示「单节点最多中断恢复 N 次」。迁移与回退限制见[数据模型](02-data-model.md)及[运维说明](../operations.md#用量完整性与审计升级v120)。

评审详情顶层新增可选 `summary`、`warnings`、`unresolved`、`scope`：前三个取自该评审最后一个完成的 `synthesize` 节点输出，经诊断脱敏；没有完成节点或输出无效时省略。`unresolved` 每项除存储的 `node`、`kind`、`message` 外，还带两个读取时由脱敏后的存储值派生、不落库的增量字段：`category`（控制台分类：只有 `kind` 为 `evidence_gap` 且 `message` 以执行器写入的固定形态 `block <block>: MCP tools unavailable: ` 开头时才是 `tool_unavailable`，表示 `tool_gaps` 记录的 MCP 工具缺口；其余与 `kind` 相同，为 `evidence_gap` 或 `review_blocking`，模型文本里即使提到这句话也不算工具缺口）和 `text`（`message` 的中文说明；没有对应模板的消息保持原文，包括只是提到该短语的模型文本）。顶层另有同样派生的可选 `summary_text` 与 `warnings_text`：`summary_text` 仅在 `summary` 是代码生成的未完成摘要（以「评审未完成：上游评审存在未解决的证据不足或阻断，不能给出 PASS。具体缺口：」开头）时出现，是同一中文原因只列一次、不含节点 ID 与 Markdown 的单段中文，有 `unresolved` 信号时，原因列表与「另有 N 项检查未完成。」按信号的分类与中文说明分组计数（与控制台行一致，最多列 8 组；#608），不沿用存储摘要的逐条计数；没有信号时解析存储的摘要，被条数上限截断时末尾附「另有 N 项检查未完成。」；`warnings_text` 是 `warnings` 的中文读法：开头的 `<节点>: ` 只有在前缀是本评审的某个工作流节点 ID、`unresolved[]` 某项的 `node`，或 `coverage`、`provenance`、`budget` 时才被拆出，其他冒号前的词仍留在文本里；文本相同的合并为一项 `文本（节点 · 节点）`；只有 `unresolved[]` 中同一节点已有相同 `text` 的告警才被去掉，没有节点前缀的告警不去重；没有告警时省略，所有告警都重复了未解决信号时为 `[]`。`summary`、`warnings` 和 `unresolved[].message` 仍是存储的原文，供诊断。`scope` 是结构化的评审范围 `{full, reason?, head?, last_head?, files?, file_count?, unlocated?}`：`full=false` 时 `files` 是本次增量文件（最多 200 条），`file_count` 为增量文件数，`unlocated` 是已发布但没有 `path` 的 finding 数；旧评审没有该字段。评审详情另有 `material_warnings`（dossier 记录的评审材料降级原因：受限 ignore、上下文未校验、base 不可用、背景截断等，去重并有界）以及 `generated_files`/`generated_paths`（dossier 中 `DiffSummary.generated` 与最多 100 条跳过路径）。这三类字段分别说明“结论覆盖到哪”“哪些材料被降级”“哪些生成文件未评审”，不改变 verdict。列表、详情和图中的节点新增可选 `reason`（失败或跳过节点的稳定失败类，如 `executor_error`、`timeout`、`budget_exhausted`、`sandbox_denied`、`required_node_failed`；完成节点省略）和 `token_free`（确定性节点，不调用模型）。节点详情另含 `calls_purged`、`calls_retention_hours`，说明该节点是否因保留策略删除了调用明细。节点 `error` 不再把所有非空值统一改写为 `node failed`：引擎固定安全文案原样保留，其它历史值仍折叠为 `node failed`。`skipped` 节点带 `reason`（如 `required_node_failed`），表示依赖未完成或跳过，不表示节点执行出错。

#### 节点调用审计格式

`GET /api/v1/reviews/{wf_id}/nodes/{node_id}/calls` 返回 `{calls, next_cursor, retention}`。`retention` 为 `{llm_call_retention_hours, purge_before, details_purged}`：`llm_call_retention_hours` 是配置的保留小时数，`purge_before` 是保留截止时间（RFC 3339），`details_purged` 仅在第一页、列表为空、节点有 token 用量且结束时间早于截止时间时为 `true`；没有保留策略时只返回 `{"details_purged": false}`。项目 `read` 可读不带 payload 的列表；`include_payload=true` 需要项目 `manage`。默认不返回 `request`、`response`。请求 payload 的 `wire` 字段记录适配器实际发出的参数（`max_tokens`、`temperature`、`reasoning.effort`、`thinking.budget_tokens`、`thinking_enabled`、`thinking_type`、`reasoning_content_replayed`）；旧记录没有该字段。`thinking_enabled` 按协议反映实际状态：`openai-chat` 为显式 `thinking.type=enabled`，`openai-responses` 为显式 `reasoning.effort` 非空且不是 `none`，`anthropic` 由 thinking budget 决定。`thinking_type` 是实际发送的 thinking 开关（`openai-chat` 的 `enabled` / `disabled`；`anthropic` 开启 thinking 时为 `enabled`）。`reasoning.effort` 记录实际发送的 effort；`anthropic` 仅在 `output_config_effort: true` 时出现。`reasoning_content_replayed` 表示本请求是否回传了 `reasoning_content`；不记录 reasoning 正文或摘要。所有调用方均不再收到顶层 `request_id`，包括历史行；使用本地 `id` 关联调用。正在执行的 provider 接口仍可使用其响应 ID，但它不写入新的审计行。

启用 `include_payload=true` 时，存在的 `request` 和 `response` 分别是 JSON 对象。新记录各自带 `"_format":"audit_metadata_v1"`，例如：

```json
{
  "request": {"_format":"audit_metadata_v1", "messages":1, "text_parts":1, "tool_calls":0, "tool_results":0, "reasoning_parts":1, "wire":{"max_tokens":4096,"temperature":0.2,"reasoning":{"effort":"high"},"thinking_enabled":true,"thinking_type":"enabled","reasoning_content_replayed":true}},
  "response": {"_format":"audit_metadata_v1", "stop_reason":"end_turn", "usage":{"input_tokens":11,"output_tokens":7,"cache_read_tokens":0,"cache_write_tokens":0,"cache_miss_tokens":11,"reasoning_tokens":0}, "text_parts":1, "tool_calls":0, "tool_results":0, "reasoning_parts":1}
}
```

响应 `usage` 中的 `cache_miss_tokens` 是 DeepSeek `prompt_cache_miss_tokens` 的明细，omitempty（0 或缺失时省略）；输入 token 总数仍是 `input_tokens`，不重复计数。

agent 节点的 request 还可能带可选字段 `submit_prompt`（本次请求追加提交提示的原因：`last_turn`、`context`、`deadline`、`budget`）、`compacted_tool_results`（本次运行累计被上下文压缩的工具结果数）和 `forced_tool_choice`（本次请求强制了工具选择，不记录工具名）；缺省表示没有。agent 节点的 response 在有工具调用被拒绝（清除、未执行）时还可能带 `invalid_tool_call`（首个不合法调用（优先于 `rejected_batch`、`unexpected_stop`）的固定类别：`missing_call`、`empty_id`、`empty_name`、`duplicate_id`、`empty_input`、`not_object`、`invalid_json`、`non_string_field`、`unsupported_item`、`malformed_list`、`unexpected_stop`、`rejected_batch`）和 `invalid_tool_input_bytes`（该调用参数的字节数），`invalid_tool_call` 缺省表示没有被拒绝的调用；`invalid_tool_input_bytes` 为 0 或参数无法读取时也会省略，不记录工具名和参数。新记录只包含结构计数、允许的请求选项、固定 stop reason 和 usage，不含 prompt、响应正文、工具参数/输出、推理内容、上游 ID 或错误原文。响应可因请求失败而缺失；只返回已知用量的响应也有格式标记。记录器按 agent 的停止原因和调用批次检查预分类 `error_kind=unsafe_model_response`，计入错误，但不改变实际拒绝和重试策略，也不代表节点最终状态。

**兼容契约：**没有 `_format` 的历史 payload 按存储原样返回；它可能是旧 `llm.Request`/`Response`（其中 request 的 `messages` 是数组），也可能是早期未标记的元数据（`messages` 是数字）或截断摘要。历史响应、部分 payload 或缺失 payload 有时无法单独判别，客户端应保留 unknown 分支，不得把未标记数据一律解析为某一种格式。版本和请求、响应应分别判断；同一列表可能混合各类历史和新格式。不能按旧类型把新 `messages` 当数组；未知未来版本也不应猜测。`include_payload` 可能读取含 prompt、响应正文或上游 ID 的历史数据，管理权限不等于已脱敏，禁止把它们写入普通日志。历史数据库和备份未被清洗。

Finding 始终返回 `annotation`：`""` 为未标注，`valid` 为有效，`invalid` 为无效，`uncertain` 为未确定。非空时附 `annotated_by`（认证用户名）和 `annotated_at`（服务端 RFC 3339 时间）。标注 PUT 仅接收 `{"annotation":"valid"}` 这样的单字段请求；缺失、`null`、非法值、未知字段或非法 JSON 返回 `400`，不属于所选 workflow 的 finding 返回 `404`。写入需要项目 `manage`（平台管理员隐式具备）；只有 `read`、其他项目或无项目 grant 返回 403/404；浏览器会话缺少 CSRF 返回 `403`。发送空字符串可清除结论及操作者/时间。支持更正，采用最后一次成功写入；不改变 finding 处置、发布或 workflow verdict。相同 ID 的重新发布保留标注，其他 workflow 不继承标注。

### 4.3 工作区与上下文文档

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/projects/{id}/workspace` | 状态、`base_sha`、`index_sha`、`context_sha`、最近刷新和错误 |
| POST | `/api/v1/projects/{id}/workspace/refresh` | `{regenerate_context?: bool, reindex?: bool}` → `202 {job_id}` |
| GET | `/api/v1/projects/{id}/context-docs` | 版本列表：`?kind=&limit=&cursor=` |
| GET | `/api/v1/projects/{id}/context-docs/current` | 当前生效版本（`?kind=agents`） |
| PUT | `/api/v1/projects/{id}/context-docs/current` | 人工编辑：`{kind, content, locked}`，生成一条 `source=manual` 的新版本 |
| POST | `/api/v1/projects/{id}/context-docs/current/lock` | `{locked: bool}` |

工作区状态、上下文版本和当前文档的读取需要项目 `read`；刷新、保存和锁定需要项目 `manage`。`current` 的读取、保存与锁定均用 `?kind=agents|claude` 选择文档，默认 `agents`。保存请求同时给出 `kind` 时，必须与查询参数一致。工作区和当前文档直接返回对象；文档列表用 `{documents, next_cursor}`。

当前实现语义：数据库是上下文版本的 source of truth；`PUT .../context-docs/current` 和 lock 接口会同步工作区 `context/<base>` 下的文档和 `meta.json`，同步失败返回 500，不报告成功。`workspaces.context_sha` 只跟踪 agents 的 active base。`PUT .../context-docs/current` 追加一个 `source=manual` 的 active 版本，旧版本内容和锁定状态保持不变。生成保存同样追加版本；当前 active 版本 locked 时，新生成版本保存但不切换。同一 base 和 workflow 的重试返回已有版本，不重复追加。`GET .../current` 优先返回 active 版本，没有 active 时回退到最新版本。工作区响应包含 `state`、`base_sha`、`index_sha`、`context_sha`、`last_refresh_at`、`last_error` 和 `index_status`。

工作区详情、项目详情和项目列表中的工作区 `last_error` 使用相同的固定消息，不返回存储的错误原文。空字符串或数据库 `NULL` 省略该字段；`state=ready` 且存储值以 `index: ` 开头时返回 `index: code graph indexing failed`；其他非空值返回 `workspace operation failed`。旧版索引错误使用该前缀，但历史值可能被伪造或无法准确分类，前缀不是索引失败的可信证明。读取不会改写数据库；正常刷新仍可能覆盖旧值。依赖旧版完整错误文本的客户端需要调整。

`index_status` 只描述已存储的索引检查点：两项 SHA 相同为 `ready`，不同为 `stale`，缺少任一项为 `unknown`。平台 MCP 配置为空不能证明项目级索引已禁用，因此不返回推测的 `disabled`。新 onboarding/refresh 只有实际成功执行至少一个 `index_command` 才推进 `index_sha`；没有命令时不伪造新 SHA，refresh 保留旧检查点。历史版本可能在未执行命令时写过 SHA，本次没有迁移重写，`ready` 不是当前外部索引健康或历史命令执行的证明。

手动 `POST .../workspace/refresh` 的两个布尔参数默认都是 `false`：空请求只更新 base，重建索引和重新生成上下文由界面的独立操作显式请求。例外：工作区 `last_error` 是 `index: blocked by ignore policy`、而当前有效 ignore 已不受限（#457 之前写入的过期状态）时，空请求也会重建索引，不再把该文案改写成 `index: code graph indexing failed`；服务启动时对这类工作区另排队一次 `workspace.refresh`（trigger `stale_ignore_block`，`reindex=true`，不重新生成上下文），见[ignore 策略与索引](../operations.md#ignore-策略与索引)（#618）。显式 `regenerate_context: true` 即使当前 AGENTS 已锁定也会调用模型，可能产生费用；成功保存时若当前版本锁定，新版本不生效，当前文档和 `context_sha` 不变。请求返回 `202` 只表示任务已入队；锁定状态以异步保存时为准。普通生成失败会记录告警，刷新仍可能成功且没有新版本；投影失败、出站令牌失效或生成后读取当前文档遇到存储错误则使刷新报错。读取未找到文档或发生错误时不会推断新版本已生效；发生错误时新版本可能已经保存，重试可能再次调用模型。目标分支 push 触发的自动刷新按新鲜度策略执行，当前 AGENTS 锁定时跳过生成。项目扩展的数据库写操作在单进程内立即失效对应缓存，下一次解析即使用新配置；配置文件中的扩展声明仍在启动时读取，修改后需重启（#410）。

### 4.4 扩展：MCP、Skill、块绑定

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/mcp-servers` | `?scope=&project_id=&limit=&cursor=`，响应 `{servers, next_cursor}` |
| POST | `/api/v1/mcp-servers` | `{scope, project_id?, name, config, enabled?}`；仅平台管理员；201 返回脱敏服务器 |
| PUT / DELETE | `/api/v1/mcp-servers/{id}` | 修改 / 删除已有自定义服务器；内置服务器（`builtin: true`）禁用、改名、改配置和删除均返回 409 |
| POST | `/api/v1/mcp-servers:test` | 草稿测试：body 同创建，可带 `id`；不落库，返回 `{ok, latency_ms, tool_count, truncated, tools[]}` |
| POST | `/api/v1/mcp-servers/{id}/test` | 测试已保存服务器，返回与草稿测试相同的结构 |
| POST | `/api/v1/mcp-servers/import` | `?scope=&project_id=` 加 Claude Code `mcpServers` 文档；同一事务内按名 upsert，返回 `{servers}` |
| GET | `/api/v1/skills` | `?scope=&project_id=&limit=&cursor=`，响应 `{skills, next_cursor}` |
| POST | `/api/v1/skills` | multipart `file`（zip）上传，或 `application/json {scope, project_id?, dir}` 登记服务端目录；仅平台管理员，项目 scope 需项目已登记；201 返回 Skill |
| PATCH | `/api/v1/skills/{id}` | `{enabled: bool}` 启用或禁用已有自定义 Skill；内置 Skill 禁用返回 409 |
| DELETE | `/api/v1/skills/{id}` | 删除已有自定义 Skill；内置 Skill（`builtin: true`）返回 409 |
| GET | `/api/v1/block-bindings` | `?scope=&project_id=&limit=&cursor=`，响应 `{bindings, next_cursor}`；每个已有绑定带 `revision` |
| PUT | `/api/v1/block-bindings/{block}` | `{scope, project_id?, mcp_tools: [], skills: [], expected_revision}`；`expected_revision` 必填 |
| POST | `/api/v1/block-bindings/restore-defaults` | 预览或恢复当前进程内置默认扩展对平台块绑定的授权；仅平台管理员 |

块绑定写入使用内容版本做乐观并发控制。`GET /api/v1/block-bindings` 返回的每个已有绑定都带 `revision`；它是 `scope`、项目 ID、`block`、`mcp_tools` 和 `skills` 的无歧义 SHA-256 摘要。`nil` 与 `[]` 等价，数组顺序和重复项参与计算。没有数据库行时使用字面值 `absent`；内容摘要不会等于该值。

`PUT /api/v1/block-bindings/{block}` 必须带 `expected_revision`，直接使用完整列表（不是当前分页）中同一 `scope`、`project_id`、`block` 行的 `revision`；没有该行时用 `absent`。字段缺失、`null`、空字符串、大写或不完整摘要等格式错误返回 `400`。基线过期，或另一个客户端先创建该行，返回 `409`，请求不写入；成功响应返回新 `revision`。服务端不提供无版本写入的兼容路径。比较与写入在同一个 SQLite 事务内完成，所有块绑定写入与恢复默认通过该事务串行；项目范围还会先取得项目 workspace 读锁，与项目删除串行。内容相同时重复保存保持同一 `revision`（事件 ABA 不另记版本）。

`scope=project` 的数据库行覆盖完整的项目级授权：没有行表示继承，保存空数组表示显式撤销该块的全部 MCP 工具和 Skill。平台 scope 没有数据库行时可能由配置文件 `blocks` 提供生效绑定；首次用 `absent` 保存平台空行会创建数据库覆盖，该块的文件声明不再生效。调用方必须先读取完整列表并确认这一影响，服务端不推断调用方是否只加载了部分页。

权限边界：`scope=project` 的读取需要该项目 `read` grant、有效的 `global_read`，或平台管理员的隐式 `manage`；`scope=platform` 或省略 scope 的全局列表只允许平台管理员。MCP 创建/导入和 Skill 创建（zip 上传或目录登记）仅平台管理员可调用；项目 scope 还要求项目已登记，平台管理员对已登记项目隐式具备 `manage`，普通用户即使持有项目 `manage` 也返回 403。更新、删除、测试和块绑定写入仍要求平台管理员；项目 scope 写入不要求逐项目 `manage` grant。项目 `manage` 本身不是宿主执行权限，不能写平台配置或绕过平台管理员。MCP 删除/更新/测试和 Skill 删除/启停按资源已存储的 scope 重新检查，不信任请求里的 scope。

三个扩展列表共用 scope 选择器：`project_id` 必须是正整数；`scope=project` 时必须提供，`scope=platform` 或省略 scope 时禁止提供；非法组合返回 `400 validation_failed`，`details[0].field` 为 `scope`。列表 cursor 绑定 `scope` 与 `project_id`，不能跨 scope 或跨项目续用。

创建、导入和草稿测试共用同一套 service 层 name/config 校验：非法名称或非法 MCP 配置统一返回 `400 validation_failed`，`details[0].field` 固定为 `name` 或 `config`（配置内的未知字段、非法值、越界字段和尾随 JSON 都归入 `config`）；导入任一服务器名或配置非法时整批不写，单个服务器的 name/config 错误不再使用 `mcpServers.<name>` 字段。该固定字段契约只覆盖 name/config：请求结构错误（非法 JSON、未知顶层字段）字段为 `body`，空 `mcpServers` 文档字段为 `mcpServers`，scope 选择器错误字段为 `scope`，均不属于 name/config 契约。保存阶段仍对配置做严格语义校验；`${NAME}` 引用按模板加密保存，保存阶段不展开环境变量，也不把解析值写入数据库。草稿测试在取得并发槽前先执行同一套校验，因此槽满时非法草稿仍返回 `400` 而不是 `429`。唯一例外是只有测试执行时才暴露的解析失败：草稿或已保存测试真正连接前会展开模板，变量缺失等失败返回固定测试类别 `invalid_config`（400），不带 `details`；连接、握手、列工具、工具数超限和清理失败继续使用下文的固定类别，而不是 `validation_failed`。

同一 scope 重名或与内置服务器同名返回 `409`，且不写库；导入已存在的同名项保留原 ID 与 `enabled`。列表、创建、导入和更新响应的 `config` 统一为 `{}`，任何角色都不能通过这些接口读回配置；不要把响应中的空对象当作原配置再次提交。已有自定义 MCP 仍可更新：允许只传 `name` 或 `enabled`；省略 `config` 会保留原配置，传入 `config` 则完整替换配置。旧客户端提交 env 值或敏感 header 的 `****` 时仍恢复已存值，没有对应旧值的占位项会移除；新客户端替换配置应提交完整原始模板。运行或测试时才展开配置模板。

`POST /api/v1/mcp-servers:test` 与 `POST /api/v1/mcp-servers/{id}/test` 返回 `{ok, latency_ms, tool_count, truncated, tools:[{name, description, read_only, destructive, bindable, annotated}]}`。`tool_count` 是去重并过滤非法工具名后的工具数量；服务器公布重复工具名或无效 `inputSchema` 的条目仍会展示，但置 `bindable: false`，因为运行时拒绝这些定义，测试结果不会出现“可绑定但运行时不可用”的工具。返回列表超过 200 项时截断并置 `truncated: true`。`bindable` 按运行时 `annotationsAllow` 语义：未注解工具为 `true`，已注解工具需要 `readOnlyHint=true` 且 `destructiveHint` 不为 `true`。草稿测试不写数据库；带 `id` 时使用已存储服务器的 scope 与名称回退，`config` 可省略，其中 `****` 从已存值恢复，无对应旧值返回 `400`。失败只返回固定类别 `invalid_config`、`connect_timeout`、`connect_failed`、`handshake_failed`、`list_tools_timeout`、`list_tools_failed`、`too_many_tools`、`cleanup_failed`：`invalid_config` 为 `400`，`connect_timeout`/`list_tools_timeout` 为 `504`，`connect_failed`/`handshake_failed`/`list_tools_failed` 为 `502`，`too_many_tools` 固定为 `422`（上游公布工具数超过 512，请求本身合法），`cleanup_failed` 为 `500`。响应、日志和审计都不含 config 或上游原文。测试受进程级并发信号量（4，超限 `429 test_busy`）与从 `server.write_timeout` 推导的 handler 超时约束：取 `min(30s, 75% × write_timeout)`，为响应写出保留 25% 余量；把 `write_timeout` 设到 40 秒以下会相应缩短测试窗口。失败审计的 `error_class` 固定为 `local`（本地请求/校验错误，包括 `invalid_config`）、`upstream`（连接、握手、列工具、工具数）或 `internal`（清理失败和未分类故障），`error_code` 记录脱敏后的 `app.Error.Code`、固定测试类别或 `internal`。

项目级扩展解析使用按项目构建的合并配置：每个项目都有独立的 MCP manager，空绑定表示显式撤销该块的平台工具，不回退到平台工具；项目合并配置读取或构建失败会中止本次解析（返回错误），不会静默降级为仅平台配置。

写操作的生效时机如下，失败的写操作不失效任何缓存：

- **项目 scope**（MCP、Skill、块绑定）成功后只失效该项目的缓存，其他项目继续使用各自缓存；下一次解析重新读取该项目的 MCP、Skill 和块绑定。
- **平台 scope** 成功后失效全部项目的缓存；下一次解析对每个项目重新合并平台与项目配置。平台 MCP/Skill 的删除和停用不会从缓存里复活。
- **恢复默认**写入平台绑定后失效全部项目缓存，响应中的 `restart_required` 因此为 `false`。
- 进程内失效只覆盖本进程；不支持跨进程缓存失效。配置文件中的 `blocks`、MCP 与 Skill 目录仍在启动时读取，修改后须重启（#410）。账号的数据库变更不受此机制影响。

Skill 创建只对平台管理员开放，默认推荐 zip 上传。`multipart/form-data` 使用 `file` 字段提交 zip：压缩包不超过 8 MiB，解压总量不超过 16 MiB，单文件不超过 4 MiB，最多 512 个条目；拒绝符号链接、绝对路径、`..` 穿越、重复路径、文件/目录路径冲突，以及含 NUL 或超过 512 字节的条目名；归档必须包含 `SKILL.md`，取层级最浅的一个作为 Skill 根，最浅层出现多个时拒绝。`application/json` 使用 `{scope, project_id?, dir}` 登记服务端已有目录：`dir` 必须是绝对路径，源目录及其内部不得包含符号链接，内容复制到受管 Skill 根目录，源目录不被修改或删除；这是高级选项，默认应使用 zip，服务端不提供可配置的登记根 allowlist。两种路径都使用与运行时加载器相同的严格 frontmatter 解析（UTF-8、无 NUL、合法 YAML、`name` 匹配小写规则且不得包含 `__`、`description` 非空且不超过 4096 字节）；校验失败返回 `400` 且不写库。冲突按 scope 唯一约束判定：平台 scope 与内置 Skill 同名返回 `409`，项目 scope 允许与平台 Skill 同名并按现有加载器规则覆盖平台 Skill；同 scope 重名返回 `409`，已存在的 Skill 不会被覆盖。目录登记的源目录必须由管理员控制；复制路径中位于源目录之上的中间符号链接会被解析，当前只对源目录本身和遍历到的每个条目做符号链接检查，针对该竞态的后续加固另立 Issue。成功响应可含 `dir`（受管目录）。写操作记录 `platform_audit`：zip 上传记录动作、scope、名称、归档字节数和 SHA-256；目录登记记录动作、scope、名称以及受管副本 `SKILL.md` 的字节数和 SHA-256；两者都不记录 manifest 或附件内容，目录登记也不记录源绝对路径。已有 Skill 仍可按 ID 删除或启停；内置 Skill 始终启用，禁用返回 409。

MCP、Skill、块绑定列表使用游标分页。

#### 恢复内置默认授权

`POST /api/v1/block-bindings/restore-defaults` 只允许平台管理员，和其他扩展写接口一样经过 cookie 会话的 CSRF 校验；Bearer 管理令牌不需要 CSRF。请求不携带授权列表，服务端只使用当前进程加载的 `default_extensions` 配置和存储中的内置资源身份计算恢复内容。

预览请求：

```json
{"blocks": ["review"], "dry_run": true}
```

`blocks` 省略或为空数组表示全部六个可绑定块。执行请求必须显式传 `dry_run: false`，并携带预览返回的 `preview_token`：

```json
{"blocks": ["review"], "dry_run": false, "preview_token": "<preview_token>"}
```

响应固定包含 `changes`、`preview_token` 和 `restart_required`。`changes` 按块名排序，每个块的 `add` / `remove` 数组排序，`status` 为 `change`、`unchanged` 或 `skipped`。`skipped` 的 `reason` 为 `file_binding`（块在配置文件中显式声明，包括空块）或 `no_registered_defaults`（没有登记为 applied 且内置身份一致的可恢复默认）。只有 ledger 状态变化、绑定内容不变时仍返回 `change`。`ownership_changed` 表示恢复是否创建或改写平台绑定/块快照，使其转为由默认扩展管理；仅更新 grant ledger 时为 `false`。

恢复只处理选中块中的平台级绑定。恢复范围是当前配置中登记为 applied、且存储行的 `builtin` 与默认名称一致的内置扩展。对每个选中块，先移除这些内置扩展在该块上的现有授权：内置 Skill 的同名条目和内置 MCP 的 `mcp__<server>__*` 条目；再按当前 `default_extensions` 对该块的声明补回默认授权。因此管理员手动加到未声明块（例如 `reasoner`、`synthesize`）的内置 Skill 或内置 MCP 工具也会被清除；其他服务器、自建 Skill 和未知授权保留。被移除授权的 ledger 记为已移除，后续配置重新授予该块时仍可自动跟随。目标块既没有平台行、也没有应授予的默认授权和 ledger 变化时，恢复不创建空行。

自动升级与显式恢复对旧 ledger 明细缺失的处理不同。自动升级无法从明细证明某个 grant 加入过哪些 MCP 工具时，会保留授权和 applied 状态，下次启动重试，不会声称已移除；内置 Skill 的 grant 恒为该 Skill 自身名称，因此升级可按名称安全移除。显式恢复不依赖旧 grant 明细：它按当前配置中已登记为 applied、且存储 resource 的 `builtin` 与名称一致的内置扩展，清理目标块上的内置 Skill 名和内置 MCP 前缀，再按当前块声明重新授予，预览的 `add` / `remove` 会列出实际变化。恢复不修改内置资源、启用状态、项目级绑定或其他块的绑定。若选中块没有任何已登记且身份匹配的内置扩展，返回 `skipped`，不会清空现有授权。

`preview_token` 是选中块、文件声明、平台绑定、相关 ledger、内置身份和启用状态，以及当前 `default_extensions` 对选中块的授权投影（默认名、种类、每块是否存在及具体 grants）的稳定指纹，不是认证凭据。另一个进程载入不同配置时旧 token 会失效。执行时在同一 SQLite 事务内重新读取并计算，指纹不一致返回 `409`，不覆盖新值。所有变更块和相关 ledger 在一个事务内原子写入；预览不写任何行。恢复后，相关块重新由默认扩展管理，后续升级会继续跟随默认授权的增加和删除。未被管理员改动的默认块在升级时自动跟随内置授权的增删；管理员改过的整块保持不变。移除整个默认扩展声明（例如 `default_extensions.skills: []`）不会删除已登记扩展或其绑定。

执行恢复只在平台绑定的内容或存在性改变时更新相关块的 `revision`；仅更新 ledger 或没有变化时 `revision` 不变。预览后到执行前，其他写入若改变 `preview_token` 覆盖的输入（相关平台绑定、ledger、内置身份或启用状态等），执行返回 `409`。执行成功且绑定变化后，旧 `revision` 不能再用于 PUT，保存中的草稿必须重新读取。

恢复写入平台绑定后立即失效全部项目缓存，下一次解析使用恢复后的绑定，因此 `restart_required` 为 `false`；只有未装配进程内失效回调的嵌入式调用方会收到 `true`。

### 4.5 系统

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/providers` | provider 列表（**不含** API key）及近 24 小时调用统计；每项可含可选字段 `unavailable` 与 `unavailable_reason`（`egress_denied` / `dns_lookup_failed`），缺省表示配置 provider 可用。被出站策略拒绝的配置 provider 在启动时标记，进程仍正常启动 |
| POST | `/api/v1/providers/{name}/test` | 发一条最小请求验证连通性和模型名；被出站策略拒绝时返回 `422 egress_denied`，日志只记录 provider ID 与错误类别 |
| GET | `/api/v1/profiles` | 档位定义；含评审档位 `default` 和 `onboarding`，后者不是评审档位。`default` 的节点模型和参数是配置叠加已存覆盖后的生效值，与详情一致 |
| GET | `/api/v1/profiles/default` | 平台管理员：`default` 档位详情，含 `overrides`（已存覆盖文档）、`revision`、`effective` 和逐节点 `nodes` |
| PUT | `/api/v1/profiles/default/overrides` | 平台管理员：`{overrides, revision}` 整体替换覆盖文档；`revision` 不匹配返回 409 `stale_revision`；返回完整详情视图 |
| DELETE | `/api/v1/profiles/default/overrides?revision=` | 平台管理员：清除全部覆盖，恢复为配置；`revision` 必须是当前版本，不匹配或尚无覆盖记录返回 409 `stale_revision`；返回完整详情视图（`revision` 为存储的新版本） |
| GET | `/api/v1/stats` | `?from=&to=&project_id=`：运行次数（含 onboarding）、耗时、项目/provider/块统计与 UTC 日趋势、finding 处置分布、人工质量指标、按模型调用与反馈原始计数；`to` 为排他上界 |
| GET | `/api/v1/stats/reviews` | `?from=&to=&project_id=`：仅统计 `kind=review`：`runs`、`completed`、`incomplete`、`blocking`、`failed`、`cancelled`、`blocking_ratio`（评审分母）、`incomplete_ratio`、`all_runs`/`all_blocking`/`all_blocking_ratio`（含 onboarding 的并列分母）、`by_project`、`trend`；另返回 `llm_call_retention_hours` 与 `model_details_purged`（数据驱动：仅当所选窗口内的调用实际由日聚合表提供时为 `true`，没有调用时为 `false`，与 `/stats` 使用同一判定）；项目/访问过滤与 `/stats` 相同，`to` 为排他上界 |
| GET | `/api/v1/webhook-deliveries` | `?project_id=&mr_iid=&limit=&cursor=`：只读的 webhook 投递聚合：按项目与 MR 返回 `deliveries`、`enqueued`、`ignored`、`rejected`、`rejected_invalid_secret`、`last_received_at` 与 `reasons`（仅 ignored 的固定原因计数）；受项目访问过滤；不返回上游请求正文或 secret |
| GET | `/api/v1/system/lock-stats` | 平台管理员：SQLite 连接等待（`wait_count`、`wait_duration_ms` 为累计值；`max_open_connections`、`in_use`、`idle` 为当前连接池值）与工作区锁等待（`wait_count`、`wait_duration_ms` 为累计值，`max_wait_ms` 为进程启动以来单次最长等待）；单连接下连接等待是 SQL 串行化的代理，不是 driver busy 重试计数 |
| GET | `/api/v1/settings` | 平台配置的只读视图（脱敏） |
| GET | `/api/v1/config` | 平台管理员：文件生效配置的脱敏 allowlist 视图、逐键 `origins`、`warnings`、`last_error`、`last_error_at`，以及 `base_revision`、`overlay_revision`、`overlay_present`、`applied`、`restart_required` |
| GET | `/api/v1/config/status` | 平台管理员：仅返回 `applied`、`restart_required`、`base_revision`、`overlay_revision`、`overlay_present`、`warnings`、`last_error`、`last_error_at`、`updated_at`，不返回配置值 |
| PATCH | `/api/v1/config/overlay` | 平台管理员：按 allowlist 原子修改 `--overlay` 文件；只写 overlay，不改写 `--config`；overlay 路径不得与任一 `--config` 指向同一文件（启动即失败）；overlay 父目录不存在时自动创建（权限 0700），创建失败返回 `config_directory_create_failed`；`base_revision` / `overlay_revision` 与磁盘不一致返回 409；`dry_run` 只校验不写盘；文件实际变化时返回 `restart_required: true` |

provider 和 profile 的基线以配置文件为准；改动配置需重启服务才能作用于运行期，当前进程不处理 `SIGHUP`。文件变化会刷新显示快照（后台约 2 秒轮询，连续两次观测一致后应用），`/api/v1/config` 和 `/api/v1/config/status` 反映的是该显示快照；运行期单例仍使用启动时读取的配置，`restart_required: true` 表示显示快照与运行中配置不一致。`default` 档位的节点模型和参数可经上面的 overrides 端点覆盖（见[配置设计 · 档位覆盖](06-config.md#档位覆盖节点模型与参数)），覆盖只作用于之后启动的工作流。`/providers`、`/profiles`、`/settings`、`/config`、`/config/status` 和 `PATCH /config/overlay` 仅平台管理员可访问。

`/api/v1/config` 的 `config` 是文件生效值的脱敏 allowlist 视图，明确不含 DSN、`master_key_env`、bootstrap token、OAuth 与 GitLab 共享/provisioning 凭据的变量名、workspace root、`git_bin`、`mcp.config` 路径、`skills.dirs` 路径、`prompts_dir`、绝对路径或密钥/凭据类环境变量的值；provider 以 `api_key_configured` 布尔值代替 `api_key_env`，GitLab 以 `bot_token_configured` / `provisioning_token_configured` 布尔值代替两个变量名，且不返回 `price`（成本字段随 #407 下线）。公共 URL 等非敏感配置若由 `${ENV}` 展开，返回展开后的值。`origins` 是点号路径到 `default` / `base` / `overlay` 的映射，同样过滤上述敏感字段路径（包括 `providers.*.price`）；`warnings` 无内容时为 `[]`。`base_revision` 由各 base 文件 SHA-256 按加载顺序再哈希得到，`overlay_revision` 为 overlay 文件的 SHA-256，overlay 缺失时为空串；两者均取自最近的 last-good 显示快照，不代表运行中配置。`applied` 表示显示快照与运行中配置一致，`restart_required` 为其反义。两个端点都返回脱敏的 `last_error` 和 `last_error_at`：无错误时分别为空串和 `null`；`last_error` 会对配置文件名只保留 basename，并对配置内路径值、源文件标量值（含 `%q`、单引号与反引号形式）和环境变量值做脱敏。`/api/v1/config/status` 不返回值内容，另有 `updated_at`，表示最近一次成功加载或替换显示快照的时间；真实启动时由初始成功加载设置，只有未接入时间戳的测试装配才为 `null`。未接入显示快照时（例如未由 `cmd/server` 启动的测试装配），两个端点返回 503。`GET /api/v1/settings` 仍描述运行期配置，语义不变；其 `gitlab` 视图额外包含 `shared_bot_credential` 布尔、`shared_bot_credential_state`（`not_configured` / `ok` / `expired` / `insufficient_scope` / `unreachable`）、`shared_bot_credential_expires_at?`、`shared_bot_username?` 与 provisioning 凭据视图：`provisioning_credential` 布尔语义不变（仅表示 `gitlab.provisioning_token_env` 是否配置）、`provisioning_credential_state`（同一状态词表）与 `provisioning_credential_expires_at?`（RFC3339，仅当 GitLab `GetTokenInfo` 返回过期时间时出现）。共享凭据状态由 `GetTokenInfo` 与 `CurrentUser` 懒检查得出，缓存 5 分钟；provisioning 状态只调用 `GetTokenInfo`（不调用 `CurrentUser`），同样懒探测并缓存 5 分钟，并发未命中以 single-flight 合并为一次探测，调用方在探测完成前取消时该次结果按 `unreachable` 返回且不写缓存。provisioning 探测中 GitLab 401 映射为 `expired`，403 映射为 `insufficient_scope`，网络错误、5xx 与其他错误映射为 `unreachable`；`GetTokenInfo` 返回 `!Active`、`Revoked` 或按 UTC 整日判定已过期时为 `expired`，缺少 `api` scope 时为 `insufficient_scope`（不要求 `read_repository`，因为 provisioning 只管理 webhook、不读取仓库内容）。响应不含凭据值或其片段，也不返回变量名；与共享 bot 视图不同，不返回 provisioning 用户名。

覆盖文档的字段、白名单和解析顺序见配置设计。校验失败返回 400，`details` 的 `field` 指向出错路径：模型 ID 不存在或已删除为 `overrides.<节点>.model`（如 `overrides.default.model`），参数不合法或不在白名单内为 `overrides.<节点>.params`。

`PATCH /api/v1/config/overlay` 只写 `--overlay` 文件，绝不改写 `--config` 基础文件。调用者必须是平台管理员；浏览器 cookie 会话必须带 `X-CSRF-Token`，环境变量配置的静态 bootstrap Bearer（用户 ID 0）返回 403，平台管理员通过控制台创建的 API token（Bearer）可以调用。请求体：

```json
{
  "base_revision": "<GET /api/v1/config 返回>",
  "overlay_revision": "<GET /api/v1/config 返回；overlay 缺失时为空串>",
  "dry_run": false,
  "changes": [
    {"path": ["providers", "deepseek", "model"], "value": "deepseek-chat"},
    {"path": ["review_defaults", "ignore"], "value": ["custom/**"]},
    {"path": ["providers", "old"], "delete": true}
  ]
}
```

`path` 是 YAML 映射键的段数组；`value` 表示设置，`delete: true` 表示删除，删除不存在的键是成功的 no-op 且不改写文件；同一次请求不允许同一路径或父子路径重复。`value` 按叶子类型强制校验，`temperature` 可为 `null` 表示清除；新写入的字符串值（包括列表项和对象值）、map 键以及 provider 名称等所有路径段都不得包含 `${...}` 占位符，否则返回 400 `invalid_change`，避免写入后经 `GET /api/v1/config` 读取任意环境变量；`delete` 请求不受此限制，便于清理历史占位符命名的键。overlay 中已有的占位符不受影响，只修改其他字段时原样保留。`dry_run: true` 走完整的 Load + Validate 和引用检查，返回拟议的 `overlay_revision`，不写文件。允许写入的叶子路径、永久只读路径和删除 provider 的引用规则见[配置设计 · 控制台写回 overlay](06-config.md#控制台写回-overlay)。

成功返回 200，字段包括 `dry_run`、`applied`、`changed`、`base_revision`、`previous_overlay_revision`、`overlay_revision`、`restart_required`、`notice` 和 `review_defaults`。非 dry-run 请求 `applied` 为 `true`，no-op 也返回 200 且 `changed` 为 `false`；dry-run 时 `applied` 和 `restart_required` 均为 `false`，不返回 `notice`。`changed` 表示修改是否会改变 overlay 文件字节；只有 `changed: true` 时 `restart_required` 才为 `true` 并返回 `notice`，no-op 不提示已保存。`notice` 提示重启后生效且重启可能取消在途评审；运行中的服务仍使用启动时配置，watcher 约 2–4 秒后刷新显示快照。`review_defaults` 为 `{overlay, effective_ignore, ignore_origin, builtin_ignore}`：`overlay` 是 overlay 文件中的 `review_defaults` 子树原样值（含未展开的 `${ENV}` 占位符，未设置时为 `null`），`effective_ignore` 是合并后 `ignore` 列表的原始值（同样不展开），`ignore_origin` 是 `ignore` 的来源（`default` / `base` / `overlay`），`builtin_ignore` 是 6 条内置默认；接口不返回展开后的配置值，避免成为环境变量读取 oracle。overlay 写入 `review_defaults.ignore` 会整体替换内置列表，不是追加（项目设置覆盖才是追加）。

稳定错误码：

| 状态码 | `code` | 条件 |
|---|---|---|
| 400 | `invalid_change` | 未知、敏感或被忽略的路径，对非叶子路径设置，类型错误，新值 / map 键 / 路径段含 `${...}` 占位符，重复或父子路径冲突，或 `changes` 为空 |
| 400 | `invalid_config` | 候选合并配置 Load 或 Validate 失败（在展开后的副本上），或 `review_defaults` 补充校验失败（`max_files` / `max_diff_lines` 必须为正、`max_files` 必须在 1–200、`language` 非空、`target_branches` 合法 glob、`custom_rules` / `ignore` / labels 不含空项、`profile_by_label` 只能指向 `default`；补充校验只针对本次请求写入的字段：直接写入的超限 `max_files` 返回 400 `invalid_config`，从基础配置继承的超限值只在加载时归一为 200 并告警，不阻塞其他字段保存）；原文件不变 |
| 409 | `stale_config` | `base_revision` 或 `overlay_revision` 与磁盘不一致 |
| 409 | `overlay_not_configured` | 未配置 overlay（例如 `--overlay ""`） |
| 409 | `config_read_only` | 只读目录、只读挂载、`EROFS` / `EBUSY` 或权限错误 |
| 409 | `config_symlink` | overlay 路径或其 `<overlay>.lock` 是符号链接 |
| 409 | `provider_in_use` | 删除一个变更前存在、变更后不再存在且仍被 `profiles` 或已存档位覆盖引用的 provider；`details` 列出引用路径，不自动清除数据库覆盖；删除从未存在的 provider 是 no-op |
| 413 | `config_too_large` | overlay 超过 1 MiB |
| 409 | `config_busy` | 等待进程内写锁或 `<overlay>.lock` 超过请求 context 的截止时间 |
| 500 | `config_write_failed` | ENOSPC、备份 / fsync / rename 失败等；原文件字节不变，无临时文件残留 |

写入只修改原始 overlay 的 `yaml.Node` 叶子，保留注释、锚点 / 别名、引号风格、键顺序和 overlay 中已有的未展开 `${ENV}` 占位符（新写入值不得引入新的 `${...}`；仅含注释或 `null` 根的 overlay 在首次写入时也保留原注释块），不把 `config.Load` 的结果或结构体 Marshal 写盘；整文件 round-trip 可能规范化空行与行内空格。替换带锚点或别名目标的容器叶子、或删除会让别名悬空的子树返回 400 `invalid_change`。`overlay_revision` 是 overlay 文件内容的 SHA-256，`base_revision` 由各 base 文件的 SHA-256 按加载顺序再哈希得到；写前校验两个 revision，进程内串行化并用 `<overlay>.lock` sidecar flock（锁文件必须是普通文件；两个等待都受请求 context 截止时间约束，超时返回 409 `config_busy`），锁内重读文件并 best-effort 清理上次中断留下的 `.<overlay>.tmp-*` / `.<overlay>.bak.tmp-*`；随后在同目录创建 `O_EXCL` 临时文件，fsync、rename 到目标并 fsync 目录；overlay 已存在时，替换前以 0600 权限写 `<overlay>.bak`。失败时原文件不变。通过认证的写请求，其成功与失败（含 CSRF 失败和平台管理员校验失败）都记录 `platform_audit`：actor、路径和稳定错误码；成功时另记 base / overlay revision 与 `changed`，从不记录配置值或密钥。未认证请求由认证层直接返回 401。

系统页“平台配置（只读）”仍只读；配置模型的编辑入口在控制台「模型与档位」页（[#412](https://github.com/LeXwDeX/Tribunal/issues/412)），通过本接口写 `providers.<name>.*`，系统页不提供编辑控件。

`GET /api/v1/profiles/default` 的 `nodes` 按 `default`、`explore`、`lanes.code_review`、`lanes.review`、`lanes.reasoner`、`lanes.validate`、`challenge` 顺序给出七项，每项字段：

| 字段 | 说明 |
|---|---|
| `model` | 生效模型的目录 ID（`config:<name>` 或 `user:<id>`） |
| `source` | 生效模型的来源：`override`（本节点覆盖）、`override_default`（`default` 覆盖）、`config`（配置中本节点的 provider）、`config_default`（配置中档位的 provider）、`derived`（派生回退） |
| `configured`、`configured_source` | 仅按配置文件得到的模型及其来源（`config`、`config_default` 或 `derived`） |
| `override` | 本节点已存的覆盖，没有则缺省 |
| `params`、`param_source` | 生效的参数覆盖（本节点覆盖逐字段叠加在 `default` 覆盖之上）及来源（`override` 或 `override_default`） |
| `effective_params` | 为该节点请求的值：模型自身参数叠加覆盖后的 `max_tokens`、`temperature`、`reasoning`、`thinking`。模型的能力字段决定适配器如何发送这些值，可能丢弃或改写不支持的项：`thinking.type` 只由 `openai-chat` 发送，节点覆盖在生效模型不是 `openai-chat` 时保存即返回 400（字段 `thinking.type`）；OpenAI 协议不发送 `thinking.budget_tokens`；`anthropic` 在开启 thinking 时不发送 `temperature`，默认不发送 `reasoning.effort`（`output_config_effort: true` 时改为发送 `output_config.effort`）；`output_config_effort` 仅 `anthropic` 生效，`responses_params` 仅 `openai-responses` 生效，`preserve_reasoning_content` 仅 `openai-chat` 生效 |
| `vote_identity` | 由端点和模型名得到的投票身份；`vote_identity` 相同的节点在投票中算同一个模型 |

控制台把 `default` 节点显示为「全局默认」，并用 `effective_params`、`param_source` 与各节点的 `override` 展示继承值和来源；节点自身未填写的字段不进入 PUT 的 `overrides` 文档，所以保存只表达实际覆盖项，PUT 仍整体替换该文档。

`/stats` 在聚合和分页前按当前用户的项目授权过滤；平台管理员不按 grant 过滤，统计全部已登记项目；其他用户按逐项目 grant 或有效的 `global_read` 过滤。指定 `project_id` 时还要求该项目 `read`（平台管理员隐式具备）。

`GET /api/v1/webhook-deliveries` 是只读入口诊断：按 `(project_id, mr_iid)` 聚合保留期内的投递，按最后投递时间从新到旧排列，同时间按项目、MR 升序。每项字段为 `project_id`、`mr_iid`（0 表示 push 事件、历史行或无法从事件识别 MR）、`deliveries`、`enqueued`、`ignored`、`rejected`、`rejected_invalid_secret`、`last_received_at` 和 `reasons`（仅 ignored 投递的固定原因计数，如 `unsupported_action`、`not_review_command`、`branch_filtered`、`missing_oldrev`、`unsupported_noteable`、`branch_deleted`、`mr_closed`）。无原因时为 `{}`。响应为 `{deliveries, next_cursor}`；`project_id` 必须是调用者可读的项目，否则 404；聚合前应用与统计相同的项目/访问过滤，`global_read` 与平台管理员规则不变。cursor 绑定 `project_id`/`mr_iid` 筛选，跨筛选复用返回 400。游标还绑定首次请求时确定的投递时间上界快照：同一轮翻页中新到达的投递不进入结果，也不会把尚未返回的 MR 推过游标；分组、排序与 LIMIT 在 SQL 中完成，计数只读取当前页的项目/MR 键。缺少快照的旧游标按无效游标返回 400，重新从第一页拉取即可。该接口不返回上游请求正文、header、secret 或 job payload。投递记录本身只携带事件、固定结果/原因和 MR 标识；`rejected/invalid_secret` 表示未认证请求，不会改变项目健康状态。

控制台集合响应按资源命名：`{projects}`、`{reviews}`、`{findings}`、`{servers}`、`{skills}`、`{bindings}`、`{providers}`、`{presets}`、`{profiles}`、`{calls}`、`{documents}`、`{tokens}`；可分页的集合另带 `next_cursor`。不提供未发布的旧字段别名。

`stats` 使用字段 `runs`、`blocking`、`blocking_ratio`、`published`、`overturned_ratio`、`avg_duration_ms`、`p95_duration_ms`、`duration_samples`、`trend`、`by_project`、`by_provider`、`by_block`、`by_model`、`decisions`、`quality_by_provider`、`feedback`、`model_details_purged`、`feedback_collection` 和 `workspace_capacity`。`runs` 统计窗口内全部 workflow（包括评审和 onboarding），不是仅评审次数；`blocking_ratio` 当前也是 `blocking / runs`，所以 onboarding 会稀释该比例。

`model_details_purged` 为 `true` 仅当窗口内至少一次按模型统计来自日聚合表（明细已被 `storage.llm_call_retention` 删除）；没有调用时为 `false`，因此不能用它区分“模型未被使用”。`by_model[]` 还返回 `errors_by_kind`（固定错误类别到计数的映射），不包含上游响应正文。`feedback_collection` 为可选对象 `{last_collected_at?, last_error_class?, last_error_at?}`：`last_collected_at` 只在一次采集成功后推进；`last_error_class` 是最近失败的固定类别，成功后清除。`workspace_capacity` 为可选对象 `{measured_at?, total_bytes, limit_bytes, over_limit}`：`limit_bytes` 为 0 表示未配置上限，`over_limit` 只在启用 `workspace.max_bytes` 且最近测量超限时为 `true`。旧响应缺少这些可选字段时表示不可用，不是零值或健康状态。

`GET /api/v1/stats/reviews` 是仅评审口径的并列视图，筛选、UTC 日桶和项目/访问过滤与 `/stats` 相同。它的 `blocking_ratio` 以评审 `runs` 为分母，`incomplete_ratio` 以评审 `runs` 为分母；`all_runs`、`all_blocking`、`all_blocking_ratio` 给出含 onboarding 的并列分母，便于与 `/stats` 对照。`by_project` 与 `trend` 只含评审计数。`llm_call_retention_hours` 为配置的调用明细保留小时数。`model_details_purged` 与 `/stats` 使用同一数据驱动判定：仅当所选窗口内的模型调用实际由长期聚合表提供（明细已被保留策略删除）时为 `true`；窗口内没有调用时为 `false`，此时零值确实表示没有调用。它不再按配置保留期推断。

运行统计按 workflow 的 `created_at` 落在 `[from, to)` 内筛选，所有维度都应用同一个项目筛选。每日趋势按该创建时间归入 UTC 日，不按完成时间或 LLM 调用时间分桶。日期控件使用本地日，因而一个本地日可能跨两个 UTC 日桶。

| 字段 | 每项内容与计数口径 |
|---|---|
| `trend` | `{day, runs, duration_samples, avg_duration_ms, p95_duration_ms}`；`day` 为 `YYYY-MM-DD`。顶层和项目的 `trend.runs` 是 workflow 数，provider/块内同形的 `trend.runs` 是已启动节点数 |
| `by_project` | `{project_id, runs, blocking, published, duration_samples, avg_duration_ms, p95_duration_ms, trend}`；按项目统计 workflow |
| `by_provider` | `{provider, runs, duration_samples, avg_duration_ms, p95_duration_ms, trend}`；只统计 `started_at` 存在且 provider 非空的节点 |
| `by_block` | `{block, runs, duration_samples, avg_duration_ms, p95_duration_ms, trend}`；按节点 `kind` 分组，包括没有 provider 的代码节点 |

provider/块的 `runs` 是当前保存的已启动节点行数，每行只计一次，不是 LLM 调用次数，也不是重试次数。运行中、完成和失败节点只要保留 `started_at` 都可计入；从未启动的排队或跳过节点不计入。节点字段只反映最新一次尝试，不包含完整重试历史。

Anthropic 的输入 token 将未缓存输入、缓存读取和缓存创建各计一次；内部缓存读写字段是总输入的明细，不能再次相加。评审与节点的 `usage` 只含 `tokens_in` 和 `tokens_out`，v1.4.0 起不再提供成本字段。评审 token 预算使用归一化后的输入和输出。已保存的历史用量不会追溯回填。

耗时仅计入 `started_at`、`finished_at` 都存在且间隔非负的记录；总体/项目使用工作流耗时，provider/块使用节点耗时。`duration_samples` 是有效配对数，无样本时平均/P95 均为 `null`；P95 取排序后第 `ceil(0.95 * 样本数)` 个值。所有 `trend` 均为稀疏序列，只返回有记录的日，不补零。数组按项目 ID、provider/块名称、日期升序返回，已统计的空数组为 `[]`。旧响应缺少新增字段时，界面显示不可用而不是零。

`quality_by_provider` 按 provider 名称升序返回；空范围为 `[]`。按 workflow 的 `created_at [from,to)` 与 `project_id` 筛选，而非标注时间；使用当前人工结论，旧时间窗可随更正变化。每个去重后的 finding 只按保存的 `origin_provider` 计一次提出方；挑战方通过同一 workflow 的 `challenge_node = workflow_nodes.id` 取节点 provider。无法确定某个角色的 provider 时，不计入该角色；一个 provider 可以只有其中一类样本。

| 每行字段 | 定义 |
|---|---|
| `provider` | provider 名称，不按 model 版本再细分 |
| `proposed` | 归给该提出方的 finding 总数 |
| `valid` / `invalid` / `reviewed` | 人工有效数 / 无效数 / 两者之和；未标注和未确定不进入 `reviewed` |
| `accuracy` | `valid / reviewed`；零分母为 `null` |
| `overturned` / `overturned_ratio` | 该提出方被挑战判为 `refuted` 的数量 / 该数量除以 `proposed`；零分母为 `null` |
| `refuted` | 该挑战方判为 `refuted` 的 finding 数 |
| `refuted_reviewed` / `false_refuted` | 反驳条目中人工有效或无效的总数 / 其中人工判有效数 |
| `false_kill_rate` | `false_refuted / refuted_reviewed`；零分母为 `null` |

这些指标不会把点赞、点踩或 resolve 自动转为人工结论。界面同时展示分子、分母，零分母显示「无样本」。`quality_by_provider[].overturned_ratio` 是挑战推翻率，与顶层同名字段的规则丢弃比例不同；准确率/误杀率只描述已标注样本，不代表模型总体效果。

`feedback` 为 `{total, by_signal, by_provider}`，按 `project_id` 筛选，并按 `observed_at` 落在 `[from, to)` 内计数；`from` 和 `to` 是 RFC 3339 时间。Web 日期选择把开始日映射到本地零点，把结束日映射到次日本地零点（不是当日 23:59:59.999），因此选择同一天也覆盖完整一天。`observed_at` 在重复采集时会更新，所以窗口表示最近观察时间，不是首次创建时间。空范围返回 `total=0`、`by_signal={}`、`by_provider=[]` 的已知空值；旧响应缺少整个 `feedback` 字段时表示不可用，两者不能混同。

`feedback.by_provider` 的每项为 `{provider, role, total, by_signal}`，与顶层 `by_provider` 的运行统计不同；`role` 是 `proposer` 或 `challenger`。提出方取 `findings.origin_provider`，挑战方取该 finding 的 `challenge_node` 对应节点 provider；归因按持久化 `feedback.finding_id = findings.id` 精确连接，publication 必须是同一 workflow/project/MR 的 discussion。summary、未关联 finding 和关联不一致的反馈不计入 `feedback.by_provider`，但仍计入 `feedback.total`/`by_signal`。同一 signal 可以同时计入两个角色，两个角色的合计不是反馈总数。顶层 `overturned_ratio` 是规则裁决中 `drop` 占已处置 finding 的比例；`by_model` 只有调用数、错误数、token 和延迟。不能用原始反馈计数代替人工质量指标。无法计算的比例和耗时返回 `null`，不能伪装成零错误或零耗时。

比例字段（包括 provider 的 `error_rate`）统一为 `[0, 1]` 的小数，不混用百分数。

Provider 返回 `name`、`protocol`、`base_url`、`model`、`max_concurrency`、`rpm`、可选的 `unavailable` / `unavailable_reason` 及 `stats_24h`（`calls`、`errors`、`error_rate`、`p50_latency_ms`），不返回 API key。连通性测试必须返回 `ok: boolean`，可附 `message`、`model`、`latency_ms`；缺少 `ok` 不能当作成功。

### 4.6 访问管理（平台管理员）

`/admin` 和 `/api/v1/admin` 提供相同处理，以下以 `/api/v1/admin` 记录。所有端点都要求平台 `admin` 标签；静态 bootstrap Bearer 可调用，但它没有用户 ID，也不会因此获得项目 grant。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/admin/users` | `?limit=&cursor=` → `{users, next_cursor}`；每项含 `id`、`username`、`name`、`disabled`、`revision`、`role`、`role_source`（`config`/`granted`/`none`）、`global_read`、`grant_count`、`last_login_at?` |
| PATCH | `/api/v1/admin/users/{id}` | `{disabled?: bool, role?: "admin"\|"viewer", global_read?: bool, revision: int64}`；`revision` 必须匹配当前用户，冲突返回 `409 stale_revision`；配置来源管理员的角色和禁用状态只读，但可以显式开启或关闭 `global_read`；`disabled=true` 时在同一事务撤销该用户全部会话和 API token；启用不恢复旧凭据；角色变更在下一次请求生效，降级使旧 CSRF token 失效，但不删除全部会话或 API token |
| GET | `/api/v1/admin/users/{id}/grants` | `?limit=&cursor=` → 该用户维度的项目授权 `{grants, next_cursor}`，与项目维度 grants 读取同一张表 |
| DELETE | `/api/v1/admin/users/{id}/credentials` | 只撤销全部会话和 API token，不禁用账号；`204` |
| GET | `/api/v1/admin/projects` | `?limit=&cursor=` → 全部已登记项目的管理视图 `{projects:[{id, path_with_namespace}], next_cursor}`；不含业务摘要 |
| GET | `/api/v1/admin/projects/residues` | 平台管理员：只读列出可归属到未登记项目的残留（项目 ID、路径、类型、是否可清理），不修改文件 |
| POST | `/api/v1/admin/projects/residues/cleanup` | 平台管理员：`{confirm:true}` 清理归属明确的残留；未知归属保留并报告 |
| GET | `/api/v1/admin/projects/{id}/grants` | `?limit=&cursor=` → `{grants:[{project_id, user_id, role, username?}], next_cursor}` |
| PUT | `/api/v1/admin/projects/{id}/grants/{user_id}` | `{role: "read"\|"manage"}`，返回保存后的 grant；分配 `manage` 后该项目由该用户管理（可读、可写、可删除），`read` 仍为只读共享 |
| DELETE | `/api/v1/admin/projects/{id}/grants/{user_id}` | 删除一个 grant；`204` |

模型管理（平台管理员，见 #290）：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/models` | 列出配置模型（`id=config:<name>`，只读）与用户模型（`id=user:<uuid>`）；不分页 |
| GET | `/api/v1/model-presets` | 平台管理员：只读的内置模型预设 `{presets:[...]}`，当前为 `deepseek-v4-pro-max` 与 `deepseek-flash-max`；每项含 `id`、`display_name`、`protocol`、`base_url`、`model`、`params`、`source_url` 与 `verified_at`，不含密钥或价格 |
| GET | `/api/v1/models/{id}` | 详情 |
| POST | `/api/v1/models` | 创建用户模型；`params.max_tokens` 与 `params.max_concurrency` 不能为负，`max_tokens` 为 0 时仅 `openai-chat` / `openai-responses` 接受（请求不发送该字段，由上游取默认），`anthropic` 要求 > 0；`max_concurrency` 为 0 表示不创建本地并发信号量；`api_key` 只写不回显；成功返回 `{"id": "user:<uuid>", "effective": "new_workflows"}`（目录刷新失败时另带 `catalog_refresh_failed: true`，见下），不返回完整模型视图（需要时再 `GET /api/v1/models/{id}`）；校验失败返回 400 `validation_failed` 与逐字段 `details` |
| PATCH | `/api/v1/models/{id}` | 整记录替换，必须带 `revision`：请求需给出完整的 `display_name`、`protocol`、`base_url`、`model` 与 `params`，未提交的可选参数按零值或 `null` 覆盖；`api_key` 省略表示不变，空串表示清除；`protocol` 或 `base_url` 的 scheme/host/port 发生变化时必须显式提供 `api_key`，否则返回 400 `validation_failed`（字段 `api_key`）且不写库；配置模型返回 403 `read_only`；成功返回值同创建（`{id, effective}`）；校验失败同创建 |
| PATCH | `/api/v1/models/{id}/params` | 参数级合并，必须带 `revision`：请求体为 `{"revision": N, "params": {…}}`，只更新 `params` 中出现的键，显式 `null` 清除可空参数（`temperature`、`reasoning`、`thinking`），未出现的键保持不变；`params` 为空、出现未知参数名或给非可空参数（含 `allow_reasoning_effort_none`、`preserve_reasoning_content`、`output_config_effort`、`responses_params`）传 `null` 返回 400；`thinking.type` 位于整体替换的 `thinking` 对象内，对象内出现 `null` 也返回 400；`max_tokens` 不能为负（`anthropic` 要求 > 0），`max_concurrency` 不能为负（0 表示不创建本地并发信号量）；合并后的生效参数按创建规则校验并返回逐字段 `details`；`revision` 过期返回 409 `stale_revision`；配置模型 403 `read_only`，未知或已删除模型 404；成功返回值同创建 |
| POST | `/api/v1/models/{id}/preset` | 平台管理员：预览或应用内置预设到已保存用户模型，详见下文「模型预设」 |
| DELETE | `/api/v1/models/{id}?revision=N` | 软删除；配置模型返回 403 `read_only` |
| POST | `/api/v1/models/{id}/test` | 测试已保存模型的连通性；成功返回 `{"ok": true, "model": "...", "latency_ms": N}`；探测请求的 `max_tokens` 为 64 |
| POST | `/api/v1/models/{id}/probe` | 平台管理员：对已保存模型执行一次真实的 `submit_result` 工具调用探测；支持强制工具选择的模型用 `tool_choice=required`，否则 `auto`；成功返回 `{ok, model, latency_ms, probe, tool_call}`；模型只返回文本时 422 `tool_call_unsupported`，请求失败 422 `provider_test_failed`，未知模型 404，不可用模型 409 `model_unavailable` |
| POST | `/api/v1/models:test` | 草稿测试，详见下文 |
| GET | `/api/v1/model-defaults` | 平台管理员：`user:` 模型的平台默认参数 `{params, revision, updated_by?, updated_at?}`；尚无保存记录时 `revision=0`、`params` 全为未设置 |
| PUT | `/api/v1/model-defaults` | 平台管理员：`{params, revision}` 整体替换默认参数；`params` 必须出现，空的 `{}` 表示清除全部默认值；`revision` 必须匹配当前版本（首次保存用 0），不匹配返回 409 `stale_revision`；未知参数、`params.price` 或非法值返回 400 逐字段 `details`；合并后会让现有可用 `user:` 模型按自身协议不可用的组合也返回 400（`details[].field` 为 `models.<id>.<字段>`）；已因当前默认而无效的模型不参与该检查；还会用候选默认值合并后的 `user:` 模型参数复校已存的 `review_profile_overrides`，会让已存档位覆盖失效时返回 400 `validation_failed`（`details[].field` 如 `overrides.lanes.review.params.reasoning.effort`）；返回保存后的完整视图 |
| DELETE | `/api/v1/model-defaults?revision=N[&force=true]` | 平台管理员：先校验 `revision`，不匹配返回 409 `stale_revision`（尚无记录即 `revision=0` 时同样返回 409），再校验跨模型影响；清除前用空候选默认合并现有可用 `user:` 模型并按其协议做与 PUT 相同的跨模型校验，会让模型不可用时返回 409 `defaults_in_use`（`details[].field` 为 `models.<id>.<字段>`，消息含模型显示名）且不写库；重置还会复校已存的 `review_profile_overrides`，会让覆盖失效时未带 `force=true` 返回 409 `overrides_in_use`（字段如 `overrides.lanes.review.params.reasoning.effort`）；已因当前默认而无效的模型被跳过，当前默认本身为空时重置是 no-op、直接成功；显式 `force=true` 跳过这些校验并强制重置，`force` 只接受 `true` / `false`（其他值返回 400，字段 `force`），审计记录受影响模型/字段；不清除行，`revision` 单调递增；返回清除后的完整视图 |

两种修改语义不要混用：`PATCH /api/v1/models/{id}` 是整记录替换，适合提交完整表单；`PATCH /api/v1/models/{id}/params` 是参数级合并，只改提交的键，适合调整部分参数。两者都要求调用方提交 `revision` 做乐观锁。整记录替换在 `protocol` 或 `base_url` 的 scheme/host/port 变化时必须显式提供 `api_key`（已存模型没有密钥时不需要）；参数合并不改变 `protocol`、`base_url`，不涉及已存凭据的复用。端点预读只查询协议、地址与密钥存在性，`params_json` 损坏的记录仍可通过整记录替换修复。

参数合并中的 `reasoning`、`thinking` 是整体替换：提交其中某个对象时，对象内未提交的字段按零值写入（例如只提交 `thinking.budget_tokens` 会把 `thinking.type` 清空），调用方须提交完整对象。对象内的未知字段返回 400（字段为 `params.reasoning` 或 `params.thinking`）；对象内出现 `null` 也返回 400，清除整个对象须对顶层键传 `null`。`responses_params` 只接受 `auto`、`supported`、`unsupported`；`thinking.type` 只接受 `enabled`、`disabled` 或空值。`params.price` 在 v1.4.0 已删除，参数合并提交该键返回 400（字段 `params.price`）；模型创建和整记录修改也不再接受 `params.price`。

`config:` 模型的模型级参数不在 `/api/v1/models` 上修改：配置模型仍以 `id=config:<name>` 列出且 `read_only: true`，`PATCH /api/v1/models/{id}`、`PATCH /api/v1/models/{id}/params` 与 `DELETE /api/v1/models/{id}` 仍返回 403 `read_only`。控制台通过 `PATCH /api/v1/config/overlay` 写 `providers.<name>.*` 叶子（见[配置设计 · 控制台写回 overlay](06-config.md#控制台写回-overlay)），不写数据库。控制台模型卡片的文件生效值与逐字段来源来自 `GET /api/v1/config` 的 `config.providers` 和 `origins`（`default` / `base` / `overlay`）；0028 的节点覆盖来自 `GET /api/v1/profiles/default` 的 `nodes`，该接口与节点级语义不变。保存后响应 `restart_required` 表示需要重启才作用于运行期。

#### user 模型全局默认参数（[#413](https://github.com/LeXwDeX/Tribunal/issues/413)）

`GET/PUT/DELETE /api/v1/model-defaults` 读写 `llm_model_defaults` 单行，只作用于 `user:` 模型；`config:` 模型的参数仍由 base/overlay 配置负责。PUT 是整体替换：`params` 中未出现的参数在保存后视为未设置，而不是保留旧值；`params` 缺失返回 400（字段 `params`）。参数键与模型参数相同，`reasoning`、`thinking` 仍是整体对象；未知键（含 `price`）返回 400，字段路径形如 `params.<name>`；范围与枚举校验与模型参数一致（非负计数、`temperature` 0–2、`effort` 为 `low`/`medium`/`high`/`xhigh`/`max`，`none` 需要同一文档声明 `allow_reasoning_effort_none`）。DELETE 与 PUT 使用同一跨模型校验：先以当前默认验证模型，已因当前默认无效（内存目录中的 validation 不可用）的模型跳过，避免其既有问题阻塞写入；再用候选默认合并每个剩余可用 `user:` 模型，会让模型变为不可用时返回 409 `defaults_in_use`，`details` 逐条给出 `models.<id>.<字段>` 与模型显示名，且不写库、`revision` 不变。DELETE 先校验 `revision` 再跑跨模型校验；`revision` 不匹配返回 409 `stale_revision`，不会返回 `defaults_in_use`。当前默认本身为空时重置是 no-op 并直接成功。管理员确认后可用 `force=true` 强制重置，`force` 只接受 `true` / `false`；审计动作仍为 `reset`，并记录 `force` 与受影响的 `models.<id>.<字段>`。PUT 和 DELETE 还会用候选默认值合并后的 `user:` 模型参数复校已存的 `review_profile_overrides`：会让覆盖失效时，PUT 返回 400 `validation_failed`，重置未带 `force=true` 返回 409 `overrides_in_use`，`details[].field` 指向受影响的覆盖路径（如 `overrides.lanes.review.params.reasoning.effort`）且不写库；强制重置会在审计中记录这些字段。写操作记录 `platform_audit`，动作 `update`/`reset`，只记录字段名（force 重置额外记录受影响的模型字段路径），不记录参数值。

解析优先级为模型显式值 > 全局默认 > 内置/协议默认。非指针字段的零值（0、false、空串）表示“未设置”，因此全局默认会填补这些字段，显式 0/false 不能压过非零默认；指针字段（`temperature`、`reasoning`、`thinking`）的 `null` 表示未设置，显式 `temperature: 0` 会压过默认。默认值只改变生效参数，不改写已存模型的 `params`：模型视图同时返回 `params`（存储的显式值）、`effective_params`（合并后的生效值）与 `param_sources`（`model` 或 `default`；两层都未设置的参数不出现）。`config:` 模型的 `effective_params` 等于配置值，`param_sources` 为空对象。创建、整记录修改、参数合并和草稿测试先合并默认再跑协议校验，因此依赖默认 `max_tokens` 的 anthropic 用户模型可以保存。默认值是跨协议共享的，保存时还会用候选默认合并每个现有可用 `user:` 模型并按其协议跑 `ValidateProviderConfig`；会让已有模型变为不可用的组合返回 400 `validation_failed`，`details` 逐条给出 `models.<id>.<字段>` 与模型显示名，不写库，避免保存后目录把模型标记为 unavailable。保存后调用运行时刷新，下一次模型读取和之后启动的评审使用新值，无需重启；默认值保存与重置的响应在刷新失败时同样带 `catalog_refresh_failed: true`（语义同上）。默认变化会改变被引用 `user:` 模型的档位哈希，重启后未终态评审可能以 `profile_hash_changed` 取消，与修改模型本身相同。

#### 模型预设（[#405](https://github.com/LeXwDeX/Tribunal/issues/405)）

`GET /api/v1/model-presets` 返回随服务发布的能力预设 `{presets:[...]}`，当前是 `deepseek-v4-pro-max` 与 `deepseek-flash-max`。每项含 `id`、`display_name`、`protocol`、`base_url`、`model`、`params`（与模型参数同构）、`source_url` 与 `verified_at`；预设不含密钥，也不包含成本或价格字段。`source_url` 是官方模型表，`verified_at` 是核对日期；数值变更必须同时更新这两个字段和文档。

`POST /api/v1/models/{id}/preset` 把预设合并到已保存的 `user:` 模型，请求体：

```json
{"preset": "deepseek-flash-max", "dry_run": true, "revision": 5, "confirm_overrides": false}
```

`dry_run` 缺省或为 `true` 时只预览，不写库，也不需要 `revision`。响应为 `{model_id, preset, dry_run, applied, revision, changes, conflicts, effective?}`：`changes` 按固定顺序列出将变化的参数（`field`、`from`、`to`）；`conflicts` 列出覆盖值与预设不同、仍会压过预设参数的档位节点（`profile`、`node`、`source`、`fields`），只列字段名，不含覆盖值；覆盖值已等于预设值的节点不算冲突。预设不携带显式 `thinking` 开关，因此节点上的 `thinking.type: enabled` 与 `disabled` 都会被保守地视为与预设不同并列入 `conflicts`。`revision` 在预览时是当前版本，应用后是新版本。

预设只合并 `max_tokens`、`context_window`、`reasoning`、`max_concurrency`、`rpm`、`forced_tool_choice`、`strict_role_alternation` 与 `preserve_reasoning_content`；模型已有显式 `thinking` 开关（例如旧记录里的 `thinking.type: disabled`）时清除该对象，避免它压过预设 effort。目标模型必须与预设的 `protocol` 相同，且 `base_url` 的 scheme/host/port 与预设一致（`https://api.deepseek.com`，路径可不同，例如 `/v1`），否则返回 400 `validation_failed`（字段 `preset`）。预设不改变 `protocol`、`base_url`、`model`、`temperature` 或已存密钥，也不匹配模型名前缀。应用必须显式传 `"dry_run": false` 与当前 `revision`；没有字段需要变化时，即使传 `dry_run: false` 也返回 `applied: false`：不写库、不增加 `revision`、不要求 `confirm_overrides`，响应仍带 `conflicts`。只有存在待写入变更且该节点覆盖值与预设不同时，未传 `"confirm_overrides": true` 才返回 409 `override_conflict`，`details[].field` 为 `overrides.<节点>`；确认后应用但**不删除**已有覆盖，受覆盖的节点仍按覆盖值运行，管理员须在档位页另行清除。`revision` 不匹配返回 409 `stale_revision`；配置模型返回 403 `read_only`；未知或已删除模型 404；未知预设返回 400（字段 `preset`）。成功应用返回 `effective: "new_workflows"`；审计动作 `apply_preset`，只记录预设 ID 与字段名，不记录参数值或密钥。

`POST /api/v1/models:test` 在保存前测试草稿：

- 请求体与创建相同，另可带可选 `id`。`id` 必须是 `user:` 模型：非 `user:` 返回 400（字段 `id`），不存在或已删除返回 404。带 `id` 且省略 `api_key` 时，服务端使用已保存的凭据（编辑时「保持不变」）；显式传入 `api_key` 则优先使用；`id` 只要出现就会校验。仅当 `protocol` 与 `base_url` 的 scheme、host、port 都与已保存模型一致时才复用已保存凭据，否则返回 400（字段 `api_key`），避免把密钥发往其他端点。
- 校验与创建一致：`params.max_tokens` 与 `params.max_concurrency` 不能为负，`max_tokens` 为 0 时仅 OpenAI 协议接受（`anthropic` 返回字段级错误），`max_concurrency` 为 0 表示不创建本地并发信号量；失败返回 400 `validation_failed`，`details` 按字段给出（`display_name`、`protocol`、`base_url`、`model`、`params.<name>`）。例如为负的并发上限：

  ```json
  { "error": { "code": "validation_failed", "message": "invalid model", "request_id": "01J…", "details": [
    { "field": "params.max_concurrency", "message": "max_concurrency must not be negative" }
  ] } }
  ```
- 探测使用与用户模型相同的出站规则，超时 30 秒。出站被拒返回 422 `egress_denied`；上游失败返回 422 `provider_test_failed`，不回传上游响应体。
- 成功返回 `{"ok": true, "model": "...", "latency_ms": N}`。不保存数据、不刷新目录，不写 `llm_calls`，不产生计费记录。
- 仅平台管理员且需 CSRF，否则 403。审计 `platform_audit`，动作 `test_draft`，只记录字段名、是否使用已保存凭据（`stored_credential`）和目标 host（不含路径与查询）。

写操作（创建、整记录修改、参数合并、应用预设、删除）成功后调用运行时刷新，响应体为 `{"id": "…", "effective": "new_workflows"}`；应用预设返回预设响应并带 `effective`。刷新使用与请求解耦且带超时的上下文，客户端在数据库提交后断开不会让目录停留在旧状态；刷新仍失败时写入保持成功（200），响应另带 `catalog_refresh_failed: true`，表示改动已持久化但运行期目录未更新，下一次成功刷新或重启后生效，调用方不应重试写入。审计日志使用 `event=platform_audit`，只记录操作者、目标、动作和字段名。参数合并审计的动作是 `update_params`，应用预设的动作是 `apply_preset`（另记预设 ID），字段名形如 `params.temperature`，不记录参数值或密钥。

授权角色只有 `read` 和 `manage`，普通用户默认没有 grant；平台管理员对全部已登记项目隐式拥有 `manage`，不需要逐项目 grant，也不要求 `access_source=grant`。`manage` 持有者可以读取、写入、删除该项目，同一项目可有多个 `manage` 持有者，任一持有者都可删除；`read` 是只读共享，写操作和删除返回 403。控制台的「项目授权/分配」默认选择 `manage`。`global_read` 对普通用户授予全部项目的只读访问（含之后新登记的项目），但不授予 `manage`；平台管理员不再依赖 `global_read`。`admin projects` 只用于选择授权对象，不返回项目业务数据。停用用户不删除 `users` 行、grant 或 `global_read` 设置；停用期间全局读取失效，重新启用后恢复原设置，但已撤销的会话和 token 不会恢复。撤销凭据不禁用账号，用户仍可通过 OAuth 重新登录。只有平台管理员可以跨用户停用、撤销、管理 grant 或切换 `global_read`；普通用户只能管理自己的 API token。

---

## 5. 健康检查与指标

| 路径 | 说明 |
|---|---|
| `GET /healthz` | 进程存活 |
| `GET /readyz` | 数据库可用、job worker 已启动 |
| `GET /metrics` | Prometheus 指标（可选，默认关闭）：工作流数与耗时、节点失败率、LLM 延迟与 token、队列长度 |

---

## 6. MR 评论命令

在 MR 下发表以 `/review` 开头的评论：

| 命令 | 作用 |
|---|---|
| `/review` | 重新评审（增量），使用 `default` 评审档位 |
| `/review full` | 全量评审 |
| `/review default` | 显式指定 `default`（唯一的评审档位）；其他名称不被接受，命令被忽略 |
| `/review cancel` | 取消正在运行的评审 |
| `/review help` | 回复命令说明 |

权限：发起人在该项目的访问级别必须 **≥ Developer（30）**；否则 worker 回复一条说明并忽略命令，不创建评审任务。机器人自己的评论和命令回复 note 一律忽略，防止循环触发。`/review help` 回复可用命令和档位说明；两类回复都按源 note ID 使用隐藏 marker，重试幂等。受理 run/cancel 时通过入队事务记录源 note eyes；终态由状态 worker 协调为完成/失败标记或清除。help/拒绝不添加表情。

正文首行不是 `/review` 时，注记中 `@<gitlab.bot_usernames 中的用户名>` 会唤醒评审（列表为空则禁用）：匹配不区分大小写、要求完整用户名边界，匹配前剥离围栏代码块、缩进代码、行内代码、autolink、Markdown 链接目标与裸 URL；正文超过 128 KiB 按未提及处理；编辑注记不触发。mention 的权限门槛取 `gitlab.mention_min_access_level`（默认 30，允许 10/15/20/30/40/50），斜杠命令仍固定 30；mention 与自动触发一样受项目 `skip_draft`、标签和目标分支过滤，被排除时线程内回 `filtered` 且不创建评审。回执落在源讨论线程内，按源 note 幂等，格式见 §2 与 [05 流程 · F3](05-flows.md#f3-评论命令与--唤醒)。
