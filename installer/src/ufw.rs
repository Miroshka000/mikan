//! The rules `ufw status` prints, one a line: "To  Action  [IN|OUT|FWD]  From". doctor (what
//! is open), the addons' doors on their bridge and the panel's address on a node read them
//! through this one splitter, each for what it needs.

/// A rule line of `ufw status`.
#[derive(Debug, PartialEq, Eq)]
pub struct Line<'a> {
    /// The To column, word by word: ["443/tcp"], or ["172.18.0.1", "45615/tcp", "on", "mikan-addons"].
    pub to: Vec<&'a str>,
    /// ALLOW, LIMIT, DENY or REJECT.
    pub action: &'a str,
    /// IN, OUT or FWD, when ufw printed one.
    pub direction: Option<&'a str>,
    /// The From column, word by word: ["Anywhere"], ["203.0.113.5"], ["Anywhere", "(v6)"].
    pub from: Vec<&'a str>,
}

impl Line<'_> {
    /// Whether it lets in from anywhere: no direction, or IN (not OUT, not FWD).
    pub fn incoming(&self) -> bool {
        self.direction.is_none_or(|d| d == "IN")
    }

    /// Whether its source is anyone ("Anywhere", "Anywhere (v6)").
    pub fn anyone(&self) -> bool {
        self.from.first().is_some_and(|f| f.eq_ignore_ascii_case("anywhere"))
    }
}

/// The rule lines of `ufw status`; its header and its "Status:" line are none.
pub fn rules(status: &str) -> impl Iterator<Item = Line<'_>> {
    status.lines().filter_map(|line| {
        let words: Vec<&str> = line.split_whitespace().collect();
        let at = words.iter().position(|w| matches!(*w, "ALLOW" | "LIMIT" | "DENY" | "REJECT")).filter(|at| *at > 0)?;
        let mut from = &words[at + 1..];
        let direction = from.first().copied().filter(|d| matches!(*d, "IN" | "OUT" | "FWD"));
        if direction.is_some() {
            from = &from[1..];
        }
        Some(Line { to: words[..at].to_vec(), action: words[at], direction, from: from.to_vec() })
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_rule_lines_of_ufw_status() {
        let status = "Status: active\n\nTo                         Action      From\n--                         ------      ----\n\
            443/tcp                    ALLOW IN    Anywhere\n\
            31234/tcp                  ALLOW       203.0.113.5\n\
            172.18.0.1 45615/tcp on mikan-addons ALLOW IN Anywhere\n\
            53                         ALLOW OUT   Anywhere\n\
            443/tcp (v6)               ALLOW IN    Anywhere (v6)\n";
        let lines: Vec<Line> = rules(status).collect();
        assert_eq!(lines.len(), 5);
        assert_eq!(lines[0], Line { to: vec!["443/tcp"], action: "ALLOW", direction: Some("IN"), from: vec!["Anywhere"] });
        assert!(lines[0].incoming() && lines[0].anyone());
        assert_eq!((lines[1].direction, lines[1].anyone()), (None, false));
        assert_eq!(lines[2].to, ["172.18.0.1", "45615/tcp", "on", "mikan-addons"]);
        assert!(!lines[3].incoming());
        assert_eq!(lines[4].from, ["Anywhere", "(v6)"]);
        assert_eq!(rules("Status: inactive\n").count(), 0);
    }
}
