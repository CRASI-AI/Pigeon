# Pigeon

<p align="center">
  <strong>Local-first multi-agent engineering console for macOS, iPadOS, and iOS.</strong><br>
  <strong>运行在个人 Mac 上的多引擎 AI 研发指挥台，原生覆盖 Mac / iPad / iPhone。</strong>
</p>

<p align="center">
  <a href="#english">English</a> ·
  <a href="#简体中文">简体中文</a> ·
  <a href="LICENSE">License: AGPL-3.0</a>
</p>

---

## English

Pigeon organizes collaborative work between you and multiple AI coding harnesses into **missions**. A single local Go daemon (`pigeond`) owns all state on your Mac, while native SwiftUI clients on macOS, iPadOS, and iOS stay in sync over your private Tailscale network.

### Features

- **Single Local Source of Truth** — One `pigeond` binary backed by local SQLite (WAL, schema v6) and a private Unix-domain socket. No cloud backend required.
- **Native Apple Clients** — Shared `PigeonKit` SwiftUI package for macOS 14+ and iOS/iPadOS 17+ with zero third-party Swift dependencies, windowed message rendering, collapsible long reports, and dark mode.
- **Multi-Engine Orchestration** — Unified dispatch, workspace write leases, MCP reporting, read-only quota/telemetry, and zero-mutation read-only WAL external session observation across four coding harnesses.
- **Human-in-the-Loop Safety** — Explicit approval cards with workspace-scope pinning for elevated actions and handoffs; fail-closed global emergency stop (`Stop` / `Rearm`) and per-pairing client isolation.
- **Private by Default** — HTTP/WebSocket is disabled unless explicitly bound to loopback or a private unicast IP (rejects `0.0.0.0` / `::`). Built for **Tailscale Serve** (tailnet-only, never Funnel), one-time pairing codes, Keychain-stored Bearer tokens, and redacted APNs push.

### Supported Engines

| Engine | CLI | Execution & MCP | Quota & Telemetry | External Session Sync |
| --- | --- | :---: | :---: | :---: |
| **Antigravity** | `agy` | ✓ | ✓ | ✓ |
| **Codex** | `codex` | ✓ | ✓ | ✓ |
| **DSF (DeepSeek Harness)** | `dsh` | ✓ | ✓ | ✓ |
| **MiniMax Code** | `mcode` | ✓ | ✓ | ✓ |

### Architecture

```text
Harnesses (agy / codex / dsh / mcode)
  ├─ Upstream MCP (4 tools) ──► pigeond mcp ── UDS ──┐
  ├─ Downstream execution ────► adapter.Manager ─────┤
  └─ Read-only observe/quota ─► observer / rosqlite ─┤
                                                     ▼
Mac / iPad / iPhone ◄── HTTPS/WSS (Tailscale Serve) ──► pigeond serve
SwiftUI + PigeonKit      Device Bearer Token            ├─ SQLite WAL (~/.pigeon, schema v6)
                                                        ├─ Private UDS (pigeond admin)
                                                        └─ Optional APNs (redacted summaries)
```

### Quick Start

Prerequisites: **Go 1.27+** and **Xcode 27+** (for Apple clients; keep personal signing values strictly in the untracked `apple/Config/LocalSigning.xcconfig`).

```sh
# 1. Build and start the local hub (loopback only, for Tailscale Serve)
go build -o ./pigeond ./cmd/pigeond
./pigeond serve --data-dir ~/.pigeon --http-addr 127.0.0.1:8787

# 2. Issue a one-time pairing code for Mac / iPad / iPhone
./scripts/pigeon-pair.sh

# 3. Verify Go & Swift test suites
go test -race -count=1 ./...
(cd apple/Packages/PigeonKit && swift test)
```

### Documentation

- [System Architecture & Current State](docs/current-state.md) — Authoritative spec for routes, commands, schema v6, and security boundaries.
- [User Guide](docs/user-guide.md) — Daily workflows, role defaults, and session binding.
- [Tailscale Serve & Apple Signing Guide](docs/templates/tailscale-serve-and-signing.md) — Private remote access, LaunchAgent, and local device signing.

### License, Commercial Licensing & Trademarks

- **Open Source License**: Pigeon is licensed under the **GNU Affero General Public License v3.0 (AGPL-3.0)**. See [LICENSE](LICENSE) for the full official text.
- **Commercial Dual Licensing**: If you wish to use, embed, or distribute Pigeon (or offer modified versions as a network service) without complying with the copyleft obligations of AGPL-3.0, a separate commercial license is available. Please open an issue or reach out via this GitHub repository for commercial licensing inquiries.
- **Trademarks**: This license does not grant rights to use the **Pigeon** name, logos, or brand assets except as required for reasonable and customary attribution.
- **Contributions**: By submitting a pull request or contribution to this repository, you agree that your contribution may be licensed under both AGPL-3.0 and any commercial license offered by the project maintainers.

---

## 简体中文

Pigeon（信鸽）将你与多套 AI 编程引擎的协作收敛进一个个**议题（Mission）**。单进程本地 Go 守护程序（`pigeond`）在你的 Mac 上持有全部权威状态，Mac / iPad / iPhone 原生 SwiftUI 客户端通过私有 Tailscale 网络保持实时同步。

### 核心特性

- **本地单一真源**：单二进制 `pigeond` 配合本地 SQLite（WAL，schema v6）与私有 Unix Domain Socket，无需任何云端后端。
- **Apple 三端原生**：共享零第三方 Swift 依赖的 `PigeonKit`，覆盖 macOS 14+ 与 iOS/iPadOS 17+，支持窗口化时间线、长报告自动折叠预览与浅色/暗黑外观。
- **四家引擎统一编排**：统一任务派发、工作区写租约、MCP 汇报、只读额度与上下文遥测，以及基于零污染只读 WAL 叠加 VFS 的外部会话实时同步。
- **人在回路与安全兜底**：提权与跨角色转派须经审批卡确认并锁定工作区范围摘要；支持 `fail-closed` 全局急停/恢复与客户端跨服配对代际隔离。
- **默认私网与隐私优先**：HTTP/WS 默认关闭，仅允许回环或私网单播地址（拒绝 `0.0.0.0` / `::`）；面向 **Tailscale Serve**（仅 tailnet，禁止 Funnel）、一次性配对码、Keychain Bearer 凭据与脱敏 APNs 锁屏推送设计。

### 支持引擎

| 引擎 | CLI | 派发执行 & MCP | 额度 & 上下文遥测 | 外部会话只读同步 |
| --- | --- | :---: | :---: | :---: |
| **Antigravity** | `agy` | ✓ | ✓ | ✓ |
| **Codex** | `codex` | ✓ | ✓ | ✓ |
| **DSF (DeepSeek Harness)** | `dsh` | ✓ | ✓ | ✓ |
| **MiniMax Code** | `mcode` | ✓ | ✓ | ✓ |

### 快速开始

前置环境：**Go 1.27+**、**Xcode 27+**（真机签名参数请仅写入**未入库**的 `apple/Config/LocalSigning.xcconfig`）。

```sh
# 1. 构建并启动本地 Hub（仅监听回环，供本机 Tailscale Serve 反代）
go build -o ./pigeond ./cmd/pigeond
./pigeond serve --data-dir ~/.pigeon --http-addr 127.0.0.1:8787

# 2. 为 Mac / iPad / iPhone 签发一次性配对码
./scripts/pigeon-pair.sh

# 3. 运行双端全量测试
go test -race -count=1 ./...
(cd apple/Packages/PigeonKit && swift test)
```

### 权威文档

- [系统权威现状（docs/current-state.md）](docs/current-state.md) — 路由、命令集、schema v6、安全边界与测试基线的单一权威入口。
- [日常使用手册（docs/user-guide.md）](docs/user-guide.md) — 议题协作、角色默认配置与外部会话挂载指南。
- [Tailscale Serve 与本地签名配置](docs/templates/tailscale-serve-and-signing.md) — 私网远程访问、LaunchAgent 常驻与真机签名说明。

### 开源协议、商业授权与商标声明

- **开源协议**：本项目采用 **GNU Affero General Public License v3.0（AGPL-3.0）** 开源，完整官方条款见 [LICENSE](LICENSE)。
- **商业双协议授权**：如需在闭源产品、内部商用分发或网络服务中免除 AGPL-3.0 传染性义务，可获取单独的商业授权；请通过本 GitHub 仓库联系项目维护者。
- **商标保留**：除合理的署名与出处说明外，开源协议不授予使用 **Pigeon** 名称、图标或相关品牌标识的商标权利。
- **贡献者双授权说明**：向本仓库提交 Pull Request 或代码贡献，即表示你同意将该贡献同时按 AGPL-3.0 开源协议及项目维护者提供的商业授权协议进行许可。
