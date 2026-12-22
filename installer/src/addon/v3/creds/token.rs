//! The tokens this host makes for an installation (§5.1). The panel is told the sha256 of each by
//! the state and reads their form in internal/panel/addons/v3auth;
//! testdata/addons-v3/host/tokens.json holds both sides to one form and one hash.

use anyhow::{Context, Result};
use base64::Engine;
use base64::engine::general_purpose::URL_SAFE_NO_PAD;

use crate::addon::r#gen::StateInstall;
use crate::{release, setup};

/// The random bytes of a token, 43 characters of base64url.
const SECRET_LEN: usize = 32;

/// What a bootstrap starts with.
const BOOTSTRAP: &str = "mab_";

/// What a bot token starts with. Frameworks want a number before the colon and take it for the bot's
/// id. aiogram keeps the state of its dialogues by that id, so it is the same in every epoch.
const BOT: &str = "0:mbt_";

/// A token. It has no Debug and no Display: what would print or log one does not compile.
pub struct Token(String);

impl Token {
    fn draw(prefix: &str) -> Result<Self> {
        let mut secret = [0; SECRET_LEN];
        setup::urandom(&mut secret).context("the kernel gave no random bytes for a token")?;
        Ok(Self::of(prefix, &secret))
    }

    fn of(prefix: &str, secret: &[u8; SECRET_LEN]) -> Self {
        Self(format!("{prefix}{}", URL_SAFE_NO_PAD.encode(secret)))
    }

    /// The token text is, if it is the one with this hash.
    pub(super) fn known(text: Vec<u8>, sha256: &str) -> Option<Self> {
        String::from_utf8(text).ok().map(Self).filter(|token| token.sha256() == sha256)
    }

    /// The hash of the whole token in lower-case hex, which the state has instead of it.
    fn sha256(&self) -> String {
        release::sha256_hex(self.as_bytes())
    }

    pub(super) fn as_bytes(&self) -> &[u8] {
        self.0.as_bytes()
    }
}

/// The tokens of an installation for one epoch.
pub struct Tokens {
    /// What it opens its sessions with.
    pub(super) bootstrap: Token,
    /// What it calls the Bot API of the panel with; the holder of the bot alone has one.
    pub(super) bot: Option<Token>,
}

impl Tokens {
    /// New ones, for a new epoch. holder is holder of want.json.
    pub fn draw(holder: bool) -> Result<Self> {
        Ok(Self { bootstrap: Token::draw(BOOTSTRAP)?, bot: holder.then(|| Token::draw(BOT)).transpose()? })
    }

    /// Whether they are those of the bot's holder.
    pub fn of_holder(&self) -> bool {
        self.bot.is_some()
    }

    /// Puts their hashes into the installation's entry of the state.
    pub fn note(&self, entry: &mut StateInstall) {
        entry.bootstrap_sha256 = self.bootstrap.sha256();
        entry.bot_token_sha256 = self.bot.as_ref().map(Token::sha256).unwrap_or_default();
    }
}

#[cfg(test)]
mod tests {
    use std::collections::BTreeSet;

    use serde::Deserialize;

    use super::*;
    use crate::addon::v3::alloc::Place;
    use crate::addon::v3::fixture::container;

    /// testdata/addons-v3/host/tokens.json, which the panel's tests run too.
    #[derive(Deserialize)]
    struct Vectors {
        tokens: Vec<Vector>,
    }

    #[derive(Deserialize)]
    struct Vector {
        name: String,
        kind: String,
        secret: String,
        token: String,
        sha256: String,
    }

    fn bytes(hex: &str) -> [u8; SECRET_LEN] {
        let bytes: Vec<u8> = (0..hex.len()).step_by(2).map(|i| u8::from_str_radix(&hex[i..i + 2], 16).unwrap()).collect();
        bytes.try_into().unwrap()
    }

    #[test]
    fn token_vectors() {
        let vectors: Vectors = serde_json::from_str(include_str!("../../../../../testdata/addons-v3/host/tokens.json")).unwrap();
        let mut kinds = BTreeSet::new();
        for Vector { name, kind, secret, token, sha256 } in vectors.tokens {
            let prefix = match kind.as_str() {
                "bootstrap" => BOOTSTRAP,
                "bot_token" => BOT,
                _ => panic!("{name}: no kind {kind}"),
            };
            let made = Token::of(prefix, &bytes(&secret));
            assert_eq!((made.0.as_str(), made.sha256()), (token.as_str(), sha256), "{kind} of {name}");
            kinds.insert(kind);
        }
        assert_eq!(kinds.len(), 2, "a vector of each kind");
    }

    // Every epoch has tokens of its own; the entry of the state gets their hashes, and those of the
    // last epoch are gone from it, that of the bot token as well.
    #[test]
    fn every_epoch_has_its_own_tokens() {
        let mut entry = container(Place { addr: "172.30.0.2".parse().unwrap(), uid: 60902 }, 1);
        let mut seen = BTreeSet::new();
        for holder in [true, false, true, false] {
            let tokens = Tokens::draw(holder).unwrap();
            assert_eq!(tokens.of_holder(), holder);
            tokens.note(&mut entry);
            let hash = |token: &Token| release::sha256_hex(token.0.as_bytes());
            assert_eq!(entry.bootstrap_sha256, hash(&tokens.bootstrap));
            assert_eq!(entry.bot_token_sha256, tokens.bot.as_ref().map(hash).unwrap_or_default());
            for (token, prefix) in [(Some(tokens.bootstrap), BOOTSTRAP), (tokens.bot, BOT)] {
                let Some(Token(text)) = token else { continue };
                assert!(text.starts_with(prefix) && text.len() == prefix.len() + 43, "{} characters", text.len());
                assert!(seen.insert(text), "a token given twice");
            }
        }
        assert_eq!(seen.len(), 6);
    }

    #[test]
    fn a_text_is_a_token_by_its_hash_alone() {
        let token = Token::of(BOOTSTRAP, &[7; SECRET_LEN]);
        let (text, hash) = (token.as_bytes().to_vec(), token.sha256());
        assert_eq!(Token::known(text.clone(), &hash).unwrap().0.as_bytes(), text);
        for (other, hash) in [
            (text.clone(), ""),
            (text.clone(), &hash.to_uppercase()),
            ([text.as_slice(), b"\n"].concat(), &hash),
            (Vec::new(), &hash),
            (Vec::new(), ""),
            (vec![0xff, 0xfe], &release::sha256_hex(&[0xff, 0xfe])),
        ] {
            assert!(Token::known(other, hash).is_none());
        }
    }
}
