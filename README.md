# Pigeon（信鸽）

> 个人 Mac 上的群聊式 AI 研发指挥台，Mac + iPhone 原生双端。
> 当前工作区基线：`develop @ 53f4776` + schema v3 与群归档/删除收口。
> 权威事实见 [docs/current-state.md](docs/current-state.md)；日常用法见 [docs/user-guide.md](docs/user-guide.md)。

## 2 分钟看懂 Pigeon

Pigeon 把「你 + 多个 AI Harness」的协作收进一个一个群聊：每个大主题一个群，Harness 通过
MCP 汇报进度、提交只读产物、发起需要你拍板的门禁；你在 Mac 或 iPhone 上看到同一份事实，
离机也能收到锁屏提醒并点击直达。

- **唯一真源**：`pigeond serve` 是单进程 Hub，状态全部在私有目录的 SQLite WAL 里；
  审批、账本、会话、事件、角色和额度缓存共用一条事件流。
- **双工原生客户端**：同一个 SwiftUI `PigeonKit` 包服务 macOS 14+ 与 iOS 17+，共享
  模型、归并器、传输层和 UI；客户端不做本地审批裁决。
- **Harness 轻接入**：`pigeond mcp` 是无状态 stdio MCP 代理，只暴露 4 个工具：
  `report`、`ask_human`、`gate_wait`、`handoff`。
- **默认不暴露公网**：`--http-addr` 缺省关闭，只接受回环或显式私网单播地址（含 Tailscale）；
  除一次性配对完成外，所有 `/v0/*` 都要设备 Bearer Token。
- **锁屏只推脱敏摘要**：APNs 仅发送 4 类中性事件，内容只有固定标题 + 截断后的任务名，
  点击通知按 `mission_id` 直达群聊。
- **诚实边界**：当前已落地到 Wave 3b；自动唤起 Harness 的下行 Adapter、四家遥测/压缩
  读取、workspace 租约的对外入口等属于 Wave 4，详见 [current-state 的衔接清单](docs/current-state.md#9-wave-4-衔接清单)。

## 一图看懂架构

```text
 Harness 会话（四家之一）
        │  stdio MCP（4 个工具）
        ▼
  pigeond mcp  ── 私有 UDS（0700 目录 / 0600 socket）──┐
                                                       │
 Mac / iPhone  ◄── HTTPS/WSS（Tailscale Serve，仅 tailnet）──►  pigeond serve
  SwiftUI + PigeonKit       设备 Bearer Token（Keychain）      ├─ SQLite WAL（schema v3）
                                                               ├─ core：门禁 / 账本 / 租约 / 事件
  pigeond admin / 本机 CLI ── 本机 UDS ────────────────────────┤
                                                               └─ 只读额度缓存 + APNs 中性摘要
 APNs（可选） ◄── 4 类脱敏摘要 ── internal/apns
```

完整拓扑与端口边界：HTTP 只为 `127.0.0.1:8787` 供本机 Tailscale Serve 反代，**不启用
`tailscale funnel`**，也不监听 `0.0.0.0` / `::`。UDS 是本机管理面；HTTP/WS 是双端同步面。

## 仓库结构

| 路径 | 职责 |
|---|---|
| `cmd/pigeond/` | 单一 Go 二进制入口：`serve`（Hub）、`mcp`（stdio 代理）、`admin`（本机 UDS 管理） |
| `internal/core/` | 领域内核：Mission / Run / Session / Gate / Ledger / Lease / 事件 / Kill Switch |
| `internal/store/` | SQLite schema v3、增量迁移、短事务 DAO |
| `internal/protocol/` | 冻结的 v0.1 JSON 信封、同步快照、事件和错误码 |
| `internal/api/` | 默认关闭的 HTTP/WS 双端同步面、设备鉴权、配对 |
| `internal/mcp/` | 无状态 4 工具 stdio MCP 代理（不碰 SQLite、不监听网络） |
| `internal/quota/` | 只读额度 Provider 与后台缓存（不阻塞控制面） |
| `internal/apns/` | stdlib-only APNs 脱敏推送（ES256 JWT、队列、无效 token 清理） |
| `internal/archguard/` | 架构边界、依赖面、脱敏红线的机械守卫测试 |
| `apple/Packages/PigeonKit/` | macOS/iOS 共享 Swift 包：模型、归并、Store、传输、UI、单测 |
| `apple/PigeonApp/` | 多平台 Xcode 工程、entitlements、APNs bridge |
| `docs/` | 现状、用户手册、模板、架构历史与各波次脱敏回执 |

## 快速启动与双端配对

前置：Go 1.27+、Xcode 27+；iPhone 真机需要本地签名（见
[docs/templates/tailscale-serve-and-signing.md](docs/templates/tailscale-serve-and-signing.md)）。
仓库默认 `PRODUCT_BUNDLE_IDENTIFIER = com.example.pigeon.app`，真实签名值只放在**未入库**的
`apple/Config/LocalSigning.xcconfig`。

### 1. 启动 Hub

```sh
go build -o ./pigeond ./cmd/pigeond
./pigeond serve --data-dir ~/.pigeon --http-addr 127.0.0.1:8787
```

- 不传 `--http-addr` 时，HTTP/WS 完全关闭；`--http-addr` 只允许回环或私网单播地址。
- 可选额度源：`--agy-proxy <AGY_PROXY_URL>`（只向 `agy usage --json` 子进程注入代理）、
  `--codex-sessions-dir ~/.codex/sessions`（Codex rollout 只读扫描根目录）。
- 可选 APNs：`--apns-key-file ~/.pigeon/apns-auth.p8 --apns-key-id <APNS_KEY_ID>
  --apns-team-id <YOUR_TEAM_ID> --apns-topic <YOUR_BUNDLE_ID> [--apns-env sandbox|production]
  [--apns-proxy <APNS_PROXY_URL>]`。`--apns-key-file` 为空时静默关闭；`.p8` 永远放仓库外。
- 本机管理与只读核对：

```sh
./pigeond admin devices --socket ~/.pigeon/pigeond.sock
```

### 2. 让手机安全接入

```sh
tailscale serve --bg http://127.0.0.1:8787    # 只在 tailnet 内；不要用 tailscale funnel
tailscale serve status
```

把其中形如 `https://<host>.<tailnet>.ts.net` 的地址填进 App「配对与连接」页的「服务端地址」。
从另一台 tailnet 设备不带令牌访问 `/v0/snapshot` 应得到 401。

### 3. 一次性配对

```sh
./pigeond admin pair --socket ~/.pigeon/pigeond.sock \
  --ttl-seconds 180 --name '<设备名>' --platform ios
```

把 stdout 只出现一次的配对码填回 App；Mac 用 `--platform macos` 再签一次。配对码默认 180 秒
有效且只存 SHA-256；设备 Bearer Token 只进系统 Keychain（`ThisDeviceOnly`）。其他只读管理：

```sh
./pigeond admin devices --socket ~/.pigeon/pigeond.sock
./pigeond admin revoke-device --socket ~/.pigeon/pigeond.sock --device-id <device-id>
```

### 4. 接入 Harness（上行 MCP）

先建一个群（App 或 `pigeond admin create-mission`），再为该群建 run、签发短时
Capability Token 并把它设为 Harness 的 `PIGEON_TOKEN`：

```sh
./pigeond admin create-run --socket ~/.pigeon/pigeond.sock --mission-id <mission-id>
./pigeond admin attach-observe --socket ~/.pigeon/pigeond.sock \
  --mission-id <mission-id> --run-id <run-id> --slot <role-slot>
```

`pigeond mcp --socket ~/.pigeon/pigeond.sock` 的完整 DSF / Codex / Antigravity 配置模板见
[docs/templates/mcp-wiring.md](docs/templates/mcp-wiring.md)。当前 4 个 MCP 工具只做上行
观察与审批；“派活并自动唤起 Harness”的下行链路尚未落地。

## 已落地功能矩阵

| 能力 | 当前状态 |
|---|---|
| Mission 群聊、活账本、Run / Session / Gate、事件游标 | ✅ Wave 1 内核；SQLite schema v3 |
| 4 个 MCP 工具：`report` / `ask_human` / `gate_wait` / `handoff` | ✅ 无状态 stdio 代理经私有 UDS |
| HTTP/WS 双端同步、设备配对与撤销、一次性配对码 | ✅ 10 条 `/v0/*` 路由，默认 HTTP 关闭 |
| 群聊审批卡、群内发消息、只读产物预览 | ✅ 双端，乐观 revision + `msg_id` 幂等 |
| 全局急停与显式恢复 | ✅ 持久化 `stopped` / `epoch`；旧审批、租约、令牌不复活 |
| 原生额度 | ✅ Antigravity `agy usage --json`、Codex 本地 rollout；DSF / MiniMax 诚实 `unconfigured` |
| 动态角色管理 | ✅ schema v3 `role_profiles`、首次启用的 4 个默认角色、双端热同步、额度热刷新 |
| 群归档 / 解散删除 | ✅ 归档只读留史；删除清 Pigeon 数据与独占产物，不动代码仓库或原始会话 |
| APNs 锁屏脱敏推送 + 点击直达 | ✅ Wave 3b；四类中性摘要，`POST /v0/devices/apns` 只改自己设备 |
| 弹性偏置气泡、人类友好文案、表单 `label + prompt:` | ✅ 阶段 A + 本轮收口；新建群不再显示高级设置/协作模板 |
| 下行执行 Adapter、四家遥测/压缩读取、自动换血 | ⏳ Wave 4（见 current-state） |

## 验收基线

在仓库根目录执行（本轮实测均 exit 0；详情与回执见
[docs/evidence/wave3b/HANDOFF_REPORT.md](docs/evidence/wave3b/HANDOFF_REPORT.md)）：

```sh
go vet ./...
go test -race -count=1 ./...
(cd apple/Packages/PigeonKit && swift test)
xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp \
  -destination 'platform=macOS' CODE_SIGNING_ALLOWED=NO build
xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp \
  -destination 'generic/platform=iOS Simulator' CODE_SIGNING_ALLOWED=NO build
```

本轮基线：Go 93 个顶层测试（9 个测试包）通过，Swift 61 个测试 0 failures，macOS 与
iOS Simulator 两个无签名 build 均 `BUILD SUCCEEDED`；本地签名构建与 Mac/iPhone 重装见回执。

真机签名构建另需未入库的本地覆盖配置并带 `-allowProvisioningUpdates`；步骤见签名模板。
新增/修改文档必须满足脱敏红线：不出现本机用户名绝对路径、真实姓名、邮箱/账号、Team ID、
APNs Key ID、私人 Bundle ID、具体金额或设备机型代码。

更多入口：[用户实战手册](docs/user-guide.md) · [当前系统权威现状](docs/current-state.md) ·
[MCP 接入模板](docs/templates/mcp-wiring.md) · [Tailscale 与签名模板](docs/templates/tailscale-serve-and-signing.md)
· [架构定稿历史基线](docs/architecture-baseline-v1.md)。历史基线中早于本轮的 DSF 压缩/命令集
描述已过时，冲突时以 `docs/current-state.md` 为准。
