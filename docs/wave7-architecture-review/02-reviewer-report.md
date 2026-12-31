# Pigeon 架构红队评审报告

**评审基线**　`develop @ f088edd`  
**评审方式**　严格只读，源码、依赖关系、已有测试及相关提交历史交叉审阅。

已核实本地 `HEAD == develop == origin/develop == f088edd`，审阅前后工作区均干净。未创建、修改或删除文件，未执行构建、测试、性能分析或在线操作。以下涉及并发交错的风险均为源码推导，未经运行复现。

---

# 一、总体架构健康度判断

**综合判断：B+，约 7.5/10。架构基础扎实，值得继续演进，但已经到了需要进行第一轮系统性结构治理的阶段。**

Pigeon 最大的优势是早期确定的架构边界至今仍然有效。最大的隐患则是业务能力持续增长后，复杂度开始集中在包内部、异步回调和跨语言隐式契约中。

目前仍然适合渐进式重构，尚无充分理由进行内核重写。

| 评审维度 | 评分 | 核心判断 |
|---|---:|---|
| 包边界与依赖控制 | 9/10 | Go 生产包依赖无环，领域内核保持引擎中立 |
| 部署与运行架构 | 9/10 | 单二进制、SQLite、UDS、共享 PigeonKit 很适合当前规模 |
| 新引擎与新能力扩展 | 6/10 | 注册、别名、能力判定和数据读取分布过散 |
| 内核职责与并发编排 | 6/10 | 域模型清晰，执行生命周期缺乏统一约束 |
| 前后端协议稳定性 | 6.5/10 | 基础信封成熟，部分重要业务语义仍依赖文案和隐式规则 |
| SwiftUI 可维护性 | 6/10 | 状态集中、刷新范围偏大，交互逻辑与视图耦合 |
| 可测试性与精准修复 | 7.5/10 | 已有测试基础很好，跨模块时序和真实契约存在缺口 |

评分为架构评审判断，不是运行测试或性能测量结果。

## Top 5 核心问题

| 排名 | 问题 | 严重度 | 最有判别力的证据 |
|---|---|---|---|
| 1 | 派发、停止、租约及终态回写缺少统一生命周期约束 | **P0** | Stop 后迟到的旧派发存在重新进入的窗口，续租可能误获新 fence |
| 2 | 外部观察与本机执行之间存在状态所有权竞态 | **P0** | 手动同步可能提前消费定稿水位，观察写回可能清空新执行的 turn |
| 3 | 引擎身份与能力横切散落，已经出现行为分歧 | **P0/P1** | `antigravity` 前端可执行、后端不识别，遥测完整会话 ID 仍允许短前缀匹配 |
| 4 | 跨端状态同步与消息语义缺乏完整契约 | **P0/P1** | 其他设备看到新消息后仍可能持有旧议题版本，失败分类依赖中文前缀 |
| 5 | SwiftUI 状态和交互编排过度集中 | **P0/P1** | 上传图片期间切换角色可能改变原任务权限，旧回执可能清掉新草稿 |

**我的优先级判断是先解决这些具体行为风险，再拆大文件。** 单纯把几个两千行文件切成二十个小文件，对上述问题几乎没有帮助。

---

# 二、值得坚持的既有优势与重构红线

## 2.1 当前包依赖关系是健康的

根据生产源码的 import 静态核对，主要内部依赖如下。

```text
cmd/pigeond                         唯一装配入口
    │
    ├── api ─────────── core / discovery / quota / telemetry / protocol
    ├── uds ─────────── core / protocol
    ├── mcp ─────────── uds/client / protocol
    ├── observer ────── core / protocol
    ├── adapter ─────── protocol
    ├── discovery ───── protocol
    ├── quota ───────── protocol
    ├── telemetry ───── protocol
    └── apns ────────── 仅标准库

core ────────────────── store / protocol
store ───────────────── 无项目内部依赖
protocol ────────────── 无项目内部依赖
```

这个结构非常值得保留。尤其是 `core` 没有反向依赖具体执行器、观察器和推送实现。

## 2.2 六条绝不能破坏的红线

| 红线 | 源码依据 | 必须保留的约束 |
|---|---|---|
| 领域内核引擎中立 | `internal/archguard/archguard_test.go:103–146,1018–1030` | `core`、`store` 不理解具体模型和引擎，不保存供应商专属业务逻辑 |
| 最小依赖面 | `go.mod:5–10`、`internal/archguard/archguard_test.go:150–227` | Go 仅四个直接第三方依赖，禁止随意引入大型框架 |
| 单进程装配与无状态 MCP | `cmd/pigeond/main.go:105–138`、`internal/archguard/archguard_test.go:232–328` | 维持 serve、mcp、admin 三种入口，MCP 仅通过 UDS 调用 Hub |
| 单一网络入口 | `internal/api/server.go:323–349`、`internal/archguard/archguard_test.go:333–433` | HTTP 默认关闭，设备鉴权统一，配对完成保留唯一例外 |
| 审批、幂等与执行安全 | `internal/core/gate.go:61–119,249–295`、`internal/store/store.go:73–88,305–335` | 保持短事务、幂等键、乐观版本、审批 subject、一次性消费与租约 fence |
| 三端共享核心 | `apple/Packages/PigeonKit/Package.swift:6–23` | iOS 17、macOS 14 基线，零第三方 Swift 包，三端共享协议、状态和业务规则 |

另有三项安全机制，重构时必须纳入逐批验收。

- **只读数据源隔离**。`internal/discovery/discovery.go:1744–1760`、`internal/observer/providers.go:328–341` 的外部数据库只读打开方式必须保留。发现、观察和统计不能获得额外写权限。
- **进程及产物隔离**。`internal/adapter/adapter.go:257–316`、`internal/archguard/archguard_test.go:826–854,1103–1114` 的进程组终止、环境隔离、安全文件复制、摘要及不可变对象机制必须保留。
- **推送隐私边界**。`internal/core/hub.go:208–258`、`cmd/pigeond/main.go:474–536`、`internal/apns/client.go:179–181,236–343` 已把默认无正文、主动开启摘要、候选文本限长及最终脱敏分层。任何重构都不能让原始正文绕过最终脱敏，也不能将其写入普通日志。

## 2.3 现有 archguard 需要升级

**这是本次评审发现的一个重要结构性问题。**

现有守卫非常有价值，但部分规则已经开始约束代码的写法和文件位置，甚至出现形式上满足规则、实际职责仍然越界的情况。

| 源码依据 | 实际痛点 | 建议改法与取舍 |
|---|---|---|
| `internal/archguard/archguard_test.go:95–98,1085–1090` | `isStdlib` 只检查导入路径首段有没有点，`pigeon/internal/...` 也会被误判为标准库。部分叶包导入白名单因此不严密 | 先识别本项目模块，再判断标准库。增加禁止依赖的负例测试 |
| `internal/archguard/archguard_test.go:109,1024` | 中立性黑名单没有覆盖 `dsh`、`mcode` 等当前引擎标识 | 补齐名称检测，主要依靠依赖边界和中立数据结构守卫，避免黑名单无限增长 |
| `internal/protocol/sync.go:337–401`、`internal/quota/deepseek.go:99`、`internal/quota/minimax.go:100` | 为避免 quota 直接 import HTTP，HTTP 类型别名、请求执行和响应解析进入了共享协议包 | 将受限 GET 实现移至额度传输边界，保留超时、响应上限与错误脱敏。同步更新精确依赖规则 |
| `internal/discovery/discovery.go:1565–1603` | 禁止 `os/exec` 后仍通过 `os.StartProcess` 启动解压进程。限制 import 无法充分证明行为约束 | 对允许的只读解压建立明确白名单，测试参数、输入范围、取消和子进程回收 |
| `internal/archguard/archguard_test.go:1116–1150,1187–1229` | 装配代码必须留在 `main.go`，部分 Swift 文案、属性声明甚至 `@Published` 必须留在特定文件 | 先建立等价的包级和行为守卫，再解除文件位置绑定 |
| `internal/archguard/archguard_test.go` 全部测试入口 | 未见与 discovery 同等力度的 observer 专项边界测试 | 增加 observer 的只读数据源、允许依赖、路径与外部写入守卫 |

其中，`protocol` 承载额度 HTTP 请求值得优先清理。当前 `core` 没有直接发出这些请求，但共享协议包已经拥有实际网络访问能力，这会降低边界的可解释性。

**建议坚持机械守卫，同时把守卫对象逐步从代码文本迁移到架构不变量。**

---

# 三、内核与编排耦合

## 3.1 P0　派发、Stop、Rearm 没有形成完整的代际闭环

### 源码依据

| 环节 | 位置 |
|---|---|
| 创建带 epoch 的 Run 和 dispatch operation | `internal/core/gates.go:1542–1562,1612–1624` |
| 事务提交后异步派发 | `internal/core/gates.go:60–74,1698–1708` |
| Stop 增加 epoch 并撤销租约 | `internal/core/control.go:52–125` |
| Stop 通过推送入口触发执行取消 | `internal/core/hub.go:162–175` |
| Manager 只取消已经登记的执行句柄 | `internal/adapter/manager.go:352–371,398–408` |
| 执行入场检查 | `internal/core/gates.go:1859–1886,1935–1949` |

### 实际痛点

源码允许推导出以下交错。

```text
派发事务提交，操作属于 epoch N
    ↓
异步 dispatch hook 尚未登记到 Manager
    ↓
用户 Stop，epoch 变为 N+1
    ↓
CancelAll 未发现这个尚未登记的任务
    ↓
用户显式 Rearm
    ↓
旧 dispatch hook 此时才进入 BeginExecution
```

`validateExecutionScope` 会检查当前是否停止、议题是否归档、Run 是否属于该议题，但没有核对原始派发操作的 epoch。

因此，**迟到的旧任务存在恢复后重新进入执行的窗口**。目前没有证据说明线上已经发生过这种情况。

另一个问题是 `firePushEvent()` 在推送逻辑之前调用 `fireStopHook()`。未来开发者调整推送链路时，可能无意中影响急停。

### 建议改法

- 让 Stop 的执行取消成为独立、显式的提交后动作。
- 派发入场时核验持久化操作的 `OperationID + Epoch`。
- 执行回写时校验对应的 session、turn 和操作身份。
- 将已消费审批、延迟派发和实际开始执行的状态明确区分。

### 风险与取舍

不能简单禁止所有旧 Run 继续使用。`internal/core/lease_control_test.go:250–274` 明确验证了 Rearm 后可以在旧 Run 上建立新的合法会话授权。

应当拒绝的是**已失效的旧派发授权**，同时保留新的显式授权。

---

## 3.2 P0　并发派发的冲突判定与占位分离

**源码依据**

`internal/adapter/manager.go:352–394,427–436,673–695`

Manager 先把执行句柄加入 `runs`，再启动 goroutine 检查 `activeConflict`。

**实际痛点**

两个几乎同时抵达的同工作区写任务，都可能先登记成功，然后分别发现另一个任务正在运行，最终双双被拒绝。

这是双拒风险，尚不能据此认定存在双写。

现有 `internal/adapter/adapter_test.go:2385–2441` 的并发测试会等待第一个任务启动并续租后，才提交第二个请求，因此没有覆盖这个交错。

**建议改法**

在同一个 Manager 临界区完成以下操作。

```text
检查 draining
→ operation 去重
→ 检查角色和工作区冲突
→ 登记唯一占位
→ 解锁
→ 执行外部 I/O
```

**风险与取舍**

Manager 只负责进程内快速仲裁，数据库租约依然承担最终写入互斥。不要为追求简洁删除持久化租约，也不要在 Manager 锁内执行数据库或文件访问。

---

## 3.3 P0　租约续订与重新授予混用了同一操作

**源码依据**

- `internal/adapter/manager.go:521–544,770–793`
- `internal/core/lease.go:98–116,134–148`
- `internal/core/gates.go:2114–2127`

Manager 首次获得租约后保存 fence。续订时再次调用 `AcquireWorkspaceLease`，忽略返回的新租约，最后仍使用首次取得的 fence 释放。

**实际痛点**

如果机器休眠、调度延迟或执行暂停超过 TTL，原租约已经失效。在没有其他竞争者时，再次 Acquire 仍可能成功，但会获得新的 fence。

Manager 继续持有旧 fence，最终释放会失败，且当前释放错误被忽略。

这可以导致租约残留，也意味着执行器没有明确处理自己曾经失去写授权的事实。

**建议改法**

增加严格的 `RenewWorkspaceLease(expectedFence)`，以单个事务验证 owner、turn、epoch、fence 和到期时间。续租失败立即进入取消流程，停止续租协程并等待退出后再释放。

**风险与取舍**

休眠后部分任务可能需要重新派发。这个行为变化应单独修复并测试，不能混入文件拆分提交。

---

## 3.4 P1　三个巨型文件实际上承担了多个独立职责

已核实文件规模。

| 文件 | 行数 | 当前集中职责 |
|---|---:|---|
| `internal/core/gates.go` | 2,438 | 工作区、交接提案、提权重试、派发、审批消费、执行会话、终报、产物 |
| `cmd/pigeond/main.go` | 1,208 | 命令入口、启动、恢复、依赖装配、信号、推送、角色映射、管理命令 |
| `internal/adapter/manager.go` | 1,078 | 生命周期、冲突、附件、租约、上下文拼接、上报、提权识别 |

### 最务实的切分方式

第一轮全部保持原 Go package，移动函数，保留原有接收者、可见性及事务调用关系。

| 现有位置 | 建议拆分文件 | 职责 |
|---|---|---|
| `core/gates.go:29–101` | `execution_hooks.go` | 执行回调边界 |
| `core/gates.go:103–395` | `workspace_bindings.go` | 工作区绑定 |
| `core/gates.go:406–794,1070–1280` | `handoff_dispatch.go` | 转派提案、审批消费 |
| `core/gates.go:795–1069` | `elevated_retry.go` | 提权重试 |
| `core/gates.go:1281–1846` | `dispatch.go`、`dispatch_decision.go` | 派发命令和审批衔接 |
| `core/gates.go:1850–2127` | `execution_session.go` | 执行入场、会话和租约桥接 |
| `core/gates.go:2130–2316` | `execution_report.go` | 进度及终态写入 |
| `core/gates.go:2318–2438` | `execution_artifact.go` | 执行产物 |
| `adapter/manager.go:173–426` | `manager.go` | 注册、占位、取消、排空 |
| `adapter/manager.go:427–609` | `execution.go` | 单任务编排 |
| `adapter/manager.go:611–695,770–805` | `conflict.go`、`lease.go`、`escalation.go` | 冲突、续租、提权规则 |
| `adapter/manager.go:808–1078` | `run_sink.go` | 上报状态机 |
| `cmd/pigeond/main.go:147–653` | `serve.go`、`providers.go`、`push.go`、`shutdown.go` | 启动与装配 |
| `cmd/pigeond/main.go:655–1208` | `mcp.go`、`admin.go` | 命令行子入口 |

**实际价值**在于修复租约续订无需同时阅读附件、提权、终报和沙箱文案识别。

**取舍**是暂时接受包内仍共享部分内部类型。第一轮不拆 Go package，不创建复杂的应用服务层，不改数据库结构。

---

## 3.5 P1　Hooks 的副作用与关闭顺序缺乏显式契约

| 源码依据 | 实际痛点 | 建议改法 | 风险与取舍 |
|---|---|---|---|
| `internal/core/hub.go:125–175`、`internal/core/gates.go:60–101` | dispatch、角色变化、推送异步执行，Stop 同步执行，多个回调静默 recover | 定义小型、明确的提交后动作，并注明同步性、失败策略和调用顺序 | 保留轻量回调，避免通用事件总线 |
| `cmd/pigeond/main.go:361–369`、`internal/quota/aggregator.go:127–130,257`、`internal/telemetry/aggregator.go:133–136,263` | 连续修改角色时，较旧的回调可能最后执行 Reconfigure，覆盖较新配置 | 使用单消费者合并角色刷新，或绑定单调版本 | 聚合器现有 generation 仍须保留，它保护的是采样结果 |
| `cmd/pigeond/main.go:307,324–328,426–461`、`internal/adapter/adapter.go:292–316` | 普通信号退出时可能先关闭 store、清理运行标记，再通过 defer 取消任务，且没有等待全部子进程回收 | 统一关闭阶段，先停止接单，再有界取消和等待，最后关闭存储与清理标记 | 关停时间可能稍长，需要明确超时后的异常恢复策略 |

尤其需要注意，`RequestDrain` 已经提供了良好的热重载基础。可以沿用现有机制扩展普通退出流程，无需另造一套服务管理框架。

---

# 四、外部会话同步与引擎扩展性

## 4.1 P0　观察器与执行器之间存在状态所有权竞态

### 问题 A：手动同步可能提前消费新回复水位

**源码依据**

- `internal/observer/providers.go:404–448`
- `internal/observer/observer.go:169–194,269–300`
- `internal/api/server.go:863–869,876–887`

某些引擎允许 `Running=true` 和 `ReplyCompleted=true` 同时成立。

两条路径的处理发生了分歧。

| 状态 | 后台轮询 `poll` | 即时同步 `SyncMissionNow` |
|---|---|---|
| 已有历史基线，出现新的定稿回复，运行标记尚未清除 | 可以发布 | 跳过发布，但更新基线 |
| 下一轮轮询看到相同水位 | 已发布，正常去重 | 可能因基线相同而跳过 |

因此，当用户恰好在定稿后、引擎状态转为空闲前手动同步，后续自动轮询可能不再将这条回复写入聊天，直到另一次即时同步等操作补回。

**建议改法**

提取纯函数统一判断是否发布、是否静默推送、是否推进水位。输入包括同步来源、已有基线、运行状态、定稿状态以及派发占用状态。

**风险与取舍**

首次观察只建立基线、手动绑定后静默补入、正常新增回复推送，这三类行为仍然需要分别保留。

`internal/observer/observer_test.go:760,910` 已分别覆盖即时同步和运行中定稿，但未见上述交错的组合测试。

### 问题 B：观察器可能清空正在执行的新 turn

**源码依据**

- `internal/observer/observer.go:148–188`
- `internal/core/gates.go:1971–1988`
- `internal/core/observer.go:283–293,356–362`
- `internal/core/lease.go:56–61`

观察器先调用 `HasActiveDispatch`，随后进入 Hub 写事务。两者之间仍然存在时间窗口。

如果同一个原生会话在窗口中被本机派发重新激活，session ID 和 nativeRef 仍可能相同。观察器的写入检查可以通过，随后将 `ActiveTurnID` 清空并写为 idle。

**实际痛点**是正在执行的任务可能被错误标记为空闲，下一次写租约续订也可能失败。

**建议改法**是在观察写事务中再次核验观察时的会话版本及执行所有权，不能只依赖 Manager 事务外的布尔检查。

**风险与取舍**是增加少量条件判断。应区分真正由外部观察的会话和系统内部合法会话，避免粗暴拒绝所有具有 turn 的状态变化。

### 问题 C：派发完成回调没有区分终报是否成功

`internal/adapter/manager.go:265–269` 的注释声明回调发生于终报提交之后，但 `:373–381` 实际通过无条件 defer 调用。

`OnDone` 在 `:1010–1019` 遇到最终报告写入失败会直接返回，随后仍可进入完成回调。`internal/observer/observer.go:309–335` 会读取当前水位并更新基线。

**痛点**是终报没有进入聊天，却可能被观察器视为已经处理。

**建议**让完成回调携带明确结果，区分未开始、已运行但终报未提交、终报已提交，并携带对应会话身份。

**取舍**是修改一处内部回调契约。仍要保留当前完成回调先于执行占位释放的顺序，防止重复报告。

---

## 4.2 P0/P1　引擎横切已经产生实际行为分歧

### 当前引擎注册分布

| 能力 | 源码依据 |
|---|---|
| Runner 注册 | `cmd/pigeond/main.go:290–300` |
| 执行别名 | `internal/adapter/manager.go:208–238` |
| 模型能力目录 | `internal/adapter/catalog.go:188–205` |
| 会话发现 | `internal/discovery/discovery.go:163–170` |
| 项目发现 | `internal/discovery/discovery.go:314–322` |
| 外部观察 | `internal/observer/providers.go:164–175` |
| 历史读取 | `internal/observer/history.go:217–236,284–305` |
| 遥测别名及注册 | `internal/telemetry/provider.go:46–58`、`cmd/pigeond/main.go:626–650` |
| 额度注册 | `cmd/pigeond/main.go:585–604` |
| Swift 派发、绑定、目录、角色配置 | `State/ComposerRouting.swift:51–60`、`UI/BindSessionSheet.swift:3–10`、`State/PigeonStore.swift:1789–1801`、`UI/RoleManagementView.swift:11–29` |

以下 Swift 源文件的相对路径均以 `apple/Packages/PigeonKit/Sources/PigeonKit/` 为起点，测试文件以 `apple/Packages/PigeonKit/Tests/PigeonKitTests/` 为起点。

### 已核实的别名差异

| 输入标识 | Swift 可派发 | Go Runner 可解析 | Observer 可解析 | 额度具体实现 |
|---|---|---|---|---|
| `agy` | 是 | 是 | 是 | 是 |
| `antigravity` | 是 | **否** | 是 | 否 |
| `dsh` / `dsf` | 是 | 是 | 是 | 是 |
| `deepseek` | 否 | 否 | 否 | 是 |
| `mcode` / `m4` | 是 | 是 | 是 | 是 |
| `minimax` | 否 | 否 | 是 | 是 |

这里 `antigravity` 是明确的跨端不一致。

`WorkspaceDispatchTests.swift:899–916,1020` 甚至已经把它作为可派发的正例固定下来，而 Go 仅把 `dsf`、`m4` 归一化，最终可能走到 `internal/adapter/manager.go:437–439` 的 `ENGINE_NOT_READY`。

默认角色使用 `agy`，所以该问题主要影响旧配置或自定义角色。

`deepseek`、`minimax` 等差异则需要保留能力维度。能读取额度不代表具有执行能力。

### 建议架构

**建议统一引擎身份与能力描述，继续分离各项能力实现。**

```text
                 cmd/pigeond
              静态引擎装配与能力表
                       │
        ┌──────────────┼──────────────┐
        │              │              │
     执行与目录      只读会话能力       运行统计
     Runner        Discovery         Quota
     Catalog       Observer          Telemetry
                   History
        │              │              │
        └──────────────┼──────────────┘
                       │
              中立 protocol 数据契约
                       │
                   PigeonKit
```

每个引擎明确声明以下信息。

- 标准标识和按能力区分的兼容别名。
- 是否支持执行、发现、绑定、续接、历史、额度和遥测。
- 模型、推理程度、图片与附加目录支持情况。
- 独立的具体实现或装配工厂。

现有 `internal/adapter/adapter.go:74–104` 已有 `Runner.Capabilities()`，`internal/protocol/workspace.go:5–30` 已有 `EngineCatalog`。这两者是很好的演进入口。

目前生产代码中未找到对 `.Capabilities()` 的实际调用，两套能力描述尚未真正连通。

**风险与取舍**

不建议设计一个拥有十几个方法的万能 `Provider` 接口。只接入额度的新引擎不应该被迫实现执行、历史和会话读取。

新引擎理想的接入成本应该是一个身份声明、所需能力实现，以及一组契约夹具。`core`、`store` 不应发生修改。

---

## 4.3 P0　会话遥测可能匹配到错误会话

这是本次评审中另一项有明确源码反例的问题。

**源码依据**

- `internal/telemetry/provider.go:60–70,174–180,447–466`
- `internal/telemetry/codex.go:65–71,89–128`
- `internal/api/server.go:507–546`

即使请求已经提供完整 UUID，`candidateMatchesSession` 在完整匹配失败后，仍允许截取前八位进行子串匹配。候选文件按修改时间倒排，再取第一份可用记录。

构造两个会话即可说明问题。

```text
会话 A    完整 ID 不同，前八位相同，较早更新
会话 B    完整 ID 不同，前八位相同，较晚更新

请求 A 的遥测
    ↓
B 也通过短前缀匹配
    ↓
优先读取 B
    ↓
API 将返回结果标注为 A 的 session ID
```

Swift 的 `State/PigeonStore.swift:193–207` 虽然会检查 session ID，但无法发现服务端已经完成的错误重新标注。

**痛点**是角色健康度、上下文占用及压缩次数可能串会话。现有证据不能证明发生了正文泄漏。

**建议改法**

完整引用严格匹配完整身份。确实只有短引用时，须保证候选唯一，否则返回 `unavailable`。

**取舍**是部分原先依靠模糊匹配显示的数据会变为不可用，但可信度更高。

`internal/telemetry/telemetry_test.go:684–716` 使用了不同前缀的两个会话。`internal/api/api_test.go:1870–1894` 使用精确映射的替身。两者都无法发现这个组合问题。

---

## 4.4 P1　引擎变更与已绑定会话身份没有明确关系

**源码依据**

`internal/store/schema.go:60–75,180–183`、`internal/core/roles.go:161–185`、`internal/core/observer.go:76–98`、`internal/core/sync.go:431–443`。

会话保存 nativeRef 和 slot，具体引擎身份在读取时通过当前角色配置解析。角色引擎可以原位修改。

`UI/MissionChatView.swift:983–988,1971–2002` 同样可能取出旧会话引用，再与当前角色引擎组合派发。

**痛点**是修改角色引擎后，旧引用可能被另一家引擎解释，造成观察失败、历史不可读或续接异常。

**建议**明确两类变更策略。

- 同一引擎家族的别名迁移，允许保留绑定。
- 跨引擎家族变更，明确提示重新绑定，或者保存绑定时的中立引擎家族标识。

**取舍**是后者可能涉及 schema 演进。因此先补行为测试并确定产品语义，不在第一轮纯重构中清理旧会话。

---

## 4.5 本地存储读取是否应该抽公共工具包？

**结论：部分值得，不能一锅端。**

| 候选能力 | 建议 | 依据与取舍 |
|---|---|---|
| immutable SQLite 打开 | 值得共享 | `discovery/discovery.go:1744` 与 `observer/providers.go:328` 存在高度相似实现，仅允许这两个只读模块使用 |
| 原生会话身份匹配 | 优先统一规则 | `observer/providers.go:613–674` 与 `telemetry/provider.go:60–70` 已出现精确度分歧 |
| 有界 JSONL 扫描、取消 | 可提取小工具 | 保留各模块的最大读取量、顺序和隐私约束 |
| zstd 解压 | 可以共享受限机制 | `discovery/discovery.go:1583`、`observer/providers.go:846`、`telemetry/dsh.go:170` 的读取目的和预算不同 |
| 原始会话内容缓存 | 暂不共享 | 遥测无需取得完整聊天正文，额度更不需要 |
| provider 默认目录 | 在装配层统一配置语义 | `cmd/pigeond/main.go:283–310,351–359` 的目录覆盖没有一致传给 observer，不能未经确认扩大观察范围 |

第一步先使用相同的匿名测试夹具验证不同读取器。确有重复维护成本后，再提取无领域依赖的小工具。

---

# 五、前后端隐式契约与静默退化风险

## 5.1 P0　其他设备可能看到新消息，却没有同步到最新议题版本

**源码依据**

- `internal/core/commands.go:427–444`
- `internal/core/sync.go:520–554`
- `State/PigeonReducer.swift:182–191,396–405`
- `State/PigeonStore.swift:1136–1146,1595–1602,2068–2071`

服务端成功发布人类备忘后会增加 `mission.rev`。命令回执包含新版本，但广播的 `message.appended` 投影只包含消息，事件的 `entity_rev=1` 对应消息本身。

Swift 收到消息事件时只更新消息，只有发起设备处理命令回执时才更新议题版本。

因此可以推导出：

```text
Mac 与 iPhone 均持有议题 rev=10
Mac 发送备忘，服务端 rev=11
iPhone 收到备忘，议题 rev 仍为 10
iPhone 此时发送下一条指令
服务端返回 STALE_REV
```

期间如果有其他事件触发快照刷新，这个窗口会消失。

**实际痛点**是客户端看上去已经同步，下一次操作却被拒绝，给用户造成偶发发送失败的感受。

**建议改法**

- 在相关事件投影中增量增加 `mission_rev`。
- 回执与事件均按同一 stream 下的版本单调合并。
- 兼容旧事件时合并安排一次快照刷新。

**风险与取舍**

必须保留服务端乐观并发检查。收到 `STALE_REV` 后不应自动以新版本盲目重放审批或派发。

---

## 5.2 P1　消息显示语义依赖中文文案

| 契约 | Go 依据 | Swift / APNs 依据 | 退化风险 |
|---|---|---|---|
| `【外部会话同步】` | `internal/core/observer.go:14–17,204–209` | `Models/MessageSemantics.swift:314,391–400` | 修改前缀后外部同步徽标消失 |
| `执行失败` | `internal/core/gates.go:2281` | `Models/MessageSemantics.swift:334–345` | 失败回复可能显示为完成 |
| `…全文见只读产物卡` | `internal/adapter/manager.go:975–1005`、`internal/core/observer.go:324–332` | `UI/MissionChatView.swift:2048–2059` | 两个生产端分别维护降级文案，后续容易不一致 |
| `handoff_dispatch\|...` | `internal/core/gates.go:536–544,568–584` | `UI/HandoffDispatchGateCardView.swift:7–63` | 元数据格式变化可能导致权限或目标展示退化 |
| 默认 objective 字符串 | `internal/core/gates.go:409,1422–1425` | `Models/MessageSemantics.swift:316–319,347–353` | 内部机器标识重新暴露到界面 |

这里有两个需要特别区分的事实。

第一，Swift 当前通过 `artifact_ids` 展示产物，不依赖“全文见只读产物卡”这句话解析产物。这条已有的结构化设计应该坚持。

第二，`internal/core/hub.go:372–389` 对外部回复使用 `Contains`，Swift 使用 `hasPrefix`。普通回复正文中仅仅引用外部同步标记，就可能出现推送分类与聊天分类不一致。

### 建议

给 `report.done` 增加向后兼容的可选业务字段，例如：

```json
{
  "kind": "done",
  "outcome": "任务结果文本",
  "artifact_ids": [],
  "outcome_status": "failed",
  "origin": "runner",
  "truncated": false
}
```

服务端负责生成状态和来源。Swift 与 APNs 使用结构化字段，旧记录继续使用现有前缀兼容。

审批卡则优先提供独立的 `target_slot`、`permission_tier`、`session_mode` 等展示字段。Swift 已有相当一部分兼容解析能力。

**取舍**是需要维护一段双格式兼容期。审批执行权限必须继续以服务端持久化 payload 和 subject 校验为准，不能由显示字段反向决定。

---

## 5.3 P1　枚举、可选值与阈值的契约缺少统一验证

| 契约 | 源码依据 | 当前问题与建议 |
|---|---|---|
| 推理程度 `efforts` | `internal/adapter/catalog.go:363–368`、`internal/protocol/workspace.go:5–10`、`UI/MissionChatView.swift:911–925`、`Models/PigeonModels.swift:428–459` | Go 的 `omitempty` 将显式空数组省略，Swift 两处通过具体引擎名恢复语义。应统一为一个纯函数，后续引入明确的模型级能力字段 |
| 门禁状态 | `internal/protocol/sync.go:80–100`、`Models/MessageSemantics.swift:132–176` | `isResolved` 由 `!isPending` 推断，新增未知状态可能被当作已结束。保留 unknown 显示与禁用操作的安全降级 |
| 图片数量及大小 | `internal/core/gates.go:1307–1313`、`internal/core/artifact.go:22`、`State/PigeonStore.swift:1572–1575,1821` | 双端分别维护 4 张、10 MiB。至少使用共同的边界夹具 |
| 指令长度 | `internal/core/gates.go:22,1433–1436`、`internal/protocol/workspace.go:101–104`、`State/PigeonStore.swift:1563–1575` | 服务端按 32 KiB 限制，客户端该入口缺少相同字节预检。应使用 UTF-8 字节数提供即时反馈 |
| 产物预览 | `internal/core/sync.go:21–22,187–196`、`UI/ArtifactPreviewSheet.swift:11–12` | 256 KiB 默认、1 MiB 上限重复维护。已有边界测试，应增加跨端一致性验证 |
| 历史窗口 | `internal/observer/history.go:25–28`、`UI/SessionHistorySheet.swift:21,194,264` | 默认 40、最多 100 两端硬编码。客户端可以保留交互步长，服务端返回实际限制 |
| 提案数量 | `internal/adapter/proposal.go:10,31–61`、`Models/MessageSemantics.swift:447–475` | 两套 Markdown fence 解析器均限制三条，适合共用同一套输入输出案例 |

值得肯定的是，上下文健康度已经采用了更好的模式。

`internal/protocol/telemetry.go:23–34` 负责 60%、80% 和压缩次数分档，`State/HumanPresentation.swift:317–339` 负责显示等级与解释。建议继续让服务端掌握业务分档，客户端负责表现。

---

# 六、三端 SwiftUI 架构与性能

## 6.1 P0　发送过程中存在可变 UI 状态污染

这是我认为客户端最应优先修复的行为风险。

**源码依据**

`UI/MissionChatView.swift:865–894,1129–1145,1592,1669,1920–2011`。

发送角色任务时，代码在上传前捕获了角色、会话、模型、推理程度和图片，但权限在逐张异步上传结束后重新读取。

```text
选择角色 A，权限为只读
    ↓
点击发送，开始上传图片
    ↓
用户切换到角色 B，权限为工作区读写
    ↓
图片上传完成
    ↓
派发目标仍是 A，权限却读取当前选中的 B
```

`State/PigeonStore.swift:1595–1605` 会将这一权限原样写入命令。

此外，在等待网络回执期间输入的新草稿，可能被 `MissionChatView.swift:1958,2007–2010` 的成功回调清空。

**实际痛点**是用户点击发送时的意图与最终命令可能不一致。该风险不等同于已经证明绕过服务端审批。

**建议改法**

将发送动作分成两个阶段。

```text
用户点击发送
    ↓
一次性冻结 ComposerIntent
    missionID / slot / provider / permission
    nativeRef / model / effort / prompt / images
    submissionID / draftRevision
    ↓
上传附件与派发
    ↓
仅在提交身份及草稿版本仍然匹配时清理内容
```

**取舍**是增加一个小型不可变值对象和提交状态机，但能把高风险逻辑从 SwiftUI 生命周期中分离出来，也允许用户继续编辑下一条消息。

---

## 6.2 P1　PigeonStore 已经成为过宽的状态广播中心

已核实 `State/PigeonStore.swift` 共 **2,181 行，44 个 `@Published` 属性**。

它同时管理连接、配对、事件游标、议题、消息、角色、工作区、附件、遥测、额度、APNs 和导航状态。

### 实际性能压力点

| 源码依据 | 压力来源 | 建议与取舍 |
|---|---|---|
| `State/PigeonStore.swift:42–87,1026–1038` | 心跳同样写入连接状态和同步时间，所有观察整 Store 的视图都可能收到失效通知 | 将连接与时间状态独立观察，避免无变化赋值 |
| `UI/MissionChatView.swift:100–127,2122–2140` | 主聊天页与每个 MessageRow 都观察完整 Store | 行视图接收不可变展示数据以及必要的动作闭包 |
| `UI/MissionChatView.swift:153–157,2063–2107` | 每轮计算遍历消息，并按消息线性查找 session，最坏约为 O(M×S) | 按 session ID 建索引，缓存按议题生成的可见消息投影 |
| `UI/MissionChatView.swift:168–176,357–359` | 议题遥测刷新键包含全局 highWater，其他议题事件也会触发刷新 | 改为按议题会话版本及相关事件刷新，合并重复请求 |
| `UI/MissionChatView.swift:1422–1429,1474–1504`、`UI/Components.swift:195–209` | 图片读取、解码和多轮 JPEG 压缩可能占用交互线程 | 将文件读取和可安全后台执行的图像处理移出主线程，保留平台对象的线程约束 |

上述是静态可见的压力来源，尚未通过 Instruments 证明已经造成掉帧。

当前 `LazyVStack` 和 `UI/MarkdownMessageView.swift:239–257` 的有界 Markdown 解析缓存值得保留。

## 6.3 P1　断网重连已有良好基础，但刷新结果缺少统一仲裁

`State/PigeonStore.swift:733–797,843–896` 已经具备同步代际、取消、退避、游标追赶与待补刷机制。这些都应保留。

问题集中在以下三个位置。

| 源码依据 | 实际风险 | 建议 |
|---|---|---|
| `State/PigeonStore.swift:901–908,2112–2124`、`State/PigeonReducer.swift:52–75` | STALE_REV 触发的独立刷新任务可能较晚返回旧快照，覆盖新状态，而游标仍然保持较新位置 | 按配对代际、stream 和资源请求序号验证刷新结果 |
| `State/PigeonStore.swift:873–895,985–1002` | 手动刷新与事件补刷共享 Set，旧请求的成功可能清除较新失败留下的待刷新标记 | 每议题合并在途请求，只有满足最新刷新要求的成功结果才能清除 pending |
| `State/PigeonStore.swift:944–959`、`internal/core/sync.go:300–352` | 历史固定拉取最新 100 条，断线积压超过窗口时，游标追平不能保证所有缺失报告正文已经补齐 | 明确最近窗口语义；若要求完整补刷，增加向前分页或按缺失消息 ID 补取 |

最后一点属于产品能力边界，数据库里的历史记录并没有因此被删除。不能直接通过把默认窗口从 100 调到 500 就宣称解决完整补刷问题。

---

## 6.4 推荐的客户端拆分结构

目前 `UI/MissionChatView.swift` 共 **2,842 行，20 处 `#if` 条件编译入口**。

建议采用以下演进结构。

```text
PigeonKit
├── Models
│   ├── 协议模型
│   └── 消息语义与兼容解析
│
├── State
│   ├── PigeonStore              保留现有公开门面
│   ├── PigeonReducer            保留纯状态转换
│   ├── ConnectionCoordinator    配对、重连、事件循环
│   ├── MissionRefreshCoordinator 快照、消息补刷
│   ├── TelemetryStore           遥测与额度缓存
│   ├── WorkspaceStore           发现、绑定、会话历史
│   └── ComposerState            输入、发送意图、提交状态
│
└── UI
    ├── MissionChatView          页面组合
    ├── MissionHeaderView
    ├── MissionTimelineView
    ├── MessageRow
    ├── MissionComposerView
    ├── MissionTelemetryView
    └── PlatformImagePicker
```

### 是否应该迁移到 `@Observable`？

**可以局部采用，暂不建议全量迁移。**

最低系统版本已经允许采用 Observation。真正决定收益的是观察粒度。如果仍然把整个 `PigeonState` 作为单一共享属性，简单替换宏无法解决全部刷新问题。

建议顺序：

1. 先把输入草稿、上传状态、弹窗和滚动任务留在局部状态。
2. 抽出遥测、额度等高频且相对独立的观察对象。
3. 让消息行只读取必要的展示模型。
4. 在独立子模块中试用 `@Observable`，确认收益后再决定后续迁移。

`UI/PigeonRootView.swift:32–40` 已经按 Mac、常规宽度和紧凑宽度划分导航外壳。这个结构应该继续使用，平台差异集中在导航、输入设备、图片选择和窗口行为，不要复制三套聊天业务。

---

# 七、可测试性与精准修 Bug 诊断

## 7.1 已有测试体系值得肯定

Pigeon 已具备多层测试基础，并非只能依靠重型端到端测试。

- `internal/core/ask_gate_test.go:299,410` 已覆盖并发审批、一次消费和幂等重放。
- `internal/core/lease_control_test.go:25,83,175` 已覆盖租约互斥、急停和恢复。
- `internal/adapter/adapter_test.go:2385,2516,2609,2686` 已覆盖运行中冲突、续租、取消和热重载。
- `internal/observer/observer_test.go:585,760,842,910` 已覆盖派发避让、即时同步、定稿发布。
- `PigeonReducerTests.swift` 和 `PigeonStoreTests.swift` 已覆盖大量协议与状态转换。
- `NetworkResilienceTests.swift:104,165,272,340` 已覆盖重试、401、心跳超时和网络切换。

问题主要出现在**模块分别正确，组合后行为不一致**的场景。

## 7.2 最值得补充的细粒度机械守卫

以下为建议测试清单，本轮未新增或执行。

| 优先级 | 建议测试 | 现有测试未充分覆盖的条件 | 核心断言 |
|---|---|---|---|
| P0 | 延迟派发与 Stop/Rearm | hook 尚未登记时急停并恢复 | 旧 operation 的 Runner 启动次数为零 |
| P0 | 同时到达的两个写任务 | 双方均尚未开始执行 | 正常可执行条件下恰好一个获得占位 |
| P0 | 超过 TTL 的续租 | 相同 owner、相同 turn、租约已过期 | 不自动获取新 fence，执行进入取消 |
| P0 | 外部观察与重新派发 | 最后一次 active 检查后切入新执行 | 新 turn 不被旧观察结果清空 |
| P0 | 手动同步与运行中定稿 | Running 和 ReplyCompleted 同时为真 | 新回复最终写入恰好一次 |
| P0 | 最终报告写入失败 | Runner 成功、Hub 回写失败 | 不误消费观察水位，不创建转派提案 |
| P0 | 发送过程中切换角色 | 上传挂起后修改目标与权限 | 原命令所有参数仍来自同一次点击 |
| P0 | 双设备消息版本同步 | A 发消息，B 只收到事件后立即发送 | B 使用正确的议题版本 |
| P0 | 同前缀会话遥测 | 两个完整 UUID 前八位相同 | 精确读取目标或返回不可用 |
| P1 | 乱序快照与刷新 | 第二个请求先返回 | 最新状态不倒退，pending 不误清除 |
| P1 | 引擎能力矩阵 | 旧别名、未知引擎、只有额度能力 | Go 与 Swift 对每项能力的判断相同 |
| P1 | 滚动与输入状态机 | 切换议题、快速追加、取消延迟校准 | 旧任务不影响新议题，输入不丢失 |

### 建议采用的测试技术

- Go 使用可控时钟、channel 屏障和现有 fake Runner。
- Swift 使用现有 Transport 注入、可控异步返回及独立纯函数。
- 跨端使用同一批脱敏 JSON 样本，由 Go 编码验证和 Swift 解码验证共同消费。
- 并发时序测试尽量避免依赖 `Sleep` 猜测执行顺序。

当前 `State/PigeonStore.swift:122–130` 已经提供 HTTP、WS、TokenStore、网络监控等注入点，无需引入第三方测试框架。

## 7.3 哪些 Bug 现在修起来过重？

有三个可以直接从源码及历史提交看出的例子。

| 场景 | 现有证据 | 降低修复成本的方法 |
|---|---|---|
| 推理程度选项 | `686bfab` 后又有 `d60a442` 修正省略字段语义；`WorkspaceDispatchTests.swift:2376–2446` 测一个选项规则需要构造 Store、模拟 WS 并实例化 View | 提取纯粹的模型能力解析函数，使用表驱动测试 |
| 推送进入聊天及消息补刷 | `686bfab`、`efe3f59` 涉及 Store、聊天页及测试 | 将刷新协调、游标与 pending 的转换独立测试 |
| 聊天滚动 | `4a9b107` 同时涉及聊天页、Markdown 解析和测试；`MissionChatScrollTests.swift:19–81` 主要验证滚动计划 | 保留已有 Tracker，进一步提取 `MissionChatView.swift:825–843` 的任务调度、取消与延迟校准 |

另有一个很典型的维护成本信号，提交 `bce9755` 专门为了脱敏守卫调整 Swift 测试写法。这说明部分基于源码文本的守卫已经产生额外维护负担。

这些记录能证明相关功能发生过多次调整，不能单凭提交历史断定所有问题都具有相同根因。

现有重型集成测试仍然值得保留。`internal/api/e2e_test.go:65–84`、`internal/mcp/e2e_test.go:69–85` 和 `IntegrationHarness.swift:99–106` 会真实构建并启动服务，适合作为发布前闭环验证。日常修复则应先有能精准命中问题的轻量测试。

---

# 八、分阶段演进路线

建议将重构分成小批次，每批明确区分**纯结构移动**与**有意改变行为的 Bug 修复**。

## P0　先锁定高风险契约，再修具体问题

| 批次 | 解决痛点 | 建议切分 | 零回归与机械验收 |
|---|---|---|---|
| P0-1 | 关键交错缺少测试 | 补受控并发、双设备、遥测身份、发送意图测试 | 先记录基线行为及预期失败，仅增加测试能力 |
| P0-2 | Stop、并发占位和续租 | 三个独立修复提交 | 旧任务不恢复、正常写任务只接纳一个、失效 fence 不续授 |
| P0-3 | 外部同步水位和所有权 | 分开修复水位决策、事务内身份检查、完成回调 | 不漏报、不重复、旧观察不覆盖新 turn |
| P0-4 | Swift 发送意图和跨端版本 | 先冻结发送参数，再独立修复事件版本投影 | 权限不漂移、新草稿保留、双设备版本一致 |
| P0-5 | 引擎别名与遥测身份 | 分别修复执行别名和完整会话 ID 匹配 | 不扩大未知引擎权限，不串会话 |

P0 涉及的行为变化都应有对应的失败案例。不要在这阶段同时做大规模搬文件或重命名。

## P1　降低耦合与日常维护成本

| 批次 | 建议切分粒度 | 保持行为的方法 | 机械守卫 |
|---|---|---|---|
| P1-1 现代化 archguard | 按依赖、中立性、网络、Apple、隐私拆守卫 | 新旧守卫并行验证后再替换旧规则 | 禁止依赖负例、observer 只读、API 鉴权、脱敏 |
| P1-2 拆分 Go 巨型文件 | 同包移动函数，每次一个职责 | 不改函数签名、SQL、调用顺序、错误码 | 原有单元测试、全量 race 和架构守卫 |
| P1-3 统一引擎能力表 | 装配层静态注册，沿用 EngineCatalog | 先精确表达当前能力差异，旧客户端保留回退 | 四家引擎及未知引擎的能力矩阵 |
| P1-4 收敛协议语义 | 可选字段增量扩展 | 新客户端读新旧两种格式，旧客户端继续正常显示 | 共用 JSON 样本、旧记录回放、APNs 脱敏 |
| P1-5 拆分 SwiftUI | 先 Composer、Timeline、MessageRow，再提取子 Store | 保留 PigeonStore 门面和现有公开入口 | 纯函数、状态机、三端编译、关键交互回归 |
| P1-6 明确生命周期 | 角色刷新串行合并、普通退出与热重载统一收尾 | 每个副作用明确同步顺序及失败策略 | 可控慢回调、乱序角色变化、带执行任务退出 |

## P2　有实际需求或测量证据后再实施

| 候选方向 | 进入条件 | 取舍与验收 |
|---|---|---|
| 公共只读数据源工具包 | 多个模块重复修复同一解析或读取问题 | 只提取已证明相同的机制，验证不扩大访问能力 |
| 局部迁移 Observation | 视图失效频率或主线程耗时确有改善空间 | 对比迁移前后视图更新次数、输入延迟和滚动表现 |
| 完整聊天历史分页 | 用户需要追溯超过现有窗口的历史 | 增加兼容分页，验证顺序、去重、删除与断线补刷 |
| 会话绑定身份持久化 | 跨引擎更换角色成为实际需求 | 单独进行 schema 迁移与历史数据兼容验证 |
| 投影缓存和会话索引 | 长聊天及多会话测量证明瓶颈 | 保持投影结果逐条等价，验证缓存失效边界 |

---

# 九、明确不要折腾的地方

以下是我会明确反对的重构方向。

| 不建议实施 | 理由 |
|---|---|
| 微服务化、拆多个常驻进程 | 当前本机单用户控制中心没有足够的分布式需求 |
| 引入 Redis、Kafka 或通用消息中间件 | 现有 SQLite 持久事件、UDS 和 WS 已构成有效闭环 |
| 重写 SQLite 存储层或引入 ORM | 现有短事务、显式 SQL 和 fence 约束具有较高审计价值 |
| 把所有服务抽象成接口 | 增加跳转层级，优先在外部 I/O、时钟、执行器和异步边界保留接口 |
| 构建动态插件系统 | 四家引擎阶段采用编译期静态注册足够 |
| 统一所有引擎的原生会话解析器 | 不同引擎对定稿、压缩、历史和会话来源有不同事实定义 |
| 全量迁移 SwiftUI 状态框架 | 当前 Reducer 和依赖注入已有良好基础，局部治理更可控 |
| 立即引入全套协议代码生成 | 先用共享契约样本解决已经出现的语义分歧 |
| 为所有文件设置强制行数上限 | 容易出现机械拆分，实际耦合依旧 |
| 用通用事件总线替换所有 Hooks | 可能进一步隐藏取消、审批和派发之间的因果关系 |

---

# 十、最终裁决

Pigeon 当前最值得投资的三个架构方向依次是：

1. **执行生命周期可验证。** 每次派发、取消、续租、终报和外部观察，都能够回答当前谁拥有执行权、哪一代授权仍有效。
2. **引擎能力集中描述。** 新增引擎时只需要实现它真正具备的能力，避免同时修改多个互不知情的注册表和客户端判断。
3. **客户端状态按职责隔离。** 保留共享 PigeonKit 与 Reducer，让输入、滚动、刷新和遥测能够独立修改、独立测试。

建议以后每次架构调整都用三个问题验收。

- 新接入第五家引擎，能否保持 `core` 和 `store` 零修改？
- 修复一个消息发送或滚动 Bug，能否通过一个小范围状态机测试准确复现？
- 修改推送、额度或遥测，能否机械证明不会影响审批、急停和执行授权？

当这三个问题都能得到稳定肯定的答案，Pigeon 的架构灵活度、低耦合和精准修 Bug 能力就有了真正可验证的提升。

**本次结论建议启动渐进式治理，优先执行 P0，再进行 P1 结构拆分。无需重写现有架构。**

本报告为只读评审结果，所有修复与新增测试均为建议，尚未实施。并发风险的实际发生频率、三端掉帧情况以及各项修复后的回归结果仍待后续授权验证。