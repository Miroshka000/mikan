//! Which of the addons of protocols 1 and 2 mikan builds itself: they alone go over to v3 by themselves
//! (§16.5, step 2). The panel asks the same of what the plan says they were (v3migrate.OfficialOf).

use crate::addon::Installed;

/// The seven, by id, image and protocol: the lines of testdata/addons-v3/migrate/official-v2.json.
const OFFICIAL: [(&str, &str, u32); 7] = [
    ("cardlink", "ghcr.io/getmikan/adapter-cardlink", 1),
    ("cryptobot", "ghcr.io/getmikan/adapter-cryptobot", 1),
    ("platega", "ghcr.io/getmikan/adapter-platega", 1),
    ("rollypay", "ghcr.io/getmikan/adapter-rollypay", 1),
    ("tribute", "ghcr.io/getmikan/adapter-tribute", 1),
    ("yookassa", "ghcr.io/getmikan/adapter-yookassa", 1),
    ("telegram", "ghcr.io/getmikan/tool-telegram", 2),
];

/// Whether the entry of id in the state is an addon of mikan's own: it comes from the catalog, whose source
/// is empty, and its id, image and protocol are those of one line. Any other is not mikan's code, whatever
/// id it runs under: the admin may have put an image of theirs under an id that became official later.
pub fn is_official(id: &str, entry: &Installed) -> bool {
    // An entry from before protocol 2 names none.
    let asked = (id, entry.image.as_str(), entry.protocol.max(1));
    entry.source.is_empty() && OFFICIAL.contains(&asked)
}

#[cfg(test)]
mod tests {
    use serde::Deserialize;

    use super::*;

    /// The file, which the tests of v3migrate run too.
    #[derive(Deserialize)]
    struct Table {
        official: Vec<Line>,
        cases: Vec<Case>,
    }

    #[derive(Deserialize)]
    struct Line {
        id: String,
        image: String,
        protocol: u32,
    }

    #[derive(Deserialize)]
    struct Case {
        name: String,
        id: String,
        source: String,
        image: String,
        protocol: u32,
        official: bool,
    }

    #[test]
    fn the_official_addons_are_those_of_the_shared_table() {
        let table: Table = serde_json::from_str(include_str!("../../../testdata/addons-v3/migrate/official-v2.json")).unwrap();
        let lines: Vec<_> = table.official.iter().map(|line| (line.id.as_str(), line.image.as_str(), line.protocol)).collect();
        assert_eq!(lines, OFFICIAL);
        assert!(!table.cases.is_empty());
        for Case { name, id, source, image, protocol, official } in table.cases {
            let entry = Installed { source, image, protocol, ..Installed::default() };
            assert_eq!(is_official(&id, &entry), official, "{name}");
        }
    }

    // As this host reads its state from before v3: an entry written before protocol 2 has none.
    #[test]
    fn a_state_from_before_v3_is_read() {
        let state: crate::addon::State =
            serde_json::from_str(include_str!("../../../testdata/addons-v3/migrate/transition/state-v2.json")).unwrap();
        let official: Vec<_> = state.adapters.iter().filter(|(id, entry)| is_official(id, entry)).map(|(id, _)| id.as_str()).collect();
        assert_eq!((official, state.adapters["yookassa"].protocol), (vec!["cryptobot", "telegram", "yookassa"], 0));
    }
}
