//! The session's wire on the socket: frames of `type:u8 length:u32 payload`, read as they
//! come in pieces, and the JSON of the hello and the end.

use super::{End, FRAME_MAX};

pub(super) const DATA: u8 = b'D';
pub(super) const RESIZE: u8 = b'R';
pub(super) const HELLO: u8 = b'H';
pub(super) const EXIT: u8 = b'X';

/// One frame, ready to send.
pub(super) fn frame(kind: u8, payload: &[u8]) -> Vec<u8> {
    let mut f = Vec::with_capacity(5 + payload.len());
    f.push(kind);
    f.extend_from_slice(&(payload.len() as u32).to_be_bytes());
    f.extend_from_slice(payload);
    f
}

/// The payload of the hello frame: the recording of this session and the end of its grant.
/// internal/hostchan (TerminalHello) reads it; tests.rs and terminal_test.go hold the same
/// sample so that the two stay one format.
pub(super) fn hello_payload(recording: &str, expires_at: u64) -> String {
    serde_json::json!({"recording": recording, "expires_at": expires_at}).to_string()
}

/// The payload of the exit frame: why the session ended and the shell's exit code, if it had
/// one (internal/hostchan TerminalEnd).
pub(super) fn exit_payload(end: End, code: Option<i32>) -> String {
    serde_json::json!({"reason": end.as_str(), "code": code}).to_string()
}

/// The frames the panel sends, put together from what arrives in pieces.
#[derive(Default)]
pub(super) struct FrameReader {
    buf: Vec<u8>,
}

impl FrameReader {
    /// Adds bytes and returns the frames they complete. Err: a frame that is no frame of the
    /// panel's (a type it never sends, a payload beyond FRAME_MAX): the session ends.
    pub(super) fn feed(&mut self, data: &[u8]) -> std::result::Result<Vec<(u8, Vec<u8>)>, &'static str> {
        self.buf.extend_from_slice(data);
        let mut out = Vec::new();
        let mut at = 0;
        loop {
            let rest = &self.buf[at..];
            if rest.len() < 5 {
                break;
            }
            let kind = rest[0];
            if kind != DATA && kind != RESIZE {
                return Err("a frame the panel does not send");
            }
            let len = u32::from_be_bytes([rest[1], rest[2], rest[3], rest[4]]) as usize;
            if len > FRAME_MAX {
                return Err("a frame too large");
            }
            if rest.len() < 5 + len {
                break;
            }
            out.push((kind, rest[5..5 + len].to_vec()));
            at += 5 + len;
        }
        self.buf.drain(..at);
        Ok(out)
    }
}

// ---- the recording ----------------------------------------------------------------
