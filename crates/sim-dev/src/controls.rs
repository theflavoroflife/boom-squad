//! 键盘 → `InputFrame` —— 热座和联机**共用这一份**。
//!
//! ## 这一份为什么不许有两个
//!
//! 热座下"按住 ↑ 炮口抬起来"是立刻可见的；联机下中间隔着 100 ms。如果
//! 两种模式各写一份读键盘的代码，那么"窗口里手感对"就不再蕴含"联机时
//! 手感对" —— 而手感是这个 crate 唯一验得到的东西。
//!
//! ## 输入合成缓冲：为什么联机需要它
//!
//! 瞄准和力度发的是**绝对值**，基准取自 `State`（见 `InputFrame::aim`
//! 的注释：宿主自己记一份的后果是联机时画不出对手的准星）。热座下
//! `State` 就是此刻，所以按住 ↑ 的每一帧都在上一帧的结果上继续加。
//!
//! 联机下 `State` 落后 `Delay` 个 tick，而且**没有预测**（回滚机制已就位，
//! 编排还没做，见下和 OVERVIEW §8.2 ③）。于是按住 ↑ 的那 6 帧全部以同一个
//! 旧角度为基准：
//!
//! ```text
//! 不加缓冲：aim 100 → 发 108 → 发 108 → 发 108 …（6 帧后 State 变成 108）
//!           结果：一秒只转 1/6 的角度，外加往服务端灌 6 倍的重复意图
//! 加了缓冲：aim 100 → 发 108（记下 108）→ 发 116 → 发 124 …
//! ```
//!
//! 规则（[`settle`]）：
//!
//! ```text
//! base = 缓冲里那个值（如果还活着），否则 State 里那个值
//! 发出意图之后：缓冲 = { value: 刚请求的值, until: tick + grace }
//! 每次读键盘时：State 已经等于缓冲的值 → 丢掉（收敛）
//!               tick >= until            → 丢掉（超时）
//! ```
//!
//! **它不是模拟的第二份真相。** sim 仍然是 `turn.aim` 的唯一权威；缓冲
//! 只回答一个宿主侧的问题："这条请求我已经发过了吗"。自愈有两条路
//! （收敛 / 超时），所以 sim 钳制或拒绝了某个值时它最多漂 `grace` 个
//! tick 就回到 `State`。
//!
//! ## 它该在客户端预测落地时被删掉
//!
//! 这是**没有预测时的权宜**。回滚的机制本身已经在 M4.5 第一刀落地了
//! （`sim_begin_speculation` / `sim_rollback`，OVERVIEW §8.2 ③），
//! 但预测**还没有** —— 缺的是「重放本地未确认输入」的编排和一套视觉
//! 平滑。等那一刀落地，本地 `State` 就是推测过的此刻，基准重新等于真相，
//! 这整个结构应该消失 —— 而不是变成一个长期的客户端状态层。
//! 两份真相活得越久越难删。
//!
//! 热座模式传 `grace = 0`，于是缓冲在下一次读键盘时必定超时，行为和
//! 第一刀逐字节一致。**这正是它该住在这里而不是 `online.rs` 的理由**：
//! 一份代码，两种模式，而其中一种模式下它是恒等变换。

use minifb::{Key, KeyRepeat, Window};

use sim::{InputFrame, State};

/// "我已经请求过这个值了"。`until` 是宿主 tick，不是模拟里的任何东西。
struct Pending<T> {
    value: T,
    until: u32,
}

/// 读键盘的那一小块宿主状态。
///
/// 里面没有任何模拟量 —— 三个缓冲都是"发过的请求"，`flash` 是开火的
/// 那三帧白光。
#[derive(Default)]
pub struct Controls {
    walk: Option<Pending<i8>>,
    aim: Option<Pending<u16>>,
    power: Option<Pending<u16>>,
    flash: u32,
}

/// 把一个缓冲和 `State` 里的现值对一下，返回该用哪个做基准。
///
/// 两条自愈路径都在这里：收敛（sim 已经是那个值了）和超时。
fn settle<T: Copy + PartialEq>(buf: &mut Option<Pending<T>>, now: T, tick: u32) -> T {
    if let Some(p) = buf {
        if p.value == now || tick >= p.until {
            *buf = None;
        }
    }
    buf.as_ref().map_or(now, |p| p.value)
}

impl Controls {
    pub fn new() -> Controls {
        Controls::default()
    }

    /// 开火那一下的白光还剩几帧。
    pub fn flash(&self) -> u32 {
        self.flash
    }

    /// 每帧调一次，让白光褪掉。
    pub fn fade(&mut self) {
        self.flash = self.flash.saturating_sub(1);
    }

    /// 读一次键盘，把要发的意图追加到 `out`。
    ///
    /// `slot` 是本地玩家的席位，`grace` 是合成缓冲的存活 tick 数
    /// （热座 0，联机由调用方从**量出来的** `lag` 算）。
    ///
    /// 发出去的帧 `tick` 一律是 0 —— 热座下由 `Harness::push` 填成此刻，
    /// 联机下 0 就是协议里的"尽快"（`worms/room.go:333`，服务端把它
    /// 变成 `cur + Delay`）。**宿主两种模式下都不猜 tick。**
    pub fn poll(
        &mut self,
        w: &Window,
        state: &State,
        slot: u8,
        grace: u32,
        out: &mut Vec<InputFrame>,
    ) {
        // 轮不到就一帧也不发。**问 sim**（`Turn::accepts_from`，FFI 上是
        // `sim_accepts_input`），不自己比相位 —— 理由见 `main.rs` 那张表。
        //
        // 不发而不是"发了让 sim 丢掉"：丢掉的那些帧会进权威日志，于是
        // `L` 的重放要多跑几千条无效帧。按住方向键看别人的炮弹飞是常态，
        // 所以这不是一个边界情形。
        if !state.turn.accepts_from(slot) {
            // 换手了。缓冲里那几个值属于上一个回合，而 sim 换手时会把
            // `walk` / `aim` / `power` 重置 —— 留着的那天，新回合的第一帧
            // 会以上一回合的角度为基准，而症状是"刚接手时炮口自己跳一下"。
            self.walk = None;
            self.aim = None;
            self.power = None;
            return;
        }

        let fast = w.is_key_down(Key::LeftShift) || w.is_key_down(Key::RightShift);
        let astep = if fast { 8 } else { 1 };
        let pstep = if fast { 2000 } else { 400 };
        let tick = state.tick;

        // 走路是**持续状态**（`Turn::walk`），不是一次性动作：按下发一帧
        // ±1，松开发一帧 0。基准走缓冲，所以联机下"按下"也只发一次。
        let walk_base = settle(&mut self.walk, state.turn.walk, tick);
        let want: i8 = i8::from(w.is_key_down(Key::Right)) - i8::from(w.is_key_down(Key::Left));
        if want != walk_base {
            out.push(InputFrame::walk(0, slot, want));
            self.walk = Some(Pending {
                value: want,
                until: tick + grace,
            });
        }

        // 瞄准和力度是**绝对值**。↑ 永远是抬高炮口，所以方向要跟着虫子的
        // 朝向翻 —— 角度是 0=右、256=下、512=左、768=上，朝右时抬高是减、
        // 朝左时是加。
        let facing = state
            .worms
            .get(state.turn.worm as usize)
            .map_or(1, |w| w.facing as i32);
        let aim_base = settle(&mut self.aim, state.turn.aim, tick);
        let power_base = settle(&mut self.power, state.turn.power, tick);
        let mut aim = aim_base as i32;
        let mut power = power_base as i32;
        if w.is_key_down(Key::Up) {
            aim -= astep * facing;
        }
        if w.is_key_down(Key::Down) {
            aim += astep * facing;
        }
        aim = aim.rem_euclid(sim::trig::ANGLE_STEPS as i32);
        if w.is_key_down(Key::X) {
            power = (power + pstep).min(65_535);
        }
        if w.is_key_down(Key::Z) {
            power = (power - pstep).max(0);
        }
        // 没变就不发：按住键不动的那一帧和松开的那一帧没有区别。
        if aim != aim_base as i32 || power != power_base as i32 {
            let (a, p) = (aim as u16, power as u16);
            out.push(InputFrame::aim(0, slot, a, p));
            // 两个缓冲一起记：这一帧请求的是**两个**值，哪怕其中一个没变。
            // 分开收敛是故意的 —— sim 钳制了力度而接受了角度时，角度那条
            // 立刻收敛，力度那条走超时。
            self.aim = Some(Pending {
                value: a,
                until: tick + grace,
            });
            self.power = Some(Pending {
                value: p,
                until: tick + grace,
            });
        }

        for (i, k) in [Key::Key1, Key::Key2, Key::Key3].into_iter().enumerate() {
            if w.is_key_pressed(k, KeyRepeat::No) {
                out.push(InputFrame::select(0, slot, i as u16));
            }
        }
        if w.is_key_pressed(Key::Space, KeyRepeat::No) {
            // 角度、力度、武器、炮口都**不在这条帧里**：它们已经在 `State`
            // 里了（§4.1），再传一遍就是两份真相。
            //
            // 注意这里**没有**缓冲：开火是一次性动作，而
            // `is_key_pressed(.., No)` 本来就只在按下那一帧为真。联机下
            // 它会在 100 ms 后才生效，但它不会被发两次。
            out.push(InputFrame::fire(0, slot));
            self.flash = 3;
        }
        if w.is_key_pressed(Key::Enter, KeyRepeat::No) {
            out.push(InputFrame::end_turn(0, slot));
        }
    }
}
