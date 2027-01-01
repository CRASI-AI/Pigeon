<div align="center">

<p>
  <img src="apple/Artwork/Pigeon-Lookout-1024.png" width="76" height="76" alt="Pigeon App Icon" />
</p>

<h1>Pigeon</h1>

<p>
  <a href="https://github.com/CRASI-AI/Pigeon/stargazers"><img src="https://img.shields.io/github/stars/CRASI-AI/Pigeon?style=flat-square&color=3b82f6" alt="GitHub Stars" /></a>
  <a href="https://github.com/CRASI-AI/Pigeon/tags"><img src="https://img.shields.io/github/v/tag/CRASI-AI/Pigeon?label=release&style=flat-square&color=10b981" alt="Latest Tag" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-f59e0b?style=flat-square" alt="License AGPL-3.0" /></a>
  <img src="https://img.shields.io/badge/platform-macOS%2014%2B%20%7C%20iPadOS%2017%2B%20%7C%20iOS%2017%2B-2563eb?style=flat-square" alt="Platforms" />
  <img src="https://img.shields.io/badge/SwiftUI-Zero%20Third--Party%20Deps-0ea5e9?style=flat-square" alt="SwiftUI Zero Dependencies" />
</p>

<p>
  <strong>English</strong> ·
  <a href="docs/i18n/README.zh-CN.md">简体中文</a>
</p>

---

<h2>Your local AI engineering team, in one native room.</h2>

<p>
  <strong>Open source &amp; local-first.</strong> Bring your own Antigravity, Codex, DSF, or MiniMax Code.<br />
  Dispatch work, review diffs, approve escalations, and sync live sessions from Mac, iPad, or iPhone over your private Tailscale network — no cloud backend, zero Swift third-party dependencies.
</p>

</div>

---

## Why Pigeon

- **Single Local Source of Truth** — One local Go binary (`pigeond`) backed by SQLite (WAL, schema v6) and a private Unix-domain socket. All state stays on your Mac.
- **Native Apple Experience** — One shared `PigeonKit` SwiftUI package across macOS, iPadOS, and iOS with zero third-party Swift dependencies, windowed timelines, collapsible long reports, and system/light/dark appearance.
- **Four Coding Harnesses, One Mission Room** — Unified dispatch, workspace write leases, MCP reporting, read-only quota/telemetry, and zero-mutation read-only WAL external session observation.
- **Human-in-the-Loop Safety** — Explicit approval cards pinned to exact workspace scope digests for elevated runs and cross-role handoffs; fail-closed global emergency stop (`Stop` / `Rearm`) and per-pairing client isolation.
- **Private by Default** — HTTP/WebSocket stays off unless explicitly bound to loopback or a private unicast IP (rejects `0.0.0.0` / `::`). Designed for **Tailscale Serve** (tailnet-only, never Funnel), one-time pairing codes, Keychain Bearer tokens, and redacted APNs summaries.

---

## Supported Engines

| Engine | CLI | Dispatch &amp; MCP | Quota &amp; Telemetry | Read-Only External Sync |
| --- | --- | :---: | :---: | :---: |
| **Antigravity** | `agy` | ✓ | ✓ | ✓ |
| **Codex** | `codex` | ✓ | ✓ | ✓ |
| **DSF (DeepSeek Harness)** | `dsh` | ✓ | ✓ | ✓ |
| **MiniMax Code** | `mcode` | ✓ | ✓ | ✓ |

---

## Architecture

```text
Harnesses (agy / codex / dsh / mcode)
  ├─ Upstream MCP (4 tools) ──► pigeond mcp ── Private UDS ──┐
  ├─ Downstream execution ────► adapter.Manager ─────────────┤
  └─ Read-only observe/quota ─► observer / rosqlite WAL VFS ─┤
                                                             ▼
Mac / iPad / iPhone ◄── HTTPS/WSS (Tailscale Serve) ──► pigeond serve
SwiftUI + PigeonKit      Device Bearer Token            ├─ SQLite WAL (~/.pigeon, schema v6)
                                                        ├─ Private UDS (pigeond admin)
                                                        └─ Optional APNs (redacted summaries)
```

---

## Quick Start

**Prerequisites**: Go 1.27+ and Xcode 27+ (keep local Apple signing values strictly inside the untracked `apple/Config/LocalSigning.xcconfig`).

```sh
# 1. Build and start the local hub (loopback only, behind Tailscale Serve)
go build -o ./pigeond ./cmd/pigeond
./pigeond serve --data-dir ~/.pigeon --http-addr 127.0.0.1:8787

# 2. Issue a one-time pairing code for Mac / iPad / iPhone
./scripts/pigeon-pair.sh

# 3. Run full Go & Swift verification suites
go test -race -count=1 ./...
(cd apple/Packages/PigeonKit && swift test)
```

---

## Documentation

- [System Architecture &amp; Current State](docs/current-state.md) — Authoritative specification of routes, commands, schema v6, and security boundaries.
- [User Guide](docs/user-guide.md) — Daily workflows, role defaults, and session binding.
- [Tailscale Serve &amp; Apple Signing Guide](docs/templates/tailscale-serve-and-signing.md) — Private remote access, LaunchAgent setup, and device signing.

---

## License, Commercial Licensing &amp; Trademarks

- **Open Source License**: Licensed under the **GNU Affero General Public License v3.0 (AGPL-3.0)**. See [LICENSE](LICENSE) for the full official text.
- **Commercial Dual Licensing**: Need to embed, distribute, or operate modified versions as a network service without AGPL-3.0 copyleft obligations? Contact the maintainers via this GitHub repository for commercial licensing.
- **Trademarks**: Except for reasonable and customary attribution, this license grants no rights to use the **Pigeon** name, icon, or brand assets.
- **Contributions**: Submitting a pull request or contribution grants the project maintainers rights to license your contribution under both AGPL-3.0 and any commercial license offered for Pigeon.
