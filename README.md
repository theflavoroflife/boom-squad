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
./scripts/roomd-gates.sh    # 联机闸表（45 条：24 绿 + 21 必须红），本机约 6 分钟
./scripts/dev-match.sh      # 本机起 gated + matchd，然后用 sim-dev --match 排队（见「撮合」）
./scripts/pg-local.sh       # 要 PostgreSQL 的测试在本机跑（便携版 PG 17，第一次下载约 330 MB；见「账号」）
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

用 `--replay 路径.wrpl` 可在窗口里回放默认规则录像或自带内容的新版录像（容器版本 3 的录像
还带着每个席位开局戴的装饰物：控制台一席一行 `-- replay seat 0 wears hat_party, grave_cross`，没戴是 `-`；
窗口里也把每队戴着的画在那队虫子的头上，形状见下面「窗口里看账号」）。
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

完整矩阵是 **5 个目标 × 3 种 `scratch` 预填 = 15 格**，跑同一份 golden
录像，哈希必须全等（OVERVIEW §3.5）。

```bash
cargo run -p sim-check -- -v          # 本机原生那一列（3 格）
cargo build --release -p sim-check    # 下面那行比的原生二进制是 release 的这一份
go run ./hosts/wazero-check -v        # wasm 那一列，并和原生逐格比
go run ./hosts/wazero-check -ticks 10000
go run ./hosts/wazero-ffi -v          # 同一个 sim，但经 FFI 指针驱动
bash scripts/android.sh check         # Android 那一列（x86_64 模拟器上的 sim-check）
```

**Android（2026-12-23）**：`scripts/android.sh build` 用 NDK 自带的 clang 把 `sim-ffi` 交叉编成
`arm64-v8a` / `x86_64` 两份 `libsim_ffi.so`（给 Unity 当原生插件，ARCHITECTURE §2.5）；`check` 起（或用已经开着的）
模拟器，把 x86_64 的 `sim-check` 推上去跑 golden：三种预填 + m0 都是 `0xfafc2545691994d2`，退出码 0 —— 和桌面、wasm、
Linux 同一个哈希。这是第 5 个目标；GitHub 的 CI 里也有这一列了（`android` job：交叉编两份 `.so`，
再在 runner 的 x86_64 模拟器上跑 `check`，2026-12-23 加），arm64 真机上还没跑过。

**C# 绑定按平台走**（2026-12-23）：`SimNative.Library` 在 iOS 上是 `__Internal`（静态链接），其余平台都是 `sim_ffi`
（Android 的运行时自己补成 `libsim_ffi.so`）；两个名字各有 csc 编出来的检查（`TestSimNativeLibraryNameFollowsThePlatform`）。
把编好的库装进 Unity 工程：菜单 **Boom Squad → Install mobile sim plugin**（`Editor/MobilePlugins.cs`，把两份 `.so` 放进
`Assets/Plugins/Android/<ABI>/`、`libsim_ffi.a` 放进 `Assets/Plugins/iOS/`，并设好"只给这个平台、这个 ABI"）。
这一步只验到"编得过"；真机上加载得到加载不到要等 Unity + 真机。

**触屏操作**（2026-12-23）：`TouchButtons.cs` 是手机横屏的 21 个虚拟按键（顶上 1–9 选武器，左下 ← →，右下 跳 / 后空翻 / 开火，
开火上面结束回合，中间一块 瞄准 ↑↓ / 力度 +−，右边 商城 / 个人页 = 桌面的 Tab / P），把这一帧的手指变成热座那份 `Keys` ——
`HotSeat.Poll` 原样吃（商城 / 个人页那两位不是 sim 的输入，`Update` 摘掉）。手指按下去落在
哪个键里就一直是那个键的，滑出不松、抬手才松。`BoomSquadRunner.ReadTouches` 把 Unity 的像素坐标换算进去，和键盘"或"在一起。
商城 / 个人页开着时别的键按了不算（`TouchButtons.WhilePanel`：面板盖在按键上面，点面板里的按钮不能顺便开火），只画那两个键。
闸：`TestCSharpTouchButtonsMapFingers`（十三帧写死的手指逐行核对 + 布局不越界不重叠 + 每个键有字且不重；去掉"滑出不松"或
"面板开着不算"会红）。面板自己的按钮（买 / 戴 / 看录像）有触屏时按手指的尺寸画（`PanelMetrics`：一行 48、按钮 130×44；
桌面一行 24、按钮 90×20），面板的高跟着行数走 —— 这一半只验到"编得过"，画面没在真机上看过。
**刘海屏**（2026-12-24）：按键的坐标相对安全区（`Screen.safeArea` 去掉刘海 / 圆角 / 手势条那一圈，`SafeArea` 换成归一化）：
手指落在刘海里哪个键都不在，方块画在安全区里。冒烟 `-touch` 按一块"左边 100 像素是刘海"的 1280×720 算三行
（`safe notch / middle / FIRE`），`TestCSharpHudScaleIsUniform` 核对；把刘海的偏移去掉会红。
按键也画到屏幕上了（`BoomSquadRunner.DrawTouch`：有手指碰过屏幕才画，照同一张表画半透明方块，按着的加方括号）。
桌面那套 HUD（状态框 / 回放条 / 商城 / 个人页）是按 1920×1080 写死的，手机上整套等比缩放（`HudScale.Uniform`，
`GUI.matrix`），HUD 的几行挪到状态框下面、让开右边的瞄准 / 力度按键；武器那一排在 10% 高度上，让开状态框。
还没有的：在真手上试过手感、看过实际画面。

**打 APK 有两条路。** 一是不用本机的 Unity：GitHub 仓库 Actions → **apk** → Run workflow（`.github/workflows/apk.yml`，
2026-12-23 加），在 GitHub 的机器上装编辑器、打出来挂在运行页面的 artifacts 里。要先在仓库 Settings → Secrets 里加三个值：
`UNITY_EMAIL` / `UNITY_PASSWORD`（Unity 账号）和 `UNITY_LICENSE` —— 免费的 Personal 版**没有可用于 CI 的序列号**，要的是许可证
文件的内容（`.ulf`）：任何一台机器装 Unity Hub → Preferences → Licenses → Add → Get a free personal license，文件在
`C:\ProgramData\Unity\Unity_lic.ulf`（mac / Linux 是 `~/Unity/Unity_lic.ulf`），把整个文件的内容贴进 `UNITY_LICENSE`，然后在 Hub 里
退出登录（别占着这个席位）。Plus / Pro 版则不加 `UNITY_LICENSE`，加 `UNITY_SERIAL`（序列号）。两个都没有时作业第一步就报错退出。
没有许可证编辑器不启动。这条路一次都还没跑过（还没有 secret；2026-12-24 按 game.ci 的激活文档核对过一遍）。
workflow 里 `MobileBuild.Configure()` 用代码写的 Android 设置：包名 `com.boomsquad.game`、IL2CPP、ARM64 + x86_64、裁剪最低、
**只许横屏**（自动旋转到左右两个横屏，竖屏拿着也不转）、INTERNET 权限（联机要连 gated / matchd）——
`hosts/matchd` 的 `TestMobileBuildConfigureWritesAndroidSettings` 逐项核对这几笔（拿替身，不是真编辑器）。

二是在本机用 Unity 编辑器（要有 Unity + Android Build Support；这台开发机上没有，所以下面这几步一次都没跑过）。
装好之后一条命令：`bash scripts/unity.sh build`（先 `android.sh build`，再让编辑器在 batchmode 里执行
`BoomSquad.MobileBuild.BuildApk`，日志 `target/unity-build.log`）、`bash scripts/unity.sh install`（adb 装到连着的手机 / 模拟器）、
`bash scripts/unity.sh logcat`。编辑器按 Hub 的默认位置找（`C:\Program Files\Unity\Hub\Editor\<版本>\Editor\Unity.exe`），别处装的设
`UNITY_HOME`；`bash scripts/unity.sh where` 说它找到了哪个、有没有 Android 模块（模块是 Hub 里 Installs → 齿轮 → Add modules 加的）。
手动走一遍也行：

1. `bash scripts/android.sh build` —— 编出两份 `libsim_ffi.so`（上面那行，不需要 Unity）。
2. Unity 打开 `unity/` 这个工程（Built-in 管线），菜单 **Boom Squad → Install mobile sim plugin** —— 把两份 `.so` 装进 `Assets/Plugins/Android/<ABI>/`。
3. File → Build Settings → Android：Scripting Backend **IL2CPP**，Target Architectures 勾 **ARM64**（模拟器再加 x86_64），
   Other Settings 里 Internet Access 设 **Require**（联机要连 gated / matchd）；
   Resolution and Presentation 里 Default Orientation 选 **Auto Rotation**，只勾 **Landscape Left / Landscape Right**（游戏是横屏的）。
4. Build 出 APK，`adb install` 到真机或模拟器；第一次先确认热座能 Play（触屏那 21 个键在屏幕上）。
5. iOS 要 Mac + Apple Developer：先 `cargo rustc --release -p sim-ffi --target aarch64-apple-ios --crate-type staticlib`
   （CI 的 macOS 列 2026-12-24 起每次都编一遍这个 `.a`，只证明编得出来；那一列常排队被取消，见 HANDOFF），
   再点同一个菜单（装 `libsim_ffi.a`），Xcode 出 IPA。

剩下两列（Linux / arm64）只能在 CI 的 runner 上跑，见
[`.gitlab-ci.yml`](.gitlab-ci.yml)（自建 GitLab，实际会跑的那一份）和
[`.github/workflows/ci.yml`](.github/workflows/ci.yml)（镜像到 GitHub 时用）。
Android 那两份 `.so`：GitHub 每次都编 + 在 x86_64 模拟器上对 golden；`.gitlab-ci.yml` 的 `android` 作业**有 NDK 才跑**
（runner 变量里设了 `ANDROID_NDK_HOME` 才编，没设就跳过；只编不跑模拟器）—— 写完时还没在那边的 runner 上跑过。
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
replay   528 bytes = 128 header + 20 x 20 frames, magic "WRPL"  OK
replay   528 bytes survived a round trip through sim-golden.wrpl  OK
replay   played back from disk, 0xfafc2545691994d2  OK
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
| `hosts/matchd` | 谁和谁打一局（M5） | 排队、凑局（等不到人就填 bot）、向 gated 要票、开房间（一局一个 `roomd` 子进程，或者 `-battle` 交给 battled）；`-queue redis://…` 时队放在 Redis 里，几个 matchd 共用：`http://` 控制接口或 `grpc://` 正式的 `StartBattle`，逗号分开是一个地址表、房间开在机器最闲的那个上（先看它报的 CPU，再看开着的局数；2026-12-21）、连不上的跳过 |
| `hosts/battled` | 一个进程开多个房间（M5） | 一个游戏端口按 `Hello` 里的房间号分流（`core.Battle`），控制端口收 matchd 的"开一局"（带服务凭据的 HTTP POST；`-grpc` 时同一套也走 gRPC，2026-12-21），收场后结算；Ctrl-C / `POST /v1/shutdown` 等局打完再退（2026-12-21） |
| `hosts/botworker` | bot 走队列时的消费者（M5） | 从 Redis Stream 里拿"席位 N 要一个 bot"，在本机拉起 `bot-seat`，起来之后才认领（at-least-once） |
| `hosts/internal/taskqueue` | 任务队列的两个形状 | `Redis`（Stream + consumer group，`XADD … MAXLEN ~`、`XACK`、`XAUTOCLAIM`）和进程内的 `Memory` |
| `hosts/internal/roomutil` | roomd 和 battled 共用的 | 结算上报（退避重试）、拉起 bot（本机 `Bots` / 进队列 `QueuedBots`）、种子 / 录像目录、日志 |
| `hosts/internal/testredis` | 给测试的 | 一台 Redis：本机是 miniredis，CI 设了 `REDIS_TEST_URL` 就用那台真的（每个包一个 DB） |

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

**第一局联机打的就是 golden 那一局**，所以期望答案不需要发明：golden 的 20
条输入按 `InputFrame.slot`（**席位＝队伍**，不是虫子槽位）天然分成两份，
三方跑完 1000 tick 都必须打印同一个数（下面是 2026-11-01 当时的输出）：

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

闸表里有二十一条**必须红**的（`-bad-version` / `-bad-behavior` / `-stamp-tick` /
`-spoof-seat` / `-drop-frame` / `-skip-intent`，加上原生客户端的
`--drop-frame` / `--skip-intent`，再加上 `takeover-off`，以及票据的五条
`no-ticket` / `bad-sig` / `wrong-seat` / `expired` / `takeover-no-cap`，
撮合器的 `match-dup` / `match-bad-version`（2026-12-21 起），以及账号的 `acct-spoof` / `acct-forged` / `acct-other` /
`acct-service-human` / `acct-no-service`）。这些负向检查在写闸表时已经抓到过问题：`-skip-intent` 真的没红过
（另一条发送路径绕开了那个开关），而那一刻五条"绿"一文不值。

第 44 条 `match-bad-version`（2026-12-21 起，必须红）：协议版本不对的客户端在**排队**这一步就被拒 ——
`roomcli -match … -bad-version` 排队时说 `?sim=4`，matchd 当场回 `426 version skew: client 4, host 3`
（日志 `queue    refused: client says sim_version=4, this host is 3`），客户端退 2，根本不到房间门口
（OVERVIEW §16.1 "匹配按 sim_version 分桶"：这个宿主只有一个版本，所以不是分桶、是拒）。不带 `?sim=` 的老客户端照旧放行，
房间握手时还会查一遍（第 2 条 `bad-version`）。roomcli 排队总是带上自己的 `?sim=`，C# 的 `GateClient.Queue` 和
Rust `roomnet::queue` 也是（`queue_says_which_sim_version_it_speaks`）。

另外两条值得知道的：

- `go run ./hosts/roomd -sizes` 不开端口，只把宿主那份手抄的协议镜像和
  `sim_*_size()` 逐个对一遍，并确认导入表为空
- `-hz 120` 只是让 1000 tick 的一局在 8.3 秒里跑完。**只有服务端有这个开关**
  —— 客户端没有时钟，它 step 到哪取决于收到的 `Confirm{upto}`。锁步的窗口
  按 **tick 数**算，墙上时间不进任何一条断言
- 第 43 条 `silent-client`（2026-12-21 起）：`roomcli -no-hash-report` 照常打、
  照常拿服务端的 `TurnHash` 和自己的比，但一条 `HashReport` 都不发。服务端收场时
  得把少报的席位指名道姓 —— `room     1: seat 0 reported 0 of 7 turn boundaries`，
  而报全了的席位 1 **不**出现。这条闸不是"必须红"：少报不是分叉（`bot-seat`
  就不自报），`diverged` 照样是 0；要的是那一句日志。`judge` 只数报了的，
  所以在这之前一个从不自报的席位在服务端那边不留任何痕迹。另外 `Bye` 发出去之后
  房间还会再收半秒钟自报（`core.LateReportGrace`，2026-12-21 起）：按帧推进的客户端
  要到 `Bye` 之后的下一帧才 step 过最后一个回合边界，见下面「Unity 客户端联机」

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

脚本编译原生 DLL 和独立 C# 程序。程序跑完 1000 tick 并核对基线哈希，同时比较逐矩形
更新后的地形与整张地形。C# 绑定是手写的，加载时会检查模拟版本和结构大小。Unity 编辑器
内的插件导入、场景和纹理上传仍待接入。

### 第一次打开 Unity（2026-12-22 起有了准备脚本）

**仓库里没有锁 Unity 版本**（`unity/ProjectSettings/` 不进仓库，等编辑器第一次打开时生成）。
推荐 **2022.3 LTS 或更新的 LTS**，内置管线（Built-in）的模板 —— `TerrainPainter` / `WormDrawer`
找的是 `Unlit/Texture` / `Unlit/Color`，内置管线自带；2019.4 LTS 也能用（用到的 API 十年没变，
`Task.Run` / `Thread` 在 2019 自带的 C# 7.3 里都有）。URP 模板不要选。

1. **先放插件**（改过 `crates/sim-ffi` 之后每次都要重跑 —— 编辑器不会自己编 Rust）：

   ```powershell
   ./scripts/unity-plugin.ps1
   ```

   编 release 的 `sim_ffi.dll`，放到 `unity/Assets/Plugins/x86_64/`（Windows x64 专用插件，
   `DllImport("sim_ffi")` 按这个名字找；这个目录不进仓库）。Rust 不在 PATH 上时脚本按
   `C:\Rust` 找。
2. **建工程**：Unity Hub → New Project → 位置选 `G:\Game`、名字 `unity`（`Assets/BoomSquad/` 已经
   在里面，Unity 会编译那 18 个运行时脚本，`Editor/` 下的那个只在编辑器里编）。**第一次编译大概率有红字** —— 这些脚本只用 Roslyn
   `csc` 加一个手写的 `UnityEngine` 替身编过，没在真编辑器里编过；把 Console 里的红字贴出来。
3. **打开场景、按 Play**：`Assets/BoomSquad/Scenes/HotSeat.unity` 已经在仓库里（2026-12-22 起）——
   一台正交相机 + 一个挂着 `BoomSquadRunner` 的物体（下面两个子物体挂着 `TerrainPainter` / `WormDrawer`，
   runner 的 `terrain` / `worms` 指向它们 —— 不挂的话能 Play 但屏幕上空），`hotSeat` 勾着、对手是原生库里的 bot
   （`hotSeatOpponentBot` 勾着；两个人打就改勾 `hotSeatTwoHumans`）。键位：← → 走、↑ ↓ 瞄准（Shift ×8）、
   X / Z 力度、1–9 选武器、J 跳、B 后空翻、空格开火 / 甩绳 / 松手、Enter 结束回合，Tab 商店、P 个人页。
   联机那几项（`GatePanel` / `OnlineSession`）要先有跑着的 `apid` / `matchd`。
   场景文件是手写的 YAML，想用编辑器重新生成一份：菜单 **Boom Squad → Make hot-seat scene**
   （`Editor/HotSeatScene.cs`，只在编辑器里编译）。场景里绑脚本靠 `BoomSquadRunner.cs.meta` 里的
   guid，这个文件和场景一起进仓库，别删；`TestHotSeatSceneIsPlayable` 守着这两样对得上、场景里填的每个
   字段都是那个脚本上真的 `[SerializeField]`、`terrain` / `worms` 指向的物体真的挂着对应的组件
   （三条分支都试过会红）。`TerrainPainter.cs.meta` / `WormDrawer.cs.meta` 也是钉住的，同样别删。

### Unity 客户端联机：`RoomClient`（2026-12-21 起）

`unity/Assets/BoomSquad/` 下多了一族文件，把 `hosts/roomcli` 那条客户端路径搬到了 C#，
线格式和 Go 那边逐字节一样（手抄的第二份表，靠真跑一局比对，不靠尺寸检查）：
`Wire.cs` / `GateClient.cs` / `RoomClient.cs` 是底层，`OnlineSession.cs` 和三个 MonoBehaviour
是场景里用的那一层（见下面「Unity 场景里的壳」）。底层三个：

- `Wire.cs`：分帧 `[u32 len][u8 channel][u8 type][u16 flags][payload]`、每一条载荷的小端
  编解码（Hello / Welcome / Confirm / TurnHash / HashReport / Snapshot / Bye / Reject / Intent）、
  拒绝原因的名字、`WireConn`（一条 TCP 连接，`Send` 带锁、`Recv` 阻塞）。
- `GateClient.cs`：登录（`POST {gate}/v1/signin?platform=dev&id=`）和带会话排队
  （`POST {match}/v1/queue?sim=<版本>`，2026-12-21 起带上客户端说的协议版本，不对的 matchd 当场回 426），用
  `HttpWebRequest`（Unity 的每个运行时都有）。
- `RoomClient.cs`：一个席位的锁步客户端。`Connect` 发 Auth + Hello、收 Welcome、按服务端给的
  24 字节契约和 320 字节内容开局（`SimMatch` 新增带 `content` 的构造、`SpecFromBytes`、
  `FillScratch`、`HashSegments`、`EventKind`、`GoldenScript`）；`Ready` 之前先发掉提前量内的
  意图；之后 `StartReceiving()` 起一条后台线程收帧，**主线程每帧调一次 `Pump(script)`**：排空
  收到的（Confirm 就 step 到 `upto`）、每个 `TurnEnded` 自报哈希并和服务端那份比（分段哈希说出
  哪一段不一样）、把到期的意图发出去、Bye 收场。主线程从不在 `Recv` 上阻塞 —— Unity 的一帧里
  等不到的东西就是卡住的渲染。收帧线程死在 Bye 之前（服务端断了）时，下一次 `Pump` 在主线程上抛
  `WireException`；死在 Bye 之后是正常收场。意图由调用方交进来（`Pump` 带一个剧本，或
  `SendIntent` 一条），`slot` 永远填 0。掉线之后 **`Reconnect(haveTick)`**：掐掉旧连接、带着
  have_tick 重新握手（`SeatTaken` 在这条路上可重试，最多 20 次）、收 Welcome 之后紧跟的
  Snapshot 装回去（`SimMatch.LoadState`：先刷 scratch、字节数必须是 `sim_state_size`、装完
  `Tick` 必须等于快照说的 tick）、清掉旧连接留下的帧、`Upto = tick - 1`，再把紧跟的 Confirm
  读完才回主循环（`PickUpState`，和 roomcli 的 `pickUpState` 一样不回主循环：step 之前状态必须
  已经装好），然后重新起收帧线程。剧本和已发到哪一条都留着；服务端早把这个席位记成 ready 了，
  不再发 Ready。旧收帧线程随旧连接死掉时**不**记进 `readerError`（它读的那条连接已经不是当前的）。

冒烟是 `unity/Tests/NetBridgeSmoke.cs`：登录、排队、拿 golden 剧本里属于自己席位的输入、
和补位的 bot 在 battled 里打完一局，最后一行和 roomcli 同一个格式。它现在只是 `OnlineSession`
（见下面「Unity 场景里的壳」）外面的一层薄壳，主循环就是 Unity 主循环的缩影：`Begin()` 之后
每 16 ms（`-frame-ms`，默认 60 FPS）`Frame()` 一次；连续 10 秒一条服务端帧都没收到就红
（`StalledException`），不等测试超时。`-rejoin-at T` 在本地 tick 走到 T 的那一帧调一次
`Reconnect`；`-begin async` 把登录 + 排队放到后台线程上（`OnlineSession.BeginAsync`，重连那条测试走的就是它）。
`hosts/matchd` 的
`TestCSharpClientPlaysAMatchOnBattled` 用 Roslyn csc（vswhere 找，和桥的冒烟同一条路）把它
编出来，对着账号模式的 gated + matchd + battled 跑一遍，核对 rejects=0、winner 0/1、
7 个回合边界全比过、终局哈希和 battled 自己算的一样、battled 的日志里没有一条"客户端
自报对不上"、也没有"少报"（`seat 0 reported`）；`TestCSharpClientRejoinsBattled` 带
`-rejoin-at 300` 再跑一遍，另外要看到客户端的 `resume   loaded` 和 battled 的
`seat 0 resumed at tick`。没有 csc、没有 `sim_ffi.dll`、不在 Windows 上，
都跳过（`WORMS_REQUIRE_CSC=1` 时变成失败）—— 所以 CI 的闸表作业（Ubuntu）不跑它；**2026-12-21 起 CI 的 Windows 列跑
这几条**（`native x86_64-pc-windows-msvc` 那一列，在桥的冒烟之后：`go test ./hosts/matchd -run 'TestCSharp|TestTwoCSharp|TestUnityShell'`，
`WORMS_REQUIRE_CSC=1`，没有 csc 就是失败）。本机跑：

```powershell
$env:WORMS_REQUIRE_CSC = "1"; go test ./hosts/matchd -run TestCSharpClient -count=1
```

`TestTwoCSharpClientsPlayGoldenOnBattled`（同日起）是**两个** C# 进程对打：`-fill-after 5s`
让两个账号先都坐下（bot 不插队），`-ticks 1000`，没有 bot，两边各打 golden 剧本里属于自己席位的输入，
终局必须是 golden 那一局 —— 两个客户端和 battled 三方的哈希都等于 `sim_golden_hash`
（`0xfafc2545691994d2`，从本地那份 wasm 问出来的，不是写死的），1000 tick、7 个回合边界、rejects=0、
两个席位分别是 0 和 1，battled 的日志里没有"自报对不上"也没有"少报"。这比"和 battled 自己算的一样"
更强：服务端和两个客户端的 C# 编解码一起对到了 Rust 那边量出来的数上，而且席位 1 也走了一遍。

验了的：本机这一局 1688 tick、3.6 秒（每 16 ms 一帧），`hash=0x8e9484b6d8efe437` 和 battled 的收场一行
一样；带一次重连（tick 312 掐断，服务端在 311 上拍的 531504 字节快照装回去）的那一局**终局和不断线的
那一局一模一样**（1688 tick、同一个哈希、7 个边界全比过，服务端没点名少报）。两个客户端对打那一局
10 秒（含起链和编译），两跑都绿；剧本筛选改成"席位 1 也打席位 0 的输入"→ 席位 1 算出
`0x5db6d0f0b5ad33f9`、红（`target/hv/mut-two.py`）；两边都把全部输入发一遍 → 还是绿 —— sim 自己会
丢掉轮不到的席位发来的意图，这是按设计的。**这一局顺带抓到一个服务端的洞**：第一次跑时 battled 说
"seat 1 reported 6 of 7 turn boundaries"，而两边客户端都比过了 7 个边界 —— 丢的是最后一个边界
（tick 994）那条自报：按帧推进的客户端常常在**同一条 `Pump` 里**先拿到最后几条 `Confirm`、再拿到
`Bye`，然后才 step 过最后一个边界、才发自报，而 `core` 的 `loop` 在 `Bye` 之前就回来了、回来就不再
排空入站队列；收场前留给它的窗口只有 `Delay` 个 tick（480 Hz 下 12.5 ms），能不能判到全看运气。
修法在 `core`：`Bye` 发出去之后 `settleReports(500 ms)` 再收一小会儿入站，**只收 `HashReport`**
（意图、Ready、握手照旧丢，也不回 Reject），没有在线的席位还在少报（`LockstepRoom.UnderReported`，
`RoomLogic` 的可选扩展）或连接全断就提前结束；`worms` 的 `TestLateHashReportsAfterByeAreJudged`
用一个把全部自报压到 `Bye` 之后才发的客户端盯住它（修之前红：`seat 0 reported 0 of 2`；修之后绿，
十跑全绿）。变异
（`target/hv/mut-csharp.py`）—— 行为哈希错 → `Reject BehaviorSkew`、
`slot` 填别人的席位 → `NotYourSeat`、排队不带会话 → 401、自报的 tick 错一位 → battled 记
`not a turn boundary`、自报一条不发 → battled 记 `seat 0 reported 0 of 6`、winner 印错、
`Pump` 不排空信箱 → 收帧线程报"连接断了"、`Pump` 不 step → 一个边界都没比、不起收帧线程 →
10 秒看门狗，这 10 条红；不刷 scratch、不管 Bye 的 padding、批内消息倒序（`Pump` 整批处理完才
step，批内顺序无关）三条按预期还是绿的。重连那几条（跑 `TestCSharpClientRejoinsBattled`）：
装完不把自己的 tick 对到快照上 → "stepped … but sim says" 红；重连的 Hello 不带 have_tick →
`Reject NotReady` 红；重连后不 `PickUpState`、不把 `Upto` 退回 `tick - 1` → 按预期绿（按帧 `Pump`
的形状下快照和 Confirm 经信箱进来也在 step 之前处理完）；**三条是时序的**：不装快照 —— 快照的 tick
和客户端自己的 tick 对不上时红（`the snapshot says tick 308 but the State in it says 312`），
恰好相同时绿（锁步之下两边状态本来就一样，不装也对）；旧收帧线程的异常照记 —— 四跑三红
（它死在 `Reconnect` 换连接之前的那一瞬才是绿的）；不清旧连接留下的帧 —— 绿，要 bot 恰好在
断线前那十几个 tick 里有输入、帧被装了两遍才红。

没验的 / 中途抓到的：~~**服务端不数"少报的哈希"** —— 一个从不自报的客户端照样打完这一局，
battled 的日志里一个字都没有（`no-hash-report` 那条变异是绿的）~~ ✅ 2026-12-21 补上了服务端
那一半：收场时 `Close` 把少报的席位指名道姓（`seat 0 reported 0 of 6 turn boundaries`），
这条变异现在红，闸表多了第 43 条 `silent-client`（见上面「联机闸表」）；
`Ready` 前不预发（`no-presend`）那条变异在按帧 `Pump` 之后**变绿了**：第一帧的 `SendDue` 离
`Ready` 只有 16 ms，bot 说 Ready 比这慢时意图赶在服务端第一个窗口之前 —— 这条是时序的，
`Ready` 里那次预发仍然是保证；收帧线程死在 Bye 之前这条路径（`reader-error-swallowed` 变异）
没有健康的办法验（要中途杀服务端）；
`Confirm.upto` 少解一位的客户端只是每个窗口慢一 tick，终局哈希一样，这条测试看不出
（`confirm-upto-off-by-one` 绿）；内容表装错也看不出 —— 这一局服务端给的就是默认内容；
Unity 编辑器里还没跑过（壳、两个画画的组件、热座的 bot 对手 2026-12-21 写好了，见下面「Unity 场景里的壳」；
场景文件、UI、相机还没有）；
~~重连~~（✅ 同日，见上面）；重连只在"服务端好好地在跑"的情况下验过（它中途死掉的那条路没有
健康的办法验）；~~两个 C# 客户端对打~~（✅ 同日，见上面）；Steam 票还没做。

### Unity 场景里的壳：`OnlineSession` + MonoBehaviour（2026-12-21 起）

一局联机的流程从冒烟程序里抽成了 `OnlineSession.cs`（纯 C#，不碰 UnityEngine）：
`Begin()` 登录、排队、握手、拿剧本（默认 golden 剧本里属于自己席位的输入，`PickScript` 可换）、
`Ready`、起收帧线程；`BeginAsync()` 是同一件事放到一条后台线程上（Unity 的 `Start` 里用它，不挡
开始那一帧）：`State` 从 Idle 走到 Running 之后 `Frame()` 才开始做事，没跑起来就是 Failed、原因在
`Error` 里；`Frame()` **每帧调一次** —— `Room.Pump`、10 秒没有服务端帧就
`StalledException`（连接死了或房间卡住了）、`RejoinAt` 到点了 `Reconnect`、`Bye` 之后把冒烟原来
那几条断言再过一遍（比过的边界数 = 服务端说的、意图都发到了、没有 Reject），`State` 走到
`Finished`（`Passed`）或 `Failed`（`Error`）；`Summary` 是收场那一行（`seat= tick= hash= winner=
turns= rejects=`）。`NetBridgeSmoke` 现在只是它外面的一层壳：解析参数、`Begin`、
`while Running { Frame; Sleep(frameMs) }`、印 `Summary` —— 所以**冒烟跑的就是场景里要跑的那段代码**。
`RoomClient` 同时多了两样给渲染层的：`CarvedThisFrame`（这一帧 step 出来的每一块 `TerrainCarved`
的矩形，`Pump` 每次清空重填；矩形问 sim 自己，`Match.CarvedRect(i)`）和 `TerrainDirty`（装过快照
之后置上，整张地形要重画，渲染层画完清掉）。

打完之后问战绩、拿录像（2026-12-21 起）：`GateClient` 多了三条带会话的 GET —— `Profile`（等级分 / 局数 / 胜场）、
`Matches`（最近的局，一行一局：`battle <id> <status> <result> <seat> <players> <started> <ended> <end_tick>`）、
`FetchReplay`（`.wrpl` 的字节原样；不是自己的局 apid 回 404，这里是 `GateRefusedException`、apid 的原话在里头）；
`GateClient.ForApi(api)` 给只问 apid 的客户端，`OnlineSession.Who` 是登录成的账号 + 会话。冒烟多一个
`-api http://127.0.0.1:7960`：收场之后问一遍，每个答案一行 `client   profile … / matches … / replay …`。
**先等到这一局 settled（`Matches` 问到第一行不再是 running，最多 10 秒）再读 `Profile`** —— 局数数的是结算过的局，
先问会赶在结算入库之前。看商城、买东西、戴上（2026-12-21）也同日有了：`Catalog`（`GET /v1/catalog`，`CatalogItem[]`：id、金币价、有没有）、
`Buy(session, id, idempotencyKey)`（带 `Idempotency-Key` 的 `POST /v1/cosmetic/buy?id=…`，回 `Wallet`）、
`Worn(session)`（`GET /v1/cosmetic/worn`，`string[]`：戴着的一览）、`Wear(session, id)`（`POST /v1/cosmetic/wear?id=…`，
回戴上之后的一览）；非 200 都是 `GateRefusedException`，apid 的原话在里头。冒烟 `-api` 的最后打 `client   catalog N items`、
一件一行、`client   bought …`，然后 `client   worn N ids…`（戴上之前）、`client   wearing ids…`（把刚买的那件戴上；
没买成也没有已有的就打 `client   wearing nothing: nothing is owned`）。名册的那条同日有了
（`Roster(session, battle)`：`GET /v1/battle/roster?battle=…`，一席一行 `<席位> <账号> <id,id… | ->` 解析成
`RosterSeat[]`；对局号在排队的回答里，`QueuedSeat.Battle` / `OnlineSession.Battle` 存着；不是自己的局 404 是
`GateRefusedException`。`OnlineSession` 自己在排到之后、握手之前问它一次（构造时给了 apid 的地址才问；
拿不到不挡打局，`Roster` 就是 null）：`Roster` 是名册，`Worn` 是排好的表（`Hats.Table`：下标 = 席位 = 队伍，没出现的
席位是空的，席位号超出队数的丢掉）。冒烟打完一局打 `client   session worn 0=hat_party,grave_cross 1=-`，`-api` 的最后
再自己问一遍：`client   roster N seats`、一席一行 `client   roster   seat 0 player 5 wears hat_party,grave_cross`）。

放录像（2026-12-21 起，`ReplayPlayer.cs`）：`Replay.Parse(byte[])` 读 `.wrpl` 的头部（帧数、tick 数、地图种子、
终局哈希、24 字节的开局契约；头部 u16 = 2 的版本把帧后那块自定义内容切出来，= 3 的版本再把内容之后那块
"戴着什么"切出来 —— `Replay.Worn`，一席一个 `string[]`，长度在头部第 96 字节的 u16 里，块必须刚好解得开），
长度 / 帧数 / 总长 / 帧的 tick 非降序都核对，不对就 `WireException`；`new ReplayPlayer(file)` 用和联机时一样的 `SimMatch(spec, mapSeed, content)` 开局，
`Step()` 推一个 tick（喂的是盖着这个 tick 的那一段帧，同 `worms.ReplayOutcome`），渲染层在两步之间读 `Match`；
挖过的地形块记在 `CarvedThisFrame`（`Step` 只往里加，调的人在每帧喂 tick 之前清空 —— 和 `RoomClient.CarvedThisFrame`
同一个形状，`TerrainPainter` 两条路都能喂）、`CarvedTotal` 是一共几块；`Winner` 是 `GameOver` 事件带的队伍（没走到就是 -1），
放完（`Done`）之后 `Verified` 说终局哈希等不等于头部记的 —— 对不上的录像不能当证据看。冒烟
`NetBridgeSmoke -play-replay recording.wrpl` 不登录、不排队，放到尾打一行
`client   replay … ticks= frames= carved= content= hash= winner= verified=`（`content=` 是内容块的字节数，自定义规则的
录像才有、默认内容是 0；版本 3 的录像在放之前先一席一行
`client   replay   seat 0 wears hat_party,grave_cross`，没戴 `-`），退出码 0 对得上 / 1 坏了或对不上 / 2 读不到。
**拖进度条**（2026-12-21 起）：`ReplayPlayer.Seek(to)` 把录像放到第 `to` 个 tick —— 录像确定，"倒回去"只有一条路：
从一份新开的局一路重放到 `to`（往前拖也走同一条路，几千 tick 几毫秒）；它自己把 `CarvedThisFrame` 清空、再记下 0..to 之间
挖过的每一块（画画的要么就这么一块一块画，要么整张重画），`CarvedTotal` 重头数，`to == Ticks` 时 `Done` / `Verified` /
`Winner` 和一路放过来的意思一样，`to` 超过总 tick 数什么都不动、回 false。冒烟 `-play-replay recording.wrpl -seek-check 1`
核对这条路：放到 2/3 处再倒回 1/3 处，哈希要和一份新开的、一路放到 1/3 处的一样（`client   replay  seek  step-to= seek=
hash=0x… fresh=0x… ok`）；直接拖到末尾要 `Done` 且 `Verified`（`client   replay  seek  to=end ticks= … verified=True`）；拖回 0
再放到底，挖过的块数和一路放过来的一样多、还是 `Verified`（`TestCSharpClientPlaysARecordedReplay` 比块数）。

热座（2026-12-21 起，`HotSeat.cs`，纯 C#）：不联机、不要服务端，`new SimMatch(SimMatch.LocalSpec(seed), seed)` 本地开一局
（2 队 × 4 虫、一回合 1800 tick），键盘照开发窗口 `crates/sim-dev/src/controls.rs` 的那一份映射变成帧：`HotSeat.Poll(match, slot, keys)`
每个 tick 读一次、返回几帧（在 `Seat.Frames`，原样交给 `Match.Step`），**没有任何自己的状态** —— 基准全取自此刻的 `Turn`：
← → 走路是持续状态（按住发一帧 `Move x=±1`、松开发一帧 0，和 `Turn.Walk` 不同才发）；↑ ↓ 瞄准发的是**绝对值**，↑ 永远是抬高炮口，
所以跟着虫子的朝向翻（角度 0=右、256=下、512=左、768=上，整圈 1024 步；朝右减、朝左加），Shift 一步 8（否则 1）；X / Z 力度
加 / 减，Shift 一步 2000（否则 400），钳在 0..65535，角度和力度没变就不发；数字键选武器（1–4 对槽 0–3，槽 4 是集束炸弹的子弹选不了，
5–9 对槽 5–9）；J 跳、B 后空翻、空格开火、回车结束回合 —— 这四个看"刚按下"（`Keys.Pressed`），不看"按着"；轮不到本地席位
（开火后的 Resolving / Settling、对手的回合）一帧也不发（问 sim：`Match.AcceptsInput(slot)`）。帧的 `Tick` 是此刻的 tick
（马上要 step 的那一个，和录像里帧的 tick 同一个含义；sim 自己不看这个数，是给录像 / 服务端排序用的）。注意 sim 的开局状态
**刻意**是 Settling（`state.rs`：开局和换手走同一条路），所以第 0 tick 轮不到任何人，空走一步之后第 1 tick 起才是第一个 Aiming
回合（`Turn.Index` = 1）。冒烟 `NetBridgeSmoke -hotseat 7` 按一份写死的按键表打：每帧一行 `client   hotseat  tick T  Move x=1` /
`Aim angle=… power=…` / `UseItem weapon=…` / `Jump x=…` / `Fire` / `EndTurn`，几个检查点一行 `state turn= worm= facing= aim= power=
weapon= walk= phase=`，收场一行 `client   hotseat  done seed=7 ticks=2207 frames=19 hash=0x… turns=4`；自己的断言不成立就
`client   FAIL` 退出 1。

**对手的回合自动结束**（2026-12-21 起）：热座里对手那一队没有人按键，轮到它时原来要等满 1,800 tick（30 秒）才换手。
`HotSeat.AutoPass(match, slot, seats)`：轮不到本地席位时，别的席位能输入了就数着，数满 `AutoPassAfter`（默认 60）发一帧
它的 `EndTurn`（结算中 / 轮到本地时清零，下次从它自己回合的开头数）；`AutoPassAfter = 0` 不替。键盘那一路（`Poll`）不受影响
—— 替对手发的那一帧不是按键变出来的。冒烟 `-hotseat 7 -autopass 60`：同一份按键表打一局，替对手结束回合的那一帧单独一行
`client   hotseat  tick 286  auto-pass seat 1 EndTurn`（对手的第 2、第 4 回合各一次），轮回本地从第 2087 tick 提前到第 346 tick，
收场 `ticks=586 frames=21 … turns=5`。

**对手是 bot**（2026-12-21 起）：热座的对手不再只是"过一会儿替它结束回合"，默认由**真 bot**打 —— 和 `bot-match` /
托管 bot 同一个 `bot::decide`，不是第二份实现。Rust 那边是 `bot::seat::Thinker`（`crates/bot/src/seat.rs`）：替一个席位想，
带记忆、带场地；宿主**每个 tick** 调一次 `think(&State, &mut Vec<InputFrame>)`，拿回这一 tick 该喂给 sim 的帧（tick 都是此刻的，
走路那一步的"松开"帧它记着、到期才交）；轮不到它、或者这个回合的最后一步（开火、结束回合）已经发过了，就交回 0 帧；它在一份
`State` 的拷贝上推演，宿主那份一个字节不动。`sim-ffi` 把它导成四个函数（原生库才有，wasm 那一列不编 bot：它用了
`Instant::now()`）：`sim_bot_new(seat)` / `sim_bot_think(bot, state, out, cap, &decision)` / `sim_bot_wants_think(bot, state)`
（这一 tick 会不会去想：1 / 0）/ `sim_bot_free(bot)`；C# 这边是 `BotSeat`（`unity/Assets/BoomSquad/BotSeat.cs`：`Think(match)`
返回几帧、帧在 `Frames` 里，`Last` 是这一次的几个数，`ThinkMillis` 是累计想了几毫秒；`BeginThink(match)` / `Thinking` / `Poll()`
是把想的那一步交给线程的那三个，见下）。Thinker 打出来的局和 `driver::play` 逐字节相同（`seat::tests::two_thinkers_play_the_drivers_game`：
两个 Thinker 对打 = 两个 driver 席位，哈希、tick 数、帧日志都一样），所以 Unity 里的对手就是闸表里那个 bot。冒烟两段：
`NetBridgeSmoke -hotseat-bot 7` 两个席位都由它打、打到 GameOver（每次决策一行 `client   botseat  think turn= tick= seat= nodes=
ms= prelude|pass|fire`；喂过的帧再用一份新的 `SimMatch` 原样放一遍、终局哈希一样：`client   botseat  replay hash=0x… ok`；
seed 7：1181 tick、7 个回合、8 次决策、一共想了 999 ms）；`-hotseat 7 -opponent bot` 是场景里那条路的形状（键盘只管席位 0，
轮不到它先问 `BotSeat(1)`，它也没帧才轮到 `AutoPass`）：对手的帧一行 `client   hotseat  tick 227  bot seat 1 Jump x=0`，
收场多一段 `opponent=bot decisions=4`，不再有 `auto-pass` 那一行。

**想的那一步在线程上**（2026-12-21 起）：想一步默认配置下要 0.2–0.3 秒（上面那局 42–247 ms），同步的 `Think` 期间调用方
的线程停着 —— Unity 里就是主循环卡住。`Thinker::wants_think(&State)` 说的是"这一 tick 调 `think` 会不会去想"（轮到它、而且
这个回合的最后一步还没发出去；其余的 tick —— 轮不到它、最后一步发过了、只是到了"松开"帧的 tick —— `think` 只要几微秒）。
C# 的 `BotSeat.BeginThink(match)` 问这一句：要，就把 `sim_bot_think` 交给线程池（`Task.Run`）立刻回来，`Thinking` 变成 true；
不要，回 false，调用方照旧在主线程 `Think` 拿帧。**想的时候 sim 不走**（`Thinking` 为 true 的每个 tick 都别 step、别 `Think`、
别再 `BeginThink`）：停着的这一局就是线程看到的局面，想出来的帧 tick 就是停着的那个 tick，喂进去和同步想的逐字节一样 ——
所以不用拷快照（原生那边 `think` 开头本来就把 `State` 拷进自己的场地，而调用方此刻不写它）。之后每帧 `Poll()`：还没好回 -1
（这一帧只刷画面），好了把帧拷进 `Frames`、回帧数。`BoomSquadRunner.Update` 就是这条路：轮不到本地席位先 `Opponent.BeginThink(Local)`，
回了 true 这一帧的循环就此打住（地形、虫子照常同步），下一帧起先 `Opponent.Poll()`，帧回来了才喂、才接着走；状态框里
`(opponent's turn, the bot plays it)` 在想着的时候多一个 `(thinking)`。冒烟 `-hotseat-bot 7 -threaded 1` 让两个 bot 都走这条路
（收场多一段 `on-thread=N`：交给线程了几次 —— seed 7 是 38 次，其中 8 次是决策，其余是想了但虫子还在前奏里、这次没决策的 tick），
`TestCSharpThreadedBotSeatPlaysTheSameGame` 拿它和同步的 `-hotseat-bot 7` 比 ticks / frames / hash / turns / winner / decisions，
要求一模一样（`ticks=1181 frames=23 hash=0x88dcf6b939e1ec11 turns=7 winner=0 decisions=8`），同步那一遍不许有 `on-thread`。

**两个人共用一个键盘**（2026-12-21 起）：真正的热座 —— `BoomSquadRunner` 勾 `hotSeatTwoHumans`：不起 bot、也不替对手结束
回合，轮到谁同一套按键就是谁的（`Seat.Poll(Local, 轮到的那一方, …)`，`HotSeat` 本来就没有自己的状态，席位只是帧上的一个数）；
状态框在对手的回合里是 `(opponent's turn, player 2 has the keys)`。冒烟 `-hotseat 7 -two-humans 1`：同一份按键表，轮不到席位 0
而席位 1 能输入的那几个 tick 帧是它的（`client   hotseat  tick 227  keys seat 1 Move x=1`），没有 `auto-pass` 行，收场多一段
` two-humans=1`（seed 7：`ticks=2207 frames=20 … turns=4`，19 帧是席位 0 的、1 帧是席位 1 的）；不钉哈希（按键表是给席位 0 的
回合写的）。

**商城面板**（2026-12-21 起）：`ShopPanel`（不靠 Unity 的一个普通类，`BoomSquadRunner` 的 OnGUI 只是把它画出来）：`OpenAsync(gate, api, name)`
= 登录（gated 的 `/v1/signin`）+ 钱包（`GateClient.Wallet`，`GET /v1/wallet`，`coins N\ngems M` 和买完的那份同一个形状、同一个解析）+
目录 + 戴着的一览，四次请求都在线程池上跑，主线程只看 `Busy` / `State`（Idle / Loading / Ready / Failed）；`BuyAsync(id)`
（带一个新的 `Idempotency-Key`，买成之后目录再拿一遍 —— 那件变成 owned）、`WearAsync(id)`；被拒（402 钱不够 / 409 已经有了）**不**把
面板弄成失败的 —— 话在 `Error` 里、面板还是 Ready，只有打不开（登录不上、apid 不在家）才是 Failed；每次结果落地 `Revision` 加一。
冒烟 `-shop 1 -gate … -api … -name shopper`（不排队、不打；apid 是替身：crown 5000 买不起、grave_cross 150、hat_party 已有）打
`client   shop  open items=3 coins=1000 gems=20 worn=hat_party`、一件一行 `client   shop  catalog   crown 5000 -`、
`client   shop  buy crown refused: 402 …`（面板还是开着的）、`client   shop  buy grave_cross coins=850 gems=20 owned=True`、
`client   shop  wear grave_cross worn=hat_party grave_cross`，替身记下的顺序是钱包、目录、戴着的一览、买 crown、买 grave_cross、
目录、戴；apid 不在家那一遍是 `client   shop  failed …` 退出 2。

**个人页**（2026-12-21 起）：`ProfilePanel`（和商城面板共用 `GatePanel`：登录、线程上的请求、`Busy` / `State` / `Error` / `Revision`）：
`OpenAsync(gate, api, name)` = 登录 + 战绩三行（`GateClient.Profile`）+ 最近 10 局（`GateClient.Matches`）；点开一局 `LoadReplayAsync(battle)`
= `GateClient.FetchReplay` → 新开一份 `ReplayPlayer`（停在 tick 0），Unity 那边 `Update` 看到 `Replay != null` 就 `TakeReplay()` 交给
`Player`（和 `replayFile` 填了的是同一条路：进度条、暂停、单步都在）；没有录像的一局是 404 —— 面板上的一句话，面板还开着、手里
没有录像。冒烟 `-profile 1 -gate … -api … -name csharp`（不排队、不打；对着录过一局的替身 apid）：`client   profile-page  open mmr=1000 games=1 wins=1`、
一局一行 `client   profile-page    battle <局号> settled win`、`client   profile-page  replay no-such-battle refused: 404`、
`client   profile-page  replay <局号> ticks=N winner=W verified=True carved=C`（放到底、终局哈希对上、挖过的块和联机那一遍一样多）。

**HUD**（2026-12-21 起）：`Hud`（不碰 UnityEngine）`Read(SimMatch)`：每队活着的虫子几只、血加起来多少（死了的不算）、轮到哪一队
（`AcceptsInput(team)`，没人能输入是 `Nobody`）；`Describe()` 是 `0=400/4 1=400/4 2=0/0 3=0/0 on=0`（四队的场地，只用两队时后两队是
`0/0`），`Lines()` 是 OnGUI 一队一行 `team 0   400 hp   4 worms   < on turn`。Unity 壳里画在状态框右边，放录像 / 热座 / 联机三路都画
（哪一局在手上就读哪一局）。冒烟 `-hotseat-bot 7` 在第 1 tick、第一次轮到队 1、收场各打一行 `client   botseat  tick T  hud …`
（seed 7：`0=400/4 1=400/4 … on=0` → `1=114/2 … on=1` → `0=227/3 1=0/0 … on=-`），`TestCSharpHudCountsTheLiving` 核开局两队一样多、
`on=1` 那一行、收场 `on=-` 和输的那队 `0/0`。

**回合计时**（同一天起）：`Hud.ReadClock(match)` / `Hud.ClockOf(TurnView, turnTicks)` 给出第几个回合、相位、武器槽、瞄准角（度）、
力度（%）和**瞄准相位还剩几秒**（`SimMatch.TurnTicks` = 1,800 tick 一回合，60 tick 一秒，向上取整 —— 过了半秒还是 30 秒、最后一秒才是
1 秒；不在瞄准相位、或者不限时（`turn_ticks` = 0）不计时，`Timed` 是 false）；`Lines()` 多最后一行 `turn 3   weapon 1   29 s left   aim 45°   power 50%`
（不计时时是 `no clock`）。冒烟在同样三处多打一行 `client   botseat  tick T  turn index=N phase=P weapon=W left=Ss aim=D power=P`
（收场那一行 `phase=4 … left=-`），开头另有六行定死的 `client   hudclock  ticks=31 … left=30s` / `ticks=60 … left=29s` / `ticks=1799 … left=1s` /
`unlimited … left=-` / `settling … left=-`；`TestCSharpHudCountsDownTheTurn` 核这六行和那三行（两处变异各红一次：向下取整、收场后还计时）。

**收场**（同一天起）：`Hud.Over`（= `IsOver`）、`Hud.Winner`（收场之后还有虫子活着的那一队，同归于尽和没收场都是 `Nobody`）；
`Describe()` 行末多一段 `over=队号`（没收场 / 平局 `over=-`），`Lines()` 收场之后多一行 `game over   team 0 wins`（平局 `game over   draw`）。
冒烟收场之后把 `Lines()` 逐行打成 `client   hudlines  …`；`TestCSharpHudNamesTheWinner` 核开局 `over=-`、收场那行的 `over=` 等于冒烟
`winner=` 的那个数、`game over` 那一行（两处变异各红一次：赢的那队报错一队、收场之后还是 `Nobody`）。找赢家和那一行是两个纯函数
（2026-12-22 抽出来：`Hud.WinnerOf(Team[])` —— 收场之后还有活虫的那一队，一支都没有 `Nobody`；`Hud.GameOverLine(winner)`），冒烟开头
有五个定死的点盖着平局那一支（冒烟自己那一局走不到）：`client   hudwinner  alive=0,0 over=-` / `alive=3,0 over=0` / `alive=0,2 over=1`、
`client   hudover  winner=- game over   draw` / `winner=0 game over   team 0 wins`（两处变异各红一次：同归于尽报成队 0、平局那一行永远不出现）。

**准星线**（2026-12-21 起）：`AimGuide.Read(SimMatch)` —— 轮到的那只虫子的炮口到线尾那一段（整格）：`From` 是炮口（`SimMatch.Muzzle()` =
`sim_muzzle`：身体中心沿瞄准方向 10 格）、`To` = 炮口 + 方向 × 长（方向 `SimMatch.LaunchDirection(Turn.Aim)` = 新的 FFI 导出 `sim_dir`，
就是炮弹初速度用的 `trig::dir`；长 `48 + power >> 9` 格，0 力 48、满力 175，和开发窗口 `draw.rs` 同一个式子），壳里不算三角函数 ——
线指哪炮弹就往哪飞。只在瞄准相位 `Visible`（炮弹在飞的时候画一条准星线，看起来像"还能再打一发"）。冒烟 `-hotseat-bot 7` 开头四段
定死的 `client   aimline  steps=128 power=65535  len 175  to 123,123`（0 / 45 / 90 / 180 度各一段），和 hud 同一扇门各一行
`client   aim  tick 1  from 120,305  to 199,225  len 112  aim=896 power=32768  body 113,317`，收场之后一行 `client   aim  tick 1181  hidden`；
`TestCSharpAimGuidePointsWhereTheShotGoes` 拿 `aim` 用浮点三角函数另算一遍方向核 `To`（±2 格）、核炮口离身体中心（脚底上方 4 格）
正好 10 格、核长度那一项和收场后的 `hidden`（三处变异各红一次：力度那一项算密一倍、方向偏 11 度、收场后还画）。
Rust 那边 `sim_dir` 有一条单元测试（`sim-ffi` 的 `tests::sim_dir_is_the_launch_direction`：0 / 256 / 512 / 1024 步各是哪个方向、空指针 `ERR_NULL`）。

**风力**（2026-12-22 起）：风本来就每回合存在 `State` 里（`wind`，在 `[-wind_max, +wind_max]` 里重抽一次，本地一局上限 3/100 像素/tick²；
它在哈希里），只是 `RenderView` 没带它。新加一个只读导出 `sim_wind(state) → (wind, wind_max)`（Q16.16 原始位，`ERR_NULL` 空指针；
不改 `State`、不动布局、不升 `SIM_VERSION`），`SimMatch.Wind()` 接住；`Hud.ReadClock` 顺带把它放进 `Clock.WindBits / WindMaxBits`，
于是回合那一行末尾多一段 `wind=-22%`（风占上限的几成，往右吹为正、截断；没有风的一局 `wind=-`；`Lines()` 的回合行是 `wind -22%`，
没有风的一局没有这一段）。`Hud.BarPixels` 是开发窗口那条风力条的长度（`sim-dev` 的 `draw.rs`：`wind × 80 / wind_max`，-80..80），
场景里 `WormDrawer` 照它画一条底 + 一条从正中往风的那个方向长出来的亮条（格子 16..176 × 32..36，和开发窗口同一个位置；没有风不画）。
冒烟 `-hotseat-bot 7` 和 hud 同一扇门各一行 `client   wind  tick 1  bits=-433 max=1966 bar=-17`，加三段定死的 `client   hudwind  bits=-433
max=1966 wind=-22% bar=-17`；`TestCSharpHudShowsTheWind` 核：第 1 tick 的 `bits` 是 Rust 单元测试钉死的同一个数（`sim-ffi` 的
`sim_wind_hands_out_the_turns_wind`：seed 7、tick 1 = -433 —— 两边各自读一次 `State.wind`，必须一样）、同一 tick 的 `wind=` 和 `bar=`
都能用整数除法从 `bits / max` 重算出来、|风| 不超过上限、三行里至少两个不同的风（三处变异各红一次：回合那一行不读风、条短一格、符号丢了）。

场景里的接法是三个 MonoBehaviour（`unity/Assets/BoomSquad/`，要 UnityEngine，只有编辑器编得了；
用的都是十年没变过的 API）：

- `BoomSquadRunner`：`Start` → `BeginAsync()`（登录和排队两次 HTTP 在后台线程上，不挡开始那一帧；
  `State` 还是 Idle 的时候 `Update` 什么都不画），`Update` → `Frame()`，然后让画画的同步一下，
  `OnDestroy` → `Dispose()`；左上角一个 `OnGUI` 框显示 State / 席位 / tick 和收场那一行，框的右边是 HUD（上面「HUD」，一队一行 + 回合那一行）。
  `[SerializeField]`：gate / match / api / playerName
  （默认 `127.0.0.1:7900` / `:7950` / `:7960`，就是 `scripts/dev-match.sh` 起的那两个口加 apid；`api` 留空就不问名册），两个画画的组件可以不挂。
  **换一台机器连**（2026-12-24）：手机上的包连不上场景里的 127.0.0.1（那是手机自己）。开局前 `ServerEndpoints.Pick` 决定连哪台：
  上一次填过的（`PlayerPrefs`）优先，没填过用场景里的 —— 除非这台机器有触屏而场景里写的是本机，那就先弹一个框问
  （状态框右边的 **server** 按钮也打开它：填电脑的局域网地址，`LISTEN=0.0.0.0 bash scripts/dev-match.sh` 会打印它，见「撮合」）。
  三个地址按那个主机名重新拼，端口固定；已经在排队 / 对局时按 save 只记下来，下次启动才连。闸：`TestCSharpServerEndpoints`
  （地址的解析、三个地址、连哪台的决定、框和按钮的位置）；`BoomSquadRunner` 里接线的那一半只验到编得过。
  **返回键和灭屏**（2026-12-24）：Android 的返回键在 Unity 里是 `Escape`，默认按一下就退出程序 —— 联机打着一局按错一下就没了。
  `Start` 把 `Input.backButtonLeavesApp` 设成 false、`Screen.sleepTimeout` 设成不休眠（看对手的回合十几秒不碰屏幕也不灭屏）；
  返回键改成关最上面那一块（`BackKey.Close`：server 框 > 个人页 > 商城；放录像时关录像；都没开就什么都不做 —— 退出用桌面上的
  关闭 / 手势）。server 框开着时虚拟按键一个都不算、也不画（框里的地址栏和 connect 不该被开火键抢手指）。闸：冒烟 `back` 四行；
  `Start` 里那两行只验到编得过，真机上没按过。
  **热座 ↔ 联机**（2026-12-24）：apk 用的是热座场景（`hotSeat` 勾着），开局就是和 bot 打一局 —— 手机上没有编辑器可改，
  之前 server 框里的 connect 建了会话也不会动（`Update` 先走热座那一路）。现在 connect 先放下热座（`LeaveHotSeat`：这一局和
  bot 都放掉、地形重画）再去联机；server 框里多一个 **offline vs bot** 按钮（不在热座时出现）回到本地一局（联机失败 / 不想联机
  时的出路）。`StartHotSeat / LeaveHotSeat / LeaveOnline` 三个是 `Start` / `OnDestroy` 原来那几行的收拢。只验到编得过。
  **看录像的入口**（2026-12-21）：`replayFile` 填了一份 `.wrpl` 的路径就不联机 —— `Start` 读文件、`new ReplayPlayer`，
  控制台记一行 `replay   <文件> ticks N frames M  worn 0=hat_party,grave_cross 1=-`；`Update` 按真实时间攒 tick
  （`replayTicksPerSecond`，默认 480 = roomd 的默认；一帧最多放两秒的 tick，卡过之后不追），每帧
  `terrain.Sync(player.Match, player.CarvedThisFrame, false)`、`worms.Sync(player.Match)` + `SetWorn(player.Replay.Worn)`
  （版本 3 才有，老录像谁都不戴）；读不到 / 解析不了记一次异常、状态框里留着那一行，不去联机。**控制**（2026-12-21 起）：
  空格暂停 / 继续，`.` 前进一个 tick，`,` 退一个 tick（`ReplayPlayer.Seek`），框下面一条进度条可以拖（`OnGUI` 只记下拖到哪，
  `Update` 里才 `Seek`）、一个暂停 / 继续、一个单步的按钮；状态行暂停时是 `Replay  tick N / T  [paused] …`。
  **关掉录像**（2026-12-24）：`Esc` 回到局面（以前放了就回不去）；关掉之后地形整张重画一遍（录像里挖的坑不属于真局面）。
  手机上放录像换成另一张表（`TouchButtons.Replay`，右下角 4 个：play/pause、+1、-1、back）—— back 等于 `Esc`，
  放录像时它不开 / 关个人页；表只在没有手指按着时才换。有触屏时进度条挪到右边、加高到 40，暂停 / 单步两个小按钮不画
  （那四个键就是它们）。闸：`TestCSharpTouchButtonsMapFingers` 的 `replay 1–5` 帧
  （back 按成别的键会红）；`BoomSquadRunner` 里接线的那一半只验到编得过。
  **热座的入口**（2026-12-21）：勾了 `hotSeat`（没填录像）也不联机 —— `Start` 本地开一局（`hotSeatSeed`，默认 7），`Update` 按
  真实时间攒 tick（`hotSeatTicksPerSecond`，默认 60 = 开发窗口的节奏），每个 tick `ReadKeys(Input.GetKey / GetKeyDown)` →
  `Seat.Poll(Local, 0, …)` → `Local.Step`，"刚按下"只算这一帧的第一个 tick（一次性动作一次按键只发一次）；每帧
  `terrain.Sync(Local, 这一步里挖出来的矩形, false)`、`worms.Sync(Local)`（谁都不戴装饰物）；轮到对手时（`hotSeatOpponentBot`，
  默认勾）先问 `Opponent.BeginThink(Local)`（`BotSeat(1)`，上面「想的那一步在线程上」）：要想的那一步交给线程、这一帧 sim 就
  停在这个 tick（地形、虫子照常刷），之后每帧先 `Opponent.Poll()`，帧回来了才喂、才接着走；不想的 tick 它回 false，照旧
  `Opponent.Think(Local)` 立刻拿帧；它这一 tick 没有帧才 `Seat.AutoPass(Local, 0, 这局有几方)` 过了 `hotSeatAutoPassTicks`
  （默认 60；0 = 不替）个 tick 替它结束回合；左上角那一行是 `Hot-seat  tick N  turn T  worm W  aim A  power P  weapon K` 加
  `(settling)` / `(opponent's turn, the bot plays it)`（想着的时候多一个 `(thinking)`）/ `(opponent's turn, passed automatically)`
  加一行键位。勾了 `hotSeatTwoHumans`（上面「两个人共用一个键盘」）就不起 bot、也不替它结束回合：轮到谁，同一套按键就是谁的，
  状态框是 `(opponent's turn, player 2 has the keys)`。**商城面板**（上面「商城面板」）：按 `shopKey`（默认 Tab）开 / 关
  `ToggleShop()` —— 开是 `ShopPanel.OpenAsync(gate, api, playerName)`，右上角一块 OnGUI：`coins N  gems M  wearing …`，一件一行
  （名字、价钱、已有的 `wear` / 没有的 `buy` 按钮，请求在路上时按钮不响应），被拒的话写在最下面一行；`Revision` 变了控制台记一行
  `shop     items=3 coins=1000 gems=20 worn=hat_party`，关面板 / 卸场景时等在飞的那一次落地。**个人页**：按 `profileKey`
  （默认 P）`ToggleProfile()`，左边、状态框下面一块 OnGUI（mmr / 局数 / 胜场，一局一行 + `watch`；联机打着的时候不给点），点开的
  录像 `Update` 里交给 `Player`；`Revision` 变了控制台记一行 `profile  mmr=… games=… wins=… matches=…`。
- `TerrainPainter`：地形画成一张 `Texture2D`（一个格子一个像素，亮度 = 密度，`>= Match.SolidThreshold`
  是实心），铺在一个 Quad 上。第一帧整张画（`Match.ReadTerrain(MapBounds)`），每一帧只重画
  `Room.CarvedThisFrame` 里的那几块，`Room.TerrainDirty` 置上了就整张重画。sim 的 y 朝下、Unity 的朝上，
  `Board.CellToWorld` 统一翻一次。`Sync(session)` 只是 `Sync(session.Match, Room.CarvedThisFrame, Room.TerrainDirty)` 的
  壳 —— 放录像那一路直接调后面这个。
- `WormDrawer`：每个虫子槽位一个球（按队伍上色）、每个炮弹槽位一个小方块，每帧按 `Match.Worm(i)` /
  `Match.Projectile(i)`（位置是 Q16.16）挪，死掉的 / 没在飞的藏起来（`Sync(session)` 和 `Sync(SimMatch)` 一样，
  放录像那一路给 `player.Match`）。`SetWorn(Session.Worn)` / `SetWorn(Replay.Worn)`（每帧调，表不变就
  什么都不做）给每只虫子头顶上一排小方块：`hat_*` 帽檐 + 帽身、`grave_*` 两个细方块成十字、`skin_*` 把球调成队色和
  装饰物色的一半一半（重建时先调回队色）、别的前缀一个小方块；形状和颜色由 `Hats.Of` 定（`Hats.cs`，不碰 UnityEngine，
  和开发窗口 `draw.rs` 的 `worn_glyph` 同一张判据：形状看前缀、颜色看字节和，四个颜色）；没拿到名册就什么都不戴。
  **准星线**（上面「准星线」）：`AimGuide.Read(match)` 的炮口到线尾一串白色小方块（每 8 格一个、虚线，和开发窗口一样；
  第一次 `Sync` 建够满力那么长 —— 23 个，每帧只用前面那几个），力度越大越长，不在瞄准相位整串藏起来。联机那一路对手瞄准时也画
  （看得到他瞄哪；开发窗口只画自己那一席的 —— 这里先不分会席）。**风力条**（上面「风力」）：场地上沿一条 160 格宽的底 + 一条从正中
  （第 96 格）往风的那个方向长出来的亮条（长 `Hud.BarPixels` 格，`sim_wind` 给的原始位），和开发窗口同一条、同一个位置；没有风的一局不画。

接法：空物体挂 `TerrainPainter` + `WormDrawer`（`cellSize` 两边要一样），另一个空物体挂 `BoomSquadRunner`
把那两个拖进去；相机在 `-z` 这边看着原点（默认相机就行）；先 `scripts/dev-match.sh` 起好服务端，再按
Play。一个人排队的话 10 秒后对面坐进来一个 bot，打到分出胜负（冒烟那一局 1688 tick）左上角那一行是
`Finished … OK`。只看录像的话不起服务端：把一份 `.wrpl` 填进 `replayFile` 再按 Play，左上角是
`Replay  tick N / T`，放完是 `Replay  tick T  winner W  OK`（`FAIL` = 终局哈希和头部记的对不上）。
想自己打一局的话也不起服务端：勾上 `hotSeat` 再按 Play，← → 走、↑ ↓ 瞄准（Shift 快）、X / Z 力度、1–9 选武器、
J / B 跳、空格开火、回车结束回合；对手那一队默认由 bot 打（想一步 0.2–0.3 秒，期间画面停一下）；把 `hotSeatOpponentBot`
取掉就是没有人打：等它 1800 tick（30 秒）超时，或者 `hotSeatAutoPassTicks` 个 tick 之后替它结束回合。

这三个文件本机编不了（没装 Unity），`hosts/matchd` 的 `TestUnityShellCompiles` 至少把它们**编一遍**：
先把手写的最小 UnityEngine 替身（`unity/Tests/UnityEngineStub.cs`，在 `Assets/` 外面，Unity 自己不编它）
编成 dll，再拿它当引用把联机那一族（含 `Hats.cs`）和这三个文件一起用 csc `/warnaserror+` 编一次（`[SerializeField]`
字段的 CS0649 除外 —— Unity 自己编的时候也不报那条）。

验了的：抽 `OnlineSession` 之后三条联机的测试全绿，搬过去的变异（不起收帧线程 → 10 秒看门狗、winner
印错、剧本筛选错 → `0x5db6d0f0b5ad33f9`）照样红；地形那两样 —— 两个客户端对打的那一局每个客户端都
记到了 `TerrainCarved`（golden 有炮弹挖地形）、没装过快照就不许说 dirty，重连那一局装了快照必须说
dirty，`no-carved-record` / `carved-dirty-never` 两条变异红（`target/hv/mut-csharp.py`）；编译检查
（`target/hv/mut-shell.py`）—— `Sync` 多传一个参数 → CS1501、`Phase` 拼错 → CS0117、`texture.Apple` →
CS1061、把 `WormView` 当坐标传 → CS1503，四条红。不挡主线程的 Begin：重连那一局走的是 `-begin async`，
`TestCSharpAsyncBeginFailureIsReported` 对着一个没人听的 gate 要求几秒内以退出码 2 结束（不是等到 60 秒的
Idle 兜底）；不起那条线程、吞掉后台线程上的异常两条变异红（`target/hv/mut-csharp.py`）—— 都是 State 停在
Idle、60 秒的兜底把它判成"卡住"。问战绩的两条：`TestCSharpClientListsMatchesAndFetchesAReplay`（apid 的替身，
只认带会话的 GET，核对打出来的每一行和十条路径的顺序 —— 第 1 条是会话自己问的名册；CI 的 Windows 列跑得到）和 `TestCSharpClientFetchesTheReplayApidHas`
（真 apid + PG + 录像目录，录像的字节数和 battled 落盘的一样；CI 跑不到 —— Windows 列没有库、闸表作业没有 csc ——
只在本机跑）；变异 `target/hv/mut-csharp-api.py` 两条红（战绩两栏对调、会话头不带前缀）。放录像的一条：
`TestCSharpClientPlaysARecordedReplay` —— C# 客户端在 battled 里打一局（替身 apid 给 battle id，battled 把
`<battle>.wrpl` 录下来；替身 apid 说他戴着 `hat_party` / `grave_cross`，录下来的就是容器版本 3），同一个冒烟再把它
放到尾：终局哈希和头部记的一样、verified=True，放之前打出 `client   replay   seat 0 wears hat_party,grave_cross` / `seat 1 wears -`，
放出来数到的 `TerrainCarved`（摘要那一行多一个 `carved=`）和联机打同一局时数到的一样多（先红：那一行原来没有这个数）；
把头部的期望哈希翻一位再放，退出 1、`verified=False`。同一局用的是自定义规则（battled `-rules content/rules-example.txt`），
录下来的是版本 3 **带内容块**（文件长度 = 头部 + 帧 + 320 字节的内容 + "戴着什么"，Go 这边拿 wasm 问出来的数核对的）：
C# 把内容块从"戴着什么"前面切出来、用同一份内容开局，放到同一个哈希，摘要说 `content=320`（先红：没有这个数）。
四条拒收（2026-12-21）：截了尾（当成版本 1 的文件少 7 字节 → `not a multiple of`）、头部帧数多一帧（`frames, its header says`）、
帧的 tick 乱了序（`before frame`）、"戴着什么"的块坏了（席位数 9 → `worn block does not parse`），都是退出 1 + 一行
`client   FAIL`（CI 的 Windows 列跑得到，不用 PG）；变异
`target/hv/mut-csharp-replay.py` 三条红（帧晚一个 tick 喂、地图种子读错偏移、不核对终局哈希）。装饰物的一条：
`TestCSharpSmokeNamesTheHats` —— `NetBridgeSmoke -hats hat_party,grave_cross,skin_gold,crown` 不联机，打
`client   hats   hat_party hat 0` / `grave_cross cross 2` / `skin_gold ring 2` / `crown dot 1`，再把一张乱序的名册
（席位 2 / 0 / 9）排成 `client   hats   table 4 seats: 0=hat_party,grave_cross 1=- 2=skin_gold 3=-`（先红：骨架把每个 id
都答成 `dot 0`；`Table` 一开始写错了期望 —— 四队就是四格，不是只留出现过的席位）。热座的一条：`TestCSharpHotSeatMapsKeys`
—— `NetBridgeSmoke -hotseat 7` 不联机，Go 这边逐行核对 19 帧（期望值按 `controls.rs` 手算：开局瞄准 896、朝左 640、力度 32768
来自 `turn.rs`；↑ 两下 896→895→894、Shift+↓ 两下 → 902→910、X 两下 33168→33568、Shift+Z 两下 → 31568→29568、`UseItem weapon=2 / 5 / 0`、
`Jump x=0 / x=1`、`Fire`）和几行状态（`walk=1` / `0`、`weapon=2 / 5 / 0`、`power=29568`：帧真的进了 sim），开火后第 121 tick
`phase=2`（不再轮到本地），之后一直按着 → 并在 130 tick 敲空格 / 回车 / J，**一帧都不发**（帧数 19 对得上就是证明），轮回本地
（第 2087 tick）先 `Move x=1`、下一 tick `Move x=0`、再两 tick `EndTurn`，收场 `turns=4`（1 本地开火 → 2 对手超时 → 3 本地结束回合 →
4 对手）（先红：`-hotseat` 是未知参数）。收场的哈希 `0xd7decdd381a6d138` 是第一次跑出来的数，没有第二份实现可以对（Go 这边
没有"喂帧给 wasm"的入口），它钉住的是"同样的按键 → 同样的局"。`TestUnityShellCompiles` 先红（替身没有 `Input` / `KeyCode`），
替身补上这两个之后绿。`TestCSharpHotSeatPassesTheOpponentsTurn` —— `-hotseat 7 -autopass 60`：正好两次、都是席位 1；第一次
（第 286 tick）之后 60 tick 本地拿回回合（结束回合之后 Settling 至少 60 tick 才换手），第二次在本地回车之后 119 tick（Settling 60 +
对手的第 60 个能输入的 tick）；键盘的帧还是 19 帧；收场 `ticks=586 frames=21 hash=0x2d278d3585c0dfc8 turns=5`（先红：`-autopass`
是未知参数）。`TestUnityShellCompiles` 照常绿（`AutoPass` 没用到新的 UnityEngine API）。

没验的：热座在编辑器里**没按过一个键**（没装 Unity）—— 键名（`KeyCode.LeftArrow` / `Alpha1` / `Return` …）、`Input.GetKey` /
`GetKeyDown` 的签名是照手册写的替身，60 Hz 的手感、按住 ↑ 转多快、一次性动作会不会重复发，都没试过；`HotSeat` 的那条测试
只跑了 seed 7 的一张图；变异脚本 2026-12-21 补上（`target/hv/mut-debt2.py`：↑ 朝反方向转 → 红在 `angle=895` 那一帧没了；替对手
数到一半就结束回合 → 红在"第二次相隔 89 tick 想要 119"；两个人共用键盘时席位 1 拿不到键 → 红；三个都红）。**这三个 MonoBehaviour 文件没有在 Unity 编辑器里编过、跑过**（本机没有 Unity）：替身的签名是
照手册手写的，我要是把 Unity 的签名也记错了，替身和代码会一起错、检查照样绿；画面（地形上下翻得对不对、
虫子在哪、相机看到什么）一概没看过。`BeginAsync` 里 `Dispose` 恰好撞上 `Begin` 还在跑的那条路没处理
（对象销毁时后台线程还在排队，它会继续把房间连上，到进程退出为止）；`State` 上的 `volatile` 去掉测不出
（竞态）；`TerrainPainter` 在主线程上读地形（第一帧和重连后是整张图，其余每帧只有挖掉的
那几块）；`Shader.Find` 在编辑器里找得到 `Unlit/Texture` / `Unlit/Color`，打包要进 Always Included
Shaders；炮弹位置忘了除 65536 这种错编译检查看不出来（`drawer-projectile-raw-q16` 绿）；真 apid 的 401 / 403
（会话过期）和"拿别人的局"的 404 只靠替身和变异盖着；场景里的个人页（`ProfilePanel`，2026-12-21）和商城面板一样只编过、没在编辑器里点过；
个人页"联机打着的时候不给点"（`ProfilePanel.WatchBlocked`，2026-12-22 从 `BoomSquadRunner.DrawProfile` 里抽出来：只有会话在
Running 才挡，没开会话 / Idle / Finished / Failed 都给点）由冒烟那行 `client   profile-page  watch none=ok idle=ok running=in-a-match
finished=ok failed=ok` 盖着（变异：只要开着会话就挡 → 红）；按钮本身没在编辑器里点过；面板那两条的变异 2026-12-21 补了（`mut-debt2.py`：局数列表丢掉 → 红；戴上之后
"戴着什么"不更新 → 红；买完不重拿目录 → 红）；
放录像这边：~~版本 2（只有内容块、没有"戴着什么"）的录像没造过一份来放~~（✅ 2026-12-21：`TestCSharpClientPlaysARecordedReplay`
把版本 3 那份切掉末尾、头部改成 2 放了一遍 —— `content=N`、`verified=True`、没有 `seat … wears` 那几行；变异：C# 不认版本 2 → 红，
`target/hv/mut-debt.py`）；四条拒收只验了退出码和那一句话（每条一种坏法，没有穷举）。场景里
"看录像"的入口（`replayFile`，2026-12-21）只编过：按真实时间攒 tick 那几行（480 Hz 下一帧 8 步、卡过之后不追）
没跑过，放出来的画面没看过。场景里的装饰物（`WormDrawer.SetWorn`）只编过：帽子在球顶上偏不偏、皮肤调出来的
颜色好不好看，都没看过。场景里的准星线（`WormDrawer` 那串小方块，2026-12-21）只编过：两端是对的（冒烟核过），小方块的疏密、
大小、盖在地形上好不好看，都没看过。场景里的风力条（`WormDrawer`，2026-12-22）只编过：条的长度是对的（冒烟核过 `bar=` 那一项），
贴在场地上沿好不好看、会不会被地形 / HUD 挡住，都没看过。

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
cargo test -p bot                                           # 31 条测试（另 1 条忽略），约 6 秒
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

### 对手的应着（2026-12-18 起默认开）

前两层只算"我这一炮值多少"，没算"动出去之后对手回我一发值多少"：站到没有遮挡的
地方，打得到对面，对面也打得到我。`BotConfig.reply`（默认开，2026-12-18 起；`BotConfig
{ reply: false, .. }` 关掉）是第三层：站着打的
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

**2026-12-18 起库里的默认值（`BotConfig::reply`）也开着**（用户定，HANDOFF §8 第 2 条 (c)
的最后一项）：默认预算从 1,984 涨到 11,488，正好是默认网格上开着应着的搜索上限
（`tests/bot.rs::the_default_budget_covers_the_default_search`）。默认网格上净伤害只多
5–9%、一次决策的时间是两到三倍；本机 release 一个手搭的局面上是 74 ms 对 43 ms ——
赢不了站着打那一炮的决赛者不搜应着，所以多数回合用不到上限。`bot-match` 不带开关时跟着
这个默认值（抬头那一行是 11,488 个候选），`--reply off` 关掉（闸：
`bot_match_reply_off_drops_the_reply_pass`）。联机那一侧有开关（`bot-seat --reply`，闸表
第 41 条，见下面「bot-seat」），**托管 bot 也默认开着**（粗网格上 560 : 464 是正的；见下面
「bot-seat」）。GitHub 的 Linux runner 上联机 bot
开着应着时一次决策最长 83 / 78 ms（闸表第 41 条，2026-12-14），和本机同一个量级。
`bot-seat` 用的是粗网格，那张网格上量出来是 560 : 464；开着应着一次决策从 988 次推演涨到
平均约 2,200 次。[详细数据](BOT-POSITION.md#对手应着复测)

**对"只站着打"的 bot**（`--foe-preludes off`，2026-12-22）：对手是同一个 bot，只不先动 —— 托管房间里
"只站着打"的那个（`--vs old` 还连位置价值一起关，所以量不出这一项）。默认配置（前奏 + 应着都开）对它：

```bash
cargo run --release -p bot --bin bot-match -- --foe-preludes off --seeds 64
cargo run --release -p bot --bin bot-match -- --foe-preludes off --seeds 64 --islands
cargo run --release -p bot --bin bot-match -- --fine --foe-preludes off --seeds 64
```

| 图 / 网格 | 胜 : 负 | 打出 / 挨 | 自己淹死（动 / 不动） |
|---|---:|---:|---:|
| 经典，粗 | **124 : 4** | 50,425 / 20,551 | 0 / 0 |
| 岛屿，粗 | **99 : 29** | 45,139 / 22,446 | 139 / 338 |
| 经典，细 | **82 : 46** | 41,975 / 34,290 | 0 / 0 |
| 岛屿，细 | **65 : 63** | 30,749 / 28,341 | 217 / 230 |

每格 64 个种子、换边共 128 局。四跑收场的 `preludes by seat` 行对手那格都是 0（闸：
`bot_match_can_face_a_bot_that_only_stands_and_shoots`）。细网格上差距小得多 —— 对手在细网格上
站着也找得到好炮，和应着那一节是同一个解释；岛屿细网格上更是对半（在噪声里）：有水的图上
"站着打"在细网格上本来就不容易淹死自己，先动一步换来的那点好处被抵掉了。这是解释，没有逐局核对。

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

### 绳索（默认关）

绳索（武器槽 7，见下面「绳索（第一版）」）不结束回合、自己也不打人，所以在"一发定输赢"的
网格里没有对应的候选 —— 只算一根绳，分数不会高于 0。这里把它做成**前奏里的一种**
（`Prelude::Rope`）：和跳、走一样是"先甩一根绳，落稳，再开火"，只有落点上那一炮**严格**
好过站着打的最好一发时才选它（算应着的时候比的是净收益）。`BotConfig { rope: true, .. }`
打开，要和 `preludes` 一起开：`bot-match --rope --foe-rope off`、`bot-seat --rope`。
2026-12-16 起每个方向的绳除了"拉到底"（`Prelude::Rope`），还配几张**荡 + 松手**的牌
（`Prelude::Swing`，见下面「荡 + 松手」）。

钢梁（武器槽 8 / 9，见下面「钢梁」）同样不进这张网格：它不伤人，只算伤害的搜索不会为
"搭一座桥"得分。bot 现在完全不用它；要让它学会，得先有一条给"位置变好了"记分的前奏。

搜索分两步，都有上限：

1. **探方向。** 上半周 9 个方向（每 64 一格：正左 → 正上 → 正右），各用最大力度真甩一次，
   等虫子落稳，记下落点；不荡的先探，再探荡 + 松手的牌。力度只有满的一档 —— 力度只管
   钩子够多远，够得远的那一根钩住的地方不会更差。落点离出发点（或者先试到的一个落点）
   曼哈顿距离不超过 8 的丢掉：落点相同，后面的粗网格是同一遍。没钩住、拉到一半回合就
   结束了的，也丢掉。
2. **在落点上打一遍粗网格。** 和跳、走的前奏是同一段循环，排在它们后面（打平的时候还是
   选跳 / 走；荡 + 松手的牌排在同方向不荡的那一根后面）。

上限是 `9 × (1 + 8) × (1 + 粗网格)`（每个方向一根不荡的绳，加 [`SWINGS`] 的 8 张牌；2026-12-17
删按住方向键的四张那阵子是 4 张）：
`search_size` 在量具的粗网格上是 988 → **9,817**，默认网格上是 1,984 → **10,813**；开着应着时，
进决赛的绳索前奏和别的一样各多一遍回击的网格。实际用到的只少不多：落空和撞在一起的落点
不打粗网格。**默认预算（`Nodes(1984)`）盖不住它**：绳索那一层排在跳和走后面，预算在前两层
就用完了 —— `BotConfig { rope: true, ..BotConfig::default() }` 一根绳都不会甩，
`Report::budget_exhausted` 是 `true`。`bot-match` 和 `bot-seat` 不设节点上限（搜完整张），
不受影响；自己给 `--nodes` 的话，粗网格上得盖得住 9,817（开着应着时，绳索的 81 个前奏进了
决赛也各多一遍回击的网格）。

| 闸 | 断言的结果 | 变异 → 实测 |
|---|---|---|
| `a_rope_pulls_the_worm_out_of_a_pit_it_cannot_jump_out_of` | 坑深 60 行、坑口上面有顶棚，跳和走都出不去、坑底打不到敌人（**前提**：关着绳索时 0 根绳、敌人一点血不掉）。开着绳索：第一个回合里钩住**恰好一次**、这一回合只动了这一步、敌人就在这一回合里掉血 | 实现之前红在"那一回合一步都没动"。2026-12-15 变异：绳索层不搜 → 红在 `the bot never chose a rope prelude`；推演里不等虫子落稳就开火 → 同一行 |
| `a_worm_on_an_islet_ropes_onto_the_bank_when_nothing_is_worth_shooting` | 水中央的小岛，往前跳、往前走都落进水里，敌人封在碉堡里、没有一炮值得打（**前提**：关着绳索时 0 根绳、回合结束时还离水 13 行）。开着位置价值和绳索：一根绳拉到岸边的台阶上，回合结束时虫子活着、离水比 13 行远 | 实现之前红。2026-12-15 变异：绳索层不搜 → 红在 `the rope did not count as the turn's one move`；选前奏时只比伤害、不比位置 → 同一行 |
| `the_rope_layer_is_bounded_and_fits_its_own_search_size` | 预算正好等于 `search_size` 时整层搜得完、挑出来的是一步绳索；武器表里没有绳索时 `search_size` 和关着一样 | 实现之前红在"开着绳索搜索规模没变"。2026-12-15 变异：绳索层不搜 / 不等落稳就开火 → 红在 `the bot did not choose a rope in the pit scene`；`search_size` 不算绳索层 → 红在 `the rope layer adds nothing to the search`。**没抓住的**：落点不去重、探路不计节点，全绿（2026-12-17 重跑还是全绿）—— 前者只多花推演、选择不变（同一个落点上的粗网格不会严格好过站着打），后者少记最多 81 个节点（9 个方向 × 9 根），预算那两句盖不住；**`search_size` 少算荡的牌**（`rope_probes` 当成 0 张牌，M17）这一条也全绿 —— 上限是松的，深坑那一局实际用的节点比少算之后的上限还少，于是加了下面那条 `search_size_pays_for_the_swing_cards` |
| `a_bot_that_roped_and_has_nothing_to_shoot_ends_the_turn_instead_of_firing` | 小岛场景，开着位置价值和绳索：第一个回合里 `Fire` 意图**恰好一帧**（绳索自己那一帧）、`EndTurn` 恰好一帧、谁都没掉血，而且回合在时限（300 tick）之前交出去 —— 最后一句防的是"什么都没发"的假通过 | 实现之前红在 `2 Fire intents in turn 1`。2026-12-15 变异：弃权时一帧都不发 → 红在 `the turn did not end by the bot's own EndTurn intent`（那一局跑了 9.5 秒：回合真的等到了超时）；只在伤害 < 0 时才弃权 → 红在 `2 Fire intents in turn 1`。**没抓住的**：站着不动也弃权，27 条全绿，连"打得过基线"那条也绿 —— 那是刻意的保守选择，没有闸盯着 |
| `holding_the_key_pumps_the_swing_onto_a_bank_no_straight_rope_reaches`（2026-12-17） | 钟摆地形（见下面"钟摆"）：钩点在头顶的石板底下，右边一堵墙、墙那边一根柱子、柱子右边是 B 的屋子。**前提**：不荡的绳、四张拉着拉着松手的牌都落在墙左边的顶篷顶上；关着绳索打一局敌人一点血不掉。开着绳索：选中的荡恰好一次、就是"按住右 → 荡 40 个 tick → 第 88 个 tick 松手"这一张，这一回合敌人掉了血，回合结束时虫子站在柱子顶上，回放一致；`reach` 是 `OnlyBySwing` | 先写测试、后改地形和表：地形没调好之前红在落点那句（`left: Some((681, 303))` 之类）和"关着绳索 B 不掉血"那句（`left: 1`）。2026-12-17 变异：这张牌的松手 tick 88 → 72 → 红在 `the pendulum bank is swing-only`（`Nothing` 对 `OnlyBySwing`）；同一天补的六条（M11 / M13 / M14 / M18 / M19 / M20）：按住方向键的四张不探、按住方向键那一帧不发、松手之后方向键不松开、`reach` 的第三问等于第二问、`hits` 不把 `swings` 传下去 → 五条都红在同一句（`Nothing` 对 `OnlyBySwing`，后面的断言没跑到）；选中的荡记在第 0 张名下 → 红在 `the chosen swing was not the hold-right card`。落点那句（`rope_card_landing`）自己拼帧、不经 `Prelude::frames`，说的是地形不是帧 —— 帧由单元测试 `a_swing_prelude_sends_the_rope_then_the_key_then_the_release` 盯着（M12–M14 三条它都红）。**没抓住的**：雨檐拿掉一级、关着绳索那半条会不会红，没有试 |
| `search_size_pays_for_the_swing_cards`（2026-12-17） | 同一张深坑图上：`search_size` 开着荡的牌 > 关着荡的牌 > 不搜绳索 | 先写测试、看着它在变异下红：`rope_probes` 当成 0 张牌（M17）→ 红在 `the swing cards add nothing to the search size: 2253 vs 2253`；不变异时绿。上一条闸对这个变异是全绿的 |
| `letting_go_of_the_rope_carries_the_worm_across_a_gap_it_cannot_jump_over`（2026-12-16） | 一条水沟隔开两岸：这边在壕里（跳、走都出不去，任何角度的炮要么打在壁上、要么被对岸挡住），对岸比这边高 100 行，敌人头顶有顶棚。**前提**：关着绳索时 0 根绳、敌人一点血不掉。开着绳索：选中的是**恰好一次**荡 + 松手（`Outcome::swings == 1`、`ropes == 1`），钩住恰好一次，这一回合 `Fire` 恰好三帧（甩、松手、开火），回合结束时虫子站在对岸上，敌人掉了血，回放一致 | 先写测试、后写实现（`Prelude::Swing` 还不存在时编不过）；接上 `Outcome::swings` 计数之前先红在 `left: 0, right: 1`。2026-12-17 变异（M10 / M12）：荡的牌一张都不搜、松手那一帧不发 → 都红在 `the bot did not choose exactly one swing-and-let-go prelude`（0 对 1）。**没抓住的**：`arrive` 里"绳在松手之前就没了就作废"去掉（M15），全绿 —— 那一检查只省推演、不改着法（钩子没钩住的落点就在出发点旁边，本来会被丢掉；和同方向不荡那一根落在同一处的也会被丢掉） |

变异是 `scripts/bot-mutations.sh` 跑的：每条改 `lib.rs` 或 `driver.rs` 一处、跑 `lib.rs` 的单元测试和
整套 `tests/bot.rs`（`--no-fail-fast`，单元测试红了也接着跑）、抄下红在哪一行，再把文件还原；一条都没红
会明写 `all green`，改完编不过会明写 `DID NOT COMPILE`。2026-12-17 把 M1–M9 重跑了一遍（M4 的替换
模式跟着 `rope_landings` 改过），新加 M10–M20；sim 那边钢梁的闸是 `scripts/sim-mutations.sh`（见下面
「钢梁」）。2026-12-18 新加 M21–M37（数桥位那两条闸；脚本也能改 `bin/bot-match.rs`，参数可以给好几个
前缀）；2026-12-22 新加 M38–M40（`driver::reach` 三问的顺序：先问动一步再问站着 → `walled_positions_are_counted…`
红在开局那一格 `Standing`；漏掉荡那一问 → 水沟 / 钟摆两条红在 `OnlyBySwing`；漏掉绳索那一问 → 深坑 / 水沟 / 钢梁三条红在
`OnlyByRope`）；sim-dev 里钢梁余量的小方块那一条是 `scripts/sim-dev-mutations.sh`（见下面「钢梁」）。

深坑那个场景里它实际这么走：角度 832（右上 45°）钩住顶棚的底面（绳长 112），虫子被拉上
去、撞在顶棚底下停住，再掉在台地上（掉 32 像素，自己摔掉 12 点血 —— 这笔自伤的账搜索是
算的），然后角度 960 / 力度 43,689 的一炮打中敌人 45 点。小岛那个场景说的是另一件事：
**只看伤害的 bot 不会为了离开水边去甩绳** —— 敌人打不到它，一根绳就"不值"。它肯动是因为
位置价值开着（测试里 λ = 1/8）；位置价值默认是关的，所以在随机地图上绳索帮不上这个忙。

**甩了绳就不开火**（2026-12-15）。以前小岛那个场景里甩完绳它照样开了一炮（打不进碉堡，
0 分）：绳索永远是前奏，没有"只甩绳、不开火"的着法。现在动过一步之后，最好的一炮也一项
都不涨（伤害 ≤ 0、位置也不涨）时，bot 发的是 `EndTurn`（`Report::passed`）。2026-12-15 到
2026-12-18 之间它**只管动过之后的那次决策**；站着不动的那一半是下一段。随机地图上这一步
一次都没被走到（经典 32 局、有水的 32 局都是 `passes 0`，见下面的数）：动过之后总有打得中
的炮。

**站着不动、没有炮值得开的时候也结束回合**（2026-12-18，用户定的小决定）。以前只有"动过
之后"才发 `EndTurn`，站着不动时照旧白打一炮 —— 那一炮只把地形炸出一个坑，坑值多少不在
分数里。现在 `decide` 不再看"这个回合动过没有"：最好的一炮一项都不涨（伤害 ≤ 0、位置也
不涨）就发 `EndTurn`。一个候选都没评（预算 0）或者全都 `Unknown` 时的保底着法没变，照旧
开火。闸是 `a_bot_that_stands_still_and_has_nothing_to_shoot_ends_the_turn_instead_of_firing`
（深坑、绳索关着：第一个回合里它没先动，`EndTurn` 恰好一帧、`Fire` 一帧都没有；改之前红在
`EndTurn` 0 对 1）；变异 M9（把"只管动过之后"那半句加回去）红在同一句。粗网格上改之前、
改之后各六跑（同一组 32 个种子、每格 64 局）：

| 对手 | 图 | bot 带绳索 | 胜 : 负 | 打出（前 / 后） | 先动了几步（前 / 后） | 甩了几次绳（前 / 后） | 结束回合（前 → 后） | 和改之前是同一局 |
|---|---|---|---:|---|---:|---:|---:|---:|
| 基线 | 经典 | 否 | 64 : 0 | 25,600 对 1,201（相同） | 211 / 211 | 0 / 0 | 0 → 3 | 64 / 64 |
| 基线 | 岛屿 | 否 | 64 : 0 | 25,600 对 1,230（相同） | 70 / 70 | 0 / 0 | 0 → 4 | 64 / 64 |
| 基线 | 经典 | 是 | 64 : 0 | 25,600 对 1,082（相同） | 214 / 214 | 18 / 18 | 0 → 4 | 64 / 64 |
| 基线 | 岛屿 | 是 | 64 : 0 | 25,600 对 1,230（相同） | 69 / 69 | 1 / 1 | 0 → 3 | 64 / 64 |
| bot（不搜绳索） | 经典 | 是 | 34 : 30（相同） | 20,730 → 20,714 对 19,729 → 19,707 | 350 / 349 | 15 / 16 | 0 → 8 | 62 / 64（赢家相同 64 / 64） |
| bot（不搜绳索） | 岛屿 | 是 | 32 : 32（相同） | 17,083 对 16,983（相同） | 93 / 93 | 1 / 1 | 0 → 0 | 64 / 64 |

结论：对基线的四跑**逐局相同** —— 赢家和回合数 256 局全同，打出的伤害、先动、甩绳逐项相同；
多出来的 14 次结束回合就是"怎么都打不到"的位置：同一组局加 `--walled` 数出来的"都打不到"
是 2 / 4 / 4 / 3，加上经典图不带绳索那一格里 1 个"只有荡才过得去"的位置（bot 没带绳索，
那种位置它也打不到），正好是 3 / 4 / 4 / 3。bot 对 bot 时两边都是新的着法：经典图 34 : 30
不变、64 局赢家全同，2 局的回合数少了一两个（不白打的那几炮本来会炸地形，后面的着法跟着
变了一点，打出的伤害 20,730 → 20,714 对 19,729 → 19,707），`passes` 8 = "都打不到" 7 + 那个
"只有荡"的位置 1；岛屿图逐局相同。跳过的：对手是人时没有量；默认网格上没有重跑（这一改
不碰搜索，只换掉打不中的那一炮，粗网格和细网格上"最好的一炮是不是 0 分"应是同一件事，
没有验证）。

**荡 + 松手**（2026-12-16；`sim` 那两个动作见下面「绳索（第二版）」）。绳索前奏多了第二种
`Prelude::Swing { weapon, angle, power, dir, grip, release }`：tick 0 照旧选绳索、瞄准、甩出，
`grip` 那一帧按住方向键 `dir`（`dir == 0` 时不按），`release` 那一帧再按一次开火 —— 挂着的时候
那就是松手，虫子带着那一刻的速度飞出去。哪一张牌、什么时候松不是搜出来的，是 `SWINGS` 里
固定的 8 张（每张一次探路推演）：前 4 张**拉着拉着松手**（第 12 / 20 / 28 / 36 个 tick，沿绳飞
出去），后 4 张**按住方向键荡一阵再松手**（第 32 / 40 个 tick 按下左或右，荡 40 / 48 个 tick）。
后 4 张 2026-12-17 删过一次（随机地图上一次都没被选中，见下面"分牌数一数"），同一天手搭出
钟摆地形、验过它们能荡到直绳到不了的地方之后加了回来（见下面"钟摆"）。
每个方向先探不荡的那一根，再探这 8 张，落点互不相同的各打一遍粗网格 —— 和不荡的绳记同一笔账。

和真实执行怎么对得上：钩子没钩住（或者绳被炸断）的时候，推演里绳在 `release` 之前就没了，
`arrive` 直接把这张牌作废（返回"没落稳"），所以一张荡的牌只会在"推演里绳撑到了松手那一帧"时
被选中；真实执行时 `decide` 在前奏里一帧不发，虫子落稳之后才重新搜那一炮。钩子真落空了的
话，下一 tick 它重新决策（站着打或者结束回合），后面排着的帧轮不到。`bot-seat` 的
`ROPE_TRAVEL_TICKS` 跟着改成"不荡的拉动时长和最晚一张牌的松手 tick 取大的那个"（最晚一张
牌在第 88 个 tick 松手，所以是 88；删按住方向键的四张那阵子回到过拉动的时长 80），回合快
结束时照旧不搜绳索。

手搭的"水沟"场景（闸 `letting_go_of_the_rope_carries_the_worm_across_a_gap_it_cannot_jump_over`）：
这边在壕里，对岸高 100 行，一根不荡的绳把虫子拉到钩点旁就掉进水里。把 8 张牌各走一遍：
**只有"第 36 个 tick 松手"那一张落到对岸上**（589, 299）；更早松手的三张飞不过去，按住方向键的
四张朝着"钩点正下方"荡 —— 钩点在水沟上方，荡下去就是水。钟摆要钩点在落地上方才有用（那种
地形见下面的"钟摆"）。选中的牌按牌记账（`driver::Outcome::swing_cards`、`bot-match` 收场那行 `swings`，2026-12-17），
这条闸另有半条盯着：那一局记在第 36 个 tick 那张名下、别的牌都是 0
（`the_chosen_swing_is_counted_under_its_own_card`）。变异（2026-12-17，M18）：选中的荡记在第 0 张名下 →
这半条红在 `only the pull-and-release-at-36 card crosses the gap, so it must be the one chosen`（`[1, 0, …]`
对 `[0, 0, 0, 1, …]`）；`swing_card` 不看 `grip`（M16）只有单元测试 `swing_card_names_which_of_the_fixed_cards_was_chosen`
抓住（表里没有的 (1, 40, 72) 该给 `None`）—— 表里八张按"方向 + 松手 tick"已经互不相同，对真跑出来的牌没有区别。

随机地图上再量一遍（release，每格 32 个种子、换边共 64 局，粗网格；对手是同一个 bot，只是
不搜绳索）。"荡"是 `Outcome::swings`（绳索决策里选了荡 + 松手的次数）：

```bash
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --walled
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --islands --walled
```

| 图 | 胜 : 负（上一版） | 打出，开 / 关（上一版） | 一共甩了几次绳（上一版） | 其中荡 | 每回合推演数（上一版 / 不搜绳索） |
|---|---:|---:|---:|---:|---:|
| 经典 | 34 : 30（33 : 31） | 20,730 / 19,729（20,423 / 19,986） | 15（10） | **7** | 1,206（1,123 / 1,064） |
| 岛屿 | 32 : 32（32 : 32） | 17,083 / 16,983（同） | 1（1） | 0 | 1,109（1,053 / 1,020） |

岛屿那一跑和上一版**逐局相同**（有水的图上绳索本来就只被选一次）。对基线（`--vs baseline`，
只有 bot 那一侧算）经典图上 18 次绳索里 11 次是荡（上一版第一步就是绳索的 9 次，现在 18 次），
胜场 64 : 0、打出的伤害 25,600 对 1,082（上一版对 1,118）；岛屿同样逐局相同。`--walled` 的
分类没变（经典 543 / 11 / 0 / 13，对基线 328 / 11 / 0 / 4）：**荡 + 松手没有让任何"只有绳索才
打得到"的位置出现**，它选中的那些次都在站着本来就打得到的位置上，是为了打得更多。
结论：bot 在随机地图上会用荡 + 松手（绳索决策的一半左右），每回合多 7% 的推演，胜负仍在
噪声里；开关照旧默认关。128 局的回放全部一致。闸表 42 条本机全过（2026-12-16）：第 42 条两席
一次决策最长 54 / 41 ms、思考后落后 0 tick，2,514 tick、`ropes c0=2 c1=0`、回放到
`0x2dbc525c5a8b944d`；第 39 条 40 / 58 ms、第 41 条 68 / 63 ms —— 多探的 72 次只各推演到落稳，
决策耗时没有可见的变化。推送之后 GitHub Actions 对 `18a17bb` 全绿（2026-12-16，第 25 轮，7 个
作业；闸表作业 4 分 43 秒，第 42 条 75 / 48 ms、思考后落后 0 tick，2,106 tick、`ropes c0=2 c1=0`、
`0x4a1507c4334693ea`；第 39 条 45 / 46 ms、第 41 条 82 / 69 ms）。

**分牌数一数**（2026-12-17）。被选中的荡是哪几张牌？`bot-match` 收场多一行 `swings`：行首是
合计，后面 `SWINGS` 的每一张牌一个数（选中的那几次按牌记账，`driver::Outcome::swing_cards`）。
四跑各 64 个种子、换边共 128 局，粗网格：

```bash
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 64
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 64 --islands
cargo run --release -p bot --bin bot-match -- --vs baseline --rope --seeds 64
cargo run --release -p bot --bin bot-match -- --vs baseline --rope --seeds 64 --islands
```

| 图 | 对手 | 甩了几次绳 | 其中荡 | 松手 tick 12 | 20 | 28 | 36 | 按住方向键（四张合计） |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| 经典 | bot（不搜绳索） | 28 | 13 | 6 | 4 | 2 | 1 | **0** |
| 岛屿 | bot（不搜绳索） | 3 | 1 | 0 | 0 | 0 | 1 | **0** |
| 经典 | 基线 | 32 | 17 | 7 | 6 | 4 | 0 | **0** |
| 岛屿 | 基线 | 4 | 2 | 0 | 1 | 0 | 1 | **0** |

结论：**512 局里 33 次荡，全是"拉着拉着松手"的四张，按住方向键的四张一次都没有被选中**
（松得越早越常被选）。加上手搭的水沟里那四张都荡进水里，它们留着的每一天都只是绳索那一层
多出来的 36 次探路（每个方向），却没有任何地形要它们 —— 所以**删掉了**（同一天手搭出钟摆
地形之后又加了回来，见下面"钟摆"）。删后再跑同样四跑：
每一局的胜者、回合数、绳索、荡、伤害**逐局相同**（只少了探路的那些节点：每回合推演数
经典 1,198 → 1,180、岛屿 1,117 → 1,099、对基线 907 → 882、860 → 835，约少 1.5%），`search_size`
的上限 9,817 → 5,893（粗网格）、10,813 → 6,889（默认网格）。`Prelude::Swing` 的 `dir` / `grip`
和发帧的那一段留着（钟摆要钩点在落地上方才有用，那种地形有的那天把牌加回来）；
`bot-seat` 的 `ROPE_TRAVEL_TICKS` 当时回到拉动的时长 80（最晚一张牌第 36 个 tick 松手）。
对手是人时没有数；默认网格上没有分牌数。

**只有荡才过得去的位置有多常见**（2026-12-17，`bot-match --walled`；分类见「被墙封死的位置有多
常见」）。水沟场景里不荡的绳把虫子一路拉进水里，拉着拉着松手才落得到对岸 —— 随机地图上这种
"没绳索就打不到、不荡的绳也到不了"的位置有多少？`driver::reach` 现在把绳索那一遍拆成两问：
先只甩不荡的绳（`BotConfig::swings = false`，新加的开关，默认开），有伤害就是 `rope-only`；
没有，再把四张荡 + 松手的牌也甩一遍，这时才有伤害就是 `swing-only`。两问里不荡的那几根是同一批，
所以第二问问到的位置只有荡才过得去。四跑（和数桥位同一组 32 个种子）：

```bash
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --walled
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --islands --walled
cargo run --release -p bot --bin bot-match -- --vs baseline --rope --seeds 32 --walled
cargo run --release -p bot --bin bot-match -- --vs baseline --rope --seeds 32 --islands --walled
```

| 图 | 对手 | 回合开始的决策 | 站着 | 动一步 | 只有绳索 | **只有荡** | 都打不到 | 第一步就是绳索 | 其中荡 |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| 经典 | bot（不搜绳索） | 567 | 543 | 11 | **0** | **0** | 13 | 15 | 7 |
| 岛屿 | bot（不搜绳索） | 364 | 360 | 4 | **0** | **0** | 0 | 1 | 0 |
| 经典 | 基线 | 343 | 328 | 11 | **0** | **0** | 4 | 18 | 11 |
| 岛屿 | 基线 | 277 | 267 | 7 | **0** | **0** | 3 | 1 | 0 |

结论：**1,551 次决策里"只有荡才过得去"的位置是 0，"只有绳索才打得到"的也是 0。** 35 次甩绳
（18 次荡）全发生在站着本来就打得到的位置上 —— 和 2026-12-15 量的一样，绳索在随机地图上只有
"换个地方打得更多"这一种用处，会荡也没有多救回来一个位置。`nothing` 的那 20 次（13 + 0 + 4 + 3）
甩了绳、荡了都还是打不到。四跑的局和数桥位那一跑**逐局相同**（分类不改着法，`swings` 默认开着）。
之前说 `reach` "只探不荡的绳"是记错了：它的绳索那一遍一直是开着绳索的 `decide`，荡的牌早就在
里面；这一刀只是把它拆成两问，分开记账。对手是人时没有数；~~默认网格（`--fine`）上没有量这一项~~
（2026-12-18 量了：四跑 1,381 次决策里 `swing-only` 和 `rope-only` 还是都是 0，见下面「铺一根钢梁之后
打得更多的位置有多常见」末尾的默认网格那一表）。
手搭的水沟（`a_position_only_a_swing_and_release_reaches_is_counted_apart_from_rope_only`）和
深坑（`OnlyByRope`）各验一类。变异（2026-12-17，M10 / M19 / M20）：荡的牌一张都不搜、`reach` 的第三问
等于第二问、`hits` 不把 `swings` 传下去 → 三条都红在 `the gap is crossed only by letting go of the rope`
（`Nothing` 对 `OnlyBySwing`）。

**钟摆：按住方向键的牌加回来**（2026-12-17；闸 `holding_the_key_pumps_the_swing_onto_a_bank_no_straight_rope_reaches`）。
"只有荡才过得去"在随机地图上是 0，可手搭得出那种地形吗？钩点在落地上方（钟摆）时，虫子被拉到
半路一按方向键，绳长就定在那一刻，它从静止荡过钩点正下方再松手 —— 这是不荡的绳和"拉着拉着
松手"都到不了的路线。手搭的场景（`pendulum_scene`）：A 在左岸，石板在头顶，石板右边一堵墙
（x ∈ [660, 679]），墙那边一根柱子（x ∈ [700, 724]，顶 y = 332），柱子右边是 B 的屋子（顶篷
x ∈ [725, 900]、y ∈ [290, 310]，台子顶 y = 357，B 在 x = 880）。**按住右 → 荡 40 个 tick → 第
88 个 tick 松手**：虫子带着沿弧的速度飞过墙，落在柱子顶上（脚底 (705, 331)，离松手处 37 行，
摔 10 点血）；从柱子往右平打，满力的炮沉到 B 身上（B 掉 100 血）。直的绳和四张拉着拉着松手的
牌都落在墙左边的顶篷顶上（y = 379）；走和跳也翻不过那堵墙。

B 的屋门口朝着左上方的来炮开着一条缝（雨檐底边 325 到柱子顶 332）。bot 的炮都从左岸往右上
抛，飞到柱子附近时下降得比虫子的飞行轨迹平得多，还在缝的上方 —— 所以柱子上头挂了一道三级
的**雨檐**（x ∈ [700, 724]，底边 311 / 316 / 325，每一级贴着虫子飞过那一列时头顶的轨迹）：
炮撞在雨檐上，虫子自己荡得陡，从雨檐底下钻过去落在柱子上，之后平打的炮也从雨檐底下走。
早先没有雨檐的版本漏一张（集束炮 896 / 满力，子炸弹钻进屋里伤 1 点），雨檐加上之后关着绳索
408 张细网格的牌**一张都打不着 B**（打一局 B 0 血不掉），`reach` 把起点归 `swing-only`。
2026-12-18 把场景一块一块拿掉试过（临时的场景变异，脚本不进仓库）：**现在这条闸靠的不是雨檐** ——
拿掉任意一级、任意两级、三级全拿掉，闸都全绿（关着绳索那一局 B 还是 0 血，`reach` 还是
`swing-only`，直的绳还是落在顶篷顶上）；拿掉 B 头上的顶篷，"关着绳索 B 不掉血"那半句才红
（B 掉 100 血）。雨檐把门口从顶篷底到柱子顶那约 20 行收到六七行，留着是让虫子刚好过得去、
炮更难过，不是这条闸的前提。

判据：不荡的绳、四张拉着拉着松手的牌都落在顶篷顶上；关着绳索打一局 B 0 血不掉；开着绳索
打一局选中的荡恰好一次、就是"按住右 → 荡 40 → 第 88 个 tick 松手"这一张（`swing_cards` =
`[0, 0, 0, 0, 0, 0, 0, 1]`），这一回合 B 掉血，回合结束时虫子站在柱子顶上，回放一致；
`driver::reach` 是 `OnlyBySwing`。变异验过一处：把这张牌的松手 tick 改成 72，`reach` 那半先红
（`Nothing` 对 `OnlyBySwing`）；场景那一半见上面（雨檐不靠，顶篷才靠）。`SWINGS` 回到 8 张，`search_size` 的上限回到 9,817（粗网格）/
10,813（默认网格），`ROPE_TRAVEL_TICKS` 回到 88。

随机地图上把四张加回来之后重跑四跑（和数桥位同一组 32 个种子，粗网格）：

| 图 | 对手 | 甩了几次绳 | 其中荡 | 松手 12 | 20 | 28 | 36 | 按住左 32/72 | 按住右 32/72 | 按住左 40/88 | 按住右 40/88 | 每回合推演数（删牌时） |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 经典 | bot（不搜绳索） | 15 | 7 | 4 | 1 | 2 | 0 | 0 | 0 | 0 | 0 | 1,206（1,188） |
| 岛屿 | bot（不搜绳索） | 1 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 1,109（1,091） |
| 经典 | 基线 | 18 | 11 | 6 | 2 | 3 | 0 | 0 | 0 | 0 | 0 | 920（896） |
| 岛屿 | 基线 | 1 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 859（833） |

结论：**四跑的着法和删牌时逐局相同**（胜者、回合数、绳索、荡、伤害都一样；`swing-only` 仍然
是 0），按住方向键的四张在随机地图上**一次都没有被选中** —— 随机地图没有"钩点在落地上方、
荡过去才落到别处"的地形。它们留着的代价是每回合多约 1.5% 的推演。手搭的钟摆里它们是唯一
过得去的牌，所以加回来；对手是人时没有数；~~默认网格上没有量这一项~~（2026-12-18：默认网格
四跑 11 次荡全是"拉着拉着松手"的前三张，按住方向键的四张还是 0 次，见「铺一根钢梁之后打得更多的
位置有多常见」末尾）。

在随机地图上量这一项（对手是同一个 bot，只是不搜绳索）：

```bash
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --islands
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --islands --position-weight 2
```

实测（release，每格 32 个种子、换边共 64 局，粗网格，2026-12-14）。"打出"是每一方自己
打出的伤害（开 / 关）：

| 图 | 胜 : 负 | 打出（开 / 关） | 自己淹死（开 / 关） | 一共甩了几次绳 |
|---|---:|---:|---:|---:|
| 经典 | 33 : 31 | 20,423 / 19,986 | 0 / 0 | 10 |
| 岛屿 | 32 : 32 | 17,083 / 16,983 | 131 / 133 | 1 |
| 岛屿 + 位置价值 | 32 : 32 | 17,311 / 17,011 | 132 / 137 | 4 |

"动完之后主动结束回合"（`passes`）在随机地图上是 0：2026-12-15 用 `--rope --foe-rope on` 各跑了
16 个种子的经典图（12 次绳索）和岛屿图（0 次绳索），32 + 32 局里一次都没有。

**被墙封死的位置有多常见**（2026-12-15，`bot-match --walled`）。把每一局打完的日志再放一遍，
bot **每个回合开始**时站的地方按"靠什么才打得到人"分类（`driver::reach`，每个位置搜四遍：
站着打、先跳或走一步、先甩一根不荡的绳、再甩一根拉着拉着松手，哪一遍先找得到伤害就归哪一类）：
`standing` 站着就打得到、`move` 动一步才打得到、`rope-only` 只有绳索打得到、`swing-only` 不荡的
绳也到不了、只有荡 + 松手才打得到（2026-12-17 加的，见「荡 + 松手」里的「只有荡才过得去的位置有
多常见」）、`nothing` 怎么都打不到。只看伤害，而且**不看这个 bot 带没带绳索、会不会荡** ——
问的是地图，不是配置。`roped` 是第一步就甩了绳的决策次数。
对手是同一个 bot、只是不搜绳索（`--rope --foe-rope off`，两边都是 bot，所以每个回合开始都
算一次；决策数因此等于两边的回合数之和）。下面是 2026-12-15 的三跑（那时还没有 `swing-only`
这一类；它的数是 0，见「只有荡才过得去的位置有多常见」）：

```bash
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --walled
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --islands --walled
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --walled --fine
```

| 图 | 网格 | 回合开始的决策 | 站着 | 动一步 | 只有绳索 | 都打不到 | 第一步就是绳索 |
|---|---|---:|---:|---:|---:|---:|---:|
| 经典 | 粗 | 567 | 543 | 11 | **0** | 13 | 10 |
| 岛屿 | 粗 | 364 | 360 | 4 | **0** | 0 | 1 |
| 经典 | 默认（`--fine`） | 470 | 470 | 0 | **0** | 0 | 4 |

对手是基线（`--vs baseline`，只有 bot 那一侧算；基线不挑位置、从来不动）。bot 带不带绳索
各数一遍，因为带着绳的 bot 打法不一样、地形炸出来的样子也不一样：

```bash
cargo run --release -p bot --bin bot-match -- --vs baseline --seeds 32 --walled [--rope] [--islands]
```

| 图 | bot 带绳索 | 回合开始的决策 | 站着 | 动一步 | 只有绳索 | 都打不到 | 第一步就是绳索 |
|---|---|---:|---:|---:|---:|---:|---:|
| 经典 | 是 | 342 | 329 | 11 | **0** | 2 | 9 |
| 经典 | 否 | 349 | 335 | 11 | **0** | 3 | 0 |
| 岛屿 | 是 | 277 | 267 | 7 | **0** | 3 | 1 |
| 岛屿 | 否 | 279 | 267 | 8 | **0** | 4 | 0 |

结论：**七跑一共 2,648 次决策，一次都没有"只有绳索才打得到"的位置。** 甩了绳的那些次
（经典粗网格 10、岛屿 1、经典默认网格 4、对基线 9 + 1）都发生在站着本来就打得到的位置上 ——
绳索在那里是"换个地方打得更多"（0xa17e0003 的开局：站着 57，甩一根绳 200），不是"够不着"。
粗网格上"动一步 / 都打不到"的那些次，在默认网格上一跑是 0（470 次全是站着打得到）：
那是粗网格漏掉的炮，不是地图封死。按这个量法，绳索在随机地图上**没有"解困"的价值**，
开关默认关着不用改；它只在手搭的深坑、水中小岛里有用（闸验的就是那两个场景）。
对手是人时没有数（没有人的局可打）。

"站着不动、没有炮值得开的时候也结束回合"（去掉 `decide` 里"只管动过之后"那个条件，变异
脚本里的 M9）对基线的胜负量过了（同一天，release，同一组 32 个种子）：四跑的胜场、打出的伤害、
自己淹死的只数、先动了几步、甩了几次绳**和上面四跑逐项相同**（64 : 0，25,600 对 1,118 / 1,201 /
1,230 / 1,230），多出来的 `passes` 正好是"怎么都打不到"的那几次（2 / 3 / 3 / 4）：它只改变
那几次决策，把一炮 0 分的白打换成了结束回合。对手是会搜索的 bot 时没有量（两边同一个
二进制，量不出单边的差别）。**2026-12-18 按这个结果改了**（用户的决定）：`decide` 里"只管
动过之后"那个条件去掉了，改完重量的数见上面「甩了绳就不开火」后面那一段。

前两组各有一组两边都关着的对照：经典 32 : 32、20,299 对 20,299，岛屿 32 : 32、17,083 对
17,083。和对照逐局比，"谁赢、打了几个回合"都一样的经典 58 / 64 局、岛屿 63 / 64 局
（第三组没有配对照）。每一局的回放都和那一局的终局哈希一致。一次决策平均多 3–6% 的推演
（经典 1,064 → 1,123，岛屿 1,020 → 1,053）。

**铺一根钢梁之后打得更多的位置有多常见**（2026-12-17，`bot-match --bridged`，蕴含 `--walled`；
说明见「钢梁」）。同样把每一局打完的日志再放一遍，对每个回合开始多问一句。`now` = 现在最好能打
多少（站着打、或者先跳 / 走一步再打，不开绳索 —— 和上面 `move` 那一类同一套搜索）；然后在
一份拷贝上试铺**一根横放的钢梁**（虫子周围 9 个方向 × 5 个距离，`step::girder_target` 说铺得下
的落点各试一次，同一个落点只试一遍；用 `step::lay_girder` 铺，不算回合、不记根数），铺完再搜
一遍"先动一步再打"，最好的是 `after`。`after > now` 记一次"铺完更狠"，其中 `now == 0` 的算
"原本打不到"、`after ≥ 2 × now` 的算"翻倍以上"。只试横放、只试虫子够得到的那一圈、**不算对手
在钢梁那一回合的回击** —— 铺钢梁要用掉一个回合，所以这个量法是偏松的：它只说"下一炮能打多狠"，
没说"值不值一个回合"。每个位置多搜二十几遍，一跑比 `--walled` 长一个数量级（经典图 bot 对 bot
一局约一分钟）：

```bash
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --bridged
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --islands --bridged
cargo run --release -p bot --bin bot-match -- --vs baseline --rope --seeds 32 --bridged
cargo run --release -p bot --bin bot-match -- --vs baseline --rope --seeds 32 --islands --bridged
```

| 图 | 对手 | 回合开始的决策 | 铺得下钢梁 | 铺完更狠 | 其中原本打不到 | 其中翻倍以上 |
|---|---|---:|---:|---:|---:|---:|
| 经典 | bot（不搜绳索） | 567 | 567 | 44 | 0 | 11 |
| 岛屿 | bot（不搜绳索） | 364 | 364 | 12 | 0 | 10 |
| 经典 | 基线 | 343 | 343 | 36 | 1 | 18 |
| 岛屿 | 基线 | 277 | 277 | 8 | 0 | 3 |

结论：**四跑一共 1,551 次决策，"铺完更狠"100 次（6.4%）**：经典图多（bot 对 bot 7.8%、对基线
10.5%），岛屿图少（3.3%、2.9%）。每个位置都铺得下一根钢梁（`girder laid` 和决策数相同 ——
虫子头顶或身旁总有地方放一块 31 × 5 的板）。但"原本打不到、铺完打得到"只有 1 次（1,551 里），
和绳索一样：随机地图上没有需要搭桥才够得着的地方。那 100 次分散在三分之一的局里（经典 64 局
里 33 局、每局 1–3 个位置），"翻倍以上"42 次 —— 多数是从"站着打得到一点"变成"站高一点打得
多一点"。按这个量法，钢梁在随机地图上**作为落脚处的价值是"偶尔打得更多"，不是"解困"**；而
bot 真要用它，得拿"这一回合铺、下一回合打"和"这一回合就打"比，还要把对手在中间那一炮算进来
—— 那是两回合的账，不是一条前奏（`grid()` 照旧跳过钢梁）。对手是人时没有数；竖放的钢梁、
钢梁当盾牌（挡对手的炮）没有量。

**同一件事换到默认配置那张网格上再量一遍**（`--fine`，2026-12-18；`--bridged` 蕴含 `--walled`，
所以"只有荡才过得去"和数桥位在同一跑里；同一组 32 个种子、每格 64 局，10,813 个候选一回合；
四格并行一共 25 分钟，最慢的一格经典图 bot 对 bot 约 23 秒一局）：

```bash
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --bridged --fine
cargo run --release -p bot --bin bot-match -- --rope --foe-rope off --seeds 32 --islands --bridged --fine
cargo run --release -p bot --bin bot-match -- --vs baseline --rope --seeds 32 --bridged --fine
cargo run --release -p bot --bin bot-match -- --vs baseline --rope --seeds 32 --islands --bridged --fine
```

| 图 | 对手 | 回合开始的决策 | 站着 | 动一步 | 只有绳索 | 只有荡 | 都打不到 | 第一步就是绳索 | 其中荡 | 铺得下钢梁 | 铺完更狠 | 其中原本打不到 | 其中翻倍以上 |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 经典 | bot（不搜绳索） | 468 | 468 | 0 | **0** | **0** | 0 | 7 | 4 | 468 | 26 | 0 | 11 |
| 岛屿 | bot（不搜绳索） | 324 | 324 | 0 | **0** | **0** | 0 | 0 | 0 | 324 | 0 | 0 | 0 |
| 经典 | 基线 | 327 | 325 | 2 | **0** | **0** | 0 | 12 | 7 | 327 | 17 | 0 | 8 |
| 岛屿 | 基线 | 262 | 260 | 1 | **0** | **0** | 1 | 0 | 0 | 262 | 2 | 0 | 1 |

结论：**四跑一共 1,381 次决策，"只有荡才过得去"和"只有绳索才打得到"都还是 0** —— 和粗网格
一样（上面两张表）。19 次甩绳（7 + 12）里 11 次荡，用的全是"拉着拉着松手"的前三张（3 / 1 / 0
和 4 / 2 / 1），按住方向键的四张一张都没有被选中，也和粗网格一样。"铺完更狠"在默认网格上
**更少**：45 次（3.3%）对粗网格的 100 次（6.4%），"翻倍以上"20 次对 42 次，"原本打不到"0 次对
1 次；岛屿图 bot 对 bot 324 次里一次都没有。细网格上站着就找得到的炮更多（粗网格上"动一步 /
都打不到"的 53 次在默认网格上是 4 次），钢梁能多换来的那一炮也就更小 —— 和绳索"细网格上被选
的次数更少"是同一个方向。按这个量法，**"bot 该不该学着铺钢梁"在默认网格上比粗网格上更不急**。
四跑的回放都和终局哈希一致（`replay … 0 diverged`）。跳过的：还是只试横放、只试虫子周围那一圈、
不算对手在钢梁那一回合的回击；对手是人时没有数。

换到默认配置那张网格上再量一遍（`--fine`；多量一组"绳索 + 应着"，两边都算回击、只差搜不搜
绳索；每格 128 个种子、换边共 256 局，2026-12-14）：

```bash
cargo run --release -p bot --bin bot-match -- --fine --rope --foe-rope off --seeds 128
cargo run --release -p bot --bin bot-match -- --fine --rope --foe-rope off --seeds 128 --islands
cargo run --release -p bot --bin bot-match -- --fine --rope --foe-rope off --reply --seeds 128
cargo run --release -p bot --bin bot-match -- --fine --rope --foe-rope off --reply --seeds 128 --islands
```

| 组 | 图 | 胜 : 负 | 打出（开 / 关） | 自己淹死（开 / 关） | 甩了几次绳 | 和对照是同一局 |
|---|---|---:|---:|---:|---:|---:|
| 绳索 | 经典 | 130 : 126 | 77,729 / 77,285 | 0 / 0 | 13 | 247 / 256 |
| 绳索 | 岛屿 | 128 : 128 | 61,195 / 61,195 | 453 / 454 | 1 | 255 / 256 |
| 绳索 + 应着 | 经典 | 126 : 130 | 73,409 / 74,113 | 0 / 0 | 33 | 237 / 256 |
| 绳索 + 应着 | 岛屿 | 128 : 128 | 55,845 / 55,645 | 436 / 440 | 4 | 254 / 256 |

四组各有一组两边配置相同的对照（都是 128 : 128，打出的伤害两边相同）；"和对照是同一局"数的是
"谁赢、打了几个回合"都一样的局。1,024 局加 1,024 局对照，回放全部一致。每回合的推演数
（两边合计）只多 1.5–3%（经典 2,222 → 2,282，岛屿 2,014 → 2,054；开着应着 3,459 → 3,544、
2,537 → 2,575）。这一跑的搜索规模是 2,965（绳索）和 21,973（绳索 + 应着）。

结论：**两张网格上都在噪声里。** 粗网格 192 局里一共甩了 15 次绳，默认网格 1,024 局里 51 次；
只开绳索时按每局算，细网格上被选的次数只有粗网格的四分之一到三分之一（一种解释：细网格上
站着打本来就找得到更多好炮）；胜场
偏离对半最多的是 130 : 126 和 126 : 130，开着一方打出的伤害和对照相差不到 1%
（+155、0、−451、−15），大多数局和对照是同一局。有一个现象：开着应着时经典图上绳索被选的
次数从 13 涨到 33 —— 一种解释是站着打要被对手的回击扣分，甩绳换到一个有遮挡的落点就显得
划算；这一条没有逐局核对，而且量出来也没有赚（126 : 130）。随机地图上"被墙封死"的位置
数过了（上面「被墙封死的位置有多常见」）：2,648 次决策里 0 次是"只有绳索才打得到"，
绳索被选的那几次都是为了打得更多，那点差别被样本误差盖住了。
绳索在手搭的"深坑""水中小岛"里才有用。所以默认关着；联机那一侧的开关是 `bot-seat --rope`、
`roomd -bot-rope`、`matchd -bot-rope`（开发脚本 `BOT_ROPE=1`，见下面「bot-seat」），闸表第 42 条
是一局真的甩了绳的联机对战（地图是挑过的）。[详细数据](BOT-POSITION.md#绳索前奏复测)

应着改成默认开之后又量了一遍（2026-12-18；这次不加 `--reply`，两边都按今天的默认配置算回击，
只差搜不搜绳索；每组 32 个种子、换边共 64 局。另加一组"两边都搜绳索，只差对手算不算应着"）：

```bash
cargo run --release -p bot --bin bot-match -- --fine --rope --foe-rope off --seeds 32
cargo run --release -p bot --bin bot-match -- --fine --rope --foe-rope off --seeds 32 --islands
cargo run --release -p bot --bin bot-match -- --fine --rope --foe-reply off --seeds 32
```

| 图 | 对手 | 胜 : 负 | 打出（受测 / 对手） | 甩了几次绳 | 两席都赢的图 | 一席赢一席输的图 |
|---|---|---:|---:|---:|---:|---:|
| 经典 | 不搜绳索 | 33 : 31 | 18,439 / 17,853 | 17（17 / 64 局，13 次荡） | 1 / 32 | 31 |
| 岛屿 | 不搜绳索 | 32 : 32 | 14,000 / 13,905 | 1（1 / 64 局） | 0 / 32 | 32 |
| 经典 | 搜绳索、不算应着 | 34 : 30 | 19,507 / 18,107 | 25（两边合计，19 次荡） | 2 / 32 | 30 |

192 局回放全部一致。前两行对手不搜绳索，"甩了几次绳"全是受测一方的；第三行两边都搜，合计
分不开是谁甩的。三跑的荡（13 + 1 + 19 次）全是"拉着拉着松手"的前三张牌，按住方向键的四张
一次都没有被选中。

结论：**还是在噪声里，但多了两个说法。**（1）经典图上开绳索多打出 3.3% 的伤害（+586）；
上一次（12-14，每格 256 局）是少打 0.9%（−704）；两次合起来 320 局是 159 : 161、伤害 91,848 对
91,966（−0.1%）。岛屿图上 64 局只被选 1 次，两边各淹死 110 只。绳索在随机地图上没有可量的赚头。
（2）胜负那一列为什么看不出东西：32 张图里 31 张（岛屿 32 张全是）是"受测一方坐一个席位赢、
坐另一个席位输"，换边正好抵消，33 : 31 只反映那一张两席都赢的图 —— 要在胜负上看出几个
百分点，得靠伤害，或者多得多的图。开着绳索时再开应着多打 7.7%（+1,400，34 : 30），和粗网格上
应着单独量出来的方向一致，但只有 64 局。托管 bot 的绳索开关照旧默认关：这个量法不支持改。

待验证（这一刀跳过的）：

- **样本还是小。** 粗网格每格 64 局、默认网格每格 256 局，两张网格一共只甩了 66 次绳；
  2026-12-18 的三跑（192 局）又甩了 43 次（17 + 1 + 25，最后那个两边合计）。
  "在噪声里"是说没有看到差别，不是量出了"没有差别"；~~要量"深坑那种位置在随机地图上有多
  常见"，得另外数~~ ✅ 2026-12-15 数过了（`--walled`，见上面）：七跑 2,648 次决策里 0 次
  （bot 对 bot 的三跑 + 对基线的四跑）；对手是人时没有数。
  粗网格上"怎么都打不到"的位置（bot 对 bot 13 次、对基线 2–4 次）没有逐个看过是什么样子
  （默认网格上一跑是 0 次）。
  `reach` 本身只有一条测试盯着（三个手搭场景 + 一张随机图的开局各归一类），没有做变异验证。
- ~~三条闸没有做变异验证~~ ✅ 2026-12-15（上表最后一列）。两种写错试出来**没有闸抓得住**：
  落点不去重（只多花推演）、探路不计节点（少记最多 9 个节点）。"预算在绳索那一层用完时
  整遍作废"还是没有单独试。
- **2026-12-18 那三跑没有同配置的对照组**（12-14 每组都有一组两边相同的对照）；"一席赢
  一席输"是按同一跑里换边的结果分的，不是和对照比的。"两边都搜绳索"那一组的 25 次绳分不开是
  谁甩的（`bot-match` 的合计按两个席位算，不分配置）；岛屿图没有量应着那一组。
- **联机那一侧只看得见"选了绳索"，看不见"钩住了"。** 钩子钩没钩住是服务端的事件，`bot-seat`
  只收到哈希，所以第 42 条数的是 `ropes N of M decisions`；"钩住了、虫子被拉走、再打到人"
  只有手搭场景那三条闸在验。
- **第 42 条的地图是挑过的**（`-map-seed 0xa17e0003`）。换了搜索、武器表或评分之后这张图的
  开局可能不再甩绳，那时它红在 `never chose a rope` 上，要重新挑图，不是把非空性拿掉。
- qemu 下第 42 条的耗时还没量。远端 runner 上量到一次（2026-12-15，CI 第 18 轮）：一次决策最长
  **93 / 91 ms**、想完那一刻落后 41 / 41 tick，2,220 tick、终局哈希 `0x0e9eea86a185779b` ——
  和本机的 46 / 41 ms、17 tick、2,040 tick、`0xddf82fbfdc31f8a6` 不是同一局（bot 在确定性
  边界之外，慢机器上一次决策落在的 tick 不一样）。同一轮第 39 条 85 / 86 ms、第 41 条 140 / 129 ms。
  第 20 轮（`fa23dd4`，同一台 runner）：第 42 条 88 / 81 ms、思考后落后 41 / 35 tick，2,190 tick、
  `0xc2b0fa03f2262d59`；第 39 条 79 / 77 ms；第 41 条 132 / 118 ms。
- **只探 9 个方向、都是最大力度。** 钩子要落在一个特定点上才够得着的地方，这一版找不到。
- ~~没有"甩了绳之后不再开火"的着法~~（2026-12-15 有了，见上面「甩了绳就不开火」；它的闸
  变异验过两种写错，见上表；联机那一侧只验了"加上它之后第 42 条还是绿的"，**没见过
  `passes` ≥ 1 的联机对局**）。~~bot 还不会荡和松手~~ ✅ 2026-12-16 会了（见上面
  「荡 + 松手」），它跳过的验证在下面。
- **荡 + 松手（2026-12-16）跳过的：**
  - ~~新闸 `letting_go_of_the_rope_carries_the_worm_across_a_gap_it_cannot_jump_over` **没有做变异
    验证**：荡的牌不搜、松手那一帧不发、`arrive` 里"绳在松手之前就没了就作废"去掉，各会不会红，
    都没有试。~~ ✅ 2026-12-17（前两条红在 `swings == 1` 那一句；`arrive` 那条全绿，没有闸抓得住，
    见上表）。
  - ~~**按住方向键的那 4 张牌没有任何场景验过**：手搭的水沟里它们都荡进水里，随机地图上被选中
    的荡没有分开数是哪几张牌~~ ✅ 2026-12-17 分牌数过（512 局 33 次荡，四张一次都没被选中），
    **四张删了**（见上面「分牌数一数」）；`Prelude::Swing` 按住方向键的那几帧只剩单元测试盯着，
    没有任何场景会走到它们。
  - ~~`driver::reach`（`--walled` 的分类）**只探不荡的绳**：一个"只有荡 + 松手才过得去"的位置
    会被它算成"怎么都打不到"（水沟场景正是这种位置）。所以"随机地图上 0 次只有绳索才打得到"
    不覆盖"只有荡才过得去"的位置，那种位置有多常见没有数。~~ ✅ 2026-12-17 数过（见上面
    「只有荡才过得去的位置有多常见」）：这条记错了 —— `reach` 的绳索那一遍一直连荡的牌一起探，
    所以 2026-12-15 的 0 已经把它算在内；这一刀把它拆成两问（`BotConfig::swings`），四跑 1,551 次
    决策里 `rope-only` 和 `swing-only` 都是 0。~~跳过的：新加的两条测试没有做变异验证（只做过一次临时的：把荡强行开着，
    `without_the_swing_cards_the_bot_cannot_cross_the_gap` 红在 1 ≠ 0）~~ ✅ 2026-12-17 做了（三条变异都红在
    `Nothing` 对 `OnlyBySwing`；`search_size` 少算荡的牌原本全绿，加了 `search_size_pays_for_the_swing_cards`
    之后红）；
    ~~`--fine` 上没有量~~（2026-12-18：`--bridged --fine` 四跑 1,381 次决策里 `swing-only` 0 次）；
    闸表本机没有为它重跑（它不改着法）；`bot-seat` 没有 `--no-swings` 开关
    （`BotConfig::swings` 只在 `reach` 里关过）。
  - ~~默认网格（`--fine`）上没有量这一项（上限 6,889 只在 `bot-match` 的第一行核对过，没有打
    完整的一组局）~~（2026-12-18：默认网格上打了四组完整的局，`--bridged --fine`，第一行是
    10,813 个候选；荡了 11 次，全是"拉着拉着松手"的前三张）；`--rope --reply` 的组合也没有重跑。
  - ~~`bot-seat` 的 `ROPE_TRAVEL_TICKS` 从 80 变成 88：回合里搜绳索的那一段短了 8 个 tick~~
    2026-12-17 删掉按住方向键的四张之后回到 80（最晚一张牌第 36 个 tick 松手），那一段没有
    单独看过。
  - 分牌数一数（2026-12-17）跳过的：~~删牌之后闸表没有重跑~~（推送之后 GitHub Actions 第 32 轮
    42 条全过：第 42 条两席一次决策最长 41 / 35 ms、思考后落后 0 tick，2,196 tick，
    `ropes c0=2 c1=0`，回放到 `0xa1e2a88e3ae7498c`；第 39 条 35 / 29 ms、29 / 29 tick；第 41 条
    59 / 53 ms、53 / 53 tick）；对手是人时没有数；默认网格上没有分牌数。
- ~~**站着不动、没有炮值得开的时候照旧开火**，这条没有量过~~ ✅ 2026-12-15 量过对基线的
  胜负（见上面「被墙封死的位置有多常见」末尾）：逐项相同，只多出 2–4 次结束回合。
  ~~要不要改成也结束回合是用户的决定~~（2026-12-18 用户定了：改。对基线四跑 256 局逐局
  相同；bot 对 bot 经典图 34 : 30 不变、赢家 64 局全同，见上面「甩了绳就不开火」后面那一段）。
  还欠的：对手是人时没有量；默认网格上没有重跑。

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

第三种嵌法（2026-12-21）：`bot::seat::Thinker`（`crates/bot/src/seat.rs`）给**已经拿着一份 `State` 的宿主**用 ——
Unity 的热座，经 `sim-ffi` 的 `sim_bot_*`（见上面「Unity 场景里的壳」的「对手是 bot」）。它拿的也是 `&State`
（拷一份去推演），每个 tick 交回的也只有 `InputFrame`；它和 `driver::play` 每 tick 喂帧的那一段是同一段逻辑
（`seat::tests::two_thinkers_play_the_drivers_game` 钉着两者打出来的局逐字节相同）。

七局闸在 `scripts/roomd-gates.sh` 的第 17–19、39、41、42、45 条。它们和前 16 条不同的地方是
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
| bot 真的选过绳索（只有第 42 条） | 席位 0 自报 `ropes N of M decisions`，N ≥ 1 | 开关没传到时两个从没搜过绳的 bot 照样全过上面四条；随机地图上绳索很少被选中，所以这一局的地图是挑过的 |
| bot 真的主动结束过回合（只有第 46 条，`-map-seed 0xa17e0024`） | 两个席位自报的 `passes N of M decisions` 合计 ≥ 1；这一局的哈希 ≠ 第 41 条那一局 | 随机地图上 bot 很少站到"没有炮值得开"的位置，第 39 / 41 / 42 / 45 条那几局都是 0 —— 图是 `bot-match --foe-preludes on` 数出来的 |
| 绳索 + 应着一起开时真的甩过绳（只有第 47 条，`-map-seed 0xa17e0002`） | 席位 0 自报 `ropes ≥ 1`，两边 `replies ≥ 1`；哈希 ≠ 第 42 条那一局 | 第 42 条为了走到绳索那条路关了应着，这个组合此前联机里没有闸 |
| bot 真的抖过（只有第 45 条） | 每个 bot 自报 `shaken N of M decisions`，N ≥ 1；这一局的哈希 ≠ 第 41 条那一局（旗子只差一个 `-bot-noise 16`） | 开关没传到时两个手稳的 bot 照样全过上面四条 |

第 39 条（`bot-move`）由 `roomd -bot-preludes` 拉起两个 bot 打完一局：先跳 / 先走的那些帧
也要提前 `LEAD_TICKS` 盖戳，走路的"松开"盖在更远的 tick 上，落稳之后才想开火。
实测（release，本机）：**2,557 tick、11 个回合、约 5 秒**；每个 bot 7–8 次决策，
其中 **2 次先动**；一次决策最长 **41–43 ms**（不开前奏是 ≤12 ms），想完那一刻
落后服务端 17 tick —— 提前量是 60 tick。连打 12 局：**每一局**都是
`rejects=0`、有人赢，2,539–2,563 tick，每个 bot 都先动过 2 次 —— 所以"至少
动过一次"那条非空性判据不是碰巧绿的。位置价值默认关掉（λ = 0）之后又连打了
12 局：还是每一局每个 bot 2 次 —— 默认配置下得分只有伤害差，而一个前奏要赢，得分
必须**严格**更高，所以这几次先动不是为了站位，是换一个落点才打得到 / 打得更狠。
**2026-12-18 起托管 bot 默认先动一步再开火**（用户定，HANDOFF §8 第 2 条 (c)）：`roomd
-bot-preludes` 和 `matchd -bot-preludes` 的默认值是开，适用于开局补位和掉线接管；关掉是
`-bot-preludes=false`（开发脚本 `BOT_PRELUDES=0`）。`bot-seat` 自己的 `--preludes` 还是默认关
（它单独跑的时候想的时间从提前量里扣，见它的 `USAGE`；托管 bot 的默认值由 `roomd` 定）。
只开前奏时一次决策最长约 48 ms、想完落后 23 tick（GitHub 的 Linux runner 上第 39 条，
2026-12-14）；前奏 + 应着是 66–83 ms、29–35 tick。

第 41 条（`bot-reply`）是同一局再加 `--reply`：动之前替对手搜一遍回击（「对手的应着」）。
实测（release，本机，480 Hz，2026-12-14）：1,747 tick、6 个回合，一次决策最长 **83 ms**（只开前奏是 47 ms），
想完那一刻落后服务端 41 tick（提前量是 60 tick），`rejects=0`，录像在另一个进程里放回
同一个哈希；两个 bot 各搜过 5 次、1 次回击，其中回击大于 0 的各 1 次。

**2026-12-18 起托管 bot 默认开着应着**（用户定，HANDOFF §8 第 2 条 (c)；同一天稍后前奏也
改成默认开，见上一段）：补位和接管的 bot 动之前也替对手搜一遍回击 —— 粗网格上量过是正的
（`bot-match --reply --foe-reply off`，两边都开着前奏：560 : 464），代价是一次决策从 988 次
推演涨到平均约 2,200 次、最长约 83 ms。关掉是 `roomd -bot-reply=false`、`matchd -bot-reply=false`、
开发脚本的 `BOT_REPLY=0`；`bot-seat` 自己的 `--reply` 还是默认关（由 `roomd` 递下来），
库里的 `BotConfig::reply` 同一天也改成了默认开（见「对手的应着」）。
`--nodes` 要么不给、要么盖得住 1,960（这张网格开着应着的搜索上限）—— 预算在前奏那一层
就用完的话，应着一次都不会搜（第 28 条的 900 就是这种情况）。闸表里：第 28 条两个开关都
不给，验的是**默认值都传到了补位的 bot**（welcome 那一行要是 `preludes=true reply=true`；改默认
之前它红在 "did not get the default preludes and reply" 上）；第 29 条两个都显式关掉，验的是
**关掉也传到了接手的 bot**（`preludes=false reply=false`；把撮合器递"关"的那一句去掉，它红）；
第 39 条的两个 bot 是 `roomd` 什么开关都没给拉起来的，"每个 bot 至少动过一次"同时验的是默认值
真的到了子进程（2026-12-18 本机一局：1,711 tick、先动 4 + 1 次、一次决策最长 69 / 67 ms、
想完落后 29 tick）；第 42 条**显式关掉**应着 —— 开着它时先手在那张挑过的图上
不再甩绳（绳索把虫子拉到一个没遮挡的地方，算上对手的回击之后赢不了站着打，这是对的行为），
而且一次决策最长 116 ms、想完落后 53 tick（提前量是 60 tick；只开绳索是 68 ms、29 tick）。
两个默认值都是 2026-12-18 用户定的（先应着、后前奏）；库里的 `BotConfig::reply` 和默认
预算（11,488）同一天也改成了开（`bot-match` 不带开关时跟着它，`--reply off` 关掉）。
绳索 + 应着这个组合联机里没有闸（离线在默认网格上量过：126 : 130、128 : 128，在噪声里）。
`bot-seat --rope`（2026-12-14，默认关）让前奏里多一种"先甩一根绳"（「绳索（默认关）」）。
它要和 `--preludes` 一起给，而且**只在回合里还剩 210 个 tick 以上的那些决策里搜**（以前是
202）：被拉过去最多要 80 tick（`rope_len = 320` ÷ `rope_speed = 4`），荡 + 松手的牌最晚到第 36 个
tick 才松手（`bot::swing_release_latest`；2026-12-16 起和拉动时长取大的那个 —— 按住方向键的四张
还在的时候它到过 88），开火那一步还要自己的
提前量，装不下的时候干脆不搜。开关是 `roomd -bot-rope`、`matchd -bot-rope`、开发脚本的 `BOT_ROPE=1`
（2026-12-15），和前奏的开关一起给。收场那一行的 `ropes N` 把荡 + 松手也算在内
（`driver::Outcome::ropes`；`swings` 只有 `bot-match` 打印）。
收场还多一行 `bot      passes N of M decisions`（2026-12-15）：动完之后没有炮值得开、发的是
`EndTurn` 的决策次数（「绳索（默认关）」里的"甩了绳就不开火"）。它是"要量的数"，没有闸要求
它大于 0 —— 随机地图上它是 0。

第 42 条（`bot-rope`）是两个 `--preludes --rope` 的 bot 打完一局，而且这一局里**真的甩了绳**。
地图是挑过的（`-map-seed 0xa17e0003`）：随机地图上绳索很少被选中 —— 同一个 bot 在经典图前
64 张的开局上，第一步就是绳索的只有 3 张（第 2、3、47 张）；这一张上先手的 bot 朝上甩一根绳
再打是 200 分（满伤害），站着打不到这个数。实测（release，本机，480 Hz，2026-12-15）：连打
12 局，**每一局**席位 0 都是 2 次绳索（8 次决策里）、席位 1 是 0 次，2,040–2,070 tick、8 个回合、
约 4 秒，一次决策最长 **46 / 41 ms**，想完那一刻落后服务端 17 tick，`rejects=0`，录像在另一个
进程里放回同一个哈希。它数的是"选了绳索的决策"，不是"钩住了"（钩子是服务端的事件，客户端只
收到哈希）。变异验过两种写错：去掉 `-bot-rope`，红在两席的 `rope=true` 和 `never chose a rope`；
`roomd` 收了开关但没把 `--rope` 递给子进程，红在同样三行。
房间和撮合都支持 `-bot-nodes N`，开发脚本用 `BOT_NODES=N`。它限制一次决策实际
推演的候选数。省略或设为 0 时搜索完整网格。超过站着开火的网格预算后，搜索才
会考虑先走或跳。若剩余瞄准时间容不下两次发送的提前量，bot 会跳过前奏搜索。
思考完会用最新确认 tick 再判断，并计入走路的松开帧。
闸表将两席的最大决策耗时和锁步落后量写入日志。本机 480 Hz 的托管样本中，
最大决策耗时为 40–41 ms。两次测试思考结束后的最大落后量分别为 77 和 17 tick，
两局都顺利打完。

**手抖是难度旋钮**（2026-12-21）：`roomd -bot-noise N`、`battled -bot-noise N`、`matchd -bot-noise N`
（只管它自己拉起的房间；`-battle` 那条路上的 bot 用 battled 自己的 `-bot-noise`）、开发脚本的
`BOT_NOISE=N`，`bot-seat --noise N`；默认都是 0 = 指哪打哪。出炮那一步的角度和力度各被挪一个
±N 的随机量（角度一圈 1024 步；力度按同一个旋钮放大 64 倍，范围 0..65535）。它只动**已经挑好的
那一炮** —— 武器、前奏、要不要开火都不变；噪声是**局面的函数**（种子取自 `State.rng` 的副本、不推进
它），所以同一个局面永远抖出同一炮，哈希不受影响，录像照旧放得回。离线量过它值多少
（`bot-match --seeds 64 --foe-noise N [--islands]`，默认网格和默认开关；被测的 bot 手稳、对手抖，
每一格 128 局 —— 64 张图两边各一次）：

| 对手抖 N | 经典图：手稳的胜场 | 打出的伤害（稳 : 抖） | 岛屿图：手稳的胜场 | 伤害（稳 : 抖） | 淹死（稳 : 抖） |
|---|---|---|---|---|---|
| 0 | 64 : 64 | 38,459 : 38,459 | 64 : 64 | 29,038 : 29,038 | 221 : 221 |
| 8 | 116 : 12（91%） | 49,446 : 22,927 | 116 : 12（91%） | 48,039 : 14,439 | 91 : 353 |
| 16 | 125 : 3（98%） | 50,816 : 16,258 | 123 : 5（96%） | 49,942 : 11,034 | 59 : 368 |
| 32 | 128 : 0 | 51,200 : 10,702 | 124 : 4（97%） | 50,090 : 9,070 | 51 : 367 |
| 64 | 128 : 0 | 51,200 : 5,977 | 128 : 0 | 51,200 : 5,164 | 25 : 366 |
| 128 | 128 : 0 | 51,200 : 4,177 | 128 : 0 | 51,200 : 1,957 | 8 : 374 |

手抖的 bot 打出的伤害只剩手稳的 46% / 32% / 21% / 12% / 8%，岛屿图上淹死的是 3–4 倍
（抖一炮就可能把自己掀进水里）；抖 8 是"能赢一两局"的难度，抖 16 以上基本没有还手之力。
**默认值没有改**（还是 0）：给谁抖、抖多少是产品决定。`bot-match` 的 `--noise N` 是被测的 bot 抖、
`--foe-noise N` 是对手抖，两边搜的是同一张网格 —— 量的是"一只稳的手值多少"。
第 45 条（`bot-noise`）是两个 `--preludes --reply --noise 16` 的 bot 打完一局：welcome 那一行写着
`noise=16`，每个席位 `shaken N of M decisions` 里 N ≥ 1，这一局的哈希不等于第 41 条那一局
（旗子只差一个 `-bot-noise 16`），录像在另一个进程里放回同一个哈希。实测（release，本机，480 Hz，2026-12-21）：
8,057 tick、席位 1 赢、两席各抖了 14 / 17 炮，`rejects=0`，哈希 `0x5dc52e37cf1acf3a`（第 41 条那一局是 1,693 tick、
`0x958da6f97e8b943a`）—— 抖了之后打不死人，一局长了近 5 倍。对着改动之前的 `bot-seat` 二进制跑同一张表，这一条
红在两席的 "never shook a shot" 上，其余 44 条全绿。

第 46 条（`bot-pass`）和第 47 条（`bot-rope-reply`，2026-12-22）也是挑过的图：`-map-seed 0xa17e0024` 上两个默认
bot 有人主动结束回合（`passes 1`），`-map-seed 0xa17e0002` 上绳索 + 应着都开着还甩了绳（`ropes c0=1`）。
搜索 / 武器表 / 评分一变，这三张图可能不再触发 —— 那时用 `scripts/pick-map.sh rope|rope-reply|pass` 重挑
（跑 64 张图、列出两局都触发的那些和回合数），不要把非空性拿掉。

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

**手机连这一套**（2026-12-24）：默认两个服务只听 127.0.0.1，手机上的包连不上。`LISTEN=0.0.0.0 ./scripts/dev-match.sh`
让它们听所有网卡，脚本打一行 `dev-match: phone  gate http://<这台机器的地址>:7900 match …:7950 api …:7960`，
手机（同一个 Wi-Fi）在游戏里填那个地址（上面「Unity 场景里的壳 → 换一台机器连」）。matchd 问票据仍走 127.0.0.1
（和 gated 在同一台机器上）。**房间也一样**：真正打局的那条 TCP 连接是 roomd，默认听 127.0.0.1、派给客户端的也是它 —— 光有
matchd 连得上，手机到了"排到了"还是进不了房间。所以 `LISTEN` 同时是 matchd 的 `-room-listen`，派出去的主机名是
`-room-advertise`（脚本默认填和 phone 那一行同一个地址；有 VPN / 虚拟网卡时 `ROOM_ADVERTISE=<手机连得上的那个>`），
端口还是 roomd 真听的那个（`TestMatchdHandsOutTheAdvertisedRoomHost`：roomd 听 0.0.0.0、派 localhost，这一局照派单打得完）。
roomd 给同机 bot 的地址换成 127.0.0.1（听 0.0.0.0 时 `ln.Addr()` 是 `[::]`，Windows 上拨不通，`TestBotsGetAnAddressTheyCanDial`）；Windows 第一次会问要不要放过防火墙，选专用网络允许。代价说清楚：dev 登录是报什么名字就是谁，
听所有网卡等于这个网络里谁都能登录 —— 只在信得过的 Wi-Fi 下这么起。机器有多个网卡（VPN、虚拟网卡）时脚本把其余的地址也列出来。
`DEV_MATCH_PLAN=1` 只打印它要起的命令就退出（`TestDevMatchScriptBindsWhereListenSays` 核对听在哪）。

**连账号服务一起起**（同日）：`API=1 ./scripts/dev-match.sh` 多起一个 apid（:7960，商城 / 个人页 / 结算都要它）。apid 要
PostgreSQL —— 先 `scripts/pg-local.sh up`，它打印的 `PG_TEST_URL` 就是脚本默认连的库（`API_DB` 可换）。登录的账号也进同一个库
（钱包那一行引用 player，不能一个在内存一个在 PG）；matchd 带 `-api` 和录像目录（默认 `target/dev-match/records`，结算从录像放，
`RECORD_DIR` 可换）。手机上就是 `LISTEN=0.0.0.0 API=1 ./scripts/dev-match.sh`，phone 那一行的 `api …:7960` 这时才有东西在听。
`TestDevMatchScriptCanStartApidWithPostgres` 核对这几项。

用 `RULES=content/rules-example.txt ./scripts/dev-match.sh` 给这一套撮合房间换规则，
直接启动撮合服务时用 `matchd -rules content/rules-example.txt`。撮合器启动时用
房间的 WASM 模拟器校验文件并保存副本，每个房间再通过 `Welcome` 把内容发给客户端。
修改源文件后，重启撮合器生效。

`RECORD_DIR=target/match-replays ./scripts/dev-match.sh` 为完成的撮合对局保留录像。
直接启动服务时用 `matchd -record-dir target/match-replays`（带 `-api` 时每一局都是容器版本 3，带着开局戴的装饰物，
见下面「换内容」）。录像按对局 ID 命名，
写完才以 `.wrpl` 出现在目录里，服务重启后也能用 `sim-dev --replay` 或
`roomcli -replay` 打开。撮合器会在开放排队前检查目录能否写入。

**录像按版本选模拟器**（2026-12-22；OVERVIEW §16.1 的版本归档）：一份 `.wrpl` 头部偏移 8 写着录它时那个
sim 的 `SIM_VERSION`。用新版物理跑旧版输入，播出来的不是当时那一局 —— sim 自己的闸（`ReplayHeader::validate`）
会拒绝，但那是**加载之后**的事。`roomcli -replay X.wrpl -archive DIR` 在加载**之前**按那个数挑 wasm：
`DIR/sim_ffi-v<N>.wasm` 有就用它；没有、而录像就是当前版本，退回 `-wasm` 那份；没有又是别的版本，
退出码 2、错误指向归档里缺的那个文件名，**不**拿当前那份去试。打局（不带 `-archive`）永远是 `-wasm`。
`scripts/sim-archive.sh [DIR]` 把**当时**编出来的 wasm 按 `SIM_VERSION` 存进 `DIR`（默认 `target/sim-archive`，
不进仓库；同一个版本已有一份就不覆盖）。**要在改 `SIM_VERSION` 之前跑** —— 升版之后再跑存进去的是新版。
今天归档里只有 v3，所以本机验过的只是"挑文件"这一步（三条路都走过：归档有 → 用归档；空目录 → 退回；
头部写 9 → 拒绝）；"旧 wasm 放旧录像"要等下一次升版本才有东西可验。逻辑在 `worms/simarchive.go`
（`PeekAbiVersion` / `ArchivePath` / `LoadForReplay`，四条测试）。

**Unity 那一侧**（同日）：`DllImport("sim_ffi")` 是编译期绑死的名字，运行时换不了，但 Windows 找 DLL 的目录可以换 ——
`SimNative` 的静态构造读环境变量 `BOOM_SQUAD_SIM_DIR`，设了就先 `SetDllDirectory` 指过去，之后 46 个 P/Invoke
都从那里加载。归档于是是"一个版本一个目录、文件名不变"：`<根>/v<N>/sim_ffi.dll`。`Replay.SelectArchive(根, 文件)`
按头部偏移 8 挑目录（纯托管、**不 P/Invoke**，因为这一步必须在 DLL 加载之前；没有那个目录而且是当前版本返回 null、
是别的版本抛）。挑目录必须在进程里**第一次碰 `SimNative` 之前**：冒烟 `-play-replay X -archive DIR` 在 `Main` 里做；
`BoomSquadRunner.replayArchive` 在 `Start()` 里做 —— 编辑器里 DLL 多半已经加载，所以**编辑器里只能放当前版本的录像**，
归档那一支是给打包后的程序用的。存 DLL：`./scripts/unity-plugin.ps1 -Archive`（按 `SIM_VERSION` 存进
`target/sim-archive-unity/v<N>/`，同样要在升版本之前跑）。

`sim-dev --replay` **没有归档可挑**：开发窗口直接 `use sim::*`，一个二进制只有一个版本的 sim。所以它把话说全：
录像头部的版本不是这一版时，一句 `the recording was made by sim 2 and this sim-dev was built with sim 3; … build the
sim-2 one (git checkout the commit before SIM_VERSION was bumped to 3) or play it with roomcli -replay -archive`（中文同义），
退出码 2 —— 不是光秃秃的 `AbiVersion (0x3 / 0x2)`。闸：`TestCSharpLoadsTheSimFromTheArchiveDir`（exe 旁边不放 DLL、
只放归档目录里：不设环境变量加载失败、设了打到收场并打 `client   simdir  <目录>`）；三条路用录好的那一局手工走过
（归档目录放 → `replay-archive …3` + `simdir` + 哈希 OK；头部写 9 → `WireException` 指向缺的 `v9`）。

**分工是 OVERVIEW §2 那条箭头定的**（`match → battle`，battle 从不回头问
match）：

| 谁 | 决定什么 |
|---|---|
| `matchd` | 谁和谁打、哪些席位是 bot（等不到人就填）、向 gated 要票、开房间（`exec roomd`，或者 `-battle` 让 battled 开） |
| 房间（`core.RoomSpec.AbandonAfter`） | 一个开局之后断开的席位**被放弃了**（宽限内没回来）；或者开局之前排到了席位的人一直没来（房间开了一个 `AbandonAfter` 还没准备好） |
| bot 从哪来（`roomd` / `battled -bot-seat` 本机 `exec`，或者 `battled -bot-queue` 推进队列、`hosts/botworker` 消费） | 用开局时拿到的 bot 票拉起 `bot-seat`（填房：开局就坐、说 `Ready`；托管：`--resume`，等一份快照；开局前没来的席位：`OnAbandoned` 的 `started=false`，同填房） |

撮合器在开局之后一句话都不说：bot 要用的票是开局契约的一部分（§6.4），
开局时一次性给齐，房间不需要回头要任何东西。bot 的账号是
`1<<62 | 房间号<<8 | 席位`，日志里的 `as account 4611686018427388417` 能反解成
"第 2 局、席位 1 的 bot"。

**排到了席位却不来的人**（2026-12-21）：`-abandon-after` 不再只管开局之后的断开。房间开起来
（`waitReady`）等满一个 `AbandonAfter`，还没准备好的席位（没说过 `Ready`，或者说了又掉线了）走
同一个 `OnAbandoned` 回调交出去，只是 `started=false`：接手的 bot 不带 `--resume`，坐下、说
`Ready`，局照常开。原来这样的人会让另外坐下的人陪他等满 `ReadyTimeout`（两分钟），然后这一局作废。
`-abandon-after 0` 的房间不变（没人来就一直等到 `ReadyTimeout`）。测试：`hosts/matchd/noshow_test.go`
（先红后绿）、`hosts/matchd/abandon_test.go`（开局后断开 → `--resume` 接手，同一条回调的另一头）、
`hosts/battled/noshow_test.go`（battled 开的房间里的同一条）。连进来、拿了 `Welcome` 却一直不说 `Ready` 的
也算：交出席位之前先把那条还挂着的连接收掉，不然接手的 bot 撞 `SeatTaken`（`hosts/matchd/stuck_test.go`；
roomcli `-never-ready` 就是这样一个卡住的客户端）。

**按等级分凑人**（2026-12-21 起）：排队先后不再是全部。`matchd` 在有人排队时拿他的会话问 apid
`GET /v1/profile`（`-api` 原来只管结算，现在也是等级分的来源；没给 `-api`、`-dev` 模式下谁的等级分都不知道，
还是先来后到）。排在最前面的那个人当锚：他等的时间决定他愿意和差多少分的人一局 —— 窗口从 200 分起、每秒宽 100；
合得来的人按分数差从小到大挑。凑不满、锚也没等够 `-fill-after`：谁也不动；等够了就锚 + 合得来的人，其余席位给 bot
（差得远的那位留在队里等他的同伴，而不是被拉进来凑数）。等级分问不到（apid 不答）不是不能玩：记一行日志、按不知道处理，
和谁都合得来。日志 `queue    account N waiting (mmr M)`。两个数是 `matchd -mmr-window 200 -mmr-widen 100`；
`-mmr-window -1` 把按等级分配对整个关掉（不问 apid，先来后到）。几个 matchd 共用一条 Redis 队（下面「撮合队列放进 Redis」）
时是同一个策略：先看一眼整条队、在 Go 里挑人，再让 Lua 按账号把这几个恰好拿走。测试：`hosts/matchd/mmr_test.go`
（先红后绿：分数相近的先配、窗口变宽、bot 填只带合得来的、按差排序、未知等级分照旧、问不到照样排队、`ratingFrom`
带会话问 apid、共享队也按分数配、端到端三个 roomcli）；变异 `target/hv/mut-mmr.py` 八条全红。**占位值**：200 / 100
没按真人数过；只看锚和别人的差，不看被挑中的人彼此的差；等级分只在排队时问一次。

**每局换一张图**（2026-12-21 起）：`matchd -map-seed random` —— 每开一局现抽一个地图种子：最高字节是图的种类
（从 `-map-kinds` 里等概率挑，默认 `0,1` = 经典 + 岛屿；`-map-kinds 1` 就只开岛屿），低 56 位随机。种子经开局契约
（roomd 的 `-map-seed` / battle 的 `map_seed`）到房间、进 Welcome，每个客户端和录像都从它长出同一张图，所以录像照旧
能核。日志 `map      room N seed 0x…`。不给 `-map-seed` 还是 golden 那张图（闸表第 27 / 40 条靠它），给一个十六进制
的值还是每一局都那一张。`scripts/dev-match.sh` 默认 `MAP=random`（`MAP=classic` 回到 golden，`MAP=islands` 固定的岛屿图）。
`roomcli -idle`：这个席位一条剧本输入都不发 —— golden 的剧本在别的图上可能提前分出胜负，剩下的输入发不出去
不是客户端的错。测试：`hosts/matchd/map_test.go`（单元：64 次抽样两种图都有、每次都不同、只要一种图、固定值原样过；
端到端：battle 那条路两局两张不同的岛屿图、客户端 Welcome 里的 `map=` 和日志一致，roomd 子进程那条路一样）；
变异 `target/hv/mut-map.py` 七条全红。

**房间的端口由内核挑**（2026-12-21 起）：`matchd -room-ports` 的默认改成 `0` —— 每开一局，roomd 听
`127.0.0.1:0`，内核挑一个空号，roomd 把真正在听的地址写进一个文件（`-addr-file`，先写旁边的 `.tmp` 再改名，
读到的一定是写完的），matchd 等到它、连得通才把地址交给排队的人（日志 `match    room N on 127.0.0.1:<端口>`）。
以前是从一个基数（默认 7840）往上数着给，测试里一度改用 `testutil.FreePort` 拿号（后来删了）：数到 / 拿到的号都没人保证是空的 ——
给出去到 roomd 去听之间，别的连接可以把它当源端口占掉（第 119 次运行 `TestMatchdRunsSeveralRoomsAtOnce`
room 4 `bind: address already in use`）。给一个非零的基数还是老办法（每个房间往上加一）。测试：
`hosts/matchd/settle_test.go` 的 `TestRoomdWritesTheAddressItListensOn`（roomd 自己那一半：文件里的地址 = 日志里的
`listen`、连得上）和 `TestMatchdRoomsListenOnKernelPorts`（matchd 那一半：几局两两不同、同一局的人拿到同一个地址、
端口不小于 1024、两处日志一致），都先红后绿；matchd 包里的测试和闸表（27–31 条）都改走默认的 `0`。
battled 同一天也有了 `-addr-file`：三个端口（`-listen` / `-control` / `-grpc`）都可以给 `127.0.0.1:0`，它把真正在听的地址
写进去（每行 `game=` / `control=` / `grpc=`，没开 gRPC 就没有最后一行；日志 `listen` 那两行报的也是真地址），测试用
`testutil.ReadAddrFile` 等（battled 包自己的、matchd 的 `startBattled`、botworker 的都改走它；`TestAddrFileNamesThePortsItListensOn`
先红后绿）。gated / apid / matchd 自己的 HTTP 端口同一天也改成了这个办法：`-listen 127.0.0.1:0` 时把真正在听的地址写进
`-addr-file`（一行 `http=地址`；日志 `listen` 那行报的也是它），matchd 的测试统一用 `chain.startHTTP` 起这三个宿主
（自己起进程的两处用 `httpListen` / `awaitHTTP`），先拿号再递给子进程的 `testutil.FreePort` 删了 —— 仓库里没有一处
再"先拿端口"（`TestHTTPHostsListenOnPortsTheKernelChose` 先红后绿）。

开发脚本拉起的托管 bot 默认会先移动再开火、动之前先算对手的回击（2026-12-18 起；
`BOT_PRELUDES=0`、`BOT_REPLY=0` 分别关掉）。第 28、29 条分别验证补位和掉线接管的子进程
都收到了该收的配置：第 28 条两个开关都不给、检查 900 节点预算和两个默认值都传到了子进程，
第 29 条检查两个 `-bot-…=false` 也传到了。

**还是替身的东西**（都写在代码注释里）：多房间 battle 有了第一版（下面
「多房间的 battle」），`StartBattle` 的 gRPC 形状 2026-12-21 也有了（下面「`StartBattle` 换成 gRPC」）；bot 走 Redis Stream 有了（`battled -bot-queue` + `hosts/botworker`，
2026-12-20，下面「bot 走队列」；roomd 自己开房时 bot 还是本机 `exec`）；队列默认在内存里（`matchd` 重启 = 队列清空；`-queue redis://…` 让几个 matchd 共用一条队，2026-12-20，下面「撮合队列放进 Redis」）；未指定地图种子或规则时使用
golden 开局（`-map-seed random` 每局现抽一张图，见上面「每局换一张图」；`matchd` 的默认还是 golden）；交给 bot 的席位不还给回来的人
（人回来撞 `SeatTaken`）。

闸表第 27–31 条：四条绿（`match-pair` 凑局打出 golden；`match-fill` 独自排队、
bot 填房、打到有人赢；`match-takeover` 一个人走了、房间交给 bot、打到有人赢；
`match-grace` 断开 150 ms 就回来、**不许**被交出去）+ 一条必须红
（`match-dup`：同一个账号排两次，第二次 `409`）。
第 54 次 CI 运行（2026-12-20）`match-grace` 红过一次：重连的 Hello 比旧连接的 EOF 先到（客户端一断开
就拨号，服务端要先从旧连接读到 EOF、再把这件事排进自己的事件队列，谁先到是调度说了算），席位上还挂着
旧连接，服务端回了一次 `SeatTaken`；客户端把它当可重试的，160 ms 后才坐下，但闸数到了那一次拒绝。
2026-12-21 起，认票的房间里**同一个账号**的重连顶掉还挂在席位上的旧连接（`core.RoomHost.reclaims`），
别的账号、不认票的房间、没开局的重连照旧 `SeatTaken` + 重试。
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

### matchd 优雅收场：Ctrl-C / `POST /v1/shutdown`（2026-12-21 起）

Ctrl-C / SIGTERM 和 `POST /v1/shutdown`（带服务凭据，回 `{"draining":true,"rooms":N}`；`-dev` 且没给
`-service-token` 时不查凭据）走同一条路（`hosts/matchd/shutdown.go`）：从那一刻起不再撮合新的局 —— 新排队的
回 503 `matchd is shutting down`，还在这个进程里等结果的人也各拿到一个 503（也从队里拿出来了，共用一条队的时候
别的撮合器不会再把他们凑进去）；已经被拿去开房的人不在此列，他们的分配照常送到。开着的 roomd 子进程打完、结算、
自己退了之后 matchd 才以 0 退出；最多等 `-shutdown-grace`（默认 30 秒），到点还没打完的局被杀（不结算，日志
`shutdown  grace (30s) ran out; N room(s) aborted`）。宽限里等不及再按一次 Ctrl-C 就是直接退。日志：
`shutdown  <why>: no new matches; N room(s) still running, grace 30s` → 局收完或者宽限到 → `shutdown  bye (<why>)`。
`-battle` 开出去的局不归这里管：它们在 battle 进程里，那边有自己的收场（上面「battled 优雅收场」）。
不直接退的原因：roomd 子进程的 stdout 接在 matchd 的一根管子上，matchd 一退管子就断，roomd 下一次打日志就被
SIGPIPE 带走 —— 一局打到一半的玩家看到的是"房间挂了"，这一局也不会结算。

```bash
curl -s -X POST -H "Authorization: Service $(cat service.token)" http://127.0.0.1:7950/v1/shutdown
```

验的是：`hosts/matchd/shutdown_test.go` 的 `TestMatchdDrainsBeforeItExits`（gated + matchd + roomd + bot +
roomcli 五个真进程：没带凭据 401；收场之后排队 503；玩家的局照常打完，matchd 才以 0 退出，日志里"room 1 closed"
在"no new matches"之后、"bye"之前；本机 13.0 秒）、`TestMatchdAbortsRoomsThatOutliveTheShutdownGrace`（宽限 1 秒：
matchd 以 0 退出、日志说 `1 room(s) aborted`、roomcli 的连接跟着断；10.8 秒）和 `TestSIGTERMDrainsMatchdBeforeItExits`
（给真进程发 SIGTERM，和 HTTP 那条一样；Windows 上发不了信号所以跳过，本机没跑；CI 第 82 次运行里 matchd 整包绿、比上一次多 24 秒，
和三条新测试的耗时对得上 —— 那一步不带 `-v`，看不见测试名，这是推的）；
`queue_test.go` 的 `TestStopReleasesThePeopleStillWaiting`（等的人拿到 503、新来的排不上、之后不再开房）和
`TestStopKeepsTheMatchesAlreadyOpening`（正在开房的那批人照常拿到分配）。变异 `target/hv/mut-matchd-drain.py` 四条全红：
收场一开始就杀局（红在"排队 503"那一步 —— matchd 已经退了）、收场后还收排队的人、房间不登记（红在 `rooms:0`）、
把正在开房的人也打发走。
**没验的**：第二个 Ctrl-C 没有专门的测试（和 battled 同一个做法，`signal.Stop`）；共用一条队（`-queue`）的收场没试过
（被别的撮合器凑进去、结果还没送回来的那几个人在 matchd 退出时拿到的是连接断开）；`-battle` 模式下 matchd 退出对
battled 里开着的局没影响这件事没有单独的测试。

### matchd 的 `GET /v1/status`：它现在在干什么（2026-12-21 起）

给编排器和手看的（`hosts/matchd/shutdown.go` 的 `status`）：凭据和 `/v1/shutdown` 同一条（没带 401；`-dev` 且没给
`-service-token` 时谁都能问），回一行 JSON：

```bash
curl -s -H "Authorization: Service $(cat service.token)" http://127.0.0.1:7950/v1/status
{"rooms":1,"waiting":0,"draining":false,"sim_version":3,"uptime_s":42}
```

`rooms` 是本进程拉起来的、还在跑的 roomd 子进程数（`-battle` 模式下恒为 0 —— 局在 battle 进程里，那边有 `GET /v1/rooms`）；
`waiting` 是在这个进程里等撮合结果的人数（排着队的 + 刚被拿去开房、还没拿到座位的；共用一条队时别处排的人不算）；
`draining` 是不是在收场；`sim_version` 是这个宿主说的协议版本（客户端排队带的 `?sim=` 要和它一样 —— 编排器拿它决定把哪一版
的客户端引过来）；`uptime_s` 起了多久。验的是 `shutdown_test.go` 的 `TestMatchdStatusTellsWhatItIsDoing`（没凭据 401；刚起来
全零；一个人排队之后 `waiting` 变 1、补位开房之后 `rooms` 变 1 `waiting` 回 0；`POST /v1/shutdown` 之后 `draining` true；
本机 11.0 秒）。变异 `target/hv/mut-status.py` 四条全红（不验凭据、`waiting` 永远 0、`draining` 永远 false、`sim_version` 报 0）。
**没验的**：共用一条队时 `waiting` 不含别处的人这件事只有注释、没有测试；还没有编排器真的拿它决定引流。

### 四个宿主的 `GET /v1/health`：不要凭据的探活（2026-12-21 起）

gated / apid / matchd / battled 都有 `GET /v1/health`，不要凭据，给进程看护（systemd / Kubernetes / 负载均衡）用，形状一样：

```bash
curl -s http://127.0.0.1:7950/v1/health          # matchd
{"draining":false,"ok":true,"uptime_s":42}
curl -s http://127.0.0.1:7851/v1/health          # battled，同一个形状
```

gated / apid 多一个 `db`（`"ok"` / `"none"` / `"down: …"`），库两秒内不答就回 503（见上面"探活 / 探就绪"）。matchd / battled
没有库，`ok` 恒为 true；**收场开始之后照样 200** —— 进程还活着、开着的局还在打、断线的人还能回来，`draining` 告诉编排器
别再往这儿送人，不当成"不健康"（免得看护把一个正在等局打完的进程重启掉）。细节还是要凭据的那两条（matchd `/v1/status`、
battled `/v1/rooms`）。验的是 `shutdown_test.go` 的 `TestMatchdHealthAnswersWithoutACredential` 和 battled 的
`TestHealthAnswersWithoutACredential`（不要凭据 200；POST 405；`POST /v1/shutdown` 之后 `draining` true、进程以 0 退出）；
变异 `target/hv/mut-host-health.py` 六条全红。botworker 没有 HTTP 口，不在这一组里。

### matchd 向 gated / apid 的请求带超时（2026-12-21 起）

要票（`ticket`）、问会话是谁（`whoami`）、记一行开局（`startBattle`）、问每个席位戴了什么（`wornOf`，2026-12-21 起）
这四类请求都走 `gateDo`：每一次最多等 5 秒
（`gateTimeout`，测试会把它调短）。原来用的是 `http.DefaultClient` —— 它没有超时，gated 收下请求不答的时候，
开房的那个 goroutine 会一直卡着：排队的人等自己的超时（`-fill-after` 或者客户端的 deadline）拿到一个错，matchd 里
却留下一个永远不回来的 goroutine 和一个登记着"正在开"的房间号。现在到点就是一个错，开房失败、排队的人拿到 503。
`-battle` 那边的请求（`battle.go` 的 `battleClient`）从一开始就带 15 秒 / 探活 3 秒的上限，不在这里。

验的是：`hosts/matchd/gate_test.go` 的 `TestAGateThatNeverAnswersDoesNotHangTheMatcher`（一个收下请求永远不答的
HTTP 服务；四类请求各在 5 秒内回来；本机 0.3 秒）。变异 `target/hv/mut-gate-timeout.py` 一条红（换回
`http.DefaultClient`：四类请求都"还在等一个不答的 gate"，20 秒）。
**没验的**：超时之后 gated 其实把票签出来了（两边的状态对不上）没试过；真进程里 gated 卡死时排队的人拿到 503 这一段
只有单元测试（`ticket` 回错 → `open` 回错 → 排队的人拿错），没有五个真进程的测试。

### 多房间的 battle：`core.Battle` + `battled`（2026-12-18 起，`battled` 和 `matchd -battle` 2026-12-20）

§6.5 那个 battle 进程有了第一版：**一个进程、一个游戏端口、多个房间**。两块：

- `core.Battle`（`core/battle.go`）只做分流。每条新连接先偷看它的头几帧：`Hello` 里的
  房间号决定它去哪个房间（`core.RoomHost`），不认识的房间号回 `Reject(NoSuchRoom)`；
  `Hello` 之前的 `Auth` 原样递给房间；别的帧（控制帧、不是 `Hello` 的数据帧、长度不对的
  `Hello`）当场拒掉。`Start` 开一个房间（同一个号开着就 `ErrRoomExists`），`Abort` 收掉一个，
  房间结束自己从列表里撤掉。房间怎么开（sim 实例、剧本、录像）是宿主给的 `RoomOpener`，
  `Battle` 不知道 worms 的存在。这几条由 `worms/battle_test.go` 验（五个测试；"不查房间号"、
  "不递 `Auth`"、"重复开房不拒"、"`Abort` 不标记"、"房间结束不撤"、"`Hello` 前的废话不拒"
  六处变异各红一次）。
- `hosts/battled` 把它跑成一个服务：游戏端口（`-listen`，默认 7850）收客户端，控制端口
  （`-control`，默认 7851）收 matchd 的三样 —— `POST /v1/room/start`（正文就是开局契约：
  房间号、席位数、tick 上限、种子、录像名、`battle_id` + `settle`、`abandon_after`、每个席位
  的 bot 票（hex）和它是不是开局就坐着）、`POST /v1/room/abort?room=N`、`GET /v1/rooms`。
  三样都要 `Authorization: Service <hex>`（和 apid 收的是同一份凭据）。开房之前把正文里
  能错的都查一遍：席位数、`battle_id` / `settle` 要一起给、要录像但没有 `-record-dir`、
  认票的房间（`-ticket-key`）里一个没票的 bot、`abandon_after` 却有席位没有 bot 票 ——
  一个"会把席位交给 bot、但那个席位没有 bot 票"的房间，那条策略在那个席位上是一条永远
  不被执行的分支，而它要到一局打到一半时才会被发现。收场之后由 battled 结算、删掉那一局
  的票文件；bot 有两条路 —— 本机 `exec`（`-bot-seat`，`roomutil.Bots`，和 battled 同生共死）
  或者推进队列（`-bot-queue`，下面「bot 走队列」）。

`matchd -battle http://127.0.0.1:7851` 让撮合器改走这条：`-roomd` / `-bot-seat` / `-ticket-key`
不再要（房间不在本机），但 `-service-token` 连 `-dev` 也要 —— battle 只替拿得出凭据的撮合器
开房。速率、wasm、规则文件、录像目录、bot 的搜索开关都是 battled 的启动参数；matchd 这边
给了 `-rules` / `-record-dir` / `-wasm` 会被拒（安静忽略的话，一个以为设了录像目录的 matchd
会在对账时找不到录像）。`-map-seed`、`-ticks`、`-abandon-after` 跟着每一局递过去；要结算
（`-api`）时录像名就是对局号（对账在录像目录里找的就是 `<battle>.wrpl`，那个目录是
battled 的 `-record-dir`）。

```bash
go build -o battled ./hosts/battled && cargo build --release -p bot-seat
./battled -service-token service.token -ticket-key gate.key.pub \
    -bot-seat target/release/bot-seat -record-dir target/records -hz 480 &
go run ./hosts/matchd -dev -battle http://127.0.0.1:7851 -service-token service.token \
    -gate http://127.0.0.1:7900 -fill-after 1s -abandon-after 0 &
go run ./hosts/roomcli -match http://127.0.0.1:7950 -account 1 -expect ""
```

验的是：`hosts/battled/main_test.go`（一个进程开两个房间、拒不认识的房间号、收掉一个，
没有凭据 401；两个 bot 打完一局，录像落在 `-record-dir`、结算报到替身 apid，报上去的哈希
和那份录像放出来的同一个数）和 `hosts/matchd/battle_test.go`（`TestMatchdOpensRoomsOnBattled`：
gated + matchd + battled + bot-seat + roomcli 把一局打完，链路里**没有 roomd**）。后者第一次跑
就红出一处：battled 把每个有 bot 票的席位都当成"开局就坐着"，人拿着票进来撞
`SeatTaken` —— 修成只让 `fill` 的席位先坐，补了 `TestOnlyTheFillSeatsGetABotAtTheStart`，
"每个 bot 席位都先坐"和"matchd 把每个 bot 席位都标成 fill"两处变异各红一次。

**还是替身的**：~~几个 battle 进程的"按负载挑"只数开着的房间，不看机器忙不忙~~ ✅（2026-12-21 起看 CPU 忙碌程度，同日稍后从自己进程换成整机，见下面「几个 battle 进程」；~~gRPC 的 `ListRooms` 还没带这个字段~~ ✅ 同日稍后带了）。`StartBattle` 的 gRPC 形状 2026-12-21 有了，见下面「`StartBattle` 换成 gRPC」；battled 的优雅收场 2026-12-21 也有了，见下面「battled 优雅收场」。Unity 那边的 C# 客户端 2026-12-21 有了第一版（见上面「Unity 客户端联机」；同日接成了每帧 `Pump` 的形状，收帧在后台线程上；重连那一半同日也有了；场景里的壳
`OnlineSession` + 三个 MonoBehaviour 同日写好了，但没在编辑器里跑过），场景文件 / UI 还没有；服务端 2026-12-21 起收场时数"少报的哈希"（闸表第 43 条；`Bye` 之后还收半秒自报，`core.LateReportGrace`），但只是日志，不进结算。

### bot 走队列：`battled -bot-queue` + `hosts/botworker`（2026-12-20 起）

§6.5 / ARCHITECTURE.md「消息队列选型」那条 `battle → botworker`：battle 不自己拉 bot，往一条
Redis Stream 里扔"席位 N 要一个 bot"，另一组机器上的 botworker 消费。`hosts/internal/taskqueue`
是队列的两个形状 —— `Redis`（Stream + consumer group：`XADD … MAXLEN ~ 10000`，满了丢最老的
—— 丢一个 bot 任务 = 遣一回合没人动，远好于 Redis 被撑爆；`XREADGROUP` 读、`XACK` 认领、
过了 claim-after 没认领的由 `XAUTOCLAIM` 换个人拿到，所以是 at-least-once）和进程内的 `Memory`
（测试和单机用，形状一样）。任务正文是 `roomutil.BotTask`（JSON：房间地址、房间号、席位、票的
hex、`resume`、搜索开关），落到 `bot-seat` 的参数两边共用（`BotTask.Args`）。

- `battled -bot-queue redis://host:port`：带了这个，房间要 bot 就推进队列（`roomutil.QueuedBots`），
  票跟着正文走、不落文件；没带 `-bot-seat` 也能开有 bot 的房间。两个都不带的 battled 开不了
  有 bot 的房间（400）。
- `hosts/botworker -queue redis://host:port -bot-seat target/release/bot-seat`：从组里拿任务，
  在**这台机器上**拉起 `bot-seat`，**起来之后**才 `XACK`（起来之前挂掉的那一份过了
  `-claim-after`（默认 30 秒）换一个 botworker 拿到）。bot 中途死了不是它的事：房间看到
  "席位断开了"，`abandon_after` 到了再要一个。`-max-bots`（默认 32）限这台机器同时跑几个；
  看不懂的任务认领掉，不然会被永远重投。Ctrl-C：不再拿任务，等正在跑的 bot 最多
  `-stop-within`，然后杀掉。

```bash
go build -o botworker ./hosts/botworker && cargo build --release -p bot-seat
./battled -service-token service.token -record-dir target/records -hz 480 \
    -bot-queue redis://127.0.0.1:6379 &
./botworker -queue redis://127.0.0.1:6379 -bot-seat target/release/bot-seat &
```

验的是：`hosts/internal/taskqueue/taskqueue_test.go`（两条实现各跑一遍：按序到达、读过不等于
认领、没认领的过一阵换个人拿到、重投按流里的顺序、满了丢最老的、`ctx` 结束就回；Redis 那份
跑在进程内的 miniredis 上）、`hosts/internal/roomutil/botqueue_test.go`（推进去的是一条
字段齐全的 `BotTask`；`Args` 和本机那份拼出来的一样）、`hosts/battled/main_test.go`
（`TestBotsGoToTheQueueWhenThereIsNoBotSeat`：没带 `-bot-seat` 的 battled 把开局就坐的席位推进了流，
只推了该坐的那一个；两边都不带的 400）、`hosts/botworker/main_test.go`（`TestBotsFromTheQueuePlayAMatch`：
battled + botworker + miniredis，两个 bot 从队列里来、打完一局、结算报到替身 apid，队列里没剩下
没认领的；`TestTicketedBotsFromTheQueuePlayAMatch`（2026-12-21）：battled 带 `-ticket-key`，测试自己签两张票
（房间 7、席位 0 / 1、账号 1000 / 1001），票跟着任务正文走、botworker 落成文件，房间里坐下来的必须是票上的账号；
`TestAnotherWorkerTakesOverTheTasksTheFirstOneCouldNotStart`（同日）：一个 botworker 的 `-bot-seat` 指向不存在的文件，
两条任务它都拉不起、都不认领，再起一个好的，一个 claim-after 之后两条都换到它手里、这局照常打完）。变异：botworker
起来之后不认领（红在"2 条还没认领"）、推进队列的任务丢了 `resume`（红在单元测试）、票在哪一步丢了（`target/hv/mut-ticket-queue.py`
三条：battled 走队列那条路上把票换成空的、botworker 看到票不落文件、落了文件但是空的 → 房间回 NoTicket / NoTicket / BadTicket，
这局永远打不完）；进程内那份第一版拿交出去的**时间**比先后 —— 同一拍里读出去的三条 `time.Now()`
读数相同，重投的先后就乱了（Windows 的时钟一拍才走一次），改成按流里的位置，"按时间比"那个变异
3 次全红。**拉不起 bot 的 worker 要让开**（2026-12-21，接手那条测试第一次跑就抓到的）：拉不起 bot 的 worker 不认领、
马上回去读，下一轮 `XAUTOCLAIM` 拿到的就是同一条（流里最老的那条没认领的），而认领会把它的"闲置了多久"清零 ——
别的 worker 永远看不到它闲置满 `claim-after`（两个 worker 的轮询周期一样，相位锁死，窗口只有几毫秒；本机另一个
worker 86 秒才拿到，第一次跑 90 秒都没拿到）。现在它让开一个 `-claim-after` 再回去读（修完 8.5 秒换到手，5 次全绿）；
变异 `target/hv/mut-handoff.py`：不让开 → 15 秒内没换手（红）、拉不起来也认领 → 任务没了、没人拿到（红）。
**真的 Redis**（2026-12-21）：五个用到 Redis 的测试包不再各自起 miniredis，而是走
`hosts/internal/testredis.Open` —— 本机没设 `REDIS_TEST_URL`，照旧是 miniredis（本机装的 Redis 是 3.0.504，没有
Stream）；CI 的闸表作业（GitHub、GitLab 两份）带着一台 `redis:7-alpine` 容器并设了 `REDIS_TEST_URL`，测试就用它：
每个包按测试程序的名字分一个 DB（0–15，`go test ./...` 并行跑几个包不会撞在一起），进去之前和测试结束之后都
`FLUSHDB` 自己那个 DB（所以 `REDIS_TEST_URL` 指的必须是可以随便清空的）；连不上是红，不悄悄退回 miniredis。
本机验的是那条路本身（`REDIS_TEST_URL` 指向一台常驻的 miniredis，五个包并行跑完、绿，之后 16 个 DB 都是空的）；
真 Redis 上的结果（第 77 次运行，五个包全绿）记在 HANDOFF §3。**没验的**：~~带 `-ticket-key` 的房间走队列（botworker 把 hex
落成票文件那条）没有端到端~~ ✅ 2026-12-21（上面那条）；~~botworker 挂在 bot 起来之前、另一个 botworker 接手那条只有队列层的测试，
没有进程级的~~ ✅ 同上（worker **进程**被杀的那种仍然只有队列层的：进程级的用的是"拉不起 bot"）；~~`-race` 没跑~~ ✅ 本机 25.8 秒；
CI 的 `-race` 那一步从第 80 次运行起带上 `hosts/botworker`。

### 撮合队列放进 Redis：`matchd -queue redis://…`（2026-12-20 起）

不带 `-queue` 的 matchd 把排队的人记在自己进程里：重启就清空，两个 matchd 各排各的、互相看不见。
带了 `-queue redis://host:port`，队放在 Redis 里（`hosts/matchd/redisqueue.go`）：

| 键 | 放什么 |
|---|---|
| `match-queue` | 有序集合：成员是账号，分是排队序号（谁先来谁在前） |
| `match-queue:since` / `match-queue:session` / `match-queue:mmr` | 哈希：账号 → 从什么时候开始等（微秒）/ 会话（hex）/ 等级分（2026-12-21 起有；没问到的没有这一格） |
| `match-queue:seq` / `match-queue:room` | 计数器：下一个排队序号 / 下一个房间号（几个 matchd 共用，所以不重号） |
| `match-results` | 流：开好的局的结果，`XADD … MAXLEN ~ 10000`；每个 matchd 从流的末尾开始、各自记着读到了哪，不用消费组 —— 所有结果每个 matchd 都看得到，各自挑出自己这里有人在等的 |

排队、离队、凑一局各是一段 Lua，所以几个 matchd 同时动手的时候一个人只会被凑进一局、一个房间号
只发一次：排队是 `ZSCORE` 查重 → `INCR` 序号 → `ZADD` + `HSET`（已经在队里就回"重复"）；凑一局（2026-12-21 起
按等级分挑人，见上面「按等级分凑人」）分两步 —— 先 `ZRANGE` 看一眼整条队（连同 `since` / `mmr`），在 Go 里用和
进程内的队同一个 `pick` 挑人，再让 Lua **按账号**把这几个恰好拿走：有一个已经不在队里就一个也不拿、回空、重看
（最多五次）；拿成功的那一步才 `INCR` 房间号、`ZREM` + `HDEL`。离队是四个键一起删。开房的 matchd
把结果直接交给在自己这里等的人；等的人在别的 matchd 上，就写进 `match-results`，那边的下一轮
`Tick`（100 ms）取走。同一个账号在任何一个 matchd 上再排是 `409`；Redis 不答应排队请求是 `503`
（顺手修的：`Enqueue` 回非重复错误时 handler 原来会解一个 nil 指针 —— 进程内的队永远不会走到那里）。

```bash
go run ./hosts/matchd -dev -battle http://127.0.0.1:7851 -service-token service.token \
    -gate http://127.0.0.1:7900 -queue redis://127.0.0.1:6379 -listen 127.0.0.1:7950 &
go run ./hosts/matchd -dev -battle http://127.0.0.1:7851 -service-token service.token \
    -gate http://127.0.0.1:7900 -queue redis://127.0.0.1:6379 -listen 127.0.0.1:7951 &
# 两个 roomcli 各排在一个 matchd 上（-fill-after 0），被凑进同一局
```

验的是：`hosts/matchd/redisqueue_test.go`（两个 `Matcher` 共用一条 miniredis 里的队：各排一个人凑成
同一局、会话原样过一遍 Redis、另一个上的重复排队被拒、在一个上离开就从共用的队里消失、共用的队也遵守
`fill-after`、重启的 matchd 看到谁还在等、房间号不重、两个同时 `Tick` 每个人只进一局且没人被扣在队里、
写不进去的队回 503）和 `hosts/matchd/redisqueue_e2e_test.go`（`TestTwoMatchdProcessesShareAQueueInRedis`：
两个真的 matchd 进程 + miniredis + battled，两个 roomcli 各排在一个上、`-fill-after 0`，被打进同一局 ——
同一个终局哈希、席位 0 / 1）。变异（5 条全红）：排队不查重、凑一局不看 `fill-after`、结果不写进流、
房间号不用共用计数器、凑一局不原子。**中途抓到的两个**：go-redis 的 `XRead` 零值 `Block` 是 0 =
**永远等下去**，不带 `Block: -1` 的第一版让 `Tick` 卡死（本机第一次跑整个包 10 分钟超时）；没有会话的人
（`-dev`）过一遍 Redis 回来是空的 `[]byte` 而不是 nil，开房的那边以为他有会话、向 gated 要票时没带账号
（端到端第一次红在这里）。**真的 Redis**（2026-12-21 起，同「bot 走队列」那条：`testredis.Open`，CI 带 redis 容器）。
**没验的**：结果读漏（被 `MAXLEN`
挤掉之前一直没读）只有设计没有测试；Redis 中途挂掉之后（排队 503、`Tick` 每轮记一条日志、恢复后继续）
没有测试；`-race` 没跑；闸表没重跑（这一刀没碰 roomd）。

### `StartBattle` 换成 gRPC：`battled -grpc` + `matchd -battle grpc://…`（2026-12-21 起）

OVERVIEW §6.5 里 match → battle 的正式形状。接口在 `proto/battle/v1/battle.proto`（package
`boom.squad.battle.v1`，service `Battle`：`StartBattle`、`AbortBattle`、`ListRooms`），生成的 Go 代码签在
仓库里（`hosts/internal/battlepb`，所以 CI 不需要 protoc；改了 proto 才跑 `scripts/gen-proto.sh` 重新生成，
protoc 和两个插件的位置见 HANDOFF §5）。`battled -grpc host:port` 在 HTTP 控制端口之外再开一个 gRPC 端口，
两条路都走到同一个 `openRoom`；`matchd -battle grpc://host:port` 选 gRPC（`http://` 还是替身：闸表、测试和
curl 调试走它）。凭据还是服务凭据，放在 metadata 的 `authorization`（`Service <hex>`）：没有凭据
`Unauthenticated`，房间号开着 `AlreadyExists`，正文有毛病 `InvalidArgument`（HTTP 那边是 401 / 409 / 400）。
gRPC 那条路没有 TLS（`insecure`），和 HTTP 一样只在可信网络里跑。依赖：`google.golang.org/grpc v1.74.2`、
`google.golang.org/protobuf v1.36.6`。

**几个 battle 进程**：`-battle` 给一个逗号分隔的地址表（几种传输混着也行）。开房前先同时问表里每个 battle 的
`ListRooms`（3 秒上限），房间开在**机器最闲**的那个上：先看它报的 CPU 忙碌程度 —— HTTP 的 `GET /v1/rooms` 多一个
`load`（千分比：所有核加起来有几分之几在忙；battled 每秒量一次**整机**的 CPU 时间（Windows `GetSystemTimes`、
Linux `/proc/stat`），往新的数走一半，约两秒的视野；别的平台或者那一下读不到就量自己进程的，`getrusage` / `GetProcessTimes`），
忙到同一个十分位才算一样忙，这时才看开着的局数；再一样多的从上一次答应的那个的
后面轮；没答应 `ListRooms` 的排在最后（多半连不上，但还是试一次 `StartBattle`，连不上才记 `did not answer`、换下一个）。
没报 CPU 的（`ListRooms` 没带 `load` 字段的；gRPC 那边 2026-12-21 起也带了 —— `optional int32 load`，`scripts/gen-proto.sh`
重新生成，和 HTTP 是同一个数）当成报了的里面最忙的那个十分位，
都不报就只看局数。表里全连不上这一局才开不了；房间号开着、正文有毛病、超时都是 battle 给的答案，不换人。日志一行
`battle   table: <addr>=<房间数> (<N>% busy) …`（没答应的是 `=?`；没报 CPU 的没有括号那一段）。表里只有一个 battle 时不问。
看整机是因为房间和本机拉起的 bot 跑在别的进程（roomd）里，只看 battled 自己的进程会把它当成闲的（2026-12-21 之前只看自己进程）。

```bash
go run ./hosts/battled -grpc 127.0.0.1:7852 -service-token service.token -bot-seat target/release/bot-seat &
go run ./hosts/matchd -dev -battle grpc://127.0.0.1:7852 -service-token service.token \
    -gate http://127.0.0.1:7900 -listen 127.0.0.1:7950 &
```

验的是：`hosts/battled/grpc_test.go`（`TestTheControlPlaneSpeaksGRPC`：三个方法没有凭据各是 `Unauthenticated`；
开一个房间回的地址是游戏端口；没开的号 `NoSuchRoom`；seats 0 → `InvalidArgument`；同一个号再开 →
`AlreadyExists`；收没开的房间 `aborted=false`、收开着的 `aborted=true`）和 `hosts/matchd/battle_test.go` 的
`TestMatchdOpensRoomsOnBattledOverGRPC`（和 HTTP 那条同一局：gated + matchd + battled + bot-seat + roomcli
打完一局，matchd 的日志说 `battle   opening rooms on grpc://…`）。变异（3 条全红）：`StartBattle` 不验凭据、
房间号开着映射成 `InvalidArgument`、matchd 带了 `grpc://` 却走 HTTP。**中途抓到的**：第一版测试只对
`ListRooms` 问过"没凭据"，把 `StartBattle` 的凭据检查删掉它照样绿 —— 补成三个方法各问一次。**没验的**：
TLS / 跨机 gRPC 没跑；`grpcurl` 没试；proto 里的 `seed` / `record` matchd 还用不到（它的开局契约里没有），
只有 battled 那边认；`-race` 没跑。地址表那条验的是 `TestMatchdSpreadsRoomsAcrossBattlesAndSkipsADeadOne`
（两个 battled，一个只在表里放 HTTP、一个只放 gRPC，表头两个没人听的端口：第一局跳过两个死的开在 B 上，
第二局开在 A 上）；变异 3 条全红：HTTP 连不上不跳、gRPC 连不上不跳、不轮着开。**中途抓到的**：第一版
轮转按"试过的个数"往前数，跳过的那个也占一轮 —— 表头死了的时候前两局连着开在同一个 battle 上；改成
从答应的那个的后面开始。按负载挑那条验的是 `TestMatchdOpensTheRoomOnTheBattleWithFewestRooms`（A 上先开着
一个房间、表头是 A，这一局开在 B 上；日志有 `battle   table: http://A=1 (… grpc://B=0`）；变异 3 条全红：不问负载
只轮着开、最忙的排前面、没答应 `ListRooms` 的排前面（死 battle 被试着开房）。按负载挑之后死 battle 排在最后、
活着的先答应，所以不再有 `did not answer`，地址表那条测试相应改成"两个 `=?`、零次 `did not answer`"。
看机器忙不忙（2026-12-21）验的是 `hosts/matchd/load_test.go` 的四条单元（两个假的 battle：90% 忙、1 个房间的输给
5% 忙、3 个房间的；没报的按报了的里面最忙的算；12% 和 18% 算一样忙、局数说了算；都不报就只看局数）和
`hosts/battled/load_test.go` 的三条（假时钟算平滑和封顶；真烧满每个核 1.5 秒读到 ≥ 250‰、闲两秒往下走；
`/v1/rooms` 带 0–1000 的 `load`）。变异 `target/hv/mut-battle-load.py` 七条全红：不平滑、不封顶、`/v1/rooms` 不报、
matchd 不看 `load`、没报的当空闲、按千分位比、没报的当成死的。
整机 CPU（同日稍后）验的是 `TestCPULoadPrefersTheWholeMachine`（假的整机：8 个核里 6 个忙、battled 自己闲 → 750‰；
整机的数没走过、读不到的那一下退回进程的数）、`TestSystemCPUSeesABusyMachine`（真的读一次整机的 CPU 时间，烧满每个核
1.5 秒忙的份额 ≥ 25%；没有整机数的平台跳过）、`TestParseProcStat`（`/proc/stat` 第一行的算账）。变异
`target/hv/mut-syscpu.py` 三条全红：不看整机、不记整机的起点、整机没走过也去除。`GOOS=linux` / `darwin` 的 `go vet` 过了。
gRPC 那条路带 `load`（同日稍后）验的是 battled `TestTheControlPlaneSpeaksGRPC` 多的一句（gRPC 的 `ListRooms` 带 0–1000 的
`load`）和 matchd 的两条（`fakeBattleGRPC` 是本机端口上真的 gRPC 服务端：局数一样多时闲的排前面；没带字段的当最忙的算）。
变异 `target/hv/mut-grpc-load.py` 两条全红：battled 不带字段、matchd 读了也不用。
**没验的**：真有两个 battled、一个真忙的时候房间开到另一个上（只有假的 battle）；Linux 上真的读一次 `/proc/stat`
（只在本机 Windows 上跑过真的，Linux 那份只有解析的单元测试，CI 的 Linux 列会跑 `TestSystemCPUSeesABusyMachine`）；
macOS 没有整机的数（退回自己进程）；gRPC 那边带 `load`（等 protoc）。

### battled 优雅收场：Ctrl-C / `POST /v1/shutdown`（2026-12-21 起）

Ctrl-C / SIGTERM 和 `POST /v1/shutdown`（带服务凭据，回 `{"draining":true,"rooms":N}`）走同一条路
（`hosts/battled/main.go` 的 `beginShutdown` / `drain`）：从那一刻起不再开房间 —— HTTP `POST /v1/room/start`
回 503、gRPC `StartBattle` 回 `Unavailable`（matchd 把它当"这个 battle 连不上"，换表里下一个）；控制接口
和游戏端口照常答：`ListRooms` 还能看到局在收，`AbortBattle` 还能叫停某一局，局里断线的人还能回来（resume）。
开着的局打完、结算报出去，进程才以 0 退出；最多等 `-shutdown-grace`（默认 30 秒），到点还没打完的局被叫停
（不结算，日志 `shutdown  grace (30s) ran out; N room(s) aborted`），然后照样以 0 退出。局打完了、结算却卡住
（apid 收下请求不答）的，叫停之后再等一个宽限就不等了（日志 `… some settle(s) still pending after another 30s —
leaving them to the reconcile loop`），没结算的局是对账的事。宽限里等不及再按一次
Ctrl-C 就是直接退（第一个信号之后 `signal.Stop`，第二个回到默认行为）。日志：
`shutdown  <why>: no new rooms; N room(s) still running, grace 30s` → 局收完或者宽限到 → `shutdown  bye (<why>)`。

```bash
curl -s -X POST -H "Authorization: Service $(cat service.token)" http://127.0.0.1:7851/v1/shutdown
```

验的是：`hosts/battled/main_test.go` 的 `TestBattledDrainsBeforeItExits`（两个 bot 打 20000 tick 的一局，
`POST /v1/shutdown` 之后开房 503、两秒内不许退、结算报出去之后才以 0 退出、最后一行 `shutdown` 在
`room 7 ended` 之后）和 `TestBattledAbortsRoomsThatOutliveTheShutdownGrace`（`-shutdown-grace 1s`：退出码 0、
没有结算、日志说 `room(s) aborted`）；`hosts/battled/grpc_test.go` 的 `TestABattleThatIsDrainingRefusesStartBattleOverGRPC`
（收场中 `StartBattle` 是 `Unavailable`，`ListRooms` / `AbortBattle` 照常，最后一局收掉进程以 0 退出）。
**CI 第 62 次运行（2026-12-20）抓到一条竞态**：那条测试的 `AbortBattle` 叫停的是最后一个局，局的 `OnDone`
让 `drain` 立刻返回，`gs.Stop()` 抢在回包写出去之前掐了连接 —— 客户端拿到 `Unavailable EOF`（Ubuntu 上
跑得快才撞得上，本机 61 次都没撞过）。现在 gRPC 那边是 `GracefulStop`：不再接新连接，等手上的请求答完
再关，5 秒还没答完才硬停（和控制接口那边的 `Shutdown` + 5 秒同一个意思）。验的是
`TestGRPCStopLetsAnInFlightRPCFinish`（处理函数卡住不回时 `stopGRPC` 不许返回，放行后客户端拿到 `[7]`、
`stopGRPC` 才返回；硬停那一版红在"stop returned while an RPC was still being handled"）和
`TestGRPCStopGivesUpOnAnRPCThatNeverAnswers`（处理函数永远不回时按时硬停，客户端那边是一次失败；硬停之后
不等 `GracefulStop` 的那个 goroutine —— 它卡在 `handlersWG.Wait()` 上）。**第 71 次运行（2026-12-20 UTC）红在
这条上**：硬停原来调 `gs.Stop()`，而 grpc-go 的 `stop()` 是握着服务器的锁等处理函数回来的（`handlersWG.Wait()`
在 `s.mu` 里面）—— `GracefulStop` 等连接都收完之后，`Stop()` 就永远卡在拿锁上，谁先拿到锁看调度，所以是
偶发的。现在硬停由我们自己掐断每一条连接（`trackedListener` 记下 listener 接进来的连接），**不调 `Stop()`**；
确定性的那条是 `TestGRPCStopGivesUpAfterTheClientHungUp`（客户端先挂断、处理函数还没回：`GracefulStop` 没有
连接可等，直接握着锁等处理函数 —— 这时 `Stop()` 必死），先红后绿。变异 4 条（`target/hv/mut-grpcstop.py`）
全红：`GracefulStop` 换成硬停、兜底里不掐连接、掐完还等 `<-done`、掐完再调 `Stop()`。
变异 5 条全红：收场后开房不拒、收场就把局叫停、不数开着的局、宽限永远不到、gRPC 那边映射成 `FailedPrecondition`。
**中途抓到的**：第一版在收场一开始就关游戏端口和控制接口 —— 开局刚拉起的 bot 还没连上就再也连不上，局停在
tick 0 直到宽限到、被叫停；而且控制接口一关，编排器看不到局在收、也没法叫停。改成两个端口都留到最后一个局
收完。**信号那一路**（2026-12-21 补的）：`TestSIGTERMDrainsBeforeItExits`（给真进程发 SIGTERM：开房 503、局打完、
结算报出去、以 0 退出）和 `TestASecondSIGTERMExitsAtOnce`（宽限里第二个 SIGTERM 立刻把进程带走：退出状态是"死于
SIGTERM"，局不结算）；席位用 roomcli 坐（`roomcliFiller`，不要 bot），Windows 上发不了信号所以那里跳过，本机 WSL 里绿。
变异两条全红（`target/hv/mut-signal.py`）：信号那条 goroutine 永远等不到、第一个信号之后不 `stop()`。
**收场时重连**（2026-12-21，`TestAResumedClientIsLetBackInWhileBattledIsDraining`）：roomcli 带 `-rejoin-at 100`，在第 100 tick
断开再重连，SIGTERM 赶在它前面；房间里要有"seat 0 resumed at tick"且在"shutdown  signal"之后，局照常打完、结算、以 0 退出
（WSL 里 15.3 秒）。变异 `target/hv/mut-resume.py` 两条全红：收场一开始就关游戏端口、收场中来的新连接一律关掉。
**结算卡住时收场不挂**（2026-12-21，`TestBattledExitsWhenASettleNeverAnswers`）：替身 apid 收下结算请求永远不答
（`hangingApid`）；`POST /v1/shutdown` 之后进程照样以 0 退出（`-shutdown-grace 2s`：宽限到、叫停、再等 2 秒就走，
本机 7.3 秒），日志说 `some settle(s) still pending after another 2s — leaving them to the reconcile loop`。
修复前这条红在"battled is stuck in shutdown"：`drain` 在 `roomCancel` 之后无限期等 `live` 数到零，而结算卡在
一次没有超时的 POST 上（`http.DefaultClient`）。两处都改了：`roomutil.PostOutcome` 的每一次 POST 最多等
`settleTimeout`（5 秒；`TestPostOutcomeGivesUpOnAnAnswerThatNeverComes` 把它调到 100 毫秒，照样 6 次 5 段退避），
`drain` 叫停之后再等一个宽限就有上限。roomd 那边一局一进程，`Settle` 是在 `main` 里同步调的 —— 它靠的就是
那个超时。变异 `target/hv/mut-hanging-settle.py` 三条全红：叫停之后无限期等、走的时候不说有局没结算、结算的
POST 没有超时（最后这条只有单元测试红；battled 那条靠 `drain` 的上限照样绿）。
**没验的**：~~收场中断线重连（resume）没有专门的测试~~（✅ 上面那条）；几个局同时收没试过；
~~结算慢过宽限没试过~~（✅ 上面「结算卡住时收场不挂」）；
~~`-race` 没跑~~（✅ 本机全绿，CI 的闸表作业从第 69 次运行起对 `hosts/battled` 跑 `-race`）。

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
恰好一个号）。**PG 那一份在 CI 里跑，也在开发机上跑**：`scripts/pg-local.sh` 起一个便携版的
PostgreSQL 17（2026-12-18 起；之前开发机上不装 PG，PG 那一份只在 CI 里跑），默认先清库再
`go test`、跑完关掉；`gates` 模式让闸表第 32–37 条的 gated 连它（`GATED_DB`，本机 42 条全过）。
CI 里 `GATED_REQUIRE_PG=1` 让它缺席时判失败，不是跳过。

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
`ON CONFLICT`、去掉 `expires_at > $2`）现在 `scripts/pg-local.sh` 在本机也够得着，但这两条变异
还没有在上面跑过。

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
go run ./hosts/apid -db postgres://… -reconcile     # 对账：SUM(流水) == 余额；开着超过 1 小时还停在 running 的对局也列出来，退 1
go run ./hosts/apid -db postgres://… -reconcile -record-dir <matchd 的 -record-dir>   # 其中带录像的从录像重新结算
go run ./hosts/apid -db postgres://… -reconcile -record-dir … -reconcile-abort         # 找过录像目录而没有录像的标成 aborted
go run ./hosts/apid -db postgres://… -reconcile-every 10m -record-dir … -reconcile-abort # 服务进程里每 10 分钟对一次账
```

- 表在 `svc/pgschema/schema/002_economy.sql`，和 gated 的账号表是**同一条迁移序列**
  （`player_currency REFERENCES player`，§20.3）
- 购买：第一句是幂等闸门（`ON CONFLICT DO NOTHING`，同一个键第二次什么都不做）；
  扣款是条件 UPDATE（`WHERE 余额 + delta >= 0`，兼做余额检查，没有先读后写）；扣钱和
  发货在一个事务里
- 商城只卖 `gems → coins`；`coins → gems` 永久禁止（§20.1），`TestNoSkuSellsGemsForCoins` 守着
- `/v1/dev/iap` 是真钱入口的替身：真的收据校验要 Steam 平台，现在直接信任调用方
- **探活 / 探就绪**（2026-12-21 起）：`GET /v1/health` 不要凭据，回 `{"ok":true,"db":"ok","uptime_s":N}`；库不答
  （2 秒内）回 503 `{"ok":false,"db":"down: …"}` —— 负载均衡据此停止把人送过来，探活的那一边不会跟着库一起挂。
  gated 有同一条（`-dev` 没有库，`db` 是 `none`）。验的是各自的 `TestHealthSaysWhether…Answers`（真库、连不上的、
  永远不答的）和 matchd 链路里"等 gated / apid 起来"的那两处（两个真进程都要答 200）；变异 `target/hv/mut-health.py` 五条全红。

**要 PG 的测试在 CI 里和本机都跑**（本机 `scripts/pg-local.sh`，2026-12-18 起；两边 `PG_REQUIRED=1`
让缺席判失败）。apid 的 **HTTP 这一层**不需要 PG（`hosts/apid/main_test.go`，
2026-12-18）：`server` 只依赖一个 `economy` 接口（钱包、购买、收据、装饰物、战绩、开局、结算），
测试换成假的 —— 每个接口的参数怎么解析、经济库的每一种结果回什么码（401 / 400 / 402 /
404 / 405 / 409 / 500，重复的幂等键回 200 `duplicate`），本机就跑；拆掉凭据比对、让重复开局
不回 409、让结算出错不回 400、把 tick 或席位顺序报错，它都红。戴上 / 戴着的两条（`POST /v1/cosmetic/wear?id=`、
`GET /v1/cosmetic/worn`，2026-12-21）也在同一张表里：少了 id 400、没有 / 不卖 404、存储坏了 500，
玩家和 id 原样交给经济库（`WearCosmetic 5 hat_party` / `Worn 5`）。名册的两条（2026-12-21）也在同一张表里：
`POST /v1/battle/start` 多了 `worn=`（一席一项、一项里 id 用 `:` 连；少一项、多一项、id 带空格都是 400），`GET /v1/battle/roster?battle=`
一席一行 `<席位> <账号> <id,id… | ->`（POST 405、对局号不对 400、不是自己的局 404、存储坏了 500）。变异
`target/hv/mut-apid-roster.py` 三条全红（不查是不是这一局的人、id 不查格式、`worn` 丢了不交给经济库）。

**对局结算**（OVERVIEW §17.9）：`matchd -api URL` 开局前在 apid 插一行
`battle_record`（`running`，2026-12-21 起连每个席位**开局那刻戴着什么**一起记 —— `worn`，见下面「装饰物」），
并把 `-battle-id` / `-settle` 交给房间；房间收场后把
事实（谁赢了、第几 tick、终局哈希）POST 给 apid，失败退避重试。结算事务的第一句是
`UPDATE battle_record SET status = 'settled' WHERE status = 'running'` —— 只会成功一次，
所以重试安全；发金币（赢 30、输 / 平 10、bot 不拿）和写流水在同一个事务里。
§17.9 的房间 → 结算是一条 Redis Stream，这里是 roomd 直接 POST —— 替身。

**对账**（§17.9 第 6 步，2026-12-18）：`apid -reconcile` 原来只对钱包（`SUM(流水) == 余额`），
现在也找**开着超过 `-reconcile-age`（默认 1 小时）还停在 `running` 的对局**（`econ.RunningBattles`）：
带着 `-record-dir`（matchd 的录像目录）时，有 `<battle>.wrpl` 的从录像里重新算出三个事实
（`worms.ReplayOutcome`：读头部里的剧本、地图种子、内容块，一帧一帧喂给 sim，`GameOver` 那条事件
给赢家，最后核对终局哈希和头部记的一致），再走房间本来要走的那条结算事务 —— 它是幂等的，所以
"查列表和结算之间它自己结掉了"无害；没有录像、或者录像放不出来（文件坏了、和录它的 sim 不是同一个
版本、哈希对不上）的打印出来、交给人，退出码 1。sim 只在真有录像要放的时候才编译（`-wasm`）。
**没有录像的**（房间连同它所在的机器一起没了，没有结果可算）：带上 `-reconcile-abort` 时标成
`aborted`（迁移 `006_battle_aborted.sql`，`status` 多了这一个值）—— 不发金币、不动等级分、不记
战绩，之后再报结果也不结算（和 `Settle` 同一个闸门 `WHERE status = 'running'`）；没给 `-record-dir`
时根本没找过录像，不算"没有"，不标。汇总行是 `reconcile N running battles: S settled, A aborted,
U unresolved`，标掉的算处理过了。**定时跑**（2026-12-18）：`apid -reconcile-every 10m` 让服务进程自己
每 10 分钟跑一遍同样的对账（用同一组 `-record-dir` / `-reconcile-age` / `-reconcile-abort`），报告记进
日志（`reconcile RUNNING …` / `SETTLED` / `ABORTED` 一行一条）；一轮出错只记一行 `WARNING`、不停，
有钱包不符或有没解决的对局也记 `WARNING`，干净的一轮记一行普通的。定时跑要默认开、隔多久，是上线时的
运维决定。

这条链路的**接线**由 `hosts/matchd/settle_test.go` 端到端地验（2026-12-18）：gated + matchd +
roomd + bot-seat + roomcli 五个真进程打完一局。`TestMatchSettlesThroughApid` 用一个 `httptest`
的替身当 apid，核对开局之前正好一次 `/v1/battle/start`（`players=<登录的人>,0`）、收场之后
正好一次 `/v1/battle/settle`（battle id 相同，赢家和 tick 是房间的，终局哈希和客户端独立算
出来的一样）—— 本机和 CI 都跑，拆掉 roomd 的上报、matchd 的开局记录、或把哈希报错，它都红。
名册那一段（2026-12-21）是 `hosts/matchd/roster_test.go` 两条：`TestMatchCarriesWhatEachSeatWore`（替身 apid
记下开局前 matchd 替每个席位问的 `GET /v1/cosmetic/worn` 和 `POST /v1/battle/start?…&worn=hat_party:grave_cross,`，
排队的回答里带 `battle`，roomcli 打出 `client   roster battle …: 0=<账号>:hat_party,grave_cross 1=0:-`）和
`TestAMissingWornAnswerDoesNotBlockTheMatch`（替身回 500：matchd 日志里一行 `worn     account N: …`、`worn=` 是空的、
名册照拿、局照打）。
`TestSettlementReachesTheDatabase` 换成真的 apid + PostgreSQL（gated 也连这个库），再去库里看
那一行 'settled'、赢家的金币和一条流水 —— 要 PG（CI，本机 `scripts/pg-local.sh`）。
`TestBattledSettlementReachesTheDatabase`（2026-12-21）把同一条链路换成 battled（gated + apid +
battled + matchd + roomcli：matchd 带 `-api`，所以 battled 要带 `-record-dir` 录下每一局）：收场后
battled 的日志里有 `settle <battle>: settled (winner seat N)`、N 和客户端看到的一样，库里那一行和
流水由同一个 `settledInDatabase` 核对，录像落在 `-record-dir` 里。三处变异各红一次：matchd 开局时
不带 settle 地址（battled 回 400 "battle_id and settle go together"）、matchd 不先向 apid 记这一局
（"battled never settled through apid"）、battled 收场不结算（同上）。重试那条
路也量了（2026-12-18）：替身第一次回 503 时 roomd 隔 1 秒用同样的事实再报一次、回 4xx 时不
重试（同在 `hosts/matchd/settle_test.go`）；六次都失败时间隔 1、2、4、8、16 秒、最后一次
之后不再等（`hosts/internal/roomutil/settle_test.go`，等待换成只记时间的，一瞬间跑完；2026-12-18 写，
2026-12-20 跟着结算上报一起从 roomd 抽到 `roomutil`，battled 用的是同一份）。
几个局同时开、同时收（2026-12-21）：`TestMatchdRunsSeveralRoomsAtOnce` 让 8 个 roomcli 几乎同时排队，凑成 4 局
两个人一局各自打完、各自结算 —— 替身收到的 start 和 settle 一样多、局号互不相同、每个人恰好在一局里且席位对得上、
每局报上来的赢家 / tick / 哈希和那一局里两个客户端看到的一致、几个房间的输出同时转发进 matchd 的日志时收场那一行
还是完整的、房间都以 `exit 0` 关掉（本机 8.9 秒；两个真人按 golden 脚本打的那一局不会自己结束，所以这条把 `-ticks`
调到 1,200）。变异 `target/hv/mut-rooms.py` 三条全红（端口不发号、局号不带房间号、开房只给第一个人席位）。
`TestMatchdRunsSeveralRoomsAtOnceOnBattled` 是同一件事换成正式的形状（一个真的 battled + `matchd -battle http://…`）：
同一套核对，再加"battled 开了正好那么多房间、都结算之后它的房间表空了"（本机 10.7 秒）；变异
`target/hv/mut-rooms-battled.py` 三条全红（开局请求都报 1 号房、不带服务凭据、battled 只结算 1 号房）。
录像本身也在验（2026-12-18）：`TestReplayYieldsTheRoomsFacts` 把 roomd 录下的那份 `.wrpl` 用
`worms.ReplayOutcome` 在另一个实例上放一遍，三个事实和房间报给 apid 的相同（本机绿；"不看
`GameOver` 事件"、"不核对头部哈希"两处变异各红一次）；`hosts/apid/reconcile_test.go` 用假的经济库
和一份真 sim 录的 0 帧录像验对账的报告和退出码（"不去结算"的变异红过一次）；
`TestReconcileSettlesAStuckBattleFromItsReplay` 是对账的端到端：真 apid + PG 里开着两局不结（一局有
录像、一局没有），`apid -reconcile -record-dir` 把有录像的那局从录像结算掉（库里那一行的赢家、tick、
哈希是录像里的，赢家拿到金币），没录像的只报出来、退 1，再对账一次金币不变；带上
`-reconcile-abort` 那一局标成 `aborted`（金币不变、退 0、晚到的结果回 `already settled`）—— 要 PG
（CI，本机 `scripts/pg-local.sh`）。`TestReconcileAbortsBattlesWithoutAReplay`（假的经济库；"不去标"的变异红过一次）和
`TestAbortedBattlePaysNothing`（`svc/econ`，PG：不发金币、不记战绩，结算过的不能标、标过的不能再
结算）盖着标 aborted 这一步。定时跑：`TestReconcileRunReportsBothHalves`（一遍完整的对账先列钱包不符、
再列对局）、`TestReconcileLoopKeepsGoing`（出错的一轮不停、三种日志行、ctx 结束就停；"出错就停"的变异
红过一次）在本机跑；`TestReconcileLoopSettlesAndAbortsStuckBattles` 是它的接线（真 apid 带
`-reconcile-every 1s -reconcile-abort` 起着，两局卡住的对局被定时的那一轮一个结算、一个标 aborted）——
要 PG（CI，本机 `scripts/pg-local.sh`）。2026-12-18 它第一次跑（CI 第 50 次运行、本机第一次用 PG）
红了两处：链路里 apid 没带 `-record-dir`，断言把 aborted 那一行的空列当数字读；都修了。
**等级分和战绩**（`005_rating.sql`、`svc/econ/rating.go`）：结算事务里同时更新
`player_rating`（Elo，K = 32，起始 1000）并给每个真人写一行 `player_battle_stats`。
**只有全员是真人的局计分** —— bot 填过席位的局不动 MMR（否则刷 bot 就能刷分），但战绩
照样记（`rated = false`）。`GET /v1/profile` 返回 `mmr` / `games` / `wins`。读分用
`FOR UPDATE`：同一个人的两局同时结算时，后一局读到的是前一局之后的分。
**战绩**（`GET /v1/matches`，2026-12-21）：apid 多一条接口，带会话，回这个玩家最近的局，新到旧，
`?limit=N`（默认 20，最多 100）。一行一局：`battle <id> <status> <result> <seat> <players> <started> <ended> <end_tick>`
—— `status` 是库里的三种（running / settled / aborted），`result` 是对这个人来说的（ongoing / win / loss / draw / aborted），
`seat` 是他坐的席位，`players` 按席位列号码（0 = bot），时间是 UTC，没结束 / 没 tick 的是 `-`。**中止的那一局也在里面**：
没有通知系统，这是玩家知道"那局没算"的唯一途径（§17.9 第 6 步的后续）。按玩家找对局走
`007_battle_record_player.sql` 的 GIN 索引（`player_ids @> ARRAY[pid]`）。单元：apid 的
`TestMatchesListsThePlayersBattles`（假的经济库：三种状态、输 / 赢 / 平、默认 limit）和 `TestSessionEndpointsAnswers`
多出的五行；`svc/econ` 的 `TestMatchesListsAPlayersBattles`（PG：顺序、席位、中止的和还在打的都在、limit、没打过的人为空）；
端到端 `TestSettlementReachesTheDatabase` 打完一局后用新会话问战绩，第一行就是那一局（要 PG）。变异
`target/hv/mut-matches.py` 六条全红（胜负算反、不看 limit、顺序倒了、默认 limit 错、SQL 排序反、按玩家找的条件错）。
C# 客户端 2026-12-21 起有了这三条的调用（`GateClient.Profile / Matches / FetchReplay`，冒烟 `NetBridgeSmoke -api`
打完之后问一遍；见上面「Unity 场景里的壳」），放录像的也有了（`ReplayPlayer`，冒烟 `NetBridgeSmoke -play-replay`，
放完比终局哈希），场景里显示战绩、局数、录像的个人页还没画。商城的两条同日也有了（`GateClient.Catalog / Buy`：目录
一行一件解析成 `CatalogItem`，买是带 `Idempotency-Key` 的 POST，被拒是 `GateRefusedException`；冒烟 `-api` 打完之后
打目录、买第一件还没有的 —— 新账号 40 金币买不起，所以那一行是 `client   bought grave_cross refused: 402 …`，
对着替身 apid 是 `coins=140 gems=20`）。变异 `target/hv/mut-csharp-shop.py` 五条全红（键的头改名、目录读错接口、
`owned` 永远 false、冒烟把 owned 打成 `-`、钱包两栏对调）；没盖的：回答里没有钱包行的 400 / `duplicate` 那条
（`WireException`）没有 C# 测试。戴上的两条也同日有了（`GateClient.Worn / Wear`：一行一个 id 解析成 `string[]`；
冒烟接着打 `client   worn 1 hat_party`、把刚买的那件戴上 `client   wearing hat_party grave_cross`，替身 apid 记下
`GET /v1/cosmetic/worn?` 和 `POST /v1/cosmetic/wear?id=grave_cross`；真 apid 那条是新账号买不起 → `client   worn 0`、
`client   wearing nothing: nothing is owned`）。变异 `target/hv/mut-csharp-wear.py` 两条全红（戴已有的而不是刚买的、
`Worn` 回空）。名册的那条（`GateClient.Roster`：冒烟打 `client   roster 2 seats`、`client   roster   seat 0 player N wears hat_party,grave_cross`、
`seat 1 player 0 wears -`，替身 apid 记下第九条路径 `/v1/battle/roster?battle=b…`；真 apid 那条里 matchd 真的替这个账号问了
`/v1/cosmetic/worn`、`worn=` 真的进了库、名册真的是 apid 从库里读出来的）变异 `target/hv/mut-csharp-roster.py` 两条全红
（排队的回答里不读 `battle`、戴着的打成 `-`）。场景里的那一块 2026-12-21 起有了：Unity 壳的商城面板（`ShopPanel`，钱包 +
目录 + 买 + 戴，被拒留在面板上）和个人页（战绩、局数、最近几局，点一局看它的录像）2026-12-21 起有了（见上面「Unity 场景里的壳」）。

**录像**（`GET /v1/replay?battle=ID`，2026-12-21）：战绩的下一半 —— 带会话，拿自己打过的那一局收场时录下的
`.wrpl`（`sim-dev --replay`、`roomcli -replay`、C# 的 `ReplayPlayer` 放得出来），字节和 matchd / battled 落在 `-record-dir` 里的一样。
apid 先问库这一局里坐了谁（`BattlePlayers`）：不在任何一个席位上、或者库里没有这一局，都是同一句 `404 no such battle`
（不给探测的人区分"没有"和"不是你的"）；没配 `-record-dir` 的主机回 `404 replays are not kept on this host`；配了但文件
不在回 `404 no replay for this battle`。`battle` 直接拼成文件名，所以只认 `^[A-Za-z0-9_-]{1,64}$`（否则 400）。200 时
`application/octet-stream`，`Content-Disposition: attachment; filename="<battle>.wrpl"`。单元：apid 的
`TestReplayHandsOverOnesOwnRecording`（假的经济库；`svc/econ` 的 `TestBattlePlayersNamesTheSeats` 要 PG）；端到端
`TestSettlementReachesTheDatabase` 打完一局后用同一个会话要录像，和落盘的文件逐字节相同（要 PG）；battled 那条链路
（`TestBattledSettlementReachesTheDatabase`）末尾也验一遍。变异
`target/hv/mut-replay.py` 八条全红（陌生人照给、不查 id、没目录也读、不认识的局不回 404、文件名不对、少了
Content-Disposition、econ 把"没开过"回成别的错、席位全写成 0）。
手上取录像的命令：`roomcli -signin NAME -fetch-replay BATTLE [-api http://127.0.0.1:7960] [-o FILE] [-play]` —— 不打局、
不带 `-play` 时也不装 wasm，登录拿会话、向 apid 要、字节原样写进 FILE（默认 `BATTLE.wrpl`）；apid 不给（不是自己的局、这台机器
不留录像）就把它的话打出来、退 2。`-play`（2026-12-22）落盘之后接着像 `-replay FILE` 那样放一遍（`-archive` / `-expect` 照样可用，
以前要再跑一次）；闸 `TestFetchReplayPlays`（apid 和 gate 都是替身，放的是 `testdata/golden.wrpl`）。端到端测试末尾就有这一段（拿到的和 matchd 落盘的相同；带 `-play -expect <房间报的哈希>` 再取一次要放到同一个哈希；`no-such-battle` 退 2；真 gated / apid / PG，`TestSettlementReachesTheDatabase`）；变异
`target/hv/mut-roomcli-replay.py` 四条全红（不带会话、拒了也当成功、拒了不说原话、只写一半）。
`roomcli -replay FILE -at N`（2026-12-22）只放到第 N tick 就停，打一行 `replay   stopped at tick N  hash=0x…`，
再每队一行 `replay   worms  t0: s0 100hp@(113,343) …`（活着的那几只、各自的位置和血量；读的是 `sim_render_view` 给出去的投影，
宿主不自己数），不出 `hash … OK` 那一行、不比头部的期望哈希：查分叉用 —— 两边各自在自己的录像上 `-at` 同一个 tick，第一个对不上的 N 就是出事的那一拍。
`N` 等于总 tick 数时哈希就是终局的那个；超范围的在装 wasm **之前**就拒（`-at 1989 is beyond the recording's 1988 ticks`，退 2）。
闸 `TestReplayStopsAtAGivenTick`：`-at 0` / `500` / `1000`（= golden 整局的哈希）/ `1001`（拒）；`-at 0` 每队血量
满（100 × 只数）、`-at 500` 总血比开局少（把"活着的"筛反了试过，红在 team 2 starts with 0 hp）。wasm 那头新开了两个口：
`sim_replay_open_with_content`（`open_checked`：验证 + 放到 tick 0）和 `sim_replay_drive_until`（和整局回放、golden、重连同一条
`sim::replay::drive`，只是 `until` 不同）。变异两条都红：`drive` 多走一 tick（`-at 0 stopped at tick 1`）；`open_checked` 的拒绝
改成放行（新加的"头部 `content_hash` 翻一位、`-at 0` 要 FAIL 退 1"那一段 —— 这条变异原本全绿，`ReplayOpen` 的失败路径没有闸）。
`drive` 只认 `until`、不在录像末尾停，越界是调用方的事（roomcli 先查 `at ≤ tick_count`）；把 `until` 换成 `u32::MAX` 那条变异是挂死，不算。
窗口版是 `sim-dev --fetch-replay BATTLE --name alice [-o FILE]`（下面「开发窗口里拿一局的录像回来看」）：
同样登录、拿字节、落盘，然后直接像 `--replay` 那样打开。
录像目录的留量：matchd / battled 的 `-record-keep 72h`（要和 `-record-dir` 一起给；默认 0 = 不删）：进程起来先扫一遍、
之后每这么久一次，删掉目录顶层上修改时间比它老的 `*.wrpl`（别的不碰；正在写的不会被当成老的）；删掉了才写一行
`record  sweep …`。别给得比对账的 `-reconcile-age` 短。测试：roomutil 的 `TestSweepReplaysDeletesOnlyOldRecordings` /
`TestKeepReplaysSweepsUntilCanceled`，两个宿主各一条"起来扫一遍"的进程级测试；变异 `target/hv/mut-sweep.py` 八条全红。

**§20.10 的配对验证**（`scripts/econ-pairs.sh`，2026-12-21；CI 的闸表作业每次都跑，本机
`scripts/pg-local.sh pairs`）："一个永远通过的测试和没有测试是一回事" —— 脚本把机制一处一处拆掉，
只跑和它配对的那条测试，**必须变红**，再把源码还原；开头先在没改过的源码上跑一遍同样的测试
（那一遍不绿，后面的红说明不了什么），每条之间把库清空（上一条留下的行不能让下一条莫名其妙地红，
`Reconcile` 看的是全库）。十四条全红（十三条 + 后来补的 E8）：E1 去掉条件 UPDATE 的 `AND 余额 + delta >= 0` →
`TestConcurrentPurchase` 红（49 路撞到表上的 `CHECK (gems >= 0)`，错误不是 `ErrInsufficient`——
条件 UPDATE 没了，最后一道机制顶上来，测试分得清这两种红）；E2 / E3 去掉订单、收据的
`ON CONFLICT DO NOTHING` → `TestDuplicateDelivery` 红（变成唯一约束错误，不是 `ErrDuplicate`）；
E4 不写流水 → `TestReconcileAfterWorkload` 红（9 个钱包的余额和流水不符）；E5 结算闸门去掉
`WHERE status = 'running'` → `TestSettleOnce` 红（第二次结算撞到 `player_battle_stats` 的主键）；
E6 bot 席位也发金币 → 外键错；E7 买过的还能买 → `TestBuyCosmetic` 红；A1 对账循环出错就停、
A2 有不符不记 WARNING → `TestReconcileLoopKeepsGoing` 红；A3 没录像的不标 aborted、A4 放不出来
的录像也拿去结算 → 各自的测试红；A5 `-allow-dev-iap` 不看、A6 没带幂等键的购买不拒 →
`TestSessionEndpointsAnswers` 红；E8 有 bot 的局也计分（`rate()` 里"只有全员真人"那一段去掉）→
`TestSettleRates` 红在"a win against a bot moved MMR"（2026-12-21 补的，第 14 条）。一条没红（全绿、模式没命中、改完编不过）脚本退 1 —— 这两条路也
试过（一个命中不了的模式、一个配错了对的测试，各退 1 一次）。写的时候踩到的：开发机上 git 检出的
是 CRLF，perl 模式里的 `\n` 要写成 `\r?\n`，不然整份文件的行尾混了、`git diff` 成了整份文件；
E4 的替换要带 `$1::bigint` 这样的类型标注，不然 pgx 推不出参数类型、每一条购买都报错 —— 红是红了，
但红的原因不对。清库原来是 `psql`，2026-12-21 改成 `scripts/pgreset.go`（一个 `go run` 的小程序，
`//go:build ignore`，不进任何包）：GitHub 的 ubuntu-26.04 镜像里有 PostgreSQL 18.7，但 GitLab 的
`golang:1.25-bookworm` 镜像里没有 `psql` —— 改完之后两边的 CI 都跑这一步（GitLab 那份接在闸表之后；
它那边跑没跑过还没看过）。本机 `scripts/pg-local.sh pairs` 用 Go 这一版：13 条全红、退 0；连不上库的
时候报 "cannot reset the database at …"、退 2，被改的文件都还原。

### 待验证（"先快速开发、验证靠后"欠下的）

- [x] 第一次 CI：`svc/econ` 的三条 PG 测试（并发扣款 / 重复投递 / 对账）——
      2026-11-30 在 GitHub Actions 上第一次跑，绿（run 46422454543）
- [x] ~~等级分：`TestSettleRates` 要 PG（CI 和本机 `scripts/pg-local.sh` 都跑；`TestElo` 不用 PG）~~（✅ 2026-12-21 对账：
      CI 的闸表作业每次都跑它 —— `PG_REQUIRED=1`，没有 `PG_TEST_URL` 是失败不是跳过（`svc/pgschema.TestURL`）；第 131 次运行
      `svc/econ` 绿。本机 `scripts/pg-local.sh` 也跑；`TestElo` 不用 PG）
- [x] 对局结算：端到端那条链路有了 `hosts/matchd/settle_test.go`（2026-12-18；替身 apid 的
      那条本机绿，三处变异各红一次）；真 apid + PostgreSQL 的 `TestSettlementReachesTheDatabase`
      第 43 次运行在 CI 里过了，2026-12-18 起本机 `scripts/pg-local.sh` 也跑（绿）
- [x] 对账和标 aborted：PG 那四条（`TestRunningBattles`、`TestReconciledBattleSettlesOnce`、
      `TestAbortedBattlePaysNothing`、`TestReconcileSettlesAStuckBattleFromItsReplay`）和迁移 `006` ——
      2026-12-18 第 48 次运行在 CI 里过了（第 47 次红在 `RunningBattles` 的 SQL 少引号，已修）；同日起本机
      `scripts/pg-local.sh` 也跑
- [ ] 对账定时跑：接线的端到端 `TestReconcileLoopSettlesAndAbortsStuckBattles` 要 PG（本机
      `scripts/pg-local.sh` 绿；~~CI 第 50 次运行红在它的接线，已修，等下一次推送~~ ✅ 修好之后 CI 里一直绿，
      第 70 / 72 / 73 / 75 次运行的闸表作业都经过了它）；
      `-reconcile-every` 没有在真跑的服务里开着看过（每轮的耗时、日志量都没量）；
      `-reconcile-age` 和一局最长多久的关系没量
- [x] §20.10 的配对验证：~~拆掉条件 UPDATE（TOCTOU）、拆掉幂等闸门、拆掉写流水，
      对应的测试必须变红 —— 计划是做成 CI 里每次都跑的 `scripts/econ-pairs.sh`~~（✅ 2026-12-21
      `scripts/econ-pairs.sh`，十四条全红，见上面；CI 的闸表作业在 `-race` 之后多这一步：第 72 次运行是它第一次真跑
      （13 条全红，14 秒），第 75 次运行 14 条全红、含 E8；GitLab 那边接上了但还没跑过）
- [x] `apid` 的 HTTP 层：`hosts/apid/main_test.go`（2026-12-18，假的经济库，本机跑，五处变异
      各红一次）；它和真的经济库接在一起由 `hosts/matchd/settle_test.go` 在 CI 里验
- [ ] 多房间 battle（`core.Battle` + `battled`，2026-12-18 / 20）：优雅收场 2026-12-21 有了（上面
      「battled 优雅收场」；~~SIGTERM / 第二个 Ctrl-C 没在测试里发过~~（✅ 同日 `TestSIGTERMDrainsBeforeItExits` /
      `TestASecondSIGTERMExitsAtOnce`，信号真发给子进程、Windows 上跳过，本机 WSL 里绿，变异两条全红 `target/hv/mut-signal.py`））；
      ~~`-race` 没在 `hosts/battled` 上跑过~~（✅ 2026-12-21 本机对 `core/... worms/... hosts/... svc/...` 全绿；
      CI 的闸表作业从同日起对 `worms` / `hosts/battled` / `hosts/internal/taskqueue` 跑 `-race`）；
      ~~控制接口的 401 / 409 / 录像名默认成对局号这三条只见过绿，没做变异~~（✅ 2026-12-21 三处变异各红一次
      （`target/hv/mut-battled-control.py`）；顺带发现 `Abort` 叫停两次只算一次的闸门在那条控制测试里看不到 —— 叫停之后
      房间几微秒就收场，拆掉闸门照样绿 —— 补了 `worms/battle_test.go` 的 `TestBattleAbortCountsOnce`，用卡住的时钟
      按住那段窗口，拆掉闸门红在"a second Abort of room 7 said it aborted something"；它的第一版在 CI 第 74 次运行里
      被 `-race` 抓到自己的一条竞争 —— 客户端 goroutine 没等就返回、sim 实例被 `t.Cleanup` 关掉时还在被读 —— 现在等它退出
      再返回，第 75 次运行全绿）；~~真 apid + PostgreSQL
      的结算链路（`TestSettlementReachesTheDatabase`）还是走 roomd，没有走 battled 的版本~~（✅ 2026-12-21
      `TestBattledSettlementReachesTheDatabase`，见上面「结算」）；
- [x] ~~迁移搬家（`hosts/gated/schema` → `svc/pgschema`）之后没重跑闸表（本机闸表用内存
      存储，不经过它；CI 的闸表会经过）~~（✅ CI 的闸表作业每次都经过它：第 70 / 72 / 73 / 75 次运行 43 条全过）
- [x] §20.10 的 bitset 闸：`scripts/append-only.sh`，CI 的 lint job 里跑（见下面「装饰物」）
- [ ] 装饰物：~~`TestBuyCosmetic` / `TestWearCosmetic` 要 PG（CI 和本机都跑）~~（✅ 2026-12-21 对账：和 `TestSettleRates` 同一个
      包、同一条机制，CI 第 131 次运行 `svc/econ` 绿）；~~`append-only.sh` 在 GitLab 的默认克隆深度（20）
      之外的那种推送会因为拿不到基准提交而红 —— 那是"失败而不是跳过"，但还没在 CI 上验过~~（✅ 2026-12-21 对账：GitHub 的 lint 作业
      用 `fetch-depth: 0` 拿全历史、基准是 `${{ github.event.before }}`，第 139 次运行的日志里有 `append-only: content/cosmetics.txt
      5 → 5 ids, the old ones untouched  OK`；GitLab 那边不再推，浅克隆红的那一支不用再等）

### 装饰物（§20.6）

```bash
curl -H "Authorization: Session $S" http://127.0.0.1:7960/v1/cosmetics
curl -H "Authorization: Session $S" http://127.0.0.1:7960/v1/catalog
curl -X POST -H "Authorization: Session $S" -H 'Idempotency-Key: h1' 'http://127.0.0.1:7960/v1/cosmetic/buy?id=hat_party'
curl -X POST -H "Authorization: Session $S" 'http://127.0.0.1:7960/v1/cosmetic/wear?id=hat_party'  # 戴上，回戴着的一览
curl -H "Authorization: Session $S" http://127.0.0.1:7960/v1/cosmetic/worn                       # 一行一个 id
curl -H "Authorization: Session $S" 'http://127.0.0.1:7960/v1/battle/roster?battle=b1797831654-1-8279bdc0873a'  # 这一局每个席位开局时戴的
```

- id 表在 `content/cosmetics.txt`（一行一个），**行号就是 bit 下标**；拥有什么存成
  `player_cosmetic.owned` 一个 `BYTEA` bitset —— 一次读、一个列（§20.6）
- **目录** `GET /v1/catalog`（2026-12-21）：一行一件 `id price owned`，按 id 排序，`owned` 是
  `0` / `1` —— 价钱表里有的都在，这个玩家有没有跟在后面。开发窗口用它看商城
  （`sim-dev --shop`，下面）；Unity 的商店界面也读它
- **戴上** `POST /v1/cosmetic/wear?id=ID`、**戴着什么** `GET /v1/cosmetic/worn`（2026-12-21）：
  戴的存成第二个 bitset `player_cosmetic.worn`（迁移 `008_cosmetic_worn.sql`），只能戴**已有的**
  （`econ.ErrNotOwned` → 404 `not owned`；id 不在表里 → 404 `no such cosmetic`；少了 `id` → 400）。
  一个 id 的**种类**是第一个 `_` 前面那截（`hat` / `grave` / `skin`），每种只戴一件：再戴同种的
  一件就是把原先那件换下来，别种的不动。`econ.WearCosmetic` 在一个事务里 `FOR UPDATE` 锁这一行、
  清掉同种的位、置上这一位；两个接口都回戴着的一览，一行一个 id（`econ.Worn`）。戴上不动
  `owned`（`TestWearCosmetic`：买三件、戴、换、`Cosmetics` 还是三件）
- 那张表**永久只许追加**：`scripts/append-only.sh` 拿这次推送之前的那个提交来比，
  旧的 id 序列不是新的前缀就红。重排一次的后果不是报错，是有人的帽子变成了别人的墓碑
- 价钱在 `svc/econ/cosmetic.go` 的 `CosmeticPrices`（金币）；表里有、价钱表里没有的 id
  是"不卖"（活动送的）。买的形状和 `Purchase` 一样：幂等闸门第一句、条件 UPDATE 扣金币、
  同一个事务里置位；已经有了就在扣钱**之前**拒（409）
- **带进房间**（2026-12-21）：matchd 开局前替每个席位问一次 apid `GET /v1/cosmetic/worn`（带那个席位的会话，
  5 秒上限；拿不到就记一行日志、当作没戴 —— 不挡开局），`POST /v1/battle/start` 多一个 `worn=`（一席一项、
  一项里 id 用 `:` 连，席位之间 `,`），存进 `battle_record.worn`（`TEXT[]`，迁移 `009_battle_worn.sql`）——
  存的是**开局那刻**戴的，局中换了也不变。`GET /v1/battle/roster?battle=ID` 一席一行 `<席位> <账号> <id,id… | ->`，
  只有打过这一局的人拿得到（和录像同一条规则：不是自己的局 404 `no such battle`）。排队的回答多了第五行
  `battle <id>`，客户端拿它换名册：roomcli 打 `client   roster battle …: 0=5:hat_party,grave_cross 1=0:-`，
  `sim-dev --match` 打 `-- seat 0: player 5 wears hat_party, grave_cross`，C# 是 `GateClient.Roster`。bot 的席位
  账号是 0、戴着 `-`。开发窗口里 `sim-dev --match` 把每队戴着的画成形状戴在那队虫子头上（见下面
  「窗口里看账号」）；Unity 场景里 `WormDrawer.SetWorn` 按同一张表给每队的球加几何体（2026-12-21，只编过、没在编辑器里
  跑过，见下面「Unity 场景里的壳」）；换成贴图、商店界面是 M6 的 UI，还没做
- **带进录像**（2026-12-21，容器版本 3，格式见下面「换内容：`roomd -rules`」那一段）：matchd 把 `record()` 问来的
  每个席位戴的递给 roomd（`-worn "hat_party:grave_cross,"`）或写进开局契约（`worn`，battled 录），录像末尾多一块
  "戴着什么"；`roomcli -replay` 一席一行 `replay   seat 0 wears hat_party,grave_cross`、`sim-dev --replay` 打
  `-- replay seat 0 wears hat_party, grave_cross`（窗口里同样画在头上）、C# `Replay.Worn`。一份录像自己就能画出那一局的帽子，不用回 apid 问
- 于是有了第一条完整的循环：**打一局 → 赢了 30 金币 → 攒够了买一顶帽子 → 戴上 → 下一局里对手看得到**

### 窗口里看账号（`sim-dev --match --name --api`）

`sim-dev --match … --name alice` 登录之后问 `apid`（`--api`，默认
`http://127.0.0.1:7960`）一次：控制台打一行钱包 / 等级分 / 拥有的装饰物，标题栏带上
`coins N rating M`。一局打完再问一次 —— 结算是房间收场之后异步上报的，所以它等到场数涨了
（最多 5 秒）—— 打出这一局的差值：`coins 200 -> 230, rating 1000 -> 1016`。
`apid` 连不上就打一行说明，照样打（账号服务挂了不该让人打不了）。

`roomnet::account` 是三次 GET（`/v1/wallet`、`/v1/profile`、`/v1/cosmetics`），只用 std；
它的测试起一个假的 apid（本机 TCP），验三个接口都读进来、每次都带着会话。
`dev-match.sh` 默认不起 apid，所以那样排队时窗口会打那行"账号服务连不上"；要看账号和
商城真的工作，起本地 PG（`scripts/pg-local.sh up`）再 `API=1 ./scripts/dev-match.sh`（它连 apid 一起起）。

排到之后、进房之前，`sim-dev --match` 还拿排队的回答里的对局号（第五行 `battle`）向 apid 换一次名册
（`roomnet::roster`：`GET /v1/battle/roster?battle=…`，带会话，5 秒），一席一行 `-- seat 0: player 5 wears hat_party, grave_cross`
（中文 `-- 席位 0：账号 5 戴着 hat_party、grave_cross`；没戴的席位是 `wears -`，bot 的席位账号是 0）；拿不到就打
`-- roster b… unavailable: …`，照样进房。`roster` 的测试起一个假的 apid，验路径和会话都带对、一席一行解析成
`RosterSeat`、404 是带原文的错；`shop::roster` 的测试核对中英文两份文案（`roster_says_who_sits_where_wearing_what`）。

名册同时变成窗口里的那张表（`shop::worn_table`：下标是席位 = 队，没出现的席位是空的，席位号不小于 `MAX_TEAMS` 的
丢掉），`draw::Worn` 让那一队**每只活着的虫子**头顶上方（血条、回合标记之上）多一排 5×5 的形状，一件一个、以身体中线
居中：`hat_*` 是帽檐 + 帽身、`grave_*` 是十字、`skin_*` 是一个环、别的前缀是一个点；颜色看 id 的字节和（四个颜色），
两个不同的 id 不会画成一模一样。没有字体 —— id 本身只在控制台那几行里看得清。`--connect` 和热座没有名册，都是空表；
`sim-dev --replay` 放版本 3 的录像时用的是录像里那一块（`Replay.Worn` 的 Rust 对应物），老录像也是空表。戴着什么不参与
物理，这一排只是像素。先红后绿：`draw.rs` 的 `what_a_seat_wore_is_drawn_above_its_worms`（两只虫子分属两队、只有席 1 戴着
`hat_party` / `grave_cross`：帽檐、帽身、十字的两臂都画在席 1 那只的头顶、角上是空的、两件之间有空隙；席 0 那一块和空表
时都是天；先红：骨架没画、两个 id 同色）、`shop.rs` 的 `worn_table_is_indexed_by_seat`（名册乱序、席位 9 丢掉；先红：空表）。
没验的：窗口要人开着看，`--match` 真排到一局、看见对手头上的形状这件事没手工跑；Unity 场景里还没画（§8）。
本机跑过 `target/hv/roster-e2e.sh`（2026-12-21）：真 gated + apid + matchd，戴上 `hat_party` / `grave_cross` 排一局，
roomcli 打 `client   roster battle …: 0=1:hat_party,grave_cross 1=0:-`，`sim-dev --lang zh --match` 打出上面那两行，
`curl` 问同一局是 `0 1 hat_party,grave_cross` / `1 0 -`，别人的会话 404、对局号带 `/` 的 400，matchd 日志里没有 `worn` 的错。

### 开发窗口里看商城、买东西、戴上（`sim-dev --shop` / `--buy ID` / `--wear ID`，2026-12-21）

```bash
cargo run --release -p sim-dev -- --shop --name alice            # 目录：一件一行，正戴着的标 worn
cargo run --release -p sim-dev -- --buy hat_party --name alice   # 买一件，打买完的钱包
cargo run --release -p sim-dev -- --wear hat_party --name alice  # 戴上一件已有的，打戴着的一览
```

不开窗口、不打局：以 `--name` 在 gate 登录（和 `--match` 同一个登录），然后问 `apid`
（`--api`，默认 `http://127.0.0.1:7960`）。`--shop` 打一行抬头（地址、几件、手上有多少金币）
和目录 —— `grave_cross  150 coins  -` / `hat_party  200 coins  worn` / `hat_crown  500 coins  owned`
（正戴着的标 `worn`，有但没戴的标 `owned`）；`--buy ID` 发
`POST /v1/cosmetic/buy?id=ID`，带一个每次运行都新的 `Idempotency-Key`，成功打
`-- bought hat_party; now 140 coins, 20 gems`；`--wear ID` 发 `POST /v1/cosmetic/wear?id=ID`，成功打
`-- wearing hat_crown, grave_cross`（中文 `-- 戴着 hat_crown、grave_cross`；同一种再戴一件就是换，
见上面「装饰物」）。被拒原样打出来、退出码 2：402 钱不够、409 已经有了、404 不卖 / 没有这件
（`not owned` / `no such cosmetic`）；同一个键重发服务端回的 `duplicate` 也不算钱包。三个旗子都要
`--name`，和 `--match` / `--connect` / `--replay` / `--rules` 互斥，彼此也互斥
（`shop_flags_need_a_name_and_exclude_the_play_flags`）。

`roomnet::catalog` / `roomnet::buy` / `roomnet::wear` / `roomnet::worn` 和 `account` 一样只用 std，
`request()` 多了一个"再加几行请求头"的参数（`Idempotency-Key` 从这里走）；四条测试各起一个假的 apid：
目录三列、会话和键都带过去、被拒和 `duplicate` 是带原文的错、戴上 / 戴着的一行一个 id（空正文是空一览）。

新账号只有 40 金币，目录里最便宜的 150 —— 本机要试买成的那条路，先走开发用的内购
（`apid -allow-dev-iap`：`POST /v1/dev/iap?gems=50&order=…`，再 `POST /v1/purchase?sku=coins_100`
三次，10 钻石换 100 金币）。`target/hv/shop-e2e-buy.sh` 就是这一套，2026-12-21 本机跑过：
340 金币 → 买 `hat_party` → 140 金币 20 钻石 → 再买 409 → 买 `grave_cross` 402 → 中文目录里
`hat_party  200 金币  已拥有`。戴上那一路是 `target/hv/wear-e2e.sh`（同一天）：买 `hat_party` /
`hat_crown` / `grave_cross` 三件，`--wear skin_gold` 404 `not owned`、`--wear nope` 404 `no such cosmetic`，
`--wear hat_party` → `-- wearing hat_party`，再 `--wear grave_cross` → `-- wearing hat_party, grave_cross`，
再 `--wear hat_crown` → `-- wearing hat_crown, grave_cross`（帽子换掉了），`--shop` 里 `hat_party  … owned`、
另两件 `worn`；`GET /v1/cosmetics` 还是三件。窗口里的商店界面、换了装饰物在场景里看得见，是 M6 的 UI，还没做。

### 开发窗口里拿一局的录像回来看（`sim-dev --fetch-replay BATTLE [-o FILE]`，2026-12-21）

```bash
cargo run --release -p sim-dev -- --fetch-replay b1797831654-1-8279bdc0873a --name alice            # 存成 <battle>.wrpl 并打开
cargo run --release -p sim-dev -- --fetch-replay b1797831654-1-8279bdc0873a --name alice -o x.wrpl  # 存到别处
```

打完一局想回头看：以 `--name` 登录，`roomnet::fetch_replay`（`GET /v1/replay?battle=…`，带会话）
把 `.wrpl` 的字节原样拿回来，写进 FILE（默认 `<battle>.wrpl`，就在当前目录），打一行
`-- saved x.wrpl (N bytes); opening it`，然后像 `--replay FILE` 那样打开（退出码也照它）。对局号在
matchd 的日志里（`api: start b…-…`，或录像目录里的文件名）。apid 不给（不是自己的局 404、这台机器
不留录像）就把它的原话打出来、退 2；写不进文件也是 2。

`request_raw` 是从 `request()` 拆出来的：正文按字节拿（`.wrpl` 里什么都有，不能先当成文本），
`\r\n\r\n` 在字节里找。`fetch_replay` 的测试起一个假的 apid 回一段正文里带 `\r\n\r\n` 的二进制，
验拿到的字节一个不差、路径和会话都带对、404 是带原文的错。对局号在解析参数时就查
`^[A-Za-z0-9_-]{1,64}$`（它要拼成文件名）、要 `--name`，和 `--match` / `--connect` / `--replay` /
`--shop` 互斥，`-o` 只跟它走（`fetch_replay_needs_a_name_and_a_safe_battle_id`）。原因本身就是用法
（少了 `--name`、旗子互斥）时用法只打一遍（`the_usage_is_printed_once_when_it_is_the_complaint`，
变异 `target/hv/mut-fetch-usage.py` 红）—— 之前 `--shop` 不带 `--name` 这类错都把用法打两遍。端到端
`target/hv/fetch-e2e.sh`：真 gated + apid + matchd 打一局 bot 补位的对局，拿回来的文件和 matchd 落在
`-record-dir` 里的那份逐字节相同；`nope`、别人的局都退 2。`apid` 要带和 matchd 同一个
`-service-token` 文件，否则 matchd 开局那一步 401、队列直接把人拒掉（503）。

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
MAP=random ./scripts/dev-match.sh          # 每一局现抽一张图（默认；经典和岛屿都有）
MAP=classic ./scripts/dev-match.sh         # 每一局都是 golden 那张图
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
- 水面以下不是落脚处：传送不落进水里，钢梁碰到水也铺不下（2026-12-16，见下面「钢梁」）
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
- **录像容器版本 3：带着每个席位开局那刻戴的装饰物**（2026-12-21，装饰物那一条的下一半）。带了 `-api` 的 matchd
  开的每一局都是这个版本：内容块之后再附一块
  `u8 席位数 | 每席 u8 件数 | 每件 u8 长度 + ASCII id`（id `^[A-Za-z0-9_-]{1,32}$`，≤ 8 席、每席 ≤ 8 件，块必须刚好读完），
  长度记在头部第 96 字节的 u16（`_reserved` 的前两个字节），`format_ver = 3`；默认内容的房间也把 320 字节的默认内容
  写进去（放的时候 `Open` 拿到的是同一份东西）。链路：matchd `record()` 问 apid 来的 `seating.worn` → roomd
  `-worn "hat_party:grave_cross,"`（席位用 `,`、一席的 id 用 `:`；`worms.WornList` → `InputOnlyRecorder.SetWorn`）或
  开局契约的 `worn`（JSON 一席一段；gRPC `repeated string worn = 11`）→ battled `SetWorn`。读的人三家都切在同一处：
  Go `worms.SplitReplay`（`ReplayOutcome` / `apid -reconcile` / `roomcli -replay` 都走它，`roomcli` 多打一席一行
  `replay   seat 0 wears hat_party,grave_cross`）、Rust `sim::replay::WornBlock`（`validate` 认 1 / 2 / 3，版本 3 的
  长度为 0 是 `WornBlock` 错；`sim-dev --replay` 打 `-- replay seat 0 wears …`）、C# `Replay.Worn`。戴着什么不参与物理：
  同一局放出来还是同一个哈希。先红后绿：`crates/sim/tests/replay.rs` 3 条（块的往返、坏块、版本 3 的头部要有内容
  和块）、sim-dev 1 条、`worms/worn_test.go` 2 条（块的往返 / 8 种坏块、录出来的版本 3 能放）、matchd 链路 3 条
  （roomd、battled HTTP、battled gRPC：录像切开来席 0 戴 `hat_party` / `grave_cross`、bot 席空）、C# 冒烟那条多两行；
  闸 38 的录像那一半（版本 2 的文件、截了头的）手工重跑过不变。跳过的：闸表里没有版本 3 的录像（`roomcli -replay`
  打戴着的那两行只手工跑过）；`roomd -worn` 收到写不成块的表时"记一行日志、照录"只手工跑过一次（`-worn "a b,"`），没有测试；Redis 队列那条不传 worn、没动；
  `sim-dev --replay` 的窗口里按录像里那一块画在头上（同日，`draw::Worn`，见上面「窗口里看账号」）；Unity 场景里还没按
  `Replay.Worn` 画帽子（§8）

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
  需要一个点的道具（2026-12-16 进来的钢梁用的也是角度 + 力度条，见下面「钢梁」；`x/y` 仍空着）
- 规则表多了两个字段：`rope_len`（1..2048）、`rope_speed`（大于 0、至多 32）。`Rules`
  最后两个保留的 `i32` 变成了它们（布局大小不变）。`RenderView` 里 `WormView` 的一个保留
  字节变成了 `flying`（0 = 不在飞，否则是 `FLY_KNOCKED` / `FLY_JUMP` / `FLY_ROPE`）——
  壳靠它知道绳还画不画、该放哪一种飞行动画。钩点不在 `RenderView` 里，壳从 `RopeAttached`
  事件里记下来（第二版把钩点搬进了 `State::rope_anchor`，sim 自己算荡绳要用它）
- sim-dev 里按 `7`，绳画成一条从钩点到虫子身体的实线。协议：Go 侧 `worms/msg.go` 的
  `EvRopeAttached = 10`、`wazero-ffi` 的 `evRopeAttached`（`CheckKinds` 两个方向对表）；
  C# 桥的 `WormView.Flying` / `TurnView.RopeUsed` 是原来两个保留字节。`SIM_VERSION` 没升，
  内容指纹会挡住内容不同的两端
- **bot 会用绳索了，但默认关着**（同日稍晚，见上面「绳索（默认关）」）：`grid()` 还是
  直接跳过它 —— 绳索不结束回合，在"一发定输赢"的网格里没有对应的候选；它是**前奏**里
  的一种（"先甩一根绳，落稳，再开火"），`BotConfig::rope` 打开。开着的时候搜索规模是
  1,969 / 2,965（粗网格 / 默认网格），关着的那些数（988 / 1,960 / 1,984 / 11,488）不变。
  在随机地图上量不出差别，只在手搭的"深坑""水中小岛"两种场景里有用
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
- 第二版（荡、松手）见下一节。还没做：一回合多根绳、被拉的路上撞到别的虫子

待验证：

- `tests/rope.rs` 第一版那 8 条只在本机 `cargo test` 里跑过，没有做变异验证（例如删掉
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

### 绳索（第二版）：荡、松手

第一版只会把虫子直直拉向钩点。第二版加了两个动作，**没有新输入、没有新事件、`SIM_VERSION`
没升** —— 两个动作都是已有输入在"挂在绳上"时的含义：

- **荡 = 挂着的时候按住方向键**。按下的第一 tick 把绳长定在那一刻的"身体中心到钩点"
  （`State::rope_len`，至少 1 像素），绳不再收；之后每 tick 受重力、被按住的方向水平推一把
  （`rope_pump`，默认 0.04 像素/tick²），像别的飞行一样一像素一探地走 —— 只是**每一步都把
  身体中心按回绳上**（离钩点不能超过 `rope_len`），并把速度里朝外的径向分量去掉：绳只拉不推，
  剩下的速度全在弧上。速度上限沿用 `KNOCK_MAX`（8 像素/tick），否则按住方向键几个来回之后
  一 tick 就飞出子步进能探的范围
- **松开方向键 = 绳继续收**：`rope_len` 清零，从虫子此刻的位置重新朝钩点直着拉（第一版的
  `Worm::pull`）。荡和收可以来回切
- **松手 = 再按一次开火**：`flying` 从 `FLY_ROPE` 变成 `FLY_JUMP`，带着**那一刻的速度**
  （荡出去的方向、快慢就是松手那一刻的），之后和跳跃走同一条飞行规则。不产生炮弹、
  `fired` 不置、`rope_used` 保持 1（这一回合不能再甩第二根）。落地伤害从**松手的地方**算
  —— 和绳索"从停住的地方算"是同一条道理：荡到高处再松手是要摔的
- 绳结束（拉到了、撞上了、出界、松手、被炸下来）就把 `rope_anchor` / `rope_len` 清零。
  **没伤到的爆炸不断绳**（`dmg > 0` 才断）—— 擦个边不是松手。今天没有哪把武器能在虫子挂着
  的时候炸到它（自己不能半空开火，别人的回合轮不到它），那一条是给将来的地雷之类留的
- **第一版那条路一个字节都没变**：不按方向键、不松手，走的就是原来的代码。验证的办法是把
  `ROPE_PUMP` 临时改成 0 跑一遍 golden：哈希回到 `0x2ac4c55ea3739a9a`。所以这一刀 golden
  的变化**全部来自内容**
- 规则表满了：`Rules` 最后一个保留位变成 `rope_pump`（0..8；负的推力会把"按左"变成"往右荡"，
  超过 8 一 tick 就推到子步进探不到的速度）。`RulesReservedNotZero` 和 `_reserved` 一起删了。
  `Rules` 还是 64 字节，Go 侧 `ContentBytes = 320` 不用动；**再加一个规则参数就得把 `Rules` /
  `Content` 和 Go 的 `ContentBytes` 一起变大**
- `State` 的 `reserved` 里拿了 12 个字节：`rope_anchor`（钩点，定点 `Vec2`）和 `rope_len`。
  `RESERVED_BYTES` 184 → 172，`State` 还是 531,504 字节。两个都进了哈希
  （`hash_is_sensitive_to_every_byte_of_state` 各加了一句）；分段哈希那一段改名
  "water+rope+reserved"。`init` 之后、没有虫子挂在绳上的时候都是 0
- 新的 `isqrt::hypot_fx`：两个**定点**位移的长。绳的约束每一 tick 都要在亚像素精度上量一次
  "身体中心离钩点多远"，`dist_px` 的整数像素不够用。平方照样不进 `Fx`：截到 Q8 再平方、走 `i64`
- golden → `0xd0c2a225e4a2e119`，内容指纹 → `0xf6b41407af11d766`（`rope_pump` 进了规则表，
  指纹跟着变；地形指纹不变）。闸表 `GOLDEN=`、`sim-check` / `OVERVIEW.md` / 本文件里的示例输出
  一起改
- `tests/rope.rs` 新增 6 条（现在 14 条）：松手后带着速度飞、按住方向键停收并定绳长、荡的方向跟着按键走、
  松开方向键绳子继续收、没伤到的爆炸不断绳、伤到的爆炸断绳（最后两条是这一刀自己写出来
  的 bug，先写测试看它红、再改：清钩点放在了"伤没伤到"之前，擦个边就等于松手）。
  `content/rules-example.txt` 的键列表加了 `rope_pump`
- 推送之后 GitHub Actions 对 `7ff5461` 全绿（第 23 轮：闸表 42 条 4 分 53 秒，12 格矩阵和
  Windows 列的 C# 桥都在 `0xd0c2a225e4a2e119`）

待验证（第二版）：

- `rope_pump = 0.04` 是**占位手感值**，没有在 sim-dev 的窗口里荡过一次，也没有调过。
  窗口里不需要新按键：挂着的时候按住 ← / → 是荡，再按一次空格是松手
- ~~14 条绳索测试都没有做变异验证~~ ✅ 2026-12-21 有了 `scripts/rope-mutations.sh`（R1–R11，每条
  改一处、跑 `cargo test -p sim --test rope`）：10 条红；~~**R6（`swing` 里去掉径向分量的那一句）全绿**，
  这一条没闸抓住~~ ✅ 2026-12-22：位置每 tick 都被 `d > len` 那一支拉回弧上，离钩点的距离始终是绳长，
  "绳长"判据看不见它，只有速度看得见 —— 新加 `a_swing_keeps_no_speed_that_stretches_the_rope`：
  荡的 90 tick 里每一刻算 `v·n`（速度沿绳向外的分量），正常最多 334（= 每 tick 新加的那一点重力，
  重力本身 9,830），去掉那一句之后堆到 524,606（8 像素）；闸的阈值是重力的 1/4。现在 16 条、R1–R11 全红。写 R6 时顺带补了一条
  `a_swing_drops_the_pulling_speed_feels_gravity_and_keeps_the_rope_length`（按下那一 tick 清掉拉着的速度、
  受重力、绳不伸；现在 15 条）。第一版那几条路（拉的速度、绳上不受重力、撞停后落地伤害从停处算、一回合一次）
  同一天也有了 V1–V4，四条全红；V5（钩住了不发 `RopeAttached`）同日补上，`golden_covers_the_rope` 红。golden 场景里那根绳不荡、不松手（**没法加**：剧本那一段处在
  Settling 阶段，方向键不被接受，`turn.walk` 一直是 0），**wasm 那两列一次都没跑过 `Worm::swing`**
- ~~bot 还不会荡、不会松手~~ ✅ 2026-12-16 会了（见上面「绳索（默认关）」里的「荡 + 松手」）。
  **wasm 那两列跑没跑过 `Worm::swing` 仍然没有看**：第 42 条（wasm + `bot-seat --rope`）数的是
  `ropes N`，不分荡不荡

### 钢梁

经典里和绳索配套的那件工具：在目标点铺一块实体地形 —— 搭桥、封顶、垫脚。**没有新输入、没有新
事件、`SIM_VERSION` 没升、`State` / `Content` 一个字节都没变大**：

- **两个槽位**：8 横放、9 竖放（位 `W_GIRDER`，竖放多一位 `W_GIRDER_TALL`）。横是桥、竖是柱子；
- 方向用选槽来表达，于是不需要给 `InputFrame` 加字段。`x/y` 那两个保留字段继续空着
- **目标点 = 身体中心沿瞄准方向走 `力度 × max_power` 像素**，钢梁以它为中心。角度和力度条都
  真的在用（空袭 / 传送只借力度条选一列）。和绳索一样，线上一个参数都不带（§4.1）
- 武器表的 16 字节是满的、规则表也是满的，所以这把武器把三个字段**换了意思**：
  `max_power` = 够得到多远（默认 160 像素；`validate` 对钢梁的上限是世界宽度，别的武器仍是
  32）、`blast_r` = 半长（默认 15，钢梁长 31）、`blast_core` = 厚度（默认 5）。半长或厚度是 0
  的钢梁在装内容时被拒 —— 一把选得了却永远铺不出去的武器是死内容。`fuse` = 每队一局几根
  （见下面「每队限量」）；`damage` / `carve` 对它没有意义
- **铺下去的钢梁是普通地形**（密度 255）：站得上去、挡得住炮、炸得掉，没有材质位。新的是
  `Terrain::fill_rect` —— 局中第二个地形写入者（第一个是 `carve_circle`），一样在逐格循环之前
  记撤销日志；`undo` 因此从 `step` 一路传到 `fire` → `fire_girder`
- **铺不下去 = 打不出去、回合不消耗**（和传送同一条规则）：这一队的根数用完（见下面）、目标点或
  钢梁的边出了世界（`Weapon::girder_rect` 给 `None`）、钢梁碰到了水（2026-12-16 第四刀：整块都
  得在水面之上 —— 水面以下不是落脚处，传送是同一条规则；半截泡在水里的钢梁露出来的那一截贴着
  水面，不如一律拒绝，预览也只是一个判断）、钢梁压着一只活虫子（`worm::any_body_in`
  —— 铺在虫子身上就是把它埋在地里）。四条都在同一个函数里：`step::girder_target`，`fire_girder`
  和预览（`sim_girder_rect`）都只问它，于是画出来的那块和铺下去的那块是同一个判断。
  没有水的图（经典图）不受影响。**不要求贴着现有地形**：悬在半空的钢梁就是一块盾、一块跳板
  （经典也不要求）
- 铺下去 = 回合用掉（`fired = 1`，没有炮弹，和传送一样直接进 Settling）。发一条 `TerrainCarved`：
  宿主已经在按它刷地形，不用改任何宿主；`pos` = 钢梁的中心格、`param` = 盖住整块钢梁的半径
  （事件只认圆这一种形状，`carved_rect` 于是恰好盖住它，某一侧可能多一格）。2026-12-17 起这一步
  分成两半：`step::lay_girder`（问 `girder_target`、`fill_rect`、发事件、记根数，**不碰回合**，
  铺不下去返回 `false` 什么都不改）和 `fire_girder`（= `lay_girder` 成功才 `fired = 1`）。物理
  没变、golden 没变；拆开是为了 bot 能在一份拷贝上"试铺一根"（下面「数一数桥位」）
- **sim-dev 里按 `8` / `9`**。选着钢梁时窗口把将要铺下的那块画成一个灰色的框；铺不下去的落点
  是虚线框。落点和"铺不铺得下去"都问 sim（`step::girder_target`，FFI 上是新加的
  `sim_girder_rect`，导出 62 → 63 个）：画出来的那块和铺下去的那块是同一个判断。根数用完之后
  还选得到钢梁（选择不受限，和经典一样），只是框一直是虚线、按开火没有反应
- **每队限量**（2026-12-16 第二刀）：每队一局默认 **3 根**，横放、竖放共用这一个数 —— 数量写在
  两把钢梁的 `fuse` 里（`weapon.8.fuse = 5` / `weapon.9.fuse = 5`；0 = 不限），装内容时两把写的
  数不一样就拒（`BadWeapon`）：每队共用一个池，"几根"只能有一个数。用掉的根数记在
  `State.girders_used: [u16; MAX_TEAMS]`，从 `reserved` 里拿了 8 个字节（`RESERVED_BYTES`
  172 → 164，`State` 还是 531,504 字节）；它在撤销日志拷的那一段头部里，所以投机模拟里铺下的
  钢梁回滚之后根数也还原。不分横竖、不分哪只虫子：队 0 的四只虫子一共 3 根。选武器不受限，
  只有铺的那一刻数根数（`State::has_girder_left`）。分段哈希那一段改名
  "water+rope+girders+reserved"
- **壳看得见剩余根数**（2026-12-16 第三刀）：`RenderView` 的尾巴多了 12 个字节 ——
  `girder_limit: u16`（一局每队几根，0 = 不限或表里没有钢梁）和 `girders_left: [u16; MAX_TEAMS]`
  （每队还剩几根；**不限量时是 `u16::MAX`**，不是 0），外加 2 字节对齐。"上限减用掉的"这个减法
  在 sim 里做一次（`view::render_view`），壳只负责显示（§4.1）。`RenderView` 5,340 → 5,352 字节，
  所以此前的偏移都不动。三个宿主的镜像一起改：Go 的 `renderViewSize`（`wazero-ffi -v` 的
  `view … max_teams=4 OK`）、C# 桥的 `SimMatch`（尺寸检查 + `GirderLimit` / `GirdersLeft(team)`，
  `unity-bridge-smoke.ps1` 多了一条"开局每队 3 根"的检查）、sim-dev（选着钢梁时力度条右边一根一个
  小方块，用完了是一个虚线框，不限量是一条长条；标题栏多一段 `girders 2/3`，只在轮到本地席位时画）。
  不碰 `State`，golden 不变
- **bot 先不用它**：`grid()` 跳过钢梁 —— 只算伤害的搜索不会为"搭一座桥"得分，和绳索当初一样。
  2026-12-17 量过随机地图上"铺一根钢梁之后下一炮更狠"的位置有多常见（`bot-match --bridged`，
  数字见上面「铺一根钢梁之后打得更多的位置有多常见」）：1,551 次决策里 100 次（6.4%），
  "原本打不到、铺完打得到"只有 1 次。所以**暂不让 bot 学**：钢梁要用掉一整个回合，要用就得拿
  "这一回合铺、下一回合打"和"这一回合就打"比，还要把对手中间那一炮算进来 —— 那是两回合的账，
  不是一条前奏。要是想做，入口是 `driver::bridged`（已经在拷贝上试铺、再搜一遍）
- golden → `0xfafc2545691994d2`，内容指纹 → `0x31b729e47e5ec386`。前三刀（进武器表、限量、壳看得见）
  都没动这一局，变的只是内容和布局（`0x7f41785cfe055599` → `0xa063c1d6cb693739`）；
  2026-12-17 第四刀**剧本里加了一次钢梁**：多了一个回合 7（槽 12、队 0，在头顶 40 像素处铺一根横的），
  `M0_TICKS` 900 → 1000，剧本 17 → 20 条，录像 468 → 528 字节。于是 wasm 那两列每格都真的跑一遍
  `fire_girder`（§3.5 的论证此前对钢梁不成立）。**物理没变**，变的是这一局。闸表 `GOLDEN=` /
  `M_TICKS=` / `TURNS=7`、`sim-check` / `OVERVIEW.md` / 本文件里的示例输出、`wazero-ffi` 的手抄剧本
  和它的两条不变量（发射数 = 终结 + 钩住 + **钢梁** + 空中；挖掉的洞是空气、**铺下的钢梁是实体**）
  一起改。`tests/turn.rs` 和 `tests/rope.rs` 里"空槽位"的例子从 8 挪到 10。限量那一刀还踩了一个坑：
  `hash.rs` 里分段边界是逐字段手算的，新字段没加进去，`terrain` 段提前 8 字节开始 —— 布局等式和
  "分段盖满"两条测试都是绿的，是钉住的地形段哈希抓到的（`HANDOFF.md` §6 第 23 条）
- `tests/girder.rs` 11 条：横放的钢梁落在目标点、整块实体、外面一格不动、事件盖住它、回合用掉、
  顶上站得住；竖放的尺寸对调；压着虫子不铺；出界不铺；碰到水不铺（整块在水下不铺、不消耗回合、
  地形不动、根数不减；水面上方的照铺；没有水的图不受影响）；投机里铺下的钢梁回滚之后一个字节
  不剩、根数也还原、它压到的瓦片在脏集合里；尺寸是内容（`weapon.8.blast_r = 30` 铺出 61 像素长
  的钢梁）；队 0 铺满 3 根之后第 4 根不铺、不消耗回合、预览也说铺不下，队 1 的根数另算；
  几根是内容（`fuse = 2` 就是 2 根，0 不限）；两把钢梁写的数不一样装不进去；视图里带着
  上限和每队剩余（铺一根少一根、横竖共用一个池、不限量时剩余是 `u16::MAX`）。sim-dev 里另有
  一条 `girder_pips_show_how_many_are_left`（剩 2 根画两个方块、用完了是虚线框、不限量是长条）
- **这 11 条的变异验过**（2026-12-17，`scripts/sim-mutations.sh`：每条改 `crates/sim/src` 里一处、跑
  `tests/girder.rs`、抄下红在哪一行、还原；15 条全红，没有"全绿"的）：

  | 变异 | 红在哪一条、哪一行 |
  |---|---|
  | G1 压着虫子也铺（`girder_target` 不看 `any_body_in`） | `a_girder_over_a_worm_is_refused` → 287「地形动了」 |
  | G2 出了世界也铺（`girder_rect` 不查出界） | `a_girder_outside_the_world_is_refused` → 303（前提那句：`girder_rect` 自己就是那条规则） |
  | G3 用掉的根数不记（`girders_used` 不加一） | 4 条：`a_team_runs_out_of_girders` → 372（`[0, 0, 0, 0]` 对 `[1, 0, 0, 0]`）、`the_girder_count_is_content` → 418、`the_view_carries_the_girder_count` → 452、`a_girder_placed_in_speculation_rolls_back` → 345 |
  | G4 碰到水也铺（`girder_target` 不看水面） | `a_girder_that_touches_the_water_is_refused` → 507「碰到水的钢梁铺得下去」 |
  | G5 铺下去不算开火（`fire_girder` 不置 `fired`） | `a_girder_lays_a_solid_beam_at_the_target_point` → 227「铺钢梁该算开过火」、`a_tall_girder_stands_upright` → 265、回滚那条 → 339；另外 4 条红在 `place_and_move_on` 的 105（地形动了、`fired` 却是 0） |
  | G6 根数用完了预览也说能铺（不看 `has_girder_left`） | `a_team_runs_out_of_girders` → 393「根数用完了，预览不该说能铺」、`the_girder_count_is_content` → 418 |
  | G7 视图里的剩余不减用掉的 | `the_view_carries_the_girder_count` → 452（`[3, 3, 3, 3]` 对 `[2, 3, 3, 3]`） |
  | G8 视图里不限量显示成 0 | `the_view_carries_the_girder_count` → 462（`[0; 4]` 对 `[65535; 4]`） |
  | G9 内容校验不查两把钢梁的根数一致 | `girder_weapons_must_agree_on_the_count` → 437（`Ok` 对 `Err(BadWeapon(9))`） |
  | G10 每队几根写死成不限（`has_girder_left` 永远为真） | `the_girder_count_is_content` → 418「第 3 根铺成了」、`a_team_runs_out_of_girders` → 393 |
  | G11 尺寸不是内容（半长、厚度写死成 15 / 5） | `the_girder_size_is_content` → 478（`(31, 5)` 对 `(61, 7)`） |
  | G12 竖放当横放（`girder_rect` 里 tall 那一支对调回来） | `a_tall_girder_stands_upright` → 254（31 对 5） |
  | G13 根数多给一根（`has_girder_left` 里 `<` 改成 `<=`） | `a_team_runs_out_of_girders` → 393、`the_girder_count_is_content` → 418 |
  | G14 视图里的剩余拿别队的用掉数去减（下标 +1） | `the_view_carries_the_girder_count` → 452（`[3, 3, 3, 2]` 对 `[2, 3, 3, 3]`） |
  | G15 铺钢梁不记撤销日志（`fill_rect` 里的 `save_rect` 去掉） | `a_girder_placed_in_speculation_rolls_back` → 341「钢梁压到的瓦片不在脏集合里」 |

  回滚那条里"根数也还原"那一句没有单点可改（`UndoLog` 把 `State` 非地形的那一段整块拷回来；G3 / G5
  只让它红在前半"没铺上 / 没记账"）。
- **余量小方块那一条的变异验过**（2026-12-18，`scripts/sim-dev-mutations.sh`：每条改
  `crates/sim-dev/src/draw.rs` 一处、跑 `cargo test -p sim-dev`、抄下红在哪一行、还原；行号是
  `474ea7f` 上的；闸是 `girder_pips_show_how_many_are_left`）：

  | 变异 | 红在哪一行 |
  |---|---|
  | H1 用完了什么都不画（`left == 0` 那一支去掉） | 577「用完了该是一个虚线框」 |
  | H2 用完了画一个实线的框（`outline` 的虚线画成实线） | 577（顶边没有空格）—— **原本全绿**：测试只看顶边有没有画上的格子；加了"顶边也要有空格"一句之后才红 |
  | H3 不限量画成一排方块（`unlimited` 那一支去掉） | 585「不限量该是一条长条」 |
  | H4 不限量的长条只有一个方块宽 | 585 |
  | H5 多画一个方块（剩 2 根画 3 个） | 570「只剩 2 根却画了第 3 个」 |
  | H6 少画一个方块（剩 2 根画 1 个） | 569「第 2 根该画出来」 |
  | H7 方块全叠在第一格（间隔去掉） | 569 |
  | H8 不限量和限量画反（`unlimited` 的判定取反） | 569 |

- **数桥位那两条闸的变异验过**（2026-12-18，`scripts/bot-mutations.sh` M21–M37；闸是
  `a_girder_opens_a_position_that_walking_cannot` 和 `bot_match_bridged_asks_about_every_turn_start_once`；
  行号是 `474ea7f` 上的）：

  | 变异 | 红在哪一行 |
  |---|---|
  | M21 不铺时只量站着打的那一炮（`now` 里动一步那一遍去掉） | `a_girder_opens…` → 2703（墙沿那个场景 `now > 0` 不成立） |
  | M22 铺完不动步，只量站着打的那一炮 | `a_girder_opens…` → 2693「a horizontal girder over the pit is a step…」 |
  | M23 竖放的钢梁也当落脚处试 | **全绿** —— 只多花时间，量出来的数不变 |
  | M24 每一根都从上一根铺过的局面铺起（循环里那份拷贝去掉） | `a_girder_opens…` → 2693 |
  | M25 同一个矩形问好几遍（去重去掉） | **全绿** —— 取的是最大值，只多花时间 |
  | M26 `opens` 不看原本打不到 | `a_girder_opens…` → 2737（`(4, 3, 2, 2, 2, 50)` 对 `(4, 3, 2, 1, 2, 50)`）；报告那条 → 1452（`opens 1` 比 `harder shot 0` 多） |
  | M27 `double` 不看"更狠" | → 2737（`double` 3 对 2） |
  | M28 `more` 用 `>=` | → 2737（`more` 3 对 2） |
  | M29 `best_gain` 取最小 | → 2737（0 对 50） |
  | M30 没铺成的也算铺得下去 | → 2737（`footing` 4 对 3） |
  | M31 没问过桥的决策也算进 `asked` | → 2737（`decisions` 5 对 4） |
  | M32 一个位置都不问桥（`bridge` 恒为 `None`） | 报告那条 → 1448「the bridge question is asked about every turn start」（`0` 对 `1`）—— **原本全绿**：`Bridged::decisions` 连没问过的也数，和 `walled` 那一行永远对得上；改成只数问过的之后才红 |
  | M33 不真铺，直接量（`lay_girder` 永远不执行） | `a_girder_opens…` → 2693 |
  | M34 只试最近的那个距离 | `a_girder_opens…` → 2693 |
  | M35 头顶正上那个方向不试 | **全绿** —— 深坑里管用的是身后那一块，正上那几根本来只会挡住自己 |
  | M36 合计那一行不合计（`bridged_all.add` 去掉） | 报告那条 → 1448（`0` 对 `1`） |
  | M37 报告里 `asked` 和 `footing` 对调 | **原本全绿**（`--max-ticks 2` 那一局两个数恰好都是 1）；新加单元测试 `bridged_line_prints_its_five_numbers_in_order`（`bin/bot-match.rs`）之后红在 773（`"5 turn starts: girder laid 7, …"` 对 `"7 … 5, …"`） |

  M26 / M27 / M28 / M30 / M31 那五行红的那一句（合计里加了一次"铺了和不铺一样"的 0 → 0）和
  `Bridged::decisions` 的改法（只数问过桥的）都是 2026-12-18 先写、看着红、再补的：
  `9100b10`。
- 本机验证了（限量那一刀）：`cargo test --workspace` 246 过 0 败 2 忽略、`clippy -D warnings`、fmt、
  `go vet` + `WORMS_REQUIRE_WASM=1 go test`、确定性三件套（原生 + wasm + FFI 都在
  `0xa063c1d6cb693739`，地形段哈希没变）、重编 wasm 和 release 的 `room-check` / `bot-seat` 之后
  闸表 42 条全过（4 分 49 秒；第 39 条两席最大决策耗时 45 / 40 ms、思考后最多落后 17 / 17 tick；
  第 41 条 72 / 61 ms、29 / 29 tick；第 42 条 54 / 39 ms、0 tick、2,064 tick）。前两刀都推送了
  （`bf928cc`、`1d63453`），远端都是全绿，记在 `HANDOFF.md` §3
- 本机验证了（壳看得见那一刀）：`cargo test --workspace` 248 过 0 败 2 忽略、`clippy -D warnings`、
  `go vet` + `WORMS_REQUIRE_WASM=1 go test`、确定性三件套（`wazero-ffi -v` 报 `view=5352`，三格
  都在 `0xa063c1d6cb693739`）、`unity-bridge-smoke.ps1`（900 tick，开局每队 3 根，哈希
  `0xa063c1d6cb693739`）、闸表 42 条全过（4 分 39 秒；第 39 条 51 / 47 ms、23 / 17 tick；第 41 条
  81 / 73 ms、35 / 29 tick；第 42 条 163 / 55 ms、0 tick、2,190 tick）。已推送为 `6e0f8e5`，
  GitHub Actions 第 29 次运行第 1 次尝试就全绿（闸表 4 分 47 秒），记在 `HANDOFF.md` §3
- 本机验证了（碰水那一刀）：`cargo test --workspace` 249 过 0 败 2 忽略、`clippy -D warnings`、
  fmt、`go vet` + `WORMS_REQUIRE_WASM=1 go test`、重编两个 wasm 之后的确定性三件套（三格都在
  `0xa063c1d6cb693739`）、闸表 42 条全过（4 分 49 秒；第 39 条 43 / 48 ms、17 / 17 tick；
  第 41 条 73 / 65 ms、35 / 29 tick；第 42 条 59 / 42 ms、0 tick、2,058 tick）。已推送为 `e15ab2a`，
  GitHub Actions 第 30 次运行第 1 次尝试就全绿（闸表 4 分 49 秒），记在 `HANDOFF.md` §3
- 本机验证了（golden 加钢梁那一刀）：`cargo test --workspace` 249 过 0 败 2 忽略、`clippy -D warnings`、
  fmt、`go vet` + `WORMS_REQUIRE_WASM=1 go test`、重编两个 wasm 之后的确定性三件套（`sim-check`
  三格 + golden、`wazero-check` 三格 MATCH、`wazero-ffi -v` 报 `script 20 frames`、
  `events fired=6 … girders=1`、`replay 528 bytes`，都在 `0xfafc2545691994d2`；10 000 tick 那一列
  原生和 wasm 同为 `0xe06ba770edad6493`；`roomd -sizes` 报 `golden ticks=1000`）、
  `unity-bridge-smoke.ps1`（1000 tick、4 次地形更新、队 0 剩 2 根，哈希 `0xfafc2545691994d2`）、
  闸表 42 条全过（约 5 分 05 秒；golden `0xfafc2545691994d2`，闸表日志里 7 处、旧哈希 0 处；
  `turnhash 7 boundaries`；第 39 条两席最大决策耗时 42 / 41 ms、思考后最多落后 17 / 17 tick，
  2,557 tick，回放到 `0xc01a124d4ac2886d`；第 41 条 70 / 65 ms、29 / 29 tick，1,711 tick，
  `0x3676e8454682fd08`；第 42 条 59 / 48 ms、0 tick（想完那一刻 23 / 17 tick），2,064 tick，
  `0x2a1fefd355ed27d0`）。已推送为 `55ca2ad`，GitHub Actions 第 31 次运行第 1 次尝试就全绿
  （闸表 5 分 07 秒：42 条全过、新哈希 7 处、旧哈希 0 处；第 39 条 65 / 69 ms、29 / 29 tick，
  2,677 tick；第 41 条 120 / 109 ms、53 / 47 tick，1,795 tick；第 42 条 99 / 75 ms、0 tick、
  2,190 tick），记在 `HANDOFF.md` §3
- 本机验证了（数一数桥位那一刀；只动 bot 和上面那个 `lay_girder` 的拆分）：`cargo test --workspace`
  251 过 0 败 2 忽略（新加 2 条：手搭的深坑里 `now == 0`、铺一根钢梁之后 `after > 0`，根数用完 /
  没有钢梁时是 `Bridge::Nothing`，四个位置的合计对得上；`--bridged` 的报告里 `walled` / `bridged`
  两行各出现一次、五个数不矛盾）、`cargo test -p sim`（golden 仍是 `0xfafc2545691994d2`）、
  `clippy -D warnings`、fmt。四跑 release 的数字见上面；每一跑的 `RESULT PASS`、回放和终局哈希
  一致。已推送为 `17af079`（和"分牌数一数"那一刀同一次推送），GitHub Actions 第 32 次运行第 1 次
  尝试就全绿（闸表 5 分 02 秒：42 条全过、新哈希 7 处；第 39 条 35 / 29 ms、29 / 29 tick，2,713 tick；
  第 41 条 59 / 53 ms、53 / 53 tick，1,831 tick；第 42 条 41 / 35 ms、0 tick、2,196 tick），
  记在 `HANDOFF.md` §3

待验证（钢梁）：

- ~~11 条测试（外加 sim-dev 里画小方块的那一条）都没有做变异验证（例如删掉 `any_body_in` 那一句、
  把 `fill_rect` 里的 `save_rect` 去掉、把 `has_girder_left` 里 `<` 改成 `<=`、把视图里
  `saturating_sub` 的下标换成别的队、删掉 `girder_target` 里碰水那一句）~~ —— 2026-12-17 做了 15 条
  （上面「变异验过」），全红；~~sim-dev 里画小方块那一条仍没有做~~ —— 2026-12-18 做了 8 条
  （上面「余量小方块那一条的变异验过」），7 条红，虚线画成实线那条加了断言之后红
- ~~golden 场景里没有铺过钢梁，wasm 那两列一次都没跑过 `fire_girder`~~ —— 2026-12-17 起剧本的
  回合 7 铺一根，每一格都跑。还只在 `cargo test` 里的是钢梁**铺不下去**的那几条路（压虫子、出界、
  碰到水、根数用完）—— 剧本里只铺得成那一次
- 没有在 sim-dev 的窗口里实际铺过一次；预览框、余量小方块、标题栏那一段 `girders 2/3` 都只按
  代码和测试审过，没有在真窗口里看过。手感数值（够得到 160 像素、长 31、厚 5）是占位
- 每队 3 根这个数也是占位，没有在窗口里打过一局试过够不够
- 数桥位那个量法只试了横放、只试虫子周围那一圈、~~只在粗网格上（没有 `--fine` 那一跑）~~
  （2026-12-18 量了：1,381 次决策里 45 次（3.3%）"铺完更狠"，比粗网格的 6.4% 还少）、不算对手
  在钢梁那一回合的回击；钢梁当盾牌、封对手的顶没有量；对手是人时没有数。~~新加的两条测试没有做
  变异验证~~ —— 2026-12-18 做了 17 条（上面「数桥位那两条闸的变异验过」）：14 条红，3 条全绿的
  都只多花时间、不改量出来的数；两条原本漏掉的（不问桥也"问过"、报告里两个数对调）补了闸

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
  检查、以及闸表那 42 条 —— 前 16 条每条都是一局 1000 tick 的锁步对战，
  17–19、39、41 和 42 是 bot 的，20–26 是票据的，27–31 和 40 是撮合器的，32–37 是账号的
  （闸表在这台开发机上 1 分 51 秒 → 2 分 38 秒 → 3 分 22 秒 → 4 分 25 秒 →
  4 分 35 秒（37 条）→ 约 4 分 40 秒（38 条）→ 4 分 04 秒（39 条）→ 4 分 38 秒（42 条；整表的耗时
  看机器忙不忙，多出来的 bot 局每局 4–5 秒）；GitHub 的 Linux runner 上 41 条是 3 分 55 秒、
  42 条是 4 分 46 秒（2026-12-15，第 18 轮）、4 分 49 秒（第 20 轮），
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
