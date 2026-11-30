//! # sim-check —— 12 格矩阵里的一格
//!
//! 一个目标 × 三种 `scratch` 预填，跑同一份 golden 场景，打印哈希。
//!
//! ```text
//! sim-check 2 0x9e73a5e6d7f84921  lang=en
//! target   wasm32/wasi  endian=little
//! cell     zero  0x9e73a5e6d7f84921  OK
//! cell     ones  0x9e73a5e6d7f84921  OK
//! cell     prng  0x9e73a5e6d7f84921  OK
//! golden   m0    0x9e73a5e6d7f84921  OK
//! segment  …
//! RESULT   PASS
//! ```
//!
//! ## 它为什么是个独立的二进制，而不是一个 `#[test]`
//!
//! `cargo test` 需要测试宿主（线程、`catch_unwind`、命令行解析）。
//! **wasm 目标上没有。** 而矩阵的意义恰恰在于 wasm 那一列和原生那几列
//! 跑的是同一份代码 —— 所以入口必须是一个最朴素的 `fn main`。
//!
//! 同理：零依赖（连参数解析都手写）。每多一个依赖就多一个
//! "在某个目标上编不过"的机会。
//!
//! ## 它和验收项 ③ 的关系
//!
//! ③ 是「wazero 加载 `sim.wasm`，步进 10,000 tick，hash 与原生一致」。
//! 那件事有两半：
//!
//! | 半 | 问的问题 | 谁来答 |
//! |---|---|---|
//! | **wasm 里的 sim 算出同一个哈希** | 能不能推翻架构 | 本程序 + `hosts/wazero-check` |
//! | wazero 通过 FFI 指针驱动它 | 管线对不对 | `sim-ffi` + `hosts/wazero-ffi` |
//!
//! 第一半才是可能推翻选型的那一半，所以先做了它。两半都在 CI 里。
//! 本程序只负责第一半 —— 它跑在 wasm 里的时候是个 command module
//! （有 main、有 stdout），而真实宿主拿到的是指针，那条路是另一个程序。

//!
//! ## 输出里哪些词会变、哪些不会
//!
//! 左边那一列（`cell` / `golden` / `segment` / `RESULT`）和判定词
//! （`OK` / `PASS` / `FAIL` / …）**不随语言变**，CI 要 grep 它们。
//! 只有散文走 `loc`（`--lang en|zh`，默认英文）。

use loc::{fmt1, fmt2, Lang, Msg};
use sim::golden::{self, Prefill, PREFILLS};
use sim::{EventSink, Scratch, State};

fn main() {
    let mut ticks = golden::M0_TICKS;
    let mut verbose = false;

    // 手写参数解析。几个 flag 不值得一个依赖。
    let mut args: Vec<String> = std::env::args().skip(1).collect();
    let lang = match loc::take_lang_flag(&mut args) {
        Ok(Some(l)) => l,
        // 没给 --lang 就看环境变量，再不然就是英文。
        // 顺序：显式 flag > 环境变量 > 英文默认。
        Ok(None) => std::env::var("SIM_LANG")
            .ok()
            .and_then(|v| Lang::parse(&v))
            .unwrap_or_default(),
        Err(tag) => {
            // 语言本身都没解析出来，诊断只能用默认语言说。
            die(&fmt1(Msg::LangUnknown.get(Lang::En), &tag), Lang::En)
        }
    };

    let mut it = args.into_iter();
    while let Some(a) = it.next() {
        match a.as_str() {
            "--ticks" => {
                ticks = it
                    .next()
                    .and_then(|v| v.parse().ok())
                    .unwrap_or_else(|| die(&fmt1(Msg::ArgNeedsNumber.get(lang), "--ticks"), lang));
            }
            "-v" | "--verbose" => verbose = true,
            "-h" | "--help" => {
                println!("{}", Msg::CheckUsage.get(lang));
                return;
            }
            other => die(&fmt1(Msg::ArgUnknown.get(lang), other), lang),
        }
    }

    let (version, expect) = golden::signature();
    println!("sim-check {version} {expect:#018x}  lang={}", lang.tag());
    println!(
        "target   {}/{}  endian={}",
        std::env::consts::ARCH,
        // WASI 上这个常量是空串。打 `wasi` 而不是留空，是为了这一行
        // 在日志里永远有三段 —— 解析它的人不用处理空字段。
        if std::env::consts::OS.is_empty() {
            "wasi"
        } else {
            std::env::consts::OS
        },
        if cfg!(target_endian = "little") {
            "little"
        } else {
            // 小端已经在 `sim` 里编译期断言过了，所以这一支到不了。
            // 打出来只是为了日志自解释。
            "BIG"
        }
    );
    if verbose {
        println!(
            "sizes    state={} terrain={} scratch={} input={} event_buf={}",
            std::mem::size_of::<State>(),
            std::mem::size_of::<sim::Terrain>(),
            std::mem::size_of::<Scratch>(),
            std::mem::size_of::<sim::InputFrame>(),
            std::mem::size_of::<EventSink>(),
        );
        println!(
            "scenario seed={:#x} map={:#x} ticks={ticks}",
            golden::M0_SEED,
            golden::M0_MAP_SEED
        );
    }

    // 三块缓冲都装在堆上：`State` 是 530 KB、`Scratch` 是 128 KB，
    // 而 wasm 的默认栈只有 1 MB。用 `zeroed_box` 而不是 `Box::new(…)`：
    // 后者先在栈上造一份再搬进堆里，而"先在栈上造一份"正是要避免的那件事。
    //
    // 这也是真实宿主的做法 —— 内存由宿主分配一次（§3.1b）。
    // 刻意**不**预先清零 `state`：`State::init` 必须自己写满每一个字段，
    // 而 `init_is_independent_of_prior_contents` 是守这条的那个测试。
    let mut state = bytemuck::zeroed_box::<State>();
    let mut scratch = bytemuck::zeroed_box::<Scratch>();
    let mut events = Box::<EventSink>::default();

    let mut hashes: Vec<(Prefill, u64)> = Vec::new();
    for p in PREFILLS {
        golden::fill_scratch(&mut scratch, p);
        golden::run(&mut state, &mut scratch, &mut events, ticks);
        hashes.push((p, sim::hash::hash_state(&state)));
    }

    // 判据一：三种预填必须给出同一个哈希。
    // 这一条**和 ticks 无关**，所以 `--ticks` 怎么调它都该成立。
    let base = hashes[0].1;
    let mut pass = true;
    for &(p, h) in &hashes {
        let ok = h == base;
        pass &= ok;
        println!(
            "cell     {:<5} {h:#018x}  {}",
            p.name(),
            if ok { "OK" } else { "DIFFERS" }
        );
    }
    if !pass {
        println!("         {}", Msg::HintUnwrittenScratch.get(lang));
    }

    // 判据二：只有在跑满标准 tick 数时，才能和 golden 哈希比。
    if ticks == golden::M0_TICKS {
        let ok = base == golden::M0_HASH;
        pass &= ok;
        println!(
            "golden   {:<5} {:#018x}  {}",
            "m0",
            golden::M0_HASH,
            if ok { "OK" } else { "MISMATCH" }
        );
        if !ok {
            println!(
                "         {}",
                fmt1(Msg::HintPhysicsChanged.get(lang), &format!("{base:#018x}"))
            );
        }
    } else {
        println!(
            "golden   {}",
            fmt2(
                Msg::GoldenSkipped.get(lang),
                &ticks.to_string(),
                &golden::M0_TICKS.to_string()
            )
        );
    }

    // 分段哈希：不同步时用来二分定位到具体字段（§3.5b）。
    // 永远打印，因为矩阵失败时这是第一个要看的东西。
    let segs = sim::hash::hash_segments(&state);
    for (name, h) in sim::hash::SEGMENT_NAMES.iter().zip(segs.iter()) {
        println!("segment  {name:<16} {h:#018x}");
    }

    println!("RESULT   {}", if pass { "PASS" } else { "FAIL" });
    if !pass {
        std::process::exit(1);
    }
}

fn die(msg: &str, lang: Lang) -> ! {
    eprintln!("sim-check: {msg}");
    eprintln!("{}", Msg::CheckUsage.get(lang));
    std::process::exit(2);
}
