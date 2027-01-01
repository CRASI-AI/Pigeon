<div align="center">

<p>
  <img src="../../apple/Artwork/Pigeon-Lookout-1024.png" width="76" height="76" alt="Pigeon 应用图标" />
</p>

<h1>Pigeon（信鸽）</h1>

<p>
  <a href="https://github.com/CRASI-AI/Pigeon/stargazers"><img src="https://img.shields.io/github/stars/CRASI-AI/Pigeon?style=flat-square&color=3b82f6" alt="GitHub Stars" /></a>
  <a href="https://github.com/CRASI-AI/Pigeon/tags"><img src="https://img.shields.io/github/v/tag/CRASI-AI/Pigeon?label=release&style=flat-square&color=10b981" alt="最新版本" /></a>
  <a href="../../LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-f59e0b?style=flat-square" alt="AGPL-3.0 协议" /></a>
  <img src="https://img.shields.io/badge/platform-macOS%2014%2B%20%7C%20iPadOS%2017%2B%20%7C%20iOS%2017%2B-2563eb?style=flat-square" alt="支持平台" />
  <img src="https://img.shields.io/badge/SwiftUI-Zero%20Third--Party%20Deps-0ea5e9?style=flat-square" alt="零第三方 Swift 依赖" />
</p>

<p>
  <a href="../../README.md">English</a> ·
  <strong>简体中文</strong>
</p>

---

<h2>把你的本地多引擎 AI 研发团队，收进一个原生指挥台。</h2>

<p>
  <strong>开源 · 本地优先。</strong>自带 Antigravity、Codex、DSF 或 MiniMax Code。<br />
  在 Mac、iPad、iPhone 上通过私有 Tailscale 网络随时派发任务、拍板审批并实时同步外部会话——无需云端后端，零 Swift 第三方依赖。
</p>

</div>

---

## 核心特性

- **本地单一真源**：单二进制 Go 守护进程（`pigeond`）配合本地 SQLite（WAL，schema v6）与私有 Unix Domain Socket，全部数据只留在你自己的 Mac 上。
- **Apple 三端原生体验**：Mac / iPad / iPhone 共享零第三方依赖的 SwiftUI `PigeonKit`，支持窗口化时间线、长报告自动折叠预览与浅色/暗黑外观。
- **四家引擎统一编排**：统一任务派发、工作区写租约、MCP 汇报、只读额度与上下文遥测，以及基于零污染只读 WAL 叠加 VFS 的外部会话实时同步。
- **人在回路与安全兜底**：提权与跨角色转派须经审批卡确认并锁定工作区范围摘要；支持 `fail-closed` 全局急停/恢复与客户端跨服配对代际隔离。
- **默认私网与隐私优先**：HTTP/WS 默认关闭，仅允许回环或私网单播地址（拒绝 `0.0.0.0` / `::`）；面向 **Tailscale Serve**（仅 tailnet，禁止 Funnel）、一次性配对码、Keychain Bearer 凭据与脱敏 APNs 锁屏推送设计。

---

## 支持引擎

| 引擎 | CLI | 派发执行 &amp; MCP | 额度 &amp; 上下文遥测 | 外部会话只读同步 |
| --- | --- | :---: | :---: | :---: |
| **Antigravity** | `agy` | ✓ | ✓ | ✓ |
| **Codex** | `codex` | ✓ | ✓ | ✓ |
| **DSF (DeepSeek Harness)** | `dsh` | ✓ | ✓ | ✓ |
| **MiniMax Code** | `mcode` | ✓ | ✓ | ✓ |

---

## 架构总览

```text
四家引擎（agy / codex / dsh / mcode）
  ├─ 上行 MCP（4 工具）───► pigeond mcp ── 私有 UDS ──────────┐
  ├─ 下行统一执行 ────────► adapter.Manager ──────────────────┤
  └─ 只读观察与额度遥测 ──► observer / rosqlite 只读 WAL VFS ─┤
                                                              ▼
Mac / iPad / iPhone ◄── HTTPS/WSS（Tailscale Serve）──► pigeond serve
SwiftUI + PigeonKit      设备 Bearer Token               ├─ SQLite WAL（~/.pigeon，schema v6）
                                                         ├─ 私有 UDS（pigeond admin）
                                                         └─ 可选 APNs（脱敏摘要推送）
```

---

## 快速开始

**前置环境**：Go 1.27+、Xcode 27+（真机签名参数请仅写入**未入库**的 `apple/Config/LocalSigning.xcconfig`）。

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

---

## 权威文档

- [系统权威现状（docs/current-state.md）](../current-state.md) — 路由、命令集、schema v6、安全边界与测试基线的单一权威入口。
- [日常使用手册（docs/user-guide.md）](../user-guide.md) — 议题协作、角色默认配置与外部会话挂载指南。
- [Tailscale Serve 与本地签名配置](../templates/tailscale-serve-and-signing.md) — 私网远程访问、LaunchAgent 常驻与真机签名说明。

---

## 开源协议、商业授权与商标声明

- **开源协议**：本项目采用 **GNU Affero General Public License v3.0（AGPL-3.0）** 开源，完整官方条款见 [LICENSE](../../LICENSE)。
- **商业双协议授权**：如需在闭源产品、内部商用分发或网络服务中免除 AGPL-3.0 传染性义务，可获取单独的商业授权；请通过本 GitHub 仓库联系项目维护者。
- **商标保留**：除合理的署名与出处说明外，开源协议不授予使用 **Pigeon** 名称、图标或相关品牌标识的商标权利。
- **贡献者双授权说明**：向本仓库提交 Pull Request 或代码贡献，即表示你同意将该贡献同时按 AGPL-3.0 开源协议及项目维护者提供的商业授权协议进行许可。
