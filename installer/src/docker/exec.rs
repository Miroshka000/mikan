//! Running a command with its output read: with a time limit (output_within), line by line
//! with a limit on its silence (stream_with), and the error of one that failed, which says why
//! on its first line. docker.rs runs every docker command through these.

use std::collections::VecDeque;
use std::io::{BufRead, BufReader, ErrorKind, Read, Write};
use std::process::{Child, Command, Output, Stdio};
use std::sync::mpsc;
use std::thread;
use std::time::{Duration, Instant};

use anyhow::{Context, Result, bail};

use crate::text;

/// Runs a short docker command for up to limit; None when it failed to start or ran out of
/// time (then it is killed).
pub(super) fn ask(cmd: Command, limit: Duration) -> Option<Output> {
    output_within(cmd, limit).ok()
}

/// Runs a command with no stdin and its output read, for up to limit; an error when it does
/// not start, or does not end in time (it is killed then). Every docker command on the way
/// of an update or of a task of the menu has a limit: a wedged dockerd would otherwise keep
/// the update's lock for hours, and the menu, which waits for its task, open.
pub fn output_within(mut cmd: Command, limit: Duration) -> Result<Output> {
    let what = command_line(&cmd);
    let child = cmd.stdin(Stdio::null()).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().with_context(|| format!("run {what}"))?;
    wait_within(child, limit)?.with_context(|| format!("{what} did not finish in {} s and was stopped", limit.as_secs()))
}

/// The program and its arguments, for a message: not the environment, which may carry a
/// key (setup's node_host).
fn command_line(cmd: &Command) -> String {
    std::iter::once(cmd.get_program()).chain(cmd.get_args()).map(|a| a.to_string_lossy()).collect::<Vec<_>>().join(" ")
}

/// Runs a command and hands each line of its output (stdout and stderr) to line.
pub fn stream(cmd: Command, line: impl FnMut(&str)) -> Result<()> {
    stream_with(cmd, None, None, line)
}

/// As stream, with text for the command's stdin and a limit on the silence: a command
/// that prints nothing for idle (a pull on a dead connection) is killed.
pub fn stream_with(mut cmd: Command, stdin: Option<Vec<u8>>, idle: Option<Duration>, mut line: impl FnMut(&str)) -> Result<()> {
    let name = format!("{cmd:?}");
    let input = if stdin.is_some() { Stdio::piped() } else { Stdio::null() };
    let mut child = cmd.stdin(input).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().with_context(|| format!("run {name}"))?;
    if let (Some(data), Some(mut pipe)) = (stdin, child.stdin.take()) {
        // From a thread: a command that does not read it yet must not stall this one.
        thread::spawn(move || {
            let _ = pipe.write_all(&data);
        });
    }
    let (tx, rx) = mpsc::channel::<(bool, String)>();
    let readers = [
        forward(child.stdout.take().context("stdout")?, tx.clone(), |l| (false, l)),
        forward(child.stderr.take().context("stderr")?, tx, |l| (true, l)),
    ];
    let mut tail = Tail::default();
    let mut silent = false;
    loop {
        let next = match idle {
            Some(limit) => rx.recv_timeout(limit),
            None => rx.recv().map_err(|_| mpsc::RecvTimeoutError::Disconnected),
        };
        match next {
            Ok((err, l)) => {
                line(&l);
                tail.push(err, &l);
            }
            Err(mpsc::RecvTimeoutError::Timeout) => {
                silent = true;
                let _ = child.kill();
                break;
            }
            Err(mpsc::RecvTimeoutError::Disconnected) => break,
        }
    }
    // After a kill the grandchildren may still hold the pipes: do not wait for them.
    if !silent {
        for r in readers {
            let _ = r.join();
        }
    }
    let status = child.wait()?;
    if silent {
        bail!("{name} printed nothing for {} minutes and was stopped", idle.map_or(0, |d| d.as_secs() / 60));
    }
    if !status.success() {
        // The panel shows an update's error by its first line: the command's last word goes
        // there ("Error response from daemon: ..."), the tail of its output after it.
        match tail.why() {
            Some(why) => bail!("{name} failed ({status}): {why}\n{}", tail.text()),
            None => bail!("{name} failed ({status})"),
        }
    }
    Ok(())
}

/// How many of a command's last lines its error keeps.
const TAIL_LINES: usize = 20;
/// The longest line in an error: the panel reads an update's status.json, the error in it,
/// up to 64 KiB.
const ERROR_LINE_MAX: usize = 512;

/// What a failed command's error keeps of its output: the last lines of both streams, and
/// the last line on stderr, where a command says why it failed (docker pull prints its
/// progress on stdout, and that may come last).
#[derive(Default)]
struct Tail {
    lines: VecDeque<String>,
    last_err: Option<String>,
}

impl Tail {
    fn push(&mut self, err: bool, line: &str) {
        let line = text::head(line, ERROR_LINE_MAX);
        if err && !line.trim().is_empty() {
            self.last_err = Some(line.trim().to_owned());
        }
        self.lines.push_back(line.to_owned());
        if self.lines.len() > TAIL_LINES {
            self.lines.pop_front();
        }
    }

    /// The command's last word: its last line on stderr, else its last line.
    fn why(&self) -> Option<&str> {
        self.last_err.as_deref().or_else(|| self.lines.iter().rev().map(|l| l.trim()).find(|l| !l.is_empty()))
    }

    fn text(&self) -> String {
        self.lines.iter().map(String::as_str).collect::<Vec<_>>().join("\n")
    }
}

/// Starts a command whose output lines come through the receiver; stopping the child is
/// the caller's.
pub fn follow(mut cmd: Command) -> Result<(Child, mpsc::Receiver<String>)> {
    let mut child = cmd.stdin(Stdio::null()).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn()?;
    let (tx, rx) = mpsc::channel();
    forward(child.stdout.take().context("stdout")?, tx.clone(), |l| l);
    forward(child.stderr.take().context("stderr")?, tx, |l| l);
    Ok((child, rx))
}

/// The longest line of a command's output that is kept whole; the rest of a longer one is
/// dropped, so output with no line break (a binary dump) cannot fill the memory.
const LINE_MAX: usize = 4096;

/// Sends the lines of a pipe to tx, each made a message by wrap (see each_line).
fn forward<T: Send + 'static>(r: impl Read + Send + 'static, tx: mpsc::Sender<T>, wrap: fn(String) -> T) -> thread::JoinHandle<()> {
    thread::spawn(move || each_line(BufReader::new(r), |l| tx.send(wrap(l)).is_ok()))
}

/// Hands each line of r to each until r ends or each says stop. A line ends at \n or at \r
/// (a progress bar draws itself again after \r, with no \n for minutes); it is cut to
/// LINE_MAX bytes between characters, and bytes that are not UTF-8 do not stop it.
fn each_line(mut r: impl BufRead, mut each: impl FnMut(String) -> bool) {
    let mut line = Vec::new();
    let mut after_cr = false;
    loop {
        let chunk = match r.fill_buf() {
            Ok([]) => break,
            Ok(chunk) => chunk,
            Err(e) if e.kind() == ErrorKind::Interrupted => continue,
            Err(_) => break,
        };
        for &b in chunk {
            // \r\n is one line break, not two.
            let crlf = after_cr && b == b'\n';
            after_cr = b == b'\r';
            if b != b'\n' && b != b'\r' {
                // A character cut at LINE_MAX still has its bytes for the lossy decoding.
                if line.len() < LINE_MAX + 3 {
                    line.push(b);
                }
            } else if !crlf && !each(line_text(&mut line)) {
                return;
            }
        }
        let used = chunk.len();
        r.consume(used);
    }
    if !line.is_empty() {
        each(line_text(&mut line));
    }
}

/// The text of a line's bytes, at most LINE_MAX of them; the buffer is left empty.
fn line_text(line: &mut Vec<u8>) -> String {
    let text = text::head(String::from_utf8_lossy(line).trim_end(), LINE_MAX).to_owned();
    line.clear();
    text
}

/// out when its command succeeded; else an error that says why on its first line, where the
/// panel shows an update's error: the last line on stderr (compose prints its progress there
/// before the reason), the last lines after it. Each line is cut short.
pub(super) fn succeeded(what: &str, out: Output) -> Result<Output> {
    if out.status.success() {
        return Ok(out);
    }
    let mut tail = Tail::default();
    each_line(out.stderr.as_slice(), |l| {
        tail.push(true, &l);
        true
    });
    match tail.why() {
        Some(why) => bail!("{what}: {why}\n{}", tail.text()),
        None => bail!("{what} failed ({})", out.status),
    }
}

/// The first pause between two looks at a child that runs and the longest one, each twice the one
/// before: a command that answers at once (nft, a question to the engine) is waited for no longer
/// than it takes.
const FIRST_PAUSE: Duration = Duration::from_millis(5);
const LONGEST_PAUSE: Duration = Duration::from_millis(200);

/// Waits for a child with piped output for up to limit; None when it was killed for it.
pub(super) fn wait_within(mut child: Child, limit: Duration) -> Result<Option<Output>> {
    let collect = |mut r: Box<dyn Read + Send>| {
        thread::spawn(move || {
            let mut buf = Vec::new();
            let _ = r.read_to_end(&mut buf);
            buf
        })
    };
    let stdout = collect(Box::new(child.stdout.take().context("stdout")?));
    let stderr = collect(Box::new(child.stderr.take().context("stderr")?));
    let start = Instant::now();
    let mut pause = FIRST_PAUSE;
    loop {
        if let Some(status) = child.try_wait()? {
            let stdout = stdout.join().unwrap_or_default();
            let stderr = stderr.join().unwrap_or_default();
            return Ok(Some(Output { status, stdout, stderr }));
        }
        if start.elapsed() > limit {
            // Its children may still hold the pipes: the readers are not waited for.
            let _ = child.kill();
            let _ = child.wait();
            return Ok(None);
        }
        thread::sleep(pause);
        pause = LONGEST_PAUSE.min(pause * 2);
    }
}

/// output_within with text for the command's stdin.
pub fn with_stdin(mut cmd: Command, stdin: Option<&str>, limit: Duration) -> Result<Output> {
    let what = command_line(&cmd);
    let mut child =
        cmd.stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().with_context(|| format!("run {what}"))?;
    let mut pipe = child.stdin.take().context("stdin")?;
    let data = stdin.unwrap_or_default().as_bytes().to_vec();
    // From a thread, so the limit holds for the write too: a command that reads nothing (a
    // wedged dockerd) blocks a write past the pipe's buffer for good. A write that fails
    // shows in what the command does with too little input.
    thread::spawn(move || {
        let _ = pipe.write_all(&data);
    });
    wait_within(child, limit)?.with_context(|| format!("{what} did not finish in {} s and was stopped", limit.as_secs()))
}

/// Fails with what the command said on stderr.
pub fn check(out: Output) -> Result<Output> {
    if out.status.success() {
        return Ok(out);
    }
    let err = String::from_utf8_lossy(&out.stderr);
    let msg = crate::system::last_line(&err).unwrap_or("failed").trim_start_matches("mikan: ");
    bail!("{msg}")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_command_past_its_limit_is_stopped_and_one_within_it_answers() {
        let child = |script: &str| {
            Command::new("sh").args(["-c", script]).stdin(Stdio::null()).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().unwrap()
        };
        let started = Instant::now();
        assert!(wait_within(child("sleep 30"), Duration::from_millis(300)).unwrap().is_none());
        assert!(started.elapsed() < Duration::from_secs(10));
        let out = wait_within(child("echo out; echo err >&2; exit 3"), Duration::from_secs(10)).unwrap().unwrap();
        assert_eq!((out.status.code(), out.stdout.as_slice(), out.stderr.as_slice()), (Some(3), &b"out\n"[..], &b"err\n"[..]));
    }

    // A docker command that hangs (a wedged dockerd) is stopped at its limit with an error
    // that names it, stdin or not; one that answers in time gives its output.
    #[test]
    fn commands_with_a_limit_are_stopped_at_it() {
        let sh = |script: &str| {
            let mut cmd = Command::new("sh");
            cmd.args(["-c", script]).env("SECRET_KEY", "hidden");
            cmd
        };
        let started = Instant::now();
        let err = format!("{:#}", output_within(sh("sleep 30"), Duration::from_millis(300)).unwrap_err());
        assert!(err.contains("sh -c sleep 30 did not finish in 0 s and was stopped"), "{err}");
        assert!(!err.contains("hidden"), "no environment in the message: {err}");
        let err = format!("{:#}", with_stdin(sh("cat >/dev/null; sleep 30"), Some("x"), Duration::from_millis(300)).unwrap_err());
        assert!(err.contains("did not finish"), "{err}");
        assert!(started.elapsed() < Duration::from_secs(10));
        let out = with_stdin(sh("cat"), Some("piped"), Duration::from_secs(10)).unwrap();
        assert_eq!(out.stdout, b"piped");
        let out = output_within(sh("read line || echo no-stdin"), Duration::from_secs(10)).unwrap();
        assert_eq!(out.stdout, b"no-stdin\n");
        let out = with_stdin(sh("read line || echo no-stdin"), None, Duration::from_secs(10)).unwrap();
        assert_eq!(out.stdout, b"no-stdin\n", "no text is an empty stdin");
    }

    // A command that reads nothing (a wedged dockerd) cannot hold the write of its stdin past
    // the limit, however much there is: more than a pipe holds blocks the write.
    #[test]
    fn stdin_that_is_not_read_does_not_outlive_the_limit() {
        let mut cmd = Command::new("sleep");
        cmd.arg("30");
        let (tx, rx) = mpsc::channel();
        thread::spawn(move || {
            let big = "x".repeat(1 << 20);
            let _ = tx.send(with_stdin(cmd, Some(&big), Duration::from_millis(300)).map_err(|e| format!("{e:#}")));
        });
        let got = rx.recv_timeout(Duration::from_secs(10)).expect("the write of stdin outlived the limit");
        assert!(got.unwrap_err().contains("did not finish"));
    }

    #[test]
    fn a_silent_command_is_stopped_and_stdin_reaches_a_command() {
        let mut cmd = Command::new("sleep");
        cmd.arg("30");
        let started = std::time::Instant::now();
        let err = stream_with(cmd, None, Some(Duration::from_millis(300)), |_| {}).unwrap_err();
        assert!(format!("{err}").contains("printed nothing"), "{err}");
        assert!(started.elapsed() < Duration::from_secs(10));
        let mut cmd = Command::new("sh");
        cmd.args(["-c", "cat"]);
        let mut got = Vec::new();
        stream_with(cmd, Some(b"one\ntwo\n".to_vec()), Some(Duration::from_secs(10)), |l| got.push(l.to_owned())).unwrap();
        assert_eq!(got, ["one", "two"]);
    }

    #[test]
    fn a_failed_command_says_why_on_its_first_line() {
        // The panel shows an update's error by its first line alone: the command's last word
        // goes there, its output's tail after it. One stream: two arrive in either order.
        let mut cmd = Command::new("sh");
        cmd.args(["-c", "exec >&2; echo pulling; echo 'Error response from daemon: no space left on device'; echo; exit 1"]);
        let err = format!("{}", stream(cmd, |_| {}).unwrap_err());
        let first = err.lines().next().unwrap_or_default();
        assert!(first.ends_with("failed (exit status: 1): Error response from daemon: no space left on device"), "{err}");
        assert!(err.contains("\npulling\n"), "{err}");
        let mut quiet = Command::new("sh");
        quiet.args(["-c", "exit 3"]);
        let err = format!("{}", stream(quiet, |_| {}).unwrap_err());
        assert!(err.ends_with("failed (exit status: 3)"), "{err}");
    }

    // docker pull says why on stderr and may print its progress on stdout after it: the
    // reason is stderr's last line, whatever came later, and it is short.
    #[test]
    fn the_reason_is_the_last_line_on_stderr_cut_short() {
        let mut cmd = Command::new("sh");
        cmd.args(["-c", "echo 'Error response from daemon: manifest unknown' >&2; sleep 0.3; echo 'abc123: Download complete'; exit 1"]);
        let err = format!("{}", stream(cmd, |_| {}).unwrap_err());
        let first = err.lines().next().unwrap_or_default();
        assert!(first.ends_with("): Error response from daemon: manifest unknown"), "{err}");
        assert!(err.contains("\nabc123: Download complete"), "the tail keeps both streams: {err}");

        let mut long = Command::new("sh");
        long.args(["-c", "i=0; while [ $i -lt 400 ]; do printf 'ошибка '; i=$((i+1)); done >&2; echo >&2; exit 1"]);
        let err = format!("{}", stream(long, |_| {}).unwrap_err());
        let first = err.lines().next().unwrap_or_default();
        assert!(first.len() < ERROR_LINE_MAX + 200, "{} bytes", first.len());
        assert!(first.contains("): ошибка ошибка"), "{first}");
        assert!(err.len() < 2 * ERROR_LINE_MAX + 200, "{} bytes", err.len());
    }

    // compose up prints its progress on stderr before the reason: the error's first line is the
    // reason, the tail of the output follows, and every line is cut short.
    #[test]
    fn a_failed_compose_says_why_on_its_first_line() {
        let script = "i=0; while [ $i -lt 50 ]; do echo \" Container mikan-panel-$i  Starting\" >&2; i=$((i+1)); done; \
                      printf 'Error response from daemon: %0600d\\n' 0 >&2; exit 1";
        let mut cmd = Command::new("sh");
        cmd.args(["-c", script]);
        let err = format!("{}", succeeded("docker compose up", output_within(cmd, Duration::from_secs(10)).unwrap()).unwrap_err());
        let first = err.lines().next().unwrap_or_default();
        assert!(first.starts_with("docker compose up: Error response from daemon: 000"), "{err}");
        assert!(first.len() <= "docker compose up: ".len() + ERROR_LINE_MAX, "{} bytes", first.len());
        assert!(err.lines().count() <= TAIL_LINES + 1, "{err}");
        assert!(err.contains("mikan-panel-49 ") && !err.contains("mikan-panel-30 "), "the last lines only: {err}");
        let mut quiet = Command::new("sh");
        quiet.args(["-c", "exit 3"]);
        let err = succeeded("docker load", output_within(quiet, Duration::from_secs(10)).unwrap()).unwrap_err();
        assert_eq!(format!("{err}"), "docker load failed (exit status: 3)");
    }

    fn lines_of(bytes: &[u8]) -> Vec<String> {
        let mut out = Vec::new();
        each_line(bytes, |l| {
            out.push(l);
            true
        });
        out
    }

    // A progress bar redraws itself after \r with no \n for minutes: every \r ends a line,
    // \r\n is one break, and a line with no end is kept to LINE_MAX bytes.
    #[test]
    fn output_lines_end_at_cr_and_have_a_size() {
        assert_eq!(lines_of(b"10%\r50%\r100%\r\ndone\n"), ["10%", "50%", "100%", "done"]);
        assert_eq!(lines_of(b"a\n\nb"), ["a", "", "b"]);
        assert_eq!(lines_of(b"\xff\xfeok\n"), ["\u{fffd}\u{fffd}ok"]);
        let endless = [b'x'; 3 * LINE_MAX];
        assert_eq!(lines_of(&endless), ["x".repeat(LINE_MAX)]);
        // Two-byte characters after one byte: the cut falls before the character it splits.
        let mut wide = b"x".to_vec();
        wide.extend("я".repeat(LINE_MAX).as_bytes());
        wide.extend(b"\nnext\n");
        let got = lines_of(&wide);
        assert_eq!(got.len(), 2, "{got:?}");
        assert_eq!(got[0].len(), LINE_MAX - 1);
        assert!(got[0].chars().skip(1).all(|c| c == 'я'));
        assert_eq!(got[1], "next");
    }
}
