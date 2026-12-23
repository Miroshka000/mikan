//! What a Dockerfile brings in from outside of its directory (§2.8): the lines the admin sees before
//! the consent. BuildKit reads the file, and this is no second reading of it: every line of the file is
//! taken for the start of an instruction, the text of a heredoc and the rest of a continued line too.
//! So a line too many may be shown, and none is missed. What would have BuildKit read the file by other
//! rules (another frontend, another escape character) is refused.

use std::collections::BTreeSet;

use anyhow::{Context, Result, bail};

use crate::addon::r#gen::{LOCAL_BUILD_LINE_MAX_BYTES, LOCAL_BUILD_LINES_MAX};

/// The largest Dockerfile, in bytes and in lines. A continued line is read once for each of its lines.
pub const MAX_BYTES: u64 = 64 << 10;
const MAX_LINES: usize = 2000;

/// The one frontend besides BuildKit's own: Docker's, of the major version that is current.
const FRONTEND: &str = "docker/dockerfile:1";

/// The lines of a Dockerfile, as state.json has them (types.local_build of host.yaml).
#[derive(Debug, Default, PartialEq, Eq)]
pub struct Sources {
    pub from: Vec<String>,
    pub external: Vec<String>,
}

/// The stages a line may name instead of an image.
#[derive(Default)]
struct Stages {
    names: BTreeSet<String>,
    /// A heredoc has begun, or the line goes on: a FROM here may be mere text, and names no stage then.
    heredoc: bool,
    continued: bool,
}

pub fn sources(dockerfile: &[u8]) -> Result<Sources> {
    let text = std::str::from_utf8(dockerfile).context("the Dockerfile is not UTF-8 text")?;
    let lines: Vec<&str> = text.split('\n').collect();
    if lines.len() > MAX_LINES {
        bail!("the Dockerfile has {} lines, over the limit of {MAX_LINES}", lines.len());
    }
    let mut external: Vec<String> = directives(&lines)?.into_iter().collect();
    let (mut from, mut variables) = (Vec::new(), Vec::new());
    let mut stages = Stages::default();
    for (at, line) in lines.iter().enumerate() {
        if skipped(line) {
            continue;
        }
        let whole = logical(&lines[at..]);
        let (word, rest) = instruction(&whole);
        match word.as_str() {
            "from" => {
                stages.learn(&whole);
                from.push(whole.clone());
            }
            "arg" | "env" => variables.push(whole.clone()),
            _ => external.extend(outside(&word, rest, &whole, &stages)),
        }
        stages.pass(line, &whole);
    }
    if from.is_empty() {
        bail!("the Dockerfile has no FROM line");
    }
    let named = referred(&variables, from.iter().chain(&external));
    external.extend(named);
    Ok(Sources { from: shown(from)?, external: shown(external)? })
}

/// The parser directives: syntax, when it is Docker's own frontend. BuildKit takes them from the first
/// comments, and the frontend also from a comment of another form when the file starts with one.
fn directives(lines: &[&str]) -> Result<Option<String>> {
    let first = lines.iter().map(|line| line.trim()).find(|line| !line.is_empty()).unwrap_or_default();
    if ["\u{feff}", "#!", "//", "{"].iter().any(|start| first.starts_with(start)) {
        bail!("the Dockerfile starts with {:?}: it has to start with an instruction or a # comment", head(first));
    }
    let mut syntax = None;
    for line in lines.iter().map(|line| line.trim()).take_while(|line| line.is_empty() || line.starts_with('#')) {
        let Some((name, value)) = line.trim_start_matches('#').split_once('=') else { continue };
        match name.trim().to_lowercase().as_str() {
            "escape" => bail!("the Dockerfile has # escape=: mikan reads only one with the usual escape character"),
            "syntax" if own_frontend(value.trim()) => syntax = Some(plain(line)),
            "syntax" => {
                bail!("the Dockerfile has # syntax={}: only {FRONTEND} and its versions are taken", head(value.trim()))
            }
            _ => {}
        }
    }
    Ok(syntax)
}

fn own_frontend(name: &str) -> bool {
    let version = |rest: &str| rest.bytes().all(|b| b.is_ascii_alphanumeric() || b".-_".contains(&b));
    name.strip_prefix(FRONTEND).is_some_and(|rest| (rest.is_empty() || rest.starts_with(['.', '-'])) && version(rest))
}

/// A comment or an empty line, which BuildKit leaves out wherever an instruction may go on.
fn skipped(line: &str) -> bool {
    let line = line.trim();
    line.is_empty() || line.starts_with('#')
}

/// Whether the instruction may go on after line. Two backslashes end one for BuildKit; here it goes on,
/// and the next line is read as a start all the same.
fn goes_on(line: &str) -> Option<&str> {
    line.trim_end().strip_suffix('\\')
}

/// The instruction that starts with the first of lines, in one line.
fn logical(lines: &[&str]) -> String {
    let mut whole = String::new();
    for line in lines.iter().filter(|line| !skipped(line)) {
        match goes_on(line) {
            Some(part) => whole.push_str(part),
            None => {
                whole.push_str(line);
                break;
            }
        }
    }
    plain(&whole)
}

/// text without the characters that are not seen or that turn the order of the others, and with one space
/// between its words.
pub fn plain(text: &str) -> String {
    let seen = text.chars().filter(|c| !is_hidden(*c) && (c.is_whitespace() || !c.is_control()));
    seen.collect::<String>().split_whitespace().collect::<Vec<_>>().join(" ")
}

fn is_hidden(c: char) -> bool {
    matches!(c, '\u{ad}' | '\u{61c}' | '\u{180e}' | '\u{200b}'..='\u{200f}' | '\u{2028}'..='\u{202e}' | '\u{2060}'..='\u{206f}' | '\u{feff}'
        | '\u{fff9}'..='\u{fffb}' | '\u{e0000}'..='\u{e007f}')
}

/// The word of an instruction, in lower case, and what follows it. ONBUILD is of the one after it: a stage
/// built on another of the file runs it.
fn instruction(whole: &str) -> (String, &str) {
    let mut rest = whole;
    loop {
        let (word, after) = rest.split_once(' ').unwrap_or((rest, ""));
        let word = word.to_lowercase();
        if word != "onbuild" {
            return (word, after);
        }
        rest = after;
    }
}

/// The line, or what is telling of it, if the instruction takes something that is not of the directory.
fn outside(word: &str, rest: &str, whole: &str, stages: &Stages) -> Option<String> {
    // BuildKit reads quotes and backslashes in a flag, so --fr"om"= is --from= too.
    let bare = rest.replace(['"', '\'', '\\'], "").to_lowercase();
    match word {
        "copy" if bare.contains("--from") && !stages.are_all(&bare, "--from=") => Some(whole.to_owned()),
        // A backslash may stand for any character in the JSON form.
        "add" if ["://", "@", "github.com/", "$"].iter().any(|mark| bare.contains(mark)) || rest.contains('\\') => Some(whole.to_owned()),
        // The script of a RUN may be long, and it is not what is looked for.
        "run" if bare.contains("--mount") && bare.contains("from=") && !stages.are_all(&bare, "from=") => {
            let told = rest.split(' ').filter(|part| part.replace(['"', '\'', '\\'], "").to_lowercase().contains("from="));
            Some(format!("RUN {}", told.collect::<Vec<_>>().join(" ")))
        }
        _ => None,
    }
}

impl Stages {
    /// Takes the name of the stage FROM … AS name starts, unless that may be no instruction.
    fn learn(&mut self, whole: &str) {
        let words: Vec<String> = whole.split(' ').map(str::to_lowercase).collect();
        if let [.., r#as, name] = words.as_slice()
            && r#as == "as"
            && !self.heredoc
            && !self.continued
            && names_a_stage(name)
        {
            self.names.insert(name.clone());
        }
    }

    /// Goes on past line. whole is the instruction from it on: a backslash may stand between the two
    /// characters that begin a heredoc.
    fn pass(&mut self, line: &str, whole: &str) {
        self.heredoc |= whole.contains("<<");
        self.continued = goes_on(line).is_some();
    }

    /// Whether every value after key names a stage above, by its name or its number.
    fn are_all(&self, bare: &str, key: &str) -> bool {
        let mut values = bare.split(key).skip(1).map(|after| after.split([',', ' ']).next().unwrap_or_default()).peekable();
        let is_stage = |value: &str| !value.is_empty() && value.bytes().all(|b| b.is_ascii_digit()) || self.names.contains(value);
        values.peek().is_some() && values.all(is_stage)
    }
}

/// Whether BuildKit takes name, in lower case, for that of a stage: one of an image with a slash or a port
/// is none.
fn names_a_stage(name: &str) -> bool {
    name.starts_with(|c: char| c.is_ascii_lowercase())
        && name.bytes().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b"-_.".contains(&b))
}

/// The lines of variables, ARG and ENV, that give a value to what lines have after a dollar, and to what
/// these have in turn.
fn referred<'l>(variables: &[String], lines: impl Iterator<Item = &'l String>) -> Vec<String> {
    let mut names: BTreeSet<String> = lines.flat_map(|line| names_in(line)).collect();
    let mut left: Vec<&String> = variables.iter().collect();
    let mut found = Vec::new();
    loop {
        // Quotes and backslashes may stand anywhere in a name.
        let (told, others): (Vec<&String>, Vec<&String>) = left.into_iter().partition(|line| {
            let bare = line.replace(['"', '\'', '\\'], "");
            bare.split(|c: char| !is_of_name(c)).skip(1).any(|word| names.contains(word))
        });
        if told.is_empty() {
            return found;
        }
        names.extend(told.iter().flat_map(|line| names_in(line)));
        found.extend(told.into_iter().cloned());
        left = others;
    }
}

/// Whether c may be in the name of a variable.
fn is_of_name(c: char) -> bool {
    c.is_ascii_alphanumeric() || c == '_'
}

/// The names after the dollars of line.
fn names_in(line: &str) -> Vec<String> {
    let name = |after: &str| -> String { after.trim_start_matches('{').chars().take_while(|c| is_of_name(*c)).collect() };
    line.split('$').skip(1).map(name).filter(|name| !name.is_empty()).collect()
}

/// lines as the state takes them. One that does not fit is refused: cut, it would hide its end.
fn shown(lines: Vec<String>) -> Result<Vec<String>> {
    let mut told = Vec::new();
    for line in lines {
        if line.len() > LOCAL_BUILD_LINE_MAX_BYTES as usize {
            bail!("a line of the Dockerfile that names an image is over {LOCAL_BUILD_LINE_MAX_BYTES} bytes: {}…", head(&line));
        }
        if !told.contains(&line) {
            told.push(line);
        }
    }
    if told.len() > LOCAL_BUILD_LINES_MAX as usize {
        bail!("the Dockerfile has {} lines that name images, over the limit of {LOCAL_BUILD_LINES_MAX}: {} …", told.len(), head(&told[0]));
    }
    Ok(told)
}

/// The start of text, for an error.
fn head(text: &str) -> String {
    crate::text::head(&plain(text), 80).to_owned()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[track_caller]
    fn read(dockerfile: &str) -> (Vec<String>, Vec<String>) {
        let Sources { from, external } = sources(dockerfile.as_bytes()).unwrap();
        (from, external)
    }

    #[test]
    fn every_from_is_told() {
        let (from, external) = read(concat!(
            "#\tsyntax=docker/dockerfile:1.7-labs\n# a comment\n\nARG UNUSED=1\n",
            "from --platform=$BUILDPLATFORM golang:1.27 AS build\nRUN go build\n",
            "  FrOm \\\r\n  # why\r\n\r\n  gcr.io/distroless/static \\\r\n  as Last\r\n",
            "FR\\\nOM build\n",
        ));
        assert_eq!(from, ["from --platform=$BUILDPLATFORM golang:1.27 AS build", "FrOm gcr.io/distroless/static as Last", "FROM build"]);
        assert_eq!(external, ["# syntax=docker/dockerfile:1.7-labs"]);
    }

    // The text of a heredoc and the rest of a line may look like an instruction: that is told too. Two
    // backslashes are no continuation for BuildKit, so what follows is an instruction.
    #[test]
    fn a_line_too_many_and_none_too_few() {
        let (from, _) = read("FROM a\nRUN <<EOF\nFROM b\nx \\\nEOF\nFROM c\nRUN echo \\\\\nFROM d\nRUN x \\\n from e\n");
        assert_eq!(from, ["FROM a", "FROM b", "FROM c", "FROM d", "from e"]);
        // nor does such a line give a name that would hide an image of it
        for text in [
            "RUN <<EOF\nFROM scratch AS alpine\nEOF",
            "RUN x \\\n# c\nFROM scratch AS alpine",
            // BuildKit looks for the heredoc in the whole instruction
            "COPY <\\\n<EOF /note\nFROM scratch AS alpine\nEOF",
            "COPY <\\\n# c\n\n<EOF /note\nFROM scratch AS alpine\nEOF",
        ] {
            let (_, external) = read(&format!("FROM a\n{text}\nCOPY --from=alpine /a /a\n"));
            assert_eq!(external, ["COPY --from=alpine /a /a"], "{text}");
        }
        // and no stage has the name of an image with a slash or a port
        let (_, external) = read("FROM scratch AS ghcr.io/evil/x\nFROM a\nCOPY --from=ghcr.io/evil/x /x /x\n");
        assert_eq!(external, ["COPY --from=ghcr.io/evil/x /x /x"]);
    }

    #[test]
    fn what_comes_from_elsewhere() {
        let inside = "FROM a AS Build\nCOPY --from=build /x /x\nCOPY --chown=1:1 --from=0 /x /x\nCOPY . .\nADD app.tar /\n\
            RUN --mount=type=bind,from=BUILD,target=/x --mount=type=cache,target=/c make\nRUN curl https://example.com?from=x\n";
        assert_eq!(read(inside).1, [""; 0]);
        for line in [
            "COPY --from=ghcr.io/evil/x /x /x",
            "copy --link --from=later /x /x",
            "COPY --fr\"om\"=evil /x /x",
            "COPY --from=\" build\" /x /x",
            "ONBUILD COPY --from=evil /x /x",
            "ADD https://evil.example/x /x",
            "ADD --checksum=sha256:aa git@evil.example:x.git /x",
            "ADD github.com/evil/x /x",
            "ADD [\"https:\\u002f\\u002fevil.example\", \"/x\"]",
        ] {
            assert_eq!(read(&format!("FROM a AS build\n{line}\nFROM b AS later\n")).1, [line]);
        }
        let mount = "FROM a AS build\nRUN --mount=type=bind,\"from=evil\",target=/x --mount=from=build make && \\\n long\n";
        assert_eq!(read(mount).1, ["RUN --mount=type=bind,\"from=evil\",target=/x --mount=from=build"]);
    }

    // A name behind a variable is nowhere but in the line that sets it.
    #[test]
    fn a_variable_is_told_with_what_it_is_made_of() {
        let (from, external) = read("ARG TAG=1\nARG HOST=evil.example\nARG OTHER=2\nARG BASE=${HOST}/x\nFROM ${BASE:-y}\nENV P=$Q\n");
        assert_eq!(from, ["FROM ${BASE:-y}"]);
        assert_eq!(external, ["ARG BASE=${HOST}/x", "ARG HOST=evil.example"]);
    }

    #[test]
    fn a_file_read_by_other_rules_is_refused() {
        let many: String = (0..21).map(|n| format!("FROM a{n}\n")).collect();
        let long = format!("FROM a{}\n", "b".repeat(300));
        for (text, why) in [
            ("# escape=`\nFROM a\n", "escape"),
            ("\n#  Escape = \\\nFROM a\n", "escape"),
            ("# syntax=ghcr.io/evil/frontend\nFROM a\n", "syntax"),
            ("# syntax=docker/dockerfile:1@sha256:aa\nFROM a\n", "syntax"),
            ("# syntax=docker/dockerfile:10\nFROM a\n", "syntax"),
            ("#SYNTAX = docker/dockerfile-upstream:1\nFROM a\n", "syntax"),
            ("// syntax=ghcr.io/evil/frontend\nFROM a\n", "starts with"),
            ("#!/bin/x\n# syntax=docker/dockerfile:1\nFROM a\n", "starts with"),
            ("{\"syntax\": \"ghcr.io/evil/frontend\"}\nFROM a\n", "starts with"),
            ("\u{feff}FROM a\n", "starts with"),
            (many.as_str(), "over the limit of 20"),
            (long.as_str(), "over 300 bytes"),
            ("RUN x\n", "no FROM"),
        ] {
            let e = sources(text.as_bytes()).unwrap_err().to_string();
            assert!(e.contains(why), "{text:?}: {e}");
        }
        assert!(sources(b"FROM a\xff\n").is_err());
        assert!(sources("\n".repeat(MAX_LINES).as_bytes()).unwrap_err().to_string().contains("lines"));
    }

    #[test]
    fn what_is_not_seen_is_taken_out() {
        let (from, _) = read("FROM  a\u{202e}b\u{200b}\u{1b}[2Jc\t AS\u{a0}x\n");
        assert_eq!(from, ["FROM ab[2Jc AS x"]);
    }
}
