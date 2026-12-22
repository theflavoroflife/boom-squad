//! 从磁盘读取原生录像，复用热座和联机的画面。

use std::process::ExitCode;
use std::time::Instant;

use loc::{fmt1, fmt2, Lang, Msg};
use minifb::{Key, KeyRepeat, Window, WindowOptions};
use sim::content::Content;
use sim::replay::{self, ReplayError, ReplayHeader, FRAME_BYTES, HEADER_BYTES};
use sim::worm::team_of;
use sim::{render_view, EventSink, InputFrame, Rect, RenderView, Scratch, State};

use crate::controls::Requested;
use crate::draw::{absorb_events, draw_frame, Canvas, Hud, Rope, Worn, H, W};
use crate::TICK;

const JUMP_TICKS: i32 = 5 * 60;
const SEEK_BATCH_TICKS: u32 = 600;

struct Recording {
    header: ReplayHeader,
    frames: Vec<InputFrame>,
    content: Option<Content>,
    /// 版本 3 末尾那一块：每个席位开局那刻戴着的装饰物 id（版本 1 / 2 是空的）。
    worn: Vec<Vec<String>>,
}

impl Recording {
    fn decode(bytes: &[u8], lang: Lang) -> Result<Self, String> {
        let (header, mut body) = bytes
            .split_at_checked(HEADER_BYTES)
            .ok_or_else(|| fmt1(Msg::DevReplayHeader.get(lang), &HEADER_BYTES.to_string()))?;
        let header: ReplayHeader = bytemuck::pod_read_unaligned(header);
        // 开发窗口直接 `use sim::*`，一个二进制只有一个版本的 sim —— 录像要的不是这一版就放不了，
        // 也没有归档可挑（wasm / DLL 那两边的版本归档见 `worms/simarchive.go`、`Replay.SelectArchive`）。
        // 早说、说全：哪两版、怎么换到那一版。
        if header.abi_version != sim::SIM_VERSION {
            return Err(fmt2(
                Msg::DevReplayAbi.get(lang),
                &header.abi_version.to_string(),
                &sim::SIM_VERSION.to_string(),
            ));
        }
        // 版本 3 的最末尾是"戴着什么"那一块：按头部说的长度切下来，再让块自己证明自己解得开。
        let mut worn = Vec::new();
        if header.format_ver == replay::FORMAT_WITH_WORN {
            let n = header.worn_len();
            let from = body
                .len()
                .checked_sub(n)
                .ok_or_else(|| fmt1(Msg::DevReplayContent.get(lang), &n.to_string()))?;
            let (rest, block) = body.split_at(from);
            body = rest;
            let block = replay::WornBlock::parse(block).map_err(replay_error)?;
            worn = (0..block.seats())
                .map(|seat| block.ids(seat).map(str::to_string).collect())
                .collect();
        }
        let content = if header.format_ver != replay::FORMAT_VER {
            let size = std::mem::size_of::<Content>();
            let from = body
                .len()
                .checked_sub(size)
                .ok_or_else(|| fmt1(Msg::DevReplayContent.get(lang), &size.to_string()))?;
            let (frames, content) = body.split_at(from);
            body = frames;
            Some(bytemuck::pod_read_unaligned(content))
        } else {
            None
        };
        let expected = u64::from(header.frame_count) * FRAME_BYTES as u64;
        if body.len() as u64 != expected {
            return Err(fmt2(
                Msg::DevReplayLength.get(lang),
                &body.len().to_string(),
                &expected.to_string(),
            ));
        }
        let frames = body
            .as_chunks::<FRAME_BYTES>()
            .0
            .iter()
            .map(|frame| bytemuck::pod_read_unaligned(frame))
            .collect();
        Ok(Self {
            header,
            frames,
            content,
            worn,
        })
    }

    fn open(&self, state: &mut State) -> Result<(), String> {
        replay::open_checked(&self.header, &self.frames, self.content.as_ref(), state)
            .map_err(replay_error)
    }
}

struct Playback<'a> {
    recording: &'a Recording,
    state: Box<State>,
    scratch: Box<Scratch>,
    events: EventSink,
    target: Option<u32>,
    /// 绳索的钩点（`draw::Rope`）。只有正常播放时才从事件里记 —— 拖进度条
    /// 跳过去的那些 tick 不经过 `absorb_events`，落在里面的绳看不见。
    rope: Rope,
}

impl<'a> Playback<'a> {
    fn new(recording: &'a Recording) -> Result<Self, String> {
        let mut state = bytemuck::zeroed_box::<State>();
        recording.open(&mut state)?;
        Ok(Self {
            recording,
            state,
            scratch: bytemuck::zeroed_box::<Scratch>(),
            events: EventSink::default(),
            target: None,
            rope: Rope::default(),
        })
    }

    fn seek(&mut self, tick: u32) -> Result<(), String> {
        let tick = tick.min(self.recording.header.tick_count);
        if tick < self.state.tick {
            self.recording.open(&mut self.state)?;
            self.rope = Rope::default();
        }
        self.target = Some(tick);
        Ok(())
    }

    fn jump(&mut self, delta: i32) -> Result<(), String> {
        self.seek(
            self.target
                .unwrap_or(self.state.tick)
                .saturating_add_signed(delta),
        )
    }

    fn drive_to(&mut self, until: u32) {
        replay::drive(
            &mut self.state,
            &mut self.scratch,
            &mut self.events,
            &self.recording.frames,
            until,
        );
    }

    fn update(&mut self, ticks: u32) -> Result<(Rect, Option<u64>), String> {
        let before = self.state.tick;
        let end = self.recording.header.tick_count;
        let dirty = if let Some(target) = self.target {
            // Bound work per frame so the window stays responsive during a long seek.
            self.drive_to(target.min(before.saturating_add(SEEK_BATCH_TICKS)));
            if self.state.tick == target {
                self.target = None;
            }
            Rect::WHOLE
        } else {
            let mut dirty = Rect::EMPTY;
            let until = before.saturating_add(ticks).min(end);
            while self.state.tick < until {
                self.drive_to(self.state.tick + 1);
                dirty = dirty.union(absorb_events(self.state.tick, self.events.as_slice()));
                self.rope.absorb(self.events.as_slice());
            }
            dirty
        };
        let verified = if before < end && self.state.tick == end {
            Some(replay::verify_result(&self.recording.header, &self.state).map_err(replay_error)?)
        } else {
            None
        };
        Ok((dirty, verified))
    }
}

/// 录像里每个席位戴着什么，一席一行；版本 1 / 2 的录像一块都没有，就一行都不打。
fn worn_lines(lang: Lang, worn: &[Vec<String>]) -> String {
    let mut out = String::new();
    for (seat, ids) in worn.iter().enumerate() {
        let look = if ids.is_empty() {
            "-".to_string()
        } else {
            crate::shop::joined(lang, ids)
        };
        out.push_str(&fmt2(
            Msg::DevReplayWorn.get(lang),
            &seat.to_string(),
            &look,
        ));
        out.push('\n');
    }
    out
}

fn replay_error(error: ReplayError) -> String {
    format!(
        "{} ({:#x} / {:#x})",
        error.kind.name(),
        error.expected,
        error.found
    )
}

pub fn run(lang: Lang, path: &str) -> ExitCode {
    match show(lang, path) {
        Ok(()) => ExitCode::SUCCESS,
        Err(err) => {
            eprintln!("sim-dev: {path}: {err}");
            ExitCode::FAILURE
        }
    }
}

fn show(lang: Lang, path: &str) -> Result<(), String> {
    let recording = Recording::decode(&std::fs::read(path).map_err(|err| err.to_string())?, lang)?;
    let mut playback = Playback::new(&recording)?;
    let mut view = Box::<RenderView>::default();
    let mut canvas = Canvas::new();
    canvas.paint_terrain(
        &playback.state.terrain,
        playback.state.water_level(),
        Rect::WHOLE,
    );

    let title = Msg::DevReplayTitle.get(lang);
    let mut window = Window::new(title, W, H, WindowOptions::default())
        .map_err(|err| format!("{}: {err}", Msg::DevErrOpenWindow.get(lang)))?;
    println!("{}", Msg::DevReplayKeys.get(lang));
    print!("{}", worn_lines(lang, &recording.worn));
    let end = recording.header.tick_count;
    let mut paused = false;
    let mut speed = 1;
    let mut next = Instant::now();
    while window.is_open() && !window.is_key_down(Key::Escape) {
        if window.is_key_pressed(Key::P, KeyRepeat::No) {
            paused = !paused;
        }
        for (key, multiplier) in [(Key::Key1, 1), (Key::Key2, 2), (Key::Key4, 4)] {
            if window.is_key_pressed(key, KeyRepeat::No) {
                speed = multiplier;
            }
        }
        if window.is_key_pressed(Key::R, KeyRepeat::No) {
            playback.seek(0)?;
            paused = false;
        } else if window.is_key_pressed(Key::Left, KeyRepeat::Yes) {
            playback.jump(-JUMP_TICKS)?;
        } else if window.is_key_pressed(Key::Right, KeyRepeat::Yes) {
            playback.jump(JUMP_TICKS)?;
        }
        let ticks = if paused {
            u32::from(window.is_key_pressed(Key::Period, KeyRepeat::Yes))
        } else {
            speed
        };
        let (dirty, verified) = playback.update(ticks)?;
        if let Some(hash) = verified {
            println!(
                "{}",
                fmt1(Msg::DevReplayVerified.get(lang), &format!("{hash:#018x}"))
            );
        }
        let state = &playback.state;
        canvas.paint_terrain(&state.terrain, state.water_level(), dirty);
        render_view(state, &mut view);
        draw_frame(
            &mut canvas,
            state,
            &view,
            &recording.header.spec,
            team_of(view.turn.worm as usize),
            Hud {
                // 录像里没有"本地玩家"：准星就按 sim 里的瞄准画，没有闪光。
                aim: Requested {
                    angle: view.turn.aim,
                    power: view.turn.power,
                },
                flash: 0,
                rope: playback.rope,
            },
            // 录像里带着每个席位开局戴的（容器版本 3；老录像是空表）。
            Worn(&recording.worn),
        );
        window
            .update_with_buffer(&canvas.buf, W, H)
            .map_err(|err| format!("{}: {err}", Msg::DevErrPresent.get(lang)))?;
        let status = if playback.target.is_some() {
            Msg::DevReplaySeeking.get(lang)
        } else if state.tick == end {
            Msg::DevReplayDone.get(lang)
        } else if paused {
            Msg::DevPaused.get(lang)
        } else {
            ""
        };
        window.set_title(&format!("{title} — {}/{end}  {speed}×{status}", state.tick));
        next += TICK;
        let now = Instant::now();
        if next > now {
            std::thread::sleep(next - now);
        } else {
            next = now;
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use sim::{golden, hash};

    /// 录像头部写的 `abi_version` 不是这个二进制编译时的 `SIM_VERSION`：开发窗口没有版本归档
    /// （它直接 `use sim::*`，一个二进制只有一个版本），所以要说清楚是哪两版、怎么办 —— 而不是
    /// 一个光秃秃的 `AbiVersion (0x3 / 0x2)`。
    #[test]
    fn an_old_recording_names_both_versions_and_the_way_out() {
        let mut bytes = bytemuck::bytes_of(&golden::header()).to_vec();
        bytes[8..12].copy_from_slice(&2u32.to_le_bytes()); // abi_version 的偏移（`ReplayHeader`：magic 4 + format 2 + pad 2）
        bytes.extend(bytemuck::cast_slice(&golden::M0_SCRIPT));
        let Err(err) = Recording::decode(&bytes, Lang::En) else {
            panic!(
                "a sim-2 recording must be refused by a sim-{} build",
                sim::SIM_VERSION
            );
        };
        assert!(err.contains("sim 2") && err.contains("sim 3"), "{err}");
        assert!(err.contains("git checkout"), "{err}");
        assert!(!err.contains("AbiVersion ("), "{err}");
        let Err(zh) = Recording::decode(&bytes, Lang::Zh) else {
            panic!("a sim-2 recording must be refused");
        };
        assert!(zh.contains("sim 2") && zh.contains("sim 3"), "{zh}");
    }

    /// 版本 3：内容块之后还有一块"每个席位戴着什么"，从头部说的长度切下来、再验一遍。
    #[test]
    fn the_window_reader_reads_what_each_seat_wore() {
        let worn: [&[&str]; 2] = [&["hat_party", "grave_cross"], &[]];
        let mut block = [0u8; 64];
        let n = replay::encode_worn_block(&worn, &mut block);
        let mut header = golden::header();
        header.format_ver = replay::FORMAT_WITH_WORN;
        header._reserved[0] = n as u8;
        let mut bytes = bytemuck::bytes_of(&header).to_vec();
        bytes.extend(bytemuck::cast_slice(&golden::M0_SCRIPT));
        bytes.extend(bytemuck::bytes_of(&Content::default_content()));
        bytes.extend(&block[..n]);
        let file = Recording::decode(&bytes, Lang::En).unwrap();
        assert_eq!(file.worn, vec![vec!["hat_party", "grave_cross"], vec![]]);
        let mut state = bytemuck::zeroed_box::<State>();
        file.open(&mut state).unwrap();

        // 头部说的长度切下来一块解不开的（这里少了一个字节，剩下的是内容块的尾巴）→ 拒
        assert!(Recording::decode(&bytes[..bytes.len() - 1], Lang::En).is_err());
        // 块本身坏了（席位数 9）→ 拒
        let mut bad = bytes.clone();
        let at = bad.len() - n;
        bad[at] = 9;
        assert!(Recording::decode(&bad, Lang::En).is_err());
        // 名册那两行文案
        assert_eq!(
            worn_lines(Lang::En, &file.worn),
            "-- replay seat 0 wears hat_party, grave_cross\n-- replay seat 1 wears -\n"
        );
        assert_eq!(
            worn_lines(Lang::Zh, &file.worn),
            "-- 录像 席位 0：戴着 hat_party、grave_cross\n-- 录像 席位 1：戴着 -\n"
        );
        assert_eq!(worn_lines(Lang::En, &[]), "");
    }

    #[test]
    fn the_window_reader_plays_both_archive_formats() {
        let mut state = bytemuck::zeroed_box::<State>();
        let mut scratch = bytemuck::zeroed_box::<Scratch>();
        let mut events = EventSink::default();
        let mut custom = Content::default_content();
        custom.rules.fall_safe = 48;
        for content in [None, Some(custom)] {
            let mut header = golden::header();
            if let Some(content) = &content {
                header.format_ver = replay::FORMAT_WITH_CONTENT;
                replay::open_with_content(&mut state, &header.spec, header.map_seed, content)
                    .unwrap();
                header.content_hash = hash::hash_segments(&state)[replay::SEG_CONTENT];
                replay::drive(
                    &mut state,
                    &mut scratch,
                    &mut events,
                    &golden::M0_SCRIPT,
                    header.tick_count,
                );
                header.expected_hash = hash::hash_state(&state);
                assert_ne!(header.expected_hash, golden::M0_HASH);
            }
            // Unaligned input is legal for the file reader.
            let mut bytes = vec![0];
            bytes.extend(bytemuck::bytes_of(&header));
            bytes.extend(bytemuck::cast_slice(&golden::M0_SCRIPT));
            if let Some(content) = &content {
                bytes.extend(bytemuck::bytes_of(content));
            }
            let file = Recording::decode(&bytes[1..], Lang::En).unwrap();
            assert!(Recording::decode(&bytes[1..bytes.len() - 1], Lang::En).is_err());
            file.open(&mut state).unwrap();
            for until in 1..=header.tick_count {
                replay::drive(&mut state, &mut scratch, &mut events, &file.frames, until);
            }
            assert_eq!(
                replay::verify_result(&file.header, &state),
                Ok(header.expected_hash)
            );
            let mut player = Playback::new(&file).unwrap();
            player.seek(107).unwrap();
            player.update(0).unwrap();
            // The tick batch crosses the first impact and must keep its dirty rectangle.
            let (dirty, verified) = player.update(4).unwrap();
            assert_eq!(player.state.tick, 111);
            assert!(!dirty.is_empty());
            assert_eq!(verified, None);
            player.jump(-JUMP_TICKS).unwrap();
            let (dirty, _) = player.update(0).unwrap();
            assert_eq!(dirty, Rect::WHOLE);
            assert_eq!(player.state.tick, 0);
            player.seek(u32::MAX).unwrap();
            assert_eq!(player.update(0).unwrap().1, None);
            assert_eq!(player.state.tick, SEEK_BATCH_TICKS);
            assert_eq!(player.target, Some(header.tick_count));
            assert_eq!(player.update(0).unwrap().1, Some(header.expected_hash));
            assert_eq!(player.state.tick, header.tick_count);
            assert_eq!(player.update(4).unwrap(), (Rect::EMPTY, None));
        }
    }
}
