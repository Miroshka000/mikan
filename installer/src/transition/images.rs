//! All of a move that can fail and leave the server as it is (§16.5, step 4), before the first backup: what
//! addons v3 need of the server, the room on its disks, the images of the addons, what each says is in it,
//! and this host's own plan, which is there only once all the rest is.

use std::path::Path;

use anyhow::{Context, Result, bail};

use super::confirm::Crossing;
use super::draft::{Draft, Making};
use super::plan::{self, Basis, Phase};
use super::room::{self, Needs};
use super::{legacy, prepare};
use crate::addon::r#gen::V3OffCode;
use crate::addon::v3::catalog::Build;
use crate::addon::v3::engine::Engine;
use crate::addon::v3::engine::cli::Docker;
use crate::addon::v3::image::{self, RunRef};
use crate::addon::v3::support::{self, Lack};
use crate::ops::Install;
use crate::setup::{self, SelfCheck};
use crate::{DIR, backup, system, text};

/// The archives an update keeps at once: the proof that one can be made, and the one of the stopped panel.
const ARCHIVES: u64 = 2;

/// The most of what an image says of itself that an error repeats.
const SAID_MAX: usize = 100;

/// Has all this server needs for the move to version, as crossing has it, and writes the plan. progress is
/// told what part of the images is ready.
pub fn ready(
    install: &Install,
    version: &str,
    crossing: &Crossing,
    say: &mut dyn FnMut(&str),
    progress: &mut dyn FnMut(f64),
) -> Result<()> {
    let from = install.version();
    let to = Step { crossing, from: from.trim_start_matches('v'), to: version.trim_start_matches('v') };
    ready_on(&mut Here(install), &Docker::default(), Path::new(DIR), &to, say, progress)
}

/// A move, and the versions of mikan it is between.
struct Step<'a> {
    crossing: &'a Crossing,
    from: &'a str,
    to: &'a str,
}

/// What is asked of a server besides its Docker; a test has a server of its own.
trait Server {
    fn lack(&mut self) -> Result<Option<Lack>>;
    fn install_nft(&mut self, say: &mut dyn FnMut(&str)) -> Result<()>;
    /// prepare::rehearse.
    fn rehearse(&mut self, say: &mut dyn FnMut(&str)) -> Result<()>;
    /// The bytes free where mikan keeps its files, None where that is not known.
    fn free(&mut self) -> Option<u64>;
    /// Those so many archives need.
    fn room_for(&mut self, archives: u64) -> u64;
    fn self_check(&mut self, image: &RunRef) -> Result<SelfCheck>;
    /// legacy::subnet.
    fn old_subnet(&mut self) -> Result<Option<String>>;
}

fn ready_on(
    server: &mut dyn Server,
    engine: &dyn Engine,
    root: &Path,
    step: &Step,
    say: &mut dyn FnMut(&str),
    progress: &mut dyn FnMut(f64),
) -> Result<()> {
    // The next try after one that was cut short: the server is no longer what it was before the first.
    let changing = plan::read(root)?.is_some_and(|plan| plan.phase == Some(Phase::Changing));
    let phase = if changing { Phase::Changing } else { Phase::Ready };
    let ready = check(server, engine, root, step.crossing, say, progress).and_then(|()| write_plan(server, root, step, phase));
    if changing { ready } else { ready.context("nothing was changed") }
}

fn check(
    server: &mut dyn Server,
    engine: &dyn Engine,
    root: &Path,
    crossing: &Crossing,
    say: &mut dyn FnMut(&str),
    progress: &mut dyn FnMut(f64),
) -> Result<()> {
    let Crossing { survey, go, .. } = crossing;
    let builds = survey.brings(go.holder);
    support(server, !builds.is_empty(), say)?;
    let mut images = Vec::new();
    let mut layers: u64 = 0;
    for build in builds {
        let (image, bytes) = find(engine, root, build).with_context(|| name(build))?;
        layers = layers.saturating_add(bytes);
        images.push((build, image));
    }
    room::check(engine, root, server.free(), Needs { archives: server.room_for(ARCHIVES), layers })?;
    for (n, (build, image)) in images.iter().enumerate() {
        image::ready(engine, image, &mut || None, say).with_context(|| name(build))?;
        server.self_check(image).and_then(|said| hold_to_manifest(build, &said)).with_context(|| name(build))?;
        progress((n + 1) as f64 / images.len() as f64);
    }
    Ok(())
}

/// Installs the command nft where only that is missing. A server that cannot have addons v3 all the same is
/// updated without them where the move brings none (needed): it has to get the rest of the release.
fn support(server: &mut dyn Server, needed: bool, say: &mut dyn FnMut(&str)) -> Result<()> {
    let mut lack = server.lack()?;
    if lack.as_ref().is_some_and(|lack| lack.code == V3OffCode::NoNft) {
        lack = match server.install_nft(say) {
            Ok(()) => server.lack()?,
            Err(e) => Some(Lack { code: V3OffCode::NoNft, why: format!("{e:#}") }),
        };
    }
    let lack = match lack {
        Some(lack) => Some(lack.why),
        None => server.rehearse(say).err().map(|e| format!("{e:#}")),
    };
    match lack {
        None => Ok(()),
        Some(why) if needed => bail!("addons of this server go over to v3, and none would run on it: {why}"),
        Some(why) => {
            say(&format!("Addons v3 do not run on this server, the update goes on without them: {why}"));
            Ok(())
        }
    }
}

/// What the image of a build goes by on this server, and the bytes there are to pull for it.
fn find(engine: &dyn Engine, root: &Path, build: &Build) -> Result<(RunRef, u64)> {
    let image = image::on_server(engine, root, &image::run_ref(&build.image, &build.digest)?)?;
    let bytes = if engine.image_present(&image)? { 0 } else { image::size(engine, &image)? };
    Ok((image, bytes))
}

/// The digest holds the bytes of the image to the manifest. This holds what is in them to it: an image that
/// was built of another version, or does not run on this server at all, is met here and not in the panel.
fn hold_to_manifest(build: &Build, said: &SelfCheck) -> Result<()> {
    let SelfCheck { r#ref, version, addon_api } = said;
    for (what, said, signed) in
        [("ref", r#ref, &build.r#ref), ("version", version, &build.version), ("addon_api", addon_api, &build.addon_api()?)]
    {
        if said != signed {
            bail!("its image has the {what} {:?}, and its manifest {signed:?}", text::head(said, SAID_MAX));
        }
    }
    Ok(())
}

fn name(build: &Build) -> String {
    format!("{} {}", build.r#ref, build.version)
}

fn write_plan(server: &mut dyn Server, root: &Path, step: &Step, phase: Phase) -> Result<()> {
    let old_subnet = server.old_subnet().context("the network of the addons of before")?;
    let making = Making { basis: Basis::Update, phase, release: step.to, from_release: step.from, old_subnet };
    let Crossing { survey, go, .. } = step.crossing;
    Draft::of(survey, *go, making)?.write(root).context("the plan of the move could not be written")
}

/// The server of these settings.
struct Here<'a>(&'a Install);

impl Server for Here<'_> {
    fn lack(&mut self) -> Result<Option<Lack>> {
        support::check()
    }

    fn install_nft(&mut self, say: &mut dyn FnMut(&str)) -> Result<()> {
        support::install_nft(say)
    }

    fn rehearse(&mut self, say: &mut dyn FnMut(&str)) -> Result<()> {
        prepare::rehearse(&self.0.config, say)
    }

    fn free(&mut self) -> Option<u64> {
        system::disk_free_bytes(Path::new(DIR))
    }

    fn room_for(&mut self, archives: u64) -> u64 {
        backup::room_for(Path::new(DIR), self.0.config.get("MIKAN_DATABASE_URL").is_some(), archives)
    }

    fn self_check(&mut self, image: &RunRef) -> Result<SelfCheck> {
        setup::self_check(&image.to_string())
    }

    fn old_subnet(&mut self) -> Result<Option<String>> {
        legacy::subnet()
    }
}

#[cfg(test)]
mod tests {
    use std::os::unix::fs::symlink;

    use super::super::confirm::{Answer, Go};
    use super::super::draft::tests::catalog;
    use super::super::plan::{Ack, Holder};
    use super::super::survey::tests::{held_by, only, take_with};
    use super::*;
    use crate::addon::v3::catalog::Catalog;
    use crate::addon::v3::engine::fake::FakeEngine;
    use crate::testdir::tmpdir;

    const MIB: u64 = 1 << 20;
    const RANGE: &str = ">=3.0 <4";

    /// What an image says instead of what its manifest has.
    type Odd = fn(SelfCheck) -> Result<SelfCheck>;

    /// A server where all goes as it should, unless a test has it otherwise.
    struct Stand {
        /// What it lacks, before and after nft is installed.
        lacks: Vec<Option<V3OffCode>>,
        no_apt: bool,
        /// Its firewall lets no addon in.
        shut: bool,
        odd: Option<Odd>,
        asked: Vec<String>,
    }

    impl Stand {
        fn new() -> Self {
            Self { lacks: vec![None], no_apt: false, shut: false, odd: None, asked: Vec::new() }
        }
    }

    impl Server for Stand {
        fn lack(&mut self) -> Result<Option<Lack>> {
            let lack = if self.lacks.len() > 1 { self.lacks.remove(0) } else { self.lacks[0] };
            Ok(lack.map(|code| Lack { code, why: "it is an old one".into() }))
        }

        fn install_nft(&mut self, _: &mut dyn FnMut(&str)) -> Result<()> {
            self.asked.push("nft".into());
            if self.no_apt { bail!("there is no apt here") } else { Ok(()) }
        }

        fn rehearse(&mut self, _: &mut dyn FnMut(&str)) -> Result<()> {
            if self.shut { bail!("rules of this server would keep addons from the panel") } else { Ok(()) }
        }

        fn free(&mut self) -> Option<u64> {
            Some(1 << 40)
        }

        fn room_for(&mut self, archives: u64) -> u64 {
            assert_eq!(archives, 2, "the panel is archived once more when it has stopped");
            archives * MIB
        }

        fn self_check(&mut self, image: &RunRef) -> Result<SelfCheck> {
            self.asked.push(format!("self-check {image}"));
            let id = ["cryptobot", "yookassa"].into_iter().find(|id| image.to_string().contains(id)).unwrap();
            let said = SelfCheck { r#ref: format!("getmikan/{id}"), version: "2.0.0".into(), addon_api: RANGE.into() };
            self.odd.map_or(Ok(said.clone()), |odd| odd(said))
        }

        fn old_subnet(&mut self) -> Result<Option<String>> {
            Ok(None)
        }
    }

    /// The example's versions of addons, as the catalog of a server has them.
    fn builds() -> Catalog {
        let manifest = format!(r#"{{"engines":{{"addon-api":"{RANGE}"}}}}"#);
        let listed = catalog();
        let named = |id: &str| {
            let build = listed.newest(&format!("getmikan/{id}"), false).unwrap().clone();
            let manifest_sha256 = crate::release::sha256_hex(manifest.as_bytes());
            Build { image: format!("ghcr.io/getmikan/adapter-{id}"), manifest: manifest.clone().into_bytes(), manifest_sha256, ..build }
        };
        let mut catalog = Catalog::of(["cryptobot", "yookassa"].map(named).into());
        (catalog.index, catalog.timestamp) = (listed.index.clone(), listed.timestamp.clone());
        catalog
    }

    /// The move of a server with these addons.
    fn crossing(ids: &[&str]) -> Crossing {
        let survey = take_with(&only(ids), held_by("gone"), builds());
        let ack = if survey.stops.is_empty() { Ack::None } else { Ack::Flag };
        Crossing { survey, go: Go { ack, holder: Holder::Keep }, answer: Answer::default() }
    }

    /// Where the images of a move are: of 4 MiB each, in the registry.
    fn registry(crossing: &Crossing) -> FakeEngine {
        let images = crossing.survey.brings(Holder::Keep).into_iter().map(|build| image::run_ref(&build.image, &build.digest).unwrap());
        images.fold(FakeEngine::default(), |engine, image| engine.publishing(&image, 4 * MIB, &[]))
    }

    fn run(stand: &mut Stand, engine: &FakeEngine, root: &Path, crossing: &Crossing) -> Result<Vec<String>> {
        let mut said = Vec::new();
        let step = Step { crossing, from: "0.5.3.1", to: "3.0.0" };
        ready_on(stand, engine, root, &step, &mut |line| said.push(line.to_owned()), &mut |_| {})?;
        Ok(said)
    }

    fn refused(stand: &mut Stand, engine: &FakeEngine, crossing: &Crossing) -> String {
        let root = tmpdir("refused");
        let e = format!("{:#}", run(stand, engine, &root, crossing).unwrap_err());
        assert_eq!(plan::read(&root).unwrap(), None, "a plan is there: {e}");
        std::fs::remove_dir_all(&root).unwrap();
        e
    }

    #[test]
    fn every_image_is_here_and_says_what_it_is_before_there_is_a_plan() {
        let root = tmpdir("ready");
        let crossing = crossing(&["cryptobot", "yookassa", "crm"]);
        let images = crossing.survey.brings(Holder::Keep).into_iter().map(|build| format!("{}@{}", build.image, build.digest));
        let [cryptobot, yookassa]: [String; 2] = images.collect::<Vec<_>>().try_into().unwrap();
        let before = root.clone();
        let engine = registry(&crossing).during(move |call| assert_eq!(plan::read(&before).unwrap(), None, "{call}"));
        let mut stand = Stand::new();
        run(&mut stand, &engine, &root, &crossing).unwrap();
        let calls = engine.calls();
        let at = |call: String| calls.iter().position(|made| *made == call).unwrap_or_else(|| panic!("no {call} in {calls:?}"));
        let first_pull = calls.iter().position(|call| call.starts_with("pull")).unwrap();
        assert!(at(format!("manifest_size {yookassa}")) < first_pull, "the sizes of all are known first: {calls:?}");
        assert!(at(format!("pull {cryptobot}")) < at(format!("pull {yookassa}")));
        assert_eq!(stand.asked, [format!("self-check {cryptobot}"), format!("self-check {yookassa}")]);
        let plan = plan::read(&root).unwrap().unwrap();
        assert_eq!((plan.phase, plan.adopt.len(), plan.stop.len()), (Some(Phase::Ready), 2, 1));
        assert_eq!((plan.release.as_str(), plan.from_release.as_str(), plan.basis), ("3.0.0", "0.5.3.1", Basis::Update));

        // What is here is neither sized nor pulled again, and the next try has a plan of its own.
        plan::set_phase(&root, Phase::Changing).unwrap();
        let engine = registry(&crossing).pulled();
        run(&mut Stand::new(), &engine, &root, &crossing).unwrap();
        assert!(!engine.calls().iter().any(|call| call.starts_with("manifest_size") || call.starts_with("pull")), "{:?}", engine.calls());
        let next = plan::read(&root).unwrap().unwrap();
        assert!(next.id != plan.id && next.phase == Some(Phase::Changing), "a try cut short stays one until the server is whole");
        let e = run(&mut Stand { odd: Some(|_| bail!("boom")), ..Stand::new() }, &engine, &root, &crossing).unwrap_err();
        assert!(!format!("{e:#}").contains("nothing was changed"), "{e:#}");
        assert_eq!(plan::read(&root).unwrap(), Some(next));
        std::fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn an_image_that_is_not_what_was_signed_for_stops_the_move() {
        let crossing = crossing(&["yookassa"]);
        let cases: [(Odd, &str); 4] = [
            (|said| Ok(SelfCheck { r#ref: "getmikan/cryptobot".into(), ..said }), r#"its image has the ref "getmikan/cryptobot""#),
            (|said| Ok(SelfCheck { version: "1.9.0\u{1b}".into(), ..said }), r#"its image has the version "1.9.0\u{1b}""#),
            (|said| Ok(SelfCheck { addon_api: ">=3.1 <4".into(), ..said }), r#"its image has the addon_api ">=3.1 <4""#),
            (|_| bail!("the image does not say what is in it"), "the image does not say what is in it"),
        ];
        for (odd, why) in cases {
            let e = refused(&mut Stand { odd: Some(odd), ..Stand::new() }, &registry(&crossing), &crossing);
            assert!(e.starts_with(&format!("nothing was changed: getmikan/yookassa 2.0.0: {why}")), "{e}");
        }
    }

    #[test]
    fn an_image_that_does_not_come_stops_the_move() {
        let crossing = crossing(&["yookassa"]);
        for (engine, why) in [
            (FakeEngine::default(), "getmikan/yookassa 2.0.0: the size of the image is not known: manifest unknown"),
            (registry(&crossing).failing("pull", "denied"), "getmikan/yookassa 2.0.0: denied"),
            (registry(&crossing).with_disk(&[MIB]), "not enough free disk: 1 MiB in the directory of Docker"),
        ] {
            let mut stand = Stand::new();
            let e = refused(&mut stand, &engine, &crossing);
            assert!(e.starts_with(&format!("nothing was changed: {why}")), "{e}");
            assert!(stand.asked.is_empty(), "{:?}", stand.asked);
        }
    }

    // Where nothing goes over the rest of the release is needed whatever the kernel and the firewall are; an
    // addon that would go over runs on as it is, and the panel with it.
    #[test]
    fn a_server_that_cannot_have_addons_v3_keeps_those_that_would_go_over() {
        use V3OffCode::{NoNfTables, NoNft};
        for (lacks, no_apt, shut, asked, off) in [
            (vec![None], false, false, 0, false),
            (vec![Some(NoNft), None], false, false, 1, false),
            (vec![Some(NoNft)], true, false, 1, true),
            (vec![Some(NoNft), Some(NoNfTables)], false, false, 1, true),
            (vec![Some(NoNfTables)], false, false, 0, true),
            (vec![None], false, true, 0, true),
        ] {
            for ids in [&[][..], &["crm"], &["yookassa"]] {
                let mut stand = Stand { lacks: lacks.clone(), no_apt, shut, ..Stand::new() };
                let crossing = crossing(ids);
                let root = tmpdir("lack");
                let went = run(&mut stand, &registry(&crossing), &root, &crossing);
                let what = format!("{lacks:?} {ids:?}, shut: {shut}: {went:?}");
                assert_eq!(stand.asked.iter().filter(|asked| *asked == "nft").count(), asked, "{what}");
                assert_eq!(went.is_ok(), !off || !ids.contains(&"yookassa"), "{what}");
                assert_eq!(plan::read(&root).unwrap().is_some(), went.is_ok(), "{what}");
                match went {
                    Ok(said) => assert_eq!(said.iter().any(|line| line.contains("goes on without them")), off, "{said:?}"),
                    Err(e) => assert!(
                        format!("{e:#}")
                            .starts_with("nothing was changed: addons of this server go over to v3, and none would run on it: "),
                        "{e:#}"
                    ),
                }
                std::fs::remove_dir_all(&root).unwrap();
            }
        }
    }

    #[test]
    fn a_plan_that_cannot_be_written_stops_the_move() {
        let root = tmpdir("no-plan");
        std::fs::create_dir_all(root.join("addons/v3")).unwrap();
        std::fs::create_dir(root.join("elsewhere")).unwrap();
        symlink(root.join("elsewhere"), root.join("addons/v3/plan")).unwrap();
        let e = run(&mut Stand::new(), &FakeEngine::default(), &root, &crossing(&["crm"])).unwrap_err();
        assert!(format!("{e:#}").starts_with("nothing was changed: the plan of the move could not be written: "), "{e:#}");
        assert_eq!(std::fs::read_dir(root.join("elsewhere")).unwrap().count(), 0);
        assert_eq!(plan::read(&root).unwrap(), None);
        std::fs::remove_dir_all(&root).unwrap();
    }
}
