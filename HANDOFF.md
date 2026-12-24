# 交接文档（给接手的人 / 模型）

> 2026-12-14 交接。操作入口见 [README](README.md)，
> 架构约束见 [OVERVIEW](OVERVIEW.md)，bot 的实验数据见 [BOT-POSITION](BOT-POSITION.md)。
> [ARCHITECTURE](ARCHITECTURE.md) 保存设计推理和落选方案，按需查阅。

## 接手先看

1. 在 `G:\Game` 跑 `git status -sb` 和 `git diff --stat`。最新一次推送是这两刀验证债（都不改任何着法、
   不改物理；本机 `cargo fmt --check` + `clippy` 零警告 + 相关测试全过）：**绳索第二版的变异验证**（`e482145`）——
   `scripts/rope-mutations.sh` R1–R11，每条改一处、跑 `cargo test -p sim --test rope`，10 红；~~R6（`swing` 里去掉
   径向分量那一句）全绿、没闸抓住~~（位置每 tick 被 `d > len` 拉回弧上，只有速度才看得见；2026-12-22 补了
   `a_swing_keeps_no_speed_that_stretches_the_rope`，量速度沿绳向外的分量：正常 334、变异 524,606，R1–R11 现在全红）；
   为 R2 / R3 补了 `a_swing_drops_the_pulling_speed_feels_gravity_and_keeps_the_rope_length`（先看它在变异下红）。
   **移动端：sim 在 Android 上跑通了**（2026-12-23，用户定移动端是接下来的重点，`OVERVIEW.md` §0.5 已改）：
   `scripts/android.sh build` 用 NDK 的 clang 交叉编 `sim-ffi` → `arm64-v8a`（590,872 字节）/ `x86_64`（571,816 字节）
   两份 `libsim_ffi.so`；`check` 在本机 Android 模拟器（`Medium_Phone_API_37.0`，x86_64）上推 `sim-check` 跑 golden，
   三种预填 + m0 都是 `0xfafc2545691994d2`、`RESULT PASS` —— 第 5 个目标，和其余四列同一个哈希。
   要的：Rust 目标 `aarch64-linux-android` / `x86_64-linux-android`、`D:\Android\Sdk` 的 NDK 28。
   没有的：本机没有 Unity 编辑器；arm64 只编了没跑；uGUI HUD 还没开始（C# 按平台的绑定、触屏按键见下面两条）。
   **CI 加了 `android` 一列**（2026-12-23）：`.github/workflows/ci.yml` 的 `android` job 交叉编两份 `.so`，再在
   runner 的 x86_64 模拟器上跑 `scripts/android.sh check`；矩阵 job 改成 15 格、`needs` 带上它。
   第一次跑的结果见 §3 —— 第 183 次（`e6d5732`）这一格绿了：模拟器上三种预填 + m0 都是 `0xfafc2545691994d2`。
   中间红了三次（177 / 181 / 182），都不是 sim 的问题：runner 上 `sdkmanager` 不在 PATH；`emulator -list-avds` 列成空；
   `avdmanager` 根本没把 AVD 写出来 —— 最后是 `scripts/android.sh avd` 自己写那两个 ini。
   **C# 绑定按平台走了**（2026-12-23）：`SimNative.Library` —— iOS（`UNITY_IOS && !UNITY_EDITOR`）是 `__Internal`，其余 `sim_ffi`；
   `kernel32` / 归档那条路只在"不是手机，或者是编辑器"时编进去。`Editor/MobilePlugins.cs`（菜单 Boom Squad → Install
   mobile sim plugin）把 `target/*-linux-android/release/libsim_ffi.so` 装进 `Plugins/Android/<ABI>/`、iOS 的 `.a` 装进
   `Plugins/iOS/`。闸：`TestSimNativeLibraryNameFollowsThePlatform`（四组编译符号各编一个探针；改之前 iOS 那格红）、
   `TestUnityEditorScriptsCompile`（拿 `unity/Tests/UnityEditorStub.cs` 把 Editor 脚本编一遍）。
   没验的：真机 / Unity 编辑器里加载；iOS 的 `.a` 要 Mac 才编得出来（`cargo rustc --crate-type staticlib`，不能写进
   Cargo.toml —— wasm 目标不认 staticlib，本机试过，编不过）。
   **触屏操作有了**（2026-12-23）：`TouchButtons.cs` —— 19 个虚拟按键（`TouchButtons.Phone()`，归一化坐标原点左上），
   `Poll(touches, n)` → `Keys`，手指按下去落在哪个键里就算哪个的、滑出不松、抬手才松、落在空处不算。`BoomSquadRunner.ReadTouches`
   把 `Input.touches` 的像素坐标换算进去并和键盘"或"。闸：`TestCSharpTouchButtonsMapFingers`（冒烟 `-touch`，八帧逐行 +
   布局不越界 / 不重叠；去掉"滑出不松"那半句 → 第 2 帧红）。替身多了 `Input.touches` / `Screen` / `Touch` 和 `UnityEditorStub.cs`。
   按键也画到屏幕上了（`DrawTouch`，`TouchButtons.Label` 每个键一个字；有手指碰过屏幕才画）。
   HUD 在手机上（2026-12-24）：`HudScale.Uniform` 等比缩放整套 IMGUI（`GUI.matrix`），HUD 的行在有触屏时挪到状态框下面；
   武器一排在 10% 高度、瞄准 / 力度在 20–80%。闸：`TestCSharpHudScaleIsUniform`（三个分辨率的缩放数）。
   没有的：手感没人试过；实际画面没人看过；IMGUI 在手机上慢不慢没量过（慢的话换 uGUI）。
   **返回键和灭屏**（同日）：Android 的返回键默认按一下就退出程序（联机打着的一局就没了）。`Start` 设
   `Input.backButtonLeavesApp = false`、`Screen.sleepTimeout = NeverSleep`；`Update` 里 `Escape` 先 `BackKey.Close`（server 框 > 个人页 >
   商城；放录像时走原来那条关录像的；都没开就什么都不做）。server 框开着时虚拟按键全不算、不画。闸：冒烟 `back` 四行
   （变异：server 框不先关 → 红）；`Start` 那两行替身里只有属性，编得过，真机上没按过。
   **热座 ↔ 联机能换了**（同日）：apk 是热座场景，之前 server 框里的 connect 建了会话也不会动（`Update` 先走 `Local` 那一路）——
   手机上根本联不了机。现在 connect 先 `LeaveHotSeat` 再 `Connect`；server 框里多了 **offline vs bot**（`LeaveOnline` + `StartHotSeat`）。
   `StartHotSeat / LeaveHotSeat / LeaveOnline` 收拢了 `Start` / `OnDestroy` 那几行。只验到编得过（Runner 只能编），真机上没试。
   **`roomcli -replay FILE -at N`**（2026-12-22）：只放到第 N tick 就停，打一行 `replay   stopped at tick N  hash=0x…`
   和每队一行活着的虫子（`replay   worms  t0: s0 100hp@(113,343) …`；`simhost.Worms()` 读 `sim_render_view` 的投影），
   不出 `hash … OK`，不比头部的期望哈希 —— 那是终局的。查分叉用：两边各在自己的录像上 `-at` 同一个 tick，
   第一个对不上的 N 就是出事的那一拍。wasm 那头新开 `sim_replay_open_with_content`（`open_checked`）和
   `sim_replay_drive_until`（和整局回放 / golden / 重连同一条 `sim::replay::drive`，只是 `until` 不同）；
   `simhost` 包一层 `ReplayOpen` / `ReplayDriveUntil`。`-at` 超范围在装 wasm **之前**拒（只读头部 20 字节）。
   闸 `TestReplayStopsAtAGivenTick`（0 / 500 / 1000 = golden 整局 / 1001 拒 / 头部 `content_hash` 翻一位要 FAIL 退 1）；
   变异三条红：去掉 drive（`stopped at tick 0`）、`drive` 多走一 tick（`stopped at tick 1`）、`open_checked` 的拒绝改成放行
   （最后这条原本全绿，补了 `content_hash` 那一段才红）。
   真录像（本机 roomd 录的 1,988 tick 一局）：`-at 1988` = 整局哈希 `0xa9b8a927f508618b`，`-at 0` / `500` 各不同，`1989` 拒。
   **`roomcli -fetch-replay … -play`**（2026-12-22）：取了录像接着放（和 `sim-dev --fetch-replay` 对齐；以前到落盘就退出）。
   落盘那个文件交给 `-replay` 那条路，`-archive` / `-expect` 照样可用。闸 `TestFetchReplayPlays`：gate / apid 都是 `httptest`
   替身，放的是新进仓库的 `hosts/roomcli/testdata/golden.wrpl`（528 字节，golden 那一局，`0xfafc2545691994d2`）；去掉交接
   那一行试过，红。CI 第 164 次（`db1cd9b`）6 格全绿、macOS 排队取消；第 165 次（`17fafd1`）全绿。
   同一天稍晚对着真的 gated / apid / PG 也验了（`TestSettlementReachesTheDatabase` 末尾：`-fetch-replay -play -expect <房间报的哈希>`，
   1,634 tick 放到同一个哈希；本机 `scripts/pg-local.sh up` 起的便携 PG；去掉交接那一行退 2，红）。
   这几刀（`-at`、虫子那一行、R6 的闸）之后整套闸表本机重跑过一次：47 条全过。
   **闸表第 47 条 `bot-rope-reply`**（2026-12-22）：两个 `--preludes --rope --reply` 的 bot 在挑过的图上
   （`-map-seed 0xa17e0002`）打完一局、真的甩了绳（`ropes c0=1`，`0x57f361c6c1f67f57`，3,012 tick，录像回放一致）。
   第 42 条为了走到绳索那条路显式关了应着，"绳索 + 应着"联机里一直没有闸 —— 这一条补上。图是
   `bot-match --rope --foe-rope on --seeds 64` 数出来的（128 局里 60 局甩过绳）。换成第 42 条那张图
   （`0xa17e0003`）试过：红在"c0 没选绳"上，和第 42 条注释里写的一致。本机 47 条全过。CI 第 162 次
   （`1840b14`，第 46 条）/ 第 163 次（`58b5e78`，第 47 条）：都是 6 格全绿、macOS 排队取消
   （第 24 条；153 / 161 / 162 / 163 / 164 五次，都没重跑）。第 166 次（`c6bd9f3`，`-fetch-replay -play`）全绿；第 167 次（`d65feae`，文档）macOS 排队取消（第六次）；
   第 168 次（`52014d8`，`-at`）全绿，macOS 这一列也跑了；第 169 次（`9180b42`）/ 第 171 次（`5c3de76`，
   R6 的闸）又都是 6 格绿、macOS 排队取消（第七、八次），第 170 次（`a1934dc`）全绿。macOS 那一列
   最近 12 次（160–171）里 7 次排队取消 —— 要么给它更长的排队时间，要么这一列只在手动触发时跑，是用户的决定。
   **CI 加 Android 列（2026-12-23）**：第 176 次（`2235947`）6 格绿、macOS 排队取消；第 177 次（`5961d62`，`android` job 第一次）
   Android 红在 `sdkmanager` 不在 PATH（退出码 127）、交叉编那一步是过的；第 178 次（`552434a`）macOS 排到了并绿、Android 同上；
   第 179 / 180 次同 177。第 181 次（`d334739`）Android 红在 `emulator -list-avds` 为空；第 182 次（`f8c967f`）查出 `~/.android/avd`
   根本不存在（avdmanager 没写）。第 183 次（`e6d5732`）**Android 绿**（交叉编 arm64 591 KB / x86_64 572 KB，模拟器上 golden
   `0xfafc2545691994d2`），其余 5 格绿，macOS 排队取消（最近 15 次里第 9 次），15 格矩阵跟着 skipped。
   这 8 次里 GitHub 的队列很慢：每次推送后排 7–15 分钟才开跑。
   **打 APK 的 workflow 写好了，还没跑过**（2026-12-23，`.github/workflows/apk.yml`，手动触发）：game-ci/unity-builder
   2022.3.62f1 + `buildMethod: BoomSquad.MobileBuild.BuildApk`（`Editor/MobileBuild.cs`：写包名 / IL2CPP / ARM64+x86_64 / 裁剪最低，
   `MobilePlugins.Install()` 装两份 `.so`，Build 热座场景，产物 `build/Android/boom-squad.apk` 当 artifact）。
   要用户加三个 secret：`UNITY_EMAIL` / `UNITY_PASSWORD` + `UNITY_LICENSE`（免费的 Personal 版没有可用于 CI 的序列号，要的是
   `.ulf` 许可证文件的内容 —— Unity Hub → Preferences → Licenses → Add → Get a free personal license，`C:\ProgramData\Unity\Unity_lic.ulf`；
   Plus / Pro 版用 `UNITY_SERIAL`；两个都没有时作业第一步报错退出。2026-12-24 按 game.ci/docs/github/activation 核对并改了 `apk.yml`）。工程里没有
   ProjectSettings/，第一次打开时 Unity 自己生成；这也是整个工程第一次用真的 Unity 编译，C# 那边大概率有要改的
   （替身是手抄的签名）。替身多了 BuildPipeline / PlayerSettings / BuildReport；`TestUnityEditorScriptsCompile` 编两个 Editor 文件。
   **想在装 secret 之前就先过一遍真编译，没成**（2026-12-24）：编辑器安装包不用许可证，已下到 `D:\UnitySetup\UnitySetup64-2022.3.62f1.exe`
   （3.5 GB），但它要管理员权限（`requireAdministrator`），7-Zip 也抽不出里面的文件（载荷是一整块 NSIS 数据流，不是能单独列的
   压缩包）。`TestUnityCompilesAgainstTheRealEditor` 已写好：机器上有编辑器（`D:\Unity\2022.3.62f1` 或 Hub 目录，或
   `UNITY_EDITOR_MANAGED`）就拿真的 `UnityEngine/*.dll` / `UnityEditor/*.dll` 当引用把全部 C# 编一遍，没有就跳过。
   人装一次（双击安装包，或 `UnitySetup64-2022.3.62f1.exe /S /D=D:\Unity\2022.3.62f1`），这条测试就会自己跑起来。
   **APK 只许横屏 + INTERNET 权限**（2026-12-24）：`MobileBuild.Configure()` 多写五笔方向（AutoRotation，只许两个横屏）和
   `Android.forceInternetPermission = true`（联机要连 gated / matchd）。`TestMobileBuildConfigureWritesAndroidSettings` 拿替身的
   `PlayerSettings.Log` 逐行核对十笔设置（`unity/Tests/MobileBuildSmoke.cs` 是入口）；变异：LandscapeRight 改 false → 红。
   **触屏方块在非 1080p 屏上画错了位置**（同一次提交修掉）：`OnGUI` 设了 `GUI.matrix` 缩放之后 `DrawTouch` 还按像素画，
   1280×720 上方块缩到左上 2/3 处、手指按的却是整块屏幕。现在经 `HudScale.TouchRect` 先除回 scale；冒烟 `-touch` 打
   `draw <宽>x<高> …` 两行（FIRE 的落点、全部方块是否落在手指那块），`TestCSharpHudScaleIsUniform` 核对。
   **手机上能开商城 / 个人页了**（2026-12-24）：布局多了两个键（右边、结束回合左边：shop = `HotKey.Shop` 1<<20、me = `HotKey.Profile`
   1<<21，桌面上的 Tab / P），`Update` 开头读一次触屏就先处理这两位；面板开着时 `TouchButtons.WhilePanel` 把其余的键滤掉
   （点面板里的按钮不能顺便开火），`DrawTouch` 只画那两个。冒烟 `-touch` 多了 9–13 帧；变异：WhilePanel 原样返回 → 红。
   **面板的按钮按手指的尺寸画**（同日）：`PanelMetrics.For(touch)` —— 有触屏时一行 48、按钮 130×44，桌面一行 24、按钮 90×20，
   商城 / 个人页的高跟着行数走（60 + 行 × 行高 + 50）。`DrawProfile` / `DrawShop` 用它 —— 这两个是 MonoBehaviour，只验到编得过；
   数字由冒烟 `-touch` 的 `panel mouse|touch` 两行核对（`TestCSharpHudScaleIsUniform`），变异：触屏行高改 24 → 红。
   **录像能关掉了，手机上也能控制**（2026-12-24）：`Esc` 关录像回局面（`CloseReplay`，地形整张重画：热座 `terrainDirty`、
   联机 `Room.TerrainDirty`）；放录像时触屏换 `TouchButtons.Replay()` 那张表（play/pause、+1、-1、back = Profile 位），
   表只在没有手指按着时换（换表会忘掉"这根手指是哪个键"），放录像时 Profile 位不再开 / 关个人页。冒烟 `replay 1–5` 帧；
   变异：back 改成 Shop 位 → 红。接线在 MonoBehaviour 里，只验到编得过。
   **CI 的 macOS 列多一步：iOS 的 `libsim_ffi.a`**（2026-12-24，`staticlib for iOS`）：`rustup target add aarch64-apple-ios` +
   `cargo rustc --crate-type staticlib`，只证明编得出来（不签名、不出 IPA）。**CI 194（`c0ba5ce`）这一步绿了**：`target/aarch64-apple-ios/release/libsim_ffi.a` 在 GitHub 的 mac 上编得出来。
   CI 192 / 193 / 195（`a6824cf` / `a9ee5ee` / `f138507`）又只有 macOS 列排队被取消，其余绿；196（`377acce`）同样只有 macOS 列被取消，其余 7 个作业绿；197（`f3e8673`）、198（`326bb75`）同样只有 macOS 列被取消、其余绿。199（`ffcb9e2`）、200（`e195b30`）、202（`4ed182d`）**全绿**
   （macOS 排到了）；201（`28c7c74`）、203（`35eb60b`）、204（`f5fdfc2`）只有 macOS 列被取消、其余 7 个作业绿；205（`10daec3`）、206（`502f16c`）**全绿**。
   `scripts/unity.sh`（2026-12-24）：装了编辑器之后在本机打 APK 的那一路 —— `where`（找编辑器、认 Android 模块；`UNITY_HOME` 可指定）、
   `build [apk]`（先 `android.sh build`，再 batchmode 执行 `MobileBuild.BuildApk`，日志 `target/unity-build.log`）、`install`（adb）、
   `logcat`。`TestUnityScriptFindsTheEditor` 拿临时目录里的假编辑器核对（变异：模块永远算有 → 红）。**本机还没有编辑器**
   （`D:\UnitySetup\UnitySetup64-2022.3.62f1.exe` 2026-12-24 11:08 下载了、没装）；Android 模块要在 Hub 里另加。
   **`.gitlab-ci.yml` 多了 `android` 作业**（2026-12-24）：runner 变量里有 `ANDROID_NDK_HOME` 才跑（`rustup target add` 两个目标 +
   `scripts/android.sh build`，只编不跑模拟器），没设就 `when: never`。管 runner 的人：装一份 NDK（r28 之类）、在 GitLab 的
   CI/CD Variables 里加 `ANDROID_NDK_HOME=<ndk 目录>`，这个作业就会自己跑起来。写完时只验了 YAML 能解析、脚本在本机跑过。
   **手机上放录像的进度条**（同日）：有触屏时挪到右边 (740, 118, 700, 40)，暂停 / 单步两个小按钮
   不画（右下角四个键就是它们）。只验到编得过。
   **刘海屏**（同日）：`SafeArea.FromPixels(Screen.safeArea)`，触屏按键的坐标相对安全区（`ReadTouches` 换进来、
   `HudScale.TouchRect` 换出去）。冒烟 `safe notch / middle / FIRE` 三行，`TestCSharpHudScaleIsUniform` 核对；
   变异：安全区偏移去掉 → 红。真机上没看过。
   **手机能连开发服务端了**（同日）：(a) `LISTEN=0.0.0.0 bash scripts/dev-match.sh` 让 gated / matchd 听所有网卡（matchd 问票据
   仍走 127.0.0.1），打一行 `dev-match: phone  gate http://<本机地址>:7900 match …:7950 api …:7960`，其余网卡也列出来；
   `DEV_MATCH_PLAN=1` 只打印两条命令（`TestDevMatchScriptBindsWhereListenSays`，三个变异：gate 跟着 LISTEN / 不读 LISTEN /
   非 0.0.0.0 也打 phone 行 → 都红）。(b) C# `ServerEndpoints`：主机名 ↔ 三个地址、`Pick`（上次填过的 > 场景里的；触屏机器上
   场景里是 127.0.0.1 就返回 null 先问）、框和按钮的位置（`HudScale.ServerBox / ServerButton`）；`BoomSquadRunner` 状态框右边
   多一个 **server** 按钮，框里一栏 + connect（已经在联机就只是 save，下次启动才连），地址记在 `PlayerPrefs`。
   `TestCSharpServerEndpoints` 核对冒烟 `server` 各行。接线只验到编得过；真机、防火墙提示、Android 软键盘都没看过。
   (c) **房间也得听所有网卡**（同日稍后补，`ffcb9e2` 只做到了 gate / matchd）：打局的那条 TCP 连接是 roomd，默认听
   127.0.0.1、派给客户端的也是它，手机到了"排到了"进不去。matchd 多了 `-room-listen`（roomd 绑的地址）和 `-room-advertise`
   （派单里写的主机名，端口不变）；`dev-match.sh` 在 `LISTEN=0.0.0.0` 时两个都填（`ROOM_ADVERTISE` 可指定）。
   `TestMatchdHandsOutTheAdvertisedRoomHost`（roomd 听 0.0.0.0、派 localhost，bot 和客户端都进得来、一局打完；变异：不换主机名 → 红）。
   顺带修了一个 Windows 上的真 bug：roomd 听 0.0.0.0 时 `ln.Addr()` 是 `[::]:端口`，它把这个地址交给同机的 bot，Windows 拨不通，
   bot 一个都进不来（第一次跑那条测试就是这样的 EOF）—— 现在"所有网卡"的地址换成 127.0.0.1 + 同一个端口
   （`roomd` 的 `TestBotsGetAnAddressTheyCanDial`，变异 → 红）。Linux 上本来拨得通，所以 CI 没抓过。
   (d) **`API=1 bash scripts/dev-match.sh` 连 apid 一起起**（同日）：账号进 PostgreSQL（gated `-db` 不再 `memory`，`API_DB` 默认是
   `scripts/pg-local.sh up` 打印的那个库）、matchd 带 `-api` + 录像目录（结算从录像放）、`LISTEN` 照样管 apid 的 `-listen`。
   `TestDevMatchScriptCanStartApidWithPostgres`（变异：去掉 `-api` / 账号回内存 → 红）。(a) 那条测试的 `plan` 改成了变参
   （`plan("LISTEN=…", …)`）；改的时候一度少写 `LISTEN=`，环境变量成了没有 `=` 的 `0.0.0.0`，Windows 的 CreateProcess 直接拒绝
   （"fork/exec … The parameter is incorrect"）—— 提交前在本机抓到、已修（`4ed182d` 的提交说明把它写成了"原有 bug"，不对，是那次改动引入的）。本机真起过一遍（`API=1` + 便携 PG）：三个端口都在听，窗口登录 alice 读到账号（player 381），
   排队 → bot 补位 → 一局 2928 tick 打完 → `settle … settled` 走 apid，录像落在 `target/dev-match/records`。手机上没试。
   CI 186（`8339d99`，手机 HUD）、187（`0e92808`）、188（`5c0d471`）、189（`be17a90`）全绿；190（`e7ae9b8`）、191（`d5b350c`）
   只有 macOS 列排队 15 分钟被取消（runner 一直没分到，和 185 同一种），其余 7 个作业绿，15 格矩阵跟着 skipped。
   **闸表第 46 条 `bot-pass`**（2026-12-22）：两个默认 bot 在挑过的图上（`roomd -map-seed 0xa17e0024`）
   打完一局、**真的有人主动结束回合**（`passes 1`，`0xbb6d990becf4b8b1`，录像回放一致）。"动完发现没有炮值得开就
   结束回合"这条路此前只在离线量具里见过 —— 第 39 / 41 / 42 / 45 条那几局 `passes` 都是 0，随机地图上 bot 站到
   那种位置的次数很少。图是 `bot-match --foe-preludes on --seeds 64` 里数出来的（默认对默认，五张图各有 1 次 pass，
   挑了回合数居中的那张）。去掉 `-map-seed` 试过：红在 `passes 0` 和"撞上第 41 条的哈希"两处。本机 46 条全过。
   收场那一行的 "(24 green + 21 that had to be red)" 去掉了（早就不是那个数）。
   **`bot-match --foe-preludes off`**（2026-12-22）：第七个选对手的开关 —— 对手是同一个 bot，只不先动
   （托管房间里"只站着打"的 bot；`--vs old` 还连位置价值一起关）。`driver::Outcome` 多了 `preludes_by_seat`，
   收场多一行 `preludes by seat  bot N / <对手> M`。顺手把 §5 记了很久的一笔欠账量了：默认配置（前奏 + 应着都开）
   对只站着打的 bot —— 粗网格每格 128 局：经典图 124 胜 4 负、伤害 50,425 对 20,551；岛屿图 99 胜 29 负、
   45,139 对 22,446、淹死 139 对 338。细网格（`--fine`）经典图 82 胜 46 负、41,975 对 34,290；岛屿图 65 胜 63 负、
  30,749 对 28,341（对半，在噪声里）。四跑都
   `preludes by seat` 对手那格是 0。新闸 `bot_match_can_face_a_bot_that_only_stands_and_shoots`。
   CI 第 157 次（`11addbc`）/ 第 158 次（`0455c35`）/ 第 159 次（`d5f533a`）/ 第 160 次（`06c1a58`）全绿。
   **带一份能直接 Play 的场景**（2026-12-22，`unity/Assets/BoomSquad/Scenes/HotSeat.unity` + `Editor/HotSeatScene.cs`
   + `BoomSquadRunner.cs.meta`）：手写的场景 YAML —— 一台正交相机（size 13.8，正好装下 51×26 格）+ 一个挂
   `BoomSquadRunner` 的物体，`hotSeat` / `hotSeatOpponentBot` 勾着；编辑器里能用菜单 **Boom Squad → Make hot-seat
   scene** 重新生成一份。脚本绑定靠 `.cs.meta` 里的 guid（`8976cd10…`，这个文件进仓库）。新闸
   `TestHotSeatSceneIsPlayable`（`hosts/matchd/unity_scene_test.go`）：guid 对得上、`hotSeat` 开着、场景里每个
   字段名都是那个脚本上真的 `[SerializeField]`、`terrain` / `worms` 指向的物体真的挂着对应组件（三条分支都试过，会红）。
   第一版场景漏了画画的两个物体（runner 判了空，能 Play 但屏幕上空）—— 同日补上：`Terrain` / `Worms` 两个子物体 +
   钉住的 `TerrainPainter.cs.meta` / `WormDrawer.cs.meta`，编辑器脚本 `Make()` 一起改。跳过：真编辑器里没打开过。
   CI 第 153 次（`0fca481`）红在 macOS 那一格（排了 15 分 02 秒被取消，同 §6 第 24 条；其余 6 格全绿，没重跑）；
   第 154 次（`a92c07a`）/ 第 155 次（`a463807`）/ 第 156 次（`2d08b86`）全绿。
   再前面是 **`driver::reach` 的变异验证**（`d03e6aa`，`scripts/bot-mutations.sh` M38–M40，三条全红）。CI 第 147 次
   （`d03e6aa`）/ 第 148 次（`e482145`）**全绿**，第 149 次（`292131b`）/ 第 150 次（`787c90a`，范围重申）/
   第 151 次（`b8f3837`，Unity 插件脚本）/ 第 152 次（`17c8b3c`，录像按版本选模拟器）**全绿**。再前面是（**风力**（`b9570f6`）：HUD 的第四块 —— 风本来就每回合存在 `State` 里
   （`wind`，`[-wind_max, +wind_max]` 里重抽，在哈希里），只是 `RenderView` 没带它；新加一个只读导出 `sim_wind(state) → (wind, wind_max)`
   （不动布局、不升版本），`Hud.ReadClock` 顺带读进 `Clock.WindBits / WindMaxBits`，回合那一行末尾多一段 `wind=-22%`（占上限的几成，
   往右吹为正；没有风 `wind=-`），`Hud.BarPixels` 是开发窗口那条条的长度，`WormDrawer` 照它在场地上沿画一条底 + 一条亮条。冒烟多三行
   `client   wind  tick T  bits= max= bar=` + 三段定死的 `hudwind`，`TestCSharpHudShowsTheWind` 先红后绿（第 1 tick 的 `bits` = Rust 单元测试
   钉死的 -433，两边各自读一次 `State.wind`），三处变异各红一次。编辑器里没看过（本机没 Unity）。再前面是 **验证债：版本 2 的录像**（`4c0a431`）：装饰物之前落的局是版本 2 的 `.wrpl`，C# 那条分支
   从没放过一份 —— `TestCSharpClientPlaysARecordedReplay` 现在把版本 3 那份切掉末尾、头部改成 2 放一遍（`content=N`、`verified=True`、谁都不戴），
   变异（C# 不认版本 2）红；顺手补了收场那两条变异（`target/hv/mut-debt.py`），第二批八条（热座键盘 / 替对手结束回合 / 两个人共用键盘 / 线程上想 / 个人页 / 商城两条 /
   装饰物）全红（`target/hv/mut-debt2.py`，只动 `target/`；§5），第三批四条（HUD 数活虫 / "戴着什么"那一块 / `Seek` 两条）全红
   （`mut-debt3.py`），第四批四条（`GateClient` 的局数列表 / 录像字节 / 真 apid 那条的录像和战绩）全红（`mut-debt4.py`，2026-12-22）；"联机打着的时候不给点"
的判断抽成 `ProfilePanel.WatchBlocked` 之后有了测试和变异（同一天稍后）；收场的平局那一支有了定死的点（`Hud.WinnerOf` / `GameOverLine`，
`mut-winner.py` 两条红）。再前面是 **准星线**（`f9d6900`）：Unity 壳里开发窗口那条瞄准虚线的
   对应物 —— `AimGuide.Read` 给出炮口（`sim_muzzle`）到线尾（方向走新导出的 `sim_dir`、长 `48 + power >> 9`）那一段，`WormDrawer` 画成一串白方块；
   冒烟 `-hotseat-bot 7` 多四行 `aimline` + 两行 `aim` + 收场后 `hidden`，`TestCSharpAimGuidePointsWhereTheShotGoes` 先红后绿、三处变异各红一次。
   编辑器里没看过（本机没 Unity）。再前面是 **收场**（`ce28d30`）：HUD 的 `Over` / `Winner`（收场之后还有虫子活着的那一队），hud 行末多 `over=队号`，
   `Lines()` 多一行 `game over   team 0 wins`；`TestCSharpHudNamesTheWinner` 先红后绿（第一版 `Winner` 忘了初始化成 `Nobody`，开局那行成了
   `over=0`，测试抓到）。编辑器里没看过（本机没 Unity）。再前面是 **回合计时**（`3a360d6`）：HUD 多一行 —— 第几回合、武器槽、瞄准相位还剩几秒（本地 1,800 tick 一回合、
   60 tick 一秒、向上取整）、瞄准角、力度；冒烟 `-hotseat-bot 7` 多三行 `turn` + 六行定死的 `hudclock`，`TestCSharpHudCountsDownTheTurn`
   先红后绿、两处变异各红一次。编辑器里没看过（本机没 Unity）。再前面是 **HUD**（`b745e10`）：`Hud.Read(SimMatch)` 每队活着的虫子几只、血加起来多少、轮到哪一队；Unity 壳里画在状态框
   右边、放录像 / 热座 / 联机三路都画；冒烟 `-hotseat-bot 7` 第 1 tick / 队 1 的回合 / 收场各一行 `hud`（seed 7：`0=400/4 1=400/4 … on=0` →
   `1=114/2 … on=1` → `0=227/3 1=0/0 … on=-`），`TestCSharpHudCountsTheLiving` 先红后绿。编辑器里没看过（本机没 Unity）。
   再前面是 **Unity 壳里的个人页**（`8e2012b`）：`ProfilePanel`（和商城面板共用抽出来的 `GatePanel`）= 登录 + 战绩三行 +
   最近 10 局；点开一局 `LoadReplayAsync` 把录像从 apid 拿来（新开一份 `ReplayPlayer`，tick 0），`BoomSquadRunner.Update` 看到
   `page.Replay != null` 就 `TakeReplay()` 交给 `Player`（进度条 / 暂停 / 单步都在）；没有录像的一局是 404，面板上的一句话。冒烟
   `-profile 1 -gate … -api … -name csharp` 对着录过一局的替身 apid：先点一局没有的（`refused: 404`），再点第一局放到底（`verified=True`）；
   `TestCSharpClientPlaysARecordedReplay` 多比这几行（先红后绿）。编辑器里没点过（本机没 Unity）。
   再前面是 **Unity 壳里的商城面板**（`0778299`）：`ShopPanel`（不靠 Unity 的普通类）`OpenAsync(gate, api, name)` =
   登录 + 钱包（新的 `GateClient.Wallet`）+ 目录 + 戴着的一览，四次请求都在线程池上、主线程只看 `Busy` / `State`；`BuyAsync` /
   `WearAsync`，被拒（402 / 409）留在 `Error` 里、面板还是 Ready，只有打不开才是 Failed；`BoomSquadRunner` 按 Tab 开 / 关，右上角一块
   OnGUI（只编过）。冒烟 `-shop 1 -gate … -api … -name shopper`（真 gated + 替身 apid），`TestCSharpShopPanelOpensBuysAndWears`
   先红（`unknown flag -shop`）后绿；apid 不在家那一遍退出 2。编辑器里没点过（本机没 Unity）。
   再前面是 **热座里两个人共用一个键盘**（`221f43e`）：`BoomSquadRunner` 勾 `hotSeatTwoHumans` 就不起 bot、
   也不替对手结束回合，轮到谁同一套按键就是谁的（`Seat.Poll(Local, 轮到的那一方, …)`）；冒烟 `-hotseat 7 -two-humans 1`（席位 1 的键盘帧
   一行 `keys seat 1 …`），`TestCSharpHotSeatTwoHumansShareTheKeyboard` 先红后绿。编辑器里没两个人按过（本机没 Unity）。
   再前面是 **放录像能拖进度条**（`3a91b78`）：
   `ReplayPlayer.Seek(to)` 从一份新开的局重放到 `to`（录像确定，倒回去只有这一条路；自己清空再记下挖过的块，`CarvedTotal` 重头数）；
   Unity 里空格暂停 / 继续、`.` `,` 单步、框下面一条进度条 + 两个按钮（`OnGUI` 只记下拖到哪，`Update` 里才 `Seek`）。冒烟
   `-play-replay FILE -seek-check 1`：放到 2/3 倒回 1/3 的哈希 = 一份新开放到 1/3 的；拖到末尾 `Verified`；拖回 0 再放到底块数一样多。
   `TestCSharpClientPlaysARecordedReplay` 多比这三行（先红后绿）。编辑器里没拖过（本机没 Unity）。
   再前面是 **Unity 热座里 bot 想的一步放到线程上**（`2f0d3c5`）：
   `Thinker::wants_think(&State)` / `sim_bot_wants_think` 说这一 tick 会不会去想（轮到它、这个回合的最后一步还没发出去）；C# `BotSeat.BeginThink(match)`
   要就把 `sim_bot_think` 交给线程池、立刻回来（`Thinking`），之后每帧 `Poll()`（没好 -1）；**想的时候 sim 不走** —— 停着的这一局就是线程
   看到的局面，帧的 tick 等于停着的 tick，和同步想的逐字节一样，所以不用拷快照。`BoomSquadRunner.Update` 轮不到本地席位先 `BeginThink`，
   回 true 这一帧不走 sim（画面照刷）。冒烟 `-hotseat-bot 7 -threaded 1`（收场多 `on-thread=38`），`TestCSharpThreadedBotSeatPlaysTheSameGame`
   拿它和同步那遍比 ticks / frames / hash / turns / winner / decisions，一模一样（先红后绿）。编辑器里没按过（本机没 Unity）。
   再前面是 **gated / apid / matchd 的 HTTP 端口也让内核挑**（`b2ac5fb`）：
   三个宿主都从 `http.ListenAndServe` 改成 `net.Listen` + `http.Serve`，日志 `listen` 那行报的是真正在听的地址，多一个 `-addr-file`
   （一行 `http=地址`；写的那一半是新包 `hosts/internal/addrfile.Write(file, key, addr, …)`，battled 的三行也改走它）。matchd 的
   测试里二十来处 `freePort(t)` + `host(...)` + `"-listen"` 都改成 `chain.startHTTP(t, name, bin, args…)`（`-listen 127.0.0.1:0
   -addr-file <链路目录>/<name>.addr`，等到文件才回 `http://…`；要自己起进程的两处用它的两半 `httpListen` / `awaitHTTP`），
   `testutil.FreePort` 删了 —— 仓库里没有一处再"先拿一个端口"。`TestHTTPHostsListenOnPortsTheKernelChose` 先红后绿。§6 第 34 条
   的四半（roomd / battled / 三个 HTTP 宿主）到这一刀全做完。同一次推送还带 **`BotDecision` 挪进 SimNative.cs**（`08dc32c`）：
   CI 的桥冒烟只编三个 C# 文件，第 125 次运行 Windows 列红在 CS0246（本机手编和 Go 测试都带着 BotSeat.cs，所以本机看不见；§6 第 36 条）。
   再前面是 **热座：对手是 bot**（`370022d`）：`bot::seat::Thinker`（`crates/bot/src/seat.rs`）替一个席位想 ——
   宿主每个 tick 调一次 `think(&State, &mut Vec<InputFrame>)`，拿回这一 tick 该喂给 sim 的帧，推演在一份 State 的拷贝上做；
   `sim-ffi` 导出 `sim_bot_new / sim_bot_think / sim_bot_free`（原生库才有，wasm 那一列不编 bot）；C# 是 `BotSeat`（`Think(match)`
   返回几帧）；`BoomSquadRunner` 多一个 `hotSeatOpponentBot`（默认勾）：轮不到本地席位先问它，它没帧才 `AutoPass`。冒烟
   `-hotseat-bot 7`（两个 bot 打到 GameOver，喂过的帧重放一遍哈希一样）和 `-hotseat 7 -opponent bot`（场景那条路的形状）；
   `TestCSharpBotSeatPlaysAMatch` / `TestCSharpHotSeatOpponentIsTheBot` 先红后绿；Rust 的 `two_thinkers_play_the_drivers_game`
   钉着 Thinker == driver（哈希、tick 数、帧日志逐字节一样）。想的那 0.2–0.3 秒这一刀还是同步的（主循环停着），最上面那一刀放到了线程上。
   编辑器里没按过（本机没 Unity）。再前面是 **battled 的端口也让内核挑**（`75bc23c`）：battled 多一个 `-addr-file` —— `-listen` / `-control` / `-grpc`
   都可以给 `127.0.0.1:0`，它把真正在听的地址写进去（每行 `game=` / `control=` / `grpc=`，没开 gRPC 没有最后一行；日志 `listen`
   两行报的也是真地址），`hosts/internal/testutil` 多一个 `ReadAddrFile`（等文件里每个键都有了）；battled 包自己的 `newTestBattle`、
   matchd 的 `startBattled`（redis 队列那条也走它）、botworker 的 `newQueueEnv` 都改走它，不再 `FreePort` 拿号递给子进程。
   `TestAddrFileNamesThePortsItListensOn` 先红后绿。这是 §6 第 34 条"真正的解法"的 battled 那一半（第 91 / 94 次运行就是它的
   game / control 撞号）；当时剩下的 gated / apid / matchd 自己的 HTTP 端口是最上面那一刀补上的。
   再前面是 **热座：对手的回合自动结束**（`df94e98`）：`HotSeat.AutoPass(match, slot, seats)` —— `Poll` 没发帧
   （轮不到本地）时调它，别的席位能输入了就数着，数满 `AutoPassAfter`（默认 60）发一帧它的 `EndTurn`，结算中 / 轮到本地时清零；
   `BoomSquadRunner` 多一个 `hotSeatAutoPassTicks`（0 = 不替，等对手 30 秒超时），状态框里 `(waiting)` 分成 `(settling)` /
   `(opponent's turn, passed automatically)`。冒烟 `-hotseat 7 -autopass 60`：`TestCSharpHotSeatPassesTheOpponentsTurn` 先红后绿
   （正好两次、都是席位 1；第一次之后 60 tick 本地拿回回合、第二次在本地回车之后 119 tick；键盘的帧还是 19 帧；收场
   `ticks=586 frames=21 hash=0x2d278d3585c0dfc8 turns=5`，不替的时候是 `ticks=2207`）。编辑器里没按过（本机没 Unity）。
   CI 第 128 次（`ec0efab`）/ 第 129 次（`c0529ea`）（商城面板那刀的两个交接）**红在 macOS 那一格**：`aarch64-apple-darwin` 排队 15 分钟
   没排到 runner、被平台取消（`runner` 空、没有日志；128 是 15:42:14→15:57:16Z，129 是 15:42:56→15:57:58Z，都正好 15 分 02 秒），12 格
   矩阵跟着 skipped；拿到 runner 的六列全绿（129 的闸表 14 分 19 秒、45 条，bot-noise 8,267 tick；Windows 列 5 分 20 秒）。仓库是公开的、
   macOS 不记分钟，githubstatus.com 当时没有事故；和代码无关（这两刀只改 HANDOFF.md）；和 §6 第 24 条同一种（runner 紧张、排队到点
   被取消）。没重跑（重跑要你点头）；后面的推送自己再排：第 131 次（`3ad91db`）的 macOS 那一格排了 5 分钟（16:02:39 → 16:07:38Z）
   排到了、绿了，矩阵也绿了。CI 第 140 次（`76f78b0`，只改文档）**又红在 macOS 那一格**（15 分 02 秒排队被取消，同 §6 第 24 条；没重跑），
   第 141 次（`4002f3a`，风力那刀的交接）**同样红在 macOS 那一格**（17:08:08 → 17:23:09Z；Windows 列 4 分 04 秒绿 —— `TestCSharpHudShowsTheWind`
   和 Rust 的 `sim_wind_hands_out_the_turns_wind` 在那一列上过了；没重跑），第 142 次（`59ab42e`，只改文档）全绿，第 143 次（`88a6d5f`，
   "不给点"那刀的交接）同一种红（其余五列绿），第 144 次（`9cf0f5d`，收场平局那刀的交接）/ 第 145 次（`377dc61`，只改文档）**全绿**
   （144 的 macOS 排到就跑、矩阵也绿：收场平局那刀的代码七列全过；145 全绿：macOS 排了 10 分钟才排到，闸表 12 分 56 秒）。CI 第 136 次（`f9d6900`，准星线那刀的代码）**又红在 macOS 那一格**（16:40:17 → 16:55:19Z，正好 15 分钟、
   空 runner、矩阵 skipped；同 §6 第 24 条；没重跑），同一份代码的第 137 次（`f320100`，那刀的交接）全绿；第 138 次（`2bf00f0`）/
   第 139 次（`3722956`）全绿；第 140 次（`76f78b0`，只改 HANDOFF.md）写这段时还在排队。CI 第 132 次（`10df812`）/ 第 135 次（`8b32cb3`）**又红在 macOS 那一格**（同样排队 15 分钟没排到、被取消；
   这两个提交只改 HANDOFF.md / README.md；没重跑），中间的第 133 次（`8da8082`）/ 第 134 次（`7632901`）全绿（macOS 各排了 5 分钟；134 的闸表
   13 分 51 秒、bot-noise 8,435 tick；Windows 列 5 分 47 秒；§3）。CI 第 130 次（`fa61c33`，个人页那刀的交接）/ 第 131 次（`3ad91db`，HUD 那刀的交接）**全绿**
   （macOS 那一格分别排了 10 分钟 / 5 分钟才排到；131 的闸表 14 分 12 秒、45 条，bot-noise 8,429 tick；Windows 列 3 分 56 秒；§3）。
   CI 第 127 次（`ba0b4b0`，线程上想那刀的交接）**全绿**（闸表 14 分 07 秒、45 条，bot-noise 8,441 tick；Windows 列 4 分 48 秒，
   线程上想的那条 C# 测试过了；§3）。CI 第 126 次（`f4eb906`，HTTP 端口那刀的交接）**全绿**（闸表 13 分 35 秒、45 条，bot-noise 8,045 tick；Windows 列 5 分 24 秒，
   C# 桥那一步过了；§3）。CI 第 125 次（`653c0a2`，热座 bot 那刀的交接）**红在 Windows 列**的 C# 桥那一步（`SimNative.cs` CS0246：`BotDecision` 在
   BotSeat.cs 里，冒烟脚本不编它；`08dc32c` 修），其余六列绿（闸表 13 分 32 秒、45 条，bot-noise 8,147 tick；§3）。
   CI 第 124 次（`982c71a`，battled 端口那刀的交接）**全绿**（闸表 14 分 6 秒、45 条，bot-noise 8,423 tick；Windows 列 4 分 35 秒；§3）。
   CI 第 123 次（`5fbbe53`，热座自动过那刀的交接）**全绿**（闸表 14 分 32 秒、45 条，bot-noise 8,633 tick；Windows 列 4 分 46 秒；§3）。
   CI 第 122 次（`35b7174`，端口那一刀的交接）**全绿**（闸表 15 分 6 秒、45 条，bot-noise 8,633 tick；闸表的 `start_matchd`
   不传 `-room-ports` 之后 27–31 条照常绿；Windows 列 4 分 18 秒；§3）。再前面是 **房间的端口由内核挑**（`2045d9d`）：roomd 多一个 `-addr-file`（听 `:0` 之后把真正在听的
   地址写进去，先写旁边的 `.tmp` 再改名），matchd `-room-ports` 的默认改成 `0` —— 每开一局让 roomd 听 `127.0.0.1:0`，
   `awaitAddr` 等到文件、连得通才把地址交给排队的人（`match    room N on …` 挪到那之后）；基数是 0 时**每个**房间都听 `:0`
   （第一版把 0 当基数往上数，第 2 个房间听 `:1`、第 3 个 `:2`，Windows 上都听得上 —— 测试按"端口不小于 1024"抓到的）。
   这是 §6 第 34 条记的"真正的解法"的 roomd 那一半（CI 第 119 次运行 `TestMatchdRunsSeveralRoomsAtOnce` 的 room 4
   `bind: address already in use` 就是这个毛病）。测试 `TestRoomdWritesTheAddressItListensOn` / `TestMatchdRoomsListenOnKernelPorts`
   先红后绿；matchd 包的测试和闸表的 `start_matchd` 都改走默认。battled 的 game / control 端口和各服务的 HTTP 端口还是
   测试先拿号再监听，没动。CI 第 121 次（`a954526`，热座那刀的交接）**全绿**（闸表 14 分 27 秒、45 条，bot-noise 8,633 tick；
   Windows 列 4 分 3 秒；§3）。再前面是 **热座：本地一局用键盘打**（`ca3de4e`）：`HotSeat.cs`（纯 C#）照 sim-dev `controls.rs` 的映射把按键
   变成帧，`SimMatch.LocalSpec(seed)` 开局、每个 tick `Poll` → `Step`，不要服务端；冒烟 `-hotseat 7` 按一份写死的按键表打一局，
   `TestCSharpHotSeatMapsKeys` 逐行核对 19 帧（走路 / 瞄准跟着朝向翻 / 力度 / 选武器 / 跳 / 开火 / 结束回合，对手的回合一帧不发）；
   `BoomSquadRunner` 多一个 `hotSeat` 开关（`ReadKeys(Input.GetKey / GetKeyDown)`），替身补 `KeyCode` / `Input`。**编辑器里没按过
   一个键**（本机没 Unity）。CI 第 120 次（`26ea6c5`）**全绿**（闸表 13 分 37 秒、45 条，bot-noise 8,423 tick；Windows 列 3 分 22 秒 ——
   第 119 次红的那条放录像测试补零之后绿了；§3）。再前面是 **测试里期望的终局哈希补零到 16 位**（`e174cbc`）：CI 第 119 次 Windows 列红在上一刀的测试 ——
   C# 摘要是 `{5:x16}`，Go 这边用的 `%x`，终局哈希最高一位是 0 的局（`0x098414ea806ef047`）对不上；录像本身放得对
   （`verified=True`、`content=320`）。改成 `%016x`。同一轮闸表作业红在 `TestMatchdRunsSeveralRoomsAtOnce`：room 4 的端口
   `bind: address already in use`（§6 第 34 条那种，不是这一刀的），没重跑。
   再前面是 **C# 放一份带自定义内容的录像 + 四条拒收**（`deb48bf`）：
   `TestCSharpClientPlaysARecordedReplay` 里 battled 带 `-rules content/rules-example.txt`，录下来的是版本 3 **带 320 字节的内容块**
   （之前放的只有默认内容，C# 切内容块那一段没被真文件走过）：Go 拿 wasm 问出长度核对文件，C# 放到同一个哈希、摘要多 `content=320`
   （先红：没有这个数）；再造四份坏文件（截了尾、帧数多一帧、tick 乱序、"戴着什么"的块坏了）要求退出 1 + `client   FAIL`。
   CI 第 118 次（`56ac439`）**全绿**（闸表 13 分 7 秒、45 条，bot-noise 8,129 tick；Apple 1 分 25 秒、矩阵 12 格；§3）；
   第 119 次（`f55fe68`，这一刀的测试）红在上面说的两处；第 120 次（`26ea6c5`）全绿。
   再前面是 **Unity 场景里看录像的入口**（`47ba797`）：
   `BoomSquadRunner` 多一个 `replayFile`：填了就不联机，`Start` 读文件、`new ReplayPlayer`，`Update` 按真实时间攒 tick
   （`replayTicksPerSecond`，默认 480）喂 `ReplayPlayer.Step()`，地形 / 虫子 / 装饰物走和联机时同一个两个画画的组件
   （`WormDrawer.Sync(SimMatch)`、`TerrainPainter.Sync(SimMatch, carved, dirty)`，联机那一路的 `Sync(session)` 变成壳），
   帽子按 `Replay.Worn` 戴（版本 3 才有）；`ReplayPlayer` 多了 `CarvedThisFrame` / `CarvedTotal`（和 `RoomClient` 同一个形状）。
   先红后绿：`TestCSharpClientPlaysARecordedReplay` 放出来数到的 TerrainCarved 要和联机打同一局时数到的一样（先红：摘要
   没有 `carved=`）；`TestUnityShellCompiles` 先红在 CS1501 / CS1503 再绿。**场景里的播放没跑过**（本机没 Unity）。
   CI 第 117 次（`f570b84`）**全绿**（Apple 列这次排到了机器、矩阵 12 格也跑了；§3）。
   再前面是 **Unity 场景里按名册给对手的虫子戴装饰物（几何体）**（`2161a21`）：
   `Hats.cs`（新，不碰 UnityEngine）：`Hats.Of(id)` 形状看前缀、颜色看字节和 —— 和开发窗口 `draw.rs` 的 `worn_glyph` 同一张
   判据；`Hats.Table(roster, teams)` 名册 → 一席一段。`OnlineSession` 构造时多给 apid 的地址就在排到之后、握手之前自己问一次
   名册（拿不到不挡打局），`Roster` / `Worn` 两样露出来；`WormDrawer.SetWorn(Session.Worn)` 给每只虫子头顶上一排小方块
   （帽檐 + 帽身 / 十字 / 皮肤 = 把球调色 / 小方块），`BoomSquadRunner` 多一个 `api` 字段。先红后绿：
   `TestCSharpSmokeNamesTheHats`（冒烟 `-hats`，不联机）、名册那条多一行 `client   session worn 0=hat_party,grave_cross 1=-`
   和"会话自己问的那次排第 1"（十条路径）；`TestUnityShellCompiles` 编过。**场景里没在编辑器里跑过**（本机没 Unity）——
   帽子偏不偏、皮肤的颜色好不好看都没看过；贴图 / 商店界面是 M6 的 UI。CI 第 116 次（`299dc0e`）lint 绿了（fmt 补上）、
   闸表 / Windows / Linux / wasm 绿，**Apple 列没排到机器**（0 步、15 分钟后取消）、矩阵跳过，没重跑（§3）。
   再前面是 **开发窗口里把每队开局戴着的画在虫子头上**（`f9ee4bb`）：
   `sim-dev --match` 拿到的名册（`shop::worn_table`，下标 = 席位 = 队）和版本 3 录像里那一块都递给 `draw_frame`（新参数
   `draw::Worn`）：那一队每只活着的虫子头顶上方（血条、回合标记之上）一排 5×5 的形状，`hat_*` 帽檐 + 帽身、`grave_*` 十字、
   `skin_*` 环、别的前缀一个点，颜色看 id 的字节和；热座 / `--connect` / 老录像是空表。先红后绿两条（`draw.rs`、`shop.rs`）；
   窗口要人开着看，没手工跑。顺手 `cargo fmt --all`：上一刀三个文件没过 rustfmt，CI 第 115 次（`56ea810`）因此红在 lint 作业
   （其余作业绿、矩阵跳过，§3），这一刀之后 `cargo fmt --all --check` 本机干净 —— **以后提交前跑它，clippy 不查格式**。
   Unity 场景里那一半是下一刀（`2161a21`）。再前面是 **录像里带上每个席位开局戴的（容器版本 3）**（`4a7fbb1`）：
   `.wrpl` 的 `format_ver = 3` —— 内容块之后再附一块"每个席位开局戴的装饰物"（`u8 席位数 | 每席 u8 件数 |
   每件 u8 长度 + ASCII id`，自描述、不超过 8 席 × 8 件、id `^[A-Za-z0-9_-]{1,32}$`），长度在头部第 96 字节的 u16
   （`_reserved[0..2]`）。matchd `record()` 问 apid 来的 `seating.worn` 递给 roomd（`-worn "hat_party:grave_cross,"`，
   `worms.WornList` → `InputOnlyRecorder.SetWorn`）或写进开局契约（JSON `worn` / gRPC `repeated string worn = 11`，battled
   `SetWorn`）；默认内容的房间也把 320 字节默认内容写进去。读的人三家切在同一处：Go `worms.SplitReplay`（`ReplayOutcome` /
   对账 / `roomcli -replay` 一席一行 `replay   seat 0 wears hat_party,grave_cross`）、Rust `sim::replay::WornBlock`（`sim-dev --replay`
   打 `-- replay seat 0 wears …`）、C# `Replay.Worn`（冒烟 `-play-replay` 一席一行）。先红后绿：sim 3 条、sim-dev 1 条、worms 2 条、
   matchd 链路 3 条（roomd / battled HTTP / gRPC）、C# 冒烟那条多两行；闸 38 的录像那一半手工重跑不变。本机 `go test ./...`
   （PG 开着）、clippy 全绿。**Unity 场景里按 `RosterSeat.Worn` / `Replay.Worn` 画帽子还没做**（§8）。CI 第 114 次全绿（§3）。
   再前面是 **把戴着的装饰物带进房间（`GET /v1/battle/roster`）**（`48e2302`）：拉的模式 —— 房间协议不动，客户端排到之后拿对局号向 apid 换名册。matchd 开局前替每个席位问一次 apid
   `GET /v1/cosmetic/worn`（`wornOf`，走 `gateDo`、5 秒；拿不到记一行日志、当作没戴，不挡开局），`POST /v1/battle/start`
   多一个 `worn=`（一席一项、项内 id 用 `:` 连），econ 存进 `battle_record.worn`（`TEXT[]`，迁移 009，`ErrWornPerSeat`）；
   `GET /v1/battle/roster?battle=ID` 一席一行 `<席位> <账号> <id,id… | ->`，只有打过这一局的人拿得到（不是自己的局 404，同录像）。
   排队的回答多了第五行 `battle <id>`（`Assignment.Battle`，Redis 队列的 `resultMsg` 也带）：roomcli 打
   `client   roster battle …: 0=N:hat_party,grave_cross 1=0:-`；roomnet `roster` / `RosterSeat` + sim-dev `--match` 打
   `-- seat 0: player N wears hat_party, grave_cross`（中文 `-- 席位 0：账号 N 戴着 hat_party、grave_cross`），拿不到打
   `-- roster … unavailable` 照样进房；C# `GateClient.Roster` / `QueuedSeat.Battle` / `OnlineSession.Battle`，冒烟打
   `client   roster N seats`、一席一行。先红后绿（apid 表 4 行 + `roster_test.go`、econ 1 条 PG、matchd 2 条链路、roomnet 3 条、
   sim-dev 1 条、C# 替身 + 真 apid 两条），变异 `target/hv/mut-apid-roster.py` 3 条 / `mut-rust-roster.py` 5 条 /
   `mut-csharp-roster.py` 2 条 / `mut-gate-timeout.py`（四类请求）全红；本机端到端 `target/hv/roster-e2e.sh` 对着真 gated +
   apid + PG + matchd（roomd + bot 补位）两局：roomcli 和 sim-dev 打的名册、curl 问的 `0 1 hat_party,grave_cross` 一致，
   别人的会话 404、坏对局号 400。画在对手身上还没做（§8）。
   再前面是 **装饰物戴上（`--wear` / `POST /v1/cosmetic/wear`）**（`679f40e`）：
   买了之后戴上的服务端一半 + 三个客户端：戴的存成第二个 bitset `player_cosmetic.worn`（迁移 008），只能戴已有的（404
   `not owned` / `no such cosmetic`），种类 = id 第一个 `_` 前面那截（帽子 / 墓碑 / 皮肤）每种只戴一件、再戴一件就是换；
   apid `POST /v1/cosmetic/wear?id=ID` / `GET /v1/cosmetic/worn`（一行一个 id）；roomnet `wear` / `worn`；sim-dev
   `--wear ID --name NAME` 打 `-- wearing hat_crown, grave_cross`、`--shop` 里正戴着的标 `worn`；C# `GateClient.Worn / Wear`，
   冒烟 `-api` 最后打 `client   worn 1 hat_party` / `client   wearing hat_party grave_cross`。先红后绿（econ 1 条 PG、apid 8 行、
   roomnet 1 条、sim-dev 5 条、C# 替身 apid 那条），变异 `target/hv/mut-csharp-wear.py` 两条全红；本机端到端 `target/hv/wear-e2e.sh`
   对着真 gated + apid + PG 戴、换、被拒、中文都对。
   再前面是 **sim-dev 拿录像回来看（`--fetch-replay`）**（`995166a`）：
   `sim-dev --fetch-replay BATTLE --name NAME [-o FILE]`：登录、`roomnet::fetch_replay`（`GET /v1/replay?battle=…`，带会话）
   把 `.wrpl` 的字节原样拿回来（`request()` 拆出 `request_raw()`，`\r\n\r\n` 在字节里找）、写进 `<battle>.wrpl`（或 `-o FILE`）、
   打 `-- saved … (N bytes); opening it`、交给 `--replay` 那条路打开。对局号在解析参数时就要是 `^[A-Za-z0-9_-]{1,64}$`
   （它拼成文件名）、要 `--name`、和 `--match` / `--connect` / `--replay` / `--shop` 互斥。先红后绿：roomnet 1 条、sim-dev 2 条
   （参数那 8 种坏法；原因就是用法时用法只打一遍 —— 之前 `--shop` 不带 `--name` 这类错都打两遍）；本机端到端
   `target/hv/fetch-e2e.sh` 对着真 gated + apid + matchd 打一局（1951 tick、528 字节）再拿回来，和 matchd 落盘的逐字节相同；
   `nope` / 别人的局 404 退 2。坑：`apid` 要带和 matchd 同一个 `-service-token` 文件，否则 matchd 开局那一步 401、队列 503。
   再前面是 **C# 客户端读商城目录、买东西**（`ba80f4b`）：
   `GateClient.Catalog(session)`（`GET /v1/catalog` → `CatalogItem[]`）和 `GateClient.Buy(session, id, key)`（带 `Idempotency-Key`
   的 `POST /v1/cosmetic/buy?id=…` → `Wallet`；402 / 409 / 404 是 `GateRefusedException`）；冒烟 `NetBridgeSmoke -api` 打完之后
   打目录、买第一件还没有的。替身 apid 那条（CI 的 Windows 列）先红在 "did not print client   catalog 2 items"，绿后期望四行
   新输出和第 5 / 6 次请求的路径；真 apid + PG 那条（本机）`catalog 5 items`、`bought grave_cross refused: 402`；变异
   `target/hv/mut-csharp-shop.py` 五条全红。场景里的商店界面还没画。再前面是 **商城目录接口 + 开发窗口里能看能买**（`11357c4`）：
   apid 多了 `GET /v1/catalog`（一件一行 `id price owned`，按 id 排序）；roomnet 多了只用 std 的 `catalog()` / `buy()`
   （`request()` 多一个加请求头的参数，`Idempotency-Key` 从这里走；被拒和 `duplicate` 都是带原文的错）；sim-dev 多了
   `--shop --name`（目录打在控制台上）和 `--buy ID --name`（买一件、打买完的钱包），不开窗口、不打局，和 `--match` /
   `--connect` / `--replay` / `--rules` 互斥。先红后绿：apid 2 行、roomnet 4 条、sim-dev 3 条；本机对着真 gated + 真 apid +
   本地 PG 跑过整条路（340 金币买 `hat_party` → 140 金币；再买 409、钱不够 402、不卖 404、中文目录 `已拥有`）。
   窗口里的商店界面和"戴上"（装备）还是 M6 的 UI，没做。再前面是 **bot 的手抖接到联机**（`a55fb90`）：
   库里的 `BotConfig::noise`（出炮那一步的角度、力度各挪 ±N，噪声是局面的函数）此前托管 bot 从没用过；现在
   `bot-seat --noise N` ← `roomd / battled -bot-noise N` ← `matchd -bot-noise N`、`dev-match.sh` 的 `BOT_NOISE=N`，
   默认都是 0（默认值没有改，给谁抖是产品决定）。`bot-match --foe-noise N` 量过：手稳的 bot 对抖 8 的赢 91%、
   对抖 16 的赢 98%、对抖 32 以上几乎全赢。闸表第 45 条 `bot-noise`（44 → 45 条），本机对着旧二进制红、重编后 45 条全过。
   再前面是 **每局换一张图**（`dd8e6b2`）：
   `matchd -map-seed random` 每开一局现抽一个种子，种类从 `-map-kinds`（默认 `0,1`）里挑、低 56 位 crypto/rand，照旧经开局契约到
   房间和录像；日志 `map      room N seed 0x…`；roomcli 加 `-idle`（站着不动，随机图上 golden 脚本不一定打得完）；`dev-match.sh`
   默认 `MAP=random`；matchd 的默认还是 golden。先红后绿 4 条（两个单元、battled 和 roomd 两条端到端），变异
   `target/hv/mut-map.py` 七条全红。再前面是 **按负载挑的两条端到端改掉写死的期望**（`89f5549`，CI 第 104 / 106 次红的原因：
   测试写死"第一局在 B"，可两个真 battled 采样的整机 CPU 不一样；轮转和"没答应的排最后"挪到假 battle 的单元测试里）和 **按等级分凑人**（`a4129de`）：
   `matchd` 排队时拿会话问 apid `/v1/profile` 要等级分，`pick` 让排头当锚、窗口 200 起每秒宽 100、合得来的按差挑；
   凑不满且没等够 fill-after 谁也不动，等够了只带合得来的人、其余给 bot；未知等级分照旧先来后到；Redis 队用同一个
   `pick` + 按账号原子拿走；先红后绿 9 条（含三个 roomcli 的端到端），变异 `target/hv/mut-mmr.py` 八条全红。
   再前面是 **C# 客户端放录像**（`0369677`）：
   `Replay.Parse` 读 `.wrpl` 的头部并核对长度 / 帧数 / tick 顺序，`ReplayPlayer.Step` 一个 tick 一个 tick 地喂（同
   `worms.ReplayOutcome`），放完比终局哈希；冒烟 `-play-replay`；对着 battled 录下的那一局（1694 ticks）核对一致、头部翻一位
   就 `verified=False`；变异 `target/hv/mut-csharp-replay.py` 三条全红。再前面是 **C# 客户端问战绩、拿录像**（`e45b81f`）：
   `GateClient.Profile / Matches / FetchReplay` 三条带会话的 GET，冒烟 `-api` 打完之后问一遍 —— 先等到这一局 settled 再读战绩
   （反过来会赶在结算入库之前、数出 0 局）；替身 apid 的那条 CI 的 Windows 列跑、真 apid + PG 的那条只在本机跑；变异两条全红。
   **排到了席位却不来的人**（`06a3e9c`）：
   `waitReady` 等满一个 `-abandon-after` 就把还没准备好的席位交给 bot（`OnAbandoned` 多一个 `started`，开局前的 bot
   不带 `--resume`、坐下说 `Ready`）；原来要陪他等满两分钟再作废。先红后绿，变异 `target/hv/mut-noshow.py` 六条全红；
   battled 那边的同一条端到端（`c079c5e`）。它漏的一种同日稍后补上（`a07ca5e`）：连上了却不说 `Ready` 的人 ——
   交出席位之前先把那条还挂着的连接收掉，接手的 bot 不再撞 `SeatTaken`；roomcli `-never-ready` 当那个客户端；变异两条全红。
   同一次推送里还有 **matchd 退了不碰 battled 的局**的端到端（`e1114c3`）。**录像目录的留量 `-record-keep`**（`ac829dd`）：
   matchd / battled 起来先扫一遍、之后定时删掉比它老的 `.wrpl`，默认不给 = 原样；先红后绿，变异 `target/hv/mut-sweep.py` 八条全红。
   **`roomcli -fetch-replay <battle>`**（`ef5b310`）：
   手上取录像的命令 —— 登录、向 apid 要自己那一局的 `.wrpl`、落成文件，apid 不给就把原话说出来、退 2；同一次提交里把 battled 的
   health 测试改成"先开一局再问收场中"（CI 第 96 次运行红在探活和进程退出赛跑，见 §3；第 97 次运行全绿）。**录像接口 `GET /v1/replay?battle=ID`**（`1bf7c0d`）：
   战绩的下一半 —— 带会话拿自己打过的那一局收场时录下的 `.wrpl`（字节和 matchd / battled 落盘的一样）；先问库这一局里坐了谁
   （`econ.BattlePlayers`），不是自己的局和不认识的局回同一句 404；先红后绿，变异 `target/hv/mut-replay.py` 八条全红；
   `8cc348b` 把 battled 那条链路也验了录像。
   **拿空端口的拿法第二版**（`a5f32dd`）：CI 第 94 次运行红在第 77 次又拿到给过的号（botworker 的 battled 同样撞上），改成
   "给过的号记着、内核再发回来就不要"，并用假的"内核"把这件事变成本机每次都能复现的测试；变异两条本机全红。
   **gated / apid 的 `GET /v1/health`**（`89c8ef5`）：不查凭据的探活 —— 活着、库连得上、起了多久，库两秒内不答回 503；变异五条全红；
   CI 第 93 次运行全绿。**matchd / battled 的 `GET /v1/health`**（和这一段同一批提交）：四个有 HTTP 口的宿主探活形状一样了，
   收场中照样 200、`draining` 给编排器看；变异六条全红。**matchd 的 `GET /v1/status`**（`b5ceb2b`）：编排器和手能看见
   这个 matchd 开着的局、等撮合结果的人数、是不是在收场、说的协议版本、起了多久；凭据和 `/v1/shutdown` 同一条（没带 401）。
   `TestMatchdStatusTellsWhatItIsDoing` 先红（404）后绿（第一次绿在正文、红在清理 —— 只有 bot 的那局要跑满 20,000 tick，
   roomd.exe 还在跑 TempDir 删不掉，改成 `-shutdown-grace 2s` 并等 matchd 退出），变异 `target/hv/mut-status.py` 四条全红。CI 第 91 次
   运行红在 battled 一条测试拿到重复的端口（和这一刀无关，见 §3；拿法已改两次，见 §5「测试拿空端口的拿法」）、**gRPC 的 `ListRooms` 带 `load`**（`75b34ea`）：按负载挑的最后一块 —— `ListRoomsResponse` 多一个
   `optional int32 load`，protoc 重新生成，matchd 的 gRPC 那条路不再被当成"没报"；battled / matchd 各先红后绿，变异
   `target/hv/mut-grpc-load.py` 两条全红。CI 第 90 次运行全绿）、`41aba3b`（**几个局同时开在一个 battled 上**的端到端测试：gated +
   替身 apid + 真 battled + `matchd -battle`，8 个人凑成 4 局各自结算、收完 `/v1/rooms` 空了；变异三条全红；CI 第 89 次运行全绿）、
   `6fb263f`（**几个局同时开、同时收**：8 个 roomcli 几乎同时排队凑成 4 局；第一次跑 48 秒才明白两个按 golden 脚本打的真人不会自己
   结束一局（跑满 20,000 tick），多了 `newChainTicks` 把上限调到 1,200；变异三条全红；CI 第 88 次运行全绿）和 `30f3f07`（**战绩接口
   `GET /v1/matches`**：带会话回他最近的局，中止的那一局也在；变异六条全红；CI 第 87 次运行全绿）。
   再前面是 `61b0a82`（交接，第 86 次）、`012b7d6` + `db7175b`（**battled 的 `load` 改看整机**：只看自己进程会把一台忙着的机器报成 0‰，
   Windows 走 `GetSystemTimes`、Linux 读 `/proc/stat`；**排队带上协议版本**：`POST /v1/queue?sim=V` 不对当场 426，闸表 43 → 44 条；
   CI 第 85 次运行全绿）、`e1042ba`（**按负载挑看机器忙不忙**：`runtime/metrics` 的 `/cpu/classes/*` 在 Windows 上一直是 0（§6 第 33 条），
   改成问操作系统要；第 84 次）、`48c1abb`（**matchd 向 gated / apid 的请求带超时**：都走 `gateDo`（5 秒）；第 83 次）、
   `2b2ab32`（**matchd 优雅收场**：开着的 roomd 子进程打完才退，最多等 `-shutdown-grace`；第 82 次）和 `b4acf41`（**结算卡住时收场不挂**；
   第 81 次）。CI 第 80–90 次运行全绿、第 92 / 93 / 95 / 97 / 98 / 99 / 100 / 101 / 102 / 103 / 105 / 107 / 108 / 109 / 110 / 111 / 112 / 113 / 114 次全绿，第 91 / 94 次红在测试拿空端口的撞号、第 96 次红在 battled 探活测试的赛跑、第 104 / 106 次红在按负载挑的两条端到端写死了"开在哪个 battle 上"、第 115 次红在 `cargo fmt --all --check`（上一刀三个文件没过 rustfmt，`f9ee4bb` 补上）、第 116 次红在 Apple 列没排到机器
（作业 0 步、排队 15 分钟后被取消，其余 6 个绿、矩阵跳过；没重跑，下一次推送的运行再排）、第 117 次（`f570b84`）
全绿（Apple 列排到了机器、矩阵 12 格跑了）、第 118 次（`56ac439`）全绿、第 119 次（`f55fe68`）红两处（Windows 列：
放录像那条测试期望的哈希没补零，`e174cbc` 改；闸表：`TestMatchdRunsSeveralRoomsAtOnce` 的一个房间端口被占，§6 第 34 条，
和代码无关；没重跑）、第 120 次（`26ea6c5`）全绿、第 121 次（`a954526`）全绿、第 122 次（`35b7174`）全绿、第 123 次（`5fbbe53`）全绿、第 124 次（`982c71a`）全绿、第 125 次（`653c0a2`）红在 Windows 列的 C# 桥冒烟
（CS0246，`08dc32c` 修：`BotDecision` 挪进 SimNative.cs；其余六列绿）、第 126 次（`f4eb906`）/ 第 127 次（`ba0b4b0`）全绿、第 128 次（`ec0efab`）/ 第 129 次（`c0529ea`）红在 macOS 那一格
（排队 15 分钟没排到 runner、被平台取消，矩阵 skipped；其余六列绿；没重跑）、第 130 次（`fa61c33`）/ 第 131 次（`3ad91db`）全绿
（macOS 那一格排了 10 / 5 分钟才排到）、第 132 次（`10df812`）/ 第 135 次（`8b32cb3`）红在 macOS 那一格（同 128 / 129，排队到点被取消；
没重跑）、第 133 次（`8da8082`）/ 第 134 次（`7632901`）全绿（见 §3）、第 136 次（`f9d6900`）红在 macOS 那一格（同上，没重跑）、
   第 137 次（`f320100`）/ 第 138 次（`2bf00f0`）/ 第 139 次（`3722956`）全绿、第 140 次（`76f78b0`）/ 第 141 次（`4002f3a`）红在 macOS 那一格
   （同上，没重跑）、第 142 次（`59ab42e`）全绿、第 143 次（`88a6d5f`）红在 macOS 那一格（同上）、第 144 次（`9cf0f5d`）/ 第 145 次
   （`377dc61`）全绿、第 146 次（`3ca1e5f`）全绿、第 147 次（`d03e6aa`）/ 第 148 次（`e482145`）/ 第 149 次（`292131b`）/ 第 150 次（`787c90a`）/
   第 151 次（`b8f3837`）/ 第 152 次（`17c8b3c`）全绿（见 §3）。2026-12-21，见 §5）。
   第 153 次红在 macOS 排队取消（第 24 条，没重跑），第 154–160 次全绿（见 §5 开头）；第 161 次（`9dbb135`）
   红在 macOS 排队取消（第 24 条，其余 6 格全绿，没重跑）；第 46 条闸的那一次（第 162 次）等结果。
   再前面是（**走队列的 bot 的两条端到端 + 拉不起 bot 的 botworker 要让开
   + 收场时局里的人重连回来**：`TestTicketedBotsFromTheQueuePlayAMatch`（`fffb549`，battled 带 `-ticket-key`，测试自己签两张票、看房间里坐下来的
   是票上的账号；变异 `target/hv/mut-ticket-queue.py` 三条全红）；`TestAnotherWorkerTakesOverTheTasksTheFirstOneCouldNotStart`（`ae1f410`）——
   **它第一次跑就抓到一个真的毛病**：拉不起 bot 的 worker 每隔 claim-after 把同一条任务再认领一次（认领会清零"闲置了多久"），别的 worker 一直
   拿不到（本机 86 秒才换手、第一次跑 90 秒都没换到）；现在它让开一个 claim-after 再回去读（修完 8.5 秒，变异 `target/hv/mut-handoff.py` 两条全红）；
   `TestAResumedClientIsLetBackInWhileBattledIsDraining`（`7778d44`，roomcli `-rejoin-at`，WSL 里跑，变异 `target/hv/mut-resume.py` 两条全红）。
   CI 第 77 / 78 / 79 次运行全绿（第 77 次是五个用 Redis 的包第一次跑在真的 `redis:7-alpine` 上），见 §3；CI 的 `-race` 那一步从第 80 次运行起
   带上 `hosts/botworker`。2026-12-21，见 §5）。
   它前面是 `72e74b1`（**要 Redis 的测试在 CI 里用一台真的 Redis**：`hosts/internal/testredis` + `REDIS_TEST_URL`，每个包按测试程序的名字
   分一个 DB、进出都 `FLUSHDB`，连不上是红；GitHub / GitLab 的闸表作业带 redis 容器；第 77 次运行全绿）和 `dd7eb15`（**battle 分流的四条变异**
   各红一次；"没开着的房间随手塞进开着的"那条是绿的 —— 房间自己会核对 Hello 的房间号，battle 这一层那道闸是双保险，从外面看不见）。
   再前面是 `f8fbfa3` / `34d0498`（**battled 的 SIGTERM / 第二个 SIGTERM 在真进程上各发一次
   + 第 74 次运行 `-race` 抓到的竞争修掉**：`TestSIGTERMDrainsBeforeItExits` / `TestASecondSIGTERMExitsAtOnce`（`hosts/battled/main_test.go`；
   信号真发给子进程，Windows 上跳过；席位用 roomcli 坐、不要 bot，所以本机 WSL 里也跑得了 —— WSL 的 Go 在 `~/sdk/go`），变异
   `target/hv/mut-signal.py` 两条全红；第 74 次运行（`d831add`）红在 `TestBattleAbortCountsOnce` 自己的 DATA RACE —— 客户端 goroutine
   没等就返回、它的 sim 实例被 `t.Cleanup` 关掉时还在被读，`f2eeca8` 等它退出再返回，第 75 次运行全绿（闸表 8 分 46 秒，
   econ-pairs 14 条全红）。本刀（`34d0498`）的 CI 结果记在下一段交接里；2026-12-21，见 §5）。
   它前面是 `d831add` / `b581c10`（**配对补 E8 + `TestBattleAbortCountsOnce`**：有 bot 的局也计分 → `TestSettleRates` 红在"a win against
   a bot moved MMR"，第 75 次运行里它是第 14 条红；`Abort` 叫停两次只算一次的闸门原来在 battled 的控制测试里看不见 —— 拆掉照样绿 ——
   用卡住的时钟按住窗口补了 worms 那条，见 §5）；再前面是 `1fbad85`（**econ-pairs 的清库换成 `scripts/pgreset.go`**（`go run`，
   不依赖 `psql`；GitLab 的 `roomd:gates` 也接上了这一步），第 73 次运行全绿）；再前面是 `43ad565`（**battled 收场时 gRPC 硬停的死锁 +
   结算进库的链路换成 battled 也有一份**：第 71 次运行红在 `TestGRPCStopGivesUpOnAnRPCThatNeverAnswers` —— 硬停兜底里的 `gs.Stop()` 和
   `GracefulStop` 要同一把锁，后者握着锁等处理函数回来，`Stop()` 就永远卡在拿锁上；现在硬停自己掐断记下来的每一条连接
   （`trackedListener`），不调 `Stop()`，确定性的红测试 `TestGRPCStopGivesUpAfterTheClientHungUp` 先红后绿，变异 4 条全红；
   `TestBattledSettlementReachesTheDatabase` 是 gated + apid + battled + matchd + roomcli 打完一局、battled 把事实报给 apid
   进 PostgreSQL 的那条，三处变异各红一次；第 72 次运行全绿，闸表作业 9 分 19 秒，econ-pairs 那一步第一次真跑（14 秒，13 条全红）；
   2026-12-21，见 §5）。
   它前面是 `dda5474`（**§20.10 的配对验证 `scripts/econ-pairs.sh`**：把条件 UPDATE /
   幂等闸门 / 写流水 / 结算闸门……一处一处拆掉，配对的测试必须变红，本机 13 条全红；闸表作业在 `-race` 之后多一步，本机
   `scripts/pg-local.sh pairs`，2026-12-21，见 §5；第 71 次运行红在它前面那一步（`-race`），见 §3）。
   再前面是 `0d0a616`（**CI 的 Windows 列跑 C# 联机测试 + 闸表作业跑 `-race`** 的交接，和 `dd90923` 同一次推送：`ci.yml` 的
   `native x86_64-pc-windows-msvc` 在桥的冒烟之后多一步 `go test ./hosts/matchd -run 'TestCSharp|TestTwoCSharp|TestUnityShell'`，
   `WORMS_REQUIRE_CSC=1`，2026-12-21；第 68 次运行全绿，Windows 列里那五条都跑了，见 §3；第 69 次运行全绿，闸表作业 8 分 54 秒，`-race` 那一步 worms 9.2 / battled 20.3 / taskqueue 18.6 秒，见 §3）。
   再前面是 `6e6f25f`（**`BeginAsync`** 的交接，和 `55c2065` 同一次推送；第 67 次运行全绿，闸表作业 7 分 26 秒，见 §3）；再前面是 `358dc22`
   （**Unity 场景里的壳**：一局联机的流程抽成纯 C# 的 `OnlineSession`，加三个 MonoBehaviour（`BoomSquadRunner` / `TerrainPainter` / `WormDrawer`）
   和地形改动事件 `CarvedThisFrame` / `TerrainDirty`；本机没有 Unity，三个 MonoBehaviour 只拿手写的 UnityEngine 替身编过一遍，没在编辑器里
   跑过，2026-12-21，见 §5；第 66 次运行全绿，闸表作业 7 分 52 秒）；再前面是 `631e3be`（**两个 C# 客户端对打**：没有 bot，两边都打 golden 剧本，终局必须是 golden 哈希，顺带补上了服务端"`Bye` 之后再收半秒
   自报"的洞 `core.settleReports`；第 64 次运行全绿，闸表作业 7 分 47 秒，见 §3）；再前面是 `44acdc0`（**battled 收场时 gRPC 优雅停**的交接，和 `783480d` 同一次推送，同一天；第 63 次运行全绿，闸表作业 7 分 29 秒，见 §3）；再前面是 `796cf54`（**C# 重连**的交接，和 `1d9b1dc` 同一次推送，同一天；第 62 次运行红在 `hosts/battled` 一条 gRPC 收场的竞态上，见 §3，和那一刀的改动无关，下一刀修了）；再前面是 `03f91a1`（**Unity 主循环接法**的交接，和 `b8d9eec` 同一次推送，同一天；第 61 次运行全绿，闸表作业 7 分 31 秒，见 §3）；再前面是 `3af7545`（**服务端数少报的哈希 + 闸表第 43 条 `silent-client`**的交接，和 `40406d0` 同一次推送，同一天；第 60 次运行全绿，闸表作业 7 分 44 秒，见 §3）；再前面是 `e961001`（**Unity 客户端联机（第一版）**的交接，和 `3d8abb5` 同一次推送，同一天；第 59 次运行全绿，闸表作业 7 分 37 秒，见 §3）；再前面是 `a5d985b`（**battle 按负载挑**的交接，和 `b2079d6` 同一次推送，同一天；第 58 次运行全绿，闸表作业 7 分 12 秒，见 §3）；再前面是 `f201dae`
   （**battled 优雅收场**的交接，和 `eaa0e02` 同一次推送，同一天；第 57 次运行全绿，闸表作业 7 分 24 秒，见 §3）；再前面是 `ac5e3d3`
   （**几个 battle 进程**：`matchd -battle` 地址表的交接，和 `3bfbf65` 同一次推送，同一天；第 56 次运行全绿，闸表作业 7 分 06 秒，见 §3）；再前面是 `dc05711`
   （**`StartBattle` 换成 gRPC** + **重连顶掉还没收掉的旧连接**的交接，和 `747360e` 同一次推送，同一天；第 55 次运行
   全绿，闸表作业 7 分 46 秒，见 §3）；再前面是 `762a80e`（**撮合队列放进 Redis** 的交接，和 `bc6e9a3` 同一次推送，2026-12-20；第 54 次运行
   红了一条 —— `match-grace`，重连的 Hello 比旧连接的 EOF 先到，修在 `747360e`，见 §3 / §5）；它前面是 `52f32aa`（**bot 走 Redis Stream** 的交接，和 `14d8a10` 同一次推送，同一天；第 53 次运行
   全绿，闸表作业 6 分 52 秒，见 §3）；再前面是 `37f513c`（**多房间的 battle** 的交接，和 `887d15b` 同一次推送，
   同一天；第 52 次运行全绿，闸表作业 6 分 06 秒，见 §3）；再前面是 `8ba3f21`（**本机跑 PG 测试**的交接，和 `c271997` 同一次推送，2026-12-18；第 51 次运行
   全绿，闸表作业 6 分 04 秒，见 §3）；再前面是 `2702a85`（**对账定时跑**的交接，和 `4876434` 同一次推送，
   同一天；第 50 次运行红了一条 —— 定时跑那条端到端的接线里 apid 没带 `-record-dir`，修在 `c271997`，
   第 51 次运行绿了，见 §3）；再前面是 `364046a`（记 CI 第 47、48 次运行和
   用户定 `-reconcile-abort` 默认关的交接，只改文档，同一天，第 49 次运行全绿，闸表作业
   6 分 04 秒，见 §3）；再前面是 `8de4418`（**没录像的对局标 aborted**
   的交接，和修 SQL 引号的 `2241a9a`、`859edf1` 同一次推送，同一天，第 48 次运行全绿，闸表作业
   5 分 56 秒，见 §3）；再前面
   一刀是 `41c7a92`（**对账也找没结算的对局**的
   交接，和 `aa13daa` 同一次推送，同一天；第 47 次运行红在 `TestRunningBattles` —— SQL 少了
   引号，修在 `2241a9a`，见 §3）；再前面是 `2427b50`
   （**默认网格上量绳索 + 应着**的交接，只改文档，第 46 次运行第 1 次尝试 Apple 作业被 runner 取消，
   经用户同意重跑后 7 个作业全绿，见 §3）；再前面是 `12ee2b9`（**结算重试的测试**的交接，和
   `b9fa314` 同一次推送，2026-12-18，第 45 次
   运行全绿，闸表作业 5 分 40 秒，见 §3）；再前面是 `2f0c93e`（**apid 的 HTTP 测试**的交接，和
   `98087db` 同一次推送，第 44 次运行
   全绿，闸表作业 5 分 22 秒），再前面是 `e3818f2`（**结算链路的端到端测试**的交接，和
   `c29cc2f` 同一次推送，第 43 次运行全绿，闸表作业 5 分 27 秒），再前面是 `17ff571`（**库的
   默认值 `BotConfig::reply` 也改成开**的交接，和 `85225f8` 同一次推送，第 42 次运行全绿，
   闸表作业 5 分 06 秒），再前面是
   `f068cdc`（**托管 bot 的前奏也
   默认开**的交接，和 `ab7d766` 同一次推送，第 41 次运行全绿，闸表作业 5 分 16 秒，Apple
   那一列排了 10 分钟队），再前面是 `fbdb2a4`（**托管 bot 默认开着应着**的
   交接，和 `3d27ed0` 同一次推送，第 40 次运行全绿，闸表作业 5 分 10 秒），再前面是
   `42bd982`（**站着不动、没有炮值得开时也结束回合**的交接，第 39 次运行全绿，闸表作业
   5 分 03 秒），再前面是 `a140963`（**默认网格上量荡
   和桥位**的交接，第 38 次运行全绿，闸表作业 5 分 05 秒），再前面是 `e8ff4b5`（**变异验证
   剩下的做完了**，和 `9100b10` 桥位的合计只数问过桥的决策、`474ea7f` 同一次推送，第 37 次运行全绿，
   闸表作业 5 分 07 秒），再前面是 `b2b5067`（**新闸的变异验证**，和只记 CI 第 35 次结果的交接
   `d9f7552` 同一次推送，第 36 次运行全绿，闸表作业 5 分 11 秒），再前面是 `5080626`
   （**钟摆地形、按住方向键的四张加回来**，和 clippy 小修 `6ff6b65` 同一次推送，第 35 次运行全绿，
   闸表作业 5 分 21 秒，Apple 那一列排了 26 分钟队）、`84e3874`（**数一数只有荡才过得去的位置**，
   第 34 次运行全绿，闸表作业 5 分 17 秒）；远端再往前是 `41c7a92`（见上）。
   golden 从 `55ca2ad` 起是 `0xfafc2545691994d2`（`M0_TICKS` 900 → 1000，见 §4）；`55ca2ad`
   （golden 剧本里加一次钢梁）是第 31 次运行全绿（闸表 5 分 07 秒）；再往前 `e15ab2a`
   （钢梁碰到水铺不下）是第 30 次运行全绿（闸表 4 分 49 秒），它上面还是 `0xa063c1d6cb693739`；
   `6e0f8e5`（壳看得见剩余钢梁根数）是第 29 次运行
   全绿（闸表 4 分 47 秒）、`1d63453`（钢梁每队限量）是第 28 次运行第 2 次尝试全绿（第 1 次尝试
   Apple 作业被 runner 取消，§6 第 24 条）、`bf928cc`（钢梁）是第 27 次运行全绿（闸表 4 分 42 秒）；
   `7ff5461`（绳索第二版）全绿时 golden 是 `0xd0c2a225e4a2e119`（第 23 次运行）；`c1277e1` 红过
   一条 —— 闸表写死了席位号，不是代码的问题，已在 `5d05717` 修掉（§3、§6 第 19 条）。
2. 同机换模型直接打开此目录。跨机交接使用 `target/boom-squad-handoff-2026-12-14.zip`。
   其中的 Git bundle 保存本地 `main` 的提交，补丁保存工作区改动，包括两个新增文件
   `crates/sim-dev/src/replay_view.rs` 和 `worms/record_test.go`。恢复命令见压缩包内
   `RESTORE.txt`。推送规则见 §7。
3. 先用 `cargo run -p sim-dev` 跑热座。要在本机跑联机和撮合，用
   `./scripts/dev-match.sh`，再打开 `cargo run -p sim-dev -- --match http://127.0.0.1:7950 --name alice`。
   开发脚本支持 `RULES`、`RECORD_DIR`、`BOT_PRELUDES=0`、`BOT_REPLY=0`、`BOT_ROPE=1`、`BOT_NOISE=N`，分别用来
   加载自定义内容、保存录像、关掉托管 bot 的开火前移动（默认开，2026-12-18 起）、关掉它动之前
   先算对手的回击（默认开，同一天）、让它开火前也试一次甩绳、让它的手抖 N 步（难度旋钮，默认 0）。已归档的录像用
   `sim-dev --replay 文件.wrpl` 查看。
4. 本地验收入口见 §3，完成和待做事项见 §5、§8。重新构建 WASM 和联机客户端后再跑
   完整闸表。要 PostgreSQL 的测试用 `scripts/pg-local.sh` 在本机跑（2026-12-18 起，见 §3）。远端最近一次全绿到
   `75b34ea`（第 90 次运行；`41aba3b` 是第 89 次；`6fb263f` 是第 88 次；`30f3f07` 是第 87 次；`61b0a82` 是第 86 次；`db7175b` 是第 85 次；`6782e89` 是第 84 次；`48c1abb` 是第 83 次；`2b2ab32` 是第 82 次；`b4acf41` 是第 81 次；`5b32b81` 是第 80 次；`ae1f410` 是第 79 次运行；`fffb549` 是第 78 次运行；`72e74b1` 是第 77 次运行；`f8fbfa3` 是第 76 次运行；`f2eeca8` 是第 75 次运行；
   `1fbad85` 是第 73 次运行；`43ad565` 是第 72 次运行；`0d0a616` 是第 70 次运行；
   第 74 次运行 `d831add` 红在 `worms` 一条新测试自己的 DATA RACE 上（`-race` 那一步，测试写法的毛病），下一刀修了、见 §3；
   `cea575a` 是第 69 次运行；`58ea016` 是第 68 次运行；`6e6f25f` 是第 67 次运行；`358dc22` 是第 66 次运行；`77d1f4c` 是第 64 次运行；`44acdc0` 是第 63 次运行；第 62 次运行 `796cf54` 红在 `hosts/battled` 一条 gRPC 收场的竞态上，和那次推送的改动无关，下一刀修了、见 §3；第 71 次运行 `dda5474` 红在 `hosts/battled` 一条 gRPC 硬停的死锁上（`-race` 那一步，偶发），和那次推送的改动无关，下一刀修了、见 §3；`03f91a1` 是第 61 次运行；`3af7545` 是第 60 次运行，43 条闸表第一次上 Ubuntu；`e961001` 是第 59 次运行；`a5d985b` 是第 58 次运行；`f201dae` 是第 57 次运行；`ac5e3d3` 是第 56 次运行；`dc05711` 是第 55 次运行；中间 `762a80e` 的第 54 次运行红在 `match-grace` 一条、第 55 次绿了，见 §3；`52f32aa` 是第 53 次运行；`37f513c` 是第 52 次运行；再上一刀 `8ba3f21` 是第 51 次运行；中间 `2702a85` 第 50 次运行红过一条测试的接线、`41c7a92` 的
   第 47 次运行红过一条 SQL 少引号，
   都已修，见 §3；更早
   `c1277e1` 那一轮闸表红过第 29 条，是闸表自己的
   时序问题，已修，见 §3）。

## 1. 项目一句话

**爆爆小队 Boom Squad**：Worms 类回合制炮击游戏，**PC / Steam 单平台**。确定性锁步联机：
服务端和客户端各跑同一份 sim，只传输入，不传状态。

两条总纲（违反它们的改动不该被合进来）：

1. **模拟是纯函数。只传输入，不传状态。确定性由编译器和 CI 保证，不靠纪律。**
2. **核心玩法路径上，可审查性优先于开发速度。** 传输层、数据库这些地方用成熟工具。

衍生的工作原则（仓库里到处是它们的痕迹）：**要机制，不要纪律**；**一个永远通过的测试和
没有测试是一回事**（所以有"必须红"的闸和变异验证）；**没量过的数不写进判据**。

## 2. 代码地图

| 目录 | 是什么 | 语言 |
|---|---|---|
| `crates/sim` | **全部游戏规则**。`no_std`、Q16.16 定点、零浮点。`State` 是一块 `Pod` 内存（531,504 B）。内容（武器表 + 规则表）在 `content.rs` / `rules.rs` | Rust |
| `crates/sim-ffi` | sim 的 C ABI（编成 wasm 给 Go 服务端用），导出 63 个 | Rust |
| `crates/sim-dev` | 开发窗口（minifb）：热座（可用 `--rules`、`--islands`）、`--connect`、`--match`、`--replay`，画的是几何图形 | Rust |
| `crates/sim-check` | 确定性矩阵的一格 | Rust |
| `crates/roomnet` | 锁步客户端协议 + `room-check`（原生客户端）+ 排队 / 登录（std-only HTTP） | Rust |
| `crates/bot`、`crates/bot-seat` | rollout 搜索 bot；`bot-match`（无头平衡量具）在 `bot` 里；`bot-seat` 是坐在一个席位上的 bot 进程 | Rust |
| `crates/loc` | 用户可见文字（en / zh） | Rust |
| `crates/gen-tables` | 生成 `sim/src/trig_table.rs`（跑一次，输出签进仓库；不是 build.rs） | Rust |
| `core/` | 房间宿主（无游戏逻辑）：连接、票据验证、放弃判定 | Go |
| `worms/` | 本游戏的房间逻辑（锁步、录像） | Go |
| `hosts/roomd` | 一局一个房间进程（wazero 跑 wasm sim）+ 本机拉起 bot + 结算上报 | Go |
| `hosts/battled` | 一个进程开多个房间的 battle 服务：游戏端口按房间号分流，控制端口收 matchd 的"开一局"（HTTP；`-grpc` 时同一套也走 gRPC，`grpc.go`） | Go |
| `hosts/botworker` | bot 走队列时的消费者：从 Redis Stream 拿任务、本机拉起 `bot-seat`、起来后认领 | Go |
| `hosts/internal/roomutil` | roomd / battled 共用：结算上报、拉起 bot（本机 / 进队列）、种子、日志 | Go |
| `hosts/internal/taskqueue` | 任务队列：`Redis`（Stream + consumer group）和进程内的 `Memory` | Go |
| `hosts/internal/battlepb` | gRPC `Battle` 服务的生成代码（`scripts/gen-proto.sh` 从 `proto/battle/v1/battle.proto` 生成，签在仓库里） | Go |
| `proto/` | 服务间接口的 proto 定义（现在只有 `battle/v1`） | protobuf |
| `hosts/roomcli` | 无头客户端 + 全部证伪开关 | Go |
| `hosts/gated` | 身份：签 Ed25519 票据；`-dev` 或 `-db`（账号模式）；平台 `dev` / `steam` | Go |
| `hosts/matchd` | 撮合：排队、凑局、填 bot、开房间、记 battle_record | Go |
| `hosts/apid` | 经济服务：钱包、购买、装饰物、结算、等级分 | Go |
| `svc/pgschema` | **全部** PG 表的唯一迁移序列（`schema/00N_*.sql`，嵌进二进制） | Go + SQL |
| `svc/econ` | 经济库（只有 PG 实现） | Go |
| `content/` | 内容文件（装饰物 id 表，**只许追加**；规则文件示例 `rules-example.txt`） | 文本 |
| `unity/Assets/BoomSquad/` | 本地对局的 C# 模拟桥，读取渲染投影和地形；联机那一族（`Wire` / `GateClient` / `RoomClient` / `OnlineSession`）和场景里的壳（`BoomSquadRunner` / `TerrainPainter` / `WormDrawer`） | C# |
| `scripts/` | `roomd-gates.sh`（41 条联机闸）、`dev-match.sh`、`matrix.sh`、`append-only.sh`、`gen-proto.sh` | bash |
| `.github/workflows/ci.yml` | 现在用的 CI（跑什么见 §3），Linux 原生列跑 `bot-match` 基线 | YAML |
| `.gitlab-ci.yml` | 老的公司 GitLab CI，保留但不再主推 | YAML |

依赖方向：`core/ ← worms/ ← hosts/`，`core` 不许 import 游戏逻辑（CI 检查）。
数据流：`match → battle → api`，battle 从不回头问 match（OVERVIEW §2）。
正式客户端先做了 C# 模拟桥。Unity 场景、纹理上传、美术和音频待开发（§5）。

## 3. 怎么验证一次改动（按改动类型）

**每条都要看退出码和原始输出。** 如果你的工具会把命令输出压成一行摘要（这台机器上的
Claude Code 会，见 §6 第 1 条），验证类命令要绕过它（`rtk proxy <cmd>`），不能看摘要。

```bash
# Rust
cargo fmt --all -- --check
cargo clippy --all-targets --workspace -- -D warnings ; echo $?
cargo test --workspace                       # 2026-12-16：249 过、2 忽略（钢梁碰水那一刀之后）

# Go（先要有下面编出来的 wasm，否则 worms 里用得到它的测试会静默跳过；
#     WORMS_REQUIRE_WASM=1 把那种跳过变成失败）
go vet ./... && WORMS_REQUIRE_WASM=1 go test ./...
# 2026-12-14 本机：5 个包通过、9 个包没有测试、0 个跳过 —— 要 PostgreSQL 的测试在没有
# PG_TEST_URL 时会跳过；PG_REQUIRED=1 把这种跳过也变成失败
# 要 PostgreSQL 的那些（账号存储、经济、结算链路、对账）2026-12-18 起本机也跑（§5「本机跑 PG 测试」）：
scripts/pg-local.sh                 # 便携版的 PG 17（target/pg/），先清库再 go test ./...，跑完关掉（约 1.5 分钟）
scripts/pg-local.sh ./svc/econ/     # 只跑这些包；up / down / psql / gates 见文件头

# 动了 sim 的任何东西：确定性三件套（必须先重编两个 wasm）
cargo build --release -p sim-ffi --target wasm32-unknown-unknown     # wazero-ffi / roomd 用
cargo build --release -p sim-check --target wasm32-wasip1           # wazero-check 用的是这一个
cargo build --release -p sim-check   # wazero-check 拿来比的原生那份是 release 二进制（§6 第 18 条）
cargo run -p sim-check            # 原生
go run ./hosts/wazero-check       # wasm vs 原生
go run ./hosts/wazero-ffi -v      # 经 FFI；看 "golden m0" 那一行
go run ./hosts/roomd -sizes       # Go 侧协议镜像 vs sim 尺寸

# 动了联机 / 服务 / bot-seat 的任何东西：闸表（本机约 4–5 分钟，机器空着跑）
cargo build --release -p roomnet -p bot-seat   # 闸表不自己编这两个
bash scripts/roomd-gates.sh                    # 最后一行必须是 "45 gates passed"

# bot 的固定角度基线和手动平衡对照
cargo run --release -p bot --bin bot-match -- --seeds 8 -v          # 对固定角度的基线
cargo run --release -p bot --bin bot-match -- --foe-position-weight 0 \
    --position-weight 2 --islands --seeds 128                        # 每格 256 局，几分钟
cargo run --release -p bot --bin bot-match -- --reply --foe-reply off --seeds 128
                                                                    # 只量对手的应着，同上
cargo run --release -p bot --bin bot-match -- --fine --reply --foe-reply off --seeds 256
                                                                    # 同上，换成默认配置的网格（慢十倍）
cargo run --release -p bot --bin bot-match -- --reply --foe-position-weight 0 \
    --position-weight 2 --seeds 128 --islands                       # 位置价值和应着一起开，几分钟
```

**CI 实际跑什么**（`.github/workflows/ci.yml`）：fmt + clippy；linux / windows / macos-arm64
三平台的测试（debug 和 release 各一遍）；wasm 两列（wasip1、FFI）；闸表 + Go 测试 +
**PostgreSQL 上的账号测试**；12 格确定性矩阵。

- GitHub Actions 的 x86_64 Linux 原生列和 GitLab 的 `native:linux` 都配置了
  `bot-match --seeds 8 -v`。GitHub 那一步 2026-12-14 在远端 runner 上跑过（`0352cdc`）：
  16 胜 0 负，伤害 6400 对 457，16 局回放零分叉。
- **2026-12-14，`0352cdc` 在 GitHub Actions 上全绿**（7 个作业）：fmt + clippy；Linux / Windows /
  Apple Silicon 三个原生列的 debug 和 release 测试；12 格矩阵全部是 `0x2ac4c55ea3739a9a`
  （10,000 tick 那一跑四列都是 `0xf7d456ca98d866e5`）；wasm 两列（`wazero-check` 三格 MATCH，
  `wazero-ffi` 的 `events fired=5 terminated=4 rope=1`）；闸表 41 条在 Linux runner 上全过，
  账号存储走 PostgreSQL；Windows 列的 C# 桥重新编译后哈希也是 `0x2ac4c55ea3739a9a`。
  查法见 §6 第 8 条。上一次推送（`a839671`，2026-11-30）的 Apple Silicon 那一列在 902 秒后
  被取消、矩阵被跳过，原因没有查到（日志已过期）；这一次同一列 45 秒跑完。
- **2026-12-14，`55e5ba9`（bot 学会用绳索，默认关；没有碰 `sim`）在 GitHub Actions 上全绿**
  （7 个作业，第 15 次运行）：fmt + clippy + append-only 内容；Linux / Windows / Apple Silicon
  三个原生列；wasm 两列；闸表 41 条在 Linux runner 上全过（第 39 条两席最大决策耗时
  50 / 45 ms、思考后最多落后 23 / 17 tick；第 41 条 78 / 69 ms、35 / 29 tick）；12 格矩阵。
- **2026-12-14，`c1277e1`（只有文档）在 GitHub Actions 上红了 1 条**（第 16 次运行）：7 个作业里
  闸表那一个失败，`match-takeover FAIL  the bot that took over seat 1 did not enable preludes`
  （40 过 1 败），其余 6 个作业成功。**不是代码的问题，也不是 preludes 没开**：这一条闸写死了
  "走掉的 32 号坐 1 号席位"，而两个客户端是同时排队的，谁排到前面不一定 —— 32 排到前面时它
  坐 0 号席位，接手的 bot 每行输出带的是 `bot 0`，闸却只找 `bot 1`（那一局 bot 照常打完，
  所以整条闸只用了 7 秒）。本机把这一条单独循环 49 局，2 局是这种顺序，其中一局逐字复现了
  CI 的那一行。修正是 `5d05717`（以房间日志里 `seat N abandoned` 的那一行为准，失败时打印
  整个对局日志）；修正之后本机整表 41 条全过。
- **2026-12-15，`954a69a`（闸表第 29 条的修正 + 交接文档）在 GitHub Actions 上全绿**
  （7 个作业，第 17 次运行）：fmt + clippy + append-only 内容；Linux / Windows / Apple Silicon
  三个原生列；wasm 两列；闸表 41 条在 Linux runner 上全过（第 29 条这一轮席位顺序是常规的
  31 在前，所以远端没有碰到反过来的那一局 —— 修正验的是"不再依赖顺序"，反过来的那一局
  只在本机验过；第 39 条两席最大决策耗时 64 / 64 ms、思考后最多落后 29 / 29 tick；第 41 条
  110 / 97 ms、47 / 47 tick —— 比第 15 轮慢，仍在 60 tick 的提前量之内）；12 格矩阵。
- **2026-12-15，`74d1242`（闸表第 42 条 `bot-rope` + `-bot-rope` 开关 + bot"甩了绳就不开火"
  + 变异验证 + 交接文档）在 GitHub Actions 上全绿**（7 个作业，第 18 次运行）：fmt + clippy +
  append-only 内容；Linux / Windows / Apple Silicon 三个原生列；wasm 两列；闸表 **42 条**在
  Linux runner 上全过（作业 4 分 46 秒；第 42 条两席最大决策耗时 93 / 91 ms、思考后最多落后
  41 / 41 tick，2,220 tick，席位 0 甩了 2 次绳、席位 1 0 次，终局哈希 `0x0e9eea86a185779b` ——
  和本机的 2,040 tick / `0xddf82fbfdc31f8a6` 不是同一局，这是正常的：bot 在确定性边界之外，
  runner 上一次决策 93 ms 落在的 tick 和本机 46 ms 的不一样；第 39 条 85 / 86 ms、41 / 41 tick；
  第 41 条 140 / 129 ms、思考后落后 65 / 59 tick —— 比 60 tick 的提前量还多，靠的是想完之后
  再 poll 一次、按服务端最新的许诺重新盖戳；这一局 `rejects=0`，但 runner 慢到这个地步时
  最接近 §6 第 20 条那种偶发的 `BadStamp`）；12 格矩阵。
- **2026-12-15，`fa23dd4`（`bot-match --walled` 数"被墙封死"的位置 + 交接文档）在 GitHub Actions
  上全绿**（7 个作业，第 20 次运行；中间 `1505f76` 只改文档，是第 19 次，没有读它的结果）：
  fmt + clippy + append-only 内容；Linux / Windows / Apple Silicon 三个原生列；wasm 两列；闸表
  **42 条**在 Linux runner 上全过（作业 4 分 49 秒；第 42 条两席最大决策耗时 88 / 81 ms、思考后
  最多落后 41 / 35 tick，2,190 tick，席位 0 甩了 2 次绳、席位 1 0 次，终局哈希
  `0xc2b0fa03f2262d59`；第 39 条 79 / 77 ms；第 41 条 132 / 118 ms）；12 格矩阵。这一刀不改
  bot 的任何着法，闸表的结果只说明"没有碰坏什么"。
- 2026-12-15 绳索第二版（`7ff5461`）：本机整表 **42 条**全过（4 分 37 秒；
  golden `0xd0c2a225e4a2e119`，`3way` / `mixed` / `ticketed` 都在它上；第 39 条两席最大决策耗时
  40 / 42 ms、思考后最多落后 17 / 17 tick；第 41 条 72 / 60 ms、29 / 23 tick；第 42 条 46 / 41 ms、
  17 / 17 tick，2,040 tick，终局哈希 `0xcdafe82a503e8df5` —— 规则表变了，这个数跟着变）。
  同一天前两遍红过（一遍票据闸、一遍第 39 条），都是上一遍被杀掉的闸表留下的进程占着
  端口，见 §6 第 21 条。推送之后 GitHub Actions 对 `7ff5461` **全绿**（第 23 次运行，7 个作业；
  闸表作业 4 分 53 秒，42 条全过，`3way` 在 `0xd0c2a225e4a2e119`；第 39 条 50 / 49 ms、23 / 23 tick；
  第 41 条 88 / 79 ms、41 / 35 tick；第 42 条 54 / 51 ms、23 / 23 tick，2,082 tick，终局哈希
  `0xa3f79c2f8e1243d2`）；12 格矩阵三个原生列 + wasm 都是 `0xd0c2a225e4a2e119`；Windows 列的
  C# 桥重新编译后跑完 900 tick，`C# sim bridge OK: … hash 0xd0c2a225e4a2e119`。
- **2026-12-16，`18a17bb`（bot 学会荡、松手 + 交接文档）在 GitHub Actions 上全绿**（7 个作业，
  第 25 次运行）：fmt + clippy + append-only 内容；Linux / Windows / Apple Silicon 三个原生列；
  wasm 两列；闸表 **42 条**在 Linux runner 上全过（作业 4 分 43 秒；第 42 条两席最大决策耗时
  75 / 48 ms、思考后最多落后 0 tick（想完那一刻落后 29 / 23 tick），2,106 tick，席位 0 甩了 2 次绳、
  席位 1 0 次，终局哈希 `0x4a1507c4334693ea`；第 39 条 45 / 46 ms、17 / 17 tick；第 41 条
  82 / 69 ms、35 / 29 tick）；闸表日志里 7 处 golden 都是 `0xd0c2a225e4a2e119`（`sim` 没动）。
  矩阵作业和 Windows 列的日志只有几十行摘要，哈希那几行这次没有去读，只看了作业是绿的。
  第 42 条那一局里 bot 选没选荡的牌日志里看不出来（`ropes` 不分牌）。
- **2026-12-16，`0f327bd`（只有文档，记的是上一轮）在 GitHub Actions 上全绿**（7 个作业，
  第 26 次运行）：闸表作业 4 分 40 秒。这一轮没有改代码，闸表日志里的数没有去读。
- 2026-12-16 钢梁（本地提交 `bf928cc`）：本机整表 **42 条**全过（4 分 37 秒；golden
  `0x7f41785cfe055599`，`3way` / `mixed` / `stamp-tick` / `spoof-seat` / `ticketed` / `match-pair` /
  `acct-play` 都在它上；第 39 条两席最大决策耗时 46 / 43 ms、思考后最多落后 17 / 17 tick；
  第 41 条 83 / 76 ms、35 / 35 tick；第 42 条 63 / 46 ms、0 tick，2,076 tick，`ropes c0=2 c1=0`，
  回放到 `0x793b0299985b24b4`）。bot 不用钢梁（`grid()` 跳过它），bot 那几局和上一轮不是同一局
  只是因为决策落在的 tick 不一样。
- **2026-12-16，`bf928cc`（钢梁）在 GitHub Actions 上全绿**（7 个作业，第 27 次运行）：fmt + clippy
  08:57:05→08:57:26Z；闸表作业 08:57:05→09:01:47Z（**4 分 42 秒**），**42 条**全过，闸表日志里
  7 处 golden 都是 `0x7f41785cfe055599`、旧哈希 0 处；第 39 条两席最大决策耗时 46 / 45 ms、思考后
  最多落后 17 / 17 tick，2,575 tick，`moved c0=2 c1=2`，终局哈希 `0x4cd32ab1d789ff7a`；第 41 条
  73 / 66 ms、29 / 29 tick，1,711 tick，`answered c0=5/1 c1=1/1`，`0xe64b9accf4495868`；第 42 条
  60 / 47 ms、0 tick（想完那一刻 23 / 17 tick），2,070 tick，`ropes c0=2 c1=0`，
  `0xd43ffd392e85b65e`；Windows 原生列 08:57:05→08:58:45、wasm 08:57:05→08:57:34、Apple
  08:57:06→08:58:14、Linux 08:57:05→08:57:57、矩阵 08:58:49→08:58:52（这几个作业的日志这次
  没有逐行读，只看了作业是绿的）。
- 2026-12-16 钢梁每队限量（本地提交 `1d63453`）：本机整表 **42 条**全过（4 分 49 秒；golden
  `0xa063c1d6cb693739`，`3way` / `mixed` / `stamp-tick` / `spoof-seat` / `ticketed` / `match-pair` /
  `acct-play` 都在它上，闸表日志里 7 处新哈希、旧哈希 0 处；第 39 条两席最大决策耗时 45 / 40 ms、
  思考后最多落后 17 / 17 tick，2,557 tick，`moved c0=2 c1=2`，回放到 `0xc01a124d4ac2886d`；
  第 41 条 72 / 61 ms、29 / 29 tick，1,705 tick，`answered c0=5/1 c1=1/1`，`0x0a89efb33a63522e`；
  第 42 条 54 / 39 ms、0 tick（想完那一刻 23 / 17 tick），2,064 tick，`ropes c0=2 c1=0`，
  `0x2a1fefd355ed27d0`）。bot 不用钢梁，bot 那几局和上一轮不是同一局只是因为决策落在的
  tick 不一样。
- **2026-12-16，`1d63453`（钢梁每队限量）在 GitHub Actions 上全绿**（7 个作业，第 28 次运行，
  **第 2 次尝试**）：第 1 次尝试整轮在队列里排了约 10 分钟，Apple 作业等了 16 分钟后被取消
  （`cancelled`，日志 blob 不存在 —— 它没在 runner 上跑过），依赖它的矩阵作业被跳过；其余 6 个
  作业第 1 次尝试就是绿的。经用户同意用 API 重跑失败作业（`target/hv/ci-rerun.sh <run-id>`，
  §6 第 24 条）：Apple 10:32:30→10:33:46、矩阵 10:33:50→10:33:55，日志里 `golden_replay_matches`
  等 4 条在新哈希上 ok。第 1 次尝试里就是绿的：fmt + clippy 10:00:29→10:00:48Z；闸表作业
  10:00:30→10:05:27Z（**4 分 57 秒**），**42 条**全过，闸表日志里 7 处 golden 都是
  `0xa063c1d6cb693739`、旧哈希 0 处；第 39 条两席最大决策耗时 48 / 49 ms、思考后最多落后
  23 / 23 tick，2,593 tick，`moved c0=2 c1=2`，终局哈希 `0xe78478b80b9e52fc`；第 41 条
  86 / 75 ms、41 / 35 tick，1,735 tick，`answered c0=5/1 c1=1/1`，`0xce52506998f213c0`；
  第 42 条 70 / 53 ms、0 tick（想完那一刻 29 / 23 tick），2,100 tick，`ropes c0=2 c1=0`，
  `0xe8820a8b4324f42c`；`acct-play` 用的是 PostgreSQL 账号库；Windows 原生列 →10:02:19、
  wasm →10:01:02、Linux →10:01:32。矩阵作业的日志只有摘要，没有哈希行。
- 2026-12-16 壳看得见剩余钢梁根数（本地提交 `6e0f8e5`）：本机整表 **42 条**全过（4 分 39 秒；
  golden 仍是 `0xa063c1d6cb693739`，闸表日志里 7 处、旧哈希 0 处；第 39 条两席最大决策耗时
  51 / 47 ms、思考后最多落后 23 / 17 tick，2,581 tick，`moved c0=2 c1=2`，回放到
  `0xa1e6639710f60b10`；第 41 条 81 / 73 ms、35 / 29 tick，1,717 tick，`answered c0=5/1 c1=1/1`，
  `0x05833999d01435b2`；第 42 条 163 / 55 ms、0 tick（想完那一刻 89 / 23 tick），2,190 tick，
  `ropes c0=2 c1=0`，`0x2d1bf627c4aaa456`）。这一刀不碰 `sim` 的模拟路径（只改 `render_view`），
  bot 那几局和上一轮不是同一局只是因为决策落在的 tick 不一样。
- **2026-12-16，`6e0f8e5`（壳看得见剩余钢梁根数）在 GitHub Actions 上全绿**（7 个作业，第 29 次运行，
  第 1 次尝试就绿）：fmt + clippy 11:03:41→11:04:04Z；闸表作业 11:03:41→11:08:28Z（**4 分 47 秒**），
  **42 条**全过，闸表日志里 7 处 golden 都是 `0xa063c1d6cb693739`、旧哈希 0 处；第 39 条两席最大
  决策耗时 77 / 76 ms、思考后最多落后 35 / 35 tick，2,731 tick，`moved c0=2 c1=2`，终局哈希
  `0x3d0bc7c609bdfbe6`；第 41 条 130 / 118 ms、59 / 53 tick，1,831 tick，`answered c0=5/1 c1=1/1`，
  `0x64e68cf03546eea7`；第 42 条 110 / 83 ms、0 tick（想完那一刻 47 / 35 tick），2,226 tick，
  `ropes c0=2 c1=0`，`0x59cf48aa7a4899a2`；Windows 原生列 →11:05:13、wasm →11:04:14、Linux
  →11:04:50、Apple →11:05:05、矩阵 11:05:16→11:05:20。矩阵作业的日志只有摘要，没有哈希行。
- 2026-12-16 钢梁碰到水铺不下（本地提交 `e15ab2a`，2026-12-17 推送）：本机整表 **42 条**全过（4 分 49 秒；
  golden 仍是 `0xa063c1d6cb693739`，闸表日志里 7 处、旧哈希 0 处；第 39 条两席最大决策耗时
  43 / 48 ms、思考后最多落后 17 / 17 tick，2,563 tick，`moved c0=2 c1=2`，回放到
  `0x2710af2c68fadf8e`；第 41 条 73 / 65 ms、35 / 29 tick，1,711 tick，`answered c0=5/1 c1=1/1`，
  `0x3676e8454682fd08`；第 42 条 59 / 42 ms、0 tick（想完那一刻 23 / 17 tick），2,058 tick，
  `ropes c0=2 c1=0`，`0x4e1bad69f79c097a`）。这一刀只改 `girder_target`，bot 不用钢梁，bot 那
  几局和上一轮不是同一局只是因为决策落在的 tick 不一样。
- **2026-12-17，`e15ab2a`（钢梁碰到水铺不下）在 GitHub Actions 上全绿**（7 个作业，第 30 次运行，
  第 1 次尝试就绿）：fmt + clippy 02:52:30→02:52:47Z；闸表作业 02:52:30→02:57:19Z（**4 分 49 秒**），
  **42 条**全过，闸表日志里 7 处 golden 都是 `0xa063c1d6cb693739`、旧哈希 0 处；第 39 条两席最大
  决策耗时 67 / 70 ms、思考后最多落后 29 / 29 tick，2,677 tick，`moved c0=2 c1=2`，终局哈希
  `0xedd2baaba9db5c70`；第 41 条 107 / 101 ms、47 / 47 tick，1,789 tick，`answered c0=5/1 c1=1/1`，
  `0x889acb7c81064d5a`；第 42 条 103 / 68 ms、0 tick（想完那一刻 47 / 29 tick），2,172 tick，
  `ropes c0=2 c1=0`，`0xb68b9533913385b4`；wasm 02:52:29→02:52:56、Linux →02:53:33、Apple
  →02:53:47、Windows 原生列 →02:54:26、矩阵 02:54:29→02:54:34。矩阵作业的日志只有摘要，没有哈希行。
- 2026-12-17 golden 剧本里加一次钢梁（已推送为 `55ca2ad`，远端见下一条）：本机整表 **42 条**全过（约
  5 分 05 秒，按文件时间戳估的；golden `0xfafc2545691994d2`，`3way` / `mixed` / `stamp-tick` /
  `spoof-seat` / `ticketed` / `match-pair` / `acct-play` 都在它上，闸表日志里 7 处新哈希、旧哈希
  0 处；`turnhash 7 boundaries`、`replay 528 bytes`；第 39 条两席最大决策耗时 42 / 41 ms、思考后
  最多落后 17 / 17 tick，2,557 tick，`moved c0=2 c1=2`，回放到 `0xc01a124d4ac2886d`；第 41 条
  70 / 65 ms、29 / 29 tick，1,711 tick，`answered c0=5/1 c1=1/1`，`0x3676e8454682fd08`；
  第 42 条 59 / 48 ms、0 tick（想完那一刻 23 / 17 tick），2,064 tick，`ropes c0=2 c1=0`，
  `0x2a1fefd355ed27d0`）。闸表多了 `M_TICKS=1000`（matchd 那几局的 tick 上限），`TURNS` 5 → 7。
- **2026-12-17，`55ca2ad`（golden 剧本里加一次钢梁）在 GitHub Actions 上全绿**（7 个作业，第 31 次运行，
  第 1 次尝试就绿）：fmt + clippy 04:11:52→04:12:14Z；闸表作业 04:11:51→04:16:58Z（**5 分 07 秒**），
  **42 条**全过，闸表日志里 7 处 golden 都是 `0xfafc2545691994d2`、旧哈希 0 处；第 39 条两席最大
  决策耗时 65 / 69 ms、思考后最多落后 29 / 29 tick，2,677 tick，`moved c0=2 c1=2`，终局哈希
  `0xedd2baaba9db5c70`（和上一轮相同 —— 剧本变的是 golden 那一局，不是 bot 那几局）；第 41 条
  120 / 109 ms、53 / 47 tick，1,795 tick，`answered c0=5/1 c1=1/1`，`0x3da86366aa063e5b`；第 42 条
  99 / 75 ms、0 tick（想完那一刻 41 / 35 tick），2,190 tick，`ropes c0=2 c1=0`，
  `0x2d1bf627c4aaa456`；wasm 04:11:51→04:12:25Z、Linux →04:12:59、Apple →04:13:14、Windows 原生列
  →04:13:43、矩阵 04:13:49→04:13:52。矩阵作业的日志只有摘要，没有哈希行。
- **2026-12-17，`2f8bab3`（数一数桥位 + 分牌数一数、按住方向键的四张删了；`17af079` 同一次推送）在
  GitHub Actions 上全绿**（7 个作业，第 32 次运行，第 1 次尝试就绿）：fmt + clippy 08:09:47→08:10:07Z；
  闸表作业 08:09:44→08:14:46Z（**5 分 02 秒**），**42 条**全过，闸表日志里 7 处 golden 都是
  `0xfafc2545691994d2`；第 39 条两席最大决策耗时 35 / 29 ms、思考后最多落后 29 / 29 tick，
  2,713 tick，`moved c0=2 c1=2`，`0x932fe5c72e3c8e84`；第 41 条 59 / 53 ms、53 / 53 tick，1,831 tick，
  `answered c0=5/1 c1=1/1`，`0x64e68cf03546eea7`；第 42 条（wasm + `bot-seat --rope`，删牌之后第一次
  远端跑）41 / 35 ms、0 tick（想完那一刻 41 / 35 tick），2,196 tick，`ropes c0=2 c1=0`，
  `0xa1e2a88e3ae7498c`；wasm 08:09:44→08:10:26Z、Linux →08:11:42、Apple →08:12:07、Windows 原生列
  →08:12:26、矩阵 08:12:29→08:12:32。第 39 / 41 / 42 条的 tick 数和哈希和上一轮都不一样：
  联机里决策落在哪个 tick 取决于当时想了多久，这三局每轮都不一样，不是着法变了（删牌前后
  离线四跑逐局相同）；第 42 条是删牌之后第一次远端跑，一次决策 41 / 35 ms（上一轮 99 / 75 ms）。
  矩阵作业的日志只有摘要，没有哈希行。
- **2026-12-17，`5080626`（钟摆地形、按住方向键的四张加回来；同一次推送还有 clippy 小修 `6ff6b65`）
  在 GitHub Actions 上全绿**（7 个作业，第 35 次运行，第 1 次尝试就绿）：fmt + clippy 13:07:34→13:07:51Z；
  闸表作业 13:07:39→13:13:00Z（**5 分 21 秒**），**42 条**全过，闸表日志里 7 处 golden 都是
  `0xfafc2545691994d2`；第 39 条两席最大决策耗时 64 / 64 ms、思考后最多落后 29 / 29 tick，2,671 tick，
  `moved c0=2 c1=2`，`0xe09a29b27f406cba`；第 41 条 108 / 100 ms、47 / 47 tick，1,789 tick，
  `answered c0=5/1 c1=1/1`，`0x889acb7c81064d5a`；第 42 条（wasm + `bot-seat --rope`）87 / 65 ms、
  0 tick（想完那一刻 41 / 29 tick），2,166 tick，`ropes c0=2 c1=0`，`0xccc381bb6f78f79e`；wasm
  13:07:34→13:08:09Z、Linux 13:07:34→13:08:51、Windows 原生列 13:07:35→13:10:14；**Apple 那一列排了
  26 分钟队才等到 runner**（13:07:32 排队 → 13:33:28 开跑 → 13:35:33），矩阵作业 13:35:39→13:35:42 ——
  整次运行因此用了 28 分钟，不是闸表变慢；排队的 20 分钟里查过 githubstatus.com，没有事故。
- **2026-12-18，`b2b5067`（新闸的变异验证；同一次推送还有只记 CI 第 35 次结果的交接 `d9f7552`）
  在 GitHub Actions 上全绿**（7 个作业，第 36 次运行，第 1 次尝试就绿）：fmt + clippy 03:28:06→03:28:24Z；
  闸表作业 03:28:03→03:33:14Z（**5 分 11 秒**），**42 条**全过，闸表日志里 7 处 golden 都是
  `0xfafc2545691994d2`；第 39 条两席最大决策耗时 66 / 73 ms、思考后最多落后 29 / 35 tick，2,695 tick，
  `moved c0=2 c1=2`，`0x7f9f66c62a8f1b42`；第 41 条 110 / 106 ms、53 / 47 tick，1,795 tick，
  `answered c0=5/1 c1=1/1`，`0x3da86366aa063e5b`；第 42 条（wasm + `bot-seat --rope`）92 / 70 ms、
  0 tick（想完那一刻 41 / 29 tick），2,184 tick，`ropes c0=2 c1=0`，`0x860fbba151776a28`；wasm
  03:28:03→03:28:33Z、Linux →03:29:48、Apple →03:29:59（这次没有排队）、Windows 原生列 →03:30:23，
  矩阵作业 03:30:30→03:30:33 —— 整次运行约 2 分 30 秒。这一刀只多测试和脚本、不改着法：第 39 / 41 / 42 条
  的 tick 数和第 35 次不同（2,695 对 2,671、1,795 对 1,789、2,184 对 2,166），和以前一样是决策耗时
  随机器浮动、bot 想完时落后的 tick 数不同带来的，不是着法变了。
- **2026-12-18，`e8ff4b5`（变异验证剩下的做完了；同一次推送还有 `9100b10` 桥位的合计只数问过桥的
  决策、`474ea7f` 变异验证剩下的）在 GitHub Actions 上全绿**（7 个作业，第 37 次运行，第 1 次尝试就绿）：
  fmt + clippy 04:30:03→04:30:23Z；闸表作业 04:30:08→04:35:15Z（**5 分 07 秒**），**42 条**全过，
  闸表日志里 7 处 golden 都是 `0xfafc2545691994d2`；第 39 条两席最大决策耗时 50 / 49 ms、思考后
  落后 23 / 23 tick（最多 4 tick），2,593 tick，`moved c0=2 c1=2`，`0xe78478b80b9e52fc`；第 41 条
  81 / 76 ms、35 / 35 tick（最多 4 tick），1,735 tick，`answered c0=5/1 c1=1/1`，`0xce52506998f213c0`；
  第 42 条（wasm + `bot-seat --rope`）69 / 50 ms、0 tick（想完那一刻 29 / 23 tick），2,106 tick，
  `ropes c0=2 c1=0`，`0xd7e89bb89a6e7b4a`；Apple 04:29:48→04:31:47Z（这次也没有排队）、wasm
  04:29:53→04:30:28Z、Linux →04:31:42、Windows 原生列 →04:32:18、矩阵作业 04:32:20→04:32:22 ——
  第一个作业 04:29:48 开跑、最后一个 04:35:15 结束，整次约 5 分半。这一刀只多测试、脚本和文档、
  不改着法：第 39 / 41 / 42 条的 tick 数和第 36 次不同（2,593 对 2,695、1,735 对 1,795、2,106 对
  2,184），和以前一样是决策耗时随机器浮动带来的，不是着法变了。
- **2026-12-18，`a140963`（默认网格上量荡和桥位的交接，只改文档）在 GitHub Actions 上全绿**
  （7 个作业，第 38 次运行，第 1 次尝试就绿）：fmt + clippy 05:54:07→05:54:25Z；闸表作业
  05:54:04→05:59:09Z（**5 分 05 秒**），**42 条**全过，闸表日志里 7 处 golden 都是
  `0xfafc2545691994d2`；第 39 条两席最大决策耗时 49 / 50 ms、思考后落后 23 / 23 tick（最多
  4 tick），2,593 tick，`moved c0=2 c1=2`，`0xe78478b80b9e52fc`（和第 37 次逐字相同）；第 41 条
  83 / 76 ms、35 / 35 tick（最多 4 tick），1,735 tick，`answered c0=5/1 c1=1/1`，
  `0xce52506998f213c0`（和第 37 次相同）；第 42 条（wasm + `bot-seat --rope`）68 / 51 ms、
  0 tick（想完那一刻 29 / 23 tick），2,100 tick，`ropes c0=2 c1=0`，`0xe8820a8b4324f42c`；
  Apple 05:54:04→05:56:08Z（没有排队）、wasm 05:54:08→05:54:56Z、Linux →05:55:13、Windows
  原生列 →05:56:27、矩阵作业 05:56:41→05:56:44 —— 第一个作业 05:54:04 开跑、最后一个
  05:59:09 结束，整次约 5 分钟。
- **2026-12-18，`2427b50`（默认网格上量绳索 + 应着那一刀的交接，只改文档）在 GitHub Actions 上
  没有全绿**（第 46 次运行，run id 50275098381）：Apple 那一列 10:21:16 开跑、排了 15 分钟后在
  10:36:18 被 runner 取消（`cancelled`，日志 blob 不存在 —— 它没在 runner 上跑过，§6 第 24 条），
  依赖它的矩阵作业被跳过；其余 6 个作业第 1 次尝试就是绿的（闸表作业 10:21:23→10:26:58Z，
  5 分 35 秒；这一次只改文档，闸表日志没有下载，逐条的数字没抄）。经用户同意用 API 重跑失败作业
  （`bash target/hv/ci-rerun.sh 50275098381`，11:29Z）：Apple 11:29:46→11:32:06Z、矩阵
  11:32:13→11:32:15Z，7 个作业全绿。
- **2026-12-20，`44acdc0`（battled 收场时 gRPC 优雅停的交接，和 `783480d` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，
  第 63 次运行，run id 50661313234，第 1 次尝试就绿；第 62 次红的那条 `TestABattleThatIsDrainingRefusesStartBattleOverGRPC`
  在 Ubuntu 上过了）：闸表作业 18:10:39→18:18:08Z（**7 分 29 秒**），**43 条**全过（23 绿 + 20 必须红）；`go test`
  那一步 `hosts/matchd` 129.9 秒、`hosts/internal/taskqueue` 17.5 秒、`hosts/battled` 18.4 秒、`worms` 6.0 秒、
  `hosts/botworker` 5.5 秒、`hosts/apid` 0.4 秒、`svc/econ` 0.3 秒、`hosts/gated` 0.1 秒、`core/wire` 0.04 秒、
  `hosts/internal/roomutil` 0.009 秒；fmt + clippy 18:10:40→18:11:02Z、Linux 原生列 18:10:40→18:12:41、Windows
  18:10:36→18:13:33、wasm 18:10:44→18:11:18、Apple 18:10:36→18:12:27、矩阵作业 18:13:40→18:13:42 —— 第一个作业
  18:10:36 开跑、最后一个 18:18:08 结束，整次约 7 分半。
- **2026-12-20（UTC；本机已是 12-21），`58ea016`（记第 66、67 次运行的交接，和 `e196b62` 同一次推送 —— CI 的 Windows 列
  开始跑 C# 那几条）在 GitHub Actions 上全绿**（7 个作业，第 68 次运行，run id 50668877952，第 1 次尝试就绿）：**Windows 列
  19:20:55→19:24:41Z（3 分 46 秒，比原来多 70 秒）里五条 C# 测试都跑了**：`TestCSharpClientPlaysAMatchOnBattled` 11.7 秒、
  `TestCSharpClientRejoinsBattled` 10.5 秒、`TestCSharpAsyncBeginFailureIsReported` 7.7 秒、`TestTwoCSharpClientsPlayGoldenOnBattled`
  8.0 秒、`TestUnityShellCompiles` 0.6 秒 —— GitHub 的 Windows runner 上 vswhere 找得到 csc，本地的 HTTP 监听没有被防火墙拦。
  闸表作业 19:20:59→19:28:49Z（7 分 50 秒），43 条全过；其余作业照常（fmt + clippy 23 秒、Linux 104 秒、Apple 113 秒、wasm 35 秒）。
- **2026-12-20（UTC；本机已是 12-21），`cea575a`（记第 68 次运行 + 本机 `-race` 的交接，和 `dd90923` 同一次推送 —— 闸表作业开始对
  三个包跑 `-race`）在 GitHub Actions 上全绿**（7 个作业，第 69 次运行，run id 50670033788，第 1 次尝试就绿）：闸表作业
  19:31:50→19:40:44Z（**8 分 54 秒**，比第 68 次多约 1 分钟 —— 多出来的是 `-race` 那一步：编竞态版 + `worms` 9.2 秒、`hosts/battled`
  20.3 秒、`hosts/internal/taskqueue` 18.6 秒，没有 DATA RACE），43 条全过（闸表本身到 19:40:40Z）；普通 `go test` 那一步
  `hosts/matchd` 143.9 秒、`taskqueue` 17.5 秒、`battled` 23.6 秒、`botworker` 7.3 秒、`worms` 7.0 秒、`apid` 0.6 秒、`econ` 0.4 秒、
  `gated` 0.2 秒、`wire` 0.09 秒、`roomutil` 0.011 秒；Windows 列 19:31:44→19:35:39Z（3 分 55 秒，C# 五条照跑）、fmt + clippy
  20 秒、Linux 77 秒、Apple 123 秒、wasm 37 秒。
- **2026-12-21 本机 `-race` 全绿**（Windows 上要 `CGO_ENABLED=1`，gcc 在 `C:\mingw64\bin`）：
  `go test -race -count=1 ./core/... ./worms/ ./hosts/... ./svc/...` —— `worms` 10.5 秒、`hosts/battled` 42.1 秒、`hosts/matchd`
  217.4 秒、`hosts/internal/taskqueue` 21.3 秒、`hosts/botworker` 14.8 秒、`hosts/gated` 5.4 秒、`hosts/apid` 5.2 秒、
  `hosts/internal/roomutil` 2.8 秒、`svc/econ` 8.8 秒、`core/wire` 3.8 秒，没有一条 DATA RACE。**从第 69 次运行起 CI 的闸表作业
  也对 `worms` / `hosts/battled` / `hosts/internal/taskqueue` 跑 `-race`**（`ci.yml`；matchd 在 -race 下三四分钟，先不进 CI）。
- **2026-12-20（UTC；本机已是 12-21），`0d0a616`（记第 69 次运行的交接，只改文档）在 GitHub Actions 上全绿**（7 个作业，
  第 70 次运行，run id 50671212119，第 1 次尝试就绿）：闸表作业 19:42:56→19:51:44Z（8 分 48 秒），43 条全过；Windows 列
  19:42:51→19:46:45Z（3 分 54 秒，C# 五条照跑）、fmt + clippy 17 秒、Linux 114 秒、Apple 121 秒、wasm 35 秒。
- **2026-12-20（UTC；本机已是 12-21），`dda5474`（§20.10 的配对验证 `scripts/econ-pairs.sh`）在 GitHub Actions 上红**：
  闸表作业（run id 50672076670，第 71 次运行，第 1 次尝试）19:51:50→19:55:49Z，红在 `go test -race` 那一步 —— `hosts/battled`
  的 `TestGRPCStopGivesUpOnAnRPCThatNeverAnswers` 10.01 秒后"stopGRPC did not give up on an RPC that never answers"
  （`worms` 8.3 秒、`taskqueue` 18.6 秒照常绿，没有 DATA RACE）；**econ-pairs 那一步排在它后面，没有跑到**。其余 6 个作业
  全绿（Windows 列 19:51:47→19:56:04Z、fmt + clippy 18 秒、Linux 78 秒、Apple 110 秒、wasm 36 秒）。原因见 §5「battled
  收场时 gRPC 硬停的死锁」：硬停兜底里的 `gs.Stop()` 和 `GracefulStop` 抢同一把锁，谁先拿到看调度，所以本机和第 69 次
  运行都没撞上、Ubuntu 的 runner 撞上了；和这次推送的改动无关。
- **2026-12-20（UTC；本机已是 12-21），`43ad565`（gRPC 硬停的死锁 + 结算进库的链路换成 battled 也有一份）在 GitHub Actions 上全绿**
  （7 个作业，第 72 次运行，run id 50674335388，第 1 次尝试就绿）：闸表作业 20:13:15→20:22:34Z（9 分 19 秒）；`-race` 那一步
  worms 9.2 / battled 20.6 / taskqueue 18.6 秒（死锁的修法在 CI 里第一次过）；**econ-pairs 那一步第一次真跑：14 秒，13 条全红**
  （那一次清库还是 `psql`）；Windows 列 20:13:12→20:17:30Z、wasm 39 秒、fmt + clippy 21 秒、Linux 110 秒、Apple 121 秒。
- **2026-12-20（UTC；本机已是 12-21），`1fbad85`（econ-pairs 的清库换成 `scripts/pgreset.go`；GitLab 的闸表作业也接上这一步）
  在 GitHub Actions 上全绿**（7 个作业，第 73 次运行，run id 50674737239）：闸表作业 20:16:56→20:25:54Z，econ-pairs 用 Go 清库
  之后 13 条全红。
- **2026-12-20（UTC；本机已是 12-21），`d831add`（配对补 E8 + `TestBattleAbortCountsOnce`；和 `b581c10` 同一次推送）在 GitHub
  Actions 上红**：闸表作业（run id 50675179640，第 74 次运行）20:21:01→20:24:55Z，红在 `go test -race` 那一步 —— `worms` 的
  `TestBattleAbortCountsOnce` 0.03 秒后 `WARNING: DATA RACE`，两边都是这条测试自己：`t.Cleanup` 里 `Instance.Close` 写 `in.mod`、
  客户端 goroutine 里 `Instance.fn` 读它（客户端没等就返回了）；其余 6 个作业全绿。和 `b581c10` 的改动无关。
- **2026-12-21（UTC），`f9d6900`（准星线）/ `f320100`（交接：准星线）/ `2bf00f0`（交接：版本 2 的录像）/ `3722956`（交接：变异脚本第二批）
  在 GitHub Actions 上：第 136 次红在 macOS 那一格，第 137 / 138 / 139 次全绿**（run id 50848644543 / 50848849908 / 50849836049 / 50850990305）：
  136 的 `aarch64-apple-darwin` 16:40:17 排队 → 16:55:19Z 被取消（15 分 02 秒，`runner` 空、没有日志），12 格矩阵跟着 skipped；其余五列
  全绿（Windows 5 分 22 秒，准星线那条 `TestCSharpAimGuidePointsWhereTheShotGoes` 在里面；闸表 14 分 17 秒）。和 §6 第 24 条同一种
  （`f9d6900` 只改 Rust 的一个只读导出 + C#，macOS 那一列不编 C#）；没重跑。同一份代码的 137 全绿：macOS 16:41:22 → 16:43:15Z（排到就跑，
  1 分 53 秒），闸表 16:41:26→16:55:28Z（14 分 02 秒），Windows 3 分 51 秒，Linux 2 分 21 秒，wasm 46 秒，lint 23 秒。138 / 139（只改文档）
  全绿（138 的 macOS 排了 5 分钟：16:46:18 → 16:51:19Z 开跑；闸表 14 分 40 秒 / 13 分 36 秒）。第 140 次（`76f78b0`，只改 HANDOFF.md）
  **又红在 macOS 那一格**（16:55:07 → 17:10:09Z，15 分 02 秒、空 runner、矩阵 skipped；同 §6 第 24 条；没重跑；其余五列绿）。第 141 次
  （`4002f3a`，风力那刀的交接）**同一种红**（17:08:08 → 17:23:09Z，15 分 01 秒、空 runner、矩阵 skipped；没重跑）：其余五列全绿，其中
  Windows 列 17:08:10→17:12:14Z（4 分 04 秒）跑了 `TestCSharpHudShowsTheWind`，Rust 的 `sim_wind_hands_out_the_turns_wind` 也在那一列上
  过了（debug 和 release 各一遍）；wasm 32 秒（`sim_wind` 在 wasm32 上也编过），lint 21 秒，Linux 1 分 59 秒，闸表 13 分 16 秒。
  第 142 次（`59ab42e`，只改文档）全绿（macOS 排了 5 分钟：17:11:21 → 17:16:26Z 开跑；闸表 14 分 56 秒）；第 143 次（`88a6d5f`）/ 第 144 次（`9cf0f5d`）
  第 143 次（`88a6d5f`）**同一种红**（17:14:16 → 17:29:18Z，15 分 02 秒、空 runner、矩阵 skipped；其余五列绿，Windows 5 分 21 秒 ——
  `TestCSharpClientPlaysARecordedReplay` 带 `watch` 那一行在里面；没重跑）。第 144 次（`9cf0f5d`，收场平局那刀的交接）/ 第 145 次
  （`377dc61`，只改文档）**全绿**：144 的 macOS 17:16:38 → 17:19:01Z 排到就跑，12 格矩阵绿，Windows 5 分 19 秒（`TestCSharpHudNamesTheWinner`
  带那五个定死的点在里面），闸表 14 分 42 秒；145 的 macOS 排了 10 分钟
  （17:28:57 → 17:39:01Z）才排到、绿了，闸表 12 分 56 秒，Windows 4 分 52 秒。
- **2026-12-21（UTC），`10df812` / `8da8082`（交接：回合计时）/ `7632901`（交接：收场）/ `8b32cb3`（交接：文档）在 GitHub Actions 上：
  第 132 / 135 次红在 macOS 那一格，第 133 / 134 次全绿**（run id 50843844528 / 50843954313 / 50844672608 / 50844959844）：132 的
  `aarch64-apple-darwin`（`macos-latest`）16:16:16 排队 → 16:31:18Z 被取消（15 分 02 秒，`runner` 空、没有日志），135 的 16:21:46 →
  16:36:48Z 同一个样子，两次的 12 格矩阵跟着 skipped；其余五列（fmt + clippy、wasm、Windows、Linux、闸表）两次全绿（132 的闸表 13 分 15 秒）。
  和 §6 第 24 条同一种（runner 紧张、排队到点被取消）：这四个提交只改 HANDOFF.md / README.md 和 C#，macOS 那一列不编 C#。中间的 133 / 134
  排到了：macOS 各排了 5 分钟（133：16:16:47 → 16:21:52Z 开跑，2 分 07 秒绿；134：16:20:21 → 16:25:25Z，1 分 48 秒绿），矩阵跟着绿。
  134 的闸表作业 16:20:28→16:34:19Z（13 分 51 秒），第 45 条 `bot-noise`：8,435 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、
  `0x6b33a1e0576b4c21` ≠ 稳态 `0x889acb7c81064d5a`、重放 OK；Windows 5 分 47 秒（收场那条 `TestCSharpHudNamesTheWinner` 在里面），Linux
  2 分 06 秒，wasm 33 秒，lint 24 秒。133 的闸表 16:16:56→16:31:43Z（14 分 47 秒），Windows 4 分 43 秒。没重跑（重跑要你点头）。
- **2026-12-21（UTC），`fa61c33`（交接：个人页）/ `3ad91db`（交接：HUD）在 GitHub Actions 上全绿**（第 130 / 131 次运行，run id
  50838988438 / 50841049412）：两次的 macOS 作业都排了一阵才排到 runner（130：15:52:08 排队 → 16:02:13 开跑，10 分钟；131：16:02:39 →
  16:07:38Z，5 分钟），排到之后各 2 分 11 秒 / 2 分 32 秒绿，12 格矩阵跟着绿（16:04:30→16:04:32Z / 16:10:17→16:10:21Z）。130 的闸表作业
  15:52:15→16:06:14Z（13 分 59 秒），第 45 条 `bot-noise`：8,417 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、
  `0xad47104aa6693e2b` ≠ 稳态 `0x6e476dc7e16e0150`、重放 OK；Windows 4 分 46 秒，Linux 1 分 51 秒，wasm 41 秒。131 的闸表作业
  16:02:40→16:16:5xZ（约 14 分 12 秒），`bot-noise`：8,429 tick、席位 1 赢、`0x8ecb0521f69fd067` ≠ 稳态 `0x6e476dc7e16e0150`；Windows
  3 分 56 秒（HUD 那条 C# 测试 `TestCSharpHudCountsTheLiving` 在里面），Linux 2 分 10 秒，wasm 33 秒，lint 18 秒。
- **2026-12-21（UTC），`ec0efab` / `c0529ea`（交接：商城面板那刀的两个交接，只改 HANDOFF.md）在 GitHub Actions 上红**（第 128 / 129 次
  运行，run id 50836996880 / 50837135896）：红的只有 macOS 那一格 —— `native aarch64-apple-darwin`（`macos-latest`）排队 15 分钟没排到
  runner，被平台取消（作业记录里 `runner_name` 空、`steps` 空、日志 BlobNotFound；128 是 15:42:14→15:57:16Z，129 是 15:42:56→15:57:58Z，
  都正好 15 分 02 秒），依赖它的 12 格矩阵 skipped。拿到 runner 的六列全绿：129 的闸表作业 15:43:02→15:57:21Z（14 分 19 秒），
  `go test` matchd 375.4 / battled 72.6 / botworker 23.4 / taskqueue 18.3 秒，`-race` worms 10.0 / battled 71.7 / taskqueue 19.2 / botworker 21.5 秒，
  闸表 45 条（第 45 条 `bot-noise`：8,267 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、`0xa29b8f42a9bdbba9` ≠ 稳态
  `0x9db4713497f6cc0c`、重放 OK）；lint 20 秒，Windows 15:42:59→15:48:19Z（5 分 20 秒，商城面板那条 C# 测试在里面），Linux 1 分 20 秒，
  wasm 38 秒。128 同一个样子（闸表 13 分 54 秒、Windows 5 分 33 秒）。查过的：仓库是公开的（`private: false`，macOS 不记分钟，
  计费接口 404）；githubstatus.com 当时没有未解决的事故；两次都是 15 分 02 秒整 —— 和 §6 第 24 条同一种（runner 紧张、排队到点被
  取消），不是我们的 `timeout-minutes`（ci.yml 里没有）。没重跑（重跑要你点头）；后面的推送自己再排：第 131 次（`3ad91db`）的
  macOS 那一格排了 5 分钟（16:02:39 → 16:07:38Z）排到了、绿了；第 130 次（`fa61c33`）15:52 起同样卡在 macOS 那一格排队。
- **2026-12-21（UTC），`ba0b4b0`（交接：bot 想的一步放到线程上，和 `2f0d3c5` 同一次推送）在 GitHub Actions 上全绿**（第 127 次运行，
  run id 50832754597）：闸表作业 15:21:08→15:35:15Z（14 分 07 秒），`go test` 那一步 15:21:48 起、到 15:28:14，matchd 365.4 /
  battled 72.1 / botworker 23.7 / taskqueue 19.0 秒；`-race` 到 15:30:00，worms 10.3 / battled 69.7 / taskqueue 19.4 / botworker 20.0 秒；
  apid 的变异 14 条红 15:30:00→15:30:14；闸表 45 条 15:30:18→15:35:11Z（4 分 53 秒），第 45 条 `bot-noise`：8,441 tick、席位 1 赢、
  `shaken c0=14 of 25 c1=17 of 23`、`0xd65368cc86fbfe73` ≠ 稳态 `0x3da86366aa063e5b`、重放 OK；lint 22 秒，Apple 15:21:04→15:22:41Z
  （1 分 37 秒），Windows 15:21:04→15:25:52Z（4 分 48 秒，`TestCSharpThreadedBotSeatPlaysTheSameGame` 在里面），Linux 2 分 10 秒，
  wasm 33 秒，矩阵 12 格 15:26:00→15:26:03Z。
- **2026-12-21（UTC），`f4eb906`（交接：HTTP 端口也让内核挑，和 `b2ac5fb` / `08dc32c` 同一次推送）在 GitHub Actions 上全绿**（第 126 次运行，
  run id 50824864521）：闸表作业 14:41:23→14:54:58Z（13 分 35 秒），`go test` 那一步 14:41:59 起、到 14:48:13，matchd 354.2 /
  battled 68.7 / botworker 18.8 / taskqueue 18.5 秒（`TestHTTPHostsListenOnPortsTheKernelChose` 在里面；Linux 上 gated / apid / matchd
  都是内核挑的端口）；`-race` 到 14:49:49，worms 9.6 / battled 65.0 / taskqueue 19.2 / botworker 18.5 秒；闸表 45 条
  14:50:01→14:54:54Z（4 分 53 秒），第 45 条 `bot-noise`：8,045 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、
  `0x0dbc3a2f731d8156` ≠ 稳态 `0x0a89efb33a63522e`、重放 OK；lint 22 秒，Apple 14:51:21→14:53:07Z（1 分 46 秒），Windows
  14:41:20→14:46:44Z（5 分 24 秒，C# 桥那一步按三个文件编过了），Linux 2 分 24 秒，wasm 33 秒，矩阵 12 格 14:53:15→14:53:18Z。
- **2026-12-21（UTC），`653c0a2`（交接：热座的对手是 bot，和 `370022d` 同一次推送）在 GitHub Actions 上红了一列**（第 125 次运行，
  run id 50806852905）：Windows 列 13:04:34→13:07:23Z 红在 `unity-bridge-smoke.ps1` —— `SimNative.cs(147,83): error CS0246: The type or
  namespace name 'BotDecision' could not be found`（结构体在 BotSeat.cs 里，脚本只编 SimNative.cs / SimMatch.cs / SimBridgeSmoke.cs
  三个；`08dc32c` 把它挪进 SimNative.cs，按那三个文件本机编 + 跑绿）。其余绿：闸表作业 13:04:50→13:18:22Z（13 分 32 秒），`go test`
  那一步 13:05:36 起、到 13:11:32，matchd 338.8 / battled 66.5 / botworker 18.3 / taskqueue 18.6 秒；`-race` 到 13:13:08，
  worms 9.6 / battled 65.7 / taskqueue 19.3 / botworker 18.6 秒；闸表 45 条 13:13:20→13:18:15Z（4 分 55 秒），第 45 条 `bot-noise`：
  8,147 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、`0x86ce3b54b99355fc` ≠ 稳态 `0x51fd4643534eb146`、重放 OK；lint 23 秒，
  Apple 13:04:34→13:07:01Z（2 分 27 秒），Linux 1 分 57 秒，wasm 43 秒，矩阵 12 格跳过。没重跑（修了随下一刀推上去）。
- **2026-12-21（UTC），`982c71a`（交接：battled 的端口也让内核挑，和 `75bc23c` 同一次推送）在 GitHub Actions 上全绿**（第 124 次运行，
  run id 50798610787）：闸表作业 12:16:35→12:30:41Z（14 分 6 秒），`go test` 那一步 12:17:19 起、到 12:23:40，matchd 359.0 /
  battled 72.1 / botworker 23.2 / taskqueue 18.1 秒；`-race` 到 12:25:25，worms 10.0 / battled 69.7 / taskqueue 18.9 / botworker 20.3 秒；
  闸表 45 条 12:25:41→12:30:37Z（4 分 56 秒），第 45 条 `bot-noise`：8,423 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、
  `0x55471f96b5ac2945` ≠ 稳态 `0x3da86366aa063e5b`、重放 OK；lint 23 秒，Apple 12:16:31→12:17:57Z（1 分 26 秒），Windows
  12:16:31→12:21:06Z（4 分 35 秒），Linux 2 分 8 秒，wasm 35 秒，矩阵 12 格 12:21:25→12:21:29Z。
- **2026-12-21（UTC），`5fbbe53`（交接：热座对手的回合自动结束，和 `df94e98` 同一次推送）在 GitHub Actions 上全绿**（第 123 次运行，
  run id 50790942608）：闸表作业 11:30:28→11:45:00Z（14 分 32 秒），`go test` 那一步 11:31:04 起、到 11:37:47，matchd 381.9 /
  battled 76.1 / botworker 24.5 / taskqueue 18.7 秒；`-race` 到 11:39:43，worms 10.9 / battled 71.5 / taskqueue 19.9 / botworker 21.1 秒；
  闸表 45 条 11:40:00→11:44:56Z（4 分 56 秒），第 45 条 `bot-noise`：8,633 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、
  `0x1fb1bf23026cadbc` ≠ 稳态 `0x0f1f38b8966a35f1`、重放 OK；lint 21 秒，Apple 11:30:24→11:32:43Z（2 分 19 秒），Windows
  11:30:25→11:35:11Z（4 分 46 秒），Linux 1 分 43 秒，wasm 37 秒，矩阵 12 格 11:35:18→11:35:21Z。
- **2026-12-21（UTC），`35b7174`（交接：房间的端口让内核挑，和 `2045d9d` 同一次推送）在 GitHub Actions 上全绿**（第 122 次运行，
  run id 50787896268）：闸表作业 11:12:41→11:27:47Z（15 分 6 秒），`go test` 那一步 11:13:22 起、到 11:20:26，matchd 400.4 /
  battled 79.2 / botworker 27.5 / taskqueue 18.3 秒（两条新的端口测试都在里面）；`-race` 到 11:22:27，worms 10.7 / battled 72.8 /
  taskqueue 19.4 / botworker 21.4 秒；闸表 45 条 11:22:45→11:27:42Z（4 分 57 秒；`start_matchd` 不再传 `-room-ports`，走默认的
  内核挑号），第 45 条 `bot-noise`：8,633 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、`0x1fb1bf23026cadbc` ≠ 稳态
  `0x0f1f38b8966a35f1`、重放 OK；lint 18 秒，Apple 11:12:36→11:14:24Z（1 分 48 秒），Windows 11:12:36→11:16:54Z（4 分 18 秒），
  Linux 1 分 41 秒，wasm 30 秒，矩阵 12 格 11:17:02→11:17:04Z。
- **2026-12-21（UTC），`a954526`（交接：热座，和 `ca3de4e` 同一次推送）在 GitHub Actions 上全绿**（第 121 次运行，
  run id 50780120703）：闸表作业 10:26:17→10:40:44Z（14 分 27 秒），`go test` 那一步 10:26:49 起、到 10:33:27，matchd 375.2 /
  battled 76.2 / botworker 28.3 / taskqueue 18.4 秒；`-race` 到 10:35:23，worms 10.9 / battled 71.0 / taskqueue 19.4 /
  botworker 20.7 秒；闸表 45 条 10:35:41→10:40:37Z（4 分 56 秒），第 45 条 `bot-noise`：8,633 tick、席位 1 赢、
  `shaken c0=14 of 25 c1=17 of 23`、`0x1fb1bf23026cadbc` ≠ 稳态 `0x64e68cf03546eea7`、重放 OK；lint 19 秒，Apple
  10:31:14→10:33:07Z（排了 5 分钟机器、跑了 1 分 53 秒），Windows 10:26:13→10:30:16Z（4 分 3 秒），Linux 1 分 21 秒，
  wasm 39 秒，矩阵 12 格 10:33:23→10:33:27Z。
- **2026-12-21（UTC），`26ea6c5`（交接：期望的哈希补零，和 `e174cbc` 同一次推送）在 GitHub Actions 上全绿**（第 120 次运行，
  run id 50775990839）：闸表作业 10:02:34→10:16:11Z（13 分 37 秒），`go test` 那一步 10:03:21 起、到 10:09:18，matchd 344.3 /
  battled 68.7 / botworker 23.1 / taskqueue 18.8 秒；`-race` 到 10:10:59，worms 9.8 / battled 65.9 / taskqueue 19.4 / botworker 19.4 秒；
  闸表 45 条 10:11:14→10:16:07Z（4 分 53 秒），第 45 条 `bot-noise`：8,423 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、
  `0x55471f96b5ac2945` ≠ 稳态 `0x6e476dc7e16e0150`、重放 OK；lint 10:02:34→10:02:57Z，Apple 10:02:31→10:04:37Z（2 分 6 秒），
  Windows 10:02:30→10:05:52Z（3 分 22 秒，第 119 次红在放录像那条测试的 `%016x` 这次绿了），Linux 2 分 3 秒，wasm 33 秒，
  矩阵 12 格 10:05:59→10:06:02Z。
- **2026-12-21（UTC），`f55fe68`（交接：C# 放带自定义内容的录像，和 `deb48bf` 同一次推送）在 GitHub Actions 上红两处**
  （第 119 次运行，run id 50774056675）：**Windows 列** 09:51:06→09:55:15Z，红在 `C# client against real servers` 那一步 ——
  `TestCSharpClientPlaysARecordedReplay` 期望 `hash=0x98414ea806ef047 `（`%x`，15 位），C# 打的是 `0x098414ea806ef047`（`{5:x16}`）：
  这一局带自定义规则，终局哈希最高一位恰好是 0，以前跑过的局都不是；录像放得对（`verified=True`、`content=320`、`carved=6`）。
  `e174cbc` 改成 `%016x`。**闸表作业** 09:51:12→09:58:19Z，红在 `go test` 那一步：`TestMatchdRunsSeveralRoomsAtOnce` 里
  room 4 的 roomd `listen 127.0.0.1:43496: bind: address already in use`，`room 4 never opened`、两个人退出码 2 ——
  端口是 `testutil.FreePort` 给的（没重号），是被别的连接占了（§6 第 34 条），matchd 包 359.5 秒里只红这一条，和这一刀无关。
  其余绿：lint 09:51:18→09:51:40Z，Apple 09:56:07→09:58:09Z（排了 5 分钟机器），Linux 1 分 37 秒，wasm 33 秒；矩阵跳过。
  没重跑（重跑要用户点头；下一刀推送的运行再跑一遍）。
- **2026-12-21（UTC），`56ac439`（交接：Unity 场景里看录像的入口，和 `47ba797` 同一次推送）在 GitHub Actions 上全绿**（第 118 次运行，
  run id 50771366995）：闸表作业 09:35:42→09:48:49Z（13 分 7 秒），`go test` 那一步 09:36:20 起、到 09:42:05，matchd 329.8 /
  battled 65.4 / botworker 18.4 / taskqueue 18.9 秒；`-race` 到 09:43:38，worms 9.6 / battled 63.6 / taskqueue 19.4 / botworker 18.3 秒；
  闸表 45 条 09:43:50→09:48:44Z（4 分 54 秒），第 45 条 `bot-noise`：8,129 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、
  `0x7bcda9cf5eb5cd82` ≠ 稳态 `0x51fd4643534eb146`；lint 09:35:31→09:35:54Z，Apple 09:35:27→09:36:52Z（1 分 25 秒），Windows
  09:35:27→09:39:28Z（4 分 1 秒），Linux 1 分 17 秒，wasm 36 秒，矩阵 12 格 09:39:35→09:39:38Z。
- **2026-12-21（UTC），`f570b84`（交接：Unity 场景里戴装饰物，和 `2161a21` 同一次推送）在 GitHub Actions 上全绿**（第 117 次运行，
  run id 50768431765）：`native aarch64-apple-darwin` 这次排到了机器（09:18:47→09:21:07Z，2 分 20 秒）；`fmt + clippy + append-only content`
  09:18:51→09:19:11Z；闸表作业 09:18:52→09:33:19Z（14 分 27 秒），`go test` 那一步到 09:26:05，matchd 372.6 / battled 75.1 /
  botworker 24.3 / taskqueue 18.3 秒；`-race` 到 09:28:00，worms 10.6 / battled 71.2 / taskqueue 19.5 / botworker 21.0 秒；闸表 45 条
  09:28:18→09:33:14Z（4 分 56 秒），第 45 条 `bot-noise`：8,645 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、
  `0xbba7460a53a36588` ≠ 稳态 `0x64e68cf03546eea7`；Windows 列 09:18:47→09:22:03Z（3 分 16 秒）、Linux 1 分 16 秒、wasm 35 秒、
  矩阵 12 格 09:22:18→09:22:22Z 四列一致。
- **2026-12-21（UTC），`299dc0e`（交接：开发窗口里把每队戴着的画在头上，和 `f9ee4bb` 同一次推送）在 GitHub Actions 上红在
  Apple 列**（第 116 次运行，run id 50762880597）：`native aarch64-apple-darwin` 08:44:37→08:59:39Z 状态 cancelled，runner 名字
  是空的、**一步都没跑**（日志 blob 也不存在）—— macOS 的机器没排到，排了 15 分钟被平台取消，和代码无关。其余全绿：
  `fmt + clippy + append-only content` 08:44:45→08:45:06Z（fmt 补上之后第一次绿）；闸表作业 08:44:45→08:58:57Z（14 分 12 秒），
  `go test` 那一步到 08:51:52，matchd 366.2 / battled 73.4 / botworker 24.5 / taskqueue 18.0 秒；`-race` 那一步到 08:53:42，
  worms 10.1 / battled 68.9 / taskqueue 19.0 / botworker 20.3 秒，没有报告；闸表 45 条 08:54:00→08:58:54Z（4 分 54 秒），第 45 条
  `bot-noise`：8,531 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、`0xa6f2bbd7ff4b2b3a` ≠ 稳态 `0x7a484d39fbea4319`；
  Windows 列 08:44:40→08:49:14Z（4 分 34 秒）、Linux 112 秒、wasm 36 秒、矩阵作业跳过。没有重跑：下一次推送的运行会再排一次。
- **2026-12-21（UTC），`56ea810`（交接：录像里带上每个席位开局戴的，和 `4a7fbb1` 同一次推送）在 GitHub Actions 上红在 lint 作业**
  （第 115 次运行，run id 50759778255）：`fmt + clippy + append-only content` 08:24:59→08:25:13Z 红在 `Run cargo fmt --all --check`
  —— `4a7fbb1` 的 `crates/sim/src/replay.rs`、`crates/sim/tests/replay.rs`、`crates/sim-dev/src/replay_view.rs` 本机只跑了 clippy、
  没跑 `fmt --check`（`f9ee4bb` 补上；以后提交前先跑 `cargo fmt --all --check`）。其余：闸表作业 08:24:58→08:38:06Z（13 分 8 秒）绿；
  `go test` 那一步到 08:31:21，matchd 328.6 / battled 65.0 / botworker 18.1 / taskqueue 18.0 秒；`-race` 那一步到 08:32:57，
  worms 9.5 / battled 64.1 / taskqueue 19.4 / botworker 18.3 秒，没有报告；闸表 45 条 08:33:11→08:38:03Z（4 分 52 秒），第 45 条
  `bot-noise`：8,057 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、`0x5dc52e37cf1acf3a` ≠ 稳态 `0x05833999d01435b2`；
  Windows 列 08:24:56→08:29:31Z（4 分 35 秒）、Apple 110 秒、Linux 74 秒、wasm 41 秒、矩阵作业跳过。没有重跑：修法在下一刀里，
  下一刀的那次运行才是绿的。
- **2026-12-21（UTC），`30de1d8`（交接：戴着的装饰物带进房间，和 `48e2302` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，
  第 114 次运行，run id 50750055377）：闸表作业 07:18:27→07:32:17Z（13 分 50 秒）；`go test` 那一步到 07:25:07，matchd 342.9 /
  battled 75.1 / botworker 24.9 / taskqueue 18.9 秒；`-race` 那一步到 07:27:01，worms 9.2 / battled 70.2 / taskqueue 19.5 /
  botworker 20.5 秒，没有报告；闸表 45 条 07:27:17→07:32:14Z（4 分 57 秒），第 45 条 `bot-noise`：8,675 tick、席位 1 赢、
  `shaken c0=14 of 25 c1=17 of 23`、`0xbf44f9c60103144a` ≠ 稳态 `0xd1bb7df21fc08acd`；Windows 列 07:18:23→07:22:36Z（4 分 13 秒）、
  Apple 108 秒、Linux 111 秒、wasm 39 秒、fmt + clippy 20 秒、矩阵 5 秒。
- **2026-12-21（UTC），`be90f13`（交接：装饰物戴上，和 `679f40e` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，
  第 113 次运行，run id 50741987586）：闸表作业 06:19:40→06:33:41Z（14 分 1 秒）；`go test` 那一步到 06:26:24，matchd 341.6 /
  battled 76.6 / botworker 29.9 / taskqueue 18.9 秒；`-race` 那一步到 06:28:23，worms 9.2 / battled 72.7 / taskqueue 19.6 /
  botworker 21.4 秒，没有报告；闸表 45 条 06:28:39→06:33:38Z（4 分 59 秒），第 45 条 `bot-noise`：8,759 tick、席位 1 赢、
  `shaken c0=14 of 25 c1=17 of 23`、`0x108bc5f1fea4e1b3` ≠ 稳态 `0x398cc4f0f634fcc5`；Windows 列 06:19:35→06:24:32Z（4 分 57 秒）、
  Apple 140 秒、Linux 119 秒、wasm 37 秒、fmt + clippy 20 秒、矩阵 3 秒。
- **2026-12-21（UTC），`479b444`（交接：sim-dev 拿录像回来看，和 `995166a` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，
  第 112 次运行，run id 50738097627）：闸表作业 05:49:12→06:03:22Z（14 分 10 秒）；`go test` 那一步到 05:56:02，matchd 342.5 /
  battled 78.0 / botworker 26.2 / taskqueue 17.9 秒；`-race` 那一步到 05:58:03，worms 9.4 / battled 72.9 / taskqueue 19.4 /
  botworker 21.6 秒，没有报告；闸表 45 条 05:58:19→06:03:17Z（4 分 58 秒），第 45 条 `bot-noise`：8,705 tick、席位 1 赢、
  `shaken c0=14 of 25 c1=17 of 23`、`0x2d10330d754ae72d` ≠ 第 41 条的 `0x0f1f38b8966a35f1`；Windows 列 05:49:07→05:53:48Z（4 分 41 秒）、
  Apple 124 秒、Linux 121 秒、wasm 34 秒、fmt + clippy 20 秒、矩阵 3 秒。
- **2026-12-21（UTC），`1fd2892`（交接：C# 客户端读商城目录、买东西，和 `ba80f4b` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，
  第 111 次运行，run id 50735061677）：闸表作业 05:25:18→05:38:47Z（13 分 29 秒）；`go test` 那一步到 05:31:46，matchd 321.1 /
  battled 71.6 / botworker 23.9 / taskqueue 18.9 秒；`-race` 那一步到 05:33:33，worms 8.8 / battled 68.2 / taskqueue 19.6 /
  botworker 19.7 秒，没有报告；闸表 45 条 05:33:48→05:38:42Z（4 分 54 秒），第 45 条 `bot-noise`：8,411 tick、席位 1 赢、
  `shaken c0=14 of 25 c1=17 of 23`、`0x231e658909bb6979` ≠ 第 41 条的 `0x3da86366aa063e5b`；Windows 列 05:25:14→05:29:47Z（4 分 33 秒）、
  Apple 125 秒、Linux 116 秒、wasm 34 秒、fmt + clippy 21 秒、矩阵 4 秒。
- **2026-12-21（UTC），`9a793b8`（交接：商城目录接口 + 开发窗口里能看能买，和 `11357c4` 同一次推送）在 GitHub Actions 上全绿**
  （7 个作业，第 110 次运行，run id 50734034387）：闸表作业 05:17:15→05:31:17Z（14 分 02 秒）；`go test` 那一步到 05:24:02，
  matchd 345.7 / battled 78.1 / botworker 28.2 / taskqueue 18.9 秒；`-race` 那一步到 05:26:01，worms 9.3 / battled 71.9 /
  taskqueue 20.4 / botworker 21.3 秒，没有报告；闸表 45 条 05:26:17→05:31:15Z（4 分 58 秒），第 45 条 `bot-noise`：8,783 tick、
  席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、`0xa821f916151e7cbb` ≠ `0x2b28be4c11e1d003`；Windows 列 05:17:10→05:21:32Z（4 分 22 秒）、
  Apple 115 秒、Linux 74 秒、wasm 43 秒、fmt + clippy 19 秒、矩阵 3 秒。
- **2026-12-21（UTC），`bc79647`（交接：bot 的手抖接到联机，和 `a55fb90` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，
  第 109 次运行，run id 50730915097）：闸表作业 04:51:04→05:03:47Z（12 分 43 秒）；`go test` 那一步到 04:57:01，matchd 294.2 /
  battled 64.8 / botworker 18.4 / taskqueue 18.8 秒；`-race` 那一步到 04:58:37，worms 8.5 / battled 64.2 / taskqueue 18.9 /
  botworker 18.5 秒，没有报告；闸表 **45 条** 04:58:48→05:03:42Z（4 分 54 秒），第 45 条 `bot-noise` 在 Linux 上第一次跑：
  8,153 tick、席位 1 赢、`shaken c0=14 of 25 c1=17 of 23`、`0x11245438209c149a` ≠ 第 41 条的 `0xe5b2faa290eec34a`（本机是
  8,057 tick、14 / 17 炮、两个哈希也都不同 —— bot 的决策按墙钟预算走，机器不一样数就不一样，闸只要求"抖过"和"两局不同"）；
  Windows 列 04:50:52→04:55:21Z（4 分 29 秒）、Apple 107 秒、Linux 122 秒、wasm 35 秒、fmt + clippy 19 秒、矩阵 2 秒。
- **2026-12-21（UTC），`9bf2364`（交接：每局换一张图，和 `dd8e6b2` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，第 108 次
  运行，run id 50724710006）：闸表作业 03:58:02→04:10:49Z（12 分 47 秒）；`go test` 那一步到 04:04:04，matchd 301.7 /
  battled 72.5 / botworker 23.6 / taskqueue 18.6 秒；`-race` 那一步到 04:05:55，worms 8.9 / battled 68.6 / taskqueue 19.7 /
  botworker 20.2 秒，没有报告；闸表 44 条 04:06:10→04:10:47Z（4 分 37 秒）；Windows 列 03:57:58→04:03:05Z（5 分 07 秒）、
  Apple 108 秒、Linux 95 秒、wasm 39 秒、fmt + clippy 22 秒、矩阵 3 秒。
- **2026-12-21（UTC），`89f5549`（按负载挑的两条端到端改掉写死的期望）在 GitHub Actions 上全绿**（7 个作业，第 107 次
  运行，run id 50721288676）：闸表作业 03:27:53→03:39:25Z（11 分 32 秒）；`go test` 那一步 matchd 250.7 / battled 64.1 /
  botworker 18.1 / taskqueue 18.1 秒；`-race` 那一步 worms 8.2 / battled 63.1 / taskqueue 19.5 / botworker 18.2 秒，没有报告；
  Windows 列 03:27:33→03:31:55Z、Apple 115 秒、Linux 124 秒、wasm 32 秒、fmt + clippy 17 秒、矩阵 2 秒。
- **2026-12-21（UTC），`48e6fa7`（交接：配对窗口的旗子）在 GitHub Actions 上红**（第 106 次运行，run id 50719020391）：
  闸表作业 03:08:39→03:13:52Z，红在 `go test` 那一步的 `TestMatchdSpreadsRoomsAcrossBattlesAndSkipsADeadOne` —— 它写死
  "第一局在 B、第二局在 A"，可按负载挑先看整机 CPU 的十分位，两个真 battled 各自采样（11% 和 8%），第一局合法地开在了 A 上；
  其余 6 个作业全绿。和 `48e6fa7` 的改动无关（第 104 次同一个测试、同一个原因）。修法见 §5「按负载挑的两条端到端改掉写死的期望」。
- **2026-12-21（UTC），`8bb5cee`（交接：按等级分凑人）在 GitHub Actions 上全绿**（7 个作业，第 105 次
  运行，run id 50718537146）：闸表作业 03:04:25→03:16:41Z（12 分 16 秒）；`go test` 那一步 matchd 269.3 / battled 72.8 /
  botworker 23.7 / taskqueue 17.4 秒；`-race` 那一步 worms 8.9 / battled 68.6 / taskqueue 19.3 / botworker 19.9 秒，没有报告；
  Windows 列 03:04:21→03:09:03Z、Apple 87 秒、Linux 100 秒、wasm 32 秒、fmt + clippy 23 秒、矩阵 3 秒。
- **2026-12-21（UTC），`1c1a68e`（交接：等级分的两条端到端）在 GitHub Actions 上红**（第 104 次运行，run id 50715822924）：
  闸表作业 02:40:01→02:45:12Z，红在 `go test` 那一步的 `TestMatchdSpreadsRoomsAcrossBattlesAndSkipsADeadOne`（同第 106 次：
  期望依赖了两个真 battled 的 CPU 采样一样忙）；其余 6 个作业全绿。纯文档提交，和改动无关。
- **2026-12-21（UTC），`0369677`（C# 客户端放录像）在 GitHub Actions 上全绿**（7 个作业，第 103 次
  运行，run id 50715377874）：闸表作业 02:36:03→02:47:18Z（11 分 15 秒）；`go test` 那一步 matchd 235.8 / battled 66.5 /
  botworker 19.4 / taskqueue 18.4 秒；`-race` 那一步 worms 8.4 / battled 64.2 / taskqueue 19.5 / botworker 18.5 秒，没有报告；
  Windows 列 02:36:00→02:40:30Z（`TestCSharpClientPlaysARecordedReplay` 在这一列过，13.6 秒）、Apple 120 秒、wasm 37 秒、
  Linux 87 秒、fmt + clippy 20 秒、矩阵 3 秒。
- **2026-12-21（UTC），`1d25bac`（连上了却不说 Ready 的人 + 交接）在 GitHub Actions 上全绿**（7 个作业，第 102 次
  运行，run id 50713375394）：闸表作业 02:18:49→02:30:04Z（11 分 15 秒）；`go test` 那一步 matchd 233.9 / battled 65.9 /
  botworker 18.7 / taskqueue 18.3 秒；`-race` 那一步 worms 8.4 / battled 64.5 / taskqueue 19.7 / botworker 18.6 秒，没有报告；
  Windows 列 02:18:46→02:23:00Z、Apple 143 秒、wasm 31 秒、Linux 96 秒、fmt + clippy 24 秒、矩阵 3 秒。
- **2026-12-21（UTC），`81665ac`（C# 客户端问战绩、拿录像 + 交接）在 GitHub Actions 上全绿**（7 个作业，第 101 次
  运行，run id 50712387562）：闸表作业 02:10:34→02:22:52Z（12 分 18 秒）；`go test` 那一步 matchd 259.3 / battled 77.2 /
  botworker 25.6 / taskqueue 18.6 秒；`-race` 那一步 worms 9.9 / battled 71.4 / taskqueue 19.7 / botworker 22.9 秒，没有报告；
  Windows 列 02:10:29→02:14:35Z（替身 apid 那条 C# 测试 `TestCSharpClientListsMatchesAndFetchesAReplay` 在这一列第一次过，
  9.6 秒）、Apple 100 秒、wasm 37 秒、Linux 112 秒、fmt + clippy 22 秒、矩阵 3 秒。
- **2026-12-21（UTC），`e7dda4f`（battled 那边的开局前交接端到端 + 交接）在 GitHub Actions 上全绿**（7 个作业，第 100 次
  运行，run id 50710414295）：闸表作业 01:53:17→02:04:11Z（10 分 54 秒）；`go test` 那一步 matchd 218.9 / battled 64.3 /
  botworker 18.4 / taskqueue 18.7 秒；`-race` 那一步 worms 8.3 / battled 63.2 / taskqueue 19.3 / botworker 18.1 秒，没有报告；
  Windows 列 01:53:14→01:57:01Z、Apple 117 秒、wasm 33 秒、Linux 124 秒、fmt + clippy 23 秒、矩阵 3 秒。
- **2026-12-21（UTC），`1e29355`（排到了席位却不来的人 + 交接）在 GitHub Actions 上全绿**（7 个作业，第 99 次
  运行，run id 50710133084）：闸表作业 01:50:47→02:02:43Z（11 分 56 秒）；`go test` 那一步 matchd 248.3 / battled 71.0 /
  botworker 29.4 / taskqueue 18.4 秒；`-race` 那一步 worms 9.4 / battled 66.2 / taskqueue 19.4 / botworker 20.7 秒，没有报告；
  Windows 列 01:50:41→01:53:34Z、Apple 92 秒、wasm 40 秒、Linux 121 秒、fmt + clippy 22 秒、矩阵 2 秒。
- **2026-12-21（UTC），`c7cc546`（录像目录的留量 `-record-keep` + 交接）在 GitHub Actions 上全绿**（7 个作业，第 98 次
  运行）：闸表作业 01:11:46→01:23:10Z（11 分 24 秒）；`go test` 那一步 matchd 222.2 / battled 70.7 / botworker 28.4 /
  taskqueue 18.2 秒；`-race` 那一步 worms 9.3 / battled 66.5 / taskqueue 19.5 / botworker 24.8 秒，没有报告；Windows 列
  01:11:41→01:15:24Z、Apple 128 秒、wasm 36 秒、Linux 118 秒、fmt + clippy 20 秒、矩阵 5 秒。
- **2026-12-21（UTC），`182c419`（roomcli 取录像 + battled 探活测试先开一局 + 交接）在 GitHub Actions 上全绿**（7 个作业，第 97 次
  运行，run id 50704377052）：闸表作业 00:59:00→01:09:49Z（10 分 49 秒）；`go test` 那一步 matchd 202.4 / battled 61.8 / botworker 23.4 /
  taskqueue 18.3 秒；`-race` 那一步 worms 8.8 / battled 59.9 / taskqueue 19.1 / botworker 19.5 秒，没有报告；Windows 列 00:58:57→01:03:10Z、
  Apple 93 秒、wasm 36 秒、Linux 101 秒、fmt + clippy 19 秒、矩阵 2 秒。第 96 次运行红的那条（battled 探活）这次绿。
- **2026-12-21（UTC），`7eac825`（matchd / battled 的 `GET /v1/health`）在 GitHub Actions 上红**：闸表作业（run id 50703113036，第 96 次运行）
  00:46:59→00:51:24Z，红在 `go test` 那一步只有一处：`hosts/battled` 的 `TestHealthAnswersWithoutACredential` 0.97 秒后
  "GET /v1/health while draining: … connect: connection refused" —— 没有局的时候 drain 没有要等的，`POST /v1/shutdown` 一回来进程就退，
  探活比退出慢就红（本机 2.0 秒绿是赛跑赢了；matchd 那条同一套写法第一次跑就撞上了，当时只修了 matchd）。`-race` 那一步没跑。
  其余 6 个作业全绿（Windows 00:46:56→00:49:42Z、Apple 119 秒、wasm 32 秒、Linux 112 秒、fmt + clippy 22 秒、矩阵 2 秒）。修法见 §5
  「matchd / battled 的 `GET /v1/health`」（`ef5b310`：先开一局、宽限 5 秒）。
- **2026-12-21（UTC），`1bf7c0d`（录像接口 + 拿空端口第二版）在 GitHub Actions 上全绿**（7 个作业，第 95 次运行，run id 50701897439）：
  闸表作业 00:36:19→00:46:23Z（10 分 04 秒）；`go test` 那一步 matchd 180.2 / battled 54.8 / botworker 18.7 / taskqueue 18.3 秒；
  `-race` 那一步 worms 8.4 / battled 53.2 / taskqueue 18.8 / botworker 18.6 秒，没有报告；Windows 列 00:36:04→00:40:10Z、Apple 132 秒、
  wasm 36 秒、Linux 77 秒、fmt + clippy 21 秒、矩阵 2 秒。
- **2026-12-21（UTC），`2e01c94`（测试拿空端口：一批一起绑）在 GitHub Actions 上红**：闸表作业（run id 50699142213，第 94 次运行）
  00:11:15→00:15:32Z，红在 `go test` 那一步，两处：`hosts/internal/testutil` 的 `TestFreePortHandsOutDistinctPorts` 第 77 次又拿到给过的号
  （35091）；`hosts/botworker` 的 `TestAnotherWorkerTakesOverTheTasksTheFirstOneCouldNotStart` 92 秒后"timed out waiting for battled's control
  port"，battled 的日志 `listen 127.0.0.1:38319: bind: address already in use` —— 同一个原因：一批只剩一个时再绑的那个就是刚给出去的号。
  修法改成"给过的号记着、再发回来就不要"（见 §5「测试拿空端口的拿法」）。其余 6 个作业全绿（Windows 00:11:11→00:14:07Z、Apple 144 秒、wasm 38 秒、
  Linux 122 秒、fmt + clippy 21 秒、矩阵 4 秒）。
- **2026-12-21（UTC），`89c8ef5`（gated / apid 的 `GET /v1/health`）在 GitHub Actions 上全绿**（7 个作业，第 93 次运行，run id 50698746154）：
  闸表作业 00:07:53→00:18:03Z（10 分 10 秒）；`go test` 那一步 matchd 178.5 / battled 53.8 / botworker 18.4 / taskqueue 18.2 秒；`-race`
  那一步 worms 8.4 / battled 52.9 / taskqueue 18.7 / botworker 18.4 秒，没有报告；Windows 列 00:07:40→00:11:48Z、Apple 100 秒、wasm 38 秒、
  Linux 96 秒、fmt + clippy 20 秒。
- **2026-12-21（UTC），`611e26f`（交接，只改文档）在 GitHub Actions 上全绿**（7 个作业，第 92 次运行，run id 50698008011）：闸表作业
  00:00:49→00:11:50Z（11 分 01 秒）；`go test` 那一步 matchd 204.1（到目前最长的一次）/ battled 63.2 / botworker 25.1 / taskqueue 18.9 秒；
  `-race` 那一步 worms 9.2 / battled 58.6 / taskqueue 20.0 / botworker 20.9 秒，没有报告；Windows 列 00:00:44→00:04:29Z、Apple 124 秒、
  wasm 29 秒、Linux 76 秒、fmt + clippy 24 秒。第 91 次红的那个拿端口的撞号这次没撞上（同一份代码，概率性的）。
- **2026-12-20（UTC；本机已是 12-21），`b5ceb2b`（matchd 的 `GET /v1/status`）在 GitHub Actions 上红**：闸表作业（run id 50697559574，
  第 91 次运行）23:56:17→00:00:39Z，红在 `go test` 那一步 —— battled 的 `TestABattleThatIsDrainingRefusesStartBattleOverGRPC` 16.7 秒后
  "battled's control port never answered"，它的日志 `listen 127.0.0.1:45177 (game) 127.0.0.1:45177 (control)` +
  `bind: address already in use`：game 和 control 拿到了同一个端口。和这一刀的改动无关（它只碰 matchd），是测试拿空端口的拿法
  在 Linux 上连着两次拿到了同一个号（§6 第 34 条；修法见 §5「测试拿空端口的拿法」）；其余 6 个作业全绿。
- **2026-12-20（UTC；本机已是 12-21），`75b34ea`（gRPC 的 `ListRooms` 带 `load`）在 GitHub Actions 上全绿**
  （7 个作业，第 90 次运行，run id 50696818775）：闸表作业 23:48:36→23:59:22Z（10 分 46 秒）；`go test` 那一步 matchd 194.0（多了两条假的
  gRPC 服务端的测试，本机不到 1 秒；CI 上的数还是在 182–194 之间浮动）/ battled 62.6 / botworker 24.4 / taskqueue 18.5 秒；`-race` 那一步
  worms 9.3 / battled 58.4 / taskqueue 19.6 / botworker 20.9 秒，没有报告；Windows 列 23:48:31→23:52:20Z、Apple 119 秒、wasm 34 秒、
  Linux 99 秒、fmt + clippy 19 秒。
- **2026-12-20（UTC；本机已是 12-21），`41aba3b`（几个局同时开在一个 battled 上的端到端测试）在 GitHub Actions 上全绿**
  （7 个作业，第 89 次运行，run id 50696299290）：闸表作业 23:43:16→23:54:01Z（10 分 45 秒）；`go test` 那一步 matchd 188.9 / battled 60.2 /
  botworker 24.2 / taskqueue 18.2 秒；`-race` 那一步 worms 8.9 / battled 57.4 / taskqueue 19.4 / botworker 20.2 秒，没有报告；Windows 列
  23:43:08→23:45:54Z、Apple 111 秒、wasm 34 秒、Linux 122 秒、fmt + clippy 18 秒。matchd 比 86–88 次多了一条 10.7 秒（本机）的测试，
  但 CI 上那几个数在 182–190 秒之间浮动，看不出来。
- **2026-12-20（UTC；本机已是 12-21），`6fb263f`（几个局同时开、同时收的端到端测试）在 GitHub Actions 上全绿**
  （7 个作业，第 88 次运行，run id 50695320829）：闸表作业 23:33:24→23:44:13Z（10 分 49 秒）；`go test` 那一步 matchd 189.6 / battled 63.4 /
  botworker 22.2 / taskqueue 18.5 秒；`-race` 那一步 worms 9.3 / battled 59.5 / taskqueue 19.9 / botworker 21.1 秒，没有报告；Windows 列
  23:33:20→23:37:41Z、Apple 129 秒、wasm 37 秒、Linux 144 秒、fmt + clippy 20 秒。
- **2026-12-20（UTC；本机已是 12-21），`30f3f07`（战绩接口 `GET /v1/matches`）在 GitHub Actions 上全绿**
  （7 个作业，第 87 次运行，run id 50693488657）：闸表作业 23:15:42→23:26:25Z（10 分 43 秒）；`go test` 那一步 matchd 182.7 / battled 62.6 /
  botworker 25.3 / taskqueue 18.7 秒；`-race` 那一步 worms 9.6 / battled 59.2 / taskqueue 19.3 / botworker 21.2 秒，没有报告；Windows 列
  23:15:37→23:18:22Z、Apple 144 秒、wasm 36 秒、Linux 118 秒、fmt + clippy 22 秒。
- **2026-12-20（UTC；本机已是 12-21），`61b0a82`（交接）在 GitHub Actions 上全绿**
  （7 个作业，第 86 次运行，run id 50692243060）：闸表作业 23:03:40→23:14:34Z（10 分 54 秒）；`go test` 那一步 matchd 186.4 / battled 63.6 /
  botworker 27.8 / taskqueue 18.9 秒；`-race` 那一步 worms 9.2 / battled 60.0 / taskqueue 19.6 / botworker 21.6 秒，没有报告；Windows 列
  23:03:36→23:07:11Z、Apple 122 秒、wasm 33 秒、Linux 74 秒、fmt + clippy 23 秒。
- **2026-12-20（UTC；本机已是 12-21），`db7175b`（排队带上协议版本，闸表 43 → 44 条）在 GitHub Actions 上全绿**
  （7 个作业，第 85 次运行，run id 50690996704）：闸表作业 22:51:18→23:01:24Z（10 分 06 秒；闸表本身 22:56:48→23:01:22Z，4 分 34 秒，
  第 44 条 `match-bad-version` 在 Linux 上第一次跑）；`go test` 那一步 matchd 171.9 / battled 56.1 / botworker 20.1 / taskqueue 18.2 秒；
  `-race` 那一步 worms 8.7 / battled 54.3 / taskqueue 19.1 / botworker 19.4 秒，没有报告；Windows 列 22:51:14→22:55:41Z、Apple 83 秒、
  wasm 31 秒、Linux 112 秒、fmt + clippy 17 秒。
- **2026-12-20（UTC；本机已是 12-21），`e1042ba` + `6782e89`（按负载挑看机器忙不忙；交接）在 GitHub Actions 上全绿**
  （7 个作业，第 84 次运行，run id 50687960233）：闸表作业 22:21:59→22:31:49Z（9 分 50 秒）；`go test` 那一步 matchd 165.8 / battled 54.2
  （多了三条 CPU 的测试，`getrusage` 那条在 Linux 上第一次真跑）/ botworker 19.0 / taskqueue 18.4 秒；`-race` 那一步 worms 8.5 / battled 52.4 /
  taskqueue 18.9 / botworker 18.8 秒，没有报告；Windows 列 22:21:55→22:25:35Z、Apple 113 秒、wasm 38 秒、Linux 90 秒、fmt + clippy 20 秒。
- **2026-12-20（UTC；本机已是 12-21），`48c1abb`（matchd 向 gated / apid 的请求带超时）在 GitHub Actions 上全绿**
  （7 个作业，第 83 次运行，run id 50686178279）：闸表作业 22:05:37→22:15:35Z（9 分 58 秒）；`go test` 那一步 matchd 172.5 / battled 52.2 /
  botworker 20.0 / taskqueue 18.2 秒；`-race` 那一步 worms 8.8 / battled 50.0 / taskqueue 18.6 / botworker 19.5 秒，没有报告；Windows 列
  22:05:33→22:10:21Z、Apple 85 秒、wasm 39 秒、Linux 124 秒、fmt + clippy 22 秒。
- **2026-12-20（UTC；本机已是 12-21），`2b2ab32`（matchd 优雅收场：Ctrl-C / `POST /v1/shutdown` 之后不再撮合，开着的 roomd 打完才退）在 GitHub Actions 上全绿**
  （7 个作业，第 82 次运行，run id 50685116555）：闸表作业 21:55:21→22:05:26Z（10 分 05 秒）；`go test` 那一步 matchd 174.3（比第 81 次多 24 秒，
  和三条新测试的本机耗时对得上：`TestMatchdDrainsBeforeItExits` 13.0 + `TestMatchdAbortsRoomsThatOutliveTheShutdownGrace` 10.8 + Windows 上跳过的
  `TestSIGTERMDrainsMatchdBeforeItExits`；CI 这一步不带 `-v`，看不到测试名，所以"SIGTERM 那条在 Linux 上跑了"是从这 24 秒推的）/ battled 52.2 /
  botworker 19.9 / taskqueue 18.4 / roomutil 0.6 / worms 6.6 秒；`-race` 那一步 worms 8.7 / battled 50.3 / taskqueue 19.3 / botworker 19.6 秒，没有报告；
  Windows 列 21:55:18→21:58:55Z、Apple 134 秒、wasm 40 秒、Linux 115 秒、fmt + clippy 24 秒。
- **2026-12-20（UTC；本机已是 12-21），`b4acf41`（结算卡住时收场不挂：battled 叫停之后再等一个宽限就走，结算的 POST 带 5 秒超时）在 GitHub Actions 上全绿**
  （7 个作业，第 81 次运行，run id 50683060466）：闸表作业 21:35:30→21:45:14Z（9 分 44 秒）；`go test` 那一步 matchd 150.3 / battled 52.4（多了
  `TestBattledExitsWhenASettleNeverAnswers`）/ botworker 20.0 / taskqueue 18.4 / roomutil 0.6（多了 `TestPostOutcomeGivesUpOnAnAnswerThatNeverComes`）/
  worms 6.8 秒；`-race` 那一步 worms 8.8 / battled 50.2 / taskqueue 19.0 / botworker 19.6 秒，没有报告；Windows 列 21:35:25→21:39:39Z、
  Apple 112 秒、wasm 34 秒、Linux 121 秒、fmt + clippy 19 秒。
- **2026-12-20（UTC；本机已是 12-21），`5b32b81`（第 76–79 次运行的交接；CI 的 `-race` 那一步带上 botworker）在 GitHub Actions 上全绿**
  （7 个作业，第 80 次运行，run id 50681965167）：闸表作业 21:25:21→21:34:49Z（9 分 28 秒）；`go test` 那一步 matchd 149.1 / battled 46.2（比第 79 次
  多 14 秒：`TestAResumedClientIsLetBackInWhileBattledIsDraining` 在 Linux 上跑了）/ botworker 20.1 / taskqueue 17.9 秒；`-race` 那一步第一次带
  botworker：worms 8.9 / battled 44.6 / taskqueue 19.6 / botworker 19.4 秒，没有报告；Windows 列 21:25:17→21:29:03Z、Apple 118 秒、wasm 36 秒、
  Linux 122 秒、fmt + clippy 22 秒。
- **2026-12-20（UTC；本机已是 12-21），`ae1f410`（拉不起 bot 的 botworker 让开一个 claim-after + 进程级的接手测试）在 GitHub Actions 上全绿**
  （7 个作业，第 79 次运行，run id 50680786012）：闸表作业 21:14:18→21:23:18Z（9 分 00 秒）；`go test` 那一步 matchd 141.5 / battled 32.3 / botworker 18.3
  （三条队列测试，接手那条在 CI 上也在 15 秒内换到手）/ taskqueue 18.8 / worms 6.5 秒；`-race` 那一步 worms 8.3 / battled 29.4 / taskqueue 18.4 秒，没有报告；
  econ-pairs 14 条全红；Windows 列 21:14:15→21:19:19Z、Apple 135 秒、wasm 36 秒、Linux 100 秒、fmt + clippy 22 秒。
- **2026-12-20（UTC；本机已是 12-21），`fffb549`（带 `-ticket-key` 的房间走队列的端到端）在 GitHub Actions 上全绿**（7 个作业，第 78 次运行，
  run id 50679554853）：闸表作业 21:03:01→21:12:12Z（9 分 11 秒）；`go test` 那一步 matchd 145.1 / battled 33.0 / botworker 11.9（多了一条）/ taskqueue 17.4 /
  testredis 1.7 / worms 6.7 秒；`-race` 那一步 worms 8.7 / battled 31.1 / taskqueue 18.6 秒，没有报告；econ-pairs 14 条全红；Windows 列 21:02:57→21:07:26Z、
  Apple 118 秒、wasm 35 秒、Linux 110 秒、fmt + clippy 18 秒。
- **2026-12-20（UTC；本机已是 12-21），`72e74b1`（要 Redis 的测试在 CI 里用一台真的 Redis）在 GitHub Actions 上全绿**（7 个作业，第 77 次运行，
  run id 50678621018）：闸表作业 20:54:07→21:03:03Z（8 分 56 秒）；**`go test` 那一步五个用 Redis 的包在真的 `redis:7-alpine` 上全绿** ——
  matchd 143.0 / battled 32.0 / taskqueue 18.1 / botworker 5.6 / testredis 1.7 秒；`-race` 那一步 battled 29.9 / taskqueue 18.4 秒；econ-pairs 那一步绿；
  Windows 列 20:54:03→20:58:10Z、Apple 118 秒、wasm 42 秒、Linux 76 秒、fmt + clippy 22 秒。
- **2026-12-20（UTC；本机已是 12-21），`f8fbfa3`（第 72–75 次运行的交接，和 `34d0498` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，第 76 次运行，
  run id 50677382153）：闸表作业 20:42:08→20:51:39Z（9 分 31 秒）；`go test` 那一步 matchd 154.9 / battled 37.0（多了两条信号的测试）/ botworker 7.3 /
  taskqueue 17.5 / worms 7.1 秒；`-race` 那一步 worms 9.3 / battled 33.6 / taskqueue 18.6 秒，没有报告；econ-pairs 14 条全红；Windows 列 3 分 01 秒、
  Apple 79 秒、wasm 32 秒、Linux 123 秒、fmt + clippy 21 秒。
- **2026-12-20（UTC；本机已是 12-21），`f2eeca8`（上面那条竞争的修法）在 GitHub Actions 上全绿**（7 个作业，第 75 次运行，
  run id 50676112895）：闸表作业 20:30:01→20:38:47Z（8 分 46 秒）；`-race` 那一步 worms 8.4 / battled 18.1 / taskqueue 18.6 秒，
  没有报告；**econ-pairs 14 条全红（13 秒），E8 红在"a win against a bot moved MMR"**；闸表 20:34:18→20:38:44Z；Windows 列
  20:29:58→20:34:10Z、wasm 31 秒、fmt + clippy 21 秒、Linux 77 秒、Apple 114 秒。
- **2026-12-20（UTC；本机已是 12-21），`6e6f25f`（`BeginAsync` 的交接，和 `55c2065` 同一次推送）在 GitHub Actions 上
  全绿**（7 个作业，第 67 次运行，run id 50667747834，第 1 次尝试就绿）：闸表作业 19:10:34→19:18:00Z（**7 分 26 秒**），**43 条**
  全过（23 绿 + 20 必须红；闸表本身到 19:17:58Z）；`go test` 那一步 `hosts/matchd` 130.9 秒、`hosts/internal/taskqueue` 17.5 秒、
  `hosts/battled` 18.3 秒、`worms` 6.6 秒、`hosts/botworker` 5.4 秒、`hosts/apid` 0.5 秒、`svc/econ` 0.24 秒、`hosts/gated` 0.1 秒、
  `core/wire` 0.065 秒、`hosts/internal/roomutil` 0.011 秒；fmt + clippy 19:10:24→19:10:46Z、Linux 原生列 19:10:24→19:12:19、
  Windows 19:10:20→19:12:57、wasm 19:10:24→19:10:56、Apple 19:10:20→19:11:47、矩阵作业 19:13:04→19:13:08 —— 整次约 7 分半。
  这次推送同样只动了 C# 文件和 `csharp_test.go`。**从下一次推送起 CI 的 Windows 列跑 C# 那几条**（`ci.yml`，见下面一段交接）。
- **2026-12-20（UTC；本机已是 12-21），`358dc22`（Unity 场景里的壳：`OnlineSession` + 三个 MonoBehaviour + 地形改动事件的交接，
  和 `de50080` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，第 66 次运行，run id 50666968797，第 1 次尝试就绿）：闸表作业
  19:03:20→19:11:12Z（**7 分 52 秒**），**43 条**全过（23 绿 + 20 必须红；闸表本身到 19:11:08Z）；`go test` 那一步 `hosts/matchd`
  140.2 秒、`hosts/internal/taskqueue` 17.5 秒、`hosts/battled` 21.4 秒、`hosts/botworker` 6.3 秒、`worms` 6.8 秒、`svc/econ` 1.0 秒、
  `hosts/apid` 0.5 秒、`hosts/gated` 0.2 秒、`core/wire` 0.07 秒、`hosts/internal/roomutil` 0.009 秒；fmt + clippy 19:03:21→19:03:42Z、
  Linux 原生列 19:03:19→19:04:35、Windows 19:03:16→19:05:44、wasm 19:03:20→19:03:53、Apple 19:03:17→19:05:02、矩阵作业
  19:05:51→19:05:55 —— 整次约 8 分钟。这次推送的改动只在 C# 文件和 `csharp_test.go`（CI 不跑 C# 那几条），闸表的数字和第 64 次
  在同一个范围里。
- **2026-12-20（UTC；本机已是 12-21），`77d1f4c`（两个 C# 客户端对打 + `Bye` 之后再收半秒自报的交接，和 `c95dbff`
  同一次推送）在 GitHub Actions 上全绿**（7 个作业，第 64 次运行，run id 50664262135，第 1 次尝试就绿）：闸表作业
  18:37:50→18:45:37Z（**7 分 47 秒**），**43 条**全过（23 绿 + 20 必须红；闸表本身 18:41:07→18:45:33Z，4 分 26 秒，
  其余是编 Rust 那几列）；`go test` 那一步 `hosts/matchd` 142.6 秒、`hosts/internal/taskqueue` 17.6 秒、`hosts/battled`
  23.3 秒、`hosts/botworker` 7.0 秒、`worms` 7.0 秒、`svc/econ` 0.5 秒、`hosts/apid` 0.6 秒、`hosts/gated` 0.2 秒、
  `core/wire` 0.1 秒、`hosts/internal/roomutil` 0.012 秒；fmt + clippy 18:37:49→18:38:10Z、Linux 原生列
  18:37:49→18:39:43、Windows 18:37:46→18:40:35、wasm 18:37:49→18:38:24、Apple 18:37:46→18:39:35、矩阵作业
  18:40:43→18:40:47 —— 整次约 8 分钟。`core.settleReports` 那 500 ms 在闸表里没有拖慢任何一条（闸表比第 63 次
  还快 3 秒，噪声范围内）。
- **2026-12-20，`796cf54`（C# 重连那一半的交接，和 `1d9b1dc` 同一次推送）在 GitHub Actions 上没有全绿**（第 62 次运行，
  run id 50659780737）：闸表作业红在 `go test` 那一步，`hosts/battled` 的 `TestABattleThatIsDrainingRefusesStartBattleOverGRPC`：
  `AbortBattle room 7 while draining: rpc error: code = Unavailable desc = error reading from server: EOF aborted=false, want aborted`
  （17:57:44Z，作业 17:56:33→17:59:54Z 就停了）。其余 6 个作业绿。**和这次推送的改动无关**（它只改了 C# 文件、
  `csharp_test.go` 和文档；C# 那两条在 Ubuntu 上是跳过的）：那条测试的 `AbortBattle` 叫停的是最后一个局，局的 `OnDone`
  让 `drain` 立刻返回，`gs.Stop()` 抢在回包写出去之前掐了连接 —— 一条真竞态，Ubuntu 上跑得快才撞得上。修法见 §5
  「battled 收场时 gRPC 硬停的竞态」（`GracefulStop` + 5 秒兜底，一条确定性的红测试）；没有重跑 CI（重跑要用户点头），
  修好之后随下一次推送再跑。
- **2026-12-21，`03f91a1`（Unity 主循环接法的交接，和 `b8d9eec` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，
  第 61 次运行，run id 50658124805，第 1 次尝试就绿）：闸表作业 17:40:53→17:48:24Z（**7 分 31 秒**），**43 条**全过
  （23 绿 + 20 必须红）；`go test` 那一步 `hosts/matchd` 132.2 秒、`hosts/internal/taskqueue` 17.5 秒、`hosts/battled`
  18.3 秒、`hosts/botworker` 5.6 秒、`worms` 6.0 秒、`hosts/apid` 0.4 秒、`svc/econ` 0.3 秒、`hosts/gated` 0.1 秒、
  `core/wire` 0.07 秒、`hosts/internal/roomutil` 0.013 秒；fmt + clippy 17:40:54→17:41:18Z、Linux 原生列 17:40:53→17:42:41、
  Windows 17:40:50→17:43:33、wasm 17:40:54→17:41:29、Apple 17:40:50→17:42:28、矩阵作业 17:43:40→17:43:42 —— 第一个作业
  17:40:50 开跑、最后一个 17:48:24 结束，整次约 7 分半。
- **2026-12-20，`3af7545`（服务端数少报的哈希 + 第 43 条闸的交接，和 `40406d0` 同一次推送）在 GitHub Actions 上全绿**
  （7 个作业，第 60 次运行，run id 50657401003，第 1 次尝试就绿）：闸表作业 17:33:54→17:41:38Z（**7 分 44 秒**，43 条闸表
  第一次上 Ubuntu）；fmt + clippy 17:33:52→17:34:09Z、Linux 原生列 17:33:54→17:35:55、Windows 17:33:50→17:36:29、
  wasm 17:33:53→17:34:24、Apple 17:33:50→17:35:36、矩阵作业 17:36:35→17:36:37 —— 第一个作业 17:33:50 开跑、最后一个
  17:41:38 结束，整次约 7 分 48 秒。这一次闸表日志没有下载，逐条的数字没抄。
- **2026-12-21，`e961001`（Unity 客户端联机第一版的交接，和 `3d8abb5` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，
  第 59 次运行，run id 50655500847，第 1 次尝试就绿）：闸表作业 17:16:26→17:24:03Z（**7 分 37 秒**），**42 条**全过
  （22 绿 + 20 必须红；C# 那条冒烟在 Ubuntu 上是跳过的）；`go test` 那一步 `hosts/matchd` 142.6 秒、`hosts/battled`
  22.7 秒、`hosts/internal/taskqueue` 17.5 秒、`hosts/botworker` 7.1 秒、`worms` 6.0 秒、`hosts/apid` 0.6 秒、
  `hosts/gated` 0.1 秒、`svc/econ` 0.3 秒、`core/wire` 0.07 秒、`hosts/internal/roomutil` 0.011 秒；fmt + clippy 17:16:33→17:16:55Z、
  Linux 原生列 17:16:26→17:18:30、Windows 17:16:21→17:18:42、wasm 17:16:25→17:17:00、Apple 17:16:22→17:18:14、矩阵作业
  17:18:48→17:18:52 —— 第一个作业 17:16:21 开跑、最后一个 17:24:03 结束，整次约 7 分 42 秒。
- **2026-12-21，`a5d985b`（battle 按负载挑的交接，和 `b2079d6` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，
  第 58 次运行，run id 50653610217，第 1 次尝试就绿）：闸表作业 16:58:53→17:06:05Z（**7 分 12 秒**），**42 条**全过
  （22 绿 + 20 必须红）；`go test` 那一步 `hosts/matchd` 130.8 秒、`hosts/internal/taskqueue` 17.5 秒、`hosts/battled`
  17.8 秒、`worms` 5.9 秒、`hosts/botworker` 5.5 秒、`hosts/gated` 0.6 秒、`hosts/apid` 0.4 秒、`svc/econ` 0.2 秒、
  `core/wire` 0.05 秒、`hosts/internal/roomutil` 0.006 秒；fmt + clippy 16:58:53→16:59:12Z、Linux 原生列
  16:58:55→17:00:55、Windows 16:58:50→17:01:28、wasm 16:58:54→16:59:27、Apple 16:58:50→17:00:52、矩阵作业
  17:01:35→17:01:37 —— 第一个作业 16:58:50 开跑、最后一个 17:06:05 结束，整次约 7 分 15 秒。
- **2026-12-21，`f201dae`（battled 优雅收场的交接，和 `eaa0e02` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，
  第 57 次运行，run id 50652130691，第 1 次尝试就绿）：闸表作业 16:44:44→16:52:08Z（**7 分 24 秒**），**42 条**全过
  （22 绿 + 20 必须红）；`go test` 那一步 `hosts/matchd` 129.7 秒、`hosts/internal/taskqueue` 17.5 秒、`hosts/battled`
  20.0 秒（多了三条收场的端到端，上一刀 10.1 秒）、`hosts/botworker` 6.1 秒、`worms` 6.0 秒、`svc/econ` 0.5 秒、
  `hosts/apid` 0.5 秒、`hosts/gated` 0.1 秒、`core/wire` 0.1 秒、`hosts/internal/roomutil` 0.01 秒；fmt + clippy
  16:44:45→16:45:04Z、Linux 原生列 16:44:44→16:46:15、Windows 16:44:41→16:47:24、wasm 16:44:44→16:45:19、
  Apple 16:44:40→16:46:09、矩阵作业 16:47:30→16:47:33 —— 第一个作业 16:44:40 开跑、最后一个 16:52:08 结束，
  整次约 7 分半。
- **2026-12-21，`ac5e3d3`（几个 battle 进程的交接，和 `3bfbf65` 同一次推送）在 GitHub Actions 上全绿**
  （7 个作业，第 56 次运行，run id 50650563374，第 1 次尝试就绿）：闸表作业 16:30:28→16:37:34Z（**7 分 06 秒**），
  **42 条**全过（22 绿 + 20 必须红）；`go test` 那一步 `hosts/matchd` 122.9 秒（多了地址表那条端到端）、
  `hosts/internal/taskqueue` 17.5 秒、`hosts/battled` 10.1 秒、`hosts/botworker` 5.5 秒、`worms` 6.0 秒；
  fmt + clippy 16:30:14→16:30:36Z、Linux 原生列 16:30:14→16:32:14、Windows 16:30:09→16:33:01、
  wasm 16:30:14→16:30:47、Apple 16:30:10→16:32:03、矩阵作业 16:33:09→16:33:11 —— 第一个作业 16:30:09 开跑、
  最后一个 16:37:34 结束，整次约 7 分半。
- **2026-12-21，`dc05711`（`StartBattle` 换成 gRPC + 重连顶掉旧连接的交接，和 `747360e` 同一次推送）在 GitHub
  Actions 上全绿**（7 个作业，第 55 次运行，run id 50649236442，第 1 次尝试就绿）：闸表作业
  16:17:59→16:25:45Z（**7 分 46 秒**），**42 条**全过（22 绿 + 20 必须红），其中 `match-grace` 是第 54 次运行
  红的那条（"account 42 dropped at 162 and came back, nobody took the seat"）；`go test` 那一步 `hosts/matchd`
  116.5 秒（两条 battled 端到端 + 55 秒的 Redis 队列端到端）、`hosts/internal/taskqueue` 17.5 秒、
  `hosts/battled` 9.8 秒（多了 gRPC 那条）、`hosts/botworker` 6.0 秒、`worms` 6.0 秒（多了两条重连）、
  `svc/econ` 0.7 秒、`hosts/apid` 0.5 秒、`hosts/gated` 0.1 秒、`core/wire` 0.1 秒、`hosts/internal/roomutil`
  0.01 秒；fmt + clippy 16:18:00→16:18:20Z、Linux 原生列 16:17:59→16:19:13、Windows 16:17:56→16:20:43、
  wasm 16:18:07→16:19:10、Apple 16:17:55→16:19:47、矩阵作业 16:20:52→16:20:55 —— 第一个作业 16:17:55 开跑、
  最后一个 16:25:45 结束，整次约 8 分钟。
- **2026-12-20，`762a80e`（撮合队列放进 Redis 的交接，和 `bc6e9a3` 同一次推送）在 GitHub Actions 上
  红了一条**（7 个作业，第 54 次运行，run id 50647097982）：闸表作业 15:58:13→16:05:05Z（6 分 52 秒），
  **41 过 1 红** —— `match-grace`：`diverged=0 rejects=1`，日志里 `room 1: Reject SeatTaken to seat -1`
  在 `seat 0 resumed at tick 176` 之前 160 ms。原因：客户端断开后立刻重连，重连的 Hello 比旧连接的 EOF
  先被房间处理（两条连接各一个 goroutine，谁先把自己那件事排进房间的队列是调度说了算），旧连接还挂在
  席位上，所以回了一次 `SeatTaken`；客户端把它当可重试的，第二次才坐下。其余 6 个作业绿；`go test`
  那一步全绿（`hosts/matchd` 103.0 秒 —— 比 53 次的 60.6 秒多出一条 55 秒的端到端、`hosts/internal/taskqueue`
  17.5 秒、`hosts/battled` 8.4 秒、`hosts/botworker` 5.6 秒、`worms` 4.0 秒）。修在下一刀（§5 末尾
  「重连比旧连接的 EOF 先到」）：先红的测试 `worms/battle_test.go` `TestARejoinAheadOfTheOldConnectionsEOFTakesTheSeat`。
- **2026-12-20，`52f32aa`（bot 走 Redis Stream 的交接，和 `14d8a10` 同一次推送）在 GitHub Actions 上
  全绿**（7 个作业，第 53 次运行，run id 50643934307，第 1 次尝试就绿）：闸表作业
  15:28:37→15:35:29Z（**6 分 52 秒**），**42 条**全过（22 绿 + 20 必须红）；`go test` 那一步
  `hosts/matchd` 60.6 秒、`hosts/internal/taskqueue` 17.5 秒、`hosts/battled` 7.3 秒、`hosts/botworker`
  5.5 秒（它的端到端第一次在 Linux runner 上跑）、`worms` 4.1 秒、`hosts/apid` 0.8 秒、`svc/econ`
  0.3 秒、`core/wire` 0.1 秒、`hosts/gated` 0.1 秒、`hosts/internal/roomutil` 0.01 秒；fmt + clippy
  15:28:36→15:28:57Z、Linux 原生列 15:28:36→15:30:31、Windows 15:28:31→15:30:09、wasm 15:28:50→15:29:50、
  Apple 15:28:32→15:30:31、矩阵作业 15:30:39→15:30:42 —— 第一个作业 15:28:31 开跑、最后一个
  15:35:29 结束，整次约 7 分钟。
- **2026-12-20，`37f513c`（多房间的 battle 的交接，和 `887d15b` 同一次推送）在 GitHub Actions 上
  全绿**（7 个作业，第 52 次运行，run id 50637012548，第 1 次尝试就绿）：闸表作业
  14:23:48→14:29:54Z（**6 分 06 秒**），**42 条**全过（22 绿 + 20 必须红）；`go test` 那一步
  `hosts/matchd` 61.4 秒、`hosts/battled` 7.1 秒、`worms` 4.1 秒、`hosts/apid` 0.5 秒、`svc/econ`
  0.4 秒、`hosts/gated` 0.1 秒、`core/wire` 0.1 秒、`hosts/internal/roomutil` 0.02 秒；fmt + clippy
  14:23:47→14:24:07Z、Linux 原生列 14:23:47→14:25:36、Windows 14:23:43→14:26:03、wasm 14:23:47→14:24:28、
  Apple 14:23:44→14:25:51、矩阵作业 14:26:21→14:26:24 —— 第一个作业 14:23:43 开跑、最后一个
  14:29:54 结束，整次约 6 分钟。这份改动在本机没跑出一次全绿的闸表（§5 末尾），CI 上第一次就绿。
- **2026-12-18，`8ba3f21`（本机跑 PG 测试的交接，和对账定时跑的修复 `c271997` 同一次推送）在
  GitHub Actions 上全绿**（7 个作业，第 51 次运行，run id 50297621243，第 1 次尝试就绿）：闸表作业
  12:42:53→12:48:57Z（**6 分 04 秒**），**42 条**全过（22 绿 + 20 必须红），账号存储 = postgres；
  `go test` 那一步 `hosts/matchd` 53.5 秒（第 50 次红在它身上的 `TestReconcileLoopSettlesAndAbortsStuckBattles`
  这次绿了）、`worms` 1.1 秒、`hosts/apid` 0.7 秒、`svc/econ` 0.4 秒、`core/wire` 0.1 秒、`hosts/gated`
  0.1 秒；fmt + clippy 12:42:53→12:43:13Z、Linux 原生列 12:42:53→12:44:53、Windows 12:42:48→12:45:23、
  wasm 12:43:09→12:43:48、Apple 12:42:49→12:44:19、矩阵作业 12:45:31→12:45:34 —— 第一个作业
  12:42:48 开跑、最后一个 12:48:57 结束，整次约 6 分钟。
- **2026-12-18，`2702a85`（对账定时跑的交接，和 `4876434` 同一次推送）在 GitHub Actions 上红了一条**
  （第 50 次运行，run id 50293155211；推送后排队约 5 分钟）：闸表作业 12:15:11→12:17:09Z 红在 `go test`
  那一步，**只有一处**：`hosts/matchd` 的 `TestReconcileLoopSettlesAndAbortsStuckBattles` —— 它第一次在
  CI 里跑，apid 的日志里只有 `NO REPLAY`（定时跑的那一轮找不到录像）：链路里起 apid 时没有带
  `-record-dir`（只有 matchd 带了）。本机装上便携版 PG 后复现、修掉（`newChain` 给 apid 也带
  `-record-dir`；顺带修了断言：aborted 那一行的 `winner_seat` / `end_tick` 是空的，不能当数字读），
  本机重跑绿。其余 6 个作业绿，闸表那一步没跑到。修复随下一次推送（§5「本机跑 PG 测试」）。
- **2026-12-18，`364046a`（记第 47、48 次运行和用户定 `-reconcile-abort` 默认关的交接，只改文档）在
  GitHub Actions 上全绿**（7 个作业，第 49 次运行，第 1 次尝试就绿；推送后排队约 1 分钟）：闸表作业
  12:01:41→12:07:45Z（**6 分 04 秒**）；这一次只改文档，闸表日志没有下载，逐条的数字没抄；Linux
  原生列 12:01:48→12:03:28Z、Windows 12:01:37→12:04:15、wasm 12:01:41→12:02:15、Apple
  12:01:37→12:03:58、fmt + clippy 12:01:41→12:02:00、矩阵作业 12:04:23→12:04:26 —— 第一个作业
  12:01:37 开跑、最后一个 12:07:45 结束，整次约 6 分钟。下一次推送带着**对账定时跑**
  （`4876434`，§5）：它接线的端到端 `TestReconcileLoopSettlesAndAbortsStuckBattles` 是第一次在 CI 跑。
- **2026-12-18，`8de4418`（没录像的对局标 aborted 那一刀的交接，和修 SQL 引号的 `2241a9a`、`859edf1`
  同一次推送）在 GitHub Actions 上全绿**（7 个作业，第 48 次运行，第 1 次尝试就绿；推送后排队约
  1 分钟）：fmt + clippy 11:52:22→11:52:43Z；闸表作业 11:52:22→11:58:18Z（**5 分 56 秒**），**42 条**
  全过；`go test` 那一步 `hosts/matchd` 45.7 秒（端到端那条多了带 `-reconcile-abort` 的两遍对账，
  上次 31.1 秒）、`hosts/apid` 0.35 秒、`svc/econ` 0.39 秒 —— 对账和标 aborted 的 PG 那四条
  （`TestRunningBattles`、`TestReconciledBattleSettlesOnce`、`TestAbortedBattlePaysNothing`、
  `TestReconcileSettlesAStuckBattleFromItsReplay`）第一次全过，迁移 `006` 也过了；第 39 条 132 / 125 ms、
  想完落后 59 / 59 tick，1,831 tick，`moved c0=4 c1=1`，`0x64e68cf03546eea7`；第 41 条 131 / 115 ms、
  59 / 53 tick，1,831 tick（这一遍和第 39 条同一张图：两边算出的着法一样），`answered c0=5/1 c1=1/1`，
  `0x64e68cf03546eea7`；第 42 条 104 / 83 ms、47 / 35 tick，2,220 tick，`ropes c0=2 c1=0`，
  `0xf9ae3a1b4caa1944`；Linux 原生列 11:52:23→11:54:24Z、Windows →11:54:57、wasm
  11:52:21→11:53:01、Apple 11:52:19→11:54:25、矩阵作业 11:55:05→11:55:07 —— 第一个作业 11:52:18
  开跑、最后一个 11:58:18 结束，整次约 6 分钟。
- **2026-12-18，`41c7a92`（对账也找没结算的对局，和 `aa13daa` 同一次推送）在 GitHub Actions 上
  红了一条**（第 47 次运行，run id 50286017821）：推送后排队约 37 分钟（10:52→11:29Z，§6 第 24 条
  那种 runner 紧张）。闸表作业 11:29:57→11:31:26Z，红在 `go test` 那一步，**只有一处**：
  `econ.RunningBattles` 的 SQL 里 `status = running` 少了引号（`ERROR: column "running" does not exist
  (SQLSTATE 42703)`），连带红的是 `svc/econ` 的 `TestRunningBattles`、`TestReconciledBattleSettlesOnce`
  和 `hosts/matchd` 的 `TestReconcileSettlesAStuckBattleFromItsReplay`（走到第一次 `apid -reconcile`
  就退出 2）；其余全绿 —— `worms`、`hosts/apid`、`TestReplayYieldsTheRoomsFacts`、迁移都过了。本机
  没有 PG，这条 SQL 只在 CI 里够得着。修在 `2241a9a`，和 `859edf1`（标 aborted）、交接 `8de4418`
  同一次推送（第 48 次运行见上一条）。fmt + clippy 11:29:42→11:30:01Z、wasm 11:29:43→11:30:23、
  Linux 原生列 11:29:42→11:31:37、Windows →11:32:15、Apple 11:39:39→11:41:31、矩阵
  11:41:39→11:41:41。
- **2026-12-18，`12ee2b9`（结算重试的测试那一刀的交接，只改文档；和 `b9fa314` 同一次
  推送）在 GitHub Actions 上全绿**（7 个作业，第 45 次运行，第 1 次尝试就绿）：fmt + clippy
  09:55:22→09:55:44Z；闸表作业 09:55:23→10:01:03Z（**5 分 40 秒**），**42 条**全过；`go test`
  那一步 `hosts/matchd` 31.1 秒（多了两局重试的，上次 13.3 秒），`hosts/apid` 0.05 秒；第 39 条
  59 / 53 ms、想完落后 59 / 53 tick，1,831 tick，`moved c0=4 c1=1`，`0x64e68cf03546eea7`；第 41 条
  136 / 117 ms、65 / 53 tick，1,837 tick（这一遍和第 39 条不是同一张图：两个 roomd 各自随机），
  `answered c0=5/1 c1=1/1`，`0x0f1f38b8966a35f1`；第 42 条 108 / 92 ms、47 / 41 tick，2,226 tick，
  `ropes c0=2 c1=0`，`0x59cf48aa7a4899a2`；Linux 原生列 09:55:21→09:57:02Z（基线那一步
  09:56:52→09:56:58，16 胜 0 负、伤害 6400 对 380）、Windows →09:57:37、wasm
  09:55:31→09:55:59、Apple 10:00:20→10:03:00（别的作业 09:55 开跑，它晚了 5 分钟，像是在等
  runner）、矩阵作业 10:03:17→10:03:20 —— 第一个作业 09:55:18 开跑、最后一个 10:03:20 结束，
  整次约 8 分钟。
- **2026-12-18，`2f0c93e`（apid 的 HTTP 测试那一刀的交接，只改文档；和 `98087db` 同一次
  推送）在 GitHub Actions 上全绿**（7 个作业，第 44 次运行，第 1 次尝试就绿，没有排队）：fmt +
  clippy 09:18:19→09:18:37Z；闸表作业 09:18:28→09:23:50Z（**5 分 22 秒**），**42 条**全过；
  `go test` 那一步 `hosts/apid` 从"没有测试文件"变成 0.5 秒绿，`hosts/matchd` 13.3 秒；第 39 条
  84 / 78 ms、想完落后 35 / 35 tick，1,729 tick，`moved c0=4 c1=1`，`0x51fd4643534eb146`；第 41 条
  87 / 78 ms、41 / 35 tick，1,741 tick（这一遍和第 39 条不是同一张图：两个 roomd 各自随机），
  `answered c0=5/1 c1=1/1`，`0xe5b2faa290eec34a`；第 42 条 69 / 50 ms、0 tick，2,106 tick，
  `ropes c0=2 c1=0`，`0xd7e89bb89a6e7b4a`；Linux 原生列 09:18:21→09:20:19Z（基线那一步
  09:20:08→09:20:16，16 胜 0 负、伤害 6400 对 380）、Windows →09:20:59、wasm
  09:18:20→09:18:59、Apple 09:18:16→09:19:44、矩阵作业 09:21:05→09:21:09 —— 第一个作业
  09:18:16 开跑、最后一个 09:23:50 结束，整次约 5 分半。
- **2026-12-18，`e3818f2`（结算链路的端到端测试那一刀的交接，只改文档；和 `c29cc2f` 同一次
  推送）在 GitHub Actions 上全绿**（7 个作业，第 43 次运行，第 1 次尝试就绿，没有排队）：fmt +
  clippy 08:59:46→09:00:02Z；闸表作业 08:59:51→09:05:18Z（**5 分 27 秒**，比第 42 次多 21 秒
  —— `go test` 那一步里 `hosts/matchd` 新增的两局，那个包 15.4 秒），**42 条**全过；
  **真 apid + PostgreSQL 的 `TestSettlementReachesTheDatabase` 第一次跑，过了**（那一步
  `PG_REQUIRED=1`、`WORMS_REQUIRE_WASM=1`，跳不过去，包绿就是跑了）；第 39 条 163 / 139 ms、
  想完落后 77 / 65 tick，1,885 tick，`moved c0=4 c1=1`，`0xf93060e822fcbc81`；第 41 条
  159 / 142 ms、77 / 65 tick，同一局；第 42 条 128 / 100 ms、0 tick，2,286 tick，
  `ropes c0=2 c1=0`，`0xec1f7ba33798c3b6`；Linux 原生列 08:59:46→09:01:30Z（基线那一步
  09:01:20→09:01:26，16 胜 0 负、伤害 6400 对 380）、Windows →09:02:27、wasm
  08:59:58→09:00:39、Apple 08:59:48→09:02:12Z、矩阵作业
  09:02:34→09:02:38 —— 第一个作业 08:59:46 开跑、最后一个 09:05:18 结束，整次约 5 分半。
- **2026-12-18，`17ff571`（库的默认值 `BotConfig::reply` 也改成开那一刀的交接，只改文档；和
  `85225f8` 同一次推送）在 GitHub Actions 上全绿**（7 个作业，第 42 次运行，第 1 次尝试就绿，
  没有排队）：fmt + clippy 08:34:37→08:34:59Z；闸表作业 08:34:17→08:39:23Z（**5 分 06 秒**），
  **42 条**全过；第 39 条 113 / 97 ms、想完落后 53 / 47 tick，1,789 tick，`moved c0=4 c1=1`，
  `0x889acb7c81064d5a`；第 41 条 106 / 104 ms、47 / 47 tick，同一局、同一个哈希；第 42 条
  86 / 66 ms、0 tick，2,160 tick，`ropes c0=2 c1=0`，`0x97cf5a6cfab59930`；Linux 原生列
  08:34:39→08:36:23Z（基线那一步 08:36:12→08:36:18 —— 库的默认值开了应着、`bot-match` 跟着
  它之后第一次在 runner 上跑，16 胜 0 负、伤害 6400 对 380，和改之前一样是 5 秒出头）、
  Windows →08:36:53、wasm 08:34:34→08:35:13、Apple 08:34:19→08:36:47、矩阵作业
  08:37:00→08:37:03 —— 第一个作业 08:34:17 开跑、最后一个 08:39:23 结束，整次约 5 分钟。
- **2026-12-18，`f068cdc`（托管 bot 的前奏也默认开那一刀的交接，只改文档；和 `ab7d766` 同一次
  推送）在 GitHub Actions 上全绿**（7 个作业，第 41 次运行，第 1 次尝试就绿）：fmt + clippy
  07:48:33→07:48:56Z；闸表作业 07:48:33→07:53:49Z（**5 分 16 秒**），**42 条**全过；第 28 条
  这一遍起验的是两个默认值（补位的 bot `preludes=true reply=true`），第 29 条验的是两个
  `-bot-…=false` 都传到了；第 39 条（`roomd` 什么开关都没给）107 / 98 ms、想完落后 47 / 41
  tick，1,777 tick，`moved c0=4 c1=1`，`0x5ab0952470f8e216`；第 41 条 105 / 95 ms、47 / 41 tick，
  1,783 tick，`answered c0=5/1 c1=1/1`，`0x6e476dc7e16e0150`；第 42 条 88 / 69 ms、0 tick，
  2,160 tick，`ropes c0=2 c1=0`，`0x97cf5a6cfab59930`；Linux 原生列 07:48:33→07:50:16Z
  （基线那一步 07:50:08→07:50:13，16 胜 0 负、伤害 6400 对 457）、Windows →07:51:07、
  wasm 07:48:34→07:49:14、Apple 07:58:32→08:00:47Z（排了约 10 分钟队）、矩阵作业
  08:01:05→08:01:10 —— 第一个作业 07:48:29 开跑、最后一个 08:01:10 结束，整次约 13 分钟
  （其中约 10 分钟在排队）。
- **2026-12-18，`fbdb2a4`（托管 bot 默认开着应着那一刀的交接，只改文档；和 `3d27ed0` 同一次
  推送）在 GitHub Actions 上全绿**（7 个作业，第 40 次运行，第 1 次尝试就绿）：fmt + clippy
  07:18:14→07:18:34Z；闸表作业 07:18:17→07:23:27Z（**5 分 10 秒**），**42 条**全过；第 28 条
  这一遍起验的是默认值（补位的 bot `reply=true`），第 29 条验的是 `-bot-reply=false` 传到了；
  第 39 条（这一遍起两个 bot 都开着应着）75 / 66 ms、35 / 29 tick，1,717 tick，`moved c0=4 c1=1`，
  `0x05833999d01435b2`；第 41 条 74 / 63 ms、35 / 29 tick，1,711 tick，
  `answered c0=5/1 c1=1/1`，`0x3676e8454682fd08`；第 42 条（显式关掉应着）58 / 49 ms、
  23 / 23 tick，2,076 tick，`ropes c0=2 c1=0`，`0xab551981582498d4`；Apple 07:18:14→07:20:37Z、
  wasm 07:18:18→07:18:55Z、Linux →07:20:22、Windows 原生列 →07:20:09、矩阵作业
  07:20:44→07:20:47 —— 第一个作业 07:18:14 开跑、最后一个 07:23:27 结束，整次约 5 分钟。
- **2026-12-18，`42bd982`（站着不动那一刀的交接，只改文档；和 `0818f91` 同一次推送）在
  GitHub Actions 上全绿**（7 个作业，第 39 次运行，第 1 次尝试就绿）：fmt + clippy
  06:24:19→06:24:36Z；闸表作业 06:24:35→06:29:38Z（**5 分 03 秒**），**42 条**全过；第 39 条
  两席最大决策耗时 51 / 53 ms、思考后落后 23 / 23 tick（最多 4 tick），2,599 tick，
  `moved c0=2 c1=2`，`0x89ffa444a4f05562`（和第 38 次不是同一局是预期的：`0818f91` 改的就是
  这几局的着法）；第 41 条 82 / 79 ms、35 / 35 tick，1,735 tick，`answered c0=5/1 c1=1/1`，
  `0xce52506998f213c0`（和第 38 次逐字相同）；第 42 条 68 / 53 ms、0 tick（想完那一刻
  29 / 23 tick），2,106 tick，`ropes c0=2 c1=0`，`0xd7e89bb89a6e7b4a`；Apple 06:24:20→06:26:08Z、
  wasm 06:24:24→06:25:00Z、Linux →06:25:55、Windows 原生列 →06:26:13、矩阵作业
  06:26:21→06:26:25 —— 第一个作业 06:24:19 开跑、最后一个 06:29:38 结束，整次约 5 分钟。
- **2026-12-17，`84e3874`（数一数只有荡才过得去的位置）在 GitHub Actions 上全绿**（7 个作业，
  第 34 次运行，第 1 次尝试就绿）：fmt + clippy 11:13:22→11:13:39Z；闸表作业 11:13:23→11:18:40Z
  （**5 分 17 秒**），**42 条**全过，闸表日志里 7 处 golden 都是 `0xfafc2545691994d2`；第 39 条
  两席最大决策耗时 81 / 77 ms、思考后最多落后 35 / 35 tick，2,743 tick，`moved c0=2 c1=2`，
  `0x8fe7fad685d1e672`；第 41 条 130 / 117 ms、59 / 53 tick，1,831 tick，`answered c0=5/1 c1=1/1`，
  `0x64e68cf03546eea7`；第 42 条（wasm + `bot-seat --rope`）103 / 78 ms、0 tick（想完那一刻
  47 / 35 tick），2,214 tick，`ropes c0=2 c1=0`，`0xb4141551de3909ee`；wasm 11:13:23→11:13:58Z、
  Linux 11:13:41→11:15:12、Apple →11:15:09、Windows 原生列 →11:15:14、矩阵 11:15:17→11:15:21。
  这一刀不改着法（`swings` 默认开着），第 39 / 41 / 42 条的 tick 数和哈希照样每轮都不一样。
  矩阵作业的日志只有摘要，没有哈希行。
- **2026-12-17，`59e6e41`（只记上一轮 CI 结果的交接文档）在 GitHub Actions 上全绿**（7 个作业，
  第 33 次运行，第 1 次尝试就绿）：fmt + clippy 09:15:09→09:15:30Z；闸表作业 09:15:20→09:20:23Z
  （**5 分 03 秒**），**42 条**全过，闸表日志里 7 处 golden 都是 `0xfafc2545691994d2`；第 39 条
  两席最大决策耗时 50 / 51 ms、思考后最多落后 23 / 23 tick，2,599 tick，`moved c0=2 c1=2`，
  `0x89ffa444a4f05562`；第 41 条 82 / 76 ms、35 / 35 tick，1,735 tick，`answered c0=5/1 c1=1/1`，
  `0xce52506998f213c0`；第 42 条 68 / 53 ms、29 / 23 tick，2,106 tick，`ropes c0=2 c1=0`，
  `0xd7e89bb89a6e7b4a`；wasm 09:15:04→09:15:32Z、Linux →09:17:02、Apple →09:21:53、Windows
  原生列 →09:17:12、矩阵 09:21:56→09:21:59。这一轮代码和第 32 轮逐字相同，第 39 / 41 / 42 条的
  tick 数和哈希照样都不一样 —— 联机里决策落在哪个 tick 取决于当时想了多久。矩阵作业的日志
  只有摘要，没有哈希行。
- 本机没有 PostgreSQL，所以 PG 那部分测试只在 CI 里跑过（§6 第 8 条）。

**提交之前先读闸表的结果。** 有一次把"跑闸表"和"提交"串在一条命令里，闸表红了
提交照样进去了，提交信息还写着全绿（没推送，已 amend）。

## 4. 改了物理 / 内容之后：golden 哈希

`crates/sim/tests/determinism.rs::golden_replay_matches` 会红，并打印新哈希。**这是特性。**
确认行为变化是有意的，然后：

1. 改 `crates/sim/src/golden.rs` 的 `M0_HASH`，并在它上面的历史表里**加一行**写为什么变
2. 动了武器表或规则表：`tests/replay.rs` 会打印新的内容指纹（十进制），转成十六进制改
   `M0_WEAPONS_HASH`
3. 改 `scripts/roomd-gates.sh` 的 `GOLDEN=`、`crates/sim-check/src/main.rs` 的文档注释，以及
   `README.md` / `OVERVIEW.md` 里 `sim-check` 的示例输出（用 `sed` 换旧哈希时**逐处看**：文档里
   还有记历史的旧哈希，那些不改，§6 第 22 条）。
   **改的是剧本本身**（加 / 删输入）的话还有一处：`hosts/wazero-ffi/main.go` 的 `hostScript`
   （手抄的逐字节镜像，`wazero-ffi` 的 `script` 行会比）；**改了 tick 数**（`M0_TICKS`）的话
   `scripts/roomd-gates.sh` 里还有三个数：`M_TICKS=`（matchd 那几局的 tick 上限，小了就是
   "跑满了上限"而不是"打完了"）、`TURNS=`、以及 `REJOIN_AT` / `CMP_AT` 要重新确认。
   `tests/turn.rs` 的时间线和意图测试、`tests/determinism.rs::the_script_actually_does_something`
   的"剧本真的做了事"计数、`tests/speculation.rs` 的绕道次数（`M0_TICKS / 25`）都要跟着量。
   剧本里多了**一种新的 `Fire`**（绳索、钢梁这种不产生抛射物的）的话，`wazero-ffi` 的
   `events` 那条不变量和 `unity/Tests/SimBridgeSmoke.cs` 结尾那条检查也要各加一项
4. golden 时间线测试（`tests/turn.rs::golden_timeline_is_what_the_comment_claims`）红了的话：
   **重新量**，确认新时间线仍覆盖那些路径，再改；回合边界（169 / 245 / 384 / 455 / 815 /
   923 / 994）一变，闸表里 `TURNS` / `REJOIN_AT` / `CMP_AT` 都要重新确认
5. 跑 §3 的确定性三件套 + 闸表

**从 `State.reserved` 里拿字节给新字段**（`State` 大小不变的那条路）有三处要一起动，少一处
都是绿的测试配上错的数：`state.rs` 里的布局等式和 `RESERVED_BYTES`、
`tests/determinism.rs::state_has_no_implicit_padding` 里的等式、**`hash.rs` 的 `RESERVED_END`**
（分段边界是逐字段手算的，漏了新字段就有一段错位 —— 2026-12-16 钢梁限量那一刀漏了它，
`terrain` 段提前 8 字节开始，布局等式和"分段盖满"两条测试都没红，是钉住的地形段哈希
`goldens_pinned_segment_hashes_are_the_real_ones` 抓到的，§6 第 23 条）。

当前值（2026-12-17 核对过）：`M0_HASH = 0xfafc2545691994d2`，内容指纹 `0x31b729e47e5ec386`，
`State` = 531,504 B，`SIM_VERSION = 3`（`Welcome` 带内容，360 B），FFI 导出 63 个（多了
`sim_girder_rect`）。`M0_TICKS = 1000`，剧本 20 条，录像 528 字节（128 头 + 20 × 20）；跑完
之后地形段的哈希是 `0x9cc5c63b272d7e7d`（`wazero-ffi` 的 `terrain blit(WHOLE)` 那一行；
`M0_TERRAIN_HASH` 量的是没炸过的图，仍是 `0xfa6810a527d3d715`）。
最近一次变更是**剧本里加了一次钢梁**（2026-12-17：多了一个回合 7，槽 12、队 0，在头顶
40 像素处铺一根横的；`M0_TICKS` 900 → 1000；**物理没变**，变的是这一局 —— `fire_girder` 那条
路径此前在矩阵里一次都没跑过）。再往前是钢梁每队限量（两把钢梁的 `fuse` 从 0 写成 3；
`State` 的 `reserved` 里拿了 8 个字节给 `girders_used: [u16; 4]`，`RESERVED_BYTES` 172 → 164；
剧本没动，变的只是内容指纹和布局）、钢梁进了武器表（槽 8 横放、槽 9 竖放）、绳索第二版
（荡、松手）：规则表最后一个保留位变成了 `rope_pump`，`State` 的 `reserved` 里拿了 12 个
字节给钩点和绳长；剧本里那根绳不荡、不松手，走的还是第一版那条路（把 `ROPE_PUMP` 临时改成 0，
哈希就回到 `0x2ac4c55ea3739a9a`）。
再往前是剧本的回合 4 多了一次甩绳（只变了这一局）。
**规则表满了**：`Rules` 的最后一个保留位已经用掉，再加规则参数要把 `Rules` / `Content`
和 Go 侧的 `ContentBytes = 320` 一起变大。**武器的 8 个标志位也用满了**（风、弹跳、集束、空袭、
传送、绳索、钢梁、钢梁竖放）：再加一种武器类型，要把 `Weapon` 的 `_pad` 变成第二组标志位
（`Weapon` 还是 16 字节；`MAX_WEAPONS = 16` 还剩 6 个空槽）。**`reserved` 还剩 164 字节。**
bot 那几刀不碰 `sim`。

**改了协议（`Welcome` / `Hello` 等载荷）之后**：`SIM_VERSION` 在三个地方 ——
`crates/sim/src/lib.rs`、`worms/msg.go` 的 `SimVersion`、`hosts/wazero-ffi/main.go` 的
`hostSimVersion` —— 一起改；Go 侧的载荷镜像（`worms/msg.go`）和 Rust 侧
（`crates/roomnet/src/wire.rs`）一起改；`roomd -sizes` 和 `wazero-ffi` 会抓漏改的那一边。

## 5. 当前状态（2026-12-10）

**按里程碑**

| 里程碑 | 内容 | 状态 |
|---|---|---|
| M0–M3 | 规则模拟、可破坏地形、回合制、确定性验收、录像 | 全部完成 |
| M4 / M4.5 | 联机对战、bot | 全部完成 |
| M5 | 身份票据、撮合、账号、经济、结算、等级分 | 功能都有；几处还是简化版（见下） |
| M6 | 美术 / UI / 音效 / 打磨 | 玩法和 C# 模拟桥已实现；Unity 壳（MonoBehaviour）2026-12-21 有了第一版 —— 热座 / 联机 / 放录像（拖进度条）/ 商城 / 个人页 / HUD（血、轮到谁、回合计时、收场、风力）都是 OnGUI 的文字版，场景里另有准星线（一串小方块）和风力条，只编过、没在编辑器里跑过。贴图、场景文件、音效、手感待开发 |
| M7 | Steam 发布 | 没开始（只有服务端的 Steam 登录做了） |

**做完的**：M0–M4.5 全部；M5（票据身份、撮合 + 托管编排、账号存储、L1b 经济、对局结算、
等级分 + 战绩、装饰物 bitset）；M6 第一刀的玩法（击退、手雷弹跳、集束炸弹、岛屿地图 + 水、
规则内容块）；M6 第二刀（跳 / 后空翻 = 意图 6，空袭 = 武器槽 5，传送 = 武器槽 6）；绳索
第一版（武器槽 7：朝瞄准方向甩钩，沿直线把虫子拉过去，一回合一次，不结束回合）；绳索
第二版（挂着时按住方向键是荡、再按开火是松手，没有新输入和新事件）；钢梁（武器槽 8 横放、
槽 9 竖放：朝目标点铺一块实体地形，`Terrain::fill_rect` 是第二个改地形的写入口）；内容经
`Welcome` 下发（`roomd -rules`）。`matchd -rules` 启动前用同一模拟器验证并保留副本，每个房间
加载这份规则，开发脚本用 `RULES` 指定文件。 `sim-dev` 显示账号；Steam 平台的
服务端。2026-12-14 推送之后，GitHub Actions 对 `0352cdc` 全绿（含 Apple Silicon 那一列、
12 格矩阵和 PostgreSQL 上的账号测试），见 §3；稍后推送的 `55e5ba9`（bot 的绳索前奏）也全绿。
再往后的 `c1277e1`（只有文档）闸表红了 1 条 —— 第 29 条写死了席位号，修正 `5d05717` 推送之后
（`954a69a`，2026-12-15）GitHub Actions 又全绿，见 §3 和 §6 第 19 条。

**还没开发的**（按大小排）：

1. **客户端。** `SimMatch` 已经能经原生插件开本地局、发送输入、读取 `RenderView` 和
   地形脏矩形。Windows 独立 C# 宿主跑完 900 tick，得到 3 次地形更新和基线哈希
   `0x2ac4c55ea3739a9a`（2026-12-14 在 GitHub Actions 的 Windows 列上重新编译后量的，
   含绳索那两个改了名字的镜像字段）。目前是手写 ABI 绑定，启动会校验版本和结构大小。
   客户端联机 / 热座 / 放录像 / 商城 / 个人页 / HUD 的 Unity 壳 2026-12-21 都有了第一版（只编过，见 §5）；还差在编辑器里
   搭场景按一次 Play（场景文件）、贴图上传、美术和音频。
   测试入口为 `./scripts/unity-bridge-smoke.ps1`，已加入 GitHub Actions 的 Windows 列。
   开发窗口已有回放功能。
2. **Steam 接入的另一半。** 服务端那一半做了，只在假 Steam API 上测过；客户端拿票
   （Steamworks SDK）没接。真测要用户给 App ID 和发行商 Web API key。
3. **服务端的几处简化版**：多房间 battle 有了第一版（`core.Battle` + `hosts/battled`，2026-12-18 / 20，
   §5 末尾；bot 走 Redis Stream 2026-12-20 也有了，`battled -bot-queue` + `hosts/botworker`），
   `StartBattle` 的 gRPC 形状 2026-12-21 也有了（`battled -grpc` + `matchd -battle grpc://…`），
   几个 battle 进程到了"地址表 + 按负载挑（2026-12-21 起连整机的 CPU 一起看，Windows / Linux）+ 连不上的跳过"（同一天）；battled 的优雅收场 2026-12-21 有了
   （Ctrl-C / `POST /v1/shutdown` 等局打完再退，`-shutdown-grace`；matchd 同一天也有了，见 §5「matchd 的优雅收场」）；撮合队列放进 Redis 2026-12-20 也有了（`matchd -queue redis://…`）；
   走队列的 bot 和撮合队列 2026-12-21 起在 CI 里跑在一台真的 `redis:7-alpine` 上（`hosts/internal/testredis`，见 §5「真 Redis」）。
4. **手感调参** —— 用户明确说放最后。
5. **bot 还能做的**：见 §8。
6. **玩法内容**：现在 9 把武器（火箭、手雷、迫击炮、集束炸弹、空袭、传送、绳索、钢梁横放、
   钢梁竖放）、两类地图（经典、岛屿）。要目标点的道具有了第一个（钢梁），做法和绳索一样是
   "瞄准 + 力度"，`InputFrame.x/y` 仍然空着。bot 会把绳索当一步前奏了（`BotConfig::rope`，
   默认关，见下面）；**钢梁 bot 还不用**（`grid()` 跳过它，见 §8）。

明确推迟、不在当前范围内的（`OVERVIEW.md` §0.5）：本地化框架、国内发行、多币种。（~~移动端~~ 2026-12-23 起用户定为接下来的重点，见「接手先看」。）

**bot 现在的样子**（最近 6 个提交都在这儿，设计文档 `BOT-POSITION.md`）：着法可以是
"先跳 / 后空翻 / 走一步，落稳，再开火"，一个回合最多动一次。先比较伤害得分，同分时
按缩放取整的位置增益排序。`BotConfig { position_weight: 2, .. }` 可打开位置项，默认是 0。
换边复测 768 局，回放零分叉。开启的一方较关闭的一方在经典图净伤害 +23、默认岛屿
−832、岛屿水面抬到第 440 行时 −1,431。各组胜场和淹死数见 `BOT-POSITION.md` §8。
`bot-match --water-drop` 可实验用到最近可直落水面的距离评估风险。四组岛屿换边共
1,024 局，回放零分叉。相对按脚底高度评估少淹死 6 只、14 只，相对关闭位置项仍
分别落后 556、1,086 净伤害，保持试验开关。

**对手的应着**（`BotConfig::reply`，默认关，2026-12-14）：站着打的最好一个、和每个前奏在
落点上最好的一个进决赛，每一个都替轮到的那一队搜一遍回击（对手自己站着打的整张网格，
不用前奏那层的粗网格），按"净收益 = 自己的伤害 − 回击"重新比一次，打平选不动的。
只量这一项（`bot-match --reply --foe-reply off`，每格 256 个种子换边共 512 局）：经典图
284 胜 228 负、净伤害 +11,145；岛屿图 276 胜 236 负、+26,518、自己少淹死 220 只；
1,024 局回放一致。这是这个量具上第一项量出来是正的改动。换成默认配置的网格再量
（`bot-match --fine`，每格 512 局）：经典 271 胜 241 负、+7,716；岛屿 257 胜 255 负、
+9,640、少淹死 60 只 —— 方向一样，净伤害的增幅只有粗网格上的三分之一到七成。代价：
默认网格上不算应着一次决策约 0.1 秒，算应着的回合约 0.2–0.3 秒（release，本机）。
默认没有开：粗网格上量出来是正的，但默认网格上净伤害只多 5–9%、一次决策的时间是
两到三倍。GitHub 的 Linux runner 上联机 bot 开着应着时一次决策最长 83 / 78 ms
（闸表第 41 条，2026-12-14），和本机同一个量级。
和位置价值一起开也量了（两边都算回击、只差位置权重，粗网格，每组 256 局）：经典图
净伤害 +219，岛屿图 −217（水面抬到 440 是 −775，直落距离是 −505）。比只开位置价值时
（+23、−832、−1,431、−556）亏得少，但没有翻正，自己淹死的也没有变少；位置价值继续默认关。
1,280 局回放一致，其中两边配置相同的对照是 128 : 128。
`bot-seat` 默认不开前奏（`--preludes` 才开）。托管补位和接管原来是 `roomd -bot-preludes`、
`matchd -bot-preludes` 或开发脚本的 `BOT_PRELUDES=1` 启用（2026-12-18 起默认开，见下面
「托管 bot 的前奏也默认开」）。应着跟着它走：`bot-seat --reply`、`roomd -bot-reply`、
`matchd -bot-reply`、`BOT_REPLY=1`（要和前奏的开关一起给；`--nodes` 要么不给、要么盖得住
1,960）。
服务端的 `-bot-nodes`（开发脚本 `BOT_NODES`）把节点预算传给 `bot-seat --nodes`。
默认 0 表示搜索完整网格。联机 bot 计算剩余瞄准时间时扣除已确认的落后量。
两次发帧的提前量容不下时，它将直接搜索站着开火。若是搜索期间失去了前奏的时间，
下一次决策只搜站着开火，仍有足够提前量时才发帧。
当前改动的 40 条联机闸通过，第 28 条确认补位进程收到 900 节点预算，第 29 条
验证前奏配置仍随接管传递。第 39 条两席各移动两次，终局录像复放到
`0x2c7da33fce4439e7`。本机这个 480 Hz 样本的最大搜索耗时为 74、76 ms，
思考结束后两席最多落后 35 tick。bot-seat 的截止时间单测、Clippy 和 Go 测试通过。
本机联机闸表 40 条全部通过，账号用内存存储。第 28、29 条确认补位 bot 和接管 bot
都收到前奏配置。第 39 条由 `roomd` 启动两个 bot，两边各移动两次，终局录像复放到
`0xf23c47a4c8a668db`。480 Hz 下两席最大决策耗时都是 41 ms，思考结束后的最大
落后量分别为 53、77 tick，房间无意图拒绝。全表首次收尾时 Windows 尚未释放票据
服务的可执行文件。补上签票后的关停等待后，定向复跑第 39 条通过且清理无报错，
两席最大决策耗时均为 40 ms，思考结束后最多落后 17 tick。远端 runner 的样本待采集。
2026-12-14 交接前在本机又跑了一遍整张闸表：40 条全过，第 39 条两席最大决策耗时
47 / 40 ms、思考结束后最多落后 23 / 17 tick，终局复放到 `0x35d20cf875940efb`。
同一天接上应着的开关之后闸表是 41 条：本机 41 条全过。第 41 条（`bot-reply`，两个
`--preludes --reply` 的 bot）1,747 tick，两席最大决策耗时 83 / 82 ms、思考结束后最多
落后 41 / 35 tick，各搜过 5 次、1 次回击，终局复放到 `0x3479aebdb1722d89`；同一遍的
第 39 条是 47 ms、落后 17 tick。第 28 条多验一行 `reply=true`（那一局的 900 节点盖不住
应着的搜索，只验开关传到了）。
2026-12-15 接上绳索的开关之后闸表是 42 条。第 42 条（`bot-rope`）由 `roomd -bot-preludes
-bot-rope -map-seed 0xa17e0003` 拉起两个 `--preludes --rope` 的 bot，而且这一局里**真的甩了绳**。
地图是挑过的：同一个 bot 在经典图前 64 张的开局上，第一步就是绳索的只有 3 张（第 2、3、47 张；
扫的是 `decide` 在开局局面上的选择，`bot-match` 的 `ropes` 那一行数的是同一件事），这一张上
先手的 bot 朝上甩一根绳再打是 200 分（满伤害），`bot-match` 离线打同一张图也是 2 次绳索、8 个
回合。连打 12 局：每一局席位 0 都是 2 次绳索（8 次决策里）、席位 1 是 0 次，2,040–2,070 tick、
8 个回合、约 4 秒，一次决策最长 46 / 41 ms，想完落后 17 tick，`rejects=0`，录像放回同一个
哈希。它数的是"选了绳索的决策"，不是"钩住了"（钩子是服务端的事件，客户端只收到哈希）。
变异验过两种写错：去掉 `-bot-rope`，红在两席的 `rope=true` 和 `never chose a rope`；`roomd`
收了开关但没把 `--rope` 递给子进程，红在同三行。开关是 `roomd -bot-rope`、`matchd -bot-rope`、
开发脚本的 `BOT_ROPE=1`；`bot-seat` 收场多一行 `ropes N of M decisions`，`driver::Outcome`
多了 `ropes`，`bot-match` 每局那一行多了 `ropes N`、收场多一行 `preludes`。
本机整表 42 条全过（4 分 38 秒；第 42 条一次决策最长 45 / 41 ms、想完落后 29 / 17 tick）。
同一天第一遍整表红在第 18 条上，是 bot 的 `BadStamp` 偶发（§6 第 20 条），重跑即绿。
同一天稍晚加了**"甩了绳就不开火"**（`Report::passed`，`decide` 末尾）：动过一步之后最好
的一炮也一项都不涨（伤害 ≤ 0、位置也不涨）时，bot 发的是 `EndTurn`，不再白打一炮；**站着
不动时照旧开火**（那是"搜索什么都没找到"的保底，改它要量过对基线的胜负）。闸
`a_bot_that_roped_and_has_nothing_to_shoot_ends_the_turn_instead_of_firing` 先红
（`2 Fire intents in turn 1`）后绿；`cargo test -p bot -p bot-seat` 全过，fmt / clippy 干净；
加上它之后第 42 条单跑一遍还是绿的（2,040 tick、同一个哈希）。要量的数：`bot-match` 每局
那一行多了 `passes N`、收场 `preludes` 那一行末尾多了合计，`bot-seat` 收场多一行
`passes N of M decisions`。随机地图上它是 0（经典、岛屿各 16 个种子，`--rope --foe-rope on`）。
整张闸表本机没有为它重跑；推送之后 CI 第 18 轮在 Linux runner 上 42 条全过（见 §3）。
同一天把绳索三条闸和这条新闸做了变异验证（脚本 `scripts/bot-mutations.sh`，每条改
`lib.rs` 一处、跑整套 `tests/bot.rs`、看红在哪一行；结果记在 `README.md`「绳索（默认关）」
那张表的最后一列）。抓住了的：绳索层不搜、推演里不等落稳就开火、选前奏只比伤害、
`search_size` 不算绳索层、弃权时不发帧、只在伤害 < 0 时才弃权。**没抓住的**（27 条全绿）：
落点不去重（只多花推演，选择不变）、探路不计节点（少记最多 9 个节点）、站着不动也弃权
（连"打得过基线"那条也绿）。
同一天数了**随机地图上"被墙封死"的位置有多常见**（`bot-match --walled`）。`driver::reach`
把一个局面分四类：站着就打得到 / 跳或走一步才打得到 / 只有甩绳才打得到 / 怎么都打不到 ——
同一个局面搜三遍，只看伤害，位置价值和应着关掉，而且**不看 bot 带没带绳索**（问的是地图）。
`driver::turn_starts` 把一局的日志放一遍，只数 bot **每个回合开始**的那次决策（落稳之后那次
不算），并照真的喂进 sim 的帧记下第一步是不是绳索。测试
`walled_positions_are_counted_by_what_it_takes_to_reach_anyone`（深坑 = 只有绳索、小岛 = 都打
不到、墙后 = 动一步、随机图的开局 = 站着；带着绳和没带绳的 bot 站在同一个深坑里算同一类）和
`bot_match_walled_counts_each_turn_start_once`（收场那一行四类之和 = 决策数）先红后绿；
`cargo test -p bot` 31 条过（另 1 条忽略，约 6 秒），`clippy -D warnings` 零警告。**`sim` 没动，
golden 不变，闸表没有新条目。** 量出来的数（release，对手是同一个 bot、只是不搜绳索）：
经典图 567 次决策里站着 543、动一步 11、只有绳索 **0**、都打不到 13；岛屿图 364 次里
360 / 4 / **0** / 0；默认网格（`--fine`）上经典图 470 次全是站着打得到。一共 1,401 次决策，
**没有一次是"只有绳索才打得到"**；甩了绳的 15 次都在站着本来就打得到的位置上（是为了打得
更多）。结论：绳索在随机地图上没有"解困"的价值，开关默认关着不用改。整张闸表本机没有为它
重跑（它不改 bot 的任何着法，只多了一个量具和一行输出）；推送之后 CI 第 20 轮在 Linux runner
上 42 条全过（见 §3）。
同一天稍晚补数了**对手是基线**的局（`--vs baseline --walled`，bot 带不带绳索各一遍，32 个
种子换边共 64 局一跑）：经典 342 / 349 次决策里站着 329 / 335、动一步 11 / 11、只有绳索
**0 / 0**、都打不到 2 / 3；岛屿 277 / 279 次里 267 / 267、7 / 8、**0 / 0**、3 / 4。七跑合计
2,648 次决策，仍然 0 次"只有绳索才打得到"。顺手量了**"站着不动也弃权"对基线的胜负**
（`scripts/bot-mutations.sh` 的 M9：去掉 `decide` 里"只管动过之后"那个条件，编 release 跑完
就还原）：四跑的胜场（64 : 0）、打出的伤害、淹死只数、先动几步、甩几次绳**和不改的逐项相同**，
多出来的 `passes` 正好是"怎么都打不到"的那几次（2 / 3 / 3 / 4）。改不改是用户的决定；
对手是会搜索的 bot 时量不出（两边同一个二进制）。这两样都只改文档，没有代码改动。

**钢梁**（2026-12-16；说明见 `README.md`「钢梁」）：武器槽 8 横放、槽 9 竖放（`W_GIRDER` /
`W_GIRDER_TALL`，武器的 8 个标志位从此用满）。和绳索一样是**瞄准 + 力度**，没有新输入、没有新
事件、`SIM_VERSION` 没升：目标点 = 身体中心 + `trig::dir(aim)` × （力度条 × `max_power`），
`max_power` 是够得到多远（160 像素），`blast_r` 是半长（15 → 31 像素长），`blast_core` 是厚度
（5）；长度 = 2 × 半长 + 1（奇数，正中对着目标点），厚度是偶数时多的那一格在上方（竖放是在
左）。整块必须在地图之内，并且不能压着任何一只活虫子的身体盒（`worm::any_body_in`），否则
**不铺、不消耗回合**；没有"必须挨着地形"的限制。铺下去的是普通地形（密度 255，炸得掉）——
`Terrain::fill_rect(rect, density, undo)` 是继 `carve_circle` 之后第二个局内改地形的写入口，
`undo` 从 `step` → `apply_inputs` → `fire` 一路传下来（`tests/speculation.rs` 的"没登记的写入口"
那条测试盯着）。铺完发一个 `TerrainCarved`（pos 是矩形中心格、param 是盖住整块的半径），宿主
照旧重画那一片，不用改；`fired = 1`，没有弹丸。`Content::validate` 对钢梁放宽 `max_power`
（上限 `WORLD_W`）、要求 `blast_r` / `blast_core` 都大于 0。FFI 多了 `sim_girder_rect`（预览
用：1 = 能铺，0 = 出界或压着虫子，-5 = 这把不是钢梁；导出 62 → 63）。`sim-dev` 热座按 `8` / `9`
选，瞄准时画出那块的灰色框，铺不下去时是虚线框（和 `fire_girder` 用同一个函数算）。bot 的
`grid()` 跳过钢梁（只算伤害的搜索给不了一座桥分；要像绳索那样做成前奏才用得上）。
TDD：`tests/girder.rs` 6 条，先红（方法不存在）后绿 —— 横放 / 竖放的尺寸和位置、压着虫子
被拒、出界被拒、在推演里铺的会回滚、尺寸是内容（`weapon.8.blast_r = 30` → 61 像素长）；
另外两条原来拿 8 号槽当"空槽"的测试改用 10 号槽。golden → `0x7f41785cfe055599`，内容指纹 →
`0x0e7a4d3c287f0f06`，剧本没动，时间线和闸表的三个数不用重新量。在本机验证了：
`cargo test --workspace` 243 过 0 败 2 忽略、`clippy -D warnings` 零警告、`cargo fmt --check`、
`go vet` + `WORMS_REQUIRE_WASM=1 go test`、确定性三件套（`sim-check` 三格 + golden 都是
`0x7f41785cfe055599`，内容段 `0x0e7a4d3c287f0f06`；`wazero-check` 三格 MATCH；`wazero-ffi -v`
63 个导出、golden 一致；`roomd -sizes` 63 个导出、镜像一致）、重编 wasm 和 release 的
`room-check` / `bot-seat` 之后闸表 42 条全过（数字见 §3）。已推送为 `bf928cc`，GitHub Actions
第 27 次运行全绿（§3）。跳过的验证见下面「欠下的验证」。

**钢梁每队限量**（2026-12-16；说明见 `README.md`「钢梁」里的「每队限量」）：每队一局默认 **3 根**，
横放、竖放共用。数量写在两把钢梁的 `fuse` 里（原来对钢梁没有意义，是 0；`weapon.8.fuse = 5` /
`weapon.9.fuse = 5`，0 = 不限），`Content::validate` 要求所有钢梁的 `fuse` 相同，否则
`BadWeapon`（每队共用一个池，"几根"只能有一个数）。用掉的根数记在 `State.girders_used:
[u16; MAX_TEAMS]`，从 `reserved` 里拿了 8 个字节（`RESERVED_BYTES` 172 → 164，`State` 还是
531,504 B；撤销日志拷整个非地形头部，所以投机模拟里铺的钢梁回滚后根数也还原）。
`State::has_girder_left(team, w)` 是唯一的判断；"能不能铺"收成一个函数 `step::girder_target`
（根数、出界、压虫子三条），`fire_girder` 和 FFI `sim_girder_rect` / sim-dev 预览都只问它，
于是预览画虚线框的那一下和开火被拒是同一个判断。选武器不受限（和经典一样），只在铺的
那一刻数。分段哈希那一段改名 "water+rope+girders+reserved"。TDD：`tests/girder.rs` 加了 3 条
（先红：`girders_used` / `girder_target` 不存在）—— 队 0 铺满 3 根后第 4 根不铺、不消耗回合、
预览也说铺不下、队 1 的根数另算；几根是内容（2 就是 2 根，0 不限）；两把钢梁写的数不一样
装不进去；回滚那条多断言了根数还原。踩了一个坑：`hash.rs` 的 `RESERVED_END` 没加新字段，
`terrain` 段错位 8 字节，是钉住的地形段哈希抓到的（§4、§6 第 23 条）。golden →
`0xa063c1d6cb693739`，内容指纹 → `0x31b729e47e5ec386`，剧本没动。在本机验证了：
`cargo test --workspace` 全过、`clippy -D warnings` 零警告、`go vet` + `WORMS_REQUIRE_WASM=1
go test`、确定性三件套（`sim-check` 三格 + golden 都是 `0xa063c1d6cb693739`，内容段
`0x31b729e47e5ec386`，地形段 `0xd4794ac565eea0c2` 没变；`wazero-check` 三格 MATCH；`wazero-ffi -v`
63 个导出、golden 一致；`roomd -sizes` 镜像一致）、重编 wasm 和 release 的 `room-check` /
`bot-seat` 之后闸表（数字见 §3）。已推送为 `1d63453`，GitHub Actions 第 28 次运行第 2 次
尝试全绿（§3）。跳过的验证
见下面「欠下的验证」。

**壳看得见剩余钢梁根数**（2026-12-16；说明见 `README.md`「钢梁」里的「壳看得见剩余根数」）：
`RenderView` 的尾巴多了 12 个字节 —— `girder_limit: u16`（一局每队几根，取第一把钢梁武器的
`fuse`；0 = 不限或表里没有钢梁）和 `girders_left: [u16; MAX_TEAMS]`（每队还剩几根；
**不限量时是 `u16::MAX`**，不是 0），外加 2 字节对齐。5,340 → 5,352 字节，加在尾巴上所以
此前的偏移都不动。"上限减用掉的"这个减法只在 `view::render_view` 里做一次，壳只显示（§4.1）。
**不碰 `State`，golden 不变**（仍是 `0xa063c1d6cb693739`）。三个宿主的镜像一起改：Go
`hosts/wazero-ffi/main.go` 的 `renderViewSize`（`checkSizes` 顺带用 `sim_max_teams` 核对
`2 + 2 * max_teams + 2` 那一段，`-v` 多打印 `max_teams=4`）、C# 桥 `SimMatch.cs`（`TeamCapacity`、
`girderOffset`、尺寸检查、`GirderLimit` / `GirdersLeft(team)`；`SimNative.cs` 多一个
`sim_max_teams` 的 DllImport；`SimBridgeSmoke.cs` 多一条"开局每队 3 根"）、sim-dev（选着钢梁且
轮到本地席位时，力度条右边一根一个小方块，用完了是虚线框，不限量是长条 —— `draw.rs` 的
`girders_hud`；标题栏多一段 `girders 2/3` / `girders inf`，热座和联机都加）。TDD：
`tests/girder.rs` 加了 `the_view_carries_the_girder_count`（先红：`RenderView` 没有这两个字段），
sim-dev 加了 `girder_pips_show_how_many_are_left`（先红：`girders_hud` 不存在）。在本机验证了：
`cargo test --workspace` 248 过 0 败 2 忽略、`clippy -D warnings` 零警告、`go vet` +
`WORMS_REQUIRE_WASM=1 go test`、确定性三件套（`wazero-ffi -v` 报 `view=5352`、三格都在
`0xa063c1d6cb693739`；`roomd -sizes` 63 个导出、镜像一致）、`unity-bridge-smoke.ps1`
（900 tick，哈希 `0xa063c1d6cb693739`）、闸表（数字见 §3）。已推送为 `6e0f8e5`，GitHub Actions
第 29 次运行第 1 次尝试就全绿（§3）。跳过的验证见下面「欠下的验证」。

**钢梁碰到水铺不下**（2026-12-16 第四刀；说明见 `README.md`「钢梁」里的「铺不下去」和
「岛屿地图 + 水」）：`step::girder_target` 多一条 —— 钢梁的矩形碰到水面（有水且
`rect.y1 > water_level`）就 `None`，和出界、压着虫子同一个待遇：预览是虚线框，按开火不铺、
不消耗回合、地形不动、根数不减。理由：水面以下不是落脚处（传送是同一条规则），钢梁是给人站
的，整块都得在水面之上；半截泡在水里的钢梁露出来的那一截贴着水面，不如一律拒绝，预览也
只是一个判断。没有水的图（经典图）不受影响。不碰 `State`，剧本里没有钢梁，golden 不变。
TDD：`tests/girder.rs` 加了 `a_girder_that_touches_the_water_is_refused`（先红：碰到水的钢梁
铺得下去）。在本机验证了：`cargo test --workspace` 全过、`clippy -D warnings` 零警告、fmt、
`go vet` + `WORMS_REQUIRE_WASM=1 go test`、重编两个 wasm 之后的确定性三件套（三格都在
`0xa063c1d6cb693739`；`wazero-ffi -v` 报 `view=5352`；`roomd -sizes` 镜像一致）、闸表
（数字见 §3）。已推送为 `e15ab2a`，GitHub Actions 第 30 次运行第 1 次尝试就全绿（§3）。
跳过的验证见下面「欠下的验证」。

**golden 剧本里加一次钢梁**（2026-12-17 第五刀；说明见 `README.md`「钢梁」里 golden 那一条）：
`M0_SCRIPT` 多了一个回合 7 —— 槽 12（队 0，x≈796）选 8 号（钢梁）、瞄 768（正上）/ 力度 16_384
（四分之一）、开火；钢梁铺在 (781..812, 285..290)，虫子头顶 40 像素的一块盾，不压虫子、不出界、
经典图没有水。`M0_TICKS` 900 → 1000（回合 7 在 922 开始、932 铺下、993 回合 8 开始、1000 收场），
剧本 17 → 20 条，录像 468 → 528 字节。**物理没变**，变的是这一局：golden → `0xfafc2545691994d2`，
内容指纹不变。目的只有一个：让 wasm 那两列（`wazero-check` 的 wasip1 格、`wazero-ffi` 的指针
路径）也跑一遍 `fire_girder` —— 此前那条路径只在 `cargo test` 里跑过（§3.5 的论证）。按 §4 走了
整套：历史行 + `M0_HASH`；`hosts/wazero-ffi/main.go` 的 `hostScript` 加 `t7 = 928` 和三条
（`script 20 frames OK`），它的 `events` 不变量多了 `girders` 一项（从 `RenderView` 尾巴数：
上限 − 每队剩余），`checkTerrain` 把"爆心是空气"改成"挖掉的洞是空气、铺下的钢梁是实体"
（各数各的）；`tests/turn.rs` 时间线多 4 行 + 钢梁断言（第 4 条 `TerrainCarved` 在 932 / 槽 12、
盖住 (781..812, 285..290)、`girders_used == [1,0,0,0]`）、8 次 TurnBegan / 7 次 TurnEnded、钢梁
那回合 `fire + 60 + 1` 结束；`tests/determinism.rs` 的发射数不变量加 `girders`、
`SCRIPTED_TURNS = 7`；`tests/speculation.rs` 绕道 39；`scripts/roomd-gates.sh` 的 `GOLDEN=`、
新加 `M_TICKS=1000`（pair / grace / dup / match-rules / acct 那五局的 `-ticks 900` 原来是写死的，
不改就是"跑满了上限"而不是"打完了"）、`TURNS` 5 → 7（边界 923 / 994）；`crates/sim-check` 的
文档、README / OVERVIEW 的示例输出；`unity/Tests/SimBridgeSmoke.cs` 结尾那条检查改成
`Turn.Index == 8` + 队 0 剩 2 根（先红：它原来断言回合 6）；十来处注释里的"900 tick / 17 条 /
第 6 个回合"一起改。TDD：时间线 / 意图 / 确定性那几条测试先按新剧本写红、再改 `golden.rs`
变绿（哈希是量出来的）。在本机验证了：`cargo test --workspace` 249 过 0 败 2 忽略、
`clippy -D warnings`（抓到一条 `.last()`，改成 `rfind`）、fmt、`go vet` + `WORMS_REQUIRE_WASM=1 go test`、
重编两个 wasm 之后的确定性三件套（`sim-check` 三格 + golden、`wazero-check` 三格 MATCH、
`wazero-ffi -v`：`events fired=6 terminated=4 rope=1 airborne=0 girders=1`、`replay 528 bytes`，
都在 `0xfafc2545691994d2`；10 000 tick 原生 = wasm = `0xe06ba770edad6493`）、`roomd -sizes`
（`golden ticks=1000`）、`unity-bridge-smoke.ps1`（1000 tick、4 次地形更新、哈希对上）、闸表
42 条全过（数字见 §3）。已推送为 `55ca2ad`，GitHub Actions 第 31 次运行第 1 次尝试就全绿
（§3）。跳过的验证：钢梁铺不下去的那几条路（压虫子 / 出界 /
碰水 / 用完）在矩阵里仍然没跑；没有在真窗口里看过。

**数一数桥位**（2026-12-17；说明见 `README.md`「铺一根钢梁之后打得更多的位置有多常见」和
「钢梁」里「bot 先不用它」那条）：`bot-match --bridged`（蕴含 `--walled`）对每个回合开始多问一句。
`driver::bridged(state, seat, cfg) -> Bridge`：`now` = 站着打或先跳 / 走一步再打的最好伤害（绳索关、
应着关、位置价值关 —— 新抽出来的 `hits`）；然后在 `State` 的拷贝上把横放钢梁的每个候选落点
（`GIRDER_ANGLES` 9 个方向 × `GIRDER_DISTS` 16 / 24 / 32 / 40 / 48 像素，力度按 `max_power` 折算）
各铺一次 —— 先问 `step::girder_target`，同一个矩形只试一遍，用 `step::lay_girder` 铺（不算回合、
`Undo::Off`）—— 铺完再搜一遍"先动一步再打"，最好的是 `after`。`Bridge::Footing { now, after }` /
`Bridge::Nothing`（一个落点都铺不下：根数用完、槽 8 不是钢梁）。`Bridged` 合计五个数：
`decisions`、`footing`（铺得下的）、`more`（`after > now`）、`opens`（`now == 0 && after > 0`）、
`double`（`after ≥ 2 × now`）。`TurnStart` 多了 `bridge: Option<Bridge>`（只有 `--bridged` 时才填；
`turn_starts` 照旧填 `None`，新加 `turn_starts_bridged`），报告每局多一行 `N turn starts: girder laid
…, harder shot … (opens …, double …)`、收场多一行 `bridged`。为此把 `step::fire_girder` 拆成
`lay_girder`（铺，不碰回合）+ `fired = 1`，`sim` 的行为和 golden 都没变。TDD：先写红
（`a_girder_opens_a_position_that_walking_cannot`：手搭的深坑 `now == 0`、`after > 0`；水中小岛 `(0, 0)`；
`WayUp::Ledge` 的 `now > 0`；根数用完 / 槽 8、9 都不是钢梁 → `Nothing`；`Bridged::of` 四个位置
`(4, 2, 2, 1, 2, 50)`；`bot_match_bridged_asks_about_every_turn_start_once`：`--seeds 1 --max-ticks 2
--bridged` 的报告里 `walled` / `bridged` 两行各一次、`asked == decisions`、五个数不矛盾）。踩了一个
坑：深坑那一场起初 `after == 0` —— 虫子（脚 y=458）跳起来头顶撞在头顶那根钢梁的底面（前跳最高
约 20 像素、后翻约 41 像素），落脚处得在前方（前跳够得着）或身后（后翻够得着），所以
`GIRDER_DISTS` 加了 40（身后偏左上、后翻够得着）。**结果（release，32 个种子，四跑）**：经典
bot 对 bot 567 次决策、铺完更狠 44（原本打不到 0、翻倍 11）；岛屿 364 / 12 / 0 / 10；对基线经典
343 / 36 / 1 / 18；对基线岛屿 277 / 8 / 0 / 3。合计 **1,551 次里 100 次（6.4%）**，每个位置都铺得下
一根，"原本打不到"只有 1 次；分散在约三分之一的局里，每局 1–3 个位置。结论：随机地图上钢梁作为
落脚处是"偶尔打得更多"，不是"解困"，而且要用掉一整个回合 —— **bot 学会用钢梁这一刀先不做**
（§8 第 4 条 (f) 已改成"量过了"），`grid()` 照旧跳过钢梁。本机验证了：`cargo test --workspace`
251 过 0 败 2 忽略、`cargo test -p sim`（golden `0xfafc2545691994d2` 不变）、`clippy -D warnings`、fmt、
四跑 `RESULT PASS`（回放和终局哈希一致）。跳过的验证：没有 `--fine` 那一跑；只试横放、只试虫子
周围那一圈；不算对手在钢梁那一回合的回击；钢梁当盾牌 / 封顶没有量；对手是人时没有数；新加的
两条测试没有做变异验证；闸表本机没有重跑（`sim` 的拆分行为不变，bot 的默认路径没变）。已推送为
`17af079`（和下一刀同一次推送），GitHub Actions 第 32 次运行第 1 次尝试就全绿、闸表 42 条全过（§3）。

**分牌数一数，按住方向键的四张删了**（2026-12-17；说明见 `README.md`「荡 + 松手」里的
「分牌数一数」）：先给被选中的荡记账 —— `bot::swing_card(rep) -> Option<usize>`（挑中的
`Prelude::Swing` 是 `SWINGS` 里的第几张；不按键的牌不看 `grip`），`driver::Outcome::swing_cards:
[u32; bot::SWING_CARDS]`，`bot-match` 收场多一行 `swings    N by card  a b c d  (pull-and-release, …)`
（行首合计、每张牌一个数，括号里按同一顺序写牌名，不写 tick 所以行里的数字只有计数）。
TDD：`swing_card_names_which_of_the_fixed_cards_was_chosen`、
`the_chosen_swing_is_counted_under_its_own_card`（水沟场景那一局记在第 36 个 tick 那张名下）、
`bot_match_counts_each_chosen_swing_under_its_card`（行首 = 各牌之和 = `preludes` 括号里的数）
先红后绿。**数出来的**（release，64 个种子换边 128 局，粗网格）：经典 bot 对 bot 28 次绳索
13 次荡（tick 12 / 20 / 28 / 36 各 6 / 4 / 2 / 1），岛屿 3 / 1（0 / 0 / 0 / 1），对基线经典
32 / 17（7 / 6 / 4 / 0），对基线岛屿 4 / 2（0 / 1 / 0 / 1）—— **33 次荡全是"拉着拉着松手"的四张，
按住方向键的四张（第 32 / 40 个 tick 按下、72 / 88 松手，左右各两张）一次都没有被选中**。加上
手搭的水沟里它们都荡进水里，于是把那四张从 `SWINGS` 里删了（`SWINGS` 改成 `pub`，8 → 4 张；
`every_swing_card_releases_without_holding_a_key` 钉住"表里没有按方向键的牌"，先红后绿）。
`Prelude::Swing` 的 `dir` / `grip` 和 `frames` 里按住方向键的那几帧留着（钟摆要钩点在落地上方
才有用，那种地形有的那天把牌加回来），只剩单元测试盯着。`bot-seat` 的
`the_rope_travel_estimate_covers_the_latest_swing_release` 去掉了"最晚一张牌晚于拉动时长"那半条
（现在 `swing_release_latest` = 36，`ROPE_TRAVEL_TICKS` 回到 80；"取大的那个"那行代码没动）。
删后重跑同样四跑：**每一局的胜者、回合数、绳索、荡、伤害逐局相同**（只有节点少了：每回合推演数
1,198 → 1,180、1,117 → 1,099、907 → 882、860 → 835），`search_size` 上限 9,817 → 5,893（粗网格）、
10,813 → 6,889（默认网格）。本机验证了：`cargo test -p bot -p bot-seat` 全过（bot 34 过 1 忽略、
lib 5、bot-seat 4）、`clippy -D warnings`（抓到一条常量断言，删了）、fmt。跳过的验证：删牌之后
闸表本机没有重跑（推送之后 CI 第 32 轮 42 条全过，第 42 条 41 / 35 ms、`ropes c0=2 c1=0`，见 §3）；
对手是人时没有数；默认网格上没有分牌数；新加的三条测试没有做变异验证。已推送为 `2f8bab3`，
GitHub Actions 第 32 次运行第 1 次尝试就全绿（§3）。

**数一数只有荡才过得去的位置**（2026-12-17；说明见 `README.md`「荡 + 松手」里的「只有荡才过得去
的位置有多常见」）：§8 原来写着"`driver::reach` 只探不荡的绳"，**这是记错了** —— 它的绳索那一遍一直是
开着绳索的 `decide`，`rope_landings` 里荡的牌早就和不荡的绳排在一起（2026-12-16 那一刀加的），所以
"只有荡才过得去"的位置一直被算在 `rope-only` 里。这一刀把它拆成两问：`BotConfig` 加一个开关
`swings`（默认开；`false` = 绳索那一层每个方向只甩一根不荡的绳，`rope_probes` / `rope_landings` /
`search_size` 跟着变），`reach` 搜四遍 —— 站着、动一步、只甩不荡的绳（`Reach::OnlyByRope`）、再把
四张荡 + 松手的牌也甩一遍（新的一类 `Reach::OnlyBySwing`）。`Walled` 多一项 `only_by_swing`，
`walled` 那行多一个数（`… rope-only {}, swing-only {}, nothing {} …`，8 个数）；`roped` 括号里的
"其中"现在两类都算。TDD：`a_position_only_a_swing_and_release_reaches_is_counted_apart_from_rope_only`
（水沟是 `OnlyBySwing`、深坑还是 `OnlyByRope`、合计两类各一、`roped_only_by_rope` 两类都记）和
`without_the_swing_cards_the_bot_cannot_cross_the_gap`（`swings = false` 时一局里 0 次荡、第一回合
敌人不掉血）先红（`OnlyBySwing` 不存在）后绿；两条 `bot_match_*walled*` / `*bridged*` 的闸改成 8 个数。
变异只临时做过一次：把荡强行开着，`without_the_swing_cards…` 红在 1 ≠ 0。**数出来的**（release，
32 个种子，粗网格，和数桥位同一组）：经典 bot 对 bot 567 次决策 543 / 11 / 0 / **0** / 13，岛屿
364 次 360 / 4 / 0 / **0** / 0，对基线经典 343 次 328 / 11 / 0 / **0** / 4，对基线岛屿 277 次
267 / 7 / 0 / **0** / 3 —— **1,551 次决策里"只有荡才过得去"和"只有绳索才打得到"都是 0**；35 次
甩绳（18 次荡）全在站着本来就打得到的位置上。四跑的局和数桥位那一跑逐局相同（`swings` 默认开着，
着法没变）。本机验证了：`cargo test --workspace` 257 过 0 败 2 忽略、`clippy -D warnings`、fmt。
跳过的验证：闸表本机没有重跑（不改着法）；`--fine` 上没有量；对手是人时没有数；`bot-seat` 没有
`--no-swings`；新加的两条测试没有做正式的变异验证。已推送为 `84e3874`，GitHub Actions
第 34 次运行第 1 次尝试就全绿（§3）。

**变异验证剩下的**（2026-12-18；每条红在哪一行见 `README.md`「钢梁」里新加的两张表和「荡 + 松手 → 钟摆」）：
数桥位那两条闸 17 条（`scripts/bot-mutations.sh` M21–M37；脚本也能改 `bin/bot-match.rs`，参数可以给好几个
前缀）—— 14 条红；3 条全绿的都只多花时间、不改量出来的数（竖放的钢梁也试、同一个矩形多问几遍、不试头顶
正上那个方向）。**原本漏掉的两条补了闸**：`turn_starts_with` 一个位置都不问桥 → 全绿（`Bridged::decisions`
连没问过的决策也数，报告里的 `asked` 和 `walled` 那一行的决策数永远对得上）→ 改成只数问过桥的
（`9100b10`，先看着合计那条测试红在 `(5, 3, 2, 1, 2, 50)` 对 `(4, 3, 2, 1, 2, 50)`）之后红在 `asked` 0 对 1；
报告里 `asked` 和 `footing` 对调 → 全绿（`--max-ticks 2` 那一局两个数恰好都是 1）→ 新加单元测试
`bridged_line_prints_its_five_numbers_in_order` 之后红。合计那条测试里加了一次"铺了和不铺一样"（0 → 0），
`more` 用 `>=`、`double` 不看"更狠"这才抓得住。sim-dev 的 `girders_hud` 8 条（新脚本
`scripts/sim-dev-mutations.sh` H1–H8）—— 7 条红；虚线框画成实线原本全绿（测试只看顶边有没有画上的
格子），加了"顶边也要有空格"一句之后红。钟摆场景九种拿法（临时的场景变异，脚本不进仓库）：**雨檐不靠**
—— 任意一级、两级、三级全拿掉那条闸都全绿；拿掉 B 头上的顶篷，"关着绳索 B 不掉血"那半句红（B 掉
100 血）。场景没改，结论记在 `pendulum_scene` 的注释里。本机：`cargo test --workspace` 260 过 0 败
2 忽略、`clippy -D warnings`、fmt。跳过的：闸表本机没有重跑（不改着法）；拿掉雨檐之后只打了关着绳索
的那一局（bot 选出来的牌没打中 B），没有把 408 张牌一张一张铺开试。已推送为 `e8ff4b5`（和
`9100b10`、`474ea7f` 同一次推送），第 37 次运行第 1 次尝试就全绿（§3）。

**默认网格上量荡和桥位**（2026-12-18；只量不改着法，没有改一行代码；表在 `README.md`「铺一根钢梁之后
打得更多的位置有多常见」末尾）：`bot-match --bridged --fine`（蕴含 `--walled`）四跑 —— 经典 / 岛屿
× 对手是同一个 bot（不搜绳索）/ 基线，同一组 32 个种子、每格 64 局、10,813 个候选一回合，四格并行
一共 25 分钟（最慢的一格经典图 bot 对 bot 约 23 秒一局；脚本 `target/hv/bridged-fine.sh`，输出
`target/hv/bridged-fine-*.txt`）。**1,381 次决策里"只有荡才过得去"和"只有绳索才打得到"都还是 0**
（粗网格 1,551 次里也是 0）；19 次甩绳里 11 次荡，全是"拉着拉着松手"的前三张，按住方向键的四张
0 次。"铺完更狠"45 次（3.3%），比粗网格的 100 次（6.4%）还少；"翻倍以上"20 次（粗网格 42）；
"原本打不到"0 次（粗网格 1）；岛屿图 bot 对 bot 324 次里 0 次。粗网格上"动一步 / 都打不到"的 53 次
在默认网格上是 4 次 —— 细网格上站着的炮更多，钢梁多换来的那一炮更小，和绳索"细网格上被选的次数
更少"是同一个方向。按这个量法，"bot 学会用钢梁"在默认网格上比粗网格上更不急。四跑回放都一致
（`replay … 0 diverged`）。跳过的：还是只试横放、只试虫子周围那一圈、不算对手在钢梁那一回合的
回击；对手是人时没有数；`--rope --reply` 的组合在默认网格上没有重跑；闸表本机没有重跑（不改
着法）。已推送为 `a140963`，第 38 次运行第 1 次尝试就全绿（§3）。

**站着不动、没有炮值得开时也结束回合**（2026-12-18，用户定的小决定，§8 第 3 条 (e)；表在
`README.md`「甩了绳就不开火」后面那一段）：`decide` 里"只管动过之后"那个条件去掉了 ——
最好的一炮一项都不涨（伤害 ≤ 0、位置也不涨）就发 `EndTurn`，站着不动和动过之后都一样；
预算 0 或者全都 `Unknown` 的保底着法没变。先写的闸
`a_bot_that_stands_still_and_has_nothing_to_shoot_ends_the_turn_instead_of_firing`（深坑、绳索
关着：第一个回合里没先动、`EndTurn` 恰好一帧、`Fire` 一帧都没有），改之前红在 `EndTurn`
0 对 1；变异 M9 掉了个头（现在改的是把 `mem.used` 加回去），红在同一句。粗网格上改之前、
改之后各六跑（每格 64 局）：对基线的四跑**逐局相同**（赢家和回合数 256 局全同，打出的伤害、
先动、甩绳逐项相同），多出来的 `passes` 是 3 / 4 / 4 / 3，和 `--walled` 数出来的"都打不到"
（2 / 4 / 4 / 3）加 1 个 bot 没带绳索的"只有荡"位置正好对上；bot 对 bot 经典图 34 : 30 不变、
64 局赢家全同、2 局回合数少了一两个，打出的伤害 20,730 → 20,714 对 19,729 → 19,707，岛屿图
逐局相同。本机：`cargo test --workspace` 261 过 0 败 2 忽略、`clippy -D warnings`、fmt；
闸表本机为这一刀重跑了（它改着法）：**42 条全过**（第 39 条 42 / 54 ms、17 / 23 tick，2,569
tick，`0x58fb5a698a1836b4`；第 41 条 71 / 61 ms、29 / 29 tick，1,705 tick，
`0x0a89efb33a63522e`；第 42 条 59 / 51 ms、0 tick，2,070 tick，`ropes c0=2 c1=0`，
`0x61c47f9a56a19c3e`）。顺手看到的一个数：经典图、bot **不带**绳索、对基线的那一格
（`--walled`，349 次决策）里有 1 个"只有荡才过得去"的位置 —— 以前四跑量的都是带绳索的格子，
这一格没量过；bot 没带绳索，在那个位置它结束回合。跳过的：对手是人时没有量；默认网格上
没有重跑（不碰搜索，只换掉打不中的那一炮）；联机里仍然没见过 `passes ≥ 1` 的对局（闸表的
三张图上走不到这一步）。已推送为 `0818f91`（和交接 `42bd982` 同一次推送），第 39 次运行第 1 次
尝试就全绿（§3）。

**托管 bot 默认开着应着**（2026-12-18，用户定，§8 第 2 条 (c) 的一半）：`roomd -bot-reply` 和
`matchd -bot-reply` 的默认值从关改成开 —— 开着 `-bot-preludes` 的房间里，补位和接管的 bot
动之前也替对手搜一遍回击（粗网格上量过 560 : 464，一次决策最长约 83 ms）。关掉是
`-bot-reply=false`（开发脚本 `BOT_REPLY=0`），撮合器把"关"也递给房间；`bot-seat` 自己的
`--reply` 和库里的 `BotConfig::reply` 默认都还是关；`-bot-preludes` 的默认值没动。先改的闸：
第 28 条不再显式给 `-bot-reply`、要求补位的 bot 是 `reply=true`（改默认之前红在 "did not
enable preludes and the default reply"，改之后绿）；第 29 条显式给 `-bot-reply=false`、要求接手
的 bot 是 `reply=false`（变异：去掉撮合器递 `-bot-reply=false` 的那一句，红在 "did not enable
preludes with the reply switched off"，其余 41 条绿）；第 42 条的 welcome 那一行先改成验
`reply=true`，改默认之前红在它上面，改默认之后红在 "never chose a rope" —— 开着应着时先手在
那张挑过的图上不再甩绳（绳索把虫子拉到一个没遮挡的地方，算上对手的回击之后赢不了站着打，
这是对的行为），所以第 42 条改成**显式关掉**应着（`-bot-reply=false`，welcome 验
`reply=false`）：它要的是绳索那一条路被走到。那一局（绳索 + 应着）一次决策最长 116 / 112 ms、
想完落后 53 tick（提前量 60 tick）；只开绳索是 55 / 41 ms、23 / 17 tick。第 39 条的两个 bot
现在是开着应着打的。本机闸表（改完之后）：**42 条全过**（第 39 条 72 / 65 ms、35 / 29 tick，
1,711 tick，`moved c0=4 c1=1`，`0x3676e8454682fd08`；第 41 条 66 / 60 ms、29 / 23 tick，1,699
tick，`0xa8c6b7784d37d8a4`；第 42 条 55 / 41 ms、0 tick，2,064 tick，`ropes c0=2 c1=0`，
`0x2a1fefd355ed27d0`）。本机 `go test ./...`、`go vet`、`gofmt`、`cargo clippy -D warnings`、
fmt、`cargo test --workspace` 261 过 0 败 2 忽略。跳过的：对手是人时没有量；默认网格上没有
重量（这一刀不改搜索）；~~绳索 + 应着联机里没有闸~~ ✅ 2026-12-22 第 47 条（离线在默认网格上量过 126 : 130、128 : 128，
在噪声里）；qemu 下开着应着的耗时没量。闸表跑完之后 `/tmp` 里留下二十来个 `tmp.XXXXXXXXXX`
目录（都是闸表的临时目录，Windows 上 `roomd.exe` 没退干净时 `rm` 删不掉，§6 第 25 条）——
确认没有 `roomd` / `gated` / `matchd` 进程之后手动删了。已推送为 `3d27ed0`（和交接
`fbdb2a4` 同一次推送），第 40 次运行第 1 次尝试就全绿（§3）。

**托管 bot 的前奏也默认开**（2026-12-18，用户定，§8 第 2 条 (c) 的另一半）：`roomd
-bot-preludes` 和 `matchd -bot-preludes` 的默认值从关改成开 —— 补位和接管的 bot 默认会先动
一步再开火、动之前算对手的回击（上一刀）。关掉是 `-bot-preludes=false`（开发脚本
`BOT_PRELUDES=0`），撮合器把"关"也递给房间；`bot-seat` 自己的 `--preludes` 还是默认关（它
单独跑的时候想的时间从提前量里扣）。先改的闸：第 28 条两个开关都不给、要求补位的 bot 是
`preludes=true reply=true`（改默认之前红在 "did not get the default preludes and reply"）；
第 29 条两个都显式关掉、要求接手的 bot 是 `preludes=false reply=false`（变异：去掉撮合器递
`-bot-preludes=false` 的那一句，红在 "did not get both switches passed as off"，其余 41 条绿；
还原之后文件的 sha1 和变异之前相同）；第 39 条改成 `roomd` 什么开关都不给，"每个 bot 至少
动过一次"同时验默认值到了子进程（改默认之前红在两席的 "never moved before firing"）。改默认
之前那一遍闸表还红在第 13 条（`mixed`）上：bot 的 `BadStamp` 偶发（§6 第 20 条，本机停顿），
和这一刀无关，重跑即绿。本机闸表（改完之后）：**42 条全过**（第 39 条 70 / 63 ms、29 / 29 tick，
1,711 tick，`moved c0=4 c1=1`，`0x3676e8454682fd08`；第 41 条 67 / 61 ms、29 / 29 tick，
1,705 tick，`0x0a89efb33a63522e`；第 42 条 56 / 41 ms、0 tick，2,064 tick，`ropes c0=2 c1=0`，
`0x2a1fefd355ed27d0`）。本机 `go test -count=1 ./...`、`go vet`、`gofmt`、`cargo clippy
-D warnings`（退出码 0）、fmt、`cargo test --workspace`（261 过、0 败、2 忽略）都绿。跳过的：
对手是人时没有量；qemu / 慢机器上默认配置的耗时没量（480 Hz 下前奏 + 应着的决策最长
83 ms、吃掉提前量 60 tick 里的 35 tick；60 Hz 的房间里是 5 tick）；默认配置对"只站着打"的
托管 bot 的胜负没有量（`bot-match` 量的是两边都开着前奏、只差应着的那一组）。已推送为
`ab7d766`（和交接 `f068cdc` 同一次推送），第 41 次运行第 1 次尝试就全绿（§3）。

**库的默认值 `BotConfig::reply` 也改成开**（2026-12-18，用户定，§8 第 2 条 (c) 的最后一项）：
`BotConfig::default()` 的 `reply` 从关改成开，默认预算从 1,984 涨到 11,488（默认网格上开着
应着的搜索上限：1120 + 8 × 108 + 9 × 1056）。联机的 `bot-seat` 不受影响 —— 它的 `--reply`
还是默认关、预算自己定，托管 bot 的开关由 `roomd` 递下来。`bot-match` 不带开关时跟着库的
默认值（抬头那一行 11,488 个候选），`--reply off` 关掉（原来 `--reply` 只能开）；闸里用的
`small()` 那张小网格显式关掉应着（它的预算盖不住应着那一层，要应着的闸用 `answering()`），
前奏代价那条闸只量前奏。TDD：`the_default_budget_covers_the_default_search` 先加一句"默认
配置开着应着"（改之前红在这一句上），改完 `reply` 之后红在预算不等于搜索规模（11,488 对
1,984），预算改了才绿；新闸 `bot_match_reply_off_drops_the_reply_pass` 在加 `--reply off`
之前红在 "no candidate count in the header"（`off` 被当成未知参数）。本机：`cargo test
--workspace` 262 过、0 败、2 忽略，`cargo clippy -D warnings` 退出码 0，fmt 干净；CI 那一步
的基线（`bot-match --seeds 8 -v`）本机 release 16 胜 0 负、伤害 6400 对 380、5 秒
（`--reply off` 是 4 秒、6400 对 457；Linux runner 上改之前那一步是 5 秒）。一次决策的耗时
（本机 release，手搭的局面上，`measure_search_cost`）：默认配置 74 ms 对只开前奏的 43 ms ——
赢不了站着打那一炮的决赛者不搜应着，多数回合用不到上限；默认网格上双方都是搜索 bot 的
长局里一次 0.2–0.3 秒是之前量过的数，这一刀没有重量。跳过的：默认配置（应着开）对
`--vs old`、对只开前奏的 bot 的胜负在默认网格上没有重量（之前量的是胜场基本对半、净伤害
多 5–9%）；qemu 下的耗时没量。已推送为 `85225f8`（和交接 `17ff571` 同一次推送），第 42 次
运行第 1 次尝试就全绿（§3）。

**结算链路的端到端测试**（2026-12-18，用户选的；`hosts/matchd/settle_test.go`）：两条测试
共用一套起法 —— `newChain` 用 `go build` 编出 gated / matchd / roomd / roomcli（连库时再加
apid），`gated -genkey` / `-gen-service-token` 生成钥匙和服务凭据，起账号模式的 gated、apid、
matchd（`-api`、`-fill-after 1s`、`-hz 480`、`-ticks 20000`、`-bot-nodes 900`），roomcli 用
dev 平台登录、排队、和补位的 bot 把一局打完（1,600 tick 上下，10–14 秒）。缺 wasm 或
`bot-seat` 时跳过（`WORMS_REQUIRE_WASM=1` 时判失败，和别的联机测试同一个办法）。
- `TestMatchSettlesThroughApid`（本机和 CI 都跑）：apid 是 `httptest` 的替身，只收带服务
  凭据的 POST，把两次调用的参数记下来。开局之前正好一次 `/v1/battle/start`，`players` 是
  登录那个人的 id 加 `,0`（席位 1 是 bot）；收场之后正好一次 `/v1/battle/settle`，battle id
  和开局那一次相同，赢家和 tick 和客户端最后那一行相同，终局哈希和客户端独立算出来的一样
  （roomd 报 `0x%016x`，roomcli 打印 `hash=%#016x`）。
- `TestSettlementReachesTheDatabase`（只在设了 `PG_TEST_URL` 时跑 —— CI 的闸表作业，
  `PG_REQUIRED=1`）：真的 apid + PostgreSQL。gated 也连同一个库（钱包那一行引用 `player(id)`，
  登录的人得在这个库里；登录名带上时间戳，CI 里几个包的测试共用一个库）。等到 matchd 转发
  的那一行 `settle   <battle>: settled (winner seat N)`，再去库里看：`battle_record` 那一行是
  'settled'，赢家 / tick / 哈希是房间报的，登录的人的金币是 `econ.RewardWin`（赢）或
  `RewardRest`（没赢），`wallet_ledger` 里 `reason='battle_reward'` 的正好一条。
本机：替身那条绿（两次 14.4 秒、10.1 秒），`go test ./...` 全绿、`go vet ./...` 和 gofmt 干净，
跑完没有留下 roomd / bot-seat 进程。变异（三处，改回去之后文件的 sha1 和改之前一样）：
roomd 收场后不报 apid → 红 "roomd never reported the outcome to apid"；matchd 开房间前不记
开局 → 红 "apid recorded 0 battle starts, want 1"；roomd 报的哈希翻一位 → 红 "the room
reported final hash 0xe6528f9e451d4513, the client computed 0xe6528f9e451d4512"。已推送为
`c29cc2f`（和交接 `e3818f2` 同一次推送），第 43 次运行第 1 次尝试就全绿（§3）—— 真 apid +
PG 那条在 CI 里跑了并过了。跳过的：PG 那条本机跑不了（本机显示 SKIP），要做它的变异只能在
CI 里或本机装 PG；结算事务本身（幂等、发钱、等级分）由 `svc/econ` 的测试盖着，这里没有为
它做变异；~~roomd 结算失败后的退避重试没有端到端测试~~ ✅ 同一天有了（见下一段）。

**apid 的 HTTP 测试**（2026-12-18，用户选的；`hosts/apid/main_test.go`）：`server` 原来直接
拿 `*econ.Econ`（只有 PostgreSQL），这一刀把它换成 `economy` 接口（8 个方法：钱包、购买、
收据、装饰物列表和购买、战绩、开局、结算），测试换成假的 `fakeEcon`（每个方法回同一个错、
记下收到的参数）和假的 `whoFunc`（三个会话：玩家 5、被门拒的 403、门不应答的 502）——
这一层在本机跑、本机做变异。四张表 + 两条"参数原样交给经济库"：
- `/v1/battle/start`：GET 405；没有 / 错的凭据 401（会话不算凭据；没给 `-service-token`
  时整条接口关着，带对了也 401）；`players` 不是号码、缺 `players`、缺 `battle` 各 400；
  开局 200 `started`；重复开局 409；库出错 500。
- `/v1/battle/settle`：缺 winner / tick 不是数或超过 32 位 / 缺 battle 各 400；200 `settled`；
  重试 200 `already settled`；没开过的那一局 400 带经济库的原话。赢家 -1（没有赢家）也原样
  交给经济库。
- 会话那几条（钱包、战绩、装饰物、购买、dev 收据、装饰物购买）：没有会话 / 不是 hex /
  拿凭据当会话 401；门拒了回门的码和原话（403 / 502）；购买和装饰物购买没有幂等键 400、
  重复 200 `duplicate`、余额不够 402、没有这件东西 404；dev 收据默认关着 403。
本机：`go test ./hosts/apid/` 1.2 秒绿；`go test ./...` 全绿、`go vet ./...` 和 gofmt 干净。
TDD：测试先写，红在编译（`cannot use f (*fakeEcon) as *econ.Econ`），接口加上才绿。变异五处
（改回去之后 `main.go` 的 sha1 和改之前一样）：凭据不比对 → 红 "got 200 started, want 401"；
重复开局不回 409 → 红 "want 409 battle already started"；结算出错不回 400 → 红 "want 400 econ:
no battle …"；tick 多 1 → 红 "econ settled [{b1 1 1641 …}]"；席位顺序反过来 → 红 "econ got
players [[7 0 5]], want [[5 0 7]]"。已推送为 `98087db`（和交接 `2f0c93e` 同一次推送），第 44 次
运行第 1 次尝试就全绿（§3）。跳过的：HTTP 层和真的 `*econ.Econ` 接在一起没有单测（`go vet`
只保证 `*econ.Econ` 实现了接口；真接线由 `hosts/matchd/settle_test.go` 在 CI 里验）。

**结算重试的测试**（2026-12-18，用户选的）：roomd 收场后报 apid 的那条循环原来是 `settle`
里的一段，这一刀抽成 `postOutcome(battle, url, cred, out, pause)`（`pause` 是等待，生产传
`time.Sleep`，测试传只记时间的），顺手修掉一处浪费：原来第 6 次失败之后还会再等 16 秒才打
"GAVE UP"，日志里也写着 "(retrying in 32s)"，其实没有下一次了 —— 现在最后一次失败直接打
"(no attempts left)"。两端各验一半：
- `hosts/roomd/settle_test.go`（单元，替身 apid 是 `httptest`）：六次都失败 → 6 次请求、等过
  1 / 2 / 4 / 8 / 16 秒（最后一次之后不等），每次都带同样的凭据和同样的事实；503 之后 200 →
  2 次、等过 1 秒；400 / 401 / 404 / 409 → 1 次、不等；apid 连不上（端口关着）→ 6 次。
- `hosts/matchd/settle_test.go`（端到端，真 roomd 进程）：替身第一次回 503 → 隔 1 秒第二次
  报的参数和第一次一个字不差，matchd 转发的日志里有 "attempt 1 failed: 503 … (retrying in 1s)"
  和 "settled (winner seat N)"；替身回 400 → 日志里 "refused: 400 Bad Request …"，等过第一次
  退避（1.5 秒）替身仍然只收到 1 次。替身多了一个可脚本化的 `answer`（第 n 次收到哪个路径回
  什么；0 = 照默认回 200）。
TDD：单元测试先写，红在编译（`undefined: postOutcome`）；只抽出函数、不改行为时红在
"pauses = 6, want 5"（第 6 次失败之后还在等）；不再等之后才绿。变异两处（改回去之后
`settle.go` 的 sha1 不变）：任何 >= 400 都算"被拒" → 端到端红 "apid received 1 settles by now,
want 2"；只有 5xx 才重试 → 端到端红 "never logged refused: 400 …"。本机：`go test ./...` 全绿
（`hosts/roomd` 1.1 秒、`hosts/matchd` 34 秒 —— 四局），`go vet ./...` 和 gofmt 干净，跑完没有
留下进程。已推送为 `b9fa314`（和交接 `12ee2b9` 同一次推送），第 45 次运行第 1 次尝试就全绿
（§3）。跳过的：六次都失败那条路没有端到端跑过（要等 31 秒；单元测试盖着
循环本身，端到端盖着"第一次 5xx 之后重试"）；"GAVE UP" 之后那一行 battle_record 停在
'running'（§17.9 里对账锚点要找的就是这种行）；这种行现在由对账兜底（同一天稍后做的，见下面
「对账也找没结算的对局」）。

**默认网格上量绳索 + 应着**（2026-12-18，用户选的；只量不改代码，数在 `README.md`「绳索」）：
应着已经是默认开，绳索在随机地图上的数还是应着默认关的时候量的，所以用今天的默认配置在
默认网格（`--fine`：上半周方向步长 16、8 档力度，每回合 105,853 个候选，不设预算上限）上
重量，每组 32 个种子、换边 64 局，另加一组"两边都搜绳索、只差对手算不算应着"。经典图上绳索
对不搜绳索 **33 : 31**、伤害 18,439 对 17,853（+3.3%），64 局里 17 局甩了绳（13 次是荡，全是
"拉着拉着松手"的前三张）；岛屿图 **32 : 32**、14,000 对 13,905，只在 1 局里甩了 1 次，两边各
淹死 110 只；开着绳索时再开应着 **34 : 30**、19,507 对 18,107（+7.7%），两边合计甩了 25 次
（19 次荡）。三跑 192 局回放全部一致，本机一共约 3 分钟。按图拆开
（`target/hv/split-matches.py`，没有进仓库）：32 张经典图里 31 张、32 张岛屿图里 32 张是"受测
一方坐一个席位赢、坐另一个席位输"，两席都赢的只有 1 / 0 / 2 张 —— 换边正好抵消，所以胜负只
反映那一两张图，几个百分点的差别要靠伤害、或者多得多的图才看得出。和 12-14 那次（每格
256 局）合起来，经典图上绳索对不搜绳索是 320 局 159 : 161、伤害 91,848 对 91,966。结论：绳索
照旧默认关，这个量法不支持改（改不改是用户的决定）。跳过的：没有同配置的对照组；"开绳索 +
应着对开绳索不算应着"那组对手也搜绳索，25 次绳分不开是谁甩的（`driver` 的合计不分配置）；
岛屿图没有量应着那一组；每格只有 64 局；托管（粗网格）的 bot 没有重量，它的绳索 + 应着联机
里仍然没有闸。

**对账也找没结算的对局**（2026-12-18，用户选的；OVERVIEW §17.9 第 6 步，说明见 `README.md`「经济 →
对账」）：`apid -reconcile` 除了对钱包，现在也列出开着超过 `-reconcile-age`（默认 1 小时）还停在
'running' 的对局（`econ.RunningBattles`，按开局时间从早到晚）；带 `-record-dir`（matchd 的录像目录）
时有 `<battle>.wrpl` 的从录像里重新算出赢家、tick、终局哈希（新的 `worms.ReplayOutcome`：读头部的
剧本 / 地图种子 / 内容块，一帧一帧喂 sim，`GameOver` 事件给赢家，最后核对终局哈希和头部一致），
再走 `Settle` 那个幂等事务；没有录像、录像放不出来的打印出来交给人，退出码 1；sim 只在真有录像
要放的时候才编译。先写的测试（红在三处 `undefined: ReplayOutcome` / `RunningBattles` /
`reconcileBattles`）：`worms/replay_test.go`（回放一局 120 tick 的替身房间录的像，三个事实相同；
头部哈希改一个字节、少一帧都报错）、`svc/econ/battle_test.go` 的 `TestRunningBattles` /
`TestReconciledBattleSettlesOnce`（PG，只在 CI）、`hosts/apid/reconcile_test.go`（假的经济库 + 真 sim
录的 0 帧录像，报告的每一行和退出码；"不去结算"的变异红过一次）、`hosts/matchd/settle_test.go` 的
`TestReplayYieldsTheRoomsFacts`（真打一局，录像回放出来的三个数 == 房间报给 apid 的；"不看
`GameOver` 事件"的变异红）和 `TestReconcileSettlesAStuckBattleFromItsReplay`（真 apid + PG + 录像的
端到端：有录像的那局从录像结算、库里那一行是录像里的三个数、金币只发一次；没录像的只报出来、退 1；
只在 CI）。本机 `go test ./...` 绿、`go vet`、gofmt（新加的 PG 那三条本机跳过）。跳过的：对账没有定时跑、没有接进任何
作业；`-reconcile-age` 没有和一局最长多久对照过；回放只验过 roomd 录的（带内容块）和默认内容那两种
（没录像的标 aborted 是同一天的下一刀，见下面）。已推送为 `aa13daa`（和交接 `41c7a92` 同一次
推送）：第 47 次运行红在那处 SQL 少引号，修在 `2241a9a`，第 48 次运行全绿 —— PG 那三条第一次过
（§3）。

**没录像的对局标 aborted**（2026-12-18，用户选的；OVERVIEW §17.9 第 6 步的后一半，说明见 `README.md`
「经济 → 对账」）：`apid -reconcile -reconcile-abort` —— 找过录像目录（给了 `-record-dir`）而没有
`<battle>.wrpl` 的卡住对局，标成 'aborted'（迁移 `006_battle_aborted.sql`：`battle_record.status` 的
匿名 CHECK 换成三个值的，名字沿用 Postgres 起的 `battle_record_status_check`）。`econ.AbortBattle` 和
`Settle` 同一个闸门（`WHERE status = 'running'`）：不发金币、不动等级分、不记战绩；结算过的不能再标、
标过的不能再结算（晚到的上报得到 settled=false，apid 回 `already settled`）。没给 `-record-dir` 时
不算"没有录像"，不标；录像在、放不出来的仍然交给人。汇总行多了 aborted 一项，标掉的算处理过了
（不再让退出码是 1）。先写的测试（红在 `e.AbortBattle undefined` 和 `reconcileBattles` 的参数个数）：
`svc/econ/battle_test.go` 的 `TestAbortedBattlePaysNothing`（PG：status / ended_at、两个真人的钱包和
战绩都是空的、再结算 / 再标 / 标一个结算过的 / 标一个没开过的都是 false）、`hosts/apid/reconcile_test.go`
的 `TestReconcileAbortsBattlesWithoutAReplay`（假的经济库：只标 `b-noreplay`、坏的录像仍然没解决、
没给目录不标；"不去标"的变异红过一次）、端到端那条 `TestReconcileSettlesAStuckBattleFromItsReplay` 多了
一段（带 `-reconcile-abort` 再对账：那一行变 aborted、金币不变、退 0、晚到的结果回 `already settled`；
第三次两局都不在列表里）。另外 `TestRunningBattles` 走的时候把它拨到两小时前的那一行拨回来 ——
几个包共用一个库，别的包的对账带着 abort 会把它标掉。本机 `go test ./...` 绿、`go vet`、gofmt。
已推送为 `859edf1`（和修 SQL 引号的 `2241a9a` 同一次推送），第 48 次运行全绿（§3）：迁移和
`TestAbortedBattlePaysNothing` 在 CI 里过了。跳过的：对账定时跑还没做；
aborted 的局没有通知玩家（没有通知系统）；`-reconcile-abort` 默认关着（用户定了：保持默认关，
手动跑的时候自己加，录错了目录不会把别人的局标掉）。

**对账定时跑**（2026-12-18，用户选的；OVERVIEW §17.9 第 6 步的"每 10 分钟一次"，说明见 `README.md`
「经济 → 对账」）：`apid -reconcile-every 10m` 让服务进程自己每 10 分钟跑一遍对账（和 `-reconcile`
那一次同一组开关：`-record-dir` / `-reconcile-age` / `-reconcile-abort`）。把 `main` 里那一段抽成
`reconcileRun`（一遍完整的对账：先钱包不符、再卡住的对局，回两个数）；`reconcileLoop` 每 `every`
一轮，出错只记 `WARNING`、不停，有问题记 `WARNING`、干净记一行普通的；报告经 `logLines` 一行一条进
服务日志；和命令行那一次共用一个惰性的 wasm opener。先写的测试（红在 `undefined: reconcileRun` /
`reconcileLoop`）：`TestReconcileRunReportsBothHalves`、`TestReconcileLoopKeepsGoing`（假的经济库，
本机跑；"出错就停"的变异红在 "the loop ran 2 rounds, want at least 6"）、`hosts/matchd` 的
`TestReconcileLoopSettlesAndAbortsStuckBattles`（接线：真 apid 带 `-reconcile-every 1s
-reconcile-abort` 起着，两局卡住的对局被定时的那一轮一个从录像结算、一个标 aborted；`newChain` 多了
给 apid 的额外参数；PG，只在 CI）。本机 `go test ./...` 绿、`go vet`、gofmt。跳过的：接线的端到端
第一次是推送后的那次 CI；没有在真跑的服务里开着看过（每轮的耗时、日志的量没量）；定时跑没有默认开
（默认 0 = 不跑），隔多久是上线时的运维决定。

**本机跑 PG 测试**（2026-12-18，用户选的）：`scripts/pg-local.sh` 把一个便携版的 PostgreSQL 17.10 放在
`target/pg/`（EDB 的二进制包，第一次下载约 330 MB，只解出 bin / lib / share；Git Bash 自带的 unzip 里
`*` 不跨目录，要用 Windows 自带的 `tar.exe`），`initdb` 到 `target/pg-data/`，只听 127.0.0.1:5499、
trust 认证。`test`（默认）先 `DROP SCHEMA public CASCADE`（和 CI 每次新的容器一样）再
`PG_REQUIRED=1 go test ./...`，跑完关掉；`up` / `down` / `psql` 手工用；`gates` 让闸表的 gated 也连它
（`GATED_DB`）。本机第一次跑：全套 `go test` 7 个包绿（matchd 88 秒、econ 3 秒、gated 1.5 秒），闸表
42 条全过、账号存储 = postgres；库没起着时 `PG_REQUIRED=1` 让 `TestRunningBattles` 红在连不上。它当场
抓到三处：定时跑那条端到端的接线（apid 没带 `-record-dir`，CI 第 50 次运行就红在这）和它断言里的
空列；`svc/econ` 两条测试的对局名是固定的，同一个库跑第二遍会"已经记过了"（现在带上时间）。跳过的：
账号存储那两条 PG 变异（去掉 `ON CONFLICT`、去掉 `expires_at > $2`）还没有在它上面跑过；只接了
Windows 这台开发机。

**多房间的 battle**（2026-12-18 `core.Battle`，2026-12-20 `battled` + `matchd -battle`；模型自己排的
下一刀 —— 把服务端的替身换成正式的形状；说明见
`README.md`「撮合 → 多房间的 battle」）：`core.Battle`（`core/battle.go`）按客户端 `Hello` 里的房间号把连接
分给同一个进程里的多个 `core.RoomHost`（不认识的房间回 `Reject(NoSuchRoom)`；`Start` / `Abort` / `Rooms`；
`Hello` 前的 `Auth` 递给房间，别的帧当场拒），房间由宿主给的 `RoomOpener` 开，`Battle` 不知道 worms 的存在
（`worms.HelloRoom` 是它唯一需要的解码器）。`hosts/battled` 用它：一个游戏端口、一个控制端口
（`/v1/room/start`、`/v1/room/abort`、`/v1/rooms`，`Authorization: Service <hex>`），开房前把正文里能错的
都查一遍（见 README），收场后结算。`matchd -battle URL` 让撮合器改走它（`-roomd` / `-bot-seat` /
`-ticket-key` 不再要，`-service-token` 连 `-dev` 也要；`-rules` / `-record-dir` / `-wasm` 在这条路上被拒，
它们是 battled 的参数）。roomd 的结算上报、bot 拉起、种子 / 录像目录、日志抽到 `hosts/internal/roomutil`，
roomd 和 battled 共用（roomd 的行为不变；闸表重跑的情况见下面）。先写的测试：`worms/battle_test.go`
五条（红在 `undefined: NewBattle`）、`hosts/battled/main_test.go` 三条、`hosts/matchd/battle_test.go`
一条（红在 matchd 不认识 `-battle`）。**端到端那条第一次跑抓到一处**：battled 把每个有 bot 票的席位都当成
"开局就坐着"，人拿着票进来撞 `SeatTaken` —— 修成只让 `fill` 的席位先坐；两处变异（battled 那个条件、
matchd 的 `fill` 标记）各红一次。另一处是重构 `launcher.open` 时漏了给人票填地址（链路测试红在
"the queue answer is incomplete: addr"），补上。本机：`go vet`、gofmt、`go test ./...` 全绿（matchd 51 秒、
battled 9 秒、worms 4 秒）。**闸表在本机没有跑出一次全绿**（工作区上 6 次：第 1 次是 `Relay` 加时间戳的真 bug，修了；
之后 5 次各红 9–23 条，都在 3way / spoof-seat / match-grace / custom-rules / rust-drop-frame 这类客户端要按节拍送输入的闸上，
症状是整局慢下来、客户端晚几十毫秒到几秒、被 `BadStamp` 拒，服务端和客户端**同时**慢）。对照：同一台机器把这份改动
`git stash` 掉、在 HEAD 上跑整表，42 条全过一次；同一条局（3way、spoof-seat）用 HEAD 和工作区的 roomd 交替各跑 8 局，
HEAD 16/16、工作区 15/16 干净（唯一一局红的是整局拖到 17 秒的那局）；roomd 在这些闸上的代码两边相同（diff 只有 bot 和
结算两条路）。判断是这台机器在整表负载下的节拍抖动，没找到和这份改动有关的证据 —— 裁判是 CI：推送后的第 52 次
运行整表全绿（42 条，6 分 06 秒，见 §3）。跳过的：battled 没有优雅收场（Ctrl-C 掐断正在打的局、
不结算）；`-race` 只在 `worms/battle_test.go` 上跑过，没在 `hosts/battled` 上跑；控制接口的 401 / 409 /
录像名默认成对局号这三条只见过绿，没做变异；真 apid + PostgreSQL 的结算链路还是走 roomd，没有走
battled 的版本；`scripts/dev-match.sh` 没有改成可以走 battled。

**bot 走 Redis Stream**（2026-12-20；模型自己排的下一刀 —— §6.5 那条 `battle → botworker` 的正式形状；
说明见 `README.md`「撮合 → bot 走队列」）：`hosts/internal/taskqueue` 是队列（`Queue` 接口：`Push` /
`Next` / `Ack` / `Pending` / `Len`；`Redis` = Stream + consumer group，`XADD … MAXLEN ~ 10000` 满了丢最老的，
`XACK` 认领，`XAUTOCLAIM` 把过了 claim-after 没认领的换个人拿到；`Memory` = 进程内的同一形状，测试和
单机用）。`roomutil.BotTask`（JSON）是任务正文，`BotTask.Args` 是它落到 `bot-seat` 的参数，本机的 `Bots`
和走队列的 `QueuedBots`（`Spawn` = 推进队列，`Stop` 什么都不做）共用，两个都是 `roomutil.Spawner`。
`battled -bot-queue redis://…`：有 bot 的房间不再要 `-bot-seat`，票以 hex 跟着正文走、不落文件；两个都不带
的 battled 开有 bot 的房间回 400。`hosts/botworker` 是消费者进程：`-queue` / `-bot-seat` 必给，
`-stream bot-tasks` / `-group bots` / `-consumer 主机名-pid` / `-claim-after 30s` / `-max-bots 32` /
`-stop-within 10s`；拉起 `bot-seat` **之后**才 `XACK`（起来之前挂掉的那一份由 claim-after 兜底；bot 中途
死了是房间的事 —— `OnAbandoned` 再要一个），看不懂的任务认领掉，Ctrl-C 等 bot 最多 `-stop-within` 再杀。
依赖：`github.com/redis/go-redis/v9 v9.22.0`（再新的要 Go 1.26，本机切不过去：`unknown GOEXPERIMENT
synctest`）和测试用的 `miniredis/v2 v2.40.0`。先写的测试（都先看过红）：`taskqueue_test.go` 五条、
两条实现各跑一遍（红在 `undefined: NewRedis` 这类编译错上）；`roomutil/botqueue_test.go` 两条（红在
`undefined: NewQueuedBots`）；`battled/main_test.go` 加 `TestBotsGoToTheQueueWhenThereIsNoBotSeat`（红在
battled 不认识 `-bot-queue`）；`botworker/main_test.go` 的 `TestBotsFromTheQueuePlayAMatch`（红在没有
botworker 这个程序；之后两次红都是测试自己的接线：控制端口还没应答就开局、要结算却没给 `-record-dir`）。
变异：botworker 起来后不认领（红在"2 条还没认领"）、任务丢 `resume`（红在单元测试）。**中途抓到一个
真 bug**：`Memory` 第一版拿交出去的**时间**比先后，同一拍里读出去的三条 `time.Now()` 读数相同
（Windows 的时钟一拍才走一次），重投的先后就乱了（本机 `go test` 八次里红过一次 `got "two", want "one"`，
缩短 claim-after 后稳定复现）；改成按流里的位置（`seq`），"按时间比"那个变异 3 次全红。本机：`go vet`、
gofmt、`go test ./...` 全绿一次（matchd 81 秒、taskqueue 22 秒、battled 25 秒、botworker 11 秒、worms 5 秒）。
跳过的：~~**真 Redis 没跑过**（本机 `redis-server` 是 3.0.504，没有 Stream；CI 里也没有 Redis 服务，
只有 miniredis）~~ ✅ 2026-12-21 CI 带 redis 容器，见下面「真 Redis」；~~带 `-ticket-key` 的房间走队列（botworker 把 hex 落成票文件那条）
没有端到端~~ ✅ 同日（`TestTicketedBotsFromTheQueuePlayAMatch`，见下面「bot 走队列的两条端到端」）；
~~"botworker 挂在 bot 起来之前、另一个 botworker 接手"只有队列层的测试，没有进程级的~~ ✅ 同日（`TestAnotherWorkerTakesOver…`，
用的是"拉不起 bot"；worker **进程**被杀的那种仍只有队列层的）；botworker 的
Ctrl-C 收场没有测试；~~`-race` 没跑~~ ✅ 同日本机 25.8 秒、CI 从第 80 次运行起带上；闸表没重跑（这一刀没碰 roomd）。**下一步**（按大小）：撮合队列
放进 Redis（见下一段）、`StartBattle` 换成 gRPC。CI 第 53 次运行全绿（§3）。

**撮合队列放进 Redis**（2026-12-20；模型自己排的下一刀；说明见 `README.md`「撮合队列放进 Redis」）：
`hosts/matchd/queue.go` 把"队"和"结果怎么送"抽成两个接口 —— `line`（`Join` / `Leave` / `Take`；进程内的
`memLine` 是原来那个切片 + 房间号计数器，`redisqueue.go` 的 `redisLine` 是 Redis 里的有序集合 + 两个哈希 +
两个计数器，排队 / 离队 / 凑一局各一段 Lua）和 `mailbox`（`Send` / `Receive`；进程内为 nil = 直接塞通道，
`redisMailbox` 是 `match-results` 流，每个 matchd 从流的末尾开始、各自记着读到了哪，不用消费组）。
`Matcher` 多了一张 `waiting` 表（这个进程里还在等结果的人）；开房的 matchd 把结果先交给本地等的，不在
本地的才写进流。`main.go` 多了 `-queue redis://…`（启动时连不上就退出）。先写的测试（都先看过红）：
`redisqueue_test.go` 九条（红在 `undefined: newMatcher` / `onRedis` 这类编译错上）、
`redisqueue_e2e_test.go` 的 `TestTwoMatchdProcessesShareAQueueInRedis`（两个真进程 + miniredis + battled，
两个 roomcli 各排在一个上、`-fill-after 0`，同一局、同一个哈希）、`TestAQueueThatCannotBeWrittenAnswers503`
（红在 handler 解 nil 指针 —— `Enqueue` 回非重复错误时 `wt` 是 nil，进程内的队永远走不到那里）。
变异（5 条全红，`target/hv/mut-redisqueue.py`）：排队不查重、凑一局不看 `fill-after`、结果不写进流、
房间号不用共用计数器、凑一局不原子。**中途抓到的两个**：go-redis 的 `XRead` 零值 `Block` 是 0 = 永远等，
第一版 `Tick` 卡死（整个包 10 分钟超时）—— 显式 `Block: -1`；没有会话的人（`-dev`）过一遍 Redis 回来是空的
`[]byte` 不是 nil，开房那边以为他有会话、向 gated 要票没带账号（端到端第一次红在这里）。本机：gofmt、
`go vet ./...`、`go test ./...` 全绿一次（matchd 149.6 秒，含 55 秒的端到端）。跳过的：~~**真 Redis
没跑过**（只有 miniredis）~~ ✅ 2026-12-21 CI 带 redis 容器，见下面「真 Redis」；结果读漏、Redis 中途挂掉都没有测试；`-race` 没跑；闸表没重跑（这一刀没碰
roomd）。CI 第 54 次运行（`762a80e`）闸表红在 `match-grace` 一条（§3），原因和修法见下面第二段。

**`StartBattle` 换成 gRPC**（2026-12-21，`hosts/battled/grpc.go`、`proto/battle/v1/battle.proto`、
`hosts/internal/battlepb`、`scripts/gen-proto.sh`）：`battled -grpc host:port` 在 HTTP 控制端口之外再开
gRPC，两条路都走到 `openRoom`；`matchd -battle grpc://host:port` 选它（`http://` 留给闸表 / curl）。
凭据在 metadata 的 `authorization`；`Unauthenticated` / `AlreadyExists` / `InvalidArgument` 对应 HTTP 的
401 / 409 / 400。**工具链没有装进系统**：protoc 29.3 解压在 `target/hv/protoc/`（`target/hv` 在 .gitignore
里，换机器要重新解压一份，`https://github.com/protocolbuffers/protobuf/releases` 的 `protoc-29.3-win64.zip`），
两个插件 `protoc-gen-go@v1.36.6`、`protoc-gen-go-grpc@v1.5.1` 用 `go install` 装在 `target/hv/bin`；重新
生成用 `PATH="$PWD/target/hv/bin:$PWD/target/hv/protoc/bin:$PATH" scripts/gen-proto.sh`。生成结果签在
仓库里，CI 不需要 protoc。go.mod 加了 `google.golang.org/grpc v1.74.2`、`google.golang.org/protobuf v1.36.6`
（间接 `golang.org/x/net v0.40.0`；改之前的 go.mod / go.sum 备份在 `target/hv/go.mod.before2`、`go.sum.before2`）。
先写的测试：`hosts/battled/grpc_test.go` `TestTheControlPlaneSpeaksGRPC`（红在 `-grpc` 不认识）、
`hosts/matchd/battle_test.go` `TestMatchdOpensRoomsOnBattledOverGRPC`（红在 matchd 不认识 `grpc://`）。
变异 3 条全红（`target/hv/mut-grpc.py`）：`StartBattle` 不验凭据、房间号开着映射成 `InvalidArgument`、
matchd 带了 `grpc://` 却走 HTTP。**中途抓到的**：第一版测试只对 `ListRooms` 问过"没凭据"，把
`StartBattle` 的凭据检查删掉它照样绿 —— 补成三个方法各问一次之后才红。本机：gofmt、`go vet ./...`、
`go test ./...` 全绿一次（matchd 155.0 秒，含两条 battled 端到端和 55 秒的 Redis 队列端到端；battled 34.9 秒；taskqueue 20.3 秒；botworker 16.7 秒；worms 8.8 秒）。跳过的：TLS / 跨机 gRPC 没跑；`grpcurl` 没试；`-race` 没跑；闸表没重跑
（这一刀碰了 `core/host.go`，见下一段；裁判还是 CI）。

**重连比旧连接的 EOF 先到**（2026-12-21，`core/host.go` `RoomHost.reclaims`）：第 54 次运行 `match-grace`
红的那条（§3）。修法：开局之后带 `haveTick > 0` 的 Hello，认票的房间里新旧两张票是同一个账号的，就顶掉
还挂在席位上的旧连接（`old.kill()`；它自己的 EOF 稍后到了也不会把新来的清出去 —— `handle` 的 evGone
本来就比对身份），日志说 `seat N came back from …; its old connection is dropped`；别的账号、不认票的
房间、没开局的重连都还是 `SeatTaken`（roomcli 照旧把它当可重试）。先红的测试
`TestARejoinAheadOfTheOldConnectionsEOFTakesTheSeat`（红在 `Reject (SeatTaken), want Welcome`）；守着的
那条 `TestARejoinWithAnotherAccountsTicketIsStillRefused` 第一次变异**没红**（`target/hv/mut-rejoin.py`）——
它没开局，拒掉重连的是"没开局不顶"而不是账号检查；补上 Ready + 等一帧之后变异才红（`got Welcome, want
Reject SeatTaken`）。

**几个 battle 进程**（2026-12-21，`hosts/matchd/battle.go` `postStart`）：`-battle` 给一个逗号分隔的地址表
（http / grpc 混着也行），房间从上一次答应的那个的后面开始轮着开；连不上的（HTTP 连不上、gRPC `Unavailable`）
是 `battleDown`，记一行 `battle   <addr> did not answer`、跳到下一个；房间号开着、正文有毛病、超时都是答案，
不换人。先红的测试 `TestMatchdSpreadsRoomsAcrossBattlesAndSkipsADeadOne`（红在 matchd 不认识逗号表）；变异
3 条全红（`target/hv/mut-battles.py`）：HTTP 连不上不跳、gRPC 连不上不跳、不轮着开。**中途抓到的**：第一版
轮转按"试过的个数"往前数，跳过的那个也占一轮 —— 表头死了的时候前两局连着开在同一个 battle 上；测试红在
"room 2 不在 A 上"，改成从答应的那个的后面开始。本机：gofmt、`go vet ./...`、`go test ./hosts/matchd ./hosts/battled` 全绿一次（matchd 161.0 秒，含三条 battled 端到端；battled 24.3 秒）。跳过的：按负载挑
（谁的房间少）没做；battle 中途挂掉（开着局的那个）没有测试；`-race` 没跑；闸表没重跑（裁判是 CI）。
**下一步**：battle 按负载挑（`ListRooms` 看谁的房间少）；battled 的优雅收场见下面一段。

**battled 优雅收场**（2026-12-21，`hosts/battled/main.go` `beginShutdown` / `drain`）：Ctrl-C / SIGTERM 和带服务凭据的
`POST /v1/shutdown` 走同一条路。`draining` 之后 `openRoom` 回 `errDraining`（HTTP 503、gRPC `Unavailable`，matchd 当它
连不上、换表里下一个）；控制接口和游戏端口照常答（`ListRooms` 看得到局在收、`AbortBattle` 能叫停、断线的人能
resume）。房间的命挂在 `roomCtx` 上（不是信号 ctx），`live` 数着没收场的房间：main 等到 `drainStarted` 关上就
`drain()` —— 等 `live` 数到零，最多 `-shutdown-grace`（默认 30 秒），到点 `roomCancel()` 把剩下的局叫停（不结算，
日志 `shutdown  grace (30s) ran out; N room(s) aborted`），然后关三个 listener、以 0 退出。先红的测试：
`TestBattledDrainsBeforeItExits`（红在 `POST /v1/shutdown` 404）、`TestBattledAbortsRoomsThatOutliveTheShutdownGrace`
（红在不认识 `-shutdown-grace`）、`TestABattleThatIsDrainingRefusesStartBattleOverGRPC`（写完映射才补的，靠变异红）。
变异 5 条全红（`target/hv/mut-shutdown.py`）：收场后开房不拒、收场就把局叫停、不数开着的局、宽限永远不到、gRPC 映射成
`FailedPrecondition`。**中途抓到的**：第一版在 `beginShutdown` 里就关游戏端口和控制接口 —— 测试红在"30 秒宽限到、
局停在 tick 0 被叫停"：开局刚拉起的 bot 还没连上就再也连不上；而且控制接口一关，编排器看不到局在收、也没法叫停，
`POST /v1/shutdown` 之后紧跟着的 `POST /v1/room/start` 时而连不上（0）时而 503。改成两个端口都留到最后一个局收完，
main 在 `Serve` 的 goroutine 外等 `drainStarted`。本机：gofmt、`go vet ./...`、`go test ./hosts/battled ./hosts/matchd`
全绿一次（battled 32.7 秒，多了三条收场的端到端；matchd 159.1 秒）。跳过的：~~SIGTERM / 第二个 Ctrl-C 没在测试里发过~~ ✅ 同日（`TestSIGTERMDrainsBeforeItExits` / `TestASecondSIGTERMExitsAtOnce`，见下面「测试自己的竞争 + 收场的信号那一路」）；收场中断线重连没有专门的测试；几个局
同时收、结算慢过宽限没试过；`-race` 没跑；闸表没重跑（裁判是 CI）。
**下一步**（按大小）：battle 按负载挑（`ListRooms` 看谁的房间少，`ListRooms` 2026-12-21 起在收场中也答）；然后是 §8
里的 Unity 客户端 / Steam 客户端拿票。

**battle 按负载挑**（2026-12-21，`hosts/matchd/battle.go` `pickBattles` / `roomsOn`）：表里有几个 battle 的时候，开房前
同时问各自的 `ListRooms`（HTTP `GET /v1/rooms` / gRPC `ListRooms`，3 秒上限），按开着的房间数排序，一样多的按轮转顺序
（从上一次答应的那个的后面开始），没答应 `ListRooms` 的排最后（还是要试一次 `StartBattle`，连不上才记
`did not answer`）；日志一行 `battle   table: <addr>=<n> …`（没答应的是 `=?`）。表里只有一个 battle 时不问。先红的测试
`TestMatchdOpensTheRoomOnTheBattleWithFewestRooms`（A 上先开着房间 900、表头是 A，红在"room 1 on A"）；地址表那条
测试改成"死 battle 两个 `=?`、零次 `did not answer`"（活着的负载少、排在前面先答应，死的不再被试）。变异 3 条全红
（`target/hv/mut-load.py`）：不问负载只轮着开、最忙的排前面、没答应 `ListRooms` 的排前面。本机：gofmt、`go vet ./...`、
`go test ./hosts/matchd` 全绿一次（matchd 165.8 秒）；整包第一次跑红过一条端到端（roomcli 的一局没打完，输出里 bot
"passes 0 of 7 decisions"，日志只留了尾巴、没查到是哪条），重跑绿 —— 根因没查，再红就从 `target/hv/full-load.log` 的样子
留整份日志。跳过的：负载只数开着的房间，不看 CPU / 帧率；`ListRooms` 慢（接近 3 秒）时开房跟着慢没测；几个房间
同时开时各自问一遍、可能都挑到同一个没测；`-race` 没跑；闸表没重跑（裁判是 CI）。
**下一步**：§8 里还没做的（Unity 客户端、Steam 客户端拿票那一半）；~~battled / matchd 上的 `-race`~~（✅ 2026-12-21 本机全绿，CI 从第 69 次起对三个包跑，见 §3）。

**Unity 客户端联机（第一版）**（2026-12-21，`unity/Assets/BoomSquad/Wire.cs` / `GateClient.cs` / `RoomClient.cs`，
`SimMatch.cs` 加了带内容表的构造、`SpecFromBytes`、`FillScratch`、`HashSegments`、`EventKind`、`GoldenScript`，
`SimNative.cs` 加了对应的 P/Invoke）：把 roomcli 那条客户端路径搬到 C# —— 分帧、每条载荷的小端编解码、拒绝
原因的名字、登录 + 带会话排队（`HttpWebRequest`）、Auth + Hello → Welcome、按服务端给的契约和内容开局、
`Ready` 前预发提前量内的意图、Confirm 入日志后 step 到 `upto`、每个 `TurnEnded` 自报哈希（总 + 分段）并和
服务端那份比、Bye 收场。先红的测试 `hosts/matchd/csharp_test.go` `TestCSharpClientPlaysAMatchOnBattled`
（红在 csc 找不到 `Wire.cs`）：vswhere 找 Roslyn csc，把 6 个 C# 文件编成 `NetBridgeSmoke.exe`（`/warnaserror+`），
原生 `sim_ffi.dll` 放旁边（`target/unity-bridge/`，没有就 cargo 编），对着账号模式的 gated + matchd + battled
打一局（bot 补位），核对 rejects=0、winner 0/1、seat 0、终局哈希 = battled 的收场一行、battled 日志里没有
`diverged` / `not a turn boundary` / `malformed hash report`。没有 csc / dll / 不在 Windows → 跳过，
`WORMS_REQUIRE_CSC=1` 时变成失败。**2026-12-21 起 CI 的 Windows 列也跑这几条**（`ci.yml` 的 `native x86_64-pc-windows-msvc`，
在桥的冒烟之后：`go test ./hosts/matchd -run 'TestCSharp|TestTwoCSharp|TestUnityShell'`，`WORMS_REQUIRE_CSC=1`，先编 wasm 版的 sim 和 `bot-seat`；
闸表作业是 Ubuntu，那里仍然是跳过）。第一次绿在 2026-12-21 01:08（1688 tick、3.5 秒、7 个回合边界、
`hash=0x8e9484b6d8efe437`）。变异 10 条（`target/hv/mut-csharp.py`）：行为哈希错 → `Reject BehaviorSkew`、
`slot` 填 1 → `NotYourSeat`、`Ready` 前不预发 → `BadStamp`、排队不带会话 → 401、自报 tick +1 → battled 记
`not a turn boundary`、winner 印成 2 → 红（6 条红）；不刷 scratch、不管 Bye 的 padding → 按预期绿（2 条）；
**两条没抓住**：`no-hash-report`（从不自报的客户端照样打完，服务端不数少报的哈希 —— ✅ 同日下一刀补上了，见下面
「服务端数少报的哈希」）、`confirm-upto-off-by-one`（客户端每个窗口慢一 tick，
终局哈希一样）。本机：gofmt、`go vet ./...`、`unity-bridge-smoke.ps1`（桥的冒烟还是 `0xfafc2545691994d2`）。
跳过的：`hosts/matchd` 整包没重跑（只加了一个测试文件）；CI 不跑这条（Windows 列没有 Go / wasm / bot-seat）；
内容表装错看不出（这一局服务端给的就是默认内容）；~~重连（Snapshot → `LoadState`）没做~~（✅ 同日，见下面「C# 重连」）；~~两个 C# 客户端对打没做~~（✅ 同日，见下面「两个 C# 客户端对打」）
Unity 编辑器里没用过（`Recv` 阻塞，接主循环要另起线程或按帧轮询）；本机没有 cargo 在 PATH 里
（工具链在 `C:\Rust`：`PATH=/c/Rust/cargo/bin`、`CARGO_HOME=C:\Rust\cargo`、`RUSTUP_HOME=C:\Rust\rustup`）。
**下一步**：~~服务端数少报的哈希~~（✅ 同日）；~~Unity 主循环接法（`Recv` 改成非阻塞 / 后台线程）~~（✅ 同日，见下一段）；~~重连那一半~~（✅ 同日，见「C# 重连」）；~~两个 C# 客户端对打~~（✅ 同日，见「两个 C# 客户端对打」）；~~MonoBehaviour 壳~~（✅ 同日，见「Unity 场景里的壳」，编辑器里还没跑过）。

**服务端数少报的哈希 + 闸表第 43 条 `silent-client`**（2026-12-21，`worms/room.go`、`hosts/roomcli/main.go`、
`scripts/roomd-gates.sh`、`.github/workflows/ci.yml`）：`judge` 原来只数"报了的"（一致或者分叉），一个从不自报的
席位在服务端那边不留任何痕迹。现在 `LockstepRoom` 多一本账 `judged []int`（每个席位判过几条自报，分叉的也算
报过），`Close` 时 `underReported()` 把"该报的数"（终局那个 tick **之前**的回合边界数 —— `GameOver` 和 `TurnEnded`
可以同 tick，那一条自报在 `Bye` 之后才到，`core` 收场后不再排空入站队列，必然丢）和它对着看，少报的席位每个
一行：`room     1: seat 0 reported 0 of 7 turn boundaries`，报全了的席位不出现。**不进 `Diverged()`**：少报不是分叉，
`bot-seat` 不自报，算进去每一局 bot 对战都红；它只是"这个席位没被验过"，也**不进结算**。`roomcli` 多一个
`-no-hash-report`（照常打、照常拿服务端的 `TurnHash` 和自己的比，只是不往上发），闸表第 43 条用它：席位 0 退出 0
且 `7 turns  OK`、席位 1 不被点名、服务端 `diverged=0 rejects=0` 且点名席位 0。先红的测试两条（`worms/room_test.go`）：
`TestUnderReportedCountsBoundariesBeforeTheEnd`（包内摆字段：终局同 tick 的边界不算该报）、
`TestCloseNamesTheSeatsThatNeverReported`（真实例跑 1000 tick，席位 0 每个边界报对、席位 1 不报，`Close` 后日志
点名席位 1 `0 of N`、不点席位 0、`Diverged()==0`）。变异 5 条（`target/hv/mut-silent.py`，单测 + 单跑第 43 条
`target/hv/silent-gate.sh`）：`judge` 不计数 → 两边红（闸红在"点名了席位 1"）；`Close` 不打日志 → 两边红；
把少报算进 `diverged` → 两边红；`-no-hash-report` 开关失效 → 闸红；"该报的"把终局 tick 算进去 → 单测红、
闸绿（golden 最后一个边界在 994 < 1000，闸看不出，所以单测存在）。C# 那条冒烟加了"battled 日志里没有
`seat 0 reported`"：`no-hash-report` 变异现在红（`seat 0 reported 0 of 6 turn boundaries` —— C# 那一局的最后一个
边界和终局同 tick，所以是 6 不是 7）。闸表从 42 条变 **43 条（23 绿 + 20 必须红）**，CI 作业名跟着改。
本机：`go test ./worms/... ./core/...` 33 条绿、`go vet ./...`；整表 `bash scripts/roomd-gates.sh` **43 条全过**（23 绿 + 20 必须红，约 7 分半；第 39 条 1717 tick、第 41 条 1711 tick、第 42 条 2064 tick `ropes c0=2 c1=0`）。跳过的：`hosts/roomd` / `hosts/battled` 的整包
没单独重跑（闸表跑了它们的二进制）；bot 对战的日志里现在每局多两行"席位 0 / 1 reported 0 of N"（bot 不自报，
这是对的话，但没人读它）；一个中途重连的席位会按它缺席的那几个边界被点名（对的话，但没和"dropped"那行放在一起看）。

**Unity 主循环接法**（2026-12-21，`unity/Assets/BoomSquad/RoomClient.cs` / `Wire.cs`、`unity/Tests/NetBridgeSmoke.cs`）：
`RoomClient` 原来的 `RunToEnd` 在主线程上阻塞 `Recv`，Unity 的一帧里等不到的东西就是卡住的渲染。现在
`StartReceiving()` 起一条后台线程（`IsBackground`）收帧进一个信箱，主线程**每帧调一次 `Pump(script)`**：整批取出、
逐条 `Handle`（Confirm / TurnHash / Snapshot / Reject / Bye）、`Advance` 到许可、`SendDue` 到期的意图（原来的意图
`Pump` 改名 `SendDue`），返回这次处理了几条。收帧线程的异常不抛在后台线程上（没人接），而是存成 `readerError`，
下一次 `Pump` 在主线程上处理**完信箱里剩下的**之后看它：死在 Bye 之前 → 抛 `WireException`（`WireException` 加了带
inner 的构造）；死在 Bye 之后 → 正常收场。`RunToEnd` 删掉了（一条代码路径）；冒烟的主循环就是 Unity 主循环的缩影：
`StartReceiving()` 之后每 16 ms（`-frame-ms`，默认 60 FPS）`Pump` 一次，连续 10 秒没处理到一条服务端消息就红（看门狗，
不等 150 秒的测试超时）。先红：冒烟调 `StartReceiving` / `Pump` 时 csc 报 CS1061；绿：同一局 1688 tick、3.6 秒、
`hash=0x8e9484b6d8efe437`（和阻塞版一样）。变异 5 条（`target/hv/mut-csharp.py`）：`Pump` 不排空信箱 → 服务端自己
打完、关连接，收帧线程报"连接断了"→ 红；`Pump` 不 `Advance` → 一个边界都没比 → 红；不起收帧线程 → 10 秒看门狗 → 红；
批内消息倒序 → 绿（整批处理完才 step，批内顺序无关 —— 设计如此）；`reader-error-swallowed` → 绿（健康的服务端不会在
Bye 之前断，这条路径没有健康的办法验）。**顺带发现**：`no-presend`（`Ready` 前不预发）那条原来红的变异在按帧
`Pump` 之后变绿了 —— 第一帧的 `SendDue` 离 `Ready` 只有 16 ms，bot 说 Ready 比这慢时意图赶在服务端第一个窗口之前；
这条变异从此是时序的，`Ready` 里那次预发仍然是保证。本机：csc `/warnaserror+`、`go vet ./hosts/matchd`、桥的冒烟
不受影响（它不编 `RoomClient.cs`）。跳过的：~~Unity 编辑器里没有 MonoBehaviour~~（壳同日写好了，见「Unity 场景里的壳」；场景文件 2026-12-22 有了（`Scenes/HotSeat.unity`），而且没在编辑器里跑过）；没有验"服务端中途断开"（要杀进程）；`-frame-ms` 只试过 16；
~~两个 C# 客户端对打没做~~（✅ 同日，见下一段）。**下一步**：~~C# 重连那一半（Snapshot → `LoadState`）~~（✅ 同日，见下一段）；~~MonoBehaviour 壳~~（✅ 同日，见「Unity 场景里的壳」—— 写好了、替身编过，**编辑器里没跑过**，接手的人第一件事就是在 Unity 里把场景搭起来按一次 Play）；~~两个 C# 客户端对打~~（✅ 同日）；
Steam 票（要老板的 App ID 和密钥）；~~`Begin()` 挪出主线程~~（✅ 同日，`BeginAsync`，见「Unity 场景里的壳」）。

**C# 重连（Snapshot → `LoadState`）**（2026-12-21，`unity/Assets/BoomSquad/RoomClient.cs` / `SimMatch.cs`、
`unity/Tests/NetBridgeSmoke.cs`、`hosts/matchd/csharp_test.go`）：`RoomClient.Reconnect(haveTick)` 是 roomcli
`rejoin` 的 C# 版：先把 `conn` 摘掉、关旧连接（旧收帧线程的 `Recv` 随之抛出；`ReadLoop` 记下自己读的是哪条
连接，不是当前的那条就安静退出，**不**记进 `readerError` —— 那是我们掐的，不是故障），带着 have_tick 重新
握手（`Connect(addr, haveTick)`：`SeatTaken` 在这条路上可重试，最多 20 次、间隔 150 ms；认票的房间里同一个人
的重连服务端直接顶掉旧连接，走不到重试），Welcome 之后不重新开局（`resuming = true`），`PickUpState` 在主线程
上直接读到 Snapshot + 紧跟的 Confirm 为止：`Handle(Snapshot)` → `Load`：刷 scratch、`SimMatch.LoadState`
（新：字节数必须是 `sim_state_size`，`Marshal.Copy` 进 state 缓冲，`RefreshView`）、`Match.Tick` 必须等于快照
说的 tick、`Tick = tick`、`Upto = tick - 1`、清掉旧连接留下的帧桶；Confirm 把许可推回来；最后重新起收帧线程。
`SimMatch` 的 state 缓冲本来就是 C# 自己 `AllocHGlobal` 出来的，所以不需要新的 FFI 导出（Go 那边是直接读写
线性内存）。剧本和 `sent` 都留着，不再发 Ready（服务端在 `hello` 里已经把席位记成 ready）。冒烟加
`-rejoin-at T`（本地 tick 到 T 的那一帧调一次 `Reconnect`）；Go 测试抽成 `csharpSmoke(t, extra...)`，
`TestCSharpClientRejoinsBattled` 带 `-rejoin-at 300` 跑，另外要看到客户端的 `resume   loaded` 和 battled 的
`seat 0 resumed at tick`。先红：冒烟不认识 `-rejoin-at`（exit 2）→ 加了旗标红在 CS1061（`Reconnect` 不存在）；
绿：tick 312 掐断、服务端在 311 上拍的 531504 字节装回去，终局 1688 tick、`hash=0x8e9484b6d8efe437`，和不断线
的那一局一模一样，7 个边界全比过，服务端没点名少报。变异 8 条（`target/hv/mut-csharp.py`，跑重连那条测试）：
装完不把 `Tick` 对到快照上 → "stepped … but sim says" 红；Hello 不带 have_tick → `Reject NotReady` 红；
不 `PickUpState`、不把 `Upto` 退回 `tick - 1` → 按预期绿（按帧 `Pump` 的形状下，快照和 Confirm 经信箱进来也在
step 之前处理完）；**三条是时序的**：不装快照（`resume-no-load`）—— 快照的 tick 和客户端自己的对不上时红
（`the snapshot says tick 308 but the State in it says 312`），恰好相同时绿（锁步之下两边状态本来就一样，不装也
对；一跑绿、两跑红）；旧收帧线程的异常照记（`resume-old-reader-error-kept`）—— 四跑三红，绿的那次是它死在
`Reconnect` 换连接之前的那一瞬；不清旧连接留下的帧（`resume-no-frames-clear`）—— 绿，要 bot 恰好在断线前那
十几个 tick 里有输入、帧被装了两遍才红。300 是试出来的：重连的空档实测 1–4 个 tick，这一局的边界没有落在那
里的。顺带：`bad-behavior-hash` / `no-fill-scratch` 两条老变异的锚点跟着改了（`Hello` 那行现在带 `haveTick`、
`FillScratch` 现在有两处），重跑还是红 / 预期绿。本机：csc `/warnaserror+`、`go vet ./hosts/matchd`、gofmt。
跳过的：`hosts/matchd` 整包没重跑（只跑了 `TestCSharpClient*` 两条）；`SeatTaken` 重试那条路没走到（认票的
房间直接顶掉旧连接）；不认票的房间里的重连没试；重连只在"服务端好好地在跑"时验过；`Reconnect` 里的
`Thread.Sleep(150)` 在 Unity 主线程上会卡一帧（只在重试时发生，真要避免得把重连也挪到后台线程 —— 没做）；
~~两个 C# 客户端对打没做~~（✅ 同日，见下面）；~~Unity 编辑器里没有 MonoBehaviour~~（壳同日写好了，见下面「Unity 场景里的壳」；场景文件 2026-12-22 有了（`Scenes/HotSeat.unity`），没在编辑器里跑过）。

**两个 C# 客户端对打 golden + `Bye` 之后的自报**（2026-12-21，`hosts/matchd/csharp_test.go`、`core/host.go`、
`worms/room.go`、`worms/room_test.go`）：`TestTwoCSharpClientsPlayGoldenOnBattled` 起一条 `-ticks 1000`、
`-fill-after 5s` 的链（`csharpChain(t, ticks, fillAfter)`，从 `csharpSmoke` 里抽出来的；补位等 5 秒是让两个账号先都
坐下、bot 不插队），跑两个 `NetBridgeSmoke` 进程（`csharp-a` / `csharp-b`），没有 bot，各打 golden 剧本里属于自己席位的
输入。断言：两个进程 exit 0、哈希都等于 `goldenHash(t)`（从本地那份 wasm 问 `sim_golden_hash`，不是写死的）、
tick=1000、turns=7、rejects=0、席位是 {0,1}、battled 的收场一行 `winner=-1 hash=golden`、日志里没有"自报对不上"也没有
"少报"。绿：10 秒一局，两跑都绿。变异（`target/hv/mut-two.py`）：剧本筛选改成 `f.Slot == 0`（席位 1 也打席位 0 的
输入）→ 席位 1 算出 `0x5db6d0f0b5ad33f9`、红；两边都把全部输入发一遍 → 还是绿（sim 自己丢掉轮不到的席位发来的意图，按设计）。
**顺带抓到一个服务端的洞**：第一跑 battled 说 `seat 1 reported 6 of 7 turn boundaries`（第二跑两个席位都少报），而两边客户端
都比过了 7 个边界 —— 丢的是最后一个边界（tick 994）那条自报。成因：按帧推进的客户端（16 ms 一帧 = 480 Hz 下 8 个 tick）
常常在**同一条 `Pump` 里**先拿到最后几条 `Confirm`、再拿到 `Bye`，然后才 step 过最后一个边界、才发自报；而 `core` 的 `loop`
在发 `Bye` 之前就回来了、回来就不再排空入站队列。收场前留给它的窗口只有 `Delay`（6）个 tick = 12.5 ms，所以能不能判到全看
运气（本机 61、63 次的单客户端测试之所以绿，是那一局最后一个边界离收场远）。修法在 `core`：`Run` 里 `flush` 之后加
`settleReports(LateReportGrace)`（500 ms）—— 再排空一小会儿入站，**只收 `HashReport`**（意图 / Ready / 握手照旧丢，也不回
Reject —— 客户端已经拿到 Bye 了）；三个出口：没有**在线**的席位还在少报（`LockstepRoom.UnderReported`，`underReported`
改名导出；`core` 用可选接口 `underReporter` 问，`RoomLogic` 接口本身不变）、连接全断、到点。先红的测试：
`worms.TestLateHashReportsAfterByeAreJudged` —— 一个把全部自报压到 `Bye` 之后才发的客户端（`lateReportingClient`，1000 tick
无输入 2 个边界），修之前红在 `seat 0 reported 0 of 2`，修之后绿，十跑全绿。本机：`go test ./core/... ./worms/...`、
三条 C# 测试各两遍、`go test ./hosts/... ./core/... ./worms/...` 整体绿（matchd 整包 204 秒，这次重跑了）、`go vet ./...`、gofmt。
跳过的：`expected`（"该报的数"）仍然不含终局那个 tick 上的边界（要客户端 step 过终局 tick 才报得出来，一个收到 Bye 就停的
客户端报不了 —— 没动）；500 ms 这个数没有量过真实 Unity 客户端的帧时间（16 ms 下一帧绰绰有余，卡顿超过半秒的自报照样丢，
会以"少报"留痕）；闸表脚本 `scripts/roomd-gates.sh` 本机没重跑（CI 第 64 次运行全绿，43 条全过，见 §3）；`-race` 没跑。

**Unity 场景里的壳：`OnlineSession` + 三个 MonoBehaviour + 地形改动事件**（2026-12-21，`unity/Assets/BoomSquad/OnlineSession.cs`（新）、
`BoomSquadRunner.cs` / `TerrainPainter.cs` / `WormDrawer.cs`（新）、`RoomClient.cs`、`Wire.cs`、`unity/Tests/NetBridgeSmoke.cs`、
`unity/Tests/UnityEngineStub.cs`（新）、`hosts/matchd/csharp_test.go`）：一局联机的流程从冒烟程序里抽成 `OnlineSession`
（纯 C#，不碰 UnityEngine）：`Begin()` 登录 → 排队 → `RoomClient` → `Connect` → 剧本（默认 golden 里属于自己席位的输入，
`PickScript` 可换）→ `Ready` → `StartReceiving`；`Frame()` **每帧一次** —— `Room.Pump`、10 秒没有服务端帧就
`StalledException`、`RejoinAt` 到点 `Reconnect`、`Bye` 之后把冒烟原来那几条断言再过一遍，`State` 走到 `Finished` / `Failed`，
`Summary` 是收场那一行。`NetBridgeSmoke` 现在只是它外面的薄壳（解析参数、`Begin`、`while Running { Frame; Sleep }`、
印 `Summary` 和 `client   carved N dirty=B`）—— 冒烟跑的就是场景里要跑的那段代码。`RoomClient` 多了给渲染层的两样：
`CarvedThisFrame`（`Pump` 每次清空，`Advance` 里把每个 `EvTerrainCarved` 的 `Match.CarvedRect(i)` 记进来）、`CarvedTotal`、
`TerrainDirty`（`Load` 装快照时置上，渲染层重画整张后清掉；`Wire.EvTerrainCarved = 4`）。三个 MonoBehaviour（要 UnityEngine，
只有编辑器编得了）：`BoomSquadRunner`（`Start`→`BeginAsync`（不挡主线程，见本段末），`Update`→`Frame` 再让画画的同步，`OnDestroy`→`Dispose`，左上角
`OnGUI` 状态框；`[SerializeField]` gate / match / playerName，默认就是 `scripts/dev-match.sh` 的 7900 / 7950）、`TerrainPainter`
（地形一张 `Texture2D`，一格一像素、亮度 = 密度，铺在 Quad 上；第一帧整张 `ReadTerrain(MapBounds)`，每帧只重画
`CarvedThisFrame` 那几块，`TerrainDirty` 就整张；`Board.CellToWorld` 把 sim 朝下的 y 翻成 Unity 朝上的）、`WormDrawer`
（每个虫子槽位一个球按队伍上色、每个炮弹槽位一个小方块，按 `Match.Worm(i)` / `Match.Projectile(i)`（Q16.16）挪，死的藏起来）。
这三个文件本机编不了（没装 Unity），`hosts/matchd` 的 `TestUnityShellCompiles` 至少把它们编一遍：先把手写的最小 UnityEngine
替身（`unity/Tests/UnityEngineStub.cs`，在 `Assets/` 外面，Unity 自己不编它）编成 dll，再拿它当引用把联机那一族和这三个文件
用 csc `/warnaserror+ /nowarn:0649` 编一次（0649 是 `[SerializeField]` 字段从不赋值，Unity 自己编时也压着这条）。
绿：四条测试（`TestCSharpClientPlaysAMatchOnBattled` 12.9 秒、`TestCSharpClientRejoinsBattled` 12.6 秒、
`TestTwoCSharpClientsPlayGoldenOnBattled` 10.2 秒、`TestUnityShellCompiles` 0.5 秒）。变异：地形两条（`target/hv/mut-csharp.py`：
`no-carved-record` → "saw no TerrainCarved"、`carved-dirty-never` → "did not mark the terrain dirty"）红；搬到 `OnlineSession`
上的 `no-start-receiving`（10 秒看门狗）/ `winner-unsigned` 和 `mut-two.py` 的 `script-all-seat-0`（`0x5db6d0f0b5ad33f9`）照样红；
编译检查（`target/hv/mut-shell.py`）：`Sync` 多传一个参数 → CS1501、`Phase` 拼错 → CS0117、`texture.Apple` → CS1061、
把 `WormView` 当坐标传 → CS1503，四条红；按设计绿的两条：`cells` 不增长（第一次 `Sync` 就开成整张地图那么大，之后的矩形都更小 ——
那个分支只是保险）、炮弹位置不除 65536（int → float 隐式转换编得过，错的是位置）。**不挡主线程的 Begin**（同日稍后）：`OnlineSession.BeginAsync()`
把 `Begin` 放到一条后台线程上（`State` 的背后是 volatile 字段：主线程看到 Running / Failed 的那一刻，`Begin` 写的 `Room` / `script` / `Error`
也都看得见；没跑起来就是 Failed、`Error` 里是同一个异常）；`BoomSquadRunner.Start` 改成调它，`Update` 在 `State == Idle` 时什么都不画；
`NetBridgeSmoke -begin async`（重连那条测试改走它，主循环从 Idle 开始转，60 秒还没离开 Idle 就红）；新测试
`TestCSharpAsyncBeginFailureIsReported`：对着没人听的 gate（`127.0.0.1:1`）`-begin async`，要求几秒内以退出码 2 结束 —— 后台线程上的
异常得走到 `State = Failed`，不能靠 60 秒的兜底。变异（`mut-csharp.py`）：不起那条线程 → 重连那条测试 68 秒后红在"Begin did not finish
within 60 s"；吞掉后台线程上的异常 → 新测试红在"want exit code 2"（都是 State 停在 Idle）。五条测试绿（四条联机的 + 编译检查，新那条 8.9 秒
含编译）。本机：`go vet ./hosts/matchd`、gofmt。
跳过的：**三个 MonoBehaviour 没在 Unity 编辑器里编过、跑过，画面一眼没看过**（替身的签名是照手册手写的，我要是把 Unity 的
签名记错了，替身和代码一起错、检查照样绿）；`BeginAsync` 里 `Dispose` 撞上 `Begin` 还在跑的那条路没处理（对象销毁时后台线程还在排队，它会继续把
房间连上，到进程退出为止）；`State` 上的 `volatile` 去掉测不出（竞态）；`TerrainPainter` 在主线程上读地形（第一帧 / 重连后整张，其余每帧只有挖掉的那几块）；`Shader.Find` 在编辑器里
找得到 `Unlit/Texture` / `Unlit/Color`，打包要进 Always Included Shaders（没验）；`hosts/matchd` 整包没重跑（只跑这五条）；`-race` 没跑。

**battled 收场时 gRPC 硬停的竞态**（2026-12-21，`hosts/battled/grpc.go`、`grpc_test.go`；CI 第 62 次运行抓到的，
见 §3）：收场的最后一步原来是 `gs.Stop()`。`TestABattleThatIsDrainingRefusesStartBattleOverGRPC` 里那条
`AbortBattle` 叫停的是最后一个局：局的 `OnDone` 让 `live` 数到零、`drain()` 返回，`Stop()` 立刻掐掉所有连接 ——
而那条 RPC 的处理函数还没把 `aborted=true` 写出去，客户端拿到 `Unavailable EOF`。本机（Windows）从来没撞上，
Ubuntu 的 runner 快就撞上了。现在 `stopGRPC`：`GracefulStop`（不再接新连接，等手上的请求答完再关）放在
goroutine 里，5 秒还没完就 `Stop()` 兜底 —— 和控制接口那边的 `Shutdown` + 5 秒是同一个意思；三个 RPC 都是
一元调用，没有流会把它卡住。先红的测试是 `TestGRPCStopLetsAnInFlightRPCFinish`：一个 `ListRooms` 的处理函数
卡住不回（`heldListRooms`），`stopGRPC` 不许在它回话之前返回，放行后客户端要拿到 `[7]`、`stopGRPC` 才返回。
硬停那一版红在"stopGRPC returned while an RPC was still being handled"，改完绿；那两条收场的测试各跑 20 遍绿。
兜底那条路也有测试：`TestGRPCStopGivesUpOnAnRPCThatNeverAnswers`（处理函数永远不回，`stopGRPCWithin(gs, 200ms)`
要按时返回，客户端那边要是一次失败）。**中途抓到的**：第一版兜底写成 `gs.Stop(); <-done` —— 测试直接挂死：
grpc-go 的 `GracefulStop` 最后卡在 `handlersWG.Wait()` 上（等处理函数自己回来），`Stop()` 解不开它；所以硬停之后
**不等**那个 goroutine（进程马上就退了）。变异 3 条（`target/hv/mut-grpcstop.py`）全红：`GracefulStop` 换成
硬停 → "still being handled"；兜底里去掉 `Stop()` → 客户端"still hanging"；兜底后等 `<-done` → "did not give up"。
本机：`go test ./hosts/battled ./hosts/matchd ./hosts/roomd`、`go vet`、gofmt。跳过的：没有重跑 CI（要用户点头），
修法随下一次推送验证；`-race` 没跑。

**§20.10 的配对验证：`scripts/econ-pairs.sh`**（2026-12-21，模型自己排的下一刀；说明见 `README.md`「经济 → §20.10 的
配对验证」）："一个永远通过的测试和没有测试是一回事" —— 这条在经济那边欠着（上面「欠下的验证」）。脚本一处一处拆
机制（条件 UPDATE、订单 / 收据的幂等闸门、写流水、结算闸门、bot 不拿钱、已拥有不再买、对账循环不停 / 有不符记
WARNING / 没录像才标 aborted / 放不出来的录像不结算、`-allow-dev-iap`、幂等键必填），每条只跑和它配对的那条测试，
必须红；开头先在没改过的源码上跑一遍（不绿就停），每条之间清库（`Reconcile` 看全库，上一条留下的行会
让下一条红得莫名其妙；先是 `psql`，同日改成 `scripts/pgreset.go` —— 一个 `go run` 的小程序、`//go:build ignore`，
不依赖机器上有没有 `psql`：GitHub 的 ubuntu-26.04 镜像里有 PostgreSQL 18.7，GitLab 的 `golang:1.25-bookworm` 里没有，
所以 `.gitlab-ci.yml` 的 `roomd:gates` 也接上了这一步、排在闸表之后 —— 那边跑没跑过还没看过），不管怎么退出被改的四个文件都还原（`trap`）。本机 `scripts/pg-local.sh pairs`（新加的模式）：
13 条全红、退 0，每条约 3–8 秒（换成 Go 清库之后又跑了一遍，13 条全红、退 0；连不上库的时候报 "cannot reset the
database at …"、退 2）；脚本自己的两条失败路也试过 —— 命中不了的模式报 `MUTATION DID NOT APPLY`、把 E1 配给
不看它的 `TestElo` 报 `all green`，各退 1。CI：闸表作业在 `-race` 那一步之后多一步（`ci.yml`）——
第 72 次运行是它第一次真跑（14 秒，13 条全红；那一次清库还是 `psql`），第 73 次运行换成 Go 清库之后又绿，第 75 次运行
14 条全红（13 秒，含后来补的 E8）。踩到的：开发机
检出的是 CRLF，perl 模式里的 `\n` 要写 `\r?\n`（E2 第一版把 `\n` 吃了留下 `\r`，整份文件行尾混了）；E4 的替换
`SELECT $1 … WHERE false` 要带 `::bigint` / `::text`，不然 pgx 推不出参数类型、每条购买都报错 —— 红了，但红的原因
不对（第一版就是这样，看日志才发现）。跳过的：~~没有为 `AbortBattle`
的闸门、`rate()` 的"只有真人局计分"配对~~ ✅ 同日（E8 + `TestBattleAbortCountsOnce`，见下面「配对补两条」）。

**battled 收场时 gRPC 硬停的死锁**（2026-12-21，`hosts/battled/grpc.go`、`grpc_test.go`；CI 第 71 次运行抓到的，见 §3）：
上一段"硬停的竞态"里 5 秒兜底那一步原来是 `gs.Stop()`。读 grpc-go v1.74.2 的 `Server.stop()`：`GracefulStop` 把连接
都等完之后，是**握着 `s.mu`**（`Lock` + `defer Unlock`）去 `handlersWG.Wait()` 的；而 `Stop()` 走的是同一个函数，也要拿
`s.mu` —— 处理函数不回来，`GracefulStop` 永远握着锁，`Stop()` 就永远卡在拿锁上。硬停掐断连接之后两边都在 `cv.Wait()` 上等
"连接收完"，被叫醒后谁先拿到锁看调度：`Stop()` 先拿到就正常返回（本机、第 69 次运行），`GracefulStop` 先拿到就死锁
（第 71 次运行，`-race` 下 10 秒后红）。现在硬停由我们自己掐断每一条连接：listener 包成 `trackedListener`，记下接进来
的每一条（`trackedConn.Close` 时摘掉，表不随连接数长），兜底那一步调 `closeAll()`，**不调 `Stop()`**。先红的测试是
`TestGRPCStopGivesUpAfterTheClientHungUp`（确定性的那条：客户端先挂断、处理函数还没回 —— `GracefulStop` 没有连接可等，
直接握着锁等处理函数，旧代码 10 秒后"stopGRPC did not give up after the client hung up"），改完绿；原来偶发的那条照旧。
变异 4 条（`target/hv/mut-grpcstop.py`，改到了新代码上）全红：`GracefulStop` 换成硬停 → "still being handled"；兜底里不掐
连接 → 客户端"still hanging"；掐完还等 `<-done` → "did not give up"；掐完再调 `gs.Stop()` → 新测试"did not give up"。
本机：三条 `TestGRPCStop*` 在 `-race` 下各跑 30 遍绿，`go test ./hosts/battled` 全绿，`go vet`、gofmt。跳过的：修法还没在
CI 上跑（随这次推送，结果记在下一段交接里）；`-race` 下没有重跑整个 `hosts/...`（这次只跑了 battled）。

**结算进库的链路换成 battled 也有一份：`TestBattledSettlementReachesTheDatabase`**（2026-12-21，`hosts/matchd/settle_test.go`、
`battle_test.go`）：原来真 apid + PostgreSQL 的那条（`TestSettlementReachesTheDatabase`）走的是 roomd 子进程；多房间的
battled 那条路（matchd `-battle` + `-api`）只有替身 apid 的 `TestMatchSettlesThroughApid`。现在 gated + apid + battled +
matchd + roomcli 五个真进程打完一局（`buildHosts` 多编一个 apid；`startBattled` 多了 `extra` 参数，这条测试传
`-record-dir` —— matchd 带 `-api` 时要 battled 录下每一局，不然排队回 503 "this battle has no -record-dir"），
核对的是：battled 的日志里有 `settle <battle>: settled (winner seat N)`，N 和客户端看到的一样；库里那一行 'settled'、
赢家的金币、一条流水由抽出来的 `settledInDatabase` 核对（roomd 那条测试用的是同一个函数）；录像 `<battle>.wrpl` 落在
`-record-dir` 里。变异 3 条（`target/hv/mut-battled-settle.py`，本机 PG）全红：matchd 开局时不带 settle 地址（`battle.go`
的 `req.Settle = ""`）→ battled 回 400 "battle_id and settle go together"，排队的人进不去；matchd 不先向 apid 记这一局 →
"battled never settled through apid"；battled 收场不结算 → 同上。踩到的：第一处变异一开始改的是 gRPC 那条路
（`rpcStart` 里的 `Settle: req.Settle`），而这条测试走的是 HTTP 控制接口 —— 变异"没生效"（全绿），改到两条路共用的
`openRemote` 才红。本机 `scripts/pg-local.sh ./hosts/matchd -run TestBattledSettlementReachesTheDatabase` 绿（14 秒）。跳过的：
CI 还没跑（随这次推送）；gRPC 那条传输（`grpc://`）的结算进库没有单独的测试（开局契约是同一个结构体，变异在共用处）。

**配对补两条 + 发现一个看不见的闸门**（2026-12-21，模型自己排的下一刀）：econ-pairs 多了 E8（`rate()` 里"只有全员真人
的局计分"那一段去掉 → `TestSettleRates` 红在"a win against a bot moved MMR"，1016 → 1031；`svc/econ/rating.go` 进了
被改文件的表）。battled 控制接口那三条"只见过绿"的机制做了变异（`target/hv/mut-battled-control.py`）：不带凭据不拒
→ "want 401"、开着不回 409 → "want 409"、录像名不默认成对局号 → "the recording is missing"，各红一次。**顺带发现**：
`core.Battle.Abort` 的闸门（叫停过的房间再叫停不算数）在 battled 的控制测试里是看不见的 —— 把 `|| r.aborted` 拆掉那条
测试照样绿，因为叫停之后房间几微秒就收场、从列表里消失，第二次 `Abort` 看到的是"没有这个房间"。补了
`worms/battle_test.go` 的 `TestBattleAbortCountsOnce`：用一个卡在第一个 tick 上的时钟（`heldDriver`，`Next` 第一次被调时
先等放行，ctx 取消了也等）把"已经叫停、还没收场"的窗口按住 —— 第一次 `Abort` 回 true、第二次回 false，放行后房间收场、
列表空（本机 0.04 秒绿）；拆掉闸门红在"a second Abort of room 7 said it aborted something"。跳过的：`Join` 分流、
`drain` 那些还是只有见绿（`TestBattleRoutesByRoom` 等有断言，但没做变异）。CI：`b581c10` 和 `d831add` 一起是第 74 次运行，
红在 `-race` 那一步 —— 这条新测试自己的 DATA RACE，见下面一段；修掉之后第 75 次运行全绿，E8 在 CI 里红在"a win against a bot moved MMR"。

**测试自己的竞争 + 收场的信号那一路**（2026-12-21，CI 第 74 次运行抓到的；`worms/battle_test.go`、`hosts/battled/main_test.go`）：
第 74 次运行 `-race` 报的是 `TestBattleAbortCountsOnce` 自己的毛病：`done` 只说明服务端那一半收场了，客户端的 loopback goroutine
可能还在 wasm 里跑自己的一步，而测试一返回 `t.Cleanup` 就把它的 sim 实例关掉 —— `Instance.Close` 写 `in.mod`、`Instance.fn`
同时读它（本机 `-race` 跑 40 次抓到 1 次，和 CI 是同一份报告）。改法是等客户端退出再返回（结果放进带缓冲的 channel；结果本身
不是这条测试要看的 —— 叫停的房间不发 Bye，客户端报的是连接被关）；`-race` ×40 零报告，变异 `abort-twice-says-yes` 照样红。
顺带把"SIGTERM / 第二个 Ctrl-C 没在测试里发过"补上：`TestSIGTERMDrainsBeforeItExits`（SIGTERM 之后开房 503、局打完、结算报出去、
以 0 退出）、`TestASecondSIGTERMExitsAtOnce`（宽限里第二个 SIGTERM 立刻把进程带走：退出状态是"死于 SIGTERM"，局不结算），
信号真发给子进程（Windows 上跳过），席位用 roomcli 坐（`roomcliFiller`，不查终局哈希，不要 bot）。**本机第一次有了 Linux 下的
跑法**：WSL 里装了一份 Go（`~/sdk/go`，用户目录，不碰 Windows 那份；`GOMODCACHE` 指向 Windows 的模块缓存就不用再下载），
两条绿（15.8 / 5.5 秒）；变异 `target/hv/mut-signal.py` 两条全红（信号那条 goroutine 永远等不到 → 第一条红在"日志里没有
shutdown  signal"；第一个信号之后不 `stop()` → 第二条红在"第二个 SIGTERM 之后 10 秒还在收场"）。跳过的：第二个 Ctrl-C 发的
是 SIGTERM 不是 SIGINT（同一个 `NotifyContext`，道理一样）；WSL 里没有 bot-seat，带 bot 的那些测试在那边是跳过的。
同日补上"收场时局里的人重连回来"（`7778d44`，`TestAResumedClientIsLetBackInWhileBattledIsDraining`）：roomcli 带 `-rejoin-at 100`，在第
100 tick 断开再重连，SIGTERM 赶在它前面；房间里要有"seat 0 resumed at tick"且在"shutdown  signal"之后，局照常打完、结算、以 0 退出
（WSL 15.3 秒）；变异 `target/hv/mut-resume.py` 两条全红（收场一开始就关游戏端口、收场中来的新连接一律关掉）。`beginShutdown` 的注释
一直说"游戏端口照常开着，局里断线的人还能回来"，这一句现在有测试盯着了。还欠的：几个局同时收（matchd + roomd
这一侧同日稍后有了，见下面「几个局同时开、同时收」；battled 收场时几局同时收仍没有单独的测试）。

**结算卡住时收场不挂**（2026-12-21，`TestBattledExitsWhenASettleNeverAnswers`）：替身 apid 收下结算请求永远不答
（`hangingApid`，测试结束才放开），`POST /v1/shutdown` 之后 battled 要照样以 0 退出、日志说"some settle(s) still pending
after another 2s — leaving them to the reconcile loop"。先红（24 秒，"battled is stuck in shutdown"）—— 修之前是真的挂：
`drain` 在 `roomCancel` 之后无限期等 `live` 数到零，而结算卡在一次没有超时的 POST 上（`http.DefaultClient`）。两处都改：
`roomutil.PostOutcome` 每一次 POST 最多等 `settleTimeout`（5 秒；`TestPostOutcomeGivesUpOnAnAnswerThatNeverComes` 调到 100 毫秒，
照样 6 次 5 段退避，0.6 秒），`drain` 叫停之后再等一个宽限就有上限。本机绿 7.3 秒；变异 `target/hv/mut-hanging-settle.py`
三条全红：叫停之后无限期等（27 秒红在"stuck in shutdown"）、走的时候不说有局没结算（红在"does not say it left a settle
behind"）、结算的 POST 没有超时（单元那条 32 秒红在"still waiting"；battled 那条靠 `drain` 的上限照样绿）。roomd 一局一进程、
`Settle` 在 `main` 里同步调，它靠的就是那个超时 —— 没有单独的 roomd 进程级测试（替身 apid 挂住 + roomd，道理同一条单元）。

**matchd 的优雅收场**（2026-12-21，`hosts/matchd/shutdown.go`）：Ctrl-C / SIGTERM 和
`POST /v1/shutdown`（带服务凭据，回 `{"draining":true,"rooms":N}`；`-dev` 且没给 `-service-token` 时谁都能叫）走同一条路 ——
不再撮合新的局（新排队的、还在等的都回 503 `matchd is shutting down`；已被 `Take` 拿去开房的人不在此列），开着的
roomd 子进程打完、结算、自己退了之后进程才以 0 退出，最多等 `-shutdown-grace`（默认 30 秒），到点杀掉（不结算）。
不直接退的原因：roomd 的 stdout 接在 matchd 的管子上，matchd 一退 roomd 下一次打日志就被 SIGPIPE 带走。
做法：`roomSet`（登记每个刚 `Start` 的 roomd，`Wait` 等它们；收场开始后 `add` 回 false，调用方把没赶上的房间杀掉、
给排队的人 503）、`Matcher.Stop`（`stopping` 之后 `Tick` 不再 `Take`、`Enqueue` 回 `ErrShuttingDown`、没被拿走的等的人
各拿到 503 并从队里拿出来；`Take` 的时候在锁里给 waiter 记 `taken`）、main 里 `net.Listen` + `srv.Serve`，`started` 关上后
`drain()` 再 `srv.Shutdown`。测试：`TestMatchdDrainsBeforeItExits`（401 / 503 / 局打完才退 / 日志顺序，本机 13.0 秒）、
`TestMatchdAbortsRoomsThatOutliveTheShutdownGrace`（10.8 秒）、`TestSIGTERMDrainsMatchdBeforeItExits`（Unix；本机 Windows 跳过；
CI 第 82 次运行 matchd 整包 174.3 秒绿，比第 81 次多 24 秒、和三条新测试的本机耗时对得上，但那一步不带 `-v`，测试名看不见）、
单元两条（`TestStopReleasesThePeopleStillWaiting`、`TestStopKeepsTheMatchesAlreadyOpening`）。先红（404）后绿；
变异 `target/hv/mut-matchd-drain.py` 四条全红（收场一开始就杀局 → 红在"排队 503"那一步，因为 matchd 已经退了；收场后还收
排队的人；房间不登记 → 红在 `rooms:0`；把正在开房的人也打发走）。整包本机 218.7 秒绿。
跳过的：第二个 Ctrl-C 没有专门测试（Windows 上发不了，CI 的 Linux 才能跑）；`-queue` 共用一条队时的收场没试过；
~~`-battle` 模式下 matchd 退出对 battled 里的局没有影响这件事没有单独测试~~（2026-12-21 `e1114c3`：
`TestMatchdLeavingDoesNotTouchARoomBattledIsRunning`，见下面「matchd 退了不碰 battled 的局」）。顺手把 `battle.go` 的 CRLF 换成了 LF（gofmt 之前一直报它）。

**商城目录接口 + 开发窗口里能看能买**（2026-12-21，`11357c4`，`hosts/apid/main.go`（`GET /v1/catalog`）、`hosts/apid/main_test.go`、
`crates/roomnet/src/{lib,matchq}.rs`（`ShopItem` / `Wallet` / `catalog()` / `buy()`）、`crates/sim-dev/src/{main,shop}.rs`（`--shop` / `--buy ID`）、
`crates/loc/src/lib.rs`、`README.md`「装饰物」「窗口里看账号」）：商城此前只有"买"（`POST /v1/cosmetic/buy?id=…`）和"拥有什么"
（`GET /v1/cosmetics`），没有"卖什么" —— 价钱表 `econ.CosmeticPrices` 只有服务端自己看得见，客户端要画商店只能把它抄一份。
现在 `GET /v1/catalog` 一件一行 `id price owned`（按 id 排序，`owned` 是 1 / 0，一次读 bitset），存储故障 500。roomnet 多了
只用 std 的 `catalog()` / `buy()`：`request()` 多一个"再加几行请求头"的参数（`Idempotency-Key` 从这里走，`post()` 传空）；
被拒（402 钱不够 / 409 已经有了 / 404 不卖）和同一个键重发的 `duplicate` 都是带原文的 `Protocol` 错，不是零值钱包。
sim-dev 多了 `--shop --name`（抬头：地址、几件、手上的金币；然后一件一行，`owned` / `-`）和 `--buy ID --name`（幂等键每次运行都新：
`sim-dev-<player>-<纳秒>`；成功打 `-- bought … ; now N coins, M gems`），不开窗口、不打局、退出码 0 / 2；`parse_args` 拆出
返回 `Result` 的 `parse_rest`，于是"哪些旗子互斥"能测（`--shop` / `--buy` 要 `--name`，和 `--match` / `--connect` / `--replay` /
`--rules` / `--islands` 互斥，`--shop` 和 `--buy` 也互斥）。测试：apid 两行（目录、存储故障）；roomnet 先红后绿 4 条
（`catalog_reads_id_price_and_owned` 红在 `E0422` 没有 `ShopItem`；`an_answer_without_a_wallet_is_not_a_wallet` 红在
`Ok(Wallet { coins: 0, gems: 0 })`）；sim-dev 先红后绿 3 条（`list` / `bought` 红在没有函数；`parse_rest` 红在没有函数）。
本机端到端（`target/hv/shop-e2e.sh`、`shop-e2e-buy.sh`：真 gated 内存账号 + 真 apid + 本地 PG）：新账号 40 金币、五件都买不起
（402）；用 `-allow-dev-iap` 给 50 钻石、三次 `coins_100` 换到 340 金币 → `--buy hat_party` 成功、140 金币 20 钻石 → 再买 409 →
`grave_cross` 402 → `nope` 404 → 中文目录里 `hat_party  200 金币  已拥有`；apid 日志 `cosmetic player=1 id=hat_party`。
跳过的：没有自动化测试盖 `shop::run`（要网络；sim-dev 不在 CI 里）；没有"装备"的概念（买了只是拥有，戴上是 M6 的 UI）；
窗口里没有商店界面（minifb 没有字体）；Unity 的商店界面还没读这个接口；没做变异跑（这一刀的闸是那三条先红后绿）。

**C# 客户端读商城目录、买东西**（2026-12-21，`ba80f4b`，`unity/Assets/BoomSquad/GateClient.cs`（`CatalogItem` / `Wallet` /
`Catalog` / `Buy`，`Post` 多一个带 `Idempotency-Key` 的重载）、`unity/Tests/NetBridgeSmoke.cs`（`-api` 的最后看目录、买一件）、
`hosts/matchd/csharp_test.go`、`README.md`「Unity 场景里的壳」「战绩」）：Unity 那一半接上商城的两条 HTTP。`Catalog` 严格解析
三列（不是三列、价钱不是数、第三栏不是 0 / 1 都是 `WireException`）；`Buy` 带会话和幂等键（键为空在**发请求之前**就
`ArgumentException`），回答里没有 `coins` / `gems` 行是 `WireException`，非 200 是 `GateRefusedException`（apid 的原话在里头）。
冒烟 `-api` 在战绩 / 录像之后：`client   catalog N items`、一件一行 `client   catalog   <id> <price> owned|-`，然后买目录里
第一件还没有的（键 `smoke-<player>-<ticks>`），打 `client   bought <id> coins=N gems=M` 或 `refused: …`。替身 apid 那条测试
（`TestCSharpClientListsMatchesAndFetchesAReplay`，CI 的 Windows 列）：替身多认 `GET /v1/catalog`（两件，一件已拥有）和带键的
`POST /v1/cosmetic/buy`（没键 400；买 `grave_cross` 回 `coins 140 / gems 20`，别的 409），期望 `catalog 2 items`、两行目录、
`bought grave_cross coins=140 gems=20`，第 5 / 6 次请求是 `/v1/catalog` 和 `POST /v1/cosmetic/buy?id=grave_cross`；先红在
"did not print client   catalog 2 items"（17 秒），绿 12.6 秒。真 apid + PG 那条（本机，`TestCSharpClientFetchesTheReplayApidHas`）
多了 `catalog 5 items` 和 `bought grave_cross refused: 402`（新账号 40 金币），14.0 秒绿；`TestUnityShellCompiles` 绿。
变异 `target/hv/mut-csharp-shop.py` 五条全红（键的头改名 → 替身 400、目录读成 `/v1/cosmetics` → 404、`owned` 永远 false、
冒烟把 owned 打成 `-`、钱包两栏对调）；第一版里两条写得不对（删掉整句让 `try` 变成 `if` 的身体 → 编译错，算"红得不对"），
改成改名字。跳过的：回答里没有钱包行 / `duplicate` 那条 C# 路径没有测试（替身不回那种回答）；场景里的商店界面没画
（要 Unity 编辑器）；真 apid 那条买成的路只在 sim-dev 那一刀验过（C# 这边新账号只能是 402）。

**sim-dev 拿录像回来看（`--fetch-replay`）**（2026-12-21，`995166a`，`crates/roomnet/src/{lib,matchq}.rs`（`fetch_replay`、
`request_raw`）、`crates/sim-dev/src/{main,replay_fetch}.rs`、`crates/loc/src/lib.rs`（`DevReplaySaved` / `DevReplayBadId`、用法两种
语言）、`README.md`「录像」「开发窗口里拿一局的录像回来看」）：`roomcli -fetch-replay` 的窗口版。`sim-dev --fetch-replay
BATTLE --name NAME [-o FILE]`：以 `--name` 在 gate 登录，`roomnet::fetch_replay`（`GET /v1/replay?battle=…`，带会话）把
`.wrpl` 的字节原样拿回来 —— `request()` 拆成 `request_raw()`（`\r\n\r\n` 在字节里找，正文不经过 `from_utf8_lossy`）和一层
文本包装；写进 `<battle>.wrpl`（或 `-o FILE`），打 `-- saved FILE (N bytes); opening it`，然后交给 `replay_view::run`
（和 `--replay` 同一条路、同一个退出码）。不是自己的局 / 没有这一局 404、apid 连不上、写不进文件都是退 2、原话打出来。
对局号在解析参数时就查 `^[A-Za-z0-9_-]{1,64}$`（它拼成文件名）、要 `--name`、和 `--match` / `--connect` / `--replay` /
`--shop` 互斥、`-o` 只跟它走。先红后绿：roomnet `fetch_replay_returns_the_bytes_or_the_refusal`（红在"找不到函数"；假 apid
回正文里带 `\r\n\r\n` 的二进制 → 字节一个不差、路径和会话带对、404 带原话）、sim-dev
`fetch_replay_needs_a_name_and_a_safe_battle_id`（8 种坏法）、`the_file_is_the_battle_name_unless_told_otherwise`；顺手修了
"原因就是用法时用法打两遍"（`complaint()`，先红后绿，变异 `target/hv/mut-fetch-usage.py` 一条红）—— 这之前所有互斥 /
少 `--name` 的错都把用法打两遍。本机端到端 `target/hv/fetch-e2e.sh`（真 gated + 真 apid（本地 PG、`-record-dir`）+ 真
matchd（`-api` 结算、bot 1 秒后补位））：一局 37 秒打完（1951 tick、20 帧、528 字节、`0xadce564c7cfb7121`、席位 1 赢、结算
+10 金币），`--fetch-replay … -o fetched.wrpl` 打 `-- saved … (528 bytes); opening it` 后窗口打开（15 秒后杀掉，退出码 124），
`cmp` 和 matchd 落盘的 `b1797831741-1-f24794188a00.wrpl` 逐字节相同；`nope` → `answered 404: no such battle` 退 2；换成
`stranger-…` 登录要同一局 → 同一句 404 退 2；`a/b` → `a/b: a battle id is 1..64 of [A-Za-z0-9_-]` 退 2；不带 `--name` →
用法（现在只打一遍）退 2；中文 `-- 已存到 ….wrpl（528 字节）；打开看`；apid 关掉 → `由于目标计算机积极拒绝… (os error
10061)` 退 2。第一遍跑红在 matchd 开局那一步 `api: start …: 401 Unauthorized a service credential is required`（队列把人拒成
503）：`apid` 要带 `-service-token`（和 matchd 同一个文件），脚本补上了。跳过的：`replay_fetch::run` 本身没有单元测试
（登录 + HTTP + 文件，由端到端盖着）；窗口打开之后的操作和 `--replay` 一样、没有再看；`-o` 指向写不进去的地方那条
（退出码 2）只在代码里、没跑过。

**装饰物戴上（`--wear` / `POST /v1/cosmetic/wear`）**（2026-12-21，`679f40e`，`svc/econ/cosmetic.go`（`WearCosmetic` / `Worn` /
`ErrNotOwned` / `ErrNoSuchCosmetic` / `clearBit`）、`svc/pgschema/schema/008_cosmetic_worn.sql`、`hosts/apid/main.go`（两条接口、
`economy` 接口多两个方法）、`crates/roomnet/src/matchq.rs`（`wear` / `worn` / `id_lines`）、`crates/sim-dev/src/{main,shop}.rs`、
`crates/loc/src/lib.rs`（`DevShopWorn` / `DevWearing`、用法）、`unity/Assets/BoomSquad/GateClient.cs`（`Worn` / `Wear` / `Ids`）、
`README.md`「装饰物」「开发窗口里看商城、买东西、戴上」「Unity 场景里的壳」）：买了之后**戴上**的服务端一半 + 三个客户端。
戴的存成第二个 bitset `player_cosmetic.worn`（迁移 008；bit 下标同 `owned`），**只能戴已有的**（`ErrNotOwned` → 404
`not owned`；id 不在表里 → `ErrNoSuchCosmetic` → 404 `no such cosmetic`；少了 `id` → 400），一个 id 的**种类**是第一个 `_`
前面那截（`hat` / `grave` / `skin`），每种只戴一件 —— 再戴同种的一件就是把原先那件换下来，别种的不动；`WearCosmetic` 在一个
事务里 `INSERT … ON CONFLICT DO NOTHING` + `SELECT … FOR UPDATE` + 清同种的位 + 置这一位，不动 `owned`。apid：
`POST /v1/cosmetic/wear?id=ID`（200 戴着的一览，一行一个 id）、`GET /v1/cosmetic/worn`。roomnet：`wear` / `worn` 只用 std，
`id_lines()` 解析一行一个 id（空正文 = 空一览），非 200 是带原文的 Protocol 错。sim-dev：`--wear ID --name NAME` 打
`-- wearing hat_crown, grave_cross`（中文 `-- 戴着 hat_crown、grave_cross`），`--shop` 里正戴着的标 `worn`、有但没戴的 `owned`，
和 `--shop` / `--buy` / 打局的旗子互斥。C#：`GateClient.Worn(session)` / `Wear(session, id)`；冒烟 `-api` 最后打 `client   worn N …`、
把刚买的那件戴上 `client   wearing …`（没买成也没有已有的就 `client   wearing nothing: nothing is owned`）。先红后绿：
econ `TestWearCosmetic`（PG：买三件 → 戴 → 换 → `Cosmetics` 还是三件）、apid 表 8 行、roomnet
`wear_and_worn_are_one_id_per_line_or_the_refusal`、sim-dev 参数 4 种坏法 + `--shop` 的 `worn` 标记 + `wearing` 两种语言、C# 替身
apid 那条先红在缺 `Worn` / `Wear`（编译错），绿后期望 `client   worn 1 hat_party` / `client   wearing hat_party grave_cross` 和
第 7 / 8 次请求的路径；真 apid + PG 那条（本机）新账号买不起 → `client   worn 0` / `nothing is owned`。变异
`target/hv/mut-csharp-wear.py` 两条全红（戴已有的而不是刚买的、`Worn` 回空）。本机端到端 `target/hv/wear-e2e.sh`（真 gated +
真 apid（本地 PG、dev 内购换成 1040 金币））：`--wear skin_gold` → `answered 404: not owned` 退 2、`--wear nope` → 404
`no such cosmetic` 退 2、`--wear hat_party` → `-- wearing hat_party`、再 `grave_cross` → `hat_party, grave_cross`、再 `hat_crown` →
`hat_crown, grave_cross`（帽子换掉）、再戴一次 `hat_crown` 不变、`--shop` 里 `hat_party  … owned` 另两件 `worn`、curl
`/v1/cosmetic/worn` = `hat_crown grave_cross` 而 `/v1/cosmetics` 还是三件、不带 id → `id is required`、中文 `-- 戴着
hat_crown、grave_cross` / 目录 `戴着` / `已拥有`、apid 日志 `cosmetic player=1 wear=…`。跳过的：`shop::run` 的 `--wear` 分支
没有单元测试（登录 + HTTP，由端到端盖着）；`clearBit` 越过字节长度只顺带；两个玩家同时戴同一行的 `FOR UPDATE` 只在代码里、
没做过并发测试；戴着的带进房间见下一段（同日）；画在对手身上还没做，录像里带戴着什么再下一段。

**把戴着的装饰物带进房间（`GET /v1/battle/roster`）**（2026-12-21，`48e2302`，`hosts/matchd/main.go`（`wornOf` /
`startBattle` 带 `worn=` / 排队回答第五行 `battle`）、`hosts/matchd/queue.go`（`Assignment.Battle`）、`hosts/matchd/redisqueue.go`
（`resultMsg.Battle`）、`svc/econ/battle.go`（`StartBattle` 多一个 `worn`、`BattleRoster`、`ErrWornPerSeat`）、
`svc/pgschema/schema/009_battle_worn.sql`、`hosts/apid/{main,roster}.go`（`parseWorn`、`battleRoster`）、
`hosts/roomcli/main.go`（`rosterAt`）、`crates/roomnet/src/matchq.rs`（`Queued.battle`、`roster` / `RosterSeat`）、
`crates/sim-dev/src/{main,shop}.rs`（`shop::roster`）、`crates/loc/src/lib.rs`（`DevRosterSeat` / `DevRosterUnavailable`）、
`unity/Assets/BoomSquad/{GateClient,OnlineSession}.cs`（`Roster` / `RosterSeat` / `QueuedSeat.Battle` / `Battle`）、
`README.md`「装饰物」「窗口里看账号」「matchd 向 gated / apid 的请求带超时」）：房间里**不传**装饰物（wire / `SIM_VERSION`
不动），客户端排到之后拿排队的回答里的对局号向 apid 换名册。matchd：`record()` 开局前对每个有会话的席位 `wornOf`
（GET `{api}/v1/cosmetic/worn`，`Authorization: Session <hex>`，走 `gateDo` 5 秒；非 200 / 解析失败记一行
`worn     account N: …`、当作没戴），`startBattle` 的 query 多一个 `worn=`（`url.Values` 编码，`:` → `%3A`）。apid：`parseWorn`
要求一席一项（空字符串 = 没有）、每项是 `id:id:…` 或空、id 合 `^[A-Za-z0-9_-]{1,32}$`，不对 400；`GET /v1/battle/roster?battle=ID`
（要会话；对局号不合 `^[A-Za-z0-9_-]{1,64}$` 400；`ErrNoSuchBattle` 或会话的账号不在 `player_ids` 里 → 同一个 404
`no such battle`；存储失败 500）一席一行 `<席位> <账号> <id,id… | ->`。econ：`battle_record.worn TEXT[] NOT NULL DEFAULT '{}'`，
`StartBattle` 的 `worn` 为 nil 就是全空、给了就要和 `players` 一样长（`ErrWornPerSeat` → apid 400）；`BattleRoster` 读回来、
不足的席位补空。排队的回答：`addr / room / seat / ticket / battle` 五行，`Queued.battle` 在老的撮合器不给时是空、C# 是 null。
roomcli：排到之后（有会话、有对局号）`rosterAt`，打 `client   roster battle <id>: 0=N:hat_party,grave_cross 1=0:-`，拿不到
`client   roster <id> unavailable: …`、照样进房。roomnet `roster(api, session, battle)` 只用 std（`request()` 多带会话头），
一席一行解析成 `RosterSeat { seat, player, worn }`，`-` 是空的；sim-dev `--match` 排到之后、`online::run` 之前打
`shop::roster`（`-- seat 0: player N wears hat_party, grave_cross` / 中文 `-- 席位 0：账号 N 戴着 hat_party、grave_cross`），
拿不到打 `-- roster <id> unavailable: <原文>`。C#：`GateClient.Roster(session, battle)`（30 秒；行解析不了是 `WireException`），
`OnlineSession.Battle` 在 `Begin()` 里存下，冒烟 `-api` 在握手之前打 `client   roster N seats` / `client   roster   seat 0 player N wears …`。
先红后绿：apid 表 4 行（`worn=hat_party,,x` / `hat%20party` 400、`hat_party:grave_cross,` 200）+ `TestBattleRosterListsTheSeats`
+ `TestBattleStartHandsThePlayersToEcon` 的 `wornOf`；econ `TestBattleRosterKeepsWhatEachSeatWore`（PG：老局没有 worn → 全 `-`）；
matchd `roster_test.go` 两条（替身 apid 记下 `worn=`、`battle` 在排队回答里、roomcli 打出的名册；替身回 500 不挡开局）+
`TestAGateThatNeverAnswersDoesNotHangTheMatcher` 多一行 `wornOf`；roomnet 3 条（五行解析、老回答没有 battle、名册读入 / 404）；
sim-dev `roster_says_who_sits_where_wearing_what`；C# 替身 apid 那条（第九条路径、三行输出）和真 apid 那条（matchd → 真
`/v1/cosmetic/worn` → `worn=` → 库 → 真 `/v1/battle/roster` → 客户端）。变异全红：`target/hv/mut-apid-roster.py` 3 条（不查是不是
这一局的人、id 不查格式、`worn` 丢了）、`mut-rust-roster.py` 5 条（R1 不读 `battle`、R2 戴着的丢掉、R3 404 当成功、S1 戴着的打成 `-`、
S2 空的不打 `-`）、`mut-csharp-roster.py` 2 条（C1 不读 `battle`、C2 戴着的打成 `-`）、`mut-gate-timeout.py`（四类请求 20 秒）。
本机端到端 `target/hv/roster-e2e.sh`（真 gated + 真 apid（PG、dev 内购）+ 真 matchd（`-api`、roomd 子进程、bot 补位））：戴上
`hat_party` / `grave_cross` 后 roomcli 打 `client   roster battle b…-…: 0=1:hat_party,grave_cross 1=0:-`、`sim-dev --lang zh --match`
打 `-- 席位 0：账号 1 戴着 hat_party、grave_cross` / `-- 席位 1：账号 0 戴着 -`，curl 同局 `0 1 hat_party,grave_cross` / `1 0 -`，
别人的会话 404 `no such battle`、`battle=a%2Fb` 400，matchd 日志里没有 `worn` 的错，apid 日志 `battle b… started, players [1 0]`。
跳过的：`wornOf` 的超时只在那条"永远不答"的测试里（真 apid 卡住 5 秒时排队的人要多等这 5 秒，没量）；两个真玩家
（都是会话、都戴着）的名册只在替身 apid 的链路测试里见过，本机端到端是一人一 bot；`roomcli` 的 `-match` 没有 `-api` 时
不打名册（静默）只在代码里；mmr_test 的替身 apid 对 `worn` 的 GET 回 404（matchd 记一行日志、照打）；Redis 队列那条
（`redisqueue.go` 的 `battle`）没有 Redis 上的测试，和以前一样；Unity 场景里还没画（§8；录像里带戴着什么是下一段）。

**录像里带上每个席位开局戴的（容器版本 3）**（2026-12-21，`4a7fbb1`，`crates/sim/src/replay.rs`（`FORMAT_WITH_WORN` / `WornBlock` /
`encode_worn_block` / `worn_block_bytes` / `ReplayHeader::worn_len`，`ReplayErrorKind::WornBlock = 13`）、`crates/sim/tests/replay.rs`、
`crates/sim-dev/src/replay_view.rs`（`Recording::decode` 先切块再切内容、`worn_lines`）、`crates/sim-dev/src/shop.rs`（`joined` 改
`pub(crate)`）、`crates/loc/src/lib.rs`（`DevReplayWorn`）、`worms/worn.go`（`EncodeWornBlock` / `ParseWornBlock` / `WornList` /
`SplitReplay`）、`worms/record.go`（`SetWorn`、`End` 写版本 3）、`worms/replay.go`（`ReplayOutcome` 走 `SplitReplay`）、
`worms/simhost/simhost.go`（`ReplayFormatPlain` / `ReplayFormatWithWorn` / `ReplayWornLenOffset = 96`）、`hosts/roomd/main.go`
（`-worn`）、`hosts/matchd/main.go`（`seating.worn` / `wornParts`，`wornOf` 回一揽 id）、`hosts/matchd/battle.go`
（`startRequest.Worn`、gRPC 的 `Worn`）、`proto/battle/v1/battle.proto`（`repeated string worn = 11`，`battle.pb.go` 重新生成）、
`hosts/battled/{main,grpc}.go`（`prepare` 查席位数 → `roomParams.worn` → `SetWorn`）、`hosts/roomcli/main.go`（`playReplay` 走
`SplitReplay`、`replayWorn`）、`unity/Assets/BoomSquad/ReplayPlayer.cs`（`Replay.Worn` / `ParseWornBlock`）、`unity/Tests/NetBridgeSmoke.cs`
（`-play-replay` 一席一行）、`README.md`「换内容：`roomd -rules`」「装饰物」和 C# 放录像那两段）：格式 —— 版本 3 = 头部 + 帧 +
内容块（320 字节；默认内容的房间也把默认内容写进去，放的时候 `Open` 拿到的是同一份）+ "戴着什么"块（`u8 席位数 | 每席
u8 件数 | 每件 u8 长度 + ASCII id`；自描述：必须刚好读完；不超过 8 席、每席不超过 8 件、id `^[A-Za-z0-9_-]{1,32}$`），块的 u16
长度在头部第 96 字节（`_reserved[0..2]`），`format_ver = 3`。Rust `validate` 认 1 / 2 / 3：版本 3 的长度为 0 是 `WornBlock` 错、
缺内容块是 `ContentBlock` 错；将来的版本仍是 `FormatVersion` 错（报"期望 3"）。戴着什么不参与物理：同一局放出来还是同一个哈希。
链路：matchd `record()`（带 `-api` 时）把每个席位 `wornOf` 的一揽存进 `seating.worn`（`worn=` 的正文由 `wornParts` 拼：一席一段、
id 用 `:`，段用 `,` —— 和 roomd `-worn`、开局契约 `worn` 是同一种写法）；拉 roomd 时 `recordDir != "" && s.worn != nil` 就递
`-worn "hat_party:grave_cross,"`，`-battle` 时写进 `startRequest.Worn []string`（JSON `worn`；gRPC `StartBattleRequest.worn`）。
roomd `worms.WornList(strings.Split(…, ","))`，写不成块（席位太多、id 带空格 / 超长）就记 `worn     -worn … cannot be recorded,
ignored`、照录版本 1 / 2；battled `prepare` 先拒 `len(worn) > seats`（400 / INVALID_ARGUMENT），再 `WornList`。读者三家同一个顺序
（先按头部长度切"戴着什么"并验块，再切内容块）：Go `SplitReplay`（版本 1 / 2 / 3，`ReplayOutcome` / `apid -reconcile` /
`roomcli -replay` 都走它；`roomcli` 放之前一席一行 `replay   seat 0 wears hat_party,grave_cross`，没戴 `-`）、Rust
`sim::replay::WornBlock::parse`（sim-dev `--replay` 打 `-- replay seat 0 wears hat_party, grave_cross`，中文 `-- 录像 席位 0：戴着 …`）、
C# `Replay.Parse`（`Replay.Worn string[][]`；冒烟 `-play-replay` 一席一行 `client   replay   seat 0 wears hat_party,grave_cross`）。
先红后绿：`crates/sim/tests/replay.rs` 3 条（块的往返、8 种坏块、版本 3 的头部要有内容和块）、sim-dev
`the_window_reader_reads_what_each_seat_wore`、`worms/worn_test.go` 2 条（`WornList` 的三种 nil；录出来的版本 3 切开来席 0 戴两件、
`ReplayOutcome` 和房间报的一样、头部长度少一字节 / 席位数 9 都拒、没说的是版本 1）、matchd `roster_test.go` 多 3 条（roomd、
battled HTTP、battled gRPC：替身 apid 说他戴着 `hat_party` / `grave_cross`，`records/<battle>.wrpl` 切开来席 0 戴两件、席 1 空、
放出来有赢家）、C# `TestCSharpClientPlaysARecordedReplay` 多两行（先红：版本 3 的录像 C# 放不了）。写的时候踩到两处：C# 第一版
仍从文件末尾数内容块，拿到的是错位的 320 字节，冒烟报 `sim_content_set failed (-4)`；worms 测试第一版按 tick 数猜帧数（120），
实际只有带输入的 tick 才有帧（2）。闸 38 的录像那一半手工重跑（`target/hv/g38-check.sh`）：版本 2 的 848 字节放出来哈希一样、
截了头的退出 2 并报 `replay content block`；`roomcli -replay` 放版本 3（`roomd -worn` 录的 873 字节）打两行 `wears`、哈希 OK ——
这要先重编 wasm：老 wasm 里 `sim_replay_run` 只认到版本 2，报 `FormatVersion header says 0x2, sim computed 0x3`（Go 的测试
不经 `ReplayRun`，所以没拦住）。本机 `go test ./...`（PG 开着；`matchd` 581 秒，`-timeout 30m` —— 默认 10 分钟在几个包并跑时
超时过一次，不是测试红）、clippy、`cargo test -p sim -p sim-dev -p loc` 全绿。跳过的：闸表里没有版本 3 的录像（`roomcli -replay`
打 `wears` 那两行只手工跑过）；链路测试里都是一人一 bot，两个真人都戴着的录像没造过；`roomd -worn` 的坏表（`-worn "a b,"` →
记一行、录版本 1）只手工跑过；Redis 队列那条不传 worn、没动；`sim-dev --fetch-replay` 拿一份版本 3 的录像回来看没手工跑
（窗口要人关）；Unity 场景里还没按 `Replay.Worn` 画帽子（§8）；变异脚本没写（三条新测试红的原因各不相同：`undefined: WornList`、
录像是版本 1、C# 放不了版本 3）。

**开发窗口里把每队开局戴着的画在虫子头上**（2026-12-21，`f9ee4bb`，`crates/sim-dev/src/draw.rs`（`Worn<'a>` / `Glyph` / `GlyphKind` /
`worn_glyph` / `glyph` / `worn_hats`，`draw_frame` 多一个参数）、`crates/sim-dev/src/shop.rs`（`worn_table`）、`crates/sim-dev/src/main.rs`
（`--match` 的名册 → 表；`--connect` / 热座传空表）、`crates/sim-dev/src/online.rs`（`run` / `play` 多收一张表）、
`crates/sim-dev/src/replay_view.rs`（`Worn(&recording.worn)`）、`README.md`「窗口里看账号」「装饰物」和 C# 放录像那几段）：
席位 = 队（`Turn::accepts_from(slot)` 就是 `slot == team_of(worm)`），名册一席一段正好按队取（`Worn::of_team`，表比队数短
就是空）。画法：那一队每只活着的虫子头顶上方 `y0 - 15` 起一排 5×5，一件一个、件间 1 像素、整排以身体中线居中（最多 8 件
47 像素）；形状看 id 第一个 `_` 之前的前缀（`hat` 帽檐 + 帽身、`grave` 十字、`skin` 环、别的一个点），颜色看字节和取四个之一
（`hat_party` 和 `grave_cross` 不同色）—— 窗口里没有商品目录，不认识的 id 也画得出来。只用 `rect`（自己裁边），虫子贴着画面
上沿时探出去的部分不画。先红后绿：`draw.rs` `what_a_seat_wore_is_drawn_above_its_worms`（两只虫子分属两队、只有席 1 戴
`hat_party` / `grave_cross`：帽檐 (197, 282)、帽身 (196, 279)、十字的两臂、角上是天、两件之间 (200, 280) 是天；席 0 那一块和
`Worn::default()` 时都是天；先红：骨架不画、占位的 `worn_glyph` 给所有 id 同一个颜色 —— "两件不同的装饰物画成了同一个颜色"）、
`shop.rs` `worn_table_is_indexed_by_seat`（乱序、席位 9 丢掉、空名册；先红：空表）。clippy 本机对 sim-dev 也跑（CI 的 lint 不跑
它）、`cargo fmt --all --check` 干净、`cargo test -p sim -p sim-dev -p loc` 全绿。跳过的：窗口要人开着看，`--match` 真排到一局
看见对手头上的形状没手工跑（名册 → 表 → 像素每一段各有测试，但没有一条从真 apid 的名册画到窗口）；`--replay` 放版本 3 录像时
画出来没手工跑；Unity 场景里还没画（§8）；变异脚本没写（两条新测试各看过一次红）。

**Unity 场景里按名册给对手的虫子戴装饰物（几何体）**（2026-12-21，`2161a21`，`unity/Assets/BoomSquad/Hats.cs`（新）、
`OnlineSession.cs`（带 api 的构造、`Roster` / `Worn`、`Begin` 里问名册）、`WormDrawer.cs`（`SetWorn` / `BuildHats` / `SpawnBox`、
`teamOf`）、`BoomSquadRunner.cs`（`api` 字段、每帧 `SetWorn`）、`unity/Tests/NetBridgeSmoke.cs`（`-hats`、`client   session worn`）、
`hosts/matchd/csharp_test.go`（`Hats.cs` 进 `csharpSources`、`TestCSharpSmokeNamesTheHats`、名册那条多一行和十条路径）、
`README.md`「Unity 场景里的壳」「装饰物」）：`Hats.Of(id)` 和 `draw.rs` 的 `worn_glyph` 同一张判据（`hat_` / `grave_` / `skin_` /
别的前缀，颜色 = 字节和 % 4，四个颜色 `0xFFD166 0xFFFFFF 0x7AFFD6 0xC8A8FF`），`Hats.Table(roster, teams)` 一队一格（四队四格，
没出现的席位是空的、席位号 ≥ teams 的丢掉、null 进 null 出）。`OnlineSession` 构造时给了 apid 的地址才问名册（`GateClient.ForApi`），
排到之后、握手之前问一次，拿不到记一行 `roster   <battle> unavailable: …`、`Roster` 留 null；`Worn` 是 `Hats.Table(Roster,
Match.TeamCapacity)`，`Match` 还没开就是 null。`WormDrawer.SetWorn` 每帧调、表不变不动（`SameWorn` 逐字比）；表变了
`BuildHats`：先删旧的一排、把每只球调回队色，再按队查表 —— 帽 = 两个 Cube（帽檐 2.2×0.3×2.2、帽身 1.2×1.0×1.2，单位
`cellSize * 0.5`）、十字 = 两个细 Cube、皮肤 = 把球调成队色和装饰物色的一半一半（没有几何体）、别的 = 一个 0.6 的 Cube；
`Sync` 每帧把一排挪到球顶上方 `cellSize * 1.1`、件间 `cellSize * 0.9`、以身体中线居中，球藏起来那一排一起藏。只用替身里有的
API（`CreatePrimitive` / `Transform` / `Renderer.material` / `Material.color`；没有 `Vector3.up`、没有 Color 的加减，都是手算的）。
先红后绿：`TestCSharpSmokeNamesTheHats`（`-hats hat_party,grave_cross,skin_gold,crown` → `hat 0` / `cross 2` / `ring 2` / `dot 1`，
再一张乱序名册（席位 2 / 0 / 9）→ `table 4 seats: 0=hat_party,grave_cross 1=- 2=skin_gold 3=-`；先红：骨架每个 id 都答 `dot 0`；
`Table` 的期望第一版写错成"只留出现过的席位"，四队就该四格 —— 改的是测试），`TestCSharpClientListsMatchesAndFetchesAReplay`
多 `client   session worn 0=hat_party,grave_cross 1=-`，`asked` 从 9 条变 10 条、会话自己问的 roster 排第 1（先红：csc CS1729
没有六个参数的构造）。`TestUnityShellCompiles` 编过。整包 `go test ./hosts/matchd`（PG 开着）575 秒红两条：
`TestBattledSettlementReachesTheDatabase`（roomcli 被拒 `BadStamp` ×3）、`TestMatchdDrainsBeforeItExits`（排空时客户端连接在 tick 1634
断了、局没打完）—— 两条都不经 C#，单跑 9 条（两条 + 7 条 C#）全绿，是本机负载的抖动（§6 第 20 条那种）。跳过的：**场景里没在
编辑器里跑过**（帽子偏不偏、皮肤的颜色、`Shader.Find` 在编辑器里找不找得到，都没看过）；`Replay.Worn` 在场景里当时还没有人用
（下一刀 `47ba797` 补上看录像的入口）；贴图 / 商店界面是 M6 的 UI；变异脚本没写。

**Unity 场景里看录像的入口**（2026-12-21，`47ba797`，`unity/Assets/BoomSquad/BoomSquadRunner.cs`（`replayFile` / `replayTicksPerSecond`、
`Player`、放录像那一支 `Update`）、`ReplayPlayer.cs`（`CarvedThisFrame` / `CarvedTotal`）、`WormDrawer.cs` / `TerrainPainter.cs`
（`Sync(SimMatch…)` 重载）、`unity/Tests/UnityEngineStub.cs`（`Time.deltaTime`）、`unity/Tests/NetBridgeSmoke.cs`（摘要多 `carved=`）、
`hosts/matchd/csharp_test.go`（放录像那条多比一个数）、`README.md`「Unity 场景里的壳」「放录像」）：填了 `replayFile` 就不联机 ——
`Start` 读文件、`new ReplayPlayer`、控制台记一行 `replay   <文件> ticks N frames M  worn 0=… 1=…`；`Update` 按真实时间攒 tick
（`carry += replayTicksPerSecond * Time.deltaTime`，480 Hz、60 FPS 一帧 8 步；一帧最多放两秒的 tick，多出来的零头丢掉，卡过之后
不追），每帧先清 `CarvedThisFrame` 再喂几步，然后 `terrain.Sync(Player.Match, Player.CarvedThisFrame, false)`、
`worms.Sync(Player.Match)`、`worms.SetWorn(Player.Replay.Worn)`（版本 3 才有，版本 1 / 2 是 null、谁都不戴）；读不到 / 解析不了
`Debug.LogException` 一次、状态框里留着 `Replay  could not open …`，不去联机；左上角 `Replay  tick N / T`，放完
`Replay  tick T  winner W  OK | FAIL`。录像里不记房间的 Hz，所以 `replayTicksPerSecond` 是一个字段（roomd 默认 480，120 Hz 的局
手改）。`ReplayPlayer.Step()` 顺手把 `EvTerrainCarved` 的矩形记进 `CarvedThisFrame`（`Step` 只往里加不清，"每帧开头清"由调的人做，
和 `RoomClient.Pump` 开头清是同一个约定）。先红后绿：`TestCSharpClientPlaysARecordedReplay` 先打的那一局抓
`client   carved N dirty=`（N = 0 也红），放出来摘要那一行要有 `carved=N `（先红：没有 `carved=`）；`TestUnityShellCompiles`
先写 Runner 再编 → CS1501（`TerrainPainter.Sync` 没有三个参数的）/ CS1503（`WormDrawer.Sync` 不吃 `SimMatch`），加重载之后绿。
三条 C# 测试 + 编译 14.7 秒绿，`go vet` 干净。跳过的：**场景里的播放没跑过**（攒 tick 那几行、放出来的画面、状态框都没看过）；
放录像那一路的 `CarvedThisFrame` 只比了总数，矩形没和联机那一路逐块比（两条路都是 `Match.CarvedRect(i)`）；变异脚本没写。

**C# 放带自定义内容的录像 + 四条拒收**（2026-12-21，`deb48bf`，`hosts/matchd/csharp_test.go`（`TestCSharpClientPlaysARecordedReplay`：
battled `-rules`、长度核对、`content=`、四条拒收）、`unity/Tests/NetBridgeSmoke.cs`（摘要多 `content=`）、`README.md`「放录像」）：
battled 带 `-rules content/rules-example.txt` 打出来的那局录成版本 3 **带内容块** —— 之前放的只有默认内容，C# 切内容块那一段
（从"戴着什么"前面切）没被真文件走过。Go 这边先拿 wasm 问出 `ReplayFileSize(frames)` 和 `Sizes.Content`，核对文件长度 =
头部 + 帧 + 320 + "戴着什么"；C# 摘要多 `content=320`（先红：没有这个数）；放到同一个哈希（这一局 2,130 tick、29 帧、`carved=6`）。
四条拒收各造一份坏文件：截了尾（当成版本 1 的文件少 7 字节 → `not a multiple of`）、头部帧数多一帧（`frames, its header says`）、
帧的 tick 乱了序（第 1 帧排到第 0 帧前面；第 0 帧的 tick 是 0 就反过来把第 0 帧推后 → `before frame`）、席位数写成 9
（`worn block does not parse`）—— 都是退出 1 + `client   FAIL` + 各自那句话（这几条 C# 原本就会拒，这里只是把它钉住）。
18.5 秒绿，`go vet` 干净。跳过的：版本 2（只有内容块、没有"戴着什么"）的录像没单独造；每条拒收只试一种坏法。

**热座：本地一局用键盘打**（2026-12-21，`ca3de4e`，`unity/Assets/BoomSquad/HotSeat.cs`（新）、`unity/Tests/NetBridgeSmoke.cs`（`-hotseat`）、
`hosts/matchd/csharp_test.go`（`TestCSharpHotSeatMapsKeys`）、`unity/Assets/BoomSquad/BoomSquadRunner.cs`（`hotSeat` 入口）、
`unity/Tests/UnityEngineStub.cs`（`KeyCode` / `Input`）、`README.md`「Unity 场景里的壳」）：不联机、不要服务端 ——
`new SimMatch(SimMatch.LocalSpec(seed), seed)` 开一局（2 队 × 4 虫、一回合 1800 tick），`HotSeat.Poll(match, slot, keys)` 照
`crates/sim-dev/src/controls.rs` 的映射把按键变成帧，纯函数（基准全取自 `Turn`，没有联机那一路的合成缓冲 —— 那是给 100 ms 延迟
用的，热座每个 tick 读一次立刻 step）：走路 ±1 / 0、瞄准绝对值跟着朝向翻（Shift ×8）、力度 ±400 / ±2000、数字键选武器
（5 键对槽 5）、J / B 跳、空格开火、回车结束回合；轮不到本地席位一帧不发（`Match.AcceptsInput`）；帧的 tick = 此刻的 tick
（sim 自己不看它，`apply_inputs` 只看 kind / slot / 字段）。先红后绿：`TestCSharpHotSeatMapsKeys`（冒烟 `-hotseat 7` 按一份写死的
按键表打，Go 逐行核对 19 帧 + 状态行 + 收场 `ticks=2207 frames=19 hash=0xd7decdd381a6d138 turns=4`；期望值按 controls.rs 手算）；
`TestUnityShellCompiles` 先红在 CS0246（替身没有 `KeyCode`）再绿。过程中学到的：sim 的开局状态**刻意**是 Settling（`state.rs`），
第 0 tick 轮不到任何人、`Turn` 是占位（worm 15、aim 0），空走一步之后第 1 tick 才是第一个 Aiming 回合（`Turn.Index` = 1）——
冒烟第一版在第 0 tick 断言开局就红在这里；EndTurn 先进 Settling（至少 60 tick）才换手，所以回车之后要多走一截才看得到回合数变了。
`TestCSharp*` 十条 116.7 秒全绿，gofmt / `go vet` 干净。跳过的：哈希没有第二份实现可以对（Go 没有"喂帧给 wasm"的入口），钉的是
"同样的按键 → 同样的局"；只跑了 seed 7；变异脚本 2026-12-21 补上（`target/hv/mut-debt2.py`，两条各红一次）；**编辑器里没按过一个键**（`Input.GetKey` / `KeyCode` 的签名是照手册写的替身）。

**热座：对手的回合自动结束**（2026-12-21，`df94e98`，`unity/Assets/BoomSquad/HotSeat.cs`（`AutoPass`、`AutoPassAfter`）、
`unity/Tests/NetBridgeSmoke.cs`（`-autopass N`）、`hosts/matchd/csharp_test.go`（`TestCSharpHotSeatPassesTheOpponentsTurn`）、
`unity/Assets/BoomSquad/BoomSquadRunner.cs`（`hotSeatAutoPassTicks`）、`README.md`「Unity 场景里的壳」）：上一段的热座里对手
那一队没有人按键，轮到它要等满 1,800 tick（30 秒）。不把 bot 搬到 C#（那是第二份 bot 实现），先做便宜的：`HotSeat.AutoPass(match,
slot, seats)` —— `Poll` 返回 0 时调它，找"不是本地、又能输入"的那个席位（`Match.AcceptsInput`），找到了就数，数满 `AutoPassAfter`
（默认 60）发一帧它的 `EndTurn`（`Frames[0]`，1 帧）；找不到（结算中 / 轮到本地）或 `AutoPassAfter <= 0` 就把数的清零、返回 0，
所以每次都从对手自己回合的开头数。键盘那一路（`Poll`）一行没动。Runner：`hotSeats = spec.Teams`、`Seat.AutoPassAfter =
hotSeatAutoPassTicks`、`Update` 里 `if (n == 0) n = Seat.AutoPass(Local, 0, hotSeats)`；状态框的 `(waiting)` 按当前虫子的队分成
`(settling)` 和 `(opponent's turn, passed automatically)`（不调 `AutoPass` —— 它有副作用）。冒烟 `-autopass N`（默认 0 = 关，
所以 `TestCSharpHotSeatMapsKeys` 钉住的 `ticks=2207` 不变）：替对手发的那一帧单独一行 `auto-pass seat 1 EndTurn`；回车之后多走
240 tick（对手的第 4 回合也被替掉、第 5 回合轮回本地），收场要是 `turns=5` 且本地能输入。**中途改的一处期望**：第二次替对手
结束回合在本地回车之后 119 tick，不是 120 —— Settling 60 + 对手的第 60 个能输入的 tick（那一趟自己算第 60 个，从它开始数是
59 步）。先红（`-autopass` 未知参数，退出 2）后绿；第一次（第 286 tick）之后 60 tick 本地拿回回合（第 346 tick，原来第 2087）。
`TestCSharp*` 十一条 78.5 秒全绿（带 PG 的那条另跑 19.9 秒绿），gofmt / `go vet` 干净。跳过的：只跑了 seed 7、`AutoPassAfter`
只有 60 和 0 两个值；对手永远不做事（不打、不走），真正的对手还是要 bot；编辑器里没按过。

**bot 的手抖接到联机**（2026-12-21，`crates/bot-seat/src/main.rs`（`--noise`、`shaken N of M decisions`）、`crates/bot/src/lib.rs`
（`Report::shaken`）、`crates/bot/src/bin/bot-match.rs`（`--noise` / `--foe-noise`）、`crates/loc/src/lib.rs`、
`hosts/internal/roomutil/{botworker,botqueue}.go`、`hosts/roomd/main.go`、`hosts/battled/main.go`、`hosts/matchd/main.go`
（都是 `-bot-noise N`）、`scripts/dev-match.sh`（`BOT_NOISE=N`）、`scripts/roomd-gates.sh`（第 45 条 `bot-noise`）、
`README.md`「bot-seat」）：库里的 `BotConfig::noise`（出炮那一步的角度、力度各挪一个 ±N 的随机量，1024 步一圈；噪声是
局面的函数 —— 种子取自 `State.rng` 的副本、不推进它，所以哈希和录像不受影响）此前联机里没用过，托管 bot 都是 `noise: 0`。
现在一条链：`bot-seat --noise N`（welcome 那行 `noise=N`）← `roomd / battled -bot-noise N`（`BotOptions.Noise` →
`BotTask.Noise`，json `noise`，走队列的 bot 也带 → `--noise N`）← `matchd -bot-noise N`（拉起 roomd 时递；只管自己拉起的房间，
`-battle` 那条路用 battled 自己的 `-bot-noise`）← `dev-match.sh` 的 `BOT_NOISE=N`。默认全是 0（**默认值没有改**：给谁抖、
抖多少是产品决定）。`Report::shaken` 只在抖出去的那一炮真的和搜出来的不一样时为真，bot-seat 把它累成 `shaken N of M decisions`。
`bot-match --noise N`（被测的抖）/ `--foe-noise N`（对手抖）量出它值多少（`--seeds 64 --foe-noise N`，默认网格，每格 128 局；
同一张网格跑了两遍 —— `target/hv/noise-measure.sh` 和 `noise-measure-coarse.sh` —— 每格的数字逐个相同）：
手稳的 bot 对抖 8 的赢 91%（经典 116 : 12，岛屿 116 : 12）、对抖 16 的赢 98% / 96%（125 : 3，123 : 5）、对抖 32 的
128 : 0 / 124 : 4、对抖 64 和 128 的全胜；抖的 bot 打出的伤害只剩 46% / 32% / 21% / 12% / 8%，岛屿图上淹死的是手稳的 3–4 倍
（数字全表见 README「bot-seat」）。闸表第 45 条 `bot-noise`（44 → 45 条，24 绿 + 21 必须红）：两个 `--preludes --reply
--noise 16` 的 bot 打完一局，两席 welcome 写着 `noise=16`、`shaken N` ≥ 1，哈希 ≠ 第 41 条那一局（旗子只差一个 `-bot-noise 16`），
录像放回同一个哈希。本机：对着改动之前的 bot-seat 二进制红在两席的 "never shook a shot"，重编之后 45 条全过（第 45 条
8,057 tick、席位 1 赢、两席各抖了 14 / 17 炮、`rejects=0`、`0x5dc52e37cf1acf3a` ≠ `0x958da6f97e8b943a`、录像 OK）。
测试：`aim_noise_is_reproducible_and_only_moves_the_shot`（先红在 `no field shaken`）、`the_aim_shakes_only_when_asked_for`、
`TestBotNoiseReachesTheBotMatchdStarts`（matchd 端到端 29.7 秒）、roomutil 两条改了期望；变异 `target/hv/mut-noise.py` 三条、
`target/hv/mut-botnoise.py` 四条全红。跳过的：默认值和按等级分自动定难度没做；`-battle` 那条路没有端到端；随机地图上的手抖
没量过；`shaken N of M` 带 M 的那一段 grep 只用样例文件验过，整张表是 CI 跑的。

**每局换一张图**（2026-12-21，`dd8e6b2`，`hosts/matchd/map.go`（新）、`main.go`（`-map-seed random`、`-map-kinds`）、
`battle.go`、`map_test.go`（新）、`hosts/roomcli/main.go`（`-idle`）、`scripts/dev-match.sh`）：到现在撮合器开的每一局都是同一张
golden 图（`-map-seed` 空）或同一张固定的图。现在 `matchd -map-seed random`：每开一局现抽一个种子（`mapSeedFor`）——
最高字节是图的种类（`sim::terrain::MapKind::of`：1 = 岛屿，其他 = 经典），从 `-map-kinds`（默认 `0,1`，逗号隔开；空表、
不在 0–255 的都拒）里等概率挑；低 56 位取自 crypto/rand；`FormatUint(…, 16)` 不带前缀（roomd 的 `pickSeed` 和 battled 的
`roomutil.ParseSeed` 都这么收）。种子照旧经开局契约走：本机 roomd 子进程加 `-map-seed <hex>`，battled 那条路放进
`startRequest.MapSeed` / gRPC 的 `StartBattleRequest.MapSeed`；房间把它放进 Welcome，客户端和录像从同一个种子长出同一张图
（抽在哪儿不重要，重要的是只抽一次、开局之后不再变）。两条路各多一行日志 `map      room N seed 0x…`（空 = `golden`）。
`-map-seed` 给固定值的照旧每一局同一张；**matchd 的默认还是 golden**（闸表的行号指着 golden 开局的那几条，换默认要连它们和
端到端的期望一起改）。roomcli 加 `-idle`：不发脚本里的任何输入（"一个站着不动的玩家"）—— 随机图上 golden 脚本那一局可能在
脚本的最后一个输入之前就结束（第一次跑就碰到：tick 810 结束，`finish` 报 "only 8 of 11 script inputs were sent"），
这不是客户端的错。`scripts/dev-match.sh` 默认 `MAP=random`，`MAP=classic` 还是 golden 那张，`MAP=islands` 固定的岛屿图。
先红后绿：`map_test.go` 四条 —— 单元 `TestRandomMapSeedsCoverEveryKindAndDiffer`（64 次抽种子两种图都出现、至少 60 个不同、
种类字节 ≤ 1；`-map-kinds 1` 全是岛屿；固定值 `0x1ff` 和空值原样通过）、`TestParseMapKinds`；端到端
`TestRandomMapGivesEachRoomItsOwnMap`（gated + 真 battled + `matchd -battle … -map-seed random -map-kinds 1`，两个
`roomcli -idle`：两行 `map` 日志（房间 1、2）、都是 `^0x1[0-9a-f]{14}$`、和各自客户端 Welcome 的 `map=` 一致、两局不同）、
`TestRandomMapReachesTheRoomProcess`（`newDrainEnv` 的 roomd 子进程那条路，`-map-seed random`）：种子到 roomd 的日志里。
变异 `target/hv/mut-map.py` 七条全红：random 被忽略（`if true`，单元红在 "want hex without a prefix"）、种类被忽略
（`kind := 0`，红在 "want both 0 (classic) and 1 (islands)"）、每局同一个种子（`b&0`，红在 "distinct seeds"）、种子没交给
battle（`MapSeed: ""`，端到端红在 "welcomed with map="）、battled 那行日志没了（红在 "logged 0 map lines"）、种子没交给
roomd（红在 "welcomed with another map"）、roomd 那行日志没了（红在 "did not log room 1's map seed"）。本机：gofmt、
`go vet ./...`、单元 1.7 秒、两条端到端 37.7 秒。**本机整包 `go test ./hosts/matchd`（566 秒）红了三条**，单独重跑 43.0 秒全绿：
`TestMatchmakerPairsByRating`（roomcli carol 被拒 `BadStamp` 两次、一局没打完 —— 已知的老抖动）、`TestReplayYieldsTheRoomsFacts` 和
`TestSettleRetriesWhenApidIsDown`（都是 "room 1 never opened 127.0.0.1:3203"：roomd 已 `listen`、bot 也连上了，matchd 每 50 毫秒
`DialTimeout(200ms)` 却整整 10 秒没拨通；三条都不带 `-map-seed random`，走的是 golden 那条老路）。这台 Windows 的动态端口段
是 1024 起（`netsh int ipv4 show dynamicport tcp`），和测试拿的端口段重叠，是这类抖动的一个嫌疑；没深究，记在这儿。
跳过的：bot 在随机图上的表现没量（岛屿图上 bot 走不走得动没看）；`-map-kinds` 只有 0 / 1（sim 只有这两种图）；
`dev-match.sh` 的 `MAP=random` 没有自动化测试；没有单独断言种子到了录像头（现有的录像核对闸表间接覆盖）。

**按等级分凑人**（2026-12-21，`a4129de`，`hosts/matchd/queue.go`（`pick`）、`rating.go`（新）、`redisqueue.go`、
`main.go`、`mmr_test.go`（新））：`Matcher` 的说明里原来写着"没有 MMR"。现在排队时 `Enqueue` 先问一次这个人的等级分
（`RatingFunc`，不持锁；真的来源是 `ratingFrom(api)`：带他的会话 `GET /v1/profile`、读第一行 `mmr N`），问不到不是不能玩 ——
记一行日志、按不知道处理。**策略是 `pick`**，进程内的队（`memLine.Take`）和 Redis 里的队共用：排在最前面的那个人当锚
（等得最久），他等的时间决定他愿意和差多少分的人一局（`mmrWindow` 200 起、每秒宽 `mmrPerSecond` 100）；合得来的人按分数差
从小到大挑，装满一局为止。凑不满、锚也没等够 `-fill-after`：谁也不动；等够了就锚 + 合得来的人，其余席位给 bot。
等级分不知道的（0）和谁都合得来，那样就是先来后到 —— `-dev` 模式下和从前一模一样。窗口的两个数是旗子
`-mmr-window`（200）/ `-mmr-widen`（100），`-mmr-window -1` 整个关掉（不问 apid；`TestNegativeWindowTurnsRatingsOff`，变异第九条
`-mmr-window -1` 照样问 → 红）。Redis 的队多一个哈希
`match-queue:mmr`；凑一局改成两步：先 `ZRANGE` 看一眼整条队、在 Go 里按同一个 `pick` 挑人，再让 Lua **按账号**把这几个
恰好拿走（有一个已经被别的撮合器拿走了就一个也不拿、回空、重看，最多五次）；房间号还是只在拿成功的那一步发。
先红后绿：`mmr_test.go` 九条 —— 分数相近的先配（1000 / 2800 / 1100 → [1000 1100]，2800 的等 2750）、窗口变宽（1000 和
1500 第 2 秒凑不上、第 3 秒凑上）、三个席位两个合得来 → 第三个给 bot、差 2000 分的留着、合得来的多了按差排序
（[1000 1050 900]，1250 的等）、未知等级分照旧先来后到、问不到照样排队、`ratingFrom` 带会话问 apid、共用一条 Redis 队的
撮合器也按分数配、端到端 `TestMatchmakerPairsByRating`（三个 roomcli 排在 matchd 上，替身 apid 按会话给等级分：alice 1000 +
carol 1100 一局，bob 2800 等满 fill-after 和 bot 打；20.5 秒）。变异 `target/hv/mut-mmr.py` 八条全红（窗口不管用 → 第 2 秒
就凑上；窗口不变宽 → 第 3 秒还凑不上；不按差排序 → [1000 900 1250]；bot 填的时候谁都带上 → 差 2000 分的拿到席位；
未知等级分不当通配 → 未知的人永远等；Redis 的队不存等级分 → 共享队按先来后到；问 apid 带错会话；问不到就拒排队）。
**踩过的**：第一版 `TestFarRatingsWaitForTheWindowToWiden` 在策略存在之前就是绿的 —— `Tick` 开房在另一条 goroutine 上，
`f.count()` 数的是"还没开"而不是"没开"；改成直接问 `Take`。第一版"bot 填只带合得来的"用两个席位，`|| fillAfter > 0`
的变异照样绿（按差排序把合得来的那个先挑走了，凑巧结果一样）；改成三个席位才分得出"第三个席位给 bot 还是不合得来的人"。
端到端第一版忘了给 battled `-record-dir`（matchd 带 `-api` 时有局号的局它都要录），房间开不起来。跳过的：只看锚和别人的差，
不看被挑中的人彼此的差（三个以上真人同时排队现在少）；200 / 100 是占位值，没按真人数过；等级分只在排队时问一次；
真 apid + PG 上只有 1000 分的新账号，不同分数只在替身上验过；`-fill-after` 比窗口宽到"谁都行"还短的话，差得多的两个人
各自和 bot 打（有意的取舍，见 README）。

**C# 客户端放录像**（2026-12-21，`0369677`，`unity/Assets/BoomSquad/ReplayPlayer.cs`（新）、`SimMatch.cs` / `SimNative.cs`、
`unity/Tests/NetBridgeSmoke.cs`、`hosts/matchd/csharp_test.go`）：从 apid 拿下来的 `.wrpl` 之前 C# 这边没人能放。
`Replay.Parse(byte[])` 按 `worms/record.go` 那张表读头部（帧数、tick 数、地图种子、终局哈希、24 字节的开局契约；头部
u16 = 2 的版本把末尾那块自定义内容切出来），长度 / 帧数 / 总长（`sim_replay_file_size`）/ 帧的 tick 非降序都核对，不对就
`WireException`；`ReplayPlayer` 用和联机时一样的 `SimMatch(spec, mapSeed, content)` 开局，`Step()` 一个 tick 一个 tick 地
喂盖着它的那一段帧（同 `worms.ReplayOutcome`），`Winner` 取 `GameOver` 事件的参数（`SimMatch.EventParam`，新加的），放完
`Verified` = 终局哈希等于头部记的那个；渲染层在两步之间读 `Match`，和联机时读 `Room.Match` 一样。冒烟多一个
`-play-replay recording.wrpl`：不登录、不排队，放到尾打一行 `client   replay … ticks= frames= hash= winner= verified=`，
退出码 0 对得上 / 1 录像坏了或对不上 / 2 读不到。先红（`netsmoke: unknown flag -play-replay`，退出码 2）后绿：
`TestCSharpClientPlaysARecordedReplay`（Windows，csc；12.5 秒）—— C# 客户端在 battled 里打一局（替身 apid 给 battle id，
battled 把 `<battle>.wrpl` 录到自己的 `-record-dir`），再让同一个冒烟把这份录像放到尾：1694 ticks / 30 帧 / winner=1，
终局哈希 0x93a2804575728b95 和头部记的一样、verified=True，放完不到 0.1 秒；把头部的期望哈希翻一位再放，冒烟退出 1、
`verified=False`。变异 `target/hv/mut-csharp-replay.py` 三条全红（帧晚一个 tick 喂 → verified=False；地图种子读错偏移 →
verified=False；`Verified = true` 不核对 → 篡改过的录像仍然退出 0）。**踩过的**：`-battle` 模式下 matchd 不能带
`-record-dir`（那是 battled 自己的旗子），而 battled 只在 matchd 带 `-api`（有 battle id）时才录 —— 所以这条测试要替身
apid；`gateKeys` 给的 token 是**文件路径**，交给 `c.fakeApid` 之前要先读出来（否则 401）。**名字撞车**：`0369677` 的提交
说明里把 C# 这三条变异写成了 `target/hv/mut-replay.py`，那个名字原是 apid 录像接口那八条的脚本，被同名的 C# 脚本覆盖掉了
（`target/` 不进库）；C# 这三条现在叫 `mut-csharp-replay.py`，apid 那八条要再跑得照 README 的清单重写。跳过的：带自定义
内容（format 2）的录像没造过一份来放（battled 现在录的都是默认内容）；`Parse` 的几条拒绝（截了尾、帧数不符、tick 乱序）
没有逐条测；Unity 壳里还没有"看录像"的入口（只有冒烟）；CI 上和其它 C# 测试一样只在 Windows 列跑（有 csc，这一条不用 PG）。

**C# 客户端问战绩、拿录像**（2026-12-21，`e45b81f`，`unity/Assets/BoomSquad/GateClient.cs` / `OnlineSession.cs`、
`unity/Tests/NetBridgeSmoke.cs`、`hosts/matchd/csharp_test.go`）：roomcli 会做的三件事 C# 客户端也有了 —— `GateClient.Profile`
（`GET /v1/profile`）、`Matches`（`GET /v1/matches?limit=N`，九栏按位置解析、玩家一栏按逗号拆）、`FetchReplay`
（`GET /v1/replay?battle=ID`，字节原样，404 带 apid 的原话），都带 `Authorization: Session <hex>`；`GateClient.ForApi` 给只问
apid 的客户端；`OnlineSession.Who` 留着登录成了谁（之前登录结果只是 `Begin` 的局部变量）。冒烟多一个 `-api http://…`：
打完之后问一遍，每个答案一行 `client   …`。**顺序是先 matches（问到不再是 running，最多 10 秒）、再 profile、再录像** ——
第一版先问战绩，七条 C# 测试合在一起跑就红在 `profile mmr=1000 games=0`、而紧接着的 matches 已经 settled：战绩数的是结算过
的局，先问会赶在结算入库之前。先红（`netsmoke: unknown flag -api`，退出码 2）后绿：`TestCSharpClientListsMatchesAndFetchesAReplay`
（apid 的替身：只认带会话的 GET，核对四行输出和四条路径的顺序；11.0 秒）和 `TestCSharpClientFetchesTheReplayApidHas`
（真 apid + PG + 录像目录：录像的字节数和 battled 落盘的一样、和 bot 打的一局局数记 1 而等级分不动；12.7 秒），各连跑 3 遍绿。
变异 `target/hv/mut-csharp-api.py` 两条全红（战绩行 status / result 对调 → "did not print"；会话头不带 `Session ` → 替身 401 →
"refused"）。**CI 上的分布**：Windows 列（有 csc、没有 PG）跑替身那一条；真 apid 那一条在 CI 上跳过、只在本机跑（闸表作业是
Ubuntu、没有 csc）。跳过的：真 apid 的 401 / 403（会话过期）和"拿别人的局"的 404 只靠替身和变异盖着；场景里显示战绩 / 录像的
UI 没画（`GateClient` 有了，壳还没有个人页）；没有 csc 的机器上两条都跳过。

**matchd 退了不碰 battled 的局**（2026-12-21，`hosts/matchd/battle_shutdown_test.go`）：`-battle` 开出去的局不归 matchd 的
收场管 —— 这件事原来只有 `shutdown.go` 顶上的一段注释。现在有一条端到端：gated + apid（PG）+ 真 battled + `matchd -battle`，
一个 roomcli 真去打这一局（另一席是 bot），两个人一坐下就 `POST /v1/shutdown`：matchd 回 `rooms:0`、立刻以 0 退出；battled 的
`/v1/rooms` 里那一局还在，roomcli 打完全绿退出，battled 收场、`settle …: settled` 报给 apid、`.wrpl` 落盘。本机 12.5 秒。
变异 `target/hv/mut-battle-shutdown.py` 两条全红（收场先等 30 秒 → matchd 走的时候局已经打完了，`rooms` 空了；答复把局说成自己的）。
写的时候弄清的两件事：没带 `-api` 的 matchd 不会让 battled 录像、也不结算（`record=` 空），所以要带 PG 和 apid；
排了队却不连上的人，他的席位按 `-abandon-after`（默认 15 秒）交给 bot —— `-fill-after` 管的是撮合时空着的席位，
不是"排到了却不来"的那个席位（写这条测试的时候 `-abandon-after` 还只管开局之后的断开，那个席位要等满两分钟；同日稍后
`waitReady` 也交了，见下面「排到了席位却不来的人」）。跳过的：第二个 Ctrl-C（Windows 发不了信号）；"matchd 去叫停
battled 的局"这种写法现在没有入口，变异不了。

**排到了席位却不来的人**（2026-12-21，`06a3e9c`，`core/host.go` 的 `waitReady`）：`-abandon-after` 原来只管
开局**之后**的断开；排到了席位却一直没连进来的人（排完队客户端就崩了）要让另外坐下的人陪他等满 `ReadyTimeout`
（两分钟），然后这一局作废（写「matchd 退了不碰 battled 的局」那条测试时撞上的）。现在 `waitReady` 等满一个
`AbandonAfter` 就把还没准备好的席位交出去：同一个 `OnAbandoned` 回调，多一个 `started`（false = 还没开局），
roomd / battled 按它选 `Spawn(seat, started)` —— **开局前的 bot 不带 `--resume`**：它坐下、说 `Ready`，局照常开
（第一版漏了这一步：bot 带 `--resume` 坐下后等一份不存在的快照、永远不说 `Ready`，局照旧开不了）。"准备好了"改成
`seatReady`（说过 `Ready` **而且**人还在），开局前说了 `Ready` 又掉线的人不算数、也会被交出去。只交一次；没有 bot 票
的房间交不出去，照旧等 `ReadyTimeout`；`-abandon-after 0` 的房间不变。测试：`hosts/matchd/noshow_test.go`
（`TestAQueuedPlayerWhoNeverComesIsReplacedByABot`，先红后绿，12.2 秒）、`hosts/matchd/abandon_test.go`
（`TestAPlayerWhoLeavesMidMatchIsHandedToABot`，开局后断开 → `--resume` 接手，13.4 秒；这条是给原来就有的行为补的
端到端，之前没有）。变异 `target/hv/mut-noshow.py` 六条全红。整包本机 worms 7.8 / battled 55.3 / matchd 377.5 /
botworker 22.2 秒绿（matchd 比上一次的 222 秒慢，两条新测试只占 27 秒，其余没查明）。
跳过的：`-abandon-after 0` 时"没人来就一直等到 `ReadyTimeout`"没有单独测试（要等两分钟）；~~连进来、拿了 `Welcome`
却迟迟不说 `Ready` 的客户端到点也会被当成"没准备好"交出去（bot 会撞 `SeatTaken`），这条没测~~（同日稍后 `a07ca5e`：
`waitReady` 交出席位之前先把那条还挂着的连接收掉 —— 只 `kill()`，席位由它自己的 `evGone` 清掉，显式清席位的那一版
变异活了、删了；`hosts/matchd/stuck_test.go` 的 `TestASeatThatConnectsButNeverSaysReadyIsHandedToABot`，12.4 秒，roomcli
`-never-ready` 当那个卡住的客户端；先红 35 秒、日志里 `Reject SeatTaken to seat -1`；变异 `target/hv/mut-stuck.py`
两条红：不收连接、把准备好的席位也交出去。没挡的：那条连接晚到的一帧 `Ready` 会把席位的 ready 置上，bot 还没说
`Ready` 局就开了）；~~battled 那边的
开局前交接没有端到端~~（同日稍后 `c079c5e`：`hosts/battled/noshow_test.go` 的 `TestASeatThatNeverShowsIsHandedToABotThatSaysReady`，
5.1 秒；变异 `target/hv/mut-bd-noshow.py` 一条红）。

**matchd 向 gated / apid 的请求带超时**（2026-12-21，`TestAGateThatNeverAnswersDoesNotHangTheMatcher`）：要票、问会话、
记开局三类请求原来走 `http.DefaultClient`（没有超时）。先红（15 秒，三类请求各"still waiting on a gate that never answers"）
后绿（0.3 秒）：都改走 `gateDo`（`&http.Client{Timeout: gateTimeout}`，5 秒，测试调到 100 毫秒）。gated 收下请求不答的时候
原来会留下一个永远不回来的开房 goroutine；现在到点回错、排队的人拿 503。变异 `target/hv/mut-gate-timeout.py` 一条红
（换回 `http.DefaultClient`，15 秒红在同一条原因）。整包本机 221.7 秒绿。跳过的：超时之后 gated 其实签出了票（两边状态对不上）没试过；
真进程里 gated 卡死时排队的人拿到 503 这一段只有单元层面的证据，没有五个真进程的测试。

**按负载挑看机器忙不忙**（2026-12-21，`hosts/battled/load.go` + `hosts/matchd/load_test.go`）：battled 每秒量一次自己进程的
CPU 时间（`processcpu_unix.go` 的 `getrusage` / `processcpu_windows.go` 的 `GetProcessTimes` —— `runtime/metrics` 的
`/cpu/classes/*` 在 Windows 上一直是 0，别用它），换算成"所有核加起来几分之几在忙"（千分比），往新的数走一半；
`GET /v1/rooms` 多报一个 `load`。matchd 的 `pickBattles` 先按 `load` 的十分位排，十分位一样才按开着的局数（`loadKeys`）；
没报的（gRPC 的 `ListRooms` 当时还没有这个字段；同日稍后有了，见下面「gRPC 的 `ListRooms` 带 `load`」）当成报了的里面最忙的十分位。先红（两条：忙的排到了前面、
没报的占到了便宜）后绿。单元：battled 三条（假时钟算平滑 / 封顶；真烧满每个核 1.5 秒 ≥ 250‰；`/v1/rooms` 带 `load`）、
matchd 四条（假的 battle）。变异 `target/hv/mut-battle-load.py` 七条全红。整包本机 battled 40.7 / matchd 219.7 秒绿。跳过的：真有两个 battled 一个真忙的时候开到另一个上
（只有假的 battle）；~~机器上别的进程吃满 CPU 时 battled 看起来是闲的（只看自己进程）~~（同日稍后改成看整机，见下一段）；~~gRPC 带 `load`（等 protoc）~~（同日稍后有了，见下面「gRPC 的 `ListRooms` 带 `load`」）。

**battled 的 `load` 改看整机**（2026-12-21 稍后，`syscpu_windows.go` / `syscpu_linux.go` / `syscpu_other.go` / `procstat.go`）：
房间和本机拉起的 bot 跑在 roomd 进程里，battled 自己很闲 —— 只看自己进程会把一台忙着的机器报成 0‰。现在整机有数的时候以整机为准：
Windows 走 `GetSystemTimes`（x/sys 没有这个，`LazyDLL` 直接调；kernel 里含着 idle，忙 = (kernel − idle) + user），Linux 读
`/proc/stat` 第一行（`parseProcStat`，放在不带 build tag 的 `procstat.go` 里好在 Windows 上测；guest 两列已经算在 user / nice 里）；
别的平台（macOS）或者那一下读不到、总数没走过的，退回自己进程的数。先红（编译不过：`newCPULoad` 多一个参数、`systemCPU` 没有）
后绿；中途测试自己错过两次（假时钟没往前走；进程那一秒没花 CPU 却期望按满载算），都是测试的错，实现没改。单元：
`TestCPULoadPrefersTheWholeMachine`（假的整机）、`TestSystemCPUSeesABusyMachine`（真的读一次，烧满每个核 1.5 秒 ≥ 25%）、
`TestParseProcStat`。变异 `target/hv/mut-syscpu.py` 三条全红（不看整机、不记整机的起点、总数没走过也去除；第二条先写成编译不过的
样子，改成 `ok && false` 才算数）。`GOOS=linux` / `darwin` 的 `go vet ./hosts/battled/` 过了。跳过的：Linux 上真的读 `/proc/stat` 只有 CI 会跑
（本机是 Windows）；macOS 没有整机的数；~~gRPC 带 `load`（等 protoc）~~（同日稍后有了，见下面）；两个真 battled 的端到端。

**gRPC 的 `ListRooms` 带 `load`**（2026-12-21 稍后，`proto/battle/v1/battle.proto` + `scripts/gen-proto.sh` 重新生成 + `hosts/battled/grpc.go` +
`hosts/matchd/battle.go` 的 `roomsOn`）：按负载挑的最后一块。`ListRoomsResponse` 多一个 `optional int32 load`（千分比，和 HTTP
`GET /v1/rooms` 的 `load` 是同一个数；没带 = 没报），battled 的 gRPC 那一面照样报整机的 CPU，matchd 的 `roomsOn` 在 gRPC 那条路上
读它（`*int32`，nil 回 -1 → 按没报算）。protoc 其实一直在 `target/hv/protoc-*/bin`、两个插件在 `target/hv/bin`（`gen-proto.sh`
的注释里写着），重新生成的 diff 只有这个字段和注释。先红后绿两处：battled `TestTheControlPlaneSpeaksGRPC` 多一句（gRPC 的
`ListRooms` 要带 0..1000 的 `load`，红在"does not say how busy"），matchd 多两条（`fakeBattleGRPC`：本机端口上真的 gRPC 服务端，
只会答 `ListRooms`；`TestPickBattlesReadsTheLoadOverGRPC` 两个 battle 局数一样多、闲的排前面，红在 order [0 1]；
`TestPickBattlesTreatsAGRPCBattleWithoutALoadAsUnreported` 没带字段的当最忙的算）。变异 `target/hv/mut-grpc-load.py` 两条全红
（battled 不带字段；matchd 读了也不用 —— 第一条先写成 `load` 没用到的编译不过的样子，加 `_ = load` 才算数）。`go vet ./...` 0，
battled 整包 43.6 秒绿，matchd 的四条 battle 分流端到端绿（含 `TestMatchdOpensRoomsOnBattledOverGRPC`）。跳过的：两个真 battled 走
gRPC 按负载分流还是只有假的（真的 battled 只有局数一样的单表）；proto 是 `optional`，老的两边混跑（新 matchd 对老 battled）没测。

**按负载挑的两条端到端改掉写死的期望**（2026-12-21，`89f5549`，只动测试：`hosts/matchd/battle_test.go`、`load_test.go`）：
CI 第 104 / 106 次红在 `TestMatchdSpreadsRoomsAcrossBattlesAndSkipsADeadOne`：它写死"第一局在 B、第二局在 A"，可是"按负载挑"
从「battled 的 `load` 改看整机」起先看整机 CPU 的十分位 —— 两个真 battled 各自采样，CI 机器上一个 11%、一个 8%，第一局就
合法地开在了 A 上（matchd 自己打的表和选择都对，是测试的期望依赖了机器的负载）。`TestMatchdOpensTheRoomOnTheBattleWithFewestRooms`
有同样的毛病。改法：两条端到端只断言机器说了算之外的东西 —— 死的两个 `=?`、零次 `did not answer`、每一局开在活着的两个里的
一个上且那一个的日志里有这一局、两条传输（HTTP / gRPC）答的局数对得上；改名为 `TestMatchdSkipsTheDeadBattlesInTheTable` /
`TestMatchdAsksEachBattleWhatItHasOpen`。轮转（`TestPickBattlesRotatesAmongEquallyIdleBattles`：两个假 battle 一样忙，
`[0 1]`、`[1 0]`、`[0 1]`）和"没答应 ListRooms 的排最后"（`TestPickBattlesPutsABattleThatDoesNotAnswerLast`：HTTP 和 gRPC
连不上的都走一遍，`[1 0 2]`）挪到假 battle 的单元测试里定死地验。变异 `target/hv/mut-load.py` 按现在的代码重写锚点，四条全红：
不问负载（端到端红在没有 `battle   table:` 一行）、最忙的排前面（`want [1 0]`）、死的排前面（`want [1 0 2]`）、不轮着开
（pick #1 给了 `[0 1]`）。CI 第 107 次全绿。跳过的：两个真 battled 按整机 CPU 分流的端到端还是没有（真的 battled 采样不可控，
只验了它答的局数和"开着的那一个"）。

**排队带协议版本**（2026-12-21，`TestAQueueThatSpeaksAnotherSimVersionIsRefusedAtOnce` + 闸表第 44 条 `match-bad-version`）：
OVERVIEW §16.1 说"匹配按 sim_version 分桶"。这个宿主只有一个版本，所以做法是拒：`POST /v1/queue?sim=V`，V 不是
`worms.SimVersion` 就当场回 `426 version skew: client 4, host 3`（日志 `queue    refused: client says sim_version=4, this host is 3`），
客户端该去更新；以前要排到房间门口才被 `Reject(VersionSkew)`，白等一趟。不带 `?sim=` 的老客户端照旧放行（房间握手还会查一遍）。
roomcli 排队总带 `?sim=`（`-bad-version` 把它也说错 → 闸表第 44 条：426、退 2、没有排到座位、matchd 日志点名）；
C# 的 `GateClient.Queue` 也带（Roslyn `csc` 编过 Wire / GateClient / SimNative 三个文件，没在 Unity 里跑）；Rust `roomnet::queue`
也带（`queue_says_which_sim_version_it_speaks`：假的撮合器记请求行，先红 `POST /v1/queue HTTP/1.0` 后绿；roomnet 整包 10 条绿、fmt、
clippy 都是 0；仓库里没有东西调用它，所以闸表不用重跑）。先红（修之前把说错
版本的客户端排进了队，测试卡到 120 秒超时）后绿（0.01 秒）；变异 `target/hv/mut-queue-sim.py` 一条红（拿错的版本比 → 对的也被拒）。
闸表从 43 条变成 44 条（23 绿 + 21 必须红），`ci.yml` 的作业名和脚本最后一行跟着改；本机整张表跑过一遍：44 条全过（`target/hv/gates44.log`），
`go vet ./hosts/...` 0，`go test ./hosts/matchd/` 392 秒绿（端到端测试走的 roomcli 现在都带 `?sim=3`，没有一条被误拒）。跳过的：分桶（一个宿主同时开几个版本）没做；
`?sim=` 在账号模式下的端到端只有单元测试（roomcli 走的是 `-dev`）。

**战绩接口 `GET /v1/matches`**（2026-12-21，`hosts/apid/main.go` 的 `matches` + `svc/econ/battle.go` 的 `Matches` + `007_battle_record_player.sql`）：
§8 里"aborted 的局怎么告诉玩家（没有通知系统）"的答案 —— 不推，让玩家拉：带会话回他最近的局，新到旧，一行一局
`battle <id> <status> <result> <seat> <players> <started> <ended> <end_tick>`，中止的和还在打的都在。按玩家找走 GIN 索引
（`player_ids @> ARRAY[pid]`）。`economy` 接口多一个方法，假的经济库跟着多。先红（编译不过）后绿；测试自己错过两处
（平局也有 tick、`first` 那局 a 是 0 号席位不是 1 号）。单元：apid 两条（假的）、econ 一条（PG）、端到端
`TestSettlementReachesTheDatabase` 末尾多一段（打完一局再登录一次拿新会话问战绩，第一行就是那一局）。变异 `target/hv/mut-matches.py`
六条全红（第一条的原因正则先写错：找的是第二段断言里的字，实际红在第一段）。跳过的：C# 的 `GateClient` 没加（还没有个人页）；
roomcli 没加 `-matches`；索引好不好用在几千局之前看不出差别。

**录像接口 `GET /v1/replay?battle=ID`**（2026-12-21，`hosts/apid/replay.go` + `svc/econ/battle.go` 的 `BattlePlayers` / `ErrNoSuchBattle`）：
战绩的下一半 —— 玩家看见那一局之后能把它拿回来看（`sim-dev --replay`、`roomcli -replay` 放得出来）。带会话；先问库"这一局里
坐了谁"（`BattlePlayers`），这个人不在任何一个席位上、或者库里根本没有这一局，回**同一句** `404 no such battle`（不给探测的人
区分"没有"和"不是你的"）；没配 `-record-dir` 的主机回 `404 replays are not kept on this host`；配了但文件不在回 `404 no replay for
this battle`。`battle` 会直接拼成文件名（`<battle>.wrpl`），所以先过 `^[A-Za-z0-9_-]{1,64}$`，路径分隔符和点都进不来（400）。
200 时是 `application/octet-stream` + `Content-Disposition: attachment; filename="<battle>.wrpl"`，字节和落盘的那份一样。录像目录是
matchd / battled 写的，apid 只读。先红（编译不过：没有 `BattlePlayers` / `ErrNoSuchBattle` / `records`；接上字段后是 404 page not found）
后绿；测试自己错过两处（`fakeEcon.players` 早被 `StartBattle` 用了，改叫 `seats`；`http.Error` 的正文带换行，比对要去掉）。
单元：apid 一条（假的；五种 400、不认识的局、陌生人的局、没文件、不留录像）、econ 一条（PG；席位顺序、没开过的局、ctx 到点
不是 ErrNoSuchBattle）；端到端 `TestSettlementReachesTheDatabase` 末尾多一段（打完一局、同一个会话要录像，字节和 matchd 落盘的
那份相同）。变异 `target/hv/mut-replay.py` 八条全红（陌生人照给、不查 id、没目录也读、不认识的局不回 404、文件名不对、少了
Content-Disposition、econ 把"没开过"回成别的错、席位全写成 0；最后一条先写成编译不过的 `= 0`，改成 `0 * uint64(id)` 才算数）。
跳过的：C# 没加取录像的调用。~~录像文件的清理（目录只长不短，和 matchd 的归档是同一个问题）~~（同日稍后做了
`-record-keep`，见下面「录像目录的留量」）。~~roomcli 没加取录像的命令~~
（同日稍后补上，`ef5b310`：`roomcli -signin NAME -fetch-replay BATTLE [-api http://127.0.0.1:7960] [-o FILE]` —— 不打局、不装 wasm，
登录拿会话、`GET /v1/replay?battle=…`、字节原样写进 FILE（默认 `BATTLE.wrpl`）；apid 不给就把它的话打出来、退 2。先红（flag 没定义，
Usage 退 2）后绿：`TestSettlementReachesTheDatabase` 末尾多了这一段（16.9 秒；拿到的和 matchd 落盘的逐字节相同；`no-such-battle`
退 2 且带 apid 的原话）；变异 `target/hv/mut-roomcli-replay.py` 四条全红。`-o` 不给时默认文件名没有测）。~~battled 那条链路上
没加同样的末尾一段~~（同日稍后补上：`TestBattledSettlementReachesTheDatabase` 末尾也用新会话要录像、和 battled 落盘的逐字节相同 ——
第一次跑是红的：那条链路里的 apid 原来没带 `-record-dir`，回的是 `404 replays are not kept on this host`；带上就绿（14.7 秒）。
顺手把"再登录一次拿新会话"抽成 `c.signIn(t)`，两条链路共用）。

**录像目录的留量 `-record-keep`**（2026-12-21，`hosts/internal/roomutil/sweep.go` 的 `SweepReplays` / `KeepReplays`，
matchd / battled 各多一个 `-record-keep`）：录像目录原来只长不短。`-record-keep 72h`（`-record-dir` 给了才生效；默认 0 =
不留量，原样）：进程起来先扫一遍，之后每 `keep` 一次，删掉目录**顶层**上修改时间比 `keep` 老的 `*.wrpl`；别的文件
（matchd 的 `.write-check-*`、临时文件）、子目录里的、叫 `x.wrpl` 的目录都不碰；正在写的那一份修改时间是现在，不会被
当成老的 —— 所以 matchd 和 battled 共用一个目录、各带各的开关也不会互相删掉正在写的。删掉了才写一行
`record  sweep <dir>: removed N recording(s) older than <keep>`。这是运维要不要留量的决定，所以默认关；apid 的对账
（`-reconcile -record-dir`）要从一个卡住的 running 局的录像里重新结算，`keep` 要是比对账找的年龄（`-reconcile-age`，
默认 1 小时）还短，那种局的录像就先被删了、只能标 aborted —— 留量别给得比对账周期短。
先红（两个函数没定义；两个宿主 `flag provided but not defined`）后绿：roomutil `TestSweepReplaysDeletesOnlyOldRecordings`
（删了谁 / 没删谁、第二遍 0、keep 0 不删、目录不在要报错）和 `TestKeepReplaysSweepsUntilCanceled`（起来先扫一遍、
之后每 20 ms 一遍、cancel 就返回、删掉了才说）；matchd `TestMatchdSweepsOldRecordingsOnStart`（31.6 秒；不给开关的那一半
也在里面）、battled `TestBattledSweepsOldRecordingsOnStart`（5.1 秒）。变异 `target/hv/mut-sweep.py` 八条全红。
跳过的：多进程同时扫同一个目录没测（各删各的，`os.Remove` 失败就不计数）；`keep` 很短（秒级）的时候一局还没写完
会不会被删没测 —— 一局最长 42 秒，`keep` 给到分钟以上就不会；默认值要不要开是用户的决定。
**几个局同时开、同时收**（2026-12-21，`hosts/matchd/settle_test.go` 的 `TestMatchdRunsSeveralRoomsAtOnce`）：之前走完整链路的
测试都是一局一局的，正式运行时一台 matchd 上同时开着好几局。8 个人几乎同时排队（8 个 roomcli 并发；`playAs` 是 `play` 的
能在 goroutine 里跑的版本，不碰 `t`、不写 `c`），凑成 4 局两个人一局（排队的人到得齐，1 秒补位没轮到；补位混着的情形算不上
错，断言两种都接受）。核对：替身收到的 start 和 settle 一样多（4）、局号互不相同、每个人恰好在一局里、坐的就是他 roomcli 里
那个席位、每一局报上来的赢家 / tick / 哈希和那一局里两个客户端看到的是同一组、几个房间的输出同时转发进 matchd 的日志时
收场那一行还是完整的、4 个房间最后都 `exit 0`。第一次跑 48 秒才明白：两个真人都按 golden 脚本打的那一局不会自己结束，跑满
20,000 tick（480 Hz 下 42 秒）才以 winner −1 收场 —— 所以多了一个 `newChainTicks(t, db, ticks, …)`（`newChain` 就是它取 20,000），
这条测试把上限调到 1,200（2.5 秒），之后 8.9 秒绿（链路起来 5.6 秒，4 局打完再 3.2 秒）；整包本机 227 秒绿。变异 `target/hv/mut-rooms.py`
三条全红：端口不发号（几个房间挤同一个端口 → roomcli 失败）、局号不带房间号（同一秒开的局同名 → "two rooms were started as
battle"；第三条先写成编译不过的样子，改成 `i*0` 才算数）、开房只给第一个人席位（第二个人拿到一张空票）。
同日稍后补上正式形状的那一条（`TestMatchdRunsSeveralRoomsAtOnceOnBattled`，`6fb263f` 之后的一个提交）：gated（账号模式、
内存库）+ 替身 apid + 一个真的 battled + `matchd -battle http://…`，核对的是同一套（`playAll` / `checkRooms` 两条测试共用；
收场那一行在 battled 的日志里），再加两条：battled 的日志里"room N opened by matchd"正好 `rooms` 条、都结算之后它的
`GET /v1/rooms` 空了。本机 10.7 秒绿。变异 `target/hv/mut-rooms-battled.py` 三条全红：开局请求都报 1 号房（battled 回 409）、
不带服务凭据（401）、battled 只结算 1 号房（"apid received 1 settles by now, want 4" —— 原因正则先写成了 `checkRooms` 里
后面那句话，实际红在 `awaitSettle`）。跳过的：gRPC 那条路（`-battle grpc://`）下几局同时开没有测（只有一局的
`TestMatchdOpensRoomsOnBattledOverGRPC`）；`-race` 没跑。

**matchd 的 `GET /v1/status`**（2026-12-21，`hosts/matchd/shutdown.go` 的 `status` + `queue.go` 的 `waiters`）：编排器和手能看见
这个 matchd 在干什么 —— `{"rooms":N,"waiting":N,"draining":bool,"sim_version":V,"uptime_s":N}`：开着的 roomd 子进程数、在这个
进程里等撮合结果的人数（排着队的 + 刚被拿去开房还没拿到座位的；共用一条队时别处排的人不算）、是不是在收场、说的协议版本
（客户端排队带的 `?sim=` 要和它一样 —— 编排器拿它决定把哪一版的客户端引过来）、起了多久。凭据和 `/v1/shutdown` 同一条
（`Authorization: Service <hex>`；没带 401；`-dev` 且没给 `-service-token` 时谁都能问）。顺手把 `request` 里的验凭据和写 JSON
抽成 `authorized` / `writeJSON` 两个方法。先红（404）后绿：`TestMatchdStatusTellsWhatItIsDoing`（本机 11.0 秒）—— 没凭据 401；
刚起来 rooms 0 / waiting 0 / draining false、`sim_version` 等于 `worms.SimVersion`、`uptime_s` 在 0..60；一个人排队之后 1 秒内
`waiting` 变 1（他在队里的时候看得见他）、补位开房之后 rooms 1 / waiting 0；`POST /v1/shutdown` 之后 draining true。
这条测试第一次绿在正文、红在清理（"unlinkat …roomd.exe: Access is denied"）：只有 bot 在打的那一局要跑满 20,000 tick
（42 秒）才结束，测试先返回、TempDir 先删、roomd.exe 还在跑。改法：这条用 `-shutdown-grace 2s`，收场之后等 matchd 退出
（宽限到点它杀掉那一局、roomd 子进程跟着走），再核对日志里"1 room(s) aborted"。变异 `target/hv/mut-status.py` 四条全红
（不验凭据 → 没凭据拿到 200；`waiters` 永远回 0 → "a person in the queue never showed up in the status"；draining 永远 false；
`sim_version` 报 0 —— 这一条先写成 `0` 编译不过（`worms` 没人用了），改成 `worms.SimVersion - worms.SimVersion` 才算数）。
`go vet ./hosts/matchd/` 0；收场那几条（`Drains` 13.5 秒、`Aborts` 9.8 秒、`Status` 11.0 秒；SIGTERM 那条 Windows 跳过）绿。
跳过的：`-battle` 模式下 `rooms` 是不是该报 battled 那边的局数（现在报的是本进程的 roomd 子进程数，`-battle` 时恒为 0 ——
`/v1/rooms` 才是开出去的局）；共用一条队（`-queue`）时 `waiting` 不含别处的人这件事只有注释、没有测试；编排器真的用它
决定引流的那一步没有（还没有编排器）。

**gated / apid 的 `GET /v1/health`**（2026-12-21，`hosts/gated/health.go` + `hosts/apid/health.go` + `svc/econ/econ.go` 的 `Ping`）：
探活 / 探就绪 —— 之前整条链上没有一个不要凭据的"活着吗"。两个服务各多一条 `GET /v1/health`，不查凭据，回
`{"ok":bool,"db":"ok"|"none"|"down: …","uptime_s":N}`：库不答就在 `healthTimeout`（2 秒）之内回 503（探活的那一边等不起，
库卡住时要听到一个"不好"，不是一直没声音）；gated `-dev` 没有库，答 `db: none`。`Store` / `economy` 两个接口各多一个
`Ping(ctx) error`（PG 那边是 `pool.Ping`，内存的永远 nil），假的经济库多一个 `pingDelay` 把它拖满。先红（编译不过）后绿：
gated `TestHealthSaysWhetherTheStoreAnswers`（`stores(t)` 的每一份 —— 内存 + 设了 `PG_TEST_URL` 时的 PG —— 都要 200；
没有库 200 `none`；连不上的 503 带原因；永远不答的 150 毫秒内 503；POST 405；本机 0.2 秒）、apid
`TestHealthSaysWhetherTheEconomyAnswers`（同一套，0.15 秒）、econ `TestPingAsksTheDatabase`（真库 nil；`ctx` 已经到点回错）。
顺手把 matchd 链路里"等 gated / apid 起来"的两处（`settle_test.go` 的 `newChain`、`shutdown_test.go` 的 `newDrainEnv`）从
`/v1/whoami` 401 / `/v1/wallet` 401 / `/v1/ticket` 405 换成 `/v1/health` 200 —— 三个真进程的接线由此有人看着
（`TestSettlementReachesTheDatabase` 16.6 秒、`TestMatchdAbortsRoomsThatOutliveTheShutdownGrace` 10.1 秒绿）。
变异 `target/hv/mut-health.py` 五条全红（两边各一条"库挂了也说好"；两边各一条"一直等"—— 红在 10 秒后答了 200，
原因正则先写成"must give up"，放宽成两者之一；gated `-dev` 说自己有库）。`go vet` 三个包 0；gated 1.5 / apid 3.4 / econ 6.9 秒绿。
跳过的：~~battled / matchd / botworker 还没有 `/v1/health`~~（matchd / battled 同日稍后有了，见下一段；botworker 没有 HTTP 口，
不做）；真的把库停掉再看 503 只有假的（PG 停了再起要几秒，CI 里也不方便）；
`svc/econ/*.go` 是 CRLF，gofmt 一直报它们，这一刀没动（不想弄出整文件的 diff）。

**matchd / battled 的 `GET /v1/health`**（2026-12-21，`hosts/matchd/shutdown.go` 的 `health` + `hosts/battled/main.go` 的 `health`）：
探活那一块的收尾 —— 四个有 HTTP 口的宿主（gated / apid / matchd / battled）现在都有不要凭据的 `/v1/health`，形状一样：
`{"ok":true,"uptime_s":N,"draining":bool}`（这两个没有库，所以没有 `db`）。细节还是要凭据的那两条（matchd `/v1/status`、
battled `/v1/rooms`）。**收场开始之后照样 200** —— 进程还活着、开着的局还在打、断线的人还能回来；`draining` 给编排器看
（别再往这儿送人 / 开局），不当成"不健康"，免得看护把一个正在等局打完的进程重启掉。先红（404 page not found）后绿：
battled `TestHealthAnswersWithoutACredential`（不要凭据 200、POST 405、`POST /v1/shutdown` 之后 `draining:true`、进程以 0 退出；
`newTestBattle` 的"起来了"从带凭据的 `/v1/rooms` 换成它）、matchd `TestMatchdHealthAnswersWithoutACredential`
（同一套；第一次绿在正文、红在"收场中那一问" —— 没有局的时候 matchd 一收场就退，来不及问第二遍，所以先排一个人开一局、
宽限 5 秒；本机 13.8 秒）。变异 `target/hv/mut-host-health.py` 六条全红（两边各：收场中说没在收场、不说 ok、POST 也答）。
battled 那条犯了同一个毛病却在本机看不出来（2.0 秒绿 = 探活赛跑赢了）：CI 第 96 次运行红在 connection refused（§3）。
改成先开一局、宽限 5 秒（`ef5b310`），本机 7.6 秒绿，六条变异仍全红。
botworker 没有 HTTP 口（它是个干活的进程，看护看进程就行），没加。

**测试拿空端口的拿法**（2026-12-21，`hosts/internal/testutil/freeport.go`）：CI 第 91 次运行红在 battled 的 game 和 control
拿到同一个号（45177）。原来三份一样的 `freePort` / `freeAddr`（matchd、battled、botworker）都是"听一下 :0、关掉、还回去"，
连着要两个的时候 Linux 内核会把刚关掉的那个号再发一次。第一版修法（`2e01c94`，一次先绑一批都开着、给一个才关一个）
在第 94 次运行里还是红了：`TestFreePortHandsOutDistinctPorts` 第 77 次又拿到给过的号（35091），botworker 起的 battled
`bind: address already in use` —— 一批只剩一个时再绑的那个，就是刚给出去的号。现在的拿法：**给出去过的号记在一个集合里，
内核再发回来就不要、换下一个**（`freePort(offer)`，`offer` 是"听一下 :0 再关掉"），三份都只调它。
`TestFreePortHandsOutDistinctPorts`（连要 200 个不重号）绿；`TestFreePortRefusesARepeatedOffer` 用假的"内核"把"连着发
给过的号"变成每次都能复现的事（给 p、p、q 要拿到 q）；变异 `target/hv/mut-freeport.py` 两条（照收重号、不记给过的号）
本机都红 —— 第 94 次运行之前那个"换回老拿法"的变异在本机 Windows 上是绿的（这里的内核不连着发同一个号），所以才漏了。
`go vet` 四个包 0（§6 第 34 条）。
给出去之后到进程真的去听之前还有一段空档，别的进程理论上能抢 —— 这一点谁都挡不住，只管住我们自己不和自己撞。
跳过的：WSL 里没有 Go，没法在 Linux 内核上本机复现；第 92 次运行（`611e26f`，改之前）要是再红在同一个地方就是这个毛病。
第 119 次运行就是这段空档咬的（room 4 `bind: address already in use`），解法见下一段。

**房间的端口让内核挑**（2026-12-21，`2045d9d`；`hosts/roomd/main.go` 的 `-addr-file`、`hosts/matchd/main.go` 的
`awaitAddr`）：上一段那个空档对**子进程**去听的端口是能消掉的 —— 让子进程自己听 `:0`，把内核挑的号报给父进程。
roomd 多一个 `-addr-file <文件>`：`wire.Listen` 之后把 `ln.Addr()` 写进去，先写 `<文件>.tmp` 再 `os.Rename` 过来（读的一方
不会读到半个地址；文件一出现就是在听的）。matchd `-room-ports` 默认 `0`：每开一局 `-listen 127.0.0.1:0 -addr-file
<工作目录>/room-N/addr`，`awaitAddr` 每 20 ms 读一次文件（10 秒；roomd 先退了也等到期限），再照旧拨到通为止，
才把地址放进 `Assignment.Addr`、打 `match    room N on …`。基数非零（`-room-ports 7840` 这种）还是老的"往上加一"。
**中途抓到的**：第一版 `port := nextPort.Add(1) - 1` 把基数 0 也当数用 —— 第 2 个房间听 `:1`、第 3 个 `:2`，Windows 上普通
用户也听得上，所以本机全绿、没有一处报错；是 `TestMatchdRoomsListenOnKernelPorts` 改成按"端口不小于 1024"核对之后红的
（Linux 上这两局会 `never opened`，但那是另一种红法）。现在 `portBase` 是 0 就每个房间都听 `:0`。测试：
`TestRoomdWritesTheAddressItListensOn`（自己 `go build` roomd、`-listen 127.0.0.1:0 -addr-file`，核对文件里的地址 =
日志 `listen` 那行、端口不是 0、拨得通；先红在 roomd 不认 `-addr-file`）、`TestMatchdRoomsListenOnKernelPorts`（两局
真打：几局的地址两两不同、同一局的人拿到同一个、端口 ≥ 1024、matchd 的 `on` 行和 roomd 的 `listen` 行都是它；先红在
`room 1 never opened 127.0.0.1:0`）。`newChainTicks` / 收场那条测试 / 闸表的 `start_matchd` 都改走默认（`-room-ports` 不再传）。
闸表第 122 次运行绿（`start_matchd` 不传 `-room-ports`）。

**battled 的端口也让内核挑**（2026-12-21，`75bc23c`，`hosts/battled/main.go` / `grpc.go` 的 `-addr-file`、
`hosts/internal/testutil/addrfile.go`（`ReadAddrFile`）、`hosts/battled/main_test.go`、`hosts/matchd/battle_test.go`（`startBattled`）、
`hosts/matchd/redisqueue_e2e_test.go`、`hosts/botworker/main_test.go`）：上一段剩下的一半。battled 有三个监听（游戏、控制、gRPC），
`-addr-file` 每行一个 `key=address`，三个都听上了才写（`.tmp` + 改名）；`listenGRPC` 把真正在听的地址记在 `s.grpc`（原来日志
打的是递进来的那个），控制接口的 `listen` 那行也挪到 `net.Listen` 之后、报真地址。读的那一半放进 `testutil.ReadAddrFile(t, file,
timeout, keys...)`：等到每个键都有了才回，到期 Fatal 说哪个文件少了哪个键（两条单测，其中"少一个键"用假的 TB 接住 Fatal）。
三处起 battled 的测试都改成 `127.0.0.1:0` + `-addr-file`：battled 包的 `newTestBattle`（`freeAddr` 删了；只等 `game` / `control`，
`grpc` 有就有 —— 文件是一次写完的，`game` 到了 `grpc` 要么在要么这个 battled 没开）、matchd 的 `startBattled`（redis 队列那条
原来自己起、也改走它）、botworker 的 `newQueueEnv`。先红后绿：`TestAddrFileNamesThePortsItListensOn`（红在 `flag provided but not
defined: -addr-file`，`newTestBattle` 等探活 15 秒后 Fatal）；绿之后核对三个地址端口 ≥ 1024、拨得通、和日志 `listen` 两行一致、
`-grpc ""` 时没有 `grpc=` 行。battled 包 88.9 秒、botworker 包 30.4 秒、matchd 包整套 800.2 秒全绿（本机，含 C# 冒烟那几条），gofmt / `go vet` 四个包干净。
**没做的**（当时）：gated / apid / matchd 自己的 HTTP 端口 —— 下面「HTTP 端口也让内核挑」那段补上了。

**热座：对手是 bot**（2026-12-21，`370022d`，`crates/bot/src/seat.rs`（新）、`crates/sim-ffi/src/lib.rs` + `Cargo.toml`、
`unity/Assets/BoomSquad/BotSeat.cs`（新）、`SimMatch.cs` / `SimNative.cs` / `BoomSquadRunner.cs`、`unity/Tests/NetBridgeSmoke.cs`、
`hosts/matchd/csharp_test.go`）：上一段"真正的对手还是要 bot"那一句。bot 的第三种嵌法：`bot::seat::Thinker` 给已经拿着一份 `State`
的宿主用 —— `Thinker::new(seat, cfg)`（`BotConfig::default()`，和 `bot-match` 同一个 bot），宿主每个 tick 调一次
`think(&State, &mut Vec<InputFrame>) -> Option<Report>`：轮到它、而且这个回合的最后一步还没发过才 `decide`（在一份拷贝上
推演，宿主那份一个字节不动），交回的帧 `tick` 都改成此刻的绝对 tick，"松开"那几帧记在 `pending` 里到期才交；轮不到它 /
发过了就只交到期的帧、`Report` 是 `None`。先红后绿的两条：`two_thinkers_play_the_drivers_game`（两个 Thinker 对打 = 两个 driver
席位：哈希、tick 数、帧日志逐字节一样；红在 stub 的空实现上）和 `a_thinker_stays_quiet_until_its_turn`（第 0 tick Settling 和
对手的回合里它不决策、不改宿主的 State；红在 stub 上，加了"step 一步之后席位 0 的 Thinker 要 Some"才真的红）。`sim-ffi` 的三个
导出只在原生库里有（`[target.'cfg(not(target_arch = "wasm32"))'.dependencies] bot`：bot 的 `Report::millis` 用 `Instant::now()`，
wasm 上会 panic；wasm `--locked` 构建照常过）。C# `BotSeat.Think(match)` 把 `match.StateBuffer`（新加的 internal 只读入口）交给
`sim_bot_think`，帧落在 `Frames`（32 个），`Last.Decided` 说这次想没想。`BoomSquadRunner`：`hotSeatOpponentBot`（默认勾）起一个
`BotSeat(1)`，Update 里轮不到席位 0 先 `Opponent.Think(Local)`、没帧才 `Seat.AutoPass`，`OnDestroy` 释放；状态框
`(opponent's turn, the bot plays it)`。冒烟两段：`-hotseat-bot 7` 两个 bot 打到 GameOver（seed 7：1181 tick、7 个回合、8 次决策、
想了一共 999 ms、42–247 ms 一次；喂过的 23 帧用一份新的 `SimMatch` 重放哈希一样 `0x88dcf6b939e1ec11`），`-hotseat 7 -opponent bot`
是场景那条路的形状（键盘 19 帧不变；对手的帧 9 个：第 2 回合 `Jump x=0` 再开火、第 4 回合 `Move x=1` 走 30 tick 再开火；
收场 `ticks=555 frames=28 turns=4 opponent=bot decisions=4`，没有 `auto-pass` 行）。`TestCSharp*` 十条绿、一条要 PG 的跳过，加 `TestUnityShellCompiles`（Runner 用上 `BotSeat`）一共 86.4 秒（两条新的
各先红：`-opponent` 未知参数 / `-hotseat-bot` 未知参数），`cargo test -p bot -p sim-ffi` 全绿（bot 7 + 1 + 41），fmt / clippy（workspace）
/ gofmt / `go vet` 干净。**核对过的一处**：bot 对打那局席位 0 连着打了第 1–3 回合 —— 不是 Thinker 的错，是 sim 的换手规则
（`turn.rs::advance_turn`："从当前槽位往后数的第一只活虫"）：席位 0 第 1 回合那一发就把席位 1 槽 1 的虫子打掉了（从 x=227 轰到 x=482，hp 0），第 2 回合又
打掉槽 5 的，于是第 2、3 回合都轮回席位 0；`driver::play` 同一种子打出来的是同一局（哈希相同）。**跳过的**：想一步是同步的，
默认配置下一次 0.2–0.3 秒，期间 Unity 主循环停着（放到线程上要给它一份 State 快照，下一刀）；编辑器里没按过（本机没 Unity）；
只跑了 seed 7；新测试的变异脚本没写。

**gated / apid / matchd 的 HTTP 端口也让内核挑**（2026-12-21，`b2ac5fb`，`hosts/gated/main.go` / `hosts/apid/main.go` /
`hosts/matchd/main.go` 的 `-addr-file`、`hosts/internal/addrfile/addrfile.go`（新）、`hosts/battled/main.go`、`hosts/matchd/` 下十一
个测试文件、`hosts/internal/testutil`）：§6 第 34 条的最后三半。三个宿主原来 `http.ListenAndServe(*listen, nil)`，拿到 `:0` 时自己
也不知道内核挑了哪个号；改成 `net.Listen` → 日志 `listen   <真地址>` → （给了 `-addr-file` 就）写文件 → `http.Serve`。文件一行
`http=地址`，写法和 battled / roomd 一样（先 `.tmp` 再改名），写的代码挪成 `addrfile.Write(file, key, addr, …)`（battled 的
`game=` / `control=` / `grpc=` 三行也改走它）。测试这边：`chain.startHTTP(t, name, bin, args…)` 起一个宿主（`-listen 127.0.0.1:0
-addr-file <链路目录>/<name>.addr`，`testutil.ReadAddrFile` 等到 `http` 这个键，地址记在 `c.addrs[name]`），探活 `waitHTTP` 还是
调用方做；要自己起进程、拿到 `*exec.Cmd` 的两处（`newDrainEnv`、`TestBattledShutdown…`）用它拆开的两半 `httpListen(name)` /
`awaitHTTP(t, name, file)`。二十来处 `"http://" + freePort(t)` + `c.start(…, "-listen", host(x))` 全改掉，`freePort` / `host` 两个
小函数和 `testutil.FreePort`（连它的两条单测）一起删了。先红后绿：`TestHTTPHostsListenOnPortsTheKernelChose`（假 apid 的链路核对
gated + matchd，有 `PG_TEST_URL` 时再起一条真 apid 的链路核对三个：链路里的地址 = 文件里的、端口 ≥ 1024、日志 `listen` 那行是它；
红在 gated 还没写文件）。本机（PG 开着）：matchd 包整套跑了四遍（`-timeout 30m`）—— 第一遍没给 timeout，整套超过 Go 默认的 10 分钟被 panic 掉
（不是测试挂了）；第二遍 881 秒只红 `TestMatchmakerPairsByRating`（第二个 roomcli 起了 4 秒多，alice 的 fill-after 先到、
和 bot 配成了一局 —— 这一遍把它改成 8 秒，单跑 3 次绿）；第三遍 952 秒只红 `TestSettleRetriesWhenApidIsDown`，第四遍 1144 秒
红 `TestCSharpClientPlaysAMatchOnBattled` + `TestReconcileLoopSettlesAndAbortsStuckBattles` —— 这三条都是 §6 第 20 条那种
（机器被别的程序占着，CPU 空载就 50% 以上：客户端落后于实时，被 `BadStamp` 拒 / 房间关了才发出去），单跑都绿；新的
`TestHTTPHostsListenOnPortsTheKernelChose` 四遍里都绿。gated 9.7 / apid 14.5 / battled 125.3 / botworker 56.0 秒，`go vet ./hosts/...` 0，
gofmt 干净。跳过的：变异脚本没写（新测试只有一条）；Linux 上没跑（CI 第 126 次）。

**`BotDecision` 挪进 SimNative.cs**（2026-12-21，`08dc32c`，`unity/Assets/BoomSquad/SimNative.cs` / `BotSeat.cs`）：CI 第 125 次
运行 Windows 列红在 C# 桥冒烟 —— `scripts/unity-bridge-smoke.ps1` 只把 `SimNative.cs` / `SimMatch.cs` / `SimBridgeSmoke.cs` 交给
csc，`sim_bot_think` 签名里的 `BotDecision` 在 BotSeat.cs 里（CS0246）。结构体挪到 P/Invoke 旁边，BotSeat.cs 去掉不再需要的
`using System.Runtime.InteropServices`。按 CI 那三个文件编一遍 + 跑一遍绿（1000 tick、4 次地形更新、`0xfafc2545691994d2`）。
教训记在 §6 第 36 条。

**Unity 热座里 bot 想的一步放到线程上**（2026-12-21，`2f0d3c5；`crates/bot/src/seat.rs`、`crates/sim-ffi/src/lib.rs`、
`unity/Assets/BoomSquad/BotSeat.cs` / `SimNative.cs` / `BoomSquadRunner.cs`、`unity/Tests/NetBridgeSmoke.cs`、`hosts/matchd/csharp_test.go`）：
想一步 0.2–0.3 秒原来在调用方的线程上同步等（Unity 里就是主循环卡住）。原来的顾虑是"放到线程上要给线程一份 State 快照"；
改成的形状不用快照 —— **想的时候 sim 不走**：`Thinker::wants_think(&State)`（轮到它、而且这个回合的最后一步还没发出去；`think`
开头也问它）→ `sim_bot_wants_think(bot, state)` → C# `BotSeat.BeginThink(match)`：要就把 `sim_bot_think` 交给线程池（`Task.Run`）
立刻回来、`Thinking` 为 true；不要回 false（调用方照旧在主线程 `Think` 拿到期的帧，几微秒）。宿主在 `Thinking` 的每个 tick 不 step、
不 `Think`、不 `BeginThink`（这三个在想着的时候调都是错的，抛），每帧 `Poll()`：没好回 -1（这一帧只刷画面），好了把帧从线程写的
那一组拷进 `Frames`、回帧数。为什么逐字节一样：原生 `think` 开头本来就把 State 拷进自己的场地（531 KB，~43 µs），而宿主此刻不写它；
线程看到的局面就是停着的那一份，想出来的帧 `tick = 停着的 tick + 偏移`，和同步想的相同。`BoomSquadRunner.Update`：轮不到本地席位先
`Opponent.BeginThink(Local)`，回 true 这一帧的循环就此打住（`carry` 已经扣掉的步数不补，地形、虫子照常同步），下一帧起先
`Opponent.Poll()`，帧回来了才喂、才接着走；状态框 `(opponent's turn, the bot plays it)` 想着的时候多一个 `(thinking)`；`Dispose`
等线程上那一步想完再放（场景卸载时会有，零点几秒）。冒烟 `-hotseat-bot 7 -threaded 1`：两个 bot 都走这条路，收场多一段
`on-thread=N`（交给线程几次）。验了的：Rust `wants_think_only_before_the_final_step_of_its_turn` 先红后绿；
`TestCSharpThreadedBotSeatPlaysTheSameGame` 先红在 `netsmoke: unknown flag -threaded`（退出码 2），绿时两遍的 `ticks=1181 frames=23
hash=0x88dcf6b939e1ec11 turns=7 winner=0 decisions=8` 一模一样、`on-thread=38`（8 次决策 + 30 次想了但虫子还在前奏里、这次没决策的 tick）；
`TestCSharp*` 四条 + `TestUnityShellCompiles` 绿（42.3 秒）；CI 那三个文件的桥冒烟编过、跑过（`0xfafc2545691994d2`）；clippy、fmt、gofmt
干净。写测试时踩的一脚：`on-thread` 和决策数先按字符串比（`"38" < "8"`），测试红在自己的比较上 —— 比数先 `Atoi`。跳过的：Runner 这条路
只编过、没在编辑器里跑过（本机没 Unity）；变异脚本 2026-12-21 补上（`target/hv/mut-debt2.py`：永不交给线程 → 红在"交给线程 0 次"）；线程上想的异常只走 `GetResult` 抛到主线程这一条路，没造出来过；
Linux / wasm 列等 CI 第 127 次。

**放录像能拖进度条**（2026-12-21，`3a91b78`；`unity/Assets/BoomSquad/ReplayPlayer.cs` / `BoomSquadRunner.cs`、`unity/Tests/NetBridgeSmoke.cs` /
`UnityEngineStub.cs`、`hosts/matchd/csharp_test.go`）：路线图 M3 剩下的"播放器 UI（时间轴、拖拽、逐 tick 单步）"的 Unity 那一半。
`ReplayPlayer.Seek(uint to)`：录像确定，"倒回去"只有一条路 —— `Match.Dispose()`、新开一份 `SimMatch(spec, mapSeed, content)`、
一路 `Step()` 到 `to`（往前拖也走同一条路，几千 tick 几毫秒）；`CarvedThisFrame` 先清空再记下 0..to 之间挖过的每一块（画画的要么
一块一块画、要么整张重画），`CarvedTotal` 重头数，`Done` / `Winner` / `Verified` 和一路放过来的意思一样（`to == Ticks` 才 `Verified`）；
`to > Ticks` 什么都不动、回 false；`to == Tick` 回 true 不动。Unity 那边：空格暂停 / 继续，`.` 前进一个 tick，`,` 退一个 tick；
`OnGUI` 在状态框下面画一条 `GUI.HorizontalSlider`（拖了只把 tick 记进 `replayWant` —— `OnGUI` 一帧跑好几次，不在那里动 sim）
和暂停 / 单步两个 `GUI.Button`，`Update` 里再 `Seek`；状态行暂停时标 `[paused]`。写的时候踩的一脚：第一版把 `CarvedThisFrame.Clear()`
放在单步 `Step()` **之后**，刚记下的块被清掉（单步那一下地形不挖）—— 清空要放在按时间走 / 单步**之前**、`Seek` 之后不能再清。
冒烟 `-play-replay FILE -seek-check 1`（`SeekCheck`）：放到 2/3 处、`Seek(1/3)`，哈希要和一份**新开的** `ReplayPlayer` 一路放到 1/3 的
一样（这是"倒回去重建的局面是对的"的独立对照）；`Seek(Ticks)` 要 `Done` 且 `Verified`；`Seek(0)` 要 `Tick == 0`、`CarvedTotal == 0`，
再放到底要 `Verified`。验了的：`TestCSharpClientPlaysARecordedReplay` 多比三行 + 块数和第一遍一样（先红在 `unknown flag -seek-check`、
退出码 2；绿 24 秒）；`TestUnityShellCompiles` 绿（替身多了 `HorizontalSlider` / `Button` / `Period` / `Comma`）；`TestCSharpSmokeNamesTheHats` 绿。
跳过的：进度条、按钮、暂停只在替身下编过，没在编辑器里拖过（本机没 Unity）；`Seek` 往前拖没有单独的快路（几千 tick 几毫秒，
量过再说）；变异脚本没写。

**热座里两个人共用一个键盘**（2026-12-21，`221f43e`；`unity/Assets/BoomSquad/BoomSquadRunner.cs`、`unity/Tests/NetBridgeSmoke.cs`、
`hosts/matchd/csharp_test.go`）：路线图 M2 说的"两队本地热座"在 Unity 壳里原来只有"一个人 + bot / 替对手结束回合"，现在有真正的热座：
`hotSeatTwoHumans`（默认不勾）勾了就不起 `BotSeat`、也不调 `AutoPass`，`Update` 里 `Seat.Poll(Local, 轮到的那一方, …)` ——
`HotSeat` 本来就没有自己的状态（基准全取自此刻的 `Turn`），席位只是帧上的一个数，所以一套按键两个人轮着用是免费的；状态框在对手的
回合里是 `(opponent's turn, player 2 has the keys)`。冒烟 `-hotseat 7 -two-humans 1`：同一份按键表，`onTurn = 轮不到席位 0 而席位 1 能
输入 ? 1 : 0`，席位 1 的帧一行 `client   hotseat  tick 227  keys seat 1 Move x=1`（按键表在对手的回合里只按着 →，所以只有这一帧），
没有 `auto-pass`，收场 `ticks=2207 frames=20 hash=0xda51f56de54c5e53 turns=4 two-humans=1`；和 `-opponent bot` / `-autopass` 互斥（退出码 2）。
验了的：`TestCSharpHotSeatTwoHumansShareTheKeyboard` 先红在 `unknown flag -two-humans`（退出码 2），绿时有席位 1 的键盘帧、没有
`auto-pass`、帧数 = 席位 0 的 19 + 席位 1 的 1；热座另外三条 + `TestUnityShellCompiles` 绿。跳过的：没在编辑器里两个人按过（本机没
Unity）；不钉哈希（按键表是给席位 0 的回合写的，对手的回合里它按出来的东西没有第二份实现可以对）。

**Unity 壳里的商城面板**（2026-12-21，`0778299`；`unity/Assets/BoomSquad/ShopPanel.cs`（新）/ `GateClient.cs` / `BoomSquadRunner.cs`、
`unity/Tests/NetBridgeSmoke.cs` / `UnityEngineStub.cs`、`hosts/matchd/csharp_test.go`）：商城的 HTTP 那几条 C# 早有了（`Catalog / Buy /
Worn / Wear`，冒烟打完之后问一遍），场景里没有入口。`ShopPanel` 是不靠 Unity 的普通类（OnGUI 只读它的属性）：`OpenAsync(gate, api, name)`
在线程池上登录、拿钱包、目录、戴着的一览，`State` 走 Idle → Loading → Ready / Failed，`Busy` 说有没有请求在路上；`BuyAsync(id)` 每次一个
新的 `Idempotency-Key`（面板不替玩家重发，所以不做"同一个键"的重试），买成之后目录再拿一遍（那件 owned）；`WearAsync(id)` 回戴上之后的
一览；**被拒不等于失败**：买 / 戴抛出来的（`GateRefusedException` 402 / 409、`WireException`）都放进 `Error`、面板还是 Ready，只有打开那
一次抛出来才是 Failed；每次落地 `Revision` 加一（`Revision++` 在 `inFlight--` 之前：看的人先看到新数再看到不忙）。`GateClient.Wallet(session)`
是 `GET /v1/wallet`，`coins N\ngems M` 和 `Buy` 回的那份抽成 `ParseWallet(body, what)` 共用。Unity 那边：`shopKey`（默认 Tab）`ToggleShop()`，
`DrawShop()` 一件一行、已有的 `wear` / 没有的 `buy`（`Busy` 时按钮不画、不响应），被拒的话在最下面一行；`Revision` 变了控制台记一行
`shop     items=3 coins=1000 gems=20 worn=hat_party`；关面板 / 卸场景 `Dispose` 等在飞的那一次落地（和 `BotSeat` 一样）。冒烟 `-shop 1`：
先买最贵、还没有的那件（crown 5000 > 1000 → `refused: 402`，面板必须还是 Ready，不然 `client   FAIL`），再买最便宜的（grave_cross，
买成之后目录里它 owned），再戴上；写的时候 `CatalogItem` 是结构，"最便宜 / 最贵的"用 `CatalogItem?`，比不了 `!=`（按 `Id` 比）。
验了的：`TestCSharpShopPanelOpensBuysAndWears` 先红在 `unknown flag -shop`（退出码 2），绿 10 秒 —— 真 gated（`-db memory
-allow-dev-signin`，只要它一个，不起 matchd）+ 替身 apid，核七行输出、替身记下的顺序（钱包、目录、戴着的一览、买 crown、买 grave_cross、
目录、戴）和 apid 不在家（`http://127.0.0.1:1`）那一遍的 `client   shop  failed …` + 退出 2；`TestUnityShellCompiles` 绿（替身加
`KeyCode.Tab`）；真 apid 的 `/v1/wallet` 只核了对格式（`hosts/apid/main.go` 的 `wallet`：`coins %d\ngems %d`），冒烟没对真 apid 跑过。
跳过的：面板没在编辑器里点过（本机没 Unity）；`Worn` 没和 `Buy` 之后的目录对账（买了一件不会自动戴上，和 apid 一样）。变异脚本 2026-12-21 补上
（`target/hv/mut-debt2.py`：戴上之后 `Worn` 不更新 → 红在 `worn=hat_party grave_cross`；买完不重拿目录 → 红在 `owned=True`）。

**Unity 壳里的个人页**（2026-12-21，`8e2012b`；`unity/Assets/BoomSquad/GatePanel.cs`（新，从 `ShopPanel` 抽出来的那一半：登录、
线程上的请求、`Busy` / `State` / `Error` / `Revision`、`Dispose` 等在飞的落地）/ `ProfilePanel.cs`（新）/ `ShopPanel.cs` / `BoomSquadRunner.cs`、
`unity/Tests/NetBridgeSmoke.cs` / `UnityEngineStub.cs`、`hosts/matchd/csharp_test.go`）：商城面板落地之后个人页是同一个形状，所以先把共用的
那一半抽成 `GatePanel`（商城那条测试照旧绿，`ShopPanel.Phase` → `GatePanel.Phase`）。`ProfilePanel.OpenAsync` = 登录 + `Profile` +
`Matches(10)`；`LoadReplayAsync(battle)` = `FetchReplay` → `new ReplayPlayer(bytes)`（tick 0，一帧都没放），手里的旧录像先放掉；404 是
`Error`、`Replay` 还是 null；`TakeReplay()` 把录像交给放像的那一路之后面板不再管它（`Release` 只放手里还剩的）。Unity 那边：`profileKey`
（默认 P）`ToggleProfile()`，左边、状态框下面一块 OnGUI（一局一行 + `watch`，`Session` 在 Running 时不给点 —— 放像和打局不能同时占着
`Player` / `Session`），`Update` 看到 `page.Replay != null` 就把 `Player` 换成它、放像的状态归零（暂停 / 单步 / 进度 / 零头）。冒烟
`-profile 1`：先点 `no-such-battle`（必须 `refused: 404`、面板 Ready、手里没录像），再点第一局：`Tick == 0` → 放到底 → `Done` 且
`Verified`，打 `client   profile-page  replay <局号> ticks=… winner=… verified=True carved=…`。写的时候踩的一脚：替身 apid
（`c.fakeApid`）没有战绩 / 局数 / 录像三条 GET，冒烟一开就 404 → 测试前面挂了一层 `httputil.NewSingleHostReverseProxy` 的壳：这三条自己答
（录像就是落盘的那份）、别的转给替身；局数那一行的"玩家"一栏是**账号**不是名字（`GateClient.Matches` 拆成 `ulong`，写 `csharp,0` 是
FormatException），要在 Go 里先登录一次拿到账号。验了的：`TestCSharpClientPlaysARecordedReplay` 多比四行（先红在 `unknown flag
-profile`，退出码 2；绿 18 秒）；`TestCSharpShopPanelOpensBuysAndWears`（抽基类之后）和 `TestUnityShellCompiles`（替身加 `KeyCode.P`）绿。
跳过的：没在编辑器里点过（本机没 Unity）；"联机打着的时候不给点"只在代码里，没有测试。变异脚本 2026-12-21 补上（`target/hv/mut-debt2.py`：
局数列表丢掉 → 冒烟 `profile-page` 自己红在"lists no match"）。

**HUD**（2026-12-21，`b745e10`；`unity/Assets/BoomSquad/Hud.cs`（新）/ `BoomSquadRunner.cs`、`unity/Tests/NetBridgeSmoke.cs`、
`hosts/matchd/csharp_test.go`）：路线图 M6（UI）的第一块。`Hud.Read(match)` 读 `Worm(slot)`（`Alive != 0` 的按 `Team` 累加 `Hp`、数
`Alive`）和 `AcceptsInput(team)`（轮到谁；没人能输入是 `Nobody` = 255），`TeamCapacity` 是 4（只用两队的局后两队 `0/0`）；
`Describe()` 给冒烟、`Lines()` 给 OnGUI。Unity 那边 `Runner.Current`（`Player.Match` / `Local` / `Session.Match` 哪一个在手上），
`OnGUI` 在状态框右边一队一行（每帧读一遍，`WormCapacity` 次读视图，便宜）。冒烟在 `BotSeatRun` 里打三行：第 1 tick、第一次
`AcceptsInput(1)`、收场之后。写的时候踩的两脚：① 先把断言插进了热座那条测试 —— 那条冒烟**不打到底**（开火之后几百 tick 就停），
收场没有人输，撤掉改放 `-hotseat-bot 7`（打到 GameOver、收场一行有 `winner=`）；② 正则没算上空的两队（`2=0/0 3=0/0` 夹在中间），
`(?: \d+=\d+/\d+)*` 补上。验了的：`TestCSharpHudCountsTheLiving` 先红在 0 行 hud，绿时核开局两队血 / 虫子一样多且 `on=0`、第二行
`on=1`、收场那一行 tick = 收场行的 ticks 且 `on=-`、输的那队 `0/0`；`TestCSharpBotSeatPlaysAMatch` / `TestCSharpThreadedBotSeatPlaysTheSameGame`
（同一个冒烟多打三行）和 `TestUnityShellCompiles` 绿。跳过的：没在编辑器里看过（本机没 Unity）；血条只是文字，没有画成条；HUD 每帧
重读视图（没缓存）；变异脚本没写。

**回合计时**（2026-12-21，`3a360d6`；`unity/Assets/BoomSquad/Hud.cs` / `SimMatch.cs`、`unity/Tests/NetBridgeSmoke.cs`、
`hosts/matchd/csharp_test.go`）：HUD 的第二块。`SimMatch.TurnTicks`（开局契约里的瞄准时限，本地 1,800 tick）；`Hud.ClockOf(TurnView,
turnTicks)` 给第几回合、相位、武器槽、瞄准角（1024 步 → 度）、力度（u16 → %）和瞄准相位**还剩几秒**：60 tick 一秒、向上取整（过了
半秒还是 30 秒、最后一秒才是 1 秒），不在瞄准相位、或 `turn_ticks` = 0（不限时）不计时（`Timed` = false、`left=-`）；`ReadClock(match)`
就是 `ClockOf(match.Turn, match.TurnTicks)`。`Lines()` 多最后一行 `turn 3   weapon 1   29 s left   aim 45°   power 50%`，Unity 壳的 OnGUI
跟着一队一行画（只编过）。冒烟：`BotSeatRun` 开头六行定死的 `client   hudclock  ticks=1 / 31 / 60 / 1799 … left=30s / 30s / 29s / 1s`、
`unlimited … left=-`、`settling … left=-`（纯函数，不靠走局）；同样三处多一行 `client   botseat  tick T  turn index=N phase=P weapon=W
left=Ss aim=D power=P`。写的时候踩的两脚：① 断言写了"队 1 的第一个回合是第 2 回合"—— seed 7 里队 0 的第一发就打死了队 1 的两只
（`1=114/2`），`advance_turn` 跳过死的，队 1 第一次拿到回合是第 4 回合；改成"晚于第 1 回合、瞄准相位、还剩 30 秒"。② 只拿实况的三行
做变异：把向上取整改成向下取整照样绿 —— 开局那一 tick `phase_ticks` 是 0，1,800 / 60 整除，两种取整一样；bot 一拿到回合就开火，瞄准
相位只有 1 tick，实况里没有"半秒之后"的点。于是加了六行定死的 `hudclock`，两处变异才都红（`target/hv/mut-clock.py`：向下取整 →
`ticks=1` 是 29 秒；不看相位 → `settling` 是 30 秒）。验了的：`TestCSharpHudCountsDownTheTurn` 先红在 0 行 turn，绿时核六行定死的
和三行实况（第 1 tick 第 1 回合 / 相位 1 / 30 秒；队 1 的回合相位 1 / 30 秒；收场相位 4 / `left=-`）；`TestCSharpHudCountsTheLiving` /
`TestCSharpBotSeatPlaysAMatch` / `TestCSharpThreadedBotSeatPlaysTheSameGame`（同一个冒烟多九行）和 `TestUnityShellCompiles` 绿。
跳过的：没在编辑器里看过（本机没 Unity）；风没画（`RenderView` 里没有风，要加得动 FFI 布局 —— 而布局一变 `SIM_VERSION` 就要
跟着变，它是协议的一部分，所以单独一刀）；回合计时只是文字，没有画成条。

**验证债：变异脚本第二批**（2026-12-21；`target/hv/mut-debt2.py`，只动 `target/`，没有代码提交）：热座键盘（↑ 朝反方向转 →
`TestCSharpHotSeatMapsKeys` 红在 `angle=895` 那一帧）、替对手结束回合（数到一半就发 EndTurn → `TestCSharpHotSeatPassesTheOpponentsTurn` 红在
"第二次相隔 89 tick 想要 119"；把默认的 60 改成 30 那条第一次跑是绿的 —— 冒烟显式传 `-autopass 60`，默认值在冒烟里用不上，不算漏洞）、
两个人共用键盘（席位 1 永远拿不到键 → `TestCSharpHotSeatTwoHumansShareTheKeyboard` 红在"第二个人一帧都没发"）、线程上想
（`BeginThink` 永远回 false → `TestCSharpThreadedBotSeatPlaysTheSameGame` 红在"交给线程 0 次"）、个人页（局数列表丢掉 →
`TestCSharpClientPlaysARecordedReplay` 红在冒烟自己的 `lists no match`；第一次我指错了测试 —— `TestCSharpClientListsMatchesAndFetchesAReplay`
走的是不带面板的那条路，所以绿）、商城（戴上之后 `Worn` 不更新 → 红在 `worn=hat_party grave_cross`；买完不重拿目录 → 红在 `owned=True`）、
装饰物（`grave_*` 画成小方块 → `TestCSharpSmokeNamesTheHats` 红在 `grave_cross cross 2`）。八条全红。第三批（同一天，`target/hv/mut-debt3.py`）：
HUD 数活虫（死虫也数 → `TestCSharpHudCountsTheLiving` 红在 `1=0/4` 想要 `1=0/0`）、版本 3 "戴着什么"那一块（席位倒过来 →
`TestCSharpClientPlaysARecordedReplay` 红在 `seat 0 wears`）、放录像的 `Seek`（挖掉的块数不重头数 → 红在 `carved=`；一步都不放 → 红在
`step-to`），四条全红。第四批（2026-12-22，`target/hv/mut-debt4.py`，只动 `target/`）：`GateClient` 那两条测试本身 —— 局数列表丢掉没收场的
（→ `TestCSharpClientListsMatchesAndFetchesAReplay` 红在 `matches 2`）、拿到的录像字节丢掉（同一条，红在 `replay b-new 7 bytes`）、录像短一个字节
（→ 真 apid 那条 `TestCSharpClientFetchesTheReplayApidHas` 红在 `1051 bytes`）、战绩的 mmr 多一位（同一条，红在"和 bot 打的一局不动等级分"），
四条全红。"联机打着的时候不给点"原来只在 `BoomSquadRunner.DrawProfile` 里、冒烟不编它 —— 2026-12-22 把判断抽成
`ProfilePanel.WatchBlocked(OnlineSession.Phase?)`（只有 Running 挡），冒烟 `-profile` 多一行 `client   profile-page  watch none=ok idle=ok
running=in-a-match finished=ok failed=ok`，`TestCSharpClientPlaysARecordedReplay` 核，变异（只要开着会话就挡 → `idle=in-a-match`）红。

**验证债：版本 2 的录像**（2026-12-21，`4c0a431`；`hosts/matchd/csharp_test.go` 的 `TestCSharpClientPlaysARecordedReplay`）：装饰物之前落的局是版本 2
的 `.wrpl`（帧后有内容块、没有"戴着什么"），C# 那条分支（`Replay.Parse` 的 `format == 2`）一直有、但从没放过一份。现在测试把版本 3 那份
切掉末尾的 `wornLen` 字节、头部 `ReplayFormatOffset` 改成 `ReplayFormatWithContent`，`-play-replay` 放一遍：`content=N`、`verified=True`、
没有 `seat … wears` 那几行（`Worn` 是 null）。变异（`target/hv/mut-debt.py`）：C# 把版本 2 当成不认的格式 → 那一份被拒、测试红。

**风力**（2026-12-22，`b9570f6`；`crates/sim-ffi/src/lib.rs`、`unity/Assets/BoomSquad/SimNative.cs` / `SimMatch.cs` / `Hud.cs` / `WormDrawer.cs`、
`unity/Tests/NetBridgeSmoke.cs`、`hosts/matchd/csharp_test.go`）：HUD 的第四块。风每回合开始时重抽一次（`turn.rs` 的 `advance_turn`：
`s.wind = rng.range(-w, w)`，`w = wind_max` 的绝对值；本地一局 `wind_max = 3/100` = 1,966 个 Q16.16 位），只有带 `W_WIND` 的武器吃它；
它在 `State` 里、在哈希里（`hash.rs` 的分段注释里有它），只是 `RenderView` 从来没带它 —— 所以不用升 `SIM_VERSION`，加一个只读导出
`sim_wind(state, out Vec2)`（`x = State.wind`、`y = State.wind_max`，原样交出来；空指针 `ERR_NULL`）。Rust 单元测试
`sim_wind_hands_out_the_turns_wind`：开局四步走宿主那几个导出（`sim_init` / `sim_load_test_map` / `sim_load_default_weapons` /
`sim_place_worms`，缓冲是一块普通字节），走一步之后 `sim_wind` 给的和直接读 `State` 一样、上限 = `spec.wind_max`、|风| ≤ 上限、同一个
种子再开一局走一步是同一个风，seed 7 第 1 tick 钉死 **-433**（写测试时第一次跑出来的数，之后它钉住"同种子同风"）。C# 这边：
`SimMatch.Wind()` → `Vec2Fx`；`Hud.Clock` 多 `WindBits / WindMaxBits`（`ReadClock` 顺带读 `match.Wind()`；`ClockOf` 只看 `TurnView`，两个留 0 =
没有风可显示），`DescribeWind(bits, max)` = 占上限的几成、截断、带符号（`+16%` / `-22%` / `0%`；上限 0 是 `-`），`BarPixels` = 开发窗口那条
条的长度（`draw.rs`：`wind × 80 / wind_max`，-80..80）；`DescribeClock` 末尾多 `wind=`、`Lines()` 的回合行末尾多 `wind -22%`（没有风的一局
没有这一段）。`WormDrawer.Sync` 第一次建两个方块：一条 160 × 4 格的底（格子 16..176 × 32..36，和 `draw.rs` 同一个位置）+ 一条亮条，每帧
按 `BarPixels` 把亮条摆到 `96 + bar / 2`、拉成 |bar| 格；上限 0 整条不画。冒烟 `-hotseat-bot 7` 和 hud 同一扇门各一行
`client   wind  tick 1  bits=-433 max=1966 bar=-17`（tick 517：`bits=326 … bar=13`；tick 1181：`bits=-126 … bar=-5`），开头三段定死的
`hudwind`（-433/1966 → `-22%` / -17；1966/1966 → `+100%` / 80；0/0 → `-` / 0）。验了的：Go 的 `TestCSharpHudShowsTheWind` 先红（0 行
`hudwind`）后绿 —— 核三段定死的、第 1 tick 的 `bits` = Rust 钉的 -433、`max` = 1966、|bits| ≤ max、`bar` = bits × 80 / max、同一 tick 的
回合行以 `wind=` + Go 自己算的 `bits × 100 / max` 结尾、三行里至少两个不同的风；`target/hv/mut-wind.py` 三处变异各红一次（`ReadClock`
不读风 → 红在"tick 1 的回合行要以 wind=-22% 结尾"；条的上限 +1 → 红在定死的 `bar=79` 想要 80；符号丢了 → 红在 `wind=100%` 想要
`+100%`）；`cargo test -p sim-ffi` / clippy / fmt、全部 `TestCSharp*` + `TestUnityShellCompiles`（`WormDrawer` 那一段只编过）绿。
跳过的：没在编辑器里看过（本机没 Unity）；条贴在场地上沿会不会被地形 / HUD 挡住没看过；Go 宿主那边没有读风的入口（它不需要画）。

**准星线**（2026-12-21，`f9d6900`；`crates/sim-ffi/src/lib.rs`、`unity/Assets/BoomSquad/AimGuide.cs`（新）/ `SimNative.cs` / `SimMatch.cs` /
`WormDrawer.cs`、`unity/Tests/NetBridgeSmoke.cs`、`hosts/matchd/csharp_test.go`）：Unity 壳里开发窗口那条瞄准虚线（`draw.rs`）的对应物。
Rust 那边只多一个导出 `sim_dir(steps, out Vec2)`（瞄准角 → `trig::dir`，炮弹初速度用的那一个；`Angle::from_steps` 取模，负数 / 超过一圈
都行），单元测试 `sim_dir_is_the_launch_direction` 核 0 / 256 / 512 / 1024 步各是哪个方向、空指针 `ERR_NULL`；`sim_muzzle` 原来就有。C# 这边：
`Vec2Fx`（一对 Q16.16）、`SimMatch.Muzzle()` / `SimMatch.LaunchDirection(steps)`、`AimGuide.Read(match)`（瞄准相位才 `Visible`；`From` = 炮口整格，
`To` = `From` + 方向 × `48 + power >> 9`，`>> 16` 向下取整和 `draw.rs` 的 `floor_int` 一样；`LengthOf` / `Extend` 是纯函数）；`WormDrawer.Sync`
第一次建 23 个白方块（满力 175 格 ÷ 8 + 1），每帧把第 k 个放在炮口到线尾的 k / n 处，不在瞄准相位整串藏起来（联机时对手瞄准也画，先不分会席）。
冒烟 `-hotseat-bot 7` 开头四段定死的 `aimline`（0 / 45 / 90 / 180 度：`to 48,0` / `to 123,123` / `to 0,48` / `to -64,0`）、同 hud 那扇门的两行
`aim`（tick 1：`from 120,305  to 199,225  len 112  aim=896 power=32768  body 113,317`；tick 517：`from 901,365  to 821,285  … aim=640`）、收场后
`client   aim  tick 1181  hidden`。验了的：Go 的 `TestCSharpAimGuidePointsWhereTheShotGoes` 先红（没有 `aimline` 行）后绿 —— 拿 `aim` 用浮点
cos / sin 另算一遍方向核 `To`（±2 格）、核炮口离身体中心（脚底上方 4 格 = `WORM_H` / 2）正好 10 格、核长度那一项和收场后那一行；
`target/hv/mut-aim.py` 三处变异各红一次（力度那一项 `>> 8`：红在 `len 175`；方向偏 32 步：红在 `to (213,242)` 想要 (79,−79)；永远不 hidden：
红在"要正好一行 hidden"）；`cargo test -p sim-ffi` / clippy / fmt、`scripts/unity-bridge-smoke.ps1`、`TestUnityShellCompiles`、三条 HUD 测试 +
两条 bot-seat 测试绿。写的时候踩的一脚：冒烟用的是 `target/unity-bridge/sim_ffi.dll` 这份缓存，`cargo build --release` 编的是
`target/release` —— 第一次跑是 `EntryPointNotFoundException: sim_dir`，`--target-dir target/unity-bridge` 重编再拷一份才对（以后每加一个 FFI
导出都要记得这一步；`nativeSim` 只在缓存不在时才编）。跳过的：没在编辑器里看过（本机没 Unity）；小方块的疏密 / 大小 / 颜色没调过；
`WormDrawer` 那一段只有 `TestUnityShellCompiles` 编过。

**收场**（2026-12-21，`ce28d30`；`unity/Assets/BoomSquad/Hud.cs`、`unity/Tests/NetBridgeSmoke.cs`、`hosts/matchd/csharp_test.go`）：
HUD 的第三块。`Hud.Over` = `IsOver`，`Hud.Winner` = 收场之后还有虫子活着的那一队（收场之后至多一队，从低号找；和 sim
`advance_turn` 的 `alive_teams` 同一条判据），同归于尽和没收场都是 `Nobody`；`Describe()` 行末多 `over=队号` / `over=-`，`Lines()`
收场之后多一行 `game over   team 0 wins`（平局 `game over   draw`），Unity 壳的 OnGUI 跟着画（只编过）。冒烟收场之后把 `Lines()`
逐行打成 `client   hudlines  …`（六行：四队 + 回合 + 收场）。写的时候踩的一脚：`Winner` 是 byte，默认 0 —— 第一版没把它初始化成
`Nobody`，开局那行成了 `over=0`，测试抓到（"the game is still on"）。验了的：`TestCSharpHudNamesTheWinner` 先红在 0 行带 `over=`
的 hud，绿时核开局 `over=-`、收场那行的 `over=` 等于冒烟 `winner=` 的那个数、`game over   team N wins` 那一行；三条 HUD 测试 +
`TestCSharpBotSeatPlaysAMatch` / `TestCSharpThreadedBotSeatPlaysTheSameGame`（同一个冒烟再多六行）+ `TestUnityShellCompiles` 绿。
跳过的：没在编辑器里看过（本机没 Unity）；~~平局那条（`game over   draw`）没有冒烟走到过~~（2026-12-22：找赢家和那一行抽成
`Hud.WinnerOf(Team[])` / `Hud.GameOverLine(winner)` 两个纯函数，冒烟开头五个定死的点盖着平局那一支 —— `hudwinner alive=0,0 over=-` /
`alive=3,0 over=0` / `alive=0,2 over=1`、`hudover winner=- game over   draw` / `winner=0 … team 0 wins`；`target/hv/mut-winner.py`：同归于尽
报成队 0 → 红、平局那一行永远不出现 → 红）。变异脚本 2026-12-21 补上（`target/hv/mut-debt.py`：
赢的那队报错一队 → 红在 `over=1` 想要 `over=0`；`Over` 永远 false → 红在 `over=-`）。

**battle 分流的变异**（2026-12-21，`dd7eb15`；`core/battle.go` 的 `route`、`worms/battle_test.go`）：分流那一层原来只有绿的，
`target/hv/mut-join.py` 四条变异各红一次：不看 Hello 里的房间号一律塞给 7 号房 → `TestBattleRoutesByRoom` 红在"room 9's client failed"；
看过 Hello 不交给房间 → 红在"never finished"；看过 Auth 不交给房间 → `TestBattlePassesATicketThroughToTheRoom` 红在"want Welcome"；
控制频道上的帧不按 BadChannel 拒 → `TestBattleRefusesAConnectionThatNeverSaysHello` 红在"want BadChannel"（载荷是空的，掉到下面
当 Hello 去解析，报的是 BadLength）。**没抓住的一条**："没开着的房间就随手塞进一个开着的"是绿的 —— 房间自己也核对 Hello 的
房间号、回 NoSuchRoom，battle 这一层"房间没开着"的那道闸是双保险，从外面看不见（留着，不删）。顺带把 `TestBattleRoutesByRoom`
改成客户端一失败就报（原来要等另一半超时，37 秒才红；现在 5 秒）。

**真 Redis**（2026-12-21，`72e74b1`；`hosts/internal/testredis`）：走队列的 bot 和撮合队列原来只在 miniredis 上验过。五个用到 Redis 的
测试包（taskqueue、matchd 的两条队列测试、battled、botworker）不再各自 `miniredis.RunT`，而是 `testredis.Open(t)`：没设
`REDIS_TEST_URL` 照旧一台 miniredis；设了就连那台真的 —— 按测试程序的名字分一个 DB（FNV-1a % 16；这五个包是 3 / 12 / 5 / 10，
不撞，`go test ./...` 并行跑几个包不会互相踩），进去之前和测试结束之后都 `FLUSHDB` 自己那个 DB；连不上是红，不悄悄退回
miniredis。`ci.yml` 的闸表作业多一个 `redis:7-alpine` 服务和 `REDIS_TEST_URL`；`.gitlab-ci.yml` 的 `roomd:gates` 同样。本机验的是
那条路本身（`REDIS_TEST_URL` 指向一台常驻的 miniredis，五个包并行跑完、绿，之后 16 个 DB 都是空的；miniredis 不支持 `INFO keyspace`，
用 `DBSIZE` 一个一个数）；`testredis` 自己的三条先红后绿。**CI 第 77 次运行**：五个包在真的 `redis:7-alpine` 上全绿
（`go test` 那一步 matchd 143.0 / battled 32.0 / taskqueue 18.1 / botworker 5.6 / testredis 1.7 秒），见 §3。

**bot 走队列的两条端到端 + 拉不起 bot 的 worker 要让开**（2026-12-21，`fffb549` / `ae1f410`；`hosts/botworker/main_test.go`、
`hosts/botworker/main.go`）：三条队列测试共用 `queueEnv`（起 battled、替身 apid、队列；worker 由每条测试自己起，所以"先起一个坏的、
等它失败、再起一个好的"也写得出来）。(1) `TestTicketedBotsFromTheQueuePlayAMatch`：battled 带 `-ticket-key`，测试自己签两张票
（账号 1000 / 1001），开局请求的 bots 里带 hex 票；看的是结算、battled 日志里"seat N joined from … as account 100N"、房间里没有
任何 Reject、队列里没剩任务。变异 `target/hv/mut-ticket-queue.py` 三条全红：battled 在走队列那条路上把票换成空的 → NoTicket；
botworker 看到票不落文件 → NoTicket；落了文件但是空的 → BadTicket。(2) `TestAnotherWorkerTakesOverTheTasksTheFirstOneCouldNotStart`：
一个 botworker 的 `-bot-seat` 指向不存在的文件，两条任务它都拉不起、都不认领；再起一个好的，这局照常打完。**第一次跑就红了 90 秒**：
好的那个只拿到席位 1 的任务，席位 0 的任务一直在拉不起 bot 的那个手里 —— 它每轮 `XAUTOCLAIM` 都从流里最老的一条看起（`Start: "0-0"`、
`Count: 1`），认领又把"闲置了多久"清零，别的 worker 永远看不到它闲置满 claim-after；两个 worker 的轮询周期一样（200 毫秒的
`XREADGROUP` 阻塞 + 一次 `XAUTOCLAIM`），相位锁死，好的那个的窗口只有几毫秒。修法：拉不起 bot 的 worker 之后让开一个 claim-after
（`sleep(ctx, w.retryAfter)`）再回去读，别人就有一整个轮询周期的机会先拿到。修完 5 次全绿、每次 8.5 秒；测试改成断言"第二个
worker 15 秒内把两条都接过去"（不让开那个变异在本机是 86 秒才换到手 —— 只断言"最终"的话它是绿的）。变异
`target/hv/mut-handoff.py` 两条全红：不让开 → 15 秒内没换手；拉不起来也认领 → 任务没了。本机 `-race` 25.8 秒绿，CI 的 `-race`
那一步从第 80 次运行起带上 `hosts/botworker`。跳过的：worker **进程**被杀在"读了任务、还没认领"之间的那种只有队列层的测试
（进程级的用的是"拉不起 bot"，走的是同一条"不认领"的路）；这几条没在 WSL 里跑（那边没有 bot-seat）。

**新闸的变异验证**（2026-12-17；每条红在哪一行见 `README.md`「绳索（默认关）」那张表的最后一列、
「荡 + 松手」和「钢梁 → 变异验过」）：`scripts/bot-mutations.sh` 改成也能改 `driver.rs`、单元测试红了也
接着跑 `tests/bot.rs`（`--no-fail-fast`）、一条都没红明写 `all green`、编不过明写 `DID NOT COMPILE`；
M1–M9 重跑一遍（结果和 12-15 相同；M4 的替换模式跟着 `rope_landings` 改过），新加 M10–M20。新脚本
`scripts/sim-mutations.sh` 对钢梁那 11 条闸做了 15 条（G1–G15），**全红**（回滚那条里"根数也还原"没有
单点可改 —— `UndoLog` 整块拷非地形头；地形那一半由 G15 盯着）。bot 这边抓住的：荡的牌不搜、松手那一帧
不发、按住方向键那一帧不发、松手后方向键不松开、`reach` 第三问等于第二问、`hits` 不传 `swings`、记账记在
第 0 张 —— 各自红在 `swings == 1` 那一句、`Nothing` 对 `OnlyBySwing`、`the chosen swing was not the
hold-right card`；`swing_card` 不看 `grip` 只有单元测试抓住（表里八张按"方向 + 松手 tick"已经互不相同，
对真跑出来的牌没有区别）。**没抓住的两条**：`arrive` 里"绳在松手之前就没了就作废"去掉 → 全绿（那一检查
只省推演、不改着法）；`search_size` 少算荡的牌 → 原本全绿（上限是松的），于是新加闸
`search_size_pays_for_the_swing_cards`（先写、看着它在变异下红在 `2253 vs 2253`）。本机：
`cargo test --workspace` 259 过 0 败 2 忽略、`clippy -D warnings`、fmt。跳过的：sim-dev 里画小方块那一条、
数桥位那两条测试仍没有做变异验证；闸表本机没有重跑（只多一条测试和两个脚本，不改着法）。已推送为
`b2b5067`（和只记 CI 第 35 次结果的交接 `d9f7552` 同一次推送），GitHub Actions 第 36 次运行第 1 次尝试
就全绿（§3）。

**钟摆地形，按住方向键的四张牌加回来**（2026-12-17；说明见 `README.md`「荡 + 松手」里的「钟摆」）：
手搭了一个钩点在落地上方的场景（`tests/bot.rs` 的 `pendulum_scene`）：A 在左岸，石板在头顶，石板
右边一堵墙（x ∈ [660, 679]，顶 310），墙那边一根柱子（x ∈ [700, 724]，顶 332），柱子右边是 B 的
屋子（顶篷 x ∈ [725, 900]、y ∈ [290, 310]，台子顶 357，B 在 x = 880）。柱子上头挂一道三级的雨檐
（x ∈ [700, 724]，底边 311 / 316 / 325）：虫子荡过去时飞得陡，从雨檐底下钻过去落在柱子上；从左岸
抛来的炮到柱子附近时下降得慢、还在雨檐的高度上，撞在雨檐上。**按住右 → 荡 40 个 tick → 第 88 个
tick 松手**落在柱子顶上（脚底 (705, 331)，摔 10 点血），从柱子往右平打，满力的炮沉到 B 身上（B 掉
100 血）。直的绳和四张拉着拉着松手的牌都落在墙左边的顶篷顶上（y = 379）。闸
`holding_the_key_pumps_the_swing_onto_a_bank_no_straight_rope_reaches`：前提是直绳和四张都落在顶篷
顶上、关着绳索打一局 B 0 血不掉（408 张细网格的牌一张都打不着）；开着绳索选中的荡恰好一次、就是
这张牌（`swing_cards` = `[0, 0, 0, 0, 0, 0, 0, 1]`），这一回合 B 掉血，回合结束时虫子站在柱子顶上，
回放一致；`driver::reach` 是 `OnlyBySwing`。于是 `SWINGS` 从 4 张回到 **8 张**（后四张
`(-1, 32, 72) (1, 32, 72) (-1, 40, 88) (1, 40, 88)`），`every_swing_card_releases_without_holding_a_key`
换成 `every_hold_card_has_its_mirror_and_comes_after_the_release_cards`（每张按住方向键的牌左右各一
张、都排在拉着拉着松手的四张后面、最晚 88），`search_size` 上限回到 9,817 / 10,813，
`ROPE_TRAVEL_TICKS` 回到 88（`bot-seat` 那条断言原本就钉着 `>= swing_release_latest()`）。
地形调了九版才对：虫子先落在右边的矮台子上（摔 64 点血，荡的净收益是负的）；柱子设计第一版
虫子站在柱子半腰、B 在柱子脚下 —— 可 bot 的网格**没有朝下的角度**，从柱子上打不着脚下的 B；
改成 B 和柱子顶差不多高、门口朝着柱子之后，从左岸抛的集束炮（896 / 满力）会越过墙、从屋门口
钻进去伤 B 1 点 —— 加雨檐堵上。本机验证了：`cargo test --workspace` 258 过 0 败 2 忽略、
`clippy -D warnings`（顺手把 `sim-dev/src/draw.rs` 里 clippy 1.99 新报的 `manual_contains` 改成
`contains`，单独一个提交）、fmt；变异一处：这张牌的松手 tick 88 → 72，闸红在 `reach`
（`Nothing` 对 `OnlyBySwing`）。**数出来的**（release，和数桥位同一组 32 个种子，粗网格，四跑
`RESULT PASS`、回放 64 局 0 分歧）：经典 bot 对 bot 15 次绳索 7 次荡（八张依次 4 / 1 / 2 / 0 /
0 / 0 / 0 / 0），岛屿 1 / 0，对基线经典 18 / 11（6 / 2 / 3 / 0 / 0 / 0 / 0 / 0），对基线岛屿 1 / 0
—— **着法和删牌时逐局相同**，`swing-only` 仍然 0（1,551 次决策），按住方向键的四张在随机地图上
仍然一次都没有被选中；每回合推演数 1,188 → 1,206、1,091 → 1,109、896 → 920、833 → 859（约多
1.5%）。跳过的验证：闸表本机没有为这一刀重跑（着法没变，只多探路）；`--fine` 上没有量；对手是
人时没有数；雨檐拿掉一级、关着绳索那半条会不会红，没有试（正式的变异验证见下一段）；对手（基线）
站在屋里能不能反打柱子上的虫子没有量。已推送为 `5080626`（和 clippy 小修 `6ff6b65` 同一次推送），
GitHub Actions 第 35 次运行第 1 次尝试就全绿（§3）。

**bot 学会荡、松手**（2026-12-16；说明见 `README.md`「绳索（默认关）」里的「荡 + 松手」）：绳索前奏
多了第二种 `Prelude::Swing { weapon, angle, power, dir, grip, release }`：tick 0 照旧甩绳，`grip` 那一帧
按住方向键（`dir == 0` 就是不按），`release` 那一帧再按一次开火（挂着的时候 = 松手）。哪一张牌不是搜
出来的，是 `SWINGS` 里固定的 8 张：拉着拉着松手 4 张（第 12 / 20 / 28 / 36 个 tick），按住方向键荡
40 / 48 个 tick 再松手 4 张（左右各两张）。每个方向先探不荡的那一根、再探这 8 张（`rope_probes`
= 9 × (1 + 8) = 81 次探路），落点互不相同的各打一遍粗网格；`search_size` 的上限跟着从 1,969 涨到
9,817（粗网格）。`arrive` 里加了一条：荡的牌在松手那一帧之前绳就没了（钩子落空、被炸断）就作废 ——
所以一张荡的牌只会在推演里绳撑到了松手时才被选中，真实执行时 `decide` 在前奏里照旧一帧不发、落稳
之后重新搜那一炮。`driver::Outcome` 多了 `swings`（`is_swing`），`bot-match` 收场那行多印一个
`({swings} swings)`。`bot-seat` 的 `ROPE_TRAVEL_TICKS` 从 80 改成"80 和最晚一张牌的松手 tick
（`bot::swing_release_latest` = 88）取大的那个"（先红后绿）。**`sim` 没动，golden 不变。**
TDD：新闸 `letting_go_of_the_rope_carries_the_worm_across_a_gap_it_cannot_jump_over`（手搭的水沟：A 困在
壕里，对岸高 100 行、敌人头顶有顶棚；前提是关着绳索时敌人一点血不掉。开着绳索：选中的**恰好一次**
荡 + 松手、钩住恰好一次、这一回合 `Fire` 恰好三帧、回合结束时站在对岸 (589, 299)、敌人掉了血、
回放一致）。把 8 张牌各走一遍量过：**只有"第 36 个 tick 松手"那一张落到对岸**，更早的三张和按
方向键的四张都落进水里（钟摆朝着钩点正下方荡，钩点在水沟上方）。本机验证了：`cargo test -p bot`
33 过 1 忽略（3 条单元 + 30 条集成，约 6 秒）、`cargo test -p bot-seat` 4 过、`clippy -D warnings`
零警告、fmt；release
重编 `bot-match` / `bot-seat` 之后**闸表 42 条全过**（第 39 条两席最大决策耗时 40 / 58 ms、思考后
最多落后 17 / 23 tick；第 41 条 68 / 63 ms；第 42 条 54 / 41 ms、0 tick、2,514 tick、`ropes c0=2 c1=0`、
回放到 `0x2dbc525c5a8b944d` —— 多探的 72 次只各推演到落稳，耗时没有可见变化；跑闸表时本机还在
编译测试，数字可能略偏高）。随机地图上量了（release，32 个种子换边共 64 局一跑，粗网格）：
经典图 34 : 30（上一版 33 : 31）、打出的伤害 20,730 对 19,729、15 次绳索里** 7 次是荡**；
岛屿图 32 : 32、17,083 对 16,983、1 次绳索、0 次荡 —— **和上一版逐局相同**。对基线（`--vs baseline`）
经典图 18 次绳索里 11 次是荡（第一步就是绳索的从 9 次涨到 18 次）、64 : 0、25,600 对 1,082；
岛屿同样逐局相同。每回合的推演数（两边合计）经典 1,123 → 1,206（不搜绳索 1,064）、岛屿
1,053 → 1,109。`--walled` 的分类没变（仍然 0 次"只有绳索才打得到"）。结论：bot 会用荡 + 松手
（绳索决策的一半左右），多 7% 的推演，胜负仍在噪声里，开关照旧默认关。跳过的验证见下面
「欠下的验证」：新闸没有做变异验证；按方向键的四张牌没有场景验过、随机地图上被选中的荡没分牌数；
`driver::reach` 只探不荡的绳（这一条后来查明是记错了，见上面「数一数只有荡才过得去的位置」）。

**录像按版本选模拟器（第一刀）**（2026-12-22；OVERVIEW §16.1 的版本归档；说明见 `README.md`「录像按版本选模拟器」）：
`worms/simarchive.go` 三样东西 —— `PeekAbiVersion`（读头部偏移 8 的 u32，只看前 12 字节、不装 wasm）、
`ArchivePath`（`DIR/sim_ffi-v<N>.wasm`）、`LoadForReplay`（归档有就用；没有而且是当前版本退回 `-wasm`；
没有又是别的版本报错指向归档里缺的文件，不拿新版去试）。`roomcli` 多一个 `-archive`，只在 `-replay` 时生效。
`scripts/sim-archive.sh` 按 `crates/sim/src/lib.rs` 里的 `SIM_VERSION` 把当时编的 wasm 存进 `target/sim-archive/`
（不进仓库，同版本不覆盖）。TDD：四条测试先红（`undefined: PeekAbiVersion`）后绿。本机端到端三条路：
`roomd -record` 录一局（528 字节，`0xfafc2545691994d2`）→ `-archive target/sim-archive` 打印
`sim 3 wasm …sim_ffi-v3.wasm` 哈希 OK；空目录退回 `-wasm` 哈希 OK；头部改成 9 退出码 2。
`go vet` + gofmt 干净、`go test ./worms/` 全过。CI 第 152 次（`17c8b3c`）全绿（六列都过，Windows 列的
`TestCSharp*` 在里面）。跳过的：归档里只有 v3，"旧版放旧录像"没法验；
Unity `ReplayPlayer` / `sim-dev --replay` 没接（不走 wasm）。

**录像按版本选模拟器（Unity 那一侧）**（2026-12-22，同日第二刀；说明见 `README.md`「录像按版本选模拟器」）：
`DllImport` 绑死库名，于是改搜索路径 —— `SimNative` 静态构造读 `BOOM_SQUAD_SIM_DIR`、`SetDllDirectory` 一次，
打 `client   simdir  <目录>`。`Replay.PeekAbiVersion`（纯托管、不 P/Invoke）+ `Replay.SelectArchive(根, 文件)`：
`<根>/v<N>/sim_ffi.dll` 有就用；没有而且是当前版本（`SimMatch.SupportedVersion`，改成 internal）返回 null；没有又是
别的版本抛。两处接线：冒烟 `-play-replay … -archive DIR`（`Main` 里、碰 `SimNative` 之前）、`BoomSquadRunner.replayArchive`
（`Start()` 里；**编辑器里 DLL 多半已加载，只对打包后的程序起作用**）。`scripts/unity-plugin.ps1 -Archive` 存 DLL。
TDD：`TestCSharpLoadsTheSimFromTheArchiveDir` 先红（`0xe0434352`，`DllNotFoundException`）后绿。本机手工三条路：
归档目录放（exe 旁边没有 DLL）→ `replay-archive …3` + `simdir` + `0xfafc2545691994d2` verified；不设 → 加载失败；
头部写 9 → `WireException` 指向 `v9`。`go vet` / gofmt 干净，`TestCSharp*` + `TestUnityShell` 全过（97 秒）。跳过的：
编辑器里没试过（本机没 Unity）；归档里只有 v3。

**`sim-dev --replay` 对旧录像把话说全**（2026-12-22，同日第三刀）：`Recording::decode` 读完头部就比 `abi_version`，
不等 `open_checked`；新文案 `Msg::DevReplayAbi`（英 / 中，带两边的版本号、`git checkout` 提示、`roomcli -replay -archive`
那条路）。TDD：`an_old_recording_names_both_versions_and_the_way_out` 先红（去掉那一行检查）后绿。本机 `cargo fmt --check`、
`clippy -p sim-dev -p loc` 零警告、`cargo test -p loc -p sim-dev` 全过；手工跑 `sim-dev --replay` 对一份头部写 2 的录像，
那一行如上、退出码 1。

**绳索第二版：荡、松手**（2026-12-15；说明见 `README.md`「绳索（第二版）」）：挂在绳上的时候
**按住方向键是荡**（按下的第一 tick 把绳长定在那一刻的身体中心到钩点，`State::rope_len`；
之后受重力、被按键水平推 `rope_pump = 0.04` 像素/tick²，每一步把身体中心按回绳上、去掉速度里
朝外的径向分量，上限沿用 `KNOCK_MAX`），**松开方向键是绳继续收**（回到第一版的
`Worm::pull`），**再按开火是松手**（`FLY_JUMP`，带着那一刻的速度，落地伤害从松手的地方算；
不算开火、`rope_used` 保持 1）。没有新输入、没有新事件、`SIM_VERSION` 没升。为了每 tick
量"离钩点多远"，钩点搬进了 `State::rope_anchor`（`reserved` 里 12 个字节，`RESERVED_BYTES`
184 → 172，`State` 还是 531,504 B，两个新字段都进了哈希）；规则表最后一个保留位变成
`rope_pump`（**`Rules` 满了**，`RulesReservedNotZero` 删掉；`Rules` 还是 64 字节，Go 的
`ContentBytes = 320` 不动）；新的 `isqrt::hypot_fx`（定点位移的长，平方走 Q8 + `i64`）。
**第一版那条路一个字节都没变**：剧本里那根绳不荡、不松手，把 `ROPE_PUMP` 临时改成 0 跑
golden，哈希回到 `0x2ac4c55ea3739a9a`。golden → `0xd0c2a225e4a2e119`，内容指纹 →
`0xf6b41407af11d766`，时间线没动，闸表的 `TURNS` / `REJOIN_AT` / `CMP_AT` 不用重新量。
TDD：`tests/rope.rs` 新增 6 条（现在 14 条），松手、荡、松开方向键那四条和"没伤到的爆炸不断绳"
先红后绿；"伤到的爆炸断绳"是对已有分支的刻画，一写就绿。写文档时发现这一刀自己的一个
bug：爆炸循环里"清钩点"放在了"伤没伤到"之前，擦个边的爆炸等于松手（今天没有武器能在虫子
挂着的时候炸到它，是给将来的地雷之类留的），补了那两条测试再改。**2026-12-21 补：**
`scripts/rope-mutations.sh`（R1–R11）10 红 1 绿 —— R6（去掉径向分量那一句）没闸抓住（2026-12-22 补了
`a_swing_keeps_no_speed_that_stretches_the_rope`，现在 11 条全红，见「欠下的验证」）；为此加的 `a_swing_drops_the_pulling_speed_feels_gravity_and_keeps_the_rope_length`
（现在 15 条）抓 R2 / R3。这一刀（`e482145`）在本机验证了：`cargo test -p sim --test rope` 15 过、
`cargo fmt --all --check`、`clippy -p sim --all-targets` 零警告；整张闸表没有为它重跑（不改物理）。再前面是
**`driver::reach` 的变异验证**（`d03e6aa`，2026-12-22）：`scripts/bot-mutations.sh` 多了 M38–M40（三问的顺序、
荡那一问、绳索那一问），三条全红（分别是 `walled_positions…` 在 `ByMoving` 上红、`OnlyBySwing` 两条红、
`OnlyByRope` 三条红）；`turn_starts` 只是逐回合调 `reach`，没有单独的变异。CI 第 147 次（`d03e6aa`）全绿
（排了约 7 分钟；闸表那几列都过了）。CI 第 148 次（`e482145`）全绿：02:57:58Z 推送，macOS 那一格排了
12 分钟（03:09:51Z 才开始）、跑完是绿的，闸表 12 格矩阵和 Windows 列都过了（`tests/rope.rs` 的 15 条在
每一列上都跑了）。两刀都没有为它们重跑整张闸表（不改物理、不改着法），CI 自己跑的那一遍算数。
在本机验证了：
`cargo test --workspace` 全过、`clippy -D warnings` 零警告、`cargo fmt --check`、`go vet` +
`WORMS_REQUIRE_WASM=1 go test`（`worms` 1.6 秒）、重编两个 wasm 和 release 的
`room-check` / `bot-seat` / `bot-match` 之后闸表 42 条全过（数字见 §3）。跳过的验证见下面
「欠下的验证」：`rope_pump` 没在窗口里试过、没调过，wasm 那两列没跑过 `Worm::swing`，
~~bot 还不会荡和松手~~（2026-12-16 会了，见上面一段）。

**绳索第一版**（2026-12-14，武器槽 7，说明见 `README.md`「绳索」）：朝瞄准方向甩钩，力度条 =
钩子够多远（`rope_len = 320` 像素）；钩住了虫子沿直线被拉过去（`rope_speed = 4` 像素/tick，
不受重力），身体撞上东西就停，再按普通的下落规则掉，落地伤害从**停住的地方**算。一回合一次，
**不结束回合、不算开火**，落空不消耗；半空中打不了任何武器。没有用 `InputFrame.x/y` ——
瞄准和力度条已经表达了"朝哪、够多远"。`RenderView` 的 `WormView` 多了 `flying`（占原来的
一个保留字节），事件 `RopeAttached = 10`（Go 两侧的手抄表跟着改）。bot 的网格跳过绳索
（同一天稍晚 bot 学会了把它当前奏，见下面）。
这一刀在本机验证了：`cargo fmt --check`、`clippy -D warnings` 零警告、Rust 测试 220 过 2 忽略
（新增 `tests/rope.rs` 9 条、`sim-dev` 画绳 2 条）、`go vet` + `WORMS_REQUIRE_WASM=1 go test`、
确定性四件（`sim-check`、`wazero-check`、`wazero-ffi -v`、`roomd -sizes`）、闸表 41 条全过
（第 39 条两席最大决策耗时 46 / 42 ms、思考后最多落后 23 / 17 tick；第 41 条 83 / 71 ms、
35 / 35 tick）。`sim-dev` 窗口启动后跑了 100 tick 没有崩，但**没有人实际甩过一次绳**。
跳过的验证见下面「欠下的验证」。

**golden 剧本里的一次甩绳**（2026-12-14）：`M0_SCRIPT` 的回合 4（槽 5，队 1）原来只有一条
"主动结束回合"的输入，现在在它之前甩一根绳：朝右上钩住坡（钩点 (617,364)，绳长 169），虫子被拉
39 tick、身体撞上坡地停在 (605,371)；`end_turn` 发出时它还在半空，Settling 等它落稳。落稳早于
尘埃落定的 60 tick，所以**回合边界一个都没动**，闸表的 `TURNS` / `REJOIN_AT` / `CMP_AT` 不用重新量。
剧本 17 条，录像 468 字节。golden → `0x2ac4c55ea3739a9a`，内容指纹不变。`hosts/wazero-ffi` 的手抄
剧本跟着加了三条，它的 `events` 不变量改成"终结 + 钩住 + 空中 == Fire"（绳索那帧 `Fire` 的回执是
`RopeAttached`，落空则左边少一项、照样红）。这一刀在本机验证了：`cargo fmt --check`、
`clippy -D warnings` 零警告、Rust 测试 221 过 2 忽略（新增 `tests/turn.rs::golden_covers_the_rope`，
时间线测试多了一行 `RopeAttached` 和钩点 / 落点）、`go vet` + `WORMS_REQUIRE_WASM=1 go test`、
确定性四件（`sim-check` 三格 + golden 都是 `0x2ac4c55ea3739a9a`、`wazero-check` 三格 MATCH、
`wazero-ffi -v` 的 `script 17 frames` / `events fired=5 terminated=4 rope=1` / rejoin 在 162 接入后
117 tick 逐字节相同 / `replay 468 bytes`、`roomd -sizes` 62 个导出）、闸表 41 条全过
（`mixed` 两种构建都在 `0x2ac4c55ea3739a9a`；第 39 条两席最大决策耗时 42 / 52 ms、思考后最多落后
17 / 23 tick；第 41 条 75 / 77 ms、35 / 35 tick）。**wasm 那两列从此每一格都跑一次绳索路径。**
同一遍闸表在 GitHub 的 Linux runner 上（`0352cdc`）也全过：第 39 条两席最大决策耗时 48 / 47 ms、
思考后最多落后 23 / 23 tick；第 41 条 83 / 78 ms、35 / 35 tick —— 和本机同一个量级。
没有做的验证：新测试和改过的计数没有做变异验证；落空、拉过去之后的落地伤害、一回合第二根绳
这三条仍然只在 `cargo test` 里跑过。

**bot 学会用绳索**（2026-12-14，`BotConfig::rope`，默认关；见 `README.md`「绳索（默认关）」和
`BOT-POSITION.md`「绳索前奏复测」）：绳索做成了**前奏里的一种**，不是不结束回合的候选 ——
着法的分数只有伤害差，一根绳自己不打人，当候选的分数永远是 0、每次都输给站着打的那一发。
于是它是"先甩一根绳，落稳，再开火"：上半周 9 个方向各用满力度真甩一次探路，互不相同的落点
各打一遍粗网格，和跳、走的前奏一起比，只有严格更好才选。搜索规模粗网格 988 → 1,969、
默认网格 1,984 → 2,965；**默认预算 `Nodes(1984)` 轮不到这一层**（它排在跳、走后面），
`bot-match` / `bot-seat` 不设节点上限，所以不受影响。开关：`bot-match --rope --foe-rope on|off`、
`bot-seat --rope`（要和 `--preludes` 一起给，而且只在回合里还剩 200 多个 tick 的决策里搜；
`roomd` / `matchd` 那一侧没有对应的开关，闸表里也没有条目）。手搭的两个场景里量到它有用：
深坑（坑深 60 行、顶棚盖住坑口，跳和走出不去）里钩住一次、落在台地上、同一回合里打中
45 点；水中的小岛上位置价值开着时一根绳拉到岸边（只看伤害的 bot 不会为了离开水边甩绳）。
随机地图上（粗网格，每格 64 局）在噪声里：经典 33 : 31、岛屿 32 : 32、岛屿 + 位置价值
32 : 32，三组一共甩了 15 次绳，多打出的伤害都不到 3%。默认配置的网格上也量了（`--fine`，
每格 256 局，含"绳索 + 应着"一组，两边都算回击）：130 : 126、128 : 128、126 : 130、128 : 128，
开着一方打出的伤害和对照相差不到 1%，四组 1,024 局里甩了 51 次绳。所以默认关。这一刀没有碰 `sim`，
golden 不变；在本机验证了：`cargo test -p bot` 25 过 1 忽略（新增 3 条闸）、
`cargo test -p bot-seat` 3 过（新增 1 条）、`cargo test --workspace --exclude sim-dev` 全过、
`clippy -D warnings` 零警告、fmt；三组加两组对照共 320 局，回放全部一致。
推送之后 GitHub Actions 对 `55e5ba9` 全绿（2026-12-14，7 个作业，细节见 §3）—— 三个原生列的
debug 和 release 两遍测试都是绿的，没有逐条去看。
跳过的验证见下面「欠下的验证」。

**进行中 / 用户排的顺序**（用户说"按顺序做，不要轻易停下来"）：

1. ~~内容上传接口~~ ✅（`roomd -rules`，内容经 `Welcome` 下发，`SIM_VERSION` = 3）
2. ~~客户端界面~~ ✅ 只读部分：`sim-dev --match --name` 显示钱包 / 等级分 / 装饰物和一局的差值；
   ✅ 控制台里看商城、买东西、戴上：`sim-dev --shop` / `--buy ID` / `--wear ID`（2026-12-21，本机对着真 apid + 本地 PG 看到过）
   （换装饰物的服务端 + 控制台有了（`POST /v1/cosmetic/wear`）；戴着的带进房间有了（`GET /v1/battle/roster`，2026-12-21）；
   窗口里的商店界面、戴着的在场景里看得见没做）
3. ~~Steam 登录平台~~ ✅ 服务端那一半：`gated -steam-key -steam-appid`，只在假 Steam API 上测过；
   客户端拿票（Steamworks SDK）没接。真测要用户给 App ID 和发行商 Web API key
4. 调手感（用户明确说放最后）
5. Steam 用户说"先放一放"；之后选的是玩法：~~跳跃 + 空袭~~ ✅、~~传送~~ ✅、
   ~~bot 搜空袭 / 传送~~ ✅、~~bot 学会跳 + 评估位置~~ ✅、~~量位置价值、定 λ~~ ✅、
   ~~同伤害排序并换边复测~~ ✅、~~把固定角度基线接入 GitHub Actions~~ ✅、
   ~~落水距离对照~~ ✅、~~撮合规则配置~~ ✅、~~录像自带内容~~ ✅、
   ~~撮合录像归档~~ ✅、~~开发窗口回放~~ ✅、~~武器数值文本配置~~ ✅、
   ~~托管 bot 前奏开关~~ ✅、~~对手应着（一层，默认关）~~ ✅、~~绳索（第一版）~~ ✅、
   ~~剧本里甩一次绳~~ ✅、~~推送并在远端验证~~ ✅（`0352cdc`，GitHub Actions 全绿）、
   ~~bot 学会用绳索（做成前奏，默认关）~~ ✅（2026-12-14 稍晚；`55e5ba9` 推送后 GitHub Actions
   全绿）。
   用户已同意继续按交接顺序推进。

**欠下的验证**（"先快速开发、验证靠后"时期留下的）：

- 经济 / 结算 / 等级分 / 装饰物（清单在 `README.md`「经济 → 待验证」）：PG 测试只在 CI 跑；
  ~~§20.10 的配对验证（拆掉机制必须变红）没有为经济做~~ ✅ 2026-12-21（`scripts/econ-pairs.sh`，13 条全红，见 §5）；~~`apid` 的 HTTP 层没有测试~~ ✅
  2026-12-18（`hosts/apid/main_test.go`，假的经济库，本机跑，见 §5）；~~matchd → apid →
  roomd 端到端结算链路没有测试~~ ✅ 2026-12-18 有了（`hosts/matchd/settle_test.go`，见 §5；
  真 apid + PG 那一条第 43 次运行在 CI 里过了；2026-12-18 起本机 `scripts/pg-local.sh` 也跑）；~~没有走 battled 的版本~~ ✅ 2026-12-21
  （`TestBattledSettlementReachesTheDatabase`，本机绿、三处变异红，CI 等下一次推送）；**econ-pairs 在 CI 里那一步还没真跑过**
  （第 71 次运行红在它前面那一步；清库 2026-12-21 起用 `scripts/pgreset.go`，不再依赖 `psql`；GitLab 那份也接上了，
  那边跑没跑过还没看过）。对账和标 aborted（2026-12-18）：PG 那四条
  （`TestRunningBattles`、`TestReconciledBattleSettlesOnce`、`TestReconcileSettlesAStuckBattleFromItsReplay`、
  `TestAbortedBattlePaysNothing`）和迁移 `006` 第 48 次运行在 CI 里过了（第 47 次红在 SQL 少引号，已修），
  本机 `scripts/pg-local.sh` 也跑；定时跑的接线 `TestReconcileLoopSettlesAndAbortsStuckBattles` 本机绿、CI 第 50 次
  运行红在接线（已修，等下一次推送），每轮的耗时没量。账号存储那两条 PG 变异还没有在本机的 PG 上跑过。
- bot（清单在 `README.md`「位置价值 → 待验证」）：同伤害排序还可以量其他权重和水位 452。
  两条闸
  （数淹死、抬高水面）和"墙后"那条闸的变异验证。~~`bot-seat --preludes` 在 CI runner 上的
  耗时~~ ✅ 2026-12-14 在 GitHub 的 Linux runner 上量到一次（第 39 条 48 / 47 ms、思考后落后
  23 / 23 tick）；~~GitHub Actions 的基线步骤~~ ✅ 同一次跑过（16 胜 0 负）。qemu 下的耗时没量。
  对手应着（清单在 `README.md`「对手的应着 → 待验证」）：粗网格（1,024 局）和默认网格
  （每格 512 局）上量过胜负，默认网格上胜场基本对半；"细网格上增幅为什么小"只是一个
  解释，没有逐局核对；离线量具的耗时只在本机量过（约 0.2–0.3 秒一次），联机 bot 在
  Linux runner 上的一次决策最长 83 / 78 ms（闸表第 41 条）；它的非空性只钉"至少搜过
  一次回击"；那条手搭场景的闸只做过"把 `reply` 关掉就红"的变异。
- 绳索（2026-12-14，清单在 `README.md`「绳索 → 待验证」）：~~`tests/rope.rs` 的 9 条没有做
  变异验证~~ ✅ 2026-12-22（`scripts/rope-mutations.sh` V1–V5 + R1–R11，只有 R6 没抓住）；wasm 那一列现在经 golden 剧本的回合 4 跑一次绳索（钩住、沿直线拉、身体撞上
  停住），但**落空、拉过去之后的落地伤害、一回合第二根绳被拒**这三条仍然只在
  `cargo test` 里跑过；~~为剧本里那根绳加的 `golden_covers_the_rope` 和改过的
  `the_script_actually_does_something` 没有做变异验证~~ ✅ 2026-12-22（`scripts/rope-mutations.sh` V1–V5：
  拉的速度、绳上不受重力、撞停后落地伤害从停处算、一回合一次 —— 四条全红，红在 `tests/rope.rs` 对应的那几条；
  V5 钩住了不发 `RopeAttached` —— `golden_covers_the_rope` 和 `tests/rope.rs` 里数事件的 7 条一起红；
  `the_script_actually_does_something` 没有单独的变异，它钉的是 golden 哈希，改了物理闸表就红）；
  手感数值（`rope_len = 320`、`rope_speed = 4`）是占位；sim-dev 里那条绳没有在窗口里
  实际甩过。~~C# 桥改了镜像字段名之后没有重新编译~~ ✅ 2026-12-14 在 GitHub Actions 的
  Windows 列上重新编译并跑完 900 tick，哈希 `0x2ac4c55ea3739a9a`。
- bot 用绳索（2026-12-14，清单在 `README.md`「绳索（默认关）→ 待验证」）：
  ~~三条闸没有做变异验证~~ ✅ 2026-12-15（两种写错没有闸抓得住：落点不去重、探路不计节点；
  "预算在绳索那一层用完时整遍作废"没试）；随机地图上的样本小（粗网格每格 64 局、默认网格每格
  256 局，一共甩了 66 次绳；2026-12-18 又三跑 192 局、43 次，那一跑没有对照组，见上面），
  "在噪声里"只是说没有看到差别；~~默认网格上、和应着一起开都没有量~~ ✅ 2026-12-14 每格
  256 局，同样在噪声里；~~`bot-seat --rope` 没有闸表条目，联机里一次都没有
  真甩过，`roomd` / `matchd` 没有对应的开关~~ ✅ 2026-12-15 第 42 条（见上面）；联机那一侧只
  看得见"选了绳索"，"钩住了"只有手搭场景的闸在验；第 42 条的地图是挑过的，搜索 / 武器表 /
  评分一变就要重新挑；~~它在 qemu 下、远端 runner 上的耗时还没量~~ ✅ 远端 runner 上量到一次
  （第 18 轮：93 / 91 ms、思考后落后 41 / 41 tick，见 §3），qemu 下仍然没量；
  ~~这一刀之后没有单独跑 release 那一遍的测试~~
  ✅ CI 上 release 那一遍是绿的（`55e5ba9`），没有逐条去看。
- 托管 bot 默认开着前奏和应着（2026-12-18）：~~`roomd` / `matchd` 的 `-bot-reply` 默认值没有定~~
  ✅ 用户定了（开，见 §5）；~~`-bot-preludes` 的默认值没有动~~ ✅ 同一天也定了（开，见 §5）。
  ~~库的默认值 `BotConfig::reply` 和它一起的默认预算（11,488）没有动~~ ✅ 同一天也改成开了
  （见 §5）。还欠的：~~绳索 + 应着联机里没有闸（第 42 条显式关了应着）~~ ✅ 2026-12-22（第 47 条，见 §5 开头）；qemu / 慢机器上默认
  配置的耗时没量；~~默认配置对"只站着打"的托管 bot 的胜负没有量~~ ✅ 2026-12-22（`--foe-preludes off`，见 §5 开头）；库默认开着应着之后对
  `--vs old`、对只开前奏的 bot 在默认网格上的胜负没有重量。
- "甩了绳就不开火"（2026-12-15）：~~它那条闸没有做变异验证~~ ✅ 同一天（两种写错抓住了；
  ~~"站着不动也弃权"没有闸抓得住~~（2026-12-18 有了：深坑那条闸，变异 M9 红））；联机里只验了
  "加上它之后第 42 条还是绿的"，~~没见过
  `passes ≥ 1` 的联机对局~~ ✅ 2026-12-22（闸表第 46 条，挑过的图上 `passes 1`，见 §5 开头）；~~"站着不动、没有炮值得开时也结束
  回合"没有量过对基线的胜负~~ ✅ 2026-12-15 量过，逐项相同（见下面"数'被墙封死'的位置"
  那一条）；~~整张闸表没有为它重跑~~ ✅ CI 第 18 轮 42 条全过。
- 数"被墙封死"的位置（2026-12-15，`bot-match --walled`）：~~只数了 bot 对 bot 的局，没有数
  对基线的局~~ ✅ 同一天补数了对基线的四跑（合计 2,648 次决策里 0 次）；**对手是人时没有数**
  （没有人的局可打）；粗网格上"怎么都打不到"的位置（13 + 2–4 次）没有逐个看过是什么样子
  （默认网格上那一跑是 0 次）；~~`driver::reach` / `turn_starts` 只有那两条测试盯着，没有做
  变异验证~~（2026-12-22：`scripts/bot-mutations.sh` M38–M40，三条全红 —— 三问的顺序、荡那一问、绳索那一问；`turn_starts`
  只是逐回合调 `reach`，没有单独的变异）；它不改任何着法，整张闸表本机没有为它重跑，推送之后 CI 第 20 轮 42 条全过。
- "站着不动也弃权"对基线的胜负（2026-12-15）：~~没有量过~~ ✅ 量过了，逐项相同（见 §5）；
  ~~要不要改成也结束回合是用户的决定~~（2026-12-18 用户定了：改，见 §5）；对手是会搜索的
  bot 时改完重量了（两边都是新的着法：经典图 34 : 30 不变、赢家 64 局全同）；默认网格上
  没有重跑；对手是人时没有量。
- 绳索第二版（2026-12-15，荡、松手；清单在 `README.md`「绳索（第二版）→ 待验证」）：
  ~~`tests/rope.rs` 的 14 条没有做变异验证~~ ✅ 2026-12-21：`scripts/rope-mutations.sh` R1–R11，10 条红，
  ~~R6（径向分量那一句）全绿、没闸抓住~~（2026-12-22 补 `a_swing_keeps_no_speed_that_stretches_the_rope`：
  荡的每一刻 `v·n` 正常 ≤ 334、变异下 524,606，阈值取重力的 1/4；R1–R11 现在全红）；golden 剧本里那根绳不荡、不松手（**加不了**：
  那一段在 Settling 阶段，方向键不被接受），**wasm 那两列
  一次都没跑过 `Worm::swing`**；`rope_pump = 0.04` 是占位手感值，没有在 sim-dev 的窗口里
  荡过一次（窗口里不需要新按键：挂着时按住 ← / → 是荡，再按一次空格是松手）；~~bot 还不会
  荡、不会松手~~ ✅（2026-12-16 会了，见 §5）；确定性四件里只有闸表跑过的那几样（`sim-check` /
  `wazero-ffi` 的 golden 行、`mixed` 两种构建、`roomd -sizes`）有数，`wazero-check` 单独那一遍
  没有跑。
- bot 学会荡、松手（2026-12-16；清单在 `README.md`「绳索（默认关）→ 待验证」）：~~新闸
  `letting_go_of_the_rope_carries_the_worm_across_a_gap_it_cannot_jump_over` 没有做变异验证~~（2026-12-17
  做了：荡的牌不搜、松手那一帧不发都红在 `swings == 1`；`arrive` 里绳断了不作废那条全绿，没有闸抓得住）；按住
  方向键的 4 张牌没有场景验过（手搭的水沟里都落水），随机地图上被选中的荡没分牌数；
  ~~`driver::reach` 只探不荡的绳（"只有荡才过得去"的位置没有数过）~~（2026-12-17 数过：0，见 §5）；
  默认网格和 `--rope --reply`
  没有重量；第 42 条（wasm + `bot-seat --rope`）那一局里 bot 选没选荡的牌没有看，所以
  **wasm 那两列跑没跑过 `Worm::swing` 仍然不知道**。
- 钢梁（2026-12-16；清单在 `README.md`「钢梁 → 待验证」）：~~`tests/girder.rs` 的 11 条没有做变异验证~~
  （2026-12-17 做了 15 条，全红）；~~sim-dev 里画小方块那一条没有做变异验证~~（2026-12-18 做了 8 条，
  7 条红；虚线画成实线那条原本全绿，加了一句断言之后红）；~~golden 剧本里没有钢梁，wasm 那两列一次都没跑过
  `fire_girder`~~（2026-12-17 起剧本的回合 7 铺一根，每一格都跑；铺不下去的那几条路 —— 压虫子、
  出界、碰到水、根数用完 —— 仍然只在 `cargo test` 里）；**没有人在 `sim-dev` 的窗口里实际放过一次**（预览框、余量小方块、标题栏的
  `girders 2/3` 和按键 `8` / `9` 只写了、没在真窗口里看过；碰水的虚线框也只在测试里验过）；
  数值（够得到 160 像素、长 31、厚 5）是占位手感值；每队 3 根也是占位，没打过一局看够不够；
  `sim_girder_rect` 这个 FFI 导出只验了"存在、`roomd -sizes` 数得进去"，没有宿主调过它
  （`sim-dev` 直接调的 Rust 函数）。
- 数桥位（2026-12-17；清单在 `README.md`「钢梁 → 待验证」）：~~新加的两条测试没有做变异验证~~
  （2026-12-18 做了 17 条：14 条红；3 条全绿的只多花时间；"不问桥也算问过""报告里两个数对调"这两条
  原本漏掉，补了闸）；
  只试横放、只试虫子周围那一圈、~~只在粗网格上（没有 `--fine`）~~（2026-12-18 默认网格上量了：
  1,381 次里 45 次"铺完更狠"、3.3%）；不算对手在钢梁那一回合的回击；
  钢梁当盾牌 / 封顶没有量；对手是人时没有数；它不改任何着法，整张闸表本机没有为它重跑。
- 分牌数一数、删按住方向键的四张（2026-12-17；清单在 `README.md`「荡 + 松手 → 跳过的」）：
  ~~新加的三条测试没有做变异验证~~（2026-12-17：分牌记账那条红在 `[1, 0, …]` 对 `[0, 0, 0, 1, …]`；
  `swing_card` 不看 `grip` 只有单元测试抓住）；~~删牌之后闸表没有重跑~~（推送之后 CI 第 32 轮 42 条全过，
  第 42 条 41 / 35 ms、`ropes c0=2 c1=0`）；对手是人时没有数；默认网格上没有分牌数；
  `Prelude::Swing` 按住方向键的那几帧
  现在没有任何场景会走到。
- 数一数只有荡才过得去的位置（2026-12-17；清单在 `README.md`「荡 + 松手 → 跳过的」）：~~新加的两条
  测试只做过一次临时的变异（把荡强行开着 → 红在 1 ≠ 0），没有正式的变异验证~~（2026-12-17 做了：三条
  变异都红在 `Nothing` 对 `OnlyBySwing`；`search_size` 少算荡的牌原本全绿，新加
  `search_size_pays_for_the_swing_cards` 之后红）；~~`--fine` 上没有量~~（2026-12-18：默认网格
  四跑 1,381 次里 `swing-only` 0 次）；
  对手是人时没有数；闸表本机没有为它重跑（不改着法）；`BotConfig::swings` 只在 `reach` 里关过，
  `bot-seat` / `bot-match` 没有暴露开关。
- 钟摆地形、按住方向键的四张加回来（2026-12-17；清单在 `README.md`「荡 + 松手 → 钟摆」）：新闸做了
  七处变异（松手 tick 88 → 72、按住方向键的四张不探、按住方向键那一帧不发、松手后方向键不松开、`reach`
  第三问等于第二问、`hits` 不传 `swings`、记账记在第 0 张），~~雨檐拿掉一级、关着绳索那半条会不会红
  没有试~~（2026-12-18 试了九种拿法：雨檐哪一级都不是前提，全拿掉也全绿；拿掉 B 头上的顶篷，关着
  绳索那半句红，B 掉 100 血）；~~`--fine` 上没有量~~（2026-12-18：默认网格四跑里按住方向键的
  四张还是 0 次）；
  对手是人时没有数；闸表本机没有为它重跑（着法没变）；基线站在屋里能不能反打柱子上的虫子没有量。

## 6. 踩过的坑（别再踩一遍）

1. **`rtk` hook 会改写命令输出。** `cargo clippy` 会被缩成一行摘要，`grep error` 数出 0 而
   clippy 其实失败了（一个有 clippy 错误的提交因此被推上去过）。验证类命令一律
   `rtk proxy <cmd>` 并看退出码。`curl` 的输出同理。（只在装了这个 hook 的工具里有。）
2. **Windows 上 Go 的 `os/exec` 跑不起没有 `.exe` 的二进制**（`CreateProcess` 自己补
   `.exe`）。闸表里的 Go 二进制都带 `$EXE`。
3. **bash heredoc 里的 `\n` 会被吃掉**，Python 补丁脚本里写 Go 的 `"...\n"` 会变成真换行。
   多行补丁写成文件再跑，或者用编辑工具。
4. **Windows 上 Python 读 stdin 用系统代码页**，JSON 里有中文就解坏。用
   `sys.stdin.buffer.read().decode('utf-8')`。
5. **服务启动后不要 `sleep 1` 等它**：机器一忙就撞"连接被拒绝"。闸表有 `wait_http`。
6. **GitHub 的 `macos-14` 已下线**，那一格曾经每次 1 秒被取消、矩阵被 skipped（skipped
   不是红的）。现在是 `macos-latest`。
7. **`bot-seat` 按想之前的 tick 盖戳会被 `BadStamp`**：已修成想完先 `poll`、从最新许诺往后盖。
8. **PostgreSQL**：CI 里是 postgres:17 的容器；开发机上 2026-12-18 起用 `scripts/pg-local.sh` 起一个
   便携版的 17（之前不装，PG 测试本机跳过）。两边都设 `PG_REQUIRED=1`，缺席判失败。PG 只在 CI 里跑
   的那段时间推上去过一条少引号的 SQL（第 47 次运行，§3）。CI 结果要用存好的 GitHub 凭据读 API（token 写进 `mktemp` 的
   `curl -K` 配置、不进 argv、不打印、用完删）。本机没有 `gh`；匿名读 API 会很快撞限额
   （按 IP 计）。2026-12-14 的做法：`printf 'protocol=https\nhost=github.com\n\n' | git credential fill`
   拿到推送用的那个凭据，`password=` 那一行只写进 mktemp 配置里的
   `header = "Authorization: Bearer …"`；先读 `/actions/runs?per_page=…` 找到本次推送的
   运行，再读 `/actions/runs/<id>/jobs`，每个作业的日志在 `/actions/jobs/<id>/logs`
   —— 它重定向到一个短期签名的地址，那一跳不带凭据。作业日志过一段时间就取不到了
   （`BlobNotFound`），要查就趁早。
9. **改了 sim 之后跑闸表前，wasm 和原生 release 两样都要重编**（`room-check` / `bot-seat`）。
   只重编 wasm 的话，`mixed` 起的一串闸全红，日志里是 `Hello says behavior=<旧哈希>` +
   `BehaviorSkew` —— 看起来像协议坏了，其实是二进制旧了。
10. **闸表跑的时候别同时编译 / 跑 release 测试。** 机器一忙，一个本该合法的帧会晚到、
    被 `BadStamp` 拒掉，`stamp-tick` 这种"只该拒一帧"的闸就红（`rejects=2`、哈希不是
    golden）。看到 `rejects` 比预期多一帧，先怀疑负载，在空机器上重跑。
11. **bot 的默认预算必须盖得住默认网格**（加武器网格就涨）。写死的预算会让后几把
    武器根本不被搜、而什么都不红 —— 现在有测试钉着。
12. **变异验证要读失败的那一行，不能只看"变红了"。** 把位置项换成 `0 // MUTATION`
    得到的是一个编译错误（E0689，字面量类型不明），不是红 —— 写成 `0i32` 才是真的红。
    另外闸表在跑的时候**不要改 `scripts/roomd-gates.sh`**：bash 是边读边执行的。
13. **Python 补丁脚本里的 `\\n` / 行尾反斜杠不可靠**（heredoc 转义层层叠加）：改 Rust
    字符串表这种带 `\n\` 的文本用编辑工具，逐处改。
14. **规则表里 `water_y = 0` 是合法的，意思是"没有水"**，不是一条水面。内容校验不会拒它；
    `bot-match --water-y` 自己拒绝 0。别假设 0 会被校验挡住。
15. **跑过 `cargo fmt` 之后文件就变了。** 用"整段原文 → 新文本"的方式编辑之前重新读一遍
    文件，别照着格式化之前的内容拼原文。
16. **`crates/loc` 的中文译文里不用半角双引号**，用「」。每条消息的占位符（`{0}` / `{1}`）
    在两种语言里要出现同样多次，有测试钉着；加新消息时把它加进那个测试的列表。
17. **`wazero-check` 加载的不是 `sim_ffi.wasm`**，是 `wasm32-wasip1` 目标下的 `sim-check.wasm`。
    改了 sim 之后只重编 `sim-ffi` 的话，`wazero-ffi` 全绿而 `wazero-check` 报三格
    `DIFFERS`（wasm 那一侧是**旧哈希**）—— 看起来像 wasm 和原生不一致，其实是那一个
    二进制旧了。两个 wasm 都要重编（§3 里那两行）。
18. **`wazero-check` 比的原生那一侧是 `target/release/sim-check.exe`**，而 §3 里的
    `cargo run -p sim-check` 编的是 **debug** 那一份。改了 golden 之后只跑那一行的话，
    `wazero-check` 报三格 `DIFFERS`（`native=旧哈希 wasm=新哈希`）—— 看起来像 wasm 和原生
    不一致，其实是 release 那个二进制旧了。`cargo build --release -p sim-check` 再跑
    （CI 里本来就有这一行）。
19. **闸表里不要写死席位号。** 两个客户端同时排队时，撮合器按到达顺序分席位，谁先到不一定
    （第 29 条实测 49 局里 2 局反过来）。第 29 条曾写死 `bot 1`，反过来的一局就红在
    "did not enable preludes" 上，而 CI 日志里只有那一行 —— `ok` 的那行失败时不打印，
    `$WORK` 退出时删掉，CI 也不上传产物 —— 看起来像 bot 没开前奏。现在它从房间日志的
    `seat N abandoned` 行取席位号，失败时把整个对局日志打出来。要复现这种时序问题：
    把那一条闸单独抽出来循环跑（本机的 `target/hv/g29.sh` 是从闸表里拼出来的，
    `RUNS=` 定次数、`PORT_BASE=` 定起始端口，可以并行几份加负载），跑完保留 `$WORK`。
20. **bot 那几条闸偶发 `Reject BadStamp`（本机，2026-12-15 见到 3 次）。** 签名：房间里
    `Reject BadStamp to seat N` 连着三行（一次决策的三帧）、同一个时间戳，那个 bot 退出码 1
    （`FAIL  the server rejected a message: BadStamp`），服务端收场那行是 `rejects=3`，闸红在
    "exited 1" 和 "diverged=0 rejects=0" 上。bot 盖的戳是它最后一次拿到的 `upto + 60`，
    要被拒，服务端得在收到那一帧之前又确认了 60 个 tick（480 Hz 下 125 ms）—— 也就是这台
    机器上哪个进程停了这么久（第 18 条有一次两个 bot 同时被拒，更像服务端或整机停顿）。
    今天：整表 1 次红在第 18 条，第 18 条单独循环 50 局红 1 局，变异跑里 1 次；同一份代码
    重跑就绿。GitHub Actions 17 轮没见过。见到时先把那一条单独重跑（`target/hv/g18.sh`），
    连着红再查；不要把它当成 bot 逻辑的 bug 去改戳。
21. **闸表半路被杀掉之后，它起的进程不会跟着死。** 2026-12-15 在票据闸之前停掉了一遍闸表，
    下一遍红在 `ticketed` / `ticket-takeover`（两席都是 `Reject BadTicket`，`only 0 of 2 seats
    were ready within 2m0s`），再下一遍红在第 39 条（`roomd` 的 `listen … bind: Only one usage of
    each socket address`）—— 都是上一遍留下的 `gated` / `roomd`（还包在 `timeout` 里）占着端口、
    用旧钥匙签票。签名：失败都集中在某一两局、别的闸全绿、客户端的拒绝发生在握手。重跑之前
    先把 `roomd` / `gated` / `matchd` / `apid` / `roomcli` / `bot-seat` / `room-check` 和
    `timeout.exe` 全部杀干净（`tasklist` + `taskkill //F //PID`），再跑整表；不要去改闸表。
22. **用 `sed` 换 golden 哈希时会连历史记录一起换。** 2026-12-16 换 `0xd0c2a225e4a2e119` →
    `0x7f41785cfe055599` 时，`README.md` 里绳索第二版那一段记"当时的 golden"的两处也被换了
    （那一段写的是 2026-12-15 的事实，不该改），已改回。文档里的哈希分两种：**当前值**（示例
    输出、闸表的 `GOLDEN=`、`sim-check` 的文档注释）要跟着换；**历史记录**（`golden.rs` 的历史表、
    各刀说明里"golden → …"的那一句）不动。换完 `git diff` 逐处看一遍。
23. **从 `reserved` 里拿字节给 `State` 的新字段时，`hash.rs` 的分段边界是手算的。** 2026-12-16
    钢梁限量那一刀加了 `girders_used`（8 字节）、把 `RESERVED_BYTES` 减了 8，`state.rs` 和
    `determinism.rs` 里的布局等式都改对了，但 `hash.rs` 的 `RESERVED_END` 没加那 8 个字节：
    `terrain` 段从 `reserved` 的最后 8 字节开始。`segments_cover_state_exactly`（只查单调、盖满）
    和 `state_has_no_implicit_padding` 都是绿的，`replay.rs` 里钉住的 `M0_TERRAIN_HASH` 红了。
    症状是"改了内容、地形段哈希却变了"。从 `reserved` 拿字节的那一刀，`grep RESERVED_BYTES`
    出来的每一处都要看一遍（§4）。
24. **GitHub 的 runner 紧张时，一个作业会被取消而且没有日志。** 2026-12-16 第 28 次运行：
    整轮排队约 10 分钟才开跑，Apple 作业等了 16 分钟后 `cancelled`，下载它的日志得到
    `BlobNotFound`（它没在 runner 上跑过），依赖它的矩阵作业 `skipped`，其余 6 个作业全绿。
    这不是代码的问题。处理办法是**重跑失败作业**（`POST actions/runs/<id>/rerun-failed-jobs`，
    `target/hv/ci-rerun.sh <run-id>`，同一运行号的第 2 次尝试）—— 这是一次写 API，要用户
    点头；只读的轮询 / 下载日志不需要。区分办法：作业 `cancelled` + 日志 blob 不存在 =
    runner 的问题；作业 `failure` + 日志里有 `error` = 代码的问题。
25. **闸表跑完最后那句 `rm: cannot remove … roomd.exe: Device or resource busy` 不是闸红。**
   `scripts/roomd-gates.sh` 退出时删自己的临时目录，Windows 上 `roomd.exe` 偶尔还没退干净，
   删不掉就报这一句（2026-12-18 本机见到一次）。看的是它前面那行 `42 gates passed`；残留的
   `/tmp/tmp.XXXXXXXXXX` 里只剩一个 `roomd.exe`，确认没有 `roomd` 进程之后手动删掉。
26. **测试里起的 goroutine 若用着 `t.Cleanup` 会关的东西（sim 实例），测试返回前要等它退出。**
   `TestBattleAbortCountsOnce` 第一版 `go loopbackClient(...)` 没等：`done` 只说明服务端那一半收场了，客户端还在 wasm 里
   跑自己的一步，`t.Cleanup` 就 `Instance.Close`（写 `in.mod`），`Instance.fn` 同时读它 —— `-race` 报 DATA RACE
   （CI 第 74 次运行；本机 `-count=40` 才撞到 1 次，所以"本机没报"不算数）。结果放进带缓冲的 channel，返回前等它。
27. **Windows 上给子进程发不了 SIGTERM；这类测试在本机用 WSL 跑。** WSL 里装了一份 Go（`~/sdk/go`，2026-12-21，用户目录，
   不碰 Windows 那份）：`wsl -e bash -lc 'export PATH=$HOME/sdk/go/bin:$PATH GOFLAGS=-buildvcs=false
   GOMODCACHE=/mnt/c/Users/xingyin/go/pkg/mod; cd /mnt/g/Game && go test ./hosts/battled -run …'`（模块缓存指向 Windows 的，
   不用再下载；在 drvfs 上第一次编译要两三分钟）。那边没有 bot-seat（Rust 编的 Linux 二进制），`requireBots` 的测试在 WSL 里
   跳过；变异脚本也是这么调的（`target/hv/mut-signal.py`）。
28. **`XAUTOCLAIM` 的消费者失败了要让开，不然它会一直把同一条任务再认领。** 认领会把那条任务的"闲置了多久"清零，
    别的 worker 就看不到它闲置满 claim-after；两个 worker 的轮询周期一样时相位锁死，窗口只有几毫秒（2026-12-21，
    `hosts/botworker`，本机 86 秒才换手、第一次跑 90 秒都没换到）。拉不起 bot 的 worker 之后让开一个 claim-after
    再回去读。写这类"换手"的测试要断言**多久之内**换到手，不能只断言"最终"：不让开的那个变异在本机是绿的（86 秒，
    在 90 秒的期限之内）。
29. **变异"绿了但慢了很多"也是抓到了，前提是测试量了时间。** 同上：`waitUntilWithin` 给等待带上自己的期限；
    `target/hv/mut-handoff.py` 第一次跑 `no-back-off` 那条报的是 GREEN 85.9 秒 —— 看一眼耗时才发现它是红的。
30. **"等一个 WaitGroup 数到零"的每一步都要有上限，哪怕上面已经有了一个。** `drain` 等局收场有宽限（30 秒），
    可叫停之后又无限期等 `live.Wait()` —— 局打完了、结算卡在 `http.DefaultClient`（没有超时）上的，`roomCancel`
    碰不到它，进程就挂到被杀。两层都要有头：POST 自己带超时（`settleTimeout`），等的那一段也带（再一个宽限）。
    修之前那条进程级测试红在"battled is stuck in shutdown"（24 秒），不是编译错、不是偶发 —— 这种"一直不退"
    的红最值得先写。
31. **测试正文和 cleanup 不要抢同一个退出通道。** matchd 收场的第一版 `startTracked` 让正文 `<-exited` 读退出状态、
    cleanup 也 `<-exited` 等进程收尸 —— 正文读完那一个值之后 cleanup 就永远等第二个，整条测试卡到 `-timeout`
    （5 分钟），goroutine 的栈里只看得到 cleanup。现在正文读 `exited`（带值），cleanup 等 `gone`（`Wait` 之后关上）。
    另：`go test` 的 `--- FAIL` 那一行要等 cleanup 跑完才打，所以"只有 panic、看不到失败原因"多半是 cleanup 卡住了。
32. **变异体先要能编译，"红"必须是那条测试按预期原因红。** `mut-gate-timeout.py` 第一版把 `return (&http.Client{…}).Do(req)`
    换成裸的 `http.DefaultClient.Do(req)`，编译失败（`missing return`）—— 脚本按"exit≠0 且测试名 + 预期原因"判，所以没把它
    算成红，但多跑了一轮。写变异时替换串要带上整条语句（`return …`），判红永远看测试名 + 原因，不看退出码。
    同一天第二条：删掉 `math.Min(…, 1)` 那一行让 `math` 成了没用的 import，也是编译失败 —— 变异体删代码时要看它有没有
    把某个 import 一起删成孤儿。
33. **`runtime/metrics` 的 `/cpu/classes/*` 在 Windows 上一直是 0。** 键存在（`metrics.All()` 列得出）、`Read` 不报错，
    值就是不动 —— 第一版 `cpuLoad` 的"真烧满每个核"测试读到 0‰ 才发现。进程的 CPU 时间要问操作系统：Unix 用
    `syscall.Getrusage(RUSAGE_SELF)`，Windows 用 `golang.org/x/sys/windows.GetProcessTimes`（`Filetime` 的字段叫
    `LowDateTime` / `HighDateTime`，100 纳秒单位）。`go mod tidy` 会把 x/sys 从 `// indirect` 变成直接依赖。
    同一天还白跑了一轮补丁：替换串里的"就是这样用的"被我写成"就是这样使用的"，断言不过、提示又是 GBK 控制台上的乱码，
    看起来像编码问题 —— 其实不是（Python 的源码按 UTF-8 解码，heredoc 里的中文字面量没问题），是抄错了一个词。
    下次先用 Read 原样复制。
34. **测试里"拿一个空端口"不要一个一个"听一下 :0、关掉、还回去"，给出去过的号也不要再给。** 连着要两个的时候
    Linux 内核会把刚关掉的那个号再发一次 —— CI 第 91 次运行里 battled 的 game 和 control 都是 45177（`bind: address
    already in use`），红的是 "battled's control port never answered"，看起来像被测的东西坏了，其实和那一刀的改动无关。
    第一版"一批一起绑着、给一个关一个"也不够（第 94 次运行：第 77 次又拿到给过的号 35091，botworker 的 battled 同样撞上）。
    中间一版是 `testutil.FreePort`（给过的号记着、再发回来就不要；2026-12-21 删了 —— 下面的解法覆盖了它的全部用处）。Windows 上
    复现不出来（这里的内核不连着发同一个号），所以别拿本机绿当证据；靠内核的事要像当时的 `TestFreePortRefusesARepeatedOffer`
    那样把内核换成假的来验。
    用了它也还会撞（第 119 次运行）：给出去的号在 roomd 去听之前被别的连接（同一测试里几十个客户端的临时端口）
    当源端口占了，`bind: address already in use`。真正的解法是让 roomd / battled 自己听 `:0` 再把端口报出来 ——
    **roomd 和 battled 两半 2026-12-21 都做了**（各自的 `-addr-file`，matchd `-room-ports 0` 默认；读的那一半是
    `testutil.ReadAddrFile`；见 §5「房间的端口让内核挑」），gated / apid / matchd 的 HTTP 端口同一天也做了（`-addr-file` 一行
    `http=`，测试用 `chain.startHTTP`；见 §5「HTTP 端口也让内核挑」）—— 仓库里现在没有一处"先拿端口"，新加宿主 / 测试也照这个来
    （子进程听 `:0`、写 `-addr-file`、父进程 `ReadAddrFile`），不要把 FreePort 加回来；见到 `never opened` + `address already in use`
    先当这个处理，不是被测的东西坏了。
35. **"谁的回合"只问 sim（`turn.accepts_from(seat)`），不要从回合号推。** 槽位是按队伍交错的（`team_of(slot) = slot % 4`），
    活虫都在的时候看起来是"奇数回合 = 席位 0、偶数 = 席位 1"，但一只虫子死了（轰进水、炸掉）之后 `advance_turn` 跳过它的槽位，
    同一个席位会连着打两三个回合（2026-12-21 bot 对打 seed 7：席位 0 打了第 1–3 回合）。按奇偶写的宿主逻辑在那一局起就喂错了席位，
    而且症状是"对手不动了"，不是报错。`Thinker` 和 `HotSeat.Poll` 都是每个 tick 问一遍 `accepts_from`。
36. **CI 的 C# 桥冒烟只编三个文件。** `scripts/unity-bridge-smoke.ps1` 交给 csc 的只有 `unity/Assets/BoomSquad/SimNative.cs`、
    `SimMatch.cs`、`unity/Tests/SimBridgeSmoke.cs`（`/warnaserror+`），别的文件不编 —— `SimNative.cs` 的 DllImport 签名里引用的
    类型必须在这三个文件里。第 125 次运行 Windows 列红在 `CS0246: BotDecision`（放在了 BotSeat.cs 里），而本机的 Go 测试
    （`TestCSharp*`）和手编都带着 BotSeat.cs，本机全绿。给 P/Invoke 加类型之后按这三个文件编一遍（`08dc32c`）：
    `csc /nologo /platform:x64 /warnaserror+ /out:target/hv/ci-smoke/SimBridgeSmoke.exe <那三个文件>` 再跑一次（1000 tick）。

## 7. 和用户合作的方式

- 用户用中文交流；程序的用户可见输出是英文 + `loc` 表里的中文
- **推送不用问**（2026-12-20 用户说"以后直接推送，不要问我"，替换掉原来的"每次推送都要用户点头"）：
  一刀的提交做完就 `git push origin main`，后台轮询 CI，结果记进 §3。**重跑 CI 作业仍然每次都要用户
  点头**（§6 第 8 条）。如果新的工作环境允许写入 `.git`，本地提交可以直接做在 `main`。接手先保留和检查现有的未提交工作。
- 用户希望连续开发、少停下来问：一整刀做完实现、测试、文档和本地提交后继续推进。
  已同意按交接顺序持续开发。客户端或发布这类需要另定范围的大方向仍单独讨论。
- 现阶段"先快速开发、验证靠后"：编译 + 现有测试 + 最少量新测试 + 提交；跳过的验证写进
  提交信息和 README 的「待验证」清单，**不要声称验证过没验证的东西**
- 回复先说结论，再给数；哪些验证做了、哪些跳过了要分开写
- 每做完一刀，更新这份文档的 §5 和 `README.md` 里对应的小节
- 提交标题是中文（"bot：…"、"闸表：…"）。提交信息末尾的署名跟着所用的工具走 ——
  用 Claude Code 时是下面这段；换别的工具，用它自己要求的署名：
  ```
  Generated with [Claude Code](https://claude.ai/code)
  via [Happy](https://happy.engineering)

  Co-Authored-By: Claude <noreply@anthropic.com>
  Co-Authored-By: Happy <yesreply@happy.engineering>
  ```
- 远端：`origin` = GitHub（公开仓库 theflavoroflife/boom-squad），`gitlab` = 老的公司
  GitLab（保留，不再主推）

## 8. 接下来可以做的（用户还没选）

**bot 方向的下一刀**（都不碰 `sim`，golden 不变）：

1. **评估托管前奏成本**：服务已支持显式开启。2026-12-14 在 GitHub 的 Linux runner 上
   量到一次（第 39 条：两席最大决策耗时 48 / 47 ms、思考后最多落后 23 / 23 tick），和本机
   同一个量级。要不要把它改成默认开是用户的决定；数据只有 runner 上的一个样本。
2. ~~对手应着~~ ✅（`BotConfig::reply`，默认关；`bot-match` 上量出来是正的，见 §5）。
   接下来值得做的两步，按顺序：(a) ~~在默认网格上量~~ ✅（`bot-match --fine`：方向一样、
   净伤害的增幅只有粗网格上的三分之一到七成，一次决策 0.2–0.3 秒）；
   (b) ~~给 `bot-seat` 加 `--reply`~~ ✅（`roomd -bot-reply`、`matchd -bot-reply`、
   `BOT_REPLY=1`；闸表第 41 条，本机 41 条全过）；
   (c) 再定默认值和默认预算（`search_size` 默认配置开着应着是 11,488；联机的 bot 用的是
   粗网格，那张网格上应着量出来是 560 : 464，一次决策从 988 次推演涨到平均约 2,200 次，
   本机最长 83 ms）。Linux runner 上第 41 条是 83 / 78 ms（第 39 条 48 / 47 ms），
   和本机同一个量级。~~要不要让托管 bot 默认开着应着是用户的决定~~ ✅（2026-12-18 用户定了：
   开。`roomd` / `matchd` 的 `-bot-reply` 默认改成开，闸表第 28 / 29 条分别验默认值和"关掉"
   都传到了子进程，见 §5）；~~托管 bot 的**前奏**（`-bot-preludes`，默认关）要不要改成默认
   开~~ ✅（同一天稍后用户定了：开，第 28 / 29 / 39 条验，见 §5）；~~库的默认值
   `BotConfig::reply`（和它一起的默认预算 11,488）要不要也改成开~~ ✅（同一天用户定了：开，
   预算 11,488，`bot-match` 跟着它，见 §5）。这一条没有剩的了。想时间的数：前奏 + 应着
   一次决策最长约 83 ms，480 Hz 下提前量 60 tick 会被吃掉 35 tick（60 Hz 的房间里是 5 tick）；
   绳索 + 应着是 116 ms、53 tick。
   ~~两项一起开着量位置价值~~ ✅（和应着一起开：岛屿图上亏得少了，−832 → −217，
   没有翻正；位置价值继续默认关）。剩下那一部分为什么亏没有逐局看。
3. ~~绳索~~ ✅ 第一版（2026-12-14，见 §5 和 `README.md`「绳索」）。做成了**瞄准 + 力度**的
   绳索，没有用 `InputFrame.x/y`（角度和力度条已经表达了"朝哪、够多远"）；`x/y` 仍留给
   真正需要一个点的道具。接着可以做的：(a) ~~bot 学会用绳索~~ ✅（2026-12-14：手搭的
   深坑、水中小岛两个场景里量到它有用；做成了**前奏**，因为不结束回合的候选在只算伤害的
   分数里永远是 0。默认关，随机地图上量不出差别，见 §5）；(b) ~~让 golden 剧本里出现一次甩绳~~
   ✅（2026-12-14：回合 4 甩一次绳，时间线没动，`TURNS` / `REJOIN_AT` / `CMP_AT` 都不用
   重新量，见 §5）；(c) ~~第二版的手感：荡、松手~~ ✅（2026-12-15：按住方向键是荡、
   松开是绳继续收、再按开火是松手；`rope_pump = 0.04` 是占位手感值，没在窗口里试过，
   见 §5）；(d) 绳索前奏剩下可做的：~~闸表里加一局
   `bot-seat --rope` 和 `roomd` / `matchd` 的 `-bot-rope`~~ ✅（2026-12-15：闸表第 42 条
   `bot-rope`，地图是挑过的；`roomd -bot-rope`、`matchd -bot-rope`、`BOT_ROPE=1`；见 §5）；
   ~~在默认网格上、和应着一起量~~ ✅（2026-12-14：和粗网格一样在噪声里；2026-12-18 应着默认开
   之后又量了一遍，按图拆开看了胜负为什么看不出差别，见 §5）；
   ~~"甩了绳就不开火"的着法~~ ✅（2026-12-15：动过之后没有炮值得开就发 `EndTurn`，见 §5）；
   ~~数一数随机地图上"被墙封死"的位置有多常见~~ ✅（2026-12-15：`bot-match --walled`，
   1,401 次决策里 0 次"只有绳索才打得到"，开关默认关着不用改，见 §5）。绳索在随机地图上
   只剩"换个地方打得更多"这一种用处；~~bot 学会荡过去、松手落到打得到的位置~~ ✅（2026-12-16：
   `Prelude::Swing` + 8 张固定的牌，手搭的水沟里过得了沟；随机地图上绳索决策里约一半是荡，
   多 7% 的推演，胜负仍在噪声里，见 §5）。剩下可做的：(f) ~~按住方向键的那 4 张牌没有场景验过，
   随机地图上被选中的荡没分牌数~~ ✅（2026-12-17：`bot-match` 收场多一行 `swings` 按牌记账，
   512 局 33 次荡全是"拉着拉着松手"的四张，按住方向键的四张删了，四跑逐局相同，见 §5）；
   ~~(f2) 钟摆地形（钩点在落地上方）有的那天，把按住方向键的牌加回来~~ ✅（2026-12-17：手搭了
   钟摆场景，四张加回来、`SWINGS` 回到 8 张；随机地图上四跑逐局相同、四张仍 0 次被选中，见 §5）；(g) ~~`driver::reach` 只探不荡的绳，
   "只有荡才过得去"的位置有多常见没有数~~ ✅（2026-12-17：这条前提记错了，`reach` 一直连荡的牌
   一起探；拆成两问分开记账之后四跑 1,551 次决策里 `swing-only` 和 `rope-only` 都是 0，见 §5）；
   ~~(h) 新闸的变异验证~~ ✅（2026-12-17：`bot-mutations.sh` M10–M20、新脚本 `sim-mutations.sh` G1–G15；
   没抓住的两条记在 §5，`search_size` 那条补了一道闸）；~~(h2) 把变异验证剩下的做完（数桥位那两条、
   sim-dev 里的小方块、钟摆的雨檐）~~ ✅（2026-12-18：M21–M37、新脚本 `sim-dev-mutations.sh` H1–H8、
   钟摆场景九种拿法；原本漏掉的两条补了闸，见 §5）；
   (e) ~~一个由用户定的小决定：bot 站着不动、没有炮值得开时要不要也结束回合（现在只管
   "动过之后"）~~ ✅（2026-12-18 用户定了：改。一行条件、一条闸、变异 M9 红；对基线 256 局
   逐局相同，闸表本机 42 条全过，见 §5）。
4. **钢梁的后续**（钢梁 2026-12-16 做了、每队限量同一天做了，见 §5；(b)(d) 碰 `sim` 或剧本，其余不碰）：
   (a) 在 `sim-dev` 窗口里实际放一次（按 `8` / `9` 选，瞄准 + 力度定落点，有预览框）——
   目前只在测试里放过；(b) ~~golden 剧本里加一次钢梁，让 wasm 那两列也跑一遍 `fire_girder`~~
   （已做，2026-12-17：回合 7 在头顶铺一根，`M0_TICKS` 1000，golden `0xfafc2545691994d2`，
   见 §5）；(c) ~~每队限量几根~~（已做：`fuse` = 每队几根，默认 3，`State.girders_used`
   记用掉的）；(c2) ~~让宿主看得见剩余根数~~（已做：`RenderView` 尾巴多了 `girder_limit` /
   `girders_left`，三个宿主镜像一起改，sim-dev 画小方块 + 标题栏；见 §5）；
   (d) ~~钢梁和水的关系~~（已做：碰到水就铺不下，和出界同一条规则，见 §5）；
   (e) ~~`tests/girder.rs` 的变异验证（11 条）~~ ✅（2026-12-17，`scripts/sim-mutations.sh` 15 条全红，见 §5）；(f) ~~数一数随机地图上"铺一座桥之后打得更多"的
   位置有多常见~~ ✅（2026-12-17：`bot-match --bridged`，1,551 次决策里 100 次（6.4%）"铺完更狠"、
   "原本打不到"只有 1 次，见 §5）；~~(f2) 同一件事换到默认网格上再量一遍~~ ✅（2026-12-18：
   `--bridged --fine` 四跑 1,381 次决策里 45 次（3.3%）"铺完更狠"、`swing-only` 0 次，见 §5）。
   **bot 学会用钢梁**按这个数先不做：钢梁要用掉一整个回合，
   要做的话是两回合的账（这一回合铺、下一回合打，对手中间还有一炮），不是一条前奏；入口是
   `driver::bridged`。用户要是想做，先定一个问题：量法里不算对手的回击，值不值一个回合要不要
   量一遍再说；(g) 手感数值（够得到 160 像素、长 31、厚 5、
   每队 3 根）是占位。

**更大的几块**（§5「还没开发的」）：Unity 客户端（C# 那一半 —— 登录 / 排队 / 握手 / 锁步 / 自报哈希 ——
2026-12-21 有了，见 §5「Unity 客户端联机（第一版）」；每帧 `Pump` 的主循环形状同日也有了，见 §5「Unity 主循环接法」；重连那一半同日也有了，见 §5「C# 重连」；MonoBehaviour 的壳同日写好了，见 §5「Unity 场景里的壳」，看录像的入口（`replayFile`）同日也有了，热座（本地一局用键盘打，`hotSeat`；对手的回合自动结束；对手默认是原生库里的 bot，2026-12-21 稍晚）也有了 —— 但都没在编辑器里跑过；
场景文件 2026-12-22 有了（`Scenes/HotSeat.unity`，见 §5），还差在编辑器里真的按一次 Play）、
Steam 客户端拿票、服务端剩下的几处简化版换成
正式版（多房间 battle 2026-12-18 / 20、bot 走 Redis Stream 和撮合队列放进 Redis 2026-12-20、`StartBattle` 的 gRPC
2026-12-21 有了；几个 battle 进程到了地址表 + 按负载挑，2026-12-21 起也看整机的 CPU（Windows / Linux；gRPC 的 `ListRooms` 同日稍后也带了 `load`）；battled 的优雅收场 2026-12-21 有了）。

**早先记下的零散入口**：

- **调手感**（用户说放最后）：`content/rules-example.txt` 的格式就是调手感的入口 ——
  `roomd -rules` 换一份规则文件就能对比，不用重编。占位值：`KNOCK_PER_HP`、`BOUNCE_KEEP`、
  `CLUSTER_FAN`（最后这个还在代码里，没进规则表）
- **武器数值文本配置**：`-rules` 文件支持 `weapon.<槽位>.<字段>`。热座也可用
  `sim-dev --rules`，重开和重放校验复用启动时的内容。字段见 README。
- **录像版本归档**：默认内容录像用容器版本 1，自定义内容录像用版本 2，后者自带
  320 字节的内容。`matchd -record-dir` 归档完成的对局，`sim-dev --replay` 提供
   开发窗口回放，支持前后跳转 5 秒和 1 / 2 / 4 倍速。向后跳转从开局按录像重跑，
   分批推进以保持窗口响应。Unity 场景里填 `replayFile` 也能放（2026-12-21，`47ba797`，只编过）。~~按录像选择历史模拟器版本仍需实现~~
   ✅ 2026-12-22 第一刀：`roomcli -replay -archive DIR` 按头部偏移 8 的 `SIM_VERSION` 挑 `DIR/sim_ffi-v<N>.wasm`
   （`worms/simarchive.go`，`scripts/sim-archive.sh` 存档；三条路本机都走过，见 §5）。Unity 那一侧同日也有了
   （`Replay.SelectArchive` + `BOOM_SQUAD_SIM_DIR` → `SetDllDirectory`，`scripts/unity-plugin.ps1 -Archive` 存
   `target/sim-archive-unity/v<N>/`；编辑器里只能放当前版本，见 §5）。`sim-dev --replay` 没有归档可挑（一个二进制一个版本），但它把话说全了（哪两版、`git checkout` 到哪、
   或者用 `roomcli -replay -archive`）。**还没做的**：归档里今天只有 v3，"旧版放旧录像"要等下一次升版本。

- **对账的后续**（2026-12-18 对账找 running 对局、没录像的标 `aborted`、定时跑 `-reconcile-every` 都做了，
  见 §5）：~~aborted 的局怎么告诉玩家（没有通知系统）~~ ✅（2026-12-21：不推、让玩家拉，`GET /v1/matches`，见 §5「战绩接口」）；上线时隔多久对一次账、要不要默认开。
  ~~`-reconcile-abort` 要不要默认开~~ ✅ 用户定了：默认关（见 §5）。
- ~~**matchd 按地图 / 模式选内容**~~ ✅：`-map-seed random -map-kinds 0,1` 每局换图、按种类挑；`-map-seed <hex>` 和 `-rules` 一起指定则适用于同一撮合器的所有房间。
- ~~**把戴着的装饰物带进房间**~~ ✅（2026-12-21，`48e2302`：拉的模式，`GET /v1/battle/roster`，三个客户端都能拿到名册，见 §5）。
  (a) ~~**录像里带上每个席位开局戴的**~~ ✅（2026-12-21，`4a7fbb1`：容器版本 3，三家读者都认，见 §5）。接着的一刀：
  (b) ~~**Unity 场景里按 `RosterSeat.Worn` 给对手的虫子戴装饰物**~~ ✅ 第一版（2026-12-21，`2161a21`：几何体不是贴图，
  `WormDrawer.SetWorn`，只编过没在编辑器里跑过，见 §5）；~~场景里"看录像"的入口~~ ✅（2026-12-21，`47ba797`：`replayFile`，
  帽子按 `Replay.Worn` 戴，只编过，见 §5）；~~Unity 场景里的热座（本地一局用键盘打）~~ ✅（2026-12-21，`ca3de4e`：
  `HotSeat.cs` + Runner 的 `hotSeat`，映射有冒烟核对，编辑器里没按过一个键，见 §5）；~~热座里对手是 bot~~ ✅（2026-12-21，
  `370022d`：`bot::seat::Thinker` + `sim_bot_*` + `BotSeat`，冒烟 `-hotseat-bot` / `-opponent bot` 核对，只编过，见 §5）；~~想的
  0.2–0.3 秒放到线程上~~ ✅（2026-12-21，`2f0d3c5：`wants_think` + `BotSeat.BeginThink / Poll`，想的时候 sim 不走、画面照刷，
  两遍逐字节一样，见 §5）。还差的：换成贴图 —— 归 M6 的 UI。~~开发窗口（minifb）里把对手戴的画出来~~ ✅（2026-12-21，
  `f9ee4bb`：形状，`draw::Worn`，见 §5）。
- **窗口里的商店界面**（M6 的 UI；控制台里 `--shop` / `--buy` / `--wear` 已有，Unity 的商店界面读 `GET /v1/catalog`、
  `GateClient.Wear / Worn` 已有）
- **欠下的验证**：见 §5

本机验证了两种录像格式。第 38 条闸删掉源文件后复放到 `0xa05b4a39e402e6dd`，
验证录像所存的火箭伤害为 24，并拒绝了缺少内容块的文件。第 27、40 条用两次独立
启动的撮合进程归档和回放两场 1 号房对局。开发窗口此前用真实自定义规则录像跑完
900 tick，两种格式都做了逐 tick 回放测试。桌面回放按键还未做实机验证。
交接前 Rust 测试 203 项通过、2 项忽略，格式、Clippy、Go 静态检查和 Go 测试
通过。上一轮的原生和两条 WASM 路径 900 tick 基准一致。本机的 PostgreSQL
用例依赖 `PG_TEST_URL`；远端 CI 和 PostgreSQL 测试 2026-12-14 在 `0352cdc` 上通过（§3）。

## 9. 换模型 / 换工具要知道的

- **这台开发机**：Windows 10。当前工具默认 PowerShell，`scripts/*.sh` 需要 Git Bash。
  实测 Git Bash 是 `D:\Program Files\Git\bin\bash.exe`。系统的 `bash.exe` 走 WSL，
  这次会话访问 WSL 被拒。默认 Go 构建缓存不可写时，把 `GOCACHE` 指到仓库的
  `target/go-build` 后再跑 `go vet ./...` 和 `go test ./...`。
- **工具链**（2026-12-10 实测）：Go 1.25.7；rustc 1.99.1，装了 `x86_64-pc-windows-msvc`、
  `wasm32-unknown-unknown`、`wasm32-wasip1` 三个目标；Python 3.14；Node 24。
  没有 PostgreSQL、没有 `gh`、没有 `tokei` / `cloc`。
- **`rtk` 只在 Claude Code 里自动生效**（一个 hook 把每条命令改写成 `rtk <cmd>`）。
  别的工具里没有它，直接跑原命令；在 Claude Code 里验证类命令要写 `rtk proxy <cmd>`
  （§6 第 1 条）。
- **Claude Code 的"记忆"目录别的模型读不到。** 里面只有三条，都已经写进这份文档：
  `rtk` 会藏 clippy 的错误（§6 第 1 条）、连续开发（§7）、先快后验（§7）。
- **行尾**：仓库里存的是 LF；Windows 上 `git add` 时的
  "LF will be replaced by CRLF" 警告无害。
- **新接手的基线**：读 `README.md` 的「跑起来」，确认 Git 状态，运行 `cargo test` 和
  `WORMS_REQUIRE_WASM=1 go test ./...`。按 §8 选择当前任务范围内的下一项。
