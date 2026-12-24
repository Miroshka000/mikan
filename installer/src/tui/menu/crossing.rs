//! The update that moves a server to addons v3 (§16.4), as the menu goes about it: it shows what becomes of
//! each addon, asks who has the bot meanwhile and whether to go on, and starts the update with the answers.
//! Whether the admin is asked at all is told by transition::confirm, as for every other command.

use std::cell::Cell;
use std::path::Path;
use std::time::{Duration, Instant};

use ratatui::crossterm::event::{KeyCode, KeyEvent};

use super::actions::{Act, Prompt};
use super::{Menu, Section};
use crate::DIR;
use crate::ops::Install;
use crate::terminal;
use crate::transition::confirm::{self, Answer, Decision, Go, Meanwhile, Who};
use crate::transition::plan::{self, Ack, Holder};
use crate::transition::survey::{self, Survey};
use crate::transition::{stage, text};
use crate::tui::widgets::Task;

/// For how long the lists are those of the server: what the admin confirms was read not long before.
const LISTS_FOR: Duration = Duration::from_secs(600);

/// The lines pgup and pgdn go by.
const PAGE: usize = 10;

/// What the move would do with the addons here.
pub(super) struct Lists {
    pub(super) survey: Survey,
    /// What the update may do with it, asked for by whoever sits at this menu.
    pub(super) decision: Decision,
}

#[derive(Default)]
pub(super) struct Crossing {
    /// What a server that waits for the move is told; None on any other.
    pub(super) waiting: Option<String>,
    pub(super) lists: Task<Result<Lists, String>>,
    /// When reading the lists began.
    pub(super) read_at: Option<Instant>,
    /// The first line of the lists on the screen, which draws them and knows how far they go.
    pub(super) top: Cell<usize>,
}

/// What Enter does in Update on a server that waits.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Next {
    /// The lists are being read, or it is not for this admin to go on.
    Nothing,
    Read,
    /// The channel leads to no release of v3: the update says so itself.
    Check,
    Update,
    Ask,
}

impl Crossing {
    pub(super) fn of(install: &Install) -> Self {
        Self { waiting: stage::waiting(&install.config), ..Self::default() }
    }

    fn read(&mut self) {
        if self.lists.running() {
            return;
        }
        self.lists = Task::start(|| read_lists().map_err(|e| format!("{e:#}")));
        self.read_at = Some(Instant::now());
        self.top.set(0);
    }

    fn fresh(&self) -> bool {
        self.read_at.is_some_and(|at| at.elapsed() < LISTS_FOR)
    }
}

fn read_lists() -> anyhow::Result<Lists> {
    let survey = survey::here(&Install::load()?, false)?;
    let who = if terminal::is_support() { Who::Support } else { Who::Admin };
    let decision = confirm::decide(&survey, Answer::default(), who, plan::read(Path::new(DIR))?.as_ref());
    Ok(Lists { survey, decision })
}

impl Menu {
    pub(super) fn waits(&self) -> bool {
        self.crossing.waiting.is_some()
    }

    /// Whether Update has the lists and what goes with them, not an update that runs or has ended.
    pub(super) fn shows_crossing(&self) -> bool {
        self.section() == Section::Update && self.waits() && self.updating.is_none() && self.upd_result.is_none()
    }

    /// Reads the lists for a look, where they are not here yet.
    pub(super) fn look_at_crossing(&mut self) {
        if self.shows_crossing() && self.crossing.lists.idle() {
            self.crossing.read();
        }
    }

    /// Takes a key that moves the lists; false when it is not theirs.
    pub(super) fn scroll_lists(&self, k: KeyEvent) -> bool {
        if !self.shows_crossing() {
            return false;
        }
        let top = self.crossing.top.get();
        self.crossing.top.set(match k.code {
            KeyCode::Up | KeyCode::Char('k') => top.saturating_sub(1),
            KeyCode::Down | KeyCode::Char('j') => top + 1,
            KeyCode::PageUp => top.saturating_sub(PAGE),
            KeyCode::PageDown => top + PAGE,
            _ => return false,
        });
        true
    }

    pub(super) fn next_of_crossing(&self) -> Next {
        if matches!(self.latest.done(), Some(Ok(latest)) if stage::moves(&latest.version)) {
            return Next::Check;
        }
        if self.crossing.lists.running() {
            return Next::Nothing;
        }
        match self.crossing.lists.done() {
            Some(Ok(lists)) if self.crossing.fresh() => match lists.decision {
                Decision::Go(_) => Next::Update,
                Decision::Ask => Next::Ask,
                Decision::Skip(_) | Decision::Refuse(_) => Next::Nothing,
            },
            _ => Next::Read,
        }
    }

    pub(super) fn go_on_crossing(&mut self) {
        // The end of the update before: the lists take its place, and Enter goes on from them.
        if !self.shows_crossing() {
            self.upd_result = None;
            self.upd_lines.clear();
            return self.look_at_crossing();
        }
        match self.next_of_crossing() {
            Next::Nothing => {}
            Next::Read => self.crossing.read(),
            // What was confirmed in a try that was cut short, the update finds by itself.
            Next::Check | Next::Update => self.start_update(Answer::default()),
            Next::Ask => self.prompt = self.first_question(),
        }
    }

    fn first_question(&self) -> Option<Prompt> {
        let Some(Ok(Lists { survey, .. })) = self.crossing.lists.done() else { return None };
        let offered = survey.offer();
        if !confirm::has_choice(survey) {
            return Some(last_question(survey, offered));
        }
        let mut rows = vec![
            ("The official bot", "answers in it meanwhile", Some(Act::GiveBot(Meanwhile::Official))),
            ("Nobody", "the bot is silent meanwhile", Some(Act::GiveBot(Meanwhile::None))),
        ];
        if offered == Holder::None {
            rows.reverse();
        }
        Some(Prompt::Choose { question: "Who has the bot, once its addon stops?".into(), rows, at: 0 })
    }

    /// The bot is given away: what is left is whether to go on.
    pub(super) fn give_bot(&mut self, to: Meanwhile) {
        if let Some(Ok(lists)) = self.crossing.lists.done() {
            self.prompt = Some(last_question(&lists.survey, to.into()));
        }
    }
}

/// Enter alone stops nothing: whoever pressed it once too often is at the No.
fn last_question(survey: &Survey, holder: Holder) -> Prompt {
    let answer = Go { ack: Ack::Terminal, holder }.answer();
    let rows = vec![("No", "nothing changes", None), ("Yes", "the update starts", Some(Act::Cross(answer)))];
    Prompt::Choose { question: text::question(survey), rows, at: 0 }
}
