# herdr/
> L2 | 父级: /CLAUDE.md

成员清单
actions.go: Herdr Workspace/Tab/Pane/Agent 的权威 mutation RPC 适配器；支持 workspace.move、tab.move、pane.swap、pane.move、pane.resize、pane.zoom 显式 mode（toggle|on|off，live schema PaneZoomMode）、pane.release_agent（ReleaseAgent：pane_id+source+agent，live schema PaneReleaseAgentParams；客户端撤除 agent 条目的唯一通道）
actions_contract_test.go: SplitPane RPC 与 mutation → snapshot 时序契约；ZoomPane 显式 mode 线格式与非法 mode 本地拒绝契约
reorder_contract_test.go: Workspace/Tab/Panes 排序、跨 Tab 移动与分栏调整 RPC 的 method、字段、回读与输入校验契约
herdr.go: Herdr Manager（TerminalObserveCommand：只读 `terminal session observe <id> --cols --rows` 的子进程命令，给手机 Remote Host 用——自带栅格、与桌面 controller 并存、不 takeover；与 attach 共用 herdrChildArgs 环境包装）、PATH/常见安装位置优先的 CLI 发现（env → PATH → 安装位置 → 登录 shell）及受限时 session list（6 秒）；RunCLI 是应用侧唯一的 CLI 一次性调用入口（runCLIEnv 是其 env 覆盖内部门），ErrCLINotFound 是“没装 Herdr”的哨兵；MinSupportedProtocol 与 ErrProtocolTooOld 是协议兼容门（pingRPC/ping 分离，EnsureRunning 遇旧存活服务器绝不二次拉起），ProbeRuntime 把会话 socket 的活体身份暴露给设置页；UpgradeRuntime(ctx, session) 跑 `herdr update --handoff` 后回 ping 验证，旧服务器若活着经 `server stop`（sessionEnv 以 HERDR_SESSION 定域）请下台，升级语义全归 Herdr CLI；普通 `herdr update` 因安装目录不可写失败时（updateNotWritable 认 CLI 原话），自动经 RunAuthorizedUpdate 走系统授权（Linux pkexec --disable-internal-agent / macOS osascript administrator privileges，GUI 不经手凭据）在原位完成升级；仅当授权也被拒或无授权代理才返回 ErrUpdateNotWritable，由界面给 UpdateAsRootCommand（sudo herdr update --handoff）终端出路
instances.go: Session 列举与实例身份的解析、管理
instances_test.go: Session 实例发现与边界回归
locale.go: WithUTF8Locale——没有任何 locale 变量时给 Herdr 服务端与 attach 客户端环境补 LANG=en_US.UTF-8（Dock 启动的 App 没有 LANG，面板 shell 跑 C locale，中文粘贴乱码）；已有的原样保留
locale_test.go: 空环境补 LANG、用户自己的 locale（含非 UTF-8）不动、runtimeEnv 给面板 shell 一个 locale
terminal_env.go: WithoutColorSuppression——去掉 NO_COLOR/FORCE_COLOR/CLICOLOR/CLICOLOR_FORCE 与 TERM=dumb：服务端环境即每个面板的环境，从 Agent shell 经 open 启动的 App 带着它们会让 agy 等 TUI 全黑白；runtimeEnv 与 nativeui.attachEnv 共用
terminal_env_test.go: 开关被丢、真实 TERM/COLORTERM 原样、runtimeEnv 不把它们交给服务端（已变异验证）
rpc.go: socket RPC 请求/响应、超时与交付不确定性边界（`agent.wait` 是长轮询，套接字截止时间 = 它自己的 timeout_ms + 10 s，否则超过 10 s 的等待会在中途失败——跟进队列的轮次边界等待曾因此永不投递，2026-10-31 真机发现）
rpc_timeout_test.go: ping/普通调用/带 timeout_ms 的 agent.wait 的截止时间
ref.go: Herdr runtime identity 归一化
projection.go: session.snapshot 到客户端一次性投影的解码、Splits 分栏与布局结构；pane 命名链 label→title→所属 tab 标题→pane ID（terminal title 里捕获的启动命令永不当名字）；协议门共用 herdr.go 的 protocolError（旧协议错误可被 errors.Is 识别）
projection_test.go: snapshot 数据与 runtime 标识映射回归
bridge.go: SSH Unix socket 转发、远程 RPC 通道生命周期；每台机器一座桥同时转发 API socket 与紧邻的 `<stem>-client.sock`（`herdr terminal attach` 按 API socket 推导 client socket，只转 API 则终端附着不上）；桥骑 sshcontrol.go 的共享连接（已登录时 ssh 把转发交给 master 后退出，关桥要在 master 里 cancel）；ConnectMachine 是设备切换的可取消前半（不碰 shell 状态），CloseBridge(id) 在设备被 Disable/Forget 后收掉该机器的桥（持机器自己的锁，进行中的拨号先落地再关），CloseBridges 在应用退出时全收
sshcontrol.go: Solco 自有 OpenSSH ControlMaster（`~/.solco/ssh-ctl/<12 位 hash>`、ControlPersist=10m）——口令/MFA 只在用户终端里输入一次（signInShell 带 AddKeysToAgent），之后桥与 remoteHome 的非交互调用骑同一条共享连接；MasterLive/CloseMaster/ValidateTarget；FailureKind（auth/host-key/network/server/other）+ ClassifyFailure 把 ssh 原话分成可恢复类，BridgeError 携带类别；Herdr 自己的连接与凭据不碰，Solco 不存任何凭据
sshcontrol_test.go: ControlPath 短、稳定且每目标一条；复用参数绝不创建 master；登录脚本替换死 socket 并留下 master、活 master 原样保留、目标被引号转义；失败分类表与 BridgeError 解包；目标校验；waitForward 的共享连接交接/ssh 失败/超时语义
terminal_task.go: 必须由用户交互完成的三步（machine add / 登录 / Set Up）的唯一交接通道——RunInTerminal 写出自带退出码标记的脚本交给 Terminal.app（`open -a Terminal`），TerminalTask.Result 轮询退出码；StartMachineAdd/StartMachineSignIn/StartMachineSetup；别名原样交给 Herdr（它生成的 ssh 配置 Include 用户 ~/.ssh/config，Port/IdentityFile/ProxyJump 随别名走），Solco 只读退出码、不读终端输出、不存凭据
terminal_task_test.go: Result 读退出码标记、脚本记录退出状态、machine add / Set Up 命令形状、坏目标在打开任何 Terminal 之前即被拒绝
events.go: Herdr 增量事件订阅与投影校正触发
events_test.go: 订阅事件字段与时序的协议回归
launch_transport.go: Agent 启动与无焦点 Tab 创建的安全流程
launch_transport_test.go: Agent 启动事务与远程边界契约
process_info.go: Pane 前台进程元数据适配
process_info_test.go: 前台进程元数据回归
machines.go: 远程机管理及状态入口，启动 machine list 读取 6 秒 deadline、防止阻塞工作区；MachineStates/MachineStatus（`machine status`，Herdr 自己的探测；任一档案出错时 CLI 退出码为 1 但仍在 stdout 打印全部判定，所以有判定就照单全收，不因退出码丢掉其余设备）、Enable/Disable/Rename/RemoveMachine（只传 profile id）、ListAllInstances（本机 Session + 每台已保存机器一个实例）
machines_test.go: 机器配置与状态回归；CLI 退出 1 仍保留全部判定（`TestMachineStatusKeepsTheVerdictsOfAnExitingCLI`，无判定时错误带 CLI 的 stderr）；桥 socket 路径、API/client 双转发（`TestBridgeForwardsCarryTheClientSocketBesideTheAPISocket`）、CloseBridge 只收被点名机器的桥（进程、两个 socket、登记项，不动别的机器）
search_gate.go: 搜索、复制等 Herdr 搜索协议适配
search_gate_test.go: 搜索消息边界回归
retained_history.go: 使用 pane.copy_motion 内容修订号 + pane.get 历史行边界 + pane.selection.read 绝对行选区，只读提取 Herdr/Ghostty 保留的完整纯文本历史；不调用 pane.scroll，不占用 Terminal controller，也不接管持久化
retained_history_test.go: Schema-shaped 协议契约、修订变化拒绝与 opt-in 真机读取验收（只报告字节数和行数，不输出终端正文）
scroll_contract_test.go: Herdr scroll 消息与状态协定
herdr_test.go: Manager/协议基础回归（含 ErrProtocolTooOld 哨兵与 EnsureRunning 对旧存活服务器只 ping 一次、绝不二次拉起的回归）
run_cli_test.go: RunCLI 经解析出的二进制执行、失败时带上 stderr 的回归；UpgradeRuntime 决策表（兼容交接不动 stop、旧服务器存活则 stop、命名 session 定域、无服务器不 stop、更新失败浮出 stderr）
actions_test.go: Herdr 操作基础测试
agent_kinds.go: Manager.AgentKinds——读 `herdr agent start --help` 的 `--kind [possible values: …]`（可启动 agent 种类的唯一来源，版本精确；读不到返回错误由调用方降级）
launch_transport.go: （另）Manager.ShellSettled——启动事务 agent.start 前的更严就绪门：ShellReady + pane.get 无 agent 检测 + 屏幕已画出提示符（rc 文件会拉起辅助进程的慢 zsh，进程表上出生即「就绪」，但 Herdr 要么 agent_pane_busy 拒绝，要么在最初一瞬接受后永不登记 agent——无 name、无 interactive_ready，事务永远验证不过；Herdr 0.9.5 实测）；ShellReady 本身语义不变，供脚本/Hosts 的忙判断沿用
agent_kinds_test.go: 帮助文本解析与不可解析返回 nil
plugin.go: Herdr 插件 CLI 边界——PluginListJSON（`herdr plugin list --json`，插件能力门的唯一数据源）与 Manager.InvokePluginAction（本机 session 内运行一个已声明的插件 action，经 sessionEnv 定域，之后回读权威投影供调用方采纳 Herdr 落点焦点；远程机器实例拒绝、不重试）与 FocusPluginPane（action 在 Herdr 客户端之外调用只开 Tab 不移焦点：按清单声明的 pane 标题在投影里找到它，未聚焦才调 Herdr 自己的 `plugin pane focus`）；HasPluginPane/ForceFocusPluginPane（已打开的插件 pane 只重新聚焦：投影里的焦点可能落后于 Herdr，`plugin pane focus` 对已聚焦 pane 是空操作）
plugin_test.go: plugin list 的 argv、invoke 的 argv 形状与空 id 拒绝、远程实例在触达 CLI 之前即被拒绝的回归
core.go: herdr-core（`hc`，2026-11-14 决议的第二运行时形态）的传输层——实例键 `core/<session>`（ParseRef 给 Ref.Core=true，Session 保留整个键，所以漏判 Core 的 Herdr 专用调用会失败而不是落到同名 TUI session）、CoreSocketPath（HC_SOCKET → XDG_RUNTIME_DIR → /run/user/<uid> → `~/.local/state/herdr-core/<session>/<session>.sock`，与 hc 的默认一致，实测）、CoreRunning（只 dial socket 的被动探测：`hc server status`/`hc ls`/`hc run` 都会拉起 core，所以绝不用它们探测；`hc server stop` 会结束未 `--keep` 的终端，Solco 绝不调用）、ResolveHC、JSON-RPC 2.0 plain 模式 coreCall（跳过 notification 只认自己的 id）、coreSubscribe（events.subscribe → RuntimeEvent{core.event.<type>}，同 Herdr 流一样只作校正触发）、coreAttachCommand（普通 `hc attach <addr>`，core 没有 takeover，最后一个 active viewer 定尺寸；HC_SOCKET 钉在子进程环境里）；Herdr 专用的 EnsureRunning/socketFor/ScrollPane/SendPaneText 等对 core 实例统一返回 ErrCoreUnsupported；mutateAndProject 对 core 实例转入 core_actions.go；solcoSocketPath 是终端 agent 上报用的 hook socket（attach 子进程与 `terminal.run` 的 env 共用）
core_projection.go: core 实例的 Projection——`terminal.list` + 共享的 `herdr-app` 文档（`{spaces:[{id,name,folder,tabs:[{id,name,root}]}]}`，Row/Column/Stack/Block 节点，Herdr app 同样读写它；格式见 herdrdev/herdr-app 的 src/mirror.rs、src/layout.rs）→ Project/Tab/Pane/Layout：权重分行列、stack 取 active 子节点、mod/context/agent 块不是 Pane、已结束终端的块不占位（pruneCoreNode，文档不动）、label 领养的整行也有分割线（id=`<tab>:i`，首次拖动由 ensureCoreTab 写入文档）、hidden 跳过；文档没放置的终端按 `herdr.space`/`herdr.tab` label 领养，其余各成 "Terminals" 的一个 Tab；Agent 状态只认程序经 OSC 7501 报的（error→blocked，idle/done 仅在 `turn > herdr.seen` 时为 done，未上报则无状态）；Layout.Area 取 200×50 格，Splits 为空（无拖拽分隔）；文档里没起名的 Workspace 取文件夹名、Tab 取首个 Pane 的名字；focusCoreProjection 只把刚创建的 Tab/Pane 标为焦点（core 没有焦点，窗口自己保留选择）；读路径不写文档，写在 core_doc.go / core_actions.go；`hc machine add` 的机器终端（地址 `机器/t7`）无标签时按机器成组为 `terminals@<机器>`（`IsOrphanProjectID` 识别全部孤儿空间），标题取终端的 `solco.title` 标签
core_input.go: core 形态的 attachment 之外的输入与进程事实（P2b）——SendPaneText 三种投递：单独的 ETX=`terminal.keys ctrl+c`（Stop），以换行结尾的一行纯文本=`terminal.send`（粘贴后回车，Run 命令按钮；core 在有人未完成草稿或 3 s 内有人键入时自动等待，空闲时 ~0.2 s），其余若每个字符都有键就逐键 `terminal.keys`（手机逐字键入：字母/数字/空格/不带 shift 的标点 `,./-;'=[]\\\``/Enter/Tab/Backspace/Esc；legacy 键盘模式下 `shift+5` 键出 5、非 ASCII 无键，所以 `%`、`(`、`_`、`:`、`"`、中文这类 core 键不出来，一律 ErrCoreUnsupported 而不近似，要靠 core 补一个“只粘贴不回车”的方法才能解）；半行带转义序列、鼠标上报同样拒绝；ShellReady 读 `terminal.get`（live、foreground 组长就是终端自己的程序、该程序没自报状态）；PaneProcessInfo = core 给的前台组长 + 一次本机 `ps` 取同组成员（`npm` 不持端口、其下 `node` 持），已结束的终端读作未测量——服务与忙闲判断沿用同一缝
core_launch.go: core 形态的 Agent 启动与等待（P2b-2）——core 没有 `agent.start`，所以建 Tab（coreLaunchTab/coreLaunchWorkspace）后把 Agent 的命令行（coreAgentRuns：herdr-app defaults/programs.json 的 run 条目副本，不跟用户覆盖）经 `terminal.send` 打进该终端的 shell（shell 仍是父进程，同 TUI 形态；CoreAgentKinds 是 core 能启动的种类）；身份与就绪取两路话：程序自报的 OSC 7501 状态（`terminal.get`）与 Solco hook（脚本以 HC_TERMINAL_ID 指明终端，Shell 经 NoteCoreHook 记入 coreFactStore，启动前 forgetCoreFact 防旧 idle 冒充），coreAgentStatus 折成 Herdr 形状（blocked > idle/done > working > error）；coreAgentInfo/coreWaitAgentState/coreSettled/coreRead/coreSendKeys/coreSendInput 供启动事务与 Chat 用，写出一律 coreCallMutating（回复丢了是 DeliveryUncertainError，只对账不重发）
core_doc.go: `herdr-app` 文档的写侧（2026-11-14 决议 P2）——全程操作通用 JSON（`UseNumber`，不认识的字段/节点原样带过，Herdr app 同样写这份文档）；editCoreDocument 版本 CAS（`doc.set` 的 `conflict` 错误→重读重放至多 4 次，内容没变不写）；splitTerminal/removeTerminal 照搬 app 的 `Node::split`/`remove`（同轴父级里平分目标权重，否则包一层；行列只剩一个孩子即让位，根保留）；ensureCoreTab 把按 label 领养或只放了一部分的 Tab 先写进文档，无 label 的 "Terminals" 聚合从不入文档（ErrCoreUnplaced）；reorderByID、freshCoreID（前缀 + 32 位十六进制，同 app）
core_actions.go: core 形态的 mutation（P2a）——coreMutate 把 Herdr 形的 workspace.create/rename/close/move、tab.create/rename/close/move、pane.split/close 译成 `terminal.run`（带 `herdr.space`/`herdr.tab`/`herdr.seen` label，文档写失败也不丢 Pane）/`terminal.kill` + 文档编辑；先杀终端再删文档节点；resize/zoom/swap/move/rename Pane/release_agent 仍 ErrCoreUnsupported（先于触碰 core 就拒）；返回的投影是重读的
core_doc_test.go: split 同轴/跨轴/根即块、remove 折叠、ensure 领养与部分放置、moveInOrder 的插入位语义、reorder、core 实例的 mutation 不落到 TUI 的纯函数回归
core_projection_test.go: 无文档/label 领养/共享文档布局（权重、hidden、mod 块、unknown 字段）/stack/状态规则/汇总的纯函数回归
core_test.go: 对真实 hc 的回归（含 Run/Stop 输入、shell-ready 与前台进程）（`HC_TEST_BIN=<hc 二进制>` 才跑，全部落在 /tmp 临时 state/socket）：被动探测不拉起 core 且不留 socket、label 领养与 doc.set 后的布局、attach argv 钉 socket 且无 --takeover、Herdr 专用调用拒绝 core 实例、事件到流、mutation 全流程（建 Workspace/分栏/新 Tab/改名/移动/关 Pane·Tab·Workspace，文档未知字段保留、label 正确）、`doc.set` 旧版本的错误措辞被识别、竞争写入重试后两方改动都在
core_launch_test.go: 状态折叠表、种类别名、argv 引号、hook 事实的记忆与遗忘、无命令行的种类被拒；`HC_TEST_BIN` 下对真实 hc：StartAgent 打进 shell（Agent 用 shell 函数代身——用户的 shell rc 可能重建 PATH，真 `claude` 会盖住假的）、hook 一句话使 AgentByPane 有身份与就绪、WaitAgentState 对 idle 返回对 blocked 超时
core_panes.go: core 形态的窗格编排（P2b-3）——pane.resize = 沿方向找最近边界、在其两个邻居间按“容器的占比”挪权重（各至少一对的 1/10，对齐 Herdr 的 0.1–0.9；px 尺寸报 ErrCoreUnsupported；邻居跳过不画的块，coreShowsPane）；pane.swap = 两个块的 content 互换（槽位与尺寸不动）；pane.move = tab/new_tab/new_workspace，源 Tab/Workspace 空了即删，并把 herdr.space/herdr.tab 标签跟上；pane.rename = 终端上的 `solco.title` 标签（空 = 删，回到终端自己的名字）；pane.zoom = `coreZoomStore`（Solco 自己的呈现状态，按 session+tab，Pane 没了或只剩一个就自动取消）；pane.release_agent 只丢 Solco 的 hook 事实。投影的 Layout.Splits：行/列每个边界一条（Rect=整个容器，Ratio=边界位置），UI 的拖拽条与 resize 语义因此与 Herdr 形态一致
core_panes_test.go: 分割线几何（纯）；`HC_TEST_BIN` 下 resize/外边报错/最小占比、swap、rename、zoom、move（新 Tab、回并排、新 Workspace、空 Tab 消失）、release
core_machine_test.go: `isOrphanSpace`/`orphanSpaceFor`（纯）；`HC_TEST_BIN` 下用 `hc machine add --via <脚本>` 把第二个 core 当远端机器：它的 `machine/t1` 终端按机器名成组（`terminals@<机器>`）、读屏/取尺寸/手机 observer 都按原样可达、成组里不允许分栏
core_history.go: core 终端的历史与查找（P2b-3）——只有一个文本读 `terminal.read lines=50000`：ReadPaneRetainedText = 它的全文 + 行数 + 文本的 FNV 哈希当 revision（core 无内容计数器，手机只比较）；CopySearch = 同一读 + 智能大小写（查询含大写才精确）的不重叠匹配，当前项由 `coreFindStore` 按（终端，查询）记，前进/后退循环，条只显示“n of m”所以够用；不留 scrollback 副本，每次重读
core_history_test.go: 匹配/大小写/列按字符数、步进回绕、键映射（纯）；`HC_TEST_BIN` 下 300 行输出的历史含首行、搜索总数与步进
core_observe.go: 手机对 core 终端的只读观察（P3a）——ObserveCoreFrames 在 pty（尺寸取 `terminal.get` 的 cols/rows）里跑 `hc attach --observe`（永不输入、永不改尺寸；core 无论观察者多大都按终端自身栅格出画面，实测 40 与 120 列观察者收到同一串字节，所以它和 Herdr 的 observe 一样只是 Mac 屏幕的左上窗口），把 VT 字节重新封成与 `herdr terminal session observe` 相同的 `terminal.frame` JSON 行（首帧 full、seq 自 1 起、宽高=终端栅格，结束时 `terminal.closed`），Host 的帧泵与手机线协议因此不变；关闭读端或取消 ctx 即结束 hc 子进程；CoreTerminalSize 是终端自身栅格（Host 据此发 `{t:pane}`）；ListLocalInstances＝ListInstances＋运行中的 core（缺 Herdr TUI 不遮住 core），供手机 Host 的实例列表；`creack/pty` 因此是直接依赖
core_observe_test.go: 桌面 attach 改尺寸后观察流继续、CoreTerminalSize 更新（TestCoreObserverFollowsAResize）；非 core 实例被拒；`HC_TEST_BIN` 下对真实 hc：帧含终端画面、首帧 full 且宽高=终端栅格、seq 连续、读端关闭后 hc 子进程退出（`ps -E` 按本次 core 的 HC_SOCKET 计数）、终端被杀得 `terminal.closed`

[PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
