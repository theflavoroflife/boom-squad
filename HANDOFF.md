# 交接文档（给接手的人 / 模型）

> 写于 2026-11-30，同日更新到 `53e2274` 之后。**先读这一份，再读 `README.md`（怎么跑）、`OVERVIEW.md`（当前设计的
> 权威说明）、`ARCHITECTURE.md`（推理过程与落选方案）。** 这份文档只讲：现在做到哪、
> 怎么安全地往下做、哪些坑已经踩过。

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
| `crates/sim-ffi` | sim 的 C ABI（编成 wasm 给 Go 服务端用） | Rust |
| `crates/sim-dev` | 开发窗口（minifb）：热座 / `--connect` / `--match` / `--islands` | Rust |
| `crates/sim-check` | 确定性矩阵的一格 | Rust |
| `crates/roomnet` | 锁步客户端协议 + `room-check`（原生客户端）+ 排队 / 登录（std-only HTTP） | Rust |
| `crates/bot`、`crates/bot-seat` | rollout 搜索 bot；`bot-seat` 是坐在一个席位上的 bot 进程 | Rust |
| `crates/loc` | 用户可见文字（en / zh） | Rust |
| `core/` | 房间宿主（无游戏逻辑）：连接、票据验证、放弃判定 | Go |
| `worms/` | 本游戏的房间逻辑（锁步、录像） | Go |
| `hosts/roomd` | 一局一个房间进程（wazero 跑 wasm sim）+ botworker + 结算上报 | Go |
| `hosts/roomcli` | 无头客户端 + 全部证伪开关 | Go |
| `hosts/gated` | 身份：签 Ed25519 票据；`-dev` 或 `-db`（账号模式）；平台 `dev` / `steam` | Go |
| `hosts/matchd` | 撮合：排队、凑局、填 bot、开房间、记 battle_record | Go |
| `hosts/apid` | 经济服务：钱包、购买、装饰物、结算、等级分 | Go |
| `svc/pgschema` | **全部** PG 表的唯一迁移序列（`schema/00N_*.sql`，嵌进二进制） | Go + SQL |
| `svc/econ` | 经济库（只有 PG 实现） | Go |
| `content/` | 内容文件（装饰物 id 表，**只许追加**；规则文件示例 `rules-example.txt`） | 文本 |
| `scripts/` | `roomd-gates.sh`（39 条联机闸）、`dev-match.sh`、`append-only.sh`、`matrix.sh` | bash |

依赖方向：`core/ ← worms/ ← hosts/`，`core` 不许 import 游戏逻辑（CI 检查）。
数据流：`match → battle → api`，battle 从不回头问 match（OVERVIEW §2）。

## 3. 怎么验证一次改动（按改动类型）

```bash
# Rust —— clippy 一定要用 rtk proxy + 退出码，见 §6 第 1 条
rtk proxy cargo fmt --all -- --check
rtk proxy cargo clippy --all-targets --workspace -- -D warnings ; echo $?
rtk proxy cargo test --workspace --exclude sim-dev

# Go
go vet ./... && go test ./...

# 动了 sim 的任何东西：确定性三件套（必须先重编 wasm）
cargo build --release -p sim-ffi --target wasm32-unknown-unknown
cargo build --release -p roomnet -p bot-seat
cargo run -p sim-check            # 原生
go run ./hosts/wazero-check       # wasm vs 原生
go run ./hosts/wazero-ffi -v      # 经 FFI；看 "golden m0" 那一行
go run ./hosts/roomd -sizes       # Go 侧协议镜像 vs sim 尺寸

# 动了联机 / 服务的任何东西：闸表（本机约 4.5 分钟）
bash scripts/roomd-gates.sh       # 最后一行必须是 "39 gates passed"
```

**提交之前先读闸表的结果。** 有一次把"跑闸表"和"提交"串在一条命令里，闸表红了
提交照样进去了，提交信息还写着全绿（没推送，已 amend）。

## 4. 改了物理 / 内容之后：golden 哈希

`crates/sim/tests/determinism.rs::golden_replay_matches` 会红，并打印新哈希。**这是特性。**
确认行为变化是有意的，然后：

1. 改 `crates/sim/src/golden.rs` 的 `M0_HASH`，并在它上面的历史表里**加一行**写为什么变
2. 动了武器表或规则表：`tests/replay.rs` 会打印新的内容指纹（十进制），转成十六进制改
   `M0_WEAPONS_HASH`
3. 改 `scripts/roomd-gates.sh` 的 `GOLDEN=`，以及 `crates/sim-check/src/main.rs` 的文档注释
4. golden 时间线测试（`tests/turn.rs::golden_timeline_is_what_the_comment_claims`）红了的话：
   **重新量**，确认新时间线仍覆盖那些路径，再改；回合边界（169 / 245 / 384 / 455 / 815）
   一变，闸表里 `TURNS` / `REJOIN_AT` / `CMP_AT` 都要重新确认
5. 跑 §3 的确定性三件套 + 闸表

当前值：`M0_HASH = 0x5ff25e9b7c0b34c6`，内容指纹 `0x27c31ef82f829d7f`，
`State` = 531,504 B，`SIM_VERSION = 3`（`Welcome` 带内容，360 B），FFI 导出 60 个。

**改了协议（`Welcome` / `Hello` 等载荷）之后**：`SIM_VERSION` 在三个地方 ——
`crates/sim/src/lib.rs`、`worms/msg.go` 的 `SimVersion`、`hosts/wazero-ffi/main.go` 的
`hostSimVersion` —— 一起改；Go 侧的载荷镜像（`worms/msg.go`）和 Rust 侧
（`crates/roomnet/src/wire.rs`）一起改；`roomd -sizes` 和 `wazero-ffi` 会抓漏改的那一边。

## 5. 当前状态（2026-12-10）

**做完的**：M0–M4.5 全部；M5（票据身份、撮合 + 托管编排、账号存储、L1b 经济、对局结算、
等级分 + 战绩、装饰物 bitset）；M6 第一刀的玩法（击退、手雷弹跳、集束炸弹、岛屿地图 + 水、
规则内容块）；M6 第二刀（跳 / 后空翻 = 意图 6，空袭 = 武器槽 5，传送 = 武器槽 6）；内容经 `Welcome` 下发（`roomd -rules`）；`sim-dev` 显示账号；Steam 平台的
服务端。12 格确定性矩阵在 GitHub Actions 上全绿（含 darwin）。

**进行中 / 用户排好的顺序**（用户说"按顺序做，不要轻易停下来"）：

1. ~~内容上传接口~~ ✅（`roomd -rules`，内容经 `Welcome` 下发，`SIM_VERSION` = 3）
2. ~~客户端界面~~ ✅ 只读部分：`sim-dev --match --name` 显示钱包 / 等级分 / 装饰物和一局的差值
   （窗口里买东西、换装饰物没做；本机没 PG 跑不起 apid，所以没在本机真看到过）
3. ~~Steam 登录平台~~ ✅ 服务端那一半：`gated -steam-key -steam-appid`，只在假 Steam API 上测过；
   客户端拿票（Steamworks SDK）没接。真测要用户给 App ID 和发行商 Web API key
4. 调手感（用户明确说放最后）
5. Steam 用户说"先放一放"；之后选的是玩法：~~跳跃 + 空袭~~ ✅、~~传送~~ ✅。玩法方向还能做的：
   ~~bot 搜空袭 / 传送~~ ✅；~~bot 学会跳 + 评估位置（`BOT-POSITION.md`）~~ ✅；
   ~~量位置价值、定 λ~~ ✅（2026-12-10：**开着不赚，默认改成 λ = 0**，代码留着；
   数在 `BOT-POSITION.md` §8）。**下一刀等用户选。** 候选：① 位置价值换一种形状
   再量（只在伤害相同的候选之间当次序，或者把危险特征改成"离最近的落水点多远"；
   推荐 —— 量具已经有了：`bot-match --foe-position-weight 0`）；② 给 `bot-seat`
   默认开前奏（先在 qemu / CI runner 上量一次决策的耗时）；③ 对手应着（一层
   minimax，`BOT-POSITION.md` §3.3 的 v1）；④ 绳索等需要目标点的道具
   （`InputFrame.x/y` 就是为它们留的）

**欠下的验证**（"先快速开发、验证靠后"时期留下的，清单在 `README.md`「经济 → 待验证」）：
经济 / 结算 / 等级分 / 装饰物的 PG 测试只在 CI 跑；§20.10 的配对验证（拆掉机制必须变红）
没有为经济做；`apid` 的 HTTP 层没有测试；matchd → apid → roomd 端到端结算链路没有测试。
bot 那几刀欠的（清单在 `README.md`「位置价值 → 待验证」）：位置价值换一种形状还亏不亏；
两条新闸（数淹死、抬高水面）的变异；"墙后"那条闸的变异（去掉前奏层）；
`bot-seat --preludes` 在 qemu / CI runner 上的耗时（闸表第 39 条在 CI 上也还没跑过）；
`bot-match --vs old` / `--foe-position-weight` / `--islands` 没有接进 CI（CI 只跑 `cargo test`、
不带这些开关的 `bot-match --seeds 8` 和闸表）。

## 6. 踩过的坑（别再踩一遍）

1. **`rtk` hook 会改写命令输出。** `cargo clippy` 会被缩成一行摘要，`grep error` 数出 0 而
   clippy 其实失败了（一个有 clippy 错误的提交因此被推上去过）。验证类命令一律
   `rtk proxy <cmd>` 并看退出码。`curl` 的输出同理。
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
8. **开发机上没有 PostgreSQL**（用户的决定）。PG 测试本机跳过、CI 里 `PG_REQUIRED=1`
   让缺席判失败。CI 结果要用存好的 GitHub 凭据读 API（token 写进 `mktemp` 的
   `curl -K` 配置、不进 argv、不打印、用完删）。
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

## 7. 和用户合作的方式

- 用户用中文交流；程序的用户可见输出是英文 + `loc` 表里的中文
- **每次推送都要用户点头**（"推送"）。提交可以自己做
- 用户希望连续开发、少停下来问；方向（下一刀做什么）由用户选，给 2–4 个选项并标推荐
- 现阶段"先快速开发、验证靠后"：编译 + 现有测试 + 最少量新测试 + 提交；跳过的验证写进
  提交信息和 README 的「待验证」清单，**不要声称验证过没验证的东西**
- 提交信息末尾：
  ```
  Generated with [Claude Code](https://claude.ai/code)
  via [Happy](https://happy.engineering)

  Co-Authored-By: Claude <noreply@anthropic.com>
  Co-Authored-By: Happy <yesreply@happy.engineering>
  ```
- 远端：`origin` = GitHub（公开仓库 theflavoroflife/boom-squad），`gitlab` = 老的公司
  GitLab（保留，不再主推）

## 8. 接下来可以做的（用户还没选）

- **调手感**（用户说放最后）：`content/rules-example.txt` 的格式就是调手感的入口 ——
  `roomd -rules` 换一份规则文件就能对比，不用重编。占位值：`KNOCK_PER_HP`、`BOUNCE_KEEP`、
  `CLUSTER_FAN`（最后这个还在代码里，没进规则表）
- **武器表的文本格式**：今天只能换规则表；武器表能整块换（`sim_content_set`），但没有人
  写得出那 256 个字节
- **录像自带内容**：用了非默认内容的录像，用默认内容放会被 `ContentHash` 拒
- **matchd 选内容 / 地图**：`matchd -map-seed` 有了，`-rules` 还没有
- **窗口里买东西、换装饰物**（M6 的 UI）
- **Steam 客户端拿票**（Steamworks SDK）
- **欠下的验证**：见 §5
