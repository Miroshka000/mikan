package addonspec

import (
	"encoding/json"
	"maps"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// hostExamples are the examples of the files the panel and the host exchange: Go and Rust read
// the same ones into their generated types.
const hostExamples = "../../testdata/addons-v3/host/"

// hostScalarForms are how a string scalar of host.yaml looks; the other scalars are numbers and
// booleans.
var hostScalarForms = map[string]*regexp.Regexp{
	HostString:      regexp.MustCompile(`^[^\x00-\x1f]+$`),
	HostIID:         regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`),
	HostSHA256:      regexp.MustCompile(`^[0-9a-f]{64}$`),
	HostDigest:      regexp.MustCompile(`^sha256:[0-9a-f]{64}$`),
	HostIPv4:        regexp.MustCompile(`^[0-9]+(\.[0-9]+){3}$`),
	HostCIDR:        regexp.MustCompile(`^[0-9]+(\.[0-9]+){3}/[0-9]+$`),
	HostRuntimeType: regexp.MustCompile(`^(container|external)$`),
}

// hostFieldName is a field's name in the JSON of the files.
var hostFieldName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Every file has one writer, a sound path of its own and a type that is there; its limit holds
// the largest file the contract knows.
func TestHostFiles(t *testing.T) {
	c := load(t)
	paths := map[string]string{}
	for _, name := range c.Host.Files.Keys {
		f, w := c.Host.Files.Items[name], "host.yaml files."+name
		plain := strings.NewReplacer("<iid>", "x", "<sha256>", "x").Replace(f.Path)
		if plain != path.Clean(plain) || path.IsAbs(plain) || strings.HasPrefix(plain, "..") || strings.ContainsAny(plain, `<>\`) {
			t.Errorf("%s: path %q", w, f.Path)
		}
		if prev, dup := paths[f.Path]; dup {
			t.Errorf("%s: the path is %s's too", w, prev)
		}
		paths[f.Path] = name
		if f.Writer != HostWriterPanel && f.Writer != HostWriterHost {
			t.Errorf("%s: writer %q", w, f.Writer)
		}
		if _, ok := c.Host.Types.Get(f.Type); f.Type != "" && !ok {
			t.Errorf("%s: type %q is not in types", w, f.Type)
		}
		if f.MaxBytes <= 0 || f.Doc == "" {
			t.Errorf("%s: max_bytes %d, doc %q", w, f.MaxBytes, f.Doc)
		}
	}
	if got, want := c.Host.Files.Items["manifest"].MaxBytes, c.Trust.Documents.Items["manifest"].MaxBytes; got != want {
		t.Errorf("host.yaml files.manifest: max_bytes %d, trust.yaml has %d", got, want)
	}
	largest := 0
	for _, d := range c.Trust.Documents.Items {
		largest = max(largest, d.MaxBytes)
	}
	if got := c.Host.Files.Items["doc"].MaxBytes; got != largest {
		t.Errorf("host.yaml files.doc: max_bytes %d, the largest document of trust.yaml is %d", got, largest)
	}
}

// Every type and every enum is of some file, their fields' types are there, and a type has one
// writer: the host refuses an unknown field in the panel's types alone.
func TestHostTypes(t *testing.T) {
	f := load(t).Host
	panel, err := f.TypesOf(HostWriterPanel)
	if err != nil {
		t.Fatal(err)
	}
	host, err := f.TypesOf(HostWriterHost)
	if err != nil {
		t.Fatal(err)
	}
	enums := map[string]bool{}
	for _, name := range f.Types.Keys {
		typ, w := f.Types.Items[name], "host.yaml types."+name
		if panel[name] == host[name] {
			t.Errorf("%s: written by the panel %t, by the host %t; want one of the two", w, panel[name], host[name])
		}
		if typ.Doc == "" || len(typ.Fields.Keys) == 0 {
			t.Errorf("%s: no doc or no fields", w)
		}
		for _, field := range typ.Fields.Keys {
			fd := typ.Fields.Items[field]
			ref, err := f.TypeRef(fd.Type)
			if err != nil || !hostFieldName.MatchString(field) || fd.Doc == "" {
				t.Errorf("%s.%s: name, doc or type: %v", w, field, err)
				continue
			}
			if ref.Kind == HostKindEnum {
				enums[ref.Name] = true
			}
			if fd.Type == HostFormat && (fd.Optional || typ.Fields.Keys[0] != field) {
				t.Errorf("%s: format comes first and is required", w)
			}
		}
	}
	for _, name := range f.Enums.Keys {
		if e := f.Enums.Items[name]; !enums[name] || e.Doc == "" || len(e.Values) == 0 {
			t.Errorf("host.yaml enums.%s: no field has it, or no doc or values", name)
		}
	}
}

// Every file of a type but the state, whose other keys are of protocols 1 and 2, says its format.
func TestHostFilesHaveAFormat(t *testing.T) {
	f := load(t).Host
	if f.FileFormat != 1 {
		t.Errorf("host.yaml file_format %d: 3.x only adds to the files, so the format stays", f.FileFormat)
	}
	for _, name := range f.Files.Keys {
		file := f.Files.Items[name]
		if file.Type == "" || name == "state" {
			continue
		}
		if field, ok := f.Types.Items[file.Type].Fields.Get("format"); !ok || field.Type != HostFormat {
			t.Errorf("host.yaml files.%s: type %s has no format", name, file.Type)
		}
	}
}

// The closed lists: the panel, the host and the admin's card read a value by its name.
func TestHostEnums(t *testing.T) {
	c := load(t)
	for name, want := range map[string][]string{
		"tier":        without(c.Points.Tiers, "core"),
		"source_kind": {"catalog", "registry", "source", "local"},
		"status":      {"starting", "running", "stopped", "crashloop", "failed"},
		"outcome":     {"done", "failed", "refused"},
		"stopped_by":  {"panel", "cli", "health"},
		"v3_off_code": {"no_nft", "no_nf_tables", "no_bridge_family", "no_seccomp", "no_systemd"},
	} {
		if e, _ := c.Host.Enums.Get(name); !slices.Equal(e.Values, want) {
			t.Errorf("host.yaml enums.%s %v, want %v", name, e.Values, want)
		}
	}
}

func TestHostTypeRefRefuses(t *testing.T) {
	f := load(t).Host
	for _, name := range []string{"", "text", "list<text>", "list<iid", "map<list<iid>>", "list<map<stop>>", "list<>"} {
		if ref, err := f.TypeRef(name); err == nil {
			t.Errorf("%q read as %+v", name, ref)
		}
	}
	ref, err := f.TypeRef("map<want_install>")
	if err != nil || ref.Kind != HostKindMap || ref.Elem.Kind != HostKindObject || ref.Elem.Name != "want_install" {
		t.Errorf("map<want_install> read as %+v (%v)", ref, err)
	}
}

// The codes of an outcome have both texts and none is a code of errors.yaml: last.code carries
// those too, for the chain of trust, and one name would then mean two things.
func TestHostOutcomeCodes(t *testing.T) {
	c := load(t)
	for _, code := range c.Host.OutcomeCodes.Keys {
		text := c.Host.OutcomeCodes.Items[code]
		if !errorValueName.MatchString(code) || text["ru"] == "" || text["en"] == "" {
			t.Errorf("host.yaml outcome_codes.%s: a name and ru and en", code)
		}
		if _, clash := c.Errors.Errors.Get(code); clash {
			t.Errorf("host.yaml outcome_codes.%s is a code of errors.yaml too", code)
		}
	}
}

// The UIDs no distribution and no systemd gives to anybody (systemd's UIDS-GIDS). Below them are the
// users of systemd-homed and its greeters, above them its DynamicUser up to 65519, the proxy's own
// 65533 and nobody. An unprivileged LXC container has no UID past 65535 at all.
const (
	freeUIDMin = 60706
	freeUIDMax = 61183
)

// The bridge, its addresses and the UIDs: the interface's name fits the kernel's 15 bytes, and the
// largest subnet's UIDs are nobody else's, on every server there may be.
func TestHostNetwork(t *testing.T) {
	n := load(t).Host.Network
	if len(n.Name) == 0 || len(n.Name) > 15 {
		t.Errorf("network.name %q: want 1 to 15 bytes", n.Name)
	}
	subnet, err := netip.ParsePrefix(n.Subnet)
	if err != nil || subnet != subnet.Masked() || !subnet.Addr().Is4() || !subnet.Addr().IsPrivate() {
		t.Fatalf("network.subnet %q: want a private IPv4 network (%v)", n.Subnet, err)
	}
	if n.SubnetBits.Min != 24 || n.SubnetBits.Max != 28 || subnet.Bits() < n.SubnetBits.Min || subnet.Bits() > n.SubnetBits.Max {
		t.Errorf("network.subnet_bits %+v with the subnet %s", n.SubnetBits, subnet)
	}
	lastUID := n.UIDBase + 1<<(32-n.SubnetBits.Min) - 1
	if n.UIDBase < freeUIDMin || lastUID > freeUIDMax {
		t.Errorf("network: uid_base %d up to %d, want them within %d-%d", n.UIDBase, lastUID, freeUIDMin, freeUIDMax)
	}
	if n.EgressUID != 65533 {
		t.Errorf("network: egress_uid %d, want 65533", n.EgressUID)
	}
}

// The container is the one of §11.1, and its compose service has no key that would open it.
func TestHostContainer(t *testing.T) {
	h := load(t).Host
	k := h.Container
	if k.TmpMiB != 16 || k.Pids != 64 || k.LogFiles != 2 || k.LogMiB != 5 || k.NoFile <= 0 || k.ShmMiB <= 0 || k.VolumeMiB <= 0 || k.VolumesMax <= 0 {
		t.Errorf("container %+v: §11.1 has /tmp of 16 MiB, 64 processes and logs of 2 by 5 MiB", k)
	}
	if k.ImageMaxMiB <= 0 || k.DiskFactor < 1 || k.DiskSpareMiB <= 0 || k.StopGraceS <= 0 {
		t.Errorf("container: limits of the image, the disk or the stop %+v", k)
	}
	for _, key := range []string{"network_mode", "ports", "cap_add", "privileged", "devices", "volumes_from", "pid", "ipc", "env_file"} {
		if slices.Contains(k.ServiceKeys, key) {
			t.Errorf("container.service_keys: %s", key)
		}
	}
	for _, key := range []string{"user", "cap_drop", "security_opt", "read_only", "pull_policy", "mem_limit", "memswap_limit", "cpus", "pids_limit", "ulimits", "dns"} {
		if !slices.Contains(k.ServiceKeys, key) {
			t.Errorf("container.service_keys: no %s", key)
		}
	}
	env := slices.Concat(k.Env, k.HolderEnv)
	if slices.Contains(env, "HTTP_PROXY") || !slices.Contains(k.HolderEnv, "MIKAN_BOT_API") || len(slices.Compact(slices.Sorted(slices.Values(env)))) != len(env) {
		t.Errorf("container: env %v, holder_env %v", k.Env, k.HolderEnv)
	}
	if b := h.LocalBuild; b != (HostLocalBuild{"mikan-local/", 32, 20, 300, 200, 20000}) {
		t.Errorf("local_build %+v", b)
	}
	// The builds are of one file with the installations: the lines of all of them, escaped, leave these room.
	if b, limit := h.LocalBuild, h.Files.Items["state"].MaxBytes; b.Kept*2*b.LinesMax*b.LineMaxBytes*2 > limit*3/4 {
		t.Errorf("local_build %+v: the lines may take over three quarters of the state's %d bytes", b, limit)
	}
	if got, want := h.Files.Items["built"].MaxBytes, h.Files.Items["manifest"].MaxBytes; got != want {
		t.Errorf("host.yaml files.built: max_bytes %d, a manifest has %d", got, want)
	}
	if h.Start.HandshakeS != 60 || h.Start.Attempts != 2 {
		t.Errorf("start %+v: §16.5 waits 60 s and starts a build once more", h.Start)
	}
	if h.Health.CrashloopRestarts != 5 || h.Health.WindowMin != 10 || h.Health.DegradedRestarts >= h.Health.CrashloopRestarts || h.Health.StaleMin*60 <= h.Health.PeriodS {
		t.Errorf("health %+v: §12.4 calls 5 restarts in 10 minutes a crashloop", h.Health)
	}
	if h.External.Addr != "127.0.0.1" || h.External.DigestPrefix != "sha256:" {
		t.Errorf("external %+v", h.External)
	}
}

// Each example is a file of the contract as its writer writes it: every required field, no
// unknown one, each value in its form; and together they show every field and every value of the
// enums, so the types generated for Go and Rust are read against all of them.
func TestHostExamplesFollowTheContract(t *testing.T) {
	c := load(t)
	seen := map[string]bool{}
	for _, name := range c.Host.Files.Keys {
		file := c.Host.Files.Items[name]
		if file.Type == "" {
			continue
		}
		raw := readFile(t, hostExamples+name+".json")
		if len(raw) > file.MaxBytes {
			t.Errorf("%s.json: %d bytes, over max_bytes", name, len(raw))
		}
		v, err := decodeJSON(raw)
		if err != nil {
			t.Fatalf("%s.json: %v", name, err)
		}
		checker := hostChecker{file: c.Host, seen: seen, open: name == "state"}
		checker.object(t, name+".json", file.Type, v)
	}
	// The states of servers without addons v3, one for each reason: no state has it beside the other keys.
	off, err := decodeJSON(readFile(t, hostExamples+"state-off.json"))
	if err != nil {
		t.Fatalf("state-off.json: %v", err)
	}
	for _, state := range off.([]any) {
		hostChecker{file: c.Host, seen: seen, open: true}.object(t, "state-off.json", c.Host.Files.Items["state"].Type, state)
	}
	for _, name := range c.Host.Types.Keys {
		for _, field := range c.Host.Types.Items[name].Fields.Keys {
			if !seen[name+"."+field] {
				t.Errorf("no example has %s.%s", name, field)
			}
		}
	}
	for _, name := range c.Host.Enums.Keys {
		for _, v := range c.Host.Enums.Items[name].Values {
			if !seen[name+"="+v] {
				t.Errorf("no example has the %s %s", name, v)
			}
		}
	}
}

// hostChecker holds decoded JSON to the types of host.yaml. open lets the outermost object have
// keys the type does not name: state.json has those of protocols 1 and 2.
type hostChecker struct {
	file HostFile
	seen map[string]bool
	open bool
}

func (k hostChecker) object(t *testing.T, at, name string, v any) {
	t.Helper()
	obj, ok := v.(map[string]any)
	if !ok {
		t.Errorf("%s: %v is no object", at, v)
		return
	}
	fields := k.file.Types.Items[name].Fields
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		field, known := fields.Get(key)
		if !known {
			if !k.open {
				t.Errorf("%s: %s is no field of %s", at, key, name)
			}
			continue
		}
		k.seen[name+"."+key] = true
		ref, err := k.file.TypeRef(field.Type)
		if err != nil {
			t.Fatal(err)
		}
		hostChecker{file: k.file, seen: k.seen}.value(t, at+"/"+key, ref, obj[key])
	}
	for _, key := range fields.Keys {
		if _, has := obj[key]; !has && !fields.Items[key].Optional {
			t.Errorf("%s: no %s", at, key)
		}
	}
}

func (k hostChecker) value(t *testing.T, at string, ref HostTypeRef, v any) {
	t.Helper()
	switch ref.Kind {
	case HostKindObject:
		k.object(t, at, ref.Name, v)
	case HostKindEnum:
		s, _ := v.(string)
		if !slices.Contains(k.file.Enums.Items[ref.Name].Values, s) {
			t.Errorf("%s: %v is no %s", at, v, ref.Name)
		}
		k.seen[ref.Name+"="+s] = true
	case HostKindList:
		items, _ := v.([]any)
		if len(items) == 0 {
			t.Errorf("%s: want a list of some, have %v", at, v)
		}
		for _, item := range items {
			k.value(t, at+"/-", *ref.Elem, item)
		}
	case HostKindMap:
		items, _ := v.(map[string]any)
		if len(items) == 0 {
			t.Errorf("%s: want a map of some, have %v", at, v)
		}
		by := HostIID
		if ref.Elem.Name == "local_build" {
			by = HostDigest
		}
		for key, item := range items {
			k.scalar(t, at, by, key)
			k.value(t, at+"/"+key, *ref.Elem, item)
		}
	default:
		k.scalar(t, at, ref.Name, v)
	}
}

func (k hostChecker) scalar(t *testing.T, at, name string, v any) {
	t.Helper()
	if form, ok := hostScalarForms[name]; ok {
		if s, isString := v.(string); !isString || !form.MatchString(s) {
			t.Errorf("%s: %v is no %s", at, v, name)
		}
		return
	}
	if name == HostBool {
		if _, ok := v.(bool); !ok {
			t.Errorf("%s: %v is no bool", at, v)
		}
		return
	}
	n, isNumber := v.(json.Number)
	i, err := n.Int64()
	if !isNumber || err != nil || i < 0 || name == HostFormat && i != 1 || name == HostUnixMS && i < 1e12 || name == HostPort && (i < 1 || i > 65535) {
		t.Errorf("%s: %v is no %s", at, v, name)
	}
}
