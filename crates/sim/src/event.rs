//! 事件流 —— sim 不渲染，它发事件（OVERVIEW §3.3）。
//!
//! 事件是 sim 对外的**第二条**通道（第一条是 `RenderView`）。
//! 它们描述"发生了什么"，不描述"该画什么"：
//! `Impact{pos, radius}` 而不是 `PlayExplosionAnimation`。
//! 前者壳可以自由决定表现，后者把表现决策塞进了 sim。
//!
//! `EventSink` 是定容的。满了就**丢弃并计数**，不扩容（`no_std` 没有堆），
//! 也不 panic。丢弃规则写下来了，所以两边一致。

use crate::fx::Vec2;
use crate::terrain::Rect;
use bytemuck::{Pod, Zeroable};

pub const MAX_EVENTS: usize = 256;

/// 事件类型标签。**数值永不复用、永不重排** —— 录像里存着它们（§5.6）。
#[repr(u8)]
#[derive(Copy, Clone, PartialEq, Eq, Debug)]
pub enum EventKind {
    /// 抛射物爆炸。`pos` 是爆心，`param` 是爆炸半径（像素）。
    Impact = 1,
    /// 抛射物飞出世界边界，无声消失。
    OutOfBounds = 2,
    /// 抛射物因子步闸被强制终止（[`crate::state::MAX_SUBSTEPS`]）。
    ///
    /// 它是**可观测的**而不是静默的：这道闸真的触发了，说明有个武器参数
    /// 配得离谱，应该被看见。
    SubstepLimit = 3,
    /// 地形变了。`pos` 是圆心，`param` 是半径 —— 宿主用
    /// [`Event::carved_rect`]（FFI 上是 `sim_carved_rect`）问出要上传哪一块，
    /// 再调 `sim_terrain_blit`（§4.6）。
    ///
    /// ## 为什么它不直接携带矩形
    ///
    /// 矩形是**派生数据**，而派生数据只该有一份实现（§4.1）。带上它就有了
    /// 两个来源：事件里那个，和宿主算出来的那个。两者哪天对不上，
    /// 症状是「有一小条地形没刷新」—— 一个极难查的视觉 bug。
    /// 宿主**问**那一份实现（`carved_rect`），而不是**收**一份拷贝。
    ///
    /// ## 为什么它和 `Impact` 是两件事
    ///
    /// `Impact` = 「这里炸了，放个爆炸音效」；`TerrainCarved` = 「这块地形
    /// 变了，重新上传纹理」。M1 里它们成对出现，但一发没挖到地形的空爆
    /// 只有前者，而一把钻头只有后者。
    TerrainCarved = 4,
    /// 一只虫子掉血了。`slot` 是虫子槽位，`pos` 是它的身体中心，
    /// `param` 是**实际扣掉的血量**（不是名义伤害 —— 残血虫子被 45 点
    /// 伤害打死时这里是它剩下的那几点）。
    ///
    /// 名义伤害对表现层没用：飘字要飘真实掉血，不然"打了 45 还剩 3 血"。
    WormDamaged = 5,
    /// 一只虫子死了。`param` 是死因（`worm::DEATH_*`）。
    ///
    /// **它总是紧跟在一个 [`EventKind::WormDamaged`] 后面** —— 三种死法
    /// （爆炸、落地、掉出世界）都走同一个扣血入口。顺序固定：先掉血，再死。
    /// 壳于是可以无条件地「收到掉血就飘字，收到死亡就播动画」，
    /// 不用判断这两件事谁先谁后。
    WormDied = 6,
    /// 新回合开始。`slot` 是当前虫子，`pos` 是它的身体中心（壳用它移镜头），
    /// `param` 是回合序号（从 1 开始）。
    ///
    /// 队伍不在事件里：它是 `slot % MAX_TEAMS`（`worm::team_of`）。
    /// 派生数据只该有一份实现（§4.1）—— 这里多带一个 `team` 字段，
    /// 哪天和槽位对不上的症状是"UI 上显示着红队的回合，实际在动蓝队的虫"。
    TurnBegan = 7,
    /// 回合结束。`slot` 是刚结束回合的虫子，`param` 是回合序号。
    TurnEnded = 8,
    /// 一局结束。`param` 是获胜队伍（`-1` = 平局，即最后一发同归于尽）。
    /// `slot` 是 [`Event::NO_SLOT`]。
    GameOver = 9,
    /// 绳索钩住了地形。`slot` 是甩绳的虫子，`pos` 是钩点，`param` 是绳长（像素）。
    ///
    /// 紧接着这只虫子沿绳被拉近，直到它撞上东西（`flying` 回到 0）。钩点不在
    /// `State` 里，所以壳要画那条绳的话，记下这一条的 `pos`，画到它的 `flying`
    /// 归零为止。钩子落空时不发这一条。
    RopeAttached = 10,
}

impl EventKind {
    /// `kind` 字节 → 枚举。非法值给 `None`。
    ///
    /// 存在的理由：`Event::kind` 是 `u8`（见下），而**那个字节来自内存，
    /// 不一定来自我们**（录像文件、宿主回传）。一个显式的解码函数
    /// 把"非法判别式"变成一个 `None` 分支，而不是一次 `transmute` 的 UB。
    pub const fn from_u8(k: u8) -> Option<EventKind> {
        match k {
            1 => Some(EventKind::Impact),
            2 => Some(EventKind::OutOfBounds),
            3 => Some(EventKind::SubstepLimit),
            4 => Some(EventKind::TerrainCarved),
            5 => Some(EventKind::WormDamaged),
            6 => Some(EventKind::WormDied),
            7 => Some(EventKind::TurnBegan),
            8 => Some(EventKind::TurnEnded),
            9 => Some(EventKind::GameOver),
            10 => Some(EventKind::RopeAttached),
            _ => None,
        }
    }

    /// 这个事件是否终结了一个抛射物槽位。
    ///
    /// 一份定义，因为「终结事件数 == 发射数」是个真正的不变量，而 M1 起
    /// **事件数不再等于终结数**（一次 `Impact` 后面还跟一个 `TerrainCarved`）。
    /// 这个判断写在测试里的话，下一个新事件类型加进来的那天它会悄悄地错 ——
    /// 而它错的方向是「更容易通过」。
    pub const fn terminates_projectile(self) -> bool {
        match self {
            EventKind::Impact | EventKind::OutOfBounds | EventKind::SubstepLimit => true,
            // 没有通配臂：加一个事件类型时编译器会要求在这里做决定。
            // M2 加了五个，它们一个都不终结抛射物 —— 那正是上面那条
            // 不变量在 M2 之后还成立的原因。
            EventKind::TerrainCarved
            | EventKind::WormDamaged
            | EventKind::WormDied
            | EventKind::TurnBegan
            | EventKind::TurnEnded
            | EventKind::GameOver
            | EventKind::RopeAttached => false,
        }
    }

    /// 这个 kind 的名字，ASCII，和变体名逐字一致。
    ///
    /// ## 为什么它住在 sim 里，而不是在每个宿主里各写一份
    ///
    /// 因为每个宿主本来**就是**各写一份 —— 宿主侧的 kind 表是手抄的
    /// （Go 那边是 `const` + `switch`，C# 那边会是 `enum`），而手抄表
    /// 抄错的症状极其隐蔽：数字全合法、每条检查都过，只有诊断那一行的
    /// **标签是错的**。于是「打中六个人」会被打印成「换了六次手」。
    ///
    /// 有了这个函数，宿主可以把自己那份表逐个问一遍（`sim_event_kind_name`
    /// → `wazero-ffi::checkKinds`），于是重排或改名是一条红线，不是一行
    /// 读起来很正常的日志。这是 §4.1 的同一条规矩用在**诊断**上：
    /// 诊断本身错了的时候，它比没有诊断更坏。
    ///
    /// 不进 `loc` 那张字符串表：它是协议里的标识符，不是散文。翻译它会让
    /// 宿主的比对依赖 locale（见 `loc` 模块头那段「什么不进这张表」）。
    pub const fn name(self) -> &'static str {
        match self {
            EventKind::Impact => "Impact",
            EventKind::OutOfBounds => "OutOfBounds",
            EventKind::SubstepLimit => "SubstepLimit",
            EventKind::TerrainCarved => "TerrainCarved",
            EventKind::WormDamaged => "WormDamaged",
            EventKind::WormDied => "WormDied",
            EventKind::TurnBegan => "TurnBegan",
            EventKind::TurnEnded => "TurnEnded",
            EventKind::GameOver => "GameOver",
            EventKind::RopeAttached => "RopeAttached",
        }
    }
}

/// 定长事件。`Pod` 扁平，于是事件缓冲可以整块 `memcpy` 给宿主。
///
/// 用 `kind: u8` 而不是 `EventKind`：enum 的 `Pod` 不安全
/// （非法判别式是 UB），而这块内存会被宿主读。
#[repr(C)]
#[derive(Copy, Clone, Default, Debug, Pod, Zeroable)]
pub struct Event {
    pub kind: u8,
    pub _pad: [u8; 1],
    /// 相关**实体**的槽位，无关时为 [`Event::NO_SLOT`]。
    ///
    /// 语义随 `kind` 变：抛射物事件里是抛射物槽位，虫子/回合事件里是
    /// 虫子槽位。一个字段两种实体不是省字节 —— 是因为壳对它的用法
    /// 只有一个（"把这条事件挂到那个东西上"），而两个字段里总有一个
    /// 在任何一条事件上都是垃圾值。
    pub slot: u16,
    pub pos: Vec2,
    /// 语义随 `kind` 变：`Impact` / `TerrainCarved` 时是半径（像素），
    /// `WormDamaged` 时是掉血量，`TurnBegan` / `TurnEnded` 时是回合序号，
    /// `WormDied` 时是死因，`GameOver` 时是获胜队伍，`RopeAttached` 时是绳长（像素）。
    pub param: i32,
}

const _: () = assert!(core::mem::size_of::<Event>() == 16);

impl Event {
    /// `slot` 和任何实体都无关。
    pub const NO_SLOT: u16 = u16::MAX;

    #[inline]
    pub fn new(kind: EventKind, slot: usize, pos: Vec2, param: i32) -> Event {
        Event {
            kind: kind as u8,
            _pad: [0],
            slot: slot as u16,
            pos,
            param,
        }
    }

    /// 这个事件要宿主上传的那块地形。不是 [`EventKind::TerrainCarved`]
    /// 就是空矩形。
    ///
    /// ## 为什么它住在这里，而不住在宿主里
    ///
    /// 从 `(pos, param)` 到一个矩形要经过三步：定点坐标向 -∞ 取整、
    /// 圆 → 外接矩形、裁到场内。三步都是派生数据，而派生数据只该有
    /// 一份实现（§4.1）。宿主自己走这三步 = Go 一份、C# 一份、
    /// 将来的主机端一份，而**它们错了都不会报错** —— 症状是某块地形
    /// 少刷了一行像素。
    ///
    /// 有了它，宿主侧的地形更新就是三行：收事件 → 这个函数 →
    /// `sim_terrain_blit`。中间没有一步需要宿主懂密度场。
    pub fn carved_rect(&self) -> Rect {
        if self.kind != EventKind::TerrainCarved as u8 {
            return Rect::EMPTY;
        }
        let (cx, cy) = self.pos.to_px();
        Rect::from_circle(cx, cy, self.param)
    }
}

#[repr(C)]
#[derive(Copy, Clone, Debug, Pod, Zeroable)]
pub struct EventSink {
    pub len: u32,
    /// 因缓冲满而丢弃的事件数。**不是 0 就该在调试界面上报警。**
    pub dropped: u32,
    pub events: [Event; MAX_EVENTS],
}

const _: () = assert!(core::mem::size_of::<EventSink>() == 8 + 16 * MAX_EVENTS);

impl Default for EventSink {
    fn default() -> Self {
        EventSink {
            len: 0,
            dropped: 0,
            events: [Event::default(); MAX_EVENTS],
        }
    }
}

impl EventSink {
    pub fn clear(&mut self) {
        self.len = 0;
        self.dropped = 0;
    }

    pub fn push(&mut self, e: Event) {
        let i = self.len as usize;
        if i < MAX_EVENTS {
            self.events[i] = e;
            self.len += 1;
        } else {
            self.dropped += 1;
        }
    }

    pub fn as_slice(&self) -> &[Event] {
        &self.events[..self.len as usize]
    }
}
