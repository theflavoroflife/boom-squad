# 爆爆小队 Boom Squad

一个 Worms 类回合制炮击游戏。当前范围：**PC / Steam 单平台**（OVERVIEW §0.5）。

设计文档在 [`OVERVIEW.md`](OVERVIEW.md)（当前状态的权威说明）和
[`ARCHITECTURE.md`](ARCHITECTURE.md)（推理过程与落选方案）。
本文件只讲怎么把代码跑起来。

## 两条总纲

1. **模拟是纯函数。只传输入，不传状态。确定性由编译器和 CI 保证，不靠纪律。**
2. **核心玩法路径上，可审查性优先于开发速度。** 传输层、数据库这些地方用成熟工具。

## 跑起来

```bash
cargo run -p sim-dev        # 开窗，看 sim 在跑
cargo run -p sim-dev -- --rules content/rules-example.txt  # 热座试配内容
cargo run -p sim-dev -- --replay match.wrpl  # 打开录像
cargo test                  # Rust 工作区测试
cargo test --release        # 必须和 debug 得到同一批哈希
cargo clippy --all-targets  # 必须零 warning
./scripts/matrix.sh         # 确定性矩阵（这台机器能跑的那 6 格）
./scripts/roomd-gates.sh    # 联机闸表（41 条：21 绿 + 20 必须红），本机约 5 分钟
./scripts/dev-match.sh      # 本机起 gated + matchd，然后用 sim-dev --match 排队（见「撮合」）
cargo run --release -p bot --bin bot-match -- --seeds 8 -v   # bot 打 16 局
```

`sim-dev` 的操作：

| 键 | 作用 |
|---|---|
| `← →` | 走（**持续状态**：按下发一帧 `Move(±1)`，松开发一帧 `Move(0)`） |
| `↑ ↓` | 抬高 / 压低炮口（跟着朝向，和经典一致） |
| `Z X` | 力度 ∓ |
| `1 2 3 4 5 6 7` | 选武器（火箭 / 手雷（会弹） / 迫击炮 / 集束炸弹 / 空袭 / 传送 / 绳索；空袭、传送的力度条 = 目标横坐标，绳索的力度条 = 钩子够多远） |
| `J` / `B` | 往前跳 / 后空翻（只在瞄准时、站着的时候；不结束回合） |
| `空格` | 开火 |
| `Enter` | 主动结束回合 |
| `Shift` | 加速 |
| `P` | 暂停 |
| `.` | 单步 |
| `R` | 重开 |
| `L` | **重放校验** |
| `Esc` | 退出 |

`L` 用输入日志从头跑一遍再比对哈希 —— 窗口里那一局和矩阵里那一格
必须是同一个东西。

用 `--replay 路径.wrpl` 可在窗口里回放默认规则录像或自带内容的新版录像。
`P` 暂停或继续，暂停时按 `.` 前进一 tick，`←` / `→` 前后跳转 5 秒，
`1` / `2` / `4` 切换播放倍速，`R` 从头播放。跳转保持暂停或播放状态。
播到结尾会比对终局哈希，通过后画面停在最后一帧，标题栏显示校验结果。

同一个窗口也能加入一局联机对战（`--connect`，见下）。那时上表只有三处
不同：`P` / `.` 不接（时钟归服务端，一次本机暂停只会让 `lag` 涨上去然后
猛追，而那看起来像一个 bug）、`R` 打印一行"这一局归服务端"然后什么都不做、
`L` 照旧（权威输入日志就在手里，拿它从头重跑一遍是免费的）。

开火打到地上会挖出一个洞，洞的边缘有一圈**单独颜色**的软边：那一圈的密度
在 `0 < d <= 128`，即"有东西但穿得过去"。给它一个自己的颜色不是为了好看
—— 碰撞判定说它是空的，画面要是把它画成实体，"看着能站"和"真的能站"
就会分叉，而那时没人会怀疑是画错了。

工具的输出默认英文。`--lang zh` 或 `SIM_LANG=zh` 换中文，两个工具通用。

## 确定性矩阵

完整矩阵是 **4 个目标 × 3 种 `scratch` 预填 = 12 格**，跑同一份 golden
录像，哈希必须全等（OVERVIEW §3.5）。

```bash
cargo run -p sim-check -- -v          # 本机原生那一列（3 格）
cargo build --release -p sim-check    # 下面那行比的原生二进制是 release 的这一份
go run ./hosts/wazero-check -v        # wasm 那一列，并和原生逐格比
go run ./hosts/wazero-check -ticks 10000
go run ./hosts/wazero-ffi -v          # 同一个 sim，但经 FFI 指针驱动
```

剩下两列（Linux / arm64）只能在 CI 的 runner 上跑，见
[`.gitlab-ci.yml`](.gitlab-ci.yml)（自建 GitLab，实际会跑的那一份）和
[`.github/workflows/ci.yml`](.github/workflows/ci.yml)（镜像到 GitHub 时用）。
`wazero-ffi` 那一行**不算矩阵里的第 13 格**：它换的不是目标，是宿主抵达
sim 的方式（指针 vs stdout），以及预填的粒度 —— 它把整个 arena
（含 `state`）按**字节**刷成 `0x00` / `0xFF` / splitmix64，而 `sim-check`
的预填是**按字段**的，按字段就会漏掉它不知道的字段。

期望答案（`sim::golden::M0_HASH`）**跟着场景一起住在 `sim` 里**，所以
每一列都能自己判断对不对 —— 不需要把哈希当 artifact 传来传去。

已验证的结果（2026-11-01，M2 之后）：`x86_64-pc-windows-msvc` 和
`wasm32-wasip1` 两列、三种预填、900 tick 和 10 000 tick，全部逐位相同
—— 总哈希 `0xe77e7b8f50af16a3`（10 000 tick 时 `0x41ea8a14e25d2624`），
7 个分段哈希也逐个对齐。
rustc 1.75.0 → 1.99.1 的升级没有改变任何一个哈希。

**`x86_64-unknown-linux-gnu` 那一列是 2026-11-05 在 GitLab 的 runner 上
第一次验的**（docker executor，`rust:1.99.1-bookworm`，glibc 2.36），
和 Windows 那一列逐格相同。

**`aarch64` 那一列同一天拿到了一半证据。** 第 3 列
（`aarch64-apple-darwin`）其实问的是两件捆在一起的事：换一种**指令集**
还算不算同一个哈希，以及 **darwin** 的 ABI 上编不编得出来。会让哈希不同
的是前者，而它不需要 Mac —— 交叉编到 `aarch64-unknown-linux-gnu`、用
`qemu-aarch64-static` 执行产物，三种预填加 10 000 tick 全部逐位相同
（`0xe77e7b8f50af16a3` / `0x41ea8a14e25d2624`），整套测试也在 qemu 下过。

qemu 逐指令翻译、对整数语义忠实，所以这是一条关于 **rustc/LLVM 的
aarch64 代码生成**的强证据 —— 但它不覆盖真实 arm64 芯片，也不覆盖
darwin。所以第 3 列当时记成 ⚠️ 而不是 ✅。（2026-11-30 在 GitHub Actions 的 Apple Silicon 上补齐，见下面「待办」；
2026-12-14 推送 `0352cdc` 之后四列 12 格又全部对上，都是 `0x2ac4c55ea3739a9a` ——
那一版剧本的回合 4 有一根绳，所以绳索那条路径在四种目标上都跑过了。）
同理它**不**记成"第 5 列"：和第 3 列同一个指令集，信息量几乎全重叠，
它是替身而不是新维度。

一句关于这个"绿"的说明：它蕴含哈希相等，不只蕴含进程退出了。
`sim-check` 在 `RESULT FAIL` 时 `exit(1)`，四个 Go 宿主同样，而
`.gitlab-ci.yml` 里那行 `test -s ticks10k.hash` 专门挡住"期望值是空串
所以什么都没比"这条假绿路径 —— 一个永远通过的闸和没有闸是一回事。

**哈希相等不蕴含"有游戏在跑"。** 一个从不换手、谁也不掉血的场景的哈希
一样稳定，而只被 `cargo test` 覆盖的路径从来没有在 wasm 上跑过（§3.5）。
所以 golden 场景里那 6 个回合、4 发炮弹、3 个洞、1 次掉血、1 根绳也由宿主数一遍
（`wazero-ffi` 的 `events` / `m2` 两行），不只由 `cargo test` 数。

**跑两遍相同也不蕴含"状态都在 `State` 里"。** 一个偷偷用静态变量或 wasm
global 的 sim，在同一个进程里连续跑同一个场景照样给出同一个哈希 —— 它
只在服务端复用实例的那一局、和玩家中途重连的那一局暴露。所以还有一道
**rejoin** 闸（§3.5b）：半局的 `State` 字节原样搬进第二个实例，配一块
**敌意 `Scratch`**（上一局的残留），两边逐 tick 逐字节比。

```
rejoin   joined at tick 162, 117 ticks byte-identical (hostile scratch)  OK
```

两侧各一份：`crates/sim/tests/rejoin.rs`（5 条用例，含"剧本里每条输入
前一 tick 各接入一次"）和 `wazero-ffi` 的 `rejoin` 那一行 —— 静态变量和
wasm global 这类藏身处**只存在于真实宿主里**。

这不是一道多余的闸：用一个"从 tick 0 跑起时完全无副作用"的隐藏状态注入
验证过，整个矩阵全绿，只有 rejoin 变红，并指出分叉的 tick 和分段名
（分段名是向 sim 问的 —— `sim_segment_name`，不是宿主存一份；一个专门
用来定位 bug 的工具指错位置比没有它更糟）。

**而"放得出来"又是另一件事。** 以上每一道闸都在**同一个进程里**跑完一局
再比哈希。录像要的是别的东西：一局在**磁盘上**待一段时间，之后被另一个
进程读回来，放出和当时逐位相同的结果。所以 golden 场景同时是一份
`.wrpl`（§10），而 `wazero-ffi` 把它写成真文件再读回来放一遍：

```
replay   468 bytes = 128 header + 17 x 20 frames, magic "WRPL"  OK
replay   468 bytes survived a round trip through sim-golden.wrpl  OK
replay   played back from disk, 0x2ac4c55ea3739a9a  OK
replay   a non-replay file is rejected as BadMagic  OK
replay   one flipped bit in frame 3's aim is rejected as StateHash  OK
```

一个容器的价值全在于它**拒绝**什么，而一条永远不被执行的拒绝分支和一条
写对了的拒绝分支在任何正常运行里都一模一样 —— 两者都安静。所以
`crates/sim/tests/replay.rs` 有一张覆盖全部 11 种拒绝的损坏表，外加一条
"这张表盖住了每一个 `ReplayErrorKind`"的断言：新加一种拒绝而忘了测它
是一次失败，不是一次沉默。

头部带**三个**期望哈希（武器表 / 地图 / 终局）而不是一个，因为三者的
处理方式完全不同：前两条是"内容版本不对，别放了"，第三条是"物理回归，
去看 diff"。只钉最终哈希的话，三件事会挤成同一个"哈希不符"。

最后那一行是唯一一条**曾经报过 FAIL** 的：第一版翻的是第 0 帧的
`angle`，而那一帧是 `walk` —— sim 对 `Move` 意图根本不读 `angle`，于是
录像被改过了却放得一字不差。那不是假警报，是这条检查第一次真的说了话：
**"改了一个字节"不等于"改了这一局"**。

`State` 现在是 **531,504 B**（地形 524,288 B + 其余 7,216 B；击退之前是 531,248 B），所以宿主
侧**不许**走值语义：`State` 是 `Pod` 因而是 `Copy`，一次不小心的赋值就是
一次 531 KB 的拷贝。所有分配点走 `bytemuck::zeroed_box`，不走
`Box::new(T::zeroed())` —— 后者先在栈上造一份再搬进堆里，而 wasm 的默认
栈只有 1 MB。`extern_crate_alloc` 这个 feature 只开在**宿主** crate 和
`sim` 的 dev-dependencies 上，**不开在 `sim` 本身**（否则 cdylib 会要一个
allocator）。

## crate 结构

| crate | 作用 | unsafe |
|---|---|---|
| `sim` | **全部游戏规则。** `#![no_std]`，Q16.16 定点，零浮点，含地形密度场、回合状态机、武器表 | `forbid` |
| `sim-ffi` | 唯一的 FFI 边界，~920 行指针转引用 + 尺寸查询，零逻辑（56 个导出，0 个导入） | 唯一允许 |
| `sim-dev` | 本机宿主：开窗、读键盘、画像素。两种模式（热座 / `--connect`），**零游戏逻辑** | 无 |
| `sim-check` | 矩阵里的一格：跑 golden 场景打印哈希。零依赖，能编到 wasm | 无 |
| `roomnet` | 协议 + 锁步客户端，**无窗口依赖**。零第三方网络库（只有 `sim` + `bytemuck`），零游戏逻辑 | `forbid` |
| `bot` | rollout 搜索。**`std`，不禁浮点** —— 它在确定性边界之外（§8.5），输出只有 `InputFrame` | `forbid` |
| `bot-seat` | 坐在一个席位上的 bot：`roomnet` 的客户端 ＋ `bot` 的搜索，一个真正的进程 | `forbid` |
| `loc` | 用户可见文字的字符串表。`no_std`，零依赖，默认英文 | `forbid` |
| `gen-tables` | 生成 `sim/src/trig_table.rs`。跑一次，输出签进仓库 | 无 |

`roomnet` 带一个 bin `room-check`：**第二份客户端实现**，跑的是**原生**
sim（`roomcli` 跑的是 wasm）。它存在的理由不是方便，是闸 —— minifb 要
X11/Wayland，所以 `sim-dev` 在两份 CI 里都被排除在外，联机那一半的逻辑
写进它就等于写进一个没有闸的地方。写在 `roomnet` 里，闸打在 `room-check`
上，于是**CI 验得到的那一半几乎等于全部逻辑**。

Go 侧有六个程序，前两个问的是**两个不同的问题**：

| 程序 | 问的问题 | 怎么拿到答案 |
|---|---|---|
| `hosts/wazero-check` | wasm 里的 sim 算出同一个哈希吗 | 跑 `sim-check.wasm`（WASI command module），解析它打印的文字，和原生那一列逐格比 |
| `hosts/wazero-ffi` | 经 FFI 驱动它的那条管线对吗 | 跑 `sim_ffi.wasm`（没有 main、没有 stdout），自己在线性内存里开 arena，用**指针**调 `sim_step` / `sim_terrain_blit` |
| `hosts/roomd` | 房间服务端 | 一个 goroutine 独占一个 wazero 实例，拥有时钟，定序输入，广播 `Confirm` |
| `hosts/roomcli` | 无头客户端 + 全部证伪开关 | 连上去、跑同一份 sim、在回合边界自报哈希 |
| `hosts/gated` | 你是谁；这个账号可以坐这个席位吗（M5） | 账号存储（内存 / PostgreSQL）+ 会话；签 Ed25519 票，房间只拿公钥验。`-dev` 模式谁问就给谁签 |
| `hosts/matchd` | 谁和谁打一局（M5） | 排队、凑局（等不到人就填 bot）、向 gated 要票、`exec roomd` 开房间 |

第一个能推翻 wazero 选型，第二个不能 —— 但第二个是 Unity 和服务端将来
真正要走的那条路。两件事混在一个程序里，失败时就分不清"是 wasm 算错了"
还是"是宿主把输入填错了"。

后两个加起来回答第三个问题：**同一份 sim，三个进程，一条 TCP 连接，还算出
同一个哈希吗**。判据不是宿主自己算出来的 —— 见下一节。

## 跑一局联机对战

```bash
cargo build --release -p sim-ffi --target wasm32-unknown-unknown
cargo build --release -p roomnet -p bot-seat

# 一条命令把 39 道闸跑完（19 条必须绿 + 20 条必须红）
bash scripts/roomd-gates.sh

# 或者手动：一个服务端 + 两个客户端，打 golden 那一局
go run ./hosts/roomd   -room 1 -seats 2 -hz 120 -v &
go run ./hosts/roomcli -room 1 -seat 0 &
go run ./hosts/roomcli -room 1 -seat 1

# 混合：席位 1 换成跑**原生** sim 的 Rust 客户端
go run ./hosts/roomd   -room 1 -seats 2 -hz 120 -v &
go run ./hosts/roomcli -room 1 -seat 0 &
./target/release/room-check -room 1 -seat 1 -v

# 看得见的那一局：席位 1 是一个窗口，自己走、自己瞄、自己开火
go run ./hosts/roomd   -room 1 -seats 2 -hz 60 -v &
go run ./hosts/roomcli -room 1 -seat 0 &
cargo run --release -p sim-dev -- --connect 127.0.0.1:7801 --seat 1
```

最后那一局里标题栏多三样：席位、`lag`（落后服务端几个 tick）、以及每个
回合边界的比对结果。那个数是量出来的，不是写在注释里的 —— 合成缓冲的
`grace` 就是从它算的。

**那 100 ms 里玩家还看得见的部分已经没有了，而且不是靠预测。** 瞄准发的是
绝对值、基准取自落后一个确认窗口的 `State`，这件事由 `controls.rs` 的输入
合成缓冲解决（按住 ↑ 的每一帧在上一帧的**请求**上继续加，不是在旧 `State`
上原地踏步）；剩下的那一样 —— 准星自己 —— 由表现层解决：`draw.rs` 画的是
`Controls::requested()`，也就是"我已经请求过的那个角度"，不是
`State.turn.aim`。标题栏仍然显示 `State` 里那两个确认过的数，所以**还有
一个地方显示的是真相**。

**客户端预测不在路线图上**（OVERVIEW §12）：锁步里能预测的只有自己的输入，
而回合制里"自己的输入"正好就是上面那两处已经解决掉的东西。真上一套预测，
本地 `State` 会成为第二份真相 —— 那正是 `rejoin` 那道闸和总纲 ① 在防的。

**第一局联机打的就是 golden 那一局**，所以期望答案不需要发明：golden 的 14
条输入按 `InputFrame.slot`（**席位＝队伍**，不是虫子槽位）天然分成两份，
三方跑完 900 tick 都必须打印同一个数：

```
server   hash  0xe77e7b8f50af16a3  OK
client   hash  0xe77e7b8f50af16a3  OK
client   hash  0xe77e7b8f50af16a3  OK
```

—— `sim_golden_hash()`，sim 里写死的那个常量。一份自己算出期望答案再和自己
比的东西永远通过，而这里比的是另一个 crate 里的一个数。

混合那一局比的是更强的一件事：**同一条 TCP 连接上，原生 sim 和 wasm sim
还相等吗**。12 格矩阵比的是离线哈希；这一条比的是三个进程、两种语言、
两种构建方式在一条真实连接上的同一个数。再强一步的是 `statebytes`：
服务端发来的快照和原生客户端自己那一刻的 `State` 必须 **531,248 字节
逐字节相同** —— 哈希只覆盖 `SEGMENT_BOUNDS` 圈住的字节，这一条连不属于
任何分段的字节也算。

闸表里有二十条**必须红**的（`-bad-version` / `-bad-behavior` / `-stamp-tick` /
`-spoof-seat` / `-drop-frame` / `-skip-intent`，加上原生客户端的
`--drop-frame` / `--skip-intent`，再加上 `takeover-off`，以及票据的五条
`no-ticket` / `bad-sig` / `wrong-seat` / `expired` / `takeover-no-cap`，
撮合器的 `match-dup`，以及账号的 `acct-spoof` / `acct-forged` / `acct-other` /
`acct-service-human` / `acct-no-service`）。这些负向检查在写闸表时已经抓到过问题：`-skip-intent` 真的没红过
（另一条发送路径绕开了那个开关），而那一刻五条"绿"一文不值。

另外两条值得知道的：

- `go run ./hosts/roomd -sizes` 不开端口，只把宿主那份手抄的协议镜像和
  `sim_*_size()` 逐个对一遍，并确认导入表为空
- `-hz 120` 只是让 900 tick 的一局在 7.5 秒里跑完。**只有服务端有这个开关**
  —— 客户端没有时钟，它 step 到哪取决于收到的 `Confirm{upto}`。锁步的窗口
  按 **tick 数**算，墙上时间不进任何一条断言

`sim` 是一份代码、三个宿主（`sim-dev` / Go+wazero / Unity）。
三个宿主本身有价值：没有任何宿主能偷偷变成 `sim` 的隐含依赖。

**`sim-dev` 读地形走 `Terrain::blit`，不直接读 `State.terrain`。** 它
*可以*直接读 —— 同一个进程，`cells` 是 `pub`。但 Unity 壳和 Go 宿主只有
`sim_terrain_blit` 那个口子，而 `blit` 就是它的函数体。开发宿主要是走了
一条别人走不了的捷径，"在窗口里看着对"就不再蕴含"在 Unity 里看着对"
—— 而那个蕴含是 `sim-dev` 存在的全部价值。

同理，地形**不是每帧重画**的：只在 `TerrainCarved` 事件到达时重画那一个
矩形，而矩形是**问出来的** —— 宿主把事件的地址交给 `sim_carved_rect`，
拿回一个 `Rect`。宿主自己不做定点取整、不算外接矩形、不裁边界（§4.1）。
全程唯一一次全图重画是开局那一次。

M2 之后 `sim-dev` 里每一个 sim 调用都有一个 FFI 对侧：炮口位置问
`sim_muzzle`，"这个席位现在能不能操作"问 `sim_accepts_input`，
身体框问 `body_box`，队伍问 `team_of`。窗口里的准星和弹丸的出生点
于是不可能分叉 —— 它们是同一个函数。

### Windows C# 模拟桥

`unity/Assets/BoomSquad/` 下的 `SimMatch` 可开本地局、发送 `SimInput`、读取虫子和
弹丸的投影以及读取地形。开局用 `MapBounds` 读取整张地形，每步用 `CarvedRect` 取得
更新范围。收到非零 `DroppedEvents` 时，表现层可以重新读取整张地形恢复同步。

用 Windows x64 的 Visual Studio C# 构建工具和 PowerShell 运行：

```powershell
./scripts/unity-bridge-smoke.ps1
```

脚本编译原生 DLL 和独立 C# 程序。程序跑完 900 tick 并核对基线哈希，同时比较逐矩形
更新后的地形与整张地形。C# 绑定是手写的，加载时会检查模拟版本和结构大小。Unity 编辑器
内的插件导入、场景和纹理上传仍待接入。

## 投机与回滚

`sim` 能往前推几步再**逐字节退回原样**（`crates/sim/src/undo.rs`，
OVERVIEW §8.2 ③）。它**只有一个用户，而那个用户已经在了**：`bot` 的
rollout 搜索（`crates/bot`）。

机制落地那一刀写的是"两个预期用户"，另一个是客户端预测。那一条已经删掉了
（§12，见上一节）—— 投机是**搜索**的机制，不是网络的机制。

```rust
let mut undo = bytemuck::zeroed_box::<UndoLog>();   // 宿主分配，sim 不持有
undo.begin(&state);
sim_step_speculative(&mut state, &mut scratch, &inputs, &mut events, &mut undo);
undo.rollback(&mut state);     // State 回到 begin 之前那 531,248 字节
```

`State` 的 531,248 字节里地形占 98.7%，所以问题劈成两半：**非地形头
（6,960 字节）整块拷**，于是虫子/抛射物/回合/rng 的写入一个钩子都不用加；
**地形走写时复制瓦片**（64×64，共 128 块 + 一个 2×`u64` 脏位图）。
瓦片而不是 `(index, old_value)` 列表的理由是**没有溢出路径** ——
最坏情况恰好退化成一次全量拷贝。

实测（200 次 rollout × 8 tick，release）：每次 rollout 平均只存下
**2.0 块瓦片 = 8,192 字节**，墙上时间 **3.8–4.3 ms**，而用整份 `State`
来回 memcpy 是 531,248 字节 / **7.0–8.2 ms**。

那是一个合成测试。**真实搜索里的数**（`bot` 的 792 个候选，每个候选一发
打到落地，release）：单次 rollout 最多存下 **4 / 128 块瓦片 = 16,384 字节**
—— 一发炮弹挖的坑跨不过四块瓦片，而全量拷贝是 519 KB。整张网格 **18.9 ms**。

```bash
cargo test -p sim --test speculation                       # 9 条闸
go run ./hosts/wazero-ffi -v | grep undo                   # wasm 里经 FFI 再验一遍
cargo test --release -p sim -- --ignored --nocapture measure_rollback_cost
cargo test --release -p bot -- --ignored --nocapture measure_search_cost
```

最后那条**不是闸**，它是上面那几个数的来源 —— 没量过的数不写进判据。

两边都做过变异验证：把 `UndoLog::rollback` 里的地形还原拆掉，Rust 侧
9 条里 5 条转红，wasm 侧 `RESULT FAIL`。闸里的「每次回滚之后字节相同」
单独很容易假绿（一个什么都不做的 `begin` 照样通过），所以每一条逐字节
断言旁边都有一个「投机段真的挖了地、真的扣了血」的计数器断言，外加一条
把 `rollback` 换成 `end` 的配对验证 —— 那一跑的哈希**必须**变。

## bot

```bash
cargo test -p bot                                           # 22 条测试，约 6 秒
cargo run --release -p bot --bin bot-match -- --seeds 8 -v   # 16 局，含逐局重放
```

`bot` 是一个**客户端**：它的输出只有 `InputFrame`，和键盘走的是同一个入口
（ARCHITECTURE §8.5）。它的搜索是 rollout —— 带风 + 可破坏地形的弹道没有
闭式解，所以"真的打一发看看"是唯一可行的方法，于是搜索就是 `sim` 本身。

v0 是一遍扫过的网格（武器 × 上半周的角度 × 力度档），**anytime**：每评一个
候选之前查一次预算，所以任何时刻停下来都已经有一个答案。`Budget::Nodes(0)`
走的是"一个都没评"那条分支，它返回保底着法。

三条原则各由一道闸保证，而不是由一句注释保证：

| 原则 | 闸 |
|---|---|
| ① 输出只有 Intent，不碰 `State` | `decide_leaves_state_byte_identical`：`decide` 前后 531,248 字节逐字节相同，跑 3 种 `scratch` 预填 × 7 个 tick × 2 种**敌意** `UndoLog` 预填 = 42 格 |
| ② 在确定性边界**之外** | `nondeterministic_bots_still_replay_exactly`：4 个在顺序 / 预算 / 噪声上不同的配置各打一局，每一局的 Intent 流都放得回原样，**并且至少两局的 Intent 流不同** |
| ③ 单向依赖 `sim` | `crates/bot/Cargo.toml`；`crates/sim/Cargo.toml` 里永远不许出现 `bot` |

原则一是**结构性**的，不是纪律：`Arena::rollout` 自己 `begin` 自己
`rollback`，调用方拿不到一个"忘了回滚"的分支；而那个闭包的返回值不借
`Rollout` 的生命周期，所以一个分数出得来、一个指向投机期 `State` 的引用
出不来 —— 编译器拦。

**这张表里没有一条断言"bot 该走哪一步"。** 断言了就等于偷偷把它搬回确定性
边界里，而那条断言会在第一次换 CPU、改搜索顺序或者开线程的那天炸。关于强弱的
那一条（`the_bot_beats_a_fixed_angle_baseline`）比的也是"比基线强"，
不是"打出 137 点伤害"。

离这条线最近的是手搭场景的那几条（"墙后"、"只动一次"、"水边"、"不自伤"）。
它们断言的是**结果**，不是着法 —— 这一回合打得到墙后的敌人、一个回合最多动一次、
回合结束时离水更远、自己没掉血 —— 换一步走法照样绿。每一条都另有一半防
"什么都没验"：要么先把被验的能力关掉、确认同一个局面里那件事不发生，
要么先数出它真的发生过。

实测（release，4 张地图 × 互换先手 = 8 局）：bot **8 胜 0 负**，打出 3,200
伤害、挨 144（22 倍）。参照的下界是基线自己对自己那一局：12,000 tick、
97 个回合**都没打完**。判据取 **6 胜** 和 **4 倍伤害** —— 留这么大的余量是
因为这一条要抓的是"搜索坏了"，不是"这周少打了 3 点伤害"。

三条变异验证：

| 变异 | 预测 | 实测 |
|---|---|---|
| ① `Arena::rollout` 的 `rollback` 换成 `end`（提交投机） | 闸 1 红 | **7 条里 6 条红**（只有"不替别的席位说话"活着，它确实正交） |
| ② `decide` 改成永远 `EndTurn` | 只有闸 7 红 | **3 条红**（闸 2 / 4 / 7）—— 比预测强，多出来的两条正好是那两条非空性断言 |
| ③ 删掉 `EventSink::dropped` 检查 | `unknown` 恒为 0 | **一条都不红** —— 那是一条今天**到不了**的拒绝分支，见下 |

③ 是一条诚实的坏消息：`Score::Unknown`（事件缓冲溢出 ⇒ 伤害数不完整）在
今天的玩法路径上不可达 —— M2 的 3 件武器每发只有一颗弹，而
`MAX_PROJECTILES == MAX_EVENTS == 256`，一个 tick 凑不出 256 个事件。
一条不被执行的拒绝分支和一条写错了的在正常运行里长得一模一样，所以能做的
不是假装它被测过，是让它**变得可达的那天有人看见**：闸 2 钉了
`Report::unknown == 0`。等哪天来了一件子母弹武器，那一行会红。

`bot-match` 是 ARCHITECTURE §8.5 那条「CI 自动平衡性测试」的第一块地基：一条命令、
一堆种子、几个数字（胜场 / 伤害 / `nodes` / `tiles_peak`），改了评估函数之后能和上一次比。
GitHub Actions 的 x86_64 Linux 原生列和 GitLab 的 `native:linux` 都配置了
`--seeds 8 -v`。固定角度基线检查 16 局的胜场、伤害和回放。GitHub 那一步 2026-12-14 在
远端 runner 上跑过：16 胜 0 负，伤害 6400 对 457，16 局回放零分叉。
打到 tick 上限仍无人获胜时，`bot-match` 会失败。

### 要目标列的武器（空袭、传送）怎么搜

它们不看角度，所以不走「角度 × 力度」那张网格，而是按 `BotConfig::target_columns`
均匀取落点列（默认 32 列，`bot-match` / `bot-seat` / 测试里 8 列）。默认网格
= 4 × 33 × 8 + 2 × 32 = **1120**，默认预算 `Nodes(1120)`。

这一刀修掉的是一个**不红的弱**：加了集束、空袭、传送之后默认网格涨到 1584，预算
还是写死的 792 —— 后几把武器根本没被搜，而没有任何东西红。`bot-match` 同理（网格
124、预算写死 81）。现在：`the_default_budget_covers_the_default_grid` 把默认预算钉在
数出来的网格大小上；`bot-match` 的默认预算 = 整张网格（数出来的）。

`bot-match -v` 多了一行 `weapons`：bot 每把武器选了几次。实测（8 张图 × 2 边，
2026-11-30）：火箭 56、手雷 26、迫击炮 8、集束 10、**空袭 17**、传送 0；16 胜 0 负，
挨的伤害 651 → 331。传送那时是 0 是预期的：评估函数只算这一发的伤害差，传送的
分数永远是 0，所以它只会在每一发都伤到自己的局面里被选。（位置价值那一项能给它
分数，但那一项默认关着，见下面「位置价值」。）

### 先动一步：前奏

一个着法可以是两步的：先跳 / 后空翻 / 走 15–60 tick（`Prelude`），落稳，再开火。
`decide` 每次只发**下一步**，中间那几十个 tick 一帧不发；"这个回合已经动过"
记在 `BotMemory` 里（回合的身份是 `State::turn.index`），不进 `State`。

搜索分两层，因为 8 个前奏各跑一遍整张网格是 9 倍的推演：

| 层 | 网格 | 默认推演次数 |
|---|---|---|
| 站着打 | 整张（4 × 33 × 8 + 2 × 32） | 1120 |
| 8 个前奏，各在自己的落点上 | 粗网格：9 个角度 × 3 档力度，不要目标列的武器 | 8 × 108 = 864 |

只有某个落点上最好的一炮**严格好过**站着打的最好一炮，才动。落稳之后 `decide`
站在真实的落点上、用整张网格重新搜一遍再开火，所以粗网格漏掉的好炮不会打丢。
默认预算 `Nodes(1984)` 钉在数出来的 `search_size` 上；本机 release 一次决策
72 ms（站着打 38 ms）。`bot-seat` 默认**关**着前奏（`--preludes` 才开）：联机时
想的时间从提前量里扣，而一个要动的回合得想两次。

| 闸 | 断言的结果 | 变异 → 实测 |
|---|---|---|
| `a_prelude_reaches_the_enemy_behind_the_wall` | 一堵墙挡住所有直射时，这一回合打得到墙后的敌人（前奏关着时打不到） | 去掉前奏层 → **没跑** |
| `a_turn_moves_at_most_once` | 一整局里没有哪个回合动过两次，而且真的动过 | 去掉 `BotMemory` 的"已动过" → 只有它红（2 个回合动了两次） |
| `a_walk_prelude_is_released_on_its_later_tick` | 走路上楼梯那一步：先动一次，松开，然后开火 | 没跑 |

### 位置价值

bot 先比较推演的伤害得分。同伤害时，按位置增益 × `position_weight / 16` 的整数值排序。
两项都相同时保留先搜索到的候选。站着打和先动一步用同一套排序。
**`position_weight` 默认是 0**。实验可用 `BotConfig { position_weight: 2, .. }` 打开。
位置价值只看自己
这一队**活着的**虫子，每只一份，单位是像素：离水多远（封顶 96 行；没有水的图量到
世界底边）、头顶 32 行内有没有掩护（值 16）、离最近的敌人多近（48 行以内线性扣分）。
一炮打得死的虫子（血量 ≤ 武器表里最大的一发伤害）算两份 —— 权重建在推演**之前**的血上。

**怎么只量这一项。** 对手得是"同一个 bot、只把这一项关掉"：

```bash
cargo run --release -p bot --bin bot-match -- \
    --foe-position-weight 0 --position-weight 2 --seeds 128 --islands
```

`--islands` 打有水的图，`--water-y N` 再把同一张图的水面往上挪（虫子的摆位不变）。
默认那类图没有水，"离水多远"在那儿是个常数；默认的岛屿图最低的地离水面也有 44 行，
而"离水多远"到 96 行就封顶 —— 站在离水 96 行和 190 行，在它眼里一样安全。

`--water-drop` 可让受测的一方按最近可直落水面的距离评估风险。遇到挡住下落的地形，
会继续向左右找，距离仍封顶 96 像素。两边都用权重 2，即可单独比较水风险算法。
把对手的权重改为 0，则可检查新算法和当前位置项关闭的默认评分之间的差别。

```bash
cargo run --release -p bot --bin bot-match -- \
    --water-drop --position-weight 2 --foe-position-weight 2 --seeds 128 --islands
```

直落距离方案在两种水位下分别比纯高度方案少淹死 6 只、14 只。对上关闭位置项的
默认评分，累计净伤害分别是 −556 和 −1,086，因此继续作为手动实验。四组共
1,024 局全部复放一致。 [详细成绩](BOT-POSITION.md#直落水面距离复测)

同伤害排序复测（release，每组 128 个种子、换边共 256 局）：开启位置价值的一方
在经典图 129 胜 127 负、净伤害 +23，在默认岛屿图 129 胜 127 负、净伤害 −832，
在水面抬到第 440 行的岛屿图 127 胜 129 负、净伤害 −1,431。768 局的回放哈希全部一致。
两组岛屿对照都未达到量具的伤害门槛，默认权重继续为 0。详细数据见
[`BOT-POSITION.md` §8](BOT-POSITION.md#同伤害排序复测)。

**和对手的应着合起来**（下面「为什么亏」说位置价值亏在推演里没有对手的回击，所以把应着
也打开再量一遍）：两边都算回击（`--reply` 被 `--foe-position-weight` 的对手继承），只差
位置权重。复现时在 `cargo run --release -p bot --bin bot-match --` 后加
`--reply --foe-position-weight 0 --position-weight 2 --seeds 128`，再按行添加 `--islands`、
`--water-y 440` 或 `--water-drop`（后者要加 `--islands`）。每组 256 局：

| 图 | 胜 : 负 | 净伤害（λ = 2 对 0） | 只开位置价值时 | 自己淹死（开 / 关） |
|---|---:|---:|---:|---:|
| 经典 | 129 : 127 | +219 | +23 | 0 / 0 |
| 岛屿，水面 472 | 128 : 128 | −217 | −832 | 442 / 443 |
| 岛屿，水面 440 | 129 : 127 | −775 | −1,431 | 449 / 441 |
| 岛屿，直落距离 | 127 : 129 | −505 | −556 | 444 / 444 |

岛屿图上亏得少了，但没有翻正，自己淹死的也没有变少 —— "缺对手的回击"只解释了一部分。
位置价值默认继续关着。两边配置相同的对照（`--reply --foe-position-weight 0`）是 128 : 128、
75,329 对 75,329，1,280 局回放全部一致。
[详细数据](BOT-POSITION.md#和位置价值一起开)

旧版把伤害和位置增益直接相加。旧版实测（release，每格 128 张图 × 换边 = 256 局，
2026-12-10），表里是**净伤害**
（打出 − 挨）：

| 图 | λ = 1/8 | λ = 1/2 | λ = 2 |
|---|---|---|---|
| 经典（没有水） | +75 | +27 | −523 |
| 岛屿，水面 472（默认） | **−832** | −576 | −975 |
| 岛屿，水面 452 | −1,089 | −919 | −1,170 |
| 岛屿，水面 440 | −1,433 | −1,161 | −693 |

对照组（两边都关着）是 78,859 对 78,859（经典）和 68,044 对 68,044（岛屿），256 局
的意图流逐局相同 —— 所以水边那九格亏的是净伤害的 0.8–2.1%。λ = 1/4 和 λ = 1 也量了
（岛屿图 −1,133、−1,114），一样。**胜场是平的**：每一格都落在 125 : 131 和 130 : 126
之间。**自己淹死的也没有变少**：默认水面下，开着的那一边在每一格都多淹 7–14 只
（对照是 522 对 522）。

**为什么亏。** 位置增益加在每一个候选的分数上，于是一个"炮打得更差、但落点更高"的
前奏能**严格**压过站着打的最好一炮：bot 拿真伤害换一个位置上的好处，而推演只有一步，
对手的回击不在里面，这个好处换不回伤害。它本来想防的是淹死，可虫子开局都站在离水面
至少 44 行的岛上，没有一只一开始就在水边：淹死的是**先离开了原地**的虫子，而"站得
高一点"管不着它们是怎么离开的。

这一项在手搭的局面里确实按设计工作：`a_worm_by_the_water_moves_away_when_nothing_is_worth_shooting`
—— 虫子站在离水 17 行的低地上、敌人在封死的碉堡里，打开之后它走开 / 传上台地。
但那不等于赢更多局，所以**两条位置价值的闸是打开着验的**（测试里的 `valuing_position`：
λ = 1/8，其余和默认一样）—— 它们钉的是"打开之后它按设计工作"，不是"打开更强"。
测试里其余的 bot 都跟着默认（λ = 0）。

`--vs old` 的历史对照（旧 bot = 不先动、分数只看伤害；每格 32 张图 × 换边 = 64 局）量的是
前奏和位置价值**合起来**：

| 图 | λ | 胜 : 负 | 打出 / 挨 |
|---|---|---|---|
| 岛屿 | 0（默认） | 43 : 21 | 21,001 / 15,593 |
| 岛屿 | 1/8 | 43 : 21 | 21,090 / 16,012 |
| 岛屿 | 1/4 | 43 : 21 | 21,090 / 15,880 |
| 经典 | 1/8 | 57 : 7 | 24,940 / 13,323 |

三行岛屿图的胜负一模一样：对旧 bot 的优势全部来自前奏。

对固定角度的基线（默认配置）：岛屿图 64 局 **64 胜 0 负**（25,600 对 1,230，淹死 4 对
189），经典图 16 局 **16 胜 0 负**（6,400 对 457）。

`position_value_does_not_pay_for_hurting_your_own_worm` 抓的是一个写错了的版本：
血量权重一开始取推演**之后**的血，于是一发擦伤自己的炮能把虫子压过"一炮打得死"
那条线、位置价值翻倍 —— bot 为了这个擦伤自己 1 点。现在权重两头用推演之前的那一份，
位置那一项只量"站的地方变了"。

待验证（这一刀跳过的）：

- **同伤害排序的其他配置。** 本轮只复测权重 2，未复测第 452 行水位。
- **和应着合起来仍然亏的那一部分没有解释。** 两项一起开着量过了（见上表）：岛屿图上净伤害
  从 −832 / −1,431 收窄到 −217 / −775，还是负的。剩下的亏在哪些局、哪些着法上，没有逐局看。
- **淹死到底是怎么发生的。** 上面只用到"淹死的虫子开局不在水边"；它是被炮轰下岛的、
  还是脚下的地被炸掉之后掉下去的，没有逐只看过。
- **下落距离的适用范围。** 实验只检查直落水面的通道，尚未量击退斜飞和地形被炸掉之后的风险。
- **两条新闸没有做变异验证**（`only_worms_that_drowned_are_counted_as_drowned`、
  `raising_the_water_leaves_the_worms_where_they_were`）；挪过水面的开局只验了"把同一
  份日志从同一个开局再放一遍"，没有走录像头部那三道校验。
- **位置价值的对照实验仍在本机手跑。** CI 的 `bot-match` 步骤使用固定角度对手。
- **`bot-seat --preludes` 在 qemu 下的耗时没量。** CI runner 上的量到了一次（2026-12-14，
  GitHub 的 Linux runner，第 39 条）：两席最大决策耗时 48 / 47 ms，想完那一刻落后 23 tick。
  本机 release 一次决策 988 次推演是 38 ms，联机实测想完落后 17 个 tick。

### 对手的应着（默认关）

前两层只算"我这一炮值多少"，没算"动出去之后对手回我一发值多少"：站到没有遮挡的
地方，打得到对面，对面也打得到我。`BotConfig { reply: true, .. }` 打开第三层：站着打的
最好一个、和每个前奏在落点上最好的一个进决赛，每一个都替对手搜一遍回击，按
**净收益 = 自己的伤害 − 对手的回击**重新比一次。净收益打平时选不动的那个。

回击是这么算的：把自己的着法从头重放一遍（`UndoLog` 不能嵌套，推演只能从根节点一条道
走到底），然后让轮到的那一队打一发 —— 在**它自己站着打的整张网格**上搜，取最好的一发
（`bot::threat`，不含要目标列的武器）。不用前奏那层的粗网格：粗网格漏掉一发好炮，对
前奏只是少一个"值得动"的理由（落点上有整张网格兜底），对回击就是把"会挨打"算成了
"不会"。手搭的场景里量过：敌人站在平台上打台阶上的虫子，细网格找得到 45 + 击退，
粗网格只找到 0–20。

代价：每个决赛着法多一遍整张网格的推演，默认配置下上限是 `(1 + 8) × 1056`，
`search_size` 把它算在内（默认配置开着应着是 11,488，关着是 1,984）；赢不了前面那一个
的决赛者不搜，回击大到让它赢不了时那一遍提前停。预算在中途用完，整遍作废、照前两层的
规则走（半遍应着会系统地偏爱排在后面的着法）。

| 闸 | 断言的结果 | 变异 → 实测 |
|---|---|---|
| `threat_is_measured_from_where_the_worm_stands` | 威胁是站在那个位置上真的搜出来的：坑底是 0，台阶顶上大于 0 | 没跑 |
| `a_small_gain_does_not_lure_the_bot_out_of_cover` | 不算应着时 bot 动出去、一发 70 多，然后**死在对手的回合里**；算应着时第一个回合不动、活过对手的回合；敌人只剩 1 血时照样动，一局在第一个回合结束 | 把闸里的 `reply` 关掉 → 它和下面那条都红 |
| `the_reply_pass_is_bounded_and_fits_its_own_search_size` | 预算正好等于 `search_size` 时整遍走得完，挑出来的还是不动的那一步 | 同上 |

场景是手搭的"掩体"图（`cover_scene`）：坑底和"墙后"那张一样，但敌人站在**和台阶一样高**
的平台上，于是墙挡得住坑底打出去的炮，挡不住平台和台阶之间平飞的炮。坑底挡得住平飞的炮，
挡不住从天上掉下来的那一发（对手的细网格找得到），所以算应着的那一半比的是两边的账
（留下挨的比动出去挨的少），不是"躲着就没事"。

只量这一项（对手是同一个 bot，只是不算回击）：

```bash
cargo run --release -p bot --bin bot-match -- --reply --foe-reply off --seeds 128
cargo run --release -p bot --bin bot-match -- --reply --foe-reply off --seeds 128 --islands
```

实测（release，每格 256 个种子、换边共 512 局，2026-12-14）。表里是**打出 / 挨**
（受测方打出、对手打出）：

| 图 | 胜 : 负 | 打出 / 挨 | 净伤害 | 自己淹死（开 / 关） |
|---|---:|---:|---:|---:|
| 经典 | **284 : 228** | 160,151 / 149,006 | +11,145 | 0 / 0 |
| 岛屿 | **276 : 236** | 139,225 / 112,707 | +26,518 | 846 / 1,066 |

1,024 局全部打完，回放哈希全部一致。两边都关着的对照是 128 : 128、78,859 对 78,859，
256 局的意图流逐局相同 —— 所以量具是对称的，差别只来自这一项。

换到默认配置那张网格上再量一遍（`--fine`：1120 个候选，比量具自己的粗网格细九倍，慢一个
数量级，数不能和上表比；`bot-seat` 用的也是粗网格，所以这一跑回答的是"细网格上还成不成立"，
不是联机里的情形）：

```bash
cargo run --release -p bot --bin bot-match -- --fine --reply --foe-reply off --seeds 256
cargo run --release -p bot --bin bot-match -- --fine --reply --foe-reply off --seeds 256 --islands
```

| 图 | 胜 : 负 | 打出 / 挨 | 净伤害 | 自己淹死（开 / 关） | 回放 |
|---|---:|---:|---:|---:|---|
| 经典 | 271 : 241 | 154,966 / 147,250 | +7,716 | 0 / 0 | 512 局一致 |
| 岛屿 | 257 : 255 | 122,979 / 113,339 | +9,640 | 882 / 942 | 512 局一致 |

方向和粗网格一样，幅度小了：净伤害的增幅只有粗网格上的三分之一到七成。网格越细，站着打
本来就找得到的好炮越多，"为一点小便宜动到没遮挡的地方"这种错就越少 —— 应着补的正是这一笔
（这一句是解释，没有逐局核对过）。代价：不算应着一次决策是 1,984 次
推演（release，本机约 0.1 秒）；算应着的那些回合平均再花 2,700–3,800 次（上限 9,504），
一次约 0.2–0.3 秒。

默认值还是关着。联机那一侧有开关了（`bot-seat --reply`，闸表第 41 条，见下面「bot-seat」），
但默认网格上净伤害只多 5–9%、一次决策的时间是两到三倍。GitHub 的 Linux runner 上联机 bot
开着应着时一次决策最长 83 / 78 ms（闸表第 41 条，2026-12-14），和本机同一个量级。
`bot-seat` 用的是粗网格，那张网格上量出来是 560 : 464；开着应着一次决策从 988 次推演涨到
平均约 2,200 次。[详细数据](BOT-POSITION.md#对手应着复测)

待验证（这一刀跳过的）：

- **默认网格上的样本还不够大。** 512 局里经典 271 : 241、岛屿 257 : 255，偏离对半不到
  1.5 个标准差；粗网格上那 560 : 464 是 3 个。净伤害两边都是正的。
- **联机开关在远端只有一个样本。** 第 41 条（两个 `--reply` 的 bot 打完一局）本机 480 Hz 下
  一次决策最长 83 ms、想完落后 41 tick；GitHub 的 Linux runner 上（2026-12-14）是 83 / 78 ms、
  想完落后 35 tick，同一遍的第 39 条是 48 / 47 ms、23 tick。
  第 41 条的非空性只钉"至少搜过一次回击"，不钉"算过回击之后改了主意"。
- **回击只算一发、只算轮到的那一队。** 对手先动一步再打的回击、多队时挑哪一队来回，
  都没有试。
- **变异验证只做了一半。** 关掉闸里的 `reply` 看过它红；"回击恒为 0""回击恒为最大值"
  这两种写错没有单独试（`threat_is_measured_from_where_the_worm_stands` 钉的就是这两种）。

### bot-seat：bot 现在是一个进程

```bash
./target/release/bot-seat -room 1 -seat 0 -v        # 拨 TCP，坐下，开打
```

上面那张表到此为止讲的都是**一个进程里的 bot**：`bot-match` 开一个
`State`、两个 `Arena`，一局打完，从来没有一条 socket。于是「bot 是一个
客户端，它的输出只有 Intent」（ARCHITECTURE §8.5 原则一）在那时仍然
**只是一句注释** —— 没有任何机制拦住下一个人给 `decide` 递一个
`&mut State` 再顺手改一下 `turn.aim`。

`bot-seat` 把它变成一个结构事实：它和 `room-check` 走完全同一条路
（拨 TCP、握手、收权威帧、`send_intent`），而 `roomnet` 的 `Client`
**没有 `state_mut()`** —— bot 进程手里只有 `&State`。写权限不是被纪律
禁止的，是在类型上不存在。搜索跑在一份拷贝上（`*arena_state = *c.state()`，
一个**回合**一次，不是一个 tick 一次）。

五局闸在 `scripts/roomd-gates.sh` 的第 17–19、39、41 条。它们和前 16 条不同的地方是
**没有一个写死的期望哈希**：bot 在确定性边界之外，两次跑出来的局面本来就
不必相同（实测 6,931–6,949 tick 之间飘）。所以判据是四条，一条都不是
「bot 该走 X」：

| 判据 | 谁给出 | 为什么别的替不了 |
|---|---|---|
| 三个进程算出同一局 | 服务端收场那行的 `diverged=0` | 不需要常量。这是 `-expect golden` 以外的第二种判法 |
| Intent 一条都没被拒 | 同一行的 `rejects=0` | 一次 `Reject(BadStamp)` 不会让哈希错 —— 它让 bot 这回合**什么都没打**，而那一局的哈希照样稳定 |
| 这一局是它那份输入日志的函数 | `roomd -record` 写 `.wrpl`，再 `roomcli -replay -expect <服务端那一行的哈希>` | 原则二的本体：录像录的是 Intent，不是思考。**一局中途换过手的对战仍然是纯输入的函数** |
| 这一局真的在打 | `winner=` ∈ {0,1}，每个 bot 自报 `turns>=2 nodes>0` | 上面三条，一个「永远 EndTurn」的 bot 全能过 |
| bot 真的先动过（只有第 39 条） | 每个 bot 自报 `preludes N of M decisions`，N ≥ 1 | 两个从没想过要动的 bot 照样全过上面四条 |
| bot 真的替对手搜过回击（只有第 41 条） | 每个 bot 自报 `replies N of M decisions`，N ≥ 1 | 开关没传到、或者预算不够时，两个从没算过回击的 bot 照样全过上面四条 |

第 39 条（`bot-move`）由 `roomd -bot-preludes` 拉起两个 bot 打完一局：先跳 / 先走的那些帧
也要提前 `LEAD_TICKS` 盖戳，走路的"松开"盖在更远的 tick 上，落稳之后才想开火。
实测（release，本机）：**2,557 tick、11 个回合、约 5 秒**；每个 bot 7–8 次决策，
其中 **2 次先动**；一次决策最长 **41–43 ms**（不开前奏是 ≤12 ms），想完那一刻
落后服务端 17 tick —— 提前量是 60 tick。连打 12 局：**每一局**都是
`rejects=0`、有人赢，2,539–2,563 tick，每个 bot 都先动过 2 次 —— 所以"至少
动过一次"那条非空性判据不是碰巧绿的。位置价值默认关掉（λ = 0）之后又连打了
12 局：还是每一局每个 bot 2 次 —— 默认配置下得分只有伤害差，而一个前奏要赢，得分
必须**严格**更高，所以这几次先动不是为了站位，是换一个落点才打得到 / 打得更狠。
直接创建房间时可用 `roomd -bot-preludes` 给托管进程启用 `--preludes`。撮合房间通过
`matchd -bot-preludes` 设置，开发脚本用 `BOT_PRELUDES=1`。该开关适用于开局补位
和掉线接管。默认关闭。GitHub 的 Linux runner 上第 39 条两席最大决策耗时 48 / 47 ms、
想完落后 23 tick（2026-12-14，一个样本）。

第 41 条（`bot-reply`）是同一局再加 `--reply`：动之前替对手搜一遍回击（「对手的应着」）。
开关是 `roomd -bot-reply`、`matchd -bot-reply`、开发脚本的 `BOT_REPLY=1`，要和前奏的开关
一起给（回击只用来在"动"和"不动"之间仲裁）；`--nodes` 要么不给、要么盖得住 1,960
（这张网格开着应着的搜索上限）—— 预算在前奏那一层就用完的话，应着一次都不会搜
（第 28 条的 900 就是这种情况，所以它只验开关传到了子进程）。实测（release，本机，
480 Hz，2026-12-14）：1,747 tick、6 个回合，一次决策最长 **83 ms**（只开前奏是 47 ms），
想完那一刻落后服务端 41 tick（提前量是 60 tick），`rejects=0`，录像在另一个进程里放回
同一个哈希；两个 bot 各搜过 5 次、1 次回击，其中回击大于 0 的各 1 次。
房间和撮合都支持 `-bot-nodes N`，开发脚本用 `BOT_NODES=N`。它限制一次决策实际
推演的候选数。省略或设为 0 时搜索完整网格。超过站着开火的网格预算后，搜索才
会考虑先走或跳。若剩余瞄准时间容不下两次发送的提前量，bot 会跳过前奏搜索。
思考完会用最新确认 tick 再判断，并计入走路的松开帧。
闸表将两席的最大决策耗时和锁步落后量写入日志。本机 480 Hz 的托管样本中，
最大决策耗时为 40–41 ms。两次测试思考结束后的最大落后量分别为 77 和 17 tick，
两局都顺利打完。

实测（release，120 Hz 服务端 / `BOT_HZ=480`）：一局 **6,931–6,949 tick、
41 个回合、14 秒**；那次 531 KB 的拷贝 **59–120 µs**，一局只发生
**20–21 次**；一次 `decide` **≤12 ms**；客户端落后服务端 `confirmedUpto`
的峰值 **≤4 tick**（**这个数后来被证明量错了地方**，见「撮合」一节）。
`turn_ticks` 是 300，`LEAD_TICKS` 是 60 —— 盖出去的
那个 tick 落进下一个回合的话 bot 这一回合就是白搜的，所以连上之后立刻
断言 `2 * LEAD_TICKS < turn_ticks`。闸表因此从 16 条 1 分 51 秒长到
19 条 **2 分 38 秒**（两个数都是在这台机器上量的）。

**闸 17 和闸 18 经常落在同一个终局哈希上**（这台机器上连跑两遍都是
`0x1c68b444df58a271` / 6,931 tick）。那不是脚本串了文件 —— 两道闸各读
各的服务端日志。原因很平淡：闸 18 里席位 1 在 tick 162 之前是一个
`roomcli`，而**那段时间轮不到它出手**，所以两局的权威输入流本来就一样。
值得写下来是因为它容易被当成「闸 18 没在验东西」：真正证明它在验东西的
不是这个哈希，是下面变异表里的 ②③ —— 那两刀各自只让闸 18 红，闸 17
一动不动。

**掉线托管这一刀只交付能力 + 闸。** 服务端的 `-allow-takeover`
**默认关**，只在闸 18 里打开；闸 19 验的就是不开它时那次接手被
`Reject(NotReady)` 挡住。谁决定交出席位、谁去把 bot 拉起来，是 M5
撮合器的活。**而且要说清楚：没配 `-ticket-key` 的房间里 `Hello` 没有
身份**，谁都能声称自己是任何一个空席位 —— 那时放开这条策略是把一个
**已经存在的**洞开大，`roomd` 会为这个组合打一行 `WARNING`（闸 18 断言
它必须打）。配了票据之后接手要**两个**条件，见下面「票据」一节。

四条变异验证（每条都跑整张 19 条的表）：

| 变异 | 预测 | 实测 |
|---|---|---|
| ① 删掉 `-allow-takeover` 的守卫（永远允许接手） | 闸 19 红 | **闸 19 的 4 条断言全红**，其余 18 条绿 —— 那条默认关的策略真的在挡事 |
| ② `Snapshot` 分支改回「只留 `cmp_at` 的」（收下快照但不装） | 闸 18 红 | **闸 18 红**：接手的 bot 退 2，终局哈希对不上服务端，`turns=` / `nodes=` 都是空的 —— 它从头到尾没在打 |
| ③ 装完快照不写 `start_tick` | 闸 18 红 | **闸 18 红**：`verify_replay` 拿一份从半路开始的日志当成从 0 开始的重跑，退 1；而且那行「从 0 开始的重放检查不适用」没被打印 —— 少掉的检查没有被说出来 |
| ④ bot 把 `f.tick` 盖成 `c.tick() + 1` | 闸 17 的 `rejects=0` 红 | **闸 17 和 18 都红**，`rejects=6`、服务端日志里六条 `Reject BadStamp` |

②③④ 是这一刀的核心。没有它们，一个「快照收下了但没装进 `State`」的
客户端和一个装对了的客户端在闸表里**长得一模一样** —— 两边都连上了、
都没报错、服务端那一行照样印得出一个哈希。
①②④ 比预测红得更多，③ 正好。

## 票据（M5 第一刀）

```bash
go run ./hosts/gated -genkey gate.key                   # gate.key（私钥种子，0600）+ gate.key.pub
go run ./hosts/gated -dev -key gate.key &               # 签票：POST /v1/ticket
go run ./hosts/roomd -ticket-key gate.key.pub -v &      # 房间只拿公钥
curl -sf -X POST 'http://127.0.0.1:7900/v1/ticket?account=1&room=1&seat=0' -o t0
curl -sf -X POST 'http://127.0.0.1:7900/v1/ticket?account=2&room=1&seat=1' -o t1
go run ./hosts/roomcli -seat 0 -ticket t0 &
./target/release/room-check --seat 1 --ticket t1
```

房间日志里会多出 `as account 1` / `as account 2` —— 那是这一刀之前
不存在的一句话。

**这一刀回答的问题**是"gate 允许账号 A 坐房间 R 的席位 N 吗"：一张 104 字节
的票，账号 / 房间 / 席位 / 能力位 / 时效 + Ed25519 签名
（`core/wire/ticket.go`）。客户端在 `Hello` 之前发一条 `Auth`，房间验签、
验时效、再拿票上的房间号和席位号去对 `Hello`。`-allow-takeover` 从此要
**两个**条件：房间开了这扇门，**并且**票上有 `takeover=1`。

**这一刀不回答的问题**是"这个人真的是账号 A 吗"。`gated` 那时只有 `-dev`
—— 谁问就给谁签，不带 `-dev` 拒绝启动。管道是真的，账号来源还是假的。
（M5 第三刀补上了，见「账号」一节。）

`sim-dev --connect` **不拿票**：手动拿票要一个登录界面，那是 M6 的 UI。
它只能连一个没配 `-ticket-key` 的房间，连一个配了的会换来响亮的
`NoTicket`。`sim-dev --match` 拿票 —— 票是撮合器给的（见「撮合」）。

闸表第 20–26 条：两条绿（`ticketed`：Go + Rust 两个客户端带票打完 golden，
席位 0 断线重连**用同一张票**；`ticket-takeover`：账号 303 拿 `takeover=1`
的票接手席位 1，一局打完）+ 五条必须红。

五条变异验证（每条都跑 `go test ./core/...` + 整张 26 条的表）：

| 变异 | 预测 | 实测 |
|---|---|---|
| ① 跳过验签 | `bad-sig` 红 | **只有 `bad-sig` 红**（25 绿）。翻过一位的票被放进来、坐上了席位 0，一直等到超时。Go 单测红 2 条（含逐位翻 832 次那条） |
| ② 跳过过期检查 | `expired` 红 | **只有 `expired` 红**（25 绿）。Go 单测红 1 条 |
| ③ 跳过房间号 / 席位号的比对 | `wrong-seat` 红 | **只有 `wrong-seat` 红**（25 绿）。一张席位 1 的票坐上了席位 0 |
| ④ 跳过 `CapTakeover` 检查 | `takeover-no-cap` 红 | **只有 `takeover-no-cap` 红**（25 绿）。没有接手位的 bot 照样接手了，退 0 |
| ⑤ 去掉 `seatConn.refused`（握手级拒绝之后不再丢帧） | 某条"恰好一次"红 | **只有 `no-ticket` 红**：服务端记了 **3 次** `NoTicket` —— 1 次是真的，另外 2 次是 `bad-sig` 和 `expired` 流水线发出的那条 `Hello` 换来的假话 |

每一条都**只红了自己那一条**。四张坏票撞的是同一个房间，但每条闸只断言
**自己那一种**拒绝在服务端日志里出现恰好一次 —— 拆掉一条检查不会把
别的闸拖下水。

一句诚实话：③④⑤ 的 `go test` 是**绿**的。房间那一侧的策略（`core/host.go`
里的 `hello`）今天只有闸表在验，没有单测 —— `core` 的测试只覆盖到
`wire` 那一层。它们不是没人管，是只有一个人管。

顺带修掉的一个旧 bug：闸表的 `port()` 一直是用 `P=$(port)` 调的，命令替换
跑在子 shell 里，自增留不下来 —— **从 M4 起全部 19 局都在 7831 上跑**，
而脚本注释说的是"每一局换一个端口"。没人发现，是因为每个 `roomd` 都在
下一个起来之前退出了。第一个跨局活着的进程（`gated`）一来就撞上了。

## 撮合（M5 第二刀）

```bash
./scripts/dev-match.sh          # 编好、起 gated + matchd，然后等着
# 另一个终端：
cargo run --release -p sim-dev -- --match http://127.0.0.1:7950 --name alice
```

一个人排队，10 秒后对面坐进来一个 bot，打一局完整的对战。开两个窗口
（`--name alice` 和 `--name bob`）就是人对人；打到一半关掉一个，15 秒后那个
席位由 bot 接手。`FILL_AFTER` / `ABANDON_AFTER` 两个环境变量改这两个数。

用 `RULES=content/rules-example.txt ./scripts/dev-match.sh` 给这一套撮合房间换规则，
直接启动撮合服务时用 `matchd -rules content/rules-example.txt`。撮合器启动时用
房间的 WASM 模拟器校验文件并保存副本，每个房间再通过 `Welcome` 把内容发给客户端。
修改源文件后，重启撮合器生效。

`RECORD_DIR=target/match-replays ./scripts/dev-match.sh` 为完成的撮合对局保留录像。
直接启动服务时用 `matchd -record-dir target/match-replays`。录像按对局 ID 命名，
写完才以 `.wrpl` 出现在目录里，服务重启后也能用 `sim-dev --replay` 或
`roomcli -replay` 打开。撮合器会在开放排队前检查目录能否写入。

**分工是 OVERVIEW §2 那条箭头定的**（`match → battle`，battle 从不回头问
match）：

| 谁 | 决定什么 |
|---|---|
| `matchd` | 谁和谁打、哪些席位是 bot（等不到人就填）、向 gated 要票、`exec roomd` 开房间 |
| 房间（`core.RoomSpec.AbandonAfter`） | 一个开局之后断开的席位**被放弃了**（宽限内没回来） |
| `roomd` 的 botworker | 用开局时拿到的 bot 票拉起 `bot-seat`（填房：开局就坐；托管：`--resume`） |

撮合器在开局之后一句话都不说：bot 要用的票是开局契约的一部分（§6.4），
开局时一次性给齐，房间不需要回头要任何东西。bot 的账号是
`1<<62 | 房间号<<8 | 席位`，日志里的 `as account 4611686018427388417` 能反解成
"第 2 局、席位 1 的 bot"。

用 `BOT_PRELUDES=1 ./scripts/dev-match.sh` 试用会先移动再开火的托管 bot，再加
`BOT_REPLY=1` 让它们动之前先算对手的回击。第 28、29 条分别验证补位和掉线接管的
子进程都收到前奏配置，第 28 条还检查 900 节点预算和应着开关确实传到了子进程。

**还是替身的东西**（都写在代码注释里）：一局一个 `roomd` 进程（不是 §6.5 的
多房间 battle + gRPC `StartBattle`）；botworker 是本机 `exec`（不是 Redis
Stream）；队列在内存里（`matchd` 重启 = 队列清空）；未指定地图种子或规则时使用
golden 开局；交给 bot 的席位不还给回来的人
（人回来撞 `SeatTaken`）。

闸表第 27–31 条：四条绿（`match-pair` 凑局打出 golden；`match-fill` 独自排队、
bot 填房、打到有人赢；`match-takeover` 一个人走了、房间交给 bot、打到有人赢；
`match-grace` 断开 150 ms 就回来、**不许**被交出去）+ 一条必须红
（`match-dup`：同一个账号排两次，第二次 `409`）。
第 40 条 `match-rules` 检查无效规则在启动时被拒、源文件后续改动不会影响已启动的撮合，
并验证两位玩家经撮合进入房间后和服务器得到同一个终局哈希。第 27、40 条共用
同一个录像目录，验证两次启动的撮合器各自开的 1 号房保存为不同文件，且均可独立回放。

四条变异验证（每条都跑 `go test` + 整张 31 条的表）：

| 变异 | 预测 | 实测 |
|---|---|---|
| ① 入座时不清掉线计时（`goneAt`） | `match-grace` 红 | **只有 `match-grace` 红**：回来了的席位照样被判放弃、交给 bot，bot 撞 `SeatTaken`，`rejects≠0` |
| ② 填 bot 的条件永远不成立 | `match-fill` 红 | **只有 `match-fill` 红**：独自排队的人一直等到超时。单测 `TestFillWaitsAndThenFills` 也红 |
| ③ bot 票不带 `takeover=1` | `match-takeover` 红 | **只有 `match-takeover` 红**：房间判了放弃、拉起了 bot，但 bot 被 `TicketScope` 拒在门外，一局没人赢 |
| ④ 不查重复排队 | `match-dup` 红 | **只有 `match-dup` 红**：同一个账号被凑进同一局的两个席位，第三个人永远等不到。单测 `TestDuplicateIsRefused` 也红 |

①③ 的 `go test` 是绿的：放弃判定（`core`）和开房间（`matchd` 的 `launcher`）
今天只有闸表在验。

**一条和变异无关的红，以及它揭出来的 bug。** ④ 第一次跑的时候
`match-takeover` 也红了 —— 接手的 bot 在一局快打完时连吃三次
`Reject(BadStamp)`。④ 改的是排队去重，和那一局毫无关系，所以那条红说的是
别的事：`bot-seat` 按**想之前**的 tick 盖戳，而搜索期间服务端一直在走。480 Hz
下 60 tick 的提前量只有 125 ms，机器一忙、一次搜索超过 100 ms，整个回合的
意图就落到 `confirmedUpto` 后面去了。修成"想完先 `poll`、从服务端最新的
许诺往后盖"，并用一次人为插进去的 300 ms 搜索验证：旧版本 `rejects=168`、
一局跑满上限没有赢家，修过的版本 `rejects=0`、打完。那一局的旧 `lag max`
读数是 **0**（它只在两次 step 之间取样）—— 所以现在 `bot-seat` 多打印一个
"想完那一刻落后多少"。修完之后整表重跑一次全绿，④ 重跑一次只红 `match-dup`。

## 账号（M5 第三刀）

```bash
./scripts/dev-match.sh
cargo run --release -p sim-dev -- --match http://127.0.0.1:7950 --name alice
```

`--name` 在 gated 登录，**号码由账号存储分配**（不再是谁报什么就是什么），
窗口带着会话去排队。alice 下次登录还是同一个号码。

**没有密码。** OVERVIEW §20.2：L1a 身份在 Steam 下"这一整块被 Steamworks
替掉"，而这个项目的范围是 PC / Steam。所以登录是"某个**平台**担保了一个外部
ID"：今天只有 `dev` 平台（报名字就行，`gated -allow-dev-signin` 才开），`steam`
平台（`AuthenticateUserTicket`）插进同一个 `Store.SignIn`，链上别的东西不用改。

**签票权分成三种，各自只能替一种人说话：**

| 凭据 | 能签 | 越界的后果 |
|---|---|---|
| 会话 | 会话那个人自己的票 | 请求里带 `account` → 400 |
| 服务凭据（matchd 持有） | 只有 bot 区间（≥ 1<<62）的票 | 签真人 → 403 |
| `-dev` | 任何人 | 和 `-db` 互斥，闸表的前 31 条用它 |

matchd 不带 `-dev` 时，排队必须带会话：它问 gated `whoami` 拿号码，再**转交那个
会话**去要那个人的票，自己不持有任何能替真人签票的凭据。收到 `?account=` 是
401，不是忽略。

**Steam 平台**（`hosts/gated/steam.go`）：

```bash
go run ./hosts/gated -db … -steam-key steam.key -steam-appid 480 …
# 客户端：POST /v1/signin?platform=steam&ticket=<GetAuthTicketForWebApi 的票，十六进制>
```

gated 拿票去问 Steam Web API（`ISteamUserAuth/AuthenticateUserTicket`，身份串
`boom-squad-gated`），回来的 SteamID 就是外部 ID，之后走和 `dev` 平台同一个 `SignIn`。
票不对 401（让玩家重新拿）、VAC / 发行商封禁 403、Steam 连不上 502 —— 而且 502 的回答里
**不带 key**（Go 的 HTTP 错误会带 URL，URL 里有 key）。家庭共享时账号跟**玩的那个人**
（`steamid`），不跟拥有者。key 从文件读，不进 argv。

**今天只在一个假的 Steam API 上测过**（`steam_test.go`：同一个 SteamID 两次登录是同一个
号、三种拒绝、key 不外泄）。真测要 App ID 和发行商 Web API key；客户端那一侧（从 Steam
客户端拿票）要 Steamworks SDK，还没接。

**存储有两份实现：内存和 PostgreSQL。** 一套一致性测试对两份跑同样的断言（首登
建号、再登同号、不同平台不同号、会话往返、到期即失效、伪造被拒、50 路并发首登
恰好一个号）。**开发机上不装 PG**（一个决定），所以 PG 那一份只在 CI 里跑：
`GATED_REQUIRE_PG=1` 让它缺席时判失败，不是跳过；闸表里那个账号模式的 gated 在
CI 里也连同一个 PG（`GATED_DB`）。

两条之前只是注释、现在是数据库约束的东西：`player.id < 1<<62`（真账号永远撞不上
bot 账号），以及 `player_auth` 的主键 + `ON CONFLICT`（并发首登不会建出两个人）。
会话在库里只存 `sha256`：库被拖走了也拿不到一个活的会话。

闸表第 32–37 条：一条绿（`acct-play`：alice 和 bob 登录、排队、打出 golden；
alice 再登录还是同一个号码；alice 的票是凭她的会话签的）+ 五条必须红，其中四条
用 `curl` 直接断言 gated 的状态码 —— 它们验的是门，不是哪个客户端的礼貌。

六条变异验证（前四条跑 `go test` + 整张 37 条的表，后两条只有 `go test` 够得着）：

| 变异 | 预测 | 实测 |
|---|---|---|
| ① 会话签票时接受请求里的 `account` | `acct-other` 红 | **只有 `acct-other` 红**：alice 的会话要到了一张票（200，应为 400） |
| ② 不比对服务凭据 | `acct-no-service` 红 | **只有 `acct-no-service` 红**：伪造的服务凭据签出了 bot 票（200，应为 401） |
| ③ 服务凭据能签真人 | `acct-service-human` 红 | **只有 `acct-service-human` 红**（200，应为 403） |
| ④ 非 dev 的 matchd 信任 `?account=` | `acct-spoof` 红 | **只有 `acct-spoof` 红**：报号码的客户端被收进队列，一直等到超时 |
| ⑤ 会话不查过期（内存） | 一致性测试红 | **`TestSessions` 红** |
| ⑥ 内存存储首登不加锁 | 并发首登红 | **`TestConcurrentFirstSignIn` 红** |

②能红是变异验证**之前**修出来的：`acct-no-service` 最初发的是一个**没有**
`Authorization` 头的请求，那种请求在走到凭据比对之前就被拒了 —— 把比对删掉，
那条闸照样绿。现在它带一个伪造的凭据。①–④ 的 `go test` 是绿的：gated 的签票
路由和 matchd 的排队路由今天只有闸表在验。⑤⑥ 的 PG 那一半（去掉
`ON CONFLICT`、去掉 `expires_at > $2`）只在 CI 里够得着，这台机器上没有验过。

## 经济（M5 第四刀）

`svc/econ`（库）+ `hosts/apid`（服务）：OVERVIEW §20.3–§20.5 的钱包、流水、购买事务。
**只有 PostgreSQL 实现** —— 这里的正确性就是 PG 的事务语义（条件 UPDATE、行锁、
CHECK、ON CONFLICT），一个用锁模拟的内存版本在并发闸上永远是绿的。

```bash
go run ./hosts/apid -db postgres://… -gate http://127.0.0.1:7900 -allow-dev-iap
# 全部要 Authorization: Session <hex>（gated 登录拿到的会话）
curl -X POST -H "Authorization: Session $S" 'http://127.0.0.1:7960/v1/dev/iap?gems=50&order=test-1'
curl -X POST -H "Authorization: Session $S" -H 'Idempotency-Key: k1' 'http://127.0.0.1:7960/v1/purchase?sku=coins_100'
curl -H "Authorization: Session $S" http://127.0.0.1:7960/v1/wallet
go run ./hosts/apid -db postgres://… -reconcile     # 对账：SUM(流水) == 余额，有不符退 1
```

- 表在 `svc/pgschema/schema/002_economy.sql`，和 gated 的账号表是**同一条迁移序列**
  （`player_currency REFERENCES player`，§20.3）
- 购买：第一句是幂等闸门（`ON CONFLICT DO NOTHING`，同一个键第二次什么都不做）；
  扣款是条件 UPDATE（`WHERE 余额 + delta >= 0`，兼做余额检查，没有先读后写）；扣钱和
  发货在一个事务里
- 商城只卖 `gems → coins`；`coins → gems` 永久禁止（§20.1），`TestNoSkuSellsGemsForCoins` 守着
- `/v1/dev/iap` 是真钱入口的替身：真的收据校验要 Steam 平台，现在直接信任调用方

**开发机上没有 PG**（一个决定），所以经济的测试在本机跳过、只在 CI 里跑
（`PG_REQUIRED=1` 让缺席判失败）。

**对局结算**（OVERVIEW §17.9）：`matchd -api URL` 开局前在 apid 插一行
`battle_record`（`running`），并把 `-battle-id` / `-settle` 交给房间；房间收场后把
事实（谁赢了、第几 tick、终局哈希）POST 给 apid，失败退避重试。结算事务的第一句是
`UPDATE battle_record SET status = 'settled' WHERE status = 'running'` —— 只会成功一次，
所以重试安全；发金币（赢 30、输 / 平 10、bot 不拿）和写流水在同一个事务里。
§17.9 的房间 → 结算是一条 Redis Stream，这里是 roomd 直接 POST —— 替身。
**等级分和战绩**（`005_rating.sql`、`svc/econ/rating.go`）：结算事务里同时更新
`player_rating`（Elo，K = 32，起始 1000）并给每个真人写一行 `player_battle_stats`。
**只有全员是真人的局计分** —— bot 填过席位的局不动 MMR（否则刷 bot 就能刷分），但战绩
照样记（`rated = false`）。`GET /v1/profile` 返回 `mmr` / `games` / `wins`。读分用
`FOR UPDATE`：同一个人的两局同时结算时，后一局读到的是前一局之后的分。

### 待验证（"先快速开发、验证靠后"欠下的）

- [x] 第一次 CI：`svc/econ` 的三条 PG 测试（并发扣款 / 重复投递 / 对账）——
      2026-11-30 在 GitHub Actions 上第一次跑，绿（run 46422454543）
- [ ] 等级分：`TestSettleRates` 只在 CI 跑（`TestElo` 本机能跑）
- [ ] 对局结算：`TestSettleOnce` 还没在 CI 跑过；matchd → apid → roomd → apid 这条
      端到端的链路没有任何测试（本机没有 PG，跑不起 apid）
- [ ] §20.10 的配对验证：拆掉条件 UPDATE（TOCTOU）、拆掉幂等闸门、拆掉写流水，
      对应的测试必须变红 —— 计划是做成 CI 里每次都跑的 `scripts/econ-pairs.sh`
- [ ] `apid` 的 HTTP 层没有测试
- [ ] 迁移搬家（`hosts/gated/schema` → `svc/pgschema`）之后没重跑闸表（本机闸表用内存
      存储，不经过它；CI 的闸表会经过）
- [x] §20.10 的 bitset 闸：`scripts/append-only.sh`，CI 的 lint job 里跑（见下面「装饰物」）
- [ ] 装饰物：`TestBuyCosmetic` 只在 CI 跑；`append-only.sh` 在 GitLab 的默认克隆深度（20）
      之外的那种推送会因为拿不到基准提交而红 —— 那是"失败而不是跳过"，但还没在 CI 上验过

### 装饰物（§20.6）

```bash
curl -H "Authorization: Session $S" http://127.0.0.1:7960/v1/cosmetics
curl -X POST -H "Authorization: Session $S" -H 'Idempotency-Key: h1' 'http://127.0.0.1:7960/v1/cosmetic/buy?id=hat_party'
```

- id 表在 `content/cosmetics.txt`（一行一个），**行号就是 bit 下标**；拥有什么存成
  `player_cosmetic.owned` 一个 `BYTEA` bitset —— 一次读、一个列（§20.6）
- 那张表**永久只许追加**：`scripts/append-only.sh` 拿这次推送之前的那个提交来比，
  旧的 id 序列不是新的前缀就红。重排一次的后果不是报错，是有人的帽子变成了别人的墓碑
- 价钱在 `svc/econ/cosmetic.go` 的 `CosmeticPrices`（金币）；表里有、价钱表里没有的 id
  是"不卖"（活动送的）。买的形状和 `Purchase` 一样：幂等闸门第一句、条件 UPDATE 扣金币、
  同一个事务里置位；已经有了就在扣钱**之前**拒（409）
- 于是有了第一条完整的循环：**打一局 → 赢了 30 金币 → 攒够了买一顶帽子**

### 窗口里看账号（`sim-dev --match --name --api`）

`sim-dev --match … --name alice` 登录之后问 `apid`（`--api`，默认
`http://127.0.0.1:7960`）一次：控制台打一行钱包 / 等级分 / 拥有的装饰物，标题栏带上
`coins N rating M`。一局打完再问一次 —— 结算是房间收场之后异步上报的，所以它等到场数涨了
（最多 5 秒）—— 打出这一局的差值：`coins 200 -> 230, rating 1000 -> 1016`。
`apid` 连不上就打一行说明，照样打（账号服务挂了不该让人打不了）。

`roomnet::account` 是三次 GET（`/v1/wallet`、`/v1/profile`、`/v1/cosmetics`），只用 std；
它的测试起一个假的 apid（本机 TCP），验三个接口都读进来、每次都带着会话。
**本机看不到它真的工作**：`apid` 要 PG，而开发机不装 —— `dev-match.sh` 里没有 apid，
窗口会打那行"账号服务连不上"。窗口里买东西、换装饰物是 M6 的 UI，还没做。

## 击退 + 手雷弹跳 + 集束炸弹 + 岛屿和水（M6 第一刀）

被爆炸打到的虫子会飞起来：背离爆心、带一点向上的分量，初速度和这次掉的血成正比
（`KNOCK_PER_HP`，上限 `KNOCK_MAX`，都在 `crates/sim/src/worm.rs`）。飞行受重力、
一像素一探地走（子步进，和抛射物同一个理由），**碰到任何东西就结束**，交回给下落
规则 —— 落地伤害从飞行的**最高点**算。回合要等所有虫子都不飞了才换手。

- `Worm` 16 → 32 B（`flying` + 定点的飞行位置和速度），`State` 531,248 → 531,504 B。
  三处编译期断言（`State`、`UndoLog`、非地形头）一起红、一起改 —— 没有别的东西悄悄变了大小
- **golden 哈希变了两次**：`0xe77e7b8f50af16a3` → `0x5c8c9a4c6e192304`（击退）→
  `0x92bf2abba928c032`（手雷弹跳，武器表多了一位，`M0_WEAPONS_HASH` 也跟着变成
  `0x9dd5a23d2800d3b3`）。`sim::golden::M0_HASH` 的历史表里各记了一行。
  击退带来的时间线变化只有一处：tick 214 多了一次 `WormDamaged 3`：
  回合 2 自伤的那只虫子被炸飞、落地摔掉 3 点。回合边界（169 / 245 / 384 / 455 / 815）
  一个都没动，所以闸表里那些量出来的 tick 都还成立
- 原生 / wasm / FFI 三条路径重跑过，新哈希逐位一致（`sim-check`、`wazero-check`、`wazero-ffi`）

**手雷弹跳**：武器表的新位 `W_BOUNCE`（`crates/sim/src/weapon.rs`），手雷带着它。引信
还在走的时候撞地形不爆：速度沿地形法线（`Terrain::normal_at`，3×3 Sobel）反射、再减半
（`BOUNCE_KEEP`），引信到点才空爆；撞到虫子照样爆。没有引信的武器带着这一位撞地就爆 ——
否则它会永远弹下去。golden 场景里那颗手雷是高抛空爆、没碰过地，所以弹跳这条路径只有
`tests/projectile.rs` 的两条测试在跑。

**集束炸弹**（槽 3，按 `4`）：母弹炸得小，炸开时朝上撒出 5 颗子弹（槽 4，一个固定的
对称扇形 `CLUSTER_FAN`，不抽随机 —— 随机要多消耗一次 `State.rng`，之后每回合的风都会变）。
子弹那把武器 `max_power = 0`：选不了、发不出去，只能被母弹撒出来；bot 的搜索网格于是从
81 变成 108（3 → 4 件可选武器）。golden 场景没用它，所以它的路径由
`tests/projectile.rs` 的两条测试覆盖。哈希又变了一次：`0x9e73a5e6d7f84921`（武器表
`0x097df6e4aef3f2cc`）。

`KNOCK_PER_HP = 0.1 px/tick/HP`、`BOUNCE_KEEP = 0.5`、`CLUSTER_FAN` 都是**占位手感值**，没有调过。

**岛屿地图 + 水**：

```bash
cargo run -p sim-dev -- --islands          # 热座，岛屿地图
MAP=islands ./scripts/dev-match.sh         # 撮合开的房间全用岛屿地图
```

- 地图种类在**地图种子的最高字节**里（`MapKind`：`0x00` 经典、`0x01` 岛屿），于是
  `map_seed` 仍然完整地决定一张图，开局契约和录像头一个字节都没改
- 岛屿图 = 经典那条地表被一条低频的波整列挖空成几段海峡；水面 `ISLAND_WATER_Y`
  （y = 472）在所有地表之下
- 水面在 `State::water_y`（0 = 没有水），是从 `reserved` 里拿的 4 个字节：经典图在那里
  是 0，于是 **golden 哈希没变**（`0x9e73a5e6d7f84921`）。经典图仍然没有水，掉进深坑的
  虫子仍然走 `DEATH_VOID`
- 脚底到了水面就淹死（`DEATH_WATER = 4`），一处判（飞、掉、走三条路之后）；炮弹落水是
  `OutOfBounds`，`param = 1`，沉掉不炸（在地形之后判：岛脚是实心的，照样是撞地）
- 摆虫子的搜索半径 16 → 160：等分点落在海面上时 16 像素找不到地，而找不到的后果是这只
  虫子不上场
- 岛屿图上的一局 bot 对战经过网络打完：服务端（wasm）和两个 bot（原生）同一个哈希、
  `diverged=0`，2,408 tick 就分出了胜负（经典图约 6,900 —— 掉海里死得快）
- `tests/water.rs` 五条：只有岛屿图有水、海峡至少两座岛、每只虫子都找到岛、悬在海峡上的
  虫子淹死、落进海峡的炮弹沉掉

### 规则内容块（`Rules`）

手感参数现在是**内容**，不是代码里的常量：`crates/sim/src/rules.rs` 的 `Rules`
（走路能爬多高 / 能走下多深、下落速度、摔伤阈值和除数、击退系数和上限、弹跳保留、
水面），64 字节，在 `State` 里紧跟武器表。

- 它和武器表一起由 `State::load_default_content` 装（宿主的 `sim_load_default_weapons`
  走的就是它，Go 那边一行没改）。装内容是一步，不是两步 —— 测试里两个只装了武器表
  的 harness 当场红了（规则全零，手雷弹回 0 速度），那正是这一步要防的开局
- 武器表 + 规则表一起是哈希里的 `content` 段（原来叫 `weapons`），也就是录像头的内容
  指纹：两边规则不一样，录像放不出来、第 0 tick 就哈希不一致。`tests/rules.rs` 断言
  改一条规则只改 `content` 段
- 地图只说**有没有水**（`State::water`），水面在哪是 `Rules::water_y`（`State::water_level`）
  —— 宿主是先装地图后装内容，水面要是装地图时读的，那时规则表还是零
- 原来的常量（`worm::MAX_STEP` 等）留着，是默认值的唯一来源；`Rules::m6_default()`
  是从它们拼出来的
- `State` 大小没变（531,504 B）：64 字节从 `reserved` 里拿（248 → 184）
- golden 哈希 → `0x447c27b92e1bef74`，内容指纹 → `0x08b8b57dd0458311`。**物理没变**：
  golden 的逐事件时间线测试一条没改照样过，变的只是布局和内容指纹

### 换内容：`roomd -rules`

```bash
go run ./hosts/roomd -rules content/rules-example.txt -v
cargo run -p sim-dev -- --rules content/rules-example.txt
```

- **内容 = 武器表 + 规则表**（`sim::content::Content`，320 字节）。它是开局契约的一部分：
  服务端定下一份，**经 `Welcome` 原样交给每个客户端**，客户端装的是同一份字节
  （`replay::open_with_content`）。`Welcome` 因此变长（40 → 360 字节），`SIM_VERSION`
  2 → 3 —— 没升级的客户端拿到的是一次准确的 `VersionSkew`，而不是一次 `BadLength`
- 装内容**先验后装**（`Content::validate`）：`fall_speed = 0`（虫子永远悬着）、保留位非零、
  一把能选的武器都没有…… 在装的那一刻被拒，什么都不改
- 内容文件是 `key = value` 文本。[示例](content/rules-example.txt) 同时修改摔伤、击退和
  火箭筒伤害。武器字段用 `weapon.<槽位>.<字段>`，例如 `weapon.0.damage = 24`。
  槽位从 0 开始。0 是火箭筒，1 是手雷，2 是迫击炮，3 是集束炸弹，4 是集束子弹，
  5 是空袭，6 是传送。
- 可配置的武器数值为 `max_power`（初速上限）、`blast_r`（外半径）、`blast_core`
  （核心半径）、`damage`（爆心伤害）、`fuse`（引信 tick）和 `carve`（挖除强度）。
  `max_power` 支持分数和至多 4 位的小数，其余武器字段用整数。各槽位的武器类型
  沿用内建配置，未写的字段沿用原值。热座和服务端通过同一份 Rust 解析器加载内容。
- FFI 新增 `sim_content_size` / `sim_content_default` / `sim_content_set` /
  `sim_content_rules_text`（导出 56 → 60）；Go 侧协议镜像多查一项 `sim_content_size`
- 闸 38 `custom-rules`：`-rules` 换了摔伤阈值和火箭伤害，录像中保存了设定的火箭伤害
  值 24。WASM 客户端、原生客户端和房间三方同一个哈希、
  `diverged=0`，而且那个哈希**不是** golden（规则真起作用了）。写这道闸时揪出一个老 bug：
  `room-check --expect ""`（不比终局哈希）从来没跑通过，那条分支一直到不了
- 自定义规则用 `roomd -rules content/rules-example.txt -record match.wrpl` 录制，
  用 `roomcli -replay match.wrpl -expect ""` 独立回放。录像容器版本 2 在输入帧
  后附上 320 字节的完整内容块。播放器校验内容块和头部指纹后才开始模拟。
  默认规则录像沿用版本 1。闸 38 删掉源规则文件后重放，并检查缺失内容块会被拒绝。

`matchd -rules` 给该撮合服务开的房间使用同一份内容。热座重开和 `L` 重放校验也都
使用启动时加载的内容。

### 跳跃 + 空袭（M6 第二刀）

- **跳**：新意图 `IntentKind::Jump = 6`（`x = 0` 往前、`x = 1` 后空翻）。只在瞄准相位、
  当前虫子站在地上时生效；**不结束回合**。sim-dev 里 `J` / `B`
- 跳和击退走同一个飞行机制（`Worm::fly`），差别在 `flying` 的值：`FLY_KNOCKED` 的落地
  伤害从**顶点**算，`FLY_JUMP` 从**起跳点**算 —— 否则平地上跳一下、顶点高过 `fall_safe`，
  落回原地也掉血。`tests/jump.rs` 在一个下坡上跳，断言伤害等于起跳点算法（9），不是
  顶点算法（19）
- 四个初速度（`jump_vx / jump_vy / flip_vx / flip_vy`）是规则表的内容，`Rules` 从
  `_reserved` 里拿了 16 字节（布局大小不变）；规则文件里能改
- **空袭**：武器槽 5，位 `W_AIRSTRIKE`。开火时力度条 = 落点横坐标（`power · WORLD_W`），
  5 颗炸弹从 `y = 0` 落下，间隔 20 像素；受风（测试里整排被吹偏了 ~60 像素 —— 特性）。
  sim-dev 里按 `5`（槽 4 是集束子弹，选不了）
- 协议：Go 侧 `worms/msg.go` 的 `IntentJump = 6`、`intentMax` 跟着改。`SIM_VERSION` 没升：
  旧客户端发不出 6，新意图只是**多出来**的合法值；内容指纹会挡住内容不同的两端
- （跳 + 空袭那一刀时）golden 哈希 → `0x53af3d71202b3caf`，内容指纹 → `0xd57e17b0870b62e6`。golden 时间线没变
  （golden 场景不跳、不用空袭）
- **传送**：武器槽 6，位 `W_TELEPORT`。力度条 = 目标列；虫子落到那一列**最上面**一块
  "身体放得下、脚下有地"的地方（从顶往下扫 `fits_at && supported_at`）。不出弹、不伤；
  消耗回合（`fired = 1`）。那一列的落脚处都在水下 → 打不出去、`fired` 不置、虫子不动。
  sim-dev 里按 `6`。golden → `0x5ff25e9b7c0b34c6`，内容指纹 → `0x27c31ef82f829d7f`
- bot 会跳、也会搜空袭 / 传送了（见上面「bot」一节）。待验证：手感数值全是占位；
  sim-dev 里没画空袭的落点标记

### 绳索（第一版）

- **绳索**：武器槽 7，位 `W_ROPE`。瞄准方向 = 甩钩的方向，力度条 = 钩子够多远
  （`rope_len × 力度`，默认 `rope_len = 320` 像素）。钩子沿瞄准线**每隔半像素**问一次
  地形，第一块实体格的**前一个**采样点是钩点。够不着就什么都不发生，绳索也不算用过
- 钩住了：虫子沿直线、以恒定速度（`rope_speed`，默认 4 像素/tick）被拉向钩点，
  **不受重力**；身体撞上东西就停，然后走普通的下落规则 —— 落地伤害从**停住的地方**算
  （`flying == FLY_ROPE`），不是从甩绳的地方算。发一条 `RopeAttached = 10`
  （`slot` = 虫，`pos` = 钩点，`param` = 绳长）
- **一回合一次**（`Turn::rope_used`，落空不消耗），**不结束回合、不算开火**（`fired`
  不置）：甩完绳回合还在，还能走、还能开一炮
- **半空中打不了任何武器**：跳起来、被绳拉着、正在掉的时候按开火没有反应。以前只有
  跳跃有这条限制；绳索进来之后它对所有武器成立（golden 场景不在半空中开火，哈希没因
  这一条变）
- **为什么没用 `InputFrame.x/y`**（交接文档原来的设想）：绳索要的是「朝哪个方向、够多远」，
  瞄准相位已经有这两个数（角度 + 力度条），线上不需要多两个参数。`x/y` 继续留给真正
  需要一个点的道具（例如搭桥的钢梁）
- 规则表多了两个字段：`rope_len`（1..2048）、`rope_speed`（大于 0、至多 32）。`Rules`
  最后两个保留的 `i32` 变成了它们（布局大小不变）。`RenderView` 里 `WormView` 的一个保留
  字节变成了 `flying`（0 = 不在飞，否则是 `FLY_KNOCKED` / `FLY_JUMP` / `FLY_ROPE`）——
  壳靠它知道绳还画不画、该放哪一种飞行动画。钩点不在 `State` 里，壳从 `RopeAttached`
  事件里记下来
- sim-dev 里按 `7`，绳画成一条从钩点到虫子身体的实线。协议：Go 侧 `worms/msg.go` 的
  `EvRopeAttached = 10`、`wazero-ffi` 的 `evRopeAttached`（`CheckKinds` 两个方向对表）；
  C# 桥的 `WormView.Flying` / `TurnView.RopeUsed` 是原来两个保留字节。`SIM_VERSION` 没升，
  内容指纹会挡住内容不同的两端
- **bot 还不会用绳索**：`grid()` 直接跳过它 —— 绳索不结束回合，在"一发定输赢"的网格里
  没有对应的候选。文档里的搜索规模（988 / 1,960 / 1,984 / 11,488）不变
- golden → `0x42fe465e56f3a8d0`，内容指纹 → `0x3c95f3696684d0a5`（绳索进武器表的那一刀。
  剧本里的绳索是下一刀，见下）
- **剧本里有一次甩绳**（同日）：golden 的回合 4 原来只有一条"主动结束回合"的输入，
  现在在它之前甩一根绳 —— 槽 5 朝右上钩住坡（绳长 169），虫子被拉 39 tick、身体撞上
  坡地停在 (605,371)；`end_turn` 发出的时候它还在半空，Settling 等它落稳。落稳早于
  尘埃落定的 60 tick，所以**回合边界一个都没动**（`TURNS` / `REJOIN_AT` / `CMP_AT` 不用
  重新量）。golden → `0x2ac4c55ea3739a9a`，内容指纹不变
- 于是 wasm 那两列（`sim-check.wasm` 和 `sim_ffi.wasm`）的每一格都跑一次绳索路径，
  宿主那一侧的回执是 `wazero-ffi` 的 `events   fired=5 terminated=4 rope=1 …`：
  绳索那一帧 `Fire` 不产生炮弹，它的回执是 `RopeAttached`，所以那条不变量是
  "终结 + 钩住 + 空中 == Fire"。落空没有任何事件，左边就少一项 —— 照样红
- 第二版没做：荡（挂着的时候摆动、松手）、一回合多根绳、被拉的路上撞到别的虫子

待验证：

- `tests/rope.rs` 的 9 条只在本机 `cargo test` 里跑过，没有做变异验证（例如删掉
  `FLY_ROPE` 停住时对 `fall_from` 的更新、把半像素采样改回一像素）。为剧本里那根绳
  加的 `golden_covers_the_rope`（`tests/turn.rs`）和改过的 `the_script_actually_does_something`
  （`tests/determinism.rs`）同样没有做变异验证
- 剧本里那根绳只覆盖"钩住、沿直线拉、身体撞上停住"。**落空**、拉过去之后再掉下来
  摔伤、一回合第二根绳被拒，这三条仍然只在 `cargo test` 里跑过
- 手感数值（`rope_len = 320`、`rope_speed = 4`）是占位
- sim-dev 里那条绳只按代码审过，没有在窗口里实际甩过。录像回放拖进度条跳过一次甩绳的
  时候，那一根绳不会画出来（钩点只在正常播放时从事件里记）

C# 桥那一条已经补上：2026-12-14 推送之后，GitHub Actions 的 Windows 列重新编译了桥并跑完
900 tick（`C# sim bridge OK: 900 ticks, 3 terrain updates, hash 0x2ac4c55ea3739a9a`）。
同一遍的 12 格矩阵（Linux / Windows / Apple Silicon 原生 + wasm）也都是这个哈希。

## 不许做的事

- `sim` 里出现浮点 —— 由 `no_std` + `deny(clippy::float_arithmetic)` + `Fx`
  不提供任何浮点转换共同封死
- `sim` 里算平方 —— `Fx` 的整数范围是 ±32768，`1024² = 1 048 576` 会被饱和。
  平方走 `i32` 像素空间或 `i64`，见 `isqrt::dist_px`
- 宿主读 `State` 的字节 —— 壳只读 `RenderView` 和 `sim_terrain_blit`（§9.4）
- 宿主自己算派生数据 —— 矩形（`Rect::from_circle`）、炮口（`Worm::muzzle`）、
  身体框（`body_box`）、队伍（`team_of`）、"回合结束了吗"（`Turn::is_over`）
  都只有一份实现（§4.1）。Go 一份、C# 一份、主机端再一份的话，
  **它们错了都不会报错** —— 症状是"有一小条地形永远不刷新"或者
  "准星对着目标，炮弹却从旁边飞出去"
- 手抄事件 `kind` 表而不和 sim 对一遍 —— 宿主侧那张表**必须**手抄
  （Go 的 `const`、C# 的 `enum`），但抄错的症状是**日志的标签错了**：
  数字全合法、每条检查都过，只有"打中六个人"被打印成"换了六次手"。
  闸是 `sim_event_kind_name` + `wazero-ffi::checkKinds`
- 手改 `crates/sim/src/trig_table.rs` —— 改它等于作废全部 golden 录像
- 翻译 `sim-check` 输出里的列名和判定词（`cell` / `golden` / `RESULT` /
  `OK` / `PASS` / …）—— CI 和 `wazero-check` 要 grep 它们。
  **翻译它们等于让 CI 的判定依赖 locale。** 只有散文进 `loc`

## 改了物理行为之后

`tests/determinism.rs::golden_replay_matches` 会变红。**这是特性。**
确认行为变化是有意的，然后改那个常量。同理
`tests/trig.rs::table_is_frozen` 对三角表。

## 重新生成三角表

```bash
cargo run -p gen-tables > crates/sim/src/trig_table.rs
```

**正常情况下永远不需要跑这个。** 它不是 build.rs：`f64::sin` 走 libm，
不同平台／不同版本可以差最后一位，每次构建重新生成就成了确定性破口。

## 加一种语言

改 `crates/loc/src/lib.rs`：加一个 `Lang` 变体，把 `LANG_COUNT` 加一，
补进 `LANGS`。然后编译器会把 `Msg::strings` 里**每一条**消息都标红，
直到每条都给了译文 —— 漏译是编译错误，不是运行期的空白标签。

## 待办

- `sim-dev` 用的是 `minifb`，不是文档里写的 SDL3。理由见
  `crates/sim-dev/Cargo.toml` 的注释：SDL3 在 Windows 上的安装摩擦
  直接攻击 `sim-dev` 存在的理由（`cargo run` 两秒出画面）。
  需要音频／手柄／调试面板时再换。
- CI 在 GitLab 上跑起来了（runner tag `evol-dev`，docker executor），
  2026-11-05 第一次全绿。**六个 job 约 15 分钟**，覆盖 **Linux 原生、
  wasm、以及 aarch64 的指令集那一半**。
  `.github/workflows/ci.yml` 留着，但在自建 GitLab 上**永远不会被触发**
  —— 两份文件验的是同一批东西，能验到的列不一样，别当成同一份。

  **arm64 那一列跑的是整套 `cargo test`，不只是 `sim-check`**：
  `CARGO_TARGET_AARCH64_..._RUNNER` 指向 `qemu-aarch64-static`，于是
  `cargo test --target aarch64-unknown-linux-gnu` 的产物也交给 qemu 执行。
  `isqrt`、`Fx` 的饱和、`UndoLog` 的 `#[repr(C)]` 布局这类东西只有
  `cargo test` 在验，而它们恰恰是换指令集之后最先分叉的地方。

  **`roomd:gates` 一个人占掉四分之三**（实测 672 s / 746 s，其余五个加
  起来 4 分钟）。它跑 `go test ./core/... ./worms/...`、§18 的依赖方向
  检查、以及闸表那 41 条 —— 前 16 条每条都是一局 900 tick 的锁步对战，
  17–19、39 和 41 是 bot 的，20–26 是票据的，27–31 和 40 是撮合器的，32–37 是账号的
  （闸表在这台开发机上 1 分 51 秒 → 2 分 38 秒 → 3 分 22 秒 → 4 分 25 秒 →
  4 分 35 秒（37 条）→ 约 4 分 40 秒（38 条）→ 4 分 04 秒（39 条；整表的耗时
  看机器忙不忙，多出来的那一局本身约 5 秒）；GitHub 的 Linux runner 上 41 条是 3 分 55 秒，
  上面 672/746 是 GitLab runner 上加 bot 那三条之前的）。这个 job 还带一个 PostgreSQL 服务容器：账号存储的 PG
  那一份**只在这里跑**（开发机不装 PG），`GATED_REQUIRE_PG=1` 让它缺席时
  判失败而不是跳过。
  它继续长的话，先并行，不要减闸。

  ~~第 3 列还缺 darwin 那一半，只能靠一台 Mac（M0 验收 ⑥ 只卡这个）。~~ **2026-11-30 补齐**：GitHub Actions 的 `macos-latest` 跑了 `aarch64-apple-darwin`，12 格矩阵全绿。之前缺它是因为 workflow 里的 `macos-14` 被下线了，那一格每次 1 秒就被取消、矩阵随之 skipped（不是红的）。
  第 2 列（Windows）在开发机上手跑。

  刻意不写一份"把四列都列上"的 `.gitlab-ci.yml`：GitLab 上一个
  `tags:` 匹配不到任何 runner 的 job 会**永久 pending**，既不红也不绿。
  按这个仓库自己的标准，那比没有这道闸更糟 —— 它看起来像在跑。
  要补列，先有 runner，再加 job，顺序不能反。
- Unity 侧的 R8 纹理上传（M1 的最后一块）。sim 这边
  `sim_terrain_blit` / `sim_terrain_w` / `sim_terrain_h` 都已就位，
  按 OVERVIEW §0.5 顺延。
- 矩阵里 `scratch` 预填那一维目前是**空转的**：挖洞纯局部，没有任何代码
  读 `Scratch`。这件事写在 `crates/sim/src/scratch.rs` 里，因为
  **一个空转的检查看起来和一个有效的检查一样绿**。悬空块判定（§4.7，
  建议不做）是第一个会用到它的东西。

### M2 刻意没做的（都有理由，不是忘了）

| 没做的 | 为什么 |
|---|---|
| 击退 | 要给 `Worm` 加速度字段 —— 那会改 `State` 布局和哈希，而 M2 的目标是把回合跑通，不是把物理做全 |
| 手雷弹跳 | 要一个反射 + 能量损耗模型，而 M2 的手雷靠引信空爆就够验回合状态机了 |
| 落水 / 淹死 | 世界下边界现在是 `DEATH_VOID`（掉出世界）。水位是一条**内容**，该和 `Rules` 一起进表 |
| `MAX_STEP` / `MAX_FALL` / `SETTLE_TICKS` 进 `Rules` 内容块 | 它们现在是 `sim` 里的常量。进表要先有表（§11），而表要先有上传口 |
| `sim_weapons_upload` / `sim_terrain_upload` | 真正的内容／地图管线（§4.8 / §11）。现在是 `sim_load_default_weapons` / `sim_load_test_map` 两个**内建**入口，文档里标着"这不是管线" |
