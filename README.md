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
cargo test                  # 150 个测试，0.5 秒
cargo test --release        # 必须和 debug 得到同一批哈希
cargo clippy --all-targets  # 必须零 warning
./scripts/matrix.sh         # 确定性矩阵（这台机器能跑的那 6 格）
./scripts/roomd-gates.sh    # 联机闸表（16 条：8 绿 + 8 必须红）
```

`sim-dev` 的操作：

| 键 | 作用 |
|---|---|
| `← →` | 走（**持续状态**：按下发一帧 `Move(±1)`，松开发一帧 `Move(0)`） |
| `↑ ↓` | 抬高 / 压低炮口（跟着朝向，和经典一致） |
| `Z X` | 力度 ∓ |
| `1 2 3` | 选武器（火箭 / 手雷 / 迫击炮） |
| `空格` | 开火 |
| `Enter` | 主动结束回合 |
| `Shift` | 加速 |
| `P` 暂停 ・ `.` 单步 ・ `R` 重开 ・ `L` **重放校验** ・ `Esc` 退出 |

`L` 用输入日志从头跑一遍再比对哈希 —— 窗口里那一局和矩阵里那一格
必须是同一个东西。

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
darwin。所以第 3 列记成 ⚠️ 而不是 ✅，缺的那一半只能靠一台 Mac。
同理它**不**记成"第 5 列"：和第 3 列同一个指令集，信息量几乎全重叠，
它是替身而不是新维度。

一句关于这个"绿"的说明：它蕴含哈希相等，不只蕴含进程退出了。
`sim-check` 在 `RESULT FAIL` 时 `exit(1)`，四个 Go 宿主同样，而
`.gitlab-ci.yml` 里那行 `test -s ticks10k.hash` 专门挡住"期望值是空串
所以什么都没比"这条假绿路径 —— 一个永远通过的闸和没有闸是一回事。

**哈希相等不蕴含"有游戏在跑"。** 一个从不换手、谁也不掉血的场景的哈希
一样稳定，而只被 `cargo test` 覆盖的路径从来没有在 wasm 上跑过（§3.5）。
所以 golden 场景里那 6 个回合、4 发炮弹、3 个洞、1 次掉血也由宿主数一遍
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
replay   408 bytes = 128 header + 14 x 20 frames, magic "WRPL"  OK
replay   408 bytes survived a round trip through sim-golden.wrpl  OK
replay   played back from disk, 0xe77e7b8f50af16a3  OK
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

`State` 现在是 **531,248 B**（地形 524,288 B + 其余 6,960 B），所以宿主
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
| `loc` | 用户可见文字的字符串表。`no_std`，零依赖，默认英文 | `forbid` |
| `gen-tables` | 生成 `sim/src/trig_table.rs`。跑一次，输出签进仓库 | 无 |

`roomnet` 带一个 bin `room-check`：**第二份客户端实现**，跑的是**原生**
sim（`roomcli` 跑的是 wasm）。它存在的理由不是方便，是闸 —— minifb 要
X11/Wayland，所以 `sim-dev` 在两份 CI 里都被排除在外，联机那一半的逻辑
写进它就等于写进一个没有闸的地方。写在 `roomnet` 里，闸打在 `room-check`
上，于是**CI 验得到的那一半几乎等于全部逻辑**。

Go 侧有四个程序，前两个问的是**两个不同的问题**：

| 程序 | 问的问题 | 怎么拿到答案 |
|---|---|---|
| `hosts/wazero-check` | wasm 里的 sim 算出同一个哈希吗 | 跑 `sim-check.wasm`（WASI command module），解析它打印的文字，和原生那一列逐格比 |
| `hosts/wazero-ffi` | 经 FFI 驱动它的那条管线对吗 | 跑 `sim_ffi.wasm`（没有 main、没有 stdout），自己在线性内存里开 arena，用**指针**调 `sim_step` / `sim_terrain_blit` |
| `hosts/roomd` | 房间服务端 | 一个 goroutine 独占一个 wazero 实例，拥有时钟，定序输入，广播 `Confirm` |
| `hosts/roomcli` | 无头客户端 + 全部证伪开关 | 连上去、跑同一份 sim、在回合边界自报哈希 |

第一个能推翻 wazero 选型，第二个不能 —— 但第二个是 Unity 和服务端将来
真正要走的那条路。两件事混在一个程序里，失败时就分不清"是 wasm 算错了"
还是"是宿主把输入填错了"。

后两个加起来回答第三个问题：**同一份 sim，三个进程，一条 TCP 连接，还算出
同一个哈希吗**。判据不是宿主自己算出来的 —— 见下一节。

## 跑一局联机对战

```bash
cargo build --release -p sim-ffi --target wasm32-unknown-unknown
cargo build --release -p roomnet

# 一条命令把 16 道闸跑完（8 条必须绿 + 8 条必须红）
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
回合边界的比对结果。`lag` 就是**自己准星的那 100 ms 延迟** —— 没有预测/
回滚（M4.5），瞄准发的是绝对值而基准取自 `State`，而 `State` 落后一个确认
窗口。那个数是量出来的，不是写在注释里的。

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

闸表里有八条**必须红**的（`-bad-version` / `-bad-behavior` / `-stamp-tick` /
`-spoof-seat` / `-drop-frame` / `-skip-intent`，加上原生客户端的
`--drop-frame` / `--skip-intent`）。它们红不了，前八条绿就不说明
任何事情 —— 写这张表的时候 `-skip-intent` 真的没红过（另一条发送路径绕开了
那个开关），而那一刻五条"绿"一文不值。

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

## 投机与回滚

`sim` 能往前推几步再**逐字节退回原样**（`crates/sim/src/undo.rs`，
OVERVIEW §8.2 ③）。bot 的 rollout 搜索和客户端预测要的是同一个机制，
这一刀只做机制，两个用户都还没做。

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

```bash
cargo test -p sim --test speculation                       # 9 条闸
go run ./hosts/wazero-ffi -v | grep undo                   # wasm 里经 FFI 再验一遍
cargo test --release -p sim -- --ignored --nocapture measure_rollback_cost
```

最后那条**不是闸**，它是上面那几个数的来源 —— 没量过的数不写进判据。

两边都做过变异验证：把 `UndoLog::rollback` 里的地形还原拆掉，Rust 侧
9 条里 5 条转红，wasm 侧 `RESULT FAIL`。闸里的「每次回滚之后字节相同」
单独很容易假绿（一个什么都不做的 `begin` 照样通过），所以每一条逐字节
断言旁边都有一个「投机段真的挖了地、真的扣了血」的计数器断言，外加一条
把 `rollback` 换成 `end` 的配对验证 —— 那一跑的哈希**必须**变。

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
  检查、以及闸表那 16 条 —— 每条都是一局 900 tick 的锁步对战。
  它继续长的话，先并行，不要减闸。

  **第 3 列还缺 darwin 那一半，只能靠一台 Mac**（M0 验收 ⑥ 只卡这个）。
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
