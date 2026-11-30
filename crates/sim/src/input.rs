//! 输入帧 —— 20 字节的意图（OVERVIEW §5.1）。
//!
//! **这是进入确定性边界的唯一通道之一**（另一个是开局的 `SimSpec`）。
//! 所以它的布局是一个跨语言、跨版本的契约，而且**刻意不用 protobuf**：
//! protobuf 的前向兼容在 lockstep 里是负资产 —— 它把一次响亮的握手失败，
//! 变成一次安静的局中不同步（§5.6）。
//!
//! 版本倾斜不是要容忍，是要**禁止**。所以这里是定长结构体 + 编译期大小断言。

use crate::trig::Angle;
use bytemuck::{Pod, Zeroable};

/// 意图类型。**数值永不复用、永不重排** —— 录像里存着它们。
#[repr(u8)]
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum IntentKind {
    Move = 1,
    Aim = 2,
    Fire = 3,
    UseItem = 4,
    EndTurn = 5,
    /// 跳。`x == 0` 往前跳，`x == 1` 后空翻（高、往后）。只在瞄准相位、站着的时候。
    Jump = 6,
}

impl IntentKind {
    /// 从线上字节解出来。**非法值返回 `None`，不 panic。**
    ///
    /// 这是 §5.4「Pod 转换是安全的，语义校验不是」的落地：
    /// 把字节 reinterpret 成结构体是安全的，但字节的**含义**必须显式校验。
    pub const fn from_u8(v: u8) -> Option<IntentKind> {
        match v {
            1 => Some(IntentKind::Move),
            2 => Some(IntentKind::Aim),
            3 => Some(IntentKind::Fire),
            4 => Some(IntentKind::UseItem),
            5 => Some(IntentKind::EndTurn),
            6 => Some(IntentKind::Jump),
            _ => None,
        }
    }
}

#[repr(C)]
#[derive(Copy, Clone, Default, Debug, Pod, Zeroable)]
pub struct InputFrame {
    /// 这一帧属于哪个 tick。服务端按它排序后广播。
    pub tick: u32,
    /// 瞄准角，整圈 1024 步。[`IntentKind::Aim`] 用。
    pub angle: u16,
    /// 力度，[0, 1) 的归一化分数（乘上武器的 `max_power` 才是初速）。
    /// [`IntentKind::Aim`] 用。
    pub power: u16,
    /// **M2 不读它们。**
    ///
    /// 留着是因为 `UseItem` 的将来形态需要一个目标点（传送、空袭、
    /// 放置道具），而 20 字节是一个已经写进 §5.1 和 §4.10 的契约 ——
    /// 现在删掉再加回来要动三个宿主和每一份录像。
    ///
    /// M0 时它们是**炮口坐标**，由客户端上报。M2 删掉了那个用法：
    /// 炮口在哪 sim 自己知道（`Worm::muzzle`），而一个客户端说了算的
    /// 坐标既是不可信输入（§5.4）又是重复真相（§4.1）。
    pub x: i16,
    pub y: i16,
    /// 武器槽位。[`IntentKind::UseItem`] 用。
    pub weapon: u16,
    /// [`IntentKind`] 的数值。
    pub kind: u8,
    /// 哪个席位发出的。**服务端填，客户端不可信**（§5.4）。
    ///
    /// sim 拿它和当前回合的队伍比（`Turn::accepts_from`）—— 校验在
    /// 模拟内部，于是每个宿主上都一样，而不是每个宿主写一遍。
    pub slot: u8,
    pub _pad: [u8; 4],
}

/// 20 字节。这个数字在 §5.1 和 §4.10 被反复引用
/// （"改变地形的输入只有 20 字节，所以地形的网络开销是 0"），
/// 所以它是一条断言，不是一个巧合。
const _: () = assert!(core::mem::size_of::<InputFrame>() == 20);

impl InputFrame {
    #[inline]
    pub const fn kind(&self) -> Option<IntentKind> {
        IntentKind::from_u8(self.kind)
    }

    #[inline]
    pub const fn angle(&self) -> Angle {
        Angle::from_steps(self.angle as i32)
    }

    /// 空帧，给下面五个构造器当底。
    const fn of(tick: u32, slot: u8, kind: IntentKind) -> InputFrame {
        InputFrame {
            tick,
            angle: 0,
            power: 0,
            x: 0,
            y: 0,
            weapon: 0,
            kind: kind as u8,
            slot,
            _pad: [0; 4],
        }
    }

    /// 设置瞄准角和力度。**绝对值，不是增量。**
    ///
    /// 绝对值的理由不是手感，是**可见性**：对手的准星和力度条要能画出来
    /// （联机时那是唯一诚实的渠道 —— `State` → `RenderView`）。
    /// 增量式的话瞄准状态就只存在于按键历史里，而按键历史不在 `State` 里。
    pub const fn aim(tick: u32, slot: u8, angle: u16, power: u16) -> InputFrame {
        let mut f = InputFrame::of(tick, slot, IntentKind::Aim);
        f.angle = angle;
        f.power = power;
        f
    }

    /// 开始/停止行走。`dir` 取 `-1` / `0` / `+1`（只看符号）。
    ///
    /// **是持续状态，不是一次性事件** —— 按下时发一帧 `±1`，松开时发一帧 `0`。
    /// 见 [`crate::turn::Turn::walk`]。
    pub const fn walk(tick: u32, slot: u8, dir: i8) -> InputFrame {
        let mut f = InputFrame::of(tick, slot, IntentKind::Move);
        // 方向塞进 `x` 而不是加一个字段：它是一个"这次意图的参数"，
        // 和 `angle` 对 `Aim`、`weapon` 对 `UseItem` 完全同一个位置。
        f.x = dir as i16;
        f
    }

    /// 选武器。
    pub const fn select(tick: u32, slot: u8, weapon: u16) -> InputFrame {
        let mut f = InputFrame::of(tick, slot, IntentKind::UseItem);
        f.weapon = weapon;
        f
    }

    /// 跳。`flip == false` 往前跳，`true` 后空翻。参数塞进 `x`，和 `walk` 同一个位置。
    pub const fn jump(tick: u32, slot: u8, flip: bool) -> InputFrame {
        let mut f = InputFrame::of(tick, slot, IntentKind::Jump);
        f.x = flip as i16;
        f
    }

    /// 开火。**不带任何参数** —— 角度、力度、武器都已经在 `State` 里
    /// （`Turn::aim` / `power` / `weapon`），炮口位置 sim 自己算。
    ///
    /// 这是 M2 相对 M0 最大的协议变化，也是 §4.1 在输入侧的那一面：
    /// 一个参数只要 sim 已经知道，就不该再从线上来一份。
    pub const fn fire(tick: u32, slot: u8) -> InputFrame {
        InputFrame::of(tick, slot, IntentKind::Fire)
    }

    /// 主动结束回合。
    pub const fn end_turn(tick: u32, slot: u8) -> InputFrame {
        InputFrame::of(tick, slot, IntentKind::EndTurn)
    }
}
