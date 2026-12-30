# Pigeon（信鸽）

> 个人 Mac 上的议题式 AI 研发指挥台，Mac + iPad + iPhone 原生三端。
> 当前口径：**2026-12-30** · 分支 `develop` · SQLite **schema v5** · **Wave 5k**
> （含 Wave 4a/4b 与 Wave 5a–5k 收口）。
> 权威字段、路由与边界见 [docs/current-state.md](docs/current-state.md)；日常用法见
> [docs/user-guide.md](docs/user-guide.md)。

## 2 分钟看懂 Pigeon

Pigeon 把「你 + 四家 AI 研发引擎」的协作收进一个一个议题：每个大主题一个议题，角色通过
MCP 汇报进度、提交只读产物、发起需要你拍板的门禁；你也可以直接在议题里 `@角色` 派发、
选模型与推理强度、发图片，并在 Mac 或 iPhone 上看到同一份事实。

- **唯一真源**：`pigeond serve` 是单进程 Hub，状态全部在私有目录的 SQLite WAL 里；
  议题、角色、会话、审批、账本、事件、工作区绑定、额度与遥测缓存共用一条事件流。
- **三端原生客户端**：同一个 SwiftUI `PigeonKit` 包服务 macOS 14+ 与 iOS 17+（iPad / iPhone），共享
  模型、归并器、传输层和 UI；客户端不做本地审批裁决，也没有第三方 Swift 依赖。
- **四家引擎统一接入**：Antigravity（`agy`）、Codex、DeepSeek Harness（`dsh`/`dsf`）、
  MiniMax Code（`mcode`/`m4`）都可做上行 MCP、下行执行、只读遥测、项目/会话发现与额度读取。
- **外部会话只读同步**：把桌面或外部已有会话关联到某个角色后，议题内可实时看到其进展，
  并翻看多轮历史记录；观察链路只读，不改写原始会话。
- **工作区文档/代码预览**：议题 Markdown 回复里的 `file://` 文档/代码链接可直接点开，
  Markdown 富文本渲染、代码带行号/轻量语法着色/行号锚点高亮，纯文本可读可复制。
- **默认不暴露公网**：`--http-addr` 缺省关闭，只接受回环或显式私网单播地址（含 Tailscale）；
  除一次性配对完成外，所有 `/v0/*` 都要设备 Bearer Token。Tailscale Serve 只给 tailnet，
  **不要启用 funnel**。
- **锁屏只推脱敏摘要**：APNs 只发送 4 类中性事件，内容只有固定标题 + 截断后的任务名，
  点击通知按 `mission_id` 直达议题。

## 一图看懂架构

```text
 四家 Harness CLI / 本地会话存储
   ├─ 上行 MCP（4 工具）──► pigeond mcp ──私有 UDS──┐
   ├─ 下行执行 ───────────► internal/adapter Manager ─┤
   └─ 只读发现/遥测/历史 ─► discovery / telemetry / observer ─┤
                                                             ▼
 Mac / iPad / iPhone  ◄── HTTPS/WSS（Tailscale Serve，仅 tailnet）──►  pigeond serve
 SwiftUI + PigeonKit       设备 Bearer Token（Keychain）        ├─ SQLite WAL（schema v5）
                                                               ├─ core：议题 / 门禁 / 账本 / 租约 / 事件 / 文件预览
 pigeond admin / 本机 CLI ── 本机 UDS ──────────────────────────┤
                                                               ├─ 四家额度只读缓存 + 遥测缓存
                                                               └─ 中性 APNs 摘要（可选）
```

完整拓扑与端口边界：HTTP 只为 `127.0.0.1:8787` 供本机 Tailscale Serve 反代，不监听
`0.0.0.0` / `::`。UDS 是本机管理面；HTTP/WS 是双端同步面；下行执行与只读观察都在本机
运行，远程客户端不直接读宿主机任意路径。

## Wave 4a/4b + Wave 5a–5k 能力一览

| 能力 | 当前状态 |
|---|---|
| 四家只读遥测与上下文健康 | ✅ 读取四家显式压缩事件、token 用量与上下文窗口；议题内按当前会话展示健康度/压缩次数，不猜、不阻塞控制面 |
| 四家全局额度 | ✅ Antigravity 原生用量、Codex 本地额度、**MiniMax 5 小时 + 每周双窗口**、**DeepSeek 官方账户余额与币种**；只读缓存，缺少本地凭据时诚实显示「暂未接入」 |
| 四家统一执行器 | ✅ 统一 `DispatchJob` 与进程组隔离；`readonly` / `workspace` 写租约 / `elevated_once` 单次提权审批；支持续接/新会话 |
| 跨角色派发审批 | ✅ 回复、MCP `handoff` 或代码块「转派给…」会生成审批卡；人工批准后才真正派发，杜绝自动越权 |
| 四家项目/工作区发现 | ✅ 只读扫描四家本地项目与会话，合并后按工作区选择；Mac 可选择本机文件夹，iPhone 可手输 Mac 上的绝对路径 |
| 外部已绑定会话实时同步 | ✅ `bind_session` / `unbind_session` 挂载或卸载已有会话；后台观察器同步进展；可立即「同步各角色最新进展」 |
| 多轮历史 | ✅ 按角色读取已绑定原生会话的最近多轮消息（每轮 16 KB 上限、最多 100 条窗口），议题与会话历史页均可查看 |
| Markdown 嵌套渲染 | ✅ 标题、引用、嵌套列表、表格、代码块；`markdown` 围栏代码块可富文本/原文切换；表格与代码块可复制 |
| 代码块转派 | ✅ 助手回复与富文本 Markdown 预览里的代码块「复制 / 转派给…」；转派只填入输入栏，不自动发送 |
| 工作区 Markdown/代码预览 | ✅ 点击 `file://` 链接或 `#L123` 行号锚点打开只读预览；Markdown 渲染/原文切换、代码行号与行号区间高亮、文本行号与复制、128 KB 截断提示 |
| 图片输入 | ✅ 双端相册/文件/剪贴板/拖拽发图，单条最多 4 张；服务端校验图片类型与 10 MiB 上限，并随派发传给执行器 |
| 模型与推理选择 | ✅ `GET /v0/engines/catalog` 只读汇总四家本地模型目录；输入栏按角色显示模型与推理强度胶囊，随派发命令下发；议题内按 `(missionID, slot)` 记住最近选择 |
| 角色默认执行配置 | ✅ 角色管理统一展示四家引擎，可配置每个角色的系统默认模型、默认推理层级与默认授权档位；SQLite schema v5 向前无损迁移并随快照/事件全端同步；议题未单独设置时自动沿用角色默认值 |
| Mac 本机配对工具 | ✅ Mac 客户端「设置」→「设备配对管理（本机）」内置「添加其他设备 / 已配对设备」（仅本机私有 UDS；明文码只在内存/剪贴板，过期或离开页面清空）；终端 `scripts/pigeon-pair.sh` 支持一键签发、`--list` 与 `--revoke` |
| 全端外观与暗黑模式 | ✅ Mac / iPad / iPhone 在「设置」页切换「跟随系统 / 浅色 / 暗黑」，立即全局生效并持久化在本机 |
| 三端导航 | ✅ iPhone 三个底部 Tab（议题 / 额度 / 设置）；iPad 常规宽度与 Mac 共用双栏侧边栏（按项目分组的活跃议题、已归档折叠组、全局额度 / 工作区 / 角色管理 / 设置）；iPhone「设置」提供工作台配置入口，未配对或 401 失效时回到「连接与配对」页；全端统一使用「议题」文案 |
| 议题与审批 | ✅ 议题归档/删除、角色管理（含系统默认执行配置）、全局急停与显式恢复、只读产物预览、APNs 脱敏推送 |
| 常驻与远程 | ✅ LaunchAgent 常驻 + Tailscale Serve（仅 tailnet）+ 5G 手机远程使用；Mac 防休眠是远程可用性关键 |
| 优雅热更与启动恢复 | ✅ 本机私有 UDS `pigeond admin reload` 停止接收新派发、排空在途任务后干净退出（`control_state.stopped` 保持 0），由 LaunchAgent `KeepAlive=true` 拉起新二进制；启动恢复把遗留 `running` 会话复位为 `idle`，并为断尾 `report.progress` 补写收尾 `report.done` |

## 仓库结构

| 路径 | 职责 |
|---|---|
| `cmd/pigeond/` | 单一 Go 二进制入口：`serve`（Hub）、`mcp`（stdio 代理）、`admin`（本机 UDS 管理） |
| `internal/core/` | 领域内核：议题 / 角色 / 会话 / 门禁 / 账本 / 租约 / 事件 / 工作区绑定 / 只读文件预览 |
| `internal/store/` | SQLite schema v5、增量迁移、短事务 DAO |
| `internal/protocol/` | 冻结的 v0.1 JSON 信封、同步快照、事件、错误码与能力模型 |
| `internal/api/` | 默认关闭的 HTTP/WS 双端同步面、设备鉴权、配对与只读查询 |
| `internal/mcp/` | 无状态 4 工具 stdio MCP 代理（不碰 SQLite、不监听网络） |
| `internal/uds/` | 私有 UDS 服务端、实例锁与运行标记；`uds/client` 是管理/MCP 的轻量客户端 |
| `internal/adapter/` | 四家统一执行器、进程组清理、写租约、模型目录与跨角色派发桥接 |
| `internal/discovery/` | 四家项目与会话只读发现 |
| `internal/observer/` | 外部已绑定会话观察、进展同步与多轮历史读取 |
| `internal/telemetry/` | 四家本地显式压缩/上下文遥测只读聚合 |
| `internal/quota/` | 四家只读额度 Provider 与后台缓存 |
| `internal/apns/` | stdlib-only APNs 脱敏推送（ES256 JWT、队列、无效 token 清理） |
| `internal/archguard/` | 架构边界、依赖面、脱敏红线的机械守卫测试 |
| `apple/Packages/PigeonKit/` | macOS/iOS 共享 Swift 包：模型、归并、Store、传输、Storage、UI、单测 |
| `apple/PigeonApp/` | 多平台 Xcode 工程、entitlements、APNs bridge |
| `scripts/pigeon-pair.sh` | 本机 `pigeon-pair` 入口：签发一次性配对码、列出/撤销设备；只走本机 `pigeond admin` 与私有 UDS |
| `docs/` | 现状、用户手册、模板、架构历史与各波次脱敏回执 |

## 快速启动、常驻与远程

前置：Go 1.27+、Xcode 27+；iPhone 真机需要本地签名（见
[docs/templates/tailscale-serve-and-signing.md](docs/templates/tailscale-serve-and-signing.md)）。
仓库默认 `PRODUCT_BUNDLE_IDENTIFIER = com.example.pigeon.app`，真实签名值只放在**未入库**的
`apple/Config/LocalSigning.xcconfig`。

### 1. 构建并启动 Hub

```sh
go build -o ./pigeond ./cmd/pigeond
./pigeond serve --data-dir ~/.pigeon --http-addr 127.0.0.1:8787
```

- 不传 `--http-addr` 时，HTTP/WS 完全关闭；`--http-addr` 只允许回环或私网单播地址。
- 可选只读数据源参数：`--agy-proxy <URL>`、`--codex-sessions-dir <DIR>`、
  `--agy-brain-dir <DIR>`、`--dsh-sessions-dir <DIR>`、`--mcode-sessions-dir <DIR>`、
  `--mcode-config-file <FILE>`。
- 可选执行器参数：`--codex-bin`、`--agy-bin`、`--dsh-bin`、`--mcode-bin`。
- 可选 APNs：`--apns-key-file`、`--apns-key-id`、`--apns-team-id`、`--apns-topic`、
  `--apns-env sandbox|production`、`--apns-proxy`。`--apns-key-file` 为空时静默关闭；
  `.p8` 永远放仓库外，Key ID / Team ID / Bundle ID 不入库。
- 本机管理与只读核对：`pigeond admin devices --socket ~/.pigeon/pigeond.sock`。

### 2. LaunchAgent 常驻

把编译好的 `pigeond` 覆盖到私有目录（例如 `~/.pigeon/bin/pigeond`），在
`~/Library/LaunchAgents/<your.launchd.label>.plist` 配置：

- `ProgramArguments`：`pigeond serve --data-dir ~/.pigeon --http-addr 127.0.0.1:8787`
  以及你实际使用的只读/执行/APNs 可选参数；
- `RunAtLoad` 与 `KeepAlive` 均设为 `true`；
- `EnvironmentVariables` 按需提供 `PATH` 与回环 `NO_PROXY`；
- 标准输出/错误指向私有日志；plist 仅在**本机**保存，权限收紧，不入库。

```sh
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/<your.launchd.label>.plist
launchctl kickstart -k gui/$(id -u)/<your.launchd.label>
launchctl print gui/$(id -u)/<your.launchd.label>
```

升级二进制时先原子替换文件，再通过本机私有 UDS 请求排空重启，让 LaunchAgent 拉起新进程：

```sh
go build -o ~/.pigeon/bin/pigeond.new ./cmd/pigeond
mv ~/.pigeon/bin/pigeond.new ~/.pigeon/bin/pigeond
~/.pigeon/bin/pigeond admin reload --socket ~/.pigeon/pigeond.sock
```

`reload` 会返回包含 `scheduled`、`already_scheduled` 与 `active_runs` 的 JSON；有在途执行时
先等待其结束，期间新派发会收到 `RELOADING`，排空后保留 400ms 缓冲干净退出，`stopped` 保持
`0`，再由 `KeepAlive=true` 拉起更新的 PID。也可以直接执行 `launchctl kickstart -k` 强制
重启，确认 `state = running` 且 `pid` 更新。启动恢复会同步把上次中断遗留的 `running` 会话
复位为 `idle`，并为断尾的 `report.progress` 补写一条说明重启中断的 `report.done`，避免界面
永久残留转圈。不要把真实标签、密钥或本机路径写进仓库。LaunchAgent 只保证进程重启，Mac 睡眠
时仍然离线。

### 3. Tailscale Serve 与 5G 远程使用

```sh
tailscale serve --bg http://127.0.0.1:8787    # 只在 tailnet 内；不要用 tailscale funnel
tailscale serve status
```

把形如 `https://<host>.<tailnet>.ts.net` 的地址填进 App「连接与配对」页的「服务端地址」。
iPhone 在 5G 下先打开 Tailscale 并确认在线，同一 tailnet 即可访问该地址；不要开启 funnel，
也不要把 `pigeond` 绑到 `0.0.0.0` / `::`。Mac 端保持接通电源并关闭自动睡眠（系统设置里的
电池/显示器选项，或临时用 `caffeinate`），否则手机只会看到离线。从另一台 tailnet 设备
不带令牌访问 `/v0/snapshot` 应得到 401。

### 4. 一次性配对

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

日常也可以直接使用本机脚本 `scripts/pigeon-pair.sh`（可软链为 `pigeon-pair`）：

```sh
./scripts/pigeon-pair.sh                     # 无参数直接签发 180 秒 ios 配对码
./scripts/pigeon-pair.sh "iPad Air" ios 120  # 位置参数：设备名 / 平台 / 有效期
./scripts/pigeon-pair.sh --list              # 列出已配对设备
./scripts/pigeon-pair.sh --revoke <device-id>
```

脚本默认按 `$PIGEON_ADMIN_BIN` → `$HOME/.pigeon/bin/pigeond` → PATH 中的 `pigeond` 查找二进制，
socket 默认 `$PIGEON_SOCKET` 或 `~/.pigeon/pigeond.sock`；支持 `--name`、`--platform ios|macos`、
`--ttl <1..180>`、`--socket`、`--bin`、`--no-copy`。它会尝试从 `tailscale serve status` 带出
服务端地址，并在 macOS 上默认通过 `pbcopy` 只复制配对码本体（`--no-copy` 可关闭）。明文配对码
不会写入磁盘文件、日志或 `pigeond admin report`。

Mac 客户端「设置」页在本机检测到 `pigeond` 与私有 socket 时，会在「设备配对管理（本机）」
下显示两块仅 macOS 可见的卡片：

- **添加其他设备（本机签发配对码）**：选平台（`iOS / iPadOS` 或 `macOS`）、可选设备名与有效期
  （`60 秒` / `180 秒`，默认 `180 秒`），一键生成；结果区展示服务端地址、等宽一次性配对码、
  复制按钮与每秒刷新的剩余倒计时。过期或点「清除」会立即清空内存中的明文配对码；离开页面也会清空。
- **已配对设备**：进入页面自动加载，支持刷新；每行显示设备名、平台、是否本机、活跃/已撤销状态、
  最后在线时间；活跃设备可撤销并在确认弹窗中提示影响（撤销本机会额外提示将立即断开当前连接）。

签发与撤销只限这台 Mac 本机通过私有 UDS 执行，不开放任何远程 HTTP/Tailscale 路由；
iOS/iPadOS 客户端不包含该管理能力。

### 5. 工作区、会话与上行 MCP

- 在 App 的「项目工作区绑定」里绑定议题的 `workspace_key` 到 Mac 上的项目目录；可以点选
  「从已有项目/工作区选择」自动带入，也可以手动填写主目录与附加目录。路径只保存在本机 Hub
  并仅在已配对设备可见。
- 绑定后可在议题里「关联或新建会话」：选择四家已发现会话挂载到某个角色，或准备全新会话；
  外部会话的进展与多轮历史随观察器只读同步。
- 上行 MCP 仍只暴露 4 个工具：`report`、`ask_human`、`gate_wait`、`handoff`。`pigeond admin
  create-run` / `attach-observe` 签发短时 Capability Token；四家配置模板见
  [docs/templates/mcp-wiring.md](docs/templates/mcp-wiring.md)。

## 验收基线

在仓库根目录执行：

```sh
go vet ./...
go test -race -count=1 ./...
(cd apple/Packages/PigeonKit && swift test)
xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp \
  -destination 'platform=macOS' CODE_SIGNING_ALLOWED=NO build
xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp \
  -destination 'generic/platform=iOS Simulator' CODE_SIGNING_ALLOWED=NO build
```

架构边界、零新增依赖、INV-1 中立性与跨仓库脱敏检查由 `internal/archguard` 机械测试守卫；
新增文档与提交信息不得包含本机绝对路径、用户名、邮箱、Team ID、APNs Key ID、真实 Bundle ID、
UDID、任何凭据或真实余额数值。
