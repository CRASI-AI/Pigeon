# Pigeon Wave 3a · Tailscale Serve 联调与 Xcode 签名指南（脱敏）

> 本指南只描述操作步骤，不包含任何本机绝对路径、真实 Team ID、私人 Bundle ID、
> 邮箱、设备标识或凭据。所有 `<...>` 都是需要你本机替换的占位符。
> 本波次不声明 APNs Push entitlement，也不执行任何 `tailscale funnel` 命令。

## 0. 红线与拓扑

```text
iPhone / Mac 客户端
   │  HTTPS + WSS  (仅 tailnet 内可见)
   ▼
tailscale serve  ──►  http://127.0.0.1:8787  (pigeond serve --http-addr 127.0.0.1:8787)
   │                         └─ SQLite / UDS / pigeond mcp
   └─ 绝不启用 funnel：没有公网入口
```

- `pigeond serve` 的 `--http-addr` 只允许回环或单播私网地址；本指南固定用
  `127.0.0.1`，由 Tailscale Serve 在 tailnet 上终结 HTTPS 后反代。
- Tailscale Serve **只**把该 HTTPS 入口暴露给你的 tailnet；**不要**运行
  `tailscale funnel ...`，也不要用 `0.0.0.0` / `::` 监听。
- 设备 Bearer Token 只存客户端 Keychain（`ThisDeviceOnly`，关闭 iCloud 同步），
  不写 `UserDefaults`、不回显、不写日志。配对码同样只在本机终端出现一次。

## 1. 本机先启动 Hub

```sh
pigeond serve --data-dir ~/.pigeon --http-addr 127.0.0.1:8787
```

另开一个终端确认 UDS 与设备表正常（只读）：

```sh
pigeond admin devices --socket ~/.pigeon/pigeond.sock
```

`pigeond serve` 默认不监听 HTTP；只有传入 `--http-addr` 才会打开上面的 HTTP/WS
同步接口。HTTP 接口的每一个非配对路由都需要设备 Bearer Token，无令牌时
`GET /v0/snapshot` 应返回 `401 UNAUTHORIZED`。

## 2. 本机启动 Tailscale Serve（禁用 funnel）

确认 Tailscale 已登录并在线，然后：

```sh
tailscale status
tailscale serve --bg http://127.0.0.1:8787
tailscale serve status
```

`tailscale serve status` 会显示你的 tailnet DNS 名（形如
`https://<host>.<tailnet>.ts.net`）以及 `-> http://127.0.0.1:8787` 的反代目标。
将其中的 `https://...ts.net` 作为 App 里的「服务端地址」。

**禁用 funnel 的核对：**

```sh
tailscale funnel status
```

- 期望结果是没有为 Pigeon 打开 funnel；`tailscale serve status` 中对应条目应标为
  tailnet only。
- 如果之前误开过 funnel，用 `tailscale funnel reset` 关闭（或者 `tailscale serve reset`
  后只重新执行上面的 `tailscale serve --bg ...`）。
- 不要运行 `tailscale funnel on` / `tailscale funnel 8787` 等任何开启 funnel 的命令，
  也不要把 `pigeond` 直接绑到公网网卡。

从**另一台** tailnet 设备验证（没有 Bearer 时应是 401，而不是连接失败）：

```sh
curl -i https://<host>.<tailnet>.ts.net/v0/snapshot
```

同理可验证只读历史口（仍要求 Bearer）：

```sh
curl -i 'https://<host>.<tailnet>.ts.net/v0/missions/<mission-id>/messages?limit=100'
```

## 3. 一次性配对与联调

1. 在本机签发一个短时一次性配对码：

   ```sh
   pigeond admin pair --socket ~/.pigeon/pigeond.sock \
     --ttl-seconds 180 --name '<设备名>' --platform ios
   ```

   命令会在 stdout 给出 `code`（只出现一次；不要粘进仓库、聊天记录或日志）。

2. 打开 `apple/PigeonApp/PigeonApp.xcodeproj`，选 `PigeonApp` scheme。
   - 在 Mac 上可直接用 `platform=macOS` 构建/运行；
   - 在 iPhone 上需要按第 4 节配置好自动签名后选真机运行。

3. 在 App 的「配对与连接」页输入：
   - 服务端地址：`https://<host>.<tailnet>.ts.net`（本机模拟器也可临时用
     `http://127.0.0.1:8787` 直连）
   - 一次性配对码：上一步的 `code`
   - 设备名、平台（客户端自动填写）
   - 点击「配对并连接」→ 调 `POST /v0/pair/complete`。

4. 配对成功后会看到「已配对设备：<设备名>」，随后客户端按严格顺序启动：
   `GET /v0/snapshot` → 每个群的 `GET /v0/missions/{id}/messages?limit=100`
   → `GET /v0/events/ws?after=<cursor>`。
   断线或 `scenePhase == .active` 回来时，会先从已应用 `cursor` 调
   `GET /v0/events?after=<cursor>` 补读，再重连同一个 WS。

5. 联调时可以验证：
   - 群列表的「待拍板」计数与「已急停」标记；
   - 群聊顶部席位灯、`Kill` 急停（需要二次确认）；
   - 审批卡的选项 / 回复 / 批准 / 拒绝；已结门只显示结论并禁用按钮；
   - 产物卡 → 受控截断纯文本预览（SHA-256 / 截断提示）；
   - 「全局额度」页对 `unconfigured` 展示「暂未接入」；
   - 在另一终端执行 `pigeond admin revoke-device --socket ~/.pigeon/pigeond.sock
     --device-id <device-id>` 后，客户端下一次请求收到 401 会立刻清空 Keychain
     令牌、断开 WS 并回到配对引导页。

6. 排查小抄：
   - 连不上：确认 Hub 仍只绑 `127.0.0.1:8787`，`tailscale serve status` 指向它，
     手机与 Mac 在同一 tailnet；不要在 App 中填 funnel 的公网域名。
   - 401：代表设备 Token 缺失/被撤销。重新 `pigeond admin pair ...` 并配对即可。
   - 回环代理 502：本机代理不能劫持回环；Pigeon 客户端的 URLSession 已显式清空
     代理表，`pigeond` 进程也固定了回环 `NO_PROXY`。

## 4. Xcode 自动签名与付费 Team

仓库里的 `apple/Config/Base.xcconfig` 只放中性默认值：

```text
DEVELOPMENT_TEAM =
CODE_SIGN_STYLE = Automatic
PRODUCT_BUNDLE_IDENTIFIER = com.example.pigeon.app
#include? "LocalSigning.xcconfig"
```

`DEVELOPMENT_TEAM =` 故意留空；默认 Bundle ID 是中性占位。**不要**把真实
Team ID、私人 Bundle ID 或描述文件写进仓库。

### 4.1 推荐：用未入库的本地覆盖文件

在 `apple/Config/` 下新建 `LocalSigning.xcconfig`（`.gitignore` 已忽略），例如：

```text
DEVELOPMENT_TEAM = <YOUR_TEAM_ID>
PRODUCT_BUNDLE_IDENTIFIER = <YOUR_UNIQUE_BUNDLE_ID>
```

然后在 Xcode 打开工程 → `PigeonApp` target → **Signing & Capabilities**：

- 勾选 **Automatically manage signing**；
- 在 Team 下拉里选择你在付费 Apple Developer Program 的 Team；
- 确认 Signing Certificate / Provisioning Profile 由 Xcode 自动生成；
- 不要去勾 **Push Notifications**，本波次不声明 Push entitlement（Wave 3b 再接 APNs）。

如果 Xcode 把 Team 写回了 `project.pbxproj`，请把那一行移到未入库的
`LocalSigning.xcconfig`，不要在提交中包含 Team ID。也可以直接从本地覆盖配置
读取 Team，避免把真实 Team ID 写进跟踪文件。

### 4.2 iOS 真机注意

- 第一次连接真机需要在 iPhone 上信任该开发证书，并按系统提示开启 Developer Mode；
- macOS 和 iOS 共享 `PigeonApp` 这一个 Multiplatform target 与同一个 `PigeonKit`
  本地 Swift Package（相对路径 `../Packages/PigeonKit`，无第三方依赖）；
- 只想做 CI/编译验收时可以用：

```sh
xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp \
  -destination 'platform=macOS' CODE_SIGNING_ALLOWED=NO build
xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp \
  -destination 'generic/platform=iOS Simulator' CODE_SIGNING_ALLOWED=NO build
```

## 5. 收尾：关闭 Serve 与撤销设备

```sh
tailscale serve reset                 # 关闭本机 Serve 反代
pigeond admin revoke-device --socket ~/.pigeon/pigeond.sock --device-id <device-id>
```

不要在仓库里保留 `LocalSigning.xcconfig`、真实配对码、设备 Token、Team ID 或个人
路径。Wave 3a 不发送 APNs 推送，也不在服务端生成 `.p8`（留待 Wave 3b）。
