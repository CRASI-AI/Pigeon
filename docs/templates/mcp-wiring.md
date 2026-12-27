# Pigeon Wave 2 · Harness MCP 接入模板（脱敏）

> **仅模板，不会由仓库或测试自动写入任何 Harness 配置。**
> 请在本机手动把占位符替换成自己的绝对路径 / 当次 Capability Token；
> 不要把本机用户名绝对路径、真实账号名、令牌或任何余额数字写进仓库。
> 所有示例只包含 `~` 相对写法与 `<...>` 占位符。

## 0. 前置：一次性 Capability Token

`pigeond mcp` 只转发 `report / ask_human / gate_wait / handoff` 四个工具，
通过私有 UDS 连接正在运行的 `pigeond serve`。它读取 `PIGEON_TOKEN` 环境变量。
每个 Harness 会话使用自己的短时 Capability Token（绑定 mission / run / session /
generation / epoch，默认 5 分钟）：

```sh
# 以实际 mission / run 输出为准；令牌只返回一次，不写日志、不入库、不入交接包。
pigeond admin attach-observe \
  --socket ~/.pigeon/pigeond.sock \
  --mission-id <mission-id> --run-id <run-id> \
  --slot executor --actor-id <harness-actor-id> --ttl-seconds 300
```

将输出 JSON 的 `result.token` 存进会话环境的 `PIGEON_TOKEN`；不要回填到仓库。
`--slot` 取角色管理里的 slot（默认预置 `orchestrator`、`reviewer`、`executor`、`mapper`），
不是展示名称；角色改名不影响 slot，改的是群聊、额度卡上的显示。
如需取消某个设备的访问，使用
`pigeond admin revoke-device --socket ~/.pigeon/pigeond.sock --device-id <device-id>`。
Capability Token 与设备 Bearer Token 是两套不同的凭据：前者给 Harness 的 MCP，
后者给 Mac / iPhone 的 `/v0/*` 客户端。

启动参数提示：

```sh
# 默认不监听 HTTP/WS；需要双端同步时才显式给出回环或单播私网地址。
pigeond serve --data-dir ~/.pigeon --http-addr 127.0.0.1:8787
# 可选：仅给 agy 子进程注入代理；可选：Codex rollout 只读扫描根目录。
pigeond serve --data-dir ~/.pigeon --http-addr 127.0.0.1:8787 \
  --agy-proxy http://127.0.0.1:7890 \
  --codex-sessions-dir ~/.codex/sessions

# 可选：Wave 3b 锁屏脱敏推送（--apns-key-file 为空时静默关闭；
# 非空时必须同时给 key id / team id / topic；--apns-env 默认 sandbox）。
pigeond serve --data-dir ~/.pigeon --http-addr 127.0.0.1:8787 \
  --apns-key-file ~/.pigeon/apns-auth.p8 \
  --apns-key-id <APNS_KEY_ID> \
  --apns-team-id <YOUR_TEAM_ID> \
  --apns-topic <YOUR_BUNDLE_ID> \
  --apns-env sandbox \
  --apns-proxy <OPTIONAL_APNS_PROXY_URL>
```

动态角色与额度：首次空库启动会写入 4 个默认角色（`orchestrator` 大脑→`agy`、`reviewer`
评审→`codex`、`executor` 执行官→`dsf`、`mapper` 测绘→`m4`）。之后在双端「角色管理」
（或 `POST /v0/commands` 的 `upsert_role` / `delete_role`）里可以改名、换色、排序、启停、
绑定 `provider_kind`；改动通过 `role.upserted` / `role.deleted` 实时同步并触发热重建额度。
`provider_kind` 为空或 `none` 不出额度卡，`dsf` / `m4` / 未接引擎显示 `unconfigured`。
快照的 `roles[]` 是角色列表的权威读取入口；`attach-observe --slot` 仍按 slot 绑定能力令牌。

## 1. DSF / DeepSeek Harness（`~/.dsh/profiles/desktop/cordis.patch.yml`）

DSH 的 profile 补丁使用 Loader `insert` 列表；下面是**追加**一条 stdio MCP
客户端的最小片段。把 `command` 与 `args` 的路径换成你自己的本机绝对路径，并只
在下述 `env` 中注入当次 `PIGEON_TOKEN`（示例是占位符，不是可提交的秘密）：

```yaml
# ~/.dsh/profiles/desktop/cordis.patch.yml
# 只追加，不要覆盖文件里的其它条目/注释/!!js 表达式。
- insert:
    - id: pigeond-mcp
      name: '@deepseek-ai/dsh-mcp-client'
      config:
        serverName: pigeond
        transport: stdio
        command: <ABSOLUTE_PATH_TO_PIGEOND>
        args:
          - mcp
          - --socket
          - <ABSOLUTE_SOCKET_PATH>
        env:
          PIGEON_TOKEN: "<ONCE_PER_SESSION_CAPABILITY_TOKEN>"
        failOnStartupError: true
```

> DSH 会剥离环境里的非配置凭据。若所用版本要求 Loader 表达式，请按本机 DSH
> 的 `!!js` 写法从本地只读文件/凭据记录注入 `PIGEON_TOKEN`，**不要把令牌明文
> 写进 YAML**。本仓库不读取也不修改 `~/.dsh`。

手工自检（只读）：

```sh
# 1) 进程与 UDS 是否就绪（不带 HTTP 地址时也应成功）
pigeond admin devices --socket ~/.pigeon/pigeond.sock
# 2) 在本机 DSH 会话的工具列表中应出现 mcp__pigeond__report / ask_human / gate_wait / handoff
# 3) 若 MCP 连不上：确认 pid 存在、socket 文件 0600、PIGEON_TOKEN 未过期且没被环境剥离
```

## 2. Codex（`~/.codex/config.toml`）

在文件中**追加**（不要改动其它 `[mcp_servers.*]` 项）：

```toml
# ~/.codex/config.toml
[mcp_servers.pigeond]
command = "<ABSOLUTE_PATH_TO_PIGEOND>"
args = ["mcp", "--socket", "<ABSOLUTE_SOCKET_PATH>"]
env = { PIGEON_TOKEN = "<ONCE_PER_SESSION_CAPABILITY_TOKEN>" }
startup_timeout_sec = 20
tool_timeout_sec = 60
```

TOML 字符串不会替你展开 `~`；请在本机填入已经展开的绝对路径，且不要把这个
真实路径提交进仓库。令牌同样用当次 `attach-observe` 结果替换。

手工自检（只读）：

```sh
codex mcp list          # 应列出 pigeond；确认 command 指向本机 pigeond 二进制
codex mcp get pigeond   # 可选：检查 args / env 名称，不打印令牌值
```

## 3. Antigravity / agy（`~/.gemini/config/mcp_config.json`）

先备份本机文件，再把下面的 server 条目合并进 `mcpServers` 对象（保留原有条目）：

```json
{
  "mcpServers": {
    "pigeond": {
      "command": "<ABSOLUTE_PATH_TO_PIGEOND>",
      "args": ["mcp", "--socket", "<ABSOLUTE_SOCKET_PATH>"],
      "env": { "PIGEON_TOKEN": "<ONCE_PER_SESSION_CAPABILITY_TOKEN>" },
      "timeout": 30000
    }
  }
}
```

手工自检（只读）：

```sh
agy mcp list            # 应出现 pigeond
# 在 agy 会话里确认四个工具：mcp__pigeond__report / ask_human / gate_wait / handoff
```

## 4. 端到端手工复核（不接触任何 Harness 配置）

```sh
# 1) Hub +（可选）HTTP 同步面；未给 --http-addr 时不开放任何 TCP 端口
pigeond serve --data-dir ~/.pigeon --http-addr 127.0.0.1:8787

# 2) 一次性配对（配对码只打印一次；只存 SHA-256）
pigeond admin pair --socket ~/.pigeon/pigeond.sock --ttl-seconds 120
# 用另一终端的客户端 POST /v0/pair/complete 换取设备 Bearer Token

# 3) 已配对的 Mac/iPhone 凭据下读取快照与配额缓存（配额接口永不阻塞）
curl -sS -H "Authorization: Bearer $PIGEON_DEVICE_TOKEN" \
  http://127.0.0.1:8787/v0/snapshot
curl -sS -H "Authorization: Bearer $PIGEON_DEVICE_TOKEN" \
  http://127.0.0.1:8787/v0/quotas

# 4) 急停（独立优先入口，幂等推进 epoch；现有 WS 会收到 control.stopped）
curl -sS -X POST -H "Authorization: Bearer $PIGEON_DEVICE_TOKEN" \
  -H "Content-Type: application/json" -d '{"reason":"manual drill"}' \
  http://127.0.0.1:8787/v0/stop

# 5) 本机管理员只读核对设备；撤销后活跃 WS 立刻被踢断
pigeond admin devices --socket ~/.pigeon/pigeond.sock
pigeond admin revoke-device --socket ~/.pigeon/pigeond.sock --device-id <device-id>
```

## 5. 边界与隐私说明

- 四个 MCP 工具都是幂等的业务信封；`report` 的 artifact 只接受 Hub staging
  区内的聚合摘要校验文件，`ask_human` 的阻塞等待不占 SQLite 事务。
- `pigeond mcp` 无状态：不打开 SQLite、不监听网络、不读取 quota 或设备令牌库；
  进程只通过 UDS 转发，stdout 只写 MCP 协议。
- Quota 页只读缓存快照，卡片由启用的角色派生：Antigravity 走 `agy usage --json`
  （可选子进程代理），Codex 走本地 rollout `event_msg/token_count.rate_limits`
  （零网络、零凭据）。DSF / MiniMax 及其它未接引擎忠实显示 `unconfigured`，
  **不拿不匹配的账号额度替你填数**；角色增删改会热刷新额度，不改角色不动缓存。
- 本模板不含任何个人绝对路径、真实账号名、具体余额或设备硬件型号；也不要
  把实际令牌粘贴进 issue、聊天或提交历史。
