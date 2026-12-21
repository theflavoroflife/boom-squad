//! 拿一局的录像回来看（`--fetch-replay BATTLE`）：登录、向 `apid` 要这一局的 `.wrpl`
//! （[`roomnet::fetch_replay`]，字节原样）、落到文件、再像 `--replay` 那样打开。
//!
//! 文件默认叫 `<battle>.wrpl`（对局号在解析参数时就查过字符集，所以它拼不成别的
//! 路径），`-o FILE` 另指。写入失败、拿不到（不是自己的局 404、apid 连不上）都是
//! 退出码 2，原因原样打出来；拿到了就交给 [`crate::replay_view`]，退出码照它。

use std::path::PathBuf;
use std::process::ExitCode;

use loc::{fmt2, Lang, Msg};

pub fn run(
    lang: Lang,
    gate: &str,
    api: &str,
    name: &str,
    battle: &str,
    out: Option<&str>,
) -> ExitCode {
    let (player, session) = match roomnet::signin(gate, name) {
        Ok(p) => p,
        Err(e) => {
            eprintln!("sim-dev: {e}");
            return ExitCode::from(2);
        }
    };
    println!(
        "{}",
        fmt2(Msg::DevSignedIn.get(lang), name, &player.to_string())
    );
    let bytes = match roomnet::fetch_replay(api, &session, battle) {
        Ok(b) => b,
        Err(e) => {
            eprintln!("sim-dev: {e}");
            return ExitCode::from(2);
        }
    };
    let path = dest(battle, out);
    if let Err(e) = std::fs::write(&path, &bytes) {
        eprintln!("sim-dev: {}: {e}", path.display());
        return ExitCode::from(2);
    }
    println!(
        "{}",
        fmt2(
            Msg::DevReplaySaved.get(lang),
            &path.display().to_string(),
            &bytes.len().to_string()
        )
    );
    crate::replay_view::run(lang, &path.display().to_string())
}

/// 落到哪：没给 `-o` 就是 `<battle>.wrpl`，给了就照给的。
fn dest(battle: &str, out: Option<&str>) -> PathBuf {
    out.map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from(format!("{battle}.wrpl")))
}

#[cfg(test)]
mod tests {
    use super::*;

    /// 落盘的名字：没给 `-o` 就是 `<battle>.wrpl`，给了就照给的。
    #[test]
    fn the_file_is_the_battle_name_unless_told_otherwise() {
        assert_eq!(dest("b-7", None), PathBuf::from("b-7.wrpl"));
        assert_eq!(
            dest("b-7", Some("target/x.wrpl")),
            PathBuf::from("target/x.wrpl")
        );
    }
}
