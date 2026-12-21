//! serde's side of the strict reader. It fills a type from a document check_document has passed,
//! so what is left to refuse is a value the type does not take, and a type that would loosen the
//! rules: such a type asks for a method that is not here, and gets nothing read.

use serde::de::value::StringDeserializer;
use serde::de::{DeserializeSeed, Deserializer, Error, IntoDeserializer, MapAccess, SeqAccess, Visitor};
use serde::forward_to_deserialize_any;

use super::scanner::Scanner;
use super::{DecodeError, RAW, Result};

/// The type is at fault, not the document. A flattened struct skips unknown fields, an untagged
/// enum takes the first variant that fits, serde_json::Value rounds numbers and f32 rounds twice;
/// Raw and IgnoredAny take a value of any type as it is.
const UNREADABLE: &str = "strict::decode does not fill this type";

impl<'a> Scanner<'a> {
    /// Refuses a value of another kind than the type takes; null has a reason of its own, as only
    /// an Option takes it.
    fn want(&self, kind: bool, reason: &str) -> Result<()> {
        match self.peek() {
            _ if kind => Ok(()),
            Some(b'n') => Err(self.fail("null where a value is required")),
            _ => Err(self.fail(reason)),
        }
    }

    fn wanted_number(&mut self, reason: &str) -> Result<&'a str> {
        self.want(matches!(self.peek(), Some(b'-' | b'0'..=b'9')), reason)?;
        self.number()
    }

    /// Reads a number that must be an integer, in the range of N.
    fn integer<N: std::str::FromStr>(&mut self) -> Result<N> {
        let text = self.wanted_number("want an integer")?;
        if text.contains(['.', 'e', 'E']) || text == "-0" {
            return Err(self.fail("an integer is written without a fraction, an exponent or a minus zero"));
        }
        text.parse().map_err(|_| self.fail("the integer is out of the range of its type"))
    }

    /// Reads an object into the visitor: a struct by the names of its fields, a map by any keys.
    fn members<V: Visitor<'a>>(&mut self, fields: Option<&'static [&'static str]>, visitor: V) -> Result<V::Value> {
        self.want(self.peek() == Some(b'{'), "want an object")?;
        self.open()?;
        let mut members = Members { scanner: self, fields, first: true, ended: false };
        let value = visitor.visit_map(&mut members)?;
        if !members.ended {
            return Err(self.fail(UNREADABLE));
        }
        Ok(value)
    }
}

impl<'de> Deserializer<'de> for &mut Scanner<'de> {
    type Error = DecodeError;

    fn deserialize_any<V: Visitor<'de>>(self, _visitor: V) -> Result<V::Value> {
        Err(self.fail(UNREADABLE))
    }

    fn deserialize_bool<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        self.want(matches!(self.peek(), Some(b't' | b'f')), "want true or false")?;
        visitor.visit_bool(self.literal()? == "true")
    }

    fn deserialize_i8<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        visitor.visit_i8(self.integer()?)
    }

    fn deserialize_i16<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        visitor.visit_i16(self.integer()?)
    }

    fn deserialize_i32<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        visitor.visit_i32(self.integer()?)
    }

    fn deserialize_i64<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        visitor.visit_i64(self.integer()?)
    }

    fn deserialize_u8<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        visitor.visit_u8(self.integer()?)
    }

    fn deserialize_u16<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        visitor.visit_u16(self.integer()?)
    }

    fn deserialize_u32<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        visitor.visit_u32(self.integer()?)
    }

    fn deserialize_u64<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        visitor.visit_u64(self.integer()?)
    }

    /// serde_json reads an exponent whole and gives the nearest float (its float_roundtrip).
    /// str::parse keeps the first digits of an exponent past 65536, and a long run of zeros shows
    /// it.
    fn deserialize_f64<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        let text = self.wanted_number("want a number")?;
        let number = serde_json::from_str(text).map_err(|_| self.fail("the number is out of the range of a float"))?;
        visitor.visit_f64(number)
    }

    fn deserialize_str<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        self.deserialize_string(visitor)
    }

    fn deserialize_string<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        self.want(self.peek() == Some(b'"'), "want a string")?;
        visitor.visit_string(self.string()?)
    }

    fn deserialize_option<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        if self.peek() != Some(b'n') {
            return visitor.visit_some(self);
        }
        self.literal()?;
        visitor.visit_none()
    }

    fn deserialize_newtype_struct<V: Visitor<'de>>(self, name: &'static str, visitor: V) -> Result<V::Value> {
        if name == RAW {
            return visitor.visit_str(self.check_value()?);
        }
        visitor.visit_newtype_struct(self)
    }

    fn deserialize_seq<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        self.want(self.peek() == Some(b'['), "want an array")?;
        self.open()?;
        let mut elements = Elements { scanner: self, index: 0, ended: false };
        let value = visitor.visit_seq(&mut elements)?;
        if !elements.ended {
            return Err(self.fail(UNREADABLE));
        }
        Ok(value)
    }

    fn deserialize_map<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        self.members(None, visitor)
    }

    fn deserialize_struct<V: Visitor<'de>>(self, _name: &'static str, fields: &'static [&'static str], visitor: V) -> Result<V::Value> {
        self.members(Some(fields), visitor)
    }

    /// A variant is written as the string of its name, so an enum's variants hold no values.
    fn deserialize_enum<V: Visitor<'de>>(self, _name: &'static str, _variants: &'static [&'static str], visitor: V) -> Result<V::Value> {
        self.want(self.peek() == Some(b'"'), "want a string")?;
        visitor.visit_enum(self.string()?.into_deserializer())
    }

    fn deserialize_ignored_any<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        self.check_value()?;
        visitor.visit_unit()
    }

    forward_to_deserialize_any! {
        f32 char bytes byte_buf unit unit_struct tuple tuple_struct identifier
    }
}

/// The elements of the array the scanner is in.
struct Elements<'s, 'de> {
    scanner: &'s mut Scanner<'de>,
    index: usize,
    ended: bool,
}

impl<'de> SeqAccess<'de> for Elements<'_, 'de> {
    type Error = DecodeError;

    fn next_element_seed<T: DeserializeSeed<'de>>(&mut self, seed: T) -> Result<Option<T::Value>> {
        self.ended = self.ended || !self.scanner.next_element(self.index)?;
        if self.ended {
            return Ok(None);
        }
        self.index += 1;
        seed.deserialize(&mut *self.scanner).map(Some).map_err(|e| self.scanner.locate(e))
    }
}

/// The members of the object the scanner is in; fields are the names a struct has.
struct Members<'s, 'de> {
    scanner: &'s mut Scanner<'de>,
    fields: Option<&'static [&'static str]>,
    first: bool,
    ended: bool,
}

impl<'de> MapAccess<'de> for Members<'_, 'de> {
    type Error = DecodeError;

    fn next_key_seed<K: DeserializeSeed<'de>>(&mut self, seed: K) -> Result<Option<K::Value>> {
        let key = if self.ended { None } else { self.scanner.next_member(self.first)? };
        let Some(key) = key else {
            self.ended = true;
            return Ok(None);
        };
        self.first = false;
        let read = match self.fields {
            None => seed.deserialize(MapKey(key)),
            Some(fields) if fields.contains(&key.as_str()) => seed.deserialize(key.into_deserializer()),
            Some(_) => Err(self.scanner.fail("unknown field")),
        };
        read.map(Some).map_err(|e| self.scanner.locate(e))
    }

    fn next_value_seed<V: DeserializeSeed<'de>>(&mut self, seed: V) -> Result<V::Value> {
        seed.deserialize(&mut *self.scanner).map_err(|e| self.scanner.locate(e))
    }
}

/// A map's key: a string or a newtype of one. A struct with a flattened field reads its members
/// as a map and asks for an identifier, which is refused here.
struct MapKey(String);

impl MapKey {
    fn text(self) -> StringDeserializer<DecodeError> {
        self.0.into_deserializer()
    }
}

impl<'de> Deserializer<'de> for MapKey {
    type Error = DecodeError;

    fn deserialize_any<V: Visitor<'de>>(self, _visitor: V) -> Result<V::Value> {
        Err(DecodeError::custom(UNREADABLE))
    }

    fn deserialize_str<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        self.text().deserialize_str(visitor)
    }

    fn deserialize_string<V: Visitor<'de>>(self, visitor: V) -> Result<V::Value> {
        self.text().deserialize_string(visitor)
    }

    fn deserialize_newtype_struct<V: Visitor<'de>>(self, _name: &'static str, visitor: V) -> Result<V::Value> {
        visitor.visit_newtype_struct(self)
    }

    forward_to_deserialize_any! {
        bool i8 i16 i32 i64 u8 u16 u32 u64 f32 f64 char bytes byte_buf option unit unit_struct
        seq tuple tuple_struct map struct enum identifier ignored_any
    }
}
