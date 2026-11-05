//! # sim-dev —— 不开 Unity 就能看见 sim 在跑
//!
//! 这个 crate 存在的唯一理由是**迭代回路的长度**（OVERVIEW §9.5）：
//! 改一行物理参数，`cargo run` 两秒后看到结果，而不是等 Unity 重编译 C#、
//! 重载 native 插件、再点 Play。
//!
//! 它是 sim 的**第三个宿主**（另两个是 Go+wazero 和 Unity），
//! 这件事本身有价值：三个宿主意味着没有任何宿主能偷偷成为 sim 的隐含依赖。
//!
//! ## 这里没有游戏规则
//!
//! 和 Unity 壳受同一条红线约束（§9.4）：**一行游戏逻辑都不许在这里**。
//! 本文件只做三件事 —— 读键盘变成 `InputFrame`、调 `sim_step`、
//! 把 `RenderView` 画成像素。重力、碰撞、爆炸全在 `sim` 里。
//!
//! ## 操作（热座：永远操作"轮到的那只虫子"）
//!
//! | 键 | 作用 |
//! |---|---|
//! | ← → | 走（**持续状态**：按下发一帧 `Move(±1)`，松开发一帧 `Move(0)`） |
//! | ↑ ↓ | 抬高 / 压低炮口（跟着朝向，和经典一致） |
//! | Z X | 力度 ∓ |
//! | 1 2 3 | 选武器（火箭筒 / 手雷 / 迫击炮） |
//! | 空格 | 开火 |
//! | Enter | 主动结束回合 |
//! | Shift | 以上几项加速 |
//! | P | 暂停 / 继续 |
//! | . | 暂停时单步一 tick |
//! | R | 重开（同一个种子 → 同一局） |
//! | L | **重放校验**：用记下的输入日志从头跑一遍，比对哈希（§3.5 的微缩版） |
//! | Esc | 退出 |
//!
//! 瞄准和力度发的是**绝对值**，而基准取自 `State`（不是宿主自己记的一份）
//! —— 见 `InputFrame::aim` 的注释。宿主自己记一份的后果是：联机时
//! 对手的准星画不出来，而本地热座下这件事看不出来。
//!
//! ## 它为什么要走 `Terrain::blit` 而不是直接读 `State.terrain`
//!
//! 它**可以**直接读 —— 它和 `sim` 在同一个进程里，`cells` 是 `pub`。
//! 但 Unity 壳和 Go 宿主不能：它们只有 `sim_terrain_blit` 那个 FFI 口子。
//! 如果开发宿主走一条别人走不了的捷径，那么"在窗口里看着对"就不再
//! 蕴含"在 Unity 里看着对" —— 而这个 crate 存在的全部价值就是那个蕴含。
//!
//! 所以这个文件里每一次对 `sim` 的调用都有一个 FFI 对应物：
//!
//! | 这里调的 | FFI 上是 |
//! |---|---|
//! | `golden::setup` | `sim_init` + `sim_load_test_map` + `sim_load_default_weapons` + `sim_place_worms` |
//! | `render_view` | `sim_render_view` |
//! | `Terrain::blit` | `sim_terrain_blit` |
//! | `Event::carved_rect` | `sim_carved_rect` |
//! | `Worm::muzzle` | `sim_muzzle` |
//! | `Turn::accepts_from` | `sim_accepts_input` |
//!
//! 最后两行是 M2 加的。它们本来都可以在宿主侧"顺手算一下"（炮口 =
//! 中心 + 10 像素、能不能操作 = 相位是不是 1）—— 而那就是 §4.1 说的
//! 第二份实现：算错了不报错，只是准星偏一点、或者在不该能动的时候能动。
//!
//! 同理：地形**不是每帧重画**的。只在 `TerrainCarved` 到达时重画那一个
//! 矩形（§4.6），而那个矩形是**问出来的**（`Event::carved_rect`，
//! FFI 上是 `sim_carved_rect`）—— 和 Unity 壳将来要写的那几行是同一条
//! 路径、同一个算法。壳自己做那三步换算的话，错了不会报错。

use loc::{fmt1, Lang, Msg};
use minifb::{Key, KeyRepeat, Window, WindowOptions};
use std::time::{Duration, Instant};

use sim::state::{WORLD_H, WORLD_W};
use sim::terrain::{Terrain, SOLID};
use sim::turn::TurnPhase;
use sim::worm::{body_box, team_of, MAX_TEAMS};
use sim::{
    golden, hash, render_view, sim_step, EventKind, EventSink, InputFrame, Rect, RenderView,
    Scratch, State,
};

const W: usize = WORLD_W as usize;
const H: usize = WORLD_H as usize;

/// tick 长度。sim 里没有 `deltaTime`（§3.6），这个数只属于宿主。
const TICK: Duration = Duration::from_nanos(16_666_667);

/// 固定种子。**同一个种子必须给出同一局** —— 这是 `R` 键要演示的事。
///
/// 直接取 golden 场景的那两个种子，不自己定：于是这个窗口里的地图
/// 和 12 格矩阵里跑的是**同一张**图（`golden::setup`），
/// 「看着对」和「哈希对」说的是同一件事（验收 ④）。
const SEED: u64 = golden::M0_SEED;

/// 满血是多少 —— 画血条要一个分母。
///
/// 从**开局契约**里取，不写一个 100：契约是宿主自己填的那份
/// （这里是 `golden::spec()`），所以这个分母和 sim 用的是同一个数。
/// 写死的话，改了契约之后血条会在满血时就只画一半。
const FULL_HP: i32 = golden::spec().worm_hp as i32;

// ── 调色板（§9.6：地形低饱和、角色高饱和，可读性第一） ─────────────
const C_SKY: u32 = 0x1E_2A_38;
const C_TERRAIN: u32 = 0x6B_7A_5E;
const C_TERRAIN_EDGE: u32 = 0x8E_9E_7A;
/// 有密度但**不实体**（`0 < d <= SOLID`）：抛射物穿得过去。
/// 单独一个颜色，于是"软边"肉眼可见 —— 不然挖完的坑边缘看起来是硬的，
/// 而碰撞判定说它是空的，两者不一致时没人会怀疑是画错了。
const C_TERRAIN_SOFT: u32 = 0x3A_46_3E;
const C_PROJ: u32 = 0xFF_C2_3B;
const C_AIM: u32 = 0x40_5A_70;
const C_MUZZLE: u32 = 0xE8_5A_3C;
const C_BAR_BG: u32 = 0x2C_3A_4A;
const C_BAR_FG: u32 = 0x5A_C8_6E;
const C_FLASH: u32 = 0xFF_FF_FF;
/// 当前回合那只虫子头上的标记。
const C_CURSOR: u32 = 0xFF_FF_FF;
/// 队伍色。高饱和、互为对比色 —— 四队要在一张低饱和的地形上能一眼分开。
///
/// 长度和 `MAX_TEAMS` 绑在一起（下面那条断言），于是加第五队的那天
/// 这里会**编译失败**，而不是悄悄把第五队画成第一队的颜色。
const C_TEAM: [u32; MAX_TEAMS] = [0x4A_9E_FF, 0xFF_6B_4A, 0x8E_E0_5A, 0xE0_7A_D8];
const _: () = assert!(C_TEAM.len() == MAX_TEAMS);

/// 标题栏哈希的重算间隔（tick）。
///
/// `State` 是 530 KB，而 `hash_state` 是逐字节 FNV-1a —— 每帧算一次
/// 在 debug build 里是 31 MB/s 的白工，够把 60 fps 吃掉。
/// **不换成更快的哈希**：它跨平台逐位一致这件事就是它的全部意义（§3.5）。
/// 要省的是调用次数，不是算法。
const HASH_EVERY: u32 = 30;

/// 相位名。和事件日志里那个 `kind=4` 一样是**协议词**，不过 `loc` ——
/// 它是 `TurnPhase` 的变体名，翻译它只会让日志和代码对不上。
fn phase_name(p: u8) -> &'static str {
    match TurnPhase::from_u8(p) {
        Some(TurnPhase::Aiming) => "Aiming",
        Some(TurnPhase::Resolving) => "Resolving",
        Some(TurnPhase::Settling) => "Settling",
        Some(TurnPhase::GameOver) => "GameOver",
        // 非法字节。sim 会在下一 tick 把它修好（`turn::step_turn`），
        // 但在那之前它该是看得见的。
        None => "?",
    }
}

/// 宿主侧的一局。注意四块内存都在**宿主**手里：
/// `Scratch` 不在 `State` 里（§3.1b），`EventSink` 也不在。
struct Harness {
    /// 装箱：530 KB，而且 `State` 是 `Copy`（`Pod` 要求），
    /// 一次不小心的赋值就是一次 530 KB 的拷贝。只走 `&mut`。
    state: Box<State>,
    scratch: Box<Scratch>,
    events: EventSink,
    view: Box<RenderView>,
    /// 本 tick 要喂进去的输入。每 tick 清空。
    pending: Vec<InputFrame>,
    /// 全部历史输入。重放校验用的就是它 ——
    /// **输入日志便宜，重放便宜，快照贵**（§7.3）。
    log: Vec<InputFrame>,
}

impl Harness {
    fn new() -> Harness {
        let mut h = Harness {
            // `zeroed_box` 而不是 `Box::new(State::…)`：后者先在栈上造一份
            // 530 KB 的临时量再搬进堆里。
            state: bytemuck::zeroed_box::<State>(),
            // 128 KB，同理。宿主分配一次，每 tick 借给 sim。
            scratch: bytemuck::zeroed_box::<Scratch>(),
            events: EventSink::default(),
            view: Box::<RenderView>::default(),
            pending: Vec::new(),
            log: Vec::new(),
        };
        h.reset();
        h
    }

    fn reset(&mut self) {
        // 一份实现，矩阵和窗口共用（`golden::setup` = `init` + 铺同一张图
        // + 同一张武器表 + 摆虫子）。
        golden::setup(&mut self.state);
        self.events.clear();
        self.pending.clear();
        self.log.clear();
    }

    /// 本地玩家的席位 = 当前虫子的队伍。
    ///
    /// 热座所以永远是"轮到的那一队"。联机时这个数来自服务端
    /// （§5.4：`slot` 是服务端填的），**不由客户端自己算** —— 但那条
    /// 规则守的是别人不能冒充我，而这里只有一个人。
    ///
    /// 队伍走 `worm::team_of`，不写 `% 4`：派生数据只有一份实现（§4.1）。
    fn slot(&self) -> u8 {
        team_of(self.state.turn.worm as usize)
    }

    fn step(&mut self) {
        sim_step(
            &mut self.state,
            &mut self.scratch,
            &self.pending,
            &mut self.events,
        );
        self.pending.clear();
    }

    fn push(&mut self, mut f: InputFrame) {
        f.tick = self.state.tick;
        self.pending.push(f);
        self.log.push(f);
    }

    /// 用输入日志从头重跑，比对最终哈希。
    ///
    /// 这是 §3.5 验收矩阵的单机微缩版：真正的矩阵是
    /// 4 个目标 × 3 种 `scratch` 预填 = 12 次同录像哈希比对。
    /// 这里只有 1 次，但它在**每次手动改参数之后立刻可用**。
    fn verify_replay(&self) -> (u64, u64, u32) {
        let mut s = bytemuck::zeroed_box::<State>();
        golden::setup(&mut s);
        // 预填 0xFF 而不是 0：如果 sim 读了自己未写入的 scratch 字节，
        // 这里就会和实时跑出来的哈希不一样（scratch.rs 的不变量）。
        let mut scratch = bytemuck::zeroed_box::<Scratch>();
        for w in scratch.visited.iter_mut() {
            *w = u64::MAX;
        }
        scratch.n_spans = 0;
        let mut ev = EventSink::default();

        let target = self.state.tick;
        let mut cursor = 0usize;
        for t in 0..target {
            let start = cursor;
            while cursor < self.log.len() && self.log[cursor].tick == t {
                cursor += 1;
            }
            ev.clear();
            sim_step(&mut s, &mut scratch, &self.log[start..cursor], &mut ev);
        }
        (hash::hash_state(&self.state), hash::hash_state(&s), target)
    }
}

// ── 画布 ────────────────────────────────────────────────────────
//
// 两块 u32 缓冲，没有 GPU、没有材质、没有相机。
// 地形本来就是一张位图（§4.1），抛射物是几个点 —— 这就够了。
//
// `bg` 是**持久的地形层**：每帧只 memcpy 到 `buf`，不重新采样 512 KB
// 密度场。它只在开局和 `TerrainCarved` 时局部更新 —— 这正是 §4.6
// 规定的宿主行为，所以开发宿主走的是真实路径，不是一条捷径。

struct Canvas {
    buf: Vec<u32>,
    bg: Vec<u32>,
    /// `Terrain::blit` 的落点。复用，避免每次爆炸分配一次。
    tile: Vec<u8>,
}

impl Canvas {
    fn new() -> Canvas {
        Canvas {
            buf: vec![C_SKY; W * H],
            bg: vec![C_SKY; W * H],
            tile: Vec::new(),
        }
    }

    fn clear(&mut self) {
        self.buf.copy_from_slice(&self.bg);
    }

    /// 把地形的一个矩形重画进背景层。
    ///
    /// 走 `Terrain::blit`（= `sim_terrain_blit` 的函数体），不直接读
    /// `terrain.cells` —— 理由见模块头。
    fn paint_terrain(&mut self, t: &Terrain, r: Rect) {
        if r.is_empty() {
            return;
        }
        self.tile.clear();
        self.tile.resize(r.len(), 0);
        if t.blit(r, &mut self.tile) == 0 {
            // `blit` 宁可不画也不画错一半。走到这里说明缓冲没备够，
            // 那是本函数上面三行的 bug，不是 sim 的。
            return;
        }
        let stride = r.w() as usize;
        for (row, y) in (r.y0 as usize..r.y1 as usize).enumerate() {
            let dst = &mut self.bg[y * W + r.x0 as usize..y * W + r.x1 as usize];
            let src = &self.tile[row * stride..(row + 1) * stride];
            for (d, &s) in dst.iter_mut().zip(src.iter()) {
                *d = density_colour(s);
            }
        }
    }

    #[inline]
    fn put(&mut self, x: i32, y: i32, c: u32) {
        if x >= 0 && y >= 0 && (x as usize) < W && (y as usize) < H {
            self.buf[y as usize * W + x as usize] = c;
        }
    }

    fn rect(&mut self, x: i32, y: i32, w: i32, h: i32, c: u32) {
        for dy in 0..h {
            for dx in 0..w {
                self.put(x + dx, y + dy, c);
            }
        }
    }

    fn disc(&mut self, cx: i32, cy: i32, r: i32, c: u32) {
        // 平方在整数像素空间里算，**不在 `Fx` 里**（§3.7 的硬规则）。
        for dy in -r..=r {
            for dx in -r..=r {
                if dx * dx + dy * dy <= r * r {
                    self.put(cx + dx, cy + dy, c);
                }
            }
        }
    }

    /// 虚线，用来画瞄准指示。纯 Bresenham，整数。
    fn dashed(&mut self, x0: i32, y0: i32, x1: i32, y1: i32, c: u32) {
        let (dx, dy) = ((x1 - x0).abs(), -(y1 - y0).abs());
        let (sx, sy) = (if x0 < x1 { 1 } else { -1 }, if y0 < y1 { 1 } else { -1 });
        let (mut x, mut y, mut err) = (x0, y0, dx + dy);
        let mut n = 0;
        loop {
            if n % 6 < 3 {
                self.put(x, y, c);
            }
            if x == x1 && y == y1 {
                break;
            }
            let e2 = 2 * err;
            if e2 >= dy {
                err += dy;
                x += sx;
            }
            if e2 <= dx {
                err += dx;
                y += sy;
            }
            n += 1;
        }
    }
}

/// 密度 → 颜色。**三段，不是两段。**
///
/// 两段（空气/实体）画出来是一张硬边剪影，那样这个窗口就看不见 M1 的
/// 核心机制：密度是 `u8` 而不是 `bool`。`0 < d <= SOLID` 那一段是
/// "有东西但穿得过去" —— 爆炸坑的软边和地表的抗锯齿边都落在那里，
/// 而它们落在那里是**同一个原因**（亚像素覆盖度写进了同一个字节）。
///
/// 阈值取 `sim::terrain::SOLID`，不自己写一个 128：
/// 碰撞判定和画面必须用同一个数，否则"看着能站"和"真的能站"会分叉。
fn density_colour(d: u8) -> u32 {
    if d == 0 {
        C_SKY
    } else if d <= SOLID {
        C_TERRAIN_SOFT
    } else if d < 0xE0 {
        C_TERRAIN_EDGE
    } else {
        C_TERRAIN
    }
}

/// 挑语言：显式 `--lang` > 环境变量 `SIM_LANG` > 英文。
///
/// 和 `sim-check` 同一套顺序。**不**读系统 locale：开发工具的输出
/// 要能贴进 issue 里，所以默认那一份必须是可预测的同一种语言。
fn pick_lang() -> Lang {
    let mut args: Vec<String> = std::env::args().skip(1).collect();
    match loc::take_lang_flag(&mut args) {
        Ok(Some(l)) => l,
        Ok(None) => std::env::var("SIM_LANG")
            .ok()
            .and_then(|v| Lang::parse(&v))
            .unwrap_or_default(),
        Err(tag) => {
            eprintln!("sim-dev: {}", fmt1(Msg::LangUnknown.get(Lang::En), &tag));
            eprintln!("{}", Msg::DevUsage.get(Lang::En));
            std::process::exit(2);
        }
    }
}

fn main() {
    let lang = pick_lang();
    let mut h = Harness::new();
    let mut canvas = Canvas::new();
    // 开局把整张地形铺进背景层。**这是全程唯一一次全图重画**，
    // 之后只有爆炸矩形。`Rect` 是左闭右开，所以整图就是 `[0,TW) × [0,TH)`。
    canvas.paint_terrain(&h.state.terrain, Rect::WHOLE);

    let mut paused = false;
    let mut flash = 0u32;
    // 标题栏那个哈希，节流重算（见 `HASH_EVERY`）。
    let mut title_hash = hash::hash_state(&h.state);

    // 两条 panic 文案先取出来：`expect` 的参数在成功路径上也会被求值，
    // 而每帧算一次字符串是白给的开销（clippy::expect_fun_call）。
    let err_open = Msg::DevErrOpenWindow.get(lang);
    let err_present = Msg::DevErrPresent.get(lang);

    let mut window = Window::new("sim-dev — M2", W, H, WindowOptions::default()).expect(err_open);

    println!("sim-dev  M2   SIM_VERSION={}", sim::SIM_VERSION);
    println!("  State   {:>8} B", std::mem::size_of::<State>());
    println!(
        "  Terrain {:>8} B  ({}×{})",
        std::mem::size_of::<Terrain>(),
        W,
        H
    );
    println!("  Scratch {:>8} B", std::mem::size_of::<Scratch>());
    println!("  Input   {:>8} B", std::mem::size_of::<InputFrame>());
    // 摆了几只虫子。`place_worms` 在全空气的地形上一只都摆不下去，
    // 而那一局会在第一次 step 里立刻 GameOver —— 一个值得在开头就看见的数。
    println!(
        "  worms   {:>8} alive",
        h.state.worms.iter().filter(|w| w.alive != 0).count()
    );
    println!("  {}", Msg::DevKeyHelp.get(lang));

    let mut next = Instant::now();
    while window.is_open() && !window.is_key_down(Key::Escape) {
        // ── 输入 → InputFrame ───────────────────────────────────
        //
        // 这一段**只问 sim、不记状态**：走路的方向、瞄准角、力度三个值
        // 的基准全部取自 `State`，宿主这边一个字节都不存。
        // 于是"宿主以为的角度"和"sim 里的角度"不可能分叉 —— 它们是同一个数。
        let fast = window.is_key_down(Key::LeftShift) || window.is_key_down(Key::RightShift);
        let astep = if fast { 8 } else { 1 };
        let pstep = if fast { 2000 } else { 400 };

        let slot = h.slot();
        // 轮不到就一帧也不发。**问 sim**（`Turn::accepts_from`，FFI 上是
        // `sim_accepts_input`），不自己比相位 —— 理由见模块头那张表。
        //
        // 不发而不是"发了让 sim 丢掉"：丢掉的那些帧会进输入日志，
        // 于是 `L` 的重放要多跑几千条无效帧。按住方向键看别人的炮弹飞
        // 是常态，所以这不是一个边界情形。
        if h.state.turn.accepts_from(slot) {
            // 走路是**持续状态**（`Turn::walk`），不是一次性动作：
            // 按下发一帧 ±1，松开发一帧 0。基准是 sim 里的那个值，
            // 所以换手时 sim 把它清零之后这里会自动再发一帧。
            let want: i8 =
                i8::from(window.is_key_down(Key::Right)) - i8::from(window.is_key_down(Key::Left));
            if want != h.state.turn.walk {
                h.push(InputFrame::walk(0, slot, want));
            }

            // 瞄准和力度是**绝对值**。↑ 永远是抬高炮口，所以方向要跟着
            // 虫子的朝向翻 —— 角度是 0=右、256=下、512=左、768=上，
            // 朝右时抬高是减、朝左时是加。
            let facing = h
                .state
                .worms
                .get(h.state.turn.worm as usize)
                .map_or(1, |w| w.facing as i32);
            let mut aim = h.state.turn.aim as i32;
            let mut power = h.state.turn.power as i32;
            if window.is_key_down(Key::Up) {
                aim -= astep * facing;
            }
            if window.is_key_down(Key::Down) {
                aim += astep * facing;
            }
            aim = aim.rem_euclid(sim::trig::ANGLE_STEPS as i32);
            if window.is_key_down(Key::X) {
                power = (power + pstep).min(65_535);
            }
            if window.is_key_down(Key::Z) {
                power = (power - pstep).max(0);
            }
            // 没变就不发：按住键不动的那一帧和松开的那一帧没有区别。
            if aim != h.state.turn.aim as i32 || power != h.state.turn.power as i32 {
                h.push(InputFrame::aim(0, slot, aim as u16, power as u16));
            }

            for (i, k) in [Key::Key1, Key::Key2, Key::Key3].into_iter().enumerate() {
                if window.is_key_pressed(k, KeyRepeat::No) {
                    h.push(InputFrame::select(0, slot, i as u16));
                }
            }
            if window.is_key_pressed(Key::Space, KeyRepeat::No) {
                // tick 由 `Harness::push` 填 —— 宿主不猜 tick。
                // 角度、力度、武器、炮口都**不在这条帧里**：它们已经在
                // `State` 里了（§4.1），再传一遍就是两份真相。
                h.push(InputFrame::fire(0, slot));
                flash = 3;
            }
            if window.is_key_pressed(Key::Enter, KeyRepeat::No) {
                h.push(InputFrame::end_turn(0, slot));
            }
        }

        if window.is_key_pressed(Key::P, KeyRepeat::No) {
            paused = !paused;
        }
        if window.is_key_pressed(Key::R, KeyRepeat::No) {
            h.reset();
            canvas.paint_terrain(&h.state.terrain, Rect::WHOLE);
            title_hash = hash::hash_state(&h.state);
            println!("{}", fmt1(Msg::DevReset.get(lang), &format!("{SEED:#x}")));
        }
        if window.is_key_pressed(Key::L, KeyRepeat::No) {
            let (live, replay, ticks) = h.verify_replay();
            let verdict = if live == replay { "OK" } else { "MISMATCH" };
            println!(
                "-- replay {:<8} ticks={} inputs={}  live={:#018x} replay={:#018x}",
                verdict,
                ticks,
                h.log.len(),
                live,
                replay
            );
        }

        // ── 推进 ────────────────────────────────────────────────
        //
        // **瞄准相位也要 step**（§3.6 的修正）：回合计时、虫子下落、
        // 风都在 tick 里。"没人动所以不用 step"会让超时换手永远不发生。
        let do_step = !paused || window.is_key_pressed(Key::Period, KeyRepeat::Yes);
        if do_step {
            h.step();
            // 事件要先收集再用：下面要 `&mut canvas` 和 `&h.state.terrain`，
            // 而 `h.events` 的借用会一直活到循环结束。
            let mut dirty = Rect::EMPTY;
            for e in h.events.as_slice() {
                // sim 发事件，壳决定表现（§3.3）。这里的"表现"是打印一行，
                // 外加 `TerrainCarved` 的那次局部重画。
                println!(
                    "t={:<6} kind={} slot={} pos=({:?}, {:?}) param={}",
                    h.state.tick, e.kind, e.slot, e.pos.x, e.pos.y, e.param
                );
                if e.kind == EventKind::TerrainCarved as u8 {
                    // 矩形**不在事件里**，但也**不由壳来算** —— 壳问 sim
                    // （§4.1）。FFI 上这一行是 `sim_carved_rect`，Unity 壳
                    // 将来写的就是它。
                    dirty = dirty.union(e.carved_rect());
                }
            }
            if h.events.dropped != 0 {
                println!(
                    "{}",
                    fmt1(
                        Msg::DevEventOverflow.get(lang),
                        &h.events.dropped.to_string()
                    )
                );
            }
            // 同 tick 多发就合成一个矩形再画一次 —— 重叠区域不画两遍。
            // 地表塌了之后虫子自己会掉下来（§4.4），宿主不用管。
            canvas.paint_terrain(&h.state.terrain, dirty);
            if h.state.tick.is_multiple_of(HASH_EVERY) {
                title_hash = hash::hash_state(&h.state);
            }
        }

        // ── 画 ──────────────────────────────────────────────────
        render_view(&h.state, &mut h.view);

        // 地形不在这里画 —— 它已经在 `bg` 里了，`clear` 只是一次 memcpy。
        canvas.clear();

        // 虫子。全部数据来自 `RenderView`，和 Unity 壳拿到的是同一份 ——
        // 不读 `State.worms`（那条路 Unity 走不了）。
        let cur = h.view.turn.worm as usize;
        for (i, w) in h.view.worms.iter().enumerate() {
            if w.alive == 0 {
                continue;
            }
            // 身体盒子**问 sim**（`worm::body_box`）：画出来的框和
            // "能不能站在这儿"、"这一发算不算打中"用的是同一个盒子。
            // 自己写 `x-3 .. x+3` 的话，差一像素的症状是"看着打中了没掉血"。
            let (x0, x1, y0, y1) = body_box(w.x as i32, w.y as i32);
            let (bw, bh) = (x1 - x0 + 1, y1 - y0 + 1);
            canvas.rect(x0, y0, bw, bh, C_TEAM[w.team as usize % C_TEAM.len()]);
            // 朝向：在面朝的那一侧点一个像素。没有美术资源，但"它朝哪边"
            // 是走路和瞄准都要看的东西。
            let eye = if w.facing >= 0 { x1 } else { x0 };
            canvas.put(eye, y0 + 2, C_FLASH);
            // 血条。满血的分母来自开局契约，不是一个写死的 100。
            let n = (bw * w.hp as i32 / FULL_HP.max(1)).clamp(0, bw);
            canvas.rect(x0, y0 - 4, bw, 2, C_BAR_BG);
            canvas.rect(x0, y0 - 4, n, 2, C_BAR_FG);
            // 当前回合那只：头上一个标记。
            if i == cur {
                canvas.rect(x0 + bw / 2, y0 - 9, 1, 3, C_CURSOR);
            }
        }

        // 瞄准虚线 + 炮口。只在**能操作的时候**画：炮弹在飞的时候画一条
        // 准星线，看起来像"还能再打一发"。
        if h.state.turn.accepts_from(slot) {
            // 炮口位置和方向都**问 sim**（`Worm::muzzle` / `trig::dir`，
            // FFI 上是 `sim_muzzle`）—— 画出来的线和弹丸的出生点、初速度
            // 方向用的是同一份算法，所以线指哪炮弹就往哪飞。
            let a = sim::trig::Angle::from_steps(h.state.turn.aim as i32);
            if let Some(w) = h.state.worms.get(cur).filter(|w| w.alive != 0) {
                let (mx, my) = w.muzzle(a).to_px();
                let d = sim::trig::dir(a);
                let len = 48 + (h.state.turn.power as i32 >> 9);
                let ax = mx + d.x.mul_int(len).floor_int();
                let ay = my + d.y.mul_int(len).floor_int();
                canvas.dashed(mx, my, ax, ay, C_AIM);
                canvas.disc(mx, my, 3, if flash > 0 { C_FLASH } else { C_MUZZLE });
            }
        }
        flash = flash.saturating_sub(1);

        for p in h.view.projectiles.iter() {
            if p.alive == 0 {
                continue;
            }
            let (x, y) = p.pos.to_px();
            canvas.disc(x, y, 2, C_PROJ);
        }

        // 力度条。没有字体，所以 HUD 全靠几何 + 标题栏。
        canvas.rect(16, 16, 160, 10, C_BAR_BG);
        canvas.rect(
            16,
            16,
            160 * h.view.turn.power as i32 / 65_535,
            10,
            C_BAR_FG,
        );
        // 风：从中点往左或往右长出来的一条。分母是开局契约里的上限，
        // 于是条的长度是"占上限的几成"，而不是一个像素数 ——
        // 调了 `wind_max` 之后这条不会跑出 HUD 外面。
        //
        // 这里直接拿 `to_bits()` 做整数除法：`Fx` 没有 `Fx / Fx`，而
        // 这是**宿主侧的一个 HUD 长度**，不进哈希、不影响模拟 —— 它只要
        // 看着对。真要在 sim 里做除法的那天得先给 `Fx` 加一个确定的除法。
        let wind_max = golden::spec().wind_max.to_bits().max(1);
        let wind_px = h.state.wind.to_bits() * 80 / wind_max;
        canvas.rect(16, 32, 160, 4, C_BAR_BG);
        let (wx, ww) = if wind_px >= 0 {
            (96, wind_px)
        } else {
            (96 + wind_px, -wind_px)
        };
        canvas.rect(wx, 32, ww.clamp(0, 80), 4, C_PROJ);

        window
            .update_with_buffer(&canvas.buf, W, H)
            .expect(err_present);

        // 标题栏 = 没有字体时唯一的文字 HUD。顺序是"这一局在哪儿"
        // （tick / 回合 / 相位 / 谁）、"我在干什么"（角度 / 力度 / 武器）、
        // "它还确定吗"（哈希）。
        window.set_title(&format!(
            "sim-dev — tick {}  turn {} {} worm {}/T{}  aim {}/{}  pow {}  wpn {}  proj {}  hash {:#018x}{}",
            h.state.tick,
            h.view.turn.index,
            phase_name(h.view.turn.phase),
            h.view.turn.worm,
            slot,
            h.view.turn.aim,
            sim::trig::ANGLE_STEPS,
            h.view.turn.power,
            h.view.turn.weapon,
            h.state.proj_count,
            title_hash,
            if paused { Msg::DevPaused.get(lang) } else { "" }
        ));

        // 自己控节拍，不用 minifb 的限速 API —— 少一个会变的依赖面。
        next += TICK;
        let now = Instant::now();
        if next > now {
            std::thread::sleep(next - now);
        } else {
            next = now;
        }
    }
}
