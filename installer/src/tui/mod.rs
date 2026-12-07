//! The installer and the menu in the terminal (ratatui).

mod clipboard;
mod menu;
mod widgets;
mod wizard;

use std::io::IsTerminal;
use std::path::Path;
use std::time::{Duration, Instant};

use anyhow::{Result, bail};
use ratatui::backend::Backend;
use ratatui::buffer::Cell;
use ratatui::crossterm::event::{self, DisableBracketedPaste, EnableBracketedPaste, Event, KeyCode, KeyEvent, KeyEventKind, KeyModifiers};
use ratatui::crossterm::style::{Attribute, ResetColor, SetAttribute};
use ratatui::crossterm::terminal::{BeginSynchronizedUpdate, EndSynchronizedUpdate};
use ratatui::style::Modifier;
use ratatui::{DefaultTerminal, Frame, Terminal};

use crate::setup::Options;

pub fn interactive() -> bool {
    std::io::stdin().is_terminal() && std::io::stdout().is_terminal()
}

/// `mikan` without a command: the installer on a fresh server, the menu on an installed one.
pub fn start() -> Result<()> {
    let installed = crate::config::installed(Path::new(crate::DIR));
    if !interactive() {
        if installed {
            bail!("the menu needs a terminal; the commands are in mikan --help");
        }
        bail!("the installer needs a terminal; for scripts: mikan install --yes (see mikan install --help)");
    }
    if crate::setup::unfinished_install() {
        // The menu of a half-installed server has nothing to show: the install goes on.
        return crate::setup::install(Options::default());
    }
    if installed { menu() } else { wizard(Options::default()) }
}

pub fn wizard(opts: Options) -> Result<()> {
    let mut w = wizard::Wizard::new(opts);
    run(&mut w)?;
    if let Some(text) = w.farewell() {
        println!("{text}");
    }
    w.result()
}

pub fn menu() -> Result<()> {
    let mut m = menu::Menu::new()?;
    run(&mut m)?;
    if let Some(text) = m.farewell() {
        println!("{text}");
    }
    Ok(())
}

/// A screen the loop drives.
pub trait Screen {
    fn draw(&mut self, f: &mut Frame);
    /// Takes a key; true ends the screen.
    fn key(&mut self, k: KeyEvent) -> bool;
    /// Picks up background work; runs before every frame.
    fn tick(&mut self);
    /// Takes pasted text (a terminal in bracketed paste mode sends it whole, not as keys).
    fn paste(&mut self, _text: &str) {}
    /// Whether work runs that would end half done with this process (an update, a restore):
    /// the screen does not end while it runs, not even when the terminal is gone.
    fn busy(&self) -> bool {
        false
    }
}

fn run(s: &mut dyn Screen) -> Result<()> {
    let mut t = ratatui::init();
    // Without it a pasted line break reads as Enter.
    let _ = ratatui::crossterm::execute!(std::io::stdout(), EnableBracketedPaste);
    let r = settle(drive(&mut t, s), s, OUTLAST_TICK);
    if r.is_err() {
        // The terminal is gone: restoring it fails, and ratatui::restore would print that to
        // it and panic on the print.
        let _ = ratatui::try_restore();
        return r;
    }
    let _ = ratatui::crossterm::execute!(std::io::stdout(), DisableBracketedPaste);
    ratatui::restore();
    r
}

/// How often a screen's work is looked at once nothing is drawn.
const OUTLAST_TICK: Duration = Duration::from_millis(200);

/// What the end of the loop means. It returns an error only when the terminal fails, as a
/// dropped ssh session makes it (EIO on the next frame): the work of the screen (an update
/// in its critical section, which ignores the hangup) runs in this process and would end
/// half done with it, so it ends first, unseen. The screen ends at once otherwise.
fn settle(ended: Result<()>, s: &mut dyn Screen, every: Duration) -> Result<()> {
    if ended.is_err() {
        loop {
            s.tick();
            if !s.busy() {
                break;
            }
            std::thread::sleep(every);
        }
    }
    ended
}

/// How often the whole screen is written again while nothing happens.
const REPAINT: Duration = Duration::from_secs(2);

fn drive(t: &mut DefaultTerminal, s: &mut dyn Screen) -> Result<()> {
    let mut painted = Instant::now();
    let mut repaint = false;
    loop {
        s.tick();
        if repaint || painted.elapsed() >= REPAINT {
            // Whatever another program left in the colors goes first; a terminal that knows
            // synchronized output shows the frame at once.
            ratatui::crossterm::queue!(t.backend_mut(), BeginSynchronizedUpdate, ResetColor, SetAttribute(Attribute::Reset))?;
            invalidate(t);
            t.draw(|f| s.draw(f))?;
            ratatui::crossterm::execute!(t.backend_mut(), EndSynchronizedUpdate)?;
            painted = Instant::now();
            repaint = false;
        } else {
            t.draw(|f| s.draw(f))?;
        }
        if event::poll(Duration::from_millis(80))? {
            match event::read()? {
                Event::Key(k) if k.kind == KeyEventKind::Press => {
                    repaint = true;
                    let ctrl_l = k.code == KeyCode::Char('l') && k.modifiers.contains(KeyModifiers::CONTROL);
                    if !ctrl_l && s.key(k) {
                        return Ok(());
                    }
                }
                Event::Paste(text) => {
                    repaint = true;
                    s.paste(&text);
                }
                Event::Resize(..) => repaint = true,
                _ => {}
            }
        }
    }
}

/// Makes the next draw write every cell of the screen. ratatui writes only the cells that
/// changed since its last frame, so what another program prints into the same terminal
/// (`ssh -v` prints its debug lines over the session) would stay for good. The last frame
/// is replaced by one no screen ever draws: every cell differs from it, and nothing is
/// cleared first, so the screen does not flicker.
fn invalidate<B: Backend>(t: &mut Terminal<B>) {
    let mut stale = Cell::new(" ");
    stale.modifier = Modifier::HIDDEN | Modifier::CROSSED_OUT | Modifier::RAPID_BLINK;
    t.current_buffer_mut().content.fill(stale);
    // The filled buffer becomes the last frame, the other one is emptied for the next.
    t.swap_buffers();
}

#[cfg(test)]
mod tests {
    use ratatui::backend::TestBackend;
    use ratatui::widgets::Paragraph;

    use super::*;

    fn frame(f: &mut Frame) {
        f.render_widget(Paragraph::new("mikan"), f.area());
    }

    /// A screen whose work runs for a number of ticks.
    struct Working {
        ticks_left: usize,
        ticks: usize,
    }

    impl Screen for Working {
        fn draw(&mut self, _: &mut Frame) {}
        fn key(&mut self, _: KeyEvent) -> bool {
            true
        }
        fn tick(&mut self) {
            self.ticks += 1;
            self.ticks_left = self.ticks_left.saturating_sub(1);
        }
        fn busy(&self) -> bool {
            self.ticks_left > 0
        }
    }

    // The terminal failed (an ssh session dropped): the loop's error waits for the work of
    // the screen to end; a screen closed by its keys ends at once.
    #[test]
    fn a_terminal_that_fails_waits_for_the_work() {
        let mut s = Working { ticks_left: 3, ticks: 0 };
        let r = settle(Err(anyhow::anyhow!("Input/output error (os error 5)")), &mut s, Duration::from_millis(1));
        assert!(r.is_err(), "the error stays the answer");
        assert_eq!((s.ticks, s.busy()), (3, false), "ticked until the work ended");
        let mut s = Working { ticks_left: 3, ticks: 0 };
        assert!(settle(Ok(()), &mut s, Duration::from_millis(1)).is_ok());
        assert_eq!(s.ticks, 0);
        let mut idle = Working { ticks_left: 0, ticks: 0 };
        assert!(settle(Err(anyhow::anyhow!("gone")), &mut idle, Duration::from_millis(1)).is_err());
        assert_eq!(idle.ticks, 1, "nothing running: one look, then the end");
    }

    // Another program writes over the screen: a plain draw leaves its text, the one after
    // invalidate writes every cell again.
    #[test]
    fn a_repaint_overwrites_what_another_program_wrote() {
        let mut t = Terminal::new(TestBackend::new(12, 2)).unwrap();
        t.draw(frame).unwrap();
        let junk = Cell::new("x");
        t.backend_mut().draw((0..12).flat_map(|x| [(x, 0, &junk), (x, 1, &junk)])).unwrap();
        t.draw(frame).unwrap();
        t.backend().assert_buffer_lines(["xxxxxxxxxxxx", "xxxxxxxxxxxx"]);
        invalidate(&mut t);
        t.draw(frame).unwrap();
        t.backend().assert_buffer_lines(["mikan       ", "            "]);
        // and the frames after it are diffs again
        t.backend_mut().draw([(11, 1, &junk)].into_iter()).unwrap();
        t.draw(frame).unwrap();
        t.backend().assert_buffer_lines(["mikan       ", "           x"]);
    }
}
