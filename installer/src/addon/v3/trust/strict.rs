//! Strict JSON, by the rules every signed document of trust v3 is read by (§2.3, trust.yaml
//! strict_json): the twin of addontrust.DecodeStrict. The panel and the host must not read one
//! set of bytes two ways, or the admin would approve one manifest and the host run another;
//! testdata/addons-v3/strict-json.json holds both to one verdict.
//!
//! serde_json alone takes more: the last of two equal keys, a struct from an array of its
//! fields' values, a variant from {"container": null}, 128 levels. So the grammar is read in
//! strict/scanner.rs and the types are filled in strict/decoder.rs.

mod decoder;
mod scanner;

use std::fmt;

use serde::Deserialize;
use serde::de::{self, DeserializeOwned, Deserializer, Visitor};

use scanner::Scanner;

type Result<T> = std::result::Result<T, DecodeError>;

/// UTF-8's byte-order mark: a signed document does not start with it.
const BYTE_ORDER_MARK: &[u8] = b"\xef\xbb\xbf";

/// Reads doc, a document of at most limit bytes, into T. It refuses
///   - a document over limit bytes, invalid UTF-8 and a byte-order mark;
///   - anything but one JSON value (RFC 8259) with JSON's whitespace around it, nesting deeper
///     than 64 and a lone surrogate in an escape;
///   - a key twice in an object, also in another case of the ASCII letters A-Z;
///   - in a struct, a key that is no field's name byte for byte;
///   - for an integer, a fraction, an exponent, -0 and a value its type cannot hold;
///   - null anywhere but for an Option, Raw and IgnoredAny.
///
/// The whole document passes the first three rules before any field is read, as in the panel, so
/// both name one fault of a document that has several.
///
/// T is made of structs, enums of plain variants (read from a string), Vec, maps with string
/// keys, Option, newtypes, String, bool, integers, f64, and IgnoredAny and Raw for a value of
/// any type. A type that would loosen the rules, such as one with #[serde(flatten)] or an
/// untagged enum, is filled from no document.
pub fn decode<T: DeserializeOwned>(doc: &[u8], limit: usize) -> Result<T> {
    let doc = check_bytes(doc, limit)?;
    Scanner::new(doc).check_document()?;
    let mut scanner = Scanner::new(doc);
    T::deserialize(&mut scanner).map_err(|e| scanner.locate(e))
}

/// The document as text, unless its size or its bytes are at fault.
fn check_bytes(doc: &[u8], limit: usize) -> Result<&str> {
    if doc.len() > limit {
        return Err(de::Error::custom(format_args!("the document is {} bytes, over its limit of {limit}", doc.len())));
    }
    if doc.starts_with(BYTE_ORDER_MARK) {
        return Err(de::Error::custom("the document starts with a byte-order mark"));
    }
    std::str::from_utf8(doc).map_err(|_| de::Error::custom("the document is not valid UTF-8"))
}

/// A document decode refused. Its text may quote a key or a string of the document whole.
#[derive(Debug)]
pub struct DecodeError {
    /// The JSON pointer (RFC 6901) of the value or member at fault, such as
    /// /permissions/2/limits; empty or None for a fault of the document as a whole.
    pointer: Option<String>,
    /// The rule the document broke.
    reason: String,
}

impl DecodeError {
    /// The JSON pointer of the value or member at fault, "" for the document as a whole.
    pub fn pointer(&self) -> &str {
        self.pointer.as_deref().unwrap_or_default()
    }
}

impl fmt::Display for DecodeError {
    /// The pointer is quoted: its keys come from the document and may hold line breaks or bidi
    /// controls, which must not reach a terminal or a log as they are.
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self.pointer.as_deref() {
            None | Some("") => f.write_str(&self.reason),
            Some(pointer) => write!(f, "at {pointer:?}: {}", self.reason),
        }
    }
}

impl std::error::Error for DecodeError {}

impl de::Error for DecodeError {
    fn custom<T: fmt::Display>(reason: T) -> Self {
        Self { pointer: None, reason: reason.to_string() }
    }

    /// serde's own words hold the variant as the document has it, not quoted.
    fn unknown_variant(variant: &str, expected: &'static [&'static str]) -> Self {
        Self::custom(format_args!("{variant:?} is none of {expected:?}"))
    }
}

/// The name Raw goes by between its Deserialize and the decoder; no type's name has colons.
const RAW: &str = "mikan::strict::Raw";

/// A value of any type as the document writes it: no number is rounded and no escape read. A
/// record that is to be refused on its own is read this way, and decoded once the rest is taken.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Raw(String);

impl Raw {
    /// The value as the document writes it.
    pub fn text(&self) -> &str {
        &self.0
    }

    #[cfg(test)]
    pub fn of(text: &str) -> Self {
        Self(text.to_owned())
    }

    /// Reads the value into its type by the same rules; the pointer of a refusal starts at it.
    pub fn decode<T: DeserializeOwned>(&self) -> Result<T> {
        decode(self.0.as_bytes(), self.0.len())
    }
}

impl<'de> Deserialize<'de> for Raw {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> std::result::Result<Self, D::Error> {
        struct RawText;

        impl Visitor<'_> for RawText {
            type Value = Raw;

            fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
                f.write_str("a value decode reads")
            }

            fn visit_str<E: de::Error>(self, text: &str) -> std::result::Result<Raw, E> {
                Ok(Raw(text.to_owned()))
            }
        }

        deserializer.deserialize_newtype_struct(RAW, RawText)
    }
}

#[cfg(test)]
mod tests {
    use std::collections::BTreeMap;

    use serde::de::{IgnoredAny, MapAccess, SeqAccess};

    use super::*;
    use crate::addon::r#gen::RuntimeType;

    /// testdata/addons-v3/strict-json.json, which the tests of addontrust run too.
    #[derive(Deserialize)]
    struct StrictVectors {
        targets: BTreeMap<String, serde_json::Value>,
        cases: Vec<StrictCase>,
    }

    #[derive(Deserialize)]
    struct StrictCase {
        name: String,
        target: String,
        max: usize,
        #[serde(default)]
        doc: String,
        #[serde(default)]
        doc_hex: String,
        repeat: Option<Repeat>,
        #[serde(default)]
        error: bool,
        pointer: Option<String>,
    }

    /// The byte of doc at `at` stands there `times` times: a document too long to show.
    #[derive(Deserialize)]
    struct Repeat {
        at: usize,
        times: usize,
    }

    impl StrictCase {
        fn bytes(&self) -> Vec<u8> {
            let mut doc = self.doc.clone().into_bytes();
            if let Some(Repeat { at, times }) = self.repeat {
                doc.splice(at..=at, vec![doc[at]; times]);
            }
            let hex = (0..self.doc_hex.len()).step_by(2);
            doc.extend(hex.map(|i| u8::from_str_radix(&self.doc_hex[i..i + 2], 16).unwrap()));
            doc
        }
    }

    /// The target "sample" of the file.
    #[derive(Debug, Default, PartialEq, Deserialize)]
    #[serde(default)]
    struct Sample {
        format: i64,
        seq: u64,
        r#ref: String,
        ok: bool,
        cpus: f64,
        note: Option<String>,
        tags: Vec<String>,
        names: BTreeMap<String, String>,
        inner: Inner,
        extra: Option<Raw>,
    }

    #[derive(Debug, Default, PartialEq, Deserialize)]
    #[serde(default)]
    struct Inner {
        id: i64,
        name: String,
    }

    fn vectors() -> StrictVectors {
        let v: StrictVectors = serde_json::from_str(include_str!("../../../../../testdata/addons-v3/strict-json.json")).unwrap();
        assert!(!v.cases.is_empty(), "strict-json.json has no cases");
        v
    }

    #[test]
    fn strict_json_vectors() {
        for case in vectors().cases {
            let doc = case.bytes();
            let refused = match case.target.as_str() {
                "any" => decode::<IgnoredAny>(&doc, case.max).err(),
                "sample" => decode::<Sample>(&doc, case.max).err(),
                target => panic!("{}: unknown target {target}", case.name),
            };
            assert_eq!(refused.is_some(), case.error, "{}: {refused:?}", case.name);
            let (Some(refused), Some(pointer)) = (refused, case.pointer) else { continue };
            assert_eq!(refused.pointer.unwrap_or_default(), pointer, "{}: {}", case.name, refused.reason);
        }
    }

    // The file describes the target the panel's tests build too: one name each side reads and the
    // other does not would make the cases say two things.
    #[test]
    fn the_sample_has_the_fields_of_the_file() {
        let v = vectors();
        let described: Vec<&String> = v.targets["sample"].as_object().unwrap().keys().filter(|k| *k != "_comment").collect();
        let every = v.cases.iter().find(|case| case.name == "every field").unwrap();
        let written: BTreeMap<String, Raw> = decode(every.doc.as_bytes(), every.max).unwrap();
        assert_eq!(written.keys().collect::<Vec<_>>(), described);
    }

    #[test]
    fn a_sample_is_read_whole() {
        let doc = r#" {"format":-3,"seq":18446744073709551615,"ref":"acme/h\u00e9llo\ud83d\ude00\n","ok":true,"cpus":0.25,
            "note":null,"tags":["a","\/"],"names":{"ru":"р"},"inner":{"id":7,"name":"x"},"extra":[1.50, {"b" : null}]} "#;
        let sample = Sample {
            format: -3,
            seq: u64::MAX,
            r#ref: "acme/h\u{e9}llo\u{1f600}\n".into(),
            ok: true,
            cpus: 0.25,
            note: None,
            tags: vec!["a".into(), "/".into()],
            names: BTreeMap::from([("ru".into(), "\u{440}".into())]),
            inner: Inner { id: 7, name: "x".into() },
            extra: Some(Raw(r#"[1.50, {"b" : null}]"#.into())),
        };
        assert_eq!(decode::<Sample>(doc.as_bytes(), doc.len()).unwrap(), sample);
    }

    #[derive(Debug, PartialEq, Deserialize)]
    struct Runtime {
        r#type: RuntimeType,
        mem_mb: Option<u32>,
    }

    fn runtime(doc: &str) -> Result<Runtime> {
        decode(doc.as_bytes(), doc.len())
    }

    // serde_json reads both forms: a struct from an array of its fields' values, a variant from an
    // object of its name. The panel reads neither.
    #[test]
    fn a_struct_is_an_object_and_a_variant_a_string() {
        assert_eq!(runtime(r#"{"type":"external"}"#).unwrap(), Runtime { r#type: RuntimeType::External, mem_mb: None });
        for (doc, pointer) in [
            (r#"["external",64]"#, ""),
            (r#"{"type":{"external":null}}"#, "/type"),
            (r#"{"type":["external"]}"#, "/type"),
            (r#"{"type":"External"}"#, "/type"),
            (r#"{"type":0}"#, "/type"),
            (r#"{"type":null}"#, "/type"),
        ] {
            assert_eq!(runtime(doc).unwrap_err().pointer.unwrap_or_default(), pointer, "{doc}");
        }
    }

    #[test]
    fn an_integer_fits_the_type_it_is_read_into() {
        assert_eq!(runtime(r#"{"type":"wasm","mem_mb":4294967295}"#).unwrap().mem_mb, Some(u32::MAX));
        for mem_mb in ["4294967296", "-1", "64.0", "1e2", "-0", "\"64\""] {
            let refused = runtime(&format!(r#"{{"type":"wasm","mem_mb":{mem_mb}}}"#)).unwrap_err();
            assert_eq!(refused.pointer.as_deref(), Some("/mem_mb"), "{mem_mb}: {refused}");
        }
        assert_eq!(decode::<Vec<i8>>(b"[-128,127]", 10).unwrap(), [-128, 127]);
        assert_eq!(decode::<Vec<i8>>(b"[-128,128]", 10).unwrap_err().pointer.as_deref(), Some("/1"));
    }

    #[test]
    fn a_field_the_type_requires_is_missed_at_its_object() {
        let refused = decode::<Vec<Runtime>>(br#"[{"type":"wasm"},{"mem_mb":64}]"#, 64).unwrap_err();
        assert_eq!(refused.to_string(), r#"at "/1": missing field `type`"#);
    }

    // The nearest float, as the panel reads it, whatever the number's length: serde_json rounds
    // twice without its float_roundtrip, and str::parse gives up on an exponent past 65536.
    #[test]
    fn a_float_is_the_nearest_to_the_number() {
        for text in [
            "0.1",
            "0.25",
            "1",
            "-0",
            "123456789012345678901234567890",
            "9007199254740993",
            "9007199254740993.00000000000000000001",
            "51.248178375505404",
            "-93.31137037688033",
            "2.638344616030823e-256",
            "2.2250738585072011e-308",
            "1.7976931348623158e308",
            "4.9406564584124654e-324",
            "2.4703282292062327e-324",
            "2.4703282292062328e-324",
            "1e-400",
            "0e400",
        ] {
            let read: Vec<f64> = decode(format!("[{text}]").as_bytes(), 64).unwrap();
            assert_eq!(read[0].to_bits(), text.parse::<f64>().unwrap().to_bits(), "{text}: {}", read[0]);
        }
        let zeros = |n: usize| "0".repeat(n);
        for (text, value) in [
            (format!("0.{}1e10000", zeros(9_999)), 1.0),
            (format!("0.{}1e700000", zeros(699_999)), 1.0),
            (format!("25{}e-100002", zeros(100_000)), 0.25),
            (format!("1{}e-100000", zeros(10_000)), 0.0),
        ] {
            let read: Vec<f64> = decode(format!("[{text}]").as_bytes(), 1 << 20).unwrap();
            assert_eq!(read[0], value, "{} characters", text.len());
        }
        for text in ["1.7976931348623159e308".into(), "-1e309".into(), "1e99999999999".into(), format!("0.{}1e100000", zeros(9_999))] {
            let refused = decode::<Vec<f64>>(format!("[{text}]").as_bytes(), 1 << 20).unwrap_err();
            assert_eq!(refused.pointer.as_deref(), Some("/0"), "{} characters", text.len());
        }
    }

    // A record of its own type and rules is read apart, so one at fault does not take the
    // document with it.
    #[test]
    fn a_raw_value_is_read_later_by_the_same_rules() {
        let doc = br#"{"a":{"type":"wasm","mem_mb":64 },"b":{"type":"wasm","mem":1},"c":{"type":"wasm", "mem_mb":6.4e1}, "d": 1e400}"#;
        let records: BTreeMap<String, Raw> = decode(doc, doc.len()).unwrap();
        assert_eq!(records["a"], Raw(r#"{"type":"wasm","mem_mb":64 }"#.into()));
        assert_eq!(records["a"].decode::<Runtime>().unwrap(), Runtime { r#type: RuntimeType::Wasm, mem_mb: Some(64) });
        assert_eq!(records["b"].decode::<Runtime>().unwrap_err().to_string(), r#"at "/mem": unknown field"#);
        assert_eq!(records["c"].decode::<Runtime>().unwrap_err().pointer.as_deref(), Some("/mem_mb"));
        assert_eq!(records["d"], Raw("1e400".into()));
        assert!(serde_json::from_str::<Raw>("1").is_err(), "a value nobody has checked");
    }

    #[derive(Debug, Deserialize)]
    struct Flattened {
        #[serde(rename = "ref")]
        _ref: String,
        #[serde(flatten)]
        _inner: Inner,
    }

    #[derive(Debug, PartialEq, Deserialize)]
    #[serde(untagged)]
    enum Untagged {
        Id(i64),
        Name(String),
    }

    // serde would skip a flattened struct's unknown fields, give an untagged enum the first variant
    // that fits and round the numbers of a serde_json::Value: what they read is not what the
    // panel reads, so no such type is filled.
    #[test]
    fn a_type_that_loosens_the_rules_is_not_filled() {
        assert!(decode::<Flattened>(br#"{"ref":"a","id":1}"#, 64).is_err());
        assert!(decode::<Flattened>(br#"{"ref":"a","nope":1}"#, 64).is_err());
        assert!(decode::<Untagged>(b"1", 64).is_err());
        assert!(decode::<serde_json::Value>(b"{}", 64).is_err());
        assert!(decode::<Vec<f32>>(b"[1e300]", 64).is_err());
        assert!(decode::<(i64, i64)>(b"[1,2]", 64).is_err());
        assert!(decode::<BTreeMap<u64, i64>>(br#"{"1":1}"#, 64).is_err());
    }

    /// Reads the first element of an array, or the first member of an object, and stops there.
    #[derive(Debug)]
    struct First<const MEMBER: bool>;

    impl<'de, const MEMBER: bool> Visitor<'de> for First<MEMBER> {
        type Value = Self;

        fn expecting(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.write_str("one item")
        }

        fn visit_seq<A: SeqAccess<'de>>(self, mut elements: A) -> std::result::Result<Self, A::Error> {
            elements.next_element::<IgnoredAny>()?;
            Ok(self)
        }

        fn visit_map<A: MapAccess<'de>>(self, mut members: A) -> std::result::Result<Self, A::Error> {
            members.next_entry::<String, IgnoredAny>()?;
            Ok(self)
        }
    }

    impl<'de, const MEMBER: bool> Deserialize<'de> for First<MEMBER> {
        fn deserialize<D: Deserializer<'de>>(deserializer: D) -> std::result::Result<Self, D::Error> {
            if MEMBER { deserializer.deserialize_map(Self) } else { deserializer.deserialize_seq(Self) }
        }
    }

    // What follows would be read as items of the array or the object around it.
    #[test]
    fn a_type_that_stops_halfway_is_not_filled() {
        for doc in ["[[1],2]", "[[1,2]]"] {
            assert!(decode::<Vec<First<false>>>(doc.as_bytes(), 64).is_err(), "{doc}");
        }
        for doc in [r#"{"a":{"b":1}}"#, r#"{"a":{"b":1,"c":2}}"#, r#"{"a":{"b":1,"c":{"d":2}}}"#] {
            assert!(decode::<BTreeMap<String, First<true>>>(doc.as_bytes(), 64).is_err(), "{doc}");
        }
    }

    // Keys and strings of a document may hold line breaks, escape sequences of a terminal and
    // bidi controls: none reaches a log as it is.
    #[test]
    fn an_error_quotes_the_text_of_the_document() {
        let refused = |doc: &str| runtime(doc).unwrap_err().to_string();
        assert_eq!(refused("{\"a\u{202e}/\\n\\u001b[2J\":1}"), r#"at "/a\u{202e}~1\n\u{1b}[2J": unknown field"#);
        assert_eq!(refused(r#"{"type":"\u001b[2J"}"#), r#"at "/type": "\u{1b}[2J" is none of ["container", "external", "wasm"]"#);
        assert_eq!(refused(r#"{"x\u001b":1,"X\u001b":2}"#), r#"at "/X\u{1b}": the key repeats "x\u{1b}" in another case"#);
        assert_eq!(refused("[1\u{9b}]"), "at \"/0\": the value runs into '\\u{9b}'");
        assert_eq!(refused("[]x"), "text after the JSON value");
        assert_eq!(refused("\u{feff}{}"), "the document starts with a byte-order mark");
    }
}
