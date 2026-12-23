# 架构总览（当前状态）

> 这份文档只描述**现在的设计**，不包含推理过程和被推翻的方案。
> 每个决定的理由、代价、反证条件见 `ARCHITECTURE.md`。

---

## 0. 总纲

架构从两条原则派生，其余一切都是推论：

1. **模拟是纯函数。只传输入，不传状态。确定性由编译器和 CI 保证，不靠纪律。**
2. **可审查性优先于开发速度**——在核心玩法路径上。玩法路径之外（渲染、发布、支付）用成熟工具。

第 2 条划出的那条线，就是"Rust sim + Go 服务端"和"Unity 客户端"的分界。

---

## 0.5 当前范围（已定，2026-10-31）

> **先做 PC。Steam 单平台。不做国内手游发行，不做多币种，不做本地化。**

这是整套文档里**最有杠杆的一个决定**，比任何技术选型都重要（§19.4：范围是 2 倍杠杆，技术栈只是 15%）。它一次性砍掉：

| 砍掉 | 去哪了 |
|---|---|
| L1a 身份与社交（账号/好友/成就/排行榜） | **Steamworks** |
| 商店与支付、订单、内购收据校验 | **Steam** |
| 多币种、钱包、流水、背包经济 | **推迟**（§20 已写好，整节标记为 deferred） |
| 实名 / 防沉迷 / 版号 | 不适用 |
| 渠道 SDK（十几家） | 不适用 |
| 本地化 / 多语言 | 推迟（只做英文 + 中文两份字符串表，不上框架）。**已落地的那一半见 §1b**：工具输出默认英文，字符串表在 `crates/loc`，漏译是编译错误 |
| 移动端触屏 UI、IL2CPP AOT、APK/IPA | **推迟**（M0 验收项 ⑤ 随之降级，见 §14） |

**没有被砍掉的是整个核心**：Rust `no_std` sim、确定性锁步、Go + wazero 权威服务端、Unity 壳、录像、bot、地形密度场。这正是预期——核心架构是按「玩法正确性」设计的，不是按「发行范围」设计的。

工时从 65~85 PM 降到 **30~40 PM**。

> 这个决定是可撤销的，而且撤销成本被架构压低了：一份 Rust sim → 三个宿主（§1）。**重开 Q1 的代价是补上被砍掉的那些层，不是重做 sim。**
>
> **2026-12-22 用户重申：推迟可以接受，但手机端不是"永远不做"。** 范围表里"推迟"的意思是"PC / Steam
> 跑通之后再做"，不是砍掉。重开时按 ARCHITECTURE §2.5 留好的路走：sim 编成 iOS staticlib / Android `.so`
> 当 Unity 原生插件，要补的是触屏操作（§14 第 6 条：重新设计，不是移植）、IL2CPP AOT 校验、APK / IPA
> 构建管线（iOS 要 Mac + Apple Developer）。
>
> **2026-12-23 用户定：移动端是接下来的重点。** 上面"在那之前不花时间在移动端上"作废。路还是 §2.5 那一条，
> 顺序是：先把 sim 编成 Android `.so` 并在 Android 上跑过确定性测试（本机有 Android SDK / NDK 28 和模拟器，
> 没有 Unity 编辑器）→ C# 绑定按平台走（Android 加载 `libsim_ffi.so`，iOS 是 `__Internal` 静态链接）→ 触屏操作和
> uGUI 的 HUD → APK（Windows 上能编）/ IPA（要 Mac）。**PC 那一侧 Unity 客户端还没在编辑器里跑过**，这一条没有变，
> 移动端会让它更难查 —— 桌面上先跑通一次仍是第一步。

---

## 1. 技术栈

| 层 | 选型 | 关键约束 |
|---|---|---|
| **模拟（sim）** | Rust，`#![no_std]`，零依赖，Q16.16 定点数 | 纯函数、零浮点、零 I/O、零分配、State 是 Pod 扁平内存；工作内存由宿主提供（`Scratch`，§3.1b） |
| **服务端** | Go + wazero 跑 `sim.wasm` | `CGO_ENABLED=0`；房间 = goroutine + channel；每房间独立 wasm 实例 |
| **客户端** | **Unity（C#）—— 已定，见 §16.6** | **零游戏规则**；只读 `RenderView`、事件流和 `sim_terrain_blit` |
| **开发宿主** | `sim-dev`：Rust + `minifb`（一块像素缓冲 + 键盘） | 玩法迭代全在这里，`cargo run` 两秒一轮 |
| **矩阵宿主** | `sim-check`：Rust，`fn main`，无测试框架 | 一个二进制 = 矩阵的一列（3 格）。**必须是 `fn main`**：wasm 目标没有 `cargo test` 宿主 |
| **矩阵比对** | `hosts/wazero-check`：Go + wazero | 拿 wasm 那一列和原生逐格比；只读 stdout，**不碰 `sim-ffi`** |
| **字符串表** | `loc`：Rust，`no_std`，零依赖 | 工具输出默认英文；漏译是编译错误（§1b）。可编译到 `sim` 能去的任何目标 |
| **bot** | Rust，sim crate 旁边，确定性边界**外** | 前向模拟搜索；输出 Intent，和人类玩家同一个入口 |
| **存储** | PostgreSQL + Redis（双实例） | `redis-routing` 不可丢 / `redis-queue` 可丢 |
| **服务间通信** | **gRPC**（一元 + 双向流）+ Redis Stream 做队列 | protobuf **不进**游戏协议和 sim |
| **队列** | Redis Stream（consumer group + ack + `MAXLEN`） | 封在 `TaskQueue` interface 后面 |
| **分发** | Steam / Google Play / App Store；国内走发行商 | 一份 Rust sim → 三个宿主 |

**语言数：3**（Rust = 规则 / Go = 服务 / C# = 表现）。其中 C# 最浅，但它承载了客户端一半的工作量（UI，§16.6）。

### 1b. 工具输出的语言（已落地，2026-10-31）

**所有用户可见文字默认英文**，字符串表在 `crates/loc`（`no_std`、零依赖）。
`--lang zh` 或 `SIM_LANG=zh` 切中文。这和 §0.5 推迟掉的"产品本地化"不是同一件事：
那件事要走内容表 + 外部文件（策划改文案不该重新编译 Rust），这里管的只是工具。

两条轴都由编译器管，不靠纪律：

| 改动 | 编译器的反应 |
|---|---|
| 加一条消息 | `Msg::strings` 的 match 不穷尽 → 编译失败，直到每种语言都给了译文 |
| 加一种语言 | `LANG_COUNT` 变大 → **每一条**消息的数组字面量长度不对 → 编译失败 |

**不翻译的东西**：CI 和 `hosts/wazero-check` 要 grep 的列名（`cell` / `golden` /
`segment` / `RESULT`）和判定词（`OK` / `PASS` / `FAIL` / `MISMATCH` / `DIFFERS`）。
翻译它们等于**让 CI 的判定依赖 locale** —— 让一个本该永不变的东西依赖一个会变的东西。
测试的断言文案同理：它落在 CI 日志里，所以是写死的英文，不进 `loc`。

---

## 2. 一张图：整体数据流

```
┌─────────────────── 客户端（Unity, C#, 零游戏规则）──────────────────┐
│                                                                     │
│  渲染（地形 R8 纹理 + 精灵）  UI  粒子  音效  相机                    │
│        ▲ RenderView（每帧 1 次 FFI）  ▲ 事件流（TerrainCarved 等）   │
│  ┌─────┴──────────────────────────────┴───────────────────────┐     │
│  │   sim 本地副本（Rust cdylib / iOS staticlib）               │     │
│  │   由下行的 InputFrame 驱动，和服务端逐位一致                  │     │
│  └─────▲──────────────────────────────────────────────────────┘     │
│        │                                                            │
│  输入采集 ──→ Intent（Aim / Power / Fire / Move / UseItem）          │
└────────┬────────────────────────────────────────────────────────────┘
         │  ↑ InputFrame（权威，广播）     ↓ Intent（只有意图，极小）
         │              WebSocket / TCP
         ▼
    ┌─────────┐
    │  gate   │  长连接 · 认证 · 限流 · 重连 · 对游戏协议无知
    └────┬────┘
         │  gRPC 双向流 Tunnel(stream Frame)
         │  Frame = { route_key=roomId, type, payload=不透明字节 }
    ┌────┴─────────────────┬──────────────────┐
    ▼                      ▼                  ▼
┌──────────┐         ┌──────────┐       ┌──────────┐
│ battle 0 │         │ battle 1 │  ···  │ battle N │   每进程数百房间
│ ┌──────┐ │         └──────────┘       └──────────┘   房间 = goroutine
│ │ wasm │ │ ← 每房间一个 wazero 实例（内存沙箱 + 故障隔离）
│ └──────┘ │
└──┬───┬───┘
   │   │
   │   └────── 录像落盘（seed + 输入序列，几 KB）←── 这是持久化真相源
   │
   ├──→ redis-queue: bot 任务流 ──→ ┌───────────┐
   │                                │ botworker │  rollout 搜索（CPU 密集）
   │    ←── Intent 回传 ───────────  └───────────┘
   │
   ├──→ redis-queue: 战局结果流 ──→ ┌─────┐
   │                                │ api │  账号 · 商城 · 排行 · 统计
   └── BattleSpec（开局契约）←────── └──┬──┘
            ▲                          │
       ┌────┴────┐                PostgreSQL
       │  match  │  匹配 · MMR · 组队 · 填 bot 席位
       └─────────┘
```

**数据流是单向的，没有环**：`match → battle → api`。battle 从不回头查询 match 或 api（确定性禁止它依赖外部可变状态）。

---

## 3. sim：唯一的真相

### 3.1 接口

```rust
// 唯一的入口。纯函数：同样的 (State, inputs) 永远产生同样的结果。
pub fn sim_step(s: &mut State, scratch: &mut Scratch,
                inputs: &[InputFrame], out: &mut EventSink);
```

跨 FFI 暴露给 Unity 和 Go 的表面（实现见 `crates/sim-ffi/src/lib.rs`，~180 行，零逻辑）：

```rust
// 尺寸查询：宿主**问**大小，不**知道**大小。这是"`State` 布局可以自由
// 演进"能成立的前提。还有 sim_event_size / sim_rect_size /
// sim_render_view_size / sim_input_frame_size，用途同理
#[no_mangle] pub extern "C" fn sim_state_size() -> u32;
#[no_mangle] pub extern "C" fn sim_scratch_size() -> u32;
#[no_mangle] pub extern "C" fn sim_event_buf_size() -> u32;

#[no_mangle] pub extern "C" fn sim_init(state: *mut u8, spec: *const SimSpec) -> i32;
#[no_mangle] pub extern "C" fn sim_step_ffi(state: *mut u8, scratch: *mut u8,
                                            inputs: *const InputFrame, n: u32,
                                            events: *mut u8) -> i32;
#[no_mangle] pub extern "C" fn sim_hash(state: *const u8) -> u64;
#[no_mangle] pub extern "C" fn sim_hash_segments(state: *const u8, out: *mut u64) -> i32;
#[no_mangle] pub extern "C" fn sim_render_view(state: *const u8, out: *mut u8) -> i32;

/// 把地形的 [x0,x1) × [y0,y1) 行优先紧排地拷进调用方的缓冲区，
/// 返回写入的字节数；装不下就返回 0 且不写（宁可不画，不要画错一半）。
/// 只在 TerrainCarved 事件到达时调用，不是每帧。M1 的一次爆炸 ~2.4 KB。
#[no_mangle] pub extern "C" fn sim_terrain_blit(state: *const u8,
                                                x0: u32, y0: u32, x1: u32, y1: u32,
                                                out: *mut u8, out_len: u32) -> u32;

/// 一条 TerrainCarved 事件 → 要上传的矩形。宿主**不自己算**（§4.1）：
/// 定点取整、圆→外接矩形、裁到场内这三步只有一份实现。
/// 不是 TerrainCarved 的事件给空矩形，于是宿主侧连 kind 分支都不需要
#[no_mangle] pub extern "C" fn sim_carved_rect(ev: *const Event, out: *mut Rect) -> i32;

// golden 场景的常量（sim_golden_ticks / _seed / _map_seed / _hash /
// _script），让宿主开局前能自己回答"我加载的 sim 是我以为的那个吗"——
// 这个问题在 lockstep 里值一局游戏

// 投机模拟（`bot` 的 rollout 搜索 —— 今天唯一的用户，见 §8.5）。撤销日志
// **归宿主所有**，和 `Scratch` 同一条路（§3.1b）：sim 不持有任何可变的
// 全局状态。实现见 §8.2 ③；`sim_undo_size()` 今天是 531,272 字节（`State` + 24）
#[no_mangle] pub extern "C" fn sim_undo_size() -> u32;
#[no_mangle] pub extern "C" fn sim_begin_speculation(state: *const u8, undo: *mut u8) -> i32;
#[no_mangle] pub extern "C" fn sim_step_speculative_ffi(state: *mut u8, scratch: *mut u8,
                                                       inputs: *const u8, n: u32,
                                                       events: *mut u8, undo: *mut u8) -> i32;
#[no_mangle] pub extern "C" fn sim_rollback(state: *mut u8, undo: *mut u8) -> i32;
#[no_mangle] pub extern "C" fn sim_end_speculation(undo: *mut u8) -> i32;
/// 这一段投机实际存下了几块瓦片 —— 让"省了多少"可量，不靠估计
#[no_mangle] pub extern "C" fn sim_undo_tiles_saved(undo: *const u8) -> u32;
```

> **实现记录：草图里的 `sim_begin_speculation(state: *mut u8)` 实现不了。**
> 没有缓冲参数的话，日志只能住在两个地方，两个都不行：
>
> - **住进 `State`**：那会改 `sim_state_size()`、改 `M0_HASH`、改快照路径，
>   并且直接打穿 `statebytes` 那道逐字节的跨语言闸。
> - **住进 `sim` 的全局变量**：`sim` 里不许有全局可变状态，`rejoin` 那道闸
>   存在的全部目的就是抓它。
>
> 所以真正的形状是 `(state, undo)` 两个指针。宿主分配、sim 不持有 ——
> 和 `Scratch` 一模一样。

**为什么有 `sim_terrain_blit`：** 客户端自己跑 sim，所以它手里**有**地形——但 §9.4 的红线禁止 C# 直接读 `State`，而地形 512 KB 不可能每帧塞进 `RenderView`。所以地形需要一条独立的、事件驱动的、按矩形取数的通道。

> **落选：`sim_terrain_ptr`**（直接返回地形在线性内存里的指针，零拷贝）。
> 它会把 `State` 的字段偏移变成跨语言契约，而"`State` 布局可以自由演进"是整个 §3 的立足点。不值得为省一次几 KB 的拷贝去换。

#### 3.1b Scratch：`no_std` 没有堆，工作内存由宿主提供

连通分量分析（悬空判定）需要一个 visited 位图和一个扫线栈。`no_std` 没有 `Vec`，而这些**不能放进 `State`**——否则快照、hash、每房间内存全都为它买单。

```rust
#[repr(C)]
#[derive(Pod, Zeroable)]
pub struct Scratch {
    visited: [u64; TW * TH / 64],   //  64 KB 位图
    spans:   [Span; 8192],          //  ~64 KB 扫线跨段栈
    n_spans: u32,
    _pad:    [u8; 4],
}
```

由宿主（Go / Unity / `sim-dev`）分配一次，每次 `sim_step` 借给 sim。**不进 `State`，不进快照，不进 hash。**

这带来一条新的、必须用机制守的不变量：

> **sim 绝不读取 `scratch` 中自己本次尚未写入的字节。**

违反它，确定性就依赖于宿主交过来的内存初值——而 wazero 的实例池和客户端的堆给出的垃圾值不一样。**这类 bug 能通过现有全部 CI，只在线上偶发不同步。** 守法见 §3.5。

> 即使"悬空坍塌"最终不做（§4.7），`Scratch` 也应当**现在就进签名**。现在是一行；到 M2 之后再加，要动宿主、壳、全部测试和录像容器。而 `Scratch` 一旦存在，之后任何需要工作内存的 sim 特性都不再碰签名。

### 3.2 State

```rust
#[repr(C)]
#[derive(Clone, Copy, bytemuck::Pod, bytemuck::Zeroable)]
pub struct State {
    pub tick:        u32,
    pub rng_state:   u64,          // PRNG 种子就在 State 里，没有外部随机源
    pub phase:       u8,           // TurnPhase
    _pad0:           [u8; 3],      // padding 必须显式写出，否则 Pod derive 失败
    pub active_team: u16,
    pub active_worm: u16,
    pub phase_timer: u32,
    pub wind:        Fx,
    pub worms:       [Worm; 64],
    pub projectiles: [Projectile; 256],
    pub debris:      [Debris; 128],
    pub teams:       [Team; 8],
    pub terrain:     Terrain,      // 密度场，512 KB。分辨率与位深已定（§4.9）
}
```

> **`terrain` 放在最后不是排版，是一条让等式成立的约束。** `Terrain` 的对齐是 1，而它是最后一个字段——这两件事合起来，`size_of::<State>()` 才恰好等于各字段尺寸之和，没有一个隐式填充字节。填充字节的内容是未定义的，而这块内存要被逐字节哈希：**一个隐式填充就是一个会让两台机器算出不同哈希的位置。** `Pod` 的 derive 已经守住了这条，`state_has_no_implicit_padding` 把那个等式写成了人类能读的形式。
>
> 实测 **530,456 B**：地形 524,288 B，其余 6,168 B。这是 M1 落地的那个 `State`——上面这段草稿里的 `worms` / `debris` / `teams` 属于 M2 之后，还没有字段。但结论不会被它们推翻：那三个数组加起来是几十 KB，而地形是 512 KB（§4.9）。

**无指针、无动态容器、无 padding、定容数组。** 这一条性质由 `#[derive(Pod)]` 在编译期证明，它直接换来六件事：

| 免费得到 | 实现 |
|---|---|
| 快照 | `bytemuck::bytes_of(&state)` |
| 校验和 | 对这块字节做 FNV-1a |
| 全量同步 | 发这块内存（RLE 压缩后更小） |
| 断线重连 | 发快照 + 之后的输入帧 |
| 观战 | 同上 |
| wasm 线性内存直通 | Go 侧 `mem.Write(offset, snapshot)` |

### 3.3 事件流：sim 不渲染，它发事件

```rust
pub enum Event {
    WeaponFired { worm: u16, weapon: u16, aim: Fx, power: Fx },
    ProjectileBounced { proj: u16, pos: V2, normal: V2 },
    ExplosionAt { pos: V2, radius: Fx, kind: u8 },
    TerrainCarved { pos: V2, radius: u16 },   // ← 圆心 + 半径，**不是矩形**（§4.1）
    WormDamaged { worm: u16, hp_before: i16, hp_after: i16 },
    WormDied { worm: u16 },
    TurnEnded { next_team: u16, next_worm: u16 },
}
```

> 这里写成带载荷的 Rust enum 是为了读起来清楚。**线上的那个 `Event` 是扁平 `Pod`**：一个 `kind: u8` 加几个定长字段，于是事件缓冲可以整块 `memcpy` 给宿主。`kind` 用 `u8` 而不是 `EventKind`——enum 的 `Pod` 不安全（非法判别式是 UB），而这块内存会被宿主读。解码走一个显式的 `EventKind::from_u8(k) -> Option<_>`，于是"录像里一个坏字节"是一个 `None` 分支，不是一次 `transmute` 的 UB。
>
> `kind` 的**数值永不复用、永不重排**——录像里存着它们（§5.6）。

客户端订阅事件来触发表现（音效、粒子、震屏、纹理更新）。**事件是 sim 的输出，不是 sim 的输入**——它不影响模拟。

所以 `Impact` 和 `TerrainCarved` 是**两件事**，不是一件事的两半：前者是"这里炸了，放个音效"，后者是"这块地形变了，重新上传纹理"。M1 里它们成对出现，但一发没挖到土的空爆只有前者，而一把钻头只有后者。合成一个事件会在加入第二种武器的那天拆开，而那时拆它要动壳。

### 3.4 确定性边界

| 禁止出现在 sim 里 | 谁来守 |
|---|---|
| 浮点超越函数（`sin`/`cos`/`sqrt`/`powf`） | **`#![no_std]`** —— 符号不存在 |
| 浮点四则运算 | `#![deny(clippy::float_arithmetic)]` |
| `Vec` / `HashMap` / `Box` / 任何分配 | `no_std` 无 allocator |
| 哈希表迭代顺序、`DefaultHasher` | `no_std` 无 `HashMap` |
| 系统随机、系统时钟、线程、I/O | `no_std` 无这些接口 |
| 未初始化内存读取 | `#![forbid(unsafe_code)]` |
| 有符号溢出 UB | Rust 无此 UB（debug panic / release 环绕一致） |
| 指针地址参与排序或比较 | State 里没有指针（`Pod` 保证） |

**第二列大半格子写的是 `no_std`。** 一个 crate 属性替掉十条人工纪律。

### 3.5 CI 是免疫系统

```
把 sim 编译成 5 个目标：native-x86_64 / native-arm64 / wasm32 / Android-x86_64 / 带断言的 debug
× 3 种 scratch 预填：0x00 / 0xFF / PRNG
= 15 次运行，同一份录像（seed + 输入序列）
15 个最终 State hash 必须完全相同，否则构建失败
```

两个维度捉的是两类完全不同的 bug：

| 维度 | 捉什么 |
|---|---|
| **5 个目标** | 平台差异：指令选择、整数宽度假设、wasm 语义偏差、手机上的 ABI（Android，2026-12-23 加） |
| **3 种预填** | **读取未初始化 `scratch`**（§3.1b 的不变量）。这是唯一能机制化检出它的办法 |

> 这条测试在的时候，确定性是**被证明的**；它不在的时候，确定性是**你以为的**。

注意：客户端走原生库之后，`wasm32` 目标容易被遗忘——但**服务端的权威 sim 就是它**。必须钉在 CI 里。

#### 3.5b 不同步定位：分段哈希

单个 `sim_hash` 只能告诉你"散了"，不能告诉你"哪儿散了"。在 `Pod` 的扁平 `State` 上，**按字段偏移分段求哈希几乎是免费的**：

```
State 按字段切成 N 段（tick / rng / worms / projectiles / debris / terrain / ...）
每段一个 hash，不同步时二分定位到具体字段
```

这是 OpenRA 的 `[Sync]` + SyncReport 机制在扁平内存上的廉价版本。配套的还有 0 A.D. 式 **rejoin 测试**：中途用 `SnapshotFor(slot)` 加入，之后的 State 必须与原局逐 tick 相同——这正好是 `SnapshotFor` 的正确性判据。两项都应进 §12 的调试工具集。

#### 实现记录（2026-11-01）：rejoin 落地了，而且它抓的东西别的闸都抓不到

分段哈希在 M0 就有了（7 段，`sim::hash::SEGMENT_NAMES`）。rejoin 这半边现在也有了，两侧各一份：

| 在哪 | 做什么 |
|---|---|
| `crates/sim/tests/rejoin.rs` | 5 条用例：飞行中接入、回合交界接入、无输入回合中途接入、**剧本里每条输入前一 tick 各接入一次**、以及"接入方不许重放已经发生过的事件" |
| `hosts/wazero-ffi` 的 `rejoin` 那一行 | 同一件事，但在 wasm 里：`State` 的字节搬进第二个实例，配一块**敌意 scratch**（prng 垃圾，模拟实例池残留），逐 tick 逐字节比 |

**没有 `SnapshotFor(slot)`。** 快照就是 `State` 的那串字节 —— 扁平 `Pod` 的第三次付息（§2.2：快照、FFI、rejoin）。等有了"只给某个席位看的快照"（战争迷雾之类）才需要那个函数，而本品类没有迷雾。

##### 它为什么不是一条多余的检查

这件事用注入 bug 验证过。注入的隐藏状态**从 tick 0 跑起时完全无副作用**：

```rust
if s.tick == 0 { scratch.n_spans = 0xABCD; }              // 留个记号
else if scratch.n_spans != 0xABCD { /* 扰动 turn.power */ } // 没记号才扰动
```

结果：`M0_HASH` **一位没变**、三种 `scratch` 预填全部一致、跑两遍逐字节相同 —— **整个 12 格矩阵全绿**，只有 rejoin 变红（并指出 tick 163、`turn` 段）。

换句话说：这类 bug 能通过除 rejoin 之外的全部确定性验收。而它真实的两个出场时刻都太晚 —— 服务端实例池复用的那一局，和玩家中途重连的那一局。

##### 宿主侧那一份不是重复

静态变量、wasm global、模块静态数据区、wazero 实例池里上一局的残留 —— 这些藏身处**只存在于真实宿主里**。`cargo test` 那一份抓不到它们，而 §3.5 的整条教训就是"只被 `cargo test` 覆盖的路径从来没在 wasm 上跑过"。

顺带一个小闸：失败报告里的分段名是**问出来的**（`sim_segment_name`），不是宿主存一份。理由和事件 kind 名同一条（§14 的 M2 记录）：一个专门用来定位 bug 的工具指向错误的字段，比没有这个工具更糟。那个函数只在失败路径上被用到，所以 `names` 那一行在每次正常运行里也把 7 个分段名逐个问一遍 —— 一条只在出事时才第一次执行的代码，出事那天才会发现它自己是坏的。

### 3.6 时间模型

- **60 Hz 固定 tick。`tick` 是 sim 里唯一的时钟**，没有 `deltaTime`
- 回合阶段（瞄准、选武器）服务端 **不需要 step** —— 没有输入就没有状态变化
- 结算阶段（弹道飞行、爆炸、碎块落地）才连续 step，直到静止或超时
- 这个特性是服务端 CPU 成本极低的根本原因：**一局 20 分钟的对战，真正需要模拟的时间只有几十秒**

#### 修正（M2 实现记录）：第二条是错的 —— 瞄准阶段**必须** step

上面第二条写的时候，回合里确实没有任何随时间变化的东西。M2 加了回合状态机之后它不成立了：

| 瞄准阶段里在走的东西 | 在哪 |
|---|---|
| 回合倒计时 | `Turn::phase_ticks`，到 `SimSpec::turn_ticks` 就超时换手 |
| 虫子走路 | `Move` 是**持续状态**（`Turn::walk`），按住方向键期间每 tick 都在动 |
| 虫子下落 | 走到悬崖边会掉下去，而掉下去可能摔死（`DEATH_FALL`） |

所以正确的说法是：

> **没有输入 ≠ 没有状态变化。** 回合本身就是一个随 tick 推进的状态机 ——
> 不 step 的那一局会永远停在第一个人的瞄准阶段。

成本那一条**结论不变，但理由换了**：瞄准阶段每 tick 的工作量是"给至多 16 只虫子各走一步 + 一个计数器 +1"，和结算阶段的弹道子步不在一个量级。省下来的不是 step 本身，是**子步**（§4.5）。一局 20 分钟仍然只有几十秒的重活。

这件事值得写下来，因为它的症状**不是崩溃**：一个只在结算阶段 step 的宿主能完整地打完一发炮弹，然后永远卡住 —— 而那看起来像"回合状态机写错了"，不像"宿主少调了 step"。`Turn::accepts_from` 那个 FFI 查询（`sim_accepts_input`）就是为了让壳不需要自己回答这个问题。

### 3.7 定点数学：自己写 `Fx`，不用 `fixed`，不用 `cordic`

sim 里一共只需要四样数学：四则运算、`sqrt`、`sin`/`cos`、以及比较。已核实（2026-10-31）的现成方案和结论：

| crate | 版本 | 状态 | 结论 |
|---|---|---|---|
| [`fixed`](https://docs.rs/fixed/latest/fixed) | 1.31.0 | `no_std` 默认开；依赖 `az`/`bytemuck`/`typenum`/`half`；MSRV **1.93**；**完全不提供超越函数**（文档原话：no algebraic / no trigonometric / no other transcendental） | **落选** |
| [`cordic`](https://docs.rs/cordic/latest/cordic/) | **0.1.5** | 依赖 `fixed ^1`；提供 sin/cos/tan/asin/acos/atan/atan2/sqrt/exp（无 ln）；纯定点无浮点；**未声明误差界**；文档覆盖率 54% | **落选** |

两者都落选，但理由完全不同。

#### `cordic` 落选：pre-1.0 依赖进确定性边界，等于把 golden 录像的寿命交给别人

`cordic` 是 0.1.x，且**没有声明误差界**。它一旦在 0.1.6 里改了迭代次数或收敛常数——这对一个 pre-1.0 crate 是完全正常的事——**全部 golden 录像当场失效**。而 §16.1 和 §17.7 把 golden 录像列为「永久保留的最重要资产」。

> 一个 patch 版本号的提升，不该有能力作废三年的行为基线。

替代方案便宜得不像话：**sin/cos 用查表。**

```rust
/// 1024 项 × Q16.16 = 4 KB。build.rs 生成，作为 const 数组签进仓库。
/// 瞄准角本来就是离散的（准星按步进移动），表的分辨率不是妥协。
static SIN: [Fx; 1024] = include!("sin_table.rs");

pub fn sin(a: Angle) -> Fx { SIN[(a.0 & 1023) as usize] }
pub fn cos(a: Angle) -> Fx { SIN[((a.0 + 256) & 1023) as usize] }
```

关键的不是它快（它确实比 CORDIC 快），而是：

> **表不是 sin 的近似，表就是 sin 在这个 sim 里的定义。**

于是「精度够不够」这个问题消失了——没有被逼近的对象。配套的只有一条：**表一旦签进仓库就不再改**，由 CI 断言它的内容哈希固定。这又是一次把纪律换成机制。

`sqrt` 更简单：**`u32::isqrt` / `u64::isqrt` 在 `core` 里**（Rust 1.84+），整数平方根的定义唯一、逐位精确、无依赖。零浮点 ≠ 没有数学函数。

剩下的 `atan2`：**sim 不需要它。** 它只用在「把瞄准方向显示成角度」和「法线转角度」，两件事都在表现层，用 C# 的 `float` 做没问题。确认一下这条——如果哪天 sim 真的需要 atan2（例如某个制导武器），正确做法仍然是查表（二维粗表 + 线性插值），不是引入 CORDIC。

#### `fixed` 落选：它把溢出行为做成了调用点的选择，而这里需要它是类型的性质

`fixed` 本身质量没问题。但 Q16.16 自己写只有约 200 行，而自写买到三样它给不了的：

**① 饱和是类型的唯一行为，不是调用点的选择。** 用 `fixed` 要记得写 `Saturating<I16F16>`；忘了，就落回 Rust 默认的「debug panic / release 环绕」。

> **debug 和 release 的算术行为不同，本身就是一类确定性 bug：CI 的 debug 目标过了，线上 release 不同步。**

自写的 `Fx` 让 `Mul` **本身就是**饱和的，于是 debug 和 release 在构造上恒等，没有「忘记」这回事。

**② 除零不 trap。** 定义 `Fx::div(a, 0) = sign(a) * Fx::MAX`。理由直接连着 §11 内容数据化：武器参数是 JSON 且支持热重载，**一个策划在配置里填了 0，应该得到一发飞得很怪的炮弹，而不是一个掉线的房间**。算术全函数化 = sim 不会因为数值问题 trap。

**③ 只有想要的运算存在。** `Fx` 没有 `powf`、没有 `exp`、没有隐式 `f32` 转换，于是**没人能调用它们**。这比任何 lint 都强——§3.4 那张表的思路一致。

附带两条：避开 MSRV 1.93（主机工具链常年滞后，§16.6b 的 wasm2c 路线不该被一个依赖的 MSRV 卡住）；避开 `typenum` 的类型级泛型出现在最热的代码里。

> 保留 `bytemuck`——它已经是硬依赖（`#[derive(Pod)]`，§3.2），不是新增。所以「零依赖」准确的说法是**除 `bytemuck` 外零依赖**。

#### 范围核实：Q16.16 的真实约束（M0 的那条发现点）

Q16.16 = **±32768，分辨率 1/65536**。按用途核对：

| 量 | 范围需求 | 结论 |
|---|---|---|
| 位置（像素） | 1024 × 512 | ✅ 绰绰有余，且 1/65536 px 的分辨率远超需要 |
| 速度（px/tick @60Hz） | 快的火箭 ~20 | ✅ |
| 重力/加速度 | < 1 | ✅ 分辨率是关键，不是范围 |
| **平方量**（`dx*dx + dy*dy`） | 1024² = **1 048 576** | ❌ **溢出** |

所以一条硬约束：

> **任何平方运算都不能在 `Fx` 里做。** 距离平方、半径平方走**整数像素空间（`i32`）**或 `i64` 中间量。

这正好是 §4.2 `carve_circle` 已经在做的事（它的 `cx`/`cy`/`r` 都是 `i32` 像素）。现在它从「碰巧这么写」变成一条写下来的规则。

**M0 对这条发现点的验收改成具体的：** 不是「Q16.16 够不够」，而是「平方量是否全部在 `Fx` 之外」——这是一个可以用类型检查的问题，因为 `Fx` 不提供 `sqr()`。

---

## 4. 地形

### 4.1 密度场是唯一真相，它的语义是"占用度"

```rust
pub const TW: usize = WORLD_W as usize;   // 1024，和世界尺寸 1:1
pub const TH: usize = WORLD_H as usize;   // 512
pub const SOLID: u8 = 128;

/// 密度场。`State` 里就是这一个字段，512 KB。
#[repr(C)]
#[derive(Copy, Clone, Pod, Zeroable)]
pub struct Terrain { pub cells: [u8; TW * TH] }

// State 里就是这一行，没有别的
pub terrain: Terrain,
```

`> 128` 是实体，`<= 128` 是空气。边界值用于抗锯齿、软边和法线。

**是个 newtype 而不是裸数组**，理由只有一条：所有采样和修改都挂在它上面，于是"谁能改地形"这个问题的答案是"`terrain.rs` 里的那几个方法"，而不是"任何拿到 `&mut State` 的代码"。密度场是唯一真相，那它就该只有一个写入面。

和世界尺寸 **1:1**，一格一像素——两者脱钩（超采样）会多出一个坐标系，而现在没有任何东西需要它。§4.9 的复审如果上调地图尺寸，改 `WORLD_W` / `WORLD_H` 即可，所有函数都已参数化。

> ⚠️ **`u8` 的语义必须是「占用度」，不能是「有符号距离」（SDF）。** 这不是风格选择。
> 占用度的更新是**纯局部**的：只有爆炸圈内的格子变。SDF 会让远处的距离值也变，把一个局部操作变成全图操作——脏矩形失效，"爆炸成本与地图大小无关"这条性质直接消失。

**其他一切都是派生数据：**

| 派生物 | 怎么来 | 在哪 | 需要确定性？ |
|---|---|---|---|
| 碰撞查询 | 直接采样网格 | sim 内 | ✅ 必须 |
| 表面法线 | 3×3 Sobel + 整数归一化 | sim 内 | ✅ 必须 |
| 脏矩形 | `Rect::from_circle(pos, r)` | sim 内，宿主经 `sim_carved_rect` 问它 | ✅ 必须 |
| 连通分量（悬空块） | flood fill | **不做**，§4.7 的范围决定 | — |
| 渲染轮廓 | shader 阈值 | 客户端 | ❌ 不需要，可用浮点 |
| 2D 光照遮挡多边形（可选） | Marching Squares | 客户端 | ❌ 不需要 |

> **派生数据只该有一份实现。** 脏矩形那一行曾经看起来像这条规则的例外：`carve_circle` 用它算循环边界，宿主用它算要上传哪一块。写第一个真实宿主的时候这个"例外"立刻露出了代价——宿主要走三步才能从 `(pos, param)` 到一个矩形（定点向 -∞ 取整、圆 → 外接矩形、裁到场内），而那三步会在 Go 里有一份、C# 里有一份、将来的主机端再有一份，**每一份错了都不报错**。
>
> 所以现在宿主不重算：它把事件的地址交给 `sim_carved_rect`（= `sim::Event::carved_rect`），拿回一个矩形。`TerrainCarved` 事件依然**不携带矩形**（§3.3）——它只带圆心和半径，矩形是问出来的，不是传过来的。宿主侧的地形更新因此是三行：收事件 → `sim_carved_rect` → `sim_terrain_blit`，中间没有一步需要宿主懂密度场。
>
> 反过来（事件里塞一个矩形）省不了什么，但引入了一个会分叉的第二真相，而它的症状是"有一小条地形永远不刷新"——几乎无法调试。

### 4.2 爆炸挖洞

```rust
/// 一个**左闭右开**的矩形：x ∈ [x0, x1)，y ∈ [y0, y1)
#[repr(C)]
#[derive(Copy, Clone, Default, PartialEq, Eq, Pod, Zeroable)]
pub struct Rect { pub x0: u16, pub y0: u16, pub x1: u16, pub y1: u16 }

impl Rect {
    pub const EMPTY: Rect = Rect { x0: 0, y0: 0, x1: 0, y1: 0 };
    pub const WHOLE: Rect = Rect { x0: 0, y0: 0, x1: TW as u16, y1: TH as u16 };

    /// 左闭右开的全部好处都在这一行：空矩形不需要哨兵值
    pub const fn is_empty(self) -> bool { self.x1 <= self.x0 || self.y1 <= self.y0 }

    /// 圆 → 外接矩形，已裁到场内。**整个工程里这个转换只有这一份实现**
    pub const fn from_circle(cx: i32, cy: i32, r: i32) -> Rect {
        if r < 0 { return Rect::EMPTY; }
        Rect {
            x0: clamp(cx - r,     0, TW as i32) as u16,
            y0: clamp(cy - r,     0, TH as i32) as u16,
            x1: clamp(cx + r + 1, 0, TW as i32) as u16,   // +1：rim 那一格在里面
            y1: clamp(cy + r + 1, 0, TH as i32) as u16,
        }
    }
}

impl Terrain {
    /// 两段式：r_core 内全挖，r_core..r 线性衰减（给渲染一条抗锯齿的边）
    /// 返回脏矩形。全整数运算，所有平台逐位一致。
    pub fn carve_circle(&mut self, cx: i32, cy: i32,
                        r: i32, r_core: i32, power: u8) -> Rect {
        let rect = Rect::from_circle(cx, cy, r);
        if rect.is_empty() || power == 0 { return Rect::EMPTY; }

        // r_core > r 是参数错误，不是一个要在这里报的错：夹一下，
        // 语义退化成"全挖"。武器参数是热重载的 JSON（§11），
        // 策划填错不该掉房间——和 `Fx` 的除零不 trap 是同一条理由
        let r_core  = clamp(r_core, 0, r);
        let r2      = r * r;
        let r_core2 = r_core * r_core;
        let ring    = r - r_core;

        for y in rect.y0 as i32..rect.y1 as i32 {   // 行优先，顺序固定
            let dy2 = { let d = y - cy; d * d };
            let row = y as usize * TW;
            for x in rect.x0 as i32..rect.x1 as i32 {
                let dx = x - cx;
                let d2 = dx * dx + dy2;
                if d2 > r2 { continue; }

                let remove = if d2 <= r_core2 || ring == 0 {
                    power                        // 核心：全挖
                } else {
                    // 外环：按真实距离线性衰减。需要 sqrt —— 用整数 sqrt
                    let d = isqrt_u32(d2 as u32) as i32;
                    ((power as i32) * (r - d) / ring) as u8
                };

                let c = &mut self.cells[row + x as usize];
                *c = c.saturating_sub(remove);    // 饱和减，不会下溢
            }
        }
        rect
    }
}
```

**左闭右开，而不是两端闭。** 空矩形因此有一个自然的表示（`x1 == x0`），不需要一个哨兵值。这不是洁癖：一次爆炸可能完全落在界外，而"什么都不用上传"必须是可表达的——否则宿主会收到一个 1×1 的假矩形，然后老老实实上传一个像素。同理 `power == 0` 返回 `EMPTY`：**没挖到东西就不该有脏矩形**。

`|| ring == 0` 那一截是 `r_core == r` 时的除零闸。它和 `clamp(r_core, 0, r)` 是同一个设计：**离谱的武器参数退化成一个定义好的行为，不是一次 panic。** 武器参数是热重载的 JSON（§11），策划填错一个数不该掉一个房间——和 `Fx` 的除零不 trap 是同一条理由。

四条看起来像细节、实际是约束的东西：

| 写法 | 为什么不能换 |
|---|---|
| `isqrt`，不是 `f32::sqrt` | `no_std` 禁掉了 libm 浮点超越函数（跨平台、跨 libm 版本有末位差）。**整数 sqrt 的结果是唯一定义的，逐位一致**——`isqrt(n)` 就是满足 `r² ≤ n < (r+1)²` 的那个 `r`。自己写一份而不用 `u32::isqrt`（1.84+ 才稳定）：sim 不该为一个标准库函数抬高 MSRV（§3.7、§16.6b）。零浮点 ≠ 没有数学函数——你需要 sqrt / 三角 / 归一化，它们只是必须是整数版或查表版 |
| `saturating_sub`，不是乘性衰减或 `min()` | **饱和减是可交换的**。同一 tick 多次爆炸重叠时，处理顺序不影响结果。换成乘性衰减就必须重新论证，否则"爆炸处理顺序"会变成一条隐式的确定性依赖 |
| 平方在 `i32` 像素空间算，不在 `Fx` 里 | 1024² 远超 `Fx` 的 ±32768（§3.7）。这条有**编译期保险**：`Fx` 根本不提供 `sqr` |
| 行优先遍历 | 当前写法下结果与顺序无关，所以这条是免费的保险。写下来，防止将来有人引入顺序敏感的衰减函数时没注意 |

前两条配一个"去掉机制必须变红"的测试（`carving_is_order_independent`，§14 的证伪闸）；第三条由类型系统守。

### 4.3 碰撞采样与子步进

```rust
impl Terrain {
    /// 采样。**界外是空气**，不是墙
    #[inline]
    pub fn at(&self, x: i32, y: i32) -> u8 {
        if in_bounds(x, y) { self.cells[y as usize * TW + x as usize] } else { 0 }
    }

    /// 碰撞查询。签名接受**像素坐标**而不是 `Vec2`
    #[inline]
    pub fn is_solid(&self, x: i32, y: i32) -> bool { self.at(x, y) > SOLID }
}

// 调用方负责取整。算术右移对负数向 -∞ 取整，两端一致
let (px, py) = pos.to_px();          // = (x >> 16, y >> 16)
if t.is_solid(px, py) { … }
```

**接像素坐标，不接 `Vec2Fx`。** 采样是整数操作，所以取整发生的位置是一个需要被看见的决定——藏在 `is_solid` 里面，它就成了一个没人复查的约定；放在调用方，`to_px()` 那一行就在弹道代码里，和子步进的循环挨着。

**界外是空气，不是墙。** 界外当墙会把"飞出画面上方再掉回来"变成撞墙，而经典行为要前者。真正的出界处理在 `step` 里是一个显式事件（`OutOfBounds`），不是一次碰撞——两件事混在一起，`py < 0` 该不该算出界就会变成一个凭感觉回答的问题。

弹丸一 tick 可能飞几十像素，直接位移会穿透薄墙，所以**必须子步进**：

```rust
let dpx = ((vel.x.abs() + vel.y.abs()) >> 16).max(1);   // 保守的像素步数
let steps = dpx.min(MAX_SUBSTEPS);                       // 上界，必须有
let step = Vec2Fx { x: vel.x / steps, y: vel.y / steps };
for _ in 0..steps {
    pos = pos.add(step);
    let (px, py) = pos.to_px();
    if t.is_solid(px, py) { on_hit(px, py); break; }
}
```

> **`MAX_SUBSTEPS` 不是性能优化，是一道闸。** 房间是**单 goroutine**，一个被异常加速的弹丸会在一次 `sim_step` 里循环几万次，把整局卡死。这是 §17.8 三层超时闸之外的一道微观闸。

### 4.4 虫子移动是规则，不是物理

```
向右走 1 像素：
  ├─ 目标格空 → 向下探 ≤ MAX_FALL 像素找地面 → 落脚
  ├─ 目标格实 → 向上探 ≤ MAX_STEP 像素找空位 → 爬上去
  └─ 都失败 → 被挡住，不动
```

`MAX_STEP` 和 `MAX_FALL` 两个整数决定了全部地形手感——比任何物理引擎都好调，而且**天然确定**。这也是经典《百战天虫》的做法：虫子不是刚体。

### 4.5 表面法线

```rust
impl Terrain {
    /// 密度场梯度 → 表面法线（Q16.16 单位向量）。3×3 Sobel，比中心差分抗噪
    pub fn normal_at(&self, x: i32, y: i32) -> Vec2 {
        // 界外按最近边缘**夹取**，不是当空气 —— 梯度需要一个连续的场
        let s = |dx: i32, dy: i32| -> i32 { self.at_clamped(x + dx, y + dy) as i32 };
        let gx = (s(-1,-1) + 2*s(-1,0) + s(-1,1)) - (s(1,-1) + 2*s(1,0) + s(1,1));
        let gy = (s(-1,-1) + 2*s(0,-1) + s(1,-1)) - (s(-1,1) + 2*s(0,1) + s(1,1));

        // |g| ≤ 4×255 = 1020，所以 g² 之和 ≤ 2.08M —— u32 够，不用 u64
        let len = isqrt_u32((gx*gx + gy*gy) as u32) as i32;
        if len == 0 { return Vec2::new(Fx::ZERO, -Fx::ONE); }   // 退化：定义为朝上
        Vec2::new(Fx::from_int(gx).div_int(len), Fx::from_int(gy).div_int(len))
    }
}
```

`len == 0` 那个分支**必须有一个写下来的定义**（这里是"朝上"），否则将来一定有人把它改成依赖历史状态的实现，确定性就破了。

法线用的采样是 `at_clamped`，和碰撞查询的 `at`（界外空气，§4.3）**刻意不同**：贴着地图边缘时，界外突然变成空气会让法线凭空指向场外。两个界外语义各自服务一件事，所以是两个函数，不是一个带标志位的函数。

8 位在这里胜过 1 位：1 位场的梯度只有约 9 种取值，手雷弹跳会很"硬"。

### 4.6 渲染：一张纹理 + 十行 shader

- 一张 `R8` 格式的 `Texture2D`（512 KB），内容就是密度场
- `TerrainCarved` 事件到达时，宿主把事件的地址交给 `sim_carved_rect` 拿到矩形 → `sim_terrain_blit` 取那一块 → 只上传那块（宿主**不自己算矩形**，§4.1）。上传量是 `(2r+1)²` 字节，**与地图大小无关**：M1 的爆炸半径 24 px 是 49×49 ≈ **2.4 KB**，一发 60 px 的大当量是 121×121 ≈ 14 KB
- 不是每帧上传。开局那一次全图上传是**全程唯一一次** `Rect::WHOLE`

```glsl
float d = texture(uTerrain, vUV).r;              // 0..1

float a    = smoothstep(0.47, 0.53, d);          // 抗锯齿边缘，免费
vec3  fill = texture(uRock,  vUV * uTile).rgb;   // 内部材质，按世界 UV 平铺
float rim  = 1.0 - smoothstep(0.53, 0.74, d);    // 近表面的一条带

fragColor = vec4(mix(fill, uCrustColor, rim), a);
```

`rim` 那条带就是《百战天虫》的经典外观：有材质的内部 + 一圈彩色地壳。

**故意不生成网格，不生成任何 Collider。** 碰撞在 sim 里采样。网格会带来三样东西：marching squares 的拓扑歧义、每次爆炸重建顶点缓冲、以及最糟的一样——**引擎侧出现了一份几何表示，于是迟早有人在引擎里做碰撞**，§9.4 的红线就破了。

Marching Squares 只用在可选的 2D 光照遮挡体上（两个引擎里都同样别扭；替代方案是在 shader 里对 R8 场做 raymarch）。

### 4.7 悬空与坍塌：一个范围决定

> **经典《百战天虫》不做这件事。** Worms Armageddon 的地形是静态 mask，悬空块就那么悬着，而且 girder 工具允许玩家**主动**造浮空平台。
>
> **建议初期不做。** 它是地形系统里最贵的一块，约等于其余全部的 2~3 倍。

如果做，有三条不能妥协：

**① 连通性判定必须是全局的。** "只检查脏矩形附近"是个错误的优化——切断一条 3 像素的桥可以让半张地图失去支撑。从锚点（最底行 + 作者标注的锚点）flood fill 全图，1~3 ms。**只在爆炸时跑，不是每 tick 跑**——和"一局 20 分钟只模拟几十秒"是同一笔红利。

**② 工作内存来自 `Scratch`（§3.1b），并受那条不变量约束。**

**③ 碎块是定尺 8×8 瓦片，不是任意形状的刚体。**

```rust
#[repr(C)]
#[derive(Clone, Copy, Pod, Zeroable)]
pub struct Debris {
    pub pos:  Vec2Fx,    // Q16.16
    pub vel:  Vec2Fx,
    pub mask: [u8; 8],   // 8×8 位图，哪些格子有料
    pub alive: u8,
    _pad: [u8; 7],
}   // 32 字节 × 128 = 4 KB
```

```
悬空连通域
  → 按 8×8 网格切片，每片记下 mask
  → 从地形里清除这些格子
  → 占用 Debris 槽位，初速 = 爆炸冲量 + 一点按位置确定的扰动
  → 自由落体（只有重力，无旋转）
  → 落地：pos 吸附到整数像素，mask 盖回地形
```

三个简化，每个都砍掉一整块复杂度：**不旋转**（否则要旋转位图 → 重采样 → 走样，外加一个新的确定性风险面）、**落地吸附到整数像素**（否则要做亚像素重新盖章和重采样）、**切瓦片而不是整块**（任意形状塞不进定容数组）。视觉上反而**更好**——读起来像碎石崩落。

槽位用尽**必须是一条写下来的规则**，不能靠临场判断：

```
按行优先扫描顺序填充槽位，填满为止
剩余的悬空格子：直接从地形删除，只发一个 RubbleBurst(rect) 事件给客户端播粒子
```

两端同一条规则，所以不会分叉。但**槽位数量是玩法参数，不是实现细节**——大面积坍塌会变成地形"蒸发"而不是堆积。

### 4.8 地图从哪来

**手绘 PNG，加载时烘成密度场。** 这把地形生成整个挪出了确定性边界——它发生在 `sim_init` 之前，`ReplayHeader` 里的 `content_hash` 已经覆盖了它。程序化生成会多出一个确定性表面，M1 建议只做手绘图。

> **那么 `sim` 里那个 `fill_test_map` 是什么？** 它**不是**这条管线，它是"golden 场景和 `sim-dev` 共用的那一张图"。理由和三种 `scratch` 预填住在 `sim` 里是同一条：12 格矩阵的每一格都要铺同一张图，各宿主自己生成一遍就会有宿主生成得不一样，**而那种 bug 看起来像"确定性坏了"**。一个定义，所有目标共用。
>
> 它只有相位随种子变，振幅不变——于是地表 y 的取值范围**与种子无关**。这不是巧合，是为了让"golden 场景的 6 个发射点都在空中"能对**任意种子**断言，而不是只对那一个碰巧试过的种子（§14 的 M1 验收表）。

### 4.9 分辨率 × 位深 × 服务器密度

地形占 `State` 的一半，所以它直接决定服务器内存上界：

| 分辨率 / 位深 | terrain | State | 1000 房间 |
|---|---|---|---|
| **1024×512 8-bit（当前）** | 512 KB | **530,456 B（实测）** | **~0.5 GB** |
| 1024×512 1-bit | 64 KB | ~70 KB | ~0.07 GB |
| 2048×1024 8-bit | **2 MB** | ~2.1 MB | **~2.0 GB** |
| 2048×1024 1-bit | 256 KB | ~0.26 MB | ~0.25 GB |

> **2026-11-01 实测修正。** 这张表原先写的是 `State ~1 MB` / 1000 房间 ~1.1 GB，那是把 `State` 估成了地形的两倍。M1 落地后量出来的数字是 **530,456 B**——地形 524,288 B，**其余全部只有 6,168 B**（RNG + 4 个标量 + 256 个 24 字节的抛射物槽位）。
>
> 所以"地形占 `State` 的一半"是错的：**地形占 98.8%**，而 M2 的 `worms` / `debris` / `teams` 加起来也只有几十 KB，不会把这个比例拉回一半。这件事的用处不在省内存，在于它说明剩下那 1% 的优化全是噪声——想降服务器密度，只有一条路是地形，别的都不用看。另外 `Scratch` 的 128 KB 是**每房间之外**的（§3.1b：宿主分配，可按 goroutine 复用），不进这张表。

Worms Armageddon 的地图是 1920×696，所以**1024×512 对一个现代商业版本是偏小的**。

如果地图要变大，**1-bit + shader 超采样是更好的交换**：经典《百战天虫》每次爆炸都是全挖，不需要累积伤害；唯一的真实损失是法线质量，而那可以用 5×5 加权整数计数找回来。

> **地图分辨率对玩法的价值高于边缘平滑度对玩法的价值。**

而这条链的起点不是技术：

```
美术风格 → 位深 → 服务器密度
  像素风（要硬边）   → 1-bit 既更忠于风格，又便宜 8 倍
  扁平/手绘（要软边） → 8-bit
```

**位深已定：8-bit**（2026-10-31）。决定它的不是画风本身，而是一条不对称性：

> 8-bit 严格更强。想要硬边缘，shader 里把 `smoothstep(0.47, 0.53, d)` 换成一次阈值比较就是 1-bit 的效果，一行的事；**1-bit 要补回平滑边缘做不到。**

所以这条链被断开了——**位深现在定，画风可以拖到 M6**（§9.6）。代价是 1000 房间 ~0.5 GB 而不是 ~0.07 GB，PC 单平台下这个差额无关紧要（§0.5 范围）。

**`TW` / `TH` 的 M1 复审结论：不动，1024×512 留到 M6。**（2026-11-01）

理由不是"够用"，是**改它的成本已经被压到了一个常量**：`TW`/`TH` 现在从 `WORLD_W`/`WORLD_H` 推出来，所有函数都已参数化，`Rect` 的 `u16` 字段和 `visited` 位图的 64 对齐各有一条编译期断言守着（改到 65536 以上会在构建时报错，不是在运行时悄悄截断）。于是"现在改"和"M6 再改"的差别只有一个 `M0_HASH`。

> **一个决定可以推迟多久，取决于推迟它的成本，不取决于它有多重要。** 分辨率很重要，但它现在值一行常量，所以它应该等到画风定了之后再做——那时才有信息。反过来位深必须现在定（§4.9 上面那条不对称性），因为它会长进 shader 和美术管线里。

如果地图显著变大，**再回来重算位深**——那时 1-bit + shader 超采样可能重新胜出，唯一的真实损失是法线质量，而那可以用 5×5 加权整数计数找回来。

### 4.10 服务端和客户端的分工

**都算，什么都不同步。** 两边跑**同一份编译产物**（`wasm32` 给 wazero / native 给客户端，CI 比对 hash），输入相同 → 地形逐位相同。地形数据**永远不在网络上传输**（除断线重连的全量快照——大面积均匀区域，RLE 后通常只有几十 KB）。

Go 不实现地形破坏。Go 只是 wasm 的宿主。

**服务端为什么也要有一份它从不渲染的地形：**

| 用途 | 没有地形就做不到 |
|---|---|
| 反作弊 / 不同步检测 | hash 比对 |
| 权威 `BattleOutcome` | 胜负不能信客户端上报 |
| `SnapshotFor(slot)` | 重连、观战、落后补齐 |
| bot rollout | 要用真实物理搜索 |

> **服务端拥有一份完整的地形，但它从不「看」这份地形。**

**算两遍不是浪费，算两遍就是那笔省下来的钱。** 常规的服务端权威流式方案是每次爆炸 2.4 KB（半径 24 px，§4.6）× N 玩家 × 几十次爆炸；这里是 0。可破坏地形通常是**最贵的同步对象之一**（状态大、不可预测、无法插值、delta 压缩效果差），这也是很多游戏把它做成纯视觉或限定在预设点的原因。

> **这里它是免费的，因为改变它的那个输入只有 20 字节。** 最难的技术收益，正好落在这个品类的核心机制上。

### 4.11 落选方案

| 方案 | 为什么不行 |
|---|---|
| **多边形 CSG（Clipper 等）** | 布尔运算建立在浮点几何谓词上，**一个谓词翻转就产生完全不同的拓扑**。精确有理数运算贵几十倍，还要带进一整个子系统。和 lockstep 根本不兼容 |
| **SDF（有符号距离场）** | 更新是 O(全图)，见 §4.1 |
| **体素 / 刚体碎块物理** | 要引擎 2D 物理 → 浮点 → 出局；且会把地形代码推进引擎里 |

> **这三条不只排除了方案，也解释了为什么"地形破坏"对引擎选型的贡献 ≈ 0。** 会让地形变成选型依据的三件事——用引擎 2D 物理做碎块、生成网格和 Collider、服务端权威流式下发地形——全部被主动避开了。地形代码落在引擎里的部分是：**一次纹理更新调用 + 十行 shader**。
>
> 一个技术难点听起来有多难，和它是否构成选型依据无关。判据是：**它有多少代码落在引擎里。**

---

## 5. 网络与权威

### 5.1 只传意图

**上行**（客户端 → 服务端）：

```
Intent = Aim(angle) | Power(p) | Fire | Move(dir) | Jump | UseItem(id) | EndTurn
```

**下行**（服务端 → 全房间广播）：

```
InputFrame = { tick, [(playerSlot, Intent)] }
```

每帧几十字节。地形、血量、位置**一个字节都不传**——各端自己算出来。

### 5.2 服务端权威几乎是免费的

因为服务端跑的是**同一份 sim 库**，不是重新实现一遍规则。服务端的职责只是：

1. 收 Intent，按 tick 排序，打包成权威 InputFrame
2. 广播
3. 自己 step 一遍
4. 回合结束广播 State hash

客户端 hash 对不上 → 立刻上报 + 拉全量快照恢复。

### 5.3 一个机制，四种用途

**确定性锁步 + 输入序列**这一个机制同时提供：

| 用途 | 怎么来的 |
|---|---|
| 网络同步 | 本来的目的 |
| 录像 | 就是输入序列本身 |
| 断线重连 / 观战 | 快照 + 之后的输入 |
| 反外挂 | 服务端权威计算，客户端改内存无效 |

### 5.4 协议格式：两个平面，两种编码

**不是 protobuf。** 原因不是"protobuf 不好"，而是热路径上**任何序列化格式都比不上"没有序列化"**。

| 平面 | 内容 | 编码 | 频率 |
|---|---|---|---|
| **数据平面**（确定性关键） | Intent / InputFrame / StateHash / Snapshot | **Pod 结构体内存布局**（零拷贝） | 高 |
| **控制平面** | 登录、大厅、匹配、聊天、商城、结算展示 | **protobuf** | 低 |

> 控制平面原本写的是 JSON，已改为 protobuf。理由见本节末「控制平面为什么改成 protobuf」。

#### 为什么数据平面是结构体内存布局

`Intent` 和 `InputFrame` **本来就是 sim 里的 `#[repr(C)] Pod` 结构体**（§3.2 的性质在这里第三次付息）：

```rust
#[repr(C)]
#[derive(Clone, Copy, Pod, Zeroable)]
pub struct Intent {
    pub kind:  u8,        // IntentKind: Aim/Power/Fire/Move/Jump/UseItem/EndTurn
    _pad0:     u8,
    pub slot:  u16,       // 哪个席位
    pub a:     i32,       // Fx 参数 1（角度 / 方向）
    pub b:     i32,       // Fx 参数 2（力度）
    pub id:    u16,       // 武器 / 道具 id
    _pad1:     [u8; 2],
}   // 16 字节，无 padding 由 Pod derive 保证

#[repr(C)]
#[derive(Clone, Copy, Pod, Zeroable)]
pub struct InputFrameHeader {
    pub tick:  u32,
    pub count: u16,
    _pad:      [u8; 2],
}   // 8 字节，后接 count × Intent
```

于是"解析"这一步变成：

```rust
let hdr: &InputFrameHeader = bytemuck::from_bytes(&buf[..8]);
let intents: &[Intent]     = bytemuck::cast_slice(&buf[8..8 + hdr.count as usize * 16]);
sim_step(state, intents, &mut events);     // 直接喂给 sim
```

**零拷贝、零分配、零代码生成、零翻译层。**

最后一项是真正的理由：任何编解码层都是一个**可能引入 desync 的地方**。客户端和服务端各自实现一遍 proto→Intent 的转换，哪天其中一边对某个字段的默认值处理不同，表现就是"玩家说自己明明打中了"。**没有翻译层就没有这类 bug。**

体积对比（一个带 1 个 Intent 的输入帧）：

| 格式 | 大小 | 额外成本 |
|---|---|---|
| **Pod 布局** | **24 字节** | 无 |
| protobuf | ~20–28 字节 | 解析 + 分配 + protoc 代码生成 + 两端各一个翻译层 |

protobuf 在这里连体积都没赢——因为字段本来就都是定长的，varint 没有发挥空间。

#### 前提：小端序，并且要在编译期断言

所有目标平台（x86_64 / arm64 / wasm32）都是小端。**wasm 规范强制小端。**

```rust
const _: () = assert!(cfg!(target_endian = "little"));
```

这一行让"假设"变成编译期事实。哪天真要上大端平台，构建会断在这里，而不是静默出错。

#### 信封

WebSocket 自带分帧，所以每个 WS 二进制消息就是一个信封：

```
[uint8 channel][uint8 msg_type][uint16 flags][payload...]

channel 0 = 数据平面   payload 是 Pod 字节
channel 1 = 控制平面   payload 是 protobuf
```

**gate 只按 `(channel, msg_type)` 查路由表转发，从不解析 payload**（§6.2 的性质由此保持）。

#### 控制平面为什么改成 protobuf

原来的理由是「频率低，可调试性比字节数值钱，JSON 能用 devtools 直接看」。这个理由不够强，因为它只衡量了单条消息的成本，没衡量**三年里几百条消息类型的漂移成本**。

控制平面的真实性质和数据平面正好相反：

| | 数据平面 | 控制平面 |
|---|---|---|
| 版本倾斜 | **禁止**（见 5.6） | **常态**：旧客户端必须还能登录、看大厅、买东西 |
| 消息种类 | ~6 种，几年不变 | 几十→几百种，持续增长 |
| 跨语言边界 | Rust ↔ Rust（同一份 sim） | **Go ↔ C#**，两套手写 DTO |
| 字段增删 | 等于 sim 版本升级 | 每个版本都在发生 |

第三行是决定性的。JSON 意味着 Go 的 struct 和 C# 的 class **各写一遍、各自演进**，没有任何机制保证它们一致——这正是我在 §6.5 接受 gRPC 时用来反对手写传输层的同一个论据。既然服务间已经因为「IDL 消除漂移」而选了 protobuf，控制平面用同一套工具链是一致的，不是额外负担：

- `.proto` 一份，`protoc-gen-go` + `protoc` C# 插件各生成一边，字段改动在 code review 里是一个 diff
- 新增 `optional` 字段 = 旧客户端忽略，新服务端给默认值。这正是长期更新项目需要的语义
- 需要人眼看的时候走 protobuf 的 canonical JSON 映射，调试能力没丢

代价有两条，都可接受：

1. **IL2CPP 兼容性要验**。`Google.Protobuf` C# 运行时在 Unity IL2CPP 上是成熟方案，但 descriptor 相关路径用反射。**M0 必须在真机 APK/IPA 上跑通一条 protobuf 消息**，和 `DllImport` 一起作为前置风险（已加入 §14 的 M0）
2. 多一个代码生成步骤。服务间已经有了，边际成本为零

#### 数据平面为什么不跟着一起改

因为 protobuf 的兼容性在数据平面是**负资产**，不是中性的——见 5.6。

#### 必须做的事：Pod 转换是安全的，语义校验不是

`bytemuck::cast_slice` 不会 UB —— `Pod` 意味着任意比特模式都是合法值。**但那不等于语义合法。**

一个恶意客户端发 `slot = 65535` 会让 sim 去索引 `worms[65535]`。所以**每个字段都必须范围校验后才能进 sim**：

```rust
fn validate(i: &Intent, ctx: &BattleCtx) -> Result<(), RejectReason> {
    if i.kind > IntentKind::MAX as u8      { return Err(BadKind); }
    if i.slot as usize >= ctx.slot_count   { return Err(BadSlot); }
    if i.slot != ctx.sender_slot           { return Err(NotYourSlot); }  // 不能替别人下指令
    if i.kind == FIRE && i.b > MAX_POWER   { return Err(BadPower); }
    // ...
}
```

这是 §7.2 第 4 层防御的具体内容。**`Pod` 给你内存安全，不给你业务正确性。**

#### 全量快照走压缩

断线重连 / 观战要发全量 State（~1 MB）。两步压缩：

1. 地形和材质用 **RLE**（密度场大面积均匀，压缩率极高）
2. 整体再过一遍 zstd / deflate

实测量级应该能压到几十 KB。**这条路径不在热路径上**，一局只会发生几次。

#### 实现记录（2026-11-05）：落地的数据平面，以及上面那个代码块为什么是假的

M4 第一刀（`hosts/roomd` + `hosts/roomcli`）把这一节真的实现了一遍。**上面那个 `Intent` / `InputFrameHeader` 的代码块已经过期**，照着它写协议的人会写出一个不存在的结构。原文留着（它记录了当时的推理，而那条推理没错），这里补上落地的形状。

##### 一个扁平的 20 字节帧，没有头

`Intent`（16 B）+ `InputFrameHeader`（8 B）这个两层结构**没有落地**。落地的是一个扁平结构（`crates/sim/src/input.rs:77`）：

```rust
#[repr(C)]
pub struct InputFrame {
    pub tick:   u32,   // 这一帧在哪个 tick 生效
    pub angle:  u16,   // Angle，环绕语义
    pub power:  u16,
    pub x:      i16,   // Move 的方向：-1 / 0 / +1
    pub y:      i16,
    pub weapon: u16,
    pub kind:   u8,    // IntentKind: Move/Aim/Fire/UseItem/EndTurn = 1..=5
    pub slot:   u8,    // 席位＝队伍
    _pad:       [u8; 4],
}   // 20 字节
```

为什么扁平比两层好，是两件事：

- **`tick` 在每一帧里**，所以一批帧不必属于同一个 tick。`Confirm` 一次就能带上好几个 tick 的帧，而两层结构要么一个 tick 发一条消息，要么在信封里再套一层计数
- **`slot` 在每一帧里**，所以权威日志是一串自足的帧。`.wrpl` 因此就是「128 字节头 + n × 20 字节」，没有第三种布局（§10）

代价是每帧多 4 字节 padding，而它**进哈希**，所以收端必须校验它是零 —— 否则 padding 就成了一条安静的将来不兼容通道。

##### `slot` 是席位＝队伍，不是虫子槽位

这一条值得单独写出来，因为它决定了「一局两个人怎么分 golden 那 20 条输入」：`turn.rs:149` 的 `accepts_from` 判的是 `slot == team_of(self.worm)`。所以房间的席位上限是 `sim_max_teams()`（4），不是 `sim_max_worms()`（16）。

##### 信封：TCP 没有分帧

上面那个信封假设了 WebSocket —— 它自带分帧，所以一个 WS 二进制消息就是一个信封。`roomd` 跑在裸 TCP 上，于是多一个 4 字节长度前缀：

```
[u32 len][u8 channel][u8 type][u16 flags][payload...]      len = 4 + len(payload)
```

`len` 把自己之后的四个字节也算进去（channel + type + flags），所以它是「信封体 + 载荷」的长度。上限 1 MiB —— 最大的一条消息是快照（531,248 字节）。

`channel 1`（控制平面）在这一刀里**不实现**，收到就 `Reject(BadChannel)`：响亮地不支持，而不是安静地忽略。

##### 落地的消息表

| type | 方向 | 载荷 | 字节 |
|---|---|---|---|
| `01 Hello` | C→S | `{sim_version u32, _pad u32, behavior_hash u64, room u64, seat u8, _pad[3], have_tick u32}` | 32 |
| `02 Welcome` | S→C | `{seat u8, _pad[3], start_tick u32, map_seed u64, spec[24]}` | 40 |
| `03 Intent` | C→S | 一个 `InputFrame`，`slot` 必须是 0，`tick` 是**提议**（见下） | 20 |
| `04 Confirm` | S→C | `{upto_tick u32, count u16, _pad u16}` + count × `InputFrame` | 8+20n |
| `05 TurnHash` | S→C | `{tick u32, segs u32, hash u64}` + segs × u64 | 16+8n |
| `06 HashReport` | C→S | 同上 | 16+8n |
| `07 Snapshot` | S→C | `{tick u32, len u32}` + `sim_state_size()` 字节 | 8+531248 |
| `08 Bye` | S→C | `{reason u8, _pad[3], winner i32}` | 8 |
| `09 Reject` | S→C | `{reason u8, _pad[3]}` | 4 |
| `0A Ready` | C→S | 空 | 0 |

和计划相比三处偏差，每一处都有一个让它必须这样的理由：

1. **`Intent.tick` 是客户端提议的最早生效 tick，不是必须为零。** 计划里只有「尽快」语义（服务端盖 `cur + Delay`）。但这一刀的主闸是「三方终局哈希 == `sim_golden_hash()`」，而 golden 的 20 条输入落在 tick 1、20、22…932 上 —— 只有尽快语义的话，第一条意图最早也只能落在 tick 6，于是**那一局在网络上根本不可复现**，主闸要么换一个服务端自己算出来的期望答案（永远通过），要么不存在。

   放宽的只有「客户端完全不能表达时间」这一句，没有放松任何安全性质：`slot` 仍然必须是 0，预约窗口有界（`confirmedUpto < tick <= cur + MaxSchedule`，240 tick = 4 秒 < 一个回合），服务端仍然是唯一的定序者，而「轮不到你」仍然由 sim 自己判。`tick == 0` 仍然是尽快，而且那条路径由 `worms.TestLoopbackASAP` 单独覆盖 —— golden 剧本一次都不走它。

2. **多一条 `0A Ready`。** 房间等全部席位 Ready 才开局。这既让 tick 1 可预约（开局前 `confirmedUpto = -1`），也本来就是对的：没人会在客户端还没装完场景的时候开球。

3. **`TurnHash` / `HashReport` 从 16 字节变成 16 + 8n**，带上 7 个分段哈希。证伪闸（`-drop-frame`）要求一次分叉能报出**分段名**，而只有总哈希的话，一次分叉的全部信息就是「散了」。

##### 确认窗口，以及一个量出来的事实：客户端会跑在服务端前面

```
Delay = ConfirmEvery = 6 tick（100 ms @ 60 Hz）

tick T 期间到达的尽快意图 → 盖上 tick = T + Delay，校验，进权威日志
T % 6 == 0 时广播 Confirm{upto = T + Delay - 1, 这一窗口里新定下来的帧}
客户端只许 step 到 upto
```

可靠性论证一行话：任何在 tick T 或之后到达的意图都被盖上 ≥ T+Delay，所以在 tick T 这一刻，「tick < T+Delay 的帧集合」已经终局 —— `upto = T+Delay-1` 是服务端守得住的许诺。

**而这里有一个实现时才发现的推论**：`upto` 是一个**许可**，所以一个一收到 `Confirm` 就 step 到底的客户端**最多领先服务端 `Delay-1` = 5 个 tick**。于是一条回合边界的哈希自报完全可以在服务端自己走到那个 tick 之前到达。

第一版把「我这里没有这个 tick 的哈希」直接记成分叉，结果 golden 那一局的 **5 个回合边界全部**报成假分叉（服务端的日志里，客户端的自报比它自己的 `turn tick=455` 早 25 ms）。一道会假阳的闸最后总是被人加上 `|| true`，所以现在超前的自报先存着（`worms.claim`），等服务端走到那一刻再判；服务端已经走过、却没有回合边界的自报才是真分叉。

**没有预测、没有回滚。** 这 100 ms 里玩家**看得见**的部分只有一样：自己的准星。而那一样是表现层的活，不是网络层的活 —— 见下。

> **M4.5 第二刀之后（2026-11-07）：这一节原来那段"预测是第二刀"是假的，已经删掉。**
>
> 回滚的**机制**在第一刀落地了（`sim_begin_speculation` /
> `sim_step_speculative_ffi` / `sim_rollback`，见 §8.2 ③），而它今天的
> **唯一用户是 `bot` 的 rollout 搜索** —— 投机是**搜索**的机制，不是网络的
> 机制。客户端预测**不会做**，理由见 §12，一句话是：锁步里能预测的只有
> 自己的输入，而回合制里"自己的输入"已经被两样东西解决掉了 ——
> `controls.rs` 的输入合成缓冲（瞄准发绝对值而基准落后一个确认窗口，
> 那是它解决的问题）和 `draw.rs` 的准星（从"我已经请求过的那个角度"画，
> 不从 `State.turn.aim` 画）。
>
> 标题栏仍然显示 `State` 里那两个**确认过的**数，所以还有一个地方显示的是
> 真相。那不是遗漏，是刻意的：一份推测过的 `State` 会成为第二份真相，
> 而那正是 `rejoin` 那道闸和总纲 ① 在防的东西。

#### 实现记录（2026-11-06）：协议现在有两份独立实现

M4 第二刀加了 `crates/roomnet` —— Rust 侧的协议 + 锁步客户端（`wire.rs` + `client.rs`），以及一个无头 bin `room-check`。于是这一节落地的那张消息表**有两份互相独立的手抄实现**：Go 的 `worms/msg.go` 和 Rust 的 `roomnet/src/wire.rs`。

两份不是重复，是闸。第一刀里服务端和客户端共用同一份 Go 编解码，所以「信封写错了」这类错会在两端同时发生、互相抵消；现在一处写错就是一次握手失败或一次长度不符的断连。同样的理由适用于 sim 本身：`roomcli` 跑的是 wasm，`room-check` 跑的是**原生**，于是「原生和 wasm 在一条真实 TCP 连接上还相等吗」第一次有闸（`mixed`）。

##### 尺寸镜像在 Rust 侧是编译期断言，不是一道运行时闸

`roomd -sizes` 那道闸存在的理由很具体：Go **看不见** Rust 的类型，只能在运行时问 `sim_*_size()` 再和自己手抄的常量比。Rust 客户端看得见，所以同一件事写成编译期断言（`roomnet/src/lib.rs`）：

```rust
const _: () = assert!(size_of::<InputFrame>() == INPUT_FRAME_BYTES);
const _: () = assert!(size_of::<SimSpec>()    == SPEC_BYTES);
```

一道能在编译期打的闸不该等到运行期 —— 这是总纲 ①「确定性由编译器和 CI 保证」在这一节的落点。

##### 快照那条路径现在有一道逐字节的跨语言闸

`statebytes`：服务端 `-snapshot-at 279`，原生客户端拿自己在 tick 279 的 `State` 和收到的那 531,248 字节**逐字节比**。它比哈希强一级 —— `hash_state` 只覆盖 `SEGMENT_BOUNDS` 圈住的字节，而这一条连不属于任何分段的字节（包括每一处 `_pad`）都算。它回答的是「原生结构体布局和 wasm 线性内存布局完全一致吗」，而那正是 `#[repr(C)] Pod` 这个选择在跨语言边界上的全部承诺。

**M4 第二刀只做比对，不做应用。** 快照的 apply/rejoin 路径在 Rust 侧当时**没有实现**：断线重连的编排已经由 `roomcli` 那道闸覆盖，而一条没有闸的 apply 路径按这个仓库自己的标准就是一条不存在的路径（「一个永远通过的闸和没有闸是一回事」）。要它的那天先加闸，再加代码。

##### 实现记录（M4.5 第三刀，2026-11-08）：apply 路径有了，闸先于它

上面那句「要它的那天先加闸，再加代码」照着做了。`Config::resume` 打开
Rust 侧的 apply：校验长度 == `size_of::<State>()`、校验快照帧头的 tick 和
`State` 里那个 tick 相等（一个比「哈希不符」早得多、具体得多的诊断）、
装进 `self.state`、清空输入日志。它和 `cmp_at` **构造时就互斥** ——
一个被塞了快照的客户端再去和那份快照逐字节比，是一条永远绿的闸。

三件只能在这条路上说清楚的事：

- **少掉的那次检查必须被说出来。** 一个半路接进来的客户端没有从 tick 0
  开始的那份日志，所以 `verify_replay` 返回 `None`。把「不适用」打印成
  「通过」的收场报告，和一个没有那条检查的收场报告是一回事 —— 于是它
  打印的是 `the from-zero replay check does not apply`，而闸 18 **grep 那
  句话**。
- **快照没到之前一个 tick 都不许走。** `step` 里那条
  `if self.resume && self.resumed_at.is_none() { break }` 是机制，不是
  叮嘱：靠顺序的那天，谁在服务端的 `Resume` 里调换两行的后果是客户端从
  tick 0 空跑到许可的尽头，然后在第一个回合边界上分叉 —— 诊断指向物理
  （§5.6 要避免的那种沉默）。
- **一个重连的客户端不许发 `Ready`。** 那一局早就开始了，服务端会回
  `Reject(NotReady)`（`core/host.go`）。`Client::ready()` 在 `resume` 时
  当场报错，而不是安静地不发：安静的那种写法下，「`ready()` 在重连路径上
  是空操作」是一条只写在注释里的知识。（这条是实测撞出来的：第一次跑
  托管场景时，一个本该全绿的局红在了一句和托管毫无关系的话上。）

##### 掉线托管：放开一条策略，**并且说清楚它把什么洞开大了**

`core.RoomSpec.AllowTakeover`（`roomd -allow-takeover`，**默认关**）放开
`core/host.go` 里那一条「开局之后不许有新连接认领席位」。打开它之后，
一个从来没加入过的进程可以接一个**掉过线的**席位，走和重连同一条自愈
路径（一份快照 + 快照之后的全部权威帧）。

`worms.LockstepRoom.Resume` 里那条 `seatTaken` 守卫**留着**：托管的对象是
一个**掉过线的席位**，一个从来没人坐过的席位仍然填不上。

**一句必须说在明处的实话**：`Hello` 今天**没有身份**，谁都能声称自己是
任何一个空席位。打开这个开关是把一个**已经存在的**洞开大，不是加一道
防线。所以它默认关、只在闸表里打开，并且必须和 M5 的账号一起收紧
（§20）。闸 19（`takeover-off`，**必须红**）钉的就是这个默认值：不带
`-allow-takeover` 时，接手的进程必须拿到 `Reject(NotReady)` 并退 2，
而服务端自己活着、`rejects=1`。

**编排不在这一刀里**：谁决定交出席位、谁把 bot 拉起来，是 M5 撮合器的活。

> **实现记录（M5 第一刀，2026-11-30）：身份进了握手，那笔账付了。**
>
> `hosts/gated` 签票，房间（`roomd -ticket-key`）只拿**公钥**验。一张票是
> 104 个定长字节（`core/wire/ticket.go`）：账号、房间号、席位号、能力位、
> 签发和到期时刻，加一个 Ed25519 签名。客户端在 `Hello` 之前发一条新的
> `Auth`（`0x0B`），房间验签名和时效，再拿票上的房间号和席位号去对
> `Hello`。
>
> - **非对称，不是 HMAC**：一台 roomd 被打穿，拿到的东西验得了票、
>   签不出票。roomd 会有很多台，gate 只有一个。
> - **定长字节，不是 JWT**：签名要一段没有歧义的字节；JSON 的规范化
>   问题的症状是"签名时对、验签时错"的随机失败。
> - **房间号和席位号签进票里**：gate 决定谁坐哪里，房间只负责不让人
>   坐到别处去。接手票也写明席位 —— 撮合器决定交出哪个席位时本来就
>   知道席位号，没有理由发一张"哪个空位都能坐"的票。
> - **`-allow-takeover` 收紧成两个条件**：房间开了这扇门，**并且**票上有
>   `CapTakeover`。没配票据的房间保持 M4.5 的行为，但 `roomd` 为那个组合
>   打一行 `WARNING`。
> - **四个新拒绝原因，全部握手级**：`NoTicket` / `BadTicket` /
>   `TicketExpired` / `TicketScope`。过期和伪造分开，因为前者是最常见、
>   最良性的失败，后者是攻击 —— 混在一起，日志分不清"该让玩家重新登录"
>   和"有人在试探"。
> - **`Auth` 是新消息，不是 `Hello` 里的新字段**：`Hello` 的长度检查是
>   精确的，它一涨，没升级的客户端拿到的是 `BadLength` —— 一句指向协议
>   格式的假诊断。
>
> 一个实现时才看见的问题：`Auth` 和 `Hello` 是**流水线**发的（客户端不等
> 回执），所以一张坏票换来 `BadTicket` 之后，紧跟着的那条 `Hello` 会再
> 换一次 `NoTicket` —— 一句假话（它其实发了票）。房间现在在一次握手级
> 拒绝之后丢掉那条连接后面的帧（`seatConn.refused`）。闸表里坏票那四条
> 断言的是服务端日志里那一种拒绝**恰好一次**，正是为了钉住这一点。
>
> **这一刀不回答的问题**：「这个人真的是账号 A 吗」。`gated` 今天只有
> `-dev` 模式 —— 谁问就给谁签，不带 `-dev` 拒绝启动。账号存储（密码、
> 会话、Steam 票据）和 PostgreSQL 一起属于经济那一刀。所以今天的状态
> 准确地说是：**身份的管道通了，身份的来源还是假的**。

> **实现记录（M5 第三刀，2026-11-30）：身份有了一个持久的、由服务端分配的答案。**
>
> `gated -db memory|postgres://…` 是账号模式：§20.2 的 L1a 身份那一半 ——
> `player` + `player_auth (platform, external_id)` + `player_session`
> （`hosts/gated/schema/001_accounts.sql`）。**没有密码**：§20.2 说 L1a 在
> Steam 下"这一整块被 Steamworks 替掉"，而范围是 PC / Steam，所以登录是
> "某个平台担保了一个外部 ID"。今天只有 `dev` 平台（报名字就行，
> `-allow-dev-signin` 才开）；`steam` 平台插进同一个 `Store.SignIn`。
>
> 签票权分成三种，各自只能替一种人说话：
>
> | 凭据 | 能签 |
> |---|---|
> | 会话（`Authorization: Session`） | **会话那个人**的票；请求里带 `account` 就 400 —— 账号只能来自会话 |
> | 服务凭据（`Authorization: Service`，matchd 持有） | **只有 bot 区间**（≥ 1<<62）的票 |
> | `-dev` | 任何人（闸表的前 31 条，和 `-db` 互斥） |
>
> matchd 不带 `-dev` 时排队必须带会话，它问 gated `whoami` 拿号码、转交会话去
> 要那个人的票；收到 `?account=` 就 401。于是"你是谁"沿着 客户端 → matchd →
> gated → 票 → 房间 走下去，链上没有任何一环能替别人说话；matchd 被打穿，
> 拿到的只有"签 bot 票"，那本来就是它的合法权力。
>
> 两条变成了机制的东西：`player.id` 上的 `CHECK (id < 1<<62)`（真账号永远撞不上
> bot 账号 —— 之前只是一句注释）；`player_auth` 的主键 + `ON CONFLICT`（同一个
> 外部 ID 50 路并发首登，恰好一个 player）。会话库里只存 `sha256(token)`。
>
> **PG 那一份只在 CI 里跑**（开发机不装 PG，一个决定）。一致性测试对内存和 PG
> 两个实现跑同一套断言；CI 设 `GATED_REQUIRE_PG=1`，没有 PG 就判失败，不是
> 跳过（`WORMS_REQUIRE_WASM` 的同一条机制）。闸表的账号模式 gated 在 CI 里也连
> 那个 PG（`GATED_DB`）。

### 5.5 作弊面



| 作弊方式 | 能否防住 |
|---|---|
| 改内存改血量/伤害 | ✅ 服务端权威，无效 |
| 加速外挂 | ✅ tick 由服务端定 |
| 透视（看对手位置） | ⚠️ 本来就是全可见游戏，无所谓 |
| **瞄准辅助（计算最优角度）** | ❌ **防不住**。这是 Worms 类的固有问题——信息完全公开，算弹道不需要作弊客户端 |

对最后一条的现实应对：排位赛靠行为统计检测（命中率分布异常），休闲局不管。

### 5.6 协议演进与版本兼容

这是长周期项目最该问的问题。答案是：**数据平面和控制平面的兼容性需求是两个不同的问题，用两套机制解决。**

#### 关键区分：protobuf 解决的是「数据活得比代码久」

protobuf 的前后兼容是为这类数据设计的：存了三年的数据库记录、日志、跨团队 API 契约——**写它的代码早就下线了，读它的代码必须还能读**。

数据平面的数据不属于这一类：

| 数据 | 寿命 | 兼容性需求 |
|---|---|---|
| `State` | **20 分钟**，在内存里，从不落库 | 无。每局开始时由当前版本 `sim_init` 创建 |
| `Intent` / `InputFrame` | **一次 RTT** | 无。收到就 `sim_step`，然后就不存在了 |
| **录像** | **数年** | **有**——唯一真正长寿的产物，见下 |
| 控制平面消息 | 一次往返，但**对端版本可能差几个月** | **有**，所以用 protobuf |

给只活 20 分钟、且两端必须同版本的数据加上版本容忍层，是在为一个不存在的问题付成本。

#### 数据平面：版本倾斜不是要容忍，是要禁止

确定性 lockstep 的硬约束：**客户端和服务端必须跑逐位相同的 sim。** 如果客户端 v1.1 而服务端 v1.0，哪怕只有一个武器的伤害常量不同，两边算出的 State 就会分叉。

这里 protobuf 的「忽略未知字段、缺失字段给默认值」是**负资产**：

```
客户端 v1.1 发了带新字段 power_mode 的 Intent
服务端 v1.0 的 protobuf 解析器：忽略未知字段，成功返回
→ 连接建立，对局开始，第 3 回合两边 State hash 分叉
→ 表现为「随机掉线」，排查成本极高
```

它把一个本该在握手时**响亮失败**的错误，变成了运行中途的**静默 desync**。而 Pod 布局是定长的，长度不匹配 = 立刻拒绝，这正是想要的行为。

所以数据平面的版本策略是：

```
连接握手：客户端上报 (sim_version, content_hash, abi_version)
         ↓
服务端在归档里查（§16.1）
  ├─ 有这个版本 → 为该房间加载对应的 sim.wasm，开局
  └─ 没有        → 拒绝，返回最低可用版本，客户端走更新流程
         ↓
匹配按 sim_version 分桶：同版本的玩家才能匹到一起
```

**兼容性是靠「精确匹配 sim 版本」实现的，不是靠消息格式宽容。** 这是 lockstep 类游戏的通行做法——RTS 和联机工厂建造类游戏都要求版本（含 mod 集合）完全一致才允许连接。

这个策略的好处是服务端可以**同时在线支持多个版本**：灰度发布时 v1.0 和 v1.1 的房间在同一个 battle 进程里共存，各自加载各自的 wasm。因为 §16.1 把每个发布版本的 `(sim.wasm, content.json)` 都归档了，这件事是免费的。

#### 录像：唯一真正需要跨版本的东西，protobuf 也解决不了

假设给 `Intent` 加了一个字段。旧录像里是 16 字节的 Intent，新录像 20 字节。protobuf 能让新代码**解析**旧录像——但解析不是难的那一半：

> 你用 v2.0 的物理去跑 v1.0 的输入序列，弹道会不一样，炸出来的地形会不一样。**录像能解析，但播不出当时那一局。**

真正的解法同样是版本归档：录像头部带 `sim_version`，播放器加载那个版本的 wasm。格式宽容在这里帮不上忙。

```rust
#[repr(C)]
pub struct ReplayHeader {
    pub magic:        [u8; 4],    // "WRPL"
    pub format_ver:   u16,        // 录像容器格式版本（极少变）
    pub abi_version:  u16,        // sim ABI 版本
    pub sim_version:  [u8; 16],   // "1.2.3" 定长字符串
    pub content_hash: [u8; 32],
    pub seed:         u64,
    pub team_count:   u8,
    // ...
}
```

注意**容器格式版本和 sim 版本是分开的**。容器格式（头部布局、分块方式）几年才动一次，可以写一个小的转换器；sim 版本每次发布都动，靠归档解决。

#### Pod 结构体自己怎么扩展：三种情况

| 改动 | 做法 | 是否要客户端更新 |
|---|---|---|
| 加武器、调数值、加地图 | **改 `content.json`，结构体不动**（§11） | 否，热更数据即可 |
| 在预留空间内加字段 | 用掉 `_reserved` 字节，**总长度不变** | 是（行为变了），但 gate / 录像容器 / 工具链全部不用改 |
| 加字段超出预留 / 改语义 | sim 版本号升级，归档旧版本 | 是 |

第一行是重点，也是我之前没强调够的：**Worms 类游戏绝大多数更新是内容，不是协议。** 新武器就是 `content.json` 里一条记录（伤害、半径、弹道类型、弹跳系数），`Intent.id` 字段早就能表达它。协议改动的频率远低于你的直觉。

为第二行，结构体从第一天就留预留位——这是硬件 ABI 和文件系统格式的标准做法：

```rust
#[repr(C)]
#[derive(Clone, Copy, Pod, Zeroable)]
pub struct Intent {
    pub kind:  u8,
    _pad0:     u8,
    pub slot:  u16,
    pub a:     i32,
    pub b:     i32,
    pub id:    u16,
    _reserved: [u8; 6],      // ← 不是 padding，是扩展预算
}   // 20 字节（对齐到 4，留足余量）
```

`State` 里的数组同样留余量（`worms: [Worm; 64]` 本来就远超实际需要），`Worm` 结构体留 `_reserved: [u8; 8]`。**代价是每帧多几个字节和每局多几 KB 内存，换来的是改动不扩散到周边系统。**

#### 我接受的真实代价

不替这个设计辩护的部分：

| 代价 | 缓解 | 残余风险 |
|---|---|---|
| C# 端要手写 struct 镜像 | `csbindgen` 生成 + CI diff 校验（§9.3） | CI 必须真的跑，漏了就是静默 desync |
| 加字段必须强制客户端更新 | 内容走 `content.json`；服务端多版本共存降低更新紧迫性 | 手游强更体验差，这是真痛点 |
| 没有自描述格式，抓包看不懂 | 写一个 `intent-dump` 小工具（几十行，读 Pod 打印） | 要自己写 |
| 大端平台不可用 | 编译期断言 | 实际上不是风险 |

第二行是唯一真正难受的。但它由确定性 lockstep 导致，**换成 protobuf 一样难受**——格式兼容不会让 v1.0 的物理和 v1.1 的物理算出同一个结果。

### 5.7 落选方案：FlatBuffers / Cap'n Proto / SBE

FlatBuffers 是这些方案里最值得认真对待的一个，因为它和 Pod 布局**追求同一个目标**（访问时不解析），而 protobuf 不是。所以它落选的理由必须具体。

#### 先把 FlatBuffers 的两种类型分清

| FlatBuffers 类型 | 布局 | 版本兼容 | 等价于 |
|---|---|---|---|
| `table` | vtable 间接寻址 | **有**（缺字段给默认值） | protobuf 的语义，连带 5.6 说的那个负资产 |
| `struct` | **定长、紧凑、无 vtable** | **完全没有**，改一个字段就是破坏性变更 | **就是我现在的 Pod 设计** + 一套 schema 工具链 |

数据平面要的是 `struct`。于是真正的问题变成：**"Pod 布局 + schema/codegen" 值不值得引入 FlatBuffers？**

#### 决定性理由：我这个结构体有三份工作，FlatBuffers 只干第三份

```
Intent 的三个身份：
  1. sim 的工作类型    ——  热循环里直接做算术：p.x += p.vx
  2. FFI 类型          ——  Rust 和 C# 两边 blittable，DllImport 直接传
  3. 线上格式          ——  收到字节直接 cast
```

FlatBuffers 服务的是 (3)。它对 (1)(2) 的影响是负的：

- **Rust 侧**：flatbuffers 的 `struct` 代码生成产出的是字节数组包装 + 访问器（为了跨平台处理对齐和字节序），不是可以直接做算术的字段。放进 `no_std` 的 sim 热循环意味着每次读写都过一层访问器，而且 `State` 本身**绝不该是一个序列化格式**——它是计算对象
- **C# 侧**：生成的也是 `ByteBuffer` 上的访问器结构，不是 `[StructLayout(LayoutKind.Sequential)]` 的可 blit 结构。而 §9.3 的整个 Unity 集成依赖"同一个结构体直接过 `DllImport`"

> 代码生成的具体形态随 flatbuffers 版本变化，**这一条值得自己花十分钟验证**，不要只信这里的描述。但结论的方向不依赖细节：FlatBuffers 的设计目标是「在缓冲区里原地访问」，不是「这就是我的内存类型」。我要的是后者。

一旦线上的 Intent 和 sim 的 Intent 不是同一个类型，**那个翻译层就回来了**——而删掉翻译层是选 Pod 的首要理由（5.4）。如果为了避免这点而让两边布局一致再 cast，那就是在用 bytemuck，FlatBuffers 只剩下提供 schema。

#### 它确实能买到的东西，以及我怎么另外付这笔钱

FlatBuffers 的真实价值是 **schema 作为唯一真相源**，直接命中我在 5.6 承认的代价 #1（C# 手写镜像会漂移）。这一点上它的方案在原则上比我的更干净。

我的替代方案：`csbindgen` 从 Rust 生成 C# 绑定 + CI diff 校验（§9.3）。对比：

| | FlatBuffers schema | csbindgen + CI diff |
|---|---|---|
| 真相源 | `.fbs` 文件 | **Rust 定义本身** |
| 防漂移 | 结构性保证 | 靠 CI 真的跑 |
| 直接字段访问 | ❌ 过访问器 | ✅ |
| 引入的工具链 | flatc + 两套生成 | 一个 cargo 工具 |
| 支持第三种客户端语言 | ✅ 免费 | 需要再加一个生成目标 |

选 csbindgen 是因为前三行，尤其第三行。**最后一行是这个决定的脆弱点**（见下面的翻盘条件）。

#### 控制平面为什么也不是 FlatBuffers

和数据平面完全不同的理由：

1. **gRPC 已经把 protobuf 钉死了**（§6.5）。控制平面用 FlatBuffers = 项目里有两套 IDL、两套代码生成、两套调试工具，而换来的零解析优势在"一次登录、一次进大厅"的频率上**价值为零**
2. Go 和 C# 的 protobuf 生态都远比 flatbuffers 成熟，排错时能找到的资料不是一个量级
3. FlatBuffers 的构造方向是反的（先写叶子后写根），Go 侧拼装一个响应消息的人机工程明显差于 protobuf
4. 调试：protobuf 有 canonical JSON 映射，FlatBuffers 看二进制要靠 `flatc --json` 加 schema

#### 唯一真正让我犹豫的地方：内容数据

`content.json`（武器表、地图元数据）**才是 FlatBuffers 的标准用例**：只读、加载一次、读很多次、想 mmap 后零解析访问。

但还是不选，三个理由：

1. **体量不够**。几百件武器几百个条目是几十 KB 量级。FlatBuffers 的 mmap 免解析优势在 MB~GB 级才显著
2. 内容最终要进 `no_std` 的 sim，必须是一块可 cast 的平坦 blob。访问器间接寻址在这里又是负担
3. 内容的**编写形态**本来就该是人可读的（JSON/TOML），然后由构建步骤编译成定长 blob + hash。那个编译器是上百行的小工具，不值得为它引入 flatc

#### 同类方案一并记录

| 方案 | 性质 | 为什么不选 |
|---|---|---|
| **Cap'n Proto** | 和 FlatBuffers 同代思路，零拷贝 + schema 演进 | 同样的三份工作问题；C#/Unity 生态明显更弱 |
| **SBE**（Simple Binary Encoding） | **最接近"Pod + schema"**：定长布局、无间接寻址、靠 block length 做版本 | 概念上最贴合，但 Rust 支持成熟度远不如 Java/C++/C#，而 sim 是 Rust。**如果 Rust 侧成熟，这是最强的挑战者** |
| **自写 schema → Rust/C# 生成器** | 完全可控，产出纯 `#[repr(C)]` 和 `LayoutKind.Sequential` | 这其实是 csbindgen 的超集。**如果将来真有第三种客户端语言，走这条，不走 FlatBuffers** |

#### 翻盘条件

这个决定在下列情况下应该被推翻：

1. **出现第三种客户端语言**（比如 Web 端用 TypeScript、或服务端工具链要 Java）。两份手写镜像可控，四份不可控 → 改为 schema 驱动（优先自写生成器或 SBE，不优先 FlatBuffers，因为仍需纯 blittable 产出）
2. **内容数据长到几十 MB 且需要按需加载**（大量关卡、大量资源元数据）→ 内容管线改 FlatBuffers，但数据平面不动
3. **M0 验证发现 csbindgen 的 CI diff 在实践中会被绕过**（比如开发者习惯性 `--no-verify`）→ 结构性保证就比流程保证值钱了

> 一句话：FlatBuffers 卖的是「零解析 + schema 可演进」。我要的是「零解析 + schema 刚性」。**刚性在这里是特性，不是缺陷**（5.6）——而它恰好不提供这个组合。



---

## 6. 服务端进程

### 6.1 四类进程

| 进程 | 职责 | 为什么独立 |
|---|---|---|
| **gate** | 长连接、认证、限流、重连、按 roomId 转发 | 连接数驱动扩容，与战斗 CPU 无关；崩了不该丢战局 |
| **battle** | 跑房间（= goroutine + wazero 实例） | CPU 驱动扩容；需要故障隔离 |
| **match** | 匹配、MMR、组队、填 bot 席位 | 迭代最频繁（调参数），要能独立发布 |
| **botworker** | rollout 搜索 | **CPU 密集且峰值不可预测**，必须能和战斗进程分开扩容和限流 |

注意：**game 和 room 不是两个进程**，它们是一个（battle）。`botworker` 才是容易被漏掉的那个。

### 6.2 gate 对游戏协议无知

gate 看到的只有 `[len][type][roomId][opaque bytes]`。它不解析 payload、不懂回合、不懂武器。

收益：游戏协议改版**不需要重启 gate**（不断线）；gate 的代码量和 bug 面都极小。

### 6.3 路由

```
redis-routing:
  room:{roomId}   -> battleShardId
  player:{uid}    -> { gateId, roomId }
  shard:{id}      -> { load, heartbeat }
```

### 6.4 开局契约：BattleSpec

match 把一局的**全部所需信息一次性、不可变地**交给 battle，之后 battle 不再查任何外部服务：

```go
type BattleSpec struct {
    BattleID    string
    Seed        uint64
    SimVersion  string         // 不匹配就拒绝开局
    ContentHash string         // 武器/地图配置的哈希
    Rules       RuleConfig
    Teams       []TeamSpec
}

type TeamSpec struct {
    Slot     int
    PlayerID string         // 空字符串 = bot 席位
    BotCfg   *BotConfig
    Display  PlayerDisplay  // 昵称/头像：值拷贝快照，不是引用
}

// battle 只产出"事实"，不产出"派生量"
type BattleOutcome struct {
    BattleID  string
    EndReason uint8          // Victory / AllSurrendered / Timeout / Aborted
    Winner    int            // -1 = 平局 / 无胜者
    Stats     []PlayerStats  // 伤害、命中率、回合数、存活虫数……
    ReplayID  string
    EndedAt   int64          // battle 本地时钟，仅供记录，不参与模拟
}
```

> **MMR 变动不在这里。** 算 MMR 需要读玩家当前 rating，而 battle 不连数据库（§17.1）。
> battle 产出事实，**结算消费者**用数据库状态算出派生量（§17.9）。
> 我早期版本在这个结构体里放了 `MMRDelta []int`，那是错的——它会逼 battle 去读库。

**为什么必须是值拷贝**：如果 battle 中途去查"这个玩家现在的昵称是什么"，那同一份录像在不同时间重放会得到不同结果——确定性就破了。开局时刻的快照是唯一正确的语义。

### 6.5 服务间通信

| 路径 | 形状 | 实现 |
|---|---|---|
| **gate ↔ battle** | 双向消息流 | **gRPC 双向流** `rpc Tunnel(stream Frame) returns (stream Frame)` |
| **match → battle** | RPC（开局契约） | **gRPC 一元调用** `rpc StartBattle(...)` |
| **api → battle** | 命令（踢人、查房） | **gRPC 一元调用** |
| battle → botworker | 任务队列 | Redis Stream + consumer group |
| battle → api | 可靠队列 | Redis Stream + ack |

**两种工具，按形状分：请求响应和消息流用 gRPC，排队用 Redis Stream。** gRPC 不做队列（它给不了排队、负载均衡、崩溃重投递）。

```proto
service Battle {
  // match → battle
  rpc StartBattle(StartBattleRequest) returns (StartBattleResponse);
  rpc AbortBattle(AbortBattleRequest) returns (AbortBattleResponse);

  // api → battle
  rpc KickPlayer(KickPlayerRequest) returns (KickPlayerResponse);
  rpc QueryRoom(QueryRoomRequest)   returns (QueryRoomResponse);

  // gate ↔ battle：一条长连接承载所有房间
  rpc Tunnel(stream Frame) returns (stream Frame);
}

message Frame {
  uint64 route_key = 1;   // roomId / connId，连接内多路复用
  uint32 type      = 2;
  bytes  payload   = 3;   // ← 游戏协议。对 gate 和 gRPC 都是不透明字节
}
```

### 6.6 一条必须守住的红线：protobuf 不进游戏协议

采用 gRPC **不等于**采用 protobuf 作为游戏协议。

`Frame.payload` 是 `bytes`，里面是你自己的 Intent / InputFrame 编码。三个理由：

1. **gate 必须对游戏协议无知**（§6.2）。payload 一旦是 typed proto，gate 就被卷进游戏协议的版本演进，改协议要重启 gate = 全服断线
2. **sim 不能依赖 protobuf**。`InputFrame` 是 `#[repr(C)] Pod` 结构，确定性路径上零第三方依赖
3. 输入帧本来就极小（几十字节），protobuf 的编码收益为零

> **gRPC 是服务之间的传输层，不是游戏协议的序列化层。** 这两件事不要混。

### 6.7 gRPC 之上你仍然要自己写的那一层

gRPC 的流控在接收端慢时会**阻塞 `stream.Send()`**。但你的消息有优先级差异：

| 消息 | 可丢？ |
|---|---|
| 准星移动、力度条变化 | ✅ 可丢（下一帧就覆盖了） |
| **开火、使用道具、回合结束** | ❌ 绝不可丢 |

所以每条流前面要加一层**带丢弃策略的发送队列**（~200 行）：队列满时丢弃可丢消息，保留关键消息；如果关键消息也积压，说明对端真的挂了 → 主动断流重连。

**绝不无限缓冲**（那是 OOM）。

### 6.8 分阶段拆分

第一天**不要**起四个进程。但第一天就把四类职责做成**四个 Go package，package 之间只通过显式 interface 通信**（即使同进程也走 interface）。

有了 gRPC 之后这件事更干净：**proto 定义的 service 就是那个 interface**。本地实现直接调用，远程实现是 gRPC stub，启动时注入。拆进程是换一个构造函数，不是重写。


---

## 7. 故障隔离

硬需求：**一个玩家/房间出问题，不得影响同进程其他房间。**

### 7.1 三类故障要分开对待

| 类型 | 例子 | 可恢复？ |
|---|---|---|
| Go panic | nil 解引用、切片越界 | ✅ `recover()` 能救 |
| **Go runtime fatal** | **并发写 map**、死锁、栈耗尽、OOM | ❌ **`recover()` 救不了，进程必死** |
| sim 内部故障 | 逻辑断言失败、越界 | ✅ 被 wasm 沙箱困住 |

### 7.2 五层防御

| 层 | 机制 |
|---|---|
| 1 | **goroutine-per-room + channel**：房间状态只被自己的 goroutine 访问 → 结构上不可能并发写 map |
| 2 | 每个房间 goroutine 顶层 `defer recover()` → 只杀这一个房间 |
| 3 | **每房间一个独立 wazero 实例**：线性内存物理隔离，sim 崩溃困在沙箱内，`trap` 作为 Go error 返回 |
| 4 | 消息边界校验（帧长上限、字段范围），畸形输入在入口拒掉 |
| 5 | **自愈**（见下） |

### 7.3 第五层：比隔离更好的是自愈

因为 sim 是确定性的，房间崩溃后可以：

```
取最近的快照（每回合存一次）
+ 重放之后收到的输入帧
= 逐位还原崩溃前的状态
→ 玩家只感觉卡了一下
```

**并且：每一次线上崩溃都附带一份 100% 可本地复现的录像。** 这是确定性架构最大的运维红利——没有"玄学 bug"这个类别。

### 7.4 为什么是 Go 而不是 Node

| | Go | Node |
|---|---|---|
| 单房间卡死影响其他房间？ | ❌ 不会（1.14+ 抢占式调度） | ✅ **会，事件循环被阻塞** |
| bot 的 CPU 密集搜索 | 真并行（多核 goroutine） | ❌ 需要 worker_threads，且序列化开销大 |
| 未捕获异常 | 可 recover（除 runtime fatal） | 进程退出 |

bot 需求（CPU 密集的 rollout 搜索）单独就足以排除 Node。

---

## 8. Bot：它是架构问题，不是功能

### 8.1 为什么没有闭式解

弹道 + 风力 + 可破坏地形 + 多目标，没有解析解。唯一可行的方法是**前向模拟搜索**：

```
for 每个候选 (武器, 角度, 力度):
    复制/标记状态 → 跑 sim 直到弹药静止 → 评分（伤害/自伤/位移）
取最高分 → 输出 Intent
```

**这个方法只有在 sim 是确定性纯函数时才成立。** bot 能力是确定性架构的直接副产品。

### 8.2 三条设计原则

**① bot 在确定性边界之外**

```rust
// bot 的唯一出口，和人类玩家完全相同
pub fn bot_decide(snapshot: &[u8], cfg: &BotConfig) -> Vec<Intent>;
```

录像里记录的是 bot **输出的 Intent**，不是 bot 的内部搜索过程。所以 bot 的实现可以随便改、可以用浮点、可以多线程、可以换算法——**老录像永远能正确重放**。

**② bot 和人类走同一条输入路径**

battle 不区分"这个席位是人还是 bot"。bot 的 Intent 和人类的 Intent 走同一个队列、同一个权威打包逻辑。

**③ 投机模拟用撤销日志，不用 memcpy** —— M4.5 已实现（`crates/sim/src/undo.rs`）

一次 rollout 搜索要试几百个候选。每次 `memcpy` 531 KB 的 State 太贵。

```rust
let mut undo = bytemuck::zeroed_box::<UndoLog>();   // 宿主分配，sim 不持有
undo.begin(&state);                                  // 拷下非地形头，清空脏位图
sim_step_speculative(&mut state, .., &mut undo);     // 地形写入走写时复制瓦片
undo.rollback(&mut state);                           // 脏瓦片拷回 + 头拷回
```

**问题劈成两半**，因为 `State` 的 531,248 字节里地形占 524,288（98.7%）：

- **非地形头**（6,960 字节）：`begin` 时**无条件整块拷贝**。于是虫子、抛射物、
  回合、rng、武器表的每一次写入都被覆盖了，**一个钩子都不用加**。
  正确性压在「`terrain` 是 `State` 的最后一个字段」上，而那一条由
  `tests/speculation.rs::terrain_is_the_tail_of_state` 从外面钉死。
- **地形**：切成 64×64 的瓦片（16×8 = 128 块）+ 一个 2 × `u64` 的脏位图
  + 一份 512 KB 影子。第一次碰到某块瓦片就整块存下并置位。

> **为什么不是草图里的 `(index, old_value)` 列表**：列表有上限，上限意味着
> 一条「日志满了」的错误路径，而那条路径在正常运行里从不执行 ——
> 一条永远不被执行的拒绝分支和一条写对了的拒绝分支长得一模一样。
> 写时复制瓦片的**最坏情况恰好退化成一次全量拷贝，永远不会溢出**。

实测（`measure_rollback_cost`，release，200 次 rollout × 8 tick）：
每次 rollout 平均存下 **2.0 块瓦片 = 8,192 字节**，而全量来回拷是
531,248 字节；墙上时间 **3.8–4.3 ms vs 7.0–8.2 ms**。省的是**时间**
不是内存 —— 每个 rollout worker 要为这块日志多付 531,272 字节。

闸：`crates/sim/tests/speculation.rs`（9 条）+ `wazero-ffi` 的 `undo` 两行
（同样的事在 **wasm 里经 FFI 指针**做一遍，因为 bot 的 rollout 将来跑在
那条路上）。两边都做过变异验证：把 `rollback` 里的地形还原拆掉，Rust 侧
5 条转红、wasm 侧 `RESULT FAIL`。

#### 实现记录（M4.5 第二刀，2026-11-07）：`crates/bot`，投机机制的第一个生产调用者

上面那三条原则在这一刀之前是三句注释。现在每一条都有一道闸，而且 `undo.rs`
不再是一个**只有测试在用**的机制 —— 一个只有测试在用的机制和一个写错了的
机制在 CI 里长得一模一样。

| 原则 | 今天由哪道闸保证 |
|---|---|
| ① 在确定性边界之外 | `nondeterministic_bots_still_replay_exactly`：4 个在候选顺序 / 预算 / 噪声上不同的配置各打一局，每一局的 Intent 流都放得回原样，**并且至少两局的 Intent 流不同**（后半句是非空性） |
| ② 和人类走同一条输入路径 | `budget_zero_still_returns_a_legal_intent`：把 bot 吐出的那几帧真的喂进 `sim_step`，相位必须离开 `Aiming`。"合法"的判据不是 bot 自己说的 |
| ③ 投机用撤销日志 | `decide_leaves_state_byte_identical`：`decide` 前后 531,248 字节逐字节相同，3 种 `scratch` 预填 × 7 个 tick × 2 种**敌意** `UndoLog` 预填 = 42 格 |

**① 的签名改了，而且是往更强的方向改。** 草图里是
`bot_decide(snapshot: &[u8], cfg) -> Vec<Intent>`，实际落地的是

```rust
pub fn decide(arena: &mut Arena<'_>, cfg: &BotConfig,
              out: &mut Vec<InputFrame>) -> Report;
```

—— 一个 `&[u8]` 快照意味着每次决策先拷 531 KB，而那恰好是 ③ 要省掉的东西。
`Arena` 拿的是宿主那四块缓冲的可变借用（和 `sim` 的其它入口同一条路，
§3.1b），"不碰 `State`"由 `Arena::rollout` 的函数体保证：它自己 `begin`
自己 `rollback`，调用方拿不到一个"忘了回滚"的分支；闭包的返回值不借
`Rollout` 的生命周期，所以一个分数出得来、一个指向投机期 `State` 的引用
出不来 —— 编译器拦。**原则一于是是结构性的，不是纪律性的。**

`seat` 住在 `Arena` 里而不是当 `decide` 的参数：那样"替谁想"和"替谁打分"
不可能是两个不同的数，而那种错不报错，症状是 bot 专心轰自己人。

**实测的搜索规模**（release，本机，2026-11-07）：

| 网格 | 候选数 | 墙上时间 | 单次 rollout 的 `tiles_saved` 峰值 |
|---|---|---|---|
| 闸里那个小网格（3 武器 × 9 角度 × 3 力度） | 81 | 1.9 ms | 4 / 128 块 |
| `BotConfig::default()`（3 × 33 × 8） | 792 | 18.9 ms | 4 / 128 块 |

`tiles_saved` 峰值 4 块 = **16,384 字节**，而全量来回拷是 531,248 字节 ——
一发炮弹挖的坑跨不过四块瓦片。§8.5 那个"几十毫秒一次决策"的预算因此是
**量过的**，不是估的：792 个候选 18.9 ms。

默认预算刻意写成 `Budget::Nodes(792)`（**盖得住整张网格**）而不是
`Nodes(512)`：一个被预算截断的搜索只搜到左半边的角度，那是一种
**看不出来**的弱 —— 它不报错，只是打得偏。`Budget::Millis` 照样提供给
出货，但**闸里只准用 `Nodes`**：arm64 那一列整套 `cargo test` 跑在
`qemu-aarch64-static` 里，慢一个数量级，而一个在慢机器上少搜几百个候选的
闸红起来指的不是 bug。

**v0 不搜走位**，也不断言"bot 该走哪一步"。后一条是刻意的：断言具体着法
等于偷偷把 bot 搬回确定性边界里，而那条断言会在第一次换 CPU、改搜索顺序
或者开线程的那天炸。七条闸里唯一关于强弱的是
`the_bot_beats_a_fixed_angle_baseline`（4 张地图 × 互换先手 = 8 局，
实测 **8 胜 0 负、3,200 vs 144 伤害**，判据取 6 胜 / 4 倍），而它比的也是
"比固定角度的基线强"，不是"打出 137 点伤害"。

**一条诚实的坏消息。** `Score::Unknown`（`EventSink` 溢出 ⇒ 伤害数不完整）
在今天的玩法路径上**不可达**：M2 的 3 件武器每发只有一颗弹，而
`MAX_PROJECTILES == MAX_EVENTS == 256`，一个 tick 凑不出 256 个事件。
实测把那个 `dropped` 检查整段删掉，7 条闸**一条都不红**。那就是一条不被
执行的拒绝分支 —— 和写错了的在正常运行里长得一样。能做的不是假装它被测过，
是让它**变得可达的那天有人看见**：闸里钉了 `Report::unknown == 0`。
等哪天来了一件子母弹武器，那一行会红，于是有人去读那条分支，而不是半年后
发现"bot 变保守了"。那不是洁癖 —— 把溢出当 0 分等于让搜索**系统性地
避开大招**。

无头 bin `bot-match`（照 `room-check` 的先例：lib + 一个无头 bin，闸打在
bin 上）跑 `--seeds N` 局，每一局打完**顺手重放一遍自己的意图日志**，
输出照 `sim-check` 的列格式。它进了 `native:linux` 那一列，**arm64 那一列
不加**：bot 在确定性边界之外，换指令集本来就不要求同一个结果。
那就是 §8.3 最后一行「自动平衡性测试」的第一块地基 —— 胜场 / 伤害 /
`nodes` / `tiles_peak` 都在日志里，于是改了评估函数之后能和上一次比。

### 8.3 一个子系统，五个功能

| 功能 | 复用了什么 |
|---|---|
| 玩家不够时填房 | bot 占席位 |
| 掉线托管 | 同一个 `decide`，换个触发条件 |
| 新手教学 AI | 低难度 BotConfig |
| 单人战役 | 预设 BotConfig + 固定种子地图 |
| **自动平衡性测试** | CI 里让 bot 自己打几万局，统计武器胜率 |

最后一条是长期维护的核心基础设施：**每次改武器数值，CI 自动跑几万局告诉你平衡性变化。**

> **实现记录（M4.5 第三刀，2026-11-08）**：前两行的**能力**到位了 ——
> `bot-seat` 是一个真的客户端进程，它拨 TCP、走握手、在回合边界自报哈希，
> 和 `roomcli` 走同一条路；`--resume` 让它接一个打到一半的席位。
> 闸 17/18 各打完一整局（实测 6,931–6,949 tick、41 个回合）。
>
> **编排仍然不在**：谁决定一个席位该交给 bot、谁去把那个进程拉起来，
> 是 M5 撮合器的活。今天那两行 shell 在闸表里，不在任何服务里。
>
> **实现记录（M5 第二刀，2026-11-30）：编排有了，而且分成了两半。**
> 填房是**撮合器**的事：`matchd` 排队，排在最前的人等够 `-fill-after`
> 就开一局、剩下的席位标成 bot。掉线托管是**房间**的事：
> `core.RoomSpec.AbandonAfter` —— 开局之后断开超过宽限的席位被判放弃，
> `roomd` 用开局时拿到的 bot 票拉起一个 `bot-seat --resume`。
> 分成两半的理由是 §2 的那条箭头（`match → battle`，battle 从不回头问
> match）：只有房间知道一个席位断了多久，而让撮合器盯着每个房间就是一条
> 反向的箭头。bot 要用的票是开局契约的一部分（§6.4），撮合器开局时一次性
> 给齐，房间不需要回头要任何东西。

### 8.4 手感：别让 bot 太准

完美弹道计算的 bot 毫无乐趣。难度调节靠**注入确定性噪声**：

```
aim += prng_noise(state.rng_state) * cfg.aim_error
power *= 1 + prng_noise(...) * cfg.power_error
搜索深度 = cfg.rollout_budget   // 低难度就少试几个候选
```

噪声源用 State 里的 PRNG → **bot 的"手抖"也是可复现的**。

> **实现记录（M4.5 第二刀）**：落地成**一个**旋钮 `BotConfig::noise`
> （角度步），不是草图里的 `aim_error` / `power_error` 两个 —— 两个旋钮要先
> 有一张说得清它们关系的表（§11），而 v0 没有。力度的扰动按同一个旋钮放大。
>
> 种子取自 `state.rng` 的**副本**，不推进它：推进了就改哈希。于是噪声是
> **局面的函数**，不是时钟的函数 —— 同一个局面 + 同一个配置永远抖出同一个
> 角度。搜索深度那一行落地成 `BotConfig::budget`（`Nodes` / `Millis`），
> 而且 `Nodes(0)` 是合法输入：它走"一个候选都没评"那条分支，返回保底着法。
> anytime 是一条性质，不是一个指望 —— 掉线托管会在任何一个 tick 被调用。

### 8.5 服务端 CPU 预算

```
1000 并发房间 ÷ 30 秒/回合 × 50% bot 席位 ≈ 16 次决策/秒
每次决策 ≈ 几百次 rollout × 几百 tick ≈ 几十毫秒
→ 约 1 个 CPU 核心
```

回合制的低频特性让这件事变得可负担。botworker 独立进程是为了峰值时能**独立限流和降级**（降级 = 减少 rollout 预算，而不是拒绝服务）。

#### 实现记录（M4.5 第三刀，2026-11-08）：bot 上线，一个真正的客户端进程

第二刀交付的 `decide` **只在进程里和自己下棋** —— `bot-match` 开一个
`State`、两个 `Arena`，从来没有一条 socket。于是「bot 是一个客户端」
那句话由纪律保证：没有任何东西阻止下一个人给 `decide` 传一个
`&mut State` 再顺手改一下 `turn.aim`。

`crates/bot-seat`（工作区第 9 个 crate）把它接上了线：

```
bot-seat → roomnet → sim        # 局面从一条 TCP 连接上来
         → bot     → sim        # 搜索跑在自己那份 531 KB 拷贝上
```

**原则一现在由类型保证，不由注释保证**：`roomnet::Client` 只给得出
`state() -> &State` —— `state_mut()` 这个方法**不存在**。bot 想影响这一局，
唯一的出口是 `send_intent`。代价是每个回合一次 531 KB 的 memcpy，而那个
代价被量出来打在每一局的 `bot      copy` 那一行上：**实测 59–120 µs，
一局 20–21 次**（不是一个 tick 一次，更不是一个候选一次）。

第三个 crate 而不是塞进现有两个：`bot` 和 `roomnet` 的 manifest 里**各自
都写着**「这是这个 crate 的全部依赖」，让任何一方依赖另一方会当场把那句
话变成假的。顺带它保住了原则二的**依赖方向**：`roomnet` 仍然不知道有
bot 这回事。

**判据不能是一个常量，而换来的四条比常量强。** 两个 bot 打出来的不是
golden，而且连「同一份二进制跑两遍」都不保证同一局 —— 跨构建实测过
6,931 / 6,937 / 6,943 / 6,949 四个 tick 数，因为一个 bot 在哪个 tick 上
注意到新回合取决于调度。
于是闸 17/18 的判据是：服务端那一行的 `diverged=0`（三个进程算出同一局）、
`rejects=0`、`winner=` ∈ {0,1}（这一局真的打到有人赢），加上**那份录像在
另一个进程里放回同一个哈希**。最后一条是原则二的本体：
**一局没有剧本、中途还换过手的对战，仍然是它那份输入日志的函数。**

反过来，**同一份二进制连跑两遍也可能逐位相同**（实测连续两遍都是 6,931
tick / `0x1c68b444df58a271`），而且闸 17 和闸 18 会落在**同一个**终局哈希
上 —— 闸 18 里席位 1 在 tick 162 之前轮不到它出手，两局的权威输入流本来
就一样。这件事要写下来，否则它看起来像「闸 18 其实没在验东西」。
证明闸 18 在验东西的不是哈希不同，是变异 ②③：那两刀各自**只**让闸 18
红，闸 17 一动不动（README「bot-seat」那张表）。

量到的几个数（本机 release，480 Hz）：

| 数 | 实测 | 它回答什么 |
|---|---|---|
| 一局 | 6,931–6,949 tick / 41 个回合 / 14 秒 | 闸表的墙上时间从 1 分 51 秒涨到 2 分 38 秒 |
| `*arena_state = *c.state()` | 59–120 µs，一局 20–21 次 | 拷贝够便宜，所以原则一值这个价 |
| 一次 `decide`（81 个候选） | ≤ 12 ms | 和第二刀测的 1.9 ms 同一个量级（这里多算了一次 531 KB 拷贝和一次连接 poll） |
| 客户端落后服务端 | ≤ 4 tick | ~~那十几毫秒**没有**把锁步拖垮 —— 这是 480 Hz 这个闸表频率的依据~~ **量错了地方**：它只在两次 step 之间取样，从来没量过"想完那一刻"。见下面的更正 |
| `spec.turn_ticks` vs `LEAD_TICKS` | 300 vs 60 | 盖出去的 tick 离回合末还有 240 的余量；`2 * LEAD_TICKS >= turn_ticks` 时 `bot-seat` 握手就死 |

> **更正（M5 第二刀，2026-11-30）：bot 的盖戳是按"想之前"的 tick 算的。**
> `stamp = c.tick() + LEAD_TICKS`，而 `c.tick()` 在搜索期间不动、服务端一直在走。
> 480 Hz 下 60 tick 的提前量只有 125 ms 墙上时间，一次超过约 100 ms 的搜索
> 就让整个回合的意图落到 `confirmedUpto` 后面、一起换来 `Reject(BadStamp)`。
> 它在撮合器的变异验证里以一条**和变异无关的红**露了出来（一局打到最后、
> 机器在跑整张表），而那一局的 `lag max` 读数是 **0** —— 上表那一行的数
> 从来没量过它该量的东西。
>
> 修法是想完之后先 `poll` 一次，从服务端**最新**的许诺往后盖
> （`stamp = c.tick() + lag + LEAD_TICKS`），并且把"想完那一刻落后多少"
> 单独量出来打印。用一个人为插进去的 300 ms 搜索验证过：想完时落后 143 tick，
> 修过的版本 `rejects=0`、一局打完；旧版本 `rejects=168`、跑满 20000 tick
> 没有赢家。两次的旧 `lag max` 读数都是 0。

**还没付的账**：ARCHITECTURE §8.5 原则三那条「bot 同样编译成 wasm」仍然
没付 —— 服务端侧的 bot 今天是一个**原生进程**。

---

## 9. 客户端（Unity）

### 9.1 分层

```
┌────────────────────────────────────────────┐
│  渲染 / UI / 粒子 / 音效 / 相机（C#）        │  ← 游戏好玩的一半在这里
├────────────────────────────────────────────┤
│  输入采集 → Intent                          │
├────────────────────────────────────────────┤
│  sim 本地副本（Rust 原生插件，由网络输入驱动）│  ← 与服务端同一份代码
└────────────────────────────────────────────┘
```

**客户端是一个"State 可视化器 + 输入采集器"。** 零游戏规则。

**本地即时反馈不走 sim**：准星移动、力度条、武器菜单是纯 UI 状态，立即响应。只有真正的"发射"要等服务端确认——回合制下这个延迟不可感知。

### 9.2 C# 不直接读 State，读 RenderView

Rust 每帧吐一个面向渲染的精简视图：

```rust
#[repr(C)]
pub struct RenderView {
    pub tick: u32,
    pub active_team: u16, pub active_worm: u16,
    pub phase: u8, pub phase_timer_ms: u32,
    pub worm_count: u16, pub worms: [WormView; 64],
    pub proj_count: u16, pub projectiles: [ProjView; 256],
}
```

三个收益：每帧**一次** FFI 调用；内部 State 布局可自由演进不牵动客户端；C# 只需镜像小而稳定的 `RenderView`。

**地形不进 RenderView**（512 KB/帧是浪费）——走 `TerrainCarved` 事件 + `sim_terrain_blit(rect)` 按矩形取数，只更新纹理脏矩形（§3.1、§4.6）。

### 9.3 结构漂移用代码生成消灭

- `csbindgen` 从 Rust 的 `extern "C"` 定义**生成** C# 的 `DllImport` 和 `StructLayout`
- 生成文件提交进仓库，CI 重新生成后 `diff`，不一致即构建失败
- 启动时运行时断言：`Marshal.SizeOf<RenderView>() == sim_render_view_size()`

### 9.4 Unity 层红线

| 禁止 | 原因 |
|---|---|
| **Physics2D / Rigidbody2D / Collider** | 一行都不要用。所有物理在 sim 里 |
| **为地形生成网格或 Collider** | 碰撞在 sim 里采样。引擎侧一旦有了几何表示，迟早有人在引擎里做碰撞（§4.6） |
| `UnityEngine.Random` | 随机只能来自 State 里的 PRNG |
| `Time.deltaTime` 影响任何游戏状态 | 只允许用于视觉插值和 UI 动画 |
| 任何游戏规则（伤害、射程、回合判定） | 全部在 sim 里 |
| 直接读 `State` 的字节 | 只能走 `RenderView` 和 `sim_terrain_blit`，否则 `State` 布局变成跨语言契约 |

### 9.6 美术方向：扁平卡通 + 低模 3D 骨骼（已定，2026-10-31）

**决定：扁平卡通 + 低模 3D 骨骼驱动，正交相机，无写实光照。**

#### 为什么：它把最大的一笔美术开销从资产变成了代码

这个品类的美术成本大头不是「画得好不好」，是组合爆炸：

```
虫子视觉 = 状态 × 武器 × 瞄准角度
```

瞄准角是**连续的**（按键无级调整）。逐帧方案必须给每把武器画 16~32 个离散角度的持握姿态：

```
25 把武器 × 16~32 角度 × (持握 + 开火 2~4 帧) ≈ 500~1000 张单独的画
```

骨骼方案里这一项**不存在**：瞄准角是 `RenderView.aim` 驱动一根肩部骨骼的旋转，武器是 25 个静态模型挂在手部骨骼上。同一条线上差 5~10 倍。

> 判据不是「哪种画风每张图更便宜」，而是**「哪种画风能让你不用一张一张画」**。

#### 真正的理由：它让美术进度和程序进度解耦

两个精度档共享同一个美术方向：

| 档 | 虫子 | 身份 |
|---|---|---|
| 低精度 | 带眼睛的胶囊，代码驱动旋转/挤压拉伸 | **占位图，同时也是可发布下限** |
| 高精度 | 低模 + 骨骼，**同一套着色器/调色板/UI/地形** | 目标形态 |

换档不是换风格。于是：M0~M5 全程可用占位图开发；美术到位时的升级不扔掉任何已做的东西；美术一直不到位时手上那个版本本身能发。

**占位图和保底方案是同一个东西**——这是选它的决定性理由，不是成本。

#### 参数

| | 值 | 理由 |
|---|---|---|
| 调色板 | 16~24 色，**虫子高饱和 / 地形低饱和** | 虫子在屏幕上只有二三十像素高，**可读性是第一约束，不是细节** |
| 描边 | 1~2 px 外描边，深色同色系 | 剪影可读性；掩盖低模形状缺陷 |
| 光照 | **unlit + 平涂**，阴影/AO 烘进贴图 | 写实光照会让 3D 模型和平面地形打架，并立刻带来廉价手游味 |
| 地形 | 8-bit 掩码 + 纯色填充 + 表皮带（§4.6） | 已定 |
| 背景 | 2~3 层视差，渐变 + 剪影 | 最便宜的"有氛围" |
| 相机 | 正交 | 2.5D 的前提 |
| UI | 扁平色块 + 一套字体 | ~30 个界面是壳里最大工作量，风格越简单越好 |

**3D 只存在于壳里。** sim 里虫子仍然是一个整数坐标的点，§9.4 的红线一条不松。

#### 落选

| 落选 | 理由 |
|---|---|
| **像素** | 逐帧动画**没有任何复用机制**（无骨骼、无补间），那 500~1000 张瞄准姿态会原封不动回来。且"好的像素画"是稀缺的专门技能，看起来门槛低只是因为及格线下的作品也能发。**唯一翻盘条件：招到像素美术** |
| 手绘高精度 | 单帧成本最高且不可逆 |
| 写实光照 / PBR | 见上表 |
| **预渲染成 sprite sheet**（经典《百战天虫》的做法） | Unity 能直接正交渲 3D，中间这步多余；而且预渲染会把瞄准角重新变成离散的，等于自废武功 |

#### 一条被放松的约束

原先说"美术风格 M1 之前必须定，因为它牵地形位深"。**位深直接定 8-bit 即可，画风可以拖到 M6。** 8-bit 严格更强：想要像素风硬边缘，shader 里把 `smoothstep(0.47, 0.53, d)` 换成一次阈值比较就是 1-bit 效果，一行的事；反向补不回来。链条断开了。

#### 退路的方向是刻意规定的

> 如果低模 3D 读起来廉价，**退回低精度档，不要退回像素。** 退回像素等于重做全部并把组合爆炸请回来；退回胶囊只是降精度，着色器和调色板都还在。

> **判据：删掉整个 Unity 工程，服务端应该仍能完整跑完一整局游戏。**
> 这条随时可以用纯 Go 的无头测试验证——而且 CI 里本来就有（§3.5）。

### 9.5 日常迭代分工

| 做什么 | 在哪 | 频率 |
|---|---|---|
| 弹道手感、爆炸参数、地形算法、回合规则 | **`sim-dev`**（`cargo run`，2 秒） | 每天几十次 |
| 美术、UI、特效、音效、平台适配、发布 | **Unity** | 每天几次 |
| 集成（重编原生插件） | Unity | 每周 / 每版本一次 |

这个结构同时拿到 Unity 的发布管线和 Rust 的迭代速度。**它成立的唯一前提是 §9.4 的红线**——客户端零游戏规则，所以玩法能在一个没有美术的最小宿主里完整调试。

**`sim-dev` 的窗口层用 `minifb`，不是 SDL3（已改，2026-10-31）。** 理由是一条很窄的：SDL3 在 Windows 上要么 vendor 一个 DLL 要么要 cmake，而 `sim-dev` 的全部价值就是"`cargo run` 两秒一轮"——装环境的摩擦直接攻击的就是那个价值。`minifb` 给的是「一块 `u32` 像素缓冲 + 键盘」，而这恰好是 `sim-dev` 需要的全部：地形本来就是一张位图（§4.1），抛射物是几个点。

真需要音频 / 手柄 / `egui` 调试面板时换回 SDL3 或 winit+wgpu。换的代价有界：`sim-dev` 的渲染代码不到 100 行，而且它**不含任何游戏逻辑**（和 Unity 壳受同一条 §9.4 红线约束），所以换掉的是画的那一层，不是调试能力本身。

#### 实现记录（2026-11-06）：`sim-dev` 第一次有了「不是本机这一局」的模式

`cargo run -p sim-dev -- --connect HOST:PORT --seat N` 加入一局 `roomd` 的锁步对战：开局契约（`SimSpec` + 地图种子）来自 `Welcome` 而不是本机的 `golden::setup`，席位来自服务端而不是 `team_of(turn.worm)`，时钟也归服务端 —— 每轮循环 step 多少次由 `Confirm{upto}` 决定，而那是一张**许可**，不是一个请求。

红线一条没松：**联机那一半的逻辑一行都不在这个 crate 里**，它住在 `crates/roomnet`（§5.4 的实现记录）。理由是闸，不是整洁：`minifb` 在 Linux 上要 X11/Wayland，所以 `sim-dev` 在**两份 CI 文件里都被排除在外** —— 写进它的规则等于写进一个没有闸的地方。写在 `roomnet` 里，闸打在无头的 `room-check` 上（闸表后四条），于是 CI 验得到的那一半几乎等于全部逻辑。

两种模式**共用**读键盘（`controls.rs`）和画一帧（`draw.rs`）。共用不是为了省行数：两份的那天，「窗口里看着对」就不再蕴含「联机时看着对」，而那个蕴含是这个 crate 存在的全部价值。

三处因为联机而出现的差别，每一处都有理由：

- **没有本机暂停。** `P` / `.` 在联机模式下不接。服务端拥有时钟，一次本机暂停的全部表现是 `lag` 涨上去然后猛追 —— 而那看起来像一个 bug
- **`R` 不重开**，打印一行「这一局归服务端」。`L`（重放校验）留着：权威输入日志就在手里，拿它从头重跑一遍是免费的，而它问的恰恰是「这一局是它那串输入的函数吗」
- **多一个输入合成缓冲**（`controls.rs`）。瞄准发的是绝对值、基准取自落后 `Delay` 个 tick 的 `State`，所以按住 ↑ 的 6 帧会算出同一个目标角度 —— 一秒只转 1/6，还往服务端灌 6 条重复意图。缓冲记的不是「角度是多少」（sim 仍然是 `turn.aim` 的唯一权威），而是「这条请求我发过了吗」，自愈有收敛和超时两条路。**它不是权宜，它就是答案** —— 这一节原来写着「客户端预测落地之后应该被删掉」，那句话在 M4.5 第二刀被删掉了（§12：锁步里能预测的只有自己的输入，而回合制里那正好是这个缓冲 + 下面那条准星解决的东西）。热座模式下超时窗口是 0，于是它是一个恒等变换 —— 这正是它该放在共用的 `controls.rs` 而不是联机那一侧的理由
- **准星从「我请求过的那个角度」画**（`draw.rs`，M4.5 第二刀）。`Controls::requested()` 返回缓冲里那个值（还活着的话），否则 `State` 里那个；只有准星和力度条用它，别的一切仍然来自 `RenderView`。这是玩家看得见的那 100 ms 里剩下的最后一样，而它是**表现层**的活：那条线可能短暂显示一个 sim 会钳制掉的角度，自愈走 `settle` 本来就有的两条路。**一个表现层可以这样，一份第二真相不可以** —— 所以这一处只许改渲染，`Worm::muzzle` / `trig::dir` 仍然是唯一那份实现（§4.1），标题栏仍然显示确认过的 `State`

---

## 10. 录像：架构级基础设施

```
录像 = { 开局契约, 地图种子, sim_version, 三个期望哈希, 输入帧序列, 可选内容块 }
一局 20 分钟 ≈ 几 KB
```

它不是"一个功能"，它是这套架构的**副产品**，而且撑起七件事：

| 用途 | 说明 |
|---|---|
| bug 复现 | 线上崩溃 100% 本地可复现，没有"玄学 bug" |
| desync 调试 | 两端录像对比，二分定位到第一个分歧 tick |
| CI 回归 | 每次提交重放历史录像，hash 变了就是行为回归 |
| 崩溃自愈 | 快照 + 输入重放（§7.3） |
| 反外挂取证 | 重放可疑对局 |
| 平衡性分析 | bot 批量自对战 + 统计（§8.3） |
| **战局结果的持久化真相源** | 结果可以从录像重算，所以队列消息丢了也能恢复 |

最后一条很重要：**它让"战局结果不能丢"这个需求不需要 Kafka 级的持久性保证。** at-least-once + `battleId` 幂等键 + 对账任务就够了。

### 实现记录（2026-11-01）：容器落地了，而头上那个草图少了两样东西

代码在 `crates/sim/src/replay.rs`（容器）、`crates/sim/tests/replay.rs`
（10 条用例）、`crates/sim-ffi`（7 个导出）、`hosts/wazero-ffi`
（`replay` 那五行）。golden 场景从今天起**同时是一份 `.wrpl`** ——
矩阵里跑的那一局和一份放得出来的录像是同一件事，不是两件相似的事。

本节开头那个 `{ seed, sim_version, content_hash, 输入帧序列 }` 是对的，
但少两样，而两样都不是"后来想加的"：

| 少的 | 为什么非有不可 |
|---|---|
| **整块 `SimSpec`**，不只是 `seed` | 重力、风力上限、回合时限、队伍数、每队虫子数、初始血量**全都影响模拟**。只记种子的录像，在改过默认重力的那天会播出另一局，而头部看起来完好无损 |
| **期望答案**（三个哈希） | 只带输入的录像放完没有任何东西可比。它能"放"，但不能**验** —— 而上面那七件用途里有五件要的是后者 |

#### 为什么是三个哈希而不是一个

头部带 `content_hash`（武器表那一段）、`terrain_hash`（刚铺好的地图）、
`expected_hash`（跑满之后的终局）。分开钉的唯一理由是**诊断**：

| 哪个不对 | 该做什么 |
|---|---|
| `content_hash` | 武器表和录的时候不是一套（§11）—— 内容版本不对，**别放了** |
| `terrain_hash` | 同一个种子铺出了另一张图 —— 地图生成变了，老录像全作废 |
| `expected_hash` | 内容一样、输入一样，**物理变了** —— 去看代码 diff |

只钉最终哈希的话，这三件事会挤成同一个"哈希不符"，而那是一个不指向
任何地方的诊断。前两个还有一个时间上的好处：它们在**喂第一帧之前**就能
验完 —— 跑完 1000 tick 才发现武器表不对，等于白跑，而且那时拿到的诊断
正好指错方向。

#### 这个容器的价值全在它拒绝什么

而「拒绝」有一个特别的失败模式：**一条永远不被执行的拒绝分支，和一条
写对了的拒绝分支，在任何正常运行里都一模一样** —— 两者都安静。所以
`tests/replay.rs` 的主体是一张**损坏表**，每行破坏一个地方，
断言回放给出**那一个**错误；最后再加一条"这张表盖住了每一个
`ReplayErrorKind`"。于是新加一种拒绝而忘了测它是一次失败，不是一次沉默。

断言"哪一个"而不只是"失败了"，是因为把 `ContentHash` 的分支写成返回
`StateHash` 不会让任何别的测试变红 —— 而那恰好是把人往反方向送一整天的
那种错。

#### 分段下标按**名字**查

`content_hash` 取 `hash::SEGMENT_NAMES` 里叫 `"weapons"` 那一段，用一个
`const fn` 按名字找下标，而不是写死 `2`。写死能跑，但分段重排的那天，
`content_hash` 会开始装着地形的哈希 —— 两边都是合法的 `u64`，每条检查
都通过，只有诊断是反的。改名或删段现在是**编译失败**。

#### 文件真的落盘，而且是在 wasm 上

`sim` 里零 I/O（`no_std` 连 `File` 这个符号都没有），所以读写在宿主侧。
`hosts/wazero-ffi` 把头部和帧拼成字节、写进临时目录、**重新从磁盘读回来**
再交给 `sim_replay_run`：

```
replay   528 bytes = 128 header + 20 x 20 frames, magic "WRPL"  OK
replay   528 bytes survived a round trip through sim-golden.wrpl  OK
replay   played back from disk, 0xfafc2545691994d2  OK
replay   a non-replay file is rejected as BadMagic  OK
replay   one flipped bit in frame 3's aim is rejected as StateHash  OK
```

刻意不复用手里那份字节：要验的是**写-读往返**，而复用会让这整段退化成
一次内存拷贝。往返正是长度算错、字节序搞反、头部和帧之间少对齐一次的
地方，而一份从没落过盘的"持久化真相源"是一句空话。

#### 最后那一行曾经报过 FAIL，而那是它第一次真的说话

第一版翻的是**第 0 帧**的 `angle`，而那一帧是 `walk` —— sim 对 `Move`
意图根本不读 `angle`（§5.1：每个意图只读它自己那几个字段）。于是录像被
改过了却放得一字不差。

那不是假警报：**"改了一个字节"不等于"改了这一局"**。一份录像里有大把对
结果毫无影响的字节（未用字段、填充），拿它们做取证演示会得出一个过强的
结论。现在这条检查**先找出第一条 `Aim`** 再翻它的角度，而不是信"第 0 帧
的第 4 个字节总是要紧的"。

#### 容器版本和 sim 版本是两件事，而后者刻意不宽容

版本 1 由 128 字节头部和 20 字节一条的输入帧组成，播放器加载内建内容。
自定义内容用版本 2，在最后一帧后附上完整的 320 字节 `Content`（武器表和规则表）。
播放器校验并加载这份内容，再比对开局的内容指纹和地图指纹。
`roomd -rules ... -record ...` 写出这种文件，`roomcli -replay ...` 直接读取。

`abi_version`（= `SIM_VERSION`）管 sim 的协议版本，不等就**拒绝放，不
尝试**。这是 §9 那条结论的落地：格式宽容让新代码能**解析**旧录像，但用
v2 的物理跑 v1 的输入，播出来的不是当时那一局。解法是 §16.1 的版本归档
（播放器加载录像声明的那个版本的 wasm），**永远不写迁移代码**。

`sim_semver` 那 16 个字节现在是全零，而这不是忘了填：归档还不存在，
填一个假的 `"0.1.0"` 会让人以为它已经在了。

---

## 11. 内容数据化

当前的文本入口是 `roomd -rules`、`matchd -rules` 和热座的 `sim-dev --rules`。
同一个 `key = value` 文件能覆盖规则表，也能通过 `weapon.<槽位>.<字段>` 覆盖武器数值。
宿主在开局前校验整份内容。联机通过 `Welcome` 下发，自定义录像也保存完整内容块。
支持的字段见 [README 的内容配置说明](README.md#换内容roomd--rules)。

武器、地图、角色参数全部走配置文件（JSON）+ 热重载。sim 只读配置，不硬编码数值。

**一个必须现在就做的坑**：房间加入时校验 `sim_version + content_hash`。

不一致就拒绝加入。否则一个老版本客户端进了新版本房间，模拟会在第一次武器参数不同的时候静默分叉——表现为"玩家说自己明明打中了"。

---

## 12. 故意不做的事

| 不做 | 原因 |
|---|---|
| Rollback netcode / 客户端预测 | **回合制不需要，而且这一条已经从路线图里删掉了**（M4.5 第二刀，2026-11-07）。理由不是工作量：锁步里**能**预测的只有自己的输入，而回合制里"自己的输入"就是当前这只虫子的瞄准 / 力度 / 走位 —— 对手的炮弹、风、地形全是服务端定序之后才存在的，预测它们就是在猜一个还没发生的定序。那份"自己的输入"已经由两样东西解决：`controls.rs` 的输入合成缓冲（绝对值的基准问题）和 `draw.rs` 的准星（从"我已经请求过的角度"画）。真上一套预测，本地 `State` 会成为第二份真相 —— 那正是 `rejoin` 那道闸和总纲 ① 在防的东西。延迟剩下的部分藏在回合切换里。见 §5.4、§9.5 |
| UDP | TCP 足够 |
| 物理引擎（Box2D / PhysX） | 可破坏地形要频繁重建碰撞体；且不保证跨平台确定性，与锁步根本冲突 |
| PhysX / Blast 的破坏功能 | 那是**预碎裂**破坏（沿预设裂纹断开），做不到"任意位置挖任意半径的洞" |
| ECS | 实体只有几十个，定容结构体数组更简单且 blob 友好 |
| 3D | Worms 3D/4 是系列公认最弱两作，Team17 自己回到了 2D；触屏 + 3D 自由视角 + 精确瞄准是灾难 |
| gRPC / protobuf **作为游戏协议** | gate 必须对游戏协议无知；sim 不能依赖第三方库；输入帧本来就极小（见 §6.6）<br>**但服务间传输层用 gRPC 是对的**（§6.5） |
| Kafka / NATS | 量级差四个数量级；Redis 已是硬依赖 |
| **把 sim 写成 C#** | **服务端（Go + wazero）无法加载它，确定性锁步当场死亡** |
| 分布式房间（第一版） | 单机几百房间无压力 |
| 二进制协议（第一版） | 输入帧本来就极小，JSON 的可调试性在前期更值钱 |
| **悬空坍塌（第一版）** | 地形系统里最贵的一块（≈ 其余全部的 2~3 倍），而**经典《百战天虫》也没有**——它的地形是静态 mask，girder 工具甚至允许玩家主动造浮空平台（§4.7） |
| 程序化地图生成（第一版） | 多一个确定性表面。手绘 PNG 烘成密度场，生成整个在确定性边界之外（§4.8） |
| 地形网格 / Collider | 碰撞在 sim 里采样；引擎侧的几何表示会诱发在引擎里做碰撞（§4.6、§9.4） |
| 多边形 CSG 做地形 | 布尔运算依赖浮点几何谓词，一个谓词翻转就换一套拓扑（§4.11） |
| **玩家间交易**（架构级，不只是第一版） | 它把经济从"每人一本账"变成"一张转账图"，而每个经济漏洞都住在那张图里：托管、双边原子性、交易诈骗客服、RMT/打金、反欺诈面。本品类的经济深度撑不起（§20.1） |
| **软通货 → 硬通货 兑换** | 反向可兑换会让所有软通货产出点变成实质上的发钞权——一个奖励数值配错就是通胀事故，而不是手感问题（§20.1） |
| 行式钱包（一行一币种） | 多币种扣款要靠加锁顺序纪律防死锁；列式用单行锁白送同样的安全（§20.3） |

---

## 13. 真实弱点

诚实清单：

1. **定点数开发体验差**——调试时看到的是 `65536` 而不是 `1.0`。需要早期就做好调试输出格式化
2. **物理手感调优是最大时间坑**——"重力多少才爽"没有正确答案，只能试几百次。这是 `sim-dev` 存在的主要理由
3. **Unity 渲染/平台层 bug 无源码可查**——真实风险，无法完全缓解。对策：用 LTS 版本、不用新特性、2D 走最保守管线
4. **三语言的认知负担**——Rust / Go / C#，虽然 C# 那层很浅
5. **所有玩法 bug 都是你的 bug**——没有引擎社区帮你踩坑
6. **触屏操控要重新设计**——Worms 的键盘操作移植到触屏不是加虚拟摇杆就完事
7. **瞄准辅助外挂防不住**（§5.4）
8. **iOS 发布必须有 Mac**——没有退路
9. **国内渠道 SDK 要一家家接**——Unity 有 package 但仍有工作量；且涉及团结引擎分支
10. **版号**——个人开发者基本拿不到。海外先发（Steam / Google Play / App Store 不需要版号），国内走发行商
11. **`Scratch` 的未初始化读取是最隐蔽的一类不同步**——它能通过除"三预填"之外的全部 CI，只在线上偶发。唯一的守法是 §3.5 的 12 次运行矩阵，必须从 M0 就在
12. **玩法块的完成条件是"好玩"，不可估**——它排在最前面，方差会推倒后面所有日期（§19.3）
13. **美术可能才是真正的关键路径**——每件武器一套虫子动画，25 件 = 25 套。程序员普遍低估它（§19.3）

---

## 14. 路线图

```
M0  Rust no_std sim 骨架 + Fx 定点数 + 一颗炮弹的抛物线 + Scratch 进签名
    + sim-dev 窗口 + Unity DllImport 打通 + 出一个 APK 和 IPA 装真机
    + 真机上跑通一条 protobuf 控制平面消息（验 IL2CPP 兼容性）
    └─ 风险全部前置。这一步卡住就要改选型，不能留到 M6

M1  地形密度场 + 爆炸挖洞 + 碰撞查询 + 子步进 + 法线 + Unity R8 纹理渲染
    （悬空块脱落 = 可选，建议不做，见 §4.7）
    └─ 位深直接用 8-bit（§4.9 已定）。**画风不再阻塞这一步**（§9.6）
    └─ **sim 侧 ✅ 2026-11-01**（§14 的 M1 验收表）。Unity 那一块随 §0.5 顺延

M2  回合制状态机 + 武器系统 + 两队本地热座            ← 此时"能玩"了
    └─ **sim 侧 ✅ 2026-11-01**（§14 的 M2 验收表）。手感调参和 Unity 壳随 §0.5 顺延

M3  确定性验收门：CI 四目标 × 三预填 = 12 次 hash 比对 + 录像回放器
    + 分段哈希与 rejoin 测试（§3.5b）                  ← 必须在 M4 之前
    └─ 这是整个路线图里唯一不可调换的顺序
    └─ **分段哈希 + rejoin ✅ 2026-11-01**（§3.5b 的实现记录）：
       两侧各一份，且用注入 bug 验证过"只有它会变红"
    └─ 矩阵的 12 格现在是：**9 格原生验过**（linux-gnu + wasip1 在 CI 里，
       windows-msvc 手跑），**第 3 列的指令集那一半由 aarch64 交叉编译
       + qemu 在 CI 里覆盖**。缺的是 darwin ABI 那一半 —— 卡在"没有
       Mac"，不卡在代码
    └─ **录像容器 `.wrpl` ✅ 2026-11-01**（§10 的实现记录）：golden 场景
       同时是一份录像，在 wasm 上经真实文件往返放出同一个哈希；
       11 种拒绝每一种都有用例，而其中一条检查曾经报过 FAIL
    └─ ~~剩下的是**播放器 UI**（时间轴、拖拽、逐 tick 单步）~~ **✅ 2026-12-21**（Unity 壳里：进度条、
       暂停、逐 tick 单步，`ReplayPlayer.Seek` 从头重放到那个 tick；只编过、没在编辑器里拖过，见 HANDOFF §5）

M4  Go 服务端 + wazero + 房间 + 网络对战（两人联机）
    └─ **第一刀 ✅ 2026-11-05（无头）**：`hosts/roomd` + `hosts/roomcli`，
       `core/`（RoomLogic / TickDriver / Recorder / RoomCaps / wire）+
       `worms/`（simhost / msg / LockstepRoom / record）。判据不是宿主自己
       算出来的：**三个进程**（一个服务端 + 两个客户端）各自独立 step 1000
       tick，三个终局哈希都等于 `sim_golden_hash()`，而权威输入在那条 TCP
       连接上只传过一次。见 §5.4 的实现记录
    └─ 闸表 `scripts/roomd-gates.sh`：**12 条绿 + 14 条必须红**
       （bad-version / bad-behavior / stamp-tick / spoof-seat /
       drop-frame / skip-intent，加上原生客户端的后两条，
       再加上 M4.5 第三刀的 takeover-off 和 M5 第一刀票据的五条）。写它的时候
       `-skip-intent` 真的没红过 —— 另一条发送路径绕过了那个开关，
       于是五条"绿"当时一文不值
    └─ **第二刀 ✅ 2026-11-06（有头）**：`crates/roomnet`（协议 + 锁步
       客户端，无窗口依赖）+ 无头 bin `room-check` + `sim-dev --connect`。
       于是协议有了**两份独立实现**（Go / Rust），客户端的 sim 有了
       两种构建方式（wasm / 原生），而「它们在一条真实连接上还相等吗」
       由 `mixed` 和逐字节的 `statebytes` 两道新闸管着。见 §5.4、§9.5
    └─ 剩下的：gate / match / 大厅（M5）。bot 填席位 ✅（M4.5 第三刀：
       **能力**到位，编排仍在 M5）。客户端预测**不做** —— 见 §12

M4.5 ├─ **第一刀 ✅ 2026-11-06**：sim 的投机 + 回滚（`crates/sim/src/undo.rs`，
     │  §8.2 ③）。写时复制瓦片的撤销日志、6 个新导出、`tests/speculation.rs`
     │  9 条闸、`wazero-ffi` 的 `undo` 两行（wasm 里经 FFI 指针再验一遍）。
     │  `State` 没加一个字节，所以 `M0_HASH` 仍是 `0xe77e7b8f50af16a3`
     ├─ **第二刀 ✅ 2026-11-07**：bot v0（`crates/bot`）—— 投机机制的第一个
     │  生产调用者。`Arena::rollout` 把回滚挪进函数体（原则一变成结构性的）、
     │  `tests/bot.rs` 7 条闸、无头 bin `bot-match`（进了 `native:linux`）。
     │  顺带两件：准星改从 `Controls::requested()` 画（表现层，§5.4），
     │  以及把路线图里那条「客户端预测」删掉（§12）
     ├─ **第三刀 ✅ 2026-11-08**：bot 上线（`crates/bot-seat`）—— 一个真正的
     │  客户端进程。原则一从注释变成类型（`Client` 只给 `&State`）。
     │  顺带两件使能改动：`roomnet` 的快照 apply（断线重连在 Rust 侧第一次
     │  真的能用）和 `roomd -allow-takeover`（**默认关**，没有身份这件事
     │  写在帮助文字里）。三道新闸 bot-fill / takeover / takeover-off。
     │  见 §5.4、§8.3、§8.5
     └─ 这一刀的三行结账：**投机机制 ✅ / bot v0 ✅ + 上线 ✅ /
        客户端预测 ❌（见 §12）**

M5  gate + match + 账号 + 大厅 + L1b 经济与进度（§20）
    └─ 验收走 §20.10 的五道证伪闸，其中两道是"把机制拆掉必须变红"的配对验证
    └─ **第一刀 ✅ 2026-11-30**：接入网关 + 票据身份（`hosts/gated`、
       `core/wire/ticket.go`、`MsgAuth`）。Ed25519，gate 签、房间只拿公钥验；
       `-allow-takeover` 和 `CapTakeover` 绑在一起，M4.5 第三刀欠的那笔账
       付了。闸表 19 → 26（2 绿 + 5 必须红），见 §5.4 的实现记录。
       **`gated` 只有 `-dev`**：管道是真的，账号来源还是假的
    └─ **第二刀 ✅ 2026-11-30**：撮合器 + 托管编排（`hosts/matchd`、
       `core.RoomSpec.AbandonAfter`、`roomd` 的 botworker 替身）。排队、凑局、
       等不到人就填 bot；一局里掉线超过宽限的席位由**房间自己**判定放弃、
       交给 bot —— 撮合器在开局之后一句话都不说（§2 的箭头）。M4.5 第三刀欠的
       「编排」付了。闸表 26 → 31。`sim-dev --match` 让窗口能经撮合器开打
    └─ **第三刀 ✅ 2026-11-30**：账号存储（L1a 身份，§20.2）。`gated -db
       memory|postgres://…`：player / player_auth / player_session，没有密码
       （登录是平台担保外部 ID；今天 `dev` 平台，`steam` 插同一个接口）。
       会话签真人票、服务凭据只签 bot 票，matchd 的身份来自会话。PG 那一份只在
       CI 里跑（`GATED_REQUIRE_PG=1`）。闸表 31 → 37。见 §5.4 的实现记录
    └─ 还是替身的那几样：一局一个 `roomd` 进程（不是 §6.5 的多房间 battle +
       gRPC `StartBattle`）、botworker 是本机 `exec`（不是 Redis Stream）、
       队列在内存里（matchd 重启 = 队列清空）、`dev` 平台信任名字（`steam`
       平台还没有）

M6  美术 / UI / 音效 / 打磨 + 平台适配

M7  Steam 发布 + 海外移动商店

M8+ 国内发行（发行商 + 版号 + 渠道 SDK + 实名防沉迷）

M4.5  bot v0 ✅ 2026-11-07 / bot 上线 ✅ 2026-11-08（插在 M4 和 M5 之间，见上）
      └─ 一旦有 bot，M5 之后的所有测试都不再需要凑人
```

### M0 的验收标准（Definition of Done）

M0 的交付物**不是能跑的 demo，是一组被 CI 证明的性质**。六条，全部可验证：

| # | 判据 | 状态（更新至 2026-11-05） |
|---|---|---|
| ① | `cargo test` 通过 Fx 的 property test：结合律、饱和边界、除零、`isqrt` 精确性、**乘法走 i64 中间值且不溢出** | ✅ 157 个测试（M0 时 51 个，M1 时 78 个，M2 时 121 个，M4 时 136 个，M4.5 两刀后 157 个），debug 和 release 同哈希 |
| ② | **4 目标 × 3 种 scratch 预填 = 12 次运行**，同一份录像，12 个最终 State hash 全等 | ⚠️ **9 格 ✅ 原生**（windows-msvc + wasip1 + **linux-gnu**，× 3 预填），**第 3 列的 3 格拿到 ISA 那一半**（交叉编到 `aarch64-unknown-linux-gnu` + qemu-user，哈希和 x86_64 逐位相同）。~~缺的是 `aarch64-apple-darwin` 的 **darwin ABI 那一半** —— 要一台 Mac~~ ✅ **2026-11-30 补齐**：GitHub Actions 的 `macos-latest`（Apple Silicon）跑了 `aarch64-apple-darwin` 那一格，`determinism matrix (12 cells)` 全绿（run 46422454543，commit `b15fb09`）。之前一直缺它，是因为 workflow 写的 `macos-14` 被 GitHub 下线了 —— 那一格每次开跑 1 秒就被取消，矩阵 job 随之 skipped，而 skipped 不是红的。qemu 不记成第 5 列：同一个指令集，是替身不是新维度 |
| ③ | wazero 加载 `sim.wasm`，步进 10,000 tick，hash 与原生一致 | ✅ **两半都成立**：`sim-check.wasm`（WASI）和 `sim_ffi.wasm`（指针驱动，导入表为空）各跑 10 000 tick，哈希和原生逐位相同。见 `hosts/wazero-check` 和 `hosts/wazero-ffi` |
| ④ | `sim-dev` 里：一发炮弹飞出去、挖出一个洞、洞的边缘是抗锯齿的 | ✅ **2026-11-01（M1）**：密度场地形、爆炸挖洞、软边。洞的边缘在窗口里是单独一个颜色（`C_TERRAIN_SOFT`），所以"软"是肉眼可验证的，不是一句承诺 |
| ⑤ | **Unity 真机包能装能跑**，显示同一个洞，一条 protobuf 控制消息往返成功 | ⬜ 按 §0.5 降级为 PC 构建 |
| ⑥ | **以上全部在 CI 里**，不是"在我机器上能跑" | ⚠️ **9 格在 CI 里**：`.gitlab-ci.yml` 2026-11-05 第一次全绿（runner tag `evol-dev`，docker executor，`rust:1.99.1-bookworm` + `golang:1.25-bookworm`，六个 job 约 15 分钟，其中 `roomd:gates` 一个人占 672–746 s），覆盖 linux-gnu、wasip1、以及 aarch64 的 ISA 那一半。~~剩下的：Windows 三格仍是开发机手跑，darwin 那一半要一台 Mac。~~ ✅ 2026-11-30：GitHub Actions 上 Windows / Linux / darwin 三列原生 + wasm 全在 CI 里，12 格矩阵全绿（run 46422454543）。`.github/workflows/ci.yml` 留着备镜像用，但在自建 GitLab 上**永远不会被触发** |

**已经立住的额外机制**（不在原验收表里，但属于同一类）：

- `sim::golden`——golden 场景、三种预填、**和期望哈希**住在 `sim` 里，不在 `tests/` 里。于是每个目标都能自己判断对不对，矩阵不需要把哈希当 artifact 传递；而且三种预填只有一份实现，不会出现"漏填 `spans` 的那个宿主永远通过"
- `tests/determinism.rs::golden_replay_matches`——第一份 golden 录像的哈希被钉成常量。改物理行为它就变红，**这是特性**：变红时要做的是确认"这次变化是有意的"
- `tests/trig.rs::table_is_frozen`——三角表的内容哈希被钉住。表就是 sin 在这个 sim 里的定义（§3.7），所以它是一份永久资产，不能被"顺手重新生成"
- `rust-toolchain.toml`——编译器版本被钉住。已验证 1.75.0 → 1.99.1 跨 24 个小版本没有改变任何一个哈希；升级流程是"改版本号 → 跑 `scripts/matrix.sh` → 哈希没变才提交"
- `hosts/wazero-check` 本身被反证过：只改原生那一侧的一个物理常量，比对器立刻报 `DIFFERS`、把范围缩到 `segment #1 projectiles`、退出码 1。**一个永远通过的比对器和没有比对器是一回事**
- `hosts/wazero-ffi`——第一个真实形状的宿主：自己在线性内存里开 arena、自己填 `InputFrame` 的 20 个字节、自己收事件、自己按 `sim_carved_rect` 给的矩形读地形。三件事因此变成可验的：① `sim_ffi.wasm` 的**导入表为空**（于是"宿主偷偷影响了结果"在这条路上不可能发生）；② 宿主 blit 出来的地形字节 FNV 之后等于 `sim_hash_segments` 的地形段（于是一个画错图但哈希照样绿的 stride bug 会红）；③ 预填从"按字段"变成"**按字节**"——整个 arena（含 `state`）被刷成 `0x00` / `0xFF` / splitmix64，而按字段的预填会漏掉它不知道的字段

### M1 的验收标准（sim 侧，2026-11-01）

| # | 判据 | 状态 |
|---|---|---|
| ① | 密度场是 `State` 的一个字段，挖洞**只动脏矩形** | ✅ `carve_touches_nothing_outside_the_returned_rect` 扫全图逐格比对，外加一条"真的改了东西"的证伪闸 |
| ② | `carve_circle` 返回的矩形 == 宿主拿到的矩形 | ✅ 两条：`carve_returns_exactly_the_rect_the_host_would_compute`（sim 内两个函数一致）和 `the_rect_a_host_reaches_through_the_event_is_the_rect_that_was_carved`（**顺着事件走到的**那个矩形一致，含带小数的 `pos` 和一个整体界外的爆炸）。宿主现在不自己算——它问 `sim_carved_rect`（§4.1） |
| ③ | 同一 tick 多次重叠爆炸**与处理顺序无关** | ✅ `carving_is_order_independent`，配一条"两个圈真的重叠了"的证伪闸 |
| ④ | 地形进哈希，而且**最后一格也进** | ✅ `hash_is_sensitive_to_every_byte_of_state` 的两条新用例（挖一个洞、翻最后一格的位） |
| ⑤ | `State::init` 写满每一个字段（地形 512 KB 全在内） | ✅ `init_is_independent_of_prior_contents`：全 `0xFF` 和全 `0x00` 两块内存各 `init` 一次，哈希必须相同 |
| ⑥ | golden 录像**真的挖到了土** | ✅ `golden_script_covers_every_termination_path` 多一条 `TerrainCarved` 断言。没有它，一份六发全部空爆的录像会绿得一模一样 |
| ⑦ | 12 格矩阵在新的 `State` 尺寸下仍然全等 | ✅ 本机 6 格（含 wasm）逐位相同，总哈希和三个分段哈希都对齐 |

**M1 改掉了一条基线。** `M0_SCRIPT` 的六个发射点原先在 `y = 468`，而密度场地表在 `y ∈ [276, 428]`——老坐标在**地底下**，六发炮弹会在出生那一刻原地爆炸。那种录像的哈希看起来和一份好录像的哈希一模一样。

所以 `M0_HASH` 从 `0x7892ff0ac1c31c5f` 变成 `0x247fa87564d525e7`，这是**宣布旧基线作废**，不是修一个 bug——`sim::golden` 里有一张历史表，每一行都是一次有意的行为变更（§17.7：golden 录像是永久资产）。守住它的是 `test_map_leaves_every_muzzle_in_the_air`——它对**任意地图种子**断言，不是只对那一个碰巧试过的种子。这件事只有在测试地图"只有相位随种子变、振幅不变"时才办得到，所以那个性质本身也是一条被测试钉住的设计约束。

**M1 没做的三件事**（都是有意的）：Unity 侧的 R8 纹理上传（§0.5 顺延，`sim_terrain_blit` 和它的测试已经就位）、悬空块脱落（§4.7 的范围决定，派生数据表里已经改成"不做"）、以及 `Scratch` 那一维目前是**空转的**——挖洞纯局部，没有任何代码读 `Scratch`，所以三种预填检查的是一条还没有人走的路。这一条写在 `scratch.rs` 里，因为**一个空转的检查看起来和一个有效的检查一样绿**。

### M2 的验收标准（sim 侧，2026-11-01）

M2 的 sim 侧和 M1 一样，交付的**不是能玩的 demo，是一组被 CI 证明的性质**。
手感调参（伤害曲线、射程、走路速度）和 Unity 壳按 §0.5 顺延 —— 它们需要的是
一双眼睛，不是一条断言。

| # | 判据 | 状态 |
|---|---|---|
| ① | 回合状态机的全部新状态在 `State` 里，因此**在哈希里** | ✅ `Turn` / `[Worm; 16]` / `WeaponTable` 都是 `State` 的字段，`hash_is_sensitive_to_every_byte_of_state` 覆盖它们。`SIM_VERSION` 1 → 2 |
| ② | 回合**永远会推进**，哪怕没有任何输入 | ✅ `the_turn_always_advances_even_with_no_input_at_all`。一个会卡死的状态机的哈希一样稳定 |
| ③ | 三条出口（超时、主动结束、死了）和三种弹丸结局都在 golden 场景里走过 | ✅ `golden_covers_every_turn_exit_and_every_projectile_fate`，外加 `a_dead_worms_turn_ends_even_without_a_clock` |
| ④ | 不该被接受的输入**一条都不进** | ✅ `inputs_are_ignored_outside_the_aiming_phase_and_from_other_seats`、`one_shot_per_turn`、`an_empty_weapon_slot_can_be_neither_selected_nor_fired` |
| ⑤ | 风每回合只抽一次，而且只影响标了 `W_WIND` 的武器 | ✅ `rng_is_drawn_exactly_once_per_turn`、`wind_is_constant_within_a_turn_and_only_affects_marked_weapons`。RNG 抽取次数本身是哈希的一部分，所以"多抽一次"是不同步，不是手感问题 |
| ⑥ | 三种死法都扣血、都发事件、顺序固定 | ✅ `a_lethal_blast_emits_impact_then_carve_then_damage_then_death`（爆炸）、`fall_damage_starts_past_the_safe_drop` / `a_long_enough_fall_is_lethal`（摔）、`falling_out_of_the_world_kills_outright`（掉出世界） |
| ⑦ | 胜负判定：一队全灭、同归于尽、只有一队的布局 | ✅ `game_over_names_the_surviving_team`、`a_mutual_wipe_is_a_draw`、`a_single_team_layout_is_over_immediately`（最后一条**不需要特例代码**，它走的是同一条路径） |
| ⑧ | 派生数据只有一份实现，而且**宿主能问到** | ✅ `phase_predicates_have_exactly_one_implementation`、`team_is_derived_from_the_slot`、`alive_teams_is_a_mask_not_a_count`；FFI 侧是 `sim_accepts_input` / `sim_muzzle` / `sim_game_over` / `sim_place_worms` |
| ⑨ | 非法 `phase` 字节不是 UB | ✅ `an_illegal_phase_byte_repairs_itself` —— `Turn::phase` 是 `u8` 而那个字节来自内存（录像、宿主回传），所以解码必须有一条 `None` 分支 |
| ⑩ | 12 格矩阵在新的 `State` 尺寸和新的开局契约下仍然全等 | ✅ 本机 6 格（含 wasm 的指针路径）逐位相同，7 个分段哈希都对齐 |
| ⑪ | **宿主数得出"这一局真的在玩"** | ✅ `wazero-ffi` 的 `events` / `m2` 两行：6 个回合、4 发炮弹、3 个洞、1 次掉血，而且 `WormDied` 总是紧跟 `WormDamaged`。哈希相等不蕴含有游戏 |

**M2 改掉的两条基线。** `M0_HASH` 从 `0x247fa87564d525e7` 变成 `0xe77e7b8f50af16a3`，`SimSpec` 从 16 字节变成 24 字节，`M0_SCRIPT` 从 6 条变成 14 条。前者是**宣布旧基线作废**（`sim::golden` 的历史表里有这一行）；后者是一个跨语言契约的变更，所以宿主侧那份手抄的镜像由 `sim_spec_size` 和 `sim_golden_spec` 两道闸守着 —— 填错 24 个字节里的任何一个，报出来的是"spec 不一致"，不是一个不指向任何地方的哈希不一致。

**M2 的一次真实事故，写在这里因为它的教训是通用的。** 宿主侧手抄事件 `kind` 表的时候我抄错了顺序（把 `WormDamaged = 5` 抄成了 `TurnBegan`）。那次抄错**通过了当时的每一条检查**：哈希对、计数对、没有未知 kind —— 唯一的症状是诊断那一行写着「TurnBegan=1 WormDamaged=6」，而真相是「打中了 1 次、换了 6 次手」。

> **一条读起来很正常的日志，比没有日志更坏。** 矩阵红的时候，第一个被信任的就是它。

所以这件事也换成了机制：`EventKind::name()` 住在 sim 里，`sim_event_kind_name` 把它递给宿主，`wazero-ffi::checkKinds` 把宿主那张表逐个问一遍。诊断本身现在也有闸了。

**M2 刻意没做的**（都是范围决定，不是遗漏）：击退（要给 `Worm` 加速度字段，会再动一次 `State` 布局）、手雷弹跳（要反射 + 能量损耗模型，而引信空爆已经够验状态机）、落水淹死（水位是一条**内容**，该和 `Rules` 一起进表）、把 `MAX_STEP` / `MAX_FALL` / `SETTLE_TICKS` 移进 `Rules` 内容块（§11，要先有上传口）。武器表和地图现在走 `sim_load_default_weapons` / `sim_load_test_map` 两个**内建**入口，它们的文档第一行就写着"这不是管线"。

### M3 的验收标准（2026-11-05，三道闸全部有，第一道还缺 darwin 那一半）

M3 交付的是**三道闸**，而它们攻击的是三件**互不蕴含**的事。这一点是整节的
要点：前一道闸全绿不说明后一道会绿，所以三道都得在。

| # | 判据 | 它攻击什么 | 状态 |
|---|---|---|---|
| ① | 4 目标 × 3 预填 = 12 格哈希全等 | 同一份输入在不同 CPU / 不同后端上算出不同结果 | ⚠️ **9 格原生 ✅**（其中 6 格在 CI 里，`.gitlab-ci.yml` 2026-11-05 第一次全绿），**第 3 列的 ISA 那一半也 ✅**（aarch64 交叉编译 + qemu，在 CI 里）。~~缺的是 darwin ABI 那一半~~ ✅ **2026-11-30 补齐**：GitHub Actions 的 `macos-latest`（Apple Silicon）跑了 `aarch64-apple-darwin` 那一格，`determinism matrix (12 cells)` 全绿（run 46422454543，commit `b15fb09`）。之前一直缺它，是因为 workflow 写的 `macos-14` 被 GitHub 下线了 —— 那一格每次开跑 1 秒就被取消，矩阵 job 随之 skipped，而 skipped 不是红的 |
| ② | **分段哈希 + rejoin**（§3.5b） | 模拟把状态藏在 `State` 外面（静态变量、wasm global、跨调用的 `Scratch`） | ✅ 两侧各一份（`tests/rejoin.rs` 5 条用例 + `wazero-ffi` 的 `rejoin` 那一行），并用注入 bug 验证过"只有它会变红" |
| ③ | **录像容器 `.wrpl`**（§10） | 一局在磁盘上待一段时间、被另一个进程读回来之后放不出原来那个结果 | ✅ golden 场景同时是一份录像；`wazero-ffi` 在 wasm 上经真实文件往返放出同一个哈希；11 种拒绝每一种都有用例 |

为什么三件事互不蕴含，各举一个反例：

- ① 全绿而 ② 红：一个用静态变量缓存上一 tick 的 sim，在同一个进程里连续
  跑同一个场景照样给出同一个哈希。**12 格一格都不会红**，只在玩家中途
  重连的那一局暴露。这个反例是真的跑过的（§3.5b 的注入实验）。
- ①② 全绿而 ③ 红：一个把头部长度算成 120 而不是 128 的宿主。那个数**只在
  拼文件和切文件的时候用得到** —— 内存里的路径一次都碰不到它，于是前两道闸
  看不见它，而录像读回来第一帧就错位。（这也是 `wazero-ffi` 里头部和帧占
  **两块**独立 arena 的原因：文件里它们是连续的，靠"头部后面紧跟着帧"那个
  巧合，一个算错了头部长度的宿主照样能跑。）
- ③ 绿而 ① 红：录像在**一个**目标上往返成功，不说明另一个目标放得出来。
  ③ 的实现（`sim::replay`）在矩阵的每一格里都编，但只在跑得起 Go 的那几格
  里被**执行**。

**M3 剩下的那一块不在 sim 这边。** 播放器 UI（时间轴、拖拽、逐 tick 单步）
要的是 §16.1 的版本归档和一个壳；容器这一层 —— 也就是"放出来对不对"这件事
—— 已经闭合了。

### M0 存在的理由：四个可能推翻架构的发现

| 发现 | 后果 |
|---|---|
| IL2CPP + protobuf AOT 失败 | Unity 重新定价（§16.6 的唯一翻盘闸） |
| **wasm hash ≠ native hash** | **sim 的语言与工具链选择整个重开** |
| wazero 性能折扣 > 2× | 考虑直接链接（放弃沙箱隔离） |
| Q16.16 精度/量程不够（弹道累积、速度溢出） | 换 Q32.32 或重新标定数值量程 |

> 这四条就是 M0 存在的理由。它们全部在几周内可知，而且全部在后期不可知。

### 关于 M3 的位置

**M3 必须在 M4 之前，这是唯一不可调换的顺序。**

如果先做网络再做确定性验收，你会在"网络 bug"和"确定性 bug"的笛卡尔积里调试——两类 bug 表现完全一样（玩家看到的状态不一致），但原因和修法完全不同。先把确定性钉死，之后所有不一致都只可能是网络问题。

### 关于 M2

M2 是**可玩性验证点**。到这里你应该能自己玩两队热座，并判断"这个弹道手感对不对、爆炸范围爽不爽"。

**如果 M2 不好玩，后面全是白做的。** 网络、服务端、bot 都不会让一个手感不对的游戏变好玩。

---

## 16. 长周期开发的架构准备

> 前提：开发周期以年计，时间不是约束条件。
> **这不意味着顺序不重要**——它意味着每一步可以做扎实，不意味着可以乱序做。

时间充足把约束从"进度"换成了另外两个：**跨年度的代码腐烂**，和**你自己在第三年还能不能看懂并推进它**。下面全部是针对这两个的。

### 16.1 最重要的一条：sim 版本化归档

三年里你必然会改武器数值、修物理 bug、改 State 布局。那么一个一年前录的录像，在今天的 sim 上重放会得到不同结果，甚至直接崩。

四种应对，只有一种是对的：

| 方案 | 代价 |
|---|---|
| 给每次 State 变更写迁移代码 | 永无止境、极易出错 |
| 定期废弃老录像重录 | 丢掉历史，CI 回归库清零 |
| 只保证同一大版本内兼容 | 比上面好，但仍然丢历史 |
| **归档每个发布过的 sim 产物，按版本加载** | **几 MB 存储，零迁移代码** |

具体做法：

```
artifacts/
  sim/
    v1.0.0/  sim.wasm  content.json  abi_version=1  sha256
    v1.1.0/  sim.wasm  content.json  abi_version=1  sha256
    v2.0.0/  sim.wasm  content.json  abi_version=2  sha256
    ...
```

- 每个录像头部记 `sim_version + content_hash`（这条已在 §11）
- 回放器按录像声明的版本，**加载对应那份归档的 wasm 和配置**
- **永远不写迁移代码。老录像永远能精确重放。**

两个必须注意的细节：

1. **配置文件必须和 wasm 一起归档。** 武器 JSON 改了数值，行为就变了——只归档 wasm 没有意义。归档单位是 `(sim.wasm, content.json)` 这个**对**。
2. **ABI 要单独版本化。** 导出一个 `sim_abi_version()`，宿主启动时校验。ABI 变更保持罕见且**只增不改**（加新函数，不改老签名），这样一个回放器宿主能加载所有历史版本。

> 这个方案能成立，完全是因为 sim 是一个**沙箱化的 wasm 模块 + 稳定 C ABI**。如果 sim 是编进客户端的一坨 C++，你就只能走迁移代码那条路。
> §7.1 选 wazero 时的理由是故障隔离，这是它的第二次付息。

### 16.2 测试金字塔：确定性让高级测试手段变得可行

`sim_step` 是纯函数、无 I/O、无全局状态、输入输出都是扁平字节。**这是测试理论里最理想的被测对象。** 时间充足的话，这四层都该建起来：

| 层 | 做什么 | 为什么只有确定性架构能做 |
|---|---|---|
| **单元测试** | 定点数运算、Marching Squares、连通分量 | —— |
| **不变量模糊测试** | `cargo-fuzz` 喂随机输入给 `sim_step`，断言：不 panic、血量总和不增加、密度值不越界、实体数不超容、tick 单调 | 纯函数无状态，fuzz 可以无限并行跑 |
| **变形测试** | 同一串输入，分别按 1 帧/批、8 帧/批、全量一次喂进去，**最终 hash 必须相同** | 专抓 tick 边界和批处理 bug，这是网络层最常见的 bug 类 |
| **黄金录像回归** | 录像库 + 每个录像的 golden hash。CI 重放全部，hash 变了就失败 | 这是你最值钱的长期资产 |

还有第五层，而它的第一块砖已经在 CI 里了：**bot 自对弈**（§8.3 最后一行）。
`bot-match` 今天在 `native:linux` 那一列跑 16 局，把胜场 / 伤害 / `nodes` /
`tiles_peak` 打进日志 —— 它现在还不是一条断言平衡性的闸（那要先有 §11 的
平衡表），但它让"改了评估函数或武器数值之后，这几个数怎么动了"**可比**。

关于最后一层的工作流：**故意改平衡性时 hash 一定会变**，这时需要**显式祝福（bless）新 hash**——像快照测试一样走一次 review：

```bash
cargo run -p replay-ci -- --bless    # 更新 golden hashes，连同 diff 一起提交
```

**不许无条件 bless。** 每次 bless 都要人看一眼"变化的录像数量是否符合预期"——改一个武器数值却导致 400 个录像全变，那说明你改到了别的东西。

还有一层容易漏的：

> **不要只比 State hash，也要比事件流 hash。**
> 存在一类 bug：最终 State 收敛一致，但中间发出的事件不同——这会让两个客户端看到不同的表现（音效、特效、震屏），而 State 校验完全发现不了。

### 16.3 时间旅行调试器：优先级比关卡编辑器高得多

`sim-dev` 里最该投入的工具。能力清单：

| 能力 | 实现 |
|---|---|
| 时间轴拖动到任意 tick | 最近快照 + 重放到目标 tick |
| 单帧前进 / **单帧后退** | 后退 = 回到快照重放 N-1 帧 |
| 任意 tick 查看 State 全部字段 | State 是 Pod，直接按结构解读字节 |
| 密度场 / 碰撞法线 / 弹道预测线 叠加显示 | 读 State 直接画 |
| 从任意 tick 分叉出新输入继续跑 | "如果我当时这样打会怎样" |
| 导出当前 tick 为一个最小复现录像 | 把 bug 复现压缩成几百字节 |

**最后一条是关键**：线上出现一个 bug，你最终得到的是一个"从第 1847 tick 开始、只有 30 帧输入"的最小录像，直接进 CI 回归库。

> 这个调试器的全部能力都来自"sim 是确定性纯函数 + State 是扁平 blob"。它不是额外做出来的功能，是架构的提取物。
> 对一个核心难点是"弹道和地形手感"的游戏，**这个工具的价值高于任何编辑器**。

### 16.4 现在就该留的扩展钩子

时间充足意味着内容量会长大。**现在花很小的代价留下钩子，比三年后改 State 布局便宜得多**（虽然 §16.1 让改布局不再可怕，但仍然要改客户端和工具）。

| 钩子 | 现在的代价 | 以后能换来 |
|---|---|---|
| **地形支持多材质**：密度场旁边再放一个 `material: [u8; 1024*512]`（泥土/岩石/金属/不可破坏） | +512 KB State，几十行代码 | 不同材质不同抗爆性、不同音效/粒子、不可破坏边界、关卡设计空间 |
| **武器定义留 `effects: []` 数组**而不是固定字段 | 配置格式设计时注意一下 | 组合式武器（空爆 + 子母弹 + 燃烧区域）不用改 State |
| **Worm 留 `status_effects` 位域** | +4 字节 | 中毒、着火、冰冻、护盾这类状态 |
| **State 末尾留 `reserved: [u8; 256]`** | +256 字节 | 加字段时不改前面所有偏移，客户端镜像结构兼容性更好 |
| **事件枚举留显式数值 tag**，不靠声明顺序 | 零 | 加事件类型不会打乱旧录像的事件流解析 |

这几条合计 State 从 ~520 KB 涨到 ~1 MB。对快照/网络无实质影响（RLE 压缩后地形和材质都极小）。

### 16.5 时间充足**不改变**的决定

列出来，因为"它们不是因为赶时间才这么选的"这件事本身是重要信息：

| 决定 | 真正的理由（与时间无关） |
|---|---|
| 确定性锁步 | 可破坏地形的状态同步在带宽上不可行 |
| Rust `no_std` + 定点数 | 正确性与跨平台一致性，不是开发速度 |
| Go 服务端 | 并发模型的清晰度 |
| wazero 而非 cgo | 故障隔离是硬需求 |
| 不用物理引擎 | 跨平台不确定性与锁步根本冲突 |
| 不做 3D | 设计判断（Team17 自己退回 2D）+ 触屏精确瞄准 |
| 不用 gRPC / Kafka | 依赖数量与可审查性，不是工期 |
| 不做 rollback netcode | 回合制**不需要**，不是没时间做。M4.5 第二刀把这一条从路线图里**删掉**了（而不是推迟），理由见 §12 |
| 版号 | 法规墙，时间买不到 |

**时间充足反而让"选 Rust"这个决定更稳**：2–3 个月的学习曲线在三年周期里是舍入误差，而编译器强制的不变式是逐年复利的。

### 16.6 客户端引擎：Unity（已定）

**2026-10-31 定稿。** 此前（2026-10-16）挂起等详细对比，对比已完成。

> **结论：Unity。** 不是"不确定性下的对冲"，是逐项算下来它就是更优。
> **这个结论不再依赖 Q1（国内手游发行）**——Q1 现在只影响范围和工期，不影响技术栈。

#### 唯一的翻盘闸

```
M0 验收项⑤：Unity 真机包能装能跑 + 一条 protobuf 控制消息往返成功
            ↑
   若 IL2CPP + AOT 反射挂了 → 要么改用 source generator 重构控制平面，
   要么 Unity 这条路重新定价 —— 那时才回头看 Godot
```

这是唯一能推翻本节的事情，而它在 M0 就能知道。

#### 改变结论的两条推理

早期倾向 Godot 的分析里有两处权重错了：

**① FFI 税被估大了。** 拆开看：

| 税目 | 实际大小 |
|---|---|
| 桥接代码量（`sim_render_view` / `sim_terrain_blit` / 输入采集） | 几百行，写一次 |
| `State` 布局变更要重新生成 C# 镜像 | **壳只看 `RenderView`，不看 `State`** |
| `RenderView` 变更的频率 | **M1 的高频布局抖动全部发生在 `sim-dev` 里，引擎根本没进场。** M4 之后 `RenderView` 基本稳定 |

> **架构自己把这条税消掉了大半。** `sim-dev` 吸收了玩法迭代期的全部布局变更，引擎直到 M4 才接入，那时契约已经定型。

**② 漏算了一条作用在最大那块上的因素：UI 迭代速度。**

客户端壳的 8~10 PM 里，**UI 框架 + 约 30 个商业界面占 4~6 PM，是壳的一半**。而 UI 开发是迭代密集型的——改 padding、看一眼、再改，几百个循环。

| | UI 迭代循环 |
|---|---|
| **Unity + C#** | 编辑器布局 + **C# 热重载** ✅ |
| Godot + GDScript | 编辑器布局 + 脚本即时生效 ✅ |
| **Godot + Rust (gdext)** | 编辑器布局 + **重编译扩展 + 引擎重载扩展**（热重载不稳） 🔴 |

> `cargo run` 两秒一轮对 **sim** 是巨大优势，对 **30 个 UI 界面**是劣势。
> **Rust 的强项在 sim，而 sim 已经被 `sim-dev` 覆盖了。壳里真正量大的活是 UI，那恰好是 Rust 最不擅长的那类迭代。**

这顺带戳破了"语言数 3→2"：实际项目里 UI 胶水很可能还是会落到 GDScript，于是客户端仍是两种语言（Rust + GDScript），和 Unity（Rust + C#）**一样多**——只是工具链更不成熟。

#### 落选：Godot 4 + GDExtension (Rust)

技术上最优雅的方案，但有两条核实到的事实不能忽略（核实日期 2026-10-31）：

| 事实 | 出处 | 影响 |
|---|---|---|
| **godot-rust (gdext) 还是 0.x（v0.5.5），不是 1.0** | 官方 book 兼容性页原话 *"not yet 1.0"*、*"expect occasional breaking changes"*；v0.5 自带迁移指南 | 本项目日历周期 2~5 年，要吃好几轮破坏性迁移 |
| **官方列出的商业已发布作品只有两个** | godot-rust ecosystem/games 页：*Solitaire Klondike Classic*（纸牌）、*Graphwar II*（策略/解谜） | 都远小于本项目体量，**生产验证面很薄** |
| 每个 Godot 稳定版维护 *"1-2 年"*；扩展只能在 ≥ 其编译时 API 版本的运行时加载 | 同上 | 要主动管版本钉与升级节奏 |

这不是说 gdext 不好——它是说**要赌 4 年的话，它的验证面还不够**。

它真实保留的优势（供将来复核用）：2D 是一等公民（独立管线、像素坐标、原生 Y-sort / 2D 光照）；MIT 永久免费、源码可自行 patch（对比 Unity 2023 Runtime Fee 事件留下的信任伤口）；编辑器 ~100 MB 秒级启动。

一条常见批评**在这个方案下不适用**：「Godot 的 C# 支持是二等公民」——真的，但本方案不用 C#，走 GDExtension + Rust 完全绕过。网上对 Godot 的很多负评来自 C# 路线。

#### 落选：Rust 原生（wgpu + egui，从 `sim-dev` 长出来）

语言数降到 2，时间旅行调试器（§16.3）变成免费。但**商业级 UI 要自己搭**——这正是 ② 里占壳一半工作量的那块。招人也难。

#### 落选：UE —— 双重错配

它为"高保真 3D + 引擎驱动玩法"而生，本项目是"极简 2D + 规则在引擎外"。

| UE 的核心能力 | 本项目消费 |
|---|---|
| Lumen / Nanite / 延迟渲染管线 | **0** |
| 材质编辑器、骨骼动画、IK | **0** |
| Chaos 物理 | **0**（物理在 Rust sim 里，且必须是定点数） |
| **Replication 网络同步** | **0，而且要主动绕开**（状态同步+RPC 模型，和确定性 lockstep 正交） |
| Blueprint | **0**（规则一行不在客户端） |

额外的坏处：UE 的 2D 是主流引擎里最弱的（Paper2D 半废弃）；它的设计哲学是引擎驱动一切，和"客户端是薄壳"冲突最大；C++ 编译 + 编辑器启动和本架构的核心价值（`cargo run` 两秒一轮）直接对立；2D 回合制游戏空工程打包 200–400 MB 起；UE 开发者贵且核心技能在本项目几乎全用不上。

唯一真实优势：C++ 直接 link Rust staticlib，FFI 比 P/Invoke 干净。为这一条吃上面全部，不划算。

#### Unity 换掉的代价（供翻盘闸真的触发时参考）

| 部分 | 重写比例 |
|---|---|
| sim（全部游戏规则）、服务端、协议、录像、**地形系统** | **0%** |
| 音效 / 美术资产 | **0%** |
| 渲染代码 | ~100%，但逻辑极简（一张 R8 纹理 + 十行 shader + 精灵批次），几周 |
| **UI 代码** | **~100%，这是最大的一块** |
| UI 设计与资产 | 设计可复用，触控适配是真实工作 |

> **这是确定性架构送的红利：客户端是可丢弃的。** 规则在 Rust sim 里，权威在服务端，客户端只是一个"把 `RenderView` 画出来并采集 Intent"的壳。**地形破坏完全落在这笔红利的覆盖范围内。**
> 但**红利有边界**——UI 代码不在红利范围内。商业游戏有几十个界面（大厅、匹配、商城、背包、排行榜、好友、任务、设置、结算、活动页），这块换栈时无法复用。

这个决定**在 M4 之前仍然可逆**（成本接近零）：`sim-dev` 本身就是一个 PC 客户端，M1（玩法）、M2（联网）、M3（bot）都不需要引擎；玩法迭代本来也不该在引擎里做。**不可逆的那一刻是开始写商业 UI。**

#### Q1 / Q2 / Q3 现在影响什么

这三个问题答案全部来自产品/发行侧，**不再决定引擎**，但仍决定范围：

| # | 问题 | 现在影响 |
|---|---|---|
| **Q1** | 要在国内做手游发行？ | **总工期翻倍**（30~40 PM → 65~85 PM，见 §19）；L1a 要不要自研 |
| **Q2** | 要上 PS / Switch / Xbox？ | 触发 §16.6b 的 wasm2c 路线 + 五目标 CI |
| **Q3** | PC 版和手游版间隔多久？ | 发布节奏与美术排期 |

#### 一条不随时间变化的论据（保留）

> **安卓设备碎片化的覆盖面。**
> Unity 的渲染层吸收了十年、几千种 GPU/驱动组合上的具体 workaround。自己写 GLES 渲染器会一台设备一台设备地重新发现那些 bug——**而你测不了你没有的设备。**
> 这不是工时问题，是覆盖面问题。时间再多也不能让你拥有 2000 台安卓机。

这条只在手游路线上生效；PC/Steam 没有碎片化地狱。它也是 Unity 结论的一部分支撑。

### 16.6b 一个独立于引擎的风险：Rust 在主机上

比引擎选择更重要，而且**无论选哪个引擎都要面对**。

```
sim 是 Rust。
主机平台的官方工具链是 C/C++（clang 系），SDK 在 NDA 下。
官方 Rust 对 Switch / PS5 基本没有支持，或处于 tier-3 实验状态。
```

> ⚠️ 这一条有时效性。**如果主机进入路线图，必须直接向平台方和 Rust 的 target 现状核实**，不要依赖本文档这段。

#### 缓解路径

| 路径 | 可行性 | 代价 |
|---|---|---|
| **① wasm2c → 平台 clang** | **最可行** | 见下 |
| ② 等官方 Rust target | 不可依赖 | 时间不可控 |
| ③ sim 移植成 C | 技术可行 | **违背整个架构**——`no_std` 的编译期保证全部丢失（§3.4） |
| ④ 主机不做 | 最简单 | 放弃一个市场。注：Worms W.M.D 上了 PS4/Switch/Xbox，且回合制+同机多人很契合 Switch |

#### wasm2c 路线

```
sim.rs ──cargo build──→ sim.wasm      ← 服务端已在用这个产物
                           │
                      wasm2c (WABT)
                           ↓
                        sim.c          ← 纯 C，无依赖
                           │
                  平台官方 clang 工具链
                           ↓
                    主机静态库 sim.a
```

为什么这条路在**这个 sim 上**特别干净：

| sim 的性质 | 对 wasm2c 的影响 |
|---|---|
| `#![no_std]`、零依赖 | 生成的 C 没有 libc/std 牵连，极小 |
| 零 I/O、零分配 | 不需要 WASI，不需要 host import 层 |
| **零浮点，纯 Q16.16 定点数** | **wasm 的非确定性只来自浮点和 NaN**——一个都没有，所以 wasm2c 输出**逐位确定** |
| `State` 是扁平 Pod | 线性内存就是那块结构体，宿主侧读写直接 |

> **为确定性加的那些约束（`no_std`、零浮点、零分配），顺带把主机移植路径也打通了。**
> 不是巧合——它们都来自"sim 是纯函数"这一条。

还有一个理由让这条路基本是唯一选项：**主机平台普遍禁止运行时代码生成（W^X / 禁 JIT）**，所以主机上跑 wasm 不能用 JIT 运行时（wasmtime/wasmer 的 JIT 模式出局）。只剩解释器（慢 10–50×）或 **AOT（wasm2c）**。

代价：多一条构建产物和 CI 分支（`sim.c` 的 hash 要进目标比对，四目标 → 五目标）；wasm2c 输出是机器生成的 C，调试体验差；性能折扣（通常为原生的 70–90%，对本项目极轻的 CPU 负载无所谓）；主机侧 FFI 边界回来了，方案 B 消掉边界的优势在主机上部分失效。

### 16.7 顺序仍然重要

最后一条，也是最容易被"时间充足"这个前提带偏的：

> **时间充足 ≠ 可以乱序。**

路线图里的两个硬约束一条都没松动：

- **M3（确定性验收门）必须在 M4（联网）之前。** 否则你在"网络 bug"和"确定性 bug"的笛卡尔积里调试——两者表现完全一样（玩家看到的状态不一致），原因和修法完全不同
- **M2（热座可玩）要尽早到。** 不是因为赶进度，而是因为**如果弹道手感不对，后面三年全是白做的**。网络、服务端、bot、美术都救不了一个手感不对的游戏

时间充足的真正风险不是做不完，是**在游戏还不好玩的时候就去完善基础设施**。M2 是对这个风险的唯一防线。

---

## 17. 数据存储

### 17.1 一条铁律：battle 进程不连数据库

> **范围说明（§18 加入后补）：** 这条铁律的强度**绑定在确定性上**，不是对所有房间都成立。
> 确定性房间：这是**正确性要求**，违反了录像就不可重放。
> 非确定性房间（状态同步）：这只是**性能建议**，违反了只是慢。
> 框架用 `RoomCaps{Deterministic: true}` 把它变成机制——确定性房间在构造期就拿不到 DB handle。

```
battle 的全部 I/O：
  读  ← BattleSpec（开局契约，一次性，gRPC 送来）
  读  ← 配置文件（启动时加载，版本锁定）
  写  → 录像（追加写本地文件 / 对象存储）
  写  → 战局结果事件（Redis Stream）
```

**没有 SQL 连接，没有连接池，没有 ORM。** 三个理由：

1. **确定性禁止它。** 战局中途去查任何可变的外部状态（玩家当前昵称、当前道具），同一份录像在不同时间重放就会得到不同结果
2. **数据库卡顿不能卡住 500 个房间。** 一次慢查询会变成全房间的 tick 延迟
3. battle 可以随意扩容、重启、滚动发布，不用考虑连接池和事务

数据库只有 `api` 服务碰。

### 17.2 按数据类别决定同步还是异步

> **同步写只给"玩家立刻感知且绝不能出错"的数据。其余全部异步。**

| 数据 | 存哪 | 同步/异步 | 为什么 |
|---|---|---|---|
| **货币、道具、购买** | PostgreSQL | **同步事务** | 钱不能错。玩家点"购买"必须等到确切结果 |
| **账号、绑定、实名信息** | PostgreSQL | **同步事务** | 同上 |
| 战局内状态（State） | **wasm 线性内存** | —— | **根本不进数据库**（见 §17.3） |
| 录像（seed + 输入） | 本地文件 → 对象存储 | **异步追加，回合边界 flush** | 它是持久化真相源，但不需要 fsync |
| 战局结果、MMR 变动 | Redis Stream → PostgreSQL | **异步 + 幂等 + 对账** | api 慢不该阻塞战局结束（见 §17.4） |
| 排行榜、段位展示 | PostgreSQL + Redis 缓存 | 异步，最终一致 | 玩家晚 2 秒看到新段位无所谓 |
| gate 路由、房间映射、分片心跳 | `redis-routing` | 同步读写，但**可重建** | 丢了之后各分片重新注册即可 |
| bot 任务、埋点 | `redis-queue` | 异步，可丢 | `MAXLEN` 保护，溢出就丢 |
| 武器/地图配置 | **文件 + 版本归档** | —— | 不是数据库问题（§16.1） |

### 17.3 战局状态不落库 —— 崩溃恢复靠重新模拟

最容易走错的设计是"每回合把 State 快照写到 Redis / 磁盘，崩溃后从快照恢复"。算一下代价：

```
1000 房间 ÷ 30 秒/回合 × 1 MB 快照 ≈ 33 MB/s 持续写入
```

为了一个罕见事件（进程崩溃）付 33 MB/s 的常态写入，不划算。

**正确做法：从录像重新模拟。**

```
录像 = seed + 输入序列 ≈ 几 KB
一局的实际模拟量 ≈ 几万 tick（回合阶段不 step，§3.6）
重放耗时 ≈ 1–3 秒 CPU
```

崩溃恢复 = 读那几 KB 的输入日志，从 tick 0 重跑。**确定性保证结果逐位一致。**

于是磁盘写入量变成：

```
每回合追加约 200 字节 × 33 回合/秒 ≈ 6.6 KB/s（全集群）
```

**从 33 MB/s 降到 6.6 KB/s，五千倍。**

快照仍然存在，但只在内存里，服务两个用途：

| 用途 | 来源 |
|---|---|
| bot 的投机模拟（§8.2） | 内存中的撤销日志，不是快照 |
| **断线重连 / 观战的初始同步** | 内存里的当前 State → RLE+zstd 压缩 → 发给客户端 |

注意最后一条和崩溃恢复**用的是不同机制**，这是有意的：

| 场景 | 机制 | 为什么不同 |
|---|---|---|
| 服务端崩溃恢复 | 从 tick 0 重新模拟 | 服务端 CPU 便宜，1–3 秒无人察觉 |
| 客户端断线重连 | 发压缩快照 + 后续输入 | **手机 CPU 不可信**。让低端机重跑几万 tick 可能要 5–10 秒，延迟不可预测 |

### 17.4 战局结果：确定性消掉了对强持久化的需求

"战局结果绝不能丢"看起来需要分布式事务或 Kafka 级保证。但：

```
录像 = seed + 输入序列        ← 已经落盘了
结果 = sim(录像) 的确定性输出  ← 可以随时重算
```

**录像是真相源，结果事件只是通知。** 所以需要的是：

| 要求 | 实现 |
|---|---|
| at-least-once 投递 | Redis Stream + consumer group + `XACK` |
| 幂等消费 | `battleID` 作幂等键，`INSERT ... ON CONFLICT DO NOTHING` |
| 漏单兜底 | **对账任务**：扫录像目录里没有对应结果行的 `battleID`，重新投递 |

不需要 exactly-once，不需要两阶段提交，不需要 Kafka。**这是确定性架构第 N 次替你省掉一层基础设施。**

### 17.5 PostgreSQL 和 Redis 的分工

| | PostgreSQL | Redis |
|---|---|---|
| 存什么 | 账号、货币、道具、战绩、MMR、排行榜 | 路由表、会话、队列、热点缓存 |
| 丢了会怎样 | **灾难**（要备份 + PITR） | 可恢复（各服务重新注册 / 重算） |
| 实例 | 主 + 流复制从库 | **两个实例**：`redis-routing`（不可丢）/ `redis-queue`（可丢） |
| 一致性要求 | 事务、`SERIALIZABLE` 或 `SELECT FOR UPDATE` 用在货币路径 | 无 |

**Redis 双实例隔离是硬要求**（§6）：botworker 全挂会让队列和 PEL 在 RAM 中无界增长；如果路由表在同一个实例里，一次 OOM 就是全服路由崩溃。一个无关子系统的故障不该通过共享内存池传导成全局故障。

**方向说明。** 不是 "Redis → PG 同步"。Redis Stream 携带的是**消息**，消费者根据消息内容写 PG；缓存方向是 **PG → Redis**（cache-aside）。PG 是唯一权威，Redis 里的玩家数据是派生物，可随时删除。一致性怎么保证见 §17.10。

### 17.6 几个明确的反模式

| 不要做 | 为什么 |
|---|---|
| battle 直连数据库 | §17.1 |
| 战局中途查询玩家当前资料 | 破坏确定性（BattleSpec 的 `Display` 是**值拷贝快照**就是为了这个，§6.4） |
| 每回合把 State 写 Redis/磁盘 | §17.3，33 MB/s 换一个罕见事件 |
| 货币走"先写缓存后异步落库" | 丢数据 = 丢钱 = 客诉 |
| 用 PostgreSQL 当队列（`SELECT ... FOR UPDATE SKIP LOCKED` 轮询） | 能用，但你已经有 Redis，没必要给主库加这个负载 |
| 把录像写进数据库 BLOB | 录像是不可变小文件，天生属于对象存储 |

### 17.7 一个长期要做的决定：录像的保留策略

录像很小（几 KB）但会无限积累。三年后：

```
假设日活峰值 10 万局/天 × 5 KB × 3 年 ≈ 550 GB
```

对象存储上这是小钱，但要分层：

| 类别 | 保留 | 存储 |
|---|---|---|
| **CI 回归库**（人工挑选的黄金录像） | **永久** | 进 git 仓库（它们很小且需要版本化） |
| 排位赛录像 | 90 天 | 对象存储标准层 |
| 休闲局录像 | 7 天 | 对象存储，自动过期 |
| 被举报 / 崩溃附带的录像 | 1 年 | 标准层，单独打标 |

**第一行是最重要的资产**，它和 §16.1 的 sim 版本归档配对使用：golden 录像 + 对应版本的 `(sim.wasm, content.json)` = 一个三年后仍然可以精确重现的行为基线。

### 17.8 重连的读路径与内存生命周期

#### 重连在哪里取数据：靠两个标志位判定三态

| Redis 路由表有房间？ | PG `status` | 含义 | 重连取什么 |
|---|---|---|---|
| **有** | running | 对局进行中 | **battle 进程内存里的 State**（压缩快照 + 后续输入帧） |
| 无 | running | 刚结束，结算在途 | 返回 `settling`，客户端显示"结算中"，轮询 |
| 无 | settled | 已结算 | 从 PG 读完整结果（金币、MMR 准确） |
| 无 | aborted | 中途挂了未恢复 | 提示 + 排位 MMR 保护 |

对局中的重连**不碰任何存储**。Redis 在这里只是 `room_id → 节点地址` 的路由表，不存游戏数据。

第二行是唯一的竞态窗口（通常几十毫秒）。处理原则：**宁愿显示"结算中"，也不要先显示旧金币再跳变。** 而结算画面本身（伤害、命中率、胜者）不受影响——它来自 sim 的确定性输出，不来自数据库。

没有脏读问题的根本原因是**没有任何一份数据存在两个副本**：对局 State 只在 battle 内存，结果事实只在录像，金币只在 PG。

#### 内存何时释放

| 内存对象 | 大小 | 释放时机 |
|---|---|---|
| wazero 线性内存（State） | ~1 MB | 录像 PUT 成功 **且** `XADD` 成功后，房间 goroutine 退出 |
| 结果尾巴（`BattleOutcome`） | 几百字节 | 对局结束后 **~2 分钟** |
| bot 投机的 undo-log | 531,272 字节（实测每次 rollout 只碰 ~8 KB） | 每个 rollout worker 一块，随 worker 释放 |
| 发送队列、重连缓冲 | 几十 KB | 随房间释放 |
| 本地 `.wal` 文件 | 几 KB | 录像 PUT 确认后删除；失败则保留重试 |
| Redis 路由表条目 | — | 房间退出时 `DEL`（并设 TTL 兜底） |

**释放顺序是有依赖的**：State 必须在录像落地**之后**才能丢，否则崩溃恢复没有输入日志可重放。

结果尾巴只留 `BattleOutcome`（几百字节），**不留 1 MB 的 State**——它服务的是"最后一秒掉线"的玩家，那个场景只需要结算数据。

#### 保证房间一定会结束的三道闸

内存上界可计算的前提是**每个房间必然走到终态**。三道嵌套的闸：

| 闸 | 作用 | 防什么 |
|---|---|---|
| **回合硬超时**（如 45 秒） | 掉线玩家的回合自动跳过 | 对局必然推进，不会无限等人 |
| **全员掉线超时**（如 90 秒） | 空房间强制结束 | 没人了还占着 1 MB |
| **绝对时长上限**（如 60 分钟） | 无条件强制结束 | 兜住任何让进度停滞的 bug |

有了这三道，内存占用的上界是可算的：

```
1000 房间 × (1 MB State + ~0.1 MB 杂项) ≈ 1.1 GB
```

**这个数字必须算得出来，否则容量规划就是猜。**

#### wazero 实例复用

不要每局都 `Instantiate`——按 `sim_version` 维护实例池：

```
池中取实例 → sim_init 写满整个 State → 开局
对局结束 → 显式清零线性内存 → 还池
```

清零是必须的，不能依赖 `sim_init` 覆盖了每个字节——那是个靠人记住的约定，不是机制。一局残留数据泄漏到下一局是最难查的一类 bug。

##### 实现记录（2026-11-05）：按这个理由推迟，不是忘了

M4 第一刀**没有实现池化**：`roomd` 编译 wasm 一次（`worms/simhost` 里的
`Module`），然后每个房间 `InstantiateModule` 一个独立实例，房间退出时关掉。

推迟的理由是两边各一句话：

- **收益要到约 1000 房间才出现。** 一次实例化实测是毫秒级，而一局 20 分钟
  —— 在这一刀能跑到的房间数下，省下的那点时间在噪声里
- **它的风险正好是另一道闸在防的东西。** 池化复用的那一局是跨局残留唯一的
  真实出场时刻之一（§3.5b 那段说过另一个是玩家重连）。rejoin 那道闸能抓它，
  但先有闸、后有池，顺序不能反

所以这一条不是漏掉的一道优化，是一个有日期的决定 —— 这段话存在的目的就是
让将来读到「每局都 Instantiate」的人不必再推一遍这个结论。

而上面那条"清零是必须的"在这一刀里已经**不是靠人记住**了：`sim_init` 写满
整个 `State` 这件事由 §3.5b 的分段哈希 + rejoin 闸验证，而 roomd 的
`-rejoin-at` 闸把它推到了 531,248 字节逐字节相同 —— 包括不属于任何分段的
那些字节。

### 17.9 完整落库流程

前面几节讲的是**分类原则**，这一节讲**每一个字节从产生到落地的确切路径**。

#### 第 0 步：先承认一件事——这条路径的吞吐量小到反直觉

先算清楚量级，否则容易把它设计得过重：

```
1000 个并发房间，平均一局 20 分钟
→ 1000 ÷ 1200 秒 ≈ 0.83 局/秒 结束
→ 结果事件 ≈ 0.83 条/秒
→ PostgreSQL 事务 ≈ 1 笔/秒
→ 对象存储 PUT ≈ 1 次/秒（5 KB 一个录像）
→ 输入日志追加 ≈ 6.6 KB/秒（全集群，§17.3）
```

即使按日活峰值 10 万局/天算，平均 1.2 局/秒，尖峰 3~5 局/秒。

> **一台 PostgreSQL 在这个量级上是闲着的。** 所以这里不需要分库分表、不需要 Kafka、不需要写入缓冲层。
> 真正的难点**不是吞吐，是正确性**——不丢单、不重复计费、崩溃能恢复。下面全部围绕这一点。

#### 第 1 步：房间 goroutine 绝不做 I/O —— 两级交接

这是整条流程的地基。房间 goroutine 跑 tick 循环，**任何阻塞都会变成全房间卡顿**：

```
┌─ battle 进程 ─────────────────────────────────────────────┐
│                                                           │
│  房间 goroutine × N（纯内存，零 I/O）                      │
│    每 tick: sim_step → events → 发给客户端                 │
│    回合边界: 把该回合的输入打包成 TurnChunk                 │
│         │                                                 │
│         └─→ 有界 channel（cap 比如 256）── 非阻塞发送        │
│                     │                                     │
│  writer goroutine × 4（唯一做 I/O 的地方）                  │
│    ├─ 输入日志：追加写本地文件，回合边界 flush               │
│    ├─ 结果事件：XADD → redis-queue                         │
│    └─ 埋点：批量 XADD（攒 100 条或 1 秒）                   │
└───────────────────────────────────────────────────────────┘
```

**channel 满了怎么办**——必须事先定策略，不能临场发挥：

| 流 | 满时策略 | 理由 |
|---|---|---|
| 输入日志 | **标记房间 `replay_degraded = true`，继续打**，告警 | 磁盘挂了不该让 8 个玩家的对局中断。但这局**不计排位**，因为失去了真相源 |
| 结果事件 | 落到进程本地的溢出文件，由 writer 重试 | 结果不能丢，但也不能阻塞房间 |
| 埋点 | **直接丢**，计数器 +1 | 它不值钱 |

正常情况下这些 channel 永远不会满（一个房间每 30 秒才产生 200 字节）。会满就说明底层已经坏了，上面这张表是在定义**坏掉时的行为**。

#### 第 2 步：对局开始时就插一行 —— 幂等与对账的地基

这一步容易被漏掉，但它让后面所有事情变简单。**由 `match` 服务插入（它可以连库），不是 battle**：

```sql
-- match 在调用 StartBattle 之前执行
INSERT INTO battle_record (
    battle_id, status, sim_version, content_hash, seed,
    mode, player_ids, started_at
) VALUES ($1, 'running', ...);
```

它同时提供了三样东西：

1. **幂等键**：`battle_id` 已经在库里了
2. **对账锚点**：`status='running'` 且 `started_at` 很久以前的行 = 丢单或卡死（见第 6 步）
3. **开局契约的存档**：事后排查"这局是哪个 sim 版本、什么种子"不需要翻日志

#### 第 3 步：对局进行中 —— 只有输入日志在动

```
每回合结束（约 30 秒一次）：
  房间 goroutine → TurnChunk{battle_id, turn_no, tick_from, tick_to, intents[]}
                 → channel → writer
  writer: write(2) 追加到 /var/lib/battle/{battle_id}.wal
```

三个要点：

- **不 fsync**。`write(2)` 进了 OS page cache 就足以抵御**进程崩溃**（进程死了，内核还活着，数据还在）。fsync 只防整机断电，而整机挂掉是另一个问题（见第 7 步）
- **不写数据库**。这是 §17.1 的铁律
- **不写快照**。崩溃恢复靠重放（§17.3）

#### 第 4 步：对局结束 —— 顺序是刻意设计的

```
sim 产出 MatchEnded 事件
  ↓
① 房间 goroutine 构造 BattleOutcome（纯内存，用 sim 的事实）
  ↓
② 立刻把结算画面数据发给客户端        ← 玩家此刻就看到结果了
  ↓
③ writer: 把 .wal 封成最终录像 → PUT 到对象存储
  ↓                               ← 必须在 ④ 之前
④ writer: XADD stream:battle_outcome
  ↓
⑤ 房间 goroutine 退出，释放 wazero 实例
```

**③ 必须在 ④ 之前**，因为录像是真相源（§17.4）。如果反过来，结算先落库了而录像上传失败，就有了一笔无法复核的战绩。

**② 在 ③④ 之前**是另一个刻意选择：客户端的结算画面数据**全部来自它自己那份 sim 的事实**（伤害、命中率、胜者都是确定性输出），不需要等任何数据库。玩家的体感延迟是 0。

#### 第 5 步：结算消费者 —— 唯一碰钱的事务

`settle` worker（api 集群的一组消费者）从 Redis Stream 消费：

```go
func settle(ctx context.Context, msg OutcomeMsg) error {
    tx, _ := db.BeginTx(ctx, nil)
    defer tx.Rollback()

    // ─── 幂等闸门：整个函数的安全性都压在这一句上 ───
    res, _ := tx.Exec(`UPDATE battle_record
                       SET status='settled', ended_at=$2, outcome=$3
                       WHERE battle_id=$1 AND status='running'`, ...)
    if n, _ := res.RowsAffected(); n == 0 {
        return nil          // 已结算过 → 什么都不做，XACK 掉
    }

    // ─── 以下全部在同一个事务里 ───
    for _, p := range msg.Stats {
        old := queryRating(tx, p.PlayerID)            // 读当前 rating
        tx.Exec(`UPDATE player_rating SET mmr=$2 ...`, // ← MMR 在这里算
                p.PlayerID, elo(old, msg))
        tx.Exec(`INSERT INTO player_battle_stats ...`)

        // ← 发钱：钱包和流水必须成对写（§20.4 不变式）
        r := reward(msg, p)
        tx.Exec(`UPDATE player_currency
                 SET coins = coins + $2, updated_at = now() WHERE player_id=$1`,
                p.PlayerID, r)
        tx.Exec(`INSERT INTO wallet_ledger
                   (player_id, currency, delta, balance_after,
                    reason, ref_kind, ref_id)
                 SELECT $1,'coins',$2, coins, 'battle_reward','battle',$3
                 FROM player_currency WHERE player_id=$1`,
                p.PlayerID, r, msg.BattleID)
    }
    return tx.Commit()
}
// Commit 成功后才 XACK
```

两个关键性质：

1. **幂等闸门是事务里的第一条语句**，而且它是 `UPDATE ... WHERE status='running'`——这个条件天然只会成功一次。重复投递时 `RowsAffected()==0`，直接吞掉。比 `INSERT ... ON CONFLICT` 更直接，因为行已经存在了（第 2 步）
2. **发钱、算 MMR、写战绩、记流水在同一个事务里**。要么全成要么全不成，不存在"MMR 加了但金币没加"，也不存在"余额变了但流水没有"

> 流水那条 `INSERT ... SELECT ... FROM player_currency` 是刻意写成这个形状的：`balance_after` 从刚更新完的那一行读，所以它**不可能和余额不一致**。如果改成在 Go 里算 `old + r`，就引入了一个需要靠纪律保持正确的加法。

于是：

```
at-least-once 投递 + 幂等闸门 = exactly-once 的效果
```

`Commit` 成功但 `XACK` 之前进程挂掉 → 消息重投 → 闸门拦住 → 无副作用。**不需要两阶段提交。**

事务之外的收尾（失败了无所谓，可重建）：

```
刷 Redis 排行榜缓存 / 发好友战绩推送 / 投埋点
```

#### 关于"同步写"的一个澄清

§17.2 说货币必须同步写，但这里是异步消费者在发奖励。不矛盾——区分的是**谁在等**：

| 场景 | 同步/异步 | 玩家体验 |
|---|---|---|
| 商城购买 | **同步事务，玩家等响应** | 必须立刻看到结果，不能有不确定性 |
| 对局奖励入账 | **异步，但落地时是事务性的** | 结算画面的数据来自 sim，**不来自数据库**，所以玩家不感知延迟 |

唯一的边缘情况：玩家看完结算立刻冲进商城，而奖励还没入账（通常是几十毫秒）。处理方式：**"返回大厅"这一步等一个 `settle_done` 信号**，超时则显示"结算中"。这是个 UI 细节，不是架构问题。

#### 第 6 步：对账任务 —— 兜住所有漏网的

每 10 分钟跑一次，就一条 SQL：

```sql
SELECT battle_id FROM battle_record
WHERE status = 'running' AND started_at < now() - interval '1 hour';
```

一局最长不会超过一小时，所以这个结果集里的每一行都是异常。按录像是否存在分流：

| 录像在对象存储里？ | 含义 | 处理 |
|---|---|---|
| 在 | 对局正常结束，但结果事件丢了或消费者挂了 | **从录像重放，重算结果，重新投递** |
| 不在 | battle 进程/机器在对局中途挂了且未恢复 | 标 `status='aborted'`，排位局**退还 MMR 保护**，通知玩家 |

第一行是确定性架构的直接红利：**结果是可重算的，所以"丢单"不是数据丢失，只是需要重新计算一次。**

#### 第 7 步：故障矩阵

| 什么挂了 | 已落地的数据 | 丢什么 | 恢复路径 |
|---|---|---|---|
| 房间 goroutine panic | `.wal` 到上一回合 | 当前回合的输入 | 同进程内从 tick 0 重放 `.wal`（§17.3），退回一个回合 |
| battle 进程崩溃 | `.wal` 在 page cache，内核已接手 | 同上 | 进程重启，扫本地 `.wal` 目录，重建房间，重放 |
| **battle 整机挂掉** | `.wal` 和它一起没了 | **整局** | **当前阶段：对账标 aborted + MMR 保护。见下** |
| Redis 挂掉 | 结果事件在 writer 的溢出文件里 | 无 | writer 重试；Redis 恢复后继续 |
| PostgreSQL 挂掉 | 消息留在 Stream 的 PEL 里 | 无 | 消费者退避重试，`XAUTOCLAIM` 接管超时的 |
| settle worker 挂在 Commit 后 | 事务已提交 | 无 | 重投 → 幂等闸门吞掉 |
| 对象存储挂掉 | 结果事件已发（但第 4 步顺序保证了它没发） | 无 | writer 重试上传；重试耗尽则标 `replay_degraded` |

#### 第 8 步：整机挂掉这个缺口 —— 分两阶段处理

上面那张表第三行是**唯一真实的数据丢失**。它值得单独说，因为我不打算第一天就解决它。

**阶段一（M4~M6）：接受它。** 整机故障率低，一局 20 分钟的暴露窗口小，而排位局可以给 MMR 保护。换来的是输入日志路径极简——一个本地文件追加，没有外部依赖。

**阶段二（商业上线 / 排位赛正式开放时）：把输入日志也写出本机。**

```
writer: 回合边界同时
  ├─ 追加本地 .wal              ← 快路径，最终录像从这里封装
  └─ XADD battle:{id}:input     ← 跨机持久化，6.6 KB/s 全集群
```

于是整机挂掉也能恢复：`match` 发现 battle 节点失联 → 在另一个节点上 `StartBattle`，新节点从 `battle:{id}:input` 读输入日志，**从 tick 0 重新模拟**到最后一回合 → 玩家重连 → 对局继续。

代价和取舍：

| | 阶段一（本地文件） | 阶段二（+ Redis Stream） |
|---|---|---|
| 进程崩溃 | ✅ 恢复 | ✅ 恢复 |
| 整机挂掉 | ❌ 整局丢失 | ✅ **换机继续** |
| 外部依赖 | 无 | Redis 成为对局路径上的依赖（但在 tick 循环之外） |
| 成本 | 0 | 7 KB/房间 × 1000 = 7 MB Redis 内存 |

**为什么不第一天就做**：阶段二的价值只在"玩家把一局输赢看得很重"的时候才体现，也就是排位赛上线之后。在那之前它是为一个不存在的痛点付复杂度——和 §16.7 说的"别在游戏还不好玩的时候完善基础设施"是同一条原则。

> 注意阶段二里 Redis 的 `appendfsync everysec` 意味着最多丢 1 秒。对"重放到最后一回合"这个目标来说，丢 1 秒 = 可能退回一个回合，可接受。

#### 第 9 步：客户端写什么

几乎什么都不写，这是服务端权威的直接结果：

| 数据 | 存哪 | 权威性 |
|---|---|---|
| 画质/按键/音量设置 | 本地 | 本地即权威，不上传 |
| 账号 token | 本地安全存储 | 服务端签发 |
| 收藏的录像 | 本地缓存 + 对象存储引用 | 对象存储是权威 |
| **战绩、货币、道具** | **不存**，每次从 api 拉 | **服务端唯一权威** |

客户端本地**没有任何可以被篡改后影响服务端的数据**。

#### 流程总览

```
match: INSERT battle_record(status='running')          ← 幂等与对账的锚
   ↓ gRPC StartBattle
battle 房间 goroutine（零 I/O）
   │  每回合 → channel → writer → 追加 .wal（不 fsync）
   ↓ MatchEnded
   ① 构造 BattleOutcome（纯内存）
   ② 推结算画面给客户端           ← 玩家零延迟看到结果
   ③ .wal 封装 → 对象存储          ← 真相源，必须先于 ④
   ④ XADD stream:battle_outcome
   ↓
settle worker
   事务{ 幂等闸门 UPDATE → 算 MMR → 写战绩 → 发奖励 } → Commit → XACK
   ↓ 事务外（可失败）
   刷排行榜缓存 / 推送 / 埋点
   ↓
对账任务（每 10 分钟）
   扫 status='running' 且超时的 → 有录像则重放重算，无录像则标 aborted
```





### 17.10 缓存一致性：三道防线

#### 副本所有权

> **多副本不一致的根因不是技术，是没有唯一所有者。**

| 副本 | 谁拥有 | 存在时长 | 权威？ |
|---|---|---|---|
| **PG 行** | api | 永远 | ✅ **唯一权威** |
| Redis bundle | api | TTL 内 | ❌ 派生物，可随时删 |
| battle 进程里的 `State` | battle | 对局 20 分钟 | ✅ 但**那是对局状态，不是玩家数据** |
| 客户端内存 | 客户端 | 会话期 | ❌ 展示用，服务端响应的镜像 |

`api` 是**无状态**的。一次请求的完整生命周期：

```
读（Redis 命中 或 PG）→ 计算 → 写事务改 PG → DEL Redis key → 返回
响应发出后，进程不记得这个玩家。没有跨请求的内存副本。
```

所以"内存改了但没落库"这个状态在设计上不存在——**没有任何代码路径被允许只改内存**。

battle 内存那一行要特别说明：它**不是玩家数据的缓存**，是另一份数据集。它从头到尾不碰 `player_wallet`，结束时产出 `BattleOutcome`（事实），由结算消费者写 PG。

#### cache-aside 的那个洞

即使没有内存副本，这个竞态是真的：

```
时刻   写线程 A                      读线程 B
 t1                                  Redis MISS
 t2                                  SELECT pg → coins=100
 t3    UPDATE pg SET coins=200
 t4    DEL redis                     （删了个还不存在的 key，无效果）
 t5                                  SET redis coins=100   ← 旧值被回填
                                     且再没有人会删它
```

**不需要"内存副本"，只要读回填和写删除交错就够了。**

顺带一条：**写时更新缓存（`SET`）比写时删除（`DEL`）更糟**——两个写线程的 `SET` 顺序和它们的 PG 提交顺序不保证一致，缓存会永久停在某个中间值。**写路径一律 `DEL`，不 `SET`。**

#### 防线 1：TTL —— 把"永久错误"降级成"有界陈旧"

缓存一律带 TTL（10 分钟～几小时，按数据）。它不消除竞态，但保证错误**会自愈**，不会沉淀。最便宜，也是唯一无条件要做的。

#### 防线 2：带版本号的 CAS 回填

```sql
ALTER TABLE player ADD COLUMN ver bigint NOT NULL DEFAULT 0;
-- 每个写事务里： ver = ver + 1
```

读时把 `ver` 一起读出来，**回填用 Lua 脚本比较，不用裸 `SET`**：

```lua
-- KEYS[1]=cache key   ARGV[1]=ver  ARGV[2]=data  ARGV[3]=ttl
local cur = redis.call('HGET', KEYS[1], 'ver')
if cur and tonumber(cur) >= tonumber(ARGV[1]) then
  return 0                    -- 缓存里的更新或同样新，不覆盖
end
redis.call('HSET', KEYS[1], 'ver', ARGV[1], 'data', ARGV[2])
redis.call('EXPIRE', KEYS[1], ARGV[3])
return 1
```

回到上面的时序：t5 的回填带 `ver=7`（t2 读到的），而写线程在 t3 已把 PG 推到 `ver=8`，覆盖被拒绝。

**不用"延迟双删"**——那个方案靠猜一个毫秒数，属于纪律而不是机制。

**为什么是显式 `ver` 列**：`updated_at` 同毫秒内两次写会撞；PG 的 `xmin` 免费但事务 ID 会回卷，语义太微妙。自增整数最笨也最可靠。

#### 防线 3：让缓存出错的后果变得无害 ← 真正的解法

前两道是"把缓存做对"。第三道换思路：**不让任何重要判定依赖缓存。**

| 数据 | 进 Redis 读缓存？ | 理由 |
|---|---|---|
| 昵称、头像、等级、外观 bitset | ✅ | 读多写少，陈旧几秒无害 |
| 排行榜 | ✅ | 本来就是近似值 |
| 好友列表、公会信息 | ✅ | 同上 |
| **钱包余额** | ⚠️ **仅作展示值，带 `ver`** | 绝不用它判定"够不够钱" |
| **背包 / 资产** | ⚠️ 同上 | 绝不用它判定"有没有这件" |
| **任务是否已领奖** | ❌ | 这个判定必须读 PG |
| 认证凭据 | ❌ | 登录第一步直读 PG |

> **缓存解决的是"显示"问题，不是"判定"问题。**
> 任何会导致状态变更的判定——够不够钱、有没有道具、奖励是否已领——必须在**写事务内部用 SQL 条件表达**。

```sql
-- 扣款永远是这个形状。不存在"先读缓存看够不够"这一步。
UPDATE player_wallet SET coins = coins - 100, ver = ver + 1
 WHERE player_id = $1 AND currency = 'coins' AND coins >= 100;
-- RowsAffected() == 0 → 余额不足，事务回滚
```

```sql
-- 领奖的幂等靠唯一约束，不靠"查一下领过没有"
INSERT INTO task_claim(player_id, task_id) VALUES ($1, $2);
-- 冲突 → 已领过，整个事务失败
```

于是**缓存陈旧的最坏后果是界面上的数字慢一会儿**，不可能产生超卖、重复领奖、道具消失。这和 §0 "要机制不要纪律"是同一个手法——不是把缓存做到强一致，而是**让缓存的错误无法造成损害**。

#### 登录的实际读路径

```
1. 认证            SELECT ... FROM player_auth WHERE ...   ← 直读 PG，不缓存
2. 取 bundle       HGETALL player:{id}:bundle
   ├─ 命中  →  直接返回（data + ver）
   └─ 未命中 →  单条 SQL（json_build_object，一次往返取全部）
                → Lua CAS 回填（带 ver + TTL）→ 返回
3. 不写任何东西     ← 登录路径禁止写事务（否则每次登录一次 WAL fsync）
```

**bundle 里的任何数值都只用于显示。** 玩家下一步的花钱/用道具操作都走写事务，在事务里用 SQL 条件重新判定权威值——这时 bundle 是否陈旧已经不重要。

#### 一条警告：两套权威模型不能混用

| | PG 权威（当前设计） | Actor 内存权威（`WriteBehind`，§18.4 未实现） |
|---|---|---|
| 权威在哪 | PG 行 | **玩家 actor 的内存** |
| 服务进程 | 无状态，任意一台处理 | **有状态，必须路由到同一台** |
| 路由 | 不需要 | **Redis 路由表**（和房间路由同一机制） |
| 读 | Redis 缓存 or PG | **必须找到 actor 问它** |
| 写 | 立即事务 | 改内存，定时 / 按事件落库 |
| Redis 角色 | 读缓存（派生物） | 落库中转，或半权威 |
| 登录 | 读 PG / 缓存 | 查路由表 → 有 actor 就问它；没有就从存储加载并建 actor |
| 新增要解决的 | — | actor 迁移、**脑裂**、落库时机、优雅停机刷盘 |

两套各自都自洽，**混用一定出错**——因为混用时没有唯一判据，内存/Redis/PG 三者谁新谁旧无人知道。

当前选 PG 权威，理由：这个游戏的写入天然攒批在对局结束，没有高频内存改动需要吸收；而**脑裂是分布式系统里最难调的一类 bug**，没有真实需求不该引入。按 §18 这是 `SavePolicy` 上的开关，不是不可逆决定。

### 17.11 一致性窗口与歧义态

#### 一条不变式

> **允许释放内存的条件：这块内存里的每一个字节，都已经存在于至少一个持久化介质中。**

| 内存里的东西 | 释放时它在哪 |
|---|---|
| `State`（1 MB，地形+虫子+弹道） | **不需要持久化**——录像在对象存储里，随时能重放 |
| `BattleOutcome`（胜负、伤害、统计） | **完整存在于 XADD 的消息体里** |
| 录像字节 | 对象存储（③ 已完成） |

**「还没落库」不等于「会丢」。** 中间有一个持久化队列承接。

#### 窗口在哪

```
battle 进程                        settle worker                玩家
──────────────────────────────────────────────────────────────────────
① BattleOutcome 产出
② 推结果界面 ─────────────────────────────────────────→ 立刻看到胜负/伤害
                                                       （客户端自己的 sim 算的）
③ 录像 PUT → 对象存储   ✅ 已持久
④ XADD → Redis Stream   ✅ 已持久（consumer group + ack）
⑤ 释放 wasm 内存        ← 内存在这里清除
   ╎
   ╎ ←──────── 窗口 ────────→
   ╎                      消费 XADD
   ╎                      BEGIN
   ╎                        UPDATE battle_record SET status='settled'
   ╎                          WHERE status='running'    ← 幂等闸
   ╎                        UPDATE player_rating
   ╎                        INSERT player_battle_stats
   ╎                        UPDATE player_currency
   ╎                      COMMIT ──────────────────────→ MMR/金币才可见
   ╎                      XACK
   ↓
   在这个窗口里登录：PG 里 status 还是 'running'
```

**典型几十毫秒到几秒**；settle worker 积压或挂掉时可以是几分钟以上——所以不能靠"窗口很短"来蒙。

这也解释了 **③ 为什么必须在 ④ 之前**：录像是真相源。若 XADD 成功而录像没传上去，`redis-queue`（"可丢"实例）一旦整机断电，对局就真丢了。顺序反过来就没有兜底。

#### 窗口里读到什么

| 问题 | 答案 |
|---|---|
| 会读到结算**前**的 MMR 和金币吗？ | **会。** PG 里确实还是旧值 |
| 会读到**自相矛盾**的数据吗（MMR 加了金币没加）？ | **不会。** 同一个事务 |
| 能**分辨**这是结算前的状态吗？ | **能。** `battle_record.status` 就是判据 |

第三行是刻意设计的，也是"预插 `status='running'`"的真正用途：

```
幂等闸和奖励发放在同一事务里，所以
    status='settled' 可见  ⟺  MMR/金币的新值可见
不存在「一个可见另一个不可见」的中间态。
```

**`status` 因此是一个可靠的"结算是否已落库"标志位**，不需要额外协调。重连/登录的三状态判别（§17.8）里中间那行就是这个窗口：

| 路由存在 | PG status | 玩家看到 |
|---|---|---|
| ✅ | running | 回到对局（State 在 battle 内存里） |
| ❌ | **running** | **"结算中"——不给过期的 MMR 数值** |
| ❌ | settled | 结果界面，数据完整 |

> **不确定的时候显示"结算中"，而不是显示一个过期的数字。**

#### 玩家实际体验：确定性送的好性质

```
对局结束瞬间 → 胜利！造成伤害 1247，命中率 73%
               └─ 客户端自己的 sim 算出来的，和服务端逐位一致
               └─ 零等待，不读数据库

同一界面下半 → 段位变化：[ 结算中… ]   ← 只有这里需要等
                金币奖励：[ 结算中… ]
```

**胜负和战斗统计是"事实"，客户端自己就有；MMR 和金币是"派生量"，必须等数据库。** 确定性 lockstep 把需要等待的部分压到了最小——这也是 `BattleOutcome` 里不能放 `MMRDelta` 的原因（§6.4）。

#### 同类窗口的完整清单

| 窗口 | 会读到旧数据吗 | 机制 |
|---|---|---|
| **对局结束 → 结算提交** | 会，但有 `status` 标志 | 幂等闸 + 显示"结算中" + 对账兜底 |
| **购买事务提交中途进程崩** | **不会** | 客户端带同一 `idem_key` 重试，`UNIQUE(idem_key)` 决定结果。**不存在中间态** |
| **写 PG 成功但 `DEL` Redis 失败** | **会**，方向相反（库里新，缓存旧） | `ver` CAS 回填 + TTL 兜底 + DEL 失败进补偿队列 |
| **`synchronous_commit = off` 的批量写** | 整机断电会丢 | 只用于"丢了无感"象限；进程崩不丢（WAL 在 page cache） |
| **统计数据的 30 秒攒批窗口** | 进程挂则丢这 30 秒 | **设计上接受**，判据："丢了不产生客诉" |

第二行值得强调：**事务原子性 + 幂等键消灭了"提交中途崩溃"这个歧义态**。客户端永远不需要知道"到底提交成功了没有"——用同一个 `idem_key` 重试，数据库会给出唯一正确的答案。

#### 落到一句话

> **"内存清除了但库还没写完"是真的；"数据丢了"是假的；"玩家读到旧值而不自知"也是假的。**
>
> ① 内存只在数据已进入持久化介质后释放
> ② `status` 和奖励在同一事务，所以状态标志绝对可信
> ③ 不确定的时候显示"结算中"，而不是一个过期的数字

**残余风险**（接受，不是解决）：录像 PUT 失败 **且** Redis 整机断电丢了事件 → 这局数据无法恢复，对账任务标 `aborted`，保护所有人的 MMR。概率是两个独立故障的交集，代价是一局对战的奖励。

---

## 18. 框架通用化：房间制游戏服务器

### 18.1 范围与非目标

**目标：** 一套能承载**任意房间制游戏**的服务端框架，包含确定性帧同步和非确定性状态同步两类。

**使用者：** 只给自己未来的游戏。**不做**语义化版本、公开 API 稳定性承诺、迁移指南、文档站。

**非目标：** 持久化开放世界（MMO）。场景常驻、AOI、角色状态连续落库这一类不在范围内 —— 见 §18.8 的翻盘条件。

> **先做框架、后做游戏是这个领域最经典的陷阱。** skynet、Pomelo、KBEngine 能活下来是因为它们是**从一个已上线游戏里提取出来的**。没有真实游戏时，抽象会按想象的需求设计，而想象的需求有一半是错的。
>
> 所以本节的路线是**「按可提取设计」，不是「先做通用」**：现在只定接缝、强制依赖方向，不写第二个游戏才用得上的实现（§18.6）。

### 18.2 四层划分

```
L0  基础设施          ← 完全通用
      进程骨架、配置、日志、指标、健康检查、优雅退出
      gate：长连接 / 认证 / 限流 / 重连 / 路由
      服务发现、gRPC 骨架、TaskQueue 抽象

L1a 身份与社交        ← 完全通用，可外置，真正跨游戏复用
      账号、登录、三方绑定、实名、风控
      好友、聊天、公会、推送
      排行榜（派生物）
      IAP 收据校验（校验是外部调用，不进事务）
      纯文本邮件

L1b 经济与进度        ← 单库单事务，自研，每个游戏不同
      钱包 / 货币 / wallet_ledger / 订单 / 支付发货
      背包、任务、成就、通行证
      MMR、battle_record
      带奖励附件的邮件

L2  房间与会话        ← 通用框架 + 能力声明
      RoomHost：生命周期、席位、重连、观战、超时闸、panic 隔离
      匹配 / MMR 计算 / 组队 / 填 bot
      录像录制与回放（容器通用，内容格式由 L3 定）
      结算投递、幂等闸、对账

L3  游戏逻辑          ← 每个游戏不同，这是插件点
      本游戏：LockstepRoom（确定性 wasm sim）
      背包模型、货币种类、物品模型、任务结构、成长曲线
      其他游戏：状态同步 / 回合 RPC / 卡牌
```

§3~§17 写的东西绝大部分落在 L0~L2。通用化不是推翻它们，是**划线**。

### 18.2b L1 必须切成两半，判据是事务边界

> **凡是必须和「扣钱 / 发货 / 幂等键」出现在同一个事务里的数据，永远不能放在另一个进程的数据库里。**

这条判据直接把原来那个"L1 账号与存储"切开：

| | L1a 身份与社交 | L1b 经济与进度 |
|---|---|---|
| 有没有经济事务 | 没有 | **有，且是核心** |
| 能不能外置给第三方 | **能** | 不能 |
| 跨游戏复用 | **真的能复用** | 复用它等于复用游戏设计 |
| 边界案例 | 纯文本邮件 | **带奖励附件的邮件**（必须在事务内） |

**这修正了本节早先的说法**（"L1 是跨游戏复用价值最高的一层"）——只有一半是。经济规则（货币种类、物品模型、任务结构、成长曲线）**就是游戏设计**，复用它们就是复用游戏设计。所以 L1b 只提供**机制**（行级事务、ledger、幂等键），不提供模型。

#### 这条判据的来源：Nakama 的边界决策

Nakama 是**一个进程，不是一个库**——它自带 PG schema、token 体系、WebSocket 连接、match registry、matchmaker、dashboard。只有三种拓扑：

| 方案 | 结果 |
|---|---|
| **A** Nakama 当宿主，战斗做成它的 match handler | ❌ 要和它的生命周期搏斗（wazero + 1 MB Pod State + lockstep 驱动）。**把 §4 的核心塞进别人的生命周期里，是拿唯一的技术资产去换几个月的 L1 工期** |
| **B** 对等集成：Nakama 管账号经济，自研管战斗 | ❌ 跨库购买 → 要么 2PC（已否决），要么 saga（**重新造出 §17.9 刚刚消掉的歧义态**）。和 §17 "不要两套权威模型"是同一种病 |
| **C** 只当参考实现，读代码不集成 | ✅ **采用** |

从 Nakama 的 match handler 接口里确实偷到三样东西，已写进 §18.4：`JoinAttempt` 与 `Join` 必须分开（拒绝必须发生在席位分配**之前**）、`OnSignal`（入站控制，不破坏"插件不能主动发消息"）、room `label`（房间列表 / 观战发现）。它的 `wallet` + `wallet_ledger` 双表设计，是对 §17 "ledger 是真相、余额是物化结果"的一次独立外部验证。

### 18.3 四个正交维度

房间制游戏之间的差异，能完整分解成四个可替换件：

| 维度 | 确定性 lockstep | 状态同步 | 回合 RPC（卡牌/棋牌） |
|---|---|---|---|
| **TickDriver** | 输入齐备或超时才步进 | 固定 20~30 Hz，到点就步进 | 永不自驱，纯事件 |
| **状态归属** | 两端各算，服务端转发 + 校验 hash | 服务端权威，下发快照/增量 | 服务端权威 |
| **OutboundCodec** | Intent 广播，几十字节/帧 | 实体增量 + AOI 过滤，KB/帧 | 完整桌面状态 |
| **Recorder** | seed + inputs，重放恢复 | 周期快照 + 增量，快照恢复 | 动作日志 |

框架提供 TickDriver 与 Recorder 的实现族；状态归属和 Codec 由插件决定。

### 18.4 三个接缝

```go
// ── 插件侧：游戏逻辑。被动、无副作用、不持有框架引用 ──
type RoomLogic interface {
    Init(RoomSpec, Rand) error
    JoinAttempt(p PlayerRef) (accept bool, reason string)  // 拒绝发生在席位分配之前
    OnJoin(slot int, p PlayerRef) ([]Outbound, error)
    OnLeave(slot int, r LeaveReason) ([]Outbound, error)
    OnInput(slot int, typ uint8, payload []byte) ([]Outbound, error)
    OnSignal(payload []byte) ([]Outbound, error)   // 入站控制：强制结束/热参数/对账探针
    Step(tick uint32) ([]Outbound, error)
    SnapshotFor(slot int) ([]byte, error)   // 重连 / 观战 / 落后补齐
    Outcome() (*RoomOutcome, bool)          // bool = 是否已结束，框架轮询
    Close()
}
```

两条来自 Nakama 的教训（§18.2b）：

- **`JoinAttempt` 必须和 `OnJoin` 分开。** 用 `OnJoin` 的 `error` 来表达拒绝，等于在席位已分配之后再回滚，是会在后期反咬的设计债
- **`OnSignal` 是入站的**，所以它不破坏"插件不能主动发消息"。没有它，强制结束和热参数只能伪造系统玩家的输入从 `OnInput` 进来


有一条规则比接口本身重要：

> **插件不持有框架引用，不能主动发消息，只能在返回值里交出去。**

这一条同时买到三样东西：

1. 确定性房间**天然拿不到**不确定输入（时钟、网络、DB）
2. 任何插件都能用**纯函数方式**单测 —— 给输入序列，断言输出序列
3. `Outcome()` 由框架轮询而非插件回调，插件侧**不需要 import 框架**

```go
type TickDriver interface {
    Due(now int64, s InputState) []uint32   // 本轮推进到哪些 tick，可能 0/1/多个
}
//   LockstepDriver    输入齐备或超时才产出        ← 本游戏用
//   FixedRateDriver   到点就产出，不等输入         ← 只留接口
//   EventDriver       永远返回空，全靠 OnInput     ← 只留接口

type Recorder interface {
    Header(RoomSpec) []byte
    OnInput(tick uint32, slot int, payload []byte)
    OnSnapshot(tick uint32, full []byte)    // FixedRate 用；Lockstep 永不调用
    Finish() (blobKey string, err error)
}
//   InputOnlyRecorder       ← 本游戏用
//   SnapshotDeltaRecorder   ← 只留接口
```

存储策略按**实体**声明，不是全局架构决定：

```go
type SavePolicy int
const (
    SyncTransactional SavePolicy = iota // 资产：立即事务，玩家等 COMMIT
    Batched                             // 统计：攒批 UPSERT
    FireAndForget                       // 埋点：可丢
    WriteBehind                         // 高频大体积：Redis 权威 + 定时落库（未实现）
)

registry.Register("wallet",    SyncTransactional)
registry.Register("inventory", SyncTransactional)
registry.Register("stats",     Batched)
```

背包模型**不进框架，属于 L3**（§18.2b：物品模型是游戏设计）。框架只提供行级事务、ledger 和幂等键这些**机制**：

```go
// 这个枚举住在 worms module 里，不在 core 里
type InventoryModel int
const (
    BitsetUnlock InventoryModel = iota // 外观解锁，4000 件 = 500 字节 ← 本游戏用
    ItemInstance                       // 带强化/词条/耐久，一行一件
)
```

### 18.5 能力声明：把纪律变回机制

```go
type RoomCaps struct {
    Deterministic bool   // true → RoomHost 构造时不把 DB/Clock/Rand 交给插件
    MaxStateBytes int    // 超限熔断，数字由游戏填
    MaxDurationMs int64
}
```

确定性房间在**构造期**就拿不到 DB handle —— 不是"约定不要用"，是"没有东西可用"。这和 `no_std`、`#[derive(Pod)]`、`UNIQUE(idem_key)` 是同一个手法（§0）。

### 18.6 现在写什么、不写什么

"只给自己用"换来的最大一笔钱，是不写用不到的实现。

| 现在写 | 现在不写 |
|---|---|
| 三个接口定义 + `RoomCaps`（**✅ 2026-11-05**：`core/room.go`） | FixedRateDriver / SnapshotDeltaRecorder（`panic("not implemented")`） |
| `RoomHost`：goroutine、有界 channel、席位、超时闸、panic 隔离、录像、结算投递（**✅ 2026-11-05**：`core/host.go`） | AOI、实体系统、插值 / 延迟补偿 |
| LockstepDriver + InputOnlyRecorder（**✅ 2026-11-05**：`core/driver.go` / `worms/record.go`） | `WriteBehind` 的 EntityStore（留枚举，default 分支 panic） |
| **L1a 身份与社交**独立 module（可外置） | 语义化版本、迁移指南、文档站、配置化、热加载、脚本层 |
| **L1b 经济与进度**：只写机制（行级事务 / ledger / 幂等键） | 物品模型、货币种类、任务结构——这些是 L3 |
| CI 依赖方向检查（**✅ 2026-11-05**：两个 CI 文件的 `roomd` job） | `ItemInstance` 背包模型 |

> **"可维护"在只给自己用的框架里，意思是「删起来便宜」，不是「扩起来容易」。**
> 开源框架能活下来，靠的是有人的工资绑在上面（skynet：小 C 内核 + 作者自己在用；Nakama：公司的开源内核；Colyseus：单一清晰抽象 + 托管收入；OpenRA：有人真的在玩；Pomelo：撤资即死），不是因为设计得好。自用框架没有这笔工资，所以唯一能长期成立的性质是**删除成本低**——这正是"只定接缝、不做抽象 + CI 强制依赖方向"的理由。

> **接口定义现在写，实现等第二个游戏再写。**
> 接口写错的代价是改签名；实现写错的代价是删掉一个月的代码。

依赖方向用 CI 守，不靠记性：

```bash
# core 里出现任何游戏专有包就构建失败
go list -deps ./core/... | grep -q '/worms/' && { echo "core 被游戏逻辑污染"; exit 1; }
```

```
module  game-server-core    ← 绝不 import 任何游戏逻辑（CI 强制）
module  worms               ← import core，实现 RoomLogic
```

#### 实现记录（2026-11-05）：一个 module，三个 package，箭头照样只朝一个方向

M4 第一刀落地的是**一个 Go module** 里的三个顶层 package，不是上面那两个
module：

```
gitlab.papegames.com/xingyin/boom-squad
  core/     ← 绝不 import worms/ 或 hosts/（CI 强制）
  worms/    ← import core，实现 RoomLogic
  hosts/    ← 可执行程序：roomd / roomcli / wazero-check / wazero-ffi
```

拆成两个 module 的那天是 core 真要独立成仓库的那天。在那之前，两个 module
买到的只有两份 `go.mod` 和一次 `replace` 指令 —— 而**要守的那条性质和
module 边界无关**：

```bash
go list -deps ./core/... | grep -q '/worms/\|/hosts/'   # 非空就失败
```

这一行在两个 CI 文件里都跑（`roomd` job）。`hosts/` 也进了 grep：上面那段
原文只写了 `/worms/`，而一个从 `core` 反向 import 具体宿主的 import 同样是
把箭头掉过头来。

**这条检查刻意不在 `lint` 里**，虽然它看起来属于那里：`lint` 跑在
`rust:1.99.1-bookworm` 上，那个镜像里没有 Go 工具链。放进去的结果是一个
`go: command not found`，而那种红和"分层被破坏了"长得完全不一样 —— 一道会
因为无关原因变红的闸，最后总是被人加上 `|| true`。

### 18.7 因通用化重开的结论

通用化打掉的是**确定性这个地基**，所以下面这些结论必须按能力重新限定：

| 原结论 | 通用框架里的处境 |
|---|---|
| 铁律：battle 不连数据库（§17.1） | 降为**能力绑定的默认**。确定性 = 正确性要求；状态同步 = 性能建议 |
| 录像 = seed + inputs（§10） | 只对确定性成立。状态同步要快照+增量，**体积大 10~100×**，存储成本成为真实约束 |
| 崩溃恢复靠重新模拟（§17.3） | 状态同步只能靠周期快照，**必然丢最后 N 秒** |
| 每房间一个 wasm 实例（§7.2） | 降为 LockstepRoom 的实现细节。无确定性要求时原生 Go 更合适 |
| ~1 MB State / 1.1 GB 内存上界（§17.8） | 这是本游戏的数字。框架只提供预算声明 + 熔断 |
| 写入天然攒批在对局结束（§17.2） | 只对回合制成立。MOBA/射击可能每几分钟就有必须落库的事件 |
| 外观 bitset 背包 | **移出框架，归 L3**（§18.2b）。框架只提供事务与 ledger 机制 |

**与同步模型无关、原样存活的部分：** 进程切分（§6.1）、gate 的连接/鉴权/限流/重连路由（§6.2~6.3）、房间 = goroutine + 有界 channel + panic 隔离（§7.2）、三层超时闸（§17.8）、预插 `status='running'` → 幂等闸 → 对账（§17.9）、ledger 是真相余额是物化结果、SavePolicy 四象限、cache-aside。

### 18.8 翻盘条件

出现下面任一条，本节的范围定义需要重开：

1. **第二个游戏是持久化开放世界。** 那么 `WriteBehind` + `ItemInstance` 必须实现，L1b 要为"角色状态连续落库"让路，§17.1 的铁律降为纯建议
2. **第二个游戏迟迟不出现。** 那么 L2 的接口抽象是纯成本，应该把 `RoomHost` 和 `LockstepRoom` 合回去
3. **框架要开放给外部开发者。** 那么必须补 API 稳定性、语义化版本和文档，工作量翻倍 —— 当前明确不做
4. **L1a 决定外置**（接 Steamworks 或第三方账号中台）。那么 L1a 的实现工作消失，但 §18.2b 的事务判据必须更严格地执行：任何需要和发货同事务的字段都不能迁过去

---

## 19. 工时与范围杠杆

单位是**编程人月（PM）**，不含美术、音乐、市场、发行、版号。

### 19.1 分块

按工作块估，不按 §14 的里程碑编号（里程碑之间有重叠和并行）：

| 工作块 | 对应 §14 | PM |
|---|---|---|
| 确定性地基 + FFI 签名 + CI 矩阵 | M0 | 2.5~3.5 |
| **玩法（地形、25 件武器、手感、工具）** | M1~M2 | **6~10** |
| 联网 + 房间 + 重连 + 观战 | M3~M4 | 7~9 |
| 确定性验收门 + bot | M3 / M4.5 | 3.5~5 |
| 商业客户端壳（渲染、UI、资产、音频、本地化、地图工具） | M6 | 8~10 |
| 账号 / 经济 / 商店 / 发行接入 | M5 / M7~M8 | 9~11 |
| 运维 / 压测 / QA / 后台 | M6~M7 | 7~9 |
| 横切（CI、调试工具、文档） | 全程 | 2 |
| 小计 | | 46~60 |
| **+15% 返工与技术债** | | **53~69 ≈ 55~70 PM** |

几个值得单独记的条目：25 件武器 ≈ 2.0；**忍者绳一件 ≈ 0.5**；**UI 框架 + 约 30 个商业界面 = 4~6（单项最大的一块）**；IAP 收据校验跨 Apple/Google/Steam = 1.5；压测调优 = 1.5；QA + 兼容性 = 2.0。

### 19.2 日历

| 人力 | 日历 |
|---|---|
| 1 人 | 4.5~6 年 |
| 2 人（1 后端 + 1 客户端） | 2.5~3.5 年 |
| 3~4 人 + 美术外包 | 1.5~2.5 年 |
| 6+ 人 | ~1.5 年，收益急剧递减 |

日历 > PM ÷ 人数，原因是上手期、**玩法块（M1~M2）是串行的**、以及没人 100% 的时间都在写功能。加人在玩法块上几乎无效。

### 19.3 三条必须说清的保留意见

**① 玩法块是一次搜索，不是一次施工。** 它的完成条件是"好玩"，所以尾巴最长；而它又排在最前面，于是它的方差会推倒后面所有日期。唯一的缓解手段正好是架构已经提供的那几样：`sim-dev` 两秒迭代、手感实验可重放、bot 驱动自动回归。

> **把搜索做快，而不是把搜索估准。**

**建议给玩法块一个 4 个月的硬 timebox。** 到期还不好玩，就回去重估玩法方向，而不是继续加功能。这和 §16.7 "时间充足的真正风险是在游戏还不好玩的时候去完善基础设施"是同一条防线。

**② 美术是另一笔预算，而且这个品类异常重。** 每件武器一套虫子的持握/瞄准/开火动画（25 件 = 25 套），加上走/跳/攀/落地/受伤/死亡/庆祝/工具，再加地图美术、UI 美术、特效、音效、音乐 ≈ **15~25 PM 或等价外包**。它和编程并行，但**可能才是真正的关键路径**，而程序员普遍低估它。**现在就该开始找人/谈外包**，因为它有交付周期。

**③ 这套架构在工时上大致打平，但成本前置。**

| | PM |
|---|---|
| 成本：确定性 / Q16.16 / `no_std` / CI 矩阵 / 不同步工具 | +3~5 |
| 成本：wasm 宿主 | +1 |
| 成本：三语言 FFI | +2~3 |
| 成本：框架分层 | +1~2 |
| 收益：地形零同步（§4.10） | −3 |
| 收益：录像（§10） | −2 |
| 收益：bot 用真实物理（§8） | −2 |
| 收益：反作弊（§5.5） | −2 |
| 收益：崩溃恢复（§7.3） | −1 |
| 收益：自动回归 | −1.5 |
| **净** | **≈ 0** |

> **不是「更贵换更好」。** 可审查性、可证明的公平性、可丢弃的客户端，是免费附带的。
> 但**成本集中在前期（M0~M3），收益摊在后期（M4~M8）**，所以第一年确实会"感觉贵"。那个感觉是真的，但它不是最终账本。

### 19.4 范围是 2 倍杠杆，而技术栈只是 15% 杠杆

| 范围 | PM | 日历 |
|---|---|---|
| **Steam-PC 最小商业范围** | **30~40** | 1 人 2.5~3.5 年 / 3 人 1~1.5 年 |
| Steam-PC 完整 | 45~55 | |
| **PC + 国内手游双端** | **65~85** | 1 人 5~7 年 / 3 人 2~3 年 |

Steam 单平台砍掉的，绝大部分在账号/经济/发行那一块：

| 砍掉 | PM |
|---|---|
| L1a → Steamworks（账号/好友/成就/排行榜） | −3 |
| 商店与支付 → Steam | −1.5 |
| 不做实名/防沉迷/版号 | −1.5 |
| 不接渠道 SDK（十几家，一家一次） | −2 |
| 单平台 QA | −1.5 |
| 功能裁剪（不做坍塌、武器 25→15、bot 只填席位和托管、不做观战、不做通行证、后台用 SQL 脚本代替） | −5 |

> **Q1（要不要做国内手游发行）同时决定两件事：L1a 要不要自研，以及总工期翻不翻倍。**（它曾经也决定引擎，§16.6 定稿后不再。）

**所以：先定范围，不要先定技术。** 范围是 2 倍杠杆，技术栈是 15% 杠杆——花在选型上的思考，收益低于回答 Q1。

---

## 20. L1b 经济与进度：schema 与写策略

> **本节整体 deferred（§0.5：PC/Steam 单平台不做经济）。** 不要按这一节开工。
>
> 留着不删，原因是它的设计成本已经付掉了，而且其中三样东西**在 PC 版就要用**：
> 1. **§20.5 的幂等闸门形状**——`battle_record` 的结算路径（§17.9 第 5 步）照样要它
> 2. **§20.6 的 bitset + CI 断言 id append-only**——PC 版也有皮肤解锁
> 3. **§20.8 的 `SET LOCAL synchronous_commit`**——任何批量 flusher 都适用
>
> PC 版实际需要的只有：`player`（Steam ID 映射）、`battle_record`、`player_rating`、`player_battle_stats`、`player_cosmetic`。**五张表，没有钱。**

§17 写的是**流程**（谁在什么时候写、崩了怎么办、缓存怎么对），这一节写的是**形状**（有哪些表、哪一列能被谁改）。两节必须一起读。

### 20.1 两个曾经卡住这一节的输入，现在都被化解了

这一节一度被两个未定问题挡住。它们的正确处理方式不是等答案，而是让 schema 对答案不敏感。

**① 单币种 vs 多币种 → 不影响形状。** 钱包是**一行一玩家、一列一币种**，所以币种数是列数，不是结构。从 1 种加到 3 种是一次 `ALTER TABLE ADD COLUMN`——一个项目生命周期里发生两三次的事。

具体建议是 **2 种**：

| 币种 | 入口 | 出口 |
|---|---|---|
| `coins` 软通货 | 对局奖励、任务、通行证 | 商城的一部分、消耗品 |
| `gems` 硬通货 | **只有内购** | **只有商城** |

一条必须写进代码的硬规则：**`gems → coins` 允许，`coins → gems` 永久禁止。** 反向可兑换会同时造成两件事——打金工作室立刻有了变现路径，以及**所有软通货产出点都变成了实质上的发钞权**（任何一个奖励数值配错，就是一次通胀事故而不是一次手感问题）。单向是用 schema 守的：没有那条兑换路径的 `order_kind`。

**② 是否做玩家交易 → 决定是「不做」，而且这是个架构级的不做。** 理由不是工作量：

> 玩家交易把经济从**每人一本账**变成**一张转账图**。每一个经济类漏洞都住在那张图里。

它会一次性拉进托管（escrow）、双边原子性、交易诈骗的客服成本、RMT/打金、以及一整套反欺诈面。百战天虫这个品类的经济深度撑不起这笔开销。写进 §12。

> 如果将来真要做：改动是**加表，不是改表**——`trade_offer` + `trade_item` + 托管状态机，钱包和流水的形状不动（因为流水本来就是双向有符号的）。代价主要落在风控和客服，不在数据层。这是「现在不做」成本可控的原因。

### 20.2 L1a / L1b 的分界（§18.2b 判据的落地）

> **凡是必须和「扣钱 / 发货 / 幂等键」出现在同一个事务里的数据，永远不能放在另一个进程的数据库里。**

```
═══ L1a 身份与社交 ═══  可外接。Steam 平台下这一整块被 Steamworks 替掉
  player              玩家主体（uid / 昵称 / 创建时间 / 封禁态）
  player_auth         登录凭证：(platform, external_id) 唯一
  player_identity     实名 / 年龄段 —— 仅国内，Q1 决定它存不存在
  friendship          好友关系（双向两行，写时成对）
  排行榜               Redis ZSET 为主，PG 只存周期性快照

═══ L1b 经济与进度 ═══  单库单事务，自研，每游戏一份
  player_currency     钱包：一行一玩家，一列一币种
  wallet_ledger       流水：append-only，唯一真相
  purchase_order      订单：内购 + 虚拟货币消费，幂等键在这里
  player_item         有数量的道具
  player_cosmetic     装饰性解锁：bitset
  player_progress     等级 / 经验 / 通行证
  player_task         任务进度
  player_rating       MMR
  player_battle_stats 每局战绩，append-only
  battle_record       对局记录（§17.9 第 2 步已建）
  player_mail         邮件 —— 带奖励附件的那种必须在 L1b
```

两条边界上容易放错的：

- **邮件要切开。** 纯文本公告邮件是 L1a；**带奖励附件的邮件是 L1b**，因为「领取」就是一次发货，必须和钱包在同一个事务里。
- **排行榜是 L1a**，因为它是派生物、丢了能重算。但**MMR 是 L1b**，因为它在 §17.9 第 5 步那个唯一碰钱的事务里被写。同一个数字的两种身份，别混。

### 20.3 钱包：列，不是行

```sql
CREATE TABLE player_currency (
    player_id   BIGINT PRIMARY KEY REFERENCES player,
    coins       BIGINT NOT NULL DEFAULT 0 CHECK (coins >= 0),
    gems        BIGINT NOT NULL DEFAULT 0 CHECK (gems  >= 0),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
) WITH (fillfactor = 70);
```

「一行一币种」看起来更灵活，但它要用纪律换，列式用机制换：

| | 列式（已选） | 行式（落选） |
|---|---|---|
| 多币种一次扣款 | **单行锁** | 多行锁 → **需要加锁顺序纪律**，否则死锁 |
| 首次使用 | 建号时一行搞定 | 每种币都要 upsert |
| 热更新 | 一行一玩家 → PG **HOT update** 成立 | 行数 ×N，膨胀快 |
| 加一种币 | `ALTER TABLE`，一次 | 不用改 schema |

死锁排序正是一条典型的「靠纪律守的不变量」——写对一次不难，难的是三年后第五个人加一种币的时候仍然是对的。换掉它值一次 `ALTER TABLE`。

`CHECK (>= 0)` 是**最后一道机制**：就算应用层算错了，数据库也不接受负余额。它把一次静默的负数余额变成一次响亮的事务失败。

### 20.4 流水是真相，钱包是它的物化缓存

```sql
CREATE TABLE wallet_ledger (
    id          BIGSERIAL PRIMARY KEY,
    player_id   BIGINT NOT NULL,
    currency    TEXT   NOT NULL,          -- 'coins' | 'gems'
    delta       BIGINT NOT NULL,          -- 有符号；0 非法
    balance_after BIGINT NOT NULL,        -- 写入时的余额，便于对账定位
    reason      TEXT   NOT NULL,          -- 'battle_reward'|'purchase'|'mail'|'refund'|...
    ref_kind    TEXT,                     -- 'battle'|'order'|'mail'
    ref_id      TEXT,                     -- 对应的 battle_id / order_id
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ON wallet_ledger (player_id, created_at DESC);
```

> **不变式：对任意 (player_id, currency)，`SUM(ledger.delta) == player_currency.<currency>`。**

每一次余额变动，必须在**同一个事务里**同时写 `player_currency` 和 `wallet_ledger`。没有例外，没有「这个小奖励不用记」。

为什么不能只留一个余额列——两个理由，第二个更重要：

1. 「我的 500 金币去哪了」是客服工单第一名。没有流水，这个问题无法回答，只能赔。
2. **没有流水，上面那条不变式就不存在，于是「经济有没有出 bug」这个问题变得不可判定。** 有了它，对账任务每天能给出一个确定的是/否。可审查性在这里和 §0.5 是同一件事。

`balance_after` 是冗余的，故意留着：对账发现偏差时，它能把偏差**定位到具体哪一笔**，而不是只告诉你总数不对。

### 20.5 购买事务：和 §17.9 结算用同一个形状

```go
func purchase(ctx context.Context, req PurchaseReq) error {
    tx, _ := db.BeginTx(ctx, nil)
    defer tx.Rollback()

    // ─── 幂等闸门：整个函数的安全性压在这一句上 ───
    res, _ := tx.Exec(`INSERT INTO purchase_order
          (order_id, player_id, sku, price_currency, price_amount,
           idempotency_key, status, created_at)
        VALUES ($1,...,'pending',now())
        ON CONFLICT (idempotency_key) DO NOTHING`, ...)
    if n, _ := res.RowsAffected(); n == 0 {
        return ErrDuplicate          // 已处理过，什么都不做
    }

    // ─── 扣款：WHERE 条件兼做余额检查，不需要先 SELECT ───
    res, _ = tx.Exec(`UPDATE player_currency SET gems = gems - $2, updated_at=now()
                      WHERE player_id = $1 AND gems >= $2`, req.PlayerID, price)
    if n, _ := res.RowsAffected(); n == 0 {
        return ErrInsufficient       // 余额不足 → 整个事务回滚，订单也不存在
    }

    tx.Exec(`INSERT INTO wallet_ledger (...) VALUES (..., -$price, 'purchase', 'order', $order_id)`)
    grantItems(tx, req.PlayerID, req.SKU)     // ← 发货，同一个事务
    tx.Exec(`UPDATE purchase_order SET status='done' WHERE order_id=$1`, ...)
    return tx.Commit()
}
```

三个要点：

1. **幂等闸门是第一条语句**，和 §17.9 第 5 步完全同一个形状。两条碰钱的路径共用一种模式 → **要审查的机制只有一个，不是两个**。
2. **`WHERE gems >= $2` 兼做余额检查。** 先 `SELECT` 再判断再 `UPDATE` 是经典的 TOCTOU 竞态（两个并发请求都读到够，都扣）。放进 `WHERE` 里，并发安全由行锁白送。
3. **扣钱和发货在一个事务里。** 不存在「扣了没发」这个状态——它不是靠补偿流程消掉的，是靠它压根不存在。

**内购（真钱）多一步：收据校验在事务之外、之前。** 校验走 L1a（可外接），返回一个平台订单号，它作为 `idempotency_key` 进来。顺序是刻意的：校验是一次外部 HTTP 调用，**绝不能在持有数据库事务的时候做**——把一个几百毫秒且会超时的网络调用放进事务，就是把连接池和行锁交给别人的服务去管。

### 20.6 装饰性解锁用 bitset

皮肤/帽子/墓碑这类东西的特征：**只有「有/没有」两态，数量会长到上千，而且在每次登录和每次开局都要读全集**（`BattleSpec.Display` 要值拷贝）。

一行一个解锁会给最热的读路径上加一次 N 行 join。所以：

```sql
ALTER TABLE player_cosmetic ADD COLUMN owned BYTEA NOT NULL DEFAULT '';
-- 1000 个装饰物 = 125 字节。一次读，一个列。
```

客户端侧的「有没有」是一次位测试，不是一次查询。

代价是一条必须守住的约束：

> **装饰物 id → bit 下标的映射永久 append-only。id 永不复用、永不重排。**

这条用机制守，不用纪律守：**CI 断言内容文件里的 id 序列是前一个版本的前缀。** 任何重排或复用在提 PR 时就红，不会等到线上有人的皮肤变成了别人的。

> 有数量的道具（消耗品、材料）**不能**用 bitset，走 `player_item (player_id, item_id, qty)` 正常行式。判据是「是不是只有两态」，不是「是不是道具」。

### 20.7 四象限写策略

两条轴：**丢了会不会被投诉** × **写频率**。

| | 低频 | 高频 |
|---|---|---|
| **丢了 = 客诉**（钱 / 道具 / 订单 / MMR） | **同步事务写 PG**，玩家在等 | ← **这一格必须是空的** |
| **丢了可接受**（统计 / 任务进度 / 最后登录） | 直接写 | **攒在 Redis + 批量 flusher** |

右上角那格是这张表的重点。**本游戏里不存在高频的碰钱写入，而这是一条要主动保护的设计性质。** 如果有人提出一个会造出这一格的需求（比如「每命中一次掉金币，实时显示」），正确回答不是「把钱包做快」，而是**把它聚合进结算**——沿用 §17.9 的那条路径，玩家看到的数字来自他自己那份 sim 的确定性输出，落库仍然是每局一次。

左上角「玩家在等」的那些，延迟预算是人的感知，不是吞吐——每秒几十笔，PG 单机随便过。§17.9 第 0 步已经算过这件事，吞吐量小到反直觉。

### 20.8 批量 flusher 与 `synchronous_commit`

右下角那格的做法：

```
Redis HINCRBY task:{uid} {task_id} 1      ← 写路径，亚毫秒
每 10 秒 / 每 1000 条：
  flusher 取走一批 → 一条语句写 PG
  INSERT INTO player_task (player_id, task_id, progress)
  SELECT * FROM unnest($1::bigint[], $2::int[], $3::int[])
  ON CONFLICT (player_id, task_id) DO UPDATE SET progress = ...
```

```sql
BEGIN;
SET LOCAL synchronous_commit = off;   -- ← 只在这个事务里
...批量 UPSERT...
COMMIT;
```

**`synchronous_commit` 必须用 `SET LOCAL`，永远不要全局设。** 这不是风格问题：全局关掉它，碰钱的路径也一起被关掉了，而那条路径关掉它意味着**崩溃可能丢掉已经告诉玩家成功的扣款**。用 `SET LOCAL` 的后果是——忘记设 = 变慢（能发现、无害），而不是 = 丢钱（发现不了、有害）。**让遗漏朝着安全的方向失败**，和 §3.1b 的 `Scratch` 不变量是同一类设计。

flusher 崩掉的后果是 Redis 里那一批任务进度丢了，玩家少一点任务进度。可接受——这就是它在右下角的原因。

### 20.9 PostgreSQL 调优：三条，和 schema 绑死

`player_currency` / `player_progress` / `player_rating` 都是**一行一玩家、反复原地更新**的热表。

1. **`fillfactor = 70`** —— 给页面留空位，让 HOT update 能在同一页里放新版本，不动索引。
2. **热更新列上不要建索引。** 一个索引覆盖了 `coins`，HOT update 立刻失效，每次扣款都变成一次索引写。要按余额查排名？**去 Redis ZSET，不要在钱包上建索引。**
3. **这三张表的 autovacuum 单独调激进**（`autovacuum_vacuum_scale_factor = 0.02`）。默认值是按「大表、少更新」调的，和这里正好相反。

### 20.10 M5 的证伪闸

这一节的设计对不对，不靠评审，靠一个能给出是/否的测试。写进 M5 验收：

| 闸 | 通过标准 |
|---|---|
| **对账** | 对账任务连跑 7 天，`SUM(ledger) != balance` 的行数 **= 0**。不是「很少」，是 0 |
| **重复投递** | 人造一次 Stream 重投 + 一次「Commit 成功后立刻 kill」，余额**必须不变** |
| **并发扣款** | 同一玩家余额刚好够一次购买，并发打 50 次，成功数 **= 1**，余额 **= 0** |
| **TOCTOU** | 去掉 `WHERE gems >= $2` 跑同一个测试，**必须失败**——证明这个测试真的在测东西 |
| **bitset 映射** | 人为重排一个装饰物 id，CI **必须红** |

最后两行是刻意的：**一个永远通过的测试和没有测试是一回事。** 每道闸都要有一个「把机制拆掉之后它会红」的配对验证。

### 20.11 这一节和 §17 的交接

| 问题 | 在哪 |
|---|---|
| 有哪些表、哪一列能被谁改 | §20（本节） |
| 什么时候写、崩了怎么恢复 | §17.9 |
| 缓存和 PG 怎么对齐 | §17.10 |
| 读到中间态会看到什么 | §17.11 |
| 这一层为什么不能外接 | §18.2b |
