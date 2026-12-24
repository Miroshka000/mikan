//! How the menu looks: the sidebar of sections, and each section's content.

use ratatui::Frame;
use ratatui::layout::{Constraint, Layout, Rect};
use ratatui::style::{Style, Stylize};
use ratatui::text::{Line, Span};
use ratatui::widgets::{Block, BorderType, Clear, LineGauge, Padding, Paragraph};

use super::actions::Prompt;
use super::crossing::{Lists, Next};
use super::{Menu, Section};
use crate::ops;
use crate::release;
use crate::transition::confirm::{self, Decision};
use crate::transition::text;
use crate::tui::widgets::{ACCENT, DIM, ERR, FAINT, OK, WARN, dim, field, item, link_field, spinner, wrap};

impl Menu {
    pub(super) fn draw_sidebar(&self, f: &mut Frame, area: Rect) {
        let mut lines = Vec::new();
        for (i, s) in self.sections.iter().enumerate() {
            if *s == Section::Uninstall {
                let pad = (area.height as usize).saturating_sub(lines.len() + 1);
                lines.extend(std::iter::repeat_n(Line::from(""), pad.min(40)));
            }
            let sel = i == self.at;
            let marker =
                if sel { Span::styled("› ", Style::new().fg(if self.inside { DIM } else { ACCENT }).bold()) } else { Span::raw("  ") };
            let style = if sel {
                Style::new().bold()
            } else {
                Style::new().fg(if *s == Section::Uninstall { DIM } else { ratatui::style::Color::Reset })
            };
            let mut spans = vec![marker, Span::styled(s.label(), style)];
            if *s == Section::Update && (self.waits() || self.newer().is_some()) {
                spans.push(Span::styled(" ●", Style::new().fg(ACCENT)));
            }
            lines.push(Line::from(spans));
        }
        f.render_widget(Paragraph::new(lines), area);
    }

    pub(super) fn draw_content(&self, f: &mut Frame, area: Rect) {
        let s = self.section();
        let lead = wrap(s.lead(self.install.kind()), area.width as usize);
        let head_h = 2 + lead.len() as u16;
        let [head, body] = Layout::vertical([Constraint::Length(head_h), Constraint::Min(0)]).areas(area);
        let mut lines = vec![Line::from(s.label().bold())];
        lines.extend(lead.into_iter().map(|l| Line::from(dim(l))));
        f.render_widget(Paragraph::new(lines), head);
        match s {
            Section::Status => self.draw_status(f, body),
            Section::Update => self.draw_update(f, body),
            Section::Logs => self.draw_logs(f, body),
            Section::Access => self.draw_access(f, body),
            Section::Sites => self.draw_sites(f, body),
            Section::Nodes => self.draw_nodes(f, body),
            Section::Backups => self.draw_backups(f, body),
            Section::Join | Section::Uninstall => self.draw_job(f, body, Vec::new()),
        }
        if let Some(p) = &self.prompt {
            self.draw_prompt(f, body, p);
        }
    }

    fn draw_status(&self, f: &mut Frame, area: Rect) {
        let mut lines = Vec::new();
        match &self.last_status {
            None => lines.push(Line::from(vec![spinner(self.tick), Span::raw(" reading…")])),
            Some(st) => {
                for s in &st.services {
                    let ok = s.state == "running";
                    let mark = if ok { Span::styled("● ", Style::new().fg(OK)) } else { Span::styled("● ", Style::new().fg(ERR)) };
                    let stats = st.stats.iter().find(|x| x.name.contains(&format!("-{}-", s.name)) || x.name.ends_with(&s.name));
                    let usage =
                        stats.map(|x| format!("CPU {:>6}   memory {}", x.cpu, x.mem.split(" / ").next().unwrap_or(""))).unwrap_or_default();
                    lines.push(Line::from(vec![
                        mark,
                        Span::styled(format!("{:<7}", s.name), Style::new().bold()),
                        dim(format!("{:<28}", s.status)),
                        Span::raw(usage),
                    ]));
                }
                if st.services.is_empty() {
                    lines.push(Line::from(Span::styled("No containers: docker compose up -d in /opt/mikan", Style::new().fg(ERR))));
                }
                lines.push(Line::from(""));
                lines.push(match (self.install.node_port(), st.healthy) {
                    (Some(p), true) => Line::from(vec![
                        Span::styled("✓ ", Style::new().fg(OK)),
                        Span::raw(format!("The node waits for its panel on port {p}.")),
                    ]),
                    (Some(p), false) => {
                        Line::from(Span::styled(format!("✗ The node does not listen on port {p}: see Logs."), Style::new().fg(ERR)))
                    }
                    (None, true) => Line::from(vec![Span::styled("✓ ", Style::new().fg(OK)), Span::raw("The panel answers.")]),
                    (None, false) => Line::from(Span::styled("✗ The panel does not answer: see Logs.", Style::new().fg(ERR))),
                });
            }
        }
        if let Some(waiting) = &self.crossing.waiting {
            lines.extend(waits_lines(&format!("{waiting}. See Update."), area.width as usize));
        }
        match self.latest.done() {
            None => lines.push(Line::from(vec![spinner(self.tick), dim(" looking for a new release…")])),
            Some(Err(e)) => {
                lines.extend(wrap(&format!("Cannot check for updates: {e:#}"), area.width as usize).into_iter().map(|l| Line::from(dim(l))))
            }
            Some(Ok(m)) if release::newer(&m.version, &self.version) => lines.push(Line::from(vec![
                Span::styled("● ", Style::new().fg(ACCENT)),
                Span::raw(format!("mikan {} is out: see Update.", m.version)),
            ])),
            Some(Ok(_)) => lines.push(Line::from(vec![
                Span::styled("✓ ", Style::new().fg(OK)),
                Span::raw(format!("mikan {} is the latest release.", self.version)),
            ])),
        }
        f.render_widget(Paragraph::new(lines), area);
    }

    /// Update on a server that waits for the move to addons v3: the lists, and what Enter does about them.
    fn draw_crossing(&self, f: &mut Frame, area: Rect) {
        let w = area.width as usize;
        let mut head = field("This server", self.version.clone(), w);
        if let Some(Ok(m)) = self.latest.done() {
            head.extend(field("Latest", m.version.clone(), w));
        }
        head.extend(waits_lines(self.crossing.waiting.as_deref().unwrap_or_default(), w));
        head.push(Line::from(""));
        // The question is below, and the lists are what it is about.
        let (head, area) = match &self.prompt {
            Some(p) => (Vec::new(), Rect { height: area.height.saturating_sub(prompt_height(p)), ..area }),
            None => (head, area),
        };
        let foot = if self.prompt.is_some() { Vec::new() } else { self.crossing_foot(w) };
        let [top, body, more, bottom] = Layout::vertical([
            Constraint::Length(head.len() as u16),
            Constraint::Min(0),
            Constraint::Length(1),
            Constraint::Length(foot.len() as u16),
        ])
        .areas(area);
        f.render_widget(Paragraph::new(head), top);
        f.render_widget(Paragraph::new(foot), bottom);
        let lists = self.crossing_lists(w);
        let first = self.crossing.top.get().min(lists.len().saturating_sub(body.height as usize));
        self.crossing.top.set(first);
        let below = lists.len().saturating_sub(first + body.height as usize);
        if below > 0 {
            f.render_widget(Paragraph::new(Line::from(dim(format!("↓ {below} more")))), more);
        }
        f.render_widget(Paragraph::new(lists.into_iter().skip(first).collect::<Vec<_>>()), body);
    }

    fn crossing_lists(&self, width: usize) -> Vec<Line<'static>> {
        match self.crossing.lists.done() {
            _ if self.crossing.lists.running() => vec![Line::from(vec![spinner(self.tick), dim(" reading what becomes of the addons…")])],
            None => Vec::new(),
            Some(Ok(lists)) => text::full(&lists.survey).lines().flat_map(|line| list_line(line, width)).collect(),
            Some(Err(e)) => wrap(e, width).into_iter().map(|l| Line::from(Span::styled(l, Style::new().fg(ERR)))).collect(),
        }
    }

    /// What Enter does, or why it does nothing.
    fn crossing_foot(&self, width: usize) -> Vec<Line<'static>> {
        let what = match self.next_of_crossing() {
            Next::Nothing => {
                let refused = matches!(self.crossing.lists.done(), Some(Ok(Lists { decision: Decision::Refuse(_), .. })));
                let why = if refused { confirm::no_further() } else { return Vec::new() };
                return wrap(&why, width).into_iter().map(|l| Line::from(Span::styled(l, Style::new().fg(WARN)))).collect();
            }
            Next::Read => "Read the addons again",
            Next::Check => "Check for updates",
            Next::Update | Next::Ask => "Update now",
        };
        vec![Line::from(vec![Span::styled("› ", Style::new().fg(ACCENT).bold()), what.bold(), dim("   enter")])]
    }

    fn draw_update(&self, f: &mut Frame, area: Rect) {
        if self.shows_crossing() {
            return self.draw_crossing(f, area);
        }
        let w = area.width as usize;
        let mut lines = field("This server", self.version.clone(), w);
        match self.latest.done() {
            None => lines.push(Line::from(vec![spinner(self.tick), dim(" reading the latest release…")])),
            Some(Err(e)) => {
                for l in wrap(&format!("Cannot read the latest release: {e:#}"), area.width as usize) {
                    lines.push(Line::from(Span::styled(l, Style::new().fg(ERR))));
                }
            }
            Some(Ok(m)) => {
                lines.extend(field("Latest", format!("{} ({})", m.version, m.published.get(..10).unwrap_or(&m.published)), w));
                if release::newer(&m.version, &self.version) && self.updating.is_none() && self.upd_result.is_none() {
                    lines.push(Line::from(""));
                    if let Some(notes) = m.notes.get("en") {
                        for l in notes.lines().take(8) {
                            for w in wrap(l, area.width as usize) {
                                lines.push(Line::from(dim(w)));
                            }
                        }
                        lines.push(Line::from(""));
                    }
                    lines.push(Line::from(vec![Span::styled("› ", Style::new().fg(ACCENT).bold()), "Update now".bold(), dim("   enter")]));
                }
            }
        }
        let auto = if self.install.node {
            let on = self.install.config.get("MIKAN_AUTO_UPDATE") == Some("1");
            format!("{}   a to switch", if on { "on" } else { "off" })
        } else {
            let on = self.policy_on;
            format!("{}   switched in the panel's settings", if on { "on" } else { "off" })
        };
        lines.push(Line::from(""));
        lines.extend(field("Automatic", auto, w));
        if self.updating.is_some() || self.upd_result.is_some() {
            lines.push(Line::from(""));
            for l in self.upd_lines.iter().flat_map(|l| l.lines()) {
                lines.extend(list_line(l, w));
            }
            if self.updating.is_some() {
                lines.push(Line::from(vec![spinner(self.tick), dim(" updating…")]));
            }
            match &self.upd_result {
                Some(Ok(())) => lines.push(Line::from(Span::styled("✓ Done.", Style::new().fg(OK)))),
                Some(Err(e)) => {
                    for w in wrap(e, area.width as usize) {
                        lines.push(Line::from(Span::styled(w, Style::new().fg(ERR))));
                    }
                }
                None => {}
            }
        }
        if self.updating.is_some() || self.upd_result.is_some() {
            // How it goes, and how it ended, is at the end; the progress has a line below it.
            let room = area.height as usize - usize::from(self.upd_progress.is_some());
            lines.drain(..lines.len().saturating_sub(room));
        }
        let n = lines.len() as u16;
        f.render_widget(Paragraph::new(lines), area);
        if let Some(p) = self.upd_progress {
            let g =
                LineGauge::default().filled_style(Style::new().fg(ACCENT)).unfilled_style(Style::new().fg(FAINT)).ratio(p.clamp(0.0, 1.0));
            f.render_widget(g, Rect { y: area.y + n.min(area.height.saturating_sub(1)), height: 1, width: area.width.min(50), ..area });
        }
    }

    fn draw_logs(&self, f: &mut Frame, area: Rect) {
        let filter = self.log_filters().get(self.log_filter).copied().unwrap_or("all");
        let [bar, body] = Layout::vertical([Constraint::Length(2), Constraint::Min(0)]).areas(area);
        let follow = if self.log_back == 0 { "following" } else { "scrolled back" };
        f.render_widget(Paragraph::new(Line::from(vec![dim("showing "), filter.bold(), dim(format!(" · {follow}"))])), bar);
        let h = body.height as usize;
        let end = self.log_lines.len().saturating_sub(self.log_back.min(self.log_lines.len().saturating_sub(h)));
        let start = end.saturating_sub(h);
        let w = body.width as usize;
        let lines: Vec<Line> = self
            .log_lines
            .range(start..end)
            .map(|l| {
                // compose prefixes "panel-1  | "; a short colored tag leaves room for the line.
                let (tag, text) = match l.split_once(" | ") {
                    Some((svc, rest)) => (svc.trim().trim_end_matches("-1").to_owned(), rest),
                    None => (String::new(), l.as_str()),
                };
                let tag_color = if tag == "panel" { ACCENT } else { DIM };
                let color = if text.contains("level=ERROR") || text.contains("level=error") {
                    ERR
                } else if text.contains("WARN") || text.contains("level=warning") {
                    WARN
                } else {
                    ratatui::style::Color::Reset
                };
                let short: String = text.chars().take(w.saturating_sub(7)).collect();
                Line::from(vec![
                    Span::styled(format!("{tag:<6} "), Style::new().fg(tag_color)),
                    Span::styled(short, Style::new().fg(color)),
                ])
            })
            .collect();
        f.render_widget(Paragraph::new(lines), body);
    }

    fn actions(&self, items: &[(&str, &str)], width: usize) -> Vec<Line<'static>> {
        items.iter().enumerate().map(|(i, (l, h))| item(l, h, self.inside && i == self.pick, width)).collect()
    }

    fn draw_access(&self, f: &mut Frame, area: Rect) {
        let w = area.width as usize;
        let mut lines = match self.url.done() {
            None => vec![Line::from(vec![spinner(self.tick), dim(" reading the link…")])],
            Some(Ok(_)) => link_field("Panel", self.panel_link().unwrap_or_default(), w),
            Some(Err(e)) => wrap(e, w).into_iter().map(|l| Line::from(Span::styled(l, Style::new().fg(ERR)))).collect(),
        };
        if let Some(Ok(t)) = self.url.done()
            && let Some(login) = t.lines().nth(1).and_then(|l| l.strip_prefix(ops::LOGIN_LINE))
        {
            lines.extend(field("Login", login.to_owned(), w));
        }
        lines.push(Line::from(""));
        lines.extend(self.actions(
            &[
                ("Copy / print link", "clipboard, and printed on quit"),
                ("New password", "all sessions end; shown once"),
                ("New secret link", "the old link stops working"),
                ("Turn off 2FA", "when the phone with the codes is lost"),
            ],
            w,
        ));
        self.draw_job(f, area, lines);
    }

    fn draw_nodes(&self, f: &mut Frame, area: Rect) {
        let mut lines = match self.nodes.done() {
            None => vec![Line::from(vec![spinner(self.tick), dim(" reading the nodes…")])],
            Some(Ok(t)) => t.lines().map(|l| Line::from(Span::raw(l.to_owned()))).collect(),
            Some(Err(e)) => vec![Line::from(Span::styled(e.clone(), Style::new().fg(ERR)))],
        };
        lines.push(Line::from(""));
        lines.extend(self.actions(self.node_actions(), area.width as usize));
        self.draw_job(f, area, lines);
    }

    fn draw_backups(&self, f: &mut Frame, area: Rect) {
        let w = area.width as usize;
        let mut lines = vec![item("Back up now", "", self.inside && self.pick == 0, w), Line::from("")];
        if self.backups.is_empty() {
            lines.push(Line::from(dim("No backups yet. Updates back up by themselves.")));
        }
        for (i, b) in self.backups.iter().enumerate().take(12) {
            let name = b.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();
            let size = std::fs::metadata(b).map(|m| format!("{:.1} MB", m.len() as f64 / 1e6)).unwrap_or_default();
            lines.push(item(&name, &format!("{size}   enter restores"), self.inside && self.pick == i + 1, w));
        }
        self.draw_job(f, area, lines);
    }

    fn draw_sites(&self, f: &mut Frame, area: Rect) {
        let mut lines = Vec::new();
        match self.scan.done() {
            None if self.scan.running() => {
                lines.push(Line::from(vec![spinner(self.tick), Span::raw(" Looking for sites next to the server: up to a minute…")]))
            }
            None => lines.push(Line::from(vec!["Enter".bold(), dim(" looks for sites next to the server.")])),
            Some(Err(e)) => lines.push(Line::from(Span::styled(format!("The scan failed: {e:#}"), Style::new().fg(ERR)))),
            Some(Ok(s)) => {
                for t in &s.current {
                    lines.push(Line::from(vec![dim(format!("{:<14}", t.inbound)), Span::raw(t.sni.clone()), dim(format!("  {}", t.dest))]));
                }
                lines.push(Line::from(""));
                for (i, r) in self.rows.iter().enumerate() {
                    let own = s.self_steal.as_ref().is_some_and(|o| o.dest == r.dest);
                    let hint = if own { "your domain".to_owned() } else { format!("{}   {} ms", r.dest, r.rtt_ms) };
                    lines.push(item(&r.sni, &hint, self.inside && i == self.pick, area.width as usize));
                }
                if self.rows.is_empty() {
                    lines.push(Line::from(dim("No site next to the server passed the checks.")));
                }
                lines.push(Line::from(dim("r scans again")));
            }
        }
        self.draw_job(f, area, lines);
    }

    /// The section's lines, then the last action's result under them.
    fn draw_job(&self, f: &mut Frame, area: Rect, mut lines: Vec<Line<'static>>) {
        let here = self.job_at == self.section();
        if here && (self.job.running() || self.job.done().is_some()) {
            lines.push(Line::from(""));
            lines.push(Line::from(Span::styled(self.job_title.clone(), Style::new().bold())));
        }
        match self.job.done() {
            _ if !here => {}
            _ if self.job.running() => lines.push(Line::from(vec![spinner(self.tick), dim(" working…")])),
            Some(Ok(t)) => {
                for l in t.lines() {
                    for w in wrap(l, area.width as usize) {
                        lines.push(Line::from(Span::styled(w, Style::new().fg(OK))));
                    }
                }
            }
            Some(Err(e)) => {
                for w in wrap(e, area.width as usize) {
                    lines.push(Line::from(Span::styled(w, Style::new().fg(ERR))));
                }
            }
            None => {}
        }
        f.render_widget(Paragraph::new(lines), area);
    }

    fn draw_prompt(&self, f: &mut Frame, area: Rect, p: &Prompt) {
        let h = prompt_height(p);
        let r = Rect { y: area.y + area.height.saturating_sub(h), height: h.min(area.height), ..area };
        f.render_widget(Clear, r);
        let block =
            Block::bordered().border_type(BorderType::Rounded).border_style(Style::new().fg(ACCENT)).padding(Padding::horizontal(1));
        let inner = block.inner(r);
        f.render_widget(block, r);
        match p {
            Prompt::Confirm { question, .. } => {
                let lines =
                    vec![Line::from(question.clone().bold()), Line::from(vec!["enter".bold(), dim(" yes   "), "esc".bold(), dim(" no")])];
                f.render_widget(Paragraph::new(lines), inner);
            }
            Prompt::Choose { question, rows, at } => {
                let rows = rows.iter().enumerate().map(|(i, (label, hint, _))| item(label, hint, i == *at, inner.width as usize));
                let lines: Vec<Line> = std::iter::once(Line::from(question.clone().bold())).chain(rows).collect();
                f.render_widget(Paragraph::new(lines), inner);
            }
            Prompt::Text { label, hint, input, .. } => {
                let [l, i, _] = Layout::vertical([Constraint::Length(1), Constraint::Length(3), Constraint::Min(0)]).areas(inner);
                f.render_widget(Paragraph::new(Line::from(vec![label.clone().bold(), dim(format!("   {hint}"))])), l);
                input.draw(f, i, "", true, None);
            }
        }
    }
}

fn prompt_height(p: &Prompt) -> u16 {
    match p {
        Prompt::Confirm { .. } => 4,
        Prompt::Text { .. } => 7,
        Prompt::Choose { rows, .. } => 3 + rows.len() as u16,
    }
}

fn waits_lines(waiting: &str, width: usize) -> Vec<Line<'static>> {
    wrap(&format!("! {waiting}"), width).into_iter().map(|l| Line::from(Span::styled(l, Style::new().fg(WARN)))).collect()
}

/// A line of a list with its indent kept, also where it goes on.
fn list_line(line: &str, width: usize) -> Vec<Line<'static>> {
    let words = line.trim_start();
    let indent = &line[..line.len() - words.len()];
    wrap(words, width.saturating_sub(indent.len())).into_iter().map(|part| Line::from(format!("{indent}{part}"))).collect()
}
