# Pigeon Phase 0 · 01 本机事实测绘与调研报告（M4）

> 调研时间：2026-12-25 10:15–10:52（GMT+8），交付前补测 11:2x（Antigravity brain 权限位与布局）｜机器：macOS 27.3（26C62，arm64）｜范围：本机只读摸底
> 纪律：全程只读；仅新建并写入本报告；未修改任何现有软件配置或源码，未安装任何全局服务；未执行 `mcode` / `mmx`；未读取任何凭据文件（`auth.json`、`.credentials.yaml`、`.env`、`secrets/`、钥匙串均未打开）。
> 脱敏：报告内不含 API Key / Token / Cookie / 密码 / 邮箱 / 账号名 / 设备 UDID / 节点 ID，相关值一律写作 <已脱敏>。
> 证据分级：**【实测】** 本机命令或文件直接核实（给出路径 / 命令 / 版本）；**【文档】** 官方文档或厂商页面（给出 URL）；**【推断】** 基于实测或文档的推理；**【未知】** 本次未能验证。

## 0. 结论摘要

1. **四家 Harness 的 A 档入口**（详见 §1.5 矩阵）：
   - **Codex 0.180.0**：A 档入口最完整——`codex exec`（非交互）、`codex queue --thread --message`（向已有会话投递）、`codex app-server`（stdio JSON-RPC，experimental）、`codex exec-server --listen ws://IP:PORT --ws-auth capability-token|signed-bearer-token`（带鉴权的本地 WebSocket 服务）。**硬限制**：官方 `remote-control` 走 `wss://chatgpt.com` 云中转，不满足零第三方中转；app-server 守护当前未运行。
   - **Antigravity CLI（agy 1.5.31）**：`agy --print`（非交互）、`agy acp`（ACP stdio JSON-RPC）、`--conversation <ID>` 续跑、`agy mcp`。**硬限制**：推理与额度都在 Google 侧（`daily-cloudcode-pa.googleapis.com`），本机直连不通，必须走用户既有代理（`.zshrc` 为 agy 单独包了 `127.0.0.1:7890`）；`remote-control` 为 Google 侧功能且当前关闭。
   - **DeepSeek Harness 0.3.0-rc.5**：**无 PATH 入口**（`dsh` / `dsf` 均找不到），但 App 内置 CLI（`dsh headless` 单任务非交互、`dsh tui --resume <session>`、`dsh web`）；本地 HTTP API（`127.0.0.1:60658`）**全部 401**、协议未公开；**无 ACP / JSON-RPC 证据**。这是四家里 A 档最弱的一家。
   - **MiniMax Code 3.1.29**：官方文档提供 `mcode exec`（headless，输出 text / json / stream-json，含 `usage`）与 `mcode acp`（ACP，含 `contextWindow` 与用量展示），但**本机未安装 `mcode`**（不在 PATH，App 包内无独立二进制）；另有 IM 桥（feishu / telegram / wechat / qq → agent mavis）可作外部投递面；本地 `127.0.0.1:51503` API 需鉴权（401）。
2. **自主遥测（不依赖 magpie）**：四家都能只读拿到 per-turn token；**三家有显式压缩事件**（Codex `compacted`、Antigravity `CHECKPOINT`、MiniMax `role=compactionSummary` + `tokensBefore`），**DSH 无显式压缩字段且本次样本未发生压缩**（骤降法未验证）。
3. **magpie 额度覆盖**：只覆盖 ChatGPT 订阅 7d 窗口（29%）与 deepseek / aicodemirror / minimax-cn 三把 key 的余额；**Neon（Gemini 4 Neon）与 M4（MiniMax Code 订阅）未被覆盖**；Astra 6.3 所在第三方镜像配置项余额为负（<负余额，已脱敏>）。magpie 网关（3425）当前未运行，但 `magpie quota` 不依赖网关。
4. **iOS**：Tailscale 1.104.7 已装但**当前 stopped**；Xcode 27.3 就绪、已配对 1 台 iPhone 真机，但**本机无任何描述文件、Xcode 未配置签名团队** → 尚不具备签名条件；APNs 需付费 Apple Developer 账号（免费 Personal Team 描述文件 7 天过期且不能启用推送）；后台 WS 不可靠，锁屏必须靠 APNs 只发脱敏标题。

## 1. 四家 Harness 接入能力事实矩阵

### 1.0 版本与命名基线

| 项 | 值 | 证据 |
|---|---|---|
| macOS | 27.3（26C62），arm64 | `sw_vers`【实测】 |
| Xcode | 27.3（27C47），iOS SDK 27.3，模拟器 iOS 27.3（24C64） | `xcodebuild -version`、`xcodebuild -showsdks`、`xcrun simctl list runtimes`【实测】 |
| Antigravity CLI | `agy` 1.5.31，`~/.local/bin/agy`（Mach-O arm64，285,299,280 B） | `agy --version`、`file`【实测】 |
| Antigravity IDE | `/Applications/Antigravity.app` 2.43.1（com.google.antigravity，Electron） | `plutil -extract CFBundleShortVersionString`【实测】 |
| Codex | `codex-cli 0.180.0`，`/opt/homebrew/bin/codex` → Caskroom/codex/0.180.0 | `codex --version`、`ls -l`【实测】 |
| DeepSeek Harness | `/Applications/DeepSeek Harness.app` 0.3.0-rc.5（com.deepseek.dsh，Electron，URL scheme `dsh://`） | `plutil`【实测】 |
| MiniMax Code | `/Applications/MiniMax Code.app` 3.1.29（build 3.1.29.260，com.minimax.agent.cn） | `plutil`【实测】 |
| magpie | 0.1.7342，`~/.local/bin/magpie` → `/Applications/magpie.app/Contents/MacOS/magpie` | `magpie --version`、`ls -l`【实测】 |
| Tailscale | 1.104.7（`/usr/local/bin/tailscale` + Tailscale.app） | `tailscale version`【实测】 |

**四主力模型的真实身份**（决定后面额度与遥测口径）：

| 代号 | 实际模型 | 本机落点 | 证据 |
|---|---|---|---|
| 大脑 Neon | Gemini 4 Neon（Google） | Antigravity：brain 记录 model = `gemini-4-neon-high` / `-xhigh` / `-medium` / `-low`，另有 `aicodemirror/gemini-4-neon` | `~/.gemini/antigravity*/brain/<uuid>/.system_generated/logs/**.jsonl`【实测】 |
| 评审 Astra 6.3 | `gpt-6.3-astra`（经第三方镜像） | Codex `~/.codex/config.toml` 第 4 行 `model = gpt-6.3-astra`，provider `aicodemirror`（`base_url = https://api.aicodemirror.ai/v1`，`wire_api = responses`，`requires_openai_auth = true`） | 【实测】 |
| 测绘 M4 | `minimax/MiniMax-M4` | MiniMax Code `~/.minimax/config.yaml`：`defaultModel = minimax/MiniMax-M4`，`limit.context = 400000`，`limit.output = 128000` | 【实测】 |
| 执行 DSF | DeepSeek V4.1 Flash | `~/.dsh/AGENTS.md:19` 明写 DeepSeek Flash (DSF)；magpie 模型目录 `deepseek/deepseek-flash` = DeepSeek V4.1 Flash；`magpie ls` 显示 DSH 当前模型 `deepseek-flash · thinking max` | 【实测】 |

### 1.1 Antigravity（agy）

**程序化控制入口**【实测，`agy --help` / `agy acp --help`】
- 非交互 CLI：`agy --print` / `-p`（单轮）、`--output-format text|json|stream-json`、`--input-format stream-json`（NDJSON，一行一轮）、`--json-schema`、`--print-timeout`。
- 续跑 / 投递：`--continue` / `-c`（最近会话）、`--conversation` / `-r` / `--resume <ID>`、`--project`、`--new-project`。
- 显式协议：**`agy acp` = Agent Client Protocol stdio server**（`--stdio` 默认 JSON-RPC；`--process-per-session`；`--app-data-dir` 默认 `antigravity-cli`；`--gemini-dir` 默认 `.gemini`；`--cloud_code_endpoint` 默认 `https://daily-cloudcode-pa.googleapis.com`；`--disable-telemetry`；`--ide-mcp-port`；`--worker` 为内部）。
- 其他子命令：`conversations list|clean|compact`、`mcp add|remove|list|enable|disable`、`models`、`agent(s)`、`plugin(s)`、`usage`、`remote-control start|status|stop`、`install`、`login` / `logout`、`update`、`mic-serve`。
- 远控现状：`agy remote-control status` → `Daemon status: not running`；`~/Library/Logs/Antigravity/language_server.log` 反复出现 `[RemoteControl] Staying disconnected: Remote Control user setting is off` → **远控为 Google 侧功能且当前关闭**；是否中转正文【未知】。

**MCP**【实测】
- `agy mcp list` 当前仅 1 个：`magpie`（type http，`http://127.0.0.1:3425/mcp/magpie/hub/antigravity`，enabled）。
- 配置落盘在 **`~/.gemini/config/mcp_config.json`**（`mcpServers.magpie.serverUrl`），即与 Gemini CLI 共用 `~/.gemini`（`--gemini-dir` 默认 `.gemini`）；`~/.gemini/antigravity-cli/config/` 与 `~/.gemini/antigravity/config/` 下**没有** mcp_config.json。
- `~/.gemini/antigravity-cli/mcp/` 下有 11 个 server 包目录（context7、domain-intelligence、just-domain、magpie、magpie-image、magpie-vision、magpie-web-search、memory、playwright、sequential-thinking、time），`~/.gemini/antigravity/mcp/` 只有 `magpie` → 曾按 server 逐个同步，现已收敛到统一 hub。
- **结论**：支持通过本机 MCP 统一暴露工具（已接 magpie hub）。

**本地会话与遥测**【实测】
- 存储位置：CLI `~/.gemini/antigravity-cli/`，IDE `~/.gemini/antigravity/`；`agy conversations list` → `Saved conversations: 8 (total 3.2 MB)`。
- 会话库：每会话一个 SQLite（`<uuid>.db`，**0600**）；CLI 8 个（393,216–524,288 B），IDE 8 个（合计 198,184,960 B，最大 153,387,008 B，带 `-shm` / `-wal`）。表结构（7 表）：`steps(idx, step_type, status, has_subtrajectory, metadata BLOB, error_details BLOB, permissions BLOB, task_details BLOB, render_info BLOB, step_payload BLOB, step_format)`、`gen_metadata(idx, data BLOB, size)`、`executor_metadata(idx, data BLOB)`、`trajectory_meta(trajectory_id, cascade_id, trajectory_type, source)`、`trajectory_metadata_blob(id, data BLOB)`、`parent_references`、`battle_mode_infos`。**载荷全是二进制 BLOB**：`gen_metadata` / `executor_metadata` 中能命中 `usage` / `compact` / `context` / `summary` / `model` 字符串，但无公开 schema，**不能作为稳定解析源**。
- 可直接 SQL 读的是 `conversation_summaries.db`：`conversation_summaries(conversation_id, title, preview, step_count, last_modified_time, workspace_uris, status, source, project_id, agent_name, parent_conversation_id, nesting_depth, last_user_input_time, last_user_input_step_index, app_data_dir)` + FTS 全文索引（CLI 12 行；IDE 库 9,670,656 B）。
- **自主遥测主源是 `brain/` 下的纯文本 JSONL**：实际布局为 `brain/<conversation-uuid>/.system_generated/logs/{transcript.jsonl, transcript_full.jsonl, chunks/transcript/NNNNNNNN.jsonl, chunks/transcript_full/NNNNNNNN.jsonl}`（chunk 文件固定 102,400 B = 100 KiB 轮转；`input_tokens` 在 `transcript.jsonl` 与 `chunks/**` 中都出现）。首次统计 780 个文件（IDE 776 个 / 154,610,604 B，CLI 4 个），**779 个含 `input_tokens`**；交付前复查为 **781 个（IDE 777 + CLI 4）**——IDE 仍在追加写，计数会漂移。记录键：`input_tokens`、`output_tokens`、`cache_read_tokens`、`model`、`step_index`、`created_at`、`source`、`status`、`type`、`thinking`、`tool_calls`、`truncated_fields`、`content`、`exit_code`。枚举：`type ∈ {GENERIC 15633, PLANNER_RESPONSE 7474, USER_INPUT 1007, SYSTEM_MESSAGE 351, ERROR_MESSAGE 324, CHECKPOINT 71}`、`source ∈ {MODEL, USER_EXPLICIT, SYSTEM}`、`status ∈ {DONE, RUNNING, ERROR, CANCELED}`；模型分布 `gemini-4-neon-high` 6186、`-xhigh` 698、`aicodemirror/gemini-4-neon` 317、`-medium` 98、`gemini-helium-medium` 67、`claude-opus-5-5-medium` 52、`-low` 48。
- **上下文窗口占用**：brain 记录里**没有** `context_window` 字段（780 个文件中仅 4 个在文本里出现该词，且不在键名上）→ 占用需用 `input_tokens + cache_read_tokens` 推算；模型上限需外部知识【未知】。
- **显式压缩事件**：**有**。`type = CHECKPOINT`（71 条，`source = SYSTEM`，`status = DONE`），`content` 以 `# Resuming from a compaction` 开头，且该记录自带 input / output / cache_read tokens → 无需靠 token 骤降猜测。
- 外部只读安全性：会话 `.db` **0600**（同用户可读）；**brain JSONL 实测为 `-rw-r--r--`（0644）**，`brain/`、`.system_generated/logs/`、`chunks/` 目录均 0755（`stat -f '%Sp %N'`，抽样 6 文件 / 4 目录）【实测】→ **遥测源比会话库更宽松（全局可读）**，Hub 读取时同样按只读 + 最小化处理。
- 本地 RPC 面（**不作为 A 档依据**）：`language_server` 监听随机端口 HTTP（本次 61514，GET `/` 返回 200 HTML，日志 `Language server listening on random port at 61514 for HTTP`）；主进程 61513（401）、Helper 61540（200）、sidecar gateway 61542（401，日志 `proxying to loopback port 61540`）→ 有本地 HTTP 面但需鉴权、协议未公开。
- 网络约束（**重要**）：`.zshrc:127-133` 为 `agy` 单独包了 `HTTP_PROXY` / `HTTPS_PROXY = http://127.0.0.1:7890`、`ALL_PROXY = socks5://127.0.0.1:7890`、`NO_PROXY = localhost,127.0.0.1,::1,*.local`；IDE 侧 LS 直连 Google 端点在 10:21–10:22 出现 `EOF`（`daily-cloudcode-pa.googleapis.com/v1internal:*`、`googleapis.com/oauth2/v2/userinfo`）→ **agy 需代理才能出网，IDE 进程未走代理**。

### 1.2 Codex

**程序化控制入口**【实测，`codex --help` 及子命令帮助】
- 非交互 CLI：`codex exec`（别名 `e`），含 `resume` / `fork` / `review`；stdin 提示词；`--web-search`、`--approvals-reviewer`、`--read-memories`。
- **向已有会话投递**：`codex queue --thread <UUID|会话名> --message <TEXT> [--resume] [--remote <ADDR>]`（队列落盘 `~/.codex/queue_1.sqlite` 的 `queued_items`，当前 0 行）。
- 本地 RPC（experimental）：`codex app-server`（stdio JSON-RPC；子命令 `daemon` / `proxy` / `generate-ts` / `generate-json-schema`；`--print-startup-config`）；`codex app-server proxy --sock <SOCKET_PATH>` 把 stdio 字节代理到守护的控制 socket；TUI 侧 `--remote <ADDR>` 接受 `ws://host:port` / `wss://` / `unix://` / `unix://PATH` + `--remote-auth-token-env <ENV>`。
- **带鉴权的本地 WebSocket 服务**：`codex exec-server`（EXPERIMENTAL）`--listen ws://IP:PORT|stdio|stdio://|stdio-mux`，`--ws-auth capability-token|signed-bearer-token`，`--ws-token-file` / `--ws-token-sha256` / `--ws-shared-secret-file` / `--ws-issuer` / `--ws-audience` / `--ws-max-clock-skew-seconds`，`--concurrent-requests`，`--remote <URL> --remote-transport noise|direct`，`--environment-id` / `--name` / `--registration-bearer-stdin`。→ **A 档首选**。
- 守护现状：`codex app-server daemon version` → `failed to connect to ~/.codex/app-server-control/app-server-control.sock: No such file or directory`（该目录仅有 0 字节 `app-server-startup.lock`）→ **守护未运行**，`queue --resume` 现在没有可续跑的本地守护。
- **云中转（须禁用）**：`codex remote-control start|stop|pair`；`~/.codex/state_5.sqlite` 的 `remote_control_enrollments`（1 行）`websocket_url = wss://chatgpt.com`、`remote_control_enabled = 1`、`app_server_client_name = Codex Desktop` → 官方远控经 OpenAI 云，**不满足零第三方中转**。

**MCP**【实测，`codex mcp list`】
- 4 个 server：`codex_app`（stdio，disabled）、`cua_repl`（stdio，enabled）、`node_repl`（stdio，enabled）、**`magpie`（HTTP `http://127.0.0.1:3425/mcp/magpie/hub/codex`，enabled，Auth Unknown）**。
- 配置在 `~/.codex/config.toml` 的 `[mcp_servers.*]`：stdio 用 `command` / `args` / `env`，HTTP 用 `url` + bearer token 环境变量；magpie 条目 `tool_timeout_sec = 620`、`startup_timeout_sec = 50`。
- **结论**：支持通过本机 MCP 统一暴露工具（已接 magpie hub）。

**本地会话与遥测**【实测】
- 双轨存储：
  1. **JSONL rollout**：`~/.codex/sessions/YYYY/MM/DD/rollout-<时间>-<uuid>.jsonl`，**176 个文件 / 2,553,312,661 B**，目录 755、文件 **0644**（明文可读，含完整对话与代码）。
  2. **SQLite 投影**：`thread_history_1.sqlite`（136,069,120 B）：`thread_items`（26,367 行：thread_id, turn_id, item_id, rollout_ordinal, created_at_ms, item_json, item_type, started_at_ms, completed_at_ms）、`thread_turns`（839 行：status, error_json, started_at, completed_at, duration_ms, first / final item id, rollout_byte_offset, rollout_end_ordinal, root_turn_id, client_turn_id）、`thread_history_projection_state`（273 行：next_rollout_byte_offset, next_rollout_ordinal, items_revision）→ **证明 SQLite 是 rollout 的增量投影索引**（按字节偏移），权威数据仍在 JSONL。
  3. `state_5.sqlite`（3,104,768 B，18 表）：`threads`（273 行：id, rollout_path, created_at, updated_at, source, model_provider, cwd, title, sandbox_policy, approval_mode, **tokens_used**, archived, git_sha, git_branch, cli_version, first_user_message, agent_nickname, agent_role；`tokens_used` 273 行全非空，max 328,903,728）、`thread_spawn_edges`（94 行，父子线程）、`thread_read_receipts`（46）、`projects`（4）等。
  4. `turn_metadata_1.sqlite`：`facts`（7,163 行，payload 为 BLOB）、`turns`（219 行）→ 二进制事实库，本次未解析。
  5. 其他：`session_index.jsonl`（0644，id / thread_name / updated_at）、`history.jsonl`（0600）、`logs_2.sqlite`（75,751,424 B）、`goals_1.sqlite`、`memories_v2_1.sqlite`、`.codex-global-state.sqlite`（8,687,616 B）。
- **per-turn token（原生）**：
  - 新顶层类型 `token_usage_record`：`model, response_id, root_turn_id, session_id, thread_id, turn_id` + `usage` / `turn_token_usage` / `thread_token_usage`，各含 `input_tokens, output_tokens, cached_input_tokens, reasoning_output_tokens, cache_write_input_tokens, total_tokens`。
  - `event_msg/token_count`：`info.last_token_usage` / `info.total_token_usage` + **`info.model_context_window`（本机 258400）** + `rate_limits`。
  - `event_msg/task_started`：`model_context_window, turn_id, root_turn_id, turn_attribution, collaboration_mode_kind`；`event_msg/item_completed`：`started_at_ms, completed_at_ms, content_token_count, thread_id, turn_id`。
- **显式压缩事件（原生）**：顶层 `compacted` 记录，**42 / 176 个文件含至少 1 条**；payload：`window_number, window_id, first_window_id, previous_window_id, compaction_response_id, latest_token_usage_record, message, replacement_history（样例 8 项）, replacement_history_metadata, resume_metadata, retained_context（8 键）`；另有 `response_item/compaction`（`encrypted_content`）。→ 窗口链（window_id / previous_window_id）可直接用来数压缩次数。
- **骤降法可验证**：样例 `~/.codex/sessions/2026/12/24/rollout-<已脱敏>.jsonl`，压缩前 `last_in = 243,636` → 压缩当轮 `0` → 压缩后首轮 `24,517`；`total_in` 保持单调（10,279,302 → 10,303,819）。**两种方式都可用**。
- **原生额度遥测（意外收获）**：每条 `token_count` 都带 `rate_limits`：`limit_id = codex`、`primary = {used_percent: 29.0, window_minutes: 10080, resets_at: 1798330672}`、`secondary = null`、`credits = {has_credits: false, unlimited: false, balance: 0}`、`plan_type = prolite` → 与 magpie 显示的 7d 29% / 重置 2026-12-27T08:17:52+08:00 完全一致，可零网络自取。
- 网络约束：`.zshrc:137-140` 注明系统代理（Clash 全局 `127.0.0.1:7890`）会把 `127.0.0.1` 也送远端，导致 Codex 访问 magpie 网关每轮 502，故设 `NO_PROXY = localhost,127.0.0.1,::1,*.local` → **Hub 访问本机服务必须显式绕过代理**。

### 1.3 DeepSeek Harness（DSH / DSF）

**程序化控制入口**【实测】
- **`dsh` / `dsf` 都不在 PATH**（`command -v` 均无）。
- App 内置 CLI（未安装到 PATH）：`/Applications/DeepSeek Harness.app/Contents/Resources/runtime/cli/bin/dsh`（699 B sh wrapper）→ `ELECTRON_RUN_AS_NODE=1 .../MacOS/DeepSeek Harness --expose-internals .../app.asar/dsh/node_modules/@deepseek-ai/dsh-desktop-host/lib/cli.js`。包内 `@deepseek-ai/dsh` 0.3.0-rc.5 的 `bin = {dsh: lib/bin.js}`；`lib/bin.js` 仅 1,182 字符，真正实现是 `lib/bin-W6I3O0EG.js`（12,006 字符，commander）。**（asar 为只读解析，未执行 dsh）**
- CLI 命令面（源码内注释与 usage 原文）：
  - `dsh [--profile] <name> [options] [app-args...]`，`dsh <name>` 等价 `dsh --profile <name>`；`--profile` 必填且只能给一次。
  - **`dsh headless <task>` — answer one task, print the result, and exit**（非交互单任务）。
  - `dsh tui --resume <session>`（续跑）、`dsh tui --patch ./extra.yml`、`dsh web`（boot the web profile）、`dsh rescue --from-default-profile web`、`dsh plugin --profile <name> add <package>`。
  - `--dump-config` / `--dump-default-config` / `--dump-config-schema`（互斥）、`-V` / `--version`、`-h` / `--help`。
  - `desktop` profile 被 Electron 独占（源码：`profile desktop is managed exclusively by the Electron application`）。
  - 该实现分片中 `acp` / `jsonrpc` / `websocket` / `stdio` / `rpc` / `mcp` 关键词命中**均为 0** → **无 ACP / JSON-RPC / WS 入口证据**（未穷尽整个 asar，见 §4.1 第 18 项）。
- 本地 HTTP API（**不作为 A 档依据**）：DSH 进程（PID 74811，命令行带 `--expose-internals ... dsh-desktop-host/lib/index.js`）监听 `127.0.0.1:60658`；未鉴权 GET / HEAD `/`、`/api/api-lifecycle`、`/api/session.export`、`/api/WebSocket` **全部 401 Unauthorized**（`/mcp` 404）。`app.asar` 字符串中另有 `/api/remote.mux`、`/api/present.*`、`/api/changes.*`、`/api/liveshare.*`、`/api/deepseek-chat-import/*`、`/api/plugin-manager/*`、`/v1/oauth/*`、`/v1/tools/tts|asr` 等路由 → **存在本地 HTTP / WS 面，但需鉴权、端口动态、协议未公开**。
- URL scheme：`dsh://`（Info.plist `CFBundleURLSchemes`）。

**MCP**【实测】
- `~/.dsh/profiles/desktop/cordis.patch.yml`（1,488 行，magpie 管理的活动 profile）内含两条 MCP 配置：`mcp-jimeng`（`name: @deepseek-ai/dsh-mcp-client`，`command: ~/.dsh/mcp/jimeng/run.sh`）与 **`magpie-mcp-magpie`（`url: http://127.0.0.1:3425/mcp/magpie/hub/dsh`）** → **同时支持 stdio 与 HTTP MCP，且已接 magpie hub**。
- 本地 MCP server 安装约定：`~/.dsh/mcp/<name>/`（jimeng 含 `node_modules`、`package.json`、`run.sh`）。

**本地会话与遥测**【实测】
- 存储：`~/.dsh/sessions/<workspace-slug>/session-<uuid>/session.v4.jsonl.zstd`（**zstd 压缩 JSONL**）+ 同目录 0 字节 `session.lock`；**499 个会话文件 / 817,695,557 B（压缩态）**；目录 `~/.dsh/sessions` 为 **0700**，会话文件 **0600**。另有 `~/.dsh/storages/session_projcache/sessions`（501 项）、`~/.dsh/storages/workspace.json`（13,046 B）。
- 解压验证（`zstd -dc`）：1,722,865 B → 5,501,767 字符 / 2,369 行 JSONL，0 行解析失败。
- 记录类型：`tool/call`、`tool/result`、`step/start`、`step/end`、`session-log-deepseek/delivery-accepted`、`assistant/message`、`job/registered`、`job/settled`、`user/message`、`agent/inbox/spliced`、`permission/preset`、`sandbox/mode`、`approval/policy`、`session`。
- **per-turn token（原生）**：每条 `assistant/message` 的 `data.usage` 必带 `inputTokens` / `outputTokens` / `cacheReadTokens` / `cacheWriteTokens` / `totalTokens`（样例 **309 / 309 条**）。
- **上下文窗口**：`data.contextWindow = 1048576` 出现在 `request/context` 记录（每会话 1 条）；`data.header.config.maxTokens = 256000`。**没有每轮占用字段**（占用 = `inputTokens + cacheReadTokens`）。
- **显式压缩事件**：**未发现**。5 个最新会话中**没有任何键名含 compact**；文本里 `compact` 出现 26 次但都在内容文本中；`agent/inbox/spliced` 记录（每会话 4–8 条，`{start, target: next-turn|next-step, removedCount, inserted: [{content, id, role, source{kind, rpcId, clientTimeZone}}]}`）是 inbox 拼接 / 删除，**不是压缩标记**。
- **骤降法**：5 个最新会话的 prompt（input + cacheRead）**单调上升**（最大降幅为负：-85 ~ -154；样例 272,811 → 272,965）→ **本次样本未发生压缩，骤降识别法未验证**【未知】。
- DSF 相关事实：`~/.dsh/AGENTS.md`（magpie 写入的 Library 指令）第 19 行要求给 DSF 的提示词末尾附微信通知；DSH 当前模型由 magpie 设为 `deepseek-flash · thinking max`；`~/.dsh/settings.yaml.imported` 显示 DSH 的 `llm-pi-ai` provider 指向 `http://127.0.0.1:8787/bili/http://127.0.0.1:3425/v1`（经本地 bili 代理转 magpie 网关），`apiKeyEnv: MAGPIE_GATEWAY_KEY`，模型目录含 `auto/gemini-4-neon`、`aicodemirror/gemini-4-neon`、`aicodemirror/gpt-6.2-astra`、`deepseek/deepseek-flash`、`deepseek/deepseek-v4-pro` → **DSH 已具备经 magpie 调多模型的能力**（当前 8787 与 3425 均无监听）。
- 版本错位：App 0.3.0-rc.5 vs 用户态 `~/.dsh/dsh-runtimes/dsh-primary-runtime/runtime.json` 的 `desktopVersion = 0.3.0-rc.2`（`payloadDigest` 相同）；runtime = node 24.22.3 + pnpm 11.28.5 + python 3.12.14（含 numpy / pandas / python-docx / python-pptx / openpyxl / Pillow / lxml / pypdf）。

### 1.4 MiniMax Code

**程序化控制入口**
- **`mcode` 不在 PATH**（`command -v mcode` 无）；App 包内**无独立 CLI 二进制**（`Contents/Resources` 只有 lproj + `app.asar` 498,604,985 B + `app.asar.unpacked/node_modules{@mavis/harness, @mavis/local-runtime-v2, @mavis/shared, @minimax/mcode-sandbox-runtime}`）；`~/.minimax/bin` 只有 `mcode-tools`、`mcode-tools-cn`、`mavis-trash`、`hosts/`【实测】。
- 官方文档（region cn）：**`mcode exec`** headless（https://code.minimax.cn/docs/cli/automation）——使用当前数据目录与模型；`--prompt-mode`（0.4.7+）、`--effort`（0.4.9+）、位置参数 / `--input -` / `--input-format json`、`--file`（最多 10 个、合计不超过 100 MB）、`--session` 与 `--continue`（互斥）续跑、`--permission ask` 在 headless 被拒（需 TUI 或 ACP）；输出 `text` / `json`（稳定 `ExecResult`：`status` 取值 succeeded / failed / timeout / cancelled / limit_exceeded，可选 `error` / `model` / `usage`）/ `stream-json`（NDJSON，含 `schemaVersion, sequence, timestampMs, runId, sessionId, turnId`，事件含 `exec.started`、`exec.completed`、`session.started`、`session.resumed`、`turn.started`、`turn.comp…`）【文档】。
- 官方文档：**`mcode acp`**（https://code.minimax.cn/docs/cli/integrations）——ACP server over stdin / stdout（stdout 只走协议、日志走 stderr）、`--profile` / `MINIMAX_PROFILE` / `--config`；宿主可承接：回复 / 推理 / 工具状态、文件定位与 Diff、权限确认与问题选择、取消、模型与 Plan 控制、旁路问答 `/btw`（协议方法 `mcode/session/btw`）、**上下文窗口控制项 `contextWindow` 与用量展示**；认证 `mcode login` / `mcode acp login --region`【文档】。
- 本地 API（**不作为 A 档依据**）：进程 PID 31263 监听 `127.0.0.1:51503`，未鉴权 GET → `401 Invalid Authentication Credentials`；`local_runtime_turn_ingress`（89 行）中 **1 行 `claim_source = api`**（其余 `source = turn`、claim_source 为空）→ 存在 API 来源的轮次入口，协议未公开【实测】。
- **IM 桥（外部投递面）**：`~/.minimax/channel-routes.yaml`（schemaVersion 2，`rules` 为空，`defaultRoute` 覆盖 feishu / telegram / wechat / qq → `agentId: mavis`、`sessionStrategy: root`、`routingMode: project-main`）、`~/.minimax/channel-bindings.yaml`（`bindings` 为空）→ 外部消息可路由进会话；**桥接当前连接状态未核实**【实测 + 未知】。

**MCP**【实测 + 文档】
- `mcp list`（mcp-manage 技能，只读）返回 `ok = true`、`servers` 为**空数组** → **当前 profile 零 MCP server**；`~/.minimax/mcp.json` **不存在**（文档称常见位置为 `~/.minimax/mcp.json`）。
- 文档（https://code.minimax.cn/docs/code/agents/mcp）：配置入口为 App 内「插件管理 → MCP 服务」，支持表单模式与 JSON 模式（单个 server 或含 `mcpServers` 的完整对象）；本地配置支持 stdio 与远程 HTTP；插件包 `*.mcp.json` 支持 `stdio` / `streamable-http` / `sse`（**不支持 `http` alias**）；公共字段 `type` / `enabled` / `description` / `timeout`【文档】。
- **结论**：能力上支持通过本机 MCP 统一暴露工具，但**当前未接任何 hub**（magpie Library 的 MCP 同步目标也不含 MiniMax Code）。

**本地会话与遥测**【实测】
- 会话目录：`~/.minimax/v2/sessions/YYYY/MM/DD/<HH-MM-SS-mmm-session_<id>>/`，**57 个会话目录 / 478 文件 / 239,775,641 B**；每目录 `manifest.json`（schemaVersion 1：`paths.display|ledger|messages|reports|snapshot|sessionDir`、`sessionId`、`source`、`createdAtMs`、`updatedAtMs`）+ `messages.jsonl`（**0600**）+ `llm-call.json`（55 / 57；含 `api, model, provider, thinkingLevel, maxTokens = 128000, maxSerializedInputBytes = 67108864, systemPrompt, tools`，**不含 usage**）。
- `messages.jsonl` 记录：`message_id`, `turn_id`, `message{api, canonicalTextRange{startOffset,endOffset}, content[]{type, text|thinking, thinkingSignature}, details{...}, isError, model, provider, responseId, role, stopReason, timestamp, toolCallId, toolName, usage{cacheRead, cacheWrite, cost{cacheRead, cacheWrite, input, output, total}, input, output, totalTokens}}`。
- **per-turn token（原生，双源）**：57 个 `messages.jsonl` 中 55 个含 `totalTokens`（1,680 处）与 `cacheRead`（3,355 处）；状态库另有 **`local_runtime_token_usage`（2,582 行）**：`session_id, agent_name, framework_type, turn_id, model, ts, input_tokens, output_tokens, reasoning_tokens, cache_read_tokens, cache_write_tokens, cost_usd, raw`。按模型：`minimax/MiniMax-M4` 1,467 行（in 10,259,708 / out 2,371,343 / cache_read 215,284,816）、`minimax/DeepSeek-Flash` 841、`MiniMax-M3.1-Flash` 235、`MiniMax-M3` 40；`framework_type` 全为 `pi-agent`。
- **显式压缩事件（原生）**：13 / 57 个会话含 `role = compactionSummary`（24 处）、`tokensBefore`（38 处，样例 287,958）、`tokensBeforeSource`、`history_artifact.parentSnapshot.compactionId`（19 处）；部分会话另有 `snapshots/env-…--ctx_<uuid>.json` 上下文快照；偏好键 `compaction-default-model-cohort`（`local_runtime_preferences`）。
- 状态库 `~/.minimax/v2/sqlite/runtime-state.sqlite`（136,654,848 B + 4,873,992 B WAL，**102 个对象**，本次以 `immutable=1` 只读）：`local_runtime_message_rows`（2,848，data_json）、`local_runtime_sessions`（57，record_json + 列式字段）、`local_runtime_sessions_fts`（57）、`local_runtime_session_agent_state`（56，terminal_outcome）、`local_runtime_turn_ingress`（89）、`local_runtime_turn_ingress_client_requests`（131）、`local_runtime_queue_items`（0）、`local_runtime_communication_messages`（0，from / to_session）、`local_runtime_turn_diff_journal`（69）、`local_runtime_turn_diffs`（15）、`local_runtime_background_tasks`（45）、`local_runtime_file_api_uploads`（154）、`local_runtime_projects`（5）、`agents`（5：mavis / bunny / explore / worker / verifier）、`local_runtime_session_clio_outbox`（1）/ `clio_state`（21）、`local_runtime_v2_goals` / `goal_token_charges`（0，含 tokens_used / token_budget）、`local_runtime_v2_memory_*`（0）、`local_runtime_v2_cron_*`（0）。
- 观测流：`~/.minimax/v2/observability/events/YYYY/MM/runtime-events-YYYY-MM-DD.jsonl`（11 文件 / 370,328 B）；**今日约 533 条（复测 535 条，文件持续追加）全部为** `component = local-runtime.session`、`message = runtime turn failure`、`fields.reason = session_clio_capture_failed:Invalid Session Clio outbox step (seq=4000…`、`privacy = {redaction: masked, uploadDefault: consent-required}` → **事件流当前不是用量遥测源**；Clio 轨迹采集管线在失败（原因未处理）。
- 会话日志：`~/.minimax/v2/observability/logs/sessions/mvs_<id>/runtime-MM-DD.log`（34 目录 / 11,347,974 B，纯文本；抽样 0 条 compact、12 条 token 均为权限相关）→ 不是用量源。
- 配置与隐私：`~/.minimax/config.yaml`（6,439 B）：provider `minimax` 的 `baseURL = https://agent.minimaxi.com/mavis/api/v1/llm/v1`（**不经 magpie**）；模型 M3 / M3.1-Flash / M4 / DeepSeek-Flash；`defaultModel = minimax/MiniMax-M4`、`defaultModelThinking.effort = max`、`defaultModelVariant = thinking`、`defaultModelContextWindow = 400000`、`permissionMode = bypassPermissions`、`memory.enabled = false`（v2 write / recall 均 false）、`beta.ptc = true`、**`dataContribution.enabled = true`**。

### 1.5 四家 Harness 接入与自主遥测事实矩阵（总表）

| 维度 | Antigravity（agy 1.5.31） | Codex 0.180.0 | DeepSeek Harness 0.3.0-rc.5 | MiniMax Code 3.1.29 |
|---|---|---|---|---|
| 非交互 CLI | `agy --print`（+ stream-json 输入 / 输出）【实测】 | `codex exec`【实测】 | `dsh headless <task>`（App 内置，**未在 PATH**）【实测：源码】 | `mcode exec`（**本机未安装**）【文档】 |
| 本地 RPC / ACP | **`agy acp`（ACP stdio JSON-RPC）**【实测】 | `codex app-server`（stdio JSON-RPC，experimental）+ **`codex exec-server --listen ws:// --ws-auth`**【实测】 | **无**（CLI 主分片 acp / jsonrpc / websocket 命中 0）【实测】 | **`mcode acp`（ACP，含 contextWindow 与用量）**【文档】 |
| 向已有会话投递 | `--conversation` / `-r <ID>`、`--continue`【实测】 | **`codex queue --thread --message`**（+ `--resume`）【实测】 | `dsh tui --resume <session>`（交互式）【实测：源码】 | `mcode exec --session` / `--continue`【文档】；IM 桥（feishu / telegram / wechat / qq）【实测配置】 |
| 云中转（须禁用） | `agy remote-control`（Google 侧，当前 off）【实测】 | `codex remote-control` → **`wss://chatgpt.com`**【实测】 | `dsh web` / 本地 60658 API（401，未公开）【实测】 | 本地 51503 API（401，未公开）【实测】 |
| MCP 配置方式 | `agy mcp …` → `~/.gemini/config/mcp_config.json`【实测】 | `codex mcp …` → `~/.codex/config.toml` 的 `[mcp_servers.*]`【实测】 | profile YAML（`~/.dsh/profiles/desktop/cordis.patch.yml`）+ `~/.dsh/mcp/<name>/`【实测】 | App 内「插件管理 → MCP 服务」，常见 `~/.minimax/mcp.json`【文档】 |
| 已接本机统一 MCP | **是**（magpie hub `/mcp/magpie/hub/antigravity`）【实测】 | **是**（magpie hub `/mcp/magpie/hub/codex`）【实测】 | **是**（magpie hub `/mcp/magpie/hub/dsh`）【实测】 | **否**（`mcp list` 为空；magpie Library 目标不含它）【实测】 |
| 会话存储位置 | `~/.gemini/antigravity{,-cli}/conversations/<uuid>.db` + `brain/<uuid>/.system_generated/logs/**.jsonl`【实测】 | `~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl` + SQLite 投影【实测】 | `~/.dsh/sessions/<slug>/session-<uuid>/session.v4.jsonl.zstd`【实测】 | `~/.minimax/v2/sessions/YYYY/MM/DD/<dir>/messages.jsonl` + `runtime-state.sqlite`【实测】 |
| 格式 | SQLite（BLOB）+ **JSONL（brain）** | **JSONL**（+ SQLite 投影 / 索引） | **zstd 压缩 JSONL** | **JSONL**（+ SQLite 状态库） |
| 外部只读安全性 | `.db` 0600；**brain JSONL 0644**、目录 0755 | rollout 0644、目录 0755（明文，含完整对话） | 目录 0700、文件 0600 | `messages.jsonl` 0600 |
| per-turn input / output token | **有**（brain：`input_tokens` / `output_tokens` / `cache_read_tokens`）【实测】 | **有**（`token_usage_record` + `event_msg/token_count`）【实测】 | **有**（每条 `assistant/message` 的 `data.usage`）【实测】 | **有**（`message.usage` + `local_runtime_token_usage` 表）【实测】 |
| 上下文窗口占用 | 无字段（需 input + cache_read 推算）【实测】 | **有**（`model_context_window` = 258400）【实测】 | 窗口上限有（`data.contextWindow` = 1048576），无每轮占用【实测】 | 无每轮字段（需 usage 推算）；配置有 `defaultModelContextWindow = 400000`【实测】 |
| 显式压缩事件 | **有**（`type = CHECKPOINT`，content 以 `# Resuming from a compaction` 开头，71 条）【实测】 | **有**（顶层 `compacted`，42 / 176 文件；含 window 链）【实测】 | **未发现**（无 compact 键；`agent/inbox/spliced` 不是压缩）【实测】 | **有**（`role = compactionSummary` + `tokensBefore` + `compactionId`，13 / 57 文件）【实测】 |
| 骤降法是否可验证 | 不需要（已有显式事件） | **已验证**（243,636 → 0 → 24,517）【实测】 | **未验证**（5 个最新会话 prompt 单调上升）【实测】 | 不需要（已有显式事件） |
| 原生额度展示 | `agy usage --json`（groups / buckets：weekly / 5h remaining_fraction + reset_time）【实测】 | rollout `token_count.rate_limits`（used_percent / window_minutes / resets_at / plan_type）【实测】 | 未发现额度字段（其 key 余额由 magpie 覆盖）【实测】 | App「设置 → 用量」/ 开放平台控制台【文档】；**未发现可编程端点**【未知】 |
| A 档硬限制 | 需代理出网；推理与额度在 Google 侧；`.db` 为 BLOB 不可稳定解析 | 官方远控走 OpenAI 云；app-server 守护当前未运行；experimental 标记 | **无 PATH 入口、无 ACP / RPC 证据、本地 API 401 未公开、headless 输出格式未知** | **`mcode` 未安装**；本地 API 401 未公开；`dataContribution.enabled = true` |

### 1.6 A 档接入下的能力边界与硬限制（逐家结论）

1. **Antigravity**：A 档可行且干净——`agy acp`（stdio JSON-RPC）+ `agy --print` / `--conversation`（非交互与续跑）+ `agy mcp`（统一工具）。硬限制三条：① 必须继承用户的代理环境（`HTTP_PROXY` / `HTTPS_PROXY` / `ALL_PROXY` + `NO_PROXY`），否则出网失败；② 会话 `.db` 是 protobuf BLOB，**遥测只能走 `brain/<uuid>/.system_generated/logs/**.jsonl` 与 `conversation_summaries.db`**；③ 上下文窗口上限无本地记录。
2. **Codex**：A 档最完整——`codex exec`（批处理）、`codex queue`（投递）、`codex exec-server --listen ws://127.0.0.1:<port> --ws-auth capability-token`（带鉴权的本地 WS，适合 Hub 长驻）。硬限制：① 官方 `remote-control` 经 `wss://chatgpt.com`，**必须禁用**；② app-server / exec-server 均标 experimental，且守护当前未运行；③ rollout 明文 0644，Hub 读取时要做只读与最小化。
3. **DeepSeek Harness**：**A 档最弱**。可用面只有 App 内置 CLI（`dsh headless` / `dsh tui --resume`），且未安装到 PATH；本地 60658 API 全 401、协议未公开；无 ACP / JSON-RPC 证据；压缩事件无显式字段。**建议**：先按「CLI 适配器」接入（绝对路径调用 `runtime/cli/bin/dsh`），把本地 API 视为观察面而非控制面；若必须长驻双工，需要 DSH 官方文档或一次受控的 `dsh headless --help` 验证。
4. **MiniMax Code**：A 档可行但**当前缺件**——官方 `mcode exec` / `mcode acp` 是正规入口（含 usage 与 contextWindow），但本机未安装 `mcode`；短期可用 IM 桥作为外部投递面，或等 `mcode` 安装后走 ACP。硬限制：① 本地 51503 API 需鉴权且未公开；② 额度无本地可编程端点；③ `dataContribution.enabled = true` 且 Clio 采集管线在跑（今日约 533 次失败）——与「正文不经第三方」目标存在张力，需用户决策。

### 1.7 外部只读读取的安全要点

- **JSONL 尾部半行**：Codex rollout / MiniMax `messages.jsonl` / Antigravity `brain` 都是追加写，读取时必须容忍尾部不完整行（本次解析均未出现解析失败，但写入中的文件不能假设）。
- **锁文件不要碰**：Codex `~/.codex/thread-writer-locks/`（23 项）、DSH 每会话 `session.lock`（0 字节）均为写入方协调锁，读取方应忽略。
- **SQLite 打开方式**：Codex 与 MiniMax 的库都是 WAL 模式且应用在写。`mode=ro` 可读到 WAL 最新行但可能在 `-shm` 上写读标记；`immutable=1` 完全不触碰文件但可能漏掉 WAL 中的最新行（本次一律用 `immutable=1`，因此行数为快照值）。
- **DSH 需先解压**：`session.v4.jsonl.zstd` 用 `zstd -dc` 流式解压即可（无需落盘），单会话解压后可达数 MB 至数十 MB。
- **Antigravity brain 权限更宽 + chunk 轮转**：会话 `.db` 是 0600，但 `brain/**.jsonl` 是 **0644（全局可读）**，且按 100 KiB chunk 轮转（`chunks/transcript*/NNNNNNNN.jsonl`）→ 读取方需按「当前 chunk + `transcript.jsonl`」组合定位最新记录，并容忍尾部半行。

## 2. magpie 额度接口覆盖度（仅作云端订阅额度数据源评估）

### 2.1 本机 magpie 现状与接口事实【实测】
- 版本 0.1.7342；数据 `~/.config/magpie`、缓存 `~/.cache/magpie`（`magpie data`）。
- **网关当前未运行**：`magpie healthcheck` → `no gateway at http://127.0.0.1:3425: … connection refused`；`curl` 探测 `/v1/magpie/quotas`、`/v1/models`、`/mcp/magpie/hub/codex` 全部连接被拒；`lsof` 无 3425 监听 → **Codex / agy / DSH 已配置的 magpie MCP hub 现在都不可用**。
- 但 **`magpie quota` / `magpie quota --json` / `magpie accounts --json` 不依赖网关**（直接问厂商或读本地文件），本次均成功。
- 文档口径（`magpie quota --help`）：`--json` 面向脚本与 agent，每条带 `lastServedAt`、`last`；**网关在 `GET http://127.0.0.1:3425/v1/magpie/quotas` 提供同样数据**，跨机访问需「Share on local network」+ gateway key（`Authorization: Bearer` 或 `x-api-key`）。
- `magpie accounts --json`：**只有 1 个账号**（codex，plan prolite，active）→ **没有 antigravity / gemini 订阅账号**。

### 2.2 `magpie quota --json` 实际覆盖（readAt 2026-12-25 10:39:5x +08:00）【实测】

| provider | name | kind | 窗口 / 余额 | 重置 | 备注 |
|---|---|---|---|---|---|
| codex | ChatGPT | subscription（plan prolite） | 1 个窗口 `7 days`：**used 29 / remaining 71** | `resetsAt 2026-12-27T08:17:52+08:00` | `holds`（tokens 6,779 / cost 0.1337 / priced true / routed 1 call 1,966 tokens / since 2026-12-20T08:17:52+08:00）；`lastServedAt 2026-12-11T15:58:08Z`；账户邮箱 <已脱敏> |
| deepseek | DeepSeek | balance | **<正余额，已脱敏>** | 无窗口 | API key 计费 |
| aicodemirror | AICodeMirror | balance | **<负余额，已脱敏>** | 无窗口 | 第三方镜像账户 |
| minimax-cn | MiniMax (China) | balance | **<正余额，已脱敏>** | 无窗口 | 与 MiniMax Code 订阅是两套凭据 |
| （未出现） | xAI / Google Gemini | — | **无额度条目** | — | `magpie providers` 里有 key（xai 7/7、google 39/38 模型），但 quota 不覆盖 |
| （未出现） | Antigravity / agy-cli 订阅 | — | **无** | — | `magpie ls` 显示 Antigravity CLI 走 `Gemini 4 Neon (High)`，即用 magpie 的 key，而非 Google 订阅 |
| （未出现） | MiniMax Code 订阅 | — | **无** | — | `magpie plugin list` 无 minimax-code 插件 |

### 2.3 四主力对照：覆盖 / 未覆盖 / 原生展示

| 主力 | magpie 覆盖 | 原生端展示方式 | 证据 |
|---|---|---|---|
| **Neon（Gemini 4 Neon）** | **未覆盖订阅额度**（无 antigravity 账号；google / aicodemirror key 只有模型目录） | **`agy usage --json`**：`command.data.groups[]`（Gemini Models / Claude and GPT models）→ `buckets[]{id, name, window(weekly|5h), remaining_fraction, reset_time}`。本次实测：Gemini weekly remaining 0.9678（reset 2026-12-27T00:01:02Z）、5h remaining 0.8110（reset 2026-12-25T04:26:34Z）、Claude / GPT 100% / 100% | 【实测】（需带用户代理） |
| **Astra 6.3（gpt-6.3-astra）** | **部分**：只有 `aicodemirror` 余额（<负余额，已脱敏>）与 ChatGPT 订阅 7d 窗口（29%）；**`gpt-6.3-astra` 不在 magpie 的 aicodemirror 模型目录**（`magpie models` 只到 `aicodemirror/gpt-6.2-astra`；`group/smart-split` 中 `aicodemirror/gpt-6-astra` 标 `not served: not exposed`） | Codex rollout 的 `event_msg/token_count.rate_limits`（used_percent 29 / window_minutes 10080 / resets_at / plan_type prolite）；镜像余额在镜像平台侧 | 【实测】 |
| **M4（MiniMax Code）** | **未覆盖订阅额度**（只显示另一把 `minimax-cn` key 余额 <正余额，已脱敏>；MiniMax Code 自身走 `agent.minimaxi.com`，不经 magpie） | App「设置 → 用量」/ 开放平台控制台 | 【文档】+【实测】；**可编程端点【未知】** |
| **DSF（DeepSeek V4.1 Flash）** | **已覆盖余额**（deepseek <正余额，已脱敏>），无窗口（API key 无窗口概念） | DeepSeek 开放平台余额 | 【实测】 |

补充事实【实测】：
- `magpie usage 7d`：经 magpie 仅 220K tokens / 75 calls（memory agent 218K 走 `deepseek/deepseek-flash`；DSH 2.0K）；**不经 magpie、从各 agent 会话文件读取的达 61M tokens / 16,250 calls / <消费估算，已脱敏>**（Antigravity 21M / 900、DSH 19M / 10,018、Codex 14M / 4,250、MiniMax Code 6.9M / 1,082；模型：`local session/deepseek-flash` 22M、`gemini-4-neon` 21M、`gpt-6.3-astra` 12M、`minimax-m4` 3.3M、`codex-auto-review` 1.8M、`gemini-4-helium` 370K）→ **证明四家会话文件都能被外部只读解析出 token，且 DSH 的 10,018 次调用可被解析**（magpie 已实现，Pigeon 可自研同类解析器）。
- `magpie library`：Instructions（11 行）→ codex / dsh / workbuddy-ai / alma；MCP servers 12 个 + 统一 hub `/mcp/magpie/hub/<agent>` → codex / gemini / antigravity / copilot / dsh / workbuddy-ai / alma（**不含 MiniMax Code**）。
- `magpie plugin list`：`@magpie-community/tools-calc`、`@magpie-community/agent-agy`、本地 `magpie-test-environment`（gateway hook）→ **无 minimax-code 插件**；但 `magpie quota --help` 文本提到「A plugin's card that holds resets of its own (MiniMax's reset cards) … quota reset minimax-code[/<account>]」→ 存在 MiniMax Code 插件形态的额度卡，**是否需另装插件未核实**。

### 2.4 独立补一个小 QuotaProvider 的可行性

| 目标 | 可行性 | 建议实现 | 风险 / 前置 |
|---|---|---|---|
| Neon | **高** | 直接封装 `agy usage --json`（结构化、无需解析文本） | 必须继承用户代理环境；数据是**账号级**（Gemini 组 / Claude+GPT 组），不是单模型级 |
| Astra 6.3 | **中高** | 从 Codex rollout 的 `token_count.rate_limits` 读（零网络、零凭据） | 只在 Codex 实际跑过订阅时才有值；经 aicodemirror 时该字段仍反映 ChatGPT 账号窗口（实测 plan_type = prolite），语义需在 UI 上标注；镜像余额另走 `magpie provider` 的 `balance endpoint` 或镜像自有接口 |
| M4 | **低（待调研）** | 需先确认 MiniMax Code 是否有可编程额度端点；或评估 magpie 的 minimax-code 插件 | 本次未探明；`mcode` 未安装；产品技能禁止在运行时终端探测账户额度 |
| DSF | **已够用** | 继续用 magpie 的 deepseek 余额（或直连 DeepSeek 余额端点） | API key 无「剩余窗口比例 / 重置时间」概念 |
| 统一抽象 | — | `QuotaProvider { source: cli | file | http, refresh(), parse() → {windows[{name, used%, remaining%, resetsAt}], balance} }`，四家各一个实现；magpie 作为**可选**源（网关可能未运行） | 缓存与刷新频率；避免把额度查询变成阻塞主链路 |

## 3. iOS 原生端私网直连与锁屏通知可行性

### 3.1 本机基线【实测】
- Tailscale 1.104.7 已装，但 **`tailscale status` → `Tailscale is stopped`**（`WantRunning: false`）；`ControlURL = https://controlplane.tailscale.com`（官方）；`RouteAll = true`、`CorpDNS = true`、`RunSSH = false`、`ShieldsUp = false`、无 Exit Node、AutoUpdate 检查 + 应用；**`tailscale serve status` / `funnel status` 均为 `No serve config`（无公网暴露）**；已登录账号（GitHub 身份，账号名与 NodeID <已脱敏>）。
- Xcode 27.3 就绪；**已配对 1 台 iPhone 真机，状态 `available (paired)`**。
- **无任何描述文件**：`~/Library/MobileDevice/Provisioning Profiles` 与 `~/Library/Developer/Xcode/UserData/Provisioning Profiles` **均不存在**；`defaults read com.apple.dt.Xcode IDEProvisioningTeamIdentifiers` / `IDEProvisioningAccounts` **均无该键** → **Xcode 尚未配置签名团队 / 账号**；是否持有付费 Apple Developer 账号：**本地无证据**【未知】。

### 3.2 私网通信：Tailscale 直连本机 Hub

| 问题 | 结论 | 依据 |
|---|---|---|
| iOS 端能否自动连 / 断 tailnet | **能**。VPN On Demand 仅 iOS / macOS 客户端可用；iOS 1.48 起支持（macOS 1.60）；可按 Wi-Fi / 蜂窝条件自动连断；Tailscale 启用时会自动下发一个宽泛的 On Demand 策略，保证系统重启、自动更新、崩溃后 VPN 仍恢复 | 官方 KB 1291（https://www.tailscale.com/kb/1291/ios-vpn-on-demand）【文档：搜索摘要，未逐字读全文】 |
| 零公网暴露的暴露方式 | **用 Serve，不要用 Funnel**。Serve 把本机服务路由给 tailnet 内设备；公网暴露是 Funnel 的功能；Serve 需在 tailnet 启用 HTTPS 证书；页面设 **Identity headers** 一节 | 官方 KB 1312（https://tailscale.com/kb/1312/serve，Last validated 2026-01-20）【文档；Identity headers 具体头名未逐字读取】 |
| 设备配对鉴权 | 两条路：① 依赖 Serve 注入的身份头（章节存在，细节未核实）；② **应用层自建配对**（Hub 生成一次性配对码 + 设备 token，绑定 tailnet 地址）——建议以 ② 为主，① 为辅 | 【文档 + 推断】 |
| 切后台 / 锁屏 | **App 进程会被挂起，进程内长连接（WebSocket）不可靠**；Tailscale 作为 NetworkExtension VPN，tailnet 路径本身不随 App 挂起而断（On Demand 保证恢复）→ **前台直连 Hub（HTTP / WS over tailnet），后台靠 APNs 唤醒** | 二手来源（expona.dev、idc10000.net）【推断：未取得 Apple 一手逐字确认】 |
| Wi-Fi / 5G 切换 | On Demand 规则可按网络类型触发重连；切换瞬间会有短暂断连 → Hub 侧需幂等重连 + 消息序号补齐（避免丢事件） | 【文档 + 推断】 |
| 本机现状 | Tailscale **stopped**、无 serve 配置 → **私网链路尚未验证**（本次未做连通性测试） | 【实测】 |

### 3.3 锁屏提醒方案对比

| 方案 | 是否必须付费 Apple Developer 账号 | 签名 / 续期成本 | 后台断连体验 | 运维成本 | 与「正文不经第三方」的关系 |
|---|---|---|---|---|---|
| **A. 自建 APNs 极简推送**（Hub → APNs → 自家 App） | **是**。Apple 账号概览：高级能力与分发需 Apple Developer Program 会员（https://apple.co/303Kt8j）；二手来源给出 $99 / 年；**Apple 的 APNs 文档页本身未写会员要求**（已检索其 JSON，无相关表述）→ 强证据但非一手逐字条款 | 付费：开发描述文件 1 年；**免费 Personal Team：7 天过期且无法启用推送**（Apple DTS 论坛 712540：free 7 天 vs paid 1 年） | 最好：APNs 是系统级通道，锁屏即时 | 需 APNs key（.p8）/ 证书、App ID 开 Push、device token 上报与轮换、推送服务守护 | payload 可只带**脱敏标题 + 唤醒信号**，正文点开 App 后走 Tailscale 拉取 → **完全符合** |
| **B. Bark（自建 bark-server + App Store Bark App）** | App 走 App Store 现有客户端，**不必自签**；但自建服务器的 APNs 凭据来源**未核实**（官方 `docker-compose.yaml` 只有 image / volume / port 8080，**无任何 APNs 环境变量**） | 无（用现成 App） | 好：走 APNs，锁屏即时 | 低：Docker 一把梭；支持加密推送 | 官方 README：走 APNs、支持自建服务器、支持**加密推送**（服务端不见明文）；默认服务器 api.day.app 属第三方（二手来源）→ 自建后仅 APNs 一段在 Apple |
| **C. ntfy（自建 + 官方 iOS App）** | 否（用现成 App） | 无 | **差**：官方文档明确自建实例要即时送达，必须把 `poll_request` 转发到 ntfy.sh（或其它连了 APNs / FCM 的上游），否则只能轮询 | 中 | **冲突**：即时送达依赖 ntfy.sh 上游（第三方云）；除非自建 iOS App + 自己的 APNs（那就回到方案 A） |
| **D. 纯本地轮询 / 不推送** | 否 | 无 | 最差：后台挂起后基本收不到 | 最低 | 完全本地，但体验不可接受 |

共同硬约束：**任何 iOS 推送都必须经 Apple APNs，不可绕过**；因此「正文不经第三方」应落实为「APNs payload 只带脱敏标题 / 唤醒信号，正文点开 App 后走 Tailscale 从本机 Hub 拉取」。

### 3.4 结论与建议
1. **私网**：Tailscale 直连 Hub 可行且满足零公网暴露（Serve 或直接绑定 tailnet 地址，禁用 Funnel）；鉴权以应用层设备配对为主。**前置**：先把本机 Tailscale 跑起来（当前 stopped）并做一次连通性验证。
2. **锁屏**：目标形态是 **方案 A（自建 APNs，付费账号）**；若要零成本先跑通，用 **方案 B（Bark 自建 + 脱敏标题）** 验证链路，验证后再迁移到 A。**不推荐 ntfy**（即时送达依赖第三方上游）。
3. **本机前置缺口**：无描述文件、Xcode 未配置签名团队 → iOS 侧尚不具备签名条件；是否已有付费账号需用户确认。

## 4. 未决项与风险清单

### 4.1 本次未能直接验证的项

> 交付前补测关闭 1 项（原第 21 项 Antigravity brain 权限位，已核实为 JSONL 0644 / 目录 0755），现存 **20 项**未决。

| # | 未决项 | 为什么没验证 | 验证所需的最小权限 / 信息 |
|---|---|---|---|
| 1 | MiniMax Code 是否有可编程的额度端点 | 产品技能禁止在运行时终端探测账户额度；`mcode` 未安装 | App 内抓包，或官方文档；或安装 `mcode` 后查其用量子命令 |
| 2 | `mcode` CLI 的安装方式与版本 | 本机不在 PATH、App 包内无独立二进制；未执行任何 mcode / mmx | 用户确认安装入口（App 内是否有「添加到 PATH」），或授权执行一次 `mcode --version` |
| 3 | `dsh headless` 的输出格式、是否可续跑、是否可并发 | 执行可能触发 profile 初始化或 Electron 启动 | 授权执行一次 `dsh headless --help`（只读帮助） |
| 4 | DSH 是否存在显式压缩字段 / 骤降法是否可用 | 5 个最新会话未发生压缩（prompt 单调上升） | 更老或更长的会话样本，或 DSH 官方文档 |
| 5 | DSH 本地 60658 API 的鉴权方式与协议 | 全部 401；不读取任何凭据 | DSH 官方文档，或用户授权读取其运行时凭据（本次拒绝读取） |
| 6 | Antigravity 会话 `.db` 的 protobuf schema | 载荷为 BLOB，无公开 schema | 官方 schema / proto 描述文件（brain JSONL 已足够遥测，可暂缓） |
| 7 | Antigravity 上下文窗口上限的官方数值 | brain 无该字段 | Antigravity 官方文档 |
| 8 | Codex `turn_metadata_1.sqlite` 的 `facts` BLOB 编码 | 二进制 | schema 或官方说明 |
| 9 | Codex app-server / exec-server 的方法名与事件流 | `generate-json-schema` 会写文件（本次禁止） | 授权在临时目录生成 schema，或官方文档 |
| 10 | magpie 是否存在可装的 minimax-code 插件及其字段 | `magpie plugin add` 会安装（本次禁止） | `magpie plugin --help` 的可用插件列表（只读）或官方文档 |
| 11 | magpie 网关为何未运行 | 未启动 App / 未设 autostart（未查） | `magpie autostart` 状态（只读）或用户说明 |
| 12 | 本机 Apple Developer 账号类型（付费 / 免费）与是否已有 APNs key | 未读钥匙串；Xcode 无团队配置 | 用户告知，或授权读取 Xcode 账号 / 钥匙串 |
| 13 | iOS 后台挂起的一手 Apple 文档逐字确认 | Apple 文档页抓取失败（JS 渲染 / 归档页失效） | 可读的 Apple 文档页 |
| 14 | Bark 自建服务器的 APNs 凭据来源 | 官方 compose 无 APNs 环境变量；README 未提 | Bark 官方文档（bark.day.app）或服务端源码 |
| 15 | Tailscale Serve 的 identity headers 具体头名 | 仅核到章节存在 | 读取 KB 1312 全文 |
| 16 | MiniMax Code IM 桥当前连接状态 | 未调用 im-routing 状态查询 | im-routing 技能的状态查询（只读） |
| 17 | MiniMax Code Clio 采集失败（今日约 533 条）是否影响功能 | 只记录不处理 | 用户决定是否排查；需 MiniMax 侧说明 |
| 18 | DSH 是否在 asar 其他位置提供 ACP / JSON-RPC | 只解析了 CLI 主分片与 desktop-host | DSH 文档或完整 asar 检索 |
| 19 | Antigravity `language_server` 本地 HTTP API（61514 等）协议与鉴权 | 仅确认端口与 200 / 401 | 官方文档 |
| 20 | aicodemirror 余额为负（<负余额，已脱敏>）的业务含义 | 平台侧语义未知 | 镜像平台说明 |
| 21 | ~~Antigravity `brain/*.jsonl` 的文件权限位~~ → **已核实**：JSONL 0644（`-rw-r--r--`）、目录 0755；chunk 固定 100 KiB | —（交付前用 `stat -f '%Sp %N'` 抽样补测） | 已关闭，见 §1.1 / §1.7 |

### 4.2 风险清单

| # | 风险 | 影响 | 缓解建议 |
|---|---|---|---|
| R1 | magpie 网关当前未运行（3425 无监听） | Codex / agy / DSH 的 magpie MCP hub 全部不可用 | Hub 不得把 magpie 当强依赖；启动自检 + 降级提示 |
| R2 | 本机代理（Clash 全局 127.0.0.1:7890）会把 127.0.0.1 流量送远端 | Hub 访问本机服务 502（已有前科） | 强制 `NO_PROXY = localhost,127.0.0.1,::1,*.local`；agy 单独走代理 |
| R3 | Astra 6.3 走第三方镜像 aicodemirror，且余额为负 | 可用性 / 额度风险；模型不在 magpie 目录 | 额度与可用性单独监控；准备回退模型 |
| R4 | MiniMax Code `dataContribution.enabled = true` + Clio 采集管线 | 与「正文不经第三方」目标存在张力 | 用户决策是否关闭；Hub 侧不依赖其遥测 |
| R5 | DSH 版本错位（App 0.3.0-rc.5 vs 用户 runtime 0.3.0-rc.2） | 行为不一致、升级后 CLI 可能变 | 接入前固定版本并做回归 |
| R6 | 三家本地 API（DSH 60658 / MiniMax 51503 / Antigravity 61513–61542）均需鉴权且未公开 | 不能作为 A 档控制面 | 仅作观察面；控制面走 CLI / ACP |
| R7 | Codex 远控 `wss://chatgpt.com`、Antigravity 远控为 Google 侧 | 违反零第三方中转 | 明确禁用，配置层面关闭 |
| R8 | 会话文件含完整对话与代码（Codex rollout 0644 明文） | 泄露面大 | Hub 只读、最小化读取、不外传、不入日志 |
| R9 | DSH 无显式压缩事件且骤降法未验证 | 上下文压力判断不可靠 | 先按 token 骤降 + 阈值告警实现，标注为待验证 |
| R10 | iOS：APNs 不可绕过 + 需付费账号；免费签名 7 天；后台 WS 不可靠 | 锁屏体验与成本 | 方案 A 为目标形态，B 为过渡；payload 只带脱敏标题 |
| R11 | 本机无描述文件、Xcode 无签名团队 | iOS 侧尚不可签名 | 先确认账号类型再排期 |
| R12 | Tailscale 当前 stopped | 私网链路未验证 | 启动后做一次连通性 + 切换网络测试 |

## 附录 A：本次执行的只读命令（代表性）

- 定位与版本：`command -v …`、`sw_vers`、`xcodebuild -version`、`xcodebuild -showsdks`、`xcrun simctl list runtimes`、`xcrun devicectl list devices`、`tailscale version` / `status` / `serve status` / `funnel status` / `debug prefs`、`plutil -extract …`。
- Harness 帮助与只读子命令：`agy --version` / `--help`、`agy acp --help`、`agy conversations --help`、`agy conversations list`、`agy mcp list`、`agy remote-control status`、`agy usage --json`（带用户既有代理）；`codex --version` / `--help`、`codex exec` / `app-server` / `mcp` / `resume` / `queue` / `remote-control` / `exec-server` 的 `--help`、`codex mcp list`、`codex app-server daemon version`；`magpie --version` / `help` / `ls` / `agents` / `providers` / `groups` / `plugin list` / `library` / `accounts --json` / `quota` / `quota --json` / `usage 7d` / `models` / `data` / `healthcheck`；MiniMax Code 的 `mcp list`（mcp-manage 技能）。
- 文件与结构：`ls -la`（各数据目录）、`python3` 只读解析（JSON / JSONL / YAML 键结构、SQLite `file:…?immutable=1`）、`zstd -dc`（DSH 会话）、`strings`（app.asar 路由字符串）、asar 头只读解析（DSH `cli.js` / `bin.js` / `package.json`）、`lsof -nP -iTCP -sTCP:LISTEN`、`curl -s -I` / `-o /dev/null`（本地端口与 magpie 端点，仅 GET / HEAD）、`security cms -D -i`（无描述文件，未命中）。
- 明确回避（未执行）：`mcode` / `mmx` 任何命令、`dsh` 任何命令、`agy conversations clean|compact`、`magpie quota reset` / `plugin add` / `daemon install` / `accounts import`、`codex app-server generate-json-schema`、任何写入配置或安装服务的操作。

## 附录 B：关键路径索引

- Antigravity：`~/.local/bin/agy`；`~/.gemini/config/mcp_config.json`；`~/.gemini/antigravity-cli/{conversations,brain,mcp,conversation_summaries.db,settings.json}`；`~/.gemini/antigravity/{conversations,brain,mcp,conversation_summaries.db}`（brain 内为 `<uuid>/.system_generated/logs/{transcript.jsonl,transcript_full.jsonl,chunks/**}`）；`~/Library/Logs/Antigravity/{main.log,language_server.log}`；`~/Library/Application Support/Antigravity/app_storage.json`。
- Codex：`~/.codex/{config.toml,sessions/,thread_history_1.sqlite,turn_metadata_1.sqlite,state_5.sqlite,queue_1.sqlite,logs_2.sqlite,session_index.jsonl,history.jsonl,app-server-control/,app-server-daemon/,thread-writer-locks/}`。
- DSH：`/Applications/DeepSeek Harness.app/Contents/Resources/runtime/cli/bin/dsh`；`~/.dsh/{sessions/,storages/,profiles/desktop/cordis.patch.yml,mcp/,skills/,AGENTS.md,settings.yaml.imported,dsh-runtimes/}`。
- MiniMax Code：`~/.minimax/{config.yaml,channel-routes.yaml,channel-bindings.yaml,v2/sessions/,v2/sqlite/runtime-state.sqlite,v2/observability/{events,logs}}`；`/Applications/MiniMax Code.app/Contents/{Info.plist,Resources/app.asar}`。
- magpie：`~/.config/magpie`、`~/.cache/magpie`、`/Applications/magpie.app/Contents/MacOS/magpie`。
- 网络与签名：`~/.zshrc`（agy 代理包装、NO_PROXY）、`/usr/local/bin/tailscale`、`/Applications/Xcode.app`。
