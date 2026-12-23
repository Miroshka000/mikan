package addonspec

import (
	"fmt"
	"slices"
	"strings"
)

// HostFile is host.yaml: the files the panel and the host of addons v3 exchange, the types and
// vocabularies of what is in them, and the limits both sides keep (§14.3).
type HostFile struct {
	Format       int                       `yaml:"format"`
	FileFormat   int                       `yaml:"file_format"` // the format each of Files carries
	Files        Ordered[HostExchangeFile] `yaml:"files"`
	Enums        Ordered[HostEnum]         `yaml:"enums"`
	Types        Ordered[HostType]         `yaml:"types"`
	OutcomeCodes Ordered[Text]             `yaml:"outcome_codes"`
	External     HostExternal              `yaml:"external"`
	Network      HostNetwork               `yaml:"network"`
	Credentials  HostCredentials           `yaml:"credentials"`
	Container    HostContainer             `yaml:"container"`
	LocalBuild   HostLocalBuild            `yaml:"local_build"`
	Start        HostStart                 `yaml:"start"`
	Health       HostHealth                `yaml:"health"`
}

// Writers of a file: the other side only reads it.
const (
	HostWriterPanel = "panel"
	HostWriterHost  = "host"
)

// HostExchangeFile is one file, by its path below addons/ of the panel's data directory. Type is
// the type of the JSON inside, "" for bytes kept as they came.
type HostExchangeFile struct {
	Path     string `yaml:"path"`
	Writer   string `yaml:"writer"`
	Type     string `yaml:"type"`
	MaxBytes int    `yaml:"max_bytes"`
	Doc      string `yaml:"doc"`
}

// HostEnum is a closed list of values.
type HostEnum struct {
	Doc    string   `yaml:"doc"`
	Values []string `yaml:"values"`
}

// HostType is an object of the files, its fields in the order they are written.
type HostType struct {
	Doc    string             `yaml:"doc"`
	Fields Ordered[HostField] `yaml:"fields"`
}

// HostField is a field of an object. An Optional one is left out when it has its zero value and
// reads as that when it is absent.
type HostField struct {
	Type     string `yaml:"type"`
	Optional bool   `yaml:"optional"`
	Doc      string `yaml:"doc"`
}

// Scalar types of a field; the header of types in host.yaml says what each holds.
const (
	HostString      = "string"
	HostBool        = "bool"
	HostCount       = "count"
	HostPort        = "port"
	HostUID         = "uid"
	HostFormat      = "format"
	HostRev         = "rev"
	HostEpoch       = "epoch"
	HostUnixMS      = "unix_ms"
	HostIID         = "iid"
	HostSHA256      = "sha256"
	HostDigest      = "digest"
	HostIPv4        = "ipv4"
	HostCIDR        = "cidr"
	HostRuntimeType = "runtime_type"
)

// HostScalars are every scalar type of a field.
var HostScalars = []string{HostString, HostBool, HostCount, HostPort, HostUID, HostFormat, HostRev, HostEpoch, HostUnixMS,
	HostIID, HostSHA256, HostDigest, HostIPv4, HostCIDR, HostRuntimeType}

// HostTypeKind is what a field's type is made of.
type HostTypeKind int

// Kinds of a field's type: a scalar, a name of enums, a name of types, and a list or a map by iid
// (that of local_build by digest) of one of these.
const (
	HostKindScalar HostTypeKind = iota + 1
	HostKindEnum
	HostKindObject
	HostKindList
	HostKindMap
)

// HostTypeRef is a field's type read: its kind, the name of a scalar, an enum or an object, and
// the type of the elements of a list or a map.
type HostTypeRef struct {
	Kind HostTypeKind
	Name string
	Elem *HostTypeRef
}

// TypeRef reads a field's type; a name that is no scalar, enum or type is an error, and so is a
// list or a map of a list or a map, which no file has.
func (f HostFile) TypeRef(name string) (HostTypeRef, error) {
	for prefix, kind := range map[string]HostTypeKind{"list<": HostKindList, "map<": HostKindMap} {
		inner, ok := strings.CutPrefix(name, prefix)
		if !ok {
			continue
		}
		inner, closed := strings.CutSuffix(inner, ">")
		elem, err := f.TypeRef(inner)
		if err != nil || !closed || elem.Elem != nil {
			return HostTypeRef{}, fmt.Errorf("type %q: want a scalar, an enum or a type inside", name)
		}
		return HostTypeRef{Kind: kind, Elem: &elem}, nil
	}
	if slices.Contains(HostScalars, name) {
		return HostTypeRef{Kind: HostKindScalar, Name: name}, nil
	}
	if _, ok := f.Enums.Get(name); ok {
		return HostTypeRef{Kind: HostKindEnum, Name: name}, nil
	}
	if _, ok := f.Types.Get(name); ok {
		return HostTypeRef{Kind: HostKindObject, Name: name}, nil
	}
	return HostTypeRef{}, fmt.Errorf("type %q is no scalar, enum or type of host.yaml", name)
}

// TypesOf are the types a writer's files are made of, by name: those of the files and all their
// fields lead to. The host refuses an unknown field in one of the panel's.
func (f HostFile) TypesOf(writer string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, name := range f.Files.Keys {
		file := f.Files.Items[name]
		if file.Writer != writer || file.Type == "" {
			continue
		}
		if err := f.addType(out, file.Type); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return out, nil
}

// addType adds a type and every type its fields lead to.
func (f HostFile) addType(out map[string]bool, name string) error {
	t, ok := f.Types.Get(name)
	if !ok {
		return fmt.Errorf("type %q is not in types", name)
	}
	if out[name] {
		return nil
	}
	out[name] = true
	for _, field := range t.Fields.Keys {
		ref, err := f.TypeRef(t.Fields.Items[field].Type)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", name, field, err)
		}
		if ref.Elem != nil {
			ref = *ref.Elem
		}
		if ref.Kind != HostKindObject {
			continue
		}
		if err := f.addType(out, ref.Name); err != nil {
			return err
		}
	}
	return nil
}

// HostExternal is an installation of runtime external: where it calls from and what stands for
// the digest of an image it does not have.
type HostExternal struct {
	Addr         string `yaml:"addr"`
	DigestPrefix string `yaml:"digest_prefix"`
	Doc          string `yaml:"doc"`
}

// HostNetwork is the bridge of addons v3 (§10.1). Subnet is the default one, SubnetBits bound the
// prefix length of any. A container's UID is UIDBase and the number of its address in the subnet;
// EgressUID is the proxy's.
type HostNetwork struct {
	Name       string   `yaml:"name"`
	Subnet     string   `yaml:"subnet"`
	SubnetBits IntRange `yaml:"subnet_bits"`
	UIDBase    int      `yaml:"uid_base"`
	EgressUID  int      `yaml:"egress_uid"`
}

// HostCredentials are the files of an installation's credentials (§5.1): HostDir/<iid> on the
// host, Dir in the container.
type HostCredentials struct {
	HostDir   string `yaml:"host_dir"`
	Dir       string `yaml:"dir"`
	Bootstrap string `yaml:"bootstrap"`
	BotToken  string `yaml:"bot_token"`
}

// HostContainer is what every container has alike (§11.1); the manifest gives its memory and CPU.
// ServiceKeys are the only keys its service of the compose file may have, Env and HolderEnv the
// variables it gets, HolderEnv with bot:holder alone.
type HostContainer struct {
	TmpMiB         int      `yaml:"tmp_mib"`
	VolumeMiB      int      `yaml:"volume_mib"`
	VolumesMax     int      `yaml:"volumes_max"`
	ShmMiB         int      `yaml:"shm_mib"`
	Pids           int      `yaml:"pids"`
	NoFile         int      `yaml:"nofile"`
	OOMScoreAdj    int      `yaml:"oom_score_adj"`
	PingGroupRange string   `yaml:"ping_group_range"`
	LogMiB         int      `yaml:"log_mib"`
	LogFiles       int      `yaml:"log_files"`
	StopGraceS     int      `yaml:"stop_grace_s"`
	ImageMaxMiB    int      `yaml:"image_max_mib"`
	DiskFactor     int      `yaml:"disk_factor"`
	DiskSpareMiB   int      `yaml:"disk_spare_mib"`
	Env            []string `yaml:"env"`
	HolderEnv      []string `yaml:"holder_env"`
	ServiceKeys    []string `yaml:"service_keys"`
}

// HostLocalBuild is what mikan addon build holds itself to (§2.8): the name of its images begins with
// ImagePrefix, and Kept of them are on record, each with at most LinesMax lines of either list.
type HostLocalBuild struct {
	ImagePrefix     string `yaml:"image_prefix"`
	Kept            int    `yaml:"kept"`
	LinesMax        int    `yaml:"lines_max"`
	LineMaxBytes    int    `yaml:"line_max_bytes"`
	ContextMaxMiB   int    `yaml:"context_max_mib"`
	ContextMaxFiles int    `yaml:"context_max_files"`
}

// HostStart is how long the host waits for the handshake of a build and how many times it starts it.
type HostStart struct {
	HandshakeS int `yaml:"handshake_s"`
	Attempts   int `yaml:"attempts"`
}

// HostHealth is how often health.json is written and what the restarts of WindowMin minutes mean.
type HostHealth struct {
	PeriodS           int `yaml:"period_s"`
	WindowMin         int `yaml:"window_min"`
	CrashloopRestarts int `yaml:"crashloop_restarts"`
	DegradedRestarts  int `yaml:"degraded_restarts"`
	StaleMin          int `yaml:"stale_min"`
}
