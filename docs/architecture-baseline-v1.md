# Pigeon · 架构与协议定稿基线 v1.0

> **状态**：人类负责人已拍板（`1A · 2A · 3A · 4A`），进入 Phase 1a 施工阶段
> **裁决日期**：2026-12-25 ｜ **总控裁决**：Neon（角色 A）
> **上游依据**：
> - M4 本机事实测绘报告：[01-local-recon-m4.md](phase0/01-local-recon-m4.md)（已复核并修正 Codex / DSF 供应商事实）
> - Astra 6.3 独立架构与协议草案：[02-arch-protocol-astra.md](phase0/02-arch-protocol-astra.md)
> - 研发方法论基准：ODD 多模型协同工程研发方法论

---

## 一、产品定位与核心边界

**Pigeon（信鸽）** 是运行在个人 Mac 上的**群聊式、Mac + iOS 原生双工个人 AI 研发指挥台**，用于落地 ODD 多模型协同研发（大脑 Neon / 测绘参谋 M4 / 评审参谋 Astra 6.3 / 执行官 DSF）：

1. **轻量安全互通**：授权后的本机 Harness 通过统一本地协议主动汇报进度、提交落盘产物、发起人类请示并接收结构化回复，彻底替代微信 CUA 通知与人肉搬运；
2. **双工群聊指挥**：按大主题建群（顶部极薄状态条 + 群内结构化审批卡/换血卡/产物预览 + 独立全局额度页），Mac 桌面开干、离机后 iPhone 无缝续盯与拍板；
3. **主题与会话解耦 + 上下文保鲜**：以中枢「活账本 + 落盘文件」承接长期记忆，短期会话按角色差异化管理（DSF 一单新开 / 紧邻 patch 可续接；参谋一审一新；大脑跨波次保鲜并支持一键无痛换新）；
4. **完全零硬依赖 `magpie`**：自主遥测上下文 token 与压缩次数；云端订阅额度通过独立 `QuotaProvider` 接口直读各家原生入口，缺口如实标注，绝不拿不匹配的 API Key 余额张冠李戴。

**明确不做（Non-Goals）**：
- 不做手机端代码编辑器或远程桌面；
- 不重写各家 Harness 能力，不在 P1 替 Harness 重造 OS 级写沙盒；
- 不做 B 档脆弱桌面 GUI/OCR 模拟，不启用走第三方云中转的官方远控（禁用 `codex remote-control`、`agy remote-control`）；
- 不引入 Kafka / Redis / K8s / BPMN 等重型中间件。

---

## 二、已核实的本机事实基线（2026-12-25 复核校准）

### 2.1 四家主力 Harness 与自主遥测/额度口径

| 能力席位（默认映射） | 实际服务（已核实） | A 档上行（MCP） | A 档下行（CLI / RPC / ACP） | 自主遥测（零依赖 magpie） | P1 云端额度数据源 |
|---|---|---|---|---|---|
| **大脑 Neon**<br>Antigravity (`agy` 1.5.31) | Google 原生服务（出网须继承代理 `127.0.0.1:7890`） | 原生支持（`~/.gemini/config/mcp_config.json`） | `agy --print`、`--conversation <ID>`、`agy acp`（stdio JSON-RPC） | `brain/<uuid>/.system_generated/logs/**.jsonl`：每轮 `input/output/cache_read` + **显式 `type=CHECKPOINT` 压缩事件** | **原生 `agy usage --json`**（weekly / 5h 剩余比例与重置时间，需代理） |
| **评审 Astra 6.3**<br>Codex (`codex` 0.180.0) | **OpenAI 原生服务**（已复核 `state_5.sqlite` 10/10 为 `openai`；`[model_providers.aicodemirror]` 闲置未激活） | 原生支持（`~/.codex/config.toml` `[mcp_servers.*]`） | `codex exec`、`codex queue --thread`、`codex exec-server --listen ws:// --ws-auth capability-token` | `~/.codex/sessions/.../rollout-*.jsonl`：每轮 token + `model_context_window` + **显式 `compacted` 窗口链** | **原生 rollout `event_msg/token_count.rate_limits`**（7d 窗口与重置时间，零网络零凭据） |
| **执行 DSF**<br>DeepSeek Harness (0.3.0-rc.5) | **DeepSeek 原生账号**（7d 本地会话 19M tokens，非 magpie API key） | 原生支持 stdio / HTTP（`~/.dsh/profiles/desktop/cordis.patch.yml`） | App 内置 `runtime/cli/bin/dsh headless <task>`（未在 PATH，P1b 前补测 `--help`） | `~/.dsh/sessions/.../session.v4.jsonl.zstd`：每轮 `data.usage` + `contextWindow`；暂无显式压缩字段（走骤降指纹+行为兜底） | **暂未接入**（P1 仅展示本地精确 token，严禁混用 magpie API Key 余额） |
| **测绘 M4**<br>MiniMax Code (3.1.29) | **MiniMax 原生账号**（`agent.minimaxi.com`） | 支持配置（当前列表为空，待配入 Pigeon MCP） | 官方 `mcode exec` / `mcode acp`（本机尚未安装 `mcode`） | `~/.minimax/v2/sessions/.../messages.jsonl` + `runtime-state.sqlite`：每轮 usage + **显式 `role=compactionSummary` + `tokensBefore`** | **暂未接入**（P1 仅展示本地精确 token） |

### 2.2 本机构建与运行环境约束（实测）

- **工具链**：macOS 27.3 (arm64)、Xcode 27.3、Swift 6.4.4、Git 2.54.0、Homebrew 已就绪；**本机尚未安装 `go`**（Wave 1 前需先安装 Go 1.24+）。
- **iOS 签名与设备**：Xcode 已登录付费 Apple Developer 账号（`DVTDeveloperAccountManagerAppleIDLists` 已核实），已配对 1 台 iPhone 真机；当前钥匙串暂无本地签名证书与描述文件（Wave 3 建 Xcode 工程选中 Team 后由 Xcode 自动签发 1 年期开发证书与描述文件，另在 Apple Developer 后台生成 `.p8` APNs Key）。
- **网络与代理（硬防坑）**：
  - 本机 Clash 全局代理（`127.0.0.1:7890`）曾导致本机回环访问 502 → **Hub 及所有本地请求强制 `NO_PROXY=localhost,127.0.0.1,::1,*.local`**；仅 `agy` 子进程按配置显式注入代理。
  - `Tailscale 1.104.7` 已安装（当前 `stopped`，联调前启用并仅配置 `tailscale serve`，严禁 `funnel`）。
  - `magpie` 3425 网关当前未运行 → **Pigeon 自带独立本地 MCP 入口，严禁挂靠 `magpie` 网关**。

---

## 三、定稿架构与 6 条不变量（已拍板 `1A · 2A · 3A · 4A`）

### 3.1 一核三薄层拓扑

```text
   [ SwiftUI 同源原生客户端：macOS + iOS ]   ← 薄客户端：不含审批状态机，共享事件归并器与通用卡片
                 │  Tailscale Serve HTTPS/WSS + Keychain 设备 Bearer Token（锁屏由 APNs 仅推脱敏标题）
                 ▼
   ┌───────────────────────────────────────┐
   │   pigeond（Go 单二进制极小内核）        │   ← 唯一真相源：SQLite WAL + 领域事务 + 调度/护栏
   │   · pigeond serve（常驻 Hub + UDS/HTTP）│     同二进制提供无状态 stdio MCP 入口，严禁多 Hub 实例
   │   · pigeond mcp  （stdio MCP 代理入口） │
   └──────────┬────────────────┬───────────┘
              │                │
              ▼                ▼
   [ Harness 薄 Adapter ]  [ Telemetry & Quota 层 ]
   · 每家独立可拔插          · Telemetry：原生流/日志 + 骤降指纹 + 行为兜底
   · 仅翻译命令与归一观测     · Quota：极简 QuotaProvider.Snapshot()（与 Telemetry 零耦合）
```

### 3.2 必须机械守住的 6 条不变量

0. **仓库脱敏红线**：无论仓库私有或公开，所有入库文档、回执、测试夹具与日志严禁包含本机用户名绝对路径（一律用 `~` 或相对路径）、真实姓名、个人账号名、具体余额/金额数字或设备硬件标识。

1. **INV-1 角色与模型解耦**：内核只认能力席位（`slot`，如 `orchestrator` / `mapper` / `reviewer` / `executor`），不硬编码 Neon / M4 / Astra / DSF 或厂商模型常量；ODD 流程与提示词模板全部外置为只读数据文件。
2. **INV-2 主题与会话解耦**：`Mission` + `ledger_entries` + 只读 `artifacts` 为权威事实源；`Session` 为可随时替换的短期易耗品；换新会话以活账本 + 真实仓库基线组装交接包，禁止旧会话自由总结覆盖事实。
3. **INV-3 关键节点人类门禁硬拦截**：`plan`（方案生效）、`scope_change`（扩大路径/测试范围）、`risk`（推送/破坏性操作）必须由内核 `gates` 硬阻断；同一门在双端仅允许一次条件更新生效，审批消费与指令入队同事务绑定 `consumed_op`。
4. **INV-4 防死循环、防撞车与一键急停**：
   - 每个 `run` 强制根预算（默认最大交接深度 `4`、总交接 `8`、总回合 `24`、有效时长 `30m`，换血不清零；同产物 A→B→A 无新证据折返首次即停）；
   - 每个 `session` 单回合串行锁（同一时刻至多 1 个 `active_turn_id`）；每个 `workspace_key` 单写者租约（递增 `fence`）；
   - 双端一键全局 Kill Switch（独立优先入口 `POST /v0/stop`，原子翻转 `stopped=true, epoch++`，重启默认保持停机态，需显式带当前 `epoch` 的 `rearm` 恢复）。
5. **INV-5 务实个人安全底线（2A）**：
   - 控制面不暴露公网（仅本机回环/UDS + Tailscale Serve 私网 HTTPS），聊天与代码摘要绝不经第三方云中转（APNs 仅发脱敏标题 + 唤醒信号）；
   - 本机每 Harness 会话签发独立短时随机 Capability Token（仅内存中存哈希，绑定 `mission_id / run_id / session_id / generation / slot / epoch`，不入日志与交接包）；
   - 手机/Mac 客户端通过一次性二维码配对获取高熵设备 Bearer Token（存 Keychain，支持随时单设备撤销）；P1 不做自建 mTLS CA，也不替 Harness 重造文件系统写沙盒。
6. **INV-6 防臃肿机械红线**：
   - `internal/core` 不得导入任何 Harness Adapter、模板具名角色或 `QuotaProvider` 实现；
   - `internal/adapter/*` 不得导入 `database/sql`、调度器、Gate 裁决或任意 GUI 自动化；
   - `internal/telemetry` 与 `internal/quota` 严禁互相依赖；
   - 客户端仅渲染冻结后的通用卡片结构与已注册动作。

---

## 四、协议与极小内核设计（v0.1 冻结）

### 4.1 上行 4 个标准 MCP 工具（`pigeond mcp` → UDS → `pigeond serve`）

所有工具共用统一业务信封（Envelope），拒绝重复 JSON 键，按规范化 JSON 计算 SHA-256 校验幂等：

```json
{
  "v": "0.1",
  "msg_id": "m_01J...",
  "mission_id": "mis_...",
  "run_id": "run_...",
  "session_id": "ses_...",
  "generation": 1,
  "turn_id": "trn_...",
  "caused_by": "op_...",
  "body": {}
}
```

| 工具名 | `body.kind` 与核心字段 | 内核持久化与语义 |
|---|---|---|
| `report` | `progress{phase,text}` \| `artifact{staged_path,digest,media_type}` \| `ready{pack_digest,scope_ref,next_ref}` \| `done{outcome,artifact_ids}` | 校验身份与代次；`artifact` 在事务外安全复制至 Hub 只读对象区并复算 SHA-256；写入 `messages`/`artifacts` 与 `events`。自报 `done` 不自动关闭人工门 |
| `ask_human` | `question` \| `plan` \| `scope_change` \| `risk`（含 `question`, `options[]`, 可选 `proposal_ref`, `reason`） | 同意图按稳定 `intent_key` 去重复用未结门；提交 `gates` + 群审批卡，把会话置 `WAIT_HUMAN`；事务外有限等待（默认单次 ≤20s），超时返回 `pending` + `gate_id`（不视为错误，也不构成同意） |
| `gate_wait` | `gate_id`, `wait_ms`（上限 20000） | 只读有界长轮询，返回门当前 `state / rev / blocked / reply_text / selected_option` |
| `handoff` | `target_slot`, `objective_ref`, `artifact_ids[]`, `acceptance_ref`, `session_mode("new"\|"resume")` | 仅记录交接提议；校验模板规则、前置门、根预算与折返保护后返回 `queued / held / rejected` |

- **幂等键**：`(principal_id, msg_id)`，同键同请求摘要返回原回执，同键异摘要返回 `ID_CONFLICT`。
- **仅上行观察模式（P1a 兼容桌面已有会话）**：人类可通过 `pigeond attach-observe` 为已打开的原生会话签发观察期 Token 与 `observe_grant` 操作 ID，使其立即可调 `report` / `ask_human` / `gate_wait` 接入群聊，无需等 P1b 下行控制。

### 4.2 SQLite 极小内核（10 张核心表，WAL + `foreign_keys=ON` + `synchronous=FULL`）

| 表名 | 核心列与约束 | 职责 |
|---|---|---|
| `missions` | `id PK, title, workspace_key, template_ref, ledger_rev, state, rev, created_at, updated_at` | 一个大主题对应一个群 |
| `ledger_entries` | `mission_id, n, kind, item_key, body_json, source_ref, authority, supersedes_n?, actor_id, created_at` (`PK(mission_id, n)`) | 追加修订的结构化活账本（目标/红线/决策/事实/未决/验收） |
| `runs` | `id PK, mission_id, policy_ref, scope_ref, baseline_ref, epoch, limits_json, turns, handoffs, attempts, active_ms, state, rev, created_at` | 一次人类授权工作链的边界与预算容器 |
| `sessions` | `id PK, mission_id, slot, generation, active, actor_id, binding_ref, native_ref?, state, run_id?, active_turn_id?, rev, updated_at` (`U(mission_id,slot,generation)`；部分唯一索引保证同槽至多 1 条 `active=1`) | 能力席位短期会话、单回合串行锁 |
| `messages` | `id PK, mission_id, run_id?, session_id?, turn_id?, author_id, kind, body_json, entity_ref?, reply_to?, op_id, created_at` | 群聊正文与通用卡片锚点（只追加） |
| `artifacts` | `id PK, mission_id, digest, bytes, media_type, object_key, source_path, baseline_ref?, created_at` | Hub 私有只读对象区快照，防预览与核验时原文件被篡改 |
| `gates` | `id PK, mission_id, run_id, owner_session?, turn_id?, kind, intent_key, subject_hash, payload_json, state, expires_at?, decider_id?, decision_json?, consumed_op? U, rev, created_at, updated_at`（未结门对 `intent_key` 建部分唯一索引） | 人类审批门禁、防并发覆盖、单次消费 |
| `operations` | `id PK, principal_id, msg_id, request_hash, kind, parent_id?, run_id?, session_id?, turn_id?, depth, epoch, payload_json, result_json?, state, attempt, native_ref?, rev, created_at, updated_at` (`U(principal_id, msg_id)`) | 全系统幂等回执 + 待发命令队列 |
| `events` | `seq INTEGER PRIMARY KEY AUTOINCREMENT, mission_id?, kind, entity_ref, entity_rev, op_id, projection_json, at` | 全局有序事件流，支撑双端快照+增量补读 |
| `control_state` + `leases` + `devices` | `control_state(singleton=1, stream_id, epoch, stopped, rev)`；`leases(workspace_key PK, fence, owner_session?, turn_id?, epoch, expires_at, state, rev)`；`devices(id PK, name, platform, token_hash, apns_token?, revoked_at?, last_seen_at)` | 全局 Kill Switch、工作区单写租约、双端配对设备 |

### 4.3 双端同步 API（v0，供 SwiftUI macOS + iOS 共享）

- `GET /v0/snapshot`：单读事务返回全部群、活动会话、未决 Gate、停机位、`stream_id` 与 `high_water`；
- `GET /v0/events?after=N&limit=200` & `GET /v0/events/ws?after=N`：按数据库 `seq` 游标回放 + 实时增量推送（含心跳高水位）；
- `GET /v0/artifacts/{id}`：返回受控截断的纯文本/Markdown/diff 预览与 SHA-256；
- `GET /v0/quotas`：只读返回各 `QuotaProvider` 缓存快照（永不阻塞主链路）；
- `POST /v0/commands`：统一变更入口（`create_mission`、`post`、`dispatch`、`decide`、`refresh`、`rearm`），全带 `msg_id` 与 `expected_rev`；
- `POST /v0/stop`：独立高优先级全局急停入口，不排队、幂等、原子推进 `epoch`。

---

## 五、Phase 1 施工波次总览

| 波次 | 阶段 | 目标与可验收结果 | 责任执行 |
|---|---|---|---|
| **Wave 1** | P1a 核心 | `~/Workspaces/Pigeon` 初始化 Go 工程 + `pigeond` 单二进制（SQLite 完整表与事务内核 + UDS 服务 + `pigeond mcp` 4 工具 + 幂等/门禁/预算/租约/Kill Switch + 架构边界守卫测试） | DSF（高推理） |
| **Wave 2** | P1a 联调 | 双端同步 HTTP/WS API + 设备配对与撤销 CLI + 原生 `QuotaProvider`（Neon `agy usage` + Codex `rate_limits`）+ DSF/Codex/Antigravity 接入 Pigeon MCP 的实测验证（**首次达成可替代微信 CUA 的后端闭环**） | DSF（高推理） |
| **Wave 3** | P1a 客户端 | 同源 SwiftUI macOS + iOS 原生 App（共享协议/归并层 + 群聊/审批卡/产物预览/额度页/急停）+ Tailscale Serve + Xcode 签名 + APNs 脱敏标题推送联调 | DSF（高推理） |
| **Wave 4** | P1b 双向与保鲜 | Codex + Antigravity 薄下行 Adapter + 三家原生显式压缩 `SessionTelemetry` + 活账本一键无痛换血；按需补 `dsh headless` 与 `mcode` | DSF（高推理） |
