//! Text kept to a size: a cut falls between characters, never inside one.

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
}
