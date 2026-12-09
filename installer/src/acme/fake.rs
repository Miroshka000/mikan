//! A web server's commands for the tests: each answers as told, and every call is kept.

use super::Run;

/// Answers commands from a script and records them.
#[derive(Default)]
pub(super) struct Fake {
    pub(super) calls: Vec<String>,
    answers: Vec<(&'static str, Result<String, String>)>,
}

impl Fake {
    pub(super) fn on(mut self, prefix: &'static str, answer: Result<&str, &str>) -> Self {
        self.answers.push((prefix, answer.map(str::to_owned).map_err(str::to_owned)));
        self
    }
}

impl Run for Fake {
    fn run(&mut self, cmd: &str, args: &[&str]) -> Result<String, String> {
        let line = format!("{cmd} {}", args.join(" "));
        self.calls.push(line.clone());
        self.answers.iter().find(|(p, _)| line.starts_with(p)).map(|(_, a)| a.clone()).unwrap_or(Err(format!("{cmd}: not found")))
    }
}
