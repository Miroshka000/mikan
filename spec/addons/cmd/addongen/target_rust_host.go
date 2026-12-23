package main

import (
	"bytes"
	"fmt"
	"slices"

	addonspec "mikan/spec/addons"
)

// rustHostScalars are the Rust types of the scalars of host.yaml. An address is a string: a bad one
// must cost the host its entry, not the whole state.
var rustHostScalars = map[string]string{
	addonspec.HostString: "String", addonspec.HostBool: "bool", addonspec.HostCount: "u32", addonspec.HostPort: "u16",
	addonspec.HostUID: "u32", addonspec.HostFormat: "u32", addonspec.HostRev: "u64", addonspec.HostEpoch: "u64",
	addonspec.HostUnixMS: "u64", addonspec.HostIID: "String", addonspec.HostSHA256: "String", addonspec.HostDigest: "String",
	addonspec.HostIPv4: "String", addonspec.HostCIDR: "String", addonspec.HostRuntimeType: "RuntimeType",
}

// rustKeywords are the keywords of Rust 2024 a field of the files may be named by; such a field is
// a raw identifier, and serde drops the r#.
var rustKeywords = []string{"abstract", "as", "async", "await", "box", "break", "const", "continue", "do", "dyn", "else", "enum",
	"extern", "false", "final", "fn", "for", "gen", "if", "impl", "in", "let", "loop", "macro", "match", "mod", "move", "mut", "override",
	"priv", "pub", "ref", "return", "static", "struct", "trait", "true", "try", "type", "typeof", "unsafe", "unsized", "use", "virtual",
	"where", "while", "yield"}

// rustDoc starts a line of a doc comment.
const rustDoc = "/// "

// writeRustHost writes the files the host exchanges with the panel, their types, and what every
// container of addons v3 has alike.
func writeRustHost(b *bytes.Buffer, h addonspec.HostFile) error {
	if err := writeRustHostFiles(b, h); err != nil {
		return err
	}
	for _, name := range h.Enums.Keys {
		if err := writeRustHostEnum(b, name, h.Enums.Items[name]); err != nil {
			return fmt.Errorf("enums.%s: %w", name, err)
		}
	}
	b.WriteString("\n/// An optional field that has its zero value is left out of the file.\nfn is_unset<T: Default + PartialEq>(value: &T) -> bool {\n    *value == T::default()\n}\n")
	panel, err := h.TypesOf(addonspec.HostWriterPanel)
	if err != nil {
		return err
	}
	for _, name := range h.Types.Keys {
		if err := writeRustHostType(b, h, name, panel[name]); err != nil {
			return fmt.Errorf("types.%s: %w", name, err)
		}
	}
	return writeRustHostLimits(b, h)
}

// rustConst is one constant of gen.rs with its doc.
type rustConst struct {
	doc, name, typ, value string
}

func writeRustConsts(b *bytes.Buffer, consts []rustConst) {
	for _, c := range consts {
		b.WriteString("\n")
		writeComment(b, rustDoc, c.doc)
		fmt.Fprintf(b, "pub const %s: %s = %s;\n", c.name, c.typ, c.value)
	}
}

// writeRustHostFiles writes where each file lies and how large it may be.
func writeRustHostFiles(b *bytes.Buffer, h addonspec.HostFile) error {
	consts := []rustConst{{"The format every file the host and the panel exchange carries, but state.json (host.yaml, §14.3).",
		"FILE_FORMAT", "u32", fmt.Sprint(h.FileFormat)}}
	for _, name := range h.Files.Keys {
		f := h.Files.Items[name]
		ident, err := rustConstName(name)
		if err != nil {
			return err
		}
		p := hostPathOf(f.Path)
		where, value := "_FILE", p.whole
		if value == "" {
			where, value = "_DIR", p.dir
		}
		lit, err := rustString(value)
		if err != nil {
			return fmt.Errorf("files.%s: %w", name, err)
		}
		doc := fmt.Sprintf("Below addons/ of the panel's data directory: %s. The %s writes it.", f.Doc, f.Writer)
		consts = append(consts, rustConst{doc, ident + where, "&str", lit})
		if p.ext != "" {
			consts = append(consts, rustConst{"What follows the installation's id or the hash in the name of such a file.", ident + "_EXT", "&str", fmt.Sprintf("%q", p.ext)})
		}
		consts = append(consts, rustConst{"A larger file is not read.", ident + "_MAX_BYTES", "u64", fmt.Sprint(f.MaxBytes)})
	}
	writeRustConsts(b, consts)
	return nil
}

func writeRustHostEnum(b *bytes.Buffer, name string, e addonspec.HostEnum) error {
	b.WriteString("\n")
	writeComment(b, rustDoc, e.Doc)
	fmt.Fprintf(b, "#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]\npub enum %s {\n", rustVariantName(name))
	for _, v := range e.Values {
		variant := rustVariantName(v)
		if !rustVariant.MatchString(variant) {
			return fmt.Errorf("value %q makes no Rust variant name", v)
		}
		fmt.Fprintf(b, "    #[serde(rename = %q)]\n    %s,\n", v, variant)
	}
	b.WriteString("}\n")
	return nil
}

// writeRustHostType writes one object. foreign is one the panel writes and the host reads: an
// unknown field in it is refused, as the host, which is never older than the panel, knows all a
// panel writes, and its entries by installation are raw, to be read one by one.
func writeRustHostType(b *bytes.Buffer, h addonspec.HostFile, name string, foreign bool) error {
	t := h.Types.Items[name]
	derive := "Debug, Clone, "
	if ok, err := rustHasDefault(h, name); err != nil {
		return err
	} else if ok {
		derive += "Default, "
	}
	b.WriteString("\n")
	writeComment(b, rustDoc, t.Doc)
	fmt.Fprintf(b, "#[derive(%sPartialEq, Eq, Serialize, Deserialize)]\n", derive)
	if foreign {
		b.WriteString("#[serde(deny_unknown_fields)]\n")
	}
	fmt.Fprintf(b, "pub struct %s {\n", rustVariantName(name))
	for _, field := range t.Fields.Keys {
		f := t.Fields.Items[field]
		ref, err := h.TypeRef(f.Type)
		if err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		typ, doc := rustHostType(ref, f.Optional), f.Doc
		if foreign && hostEntries(ref) {
			typ, doc = "BTreeMap<String, serde_json::Value>", doc+". Each is a "+rustVariantName(ref.Elem.Name)+", to be read on its own"
		}
		writeComment(b, rustIndent+rustDoc, doc)
		if f.Optional {
			b.WriteString(rustIndent + "#[serde(default, skip_serializing_if = \"is_unset\")]\n")
		}
		fmt.Fprintf(b, "%spub %s: %s,\n", rustIndent, rustFieldName(field), typ)
	}
	b.WriteString("}\n")
	return nil
}

func rustFieldName(field string) string {
	if slices.Contains(rustKeywords, field) {
		return "r#" + field
	}
	return field
}

// rustHostType is the Rust type of a field; an optional object or enum is an Option, as it has no
// zero value of its own.
func rustHostType(ref addonspec.HostTypeRef, optional bool) string {
	typ := rustVariantName(ref.Name)
	switch ref.Kind {
	case addonspec.HostKindScalar:
		typ = rustHostScalars[ref.Name]
	case addonspec.HostKindList:
		return "Vec<" + rustHostType(*ref.Elem, false) + ">"
	case addonspec.HostKindMap:
		return "BTreeMap<String, " + rustHostType(*ref.Elem, false) + ">"
	}
	if optional && (ref.Kind != addonspec.HostKindScalar || ref.Name == addonspec.HostRuntimeType) {
		return "Option<" + typ + ">"
	}
	return typ
}

// rustHasDefault says whether every field of a type has a default: an enum has none, and an object
// that must be there has one when its own fields do.
func rustHasDefault(h addonspec.HostFile, name string) (bool, error) {
	for _, field := range h.Types.Items[name].Fields.Keys {
		f := h.Types.Items[name].Fields.Items[field]
		ref, err := h.TypeRef(f.Type)
		if err != nil {
			return false, fmt.Errorf("%s: %w", field, err)
		}
		switch {
		case f.Optional:
		case ref.Kind == addonspec.HostKindEnum, ref.Name == addonspec.HostRuntimeType:
			return false, nil
		case ref.Kind == addonspec.HostKindObject:
			if ok, err := rustHasDefault(h, ref.Name); !ok || err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

// writeRustHostLimits writes the bridge, the credentials' files, the container, the start of a
// build and the health.
func writeRustHostLimits(b *bytes.Buffer, h addonspec.HostFile) error {
	k, n, l := h.Container, h.Network, h.LocalBuild
	u32 := func(doc, name string, v int) rustConst { return rustConst{doc, name, "u32", fmt.Sprint(v)} }
	str := func(doc, name, v string) rustConst { return rustConst{doc, name, "&str", fmt.Sprintf("%q", v)} }
	writeRustConsts(b, []rustConst{
		str("The address of an external process, for the state and the panel (§11.3).", "EXTERNAL_ADDR", h.External.Addr),
		str(h.External.Doc+".", "EXTERNAL_DIGEST_PREFIX", h.External.DigestPrefix),
		str("The bridge of addons v3: the network's and the interface's name (§10.1).", "BRIDGE_NAME", n.Name),
		str("The bridge's subnet unless the server needs another one.", "BRIDGE_SUBNET", n.Subnet),
		{"The prefix length the subnet may have.", "BRIDGE_SUBNET_BITS", "Limit<u8>", fmt.Sprintf("Limit { min: %d, max: %d, default: None }", n.SubnetBits.Min, n.SubnetBits.Max)},
		u32("A container's UID and GID are this and the number of its address in the subnet.", "CONTAINER_UID_BASE", n.UIDBase),
		u32("The UID of the egress proxy, its own for the kernel's rule by UID.", "EGRESS_UID", n.EgressUID),
		str("The credentials' files on the host, a directory an installation, on tmpfs (§5.1).", "CREDENTIALS_HOST_DIR", h.Credentials.HostDir),
		str("The same directory in the container.", "CREDENTIALS_DIR", h.Credentials.Dir),
		str("The file of the bootstrap token.", "BOOTSTRAP_FILE", h.Credentials.Bootstrap),
		str("The file of the bot token, the holder's alone.", "BOT_TOKEN_FILE", h.Credentials.BotToken),
		u32("/tmp of a container, tmpfs, in MiB (§11.1).", "CONTAINER_TMP_MIB", k.TmpMiB),
		u32("The tmpfs over each VOLUME of the image, in MiB, out of the container's memory.", "CONTAINER_VOLUME_MIB", k.VolumeMiB),
		u32("VOLUME paths an image may have.", "CONTAINER_VOLUMES_MAX", k.VolumesMax),
		u32("/dev/shm of a container, in MiB.", "CONTAINER_SHM_MIB", k.ShmMiB),
		u32("Processes and threads of a container.", "CONTAINER_PIDS", k.Pids),
		u32("Open files of a process of a container, the soft and the hard limit.", "CONTAINER_NOFILE", k.NoFile),
		u32("Whom the kernel kills first when the server runs out of memory.", "CONTAINER_OOM_SCORE_ADJ", k.OOMScoreAdj),
		str("net.ipv4.ping_group_range of a container: nobody pings without a raw socket.", "CONTAINER_PING_GROUP_RANGE", k.PingGroupRange),
		u32("One file of a container's log, in MiB.", "CONTAINER_LOG_MIB", k.LogMiB),
		u32("Files of a container's log.", "CONTAINER_LOG_FILES", k.LogFiles),
		u32("Seconds docker stop waits before the kill.", "CONTAINER_STOP_GRACE_SECS", k.StopGraceS),
		u32("The compressed layers of an image together, in MiB.", "IMAGE_MAX_MIB", k.ImageMaxMiB),
		u32("Free disk a pull needs: the compressed layers times this and IMAGE_DISK_SPARE_MIB.", "IMAGE_DISK_FACTOR", k.DiskFactor),
		u32("See IMAGE_DISK_FACTOR, in MiB.", "IMAGE_DISK_SPARE_MIB", k.DiskSpareMiB),
		str("How the name of an image mikan addon build made begins (§2.8); it is run by its ID.", "LOCAL_IMAGE_PREFIX", l.ImagePrefix),
		u32("The local builds on record; the oldest that no installation runs goes first.", "LOCAL_BUILDS_MAX", l.Kept),
		u32("Lines of from of a local build, and as many of external.", "LOCAL_BUILD_LINES_MAX", l.LinesMax),
		u32("One of these lines, in bytes.", "LOCAL_BUILD_LINE_MAX_BYTES", l.LineMaxBytes),
		u32("The files of the directory a local build is made of, together, in MiB.", "BUILD_CONTEXT_MAX_MIB", l.ContextMaxMiB),
		u32("The files, directories and links in it.", "BUILD_CONTEXT_MAX_FILES", l.ContextMaxFiles),
		{"Seconds the host waits for the handshake of a build it started (§11.5).", "HANDSHAKE_WAIT_SECS", "u64", fmt.Sprint(h.Start.HandshakeS)},
		u32("How many times a build is started, each with an epoch of its own, before it has failed.", "START_ATTEMPTS", h.Start.Attempts),
		{"Seconds between two health.json (§12.4).", "HEALTH_PERIOD_SECS", "u64", fmt.Sprint(h.Health.PeriodS)},
		{"The minutes restarts are counted over.", "HEALTH_WINDOW_MINS", "u64", fmt.Sprint(h.Health.WindowMin)},
		{"Minutes after which a health.json says nothing of the present.", "HEALTH_STALE_MINS", "u64", fmt.Sprint(h.Health.StaleMin)},
		u32("Restarts in the window that make a crashloop: the host stops the container.", "CRASHLOOP_RESTARTS", h.Health.CrashloopRestarts),
	})
	return writeRustHostLists(b, k)
}

// writeRustHostLists writes the names a compose service and its environment are held to.
func writeRustHostLists(b *bytes.Buffer, k addonspec.HostContainer) error {
	for _, l := range []struct {
		doc, name string
		values    []string
	}{
		{"The variables of every container (§11.1).", "CONTAINER_ENV", k.Env},
		{"The variables a container gets besides them with bot:holder.", "CONTAINER_HOLDER_ENV", k.HolderEnv},
		{"Every key a service of the compose file may have.", "SERVICE_KEYS", k.ServiceKeys},
	} {
		lits := make([]string, len(l.values))
		for i, v := range l.values {
			lit, err := rustString(v)
			if err != nil {
				return fmt.Errorf("container: %w", err)
			}
			lits[i] = lit
		}
		b.WriteString("\n" + rustDoc + l.doc + "\n")
		b.WriteString(rustItems("pub const "+l.name+": &[&str] =", "&[", "]", false, lits...))
	}
	return nil
}

// writeRustGateway writes the limits of the connections to the gateway's two ports, which the
// host's nftables hold (egress.yaml).
func writeRustGateway(b *bytes.Buffer, g addonspec.EgressGateway) {
	writeRustConsts(b, []rustConst{
		{"Connections one address may have at once to the panel's listener, and as many to the egress proxy (§10.2).", "GATEWAY_CONNS_PER_ADDRESS", "u32", fmt.Sprint(g.ConnsPerAddress)},
		{"New connections a second one address may make to the panel's listener.", "LISTENER_NEW_PER_SEC", "u32", fmt.Sprint(g.ListenerNewPerS)},
		{"How many of them may come at once.", "LISTENER_NEW_BURST", "u32", fmt.Sprint(g.ListenerNewBurst)},
	})
}

// writeRustHostTests writes the test that reads the shared examples into the types above and
// writes them back: the panel's types in Go pass the same ones.
func writeRustHostTests(b *bytes.Buffer, h addonspec.HostFile) {
	b.WriteString(rustHostTestHead)
	for _, name := range h.Files.Keys {
		f := h.Files.Items[name]
		if f.Type == "" {
			continue
		}
		file := fmt.Sprintf("include_str!(\"../../../testdata/addons-v3/host/%s.json\")", name)
		fmt.Fprintf(b, "        reads_and_writes::<%s>(%s);\n", rustVariantName(f.Type), file)
		if f.Writer != addonspec.HostWriterPanel {
			continue
		}
		fields := h.Types.Items[f.Type].Fields
		for _, field := range fields.Keys {
			if ref, err := h.TypeRef(fields.Items[field].Type); err == nil && hostEntries(ref) {
				fmt.Fprintf(b, "        entries_read_and_write::<%s>(%s, %q);\n", rustVariantName(ref.Elem.Name), file, field)
			}
		}
	}
	b.WriteString("    }\n}\n")
}

// rustHostTestHead is the test's helper: state.json has the keys of protocols 1 and 2 as well,
// which its type passes over, so what is written back is held to the example key by key.
const rustHostTestHead = `
#[cfg(test)]
mod tests {
    use super::*;

    fn reads_and_writes<T: Serialize + serde::de::DeserializeOwned>(example: &str) {
        let example: serde_json::Value = serde_json::from_str(example).unwrap();
        let read: T = serde_json::from_value(example.clone()).unwrap();
        let written = serde_json::to_value(&read).unwrap();
        for (key, value) in written.as_object().unwrap() {
            assert_eq!(Some(value), example.get(key), "{key}");
        }
        let mut lost = example.as_object().unwrap().keys().filter(|key| written.get(key).is_none());
        assert!(lost.all(|key| ["adapters", "request", "host_version"].contains(&key.as_str())));
    }

    fn entries_read_and_write<T: Serialize + serde::de::DeserializeOwned>(example: &str, field: &str) {
        let example: serde_json::Value = serde_json::from_str(example).unwrap();
        for (iid, entry) in example[field].as_object().unwrap() {
            let read: T = serde_json::from_value(entry.clone()).unwrap();
            assert_eq!(&serde_json::to_value(&read).unwrap(), entry, "{iid}");
        }
    }

    // The panel reads and writes the same files (internal/panel/addons/v3host).
    #[test]
    fn the_examples_of_the_files_read_and_write() {
`
