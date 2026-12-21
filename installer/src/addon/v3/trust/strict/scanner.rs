//! The grammar of RFC 8259 and the rules on top of it: nesting, lone surrogates, repeated keys.

use std::collections::HashMap;

use super::{DecodeError, Result};

/// How deep arrays and objects may nest. The documents of trust v3 nest a few levels; the bound
/// keeps the recursion of a reader finite, and addontrust refuses past the same depth.
const MAX_DEPTH: usize = 64;

/// The JSON words, spelled in lower case only.
const LITERALS: [&str; 3] = ["true", "false", "null"];

/// Reads a document from its first token on. It keeps the path to the value it reads, so a
/// refusal names the value or member at fault; the path is as long as the objects and arrays
/// around that value are deep.
pub(super) struct Scanner<'a> {
    doc: &'a str,
    pos: usize,
    path: Vec<Step>,
}

/// One step of the path: a member of an object by its key, or an element of an array.
enum Step {
    Member(String),
    Element(usize),
}

impl<'a> Scanner<'a> {
    pub(super) fn new(doc: &'a str) -> Self {
        let mut scanner = Self { doc, pos: 0, path: Vec::new() };
        scanner.skip_space();
        scanner
    }

    /// Refuses what is not one value of strict JSON with JSON's whitespace around it, whatever
    /// type it is to be read into.
    pub(super) fn check_document(mut self) -> Result<()> {
        if self.peek().is_none() {
            return Err(self.fail("the document has no JSON value"));
        }
        self.check_value()?;
        self.skip_space();
        if self.peek().is_some() {
            return Err(self.fail("text after the JSON value"));
        }
        Ok(())
    }

    /// Reads one value by the grammar alone and returns its text.
    pub(super) fn check_value(&mut self) -> Result<&'a str> {
        let start = self.pos;
        match self.peek() {
            Some(b'{') => self.check_object()?,
            Some(b'[') => self.check_array()?,
            Some(b'"') => drop(self.string()?),
            Some(b'-' | b'0'..=b'9') => drop(self.number()?),
            _ => drop(self.literal()?),
        }
        Ok(&self.doc[start..self.pos])
    }

    /// Reads an object and refuses a key it already has, also in another case. Only A-Z are
    /// folded: every language folds them alike.
    fn check_object(&mut self) -> Result<()> {
        self.open()?;
        let mut keys = HashMap::new();
        while let Some(key) = self.next_member(keys.is_empty())? {
            if let Some(earlier) = keys.insert(key.to_ascii_lowercase(), key.clone()) {
                return Err(self.fail(if earlier == key {
                    "the key is repeated".to_owned()
                } else {
                    format!("the key repeats {earlier:?} in another case")
                }));
            }
            self.check_value()?;
        }
        Ok(())
    }

    fn check_array(&mut self) -> Result<()> {
        self.open()?;
        let mut index = 0;
        while self.next_element(index)? {
            self.check_value()?;
            index += 1;
        }
        Ok(())
    }

    /// Enters an object or an array at its bracket. The path to it has a step for each object or
    /// array it is in, so it is the deepest allowed while that is below MAX_DEPTH.
    pub(super) fn open(&mut self) -> Result<()> {
        if self.path.len() >= MAX_DEPTH {
            return Err(self.fail(format!("nested deeper than {MAX_DEPTH}")));
        }
        self.pos += 1;
        self.skip_space();
        Ok(())
    }

    /// Moves to the value of an object's next member and returns its key, None past the last
    /// one; first is the member after the brace.
    pub(super) fn next_member(&mut self, first: bool) -> Result<Option<String>> {
        if !self.next_item(first, b'}', "want , or } after a member")? {
            return Ok(None);
        }
        let key = self.member_key()?;
        self.path.push(Step::Member(key.clone()));
        Ok(Some(key))
    }

    /// Moves to an array's element of this index and says whether there is one.
    pub(super) fn next_element(&mut self, index: usize) -> Result<bool> {
        let found = self.next_item(index == 0, b']', "want , or ] after an element")?;
        if found {
            self.path.push(Step::Element(index));
        }
        Ok(found)
    }

    /// Leaves the item before, unless this is the first, and takes the comma after it or the
    /// closing bracket; false is the bracket.
    fn next_item(&mut self, first: bool, close: u8, want: &str) -> Result<bool> {
        if !first {
            self.path.pop();
            self.skip_space();
        }
        if self.eat(close) {
            return Ok(false);
        }
        if !first {
            if !self.eat(b',') {
                return Err(self.fail(want));
            }
            self.skip_space();
        }
        Ok(true)
    }

    /// Reads a member's key and the colon after it.
    fn member_key(&mut self) -> Result<String> {
        if self.peek() != Some(b'"') {
            return Err(self.fail("want a key in double quotes"));
        }
        let key = self.string()?;
        self.skip_space();
        if !self.eat(b':') {
            return Err(self.fail("want : after a key"));
        }
        self.skip_space();
        Ok(key)
    }

    /// Reads a string at its opening quote and returns its text with the escapes read.
    pub(super) fn string(&mut self) -> Result<String> {
        self.pos += 1;
        let mut text = String::new();
        let mut plain = self.pos;
        loop {
            match self.peek() {
                Some(b'"') => {
                    text.push_str(&self.doc[plain..self.pos]);
                    self.pos += 1;
                    return Ok(text);
                }
                Some(b'\\') => {
                    text.push_str(&self.doc[plain..self.pos]);
                    text.push(self.escape()?);
                    plain = self.pos;
                }
                Some(0..=0x1f) => return Err(self.fail("a control character in a string must be escaped")),
                Some(_) => self.pos += 1,
                None => return Err(self.fail("the string is not closed")),
            }
        }
    }

    /// Reads an escape at its backslash.
    fn escape(&mut self) -> Result<char> {
        let Some(escaped) = self.doc[self.pos + 1..].chars().next() else {
            return Err(self.fail("the string is not closed"));
        };
        let short = match escaped {
            '"' | '\\' | '/' => escaped,
            'b' => '\u{8}',
            'f' => '\u{c}',
            'n' => '\n',
            'r' => '\r',
            't' => '\t',
            'u' => return self.unicode_escape(),
            _ => return Err(self.fail(format!("unknown escape {escaped:?}"))),
        };
        self.pos += 2;
        Ok(short)
    }

    /// Reads \uXXXX, a surrogate pair whole. A lone surrogate is refused, as it is no character:
    /// decoders replace it or refuse it, each its own way.
    fn unicode_escape(&mut self) -> Result<char> {
        let unit = self.hex_escape()?;
        if let Some(c) = char::from_u32(unit.into()) {
            return Ok(c);
        }
        let low = if self.rest().starts_with("\\u") { Some(self.hex_escape()?) } else { None };
        match char::decode_utf16([Some(unit), low].into_iter().flatten()).next() {
            Some(Ok(c)) => Ok(c),
            _ => Err(self.fail("a lone surrogate in an escape")),
        }
    }

    /// Reads \u and four hex digits at the backslash. The digits are checked apart:
    /// from_str_radix takes a plus before them.
    fn hex_escape(&mut self) -> Result<u16> {
        let digits = self.doc.get(self.pos + 2..self.pos + 6).filter(|d| d.bytes().all(|b| b.is_ascii_hexdigit()));
        let Some(unit) = digits.and_then(|d| u16::from_str_radix(d, 16).ok()) else {
            return Err(self.fail("\\u wants four hex digits"));
        };
        self.pos += 6;
        Ok(unit)
    }

    /// Reads a number and returns its text.
    pub(super) fn number(&mut self) -> Result<&'a str> {
        let start = self.pos;
        self.eat(b'-');
        if self.eat(b'0') {
            if matches!(self.peek(), Some(b'0'..=b'9')) {
                return Err(self.fail("a number with a leading zero"));
            }
        } else if !self.skip_digits() {
            return Err(self.fail("a number wants digits"));
        }
        if self.eat(b'.') && !self.skip_digits() {
            return Err(self.fail("a number wants digits after its point"));
        }
        if self.eat(b'e') || self.eat(b'E') {
            if !self.eat(b'+') {
                self.eat(b'-');
            }
            if !self.skip_digits() {
                return Err(self.fail("a number wants digits in its exponent"));
            }
        }
        self.end_token(start)
    }

    /// Skips decimal digits and says whether there was one.
    fn skip_digits(&mut self) -> bool {
        let start = self.pos;
        while matches!(self.peek(), Some(b'0'..=b'9')) {
            self.pos += 1;
        }
        self.pos > start
    }

    /// Reads true, false or null.
    pub(super) fn literal(&mut self) -> Result<&'a str> {
        let start = self.pos;
        let Some(word) = LITERALS.into_iter().find(|word| self.rest().starts_with(word)) else {
            return Err(self.fail("want a JSON value"));
        };
        self.pos += word.len();
        self.end_token(start)
    }

    /// The number or word read from start on; one that runs into more text, such as 0x10 or
    /// truex, is refused.
    fn end_token(&self, start: usize) -> Result<&'a str> {
        match self.rest().chars().next() {
            None | Some(' ' | '\t' | '\r' | '\n' | ',' | ']' | '}') => Ok(&self.doc[start..self.pos]),
            Some(next) => Err(self.fail(format!("the value runs into {next:?}"))),
        }
    }

    /// The byte at the scanner, None at the end.
    pub(super) fn peek(&self) -> Option<u8> {
        self.doc.as_bytes().get(self.pos).copied()
    }

    /// The text from the scanner on, which stands at a character's first byte.
    fn rest(&self) -> &'a str {
        &self.doc[self.pos..]
    }

    fn eat(&mut self, byte: u8) -> bool {
        let found = self.peek() == Some(byte);
        self.pos += usize::from(found);
        found
    }

    /// Skips JSON's whitespace: space, tab, CR and LF, nothing else.
    fn skip_space(&mut self) {
        while matches!(self.peek(), Some(b' ' | b'\t' | b'\r' | b'\n')) {
            self.pos += 1;
        }
    }

    /// A refusal at the value the scanner reads.
    pub(super) fn fail(&self, reason: impl Into<String>) -> DecodeError {
        DecodeError { pointer: Some(self.pointer()), reason: reason.into() }
    }

    /// Puts the refusal of the type itself, which knows no place, at the value the scanner reads.
    pub(super) fn locate(&self, refused: DecodeError) -> DecodeError {
        DecodeError { pointer: refused.pointer.or_else(|| Some(self.pointer())), reason: refused.reason }
    }

    /// The JSON pointer (RFC 6901) of the value the scanner reads.
    fn pointer(&self) -> String {
        let step = |step: &Step| match step {
            Step::Member(key) => format!("/{}", key.replace('~', "~0").replace('/', "~1")),
            Step::Element(index) => format!("/{index}"),
        };
        self.path.iter().map(step).collect()
    }
}
