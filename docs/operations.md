# 部署与运维（Docker / SQLite）

本文对应 ARCH14：内嵌控制台的服务镜像、镜像内 `git` 与管理 CLI、许可证文件、SQLite 单实例、非 root 用户和可写数据目录。各版本做过哪些验证见[验证状态](#12-验证状态)。

交付前准备、升级/回退边界与真实验收记录见 [交付就绪与验收记录](delivery-readiness.md)。

> 当前版本与发布状态以 [CHANGELOG](../CHANGELOG.md) 的版本段为准；升级前必须先读对应版本的升级段。从 v1.0.0 升级前读 [从 v1.0.0 升级到 v1.1.0](#从-v100-升级到-v110)；从 v1.1.0 升级再读 [从 v1.1.0 升级到 v1.2.0](#从-v110-升级到-v120)；升级到 v1.4.0 另读[移除成本字段迁移（v1.4.0）](#移除成本字段迁移v140)与[模型全局默认参数迁移（v1.4.0）](#模型全局默认参数迁移v140)。验证状态见[交付就绪与验收记录](delivery-readiness.md)。由 agent 代为部署时，使用 [Agent 部署指南](agent-deployment.md)。

## Compose 快速部署（推荐）

前提：Docker Engine 或 Docker Desktop，以及 Compose v2.20 或更新版本。宿主机无需 Go 或 Node。Docker daemon 所在机器需要能读取仓库配置文件；本示例不是远程 Docker daemon 的文件分发方案。首次构建需要访问基础镜像、Debian 软件源、Go 模块源和 npm registry。

### 准备配置

在仓库根目录执行一次，不覆盖已有 `.env`：

```bash
cp -n .env.example .env
chmod 600 .env
```

设置以下值：

| 变量 | 含义 |
|---|---|
| `GITLAB_URL` | 容器能访问的 GitLab 根地址，例如 `https://gitlab.example.internal`，不是 `/api/v4` 地址 |
| `LLM_PROTOCOL` | `openai-chat`、`openai-responses` 或 `anthropic` |
| `LLM_BASE_URL` | 与协议匹配的模型 API 地址；OpenAI 兼容接口通常包括 `/v1`，Anthropic 使用 API 根地址 |
| `LLM_MODEL` / `LLM_API_KEY` | 供应方实际支持的模型 ID 和访问密钥 |
| `REVIEW_MASTER_KEY` | base64，解码后恰好 32 字节；仅首次生成，必须连同数据备份 |
| `REVIEW_ADMIN_TOKEN` | 至少 32 字节，管理 API 的 Bearer token |
| `TRIBUNAL_SESSION_KEY` | base64，解码后至少 32 字节；独立生成，跨重启保持不变 |
| `TRIBUNAL_PUBLIC_URL` | 用户和 GitLab 可访问的服务地址；生产应为 HTTPS，默认仅供本机使用 |
| `TRIBUNAL_HTTP_PORT` | 宿主机端口，默认 8080；容器始终监听 8080。改变它时检查 `TRIBUNAL_PUBLIC_URL` 是否也需修改 |

首次生成使用[私有密钥生成步骤](agent-deployment.md#2-准备配置)，不要直接在终端打印密钥。旧环境变量名 `CRC_SESSION_KEY`、`CRC_PUBLIC_URL`、`CRC_HTTP_PORT` 仍兼容；新旧同时设置时新名优先。三个旧名只要配置了非空值，都会各记录一次弃用日志；日志只含变量名、不含值。日志表示旧名仍配置，不代表旧值一定生效或一定被忽略：Compose 会把仅设置的 `CRC_HTTP_PORT` 作为 `TRIBUNAL_HTTP_PORT` 的插值回退值，仅用于宿主机端口映射，并把仅设置的 `CRC_SESSION_KEY` 复制给容器的 `TRIBUNAL_SESSION_KEY`。`TRIBUNAL_HTTP_PORT` / `CRC_HTTP_PORT` 只影响宿主机映射，不是应用监听端口。`TRIBUNAL_SESSION_KEY` 未设置或恰好为空字符串时才回退旧名；非空但只含空白是非法值，启动失败，不回退旧名，也不生成临时 key。完整兼容规则见[环境变量](design/06-config.md#5-环境变量)。升级时必须复用原 session key 的同一个值，不要重新生成，否则现有浏览器会话失效。

`.env` 值包含 `$` 或 `#` 时使用单引号。不要把真实密钥写进 YAML、提交到仓库或放进 Docker build args。Compose 从 `.env` 做变量替换，再通过 `environment` 允许列表传入容器，不会把整个 `.env` 挂载或注入。宿主机已导出的同名变量优先于 `.env`；部署前检查是否有旧值，但不要把秘密输出到日志。环境变量仍对 Docker 管理员可见。

`config/server.docker.yaml` 只读挂载到 `/app/config/server.yaml`。它默认只绑定一个名为 `primary` 的 provider，`onboarding` 档位用其初始化仓库上下文，唯一的评审档位 `default` 用同一个 provider 运行全部评审节点（`explore`、`code-review`、`review`、`reasoner`、`validate` 和逐条反证 `verify`）；plan 和 synthesize 是代码节点，不默认启用多模型对抗。需要第二个 provider 时，按[多 Provider 配置](#多-provider-配置)操作；secondary 模板默认保持注释，不影响 primary-only 部署。该示例配置的数据库与工作区分别使用 `/app/data/review.db` 和 `/app/data/workspaces`；实际路径以生效配置和挂载为准。其他参数沿用应用内置默认值。不要移除 `profiles.onboarding.agent.provider` 或 `profiles.default.provider`：前者会导致工作区初始化失败，后者会让 `default` 档位没有 provider 可用而无法评审，即使健康检查和 `--check-config` 通过。

升级到含迁移 `0027`/`0028` 的版本前，同样按第 7 节备份。`0027` 为 `users` 增加全局只读列；`0028` 增加评审档位覆盖与模型引用表，两者都不可逆。模型管理写操作立即对之后启动的评审生效；进行中的评审使用启动时的 client 快照，重启后若被引用的用户模型设置变化，档位哈希随之改变，被中断的工作流恢复时会取消（失败即关闭），恢复日志的 cause 为 `profile_hash_changed`。全局模式只授予读取，项目管理仍需逐项目 `manage`。回退必须恢复升级前快照和匹配的旧镜像，不能只换回旧镜像。

评审通道的输出契约新增可选字段 `unverifiable_gaps`（#670）：评审沙箱结构上无法验证的缺口（需要执行 CI 模拟、访问真实上游或其他环境）只作为「评审沙箱无法验证」告警显示在摘要和控制台中，结论可以是 PASS；工作区内能读到却没读完的缺口仍写入 `evidence_gaps`，结论为评审未完成。该变更没有数据库迁移。只换回不含该字段的旧镜像时，被中断后恢复的工作流若已存有带 `unverifiable_gaps` 的评审通道输出，会在 gather 节点解码失败（失败即关闭），该评审失败、需要重新触发；因此只回退镜像前，先等在途评审全部结束或排空队列，再切换镜像。

升级到含迁移 `0037` 的版本前，同样按第 7 节备份，备份边界与其他迁移相同。`0037` 只追加 `alert_acks` 表（总览告警的按用户已读记录），不修改已有表和数据，没有 down migration。回退到上一版二进制时该表保留但不再被读取，告警恢复为全部显示；需要回到升级前的数据库状态时，仍须恢复升级前快照和匹配的旧镜像。

升级到含迁移 `0035` 的版本前，同样按第 7 节备份。`0035` 为 `projects` 增加 `revision` 列（只追加，不可逆；回退须恢复升级前快照和匹配的旧镜像），存量项目从 1 开始。`PATCH /api/v1/projects/{id}` 可携带读取项目时得到的 `revision`：与当前值不一致时返回 409 `stale_revision` 且不覆盖他人的设置；省略 `revision` 的调用保持旧的直接写入语义，既有 API token 脚本无需修改。`revision` 只在 `profile`、`settings`、`enabled` 写入时递增，token 轮换与 webhook 健康扫描不会改变它，因此不会让正常打开的设置页误报冲突。控制台保存设置时携带 `revision`，收到冲突后提示并重新加载最新设置。

升级到含迁移 `0026` 的版本前，按第 7 节做数据库及 WAL/SHM、工作区、配置、镜像和主密钥的一致性备份。该迁移没有 down migration；回退必须恢复匹配的旧镜像和备份。配置 provider 的名称不能含 `:`；`max_tokens` 不能为负，`anthropic` 仍要求为正数，`openai-chat` / `openai-responses` 允许 0（请求不发送 `max_tokens` / `max_output_tokens`，由上游取默认），使用 `anthropic` 的旧挂载配置仍须手工补充正数 `max_tokens` 并重启。`max_concurrency` 不能为负，0 表示不创建本地并发信号量（不限本地并发），正数仍为信号量容量；`config/server.docker.yaml` 的 provider 默认值仍是 `max_concurrency: 4`，用户模型未填时为 0。新增能力字段均为 `omitempty`，旧 provider identity JSON（评审执行身份）逐字节不变。temperature 须在 0–2，thinking budget 与 context window 不能为负。模型凭据使用原主密钥加密，不支持主密钥轮换；软删除清空当前行的密文，不保证擦除旧 WAL、快照或备份。运行时目录已接入：用户模型无需重启即可被新工作流使用，单条坏记录隔离为 unavailable，不影响其他模型；模型密文解不开时存储层将其标为不可用；已有 MCP 主密钥校验仍可能阻止错误主密钥启动。修改模型会重建 client 和信号量，旧 client 继续服务在途工作流，因此同一模型 ID 的实际并发会短时叠加新旧两份上限。模型管理 API 见 HTTP API 设计文档；控制台的「测试」按钮对未保存的草稿同样可用，并遵循与用户模型相同的出站规则。可在控制台外通过 `GET/PUT/DELETE /api/v1/profiles/default/overrides` 管理默认档位七个节点的模型和请求参数覆盖（参数仅限 `max_tokens`、`temperature`、`reasoning.effort`、`thinking.budget_tokens`、`thinking.type`；`reasoning.effort: none` 仅在生效模型声明 `allow_reasoning_effort_none` 时可用，否则校验失败，字段 `reasoning.effort`）；覆盖只作用于之后启动的工作流。模型解析顺序为节点覆盖、`default` 覆盖、配置中的节点 provider、配置中的档位 provider、派生回退，因此 `default` 覆盖优先于配置文件里各节点自己的 provider，清除覆盖即恢复配置行为。`GET /api/v1/profiles/default` 返回每个节点的生效模型、来源和 `vote_identity`，`vote_identity` 相同的节点在投票中算同一个模型。工作流启动时固定当时的 client 快照，进程内 Refresh 不会改变在途工作流；跨重启恢复仍按当前配置重算执行身份（配置 provider、块绑定、MCP 与 Skill 等），身份不一致会取消并记录 `execution_identity_changed`；用户模型的变化不走执行身份，而是通过档位哈希生效（见下）。档位哈希只包含配置 provider 名称和档位实际引用的用户模型的非密钥设置：新增或修改未被引用的用户模型不影响在途评审，修改被引用模型的设置则使被中断的工作流在恢复时取消（`cause=profile_hash_changed`）；恢复取消的工作流若仍是 MR 当前代次，评审状态会置为「评审已取消」，详情为 `cancelled on recovery: <cause>`（`profile_hash_changed`、`execution_identity_changed`、`config_changed` 等），发布跳过原因同此，GitLab 状态评论随之更新，需重新触发评审；代次已被取代时不改动新代次的状态；评审图校验每次读取当前模型目录，新建或删除模型无需重启。

包含 #164 的版本将 Anthropic 未缓存输入、缓存读取和缓存创建各计入一次输入 token；缓存读写字段是明细，不应再加到总输入上。预算使用该总输入和输出，因此可能比旧版本更早耗尽。已保存的历史用量不会追溯回填；升级后恢复旧工作流时，其已记录节点的缓存用量仍可能少计，导致剩余预算被高估。若当前评审需要准确执行预算，应取消后在升级版本重新触发，并另行统计已产生的用量。等待旧工作流结束不会修正其已少计的用量或预算限制。v1.4.0 起不再计算或展示成本；历史库升级见[移除成本字段迁移](#移除成本字段迁移v140)。

### 构建并启动

```bash
docker compose config --quiet
docker compose build
docker compose run --rm --no-deps review --config /app/config/server.yaml --check-config
docker compose up -d --wait --wait-timeout 120
docker compose ps
docker compose logs --tail=100 review
docker compose exec -T review /app/tribunalctl projects all
```

`config --quiet` 检查 Compose 结构和必填变量，避免普通 `config` 将展开后的秘密打印到终端。包含 #164 的版本在 `--check-config` 和实际启动时，均在准备存储前检查应用配置、主密钥、管理员 token 和 session key 的本地格式；无效 session key 不会先打开或迁移 SQLite。检查不会验证现有数据与主密钥是否匹配，也不验证外部凭据、完整运行时或网络连接。新旧 session key 的优先级不变；均未配置时会生成临时 key，`--check-config` 仍可通过，只有实际启动会输出临时 key 告警。`up --wait` 还会等待镜像中的 `/readyz` 健康检查；就绪只证明数据库与 worker 可用，不证明模型或 GitLab 可用。

默认访问 `http://localhost:8080`。服务只向宿主机 `127.0.0.1` 发布端口；GitLab webhook 和远程浏览器需要第 6 节的 HTTPS 反向代理。容器内 `localhost` 指容器本身，不是宿主机或其他 GitLab 容器。内部 CA 需由部署方配置可信证书，不要关闭 TLS 校验。

### 上下文窗口与压缩

LLM 默认允许私有网络和 loopback 地址，拒绝链路本地、未指定、组播和受限广播地址。拨号时检查实际 IP，配置 `llm.egress.deny_cidrs` 可追加拒绝网段，`llm.egress.allow_cidrs` 可放行默认拒绝的网段；显式拒绝优先。无效 CIDR 阻止启动，修改配置后须重启。被拒绝的 provider 不会导致进程启动失败，但调用会失败；旧配置指向链路本地地址时应迁移地址或谨慎放行。为防止代理绕过校验，LLM 连接忽略 `HTTP_PROXY`、`HTTPS_PROXY` 及其小写形式。依赖这些变量访问模型的部署须在升级前提供可直接连接的模型网关，否则模型调用会失败；此限制不改变其他服务的代理配置。

`providers.<name>.context_window` 可选，填写可用于输入的 token 数：按供应方文档的上下文窗口，减去 `max_tokens` 和思考预算等输出预留（部分网关按「输入 + 最大输出」校验窗口）。不要估大，也不要小于实际需要，否则会过早压缩并要求提交。配置后，agent 节点的估算输入达到该值的 85% 时，会把较早的成功工具输出替换为「已省略」占位，只保留最近 3 轮完整输出；压缩后仍接近上限时，模型会被要求立即提交结果，本轮不再执行其他工具。压缩依赖 provider 返回 token 用量。不填或填 0 时不压缩，请求与之前一致，已有评审的执行身份也不变。反过来，给已有 provider 加上或修改 `context_window` 会改变评审执行身份：重启后恢复扫描会取消未终态的评审，处理方式同[多 Provider 配置](#多-provider-配置)第 4 步，修改前先等进行中的评审结束。该值不能为负，启动时校验。修改挂载的配置文件后需要重启服务生效。

是否发生压缩或提前要求提交，可在 LLM 调用审计的请求元数据中看到：`submit_prompt` 记录原因（`last_turn`、`context`、`deadline`、`budget`），`compacted_tool_results` 记录本次运行累计压缩的工具结果数。onboarding 在工作流 token 预算剩余不足最近最大单轮用量（输入 + 输出）的 4 倍时也会提前要求提交，多出的两倍留给最多两次重提交；该阈值只按已观测用量计算，不受 `providers.<name>.max_tokens` 影响。其他节点的预算耗尽处理不变。

模型返回的工具调用参数或标识不合法时，agent 循环会先恢复，而不是直接以 `unsafe_model_response` 判节点失败。可恢复的类别是 `invalid_json`、`not_object`、`empty_input`、`non_string_field`、`empty_id`、`empty_name`、`duplicate_id`；`unsupported_item`、`malformed_list` 等协议异常不恢复，同批中只要有一个协议异常就不恢复。恢复时整批调用都不执行（同批中的合法调用也不执行），循环丢弃这一批调用和该轮的推理内容，只保留 assistant 文本，再追加一条只含类别名和严格 JSON 转义要求的固定反馈，让模型重新发起调用。恢复分两类轮次，每次 agent 运行各最多两次，两个上限互相独立：

- 提交提示轮（[#269](https://github.com/LeXwDeX/Tribunal/issues/269)，请求元数据的 `submit_prompt` 为 `context`、`deadline` 或 `budget`）：反馈要求重新调用 `submit_result`；恢复轮沿用原提示原因，只执行 `submit_result`。
- 普通轮（[#605](https://github.com/LeXwDeX/Tribunal/issues/605)，请求元数据没有 `submit_prompt`，例如探索和评审过程中的轮次）：反馈要求重发刚才想调用的工具，不限定 `submit_result`；恢复轮仍是普通轮，其他已授权的工具照常可用。普通轮的恢复不会占用提交提示轮的两次。

恢复本身占用一次模型请求，计入 `max_turns` 和用量，不会延长上限。最后一轮不恢复（显式正数 `max_turns` 到达上限的那一轮及其后的 grace turn；默认 `max_turns = 0` 不限制请求数，没有最后一轮）。本类次数用尽后再次出现不合法调用，以及最后一轮、协议异常、非 tool_use 的 stop reason 下的不合法调用，仍以 `unsafe_model_response` 结束运行。

排查时看响应元数据：`invalid_tool_call` 是首个不合法调用（优先于 `rejected_batch`、`unexpected_stop`）的固定类别，`invalid_tool_input_bytes` 是其参数字节数；`invalid_tool_call` 缺省表示没有被拒绝的调用；`invalid_tool_input_bytes` 为 0 或参数无法读取时也会省略；均不含工具名和参数。被恢复的那次调用仍会写一行 `llm_calls` 审计：`error_kind` 为 `unsafe_model_response`，响应元数据带 `invalid_tool_call`。这是记录器对该次响应的预分类，与循环随后是否恢复无关，行为不变，所以这样一行不等于节点失败；恢复后运行继续并成功时，运行本身成功。`unexpected_stop` 表示非 tool_use 的 stop reason 下返回了工具调用。

### 最后一轮强制提交（forced_tool_choice）

`providers.<name>.forced_tool_choice` 可选，取值 `auto`（默认）、`supported`、`unsupported`。agent 节点最后一轮会要求模型调用 `submit_result`：支持强制选择的 provider 会同时收到 `tool_choice=submit_result`，不支持的只收到提示。`auto` 只对未开启 thinking 的 Anthropic 协议强制；OpenAI 兼容协议无法可靠探测，默认不强制。DeepSeek 等 thinking 模式网关会以 400 拒绝强制选择，保持默认即可。若声明了 `supported` 但网关以 HTTP 400 拒绝强制选择（其他 4xx 不回退）、改用提示重发后成功，本进程会记住该 provider，之后只发提示，重启后才会再次尝试；与强制选择无关的 400（重发同样失败）不会被记住。不要在开启 thinking 的 Anthropic provider 上声明 `supported`：强制轮会关闭 thinking，工具循环中途切换 thinking 可能被拒绝。是否强制可在 LLM 调用审计的请求元数据 `forced_tool_choice` 中看到（不记录工具名）。给已有 provider 设置该值会改变评审执行身份，处理方式同[多 Provider 配置](#多-provider-配置)第 4 步。

### 多 Provider 配置

服务启动时加载 provider 配置。`providers.<name>.reasoning.effort` 允许空值、`low`、`medium`、`high`、`xhigh`、`max`；`none` 仅在声明 `allow_reasoning_effort_none: true`（默认 false）时接受，否则配置校验和节点覆盖校验拒绝（字段 `reasoning.effort`）；`anthropic` 不支持 `none`，即使声明该能力也会被配置校验拒绝。`thinking.type` 取 `enabled` 或 `disabled`，空值省略；仅 `openai-chat` 发送 `thinking:{"type":...}`，`anthropic` 的 thinking 仍由 `thinking.budget_tokens > 0` 决定，不发送 `thinking.type`；对非 `openai-chat` 配置 type 会启动告警，档位节点覆盖在生效模型不是 `openai-chat` 时返回 400（字段 `thinking.type`）。`output_config_effort`（bool，默认 false，仅 `anthropic`）为 true 且 `reasoning.effort` 非空时发送 `output_config:{"effort":...}`，不再只依赖 `thinking.budget_tokens`；默认 false 时请求体与旧版一致。`preserve_reasoning_content`（bool，默认 false，仅 `openai-chat`）控制是否提取并回放 `reasoning_content`（见下文协议差异）。`responses_params`（`auto` 默认、`supported`、`unsupported`，仅 `openai-responses`）为 `unsupported` 时同时省略 `store` 与 `include`，用于拒绝 `encrypted_content` 的兼容网关。Anthropic 不发送 `reasoning.effort`（启用 `output_config_effort` 时改为发送 `output_config.effort`），OpenAI 协议不发送 `thinking.budget_tokens`；配置不适用的组合会在启动日志告警，但不阻止启动。调用详情的请求元数据 `wire` 记录实际发送的模型参数，包括 `thinking_type`（实际发送的 thinking 开关）和 `reasoning_content_replayed`（本请求是否回传 `reasoning_content`，不记录正文或摘要）；旧记录没有该字段。响应 usage 的 `cache_miss_tokens` 是 DeepSeek `prompt_cache_miss_tokens` 的明细（omitempty，输入总数仍为 `input_tokens`，不重复计数）。Anthropic 开启 thinking 时不发送 temperature，强制工具选择时关闭 thinking。设置任一新增能力字段（`allow_reasoning_effort_none`、`preserve_reasoning_content`、`output_config_effort`、`responses_params`、`thinking.type`）会改变评审执行身份；重启后恢复扫描会取消未终态的评审，处理方式同[多 Provider 配置](#多-provider-配置)第 4 步。修改配置后需要重启。

`anthropic` 要求 `thinking.budget_tokens < max_tokens`。配置文件中的违例只记录启动告警、不阻止启动；通过模型 API 新建、修改模型或保存模型默认值时（按合并默认值后的生效参数）返回 400，字段为 `params.thinking.budget_tokens`；适配器在发出请求前用同一规则再次拒绝。Anthropic 非流式请求现在显式设置 1 小时请求超时，`max_tokens` 超过约 21333 时请求仍会实际发出（此前 SDK 会在本地拒绝，并被当作可重试的传输错误）；SDK 在本地拒绝的参数错误改按 `bad_request` 处理，不再重试。

首次部署可先完成上一节的[构建与启动](#构建并启动)，确认 primary-only 部署正常。已有部署不要先执行启动或重启命令；重建容器前，先按本节第 4 步核对未完成评审和待发布结果。默认部署只有一个 `primary` provider：`profiles.onboarding.agent.provider` 和 `profiles.default.provider` 都指向它。primary 的名称和变量保持不变，已有部署不需要迁移。

需要第二个模型时，按以下步骤操作。示例只展示格式；`LLM_SECONDARY_MODEL` 和 `LLM_SECONDARY_API_KEY` 的尖括号内容必须替换为真实值，协议和地址按用户实际供应方填写。不要复制真实密钥：

1. 在 `.env` 中设置四个独立变量。它们不由 primary 的 `LLM_*` 推导：

   ```dotenv
   LLM_SECONDARY_PROTOCOL=anthropic
   LLM_SECONDARY_BASE_URL=https://api.anthropic.com
   LLM_SECONDARY_MODEL=<second-model-id>
   LLM_SECONDARY_API_KEY=<set-by-secret-manager>
   ```

   `LLM_SECONDARY_MODEL` 必须非空且不全为空白。`LLM_SECONDARY_BASE_URL` 可留空以使用适配器默认地址；填写时要匹配协议：Anthropic 使用 API 根地址（不带 `/v1`），OpenAI 兼容协议通常包含 `/v1`。`compose.yaml` 的 `environment` 已包含这四个名字，启用 secondary 时不需要额外 override。真实密钥应由用户或受控密钥管理器写入权限为 `600` 的 `.env`，或通过部署环境的密钥注入提供；不要写进 YAML、Compose 文件、命令行参数、聊天、Issue 或日志。示例中的尖括号内容不是可用值。

2. 在 `config/server.docker.yaml` 中取消 `providers.secondary` 整段的注释。保留 `api_key_env: LLM_SECONDARY_API_KEY`；该字段只写变量名。默认模板已包含 `max_concurrency: 4` 和示例值 `max_tokens: 16000`；Anthropic 协议需要 `max_tokens`。无论选择哪个协议，都要按实际模型和供应方允许的输出上限调整该值。

3. 在同一个文件的 `profiles.default` 中引用 secondary。下面只列出相关字段，不要用它替换整个 `profiles`。是否让某些节点使用 secondary 由评审策略决定：

   ```yaml
   profiles:
     onboarding:
       agent:
         provider: primary       # 保留：工作区初始化继续使用 primary
     default:
       provider: primary         # 默认：所有评审节点使用 primary
       # 可选：取消注释，让指定节点使用 secondary；token 用量会随之变化
       # lanes:
       #   review: { provider: secondary }
       challenge:
         provider: secondary     # 逐条反证（verify）使用 secondary
   ```

   可单独指定 provider 的节点是 `explore`、四路评审（`lanes.code_review`、`lanes.review`、`lanes.reasoner`、`lanes.validate`）和逐条反证（`challenge`）；未指定的节点使用 `provider`。`verify` 没有单独字段，它使用 `challenge.provider`。`plan`、`gather`、`adjudicate` 和 `synthesize` 是代码节点，不能配置模型。每个字段只填一个别名；不再有 `propose` 列表、`cross` 和 `plan.mode: agent`。

   挑战者与提出方按 endpoint 和 model 身份归一后相同、或身份无法解析时，该条挑战被标记为同模型，不能证明跨模型独立；不同别名也不保证实际模型独立。详见[配置设计](design/06-config.md#多-provider-与档位引用)。

4. 启动前检查未完成评审和待发布结果。新增 provider（即使没有被任何档位引用）会改变评审执行配置；重启后恢复扫描会对未终态工作流重新检查配置、档位和执行身份，不匹配时会取消而不是续跑。待发布结果由发布时校验决定是否继续，不能假定会自动跳过或一定发布。需要旧评审完成时，先等它结束；否则接受取消，之后重新触发。对待发布结果按当前发布状态核对处理；已发布或失败的评审不会被改写。处理完这些结果前，不要执行第 6 步的重建。

5. 校验 Compose 插值和必填变量。不要使用不带 `--quiet` 的 `docker compose config`，它会把展开后的密钥打印到终端：

   ```bash
   docker compose config --quiet
   ```

   再在容器内校验应用配置：

   ```bash
   docker compose run --rm --no-deps review --config /app/config/server.yaml --check-config
   ```

   `config --quiet` 只检查 Compose 结构、插值和必填变量，不读取 provider/profile 的业务语义。`--check-config` 检查 provider 协议、非空 model、非空地址的格式、`api_key_env` 是否存在、档位引用和主密钥格式；不构建评审图，也不验证密钥是否有效、网络是否可达、模型是否支持工具调用或现有数据库与主密钥是否匹配。两项都通过不等于评审能运行。

6. 重建容器。`restart` 不会更新容器环境变量；若配置文件已在容器内可见（例如只读绑定挂载），重启的应用进程会重新读取该文件。它不能替代 `.env` 或 Compose 层配置变更，使用：

   ```bash
   docker compose up -d --force-recreate --wait --wait-timeout 120
   ```

   `--wait` 只等待 `/readyz`，该检查只证明数据库和 worker 可用，不证明 provider 可访问。

7. 用平台管理员打开控制台「模型与档位」，确认 `primary` 和 `secondary` 都出现在列表中，并核对档位引用。逐个测试会向对应 provider 发送一条最小真实请求，产生费用；执行前先取得用户授权。单个探测最多等待 30 秒，超时按失败处理；启用 thinking 的 Anthropic provider 会按 `thinking.budget_tokens` 提高探测请求的 `max_tokens`，不会因预算不足被上游拒绝而误报不可用。测试成功只证明协议、地址、密钥和模型 ID 基本可用，不证明工具调用、长上下文、推理参数或完整评审兼容。完整评审需要在测试 MR 上另行触发，也会产生费用。

8. 第三个 provider 需要自行写配置，并在 `compose.override.yaml` 中显式透传其变量。Compose 的 `environment` 是显式 allowlist，`.env` 只用于插值，不会自动把新变量注入容器。配置中每引用一个新的 `${...}` 变量，都要在这里逐一列出；只透传 API key 而漏掉协议、地址或模型，会让容器内对应值为空并导致启动失败：

   ```yaml
   services:
     review:
       environment:
         MY_PROVIDER_PROTOCOL: "${MY_PROVIDER_PROTOCOL:?MY_PROVIDER_PROTOCOL is required}"
         MY_PROVIDER_BASE_URL: "${MY_PROVIDER_BASE_URL:?MY_PROVIDER_BASE_URL is required}"
         MY_PROVIDER_MODEL: "${MY_PROVIDER_MODEL:?MY_PROVIDER_MODEL is required}"
         MY_PROVIDER_API_KEY: "${MY_PROVIDER_API_KEY:?MY_PROVIDER_API_KEY is required}"
   ```

   对应配置写成 `protocol: "${MY_PROVIDER_PROTOCOL}"`、`base_url: "${MY_PROVIDER_BASE_URL}"`、`model: "${MY_PROVIDER_MODEL}"`、`api_key_env: MY_PROVIDER_API_KEY`；不要写密钥值。若复用容器中已有的变量（例如 `LLM_*`），则不需要重复透传。新增变量后同样执行 `docker compose config --quiet`，再重建容器。

**回退**：先按第 4 步核对未完成评审和待发布结果，然后检查所有档位中对 secondary 的引用。逐个检查 `profiles.default` 的 `provider`、`explore.provider`、`lanes.*.provider`、`challenge.provider`，以及 `profiles.onboarding.agent.provider`；若配置里还留有旧字段（`propose[].provider`、`reasoner.provider`、`challenge.fallback`），也一并清理。把每个 `secondary` 替换为 `primary`，或删除不再需要的可选字段；保留 `profiles.onboarding.agent.provider`，`profiles.default.provider` 必须保留一个已配置别名。确认没有引用后再重新注释 `providers.secondary`，并从 `.env` 移除四个变量。然后执行 `docker compose config --quiet` 和 `docker compose run --rm --no-deps review --config /app/config/server.yaml --check-config`；两项通过后才执行 `docker compose up -d --force-recreate --wait --wait-timeout 120`。被保留或迁移的 provider 字段引用不存在的 provider 会让启动失败；被忽略的旧字段先被丢弃，不参与校验（仍应清理以免告警）；`config --quiet` 不验证应用配置语义，`--check-config` 不验证评审图、网络或模型兼容性。不要删除数据卷。回退也会改变评审执行配置或档位；未终态工作流在恢复时可能因校验不匹配被取消。待发布结果是否继续以发布校验为准。若 secondary 暂时不可用，可以只把上述所有引用切回 primary 并重建，保留 secondary 的注释配置，供后续恢复。

**OpenAI 兼容网关因角色顺序返回 400**：`openai-chat` provider 的节点失败，且网关错误提示角色必须交替（例如 vLLM 部分聊天模板的「roles must alternate」）时，在该 provider 下设置 `strict_role_alternation: true` 并重启。开启后，最后一轮的提交提示附加在最后一条 tool 消息末尾，不再单独作为 user 消息发送。OpenAI 官方 API 不需要开启；修改会改变评审执行配置，重启前按第 4 步处理未完成评审。说明见 [严格角色交替](design/06-config.md#严格角色交替strict_role_alternation)。

关联说明：[配置设计 · 多 Provider 与档位引用](design/06-config.md#多-provider-与档位引用)；首次部署的完整顺序见 [Agent 部署指南](agent-deployment.md#多-provider-配置)。

#### 三种协议的 reasoning/thinking 差异

- **`openai-chat`（Chat Completions）**
  - 请求字段：`max_tokens`（0 时不发送，由上游取默认）、`temperature`、`reasoning_effort`（effort 非空时；`none` 需 `allow_reasoning_effort_none: true`）、`thinking:{"type":...}`（仅显式配置 `thinking.type` 时发送）。
  - 工具：DeepSeek Chat Completions 只支持 function 类型工具。Tribunal 接受一条响应里的多个 `tool_calls`，但按顺序串行执行。
  - `reasoning_content`：默认丢弃（请求体逐字节不变）；`preserve_reasoning_content: true` 时从响应原始 JSON 的 `choices[0].message.reasoning_content` 提取并存为 assistant 消息的 reasoning part，后续请求回传，尤其带 `tool_calls` 的 assistant 消息。
  - 审计：`wire.thinking_enabled` 反映显式 `thinking.type=enabled`；`wire.thinking_type` 记录实际发送的 `enabled` / `disabled`。
- **`openai-responses`（Responses）**
  - 请求字段：`max_output_tokens`（0 时不发送，由上游取默认）、`temperature`、`reasoning.effort`；不发送 `thinking.type`。
  - `store:false` 与 `include:["reasoning.encrypted_content"]`：`responses_params: auto`（默认）和 `supported` 保持旧请求体；`unsupported` 同时省略两者，用于拒绝 `encrypted_content` 的兼容网关。
  - `parallel_tool_calls` 被上游忽略且并行始终开启；Tribunal 仍按顺序串行执行返回的多个 `tool_calls`。
  - 审计：`wire.thinking_enabled` 反映显式 `reasoning.effort` 非空且不是 `none`。
- **`anthropic`（Messages）**
  - 请求字段：`max_tokens` 必须大于 0；`thinking.budget_tokens > 0` 开启 thinking，开启时不发送 temperature；不发送 `thinking.type`，默认也不发送 `reasoning.effort`。
  - `output_config_effort: true`（默认 false）且 `reasoning.effort` 非空时，发送 `output_config:{"effort":...}`，不再只依赖 `thinking.budget_tokens`（DeepSeek Anthropic 兼容接口忽略 budget_tokens）；`none` 不被支持，配置校验阶段即拒绝（字段 `reasoning.effort`），不会等到请求时才报错。
  - 审计：thinking 开启时 `wire.thinking_type` 为 `enabled`，`wire.thinking_enabled` 由 thinking budget 决定。

DeepSeek thinking + tools 要求后续请求完整回传 `reasoning_content`，否则上游可能返回 HTTP 400。该真实上游行为需用用户凭据验证，本次尚未验证；未开启 `preserve_reasoning_content` 的 provider 保持旧行为。新能力字段均为 `omitempty`，未开启时旧 provider identity JSON 与请求体不变。

### DeepSeek 最大能力预设

[#405](https://github.com/LeXwDeX/Tribunal/issues/405) 增加两个内置预设 `deepseek-v4-pro-max` 与 `deepseek-flash-max`，数值于 2026-11-11 按官方文档核对（[api-docs.deepseek.com/quick_start/pricing](https://api-docs.deepseek.com/quick_start/pricing)；`max_tokens` 的默认值语义见 [Chat Completions 文档](https://api-docs.deepseek.com/api/create-chat-completion)）。官方事实：

- `deepseek-v4-pro` 与 `deepseek-flash`：上下文 1,048,576，最大输出 393,216；`reasoning.effort` 支持 `low`/`high`/`max`，默认 `high`；账号并发上限分别为 500 与 2500；KV 缓存自动。
- Chat Completions 的 `max_tokens` 默认值不是最大输出：非 thinking 8K、thinking 64K、`effort=max` 128K，上限 393,216；省略该字段不会得到最大输出。`reasoning.effort: none` 可关闭 thinking，但必须同时声明 `allow_reasoning_effort_none: true`，否则配置校验和节点覆盖校验都会拒绝（字段 `reasoning.effort`）。
- `deepseek-chat` 与 `deepseek-reasoner` 已退役；旧名 `deepseek-v4-flash` 仍被接受但实际是 V4.1 Flash。

预设值：`protocol=openai-chat`、`base_url=https://api.deepseek.com`；`max_tokens=393216`、`context_window=655360`（1,048,576 上下文减去 393,216 输出预留）、`reasoning.effort=max`、`max_concurrency` 为 500（v4-pro）或 2500（flash）、`rpm=0`、`forced_tool_choice=unsupported`、`strict_role_alternation=false`、`preserve_reasoning_content=true`。预设不包含成本或价格字段。

配置模板 `config/server.example.yaml` 与 `config/server.docker.yaml` 以注释形式给出同一组 DeepSeek provider 值；这些值**只适用于 DeepSeek，不要照抄到其他供应方**，也不是通用 `primary` 默认值。`internal/config/testdata/deepseek-preset.yaml` 用 `Load+Validate` 证明文档值可解析，测试还会检查两个模板包含这些片段。使用 Docker 时，取消注释后还需把 `DEEPSEEK_API_KEY` 加入 Compose 的显式环境变量列表。

**存量用户模型升级**：预设不会在启动时自动套用，也不会按模型名前缀匹配。平台管理员先 `GET /api/v1/model-presets` 查看预设，再对目标 `user:` 模型调用 `POST /api/v1/models/{id}/preset`。目标模型必须与预设 `protocol` 相同且 `base_url` 的 scheme/host/port 与预设一致（`https://api.deepseek.com`，路径可带 `/v1`），否则返回 400 `validation_failed`（字段 `preset`）：

```json
{"preset": "deepseek-flash-max", "dry_run": true}
```

预览返回将变化的字段（`changes`）与覆盖值仍不同于预设的档位节点（`conflicts`）。确认后带当前 `revision` 和 `"dry_run": false` 执行：

```json
{"preset": "deepseek-flash-max", "revision": 5, "dry_run": false}
```

预设只合并 `max_tokens`、`context_window`、`reasoning`、`max_concurrency`、`rpm`、`forced_tool_choice`、`strict_role_alternation`、`preserve_reasoning_content`，并清除旧的显式 `thinking` 开关；不改变端点、模型名、`temperature` 或已存密钥，也不覆盖未涉及的字段。若档位节点覆盖了与预设不同的 `max_tokens`/`reasoning`/`thinking`，未传 `"confirm_overrides": true` 时返回 409 `override_conflict`；确认后应用但不会删除（迁移 `0028` 的）档位覆盖，受覆盖的节点仍按覆盖值运行，需要时在「模型与档位」页手工清除。覆盖值已等于预设值的节点不算冲突，不会要求确认。若所有字段都已是预设值，执行请求返回 `applied: false`：不写库、不增加 `revision`、不要求确认，响应仍返回 `conflicts`；这与“有实际变更且存在不同值覆盖时返回 409”是两条路径。修改模型会改变引用它的档位哈希：重启后未终态评审会以 `profile_hash_changed` 取消，升级前先让在途评审结束。审计只记录预设 ID 与字段名，不记录参数值或密钥。

**已知限制**：

- thinking + tools 必须回传 `reasoning_content`。Tribunal 用 `preserve_reasoning_content: true` 回放；未开启时上游可能返回 HTTP 400。该真实上游行为需用用户凭据验证，本次交付无凭据，真实 DeepSeek thinking+工具循环与 393,216 输出未验证（BLOCKED）。
- 若走 OpenAI Responses 兼容入口，网关拒绝 `reasoning.encrypted_content` 时把 `responses_params` 设为 `unsupported`，届时 `store` 与 `include` 都不会发送；DeepSeek 官方 Chat Completions 不使用该字段。
- 若走 Anthropic 兼容入口，上游忽略 `thinking.budget_tokens`；用 `output_config_effort: true` 把 `reasoning.effort` 作为 `output_config.effort` 发送。`reasoning.effort: none` 不被 Anthropic 协议接受。
- Tribunal 不发送 `parallel_tool_calls` 或提示词缓存参数，缓存由上游自动生效；一条响应中的多个 `tool_calls` 仍按顺序串行执行。

### 浏览器登录与项目注册

OAuth 默认关闭：API 客户端访问 `/auth/login` 得到 503 是预期行为，控制台登录页会隐藏登录按钮并提示缺少配置；Bearer API 和 CLI 仍可使用。启用控制台登录时：

1. 先按固定应用名（生产 `tribunal`，测试环境 `tribunal-dev`）与回调 URI 查重，命中就复用既有应用的 client ID/secret；未命中才在取得用户明确同意后创建，scope 为 `read_user`，回调 URI 为 `<TRIBUNAL_PUBLIC_URL>/auth/callback`。换端口或重建部署只更新既有应用的 Redirect URI，不新建应用。查重、一次性收敛与环境台账见[固定 GitLab 身份](#固定-gitlab-身份每实例一个-bot每环境一个-oauth-应用)。
2. 在 `.env` 设置 `GITLAB_OAUTH_CLIENT_ID`、`GITLAB_OAUTH_CLIENT_SECRET` 和 `GITLAB_ADMIN_USERNAME`。管理员值填写 `id:<GitLab 用户 ID>`，必须先向用户确认实际数字 ID 和授权；GitLab 用户名写法仍兼容但已弃用（见[用户名写法弃用与迁移](#bootstrap_admins-用户名写法弃用与迁移)）；留空不会给任何正常账号平台管理员标签。该标签同时让拥有本地用户 ID 的管理员隐式管理全部已登记项目；静态 bootstrap Bearer 仍只能访问平台管理面，项目授权见下文。
3. 在 `config/server.docker.yaml` 取消 `oauth` 及两个子字段、`bootstrap_admins` 的注释。设置正确的 HTTPS `TRIBUNAL_PUBLIC_URL`，配置反向代理，再执行 `docker compose up -d --force-recreate --wait --wait-timeout 120`。

注册会访问真实 GitLab 并创建后台 onboarding 任务，可能产生模型费用。执行前必须向用户确认目标 GitLab、项目、注册动作和可能费用，并获得明确授权；未授权时不要执行。

模型密钥不是 GitLab 项目 token。在 Bash 当前 shell 中先关闭 xtrace，由用户或安全密钥管理器将项目 token 注入 `GITLAB_PROJECT_TOKEN`，scope 为 `api` 和 `read_repository`。不要将本步骤使用的变量设为 readonly。不要把真实 token 写入命令、终端、日志、聊天或长期运行服务的 `.env`。将 `GITLAB_PROJECT` 设为本次已确认的项目，将 `REGISTRATION_DIR` 设为仓库外、不被同步或备份的现有私有目录的绝对路径；目录及其父路径必须受控，不得有不可信的同 UID 进程。自行确认 ACL 等没有额外授权，命令只核验目录属主和模式位并解析实际路径。以下步骤需要宿主机的 Python 3；确保终端录制和日志不会捕获秘密。token 和打开的响应文件描述符可被宿主 shell 的子进程继承，因此秘密处理完成前只运行可信程序；Docker 管理员仍可访问容器环境：

```bash
set +x
if {
  if ! (builtin unset -v GITLAB_PROJECT_TOKEN && [ "${GITLAB_PROJECT_TOKEN+x}" != x ]) 2>/dev/null; then
    printf '无法确认项目 token 可以清除；已停止，请结束受影响的 shell。\n' >&2
    false
  elif [ "${REGISTRATION_CREATED_FILE+x}" = x ] || [ "${REGISTRATION_CREATED_ID+x}" = x ]; then
    printf '本 shell 已有注册标记；请先安全处理响应，再使用新 shell。\n' >&2
    false
  elif ( : <&9 ) 2>/dev/null; then
    printf '文件描述符 9 已被占用；请使用新 shell。\n' >&2
    false
  elif ! (builtin unset -v REGISTRATION_FILE && [ "${REGISTRATION_FILE+x}" != x ]) 2>/dev/null ||
       ! (builtin unset -v registration_confirm && [ "${registration_confirm+x}" != x ]) 2>/dev/null ||
       ! (builtin unset -v registration_dir && [ "${registration_dir+x}" != x ]) 2>/dev/null ||
       ! (builtin unset -v registration_identity && [ "${registration_identity+x}" != x ]) 2>/dev/null; then
    printf '响应路径或确认变量无法清除；已停止。\n' >&2
    false
  elif ! builtin unset -v PROJECT_ID 2>/dev/null || [ "${PROJECT_ID+x}" = x ]; then
    printf '无法清除项目 ID；已停止。\n' >&2
    false
  elif [ -n "${REGISTRATION_FILE:-}" ]; then
    printf '先安全处理上次的私有响应文件；已停止。\n' >&2
    false
  elif [ -z "${GITLAB_PROJECT_TOKEN:-}" ] || [ -z "${GITLAB_PROJECT:-}" ] ||
     [ -z "${REGISTRATION_DIR:-}" ] || [[ "$REGISTRATION_DIR" != /* ]] || [ ! -d "$REGISTRATION_DIR" ] ||
     ! command -v python3 >/dev/null 2>&1; then
      printf '缺少项目 token、已确认的项目、私有目录绝对路径或 Python 3；已停止。\n' >&2
    false
  else
    export GITLAB_PROJECT_TOKEN
    printf '已获用户授权注册已确认的项目并承担可能费用？输入 yes 继续：' >&2
    if ! IFS= read -r registration_confirm || [ "$registration_confirm" != yes ]; then
      printf '未确认；已停止。\n' >&2
      false
    elif ! registration_dir="$(python3 -I -c 'import os, stat, sys
p = os.path.realpath(sys.argv[1])
s = os.stat(p)
if not os.path.isabs(p) or "\n" in p or not stat.S_ISDIR(s.st_mode) or s.st_uid != os.geteuid() or s.st_mode & 0o077: sys.exit(1)
sys.stdout.write(p)' "$REGISTRATION_DIR" 2>/dev/null)"; then
      printf '无法核验私有目录；已停止。\n' >&2
      false
    elif ! REGISTRATION_FILE="$(umask 077; mktemp "$registration_dir/tribunal-registration.XXXXXXXX" 2>/dev/null)"; then
      printf '无法创建私有响应文件；已停止。\n' >&2
      false
    elif ! { exec 9< "$REGISTRATION_FILE"; } 2>/dev/null; then
      printf '无法保持本次响应文件；已停止并保留路径供安全核对。\n' >&2
      false
    elif ! registration_identity="$(python3 -I -c 'import os, re, stat, sys
p, d = sys.argv[1:]
s = os.lstat(p)
f = os.fstat(9)
if os.path.dirname(p) != d or not re.fullmatch(r"tribunal-registration\.[A-Za-z0-9]{8}", os.path.basename(p)) or not stat.S_ISREG(s.st_mode) or s.st_uid != os.geteuid() or s.st_mode & 0o777 != 0o600 or s.st_nlink != 1 or (s.st_dev, s.st_ino) != (f.st_dev, f.st_ino): sys.exit(1)
sys.stdout.write(str(s.st_dev) + ":" + str(s.st_ino))' "$REGISTRATION_FILE" "$registration_dir" 2>/dev/null)"; then
      exec 9<&-
      printf '无法核验本次响应文件；已停止并保留路径供安全核对。\n' >&2
      false
    elif ! builtin readonly REGISTRATION_CREATED_FILE="$REGISTRATION_FILE" REGISTRATION_CREATED_ID="$registration_identity"; then
      exec 9<&-
      printf '无法记录本次响应文件；已停止并保留路径供安全核对。\n' >&2
      false
    elif ! docker compose exec -T -e GITLAB_PROJECT_TOKEN review /app/tribunalctl projects register \
      --project "$GITLAB_PROJECT" --token-env GITLAB_PROJECT_TOKEN \
      --profile default > "$REGISTRATION_FILE" 2>/dev/null; then
      printf '注册失败或结果不确定；停止并核对状态，不要直接重试。\n' >&2
      false
    elif ! PROJECT_ID="$(python3 -I -c 'import json, sys; value = json.load(sys.stdin)["project"]["id"]; print(value) if type(value) is int and 0 < value <= 9223372036854775807 else sys.exit(1)' < "$REGISTRATION_FILE" 2>/dev/null)"; then
      printf '无法读取项目 ID；保留私有响应并核对注册状态，不要直接重试。\n' >&2
      false
    fi
  fi
}; then
  if builtin unset -v GITLAB_PROJECT_TOKEN 2>/dev/null && [ "${GITLAB_PROJECT_TOKEN+x}" != x ]; then
    printf '%s\n' "$PROJECT_ID"
  else
    printf '无法清除项目 token；注册可能已成功，不要直接重试。请结束受影响的 shell 并安全处理私有响应。\n' >&2
    false
  fi
else
  if ! builtin unset -v GITLAB_PROJECT_TOKEN 2>/dev/null || [ "${GITLAB_PROJECT_TOKEN+x}" = x ]; then
    printf '无法清除项目 token；请结束受影响的 shell 并安全处理私有响应。\n' >&2
  fi
  false
fi
```

命令块先检查 token、响应路径和确认变量能否清除，并清除旧项目 ID；检查失败时不注册。注册后尝试清除当前 shell 的项目 token，只有确认清除后才输出项目 ID；清除失败则返回失败并提示结束受影响的 shell。此时注册可能已经成功，不要直接重试；安全核对项目和 webhook 状态。项目 ID 只证明响应中的 `project.id` 是正整数，不能证明 onboarding 任务已完成。检查和实际清理并非原子操作，信号中断也可能跳过清理。清除当前变量不会清除已继承 token 的子进程或其他副本。命令拒绝相对目录，核验目录属于当前用户且没有组或其他用户权限，并解析符号链接得到绝对路径；`mktemp` 在该目录创建唯一的 0600 文件。命令在当前 shell 保持文件描述符 9 打开，以防文件删除重建后复用 inode；描述符 9 已被占用时不注册。注册响应直接进入该文件，标准输出只显示经过正整数校验的项目 ID；确认提示和不含秘密的错误信息写入标准错误。保持同一个 shell 中的 `REGISTRATION_FILE`、只读的本次文件标记和描述符 9，直到本次文件安全处理完成；每次新的注册使用新 shell。目录及父路径必须始终受控；这些检查不能原子防护不可信同 UID 进程或不受控目录的替换。手动模式中的 `webhook_secret` 只返回一次；不要在终端、日志、聊天或命令行参数中输出它，也不要用 `cat` 查看响应。自动创建是注册命令的默认行为（`--auto-webhook` 默认开启）；需要手工配置时显式传入 `--auto-webhook=false`。两种方式都须使用并清理私有响应文件；项目 token 还需 Maintainer 权限（低于 Maintainer 时，`POST /api/v1/projects/validate` 和 `PUT /api/v1/projects/{id}/token` 的响应 `warnings` 会返回 `webhook_requires_maintainer`；Webhook 操作被 GitLab 以 401/403 拒绝时仍返回 `gitlab_rejected` / 422，`details` 的 `field` 为 `token` 或 `access_level`），`TRIBUNAL_PUBLIC_URL` 必须可由 GitLab 访问。完整权限与 webhook 事件见 [README 注册项目](../README.md#注册项目)。

手动配置时，在已验证 HTTPS 地址的 GitLab 项目 Webhooks 页面填写服务 URL、事件及 Secret token。仅在无录屏、无剪贴板历史或云同步、没有不可信进程的受控本地会话中，才可通过标准输入交给获批准的密钥管理器并自动填入 Secret token，不要将其发送到聊天或日志。例如在满足上述条件的 macOS 本地会话中，下列命令核对本次只读标记、路径和描述符 9，并从描述符读取该字段送入系统剪贴板，不输出到终端；若任何一步失败则停止：

```bash
(
  set +x
  set -o pipefail
  [ -n "${REGISTRATION_FILE:-}" ] && [ "$REGISTRATION_FILE" = "${REGISTRATION_CREATED_FILE:-}" ] &&
  [[ "$(builtin declare -p REGISTRATION_CREATED_FILE 2>/dev/null)" =~ ^declare[[:space:]]+-[^[:space:]]*r ]] &&
  [[ "$(builtin declare -p REGISTRATION_CREATED_ID 2>/dev/null)" =~ ^declare[[:space:]]+-[^[:space:]]*r ]] &&
  command -v pbcopy >/dev/null 2>&1 &&
  python3 -I -c 'import json, os, stat, sys
p, identity = sys.argv[1:]
d = os.stat(os.path.dirname(p))
s = os.lstat(p)
f = os.fstat(9)
if not os.path.isabs(p) or os.path.realpath(p) != p or not stat.S_ISDIR(d.st_mode) or d.st_uid != os.geteuid() or d.st_mode & 0o077 or not stat.S_ISREG(s.st_mode) or s.st_uid != os.geteuid() or s.st_mode & 0o777 != 0o600 or s.st_nlink != 1 or identity != str(s.st_dev) + ":" + str(s.st_ino) or (s.st_dev, s.st_ino) != (f.st_dev, f.st_ino): sys.exit(1)
os.lseek(9, 0, os.SEEK_SET)
with os.fdopen(9) as response: value = json.load(response)["webhook_secret"]
if type(value) is not str or not value: sys.exit(1)
sys.stdout.write(value)' "$REGISTRATION_FILE" "${REGISTRATION_CREATED_ID:-}" 2>/dev/null | pbcopy 2>/dev/null
)
```

立即粘贴到 GitLab 的 Secret token 字段并保存，然后用 `printf '' | pbcopy` 清空剪贴板；失败时也要清空。其他环境使用获批准、可从标准输入接收秘密的密钥管理器，不要使用会记录内容或同步剪贴板的工具。如果无法保证受控渠道，就停止并由有权限的用户安全完成配置。

完成手动配置或自动注册后，在同一个 shell 中删除本次文件并再次清除项目 token（不要使用通配符，不要重新启用 xtrace 直到秘密处理完毕）。命令使用本次注册留下的只读标记，核对绝对路径及文件身份；不能确认时先清除 token 并安全核对路径，不要删除其他文件：

```bash
set +x
if ! builtin unset -v GITLAB_PROJECT_TOKEN 2>/dev/null || [ "${GITLAB_PROJECT_TOKEN+x}" = x ]; then
  printf '无法清除项目 token；请结束受影响的 shell 并安全处理私有响应。\n' >&2
  false
elif ! (builtin unset -v REGISTRATION_FILE && [ "${REGISTRATION_FILE+x}" != x ]) 2>/dev/null; then
  printf '无法清除响应路径；已停止，请安全处理私有响应。\n' >&2
  false
elif [ -z "${REGISTRATION_FILE:-}" ] || [ "$REGISTRATION_FILE" != "${REGISTRATION_CREATED_FILE:-}" ] ||
     ! [[ "$(builtin declare -p REGISTRATION_CREATED_FILE 2>/dev/null)" =~ ^declare[[:space:]]+-[^[:space:]]*r ]] ||
     ! [[ "$(builtin declare -p REGISTRATION_CREATED_ID 2>/dev/null)" =~ ^declare[[:space:]]+-[^[:space:]]*r ]] ||
     ! python3 -I -c 'import os, re, stat, subprocess, sys
p, identity = sys.argv[1:]
parent = os.path.dirname(p)
d = os.stat(parent)
s = os.lstat(p)
f = os.fstat(9)
if not os.path.isabs(p) or os.path.realpath(p) != p or not re.fullmatch(r"tribunal-registration\.[A-Za-z0-9]{8}", os.path.basename(p)) or not stat.S_ISDIR(d.st_mode) or d.st_uid != os.geteuid() or d.st_mode & 0o077 or not stat.S_ISREG(s.st_mode) or s.st_uid != os.geteuid() or s.st_mode & 0o777 != 0o600 or s.st_nlink != 1 or identity != str(s.st_dev) + ":" + str(s.st_ino) or (s.st_dev, s.st_ino) != (f.st_dev, f.st_ino): sys.exit(1)
if subprocess.run(["rm", "--", p], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode: sys.exit(1)
after = os.stat(parent)
f = os.fstat(9)
if os.path.realpath(parent) != parent or (after.st_dev, after.st_ino) != (d.st_dev, d.st_ino) or not stat.S_ISDIR(after.st_mode) or after.st_uid != os.geteuid() or after.st_mode & 0o077 or identity != str(f.st_dev) + ":" + str(f.st_ino) or f.st_nlink != 0: sys.exit(1)
try: os.lstat(p)
except FileNotFoundError: pass
else: sys.exit(1)' "$REGISTRATION_FILE" "${REGISTRATION_CREATED_ID:-}" 2>/dev/null; then
  printf '未能确认本次响应文件已删除；请安全核对路径并处理，不要盲目重试。\n' >&2
  false
else
  if ! builtin unset -v REGISTRATION_FILE 2>/dev/null || [ "${REGISTRATION_FILE+x}" = x ]; then
    printf '已删除文件，但无法清除响应路径；请安全核对。\n' >&2
    false
  else
    exec 9<&-
  fi
fi
```

只有确认 token 已清除、响应路径可清除且路径和文件身份与本次只读标记和打开的描述符一致后才删除；删除后还须确认原目录未改变、描述符所指文件的链接数为 0 且原路径不存在（包括悬空符号链接），才清除 `REGISTRATION_FILE` 并关闭描述符 9。标记未建立、描述符关闭或改变、路径被修改或文件被替换时拒绝删除，保留路径供安全核对。删除失败、删除后核验失败或文件不存在时返回失败并保留原路径和描述符，不要盲目重试。路径缺失时返回失败且不执行删除，应先安全查明路径。只读标记留在当前 shell 中；安全处理完成后，下一次注册使用新 shell。路径预检、删除、事后核验和清除变量并非原子操作，不保护不可信同 UID 进程或不受控目录；若删除后变量清理意外失败，命令返回失败并保留路径，需安全核对文件状态。注册或解析失败时不继续、不直接重试：请求可能已经提交，响应也可能部分写入。保留私有文件，通过受控渠道核对项目和 webhook 状态，再处理该文件；不要覆盖或删除其他文件。如果命令被信号中断，先尝试在当前 shell 清除 token；readonly 或其他原因导致无法确认清除时，结束受影响的 shell，并安全处理保留的私有响应。如果项目已注册但未收到完整的一次性 secret，须经用户授权后使用服务支持的 webhook 重建方式轮换，不能重新注册来取回原 secret。删除文件不保证从 SSD、快照或备份中物理擦除，因此私有目录应使用受控加密临时存储且不被备份或同步；若秘密可能泄露，也应按实际状态重建 webhook 以轮换它。

### 共享 bot 凭据（可选）

实例级共享 bot 让项目可以只用项目地址注册，无需向每个项目分发 token。仅当 `gitlab.bot_token_env` 非空时启用；该配置保存环境变量名，token 值只存在于进程环境，不写入 YAML、数据库、API 响应或日志。共享 bot 只负责评审读写（Reporter 即可）；Webhook 生命周期由可选的 `gitlab.provisioning_token_env` 代办。

1. 用专用 GitLab 账号创建共享 bot PAT，scope 至少 `api` 和 `read_repository`，并在每个要接入的项目上授予 **Reporter**（读代码/MR/diff、发 note 与行内 discussion）。
2. 用另一个（或同一具备权限的）账号创建 provisioning PAT，scope 至少 `api`，并在每个要自动接入的项目上授予 **Maintainer**；它只用于 hook 的 create/update/delete/list/get，不用于评审读写，建议使用较短有效期并纳入到期监控。
3. 在 `config/server.yaml` 或 overlay 设置 `gitlab.bot_token_env: TRIBUNAL_BOT_TOKEN`；需要自动建 Webhook 时再设置 `gitlab.provisioning_token_env: TRIBUNAL_PROVISIONING_TOKEN`。把两个 token 放进权限 0600、已被 gitignore 的 env 文件或密钥管理器，不要把值写入 YAML、仓库、日志或聊天。Compose 已按允许列表传入这两个变量；其他部署方式需自行注入容器环境。两个变量都会加入子进程的拒绝环境变量列表，不会传给 MCP/Skill 子进程。
4. 重启服务。启动日志只包含变量名、不包含值；bot 用户名会自动解析并补充到 `bot_usernames`，只有解析失败时才需要手工写 `gitlab.bot_usernames`。
5. 控制台「设置」与 `GET /api/v1/settings` 的 GitLab 区域显示 `shared_bot_credential_state`：`ok`、`expired`、`insufficient_scope`、`unreachable`，缓存 5 分钟；`provisioning_credential` 布尔表示平台 Webhook 凭据是否已配置，同时显示 `provisioning_credential_state`（同一词表；未配置时为 `not_configured`）与 `provisioning_credential_expires_at`（仅当 GitLab `GetTokenInfo` 返回过期时间时出现，RFC3339），该状态按需探测（仅 `GetTokenInfo`）并同样缓存 5 分钟。注册与「校验连接」会在落库前检查共享凭据的 scope 和有效期、bot 的 Reporter 角色，以及（非平台管理员）登录用户本人的 Reporter 角色；共享模式 + `auto_webhook=true` 还会检查 provisioning 凭据已配置、未过期且带 `api` scope。普通调用方看到的成员失败文案统一，不会暴露项目是否存在或 bot 的权限细节。
6. 共享模式下 commit status 会被强制关闭：Reporter 无权 `create_commit_status`，评审结果仍以 MR 注记和行内 discussion 发布；项目级 token 模式不受影响。
7. 凭据轮换：先在 GitLab 生成新 PAT，更新 env 文件中的值并重启，再撤销旧 PAT。provisioning PAT 到期前，通过控制台或 `GET /api/v1/settings` 的 `provisioning_credential_state` / `provisioning_credential_expires_at` 查看状态与到期时间，按上述顺序生成新 PAT、更新 env 并重启、再撤销旧 PAT。共享凭据被拒绝时按平台级故障处理：评审状态会提示更新 `gitlab.bot_token_env` 指向的凭据并重启；provisioning 凭据被拒绝时 hook 健康会提示更新 `gitlab.provisioning_token_env`。provisioning 凭据过期或被撤销时，共享模式自动建 Webhook 与 hook 健康扫描会失败并按现有 `provisioning_credential` 文案报错，评审读取与注记不受影响（仍用共享 bot）；不新增常驻后台任务，state 只在 settings 被读取时按需刷新。项目级 token 仍优先，不受共享凭据轮换影响。
8. 存量项目切换：`tribunalctl projects rotate-token <项目ID> --shared`（等价于 `PUT /api/v1/projects/{id}/token` 且 `{"token": ""}`；字段必须显式给出）。切换把已存项目 token 换成零长度哨兵，清空 `token_expires_at`、`token_scopes` 与 `webhook_error`；已记录的 hook 与 secret 不变，无需重建 webhook，请求本身不调用 GitLab。`webhook_state` 视 hook 而定：有 managed hook 时置 `pending`，由后台每 30 分钟的健康扫描用 `gitlab.provisioning_token_env` 核对（hook 正常收敛为 `enabled`，异常按 provisioning 凭据文案标红），项目级 token 失效的旧文案随之清除；没有 managed hook 时置 `disabled`，不会停留在待核对。未配置 `gitlab.provisioning_token_env` 时扫描跳过共享项目，hook 健康不再被监控，切换响应的 warnings 会带 `shared_hook_health_unmonitored`。切换**不校验**共享 bot 在当前项目的成员关系和凭据有效性，也不会在 GitLab 撤销旧 PAT：切换前先用空 token 调 `POST /api/v1/projects/validate` 确认 bot 的成员关系、scope 与有效期（切换响应 warnings 固定带 `shared_credential_unverified`）；切换成功后按需在 GitLab 手工撤销或确认旧 PAT。回退：用新项目 token 再轮换一次（`--token-env` 或非空 `token`）即恢复项目级优先；有 hook 的项目保持 `pending` 直到扫描核对，无 hook 的项目保持 `disabled`。未配置共享凭据时空 token 仍返回 `400 access token is required`；重复切换幂等。`webhook_state=enabled` 只表示已记录的 hook 仍存在且未被 GitLab 停用，不代表 hook secret 与本地一致，也不代表最近投递成功。
7. 凭据轮换：先在 GitLab 生成新 PAT，更新 env 文件中的值并重启，再撤销旧 PAT。共享凭据被拒绝时按平台级故障处理：评审状态会提示更新 `gitlab.bot_token_env` 指向的凭据并重启；provisioning 凭据被拒绝时 hook 健康会提示更新 `gitlab.provisioning_token_env`。项目级 token 仍优先，不受共享凭据轮换影响。
8. 存量项目切换：`tribunalctl projects rotate-token <项目ID> --shared`（等价于 `PUT /api/v1/projects/{id}/token` 且 `{"token": ""}`；字段必须显式给出）。切换把已存项目 token 换成零长度哨兵，清空 `token_expires_at`、`token_scopes` 与 `webhook_error`；已记录的 hook 与 secret 不变，无需重建 webhook，请求本身不调用 GitLab。`webhook_state` 视 hook 而定：有 managed hook 时置 `pending`，由后台每 30 分钟的健康扫描用 `gitlab.provisioning_token_env` 核对（hook 正常收敛为 `enabled`，异常按 provisioning 凭据文案标红），项目级 token 失效的旧文案随之清除；没有 managed hook 时置 `disabled`，不会停留在待核对。未配置 `gitlab.provisioning_token_env` 时扫描跳过共享项目，有 managed hook 的项目 hook 健康不再被监控，切换响应的 warnings 会带 `shared_hook_health_unmonitored`；hook-less 项目没有可监控的 hook，只返回 `shared_credential_unverified`。切换**不校验**共享 bot 在当前项目的成员关系和凭据有效性，也不会在 GitLab 撤销旧 PAT：切换前先用空 token 调 `POST /api/v1/projects/validate` 确认 bot 的成员关系、scope 与有效期（切换响应 warnings 固定带 `shared_credential_unverified`）；切换成功后按需在 GitLab 手工撤销或确认旧 PAT。回退：用新项目 token 再轮换一次（`--token-env` 或非空 `token`）即恢复项目级优先；有 hook 的项目保持 `pending` 直到扫描核对，无 hook 的项目保持 `disabled`。未配置共享凭据时空 token 仍返回 `400 access token is required`；重复切换幂等。`webhook_state=enabled` 只表示已记录的 hook 仍存在且未被 GitLab 停用，不代表 hook secret 与本地一致，也不代表最近投递成功。

CLI 在共享模式下可以省略 `--token-env`：`tribunalctl projects register --project <项目>`。CLI 会先读取 `/api/v1/me` 的 `shared_bot_credential` 能力位确认实例已启用；未启用时仍要求 `--token-env`，显式传入时项目级 token 仍优先。自动建 hook 仍受服务端 provisioning 凭据约束。

### 注册与校验限流及共享预检缓存

`POST /api/v1/projects`（注册）与 `POST /api/v1/projects/validate`（校验）按已认证用户限流，两个端点各自独立计桶，默认每用户每分钟 10 / 30 次；静态 bootstrap Bearer（用户 ID 0）使用独立桶。认证先于限流，未认证请求仍返回 401 且不消耗配额，浏览器会话仍需 CSRF。超限返回 429 `rate_limited` 并带 `Retry-After`（固定窗口剩余秒数，1–60）。

```yaml
limits:
  register_per_minute: 10
  validate_per_minute: 30
  precheck_cache_ttl: 45s
  stream_max_concurrent: 64
  stream_max_per_user: 4
```

- **调优**：受信自测或 CI 可调高 `register_per_minute` / `validate_per_minute`；面向不可信用户开放注册与校验时调低。常见默认值为 10 / 30。
- **SSE 并发**：`stream_max_concurrent` / `stream_max_per_user` 限制同时打开的评审事件流，默认 64 / 4；为 0 或未设置时使用同一默认值，负数在启动校验时被拒绝。每个连接的空闲轮询只读一行工作流状态，节点、发现与发布数据仅在其变更后重新读取，鉴权结论最多复用 10 秒（经 API 的吊销与 token 续期会立即失效）。超限在建立连接前返回 429 `stream_limit_exceeded`；浏览器页面通常只保持一条流，因此调低每用户上限主要影响多标签页或脚本客户端。
- **TTL 取舍**：调大 `precheck_cache_ttl` 可减少 GitLab 调用，但会延长权限撤销、token 轮换和项目状态变化的可见延迟：注册决策（成员资格与 provisioning 有效性）最迟在 TTL 后生效；一次校验可能复用接近 TTL 的分项缓存（共享 bot 成员、注册人成员、共享 token info），并把完整校验结果再缓存一个 TTL，因此校验响应中的成员/凭据事实最多可能滞后约 2×TTL。建议 30–60s，0 关闭缓存。仅共享凭据模式缓存，项目级 token 校验从不缓存。
- **固定窗口语义**：窗口边界附近最多可能出现约 2× 限额的突发；计数器是进程内内存，服务重启清零，多实例部署不共享配额。
- **缓存内容与失效**：缓存键由项目、用户与凭据 SHA-256 指纹组合而成，分别保存共享 bot 身份与项目 access、注册人 Reporter 成员关系（仅成功）和完整的共享模式校验结果；provisioning 凭据有效性与共享 token info 按凭据指纹全局缓存。TTL 内相同校验不产生 GitLab 调用。注册、切换共享凭据、轮换 token、启停（`PATCH enabled`）和删除项目会清理该项目的成员与校验缓存，全局 provisioning 与共享 token info 缓存不随单项目写操作清除；失败或拒绝的预检不缓存，每次重新探测。
- **统一拒绝的最短耗时**：非平台管理员在注册或只读校验中收到的统一拒绝会补齐到固定最短耗时（默认 2 秒，从请求进入服务层起算，请求取消时提前结束），用来抹平「项目对共享 bot 不可见」与「项目可见但注册人非成员」以及缓存命中造成的耗时差。这个下限是代码常量，没有配置项，只能改源码调整；补时只补不截，所以上游 GitLab 往返很慢、可见项目的拒绝本身超过下限时，耗时差仍可能显现（已接受的残余）。管理员、成功结果以及超时、取消、401 不补时。
- **日志与凭据**：限流日志只记录 `endpoint`、`user_id`、`retry_after_s`；缓存键只含凭据指纹，日志和响应不含凭据值。

### Webhook 失败与恢复

包含 #164 的版本在请求体读取返回超时错误时回复 `503 {"ignored":"request_timeout","request_id":...}`，未读取完整的请求不会进入投递去重或入队；连接中断时 GitLab 未必收到响应。存储或入队失败仍返回 `503`，超大请求体和其他非超时读取错误仍返回 `200`。连续的 4xx/5xx 或连接失败可能使 GitLab 临时或永久停用 hook；触发条件、限制和功能开关随 GitLab 版本与实例配置而异，按该实例的 [GitLab webhook 文档](https://docs.gitlab.com/user/project/integrations/webhooks/#auto-disabled-webhooks)核对，不要依赖固定次数。

认证失败的投递现在会写入投递记录（`outcome=rejected`、`reason=invalid_secret`），使用与真实投递不同的去重 UUID，不会冒充 GitLab 的重发。错误 secret 的记录按「项目 + 分钟桶」去重：同一项目同一分钟内的后续请求命中既有行并忽略，洪泛每分钟至多新增一行；记录中的事件名只保留 `Merge Request Hook`、`Note Hook`、`Push Hook`，未识别的 `X-Gitlab-Event` 记为 `other`。启动追赶扫描会核对每个已登记 hook 是否仍存在、是否被 GitLab 停用（`alert_status=disabled/temporarily_disabled`）并回写项目健康：缺失/停用/项目 token 被拒绝时项目在控制台标红；本功能写入的停用或缺失状态在 hook 恢复后自动清除。启用或重建 webhook 时，服务在更新已记录 hook 后重新读取其 `alert_status`：若仍为 `disabled`/`temporarily_disabled`，不写 `enabled`，而是立即写 `failed` 和同一条停用文案（`POST /api/v1/projects/{id}/webhook` 与 `/webhook/rebuild` 仍返回 200，但响应 `state=failed` 并带 `last_error`）；重新读取失败时保留更新前读到的停用观测，hook 恢复后由同一健康扫描清除。除启动检查外，服务每 30 分钟对所有已启用且记录了 `hook_id` 的项目后台核对一次；单个项目失败只记 WARN 并保留原状态，不中断整轮。恢复后只清除本功能写入的固定失败文案（停用、缺失、项目 token 被拒绝、provisioning 凭据被拒绝），其他来源的失败状态保持不动。评审运行中因 token 被拒绝而标红、以及后续恢复时的健康写回，同样按读取时的 `webhook_state`/`webhook_error` 做 compare-and-set：期间发生凭据切换或较新的健康观测时本次写入被丢弃，控制台保留较新状态，且丢弃不记错误日志。`GET /api/v1/webhook-deliveries` 按项目与 MR 聚合保留期内的投递，返回入队/忽略/拒绝计数、忽略原因、最后投递时间和 `rejected/invalid_secret` 数量；控制台「系统 → Webhook 投递」只读展示，按调用者项目访问权限过滤。该接口不返回请求正文、header 或 secret，未认证投递也不会改变项目健康。投递记录随 `storage.delivery_retention`（默认 14 天）清理。

运维应监控 GitLab 的 hook 状态及失败投递，先排除 Tribunal、网络或反向代理的故障，再检查 GitLab 的「Recent events」。在记录仍可用且版本支持时，有权限的人员可用「Resend Request」手动重发；若重发保留原有效 `X-Gitlab-Event-UUID`，此前没有去重记录，且认证和事件过滤均通过，则可再次入队。不要假定所有 GitLab 版本的重发都保留该字段。Recent events 有保留和重发条件限制，无法保证每次失败都可重发，也不代表 GitLab 一定自动重试。对不可重发或未投递的事件，核对 GitLab 与评审状态后按权限采取人工补救；hook 若仍停用，依该 GitLab 版本检查是否需要手动恢复。请求详情可能含 secret 和请求体，不要复制到日志或聊天。操作说明见 [GitLab 请求历史](https://docs.gitlab.com/user/project/integrations/webhooks/#inspect-request-and-response-details)。

### 启动追赶扫描

GitLab 对失败的 webhook 不保证重试，容器停机期间送达的 MR 事件会丢失。启动恢复（含取消、续跑和待发布重试）完成后，服务对每个已启用、token 可解密的项目做一次追赶扫描：按最近更新顺序列出打开的 MR，若某个 MR 的当前 head 在本库中没有评审控制记录，就经与 webhook 相同的过滤规则（Draft、标签、目标分支、仓库配置）入队一次评审，触发方式为 `catch_up`（控制台「启动补评」）。

- 不会重复入队：该 head 已有控制记录（已评审、排队或运行中、入队后被过滤、被 `/review cancel` 取消）时跳过；每个（项目、MR、head）的投递 UUID 固定，重启多次也至多补评一次。关闭、合并和被过滤的 MR 遵守现有规则，不入队。
- 有界且保守：只考虑最近 `gitlab.catch_up.max_age`（默认 24h）内有更新的 MR，按更新时间从新到旧分页，遇到窗口外的 MR 即停止；`max_per_project`（默认 10）和 `max_total`（默认 20）限制入队的评审数，已评审的 MR 不占用额度；每个项目最多检查 100 个最近更新的 MR，以此限制 GitLab 请求量。扫描整体最长 2 分钟，连续 3 个项目列出 MR 失败即停止。项目的锁只在判定和入队时持有，列出 MR 的网络请求期间不持锁；入队与评审控制记录的比较在同一事务内完成，列出之后到达的 webhook（更新的 head）不会被扫描覆盖。每入队一个 MR 输出 INFO `catch-up enqueued review`（`project_id`、`mr_iid`、`head` 短 SHA）。GitLab 请求走现有并发上限，一个项目失败只跳过该项目。`gitlab.catch_up.enabled: false` 关闭扫描。该配置只在启动时读取，修改后需重启。
- 日志：完成时输出 INFO `catch-up scan finished`（`projects`、`mrs_checked`、`enqueued`）；单个项目失败输出 WARN，只含项目号和错误类别。
- 工作区刷新：某次扫描至少入队一个评审时，会同时为该项目入队一个 `workspace.refresh`（投递事件 `Catch Up Refresh`，按项目+head 去重），让共享 base 与上下文跟上；评审自身在开始前也会 fetch MR `start_sha` 对应的 base。
- 升级后首次启动：旧版本登记的项目里，窗口内仍打开、当前 head 没有评审记录的 MR（例如项目登记之后才更新、此前从未评审的 MR）会各入队一次，按默认上限最多 20 次评审，会产生相应的模型用量。若不希望首次升级触发评审，先在配置中设置 `gitlab.catch_up.enabled: false` 再启动，确认后按需改回（修改需重启）。
- 增量范围：`catch_up` 评审与 `mr_update` 相同，已有上次发布的 head 时只评审其后变更的文件，否则为完整评审。评审范围以结构化字段保存（dossier 的 `incremental` 与 `SynthesisResult.scope`），评论在结论后输出「评审范围」段并披露上次/本次 head 与覆盖文件数；没有 `path` 的 finding 保留为「无法定位」并参与 verdict，评审范围外出现的 P0/P1 会产生未解决信号而不是被静默丢弃。
- diff 采集：GitLab diff 版本不是 `collected`、`real_size` 带 `+`、或报告总数多于实际返回的 diff 条数时，未送达的文件计入覆盖缺口，评审不能得到干净 PASS；diff 列表为空但报告仍有变更文件时任务可重试，不会当成空 MR。单个 `too_large`/`collapsed` 文件先按上限（单文件 512 KiB、单次评审 2 MiB、最多 20 个）通过 repository files/raw API 拉取 base/head 正文参与评审；取不到、二进制或超限时降级为「该文件未审」的告警，不单独把整单判为 INCOMPLETE。
- generated 文件不进入评审：混合 MR 在评审提示中列出被跳过的路径和数量；全部变更文件都是 generated 时发布「无需评审」摘要。项目设置 `max_files` 上限为 200；计划按文件数和 token 双重分包，不会再因单包超过 200 个文件而失败。
- 局限：停机期间被关闭后重新打开、head 未变的 MR 不会被补评（它与被 `/review cancel` 取消的 MR 无法区分）；只补评当前 head；超出窗口或上限的较旧 MR 需手动 `/review`。扫描不补发停机期间错过的 close/merge 取消事件。

**恢复取消的原因对应**：恢复取消的工作流有两个原因字段。事件中的取消原因（engine reason）是粗粒度类别，多数情形为 `superseded`，`profile_hash_changed` 与 `execution_identity_changed` 使用自己的名称；发布跳过原因（API 的 `publication_error`）和评审状态详情为 `cancelled on recovery: <cause>`，`<cause>` 是真实原因，与启动日志 `recovery cancelling workflow` 的 `cause` 字段一致（如 `mr_inputs_unavailable`、`diff_version_changed`、`config_changed`）。因此 `superseded` 与 `cancelled on recovery: mr_inputs_unavailable` 描述同一次取消，排查以后者为准。

### 项目删除后的残留核对

项目删除先安全检查本地目标、关闭项目 MCP 会话，再删除数据库登记和本地文件。数据库操作返回错误时，文件清理不会开始；该错误不证明数据库一定回滚。数据库提交后若文件清理失败，接口返回错误并说明登记已删除但本地清理未完成。GitLab webhook 删除是有界的尽力操作，不与数据库和文件系统原子提交。

服务提供只读检查和显式清理：

```bash
tribunalctl projects residues
tribunalctl projects residues clean --yes
```

检查命令列出可归属到未登记项目的 `<workspace>/<项目ID>` 和 `skills/project-<项目ID>`，不修改文件。只有存在项目 ID 匹配的受管标记 `.tribunal-managed` 的项目目录才标记 `removable`；标记由工作区管理器在首次创建项目根时写入；onboarding/刷新与评审准备会在 Git 镜像创建项目目录之前先由工作区管理器创建根并写入标记，因此新登记项目从第一次使用起即可归属。升级前已存在、没有标记的旧目录不会因普通访问自动获得标记，仍按未知归属保留。需要清理旧目录时，先人工确认归属，再手工创建内容为 `tribunal-workspace-v1 <项目ID>` 的普通文件。`skills/project-<id>` 容器、符号链接、非规范名称和无法归属的条目只报告、不删除。清理命令必须带 `--yes`，服务端还要求 `confirm: true`。`failed` 只含脱敏错误类别。清理前后仍应按本节完成备份和归属确认。

遇到删除错误或结果不确定时，不要直接重试登记或删除，也不要让服务自动接管残留。先停止服务，按实际配置确认数据库和 `workspace.root` 的位置、挂载与项目 ID，并做一致性备份。核对数据库中的登记状态、GitLab webhook 状态，以及该项目的工作区和 `skills/project-<项目ID>` 目标；空目录、普通文件和符号链接也可能阻止重新登记。由有权人员确认每个残留的归属和内容，再按组织的受控流程处理；不能确认归属时保留并升级处理。不要批量或盲目删除路径。确认相关目标均已安全处理后，才重新启动并按需重新登记。

状态、反应、候选评审和发布任务在项目锁内复核原任务或工作流；删除后同 ID 的新登记不会继承这些旧任务。锁保护只适用于共享同一工作区管理器的单个受管运行时，也不保证其他进程、宿主机上的外部修改或后台 MCP 进程遵守相同锁。

### 状态评论恢复

状态评论的待处理目标与已成功应用的目标共用按项目和 MR 的循环扫描。状态 worker 与 publisher 维护同一条 MR note：状态注记先以 Markdown 表格显示生命周期（阶段、状态、代次、提交、预计、详情），工作流结算后同一 note 在表格后追加评审报告；两者都按 `<!-- gitlab-ce-review:summary` 标记查找，结果写入 `review_status.final_body`。`final_body_ready = 0` 的历史行是例外：状态 worker 继续使用旧状态评论标记 `<!-- gitlab-ce-review:status` 原地更新旧状态评论，不查找也不接管 summary 评论；publisher 写入正文后该行置为 1，转入同一条 summary note 的合并模式，并在之后的收敛写入中清理本 bot 的旧状态评论。调度器每 5 分钟触发一次，每个项目每次最多选取 100 条；这不是每 5 分钟完成全量核对。从头扫描且集合稳定时，150 条需要两次触发才能扫完；触发、排队、GitLab 访问或失败重试还可能增加耗时，不提供完成时限。服务重启后从头扫描。表情补排、过期 eyes、未完成状态及排队取消也分别按项目分页扫描；活跃或失败的行不会阻塞后续行。某行入队失败时，扫描仍前进，等回绕后再尝试该行；候选集合最终稳定、扫描持续推进且服务持续运行，才有回绕机会。状态核对任务读取当前目标并更新评论，不重新运行模型。control 缺失、同代次 head 变化或当前代次被取消时写入终态（`stale` / `cancelled`），不再永久停留在「运行中」；已有更新代次时跳过，由新代次自己写。

同一对账在项目循环之外扫描待发布工作流：completed/failed 且 `publication_state=pending` 的条目按 dossier 的 `updated_at` 退避重试，同一工作流两次自动尝试至少间隔 15 分钟；讨论结果未知（`publication_error` 为 `discussion outcome unknown`）不进入该扫描，仍按 7 天有界窗口结算；永久失败（`failed`）不自动重试，需要手动 republish。扫描取得发布锁后会重读 dossier：状态已不是 `pending`（例如正常 job 刚完成发布）时跳过，不重复发布，也不把评审状态改回「发布中」；发布失败只会在仍是 `pending` 时记录重试原因，不会把 `published` 回退。恢复续跑和周期发布重试沿用同一代次的 attempt 序号（已有终态则使用下一个 attempt），此前重试耗尽写入的「失败」状态与注记会在恢复运行成功后按实际结论改写，恢复路径的「仓库配置无效」取消同样推进 attempt，不会因终态栅栏被丢弃。

终止错误（如 401、403、404、422）会停止该版本的自动重试，即使该版本曾经成功发布也是如此；在同一版本保持不变期间，旧请求迟到造成的远端覆盖也不会自动修复。这样可避免对同一版本无限快速重试。其他生命周期事件可以生成新版本：例如超过两小时的 running 或 publishing 状态，恢复流程可根据已完成工作流写入终态，并再次尝试状态发送；这不是重试原版本，也不重新调用模型。若没有新的状态版本，权限或资源恢复后仅等待不会恢复核对；有权限的用户可以重新触发评审，生成新代次。重新评审会调用模型。项目禁用时不能发送，恢复启用后才可继续。

同一服务内同一 MR 的所有远端注记写入（publisher 的 summary、行内讨论与 commit status，状态 worker，命令回复，以及令牌失效或仓库配置无效时的回落注记）与 generation bump 路径共享同一把进程内 per-MR 锁：除 webhook ingress 在 DB 事务内推进代次外，手动触发与取消、`/review` 命令、候选激活和启动 catch-up 都持该锁。需要代次栅栏的写入方（publisher、状态 worker、回落注记）在锁内复核 generation/head，过期代次不写；命令回复按源 note 幂等更新、不做代次栅栏，但同样持锁以避免与发布或状态写入交错。webhook ingress 只做投递记录、代次推进和 DB 入队，不持该锁，以守住 900ms 处理预算；同 MR 远端注记的全序由「写入方持锁 + 需要栅栏的写入在锁内复核代次」保证，而不是让 ingress 等待远端写入。锁序固定为生命周期锁 → 工作区内容锁 → per-MR 锁 → workflow 锁，不反向获取、不重入。GitLab 的更新没有条件写入：超时、取消、租约过期或进程退出不能撤回已经发出的请求，旧状态可能在新状态之后短暂出现。只有在旧请求最终停止、服务持续运行、任务能公平执行且 GitLab 读写最终成功并可见时，周期复核才会恢复当前状态；它不提供固定恢复时限。请求和评论列表并非原子操作，重复创建可能留下多个同 bot 标记；系统只更新列表中选中的一个，不保证升级前遗留的独立 summary note 或其他重复 summary 评论收敛。`final_body_ready = 1` 的行会删除本 bot 的旧 `<!-- gitlab-ce-review:status` 注记（只匹配当前 token 身份和旧标记前缀，外部作者与合并注记不会命中）；升级前遗留的独立 summary note 仍不删除。遇到重复 summary 标记时由有权人员人工核对。真实 GitLab 取消后的远端时序尚未验证。

评审评论（状态/结果同一条 note）创建的响应丢失后，重试前会回读本 bot 的摘要标记（`final_body_ready = 0` 的历史行回读旧状态标记）；身份或回读不可用时停止创建，稍后可重试发布。`final_body_ready = 1` 的行，状态/结果评论与摘要不再分开维护：publisher 先写 `final_body`，再按同一 `reviewStatusBody` 更新 note；publisher 的 note 写入失败按发布失败路径重试，状态作业自身的失败随后由 `review.status` 作业对账重试。包含 #164 的版本在已绑定评论更新返回 404 时也会回读：旧评论不在列表中时，复用本 bot 的其他摘要标记，找不到才新建并更新绑定；旧评论仍可见时保留错误，不新建。统一路径（存在评审 control 行）不使用已存绑定：每次按当前 token 身份与 `<!-- gitlab-ce-review:summary` 标记查找，找到后写回绑定；切换项目/共享凭据或更换 GitLab 用户后，新身份不会编辑旧身份的注记（GitLab 只允许作者编辑，返回 403），找不到自身标记时新建注记并重绑，发布不再停在 pending，但旧身份的 summary 注记会残留在 MR 中，需要人工核对；兼容路径（没有 control 行）仍按绑定更新并在 404 时回读标记。写入前复核已存代次及非空 head，且写入方在共享 per-MR 锁内完成复核，但检查与在途请求仍不是原子操作。publisher 写 `final_body` 使用本次发布自己的 generation/head（来自 workflow dossier），期间有新评审激活时 store 以 `ErrSuperseded` 拒绝，过期正文不会进入新代次。所有取消入口（webhook merge/close、`/review cancel` 命令、手工取消 API）都会推进 generation 并写入取消状态，但保留已发布的 `final_body` 与 `final_body_ready`；状态 worker 与 publisher 据此渲染取消/失败阶段头部加原评审正文，不丢失已发布结论与 finding 列表。新评审导致的 generation 前进仍会清空正文，等待新发布重写。回读与创建不是原子操作，不同工作流并发或 GitLab 列表延迟仍可能导致重复评论。系统不会自动删除升级前遗留的独立 summary note 或重复的 summary 评论；发布与状态更新仍只按 summary 标记选中并更新其中一条，其余可能残留。与早期版本不同，`final_body_ready = 1` 的行在每次收敛写入时都会删除本 bot 的旧 `<!-- gitlab-ce-review:status` 注记（只匹配当前 token 身份和旧标记前缀，外部作者的注记与合并注记不会命中），正文相同与拒绝回退的早退路径也会清理，因此重启后不会残留；`final_body_ready = 0` 的历史行仍继续更新旧注记，尚未收敛。需要人工核对残留的 summary 评论。

### @ 唤醒与线程回执

MR 讨论里的 `@<bot>` 可唤醒重审，回执写在被 @ 的原讨论线程内。触发与权限语义见 [HTTP API · Webhook](design/03-http-api.md#2-webhook) 和 [05 流程 · F3](design/05-flows.md#f3-评论命令与--唤醒)，本节只列运维配置与核查。

- **配置**：在 `gitlab.bot_usernames` 写入可被 @ 的 bot 用户名（通常 `tribunal`），该列表同时作为自触发过滤名单；元素去掉首尾空白，纯空白项启动校验失败，空列表禁用 @ 唤醒。共享模式启动时会解析共享 bot 用户名并追加。`gitlab.mention_min_access_level` 默认 30，可按协作规范设为 10/15/20/30/40/50；它只影响 @ 唤醒，`/review` 斜杠命令仍固定要求 30。运行期不热加载，修改后需重启。
- **触发**：正文首行不是 `/review` 时才检查 @；匹配不区分大小写并要求完整用户名边界；围栏代码块、缩进代码、行内代码、autolink、Markdown 链接目标和裸 URL 中的 `@` 不算提及；正文超过 128 KiB 按未提及处理；编辑已有注记（`action != create`）不触发。mention 按全量范围评审，只有 `mr_update` 与 `catch_up` 使用增量范围。
- **谁可以触发**：人工账号按 `mention_min_access_level` 判定；第三方 agent bot（`user.bot=true` 且用户名不在 `bot_usernames` 中）也可以唤醒。`bot_usernames` 中的账号，以及本服务自己写的 command-reply、summary、legacy status、finding 标记注记不会触发；worker 还会用当前 token 的 `CurrentUser` 与作者比对兜底，防止共享账号自循环。
- **被拒绝或被过滤**：权限不足时线程内回 `kind=denied`；命中项目 `skip_draft`、标签或目标分支过滤时回 `kind=filtered`，两者都不创建评审。mention 的 worker 侧过滤只读项目设置；仓库 `.gitlab-review.yml` 的最终过滤发生在 `review.run`，因此可能出现 accepted 回执后评审仍以 stale 结束，排查时以评审状态为准。
- **线程回执**：回执包含 ack、head 短 SHA、代次（大于 0 时）和唯一状态注记的 permalink，不复制状态表格，也不新增完成注记；finding 仍走行内 discussion。同一源 note 按隐藏 marker + bot 作者幂等更新；重复 @ 不重写已有 accepted 回执的「代次」行。显式 `discussion_id` 不在讨论列表时先按 marker 反查；向已删除线程追加返回 404 时回落顶层回执，其他错误按任务重试。
- **核查入口**：webhook 投递聚合的 ignored 原因可区分 `not_review_command`（未命中 @，或 `bot_usernames` 为空）与 `bot_note` / `service_note`（自触发过滤）。评审列表的 `trigger=mention` 表示由 @ 唤醒，`trigger=command` 表示斜杠命令。找不到线程回执时，先确认 Note Hook 是否携带 `discussion_id`，再检查 bot 是否仍能在该线程发注记。
- **配额**：每条 mention 最多产生一条线程回执，另有状态注记的正常收敛写入；共享 bot 的 Notes API 配额为 300 次/分钟/用户且跨项目共享，批量 @ 会与其他项目争用配额，见[固定 GitLab 身份](#固定-gitlab-身份每实例一个-bot每环境一个-oauth-应用)中的「共享额度的爆炸半径」。出现 HTTP 429 时先降频并核对是否重复发布。

已知限制：真实 GitLab CE 19.5 的 Note Hook `discussion_id` 与线程内回复的可见性应在试点 MR 上确认；升级前已有的顶层回执在后续重试时可能迁移到线程内一次。

### 项目授权、用户停用和凭据撤销

普通用户的项目访问由 Tribunal 本地的 `project_grants` 和显式全局只读设置决定，不从 GitLab 组成员关系推导。`bootstrap_admins` 和已授予的平台角色决定平台管理标签；拥有本地用户 ID 的平台管理员对全部已登记项目隐式拥有 `manage`，不需要逐项目 grant 或 `global_read`。普通用户除下述注册人自动授权和显式分配外，默认没有任何授权。入口检查中，无读取权限或项目不存在统一返回 404，仅有 `read` 权限执行管理操作返回 403。下述 dispatch 锁内复核不满足 manage 时统一返回 404，包括入口检查之后被降为 read 的请求。

平台管理员可在 `PATCH /api/v1/admin/users/{id}` 中提交 `global_read` 和当前 `revision`，为目标用户开启或关闭全局只读。浏览器会话须提供 CSRF token；变更随下一次请求生效，`GET /api/v1/me` 返回当前值。全局只读包括之后新登记的项目，但不授予 manage。禁用期间访问失效，重新启用后设置保留；关闭后仍保留逐项目授权。操作写入 `platform_audit` 日志，包含操作者、目标和新值。迁移 `0027` 没有 down migration，升级前须按第 7 节备份；回退须恢复升级前快照及匹配的旧版镜像。

平台管理员可通过用户管理 API 为已登录的 GitLab 用户授予或撤销平台管理员角色。配置指定的管理员不能降级或禁用；不能降级或禁用自己，也不能移除最后一个生效的管理员。更新用户时先读取用户列表，并在 PATCH 请求中提交该用户的 `revision`；旧的仅含 `disabled` 的请求需要补充该字段，缺少 `revision` 返回 400，版本过期返回 409 `stale_revision`。角色变更在下一次请求生效，降级会使旧 CSRF token 失效，但不会删除该用户的全部会话或 API token；需要立即清除全部凭据时另行调用凭据撤销接口。新增迁移 `0025` 不可逆，升级前应按本手册备份数据库及其 WAL/SHM、工作区、配置、镜像和加密密钥；回滚时恢复匹配的备份和旧版镜像。

上述访问管理写入（平台角色与 `global_read`、停用/启用、项目授权新增与撤销、凭据撤销、项目残留目录清理）成功后都会写 `platform_audit` 日志：包含 `actor_id` 与 `action`；停用/启用、项目授权新增与撤销、凭据撤销另含 `target_id`（目标用户 ID），项目授权新增与撤销另含 `project_id` 与 `role`（撤销时记录被删除 grant 的角色），停用/启用含 `disabled`，平台角色与全局只读变更含 `old_role`/`new_role`/`global_read`；成功行带 `result=ok`。被存储层拒绝的写入（如 `stale_revision`、`protected_user`、`not_found`）另记稳定的 `code` 与 `result=rejected`，不记录原始错误文本。残留清理是跨全部未登记项目的批量操作，可能同时涉及多个项目和无法确定归属的目录，因此只记录 `actor_id`、`action` 与 removed/kept/failed 计数，不记录 `target_id`、`project_id`、`role`，也不记录宿主机路径。

手动触发评审、刷新工作区、取消及重发评审会在项目生命周期锁内重新确认当前用户是否具备 manage（平台管理员隐式通过）和用户启用状态，再访问项目凭据或入队。项目删除与重新登记使用同一锁；旧请求在删除后继续执行时，没有新 grant 且不是平台管理员则拒绝。复核时已有新 grant 的请求仍可继续。grant 或用户状态的独立变更不与此锁串行，复核之后的撤销不能保证阻止正在进行的请求；会话和 API token 仍按入口认证，不在此处再次核验。其他项目写接口（包括项目配置、webhook、上下文、扩展和问题标注）没有此项锁内授权保证，不能将此修复视为所有在途请求的即时撤销。

**注册人自动授权**

`POST /api/v1/projects` 允许任何已认证用户调用，但普通调用方的 token 必须能识别出该项目至少 Reporter 的成员，非成员或更低角色返回 `400 validation_failed`（字段 `access_level`）；平台管理员与静态 bootstrap Bearer 免成员检查。调用者是有用户 ID 的用户（浏览器会话，或用户创建的 API token）时，注册人自动获得该项目的 `manage` 授权；项目、工作区、onboarding 任务和这条授权在同一个 SQLite 事务内写入，授权写入失败则整体回滚，不会留下半注册状态。静态 bootstrap bearer token（用户 ID 0）注册时行为不变，不写任何授权，仍需按下文手动授权。

项目已登记时返回 `409`，消息为 `project is already registered; ask a platform administrator to assign it to you`：项目已存在但当前账号没有访问权限时，请联系平台管理员把该项目分配给你。控制台注册弹窗会显示对应中文提示。注册接口对所有已认证用户开放，但非成员在成员检查阶段就返回 `400 validation_failed`，不会得到 `409` 或项目是否已登记的信息；对已登记项目仍有至少 Reporter 成员的调用方才会看到 `409`。

#### 存量项目补授权

升级前已注册、但普通用户注册人没有授权的项目不会自动补授权；平台管理员不需要补 grant，对已登记项目隐式拥有 `manage`。平台管理员任选以下方式为普通用户补授权；目标用户须先通过 OAuth 登录一次，需要平台管理员凭据：

```bash
curl -fsS -X PUT \
  -H "Authorization: Bearer $TRIBUNAL_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"role":"manage"}' \
  "$TRIBUNAL_URL/api/v1/admin/projects/<项目ID>/grants/<用户ID>"
```

- `role` 取 `read` 或 `manage`，成功返回该授权。
- 控制台“系统”页的项目授权可完成同样操作。
- 也可使用下文的 `tribunalctl projects grants set <项目ID> <用户ID> manage`。

**迁移已有部署并首次授权**

`0007_project_access.sql` 为现有 `users` 行补 `disabled=0`，并新增空的 `project_grants` 表；不会为任何用户创建 grant。升级后平台管理员自动看到并管理全部已登记项目，普通用户默认看不到任何项目，需按以下步骤逐个授权；新部署同样从零开始。

1. 让目标用户先通过 OAuth 登录一次。没有登录过的 GitLab 用户不在本地 `users` 表中，无法预先授权。
2. 用平台管理员 Bearer token 列出本地用户和全部已登记项目：

   ```bash
   docker compose exec -T review /app/tribunalctl users list
   docker compose exec -T review /app/tribunalctl projects all
   ```

   `projects list` 按 bearer 所属用户的项目授权过滤，平台管理员用户则返回全部已登记项目；bootstrap token 没有用户 ID 和 grant，通常返回空列表，不能用它确认“没有项目”。`projects all` 和 `users list` 是管理面列表，需要平台管理员凭据。
3. 先向用户明确确认实际项目 ID、目标 GitLab 用户 ID，以及本次唯一动作：授予 `read`、授予 `manage` 或删除授权。每次执行前，在当前 shell 将 `PROJECT_ID`、`GITLAB_USER_ID` 和 `GRANT_ACTION` 分别设置为这次确认的数字 ID 和动作（`read`、`manage` 或 `delete`）；不要沿用未重新确认的旧值。下列命令只执行一个动作，再核对结果；缺少输入、ID 不是无前导零的正整数或动作无效时不执行任何授权命令：

   ```bash
   if [ -z "${PROJECT_ID:-}" ] || [ -z "${GITLAB_USER_ID:-}" ] ||
      ! [[ "$PROJECT_ID" =~ ^[1-9][0-9]*$ && "$GITLAB_USER_ID" =~ ^[1-9][0-9]*$ ]]; then
     printf '缺少有效的项目 ID 或用户 ID，已停止。\n' >&2
     false
   else
     case "${GRANT_ACTION:-}" in
       read|manage)
         docker compose exec -T review /app/tribunalctl projects grants set "$PROJECT_ID" "$GITLAB_USER_ID" "$GRANT_ACTION" ;;
       delete)
         docker compose exec -T review /app/tribunalctl projects grants delete "$PROJECT_ID" "$GITLAB_USER_ID" ;;
       *) printf '动作无效，已停止。\n' >&2; false ;;
     esac &&
     docker compose exec -T review /app/tribunalctl projects grants list "$PROJECT_ID"
   fi
   ```

   `set` 参数依次是项目 ID、GitLab 用户 ID 和角色；`delete` 只接收两个 ID。`read` 可读取项目、评审、工作区、统计、SSE 和项目扩展；`manage` 还可修改项目设置、触发/取消评审、重新发布、人工标注、刷新工作区、轮换项目 Key、重建 webhook 和删除项目。项目级 MCP/Skill/块绑定属于宿主执行配置，写入仍只属于平台管理员，但不再要求逐项目 `manage` grant；`manage` 本身不授予平台配置能力。
4. 让用户用自己的 API token 验证业务列表：

   ```bash
   docker compose exec -T -e USER_TOKEN review /app/tribunalctl \
     --api-token-env USER_TOKEN projects list
   ```

   用户 token 在控制台“系统 → API Token”中创建，默认 90 天、最长 365 天；历史无过期时间的 token 在撤销前继续有效。可在同一页面续期，按同名轮换签发新明文并立即让旧明文失效；过期 token 的请求返回 401 `token_expired`，未知或已吊销的凭据仍返回 `unauthenticated`。

**GitLab 退组、停用和撤销**

- 从 GitLab 组移除用户不会自动撤销 Tribunal 授权。Tribunal 不轮询组成员关系；本地 grant、会话和 API token 仍然有效，GitLab 账号未禁用时还可能重新 OAuth 登录。退组后必须显式处理：删除项目 grant（保留其他项目访问）或停用本地用户（撤销全部访问）。
- `users disable <id>` 在一个事务中标记账号 disabled 并删除该用户的全部会话和 API token；之后的 OAuth 登录、token 签发和已有凭据认证都会被拒绝，已打开的 SSE 在下一次轮询关闭。
- `users disable <id>` 与 `users enable <id>` 提交前先从管理面用户列表读取该用户当前的 `revision`（列表按 `limit=200` 分页，目标用户不在列表中时报 `user <id> not found`）。读取与写入之间若被并发修改、服务端返回 409 `stale_revision`，CLI 重读一次 revision 后重试；再次冲突则报错退出，不继续重试。控制台操作受同一 revision 校验保护。
- `users revoke <id>` 只撤销会话和 API token，不禁用账号；用户重新 OAuth 登录后可以继续使用已有项目 grant。需要阻止重新登录时使用 `users disable`。
- `users enable <id>` 恢复登录，但不会恢复已撤销的会话或 token。恢复后需重新登录并重新创建 token；项目 grant 不受停用影响。
- 普通用户可以在控制台撤销自己的 API token，不能停用账号、撤销他人凭据或管理 grant。跨用户停用、撤销和 grant 管理只允许平台管理员。

每次执行前，先向用户确认目标 GitLab 用户 ID 及本次唯一动作（`disable`、`enable` 或 `revoke`），并说明上面的影响。在当前 shell 将 `GITLAB_USER_ID` 和 `USER_ACTION` 设为这次确认的值，不要沿用旧值。下列命令只执行一个动作，缺少输入、ID 不是无前导零的正整数或动作无效时不执行：

```bash
if [ -z "${GITLAB_USER_ID:-}" ] || ! [[ "$GITLAB_USER_ID" =~ ^[1-9][0-9]*$ ]]; then
  printf '缺少有效的用户 ID，已停止。\n' >&2
  false
else
  case "${USER_ACTION:-}" in
    disable|enable|revoke)
      docker compose exec -T review /app/tribunalctl users "$USER_ACTION" "$GITLAB_USER_ID" ;;
    *) printf '动作无效，已停止。\n' >&2; false ;;
  esac
fi
```

**bootstrap 凭据轮换**

`REVIEW_ADMIN_TOKEN` 由部署方生成、保存和轮换，Tribunal 不提供在线轮换 API。修改 `.env` 或 secret 注入后执行 `docker compose up -d --force-recreate --wait --wait-timeout 120`，重启后旧 token 立即失效；不要用数据库操作或用户 grant 替代这次轮换。`bootstrap_admins` 是 `id:<GitLab 用户 ID>` 或 GitLab 用户名的列表，修改后同样需要重启服务，不会创建 GitLab 账号；拥有本地用户 ID 的管理员对已登记项目隐式拥有 `manage`，不需要另行授予项目授权。

### 配置 overlay 与热刷新

基础配置仍是启动必需文件，Compose 默认把它只读挂载到 `/app/config/server.yaml`。overlay 是叠加在基础配置之上的可选层，默认路径 `/app/data/config-overlay/server.overlay.yaml`，位于持久化数据卷内；文件不存在等价空 overlay，属正常状态。加载顺序为内置默认 < `--config` < overlay。传 `--overlay ""` 可关闭 overlay，`--overlay <path>` 可改用其他路径。

加载时（启动、`--check-config` 与 watcher 重载）会把不可用的 `review_defaults` 策略归一为内置默认并在日志中记 WARNING，不拒绝启动：`max_files` / `max_diff_lines` 非正数、`max_files` 超过 200（钳制为 200）、空 `language`、空或非法 `target_branches` glob、空列表项、指向未知评审档位的 `profile_by_label`。watcher 重载只对新增的归一 warning 记录 WARNING，启动快照已有的 warning 不重复。非法 `target_branches` 项被丢弃；全部丢弃后按空列表处理，即只评审项目默认分支。控制台 `PATCH /api/v1/config/overlay` 仍只对本次请求直接写入的字段返回 400（含 `max_files` 超过 200），继承自基础配置的坏值不会阻塞其他字段的保存；运行期评审遇到非法分支 glob 时记录 warning 并忽略该模式。

创建或修改 overlay 时，直接在数据卷内写文件，不要改只读的基础配置挂载。沿用数据卷属主（默认 `10001:10001`），文件权限设为 `600`；目录不存在时先创建。例如：

```bash
docker compose exec -T review mkdir -p /app/data/config-overlay
docker compose exec -T review sh -c 'cat > /app/data/config-overlay/server.overlay.yaml && chmod 600 /app/data/config-overlay/server.overlay.yaml' <<'YAML'
server:
  public_url: "https://review.example.com"
YAML
```

overlay 位于数据卷中，镜像升级不会覆盖它；基础配置文件来自仓库，升级时仍需人工比对并按新版本更新。也可以在宿主机上按实际挂载路径维护同一个文件，但不要把它放进 `/app/config/` 的只读挂载。

控制台也可通过 `PATCH /api/v1/config/overlay` 写回同一个 overlay；它只写 overlay 文件，不改基础配置挂载，也不要求宿主机直接写文件。控制台不能写入含 `${...}` 的新值、map 键或 provider 名称（返回 400），但 overlay 中已有的占位符在修改其他字段时保持不变；`delete` 请求可用于清理历史占位符命名的键，需要新增或修改占位符时请直接维护文件。overlay 路径不能与 `--config` 指向同一文件，否则服务启动失败。overlay 父目录不存在时，控制台写入前会自动创建（权限 `0700`）；创建失败返回 `config_directory_create_failed`，控制台显示中文指引。这修复了数据卷没有 `config-overlay` 目录时，保存或「重置为 base」必然返回 500 的问题；目录仍需对容器用户可写。新建文件使用 `600`，已有文件沿用原权限。overlay 必须是普通文件，不能是符号链接；只读挂载、只读目录或 `EROFS` / `EBUSY` 等写入不可用时返回 `409 config_read_only`，符号链接（含 `<overlay>.lock`）返回 `409 config_symlink`。文件上限 1 MiB，超过返回 `413 config_too_large`。每次成功替换前，服务把当前 overlay 以 `600` 权限备份为 `<overlay>.bak`（原文件不存在时不生成），并用同目录的 `<overlay>.lock` sidecar 做跨进程 flock；等待锁超过请求 context 截止时间返回 `409 config_busy`，加锁后会清理上次中断留下的临时文件。`.bak` 和 `.lock` 都由服务维护，不是配置源，不要手工编辑。写入使用同目录临时文件、fsync、rename 和目录 fsync；失败时原文件字节不变，临时文件被清理，`500 config_write_failed` 表示 ENOSPC、备份 / fsync / rename 等失败。只有文件实际变化时响应才返回 `restart_required: true` 和重启提示；no-op 写入不要求重启。通过认证的写请求，其成功与失败（含 CSRF 失败和平台管理员校验失败）都会写 `platform_audit`（actor、路径、稳定错误码；成功时另记 revision 与 `changed`），不记录配置值。保存成功后仍需重启才作用于运行期，响应 `notice` 会提示重启可能取消在途评审；这里的 `restart_required` 只描述文件配置，扩展和块绑定等数据库变更（#402）保存后即可对新请求生效，不适用该提示。

「模型与档位」页的 `config:` 模型卡片也提供「编辑配置」入口：平台管理员在「编辑配置模型」抽屉中修改 allowlist 内的非密钥参数后，保存到同一个 `PATCH /api/v1/config/overlay`，只写 `providers.<name>.*` 叶子，不写数据库；保存且文件实际变化后仍需重启，界面提示「已保存到 overlay，待重启生效。重启服务可能取消在途评审。」，没有变化时不写文件并显示「没有需要保存的更改」。抽屉的「重置为 base」删除 overlay 中整个 `providers.<name>` 覆盖：若该 provider 只存在于 overlay，重启后会移除该模型，卡片显示「已从配置移除，重启后消失」并隐藏编辑入口；仍被配置中的 `profiles`（含 `profiles.default`）或迁移 0028 的节点覆盖引用时，一次 409 `provider_in_use` 同时列出两类引用路径，需要先在配置或「编辑评审档位」中清除引用，服务不会自动修改数据库或档位。overlay 不热替换，`409 provider_in_use` 只覆盖配置中的 `profiles`（含 `profiles.default`）与迁移 0028 的存储引用，不扫描运行中的工作流：删除正被在途评审使用的 provider 不会返回 409，重启后未终态评审可能以 `profile_hash_changed` 取消。保存成功后控制台会以保存前的 `overlay_revision` 为基线，以约 1 秒间隔轮询配置快照，快照出现任何不同的 revision（包括其他管理员写入导致的更高 revision）即结束；卡片在此期间提示「配置快照应用中，稍后可再次编辑」并禁用「编辑配置」，结束后恢复常规刷新并显示生效提示；15 秒仍未更新或快照请求失败时显示提示并恢复编辑；抽屉打开期间配置文件被外部编辑或重载时，表单按新快照重建并提示「配置已被他人修改，已重新加载。」。该抽屉只编辑现有 `config:` 模型，不提供新增 provider 或修改 provider 名称的入口；新增模型、重命名 provider 与维护 `${ENV}` 占位符仍需手工维护 overlay 文件。MCP env/headers 由 `mcp.config` 指向的外部文件维护，控制台不可编辑；`api_key_env` 只能写变量名，不能写密钥值。

保存后，后台 watcher 每约 2 秒轮询全部基础配置文件和 overlay，连续两次观测一致才应用；后端通常在约 2–4 秒内应用变更，系统页最多再等一个 5 秒轮询显示新值。运行中的服务仍使用启动时的配置快照，运行期仍需重启，重启方式见下一节。这里的 `restart_required` 只描述文件配置；扩展和块绑定等数据库变更（#402）保存后即可对新请求生效，两者不要混用同一套期望。

overlay 或基础配置存在 YAML 语法错误、未知字段、重复键或类型错误时，重载失败：服务继续运行并保留上一份可用（last-good）显示快照，健康检查仍健康，进程不退出，监听、数据库和 worker 不受影响。在系统页「平台配置（只读）」的「配置来源与待重启」面板，或通过 `GET /api/v1/config/status`，可查看脱敏的 `last_error` 和 `last_error_at`；配置文件名只保留 basename，校验错误中按引号形式回显的路径值、源文件标量值与环境变量值会被脱敏，路径类或较长的裸值也会被替换。修复文件后，下一次稳定观测会自动恢复并清空 `last_error`。半写文件不会被应用，因为需要连续两次观测一致。

修改前可先用 `--check-config` 验证基础配置与 overlay：

```bash
docker compose run --rm --no-deps review --config /app/config/server.yaml --check-config
```

`--check-config` 会读取并校验默认路径的 overlay；使用自定义 overlay 路径时同时传 `--overlay <path>`。overlay 存在但非法时检查失败并带源文件名；文件不存在时按空 overlay 处理。排障时如需临时不加载 overlay，可传 `--overlay ""`。

### 停止、修改和备份

单独停服使用 `docker compose stop review`。`docker compose down` 会删除容器但保留命名卷，不适用于需要从旧容器复制数据的备份；**不要执行 `down -v`**，它会删除数据库和工作区。默认项目名仍为 `crc-review`，数据卷仍为 `crc-review_data`；这是刻意保留的兼容身份，改名会创建新卷并让现有数据不可见。若用 `-p` 更换项目名，也会使用另一数据卷。不要同时启动多个实例共享同一卷。

修改 `.env` 或配置后使用 `docker compose up -d --force-recreate --wait --wait-timeout 120`。`restart` 不会加载新的容器环境变量；已挂载的配置文件会在进程重启后重新读取，但不能替代环境变量或 Compose 层配置变更。升级程序需重新构建镜像，并按第 8 节先备份；不支持只回退镜像却保留升级后的数据库。

停机一致性备份前先核对实际路径和挂载，默认布局的命令见 [Compose 停机备份](#compose-停机备份)，自定义布局见第 7 节前提。备份命令不会重新启动旧服务；另行安全备份 `.env` 和实际配置。恢复时使用匹配布局的新空位置、匹配的镜像版本与主密钥，详见第 7 节；不要把旧 WAL 混进恢复数据。下文 `docker run` 示例使用独立容器名，不能与 Compose 实例同时占用同一端口或数据库。

## 1. 镜像内容与边界

镜像分四阶段构建：

1. `web`：执行 `npm ci` 和 `npm run build`，生成控制台 `web/dist`。
2. `build`：先 `go mod download`，再构建 `cmd/server` 和 `cmd/tribunalctl`；服务嵌入上一步的新 `web/dist`。
3. `codebase-memory`：按 `TARGETARCH` 下载 codebase-memory-mcp 0.12.1 的 `-portable` 发布包，校验固定的 SHA-256，核对许可证与仓库记录一致，只取出二进制和许可证文本。
4. `runtime`：包含 `/app/server`、`/app/tribunalctl`、示例配置、许可证、CA 证书、`/usr/local/bin/codebase-memory-mcp` 与隔离 wrapper，以及 `curl`、`git` 和创建非 root 用户所需的 `passwd` 工具。

镜像保留兼容符号链接 `/app/reviewctl`，指向 `/app/tribunalctl`；旧编排脚本可继续调用该旧路径。源码用户改用 `go run ./cmd/tribunalctl`。

运行特征：

- 以 UID/GID `10001:10001` 的非 root 用户 `tribunal` 运行，家目录 `/home/tribunal`；镜像默认工作目录为 `/app`，可由 `docker run -w` 或 Compose `working_dir` 覆盖。
- 镜像声明 `/app/data` 为卷；示例配置把 SQLite 数据库、WAL/SHM 文件和项目工作区放在这里，自定义配置可能使用其他路径和挂载。
- 默认监听 `8080`，容器内为 HTTP；TLS 由反向代理终止。
- 镜像不包含 `.git`、`node_modules`、本地 `data`、真实 `config/server.yaml`、`.env`、证书或私钥。
- 许可证位于 `/licenses/LICENSE` 和 `/licenses/THIRD_PARTY_NOTICES.txt`；后者是单一声明文件，覆盖 Go 标准库、Linux/amd64 服务端的 40 个模块、9 个 production npm 包和镜像内置的 codebase-memory-mcp。当前 Dockerfile 仍把遗留的 `THIRD_PARTY_LICENSES` 一并复制到 `/licenses/`，但发布声明以 `THIRD_PARTY_NOTICES.txt` 为准。`git` 及 Debian 软件包自身的许可证在 `/usr/share/doc/`。
- 工作区只使用 http(s) Git remote，镜像不安装 SSH 客户端。镜像内置 codebase-memory-mcp（见下文）；其他 MCP 服务器由部署方安装或使用扩展镜像。
- 仅支持一个服务实例使用一个 SQLite 数据目录。不要用多个容器共享同一数据库文件或同一数据卷。
- 两个实例不能共用一个数据卷。服务启动时在 SQLite 文件所在目录对 `tribunal.lock` 加独占锁（默认容器配置下为 `/app/data/tribunal.lock`，源码运行时默认为 `data/tribunal.lock`），在打开数据库之前完成。锁已被另一个进程持有时，服务记录 `data directory is locked by another Tribunal instance` 错误日志（带锁文件路径）并以退出码 1 退出，不会打开数据库。锁随进程退出由内核释放，包括崩溃或 `kill -9`；锁文件本身会留在目录里，不需要也不应该手工删除，它的存在不代表被锁。
  - 锁基于 `flock`，在 Linux（Docker 镜像）、macOS 和 BSD 上生效。Windows 等没有 `flock` 的平台只创建锁文件、不加锁，不在支持范围内。`flock` 只在同一内核内可靠：同一台宿主机上的多个容器共用一个卷可以互斥，跨主机共享的 NFS 等网络文件系统不受保护，不要把数据目录放在网络文件系统上。
  - `tribunalctl` 的命令都走 HTTP API，不直接打开数据库，不受锁影响。用 `sqlite3` 等外部工具直接打开 `review.db` 不会检查这个锁；按第 7 节先停止服务再操作。
  - 持有数据目录锁意味着没有其他存活进程持有任务租约。服务在打开数据库后、worker 开始领取前，把上一个进程遗留的运行中任务立即释放为可领取，并记录 INFO 日志 `reclaimed stale job leases`（带 `count`）。因此 `kill -9` 或崩溃后重启不必再等任务租约（`jobs.lease`，默认 5 分钟）到期；尝试次数照常累计，超过上限的任务按失败处理。该释放只在锁被操作系统实际强制执行时进行（Linux 镜像、macOS、BSD）；在不支持 flock 的平台上跳过并记录 INFO 日志 `stale job lease reclaim skipped`。被释放任务的 `last_error` 为 `lease reclaimed at startup; retry scheduled`（超过尝试上限时为 `... after maximum attempts`），与租约自然过期的文案区分。任务因所有权被推迟（如与启动恢复争用同一评审）时，推迟窗口（`MaxDeferWindow`，15 分钟）从重启时刻起算。同一个评审的续跑仍由启动恢复和任务处理器按任务 ID 互斥，不会重复执行。
- 后台 run cleanup 在启动后立即执行、之后每小时执行。它先查询 `workspaces`、run 保护集合和 context 保护 SHA，再触碰项目文件；只处理有 `workspaces` 记录的项目。超过 `workspace.run_cleanup_after` 的 `runs/<id>` 需未被未终态 workflow、queued/running job、`publication_state=pending` 的 dossier 或本进程注册 run 引用；`context/<sha>` 需未被任何 DB revision、当前 workspace base/context、未终态或待发布 workflow base 引用。locked/非法 metadata 保留并 fail closed；项目列表查询失败时整轮保留，某项保护查询失败时跳过该项目。持有项目 workspace 写锁时，同一轮清理还会删除 `graphs/` 下崩溃残留的目标图谱目录：评审结束时会自行删除 `graphs/<runID>`（见[目标提交代码图谱](#目标提交代码图谱)），且整个评审期间持工作区读锁，所以写锁下仍存在的目录是进程崩溃遗留。只有早于 `workspace.run_cleanup_after`、run ID 不在上述保护集合且不是本进程注册 run 的目录才删除，符号链接、普通文件和名称不是合法 run ID 的条目保留。清理完成时的 INFO 日志 `run cleanup finished` 用 `removed_graphs` 记录本轮删除的目录数，与 `removed_runs`、`removed_contexts` 并列。
- 同一轮 run cleanup 在持有项目 workspace 写锁时还会维护 mirror 与容量（#459）：先删除 `refs/merge-requests/<iid>/head` 中不再被保护集合引用的 ref（保护集合为非终态 review workflow 与非终态 `review_status`，即 `queued`/`running`/`publishing`），再执行 `git gc --quiet --auto`；保护查询失败时跳过该项目的 ref 清理与 gc（fail closed）。配置 `workspace.max_bytes`（默认 0 表示禁用）后，每轮清理遍历工作区根目录统计总字节数（只读元数据、不跟随符号链接），写入单行表 `workspace_capacity`，超限记 WARN 并通过 `GET /api/v1/stats` 的 `workspace_capacity` 暴露。配置 `workspace.reclaim_after`（默认 0 表示禁用）后，长期不活跃项目的整个工作区目录可被删除，但必须同时满足：没有本进程注册的 run；保护查询成功且不受保护（未终态 workflow、queued/running 的项目 job、`publication_state=pending` 的 dossier、非终态 `review_status` 均视为保护）；活动时间早于阈值；目录是工作区根的直接子目录且带有效 managed marker（缺失、不可读、符号链接或项目不匹配一律保留）。项目列表查询失败时整轮不回收，单项目保护查询失败只跳过该项目；被回收目录会在下次刷新或 onboarding 时重建。新建项目从首次 onboarding 或评审准备起即带 managed marker；升级前缺少 marker 的旧目录不会自动获得，仍按未知归属保留，需按「项目删除后的残留核对」人工确认后手工创建标记。两个配置默认均为 0 表示禁用，负数会被配置校验拒绝。

基础镜像标签已在本机联网核对 Docker Hub（2026-10-22）：

| 用途 | 标签 |
|---|---|
| 前端构建 | `node:22.20.0-bookworm-slim` |
| Go 构建 | `golang:1.26.10-bookworm` |
| 运行时 | `debian:bookworm-slim` |

`Dockerfile` 使用这些标签，不使用 `latest` 或未核对的标签。生产发布建议进一步固定镜像 digest。

### 内置代码图谱服务 codebase-memory-mcp

镜像内置 [codebase-memory-mcp](https://github.com/DeusData/codebase-memory-mcp) 0.12.1（MIT，独立进程，不链接进 Go 二进制）：

| 路径 | 内容 |
|---|---|
| `/usr/local/bin/codebase-memory-mcp` | 上游静态链接二进制，SHA-256 在 Dockerfile 中固定 |
| `/usr/local/bin/tribunal-codebase-memory-mcp` | [隔离 wrapper](../scripts/codebase-memory-mcp.sh) |
| `/usr/local/bin/crc-codebase-memory-mcp` | 指向 wrapper 的旧名兼容链接 |
| `/licenses/codebase-memory-mcp/` | 上游 `LICENSE` 与 `THIRD_PARTY_NOTICES.md` |

镜像不运行上游 `install`，不写任何 agent 配置或 hooks。示例配置和 `config/server.docker.yaml` 的 `default_extensions` 在首次启动时登记平台级 stdio 服务器 `codebase-memory`（`--tool-profile=analysis`），并为 `explore`、`code-review`、`review` 各授权 11 项只读图谱工具，为 `validate` 和 `verify` 各授权 `list_projects`、`get_code_snippet`、`search_graph`、`trace_path`、`search_code`，为 `onboarding` 授权 `get_architecture`、`get_graph_schema`；`reasoner`、`synthesize` 不默认授权。ignore 未受限时（项目设置和仓库配置都没有追加超出内置默认规则的项），项目 onboarding 和刷新可用 CLI 为固定的 `base/` 建索引；受限时按下节停用这些执行路径。评审的目标提交与工作区索引不一致时，另见[目标提交代码图谱](#目标提交代码图谱)。每个项目的 `HOME` 和 `CBM_CACHE_DIR` 都在该项目工作区内，项目之间查不到彼此的索引；`CBM_RUNTIME_DIR` 默认是 `$HOME/run`，路径较长时由 wrapper 改用 `/tmp` 下的短目录（见[图谱管理与排查](#图谱管理与排查)的「运行时目录」）；auto_index、watcher 和 UI 均关闭。规则详见 [默认扩展](design/06-config.md#默认扩展default_extensions) 和 [内置 codebase-memory-mcp](design/06-config.md#内置-codebase-memory-mcp)。

### GitLab 正文中的 quick action

GitLab 会以发评论的账号执行评论中首字节为 `/` 的行（如 `/close`、`/merge`、`/approve`）。模型输出和仓库内容都是不可信文本，因此渲染器和 GitLab 客户端写方法（创建/更新评论、创建讨论）都会把这类行的 `/` 改写为 `&#47;`，页面上仍显示为 `/`。有前导空白或缩进的行、行内代码、引用块和列表项不会被执行，保持原样。只有位于第 0 列、顶层且已闭合的围栏代码块内部保持原样；围栏前同一段落内有列表项、引用或 HTML 行（含未闭合的 HTML 注释和 `<pre>` 等原始块）时，GitLab 不会把它当代码，该围栏内容同样被改写；未闭合的围栏也一样。新增发布路径应经由这些写方法，无需额外处理。

### ignore 安全边界

新评审保存合并后的有效 ignore 策略。规则写法做了规范化：去掉前导 `/` 和 `./`；`dir/` 匹配任意层级的目录。`!` 否定和 `[...]` 字符类不支持：保存项目设置时返回 400，平台配置在配置检查时拒绝；仓库配置中出现这类规则会让评审永久失败。旧配置已经包含这类写法时，评审会以配置错误永久失败；底层匹配器也按“全部忽略”兜底，不会静默放行。被忽略的 diff、仓库读取、遍历和证据路径使用相同规则，目录祖先和符号链接目标也受检查。重命名的任一侧被忽略时，整个 diff 和对应新路径均被排除。允许读取未被忽略的非 diff 文件作为证据，但行内定位只使用 dossier 接收的 diff。明确指向 ignored 路径的模型结果会被拒绝，不会降为汇总评论发布。被忽略文件只扣留其自身及重命名关联的路径的行内定位：同一 MR 中的其他代码文件仍可发布行内讨论；以下情形才保守地扣留全部路径：截断但未记录省略路径；renamed/copied 文件缺少 `old_path`；省略原因为 `invalid_path` 或 `missing_rename_path`；被忽略的重命名缺少一侧路径（此时不写 `path_alias_info`）；旧版本生成的快照。回退提示：本版本写入的快照被旧版本二进制读取时，退化为全部歧义，发布键可能与新版本不同，崩溃后的讨论采纳可能无法匹配。

ignore 受限时（项目设置或仓库 `.gitlab-review.yml` 追加了超出内置默认 6 条的规则；内置默认规则只排除构建产物，不算受限）还有以下变化：

- 不执行 MCP 工具或全量图谱索引（包括评审的[目标提交代码图谱](#目标提交代码图谱)），因为现有服务无法证明其读取范围符合 ignore。这是有意的安全降级，不是覆盖缺口：不记录 `tool_gaps`，不把 MCP 工具交给 agent，评审照常进行，结论不受影响（控制台工作区页显示 `index: blocked by ignore policy` 作为可见提示）。被忽略文件本身同样不算覆盖缺口。
- 旧索引和 `index_sha` 保留，但不会用于上述工具调用。刷新后索引状态为 `degraded`，固定原因是 `index: blocked by ignore policy`，即使旧 SHA 等于 base SHA 也不显示 ready。
- 不注入无来源证明的历史 context 文档，不删除、解锁或改写这些文档。初始化和刷新生成新上下文时，仓库读取同样受策略限制。
- `AGENTS.md`、`CLAUDE.md` 和 `.gitlab-review.yml` 按来源路径过滤。被忽略的仓库配置仍可在本地用于控制规则，但其原文、语言和自定义规则不作为模型输入。配置读取或解析失败会停止该次执行，而不是当成空规则。`.gitlab-review.yml` 解析失败或包含不支持的 ignore 写法时，评审永久失败、不重试，并在 MR 中留一条说明评论；修正文件后重新触发评审。启动恢复遇到这类错误会终结对应工作流；网络等临时读取错误仍保留为可恢复。
- git log 只返回提交 hash 和作者时间，不返回可包含任意文本的提交说明；git blame 不返回可能由 `.mailmap` 提供的作者元数据。独立于 checkout 的平台 Skill 仍可用；与 checkout 重叠、互为祖先或来源无法确认的 Skill 会阻止该次 agent 调用，不会先发送其描述或正文。

内置默认 ignore 只排除构建产物，不属于受限策略，默认图谱不受上述限制（见 [ignore 策略与索引](#ignore-策略与索引)）；项目或仓库追加的规则才会触发。项目和仓库规则只能追加到平台规则；不要为了恢复图谱而移除需要保护的规则。即使 ignore 未受限，MR 评审也仅注入来源 SHA 等于该 MR 目标分支 tip 的 context；锁定文档不会被修改或解锁。MCP 还要求索引身份可证明：共享索引需工作区 ready、没有错误，且有效 index SHA 等于同一 tip；共享索引不满足这些条件时，可由本次评审建立的目标图谱提供同样的证明（dossier 记 `index_source=run`，见[目标提交代码图谱](#目标提交代码图谱)），其索引 SHA 同样必须等于目标提交。工作区锁保证并发，不证明材料来自目标分支。ignore 未受限而索引身份无法证明时，实际启用的绑定受阻会产生覆盖缺口；没有绑定不会产生缺口。

旧 dossier 缺少版本化策略时，程序仍可读取其历史记录，但不会复用旧节点输出继续调用模型或发布。启动恢复会取消旧的未完成工作流，待发布结果会跳过，手动重发也会拒绝；需要重新触发评审。已有发布或失败终态不因此改写；只有仓库 Skill 来源有明确证明时，正常 job 重试才可能通过新 dossier 重建。旧数据库、索引、备份及已经外发的内容不会自动清除。

同样，缺少版本化工作区来源证明或来源矛盾的旧 dossier 不会续跑或发布，需重新触发评审。续跑原本允许 MCP 的快照前，会在工作区锁内重新检查索引。共享索引仍不匹配时，按[目标提交代码图谱](#目标提交代码图谱)的条件为该次评审重建 per-run base 与目标图谱后继续；仍无法证明索引安全时保留旧快照并取消续跑，取消原因为 `index_ineligible`。原本禁用 MCP 的快照不会在续跑时自动获得权限。已完成且来源证明有效的快照不因之后共享索引变化而被拒绝发布。来源证明里的可选字段 `workspace_provenance.index_source` 记录索引来源（`workspace` 为共享工作区索引，`run` 为本次评审的目标图谱），provenance 版本号不变；缺少该字段的旧 dossier 按共享工作区索引解释，照常可读、可恢复。

升级前自动生成的 context 即使 SHA 匹配，也可能使用过其他分支的索引。缺少安全生成工作流证明的文档仍保留并在控制台显示，但不再注入 MR 评审；锁定状态不会自动改变。管理员可解锁后重新生成，或检查内容并显式手工保存以确认。手工保存的 context 仍须匹配 MR 目标分支 tip。

工作区手动「重新生成上下文」即使 AGENTS 当前锁定也会调用模型，可能产生费用。任务异步执行；保存时若当前 AGENTS 仍锁定，生成成功的版本保存在历史中但不生效，当前文档和上下文 SHA 不变。锁定状态可能在提交后变化，以保存时为准。普通生成失败会记录告警，刷新仍可能成功且没有新版本；投影失败、出站令牌失效或生成后读取当前文档遇到存储错误则使刷新报错。读取失败时新版本可能已经保存，重试可能再次调用模型；应检查当前文档及历史版本。推送触发的自动刷新在当前 AGENTS 锁定时跳过生成。控制台历史版本只读，不提供切换生效版本的操作。

此保护针对已知仓库路径和输入通道，不是任意文本内容识别。若被忽略的内容已被复制到允许读取的文件、MR 描述或其他自由文本，路径规则不能自动识别它。checkout 运行期间须由服务独占，不能把此检查当作抵抗不可信并发文件修改的隔离机制。

策略在新执行开始时形成快照，恢复和发布入口再次检查。修改配置不是对已在执行或发送中的调用进行即时撤销；需要立即停下当前评审时应同时使用取消操作。已经发出的内容无法由新规则撤回。

### 图谱管理与排查

- **查看和测试**：控制台「扩展」页列出 `codebase-memory`；「测试并列出工具」返回的列表不含 `index_repository`、`delete_project`、`ingest_traces`、`manage_adr`。
- **内置标识**：它带「内置」标签，始终启用，不能停用或删除。名称和配置随平台版本走，不能在控制台编辑；禁用、删除、改名、改配置都返回 409。
- **禁用**：已有自定义 MCP 可在编辑窗口把「启用」改为「停用」，或 `PUT /api/v1/mcp-servers/{id}` 设置 `"enabled": false`；保存后立即对本进程的下一次评审生效，无需重启。重启和升级都保持停用。内置 `codebase-memory` 始终启用，停用请求返回 409；启动同步会把历史停用状态恢复为启用。
- **故障表现**：二进制缺失或无法启动时评审照常完成，但没有图谱工具；评审结论里出现 `MCP tools unavailable` 告警，原本会 PASS 的评审显示为 INCOMPLETE（`explore`、`code-review`、`review`、`reasoner`、`validate` 绑定的工具缺失都会记为 `tool_gaps`）。非取消的建索引失败不阻断 onboarding 或刷新；其他必要步骤及状态保存成功时工作区最终为 `ready`，`last_error` 为固定消息 `index: code graph indexing failed`，刷新保留旧 `index_sha`。ignore 阻断索引时 `index_status` 为 `degraded`；其他情况下比较已存的 SHA，不代表当前索引健康。评审的目标图谱建不出来时同样不阻断评审：按原规则不提供已绑定的 MCP 工具并记录 `tool_gaps`，日志为 `target code graph unavailable; continuing without it`，见[目标提交代码图谱](#目标提交代码图谱)。
- **共享 daemon 中断**：codebase-memory-mcp 0.12.1 的共享 daemon 在并发负载下可能退出，并同时断开所有会话。失效的连接会被移出缓存，Tribunal 在下一次调用时重新连接，无需重启服务。因连接关闭而被中断的调用（包括进行中的调用），agent 收到固定提示：这是只读查询，原样重试一次，再失败就不使用该工具。提示有上限：同一工具在同一节点内连续第二次被中断，或累计第三次被中断时，不再给出提示，并立即记缺口。其余情况下，只有同一节点内之后没有任何一次该工具的调用成功时，才把它记为 `tool_gaps`；因中断而记的缺口，每个工具在一个节点内最多一条。调用超时和连接失败不会提示重试，仍立即记为缺口。
- **验证记录**：2026-11-02 在 Docker 部署环境用 `9c3b4e2` 镜像验证：容器内 `codebase-memory-mcp --version` 为 `0.12.1`；`POST /api/v1/mcp-servers/{id}/test` 返回 13 个只读工具；真实 MR 评审完成并发布 summary。该项目使用非空 ignore policy，因此评审未注入 MCP 工具，符合上文的预期安全降级。
- **排查信息**：索引失败告警 `code graph index failed; continuing without it` 和一般工作区失败告警 `workspace operation failed` 含 `project_id` 与 `error_class`；工作区/onboarding 类别包括模型 provider 侧的 `upstream_auth`、`rate_limited`、`network`、`config`、`overloaded`、`context_too_long`，GitLab/git 侧的 `gitlab_auth`、`gitlab_forbidden`、`gitlab_not_found`、`gitlab_rate_limited`、`gitlab_unavailable`、`gitlab_rejected`、`gitlab_project_changed`、`git_auth`、`git_forbidden`、`git_repository_not_found`、`git_ref_not_found`、`git_network`、`git_failed`，以及 `timeout`、`canceled`、`panic`、`internal`；未知类别归为 `internal`，GitLab 或模型 provider 有 HTTP 响应时另带脱敏的 `upstream_status`，各类别含义和处理见第 10 节。 节点失败事件优先使用执行器提供的固定类别（如 `auth`、`rate_limited`、`sandbox_denied`、`panic`），没有分类时仍是 `executor_error`、`timeout` 或 `expand_failed`；`panic` 不记录 panic 值。这些日志和工作区 API 不提供原始原因；按项目 ID 在受控环境中检查索引配置、可执行文件和运行环境。旧数据库和备份可能仍含错误原文，读取接口不会清除它们；应限制数据库和备份访问，回退旧版可能重新暴露原文。评审的目标图谱失败告警 `target code graph unavailable; continuing without it` 同样只含 `project_id` 与固定词 `error_class`，取值见[目标提交代码图谱](#目标提交代码图谱)；默认分支同步的日志见[默认分支同步](#默认分支同步)。
- **运行时目录**：codebase-memory-mcp 0.12.1 在 `CBM_RUNTIME_DIR` 下建 unix socket（`cbm-<id>.sock`），运行时目录超过约 60 字节时所有调用（含 `cli index_repository`）都会失败。wrapper 在 `$HOME/run` 不超过 57 字节时保持原样；更长时改用 `/tmp/tcbm-<uid>/<HOME 的 SHA-256 前 16 位>`（目录权限 0700）。`/tmp/tcbm-<uid>` 必须是当前用户自己的真实目录：符号链接、他人目录或非目录都会让 wrapper 报错退出，不会被采用（fail closed）；已存在的自有目录会被收紧为 0700，收紧失败同样报错退出；`/tmp` 须对服务用户可写，启用只读根文件系统的自定义部署要为 `/tmp` 提供 tmpfs 或可写卷。图谱数据与缓存仍在 `HOME` 内，只有协调文件移出，每个 `HOME` 仍有各自的运行时目录。标准镜像布局（`workspace.root: /app/data/workspaces`，`x-review.home: .mcp/codebase-memory/home`）下 `$HOME/run` 为 52 到 57 字节（项目 ID 不超过 6 位），不超过阈值，项目的图谱服务照常使用 `$HOME/run`；每个评审的目标图谱 `HOME` 在 `graphs/<runID>/` 之下、路径更深，走回退目录，镜像用户 UID 为 10001，即 `/tmp/tcbm-10001/`。回退目录里的 `.home` 记录它服务的 `HOME`；wrapper 启动时会尽力删除该父目录下其他目录中记录的 `HOME` 已不存在的（删除失败被忽略），评审结束后遗留的目标图谱协调目录因此会被后续启动的 wrapper 回收。判断依据是 `HOME` 是否还在（`HOME` 本身不存在、也不是悬空符号链接，且其上级目录仍存在，才算已删除；上级目录看不到时不删），不看修改时间，长期空闲的服务的目录不会被误删；名称不是 16 位小写十六进制、没有 `.home` 或 `.home` 不可信（符号链接、非普通文件、超过 4096 字节、不是单行绝对路径）的目录不动。

### 目标提交代码图谱

MCP 代码图谱工具只在图谱描述的就是评审目标提交（MR diff 的 `start_sha`）时才交给 agent。共享工作区索引（`workspaces.index_sha`）只跟随一个提交；它不能证明就是目标提交时（最常见的是 `index_sha` 与目标提交不一致，例如 MR 的目标分支不是默认分支，或默认分支的索引还没刷新到 `start_sha`；工作区不是 `ready` 或带有 `last_error` 时同样不能证明），评审会为本次评审自己的 base checkout 建一份只属于这次评审的图谱，称为目标图谱。没有它时，这类评审只能不提供已绑定的 MCP 工具并记录 `tool_gaps`，原本会 PASS 的评审显示为 INCOMPLETE。

**启用条件**（同时满足）：

1. 共享索引不满足使用条件（见 [ignore 安全边界](#ignore-安全边界)中的 MCP 索引身份要求）：`workspaces.index_sha` 与目标提交不一致，或工作区不是 `ready`、带有 `last_error`。共享索引满足条件时不额外索引，所以默认分支 MR 在工作区索引已跟上时没有额外成本。
2. 有效 ignore 未受限（见 [ignore 安全边界](#ignore-安全边界)）。受限时完全不建索引，安全边界不变。
3. 平台与项目配置合并后的 MCP 服务器中，所有设置了 `x-review.index_command` 的服务器都是 stdio。其中有 http 类型时不启用目标图谱，并记一行 DEBUG 日志 `target code graph skipped: an index-backed MCP server is not a local stdio server`（只含 `project_id`，不含服务器名）。
4. 评审图会运行的某个 block 绑定了这些服务器之一的工具。没有任何 block 能用到这份索引时不建。

**建立与使用**：评审在准备阶段持工作区读锁，为本次评审的 base checkout（已在 `start_sha`）在工作区的 `graphs/<runID>/` 下建立图谱。它用一个只含这些带索引命令服务器、以该目录为工作区的独立 MCP manager 运行 `index_command`，因此这些服务器的 `HOME` 和图谱只含这一份，读不到共享索引或其他评审的图谱。带索引命令服务器的工具从这个 manager 绑定，其他 MCP 服务器仍走项目共享 manager。建索引前后都会核对 base checkout 的 HEAD 仍是 `start_sha`。资格证明不放宽：索引 SHA 仍须等于目标提交；dossier `workspace_provenance` 的可选字段 `index_source` 记录来源（`workspace` 为共享工作区索引，`run` 为本次评审的目标图谱），provenance 版本号不变，缺少该字段的旧 dossier 照常可读、可恢复。

**生命周期**：等同一次评审 run。评审结束时先关闭 manager 再删除 `graphs/<runID>/`，不跨评审缓存。进程崩溃遗留的目录由后台 run cleanup 回收，规则见[镜像内容与边界](#1-镜像内容与边界)中的 run cleanup 说明（日志字段 `removed_graphs`）。

**成本与上限**：每次需要目标图谱的评审都会完整索引一次 base checkout，占用 CPU、磁盘和时间。进程内最多 2 个目标图谱索引同时运行，超出的评审等待空闲名额：等待名额最多 5 分钟，拿到名额后索引（含前后的 base 核对）最多 10 分钟，两者分别计时（代码常量，不可配置），排队时间不占用索引的 10 分钟。建图谱前评审会再确认自己仍是该 MR 的当前代次，已被新一代取代的评审不再建索引。工作区带有 `last_error`（例如上次建索引失败）时共享索引同样不满足条件，评审会尝试目标图谱；同一个输入（项目、`start_sha` 和带索引命令服务器的配置）因 `index_failed`、`index_incomplete`、`timeout` 或 `setup_failed` 失败后，本进程 15 分钟内不再为它重试，直接降级并记 `error_class=recently_failed`（内存记录，最多 256 条，重启即清空；`invalid_request`、`base_unverified`、`canceled` 不记）。索引命令本身持续失败时，同一个输入因此每 15 分钟最多再耗一次失败的建索引时间，应先修复工作区的索引问题。

**失败与降级**：建图谱失败或超时不使评审失败。评审照常完成，按原规则不提供已绑定的 MCP 工具并记录 `tool_gaps`（不能 PASS），同时记录 WARN `target code graph unavailable; continuing without it`，字段只有 `project_id` 与 `error_class`，`error_class` 是固定词，不含错误正文或命令输出。父任务取消或出站令牌失效时，评审报错并按任务重试，而不是降级。

| `error_class` | 含义 | 排查方向 |
|---|---|---|
| `invalid_request` | 内部请求自检未通过：工作区与项目不符，run ID 或 `start_sha` 不合法，或 base 目录不是该工作区的共享 `base/` 或 `runs/` 之下的目录 | 不应出现；保留日志并结合同一评审的其他日志排查 |
| `base_unverified` | 无法证明 base checkout 位于 `start_sha`：解析 HEAD 失败、HEAD 与 `start_sha` 不一致，或建索引后复核不一致 | 检查工作区 git 状态和磁盘，重新触发评审 |
| `setup_failed` | 无法创建 `graphs/<runID>/`，或无法建立目标图谱的 MCP manager（路径不安全、权限、磁盘，或服务器配置无效） | 检查工作区目录权限、磁盘空间和 `x-review` 配置 |
| `index_failed` | 索引命令失败：非零退出、无法运行，或环境被拒绝（例如绝对路径的 `x-review.home` 落在 `graphs/<runID>/` 之外） | 索引命令的输出不会记录；在受控环境用同一 `index_command` 对一份检出手动运行，并检查可执行文件、磁盘和内存 |
| `index_incomplete` | 索引没有覆盖每一个带索引命令的服务器 | 核对各服务器的 `index_command`；持续出现请反馈 |
| `timeout` | 拿到名额后索引（含前后的 base 核对）超过 10 分钟 | 检查并发评审数、仓库规模和宿主机负载 |
| `slot_busy` | 等待并发名额超过 5 分钟，索引没有运行；不计入 15 分钟的失败记录 | 检查同时进行的评审数量；持续出现说明目标图谱索引排队过长 |
| `recently_failed` | 同一个输入（项目、`start_sha`、索引服务器配置）15 分钟内刚因 `index_failed`、`index_incomplete`、`timeout` 或 `setup_failed` 失败，本次没有重新建索引 | 按上一次失败的类别排查；15 分钟后或服务重启后会重新尝试 |
| `canceled` | 建图谱被取消，但评审任务本身仍有效 | 通常是瞬时现象，重新触发评审；持续出现请结合服务日志排查 |

**崩溃恢复**：进程重启后恢复 `MCPEligible` 的工作流时，若共享索引仍不匹配，会重建 per-run base 与目标图谱后继续；仍无法证明才按原规则以 `index_ineligible` 取消，见第 8 节「恢复取消的原因」。配置侧的规则见[目标提交代码图谱（配置设计）](design/06-config.md#目标提交代码图谱)。

## 2. 构建

在仓库根目录、且 `docker` 命令和容器运行时可用时执行：

```bash
docker build -t tribunal:local .
```

构建需要网络拉取基础镜像、Debian 包、Go 模块和 npm 依赖。`web/dist` 即使在本地已存在也会被 `.dockerignore` 排除；镜像内始终由 `web` 阶段重新构建，然后复制给 Go 阶段。

从 macOS 打包源码到 Linux 构建时，使用 `COPYFILE_DISABLE=1 tar --no-xattrs ...` 并核对归档文件清单，不能携带 AppleDouble 的 `._*` 文件。实跑中 `._*.sql` 被 `go:embed *.sql` 一并嵌入，导致迁移文件名非法、服务无法启动；配置检查不能发现此问题。迁移加载器只接受 `^[0-9]{4,}_[A-Za-z0-9_.-]+\.sql$`，不符合的文件（包括 `._*.sql`）会在执行任何 SQL 前按文件名明确报错并拒绝启动，不会跳过；`.dockerignore` 已排除 `._*` 与 `**/._*`（含子目录），Docker 构建不会带入这类文件。出现该错误时应重新打包干净源码，不放宽迁移校验，也不删除数据库。

构建顺序固定为前端在前、Go 在后。若 `npm ci` 或 `npm run build` 失败，不会继续生成 Go 二进制。

## 3. 单独 docker run（不用 Compose 时）

推荐使用前文的 Compose 入口。以下 `docker run` 是自定义部署的最小骨架，不会读取 `.env`；它假定 `/srv/crc/server.yaml` 的 URL、模型等非秘密字段使用字面值。若挂载的是 `server.docker.yaml` 或其他带 `${NAME}` 的配置，必须把这些变量逐一传入容器。

创建命名卷并准备真实配置：

```bash
docker volume create crc-data
```

卷名 `crc-data` 是刻意保留的兼容名称；继续使用同名卷才能复用已有数据库。产品改名不迁移该卷。

秘密从部署环境注入，不要写进镜像、Compose 文件或命令历史。以下示例仅用于首次生成；任一步失败时停止，不使用部分结果：

```bash
set +x
REVIEW_MASTER_KEY="$(openssl rand -base64 32)" &&
REVIEW_ADMIN_TOKEN="$(openssl rand -hex 32)" &&
TRIBUNAL_SESSION_KEY="$(openssl rand -base64 32)" &&
export REVIEW_MASTER_KEY REVIEW_ADMIN_TOKEN TRIBUNAL_SESSION_KEY
```

启动容器：

```bash
docker run -d --name tribunal \
  --restart unless-stopped \
  -p 127.0.0.1:8080:8080 \
  -e REVIEW_MASTER_KEY \
  -e REVIEW_ADMIN_TOKEN \
  -e TRIBUNAL_SESSION_KEY \
  -v crc-data:/app/data \
  -v /srv/crc/server.yaml:/app/config/server.yaml:ro \
  tribunal:local --config /app/config/server.yaml
```

检查：

```bash
docker logs tribunal
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
docker inspect --format '{{.State.Health.Status}}' tribunal
```

注意：

- 必须覆盖默认 `--config`。镜像内的 `server.example.yaml` 只用于烟测，不是生产配置，也没有 `providers` 和 `profiles.default.provider`，不能执行真实评审。
- 启用模型 provider 时，还要传入配置中 `api_key_env` 指定的变量，例如 `-e LLM_API_KEY`。复用 `server.docker.yaml` 时还需 `-e TRIBUNAL_PUBLIC_URL -e GITLAB_URL -e LLM_PROTOCOL -e LLM_BASE_URL -e LLM_MODEL`；这些值都需先在宿主机环境中设置。启用其注释的 `secondary` provider 后，还要按实际使用的变量名传入 `LLM_SECONDARY_PROTOCOL`、`LLM_SECONDARY_BASE_URL`、`LLM_SECONDARY_MODEL` 和 `LLM_SECONDARY_API_KEY`；第三个 provider 同理，传入其 `api_key_env` 和模板变量。不要仅传入三个平台秘密就把它当作完整评审部署。
- 此示例按默认数据路径挂载 `/app/data`；自定义 `storage.dsn` 或 `workspace.root` 时还须持久化相应路径和挂载。删除数据卷会丢失其中的数据库或工作区；没有数据库备份时已保存的项目凭据无法恢复。
- 命名卷为空时会继承镜像内 `/app/data` 的属主 `10001:10001`。绑定挂载宿主机目录时，先修正属主：
  ```bash
  sudo install -d -o 10001 -g 10001 -m 0700 /srv/crc/data
  ```
  然后用 `-v /srv/crc/data:/app/data` 启动。
- 环境变量对 Docker 管理员可见。生产环境应由 secret manager 注入，并限制 Docker API 访问。应用只读取环境变量，不读取 `*_FILE` 形式，因此不能直接把 Docker secret 文件交给应用。
- 不要给容器挂载 Docker socket，也不要让多个服务实例共用同一个数据卷。

## 4. 必须持久化的秘密

| 变量 | 要求 | 丢失或轮换的影响 |
|---|---|---|
| `REVIEW_MASTER_KEY` | base64，解码后恰好 32 字节 | 用于解密已保存的项目令牌和 webhook secret。丢失后旧凭据无法解密，需要恢复旧 key 或重新登记项目。 |
| `REVIEW_ADMIN_TOKEN` | 至少 32 字节 | 平台管理面的 bootstrap Bearer 令牌，不授予项目业务数据访问。轮换由部署方更新环境变量并重启；重启后旧客户端立即失效。 |
| `TRIBUNAL_SESSION_KEY` | base64，解码后至少 32 字节 | 用于签名会话 cookie、OAuth state，并派生 CSRF token。浏览器会话持久化在 SQLite；固定该值时可跨重启继续使用未过期会话。未设置或恰好为空字符串时回退旧名；旧名也未配置时每进程随机生成并输出告警，重启后旧 cookie 失效。非空但只含空白（去除空白后为空）是非法值，启动失败，不回退旧名，也不生成临时 key。轮换该值会让所有现有浏览器会话失效。 |

新部署生成密钥时，使用[私有临时文件步骤](agent-deployment.md#2-准备配置)，不要将生成的秘密打印到终端或日志。已有部署必须保留原值，不能在恢复时重新生成。

`secrets.master_key_env` 和 `auth.bootstrap_token_env` 可以改名；改名后实际环境变量也要对应修改。

`REVIEW_MASTER_KEY` 必须跨升级、重启和回滚保持不变。备份数据库时同时备份该 key；只有数据库而没有 key 无法解密项目凭据或已迁移的 MCP 配置。`TRIBUNAL_SESSION_KEY` 也应持久化；固定 key 且复用同一 SQLite 数据卷时，重启后浏览器会话仍可继续使用。

## 5. OAuth（可选）

默认不启用 OAuth：API 客户端访问 `/auth/login` 返回 503，控制台登录页隐藏登录按钮并提示配置，Bearer 认证仍可用。`config/server.example.yaml` 中提供了注释模板；启用时取消 `oauth` 映射的三行注释（`oauth:`、`client_id_env:`、`client_secret_env:`），并导出对应环境变量。

GitLab 侧（每环境固定一个应用，先查重再创建）：

1. **查重**：按固定应用名与回调 URI 查已有应用。生产用 `tribunal`，测试环境用 `tribunal-dev`。实例级应用可用管理员 `GET /api/v4/applications` 列出；该接口只返回 owner 为空的实例级应用，字段为 `id`、`application_id`、`application_name`、`callback_url`、`confidential`、`scopes`，不含 secret。用户级应用只能由 owner 本人枚举：`GET /api/v4/user/applications`，或在 GitLab 的 `/-/profile/applications` 页面核对；管理员 `GET /api/v4/applications` 看不到用户级应用，`GET /api/v4/users/:id/applications` 在 19.5 返回 404，不要依赖。
2. **命中即复用**：沿用该应用的 client ID 和 client secret，经 `GITLAB_OAUTH_CLIENT_ID`、`GITLAB_OAUTH_CLIENT_SECRET` 注入，不新建应用。回调变化时编辑既有应用的 Redirect URI，固定为 `https://<公开域名>/auth/callback`。
3. **未命中才创建**：先取得用户明确同意，再创建应用；应用名用固定名，Redirect URI 填 `https://<公开域名>/auth/callback`，scope 只选 `read_user`。
4. 保存 client ID 和 client secret；secret 只写入受控环境变量，不落入仓库、YAML 或聊天记录。

配置侧：

```yaml
server:
  public_url: "https://review.example.internal"

auth:
  oauth:
    client_id_env: GITLAB_OAUTH_CLIENT_ID
    client_secret_env: GITLAB_OAUTH_CLIENT_SECRET
  bootstrap_admins: []
```

容器环境：

```bash
export GITLAB_OAUTH_CLIENT_ID="..."
export GITLAB_OAUTH_CLIENT_SECRET="..."
```

宿主机导出的变量不会自动进入容器。启用 OAuth 时，`docker run` 必须增加 `-e GITLAB_OAUTH_CLIENT_ID -e GITLAB_OAUTH_CLIENT_SECRET`，否则容器看不到这两个变量，配置校验会失败。使用不带值的 `-e NAME` 时，Docker 从当前 shell 取值。

```bash
docker run -d --name tribunal \
  --restart unless-stopped \
  -p 127.0.0.1:8080:8080 \
  -e REVIEW_MASTER_KEY \
  -e REVIEW_ADMIN_TOKEN \
  -e TRIBUNAL_SESSION_KEY \
  -e GITLAB_OAUTH_CLIENT_ID \
  -e GITLAB_OAUTH_CLIENT_SECRET \
  -v crc-data:/app/data \
  -v /srv/crc/server.yaml:/app/config/server.yaml:ro \
  tribunal:local --config /app/config/server.yaml
```

说明：

- `server.public_url` 必须是 GitLab 能访问的外部地址，并且与 OAuth Application 的 Redirect URI 同源。应用固定使用 `public_url + /auth/callback`。
- `read_user` 是登录所需的最小 scope；应用调用 GitLab `/api/v4/user` 获取用户名。
- `bootstrap_admins: []` 不通过配置授予平台管理员标签，已有数据库授权仍然生效。需要通过配置授予时，先向用户确认实际 GitLab 数字用户 ID 和授权，再填写 `id:<GitLab 用户 ID>`；该写法只按 ID 匹配，GitLab 改名不影响。用户 ID 可在 GitLab 个人资料页或 `GET /api/v4/users?username=<name>` 查到。也兼容旧写法 GitLab **用户名**（不区分大小写，已弃用，见下文迁移步骤）：该用户名第一次以 admin 身份登录或访问时，Tribunal 把它绑定到当时的 GitLab 用户 ID 并写入 `admin_bindings`；之后其他账号即使改名为同一用户名，也不会从该配置获得管理员角色，日志记录 `bootstrap admin username is bound to another GitLab user`。未被禁用且匹配配置或数据库授权的用户获得平台 `admin` 标签；其他登录用户为 `viewer`。配置不会创建 GitLab 账号；它授予的平台管理员标签会让拥有本地用户 ID 的管理员隐式管理全部已登记项目，其他用户的项目权限仍需 `project_grants`。
- 用户名绑定是首次使用即信任：升级前若该用户名已被他人占用，第一个登录的账号会拿到绑定。升级后请确认绑定正确（`SELECT username, user_id FROM admin_bindings;`），或直接改用 `id:` 写法。管理员 GitLab 账号重建、需要重新绑定时，先停服务，执行 `DELETE FROM admin_bindings WHERE username = '<小写用户名>';`，再启动并让正确账号登录；改用 `id:` 写法则不需要这一步。
- 每个用户最多保留 10 个浏览器会话，再次登录会淘汰该用户自己最旧的会话，不影响其他用户；被淘汰的会话即使 cookie 签名仍有效且未过期，也会返回 401 `session_evicted`（区别于 `session_expired`），控制台提示已在其他登录中被替换。全局 4096 个会话只是存储兜底，触发时先淘汰非管理员的最旧会话，只有剩下的会话全部属于管理员时才淘汰管理员的会话。角色合并当前 `bootstrap_admins` 与数据库授权；用户名写法的管理员要等第一次使用、完成绑定之后才算管理员。
- OAuth 配置存在时，`client_id_env` 和 `client_secret_env` 必须同时设置，且两个环境变量都必须非空；`server.public_url` 必须是非空的绝对 HTTP(S) 地址，否则启动校验失败。
- `REVIEW_ADMIN_TOKEN` 与 OAuth 相互独立；没有浏览器会话时仍可用它调用用户、授权和系统配置等平台管理 API。它没有用户 ID 和项目 grant，不能读取项目业务数据；轮换由部署方更新环境变量并重启。
- 真实 OAuth 登录已在已验证快照的隔离测试实例验证；未单独复测其他生产 IdP 或所有设备场景。

### 固定 GitLab 身份：每实例一个 bot、每环境一个 OAuth 应用

维护约定：**一个 GitLab 实例固定一个 bot 账号，一个环境固定一个 OAuth 应用**，测试环境最多再额外一套。全新实例按本节创建；已有实例按本节做一次性收敛。重建、换端口或重复部署都不得再新增 bot 账号或 OAuth 应用。下面的 GitLab 写操作必须先取得用户明确授权；本节只给规程，不在文档交付中执行。

**命名约定**

- bot 用户名：生产用 `tribunal`，测试环境需要与生产隔离时用 `tribunal-dev`。用户名短、可被 @，创建后不再变更。
- OAuth 应用名：生产用 `tribunal`，测试环境用 `tribunal-dev`。应用名是查重约定，不随端口、域名或部署次数变化。
- 回调 URI 统一为 `<TRIBUNAL_PUBLIC_URL>/auth/callback`；公开地址变化时只编辑既有应用，不新建。
- 凭据按用途分离：bot 用自己的 PAT，项目接入与 hook 生命周期用 provisioning PAT；两者分别由 `gitlab.bot_token_env`、`gitlab.provisioning_token_env` 间接指向，不写值。建议变量名分别为 `GITLAB_BOT_TOKEN`、`GITLAB_PROVISIONING_TOKEN`。

**环境台账（只记变量名与占位，不记凭据值）**

| 环境 | GitLab 实例 | bot 用户名 | OAuth 应用名 | 回调 URI | client ID/secret 的 env 变量名 | bot PAT 的 env 变量名 | provisioning PAT 的 env 变量名 |
|---|---|---|---|---|---|---|---|
| 生产 | `<GITLAB_URL>` | `tribunal` | `tribunal` | `<TRIBUNAL_PUBLIC_URL>/auth/callback` | `GITLAB_OAUTH_CLIENT_ID` / `GITLAB_OAUTH_CLIENT_SECRET` | `GITLAB_BOT_TOKEN`（由 `gitlab.bot_token_env` 指向） | `GITLAB_PROVISIONING_TOKEN`（由 `gitlab.provisioning_token_env` 指向） |
| 测试 | `<GITLAB_URL>` | `tribunal-dev`（不需要隔离时复用生产一套） | `tribunal-dev` | `<TRIBUNAL_PUBLIC_URL>/auth/callback` | `GITLAB_OAUTH_CLIENT_ID` / `GITLAB_OAUTH_CLIENT_SECRET` | `GITLAB_BOT_TOKEN`（由 `gitlab.bot_token_env` 指向） | `GITLAB_PROVISIONING_TOKEN`（由 `gitlab.provisioning_token_env` 指向） |

每环境恰好一套。同一环境出现第二个账号或第二个应用，即视为收敛未完成；先按下面的旧资源处置查清并复用或清理，不得再新建。

#### 一次性收敛：bot 账号

1. **先升级**：GitLab 19.5.1 存在严重 RCE（CVE-2026-110264），先把实例升级到 19.5.4 或更高。升级是独立运维项，另行授权。
2. **确认 service account 能力**：在 GitLab CE 19.5.5 上核对（`GET /api/v4/version` 返回 `enterprise=false`）。CE 自 19.0 起提供 service account；官方文档写的 Free 18.11 GA 不能直接套用到 CE 二进制，CE 18.11 没有该功能。CE/Free 全实例上限 100 个（源码 `LIMIT_FOR_FREE=100`），付费 EE 无此限制；先调 `GET /api/v4/service_accounts` 核对现有数量，已存在目标用户名时直接复用，不要重复创建。
3. **创建账号**：管理员调 `POST /api/v4/service_accounts`。字段全部可选：`name`（默认 `Service account user`）、`username`（省略则自动生成 `service_account_<hash>`；自定义遵循全局用户名规则：2–255 字符，只含字母数字与 `_-.`，不能以 `_-.` 开头）、`email`、`external`（默认 `true`，不影响加成员或调 API）。固定传 `username` 为 `tribunal`（测试环境 `tribunal-dev`）。创建后用 `GET /api/v4/service_accounts` 和 `GET /api/v4/users?search=tribunal` 核对；用户名全局唯一，已存在时复用，不要重复创建。
4. **上传头像**：推荐管理员走 `PUT /api/v4/users/:id` 的 multipart 字段 `avatar`（源码类型 `WorkhorseFile`，文档未标大小上限）。账号本人也可用 `PUT /api/v4/user/avatar`（GitLab 17.0+，只改当前认证用户），该路径限制 ≤200KB、建议 192×192；service account 需先有自己的 PAT 才能调，因此不作为首选。头像公开可见，不要使用含内部信息的图片。
5. **授予权限**：最终模型是**只读 bot**。调 `POST /api/v4/groups/:id/members` 或 `POST /api/v4/projects/:id/members`，传 `user_id` 与 `access_level=20`（Reporter）。Reporter 能读代码、MR 与 diff，发 note 和行内 discussion，并 resolve 自己的线程；不能 push、管理成员、创建 webhook 或写 commit status。组的 Reporter 会继承到全部子组和项目；个人命名空间下的项目不在顶层组里，需要逐项目加 Reporter。CE 没有实例级只读角色（Auditor 属 EE Premium/Ultimate，custom roles 属 EE Ultimate），所以「根级只读所有项目」只能通过给这些项目所属的顶层组添加 bot 的 Reporter 成员身份实现。不要授予实例管理员或 Maintainer；webhook 由下一节的高权限凭据代建。
6. **代发 PAT**：实例级 service account 走 User tokens API：管理员 `POST /api/v4/users/:id/personal_access_tokens`，`name` 必填，`scopes` 必填（用 `["api"]`），`expires_at` 可选（`YYYY-MM-DD`）。token 只在创建响应中返回一次，立即写入受控 env。有效期受 `max_personal_access_token_lifetime` 限制，默认 365 天；CE 没有 service account 专用的免过期开关，沿用通用 Require expiration 设置。self/rotate 默认 1 周，同一 token 族复用会触发吊销；因此创建时显式设置到期日并登记监控，不让 bot 走默认 1 周的 self/rotate 流程；轮换时先生成新 token、更新 env 并重建验证，再处理旧 token，不重复使用旧值。bot PAT 仍用 `api` scope，但 Reporter 角色限制其实际能力；provisioning PAT 与 bot PAT 是两枚不同凭据、不同用途，台账分行记录，不共用。
7. **写配置**：把用户名写进 `gitlab.bot_usernames`（精确匹配、区分大小写，按 GitLab 返回的 `username` 填写）。共享 bot 必须写入，否则自触发过滤与 `@` 唤醒都不生效。PAT 不写进配置：`gitlab.bot_token_env` 的值是**环境变量名**（语义同 `secrets.master_key_env`），PAT 值放进该变量；变量来源必须是权限 `600` 且被 gitignore 的 env 文件或受控密钥管理器，不写入 YAML、镜像、仓库或聊天。
8. **验证**：用该 PAT 调 `GET /api/v4/user`，确认身份是台账中对应的 bot 用户名。获授权后用 provisioning 凭据完成一次项目接入与 hook 代建，再在试点 MR 触发评审，确认评论作者是共享 bot，且 Tribunal 不把自己的评论当作新命令再次触发。

GitLab 官方参考：[Service accounts](https://docs.gitlab.com/user/profile/service_accounts/)、[User applications API](https://docs.gitlab.com/api/user_applications/)、[Applications API](https://docs.gitlab.com/api/applications/)、[Users API](https://docs.gitlab.com/api/users/)、[User moderation](https://docs.gitlab.com/administration/moderate_users/)。

**共享额度的爆炸半径**

- Notes API 限流为 300 次/分钟/用户，配额按用户计算且跨项目共享。所有项目改用同一个 bot 后，一个项目的高频评论或状态更新会消耗其他项目的配额；共享不会让配额相加。
- 控制并发和评论频率，避免逐条高频更新；出现 HTTP 429 时先降频并核对是否有重复发布。高流量实例可向 GitLab 管理员申请白名单或提高限额，具体范围按实际部署决定；隔离前不要让单个项目独占触发。

**内网回调与 webhook 自动停用**

- GitLab 默认拒绝向内网接收地址投递 webhook；需要管理员在设置中放行内网回调网段，放行范围按实际出口最小化。
- 连续 4 次或累计 40 次失败后 GitLab 会自动停用 webhook。共享 bot 不改变阈值；同一回调 URL 服务多个项目时，按项目分别核对 hook 的 Recent events。

#### webhook 代建凭据

只读 bot 不能创建或维护 webhook，接入阶段改用独立的高权限凭据代建：

- **配置**：`gitlab.provisioning_token_env` 的值是**环境变量名**（语义同 `gitlab.bot_token_env`、`secrets.master_key_env`），不是令牌值；它指向一枚只用于项目接入与 hook 生命周期管理的高权限凭据（管理员或 Maintainer PAT）。
- **代建**：注册时 Tribunal 用它调 `POST /api/v4/projects/:id/hooks` 创建 hook，bot 不参与。hook 是**项目配置**而不是用户凭据（源码 `ProjectHook` 没有 creator 关联），代建后的投递与评审只依赖 bot 自身的读代码与评论权限；hook 的修改和删除仍需该高权限凭据。
- **与 bot PAT 分离**：provisioning PAT 和 bot PAT 是两枚不同凭据、不同用途，环境台账分行记录，不共用。
- **安全**：凭据放在权限 `600` 且被 gitignore 的 env 文件或受控密钥管理器；使用短有效期并登记到期监控，控制台或 `GET /api/v1/settings` 的 `provisioning_credential_state` / `provisioning_credential_expires_at` 可查看到期时间与健康状态；变量名加入 MCP 的 `DeniedEnv` 拒绝清单，禁止被 stdio MCP 子进程继承；不得用于评审读写或日常评论。
- **共享模式的能力边界**：bot 只有 Reporter，GitLab 不允许其写 commit status（`create_commit_status` 需要 Developer+），因此共享模式下 commit status 降级为不发送；评审结果仍通过 MR 注记与行内 discussion 呈现。创建 webhook、管理成员等操作仍需 provisioning 凭据或项目 Maintainer。

#### 旧资源处置

- **旧的项目级 bot 用户**（形如 `project_<项目ID>_bot_<哈希>`）：停用（block），不删除。先完成共享凭据切换并在试点项目验证通过，再逐项目确认没有配置、env 或触发器仍引用旧 bot，然后调 `POST /api/v4/users/:id/block`（201）。block 后注记与成员关系保留、不匿名化；PAT 认证被拒但不会被 revoke，unblock（`POST /api/v4/users/:id/unblock`）后未过期即可恢复；副作用是该用户的 pipeline 被丢弃、schedules 被禁用。官方停用 project access token 的路径是 `DELETE /api/v4/projects/:id/access_tokens/:token_id`；最后一个 token 撤销或过期后，GitLab 默认 30 天后删除该 bot 用户——要保留历史归属，就不要撤销其最后一个 token。删除用户会转移或丢失贡献归属且不可逆，禁止直接删除。
- **重复的 OAuth 应用**：先出预览清单，字段包括应用名、`application_id`、回调 URI、实例级/用户级、scopes、是否被任何环境的 env 引用。用户级应用只能由 owner 本人枚举和删除：`GET /api/v4/user/applications`、`DELETE /api/v4/user/applications/:id`（204）；管理员 `GET /api/v4/applications` 只列实例级应用且不含 secret，`DELETE /api/v4/applications/:id` 对用户级应用返回 404，GraphQL 也没有对应 mutation。删除会级联删除该应用已发放的 access/refresh token 并撤销 consent（使用方立即 401），但不影响 GitLab Web 登录会话。清单经用户确认后，只删除未被任何 env 引用的精确重复项，每环境保留一个固定应用；删除前再次确认目标不是当前生效应用。
- 已有实例已按本节完成收敛：旧 bot 已 block、孤儿用户级应用已删除。具体账号与应用 ID、执行时间和回读结果只记内部台账，公开文档不写实例值。

### bootstrap_admins 用户名写法弃用与迁移

用户名写法已弃用，计划在下一个大版本（v2.0.0）移除；在此之前保持兼容。服务启动时，每个用户名条目记一条 `WARN`，消息为 `auth.bootstrap_admins username entry is deprecated ...`。日志含条目在列表中的序号 `index`（从 0 开始）以及绑定状态或替代值，不含用户名：

- 该用户名已在 `admin_bindings` 绑定：日志带 `replacement=id:<N>`，把第 `index` 个条目直接替换成这个值即可，权限不变。
- 尚未绑定：日志带 `binding=none`。用 `GET <GITLAB_URL>/api/v4/users?username=<name>` 或 GitLab 个人资料页查到用户 ID 后写成 `id:<N>`；该用户登录过 Tribunal 的话，也可以用 `tribunalctl users list` 查 ID。
- 读取绑定失败：日志带 `binding=unavailable`，按上一条手动查 ID。

核对告警时，改完配置执行 `docker compose up -d --force-recreate`，只看新容器启动后的日志；告警在 `storage opened` 之后、`server listening` 之前出现，每个用户名条目一条。

替换后重启服务，确认启动日志不再出现这条告警。`admin_bindings` 里的旧行不影响 `id:` 条目，可以保留。

## 6. 健康检查与 HTTPS 反向代理

应用端点：

- `GET /healthz`：进程存活检查，固定返回 `{"status":"ok"}`。
- `GET /readyz`：数据库可 ping 且 worker 已启动时返回 200；否则返回 503。容器 `HEALTHCHECK` 使用该端点。

反向代理必须终止 TLS，并且不要缓冲 SSE。SSE 端点为 `/api/v1/reviews/{id}/stream`，服务端已发送 `X-Accel-Buffering: no`，但代理侧仍应显式关闭缓冲。nginx 示例：

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header Connection "";
    proxy_buffering off;
    proxy_cache off;
    proxy_read_timeout 1h;
}
```

- `proxy_buffering off` 关闭缓冲；`proxy_cache off` 避免缓存事件流。
- `proxy_read_timeout` 要覆盖最长评审时间；SSE 每 15 秒发送心跳，但代理不应在评审结束前断开。
- 并发 SSE 连接按用户和总量设上限（默认每用户 4、全局 64），超限在建立连接前返回 429 `stream_limit_exceeded`；可用 `limits.stream_max_per_user` / `limits.stream_max_concurrent` 调整。每个连接的空闲轮询只读一行工作流状态，节点、发现与发布数据仅在其变更后重新读取；鉴权结论最多复用 10 秒，经 API 撤销会话、token、grant 或角色时立即失效并在下一次轮询关闭流。代理侧不要再叠加更高的连接上限，以免把 429 变成排队。
- 若使用 OAuth，`server.public_url` 必须是 HTTPS；应用据此设置安全 Cookie。
- 只将 `8080` 绑定到本机或内网，由反向代理暴露 HTTPS。不要把明文管理接口直接暴露到公网。
- `/healthz` 不检查数据库，适合存活探测；`/readyz` 才适合就绪探测和流量接入。
- 镜像的 `HEALTHCHECK` 固定请求 `127.0.0.1:8080`。推荐保持容器监听 8080，仅通过 `TRIBUNAL_HTTP_PORT` 修改宿主机映射。自定义容器内监听端口时，`docker run` 用 `--health-cmd` 覆盖；Compose 则需同步修改服务的 `healthcheck.test`、`ports` 和应用 `server.listen`，不能把 `--health-cmd` 直接传给 Compose。

## 7. SQLite 一致性备份与恢复

数据库启用 WAL。运行中只复制数据库文件会漏掉 `-wal`/`-shm`，不是一致备份。先核对生效的 `storage.dsn` 和 `workspace.root`，包括配置合并、环境变量展开及相对路径解析，并核对容器的全部实际挂载及其来源、目标和覆盖关系；不要只看示例 YAML 或 Compose 文件。所有布局的备份位置都不得位于任何数据挂载来源内，需检查实际路径、符号链接和挂载别名。检查时不要输出环境变量或秘密。

`workspace.root` 的相对路径，以及 `storage.dsn` 中 SQLite 普通文件名或相对 `file:` URI 的路径，均按服务器进程的实际工作目录解析，不是配置文件所在目录。镜像默认工作目录为 `/app`，但 `docker run -w` 或 Compose `working_dir` 可以覆盖；必须核对运行时实际工作目录、解析后的文件和工作区位置及全部挂载。例如工作目录为 `/srv/tribunal` 时，`file:data/review.db` 和 `data/workspaces` 分别指向 `/srv/tribunal/data/review.db` 和 `/srv/tribunal/data/workspaces`。

以下 `docker compose cp`、`docker cp` 和单卷恢复示例**仅适用**这些条件全部成立时：生效数据库路径是 `/app/data/review.db`，工作区根目录是 `/app/data/workspaces`，两者及各工作区目录解析后的实际位置都位于同一个 `/app/data` 持久化数据挂载中，且没有其他数据挂载，也没有任何遮盖该目录的重叠挂载（包括嵌套的配置或秘密挂载）。`/app/data` 外的配置和秘密非数据挂载可以保留。

自定义路径、分离卷或额外/重叠数据挂载的部署不要执行这些默认命令。按实际布局操作：

1. 确认数据库、工作区及嵌套挂载的实际来源，并记录备份项与挂载目标的对应关系；无法确定时停止并排查。
2. 停止服务及所有其他写入进程，在整个备份期间保持停止。分别备份 `storage.dsn` 所指数据库、存在时的同名 `-wal`/`-shm`、`workspace.root` 及其中每个工作区目录，包括嵌套挂载实际提供的内容；核对各挂载来源，不能把缺失的目录当成空目录。另行安全备份实际配置和密钥。
3. 恢复前确认备份完整且已校验，并先确定全部恢复目标及挂载覆盖顺序。为各数据部分新建匹配自定义布局的空卷或空目录，分别恢复到正确位置并核对，不能覆盖旧数据或混入其他 WAL。按实际服务进程的 UID/GID 设置每个数据挂载及嵌套挂载的所有权和目录权限；默认镜像为 `10001:10001`，自定义 `user` 时以实际身份为准。启用 rootless 或用户命名空间时，还需按容器与宿主机的 UID/GID 映射设置宿主机属主。全部恢复和校验完成后才可按下文隔离要求启动恢复副本；不要启动旧服务。

默认布局示例先准备 `/srv/crc` 并限制备份访问；该目录是部署方自有的兼容路径，不随产品改名迁移。确认该目录及将创建的 `BACKUP_DIR` 不在任何数据挂载来源内；检查符号链接、实际路径和挂载别名，若不能确认则停止，另选独立位置并相应修改下面的 `mktemp` 路径，避免复制到源数据内。先停止使用相同数据的其他写入进程，并在整个备份期间保持停止；无法保证一致时停止并排查。按部署类型只选下面一种命令。每步均需成功：停服、创建目录或复制失败时立即停止并排查，不得启动服务。复制成功不等于备份已验证；还需核对数据完整性、数据库和工作区，并安全备份实际配置和秘密。

### Compose 停机备份

仅在符合上面的默认配置与挂载前提时，在原 Compose 项目的仓库根目录执行；如果部署时指定了 `-p` 或自定义 Compose 文件，所有命令必须使用相同的项目名和文件。保留原容器，不能先执行 `docker compose down`：

```bash
docker compose stop review &&
  BACKUP_DIR="$(mktemp -d /srv/crc/backup-XXXXXXXX)" &&
  docker compose cp review:/app/data/. "$BACKUP_DIR/"
```

### 单独 docker run 停机备份

此命令只适用于符合上面默认配置与挂载前提、第 3 节名为 `tribunal` 的独立容器，不适用于 Compose 的 `review` 服务：

```bash
docker stop tribunal &&
BACKUP_DIR="$(mktemp -d /srv/crc/backup-XXXXXXXX)" &&
docker cp tribunal:/app/data/. "$BACKUP_DIR/"
```

两种备份命令均保持旧服务停止。备份、恢复和升级期间不要重新启动旧服务。

目录中至少包含：

- `review.db`
- `review.db-wal`（若存在）
- `review.db-shm`（若存在）
- `workspaces/`（原数据中存在时）

`workspaces/` 包含项目 checkout、运行目录（`runs/`）、评审期间临时存在的目标图谱目录（`graphs/`，评审结束即删除，崩溃遗留的由 run cleanup 回收）和上下文文件，属于恢复所需数据；上下文文档的元数据同时记录在数据库中。停止容器后复制的数据库与工作区处于同一静止时间点。备份中没有 `workspaces/` 时，先确认原数据确实没有该目录，不能把复制不完整当成空工作区。

### 校验备份

所有布局都须核对备份中的数据库、工作区和全部文件是否完整。将备份数据库及同一快照中存在的同名 `-wal`/`-shm` 一起复制到隔离的受控副本，在宿主机或受控临时工具中对该副本执行 `PRAGMA integrity_check;`，结果必须只有 `ok`；仅有 `ok` 不能证明快照完整。副本及所在目录需允许写入，以便 SQLite 处理 WAL；不要使用 `immutable=1`，它可能忽略 WAL 并在缺少已提交数据时仍返回 `ok`。不得只检查主数据库而忽略 WAL；不要在原始备份上运行检查，SQLite 打开文件可能修改数据库或 WAL。检查失败、结果不是 `ok` 或无法确认完整性时，停止并排查，不得继续升级或恢复。运行镜像不含 SQLite 命令行，不需要为此安装。

### 恢复

确认选定的备份完整且已校验，将 `BACKUP_DIR` 设为该目录，并将 `RESTORE_IMAGE` 设为与快照匹配的镜像 tag 或 digest。按原部署类型停止旧服务：Compose 使用 `docker compose stop review`，独立容器使用 `docker stop tribunal`。确认旧服务已停止并保持停止，保留旧容器和旧卷，直到新容器验收通过。

先在独立于恢复目标的全新空卷或目录中复制该快照，按实际布局、配置和 UID/GID 准备一次性验证副本。使用与快照匹配的镜像和主密钥，在完全断网且无入口的环境中启动该副本（独立 Docker 容器可使用 `--network none`，不要发布端口），在容器内按实际监听地址检查 `/readyz`，核对工作区及待处理任务，并按[回退计划](delivery-readiness.md#回退触发与操作计划)核对既有外部副作用。启动可能修改数据库、运行任务或执行迁移；验证副本不能作为恢复目标或覆盖原始备份。验证失败或无法隔离时停止并排查。验证通过后，仍须从原始备份重新复制到新的恢复目标并完成下述校验，不能复制验证副本中已改变的数据。

启动恢复目标前隔离入口并阻断 GitLab、OAuth 和模型 provider 出站；核对完成并获得授权前不要解除限制。下面的目标启动命令不会自行设置这些隔离规则。

所有布局在复制到恢复目标后、启动恢复副本前，还须核对恢复目标与备份中的数据库、工作区和全部文件是否一致，并将恢复目标中的数据库及同一快照中存在的 `-wal`/`-shm` 一起复制到新的受控副本，按上一步再次执行 `PRAGMA integrity_check;`。不要在实际恢复目标上运行检查。校验失败或无法确认完整性时停止并排查，不得启动。

以下单卷示例仅适用于上述默认配置和挂载前提，且恢复时的生效配置和挂载也必须符合该前提，服务使用默认 UID/GID `10001:10001`；自定义布局或运行身份按上面的步骤分别恢复并调整所有权，不要先执行此示例。恢复到新建的空卷，不把备份覆盖到旧数据目录。`docker cp` 和 `cp` 都会合并目录；旧 WAL 或工作区文件若残留，可能与备份不匹配。先复制数据：

```bash
[ -n "${BACKUP_DIR:-}" ] && [ -f "$BACKUP_DIR/review.db" ] &&
  [ -n "${RESTORE_IMAGE:-}" ] &&
RESTORE_VOLUME="$(docker volume create)" &&
docker run --rm --user 0 --entrypoint sh \
  -v "$BACKUP_DIR:/backup:ro" \
  -v "$RESTORE_VOLUME:/restore" \
  "$RESTORE_IMAGE" -c 'cp -a /backup/. /restore/ && chown -R 10001:10001 /restore'
```

复制失败时停止并排查，不得继续。按上文完成断网快照副本验证、恢复目标的全部校验且隔离规则已生效后，才可执行下面的启动命令。该启动和后续健康检查示例还要求生效配置的 `auth.bootstrap_token_env` 为 `REVIEW_ADMIN_TOKEN`、`secrets.master_key_env` 为 `REVIEW_MASTER_KEY`、`server.listen` 为 `:8080`，并在当前 shell 安全导出与快照匹配的主密钥、bootstrap token 和 session key。若配置改了变量名或容器监听地址/端口，必须按实际配置更改容器的 `-e`、端口映射和健康检查；不能直接套用下面的启动及检查命令。示例用独立容器恢复，无论旧服务是否使用 Compose；确认宿主机端口 18080 未被旧服务或其他程序占用，必要时改用另一个空闲端口，不要和旧服务共用端口或数据卷。保持同一 shell 中的 `RESTORE_VOLUME` 和 `RESTORE_IMAGE`：

```bash
[ -n "${RESTORE_VOLUME:-}" ] && [ -n "${RESTORE_IMAGE:-}" ] &&
[ -n "${REVIEW_MASTER_KEY:-}" ] && [ -n "${REVIEW_ADMIN_TOKEN:-}" ] &&
[ -n "${TRIBUNAL_SESSION_KEY:-}" ] &&
docker run -d --name tribunal-restored \
  -p 127.0.0.1:18080:8080 \
  -e REVIEW_MASTER_KEY -e REVIEW_ADMIN_TOKEN -e TRIBUNAL_SESSION_KEY \
  -v "$RESTORE_VOLUME:/app/data" \
  -v /srv/crc/server.yaml:/app/config/server.yaml:ro \
  "$RESTORE_IMAGE" --config /app/config/server.yaml
```

任一步失败都不得继续启动恢复副本；检查并保留失败的卷供排查，不要覆盖旧卷。`/srv/crc/server.yaml` 是示例路径，需提前准备与快照匹配的实际配置；Compose 使用的配置和环境变量不会自动传给 `docker run`。若配置使用变量模板，必须按实际配置传入所需变量；复用 `server.docker.yaml` 所需的 GitLab、公开 URL 和模型变量见[单独 docker run](#3-单独-docker-run不用-compose-时)。启用 OAuth 时还要传入相应的客户端变量，以及配置引用的 `GITLAB_ADMIN_USERNAME`。

恢复后检查：

```bash
docker logs tribunal-restored
curl -fsS http://127.0.0.1:18080/readyz
```

恢复时使用与快照匹配的主密钥。启用 OAuth 或模型 provider 时，还要传入原容器使用的对应环境变量，包括已启用 secondary provider 时的四个 `LLM_SECONDARY_*` 变量；配置变更同样可能让恢复中的旧工作流被取消。一次性复制容器以 root 修正属主；服务容器仍以 `10001:10001` 运行。

在线备份替代方案：使用宿主机或临时工具执行 SQLite `.backup` / `VACUUM INTO`，并对备份库运行 `PRAGMA integrity_check;`。这只能保证数据库快照一致；生效的 `workspace.root` 及各挂载中的工作区仍需单独备份，二者不保证同一事务时刻。不要把“在线数据库备份”描述成数据库与工作区的原子备份。

镜像不安装 `sqlite3` 命令行工具。需要在线备份时在宿主机或受控临时环境中执行，不要为了备份给运行时镜像增加长期依赖。

## 8. 升级与回滚

迁移文件编译在二进制内，服务启动时自动执行；只应用尚未执行的版本，没有 down migration。升级前必须备份。

迁移先于主密钥校验：启动时先由 `sqlite.Open` 应用全部未应用的 schema 迁移和启动回填，然后用已有密文校验主密钥。格式正确但错误的主密钥也会先完成本次启动待应用的迁移再被拒绝启动；改回正确的主密钥重启即可继续，但如果放弃本次升级、换回旧镜像，必须按第 7 节恢复升级前的一致性快照并用匹配的旧程序启动，不能只替换镜像。详见[主密钥不匹配时拒绝启动](#主密钥不匹配时拒绝启动)。

### 行内讨论意图迁移（v1.2.0）

`0022_discussion_intents` 在发送行内讨论前保存项目、MR、发布键和未知状态。它不保存 token 或讨论正文，也不把未知意图当作已发布记录。取得有效创建响应后保存远端 ID；如果响应丢失，只能用当前 token 的机器人身份在对应项目和 MR 中找到唯一的首条匹配标记来确认。没有匹配、列表错误、多个匹配或身份不可用都不能证明远端没有收到请求；工作流保持待处理，重启、自动重试和手动重发均不会绕过此限制。明确收到未取消的 GitLab HTTP 400 时，按原有行为回退到总结评论。已保存的实际发现和证据不因未知结果而清除。

仅有已确认意图而没有讨论发布记录时，远端 ID 不证明讨论由哪个工作流发送，也不证明正文与当前问题一致。对没有工作流标记的历史讨论，同一工作流重试也无法证明这一点。服务保留意图以阻止重复创建，不补写归属不明的发布记录；当前问题的详情留在摘要中并提示历史讨论内容无法确认。缺少正文哈希的旧指纹发布记录也不能作为内容一致的证明，不会被改写；自 #487 起，带位置键的发布记录由位置键和本 bot 首条 finding marker 证明归属，缺少正文哈希不再阻止原地更新，并会在下一次发布时补写哈希。

自 1.3.0 起，新的行内讨论正文末尾带隐藏标记行 `<!-- gitlab-ce-review:workflow id=<工作流ID> -->`。恢复时若意图已有远端 ID（或经唯一的发现标记找回），服务会重新读取该讨论；仅当作者是当前机器人用户，且正文（忽略首尾空白和 CRLF）与现在为该发现渲染的、含本工作流标记的正文完全一致时，才采纳并补写发布记录，计数随之正确。自 #487 起，新行内讨论的发布键改为按 file+line+side 计算的位置键 `review.PositionPublishKey`，意图键随之使用位置键并在同一位置跨代次稳定；升级前写入的意图保留原指纹键。意图恢复仍要求正文与当前渲染一致，保守规则不变。读取失败时发布保持可重试，不会重复发送；内容已变、其他工作流、其他作者或缺少标记时仍按上述保守行为处理。旧版本发出的讨论没有该标记，不会被采纳，也不提供迁移。

升级时，迁移将现有讨论发布记录和已保存的可发布行内发现转为意图。旧发现缺少发布键时，保守地阻止该 MR 的未知键自动创建。迁移无法恢复升级前已删除的项目、工作流或发现，也无法发现没有留下本地记录的历史讨论；这些情况必须在升级前人工核查。为避免项目删除后重新注册造成重复，意图表保留项目 ID、MR IID、发布键和已确认的远端 ID；项目删除不会清除这些最小记录，但会在删除事务内将其标为必须重新核验。重新注册同一 ID 后，服务不会向新项目发布记录或 SSE 公开旧远端 ID；须通过当前 token 在当前项目和 MR 中找到唯一匹配的机器人标记，且远端 ID 与旧记录一致。ID 冲突时保留未知状态。

若意图长期未知，先核对原机器人身份、对应 GitLab 项目和 MR，以及带相同发布键的讨论。列表延迟时可在讨论可见后再次重试。多个匹配、标记被修改、机器人身份已变或发送前崩溃时，当前版本没有自动裁决或解除未知状态的接口；保留数据库和远端证据，联系维护人员处理。不要删除意图、伪造发布记录、强制重发或自动删除远端讨论。策略、MR 或代次已变化时，旧工作流不会以过期内容重发；其未知意图仍可阻止同键的新讨论。为避免把未知结果误报为终态失败，同一 MR 的其他取消、过期或错误路径也可能保持待处理。此机制仅覆盖行内讨论，不改变总结评论或其他 GitLab 写入的重试行为。

升级前按[第 7 节](#7-sqlite-一致性备份与恢复)停服备份并核验数据库、工作区、配置、密钥和镜像。`0022` 没有 down migration；回退需恢复匹配的完整旧快照和旧程序。恢复旧快照会丢失快照之后产生的意图，但不能撤回 GitLab 已收到的讨论，不能安全地直接重试这些发布。先隔离旧版本并核对远端和备份后的全部发布；无法证明结果时保持隔离。

意图预留在项目外发门禁放行后执行，并在独占连接上临时使用 `synchronous=FULL`；确认提交并恢复该连接原设置后才允许发送。门禁在放行前拒绝旧令牌时不会产生新意图，后续可用新令牌重试。放行并预留后发生崩溃或无法确认发送结果时，仍保留未知意图。非 WAL 或内存数据库不允许发送行内讨论。其余写入仍使用现有默认 `synchronous=NORMAL`。SQLite 的同步保障依赖操作系统、文件系统和存储设备正确执行同步；硬件故障、错误的同步实现、损坏的数据库或旧快照恢复仍可能丢失记录。无法保证这些情况绝不重复，必须隔离并核对远端。

### 仓库 Skill 授权迁移（v1.2.0）

`0021_repository_skill_authorizations` 新建独立授权表，不转换旧的块绑定。`0023_repository_skill_snapshot_sha256` 追加 `snapshot_sha256 TEXT NOT NULL DEFAULT ''`，两个迁移都不可回退。非空授权保存项目、目标分支、块、管理员核对的完整目标 commit SHA 和过滤后仓库 Skill 快照的 SHA-256；空授权清空两个 SHA。快照按相对 `.claude/skills` 的路径字节排序，逐文件依次计算路径长度、路径、内容长度和内容，长度为无符号 64 位大端序；空文件、二进制和名称变更都参与计算，错误信息不输出文件内容。存储写入使用版本比较，撤销也会产生新版本，过期写入不会覆盖已保存的撤销。授权写入重新发现同一目标 commit，并核对调用者明确提供的目标 SHA 和快照 hash；ignore 放宽、文件内容或名称变化时返回冲突且不修改记录。读取时无法证明目标 SHA 的授权会被拒绝；执行或应用时还要求非空授权带有格式有效的快照 hash，缺失或格式无效时拒绝。该 hash 由授权写入基于重新发现的结果核对，不能据此推断数据库外写入或完整端到端快照校验已经完成。评审运行时在执行前重新拉取目标分支 tip，要求它与授权记录的目标 SHA 相等，且快照的 SHA-256 与授权记录一致；分支移动、快照变化或无法验证时 fail closed 并需要重新授权。快照 SHA-256 只按项目 ignore 策略过滤，与授权写入同口径；MR diff 派生的排除集合（含 ignore 命中的路径、rename 两侧和被拒目录下的子路径）只决定哪些文件进入临时目录并挂载，不参与哈希比较。被排除的文件不落盘；未被排除的未授权 Skill 文件仍会写入临时目录，但不绑定、不挂载。MR 使任一已授权 Skill 目录下的文件被排除时，评审 fail closed，日志 `error_class=repo_skill_excluded_by_mr`，状态详情说明是该 MR 的改动导致无法使用已授权 Skill，重新授权同一目标 commit 不能解决。目标分支变更不会自动授权新 commit。

仓库 Skill 发现和授权 HTTP 路由已经注册：`GET /api/v1/admin/projects/{id}/repository-skills` 返回目标分支当前 tip、过滤快照 hash 和可用 Skill；`GET`/`PUT /api/v1/admin/projects/{id}/repository-skill-authorizations` 读取或按 revision 替换某个块的授权。需要平台管理员；管理员对已登记项目隐式具备 `manage`，不需要逐项目 grant。项目设置中的“允许仓库内 Skill”开启后，评审运行时只接受当前目标分支 tip 等于授权 commit、且过滤快照 hash 与授权记录一致的 `repo:` Skill；没有非空授权时不加载仓库 Skill。评审和 onboarding 执行器仍会拒绝没有已验证仓库来源的 `repo:` Skill。这不改变普通仓库文件评审的现有 ignore 规则，不构成对所有仓库文件的禁发保证。项目级外发门禁会使旧令牌失效，取消并等待已接入的发送结束，再提交策略或授权变更；超时不会提交变更，但旧令牌仍失效。该门禁只在本进程生效，也不能撤回远端已经收到的数据。恢复和发布会在原执行身份之外重新校验授权 revision、目标 SHA 和过滤快照 hash，并按 dossier 的排除证据重做被授权 Skill 目录的剔除检查；授权撤销、目标移动、快照变化或已授权 Skill 的文件被排除后不会续跑或重发，需要重新触发评审；剔除失败需先调整 MR，或由管理员调整授权后再重新触发。`0021` 升级前保存的非空授权没有快照 hash，读取路径会返回空值，执行路径必须拒绝；管理员可以按现有 revision 撤销，或在重新发现后重新授权。

启用前，必须验证项目级门禁覆盖每次外发及所有生效策略与授权写入，并核对它和工作区 lifecycle、内容、mirror、MR、workflow 锁的统一顺序；不能在已持有工作区内容锁时递归获取该锁。恢复与待发布结果必须验证完整授权、目标 SHA 和过滤快照身份。取消不能收回已经发送的内容，本服务的锁也不能阻止远端分支推送。

升级前按[第 7 节](#7-sqlite-一致性备份与恢复)停服并备份、核验数据库和工作区，另存配置、密钥与镜像 digest。`0021` 和 `0023` 都没有 down migration；回退必须恢复升级前完整快照和匹配的旧程序，不能只换镜像。若测试环境已经运行过 `0021`，启动时会追加 `0023`；已有的非空授权保留目标 SHA 和 revision，但快照 hash 为空，不能执行，只能读取、撤销或重新授权。

若测试环境曾运行过未发布的旧版 `0021` 草案，已有迁移标记会阻止新版结构自动应用。不要删除迁移标记或直接改表强行启动。先停服备份，再恢复执行草案前的完整快照；若需保留草案数据，须另行设计并验证迁移。

### 用量完整性与审计升级（v1.2.0）

`0024_workflow_usage_incomplete.sql` 只向 `workflows` 和 `workflow_nodes` 追加非空 `usage_incomplete` 列，默认 false；无 down migration。历史行不回填，false 只能表示没有检测到缺失，不能证明历史账单或预算用量完整。新事件可带此字段；旧二进制可能因严格解码拒绝这些事件。升级前按第 7 节做一致性备份并核验数据库、工作区、配置和匹配镜像；不要只换回旧镜像。回退时先备份当前状态、核对事件与目标版本兼容性，并按第 7 节在隔离环境验证匹配的升级前快照和镜像；恢复旧快照会丢失之后的新本地数据，须另外核对 GitLab 等外部副作用。`0020` 已在 `cf29656` 合并，`0021`–`0023` 随 PR #180 合并；当前源码检查未发现这些迁移重建上述两张表，升级前仍须重新核验迁移编号、顺序及实际影响，不能据此承诺兼容回退。

**token 预算默认关闭（#392）**：`profiles.default.budget.max_tokens` 默认 0，不做工作流 token 预算检查，用量由上游 LLM key 的额度决定；上游额度耗尽时节点以上游错误失败，评审结论为 INCOMPLETE。需要限制单次评审 token 时，在挂载配置中把它设为正数并重启。镜像不会改写挂载配置：从旧版 `config/server.example.yaml` 复制的配置带有显式 `max_tokens: 1500000`，升级时须删除该项或改为 0。下文与预算相关的行为只在 `max_tokens > 0` 时生效。工作流 deadline 与每节点模型请求数的默认值变化见[评审回合、超时与评论合并](#评审回合超时与评论合并451)。

**重启恢复与 token 预算（#325）**：进程被 SIGKILL 或崩溃后，启动恢复会重启运行中的节点（attempt+1），并把该工作流的用量标记为不完整（`usage_incomplete=true`，API 和控制台仍显示）。视图中的三个标记均由事件投影（#346 起 `usage_interruptions` 也通过评审详情、节点详情和图节点的 API 返回，为 0 时省略；控制台显示「单节点最多中断恢复 N 次」；`usage_unreported` 仍只在内部视图）：`usage_incomplete`（检测到任何缺失，含重启或中止）、`usage_unreported`（不完整源于进程中断以外的原因：节点上报不完整、无效用量或计数溢出）、`usage_interruptions`（任一单个节点被恢复重启并标记为不完整的最大次数；一轮恢复同时重启多个节点只计 1 次）。对设置了 `max_tokens > 0` 的工作流，仅当 `usage_unreported` 为真或 `usage_interruptions` 超过 3（同一节点被中断超过 3 次）时以 `unsafe_model_response` 阻断，否则以已提交用量作为下限继续运行。已接受的风险：每次中断可能丢失当时所有运行中节点的 attempt 尚未提交的全部用量（每一轮和节点内重试），实际花费可能超过记录总量；同一节点被中断超过 3 次后预算检查重新 fail-closed，工作流期限仍限制运行时长；被取代 attempt 的迟到提交会被丢弃且不记用量。需要核对实际开销时，以供应方账单为准。

**恢复取消的原因**：恢复后的评审以取消结束时，在日志中按 `workflow_id` 查找 INFO 日志 `recovery cancelling workflow`（在取消前记录，只表示取消决定，工作流已处于终态时仍可能出现），其 `cause` 给出稳定原因：`profile_hash_changed`（评审档位或其引用的模型身份变化）、`execution_identity_changed`（执行身份变化，例如扩展或 provider 配置变化）、`config_changed`（仓库评审配置、ignore 规则或提示词包变化，取代原日志 `recovery skipped workflow with changed configuration`）、`diff_version_changed`（MR diff 版本已更新）、`control_not_current`（已有更新的评审代次或评审已取消）、`workspace_identity_changed`、`index_ineligible`、`mr_inputs_unavailable`、`repo_config_invalid`、`profile_explicit_invalid`、`publication_policy_invalid`、`workspace_provenance_invalid`、`dossier_invalid`、`dossier_mismatch`，以及仓库 Skill 相关的 `repository_skill_capability_unsupported`、`repository_skill_changed`、`repository_skill_deny_invalid`、`repository_skill_resolve_failed`。恢复重跑后工作流以取消结束时，另有 INFO 日志 `recovery observed cancelled workflow`，`cause` 为 `superseded_during_run`，或保存的取消原因（如 `deadline`；为空时为 `unknown`）。任务重试路径（RunReview/Handle）取消被取代的工作流前记录 `review cancelling workflow`，`cause=control_not_current`。任务处理器（RunReview 路径）发现在途工作流已被配置或提示词变化取代时，记录 `review workflow superseded by configuration or prompt change`，将其取消（取消原因 `superseded`，发布跳过原因 `review superseded`），并为同一任务和代次立即创建新工作流重新评审；这不是启动恢复的取消。工作流中保存的取消原因和发布行为不受此日志影响；处理方式是先消除对应变化，再重新触发评审。其中档位或其引用的用户模型变化（`profile_hash_changed`）与执行身份变化（`execution_identity_changed`）还会把同名取消原因写入工作流，在评审详情中可见；其他原因的工作流取消原因仍为 `superseded`。

新的 LLM 审计只写安全结构计数、用量及固定状态，不写 prompt、模型输出、工具参数/输出、推理内容、错误原文或上游响应 ID。`wire` 的 `thinking_type` 与 `reasoning_content_replayed` 只记录开关状态和是否回传，不记录 reasoning 正文或摘要；响应 usage 的 `cache_miss_tokens` 是 DeepSeek 报告的未命中缓存前缀 token 数（omitempty 明细，不重复计入 `input_tokens`）。调用列表使用本地 `id`；新旧行的顶层 `request_id` 不再对任何调用方返回。`include_payload=true` 仍要求项目 manage：历史 payload 不删除、不迁移，可能包含明文 prompt、输出和上游 ID。数据库、WAL、快照与备份也可能保有历史原文，限制访问并按组织的保留与密钥事件流程处理；不要将历史内容复制到日志、聊天或工单，也不要为升级擅自删除历史行。回退旧二进制可能再次暴露历史字段。

新 payload 的 request、response 分别有 `_format=audit_metadata_v1`；未标记历史 payload 可能是完整旧请求/响应、旧元数据或截断摘要，甚至无法判别。升级依赖该接口的脚本以格式标记和字段类型分支处理，保留 unknown 分支，不得把新元数据的数字 `messages` 当成旧消息数组。详见[节点调用审计格式](design/03-http-api.md#节点调用审计格式)。

`storage.llm_call_retention`（默认 720h）到期会删除 `llm_calls` 的逐次调用审计明细，节点和评审的用量汇总仍保留。所选统计范围早于截止点时，`GET /api/v1/stats/reviews` 返回 `model_details_purged=true`；节点详情和调用列表也会说明明细已按保留策略删除（`calls_purged` / `retention.details_purged`），空调用列表不等于代码节点。需要更长审计窗口时调大该值并重启。模型维度统计改由长期日聚合表（`llm_call_daily` 等，见[后台对账、调用聚合与工作区回收](#后台对账调用聚合与工作区回收459)）支撑：`GET /api/v1/stats` 的 `model_details_purged` 表示聚合表覆盖的 workflow 有明细行已被保留策略删除（聚合调用数超过同一 workflow 群体的剩余明细行数），而不是模型未被使用，也不会因为明细完整却仍从聚合表读取而误报；聚合表不随 `storage.llm_call_retention` 删除，只在删除项目时同步删除。

### dossier 归属迁移（v1.2.0）

v1.2.0 共九个迁移：`0016_dossier_mr_title`、`0017_mcp_config_seal`、`0018_dossier_project`、`0019_job_defer_window`、`0020_review_command_replay`、`0021_repository_skill_authorizations`、`0022_discussion_intents`、`0023_repository_skill_snapshot_sha256`、`0024_workflow_usage_incomplete`，都没有 down migration。`0018_dossier_project` 为 dossier 增加内部项目归属。旧记录仅根据实际关联的 workflow 回填；没有关联 workflow 的旧孤儿保持未知归属，不从快照猜测。迁移不改写压缩快照内容。项目删除时清理本项目已知归属的孤儿；未知归属记录保留。

运行时启动和定期工作区清理会在项目锁内，将无 workflow、归属已知且任务终结或已被保留策略移除的 reservation 标记为 skipped，保留快照供审计。排队或运行中的任务继续保留 reservation 以供重试。未知归属或没有任务 ID 的记录不会按已知归属规则收敛。运行清理会在超过 `storage.job_retention`、没有活跃 workflow/job 且没有其他 pending dossier 引用时，把 `project_id=0` 的记录结算为 skipped，保留审计行；未到保留期或仍有引用的记录保留。

升级前按第 7 节做一致性备份。此迁移没有 down migration；回退须恢复升级前完整快照及匹配旧程序，不能只替换镜像。

### 命令重放幂等迁移（v1.2.0）

v1.2.0 新增迁移 `0020_review_command_replay`。`0020` 新建已受理身份表 `review_command_replays`、不确定身份表 `review_command_quarantine` 和一次性回填标记表 `review_command_replay_backfill`，不改写已有行。身份按 `(project_id, mr_iid, note_id, command)` 区分；已认证的新命令与 generation、队列和状态/表情副作用在同一事务提交。

启动时自动回填一次有充分证据的旧命令身份。旧评论即使原 job 已终结或被裁剪，仍可能用新的或已过期的投递 UUID 重发。保留的 `review.command` job 按状态处理：

- `queued`、`running`：可自动恢复；有受理证明的重放保持幂等，无法证明的命令隔离而不自动执行。
- `failed`：终态，不会自动重试；若以后重放，仍按受理证明或隔离处理。
- `done`、`cancelled`：终态。`done` 也可能表示被拒绝或忽略；`cancelled` 可能是已入队后租约过期、被后继任务替代，也可能在入队前终止。所有状态都需要下游 job，或下述只能证明 run 的 workflow 与 dossier，才能证明已受理。

回填流式扫描保留的 `review.command`、`review.run`、`review.cancel` job，以及匹配的 review workflow 和 dossier。以下任一证据可以证明受理：

- 下游 `review.run`/`review.cancel` job 的 payload 含正整数 `project_id`、`mr_iid`、`note_id` 和 `trigger=command`，且 job key 与种类、project 和 MR 一致。该 job 直接证明对应种类的命令已受理，即使原 `review.command` job 已被裁剪；另一种命令不因此被证明。下游 job 的 JSON 对象不能含重复或大小写歧义的键。下游 job 的 note ID 必须小于 `2^53`：旧入队代码经 float64 转换 JSON 数字，大值可能被舍入到另一条 note。
- 已关联的 `review` workflow 和 dossier 均为 `trigger=command`，项目、MR 和 head 一致，dossier 有正整数 generation、版本和快照 schema 均为 1、规范的正整数 note ID（小于 `2^53`），且内容摘要与 workflow 指纹均匹配。这证明该 note 的 run 已受理，即使两个 job 均被裁剪或 dossier 的 job 映射已解除。孤儿 dossier、损坏或歧义快照、归属不明、指纹不匹配，以及仍存在但与快照冲突的关联 job 均不能证明；dossier 不能证明 cancel。摘要和指纹用于校验记录间的一致性，不防能修改数据库的攻击者伪造记录。
可解析的旧 `review.command` payload 若指向 run 或 cancel，但没有受理证明，则写入隔离表，原因固定为 `legacy_acceptance_unproven`。升级时每条具有正整数项目、MR 和 note 的 `review_reactions` 也会写入隔离表，`command` 为空字符串，原因是 `legacy_reaction_unproven`；包含 `none` 状态。它只标识可能的旧 note，不证明受理，也不推断命令种类。即使命令 job、reaction 和当前 control 的 generation 与意图一致，其他历史种类也可能已被裁剪，不能作为受理证明。

隔离不是受理证明，也不等于命令已被拒绝：旧命令可能此前已执行，也可能从未执行。该 note 的另一种命令也可能有已裁剪历史，因此同一项目、MR 和 note 上没有独立受理证明的两种命令都会隔离；已有独立受理证明的种类仍作为重复命令处理。即使 job key 缺失、冲突，或 JSON 的第一个对象后有额外内容，只要 worker 可读到项目、MR、note 和种类，也会保守隔离该可能身份；这些内容仍不作为受理证明。隔离重放不改变 review generation、取消状态、review job、状态或表情。command job 自身仍按正常租约重试或结算。

回填、隔离和单个标记在同一事务中提交；失败会回滚并在下次启动重试。`0020` schema 迁移可能已提交，不能把它当成回填完成。多个进程同时首次启动时由 SQLite 单写者串行化，重复回填不重复写入。扫描不按 MR 重复读取 job，也不保留原始 payload；首次启动的耗时随保留 reaction、job 和符合筛选条件的历史 command workflow 数增长，逐条解压 dossier（单条上限 1 MiB），内存还随有效 job/dossier 身份数增长。已有回填标记后不会再次扫描，所以升级后新评论的 reaction 不会因此被隔离。此前运行过旧的未发布 `0020` 测试版、缺少隔离表或 reaction 隔离标记列的数据库会拒绝启动；先保留该数据库供调查，再恢复本次升级前的完整一致性快照并重新升级，不要手工补表或删除标记。

身份记录中的 `job_id` 是已知的下游 `review.run`/`review.cancel` job ID，也可能是 dossier 保留的已裁剪 job ID。dossier 映射已解除时，`job_id` 为空字符串；不要把空值解释为 review job ID。

限制和恢复动作：

- 没有对应 review job 或可信 workflow/dossier 时，reaction 和 `review.command` job 无法证明受理。可识别的旧命令会隔离，包括实际上从未执行的 queued/running 命令；不能把它记为重复或静默丢弃。`failed` 保持终态。
- `review_reactions` 不记录命令种类。即使只有一种已知命令，或其 generation 与当前 control 一致，reaction 也不证明任何一种命令；独立证明的种类仍按重复处理。保守隔离可能拦截旧评论上从未执行的新命令（例如编辑评论后改变种类），需核对状态并另发新评论。
- 隔离覆盖升级时可从旧命令 payload 或 reaction 识别的项目、MR 和 note。reaction 对大于等于 `2^53` 的旧 note 可能已有舍入；只隔离存储的精确整数，可能误隔离该整数且无法识别原始 note，不猜测相邻值。如果所有可归属的命令、reaction、下游 job 和 dossier 证据都已丢失，新 UUID 的旧事件与真正的新评论无法区分，仍可能推进 generation 或清除后来的取消。隔离也不能防止升级前的旧程序继续运行。停止所有旧实例，限制 GitLab hook 的旧事件重发权限，并核对相关 MR 状态；不要宣称所有历史重放都已安全。
- 回填不会从 `review_controls` 的 generation 或 `cancelled` 反推历史种类或受理事实。
- 缺失或被替换的证据无法恢复，不会猜测。不要手工删除回填标记或覆盖在线数据库。

项目删除会在同一事务中删除该项目的受理和隔离身份，重新登记同 ID 项目后不会复用旧身份。这些表没有指向 `projects` 的外键，清理依赖 `DeleteProject`，不要手工只删项目行。

升级前按第 7 节做一致性备份。此迁移没有 down migration；回退须恢复升级前完整快照及匹配旧程序，不能只替换镜像。手工删除表或迁移记录不受支持。

升级与恢复操作由部署者执行，本文档不表示已经执行。升级前先停止全部旧实例和 worker，限制旧事件重发，按第 7 节备份。若无法接受无法识别的历史命令产生副作用，应在启动新服务前隔离外部调用并完成检查。

1. 启动新版本并确认 ready。回填失败时检查非秘密的启动错误，不要手工删除隔离或回填记录。
2. 在受控的只读数据库副本上查询隔离清单，限制结果访问；只查询身份和固定原因，不读取 job payload：

   ```sql
   SELECT project_id, mr_iid, note_id, command, reason, created_at
   FROM review_command_quarantine ORDER BY project_id, mr_iid, note_id, command;
   ```

3. `command=''` 表示仅识别出 note，种类未知，不表示空命令。可运行的隔离命令经过原有权限校验后，会在 MR 留言说明本次未执行、旧执行结果未知，并提示使用新评论。发送失败会重试；若权限不足、项目/MR 不可用或 job 已终态，可能没有该留言，以上清单仍可供管理员核查，不能将无留言当成已处理。
4. 核对每个 MR 的现有状态和历史。需要新的评审或取消时，由有权限的人发布新的 `/review` 或 `/review cancel` 评论，再确认状态。不要删除隔离记录来重放旧评论。对没有剩余可识别历史的旧事件持续限制重发；新评论不消除该风险。

### MCP 配置加密升级（v1.2.0）

1. 按[第 7 节](#7-sqlite-一致性备份与恢复)停止服务并做一致性备份。保存原主密钥、配置和镜像版本，不重新生成 `REVIEW_MASTER_KEY`。
2. 新程序追加迁移 `0017_mcp_config_seal`。随后在启动 runtime、默认扩展和 HTTP 服务前，把平台、项目、停用及内置 MCP 配置一起加密到 `config_enc`，将旧 `config` 置为 `{}`，并写入加密的密钥校验标记。这些数据更新在同一事务中完成；失败则回滚，保留原配置，拒绝启动。结构迁移可能已经完成，不代表数据回填完成。
3. 首次回填用现有项目密文验证主密钥。至少一个允许格式的非空字段认证成功即可确认密钥，其余损坏的项目字段保持原样，仍由原有项目迁移逻辑隔离；存在项目密文但没有任何字段能认证时拒绝启动。没有历史密文的新库或仅有旧 MCP 明文的库，无法验证操作者首次提供的 key 是否正确，首次成功配置的 key 将成为后续校验依据。已有 MCP 密文或校验标记必须能认证。
   首次密封时如果没有可验证的项目或 MCP 密文，启动日志会记录 `MCP master key has no verification evidence`（只含环境变量名，不含密钥值）。看到该告警时应立即核对并保存部署密钥；首次成功密封后，该密钥成为后续校验依据。
4. 启动失败时，先在受控环境核对原密钥和备份，不删除数据库、密文或迁移标记来强行启动。同 key 重启可重复验证；完成后发现明文、缺失密文或损坏配置会拒绝启动，运行中的存储读取也不会回退到明文。
5. 升级后 API 不再提供可读回的 MCP 配置，响应统一为 `config: {}`。仅改名或启停时省略 `config`；替换配置使用原始完整模板。管理员更新时，`****` 占位符在存储层事务内与当前配置合并，并发更新不会把对方刚写入的密钥回滚成占位符。默认扩展刷新会保持内置项启用，并保留管理员改过的绑定。

回退只能用升级前的一致性备份和匹配的旧程序。旧程序可能把 `{}` 当作配置，或重新写入明文；不能仅替换镜像后继续使用已迁移数据库。即使后续启动步骤失败，已提交的 MCP 加密事务也不会自动撤销。

迁移只清空当前逻辑列，不保证历史 WAL、SQLite 空闲页、文件系统快照或备份中的明文已擦除。继续限制这些文件的访问；本升级不自动删除或重写历史副本。

### 存储打开失败时的启动日志（#543）

现象：服务启动时记录一行 ERROR `storage open failed; refusing to start`，随后以 `open storage: SQLite database is unavailable` 退出。该行带结构化字段，用于区分失败阶段，不包含原始驱动错误文本、DSN 或凭据：

- `stage`：`open`（DSN、连接或 ping）、`migrate`（schema 迁移）、`backfill`（启动回填）或 `fk_check`（外键检查；每次启动都执行，本次启动应用了迁移且违规时拒绝启动）。
- `migration`：失败的迁移文件名，仅在迁移阶段出现。
- `table`：外键检查违规的表名，仅在 `fk_check` 阶段出现。
- `sqlite_code`：驱动报告的 SQLite 结果码（若可得）。
- `error_class`：按 `internal/errclass` 归类的错误类别（如 `internal`、`timeout`、`canceled`）。

本次启动没有应用迁移时，检查结果不阻止启动：每张有违规的表记录一行 WARN `foreign key violations in stored data; continuing startup`，附 `table` 与 `violations`（该表的违规行数）。存量孤儿行不会因此被修复，应尽快按 `PRAGMA foreign_key_check` 的结果核对并处置。该检查在每次启动时扫描所有带外键的表，数据量很大时会增加启动耗时，这是有意取舍。

排查：

1. `stage=open`：检查 DSN、数据目录权限和磁盘空间，确认数据库路径不是目录且可读写。容器反复重启时先 `docker compose stop`。
2. `stage=migrate`：按 `migration` 找到失败的迁移文件；迁移按文件独立提交，失败的文件会回滚，已提交的版本保留在 `schema_migrations`。不要删除迁移记录强行启动，先停服、按第 7 节备份并核对。
3. `stage=backfill`：启动回填（命令重放标记）失败，常见原因是表缺失或数据库损坏；从一致性备份恢复后重试。
4. `stage=fk_check`：本次启动应用了迁移，但迁移后仍有外键违规，`table` 指出表名；服务拒绝启动。先备份数据库，按迁移记录和 `PRAGMA foreign_key_check` 的结果人工核对，再决定修复或恢复快照。未应用迁移时的存量违规只记录上述 WARN，不阻止启动，但仍应尽快核对。

结果码提示：`19`（含扩展码低 8 位为 19）表示约束失败，`26` 表示文件不是数据库或已损坏，`14` 通常表示文件无法打开（权限、路径或磁盘）。原始错误文本仅保留在代码内的 `errors.Unwrap` 链上，不写入日志。

### 主密钥不匹配时拒绝启动

现象：服务启动时记录一行 ERROR `master key does not match stored encrypted data; refusing to start`，附带属性 `env=<变量名>`（`secrets.master_key_env` 指定的环境变量，默认 `REVIEW_MASTER_KEY`；日志不含密钥值），随后以 `initialize secrets: master key does not match stored encrypted data` 退出。

原因：配置的主密钥打不开数据库中已有的密文。校验证据依次取：存在 MCP 密钥校验标记时只用它认证；否则用项目 token/webhook 密文（任一字段能打开即可）；再否则用用户模型 API key 密文（任一能打开即可）。存在证据但都打不开时拒绝启动，且不写入校验标记。此外，同一步骤随后还会打开已密封的 MCP 配置密文；仅当校验标记缺失（例如被手工删除）时才可能走到这里，若其中一条打不开，报错为通用的 `migrate MCP secrets: storage update failed`，而不是上述主密钥不匹配错误。拒绝启动是有意设计：用错误密钥继续运行会用另一把密钥加密新凭据，使同一数据库混用两把密钥。

启动顺序与迁移边界：主密钥在读取配置后只做格式校验（base64 解码后必须为 32 字节）；`sqlite.Open` 随后应用全部未应用的 schema 迁移和启动回填，此时不校验密钥；`ConfigureMCPSecrets` 再用已有密文验证密钥，不匹配时才拒绝启动。因此格式正确但错误的主密钥仍会先让本次启动提交待应用的迁移（例如升级到包含 `0031`–`0034` 的版本时），然后才报错退出。迁移本身与密钥无关：改回正确的主密钥重启即可继续，不需要恢复数据库；但如果放弃本次升级、换回旧镜像，已提交的迁移没有 down migration，必须恢复升级前的一致性快照并用匹配的旧程序启动。升级前的快照因此也是主密钥笔误后放弃升级的唯一回滚路径。

排查：

1. 先停止服务。Compose 的 `restart: unless-stopped` 会让容器反复重启，须先 `docker compose stop`，不要在重启循环中反复尝试。
2. 把环境变量的当前值与备份的原主密钥比对，修正 `.env` 或密钥注入方式；不要删除数据库、密文或校验标记来强行启动。
3. 重新启动，确认 `/readyz` 返回就绪。

注意：

- 所有可用证据都无法打开时拒绝启动，该错误无法区分密钥错误与证据本身损坏：校验标记自身损坏，或（无校验标记时）全部项目密文、全部用户模型凭据都已损坏，即使密钥正确也会出现同样错误。先确认密钥，仍不通过再从备份恢复。
- 仅当密钥已通过校验标记认证时，单条无法解密的用户模型凭据才只显示为 unavailable，不阻止启动。
- 不支持主密钥轮换。

### 移除成本字段迁移（v1.4.0）

`0030_remove_cost.sql` 重建 `workflows` 和 `workflow_nodes` 去掉 `cost_micros`，保留原有索引、外键和约束；同时从 `llm_models.params_json` 剥离 legacy `price` 键，无效 JSON 保持原样。迁移执行器在迁移期间关闭外键检查，恢复后每次启动都对全部表运行 `foreign_key_check`：本次启动应用了迁移且检出违规时拒绝启动并指出表名；未应用迁移时按表记录 WARN 后继续启动。该迁移没有 down migration，不可逆；生产升级前必须按第 7 节停服做一致性备份，保存数据库及可能存在的 `-wal`/`-shm`、全部工作区、实际配置、加密主密钥和镜像 digest；回滚只能恢复升级前的数据库快照并启动匹配的旧镜像，不能只换镜像或让旧镜像直接使用已迁移的数据库。旧事件和旧节点 usage JSON 中的 `cost_micros` 仍可解码，但投影和新 API 不再暴露该字段。

**在途工作流影响**：`profile_hash` 只包含档位实际引用的 `user:` 模型设置。升级前保存了 `price` 的 `user:` 模型现在不再把 `price` 纳入档位哈希（`profile_hash`），因此引用带 legacy `price` 的 `user:` 模型的未终态工作流，在升级重启恢复时会以 `profile_hash_changed` 取消，需要重新触发；未保存 `price` 的 `user:` 模型和 config provider 不受影响。需要保留在途结果时，生产升级前应让评审结束，或接受取消后重新触发。

legacy `providers.*.price` 在 v1.4.0 仍会解析，仅用于兼容旧 YAML 和保持 provider 执行身份 JSON 逐字节不变，不参与计算，也不进入 API、控制台或统计；配置含 `price` 时启动产生一条脱敏 WARN（只列 provider 名，不列数值）。该字段将在 v2.0 删除，届时含 `price` 的旧配置需要移除。从 YAML 中删除 `price` 会改变 provider 执行身份；执行身份包含全部配置 provider，因此重启恢复时未终态工作流会以 `execution_identity_changed` 取消，需要重新触发。

### 模型全局默认参数迁移（v1.4.0）

`0029_model_param_defaults.sql` 新建单行 `llm_model_defaults`，保存 `user:` 模型的平台级默认参数，不修改 `llm_models` 中已存的显式参数，也不涉及 `config:` 模型。该迁移只建表，没有数据转换，但仍不可逆：回退必须恢复升级前的数据库及 `-wal`/`-shm` 快照，并启动匹配的旧镜像；旧二进制不认识该表，不会使用默认值。

升级后默认参数为空（`revision 0`），现有用户模型的生效参数与升级前一致。管理员在控制台「模型与档位」页或通过 `GET/PUT/DELETE /api/v1/model-defaults` 设置默认值后，新的模型读取、草稿测试和之后启动的评审使用合并后的参数；进行中的评审继续使用启动时的 client 快照。保存默认值时会用候选值合并每个现有可用 `user:` 模型并按协议交叉校验，会让模型变为不可用的组合（例如 anthropic 的 `thinking.budget_tokens` 1–1023 或 `reasoning.effort: none`）返回 400 且不写库；已因当前默认无效的模型会跳过，不会阻塞无关的保存。重置（DELETE）先校验 `revision`，再以空候选默认做同一校验，会让现有可用 `user:` 模型不可用时返回 409 `defaults_in_use` 且不写库；当前默认本身为空时重置是 no-op 并直接成功。管理员确认后可用 `force=true` 强制重置（`force` 只接受 `true` / `false`），审计记录 `force` 与受影响字段。重置同样必须带当前 `revision`，尚无记录（`revision=0`）或版本不匹配返回 409 `stale_revision`。默认值进入被引用 `user:` 模型的档位哈希，修改默认值后重启恢复可能使未终态评审以 `profile_hash_changed` 取消，需要重新触发；不希望影响在途评审时先让其结束。token 预算与 token 统计（`tokens_in`、`tokens_out`、`budget.max_tokens`）不受该迁移影响。

### 评审回合、超时与评论合并（#451）

**默认值变化**：`profiles.default.budget.deadline` 默认从 30m 改为 `0s`，表示不设工作流 deadline；新增 `budget.max_turns`，默认 0 表示每个 agent 节点不限制模型请求数；评审 agent 节点（`code-review`、`review`、`reasoner`、`validate`、`verify`）的默认节点级超时从 10m 改为无节点级 deadline。`explore`（5m）、`plan`（5m）、`gather`（2m）、`adjudicate`（2m）、`synthesize`（10m）和 onboarding（15m）仍保留固定超时。显式正数 `max_turns` 到达后仍未提交 `submit_result` 的节点失败；agent 运行仍会在 `submit_result`、上下文窗口、调用方 token 预算或 context deadline 时结束。需要恢复旧的硬限制时显式设置：

```yaml
profiles:
  default:
    budget: { max_nodes: 30, deadline: 30m, max_tokens: 0, max_turns: 30 }
```

镜像不会改写挂载配置：从旧版 `config/server.example.yaml` 复制的配置仍带有显式 `deadline: 30m`（以及可能的 `max_tokens: 1500000`），升级时须检查挂载文件并按需改为 0 或保留；未配置 `max_turns` 时按 0 处理。

**档位哈希与在途评审**：新增 `max_turns` 字段和默认值变化会改变评审档位哈希。升级重启恢复时，未终态评审会以 `profile_hash_changed` 取消，需要重新触发；升级前先让在途评审结束，或接受取消后重新触发。

**迁移 `0031_review_status_final_body`**：为 `review_status` 追加 `final_body TEXT NOT NULL DEFAULT ''`，只加列，不改写已有行。旧行 `final_body` 为空；同批应用的 `0032` 会把这类历史行留在旧状态评论，见下段。该迁移没有 down migration；回退须按第 7 节恢复升级前快照并启动匹配的旧镜像。

**迁移 `0032_review_status_final_body_ready`**：为 `review_status` 追加 `final_body_ready INTEGER NOT NULL DEFAULT 1`，只加列；迁移时把已有且 `final_body = ''` 的行回填为 0（升级前的历史行），`final_body` 非空的行保持 1，迁移后新建的行默认 1。该迁移同样没有 down migration，回退只能恢复升级前快照并启动匹配的旧镜像；升级后 schema 版本为 32。

**历史行的过渡行为**：`final_body_ready = 0` 的历史行由状态 worker 继续使用旧状态评论标记 `<!-- gitlab-ce-review:status` 原地更新旧状态评论，不按 `<!-- gitlab-ce-review:summary` 查找或改写已发布的评审报告评论。旧状态评论存在时原地更新，不存在时才按旧 `:status` 标记新建；这条不变量在正常更新与终态回退（control 缺失、同代次 head 变化、当前代次取消）路径上都成立。行一旦由 `SetReviewStatusFinalBody` 写入正文即置为 1，此后状态 worker 与 publisher 共同维护同一条 summary 标记评论，并在每次收敛写入时删除本 bot 的旧状态评论（只匹配当前 token 身份与旧标记前缀，包含正文相同与拒绝回退的早退路径，重启后也不会残留）；升级前遗留的独立 summary note 不在清理范围内。publisher 写入正文使用本次发布自己的 generation/head；期间有新评审激活时 store 以 `ErrSuperseded` 拒绝写入，发布按 stale/skipped 结算。

**评论合并**：状态和评审结果现在是同一条 MR note（首行标记 `<!-- gitlab-ce-review:summary v2 -->`，正文包含六列生命周期表格和结算后的评审报告，格式见[评论渲染](design/04-dag-and-contracts.md#91-评审评论状态与结果合并)）。回收按不含版本的前缀 `<!-- gitlab-ce-review:summary` 匹配，旧 v1 正文继续可解析。升级不会迁移或删除升级前已有的独立 summary note。`final_body_ready = 1` 的行只按 summary 标记查找并更新其中一条，并在收敛写入时删除本 bot 的旧状态评论（`<!-- gitlab-ce-review:status`），一个 MR 只保留一条评审注记；`final_body_ready = 0` 的过渡期行仍按旧状态标记原地更新旧状态评论，不接管 summary 评论。升级前遗留的独立 summary note 仍可能残留，需要人工核对清理；系统不保证多重 summary 标记收敛。新评审导致 generation 前进或 head 变化时清空 `final_body`；取消导致的 generation 前进在已有正文时保留正文，只更新生命周期头部。`final_body` 先持久化并已入队 `review.status`；publisher 的 note 写入失败按发布失败路径重试，状态作业自身的失败由状态对账重试同一条 note，不改变已完成的评审结论。

**merge/close 的取消行为**：merge/close webhook 只在两种情况下忽略取消并返回 `nothing_to_cancel`：从未评审过的 MR（没有 control/status 行，也没有活跃或排队的评审 job/workflow），以及已终态但没有已发布正文的评审（如 failed/cancelled/stale 且 `final_body` 为空）。忽略时不创建 control/status 行，也不产生「评审已取消」评论。已有已发布正文（`final_body` 非空且 `final_body_ready = 1`）的 MR 不再被忽略：取消照常推进 generation 并写入 `cancelled` 状态，但逐字保留 `final_body` 与 `final_body_ready`，合并评论只把生命周期头部改为取消阶段，原评审结论与 finding 列表不变。仍有活跃或排队评审时照常取消。`/review cancel` 命令与手工取消 API 的 generation 前进、命令重放/隔离与回执语义不变，只是同样不再清空已发布正文。

**旧行内讨论**：自 #487 起，行内讨论按位置键（file+line+side）发布；升级前以指纹键写入的 `discussion` 发布记录和讨论不删除、不重写，作为只读历史保留，不需要数据库迁移。首次按位置发布且该位置没有位置键记录时，会复用旧线程：候选为旧指纹键发布记录指向的线程，以及首条带 finding 标记、GitLab note position 与当前位置一致的线程，取 note ID 最大（最近）的一条，首条作者必须是当前 token 身份。更新只改本 bot 的首条 note，历史措辞不保留在更新的线程中，用户回复保留；存在候选但归属无法证明时该问题退回汇总并提示历史讨论无法确认，不新建重复讨论。PASS/BLOCKING 收敛时，不再出现在当前结果中的旧代次遗留重复线程会被 resolve（只 resolve/unresolve，不删除），INCOMPLETE 不收敛。增量评审只收敛本次增量的文件：首条 note 的 position 在其它文件或无法判定归属的线程保持原状态，不因本轮缺席被 resolve，等待全量评审收敛（#515）。项目 token 切换为共享 bot token 后，旧 project bot 作者的线程无法由当前身份证明归属，会退回汇总而不是新建重复线程；GitLab 旧 note 可能不返回 position，此时依赖旧发布记录匹配；代码行号移动会形成新位置。

**评论文案本地化、输出长度与平台上限（#456、#493）**：MR 评论不展示内部节点 ID（`cr.p1`、`rv.p1` 等）和英文机器诊断。结论为 INCOMPLETE 时，评论显示「已评审范围的结论 + 中文未完成原因 + 下一步」；已知的上游模板映射为中文，未匹配的机器文本降级为通用中文提示，原始消息仍保存在工作流输出和控制台。标题、相关描述摘录和评审提示按句界截断并补「…」。评审输出的长度不再由渲染层按内容裁剪：结论长度由 `prompts/main.synthesize.md`（1–3 句、不超过 3000 字符）与节点级 `max_tokens`（控制台档位覆盖的 `NodeParams`，键 `synthesize` / `synthesize.2`）决定；正文、证据（含代码块/diff）、建议补丁与存疑原因逐字完整发布，不再出现「内容已截断」或「完整正文见控制台」。唯一的兜底是 GitLab 注记平台上限：GitLab 以字节校验注记大小（`description_and_note_max_size` 默认 1,048,576 字节 = 1 MiB，超限返回 HTTP 400），单条注记超过 900,000 字节（约 86% of 1 MiB；UTF-8 中文每字 3 字节，约 30 万字即触顶）时，按逐条累计字节预算渲染：逐条渲染，下一条完整条目放不下就停止并省略其后的所有条目，不切断代码块、`<details>` 块或多字节字符，优先保留索引与靠前条目，并在末尾标注「已达 GitLab 注记上限，余下内容见控制台」。存储层不再截断 `final_body`；生成侧字段上限（`evidence`/`suggestion` 各 64,000 rune、`reason` 8,000 rune，`body` 8,000 rune、`title` 120 rune 不变）只由 `Validate` 强制，与发布侧字节兜底是两件事，运行中若需更长内容由节点 `max_tokens` 与契约上限共同决定。这些只改变评论渲染：存储的 finding、票数、裁决和 verdict 不变。超长 reasoner 标题会在入库前按句界截断；行内讨论的发布键自 #487 起按 file+line+side 计算、不含标题，标题截断只影响该 finding 保存的指纹键，不改变位置键。
### 评审提交收敛与失败归因（#454）

**默认值不变**：`budget.max_turns` 仍为 0，0 或负数表示不限制模型请求数；工作流 `budget.deadline` 仍为 0，表示不设 deadline；评审 agent 节点仍默认无节点级 deadline。本节不新增配置项，挂载配置无需修改。

**收敛提示**：无回合上限时，每 10 个已完成的模型回合，或累计新增 250000 个输入+输出 token（两者先到者），服务在发往模型的下一次请求末尾追加一条提示，要求证据足够时立即调用 `submit_result`，否则只做结果仍需要的少量工具调用。该提示只存在于当次请求，不写入对话记录，也不改变工具权限（工具仍可执行）。LLM 调用审计的 `submit_prompt` 不记录该提示，仍只记 `last_turn` / `context` / `deadline` / `budget`。

**临近工作流 deadline**：评审节点执行器读取工作流投影中的 deadline，仅当它早于节点级 deadline 时设置到节点 context，因此配置了 `budget.deadline` 时，agent 循环的“最后一轮”提交提示会按工作流 deadline 触发：剩余时间小于 `max(2 × 已观测最慢单轮耗时, 运行开始时剩余时间的 1/8)` 后，每次请求都追加提示，该轮只执行 `submit_result`，其他工具调用返回“只执行 submit_result”的错误结果、不真正执行。运行仍会在 `submit_result`、上下文窗口、调用方 token 预算或 context deadline 时结束。

**显式正数 `max_turns` 的末轮兜底**：到达上限的那一轮没有产出合法 `submit_result`（提交被校验拒绝、模型只返回文本结束回合，或工具调用被拒）时，追加最多 2 个仅允许 `submit_result` 的 grace turn。grace turn 仍失败时，agent 运行返回已收集的部分状态（`RunResult.Partial=true`，仍含 turns、usage、transcript），执行器把它包装为 `review.PartialRunError`（固定失败类、回合数、用量、不完整标记、部分结果），节点层可据此把该 lane 降级为 evidence gap。默认不设限的语义不变。

**失败类与可展示原因**：新增固定失败类 `no_submit`（`agent.ErrNoSubmit`）、`invalid_submit`（`agent.ErrInvalidSubmit`）、`context_too_long`（上游上下文超限）、`budget_exhausted`（工作流 token 预算耗尽）；`queue_timeout` 保持原有独立类。这五类不再归入 `executor_error`，unsafe/canceled/timeout 等 fail-closed 分类优先级不变。失败事件持久化净化后的固定原因（只含固定词和计数），节点错误列与详情接口可展示为 `submit_result missing`、`submit_result missing after N turns`、`submit_result rejected`、`submit_result rejected after N turns`、`model context window exceeded`、`workflow token budget exhausted`、`workflow token budget exhausted (used of max tokens)`、`queue wait exceeded node timeout`；用量、上限和回合数只以数字出现。DAG 引擎只通过可选接口接收这种固定原因，长度上限 160 字符，且只允许字母、数字和固定标点（空格 `_ - . , ( ) = / :`）；出现其他字符或超长时整条原因被丢弃并回退为 `node execution failed: <class>`（`<class>` 是已持久化的失败类，如 `rate_limited`、`transient`、`timeout`，未分类为 `executor_error`），上游原始正文不会进入事件日志或数据库；升级前写入的旧记录只有 `node execution failed`，仍可展示。排查历史失败时可直接查 `workflow_nodes.error`，不必再对时间翻 LLM 调用错误统计或容器日志。

**可观测性**：每个经节点执行器失败的节点记录一条 WARN 日志 `review node failed`，字段为 `workflow_id`、`node_id`、`node_kind`、`error_kind`（固定类，未知为 `executor_error`）、`turns`、`input_tokens`、`output_tokens`、`usage_incomplete`，不记录错误正文。评审节点列表接口返回的节点新增可选 `failure` 字段（仅失败节点，净化后的固定原因）；节点详情接口的 `error` 也返回同一固定原因，未知的历史文本仍统一显示 `node failed`。`reason` 仍是固定失败类；没有事件日志的旧数据会按固定原因前缀还原 `no_submit`、`invalid_submit`、`context_too_long`、`budget_exhausted`、`queue_timeout`。`skipped` 节点不再同时返回节点错误：详情接口省略 `error`，保留 `status=skipped` 和 `reason`。

**兼容性**：不新增配置项、不改默认值语义、不需要数据库迁移（沿用既有错误列和用量列）。失败事件的既有字段（`error`、`error_kind`、`reason`、`usage`、`usage_incomplete`）不变，只是 `error` 现在可能是上述固定原因，`error_kind` / `reason` 可能是新增的固定类。
### 后台对账、调用聚合与工作区回收（#459）

**迁移 `0033_background_maintenance`（只追加，无 down migration）**：同一次迁移改三组结构。为 `review_status` 追加 `last_verified_at TEXT NOT NULL DEFAULT ''`，并按 `applied_version >= version` 用 `updated_at` 回填已应用行。新建三张长期保留的调用日聚合表 `llm_call_daily`、`llm_call_latency_daily`、`llm_call_error_daily`，并从现有 `llm_calls JOIN workflows` 回填；回填使用 `INSERT OR IGNORE`，可重复执行且不重复累计。新建两个单行状态表 `feedback_collection_state` 与 `workspace_capacity`，迁移时各插入 `id=1` 的空行。迁移不可逆：回滚只能恢复升级前的数据库及 `-wal`/`-shm` 快照，并启动匹配的旧二进制，不能只替换镜像。升级后需要重启服务，新的对账频率、清理行为与聚合回填在进程启动后生效。

**升级后的状态评论行为**：每 5 分钟的状态对账只处理未应用期望版本的行（`applied_version < version`，含尚未应用的错误行）；成功应用的终态行改由每小时低频自愈扫描复查，每行最多每 24 小时确认一次，未到期时先用本地 `last_verified_at` 短路、不调用 GitLab。人工删除或修改已应用的状态评论后，最长约 24 小时（加最多 1 小时扫描间隔）内由自愈恢复，不再 5 分钟内重建；pending 行仍在 5 分钟内收敛；`state=cancelled` 的 MR 停止状态复查。自愈只推进 `last_verified_at`（以及远端 `note_id`/`body_hash`），不改写期望版本，版本已被更新时本次自愈 no-op；终态错误行保持 settled，不会自动重试，新代次可覆盖。从 legacy 注记收敛到合并注记时，写入顺序是「合并注记 → 先把新 `note_id`/`body_hash` 写回状态行 → 再删除 legacy 注记」；legacy 删除失败时旧注记保留且 `applied_version` 不前进，下一次 visit 重试，因此 mention 回执的 permalink 不会短暂指向已删除的注记（#497）。终态失败注记在状态行已有同状态的非空 `detail` 时沿用该值，与 recovery/reconcile 写入的展示保持一致。

**目标永久不存在（404）时的收敛**（[#678](https://github.com/LeXwDeX/Tribunal/issues/678)，不需要迁移）：自愈访问 GitLab 得到 404（合并请求或项目已不存在）时，状态行按终态错误行落定：写入有界的原因、`applied_version` 对齐，之后不再进入自愈扫描，也不再访问 GitLab，只记一条 WARN `review status self-heal target not found`（字段为项目 ID、MR IID、代次和 `error_class=not_found`）；同一 MR 之后出现新的期望版本（新评审）时照常写入并清掉该错误。限流、超时、5xx 等可重试错误行为不变，仍交还任务队列重试。反馈收集对 `GetMergeRequest` 得到 404 的合并请求，在进程内记住 14 天（与工作流扫描窗口相同）：首次照旧记一条 `feedback collection failed`（`error_class=not_found`）并计入本轮采集错误类，窗口内之后的每一轮不再请求也不再告警；该记录只在进程内，重启后重新探测一次。

**配置默认禁用**：`workspace.max_bytes` 与 `workspace.reclaim_after` 默认均为 0，启用前不测量容量也不回收工作区；需要时在挂载配置中设置正数并重启，负数会被配置校验拒绝。工作区维护在每次 run cleanup 中执行：清理不再被保护的 `refs/merge-requests/<iid>/head` 后运行 `git gc --quiet --auto`，保护查询失败时跳过该项目的 ref 清理与 gc。启用回收后，长期不活跃项目的整个工作区目录可被删除，但无本进程注册 run、保护集合、活动时间、直接子目录与有效 managed marker 必须全部满足；被回收目录会在下次刷新或 onboarding 时重建。新建项目自首次 onboarding 或评审准备起写入 managed marker；升级前已存在且缺少 marker 的旧目录不会自动获得，仍按未知归属保留，需人工确认后手工创建标记。

**按模型统计与 `model_details_purged`**：`GET /api/v1/stats` 的 `by_model` 以 workflow `created_at` 的 UTC 日划分数据来源：创建日不晚于最旧剩余调用所在 UTC 日的 workflow 由三张聚合表提供（按 UTC 日粒度），创建日更晚的 workflow 由明细提供（精确、含精确 p50）。最旧剩余调用所在日的所有调用都归聚合表，因此该日早于截止点被删除的调用仍计入，其余 workflow 的调用也不会同时出现在两处。聚合表覆盖的调用数超过同一 workflow 群体的剩余明细行数时返回 `model_details_purged=true`（明细完整时为 `false`）；`GET /api/v1/stats/reviews` 的同名字段使用同一数据驱动判定，窗口内没有调用时为 `false`（不再按配置保留期推断）。`by_model[]` 新增 `errors_by_kind`。`errors` 与 `errors_by_kind` 按调用审计行计数：agent 循环随后恢复的损坏工具调用（[#269](https://github.com/LeXwDeX/Tribunal/issues/269)、[#605](https://github.com/LeXwDeX/Tribunal/issues/605)）那一行仍计为 `unsafe_model_response`，所以该类计数可以高于因它失败的节点数；恢复规则见[上下文窗口与压缩](#上下文窗口与压缩)。项目删除时同步删除该项目的三张聚合表行；聚合表不随明细保留期删除。

### 集成接缝与降级可见性（#466）

**迁移 `0034_webhook_delivery_mr`（只追加，无 down migration）**：为 `webhook_deliveries` 追加 `mr_iid INTEGER NOT NULL DEFAULT 0` 与 `(project_id, mr_iid, received_at)` 索引，并从关联 job payload 的 `mr_iid` 回填有 job 的历史行；ignored/rejected 历史行没有 job，保持 0（控制台显示“未知 MR”）。迁移可重复执行，回滚需恢复升级前快照并启动匹配的旧二进制。新投递在事件可识别时记录 MR：Merge Request Hook 取 `object_attributes.iid`，Note Hook 取 `noteable_iid`（`object_attributes.iid` 是 note ID），Push Hook 不记录。

**lane 降级与证据缺口**：评审 lane 在 `no_submit`、`invalid_submit`、`context_too_long` 且未被取消时，不再丢弃整条 lane。执行器从 `PartialRunError.Result` 的已解码输出或 transcript 中最后一次 `submit_result` 尝试恢复 finding（每条单独校验，最多 50 条），先按 `Dossier.IgnoresPath` 过滤命中的 finding 并在 `PartialLaneOut.EvidenceGaps` 记录丢弃条数（避免发布器因 ignored finding 把整份评审判为 stale），节点以 `PartialLaneOut` 完成；lanes 流的 `cr.*` code-review lane 也在同一降级范围，legacy 流的 code-review 节点是 required、保持原失败语义。`gather` 仍写入携带 `error_kind`、回合数与输入/输出 token 的 evidence gap，因此 verdict 不会变成 `PASS`，已有 P0/P1 的 `BLOCKING` 保持。validate lane 的正常提交若含忽略路径的 finding 仍按既有 hard failure 处理。unsafe、取消、timeout 和 token 预算仍按原失败语义处理。降级另记一条 WARN `review lane downgraded to evidence gap`（含 `recovered_findings`），不记录错误正文。

**引擎 WARN**：`pkg/dag` 新增可选 `Logger`；未注入时行为完全不变。调度器直接产生的 `queue_timeout`（排队判定与等待许可两条路径）、`expand_failed`、`invalid_output` 各记一条 WARN `dag node failed`，字段为 `workflow_id`、`node_id`、`node_kind`、`error_kind`，不含错误正文或凭据。生产装配已接入统一 logger。

**评审详情与统计的降级可见性**：评审详情新增 `material_warnings`（dossier 的材料降级）、`scope`（全量/增量、head、文件数、无法定位数）、`generated_files`/`generated_paths`；控制台在“未完成原因/评审诊断”区展示材料降级，并新增“评审范围”面板。统计页展示 `feedback_collection`、`workspace_capacity`（超限 `role="alert"`）与 `by_model[].errors_by_kind`。旧服务端缺少这些字段时显示“不可用”，不显示为零或健康。

**历史讨论 intent 清理**：项目删除时仍保留 `discussion_intents` 并把 `verification_required` 置 1（远端讨论仍在），但已删除项目的行永远无法再被确认。Retention 巡检新增 `PurgeOrphanedDiscussionIntents`，只删除项目已不存在的行；存活项目（包括未确认 intent）不受影响。该清理随 retention 启动时立即执行一次，之后按保留间隔运行。

### 目标提交代码图谱与默认分支同步（#604）

**无迁移、无必改配置**：本次变更不新增数据库迁移和配置项，已挂载的配置继续有效（包括 `default_extensions` 与 `x-review.index_command`）。内置 wrapper 随镜像发布，升级镜像即生效；非容器部署需把仓库中更新后的 `scripts/codebase-memory-mcp.sh` 重新安装到 `/usr/local/bin/tribunal-codebase-memory-mcp`。升级与回滚仍按[通用升级与回滚步骤](#通用升级与回滚步骤)执行。

升级后可见的行为变化：

- 共享索引不能证明就是目标提交的评审（主要是目标提交与工作区索引不一致），现在每次都会完整索引一次本次评审的 base checkout（见[目标提交代码图谱](#目标提交代码图谱)）：占用 CPU、磁盘和时间，等待名额最长 5 分钟、索引最长 10 分钟（分别计时），进程内最多 2 个同时运行；规划容量时按这类评审的并发数估算。默认分支 MR 在工作区索引已跟上时不额外索引。
- 项目默认分支会随 GitLab 自动同步（见[默认分支同步](#默认分支同步)）。登记后在 GitLab 上改过默认分支的项目，会在升级后的第一次工作区刷新、onboarding 或评审准备时被更新，并改变未配置 `target_branches` 时哪些 MR 被评审、哪些 push 触发刷新。
- wrapper 的运行时目录只在 `$HOME/run` 超过 57 字节时移到 `/tmp/tcbm-10001/`（见[图谱管理与排查](#图谱管理与排查)的「运行时目录」）：标准镜像布局下项目的图谱服务（52 到 57 字节，项目 ID 不超过 6 位）位置不变，评审的目标图谱走 `/tmp`，因此 `/tmp` 须对服务用户可写；图谱数据和缓存位置不变。
- dossier `workspace_provenance` 新增的 `index_source` 是可选字段：升级前生成的 dossier 没有它，按共享工作区索引解释，照常可读、可恢复。

### 通用升级与回滚步骤

升级步骤：

1. 记录当前镜像 tag/digest。
   - 升级前让在途评审结束（或取消）：回滚到升级前快照会让旧版本续跑快照时仍在途的评审，其结果可能覆盖升级后已发布到 GitLab 的汇总和状态评论（升级夹具演练中观察到）。
   - 升级后的首次启动会运行[启动追赶扫描](#启动追赶扫描)，把窗口内从未评审的 MR 入队评审并产生模型用量；不希望如此时，升级这次启动前先设置 `gitlab.catch_up.enabled: false`，确认后按需改回（修改需重启）。
2. 按第 7 节核对生效路径与全部挂载，停止旧服务并备份、核验数据库和所有工作区，另存实际挂载配置、秘密和镜像 digest。只有符合默认布局前提时才能使用 [Compose](#compose-停机备份)或[独立容器](#单独-docker-run-停机备份)示例；在启动新镜像前保持旧服务停止。镜像升级不会改写宿主机配置文件：Compose 默认挂载宿主机 `config/server.docker.yaml`，自定义部署也可能挂载旧的 `server.yaml`。升级到 v1.2.0 时，另按 [默认扩展授权迁移](#默认扩展授权迁移) 核对并更新 `default_extensions`，保留管理员自定义项。
3. 隔离验证并获得部署授权后，拉取并启动新镜像，继续使用原来的全部数据挂载、同一 `REVIEW_MASTER_KEY` 和真实配置。
4. 等待 `/readyz` 返回 200，检查日志和关键功能。
5. 在控制台“扩展 → 块绑定”核对实际授予是否与生效配置一致；管理员改过或解绑的绑定保留，控制台以实际绑定为准。文件声明生效后，块绑定 API 不返回它的数据库行；控制台可能显示为空绑定，不要为消除空行而重新保存。包含 #160 的版本起，保存前先刷新控制台并加载完整列表，PUT 必须带 `expected_revision`；脚本按 [块绑定写入版本校验迁移](#块绑定写入版本校验迁移v120) 更新。修改挂载配置文件后用 `docker compose up -d --force-recreate --wait --wait-timeout 120` 重启再核对；数据库中的绑定写操作本身在保存后立即生效，但本节的升级流程仍按配置变更重启一次。

回滚步骤：

1. 停止新容器。
2. 按第 7 节将升级前数据库和全部工作区快照恢复到匹配原布局的新空卷或空目录，不覆盖旧数据。
3. 在启动旧镜像之前隔离入站，并阻断 GitLab/OAuth/provider 出站访问；旧版也可能在启动时自动恢复任务和重试发布。先在隔离环境核对 pending 任务及已有 GitLab 副作用，核对完成并获授权前不解除出站限制。
4. 使用旧镜像、匹配配置及原主密钥启动恢复副本；不能因启动成功就对普通用户开放。完整安全边界见 [回退触发与操作计划](delivery-readiness.md#回退触发与操作计划)。

注意事项：

- 内置扩展随平台升级：新镜像附带的 codebase-memory-mcp 配置（版本、参数）在下次启动时写入已登记的内置服务器，并把内置项恢复为启用；默认工具白名单在块绑定仍是默认机制写入的样子时同步更新，管理员改过的绑定和 YAML `blocks` 中声明的块不动。首次启动后才在 YAML `blocks` 中声明的块：升级到 v1.2.0 时，数据库里该块若仍等于 `block:<block>` 快照，启动时删除并以 YAML 为准（日志 `file configuration replaces default block binding`）；管理员改过的绑定仍以数据库为准。v1.2.0 还需要行内每个条目都能由 `extension_defaults` 中 `applied` 的默认 grant detail 证明；行含自建授权或 detail 缺失/无法解析时保留该行，数据库绑定继续覆盖 YAML。内置 Skill 刷新失败（例如修改了 `workspace.root`）只记 Warn 日志 `built-in skill refresh failed`，不阻断启动。已有部署若在数据库或 `mcp.config` 中自建了同名 `codebase-memory` 服务器，服务不会接管它，也不会绑定它的工具。
- **文件绑定与旧配置（v1.2.0）**：数据库平台绑定按块覆盖文件 `blocks`。只有行内容等于 `block:<block>` 快照、且每个条目都能由 `extension_defaults` 中 `applied` 的默认 grant detail 认领时，默认机制才释放该行；行上有自建授权或台账不可证明时，文件块不生效。旧配置中的 `default_extensions` 会继续生效，授权矩阵不会自动收窄。核对和迁移步骤见 [默认扩展授权迁移](#默认扩展授权迁移)。
- 升级内置的 codebase-memory-mcp 版本时，按 [内置 codebase-memory-mcp](design/06-config.md#内置-codebase-memory-mcp) 同时更新 Dockerfile 版本与 SHA-256、`third_party/codebase-memory-mcp/` 和许可证清单，并重新跑 Docker smoke。
- 镜像 tag 改为 `tribunal:*`；旧镜像的仓库名是 `crc-review`，升级时重新构建或改 tag。Compose 项目名 `crc-review`、旧数据卷 `crc-review_data` 和 `crc-data` 刻意不改名；默认布局可继续挂载原卷，自定义布局还须保留全部实际数据挂载。
- 管理 CLI 改用 `tribunalctl`；旧镜像路径 `/app/reviewctl` 以兼容符号链接保留。源码用户改用 `go run ./cmd/tribunalctl`。
- 环境变量主名改为 `TRIBUNAL_SESSION_KEY`、`TRIBUNAL_PUBLIC_URL`、`TRIBUNAL_HTTP_PORT`；旧 `CRC_*` 名仍兼容，新旧同时设置时新名优先。三个旧名只要配置了非空值，都会各记录一次弃用日志；日志只含变量名、不含值。日志表示旧名仍配置，不代表旧值一定生效或一定被忽略。升级时复用原 session key 的同一个值，否则现有浏览器会话失效。
- 旧二进制直接读取已被新版本迁移过的 schema 不受支持。仅回退镜像而不恢复数据快照，可能因列/表变化失败或产生错误数据。
- 不要更换 `REVIEW_MASTER_KEY`，否则已保存的项目凭据无法解密。
- 生产环境使用不可变 tag 或 digest，保留旧镜像以便回滚。
- 升级窗口内不要同时运行两个容器指向同一个 SQLite 数据卷。

### 块绑定写入版本校验迁移（v1.2.0）

v1.2.0 起，所有 `PUT /api/v1/block-bindings/{block}` 必须带 `expected_revision`。这是破坏性 API 变更，后端没有关闭校验的开关。升级时必须同时更新控制台和调用脚本，不能只替换服务端镜像。

1. 先升级服务端和前端到同一版本，再强制刷新浏览器控制台（或清除缓存）。旧控制台可能在浏览器中继续运行，保存时收到 `400`；刷新后重新打开“扩展 → 块绑定”。
2. 对每个要写的 `scope` / `project_id`，先 `GET /api/v1/block-bindings?scope=...&project_id=...&limit=...` 读取完整列表，不能只读第一页。取同一行（`scope`、`project_id`、`block` 都匹配）的 `revision`；没有该行时用字面值 `absent`。
3. PUT 请求体加入 `expected_revision`，例如 `{"scope":"platform","mcp_tools":[],"skills":[],"expected_revision":"<revision>"}`。
4. 收到 `409` 表示该行已被其他写入（包括恢复默认）改变。重新读取完整列表，重建草稿，再用新 `revision` 重试；不要复用旧值，也不要删除字段绕过。
5. 收到 `400` 时检查字段是否缺失、是否使用了 `ABSENT`、大写十六进制或带空白。只接受 `absent` 或 64 位小写 SHA-256 摘要。
6. 控制台保存前必须加载完整的分页列表。对已存在但未加载的行，调用方没有可用 `revision`；用 `absent` 保存会返回 `409`，不会覆盖。服务端只校验所写行的基线，不能补回调用方从未加载的行。升级后先确认控制台显示全部绑定，再执行保存。

平台 scope 的数据库行会覆盖配置文件 `blocks`。如果某块当前只由文件声明、API 列表没有该行，用 `absent` 保存空数组会创建数据库行并停止该块的文件声明。控制台应在保存前明确提示；脚本迁移时不要盲目用 `absent` 清空配置，先核对生效来源。

`POST .../restore-defaults` 只在平台绑定的内容或存在性改变时更新相关块的 `revision`；仅更新 ledger 或没有变化时不变。预览后执行前，其他写入若改变预览指纹（相关平台绑定、ledger 等），执行返回 `409`。保存草稿、恢复默认和脚本写入之间必须重新读取。

### 默认扩展授权迁移

本节适用于 v1.2.0 及之后的版本。本节处理默认授权收窄、恢复默认 API，以及文件 `blocks` 与数据库平台块绑定不一致的情况。先核对事实：

- 镜像升级不会改写宿主机挂载的配置文件。Compose 默认把宿主机 `config/server.docker.yaml` 挂到容器内；自定义部署也可能挂载旧的 `server.yaml`。旧文件中的 `default_extensions` 会继续生效，旧授权不会自动收窄。
- 启动时先应用默认扩展，再加载平台扩展。数据库中的平台块绑定按块覆盖文件 `blocks`（`loadStoredPlatformExtensions`），文件声明不会自动覆盖已有平台行。
- 默认机制只释放能证明纯默认的平台行（`purelyDefaultOwned`）：行内容必须等于 `block:<block>` 快照，且行内每个 MCP 工具和 Skill 都能由 `extension_defaults` 中 `applied` 的默认 grant detail 认领。行上有自建授权，或任一 grant detail 缺失、无法解析，数据库行保留，文件 `blocks` 不生效。
- 恢复默认只移除已登记内置扩展在选中块上的授权；自建扩展授权、项目级绑定保留，恢复默认本身不改变启用状态。它不会删除平台行，也不修改文件 `blocks`。没有删除块绑定的 API。
- 文件声明某块后，恢复默认对该块返回 `skipped(file_binding)`，所以迁移时不能一边保留文件声明一边恢复。文件声明生效后，块绑定 API 不返回它的数据库行；控制台可能显示为空绑定，不要把空绑定保存回数据库。

#### 升级前核对配置

1. 按第 7 节停止服务并备份数据库、WAL/SHM、全部工作区、实际挂载配置、`REVIEW_MASTER_KEY` 和镜像 digest。备份期间保持服务停止。
2. 核对实际挂载的配置文件及其来源。Compose 默认读取宿主机 `config/server.docker.yaml`；自定义部署可能是 `server.yaml`。使用实际挂载的文件，不要只看仓库示例。
3. 对照实际配置、仓库内 `config/server.docker.yaml` 和 `config/server.example.yaml` 的 `default_extensions`，按需更新工具矩阵。保留管理员添加的 MCP 服务器、Skill 和自定义授权项；不要用示例整段覆盖生产配置。
4. 若继续使用顶层 `blocks` 声明块，确认文件内容是完整绑定。文件声明会跳过该块的默认授权，所以文件里必须同时写出需要的默认工具和要保留的自建授权。MCP 工具名带 `mcp__<server>__<tool>` 前缀。
5. 启动新镜像后，在控制台“扩展 → 块绑定”的平台范围核对：未由文件 `blocks` 接管、且未被管理员改过的块应与生效配置的矩阵一致；管理员改过或解绑的绑定保留，控制台以实际绑定为准。文件声明块由配置文件直接提供，块绑定 API 不返回它的数据库行，控制台可能显示为空绑定，不能把空行当作失败，也不要保存空绑定。修改挂载配置文件后执行 `docker compose up -d --force-recreate --wait --wait-timeout 120`，再核对一次；数据库中的绑定写操作保存后立即生效，但配置文件变更仍需重启。`restart` 不会加载新的容器环境变量；已挂载的配置文件会重新读取，但不能替代环境变量或 Compose 层配置变更。

#### 从数据库绑定迁移到文件声明

只有需要让文件 `blocks` 接管某个块时执行本节。只想让新默认生效、继续由控制台管理绑定时，不写文件 `blocks`，直接按需调整绑定或执行恢复默认；保存或恢复后立即生效，无需重启。

前置条件：已完成上面的备份和配置核对；能访问平台管理员账号；不要直接修改或删除数据库中的绑定行。

1. **在独立草稿中准备文件声明。** 在仓库外或不受服务读取的副本中，为每个要迁移的块写出完整目标绑定，包含要保留的自建授权和该块需要的默认授权。先不要写入实际挂载配置，避免文件声明提前生效。示例：

   ```yaml
   blocks:
     review:
       mcp_tools:
         - mcp__codebase-memory__get_code_snippet
         - mcp__team__lookup
       skills:
         - code-review
   ```

   上例中 `mcp__team__lookup` 是管理员自建授权，必须在第 3 步从数据库绑定清除前先写入这份草稿，否则会丢失。示例只列出一个默认工具，实际草稿要写全该块需要的全部默认授权；文件声明不会与默认授权合并。

2. **临时移除生效中的文件声明并重启。** 如果当前生效配置已经声明该块，恢复默认会返回 `skipped(file_binding)`。从实际挂载配置中临时移除该块（或移除整个 `blocks` 条目），执行 `docker compose up -d --force-recreate --wait --wait-timeout 120`。草稿保持不生效；此步骤只影响文件声明，数据库绑定不变。

3. **清除数据库绑定中的自建授权。** 在控制台“扩展 → 块绑定”选择平台范围，取消勾选该块的自建 MCP 工具和 Skill，保存。也可以对 `PUT /api/v1/block-bindings/{block}` 提交完整 `mcp_tools` 和 `skills` 数组。不要用 SQL 删除行或改 `extension_defaults` 台账；没有删除绑定的 API，清除授权就是保存去掉这些条目的完整绑定。

4. **对该块执行恢复默认。** 在“块绑定”里点该块的“恢复默认”，先看预览再确认。恢复只处理平台级绑定，会移除已登记内置扩展在该块的授权，保留自建扩展授权，并重建默认授权台账。移除项应只涉及已登记的内置扩展（当前为 `codebase-memory` 和内置 Skill）；如果预览要移除其他服务器或 Skill 的授权，停止操作，核对台账和绑定来源。`restart_required` 为 `false`，恢复后的绑定在下一次评审解析时生效，无需重启。

5. **启用草稿中的文件声明并重启。** 把第 1 步草稿中的完整 `blocks` 条目写入实际挂载配置，执行 `docker compose up -d --force-recreate --wait --wait-timeout 120`。启动日志应出现 `file configuration replaces default block binding`，表示纯默认行已释放，文件绑定生效。

6. **核对结果。** 文件声明生效后，块绑定 API 不返回它的数据库行；控制台可能显示为空绑定，这是预期。其他块仍按默认或管理员绑定。若没有释放日志、恢复预览显示 `skipped`、或无法确认 `extension_defaults` 台账完整，停止操作并核对备份、实际配置和数据库，不要手工删除数据库行。

### 单一评审档位升级

**这是行为变更。** Tribunal 现在只有一个评审档位 `default`：`explore` 只读探索 → 四路并行评审（`code-review`、`review`、`reasoner`、`validate`）→ 裁决（`gather` → `verify.N` 反证 P0/P1 → `adjudicate`）→ 报告（`synthesize`，代码渲染）。没有档位选择，也没有可配置的旧图回退；`onboarding` 档位仍存在，只用于项目接入。

影响：

- **token 用量预期更大。** 每次评审运行的 LLM agent 节点从原来的一两个增加到多个（`explore`、每个包的 `code-review` 与 `review`、`reasoner`、`validate`，另有每条 P0/P1 的 `verify`）。具体增幅以后另行测量，此处不给出数字；升级后按实际用量核对 `budget.max_tokens`。`budget.deadline` 默认从 20m 改为 30m（本节的 30m 是 v1.3.0 的行为；后续 #451 已改为 0s，见[评审回合、超时与评论合并](#评审回合超时与评论合并451)）。
- **工作流身份变化。** 提示词新增 `explore.md`、`review.md`、`validate.md`，`_platform_rules.md` 升到 v5，`TaskRenderVersion` 由 4 改为 5。评审档位和提示词身份已变化，升级前创建的未终态工作流在启动恢复时被取消，不会在新版本下续跑、重试或发布；升级前按[多 Provider 配置](#多-provider-配置)第 4 步核对未完成评审和待发布结果，需要时等待其结束或接受取消后重新触发。
- **已有的 `reasoner` 块绑定开始生效。** reasoner 一路现在以块 `reasoner` 运行，此前登记在该块上的 MCP 工具和 Skill 绑定会开始作用于它；升级前核对这些绑定。
- **挂载的配置文件需要手工补充工具授权。** 镜像不会改写已挂载的配置文件。要让 `explore` 和 `validate` 使用 codebase-memory 工具，把这两个块加入 `default_extensions.mcp_servers[].tools`（见 `config/server.example.yaml`）；否则这两路只带内置的 `read_file` / `grep` 运行。
- **MCP 绑定缺口会让评审不是干净的 PASS。** `explore`、`validate` 和 `reasoner` 与 `code-review`、`review` 一样在代码拥有的 `tool_gaps` 字段记录绑定工具缺失，原本的 PASS 改判 INCOMPLETE；已是 BLOCKING 的结论不变。
- **验证通道不运行测试。** `validate` 只读 GitLab pipeline 状态、失败 job 日志片段和代码；没有 pipeline 或日志不足时报告「验证通道 BLOCKED：<原因>」告警，不降为 INCOMPLETE。`validate` 为 `FAIL` 时，增量过滤之后必须仍有该节点范围内的 P0/P1 finding 来解释，否则结论为 INCOMPLETE（而不是 PASS）；无 `path` 的 finding 视为仍在范围内，已有已发布 P0/P1 时保留 BLOCKING；被 `verify.N` 反证的 P1 仍算作该 `FAIL` 的代码证据。
- **任一路评审失败会使结论为 INCOMPLETE。** 其他各路的 findings 仍会发布；已有已发布 P0/P1 时 verdict 保持 BLOCKING，缺口写入评审提示。
- **已知限制。** `explore` 是可选节点，但只在 token 预算在它开始前已耗尽时才会被跳过；此时 `plan` 也被跳过，工作流在没有结论的情况下结束。四路并行评审不预留 token 预算，有界超支随并行节点数增加。探索摘要（不超过 6000 字符）与 diff 共用任务预算。

配置迁移：`config.Load` 不会因旧配置失败，但旧字段会被迁移或忽略，每项在启动日志产生一行 WARN `configuration was migrated or ignored: <字段…>`，只含字段名，不含值。逐项处理表见[配置设计 · 评审档位](design/06-config.md#评审档位profiles)。

升级操作：

1. 先按第 8 节的通用步骤备份并记录当前镜像、实际挂载配置。
2. 把 `profiles.default` 改成新字段：`propose` 改为 `provider` 与 `lanes.code_review` / `lanes.review`，`reasoner.provider` 改为 `lanes.reasoner.provider`，`challenge.provider: cross` 改为明确的 `challenge.provider`，不再写 `plan.mode`、`plan.provider`、`consensus`、`on_uncertain`、`synthesize`、`budget.max_extends`。
3. 删除 `default`、`onboarding` 以外的档位，并清理引用它们的位置：项目的档位（用 `PATCH /api/v1/projects/{id}` 改为 `default`）、`settings.profile_by_label`、仓库 `.gitlab-review.yml` 的 `profile` 和评论命令。这些位置遗留的旧档位名在评审时按 `default` 处理，但保存时只接受 `default`：项目注册或更新为其他档位返回 400 `unknown profile`，`/review <名称>` 的名称不是 `default` 时命令被忽略；保存 `settings.profile_by_label` 时，值不是 `default` 的映射（包括 `onboarding` 和已移除的档位）被丢弃而不是被拒绝，遗留设置仍可编辑。`onboarding` 在这些位置都不被接受为评审档位。
4. 运行 `--check-config` 并启动，检查启动日志**没有** `configuration was migrated or ignored` 告警（迁移告警在配置校验之前输出，校验失败时同样可见）。`plan.max_packages` 高于 `min(17, (budget.max_nodes − 9) / 2)`（至少 1）时被降到该上界并告警，未配置而上界低于默认值 6 时静默降低；显式正数 `budget.deadline` 低于 30m 时也会告警（0 表示不设 deadline，不告警）。评审档位既没有 `provider` 也没有 `lanes.code_review.provider` 时，评审图构建失败，字段为 `provider`。若要 `explore` / `validate` 使用 codebase-memory 工具，先按上面的说明补充 `default_extensions.mcp_servers[].tools`。每条告警的字段名指出需要手工清理的配置；迁移得到的 provider 仍会被校验，错误会指向新字段，例如 `profiles.default.lanes.reasoner.provider`。
5. 在控制台「模型与档位」确认只出现 `default` 评审档位及固定的八步拓扑，`onboarding` 单独显示为「项目接入」；项目注册、项目设置和手动触发对话框不再有档位选择，项目列表没有档位列。
6. 在测试 MR 上触发一次完整评审并核对结果、用量和耗时；会产生模型费用，需事先取得授权。

**回退**：没有开关。回到旧评审图只能回退发布——恢复升级前的镜像（二进制）和备份的配置，步骤同第 8 节「回滚步骤」。本次变更没有新增数据库迁移；回退前仍按第 8 节核对未完成评审和待发布结果。

### 从 v1.0.0 升级到 v1.1.0

完整变更见 [CHANGELOG](../CHANGELOG.md#110---2026-10-26)。除了上面的通用步骤，这次升级还有以下几点：

1. **升级后旧版本读不了数据，回退只能靠备份。** 新版本启动时会：
   - 应用迁移 `0013_admin_bindings`、`0014_extension_defaults`、`0015_secret_migration`；
   - 在各服务初始化前运行 `MigrateProjectSecrets`，把已存的项目 token 和 webhook secret 改写成绑定项目与字段的新加密格式（前缀 `\x00tb1`）。

   v1.0.0 读不了新格式。所以必须先按[第 7 节](#7-sqlite-一致性备份与恢复)的实际布局做一致性备份；回退时恢复这份备份，不能只换回 v1.0.0 镜像。
2. **继续使用原来的 `REVIEW_MASTER_KEY`。** 迁移要用它解开旧密文。迁移是幂等的，每个字段单独迁移，迁移期间被并发修改的行会跳过。解不开的字段只记一条告警（只含 `project_id` 和字段名），保持原样，不阻止启动；这类字段在升级前使用时同样会失败，需要在设置页用「更新访问 Key」或 Webhook「重建」重新写入。某次启动后不再有旧格式字段时，服务在 `secret_migration` 表记下迁移完成；此后启动不再解开任何旧格式密文，遇到时保持原样并告警（只含 `project_id` 和字段名），该字段同样要重新写入。新部署首次启动即记为完成。
3. **镜像和 CLI 改了名，数据卷没改。** 用新代码重新构建镜像（`docker compose build`）。默认 Compose 项目名 `crc-review` 和数据卷 `crc-review_data` 保持不变，可直接沿用；自定义布局还须保留全部实际数据挂载。脚本里的 `/app/reviewctl` 可以继续用，建议改成 `/app/tribunalctl`。环境变量可以逐步改为 `TRIBUNAL_*` 新名，session key 要沿用原来的值。
4. **管理员配置。** `bootstrap_admins` 推荐改成 `id:<GitLab 用户 ID>`（用 `tribunalctl users list` 查 ID）。用户名写法暂时仍可用，但已弃用，启动时会记告警，迁移见 [用户名写法弃用与迁移](#bootstrap_admins-用户名写法弃用与迁移)：该用户名第一次以管理员身份出现时，会被绑定到当时的 GitLab 用户 ID 并写入 `admin_bindings`；之后其他账号即使改成这个用户名，也只有 viewer 权限。如果想换一个账号当管理员，改用 `id:` 写法。
5. **会话数量。** 每个用户最多保留 10 个浏览器会话，超出时淘汰该用户自己最旧的会话。升级时已有的会话保留，用户下次登录时才按上限淘汰。
6. **默认扩展。** 首次启动时会登记内置 Skill `code-review` 和内置 MCP 服务器 `codebase-memory`，并按 `default_extensions` 绑定到评审块。已有部署如果在数据库或 `mcp.config` 里自建了同名项，服务不会接管，也不会绑定它的工具。`config/server.docker.yaml` 已带默认配置；自定义配置文件要参照 [默认扩展配置](design/06-config.md#默认扩展default_extensions) 补上 `default_extensions`，不需要就写 `skills: []`。
7. **Webhook 的配置位置变了（历史行为）。** 从 v1.1.0 起，控制台注册项目不再创建 Webhook，需要在项目设置的「GitLab Webhook」面板里启用；这是升级到 v1.1.0 时的行为。当前版本已恢复为注册时默认自动创建 Webhook（`auto_webhook` 省略即为 `true`），显式传 `false` 或使用 CLI `--auto-webhook=false` 才走手工配置。已有项目的 Webhook 状态不受影响。

升级后检查：

```bash
docker compose logs --tail=200 review | grep -Ei 'migrat|secret|deprecat|error'
docker compose exec -T review /app/tribunalctl projects all
```

日志里不应出现 `stored project token cannot be decrypted` 或 `stored webhook secret cannot be decrypted` 告警，`projects all` 应列出全部已有项目。然后在控制台确认：内置 Skill 和 MCP 带「内置」标签；对一个已有项目执行「测试」MCP 或手动触发一次评审，确认能正常发布。

### 从 v1.1.0 升级到 v1.2.0

**v1.2.0 尚未发布：版本说明已合并，尚未打 tag，也未发布 Release。** 以下步骤以当前 `main` 的代码为准；打 tag 后需要重新核对镜像 digest。完整变更见 [CHANGELOG](../CHANGELOG.md) 的 `[1.2.0] - 2026-10-29` 段，验证状态见 [v1.2.0 验证状态](delivery-readiness.md#v120待发布验证状态)。真实实例验收（[#108](https://github.com/LeXwDeX/Tribunal/issues/108)）已于 2026-10-29 在隔离实例执行并通过，覆盖 `a113e08` 的迁移 `0016`–`0019`；后续已补做从 `a113e08` 到 `2621c44` 的升级，应用 `0020`–`0024` 并验证 #143 授权迁移；`0020`/`0022` 带历史数据回填、完整 2×2 矩阵和升级后新真实评审仍未验证，详见[交付就绪](delivery-readiness.md#v120-真实实例升级验收-20261103)。GitHub Actions 以当前 head 的 run 结果为准；发布前仍由维护者核对[验证状态](delivery-readiness.md#v120待发布验证状态)。

先按第 8 节的通用步骤操作：记录当前镜像 tag/digest，核对生效路径和全部挂载，停止旧容器并备份数据库和所有工作区。本次升级有这些额外注意点：

1. **先做一致性备份，九个迁移都不可回退。**
   - 本次新增 `0016_dossier_mr_title`、`0017_mcp_config_seal`、`0018_dossier_project`、`0019_job_defer_window`、`0020_review_command_replay`、`0021_repository_skill_authorizations`、`0022_discussion_intents`、`0023_repository_skill_snapshot_sha256`、`0024_workflow_usage_incomplete`，都没有 down migration。回退只能恢复升级前的全量快照，不能只换回 v1.1.0 镜像而保留已迁移数据库；旧版本读取新 schema 不受支持。
   - 升级前按[第 7 节](#7-sqlite-一致性备份与恢复)停止服务，备份生效数据库、可能存在的 `-wal`/`-shm` 和所有工作区；只有符合默认配置与挂载前提时才能复制整个 `/app/data`。运行中只复制数据库文件会漏掉 WAL，不是一致备份。
   - 另存实际挂载配置、镜像 digest 和 `REVIEW_MASTER_KEY`。镜像升级不会改写宿主机配置文件；使用与 v1.2.0 匹配的实际挂载配置。恢复使用匹配布局的新空卷或空目录，不把快照覆盖到旧数据，也不混入旧 WAL。
2. **迁移 `0016_dossier_mr_title` 只追加列，但仍然要先备份。**
   - 迁移对 `workflow_dossiers` 执行 `ALTER TABLE ... ADD COLUMN mr_title TEXT NOT NULL DEFAULT ''`，不改写已有行，不回填旧评审，也不改变既有索引。
   - 升级后已有评审的标题为空：列表接口省略 `mr_title`，控制台继续显示 `!iid`。这是预期行为，不需要回填，也无法从旧数据恢复标题。
3. **迁移 `0017_mcp_config_seal` 会加密已存 MCP 配置。**
   - 启动时使用原 `REVIEW_MASTER_KEY`，在事务中把平台、项目、停用及内置 MCP 配置加密到 `config_enc`，清空旧明文列并写入密钥校验标记；错误密钥、损坏的 MCP 配置或写入失败会阻止启动。结构迁移完成不代表数据回填完成。
   - 不能更换主密钥。首次回填的密钥校验、启动失败处理和回退边界见 [MCP 配置加密升级](#mcp-配置加密升级v120)。
   - 升级后 API 不再提供可读回的 MCP 配置，响应统一为 `config: {}`；仅改名或启停时省略 `config`。旧程序可能把 `{}` 当作配置或重新写入明文，不能只替换镜像回退。
   - 迁移只清空当前逻辑列，不保证历史 WAL、SQLite 空闲页、文件系统快照或备份中的明文已擦除。
4. **迁移 `0018_dossier_project` 回填 dossier 项目归属。**
   - 旧记录仅根据实际关联的 workflow 回填；没有关联的旧孤儿保持未知归属，不从快照猜测，也不改压缩快照内容。
   - 升级前按第 7 节做一致性备份；此迁移没有 down migration，回退须恢复升级前完整快照及匹配旧程序。运行时的孤儿清理行为见 [dossier 归属迁移](#dossier-归属迁移v120)。

`0019_job_defer_window` 只给 `jobs` 追加 `defer_since TEXT`。任务连续因执行权争用被延后超过固定的 15 分钟窗口时按失败结算，`last_error` 为 `execution deferral window exceeded`，不再无限延长；旧行保持 NULL 兼容。该窗口不是配置项。该迁移同样没有 down migration，回退须恢复升级前快照。

v1.2.0 还会应用 `0020_review_command_replay`，新建受理身份、隔离和回填标记表，不改写已有行。启动时回填可证明的受理身份，同时隔离可识别但无法证明受理的旧命令。隔离命令不会自动执行；历史完全不可识别时，新 UUID 的旧事件仍可能被当成新命令。迁移没有 down migration；升级前停止旧实例并做一致性备份，回退须恢复升级前快照。证据规则、查询和恢复动作见 [命令重放幂等迁移](#命令重放幂等迁移v120)。
5. **ignore 保护范围扩大。**
   - 有效 ignore 非空时，仓库读取和证据检查遵守同一规则；无法证明符合规则的 MCP 工具及全量图谱索引不再执行，无来源证明的历史上下文不再注入。
   - 默认 ignore 非空，因此默认图谱能力会降级。这是安全降级：不记 `tool_gaps`，不会把 PASS 改为 INCOMPLETE。仅有索引身份无法证明且 ignore 为空时，实际启用并绑定了工具的节点仍记为覆盖缺口；自 #603 起每个节点只记一条 `tool_gaps`（写明被拦下的绑定工具数，以及索引与目标提交取前 8 位的短 ID，缺失时为 `unknown`），不再每个工具一条。
   - 管理员绑定、历史上下文和旧索引保留。缺少版本化策略的旧工作流不续跑或重发，需要重新触发评审。详见 [ignore 安全边界](#ignore-安全边界)。
6. **日志字段改名，检索和告警要同步调整。**
   - 生产日志不再输出原始错误文本，原 `error` 字段改为 `error_class`（脱敏类别，例如 `timeout`、`canceled`、`internal`、`mr_closed`）。
   - 任务结算日志 `review job settled without retry`、`workspace job settled without retry` 的 `reason` 字段也改名为 `error_class`，值为 `mr_closed`、`review_superseded`、`stale_publication`、`permanent_job` 等。
   - 评审筛选、发布失败、扩展绑定跳过等业务 `reason` 字段仍然存在。不要把所有 `reason` 检索都直接替换成 `error_class`。
   - `scripts/logcheck` 随 `go test ./...` 运行；本地修改代码后先跑它，避免在 logger 调用里记录 `err` 或 `err.Error()`。
7. **启动锁：两个实例不能共用数据目录。**
   - 新版本在打开 SQLite 前对数据库所在目录的 `tribunal.lock` 加 `flock` 独占锁（默认容器配置下为 `/app/data/tribunal.lock`）。锁被占用时，服务记录带锁文件路径的错误日志并以退出码 1 退出，不会打开数据库。
   - 同一数据目录只能有一个进程；同一宿主机上多个容器共用同一卷可以互斥，但跨主机的 NFS 等网络文件系统不受保护。
   - 锁随进程退出由内核释放，崩溃后无需清理；`tribunal.lock` 文件残留是正常的，不要手工删除。锁的限制见[镜像内容与边界](#1-镜像内容与边界)。
8. **`bootstrap_admins` 用户名写法已弃用。**
   - 用户名条目仍可用，但启动时每个条目记一条 `WARN`，含 `index` 及绑定状态或替代值，不含用户名；已绑定时给出 `replacement=id:<N>`。
   - 计划和注意点见 [用户名写法弃用与迁移](#bootstrap_admins-用户名写法弃用与迁移)。计划在 v2.0.0 移除；在此之前改用 `id:<GitLab 用户 ID>`。
   - `id:` 写法不受影响，也不需要在升级时重新绑定。
9. **Webhook 存储失败改返回 503。** 查项目、写投递记录或入队失败时，`POST /webhooks/gitlab` 返回 503，不再返回 200 加 `ignored: storage_error`。GitLab 收到 503 时会把这次投递记为失败；连续失败可能自动停用 hook，升级后要检查 GitLab 端的 hook 状态。已停用的 hook 是否需要重新启用、失败投递能否用 Resend request 手动重发，取决于 GitLab 版本和实例配置，见 [Webhook 失败与恢复](#webhook-失败与恢复)。
10. **全局会话上限优先保留管理员。** 全局 4096 个会话的兜底上限触发时，先淘汰非管理员的最旧会话。角色按当前 `bootstrap_admins` 刷新，改配置并重启后不需要用户重新登录。每用户 10 个会话的上限不变，无需迁移。
11. **升级后检查。**
    - `docker compose logs` 中不应出现迁移失败、`data directory is locked by another Tribunal instance`、MCP 密钥校验失败或 `bootstrap_admins` 未预期的弃用告警。
    - `/readyz` 返回 200；已有项目可正常读取，已有评审列表可打开，旧评审显示 `!iid` 而不是报错。
    - MCP 服务器列表和详情返回 `config: {}`；内置 `codebase-memory` 仍在，默认 ignore 下评审不再因 MCP 工具记为覆盖缺口。
    - 触发一次新评审，确认列表能显示 `mr_title`，日志检索使用 `error_class` 仍能命中；被 ignore 的路径不出现在评论中。
    - 真实实例升级已在隔离实例执行：较早一次覆盖 `a113e08` 的 `0016`–`0019`，后续升级应用 `0020`–`0024` 并验证 #143 授权迁移；`0020`/`0022` 带历史数据回填、完整 2×2 矩阵和升级后新真实评审仍未验证。实例验收不等于 GitHub Actions 通过，也不等于发布放行，发布前仍由维护者核对[验证状态](delivery-readiness.md#v120待发布验证状态)。

## 9. 无外部凭据的本地烟测

没有 Docker 时，可用本机 Go 和临时数据目录验证启动、readiness 和 OAuth 默认关闭行为。该烟测不接触 GitLab、模型 provider 或真实 OAuth。

在受控的隔离环境执行以下完整代码块，不要拆分。先确认 `127.0.0.1:18080` 空闲且测试期间不会被其他进程使用；健康接口本身不能证明进程身份。它不启动 Docker；会构建前端，修改本检出的 `web` 构建产物，并在私有临时目录启动本次二进制。不要在不可信同 UID 进程或不受控目录的环境中运行。

```bash
(
  set +x
  set -eu
  set -o pipefail
  unset REVIEW_MASTER_KEY REVIEW_ADMIN_TOKEN TRIBUNAL_SESSION_KEY
  TMP="$(mktemp -d)"
  PID=
  cleanup_smoke() {
    for child in $(jobs -pr); do
      if [ "$child" = "$PID" ]; then kill "$PID" 2>/dev/null || true; fi
    done
    if [ -n "$PID" ]; then wait "$PID" 2>/dev/null || true; fi
    rm -rf -- "$TMP"
  }
  trap cleanup_smoke EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  mkdir -p "$TMP/npm-home"
  (
    cd web
    /usr/bin/env -i PATH="$PATH" HOME="$TMP/npm-home" npm ci
    /usr/bin/env -i PATH="$PATH" HOME="$TMP/npm-home" npm run build
  )
  go build -o "$TMP/tribunal-server" ./cmd/server

  REVIEW_MASTER_KEY="$(openssl rand -base64 32)"
  REVIEW_ADMIN_TOKEN="$(openssl rand -hex 32)"
  TRIBUNAL_SESSION_KEY="$(openssl rand -base64 32)"
  export REVIEW_MASTER_KEY REVIEW_ADMIN_TOKEN TRIBUNAL_SESSION_KEY
  cat > "$TMP/override.yaml" <<EOF
server:
  listen: "127.0.0.1:18080"
  public_url: "http://127.0.0.1:18080"
storage:
  dsn: "file:$TMP/data/review.db"
workspace:
  root: "$TMP/workspaces"
EOF
  "$TMP/tribunal-server" --config config/server.example.yaml \
    --config "$TMP/override.yaml" --check-config
  "$TMP/tribunal-server" --config config/server.example.yaml \
    --config "$TMP/override.yaml" >"$TMP/server.log" 2>&1 &
  PID=$!
  for ((i=0; i<50; i++)); do
    kill -0 "$PID"
    if [ "$(curl -fsS --max-time 2 -o /dev/null -w '%{http_code}' http://127.0.0.1:18080/readyz 2>/dev/null)" = 200 ]; then break; fi
    sleep 0.2
  done
  [ "$(curl -fsS --max-time 2 -o /dev/null -w '%{http_code}' http://127.0.0.1:18080/healthz)" = 200 ]
  [ "$(curl -fsS --max-time 2 -o /dev/null -w '%{http_code}' http://127.0.0.1:18080/readyz)" = 200 ]
  [ "$(curl -sS --max-time 2 -o /dev/null -w '%{http_code}' http://127.0.0.1:18080/)" = 200 ]
  [ "$(curl -sS --max-time 2 -o /dev/null -w '%{http_code}' http://127.0.0.1:18080/auth/login)" = 503 ]
  [ "$(printf 'Authorization: Bearer %s\n' "$REVIEW_ADMIN_TOKEN" |
    curl -fsS --max-time 2 -o /dev/null -w '%{http_code}' -H @- http://127.0.0.1:18080/api/v1/projects)" = 200 ]

  export GITLAB_OAUTH_CLIENT_ID="dummy-client-id"
  export GITLAB_OAUTH_CLIENT_SECRET="dummy-client-secret"
  cat > "$TMP/oauth.yaml" <<EOF
server:
  listen: "127.0.0.1:18081"
  public_url: "https://review.example.internal"
auth:
  oauth:
    client_id_env: GITLAB_OAUTH_CLIENT_ID
    client_secret_env: GITLAB_OAUTH_CLIENT_SECRET
  bootstrap_admins: ["id:42"]
storage:
  dsn: "file:$TMP/oauth-data/review.db"
workspace:
  root: "$TMP/oauth-workspaces"
EOF
  "$TMP/tribunal-server" --config config/server.example.yaml \
    --config "$TMP/oauth.yaml" --check-config
)
```

三个烟测密钥只存在于子 shell 和其子进程中，成功、失败或中断后不改变调用者的值或导出状态；`npm ci` 和构建只接收继承的 PATH 与临时 HOME，不继承其他环境变量。临时管理员 token 只经标准输入传给 curl，不作为命令行参数。子 shell 在退出时尝试停止其运行中的后台任务并删除本次临时目录；任务检查和发信号不是原子操作，不能在有不可信进程或共享端口的环境保证停机所有权。SIGKILL、机器故障等也可能跳过清理，应在受控环境核对残留，不要按 PID 盲目停止其他进程。

预期两个 `--check-config` 输出 `configuration OK`；`/healthz`、`/readyz`、`/` 和带临时 Bearer 管理令牌的 `/api/v1/projects` 返回 200；未配置 OAuth 时 `/auth/login` 返回 503。任一步失败即停止。OAuth 检查只验证配置结构和环境变量引用，不证明 GitLab 回调、token 交换或用户角色映射已经通过真实集成验收。

### Docker 可用时的 Compose 烟测

仓库提供可重复的无外部凭据检查，CI 的 `docker` job 调用同一个脚本：

```bash
bash scripts/docker-smoke.sh
```

脚本使用独立临时 Compose 项目、数据卷、假环境变量和随机宿主机端口，不使用用户 `.env` 的真实凭据，也不登记真实项目。它验证 Compose 配置、镜像构建、非 root 身份、卷权限、Git、许可证、静态控制台、健康接口、Bearer CLI、默认 OAuth 关闭、内置 codebase-memory-mcp（版本、wrapper、兼容链接、许可证、CLI 在隔离 `HOME` 中建索引、默认服务器已登记且测试接口只列出只读工具），以及重建容器后数据仍存在。退出时只清理本次测试拥有的资源，不执行全局 prune。该脚本需要真实 Docker daemon；仅通过 shell 语法检查不算容器验证。

### Docker 可用时的单镜像烟测

先构建 `tribunal:local`，然后检查镜像内容：

```bash
docker run --rm --entrypoint git tribunal:local --version
docker run --rm --entrypoint id tribunal:local
docker run --rm --entrypoint stat tribunal:local -c '%u:%g %a' /app/data
(
  set +x
  REVIEW_MASTER_KEY="$(openssl rand -base64 32)" &&
  REVIEW_ADMIN_TOKEN="$(openssl rand -hex 32)" &&
  export REVIEW_MASTER_KEY REVIEW_ADMIN_TOKEN &&
  docker run --rm -e REVIEW_MASTER_KEY -e REVIEW_ADMIN_TOKEN \
    tribunal:local --config /app/config/server.example.yaml --check-config
)
```

预期：`git version` 有输出，`id` 显示 uid 10001 和 gid 10001，`stat` 输出 `10001:10001 700`，`--check-config` 输出 `configuration OK`。

启动、readiness 和 Bearer 接口验证使用上面的[隔离 Compose 烟测](#docker-可用时的-compose-烟测)。该脚本需要 Docker daemon 和 Docker Compose v2，使用独立的临时项目和数据卷；仅检查脚本语法不算 Docker 实测。该烟测不验证真实 GitLab、OAuth、webhook 或评审执行，不能当作集成验收。

## 10. Onboarding 与索引排障

### 失败类别

工作区或 onboarding 失败时，`GET /api/v1/projects/{id}/workspace`（以及项目详情和列表中的 `workspace` 摘要）的 `last_error` 只会是下表的固定脱敏值之一；库中保存的历史原始文本一律返回 `workspace operation failed`。控制台在错误码前显示中文提示。

| `last_error` | 含义 | 处理 |
|---|---|---|
| `gitlab: project token rejected (401)` | GitLab 拒绝已保存的项目 token（无效、过期或已撤销） | 在项目设置「更新访问 Key」换新 token |
| `gitlab: access denied (403)` | token 角色或 scope 不足以访问项目 API | 需要 Reporter 及以上角色，scope 含 `api` 和 `read_repository` |
| `gitlab: project or file not found (404)` | 项目已删除或迁移，或 token 看不到该项目 | 核对项目是否存在、token 是否属于该项目 |
| `gitlab: rate limited (429)` | GitLab 限流 | 稍后重试 |
| `gitlab: unavailable` | 传输失败或 GitLab 返回 5xx | 检查到 GitLab 的网络和 GitLab 状态后重试 |
| `gitlab: request rejected` | GitLab 返回其他 4xx | 检查项目配置和 token |
| `gitlab: project identity changed` | GitLab 不再在登记的路径/URL 上返回登记的项目（已迁移或改名） | 重新登记项目 |
| `git: authentication failed` / `git: access denied` | clone/fetch 认证失败或无权限 | 同 401/403，检查 token 和角色 |
| `git: repository not found` | 仓库不存在或不可见 | 核对仓库地址和 token 可见范围 |
| `git: branch not found` | 默认分支或推送的 ref 不存在 | 核对默认分支和 MR 源分支；默认分支在 GitLab 上改名后会自动同步，见[默认分支同步](#默认分支同步) |
| `git: network error` | clone/fetch 网络失败 | 检查 DNS、代理、防火墙 |
| `git: operation failed` | git 的其他失败 | 查看服务日志的 `error_class` 并检查仓库状态 |
| `workspace: operation timed out` / `workspace: operation canceled` | 工作区操作超时或被取消 | 检查任务取消和负载后重试 |
| `onboarding: profile not configured` | 服务配置里没有可用的 `onboarding` profile | 管理员在服务配置中补上 `onboarding` profile，重启后重试 onboarding |
| `onboarding: model provider rejected credentials` | 模型 provider 拒绝凭据 | 检查 provider token、出口 IP 白名单和账号权限 |
| `onboarding: model provider rate limited` | 模型 provider 限流 | 检查配额和并发后重试 |
| `onboarding: model provider unavailable` | 网络失败或 provider 过载 | 检查 DNS、代理、防火墙和 provider 状态 |
| `onboarding: model call timed out` | 模型调用超时 | 检查 provider 延迟和 profile 期限 |
| `onboarding: model call failed` | 其他模型失败（含 `unsafe_model_response`、`context_too_long`、请求配置错误） | 检查模型名、协议、参数和上下文长度 |
| `index: code graph indexing failed` | 代码图谱索引失败 | 见下文 ignore 策略与索引 |
| `index: blocked by ignore policy` | 因 ignore 策略有意阻断索引；项目设置和仓库都没有追加 ignore 却出现时，是 #457 之前写入的过期状态 | 见下文 ignore 策略与索引；过期状态在服务重启时自动重建索引，也可手动刷新 |
| `workspace operation failed` | 未分类，或历史原始文本 | 用日志 `error_class` 定位 |

git 类别由 clone/fetch 的 stderr 文本分类；stderr 不入库、不记日志。git 子进程的消息固定为 C locale（设置 `LC_MESSAGES=C`、`LANGUAGE=C`，移除 `LC_ALL`），使分类不受宿主语言影响。

服务日志 `workspace operation failed` 含 `project_id`、`error_class`，GitLab 或模型 provider 返回 HTTP 状态时另有 `upstream_status`：

| `error_class` | 含义 | 排查方向 |
|---|---|---|
| `gitlab_auth` | GitLab 返回 401 | 更新项目 token |
| `gitlab_forbidden` | GitLab 返回 403 | 检查 token 角色和 scope |
| `gitlab_not_found` | GitLab 返回 404 | 核对项目是否存在、可见 |
| `gitlab_rate_limited` | GitLab 返回 429 | 退避后重试 |
| `gitlab_unavailable` | 传输失败或 GitLab 5xx | 检查网络和 GitLab 状态 |
| `gitlab_rejected` | GitLab 返回其他 4xx | 检查项目配置和 token |
| `gitlab_project_changed` | 项目路径/URL 与登记不符 | 重新登记项目 |
| `git_auth` / `git_forbidden` | git 认证失败 / 无权限 | 检查 token 和角色 |
| `git_repository_not_found` / `git_ref_not_found` | 仓库或分支/ref 不存在 | 核对仓库地址、默认分支 |
| `git_network` / `git_failed` | git 网络失败 / 其他失败 | 检查网络和仓库状态 |
| `upstream_auth` | 模型 provider 返回 401/403 | 检查 provider token、出口 IP 白名单和账号权限 |
| `rate_limited` | 模型 provider 返回 429 | 检查配额和并发，按 `retry_after` 退避 |
| `network` | 模型 provider 连接失败、传输中断或临时错误（含可重试的 5xx） | 检查 DNS、代理、防火墙和 provider 地址，必要时重试 |
| `config` | 缺少 onboarding profile，或模型 provider 拒绝请求（通常是 400） | 检查 profile、模型名、协议、参数和上下文长度 |
| `overloaded` / `context_too_long` | 模型 provider 过载或上下文超长 | 降低并发或缩短输入 |
| `canceled` / `timeout` / `internal` | 本地取消、超时或未知失败 | 检查任务取消、服务日志和数据库状态 |

`upstream_auth`、`rate_limited`、`network`、`config`、`overloaded`、`context_too_long` 现在只指模型 provider；GitLab 的失败使用 `gitlab_*` 类别。此前 token 被撤销造成的 GitLab 401 记为 `internal` 且无 `upstream_status`，依赖旧分类的检索或告警需更新。日志不记录响应体、URL、主机名、token、stderr 或原始错误文本，`last_error` 也不包含这些内容。

```bash
docker compose logs review | grep 'workspace operation failed'
```

### 重试 onboarding

onboarding 失败达到最大尝试次数后，用平台管理员 CLI 创建新的 onboarding 任务：

```bash
tribunalctl projects retry-onboarding <项目 ID>
```

该命令调用 `POST /api/v1/admin/projects/{id}/onboarding/retry`，需要 `auth.bootstrap_token_env` 指向的平台管理员 token；不需要项目 `manage` 授权或浏览器会话，项目侧 `POST /api/v1/projects/{id}/workspace/refresh` 的权限不变。命令返回 `{"job_id":...}`，工作区状态会重新进入 `onboarding`。任务仍在 queued 时重复执行会返回同一个任务；任务开始执行或失败后可再次创建。旧失败记录保留，执行前先确认当前状态。

### 默认分支同步

项目的默认分支（`projects.default_branch`，API 字段 `default_branch`）此前只在登记时写入：GitLab 上改名或切换默认分支后，工作区刷新与索引仍取旧分支（旧分支被删除时刷新以 `git: branch not found` 失败），未配置 `target_branches` 的项目还会把新默认分支的 MR 与 push 过滤掉。现在它会在下列三处读取 GitLab 项目时自动跟随：工作区刷新、onboarding 和每次评审准备。

- **同步条件**：GitLab 报告的默认分支非空、是合法的短分支名（不是 `refs/...` 全名，没有首尾空白，能作为 Git ref 使用），且与存储值不同；存储层另外拒绝含控制字符、空白、前导 `-` 或超过 255 字节的名称。写入按旧值比较，只在存储值仍是读到的旧值时更新；并发的另一路径已经改过时采用对方写入的值，同一次变化只处理一次。空仓库（GitLab 没有默认分支）和不合法的名称保持存储值不变。该写入不改变项目的 `revision`。
- **后续刷新**：评审准备发现变化时，额外排队一次工作区刷新（任务 trigger 为 `default_branch_changed`，不指定分支），让 `base/` 与工作区索引跟上新默认分支。onboarding 和不指定分支的刷新读到变化时，同一次操作直接使用新默认分支。手动刷新、catch-up 刷新和 `default_branch_changed` 刷新都表示“刷新默认分支”：执行时不使用入队时记下的分支，而是先同步再取当前默认分支。push 触发的刷新仍取 push 的分支；推的正是刚被取代的旧默认分支（它当时还通过存储值的过滤）时，改取新默认分支。
- **webhook 提示**：webhook 入口不请求 GitLab，却要用存储的默认分支过滤事件。未配置 `target_branches` 时，改名之后新默认分支上的 MR 与 push 事件都会被 `branch_filtered` 丢弃，针对它们的评审不会开始，没有任何环节会读取 GitLab。因此认证通过的 push、MR、注记事件的载荷里，`project.default_branch` 非空、是合法的短分支名且与存储值不同时，入口在处理事件之前另排队一次工作区刷新（trigger `default_branch_changed`，不指定分支；投递事件名 `Default Branch Refresh`，不关联 MR）。载荷只是提示：入口不写项目，存储值仍由这次刷新读取 GitLab 项目后按上面的条件更新，GitLab 仍报告旧值时什么都不会改变。事件自身的过滤结果不变，所以改名后第一个落在新默认分支上的事件仍会被 `branch_filtered` 丢弃，且不会补处理；刷新同步之后的事件才按新默认分支判断。同一项目、同一报告分支每分钟至多记录一次，下一分钟仍未同步（例如 GitLab 暂不可用）时会再排队一次。入队不取工作区锁，失败只记 WARN `default branch refresh enqueue failed`，事件本身不受影响。
- **日志**：INFO `project default branch synchronized`（`project_id`）；WARN `project default branch sync failed`（`project_id`、`error_class`）只表示这次没有同步，不影响刷新或评审，下一次读取 GitLab 项目时会再比较；WARN `default branch refresh enqueue failed`（`project_id`、`error_class`）表示评审路径或 webhook 提示的刷新没能入队，评审或事件不受影响，下一次刷新、push 或带提示的事件会让工作区跟上。
- **影响范围**：默认分支同时决定未配置 `target_branches` 时哪些 MR 被评审、哪些 push 触发刷新，同步后按新默认分支生效。webhook 入口不请求 GitLab，也不做同步，事件按存储值判断：在 GitLab 上变更默认分支后，下一个带新默认分支的事件会排队刷新（见「webhook 提示」），刷新完成前事件仍按旧值判断。需要立即生效时，在控制台工作区页点「刷新工作区」或调用 `POST /api/v1/projects/{id}/workspace/refresh`，让刷新读到 GitLab 项目。

### ignore 策略与索引

只有项目或仓库 `.gitlab-review.yml` 追加的 ignore 规则（超出内置默认 6 条）才会阻断工作区索引，接口返回 `index_status=degraded` 和 `last_error="index: blocked by ignore policy"`。内置默认规则只排除构建产物，不再阻止索引、上下文注入或 MCP 工具绑定。受限策略造成的降级会写入 dossier 的 `warnings` 并显示在 MR 摘要评论中；没有项目上下文文档或文档未通过校验、MR base 提交不可用时同样会产生警告。需要代码图谱索引又确实要使用自定义 ignore 时，应权衡该策略与图谱覆盖；阻断本身不影响评审继续执行，详见 [ignore 安全边界](#ignore-安全边界)；受限时评审同样不会为目标提交建立目标图谱，见[目标提交代码图谱](#目标提交代码图谱)。

**过期的阻断状态**（[#618](https://github.com/LeXwDeX/Tribunal/issues/618)）：ignore 判定只在 onboarding 与刷新时求值，结果写进工作区 `last_error`，此后不会自行更新。#457（v1.5.0）之前只要有效 ignore 非空就算受限，而内置默认规则恒在，所以当时登记或刷新的项目都被存成 `state=ready`、`index_sha` 为空、`last_error=index: blocked by ignore policy`。升级后它们按当前规则已不受限，但只要默认分支没有新的 push，状态就不变：共享工作区索引始终没有建立，控制台对没有任何 ignore 配置的项目仍显示「已按 ignore 策略跳过索引」。判断方法：项目设置与仓库 `.gitlab-review.yml` 都没有追加 ignore，工作区却是这个状态。现在有两条自愈路径：

- **启动时自愈**：`Runtime.Recover` 在恢复与 catch-up 扫描之后做一次检查（只在启动时，没有周期性检查；改 ignore 配置也不会立即排队）。同时满足以下条件的项目，各排队一次 `workspace.refresh`：项目已启用；服务配置了 MCP；工作区 `state=ready` 且 `last_error` 正好是该文案；按平台 `review_defaults` 加项目设置求值，有效 ignore 未超出内置默认 6 条。任务的 key 是 `ws:<项目 ID>`，trigger 是 `stale_ignore_block`，带 `reindex=true`、`regenerate_context=false`，与手动刷新一样跟随默认分支，不重新生成上下文。刷新重建索引后 `last_error` 被清空，之后再启动不会重复入队。每个这样的项目是一次完整索引（占用 CPU、磁盘和时间），没有这类项目时启动不排队任何任务。没有配置索引命令（`x-review.index_command`）的部署，这次刷新不建索引，`last_error` 改为 `index: code graph indexing failed`，与任何一次普通刷新的结果一致。
- **入队方式**：持项目生命周期读锁，并在锁内重读项目（并发的删除或停用优先）；不取工作区内容读锁，避免排在刷新写者之后互相等待。该项目已有排队中的刷新时不重复入队，也不改写那个任务的内容，它自己会重建索引；正在运行的刷新不算排队中，此时仍会排一个后继任务。
- **仓库配置仍追加 ignore 的项目**：检查不访问 GitLab，不读仓库的 `.gitlab-review.yml`，所以仍会为这类项目排队刷新；刷新按完整规则求值，仍然受限就写回同一文案、不建索引，行为正确，但这类项目每次启动都会多一次不建索引的刷新。
- **手动刷新**：工作区 `last_error` 是该文案、而当前有效 ignore 已不受限时，手动刷新（控制台「刷新工作区」或 `POST /api/v1/projects/{id}/workspace/refresh`）即使 `reindex` 为 `false` 也重建索引，不再改写成 `index: code graph indexing failed`。仍然受限时行为不变。
- **日志**：INFO `stale ignore block refresh enqueued`（字段 `project_id`），每个排了刷新的项目一条；WARN `stale ignore block refresh enqueue failed`（字段 `project_id`、`error_class`）表示这个项目没能排上，跳过后继续检查其他项目，下次启动会再试；WARN `stale ignore block check failed`（字段 `error_class`）表示项目列表读取失败，整次检查没有进行。三者都不影响启动恢复。

### 评审永久失败排查

评审以 `review execution failed` 结束且不会重试时，服务端会记录 WARN `review run failed permanently`，字段为 `project_id`、`mr_iid`、`generation`、`error_class` 和 `stage`；不记录原始错误。先按 `project_id` 与 `mr_iid` 定位该次评审，再看 `stage` 判断失败发生在哪一环节：`control`、`inputs`、`config`、`execution`、`prepare`、`graph`、`workflow`。`error_class` 给出失败类别，两者结合缩小排查范围；若怀疑与模型有关，到「模型与档位」页核对档位覆盖引用的模型是否存在且未被删除。处理后重新触发评审。

`stage=prepare` 的失败类别细分为 `prepare_project`（读取项目信息）、`prepare_fetch`（拉取 MR 引用）、`prepare_head_mismatch`（镜像里的 MR 引用与任务提交不一致）、`prepare_run_dir`（运行目录）和 `prepare_worktree`（创建检出）；超时与取消仍记为 `timeout`、`canceled`。若失败发生时该次评审已被取消（例如 MR 打开后很快合并）或已被新代次、新提交取代，服务端改记信息级 `review run no longer current`（字段 `reason` 为 `cancelled`、`superseded` 或 `merge_request_closed`，另有 `stage`、`error_class`），不告警，也不覆盖后继代次的状态。

`error_class=repo_skill_excluded_by_mr` 是仓库 Skill 专用类别：该 MR 把已授权仓库 Skill 的文件移入或移出 ignore 路径（包括 rename 两侧），评审无法使用这些 Skill，不会重试；重新授权同一目标 commit 不能解决。处置：调整 MR，使已授权 Skill 的文件不再经过 ignore 路径；或由管理员调整该分支的仓库 Skill 授权，之后重新触发评审。失败提示包含 `reauthorize repository skills` 的快照变化失败则相反，通常由项目 ignore 策略变化或授权快照 hash 缺失/不符引起，按提示重新授权即可。

## 11. 并发压测

`scripts/loadtest.sh` 对已部署实例做可重复的并发触发与统计。脚本不创建 GitLab 项目或 MR；先为每个项目准备一个开放 MR。

### 准备

- `TRIBUNAL_URL`：实例地址，必须以 `http://` 或 `https://` 开头，不能带查询、片段或 userinfo。
- `TRIBUNAL_ADMIN_TOKEN`：用于注册项目和授予项目权限。
- `TRIBUNAL_USER_TOKEN`：用于触发评审和读取结果；该用户必须对项目有 `manage` 权限。
- `GITLAB_TOKEN`：仅注册尚未登记的项目时需要；注册请求体经权限 600 的临时文件传给 curl，不进进程参数。
- `PROJECTS`、`MR_IIDS`：单行、空格分隔、顺序对应；MR IID 必须是正整数，项目/MR 对不能重复。
- 可选：`GRANT_MANAGE`（默认 `0`）、`USER_ID`、`POLL_INTERVAL`（默认 `5` 秒）、`TIMEOUT`（默认 `900` 秒，仅轮询阶段）、`HTTP_TIMEOUT`（默认 `30` 秒）、`HTTP_RETRIES`（默认 `3` 次，仅 GET）。
- `GRANT_MANAGE=1` 时脚本给 `USER_ID` 授予每个项目的 `manage`。`USER_ID` 未设置时从 `TRIBUNAL_USER_TOKEN` 的 `/api/v1/me` 解析；解析结果必须是正整数，失败需显式设置。不能用 admin token 解析，bootstrap token 没有用户 ID。默认不修改任何授权；如果 token 用户已有 `manage`，不需要开启。
- 脚本用 stdin 把 bearer token 传给 curl，不放进进程参数；未登记项目的注册体经权限 600 的临时文件传递，注册时 `auto_webhook` 固定为 `false`，需要 webhook 时另行配置。不要在有不可信用户的共享主机上运行，也不要开启 `bash -x`；xtrace 会展开 token 变量。

### 运行

```bash
TRIBUNAL_URL=http://127.0.0.1:8080 \
TRIBUNAL_ADMIN_TOKEN=... TRIBUNAL_USER_TOKEN=... \
PROJECTS="group/project-a group/project-b" MR_IIDS="1 2" \
bash scripts/loadtest.sh > loadtest.csv
```

脚本在触发前读取每个 MR 的现有评审 ID 作为基线，触发后只统计基线之外的最新评审，避免同一秒旧评审或时钟偏差被计入。`duration_ms` 是执行耗时（workflow 开始执行到完成），不包含 workflow 创建后等待 worker 的入口排队；provider 限流发生在执行内，会计入。

stdout 是 CSV：`project_id,mr_iid,status,verdict,duration_ms,tokens_in,tokens_out`。stderr 汇总：

```text
reviews=... completed=... failed=... cancelled=... triggers_failed=... failure_rate=...% p50_ms=... p95_ms=... wall_s=... reviews_per_sec=... tokens_in=... tokens_out=... sqlite_wait_count=... sqlite_wait_ms=... workspace_wait_count=... workspace_wait_ms=... workspace_max_wait_ms=...
```

`failure_rate` 只统计已触发评审中的 `failed` 和 `cancelled`；触发失败单独看 `triggers_failed`。`wall_s` 从脚本开始（注册、授权、基线之前）到结束，`reviews_per_sec` 使用同一墙钟。`p50` 对偶数样本取较低的中位数，`p95` 使用 nearest-rank 上取整。有 `failed`、`cancelled` 或触发失败时脚本返回 1，并保留已收集的部分结果。

`sqlite_wait_*` 来自 `GET /api/v1/system/lock-stats`：存储层只开一个 SQLite 连接，所有 SQL 串行使用该连接；`wait_count` 和 `wait_duration_ms` 是进程启动以来排队等待连接的累计值，`max_open_connections`、`in_use`、`idle` 是当前连接池值。`workspace_wait_count` 和 `workspace_wait_ms` 是项目内容锁、生命周期锁和 mirror 锁的累计等待，`workspace_max_wait_ms` 是进程启动以来单次最长等待。计数是累计值，不是单次压测的增量；可在压测前后各取一次，用 count/duration 差值得到本次压测的等待。本服务单进程使用时，driver 的 busy handler 在正常路径不会触发；如果有其它进程直接持有同一个 SQLite 文件，仍可能出现 driver 等待，本指标不统计这类重试。因此它是 SQL 串行化等待的代理，不是 busy 重试次数。旧服务端没有该端点时，汇总字段显示 `n/a`，压测结果和退出码不受影响。

脚本自测：`bash scripts/loadtest_test.sh`，使用本地 mock API 覆盖正常、重试、取消、失败、重复输入、基线、授权目标用户、项目列表失败和触发失败；需要 Python 3。CI 的 `go` job 会运行该测试。

### 结果解读

- 延迟是 workflow 开始执行到完成的耗时；入口排队不在 `duration_ms` 内，需要结合 `wall_s` 和触发时间判断。
- 真实 10 项目、每个 MR 840 行 diff 的一次观测：10/10 完成，p50 22.2 秒，p95 27.2 秒，输入 627,034 tokens，输出 32,927 tokens。
- 示例配置的 provider 并发为 4，前 4 个评审立即启动，其余等待 `providers.<name>.max_concurrency`；没有观察到 SQLite 锁错误、工作区锁错误或任务丢失。
- 这是一次环境观测，不是容量承诺；provider、diff 大小、网络和 GitLab 限流都会改变结果。
- SQLite 与工作区锁等待已由 `GET /api/v1/system/lock-stats` 提供累计指标；上述观测发生时尚未采集。
- 2026-11-02 用复审后的脚本跑 5 项目：修复 GitLab 项目 token 后 5/5 完成、0 失败，p50 27.4 秒，p95 31.9 秒，wall 58 秒，输入 348,429 tokens，输出 20,008 tokens。首次运行时项目 token 失效返回 `gitlab_rejected`（GitLab 401），脚本按预期返回 1 并列出失败项；mock 测试不能替代真实环境结论。

## 12. 验证状态

验证记录统一维护在 [交付就绪与验收记录](delivery-readiness.md)，本文不再重复：

- 已发布版本：[v1.1.x 验证状态](delivery-readiness.md#v11x-验证状态已发布)。
- 待发布版本：[v1.2.0 验证状态](delivery-readiness.md#v120待发布验证状态)。
- v1.0.0（f143 快照）在隔离测试实例上的验收记录：[v1.0.0 历史验收记录](delivery-readiness.md#v100-历史验收记录f143仅供追溯)，仅供追溯，不覆盖 v1.1.x 和 v1.2.0 的改动。

上面第 9 节的烟测不验证真实 GitLab、OAuth、webhook 或评审执行，不能当作集成验收。
