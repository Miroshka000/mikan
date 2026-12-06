//! The terminal's clipboard through OSC 52. The menu runs over ssh, where nothing on the
//! server reaches the clipboard of the admin's computer, but the terminal there takes the
//! sequence. tmux and screen keep a sequence they do not know to themselves unless it
//! comes wrapped in their passthrough.

use std::io::{self, Write};

use base64::Engine;
use base64::engine::general_purpose::STANDARD;

/// What stands between the menu and the terminal.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Mux {
    Direct,
    Tmux,
    Screen,
}

impl Mux {
    /// By the variables tmux and screen set in their windows; with both set, tmux.
    pub fn from_env() -> Self {
        let set = |name: &str| std::env::var_os(name).is_some_and(|v| !v.is_empty());
        Self::of(set("TMUX"), set("STY"))
    }

    fn of(tmux: bool, screen: bool) -> Self {
        match (tmux, screen) {
            (true, _) => Mux::Tmux,
            (false, true) => Mux::Screen,
            (false, false) => Mux::Direct,
        }
    }
}

/// The longest piece of a sequence sent through screen: before 4.2 it keeps at most 256
/// bytes of a string and drops the rest, so a longer sequence goes as several strings,
/// which reach the terminal one after another.
const SCREEN_PIECE: usize = 252;

/// The bytes that put text on the terminal's clipboard through mux.
pub fn osc52(text: &str, mux: Mux) -> String {
    // BEL ends it rather than ST: an ESC \ inside would end screen's passthrough as well.
    let seq = format!("\x1b]52;c;{}\x07", STANDARD.encode(text));
    match mux {
        Mux::Direct => seq,
        // tmux passes a wrapped sequence on only with allow-passthrough (off by default since
        // 3.3) and takes the plain one itself only with set-clipboard on: both go, so either
        // setting is enough.
        Mux::Tmux => format!("\x1bPtmux;{}\x1b\\{seq}", seq.replace('\x1b', "\x1b\x1b")),
        Mux::Screen => {
            let chars: Vec<char> = seq.chars().collect();
            chars.chunks(SCREEN_PIECE).map(|piece| format!("\x1bP{}\x1b\\", piece.iter().collect::<String>())).collect()
        }
    }
}

/// Writes the sequence and flushes it, so the terminal takes it between two frames.
pub fn copy(out: &mut dyn Write, text: &str, mux: Mux) -> io::Result<()> {
    out.write_all(osc52(text, mux).as_bytes())?;
    out.flush()
}

#[cfg(test)]
mod tests {
    use super::*;

    const LINK: &str = "https://vpn.example.com:21707/Kq7vN2xTg4mRz8pLw3YbC5dE/";

    fn plain(text: &str) -> String {
        format!("\x1b]52;c;{}\x07", STANDARD.encode(text))
    }

    // The terminal gets the text in base64 for its clipboard ("c"); BEL ends the sequence.
    #[test]
    fn a_terminal_gets_the_text_in_base64() {
        assert_eq!(osc52("hi", Mux::Direct), "\x1b]52;c;aGk=\x07");
        let mut out = Vec::new();
        copy(&mut out, LINK, Mux::Direct).unwrap();
        assert_eq!(out, plain(LINK).as_bytes());
    }

    // tmux passes on what comes in its DCS with every ESC doubled (allow-passthrough), and
    // takes the plain sequence itself (set-clipboard on): both go, either setting is enough.
    #[test]
    fn tmux_gets_it_wrapped_and_plain() {
        assert_eq!(osc52("hi", Mux::Tmux), "\x1bPtmux;\x1b\x1b]52;c;aGk=\x07\x1b\\\x1b]52;c;aGk=\x07");
    }

    // screen passes a DCS on whole but keeps only so much of one: a long sequence goes in
    // pieces, and joined they are the plain one.
    #[test]
    fn screen_gets_it_in_pieces() {
        assert_eq!(osc52("hi", Mux::Screen), "\x1bP\x1b]52;c;aGk=\x07\x1b\\");
        let long = format!("{LINK}{}", "x".repeat(300));
        let wrapped = osc52(&long, Mux::Screen);
        let pieces: Vec<&str> = wrapped.split("\x1b\\").filter(|p| !p.is_empty()).collect();
        assert!(pieces.len() > 1, "one piece of {} bytes", wrapped.len());
        let mut joined = String::new();
        for p in pieces {
            let body = p.strip_prefix("\x1bP").expect("each piece is a DCS of its own");
            assert!(body.len() <= SCREEN_PIECE, "{} bytes", body.len());
            joined.push_str(body);
        }
        assert_eq!(joined, plain(&long));
    }

    #[test]
    fn the_multiplexer_is_known_by_its_variable() {
        assert_eq!(Mux::of(false, false), Mux::Direct);
        assert_eq!(Mux::of(true, false), Mux::Tmux);
        assert_eq!(Mux::of(false, true), Mux::Screen);
        assert_eq!(Mux::of(true, true), Mux::Tmux);
    }
}
