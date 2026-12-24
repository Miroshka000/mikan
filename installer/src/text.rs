//! Text kept to a size, where a cut falls between characters, never inside one, and to what a person sees.

/// The first max bytes of s, cut between characters.
pub fn head(s: &str, max: usize) -> &str {
    if s.len() <= max {
        return s;
    }
    let mut end = max;
    while !s.is_char_boundary(end) {
        end -= 1;
    }
    &s[..end]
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

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_cut_falls_between_characters() {
        assert_eq!(head("ééé", 3), "é");
        assert_eq!(head("ééé", 4), "éé");
        assert_eq!(head("ab", 5), "ab");
        assert_eq!(head("ab", 0), "");
    }

    #[test]
    fn what_is_not_seen_is_left_out() {
        assert_eq!(plain("a\u{1b}[2J\r\n  b\u{202e}c\u{200b}"), "a[2J bc");
    }
}
