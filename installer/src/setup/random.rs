//! Random secrets from the kernel, and a free port for the panel picked from a random place.

use std::time::SystemTime;

use anyhow::{Context, Result};

use crate::system;

/// The ports the panel's is picked from, 20000–60000.
const PANEL_PORTS: std::ops::RangeInclusive<u16> = 20000..=60000;

/// A free port for the panel: the first free one of PANEL_PORTS from a random place.
pub fn free_port() -> u16 {
    let mut b = [0u8; 2];
    // A place to start looking, not a secret: without getrandom a clock's nanoseconds do.
    let start = match urandom(&mut b) {
        Ok(()) => u32::from(u16::from_le_bytes(b)),
        Err(_) => SystemTime::now().duration_since(std::time::UNIX_EPOCH).map_or(0, |d| d.subsec_nanos()),
    };
    let (low, span) = (u32::from(*PANEL_PORTS.start()), u32::from(PANEL_PORTS.end() - PANEL_PORTS.start()) + 1);
    let ports = (0..span).filter_map(|i| u16::try_from(low + (start + i) % span).ok());
    system::free_tcp_port(ports).unwrap_or(*PANEL_PORTS.start())
}

/// Random bytes from the kernel (getrandom(2)): no file to open, so no /dev/urandom missing
/// in a chroot or a stripped container.
pub fn urandom(buf: &mut [u8]) -> std::io::Result<()> {
    let mut filled = 0;
    while filled < buf.len() {
        match rustix::rand::getrandom(&mut buf[filled..], rustix::rand::GetRandomFlags::empty()) {
            Ok(n) => filled += n,
            Err(rustix::io::Errno::INTR) => {}
            Err(e) => return Err(e.into()),
        }
    }
    Ok(())
}

/// A random string over alphabet, each character equally likely.
pub fn token(n: usize, alphabet: &[u8]) -> Result<String> {
    let limit = 256 - 256 % alphabet.len();
    let mut out = String::with_capacity(n);
    while out.len() < n {
        let mut b = [0u8; 64];
        urandom(&mut b).context("the kernel gave no random bytes for a secret")?;
        for x in b.iter().map(|&x| x as usize).filter(|&x| x < limit) {
            if out.len() < n {
                out.push(alphabet[x % alphabet.len()] as char);
            }
        }
    }
    Ok(out)
}

pub(super) const ALNUM: &[u8] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789";
pub(super) const LOWER: &[u8] = b"abcdefghijklmnopqrstuvwxyz";
pub(super) const LOWER_DIGITS: &[u8] = b"abcdefghijklmnopqrstuvwxyz0123456789";
pub(super) const HEX: &[u8] = b"0123456789abcdef";

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn tokens() {
        let t = token(32, ALNUM).unwrap();
        assert_eq!(t.len(), 32);
        assert!(t.bytes().all(|b| b.is_ascii_alphanumeric()));
        assert_ne!(t, token(32, ALNUM).unwrap());
        let login = token(1, LOWER).unwrap() + &token(11, LOWER_DIGITS).unwrap();
        assert!(login.as_bytes()[0].is_ascii_lowercase() && login.len() == 12);
        let p = free_port();
        assert!(PANEL_PORTS.contains(&p));
        // A port in the kernel's table of listening sockets is not free.
        let held = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        assert_eq!(system::free_tcp_port([held.local_addr().unwrap().port()]), None);
    }
}
