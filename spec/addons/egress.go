package addonspec

// EgressFile is egress.yaml: what the egress proxy, net/fetch of the panel, the check of a
// manifest and the docs do alike on an addon's way out (§9.3, §10.4).
type EgressFile struct {
	Format      int                 `yaml:"format"`
	Hosts       EgressHosts         `yaml:"hosts"`
	DNS         EgressDNS           `yaml:"dns"`
	Telegram    EgressTelegram      `yaml:"telegram"`
	Gateway     EgressGateway       `yaml:"gateway"`
	Proxy       EgressProxy         `yaml:"proxy"`
	Failures    Ordered[EgressCode] `yaml:"failures"`
	Fetch       EgressFetch         `yaml:"fetch"`
	SecretValue SecretValue         `yaml:"secret_value"`
	Redaction   Redaction           `yaml:"redaction"`
	Verify      SecretVerify        `yaml:"verify"`
	Journal     EgressJournal       `yaml:"journal"`
}

// EgressHosts are the rules of the hosts a manifest names. Max bounds the hosts of egress by tier;
// ClosedPorts are ports no host is open on.
type EgressHosts struct {
	Mask        EgressMask     `yaml:"mask"`
	MaskTiers   []string       `yaml:"mask_tiers"`
	Max         map[string]int `yaml:"max"`
	DefaultPort int            `yaml:"default_port"`
	ClosedPorts []int          `yaml:"closed_ports"`
	Note        Text           `yaml:"note"`
}

// EgressDNS bounds what the owner of a host's name learns by its answers: AddrsMax addresses of
// each count, and one stands for HoldMS, or until the UTC day ends once it has led to an address
// addons may not know. After RefusalsMax such of an installation in a day their names are closed.
type EgressDNS struct {
	AddrsMax    int `yaml:"addrs_max"`
	HoldMS      int `yaml:"hold_ms"`
	RefusalsMax int `yaml:"refusals_max"`
}

// EgressMask is a host with a mask: Prefix and a base; it stands for a name of Labels more labels
// than the base, never for the base itself.
type EgressMask struct {
	Prefix string `yaml:"prefix"`
	Labels int    `yaml:"labels"`
}

// EgressTelegram is what is closed as Telegram's: names by Suffixes, addresses by Networks, the
// list NetworksSource publishes.
type EgressTelegram struct {
	Suffixes       []string `yaml:"suffixes"`
	NetworksSource string   `yaml:"networks_source"`
	Networks       []string `yaml:"networks"`
}

// EgressGateway bounds the connections of one address to the ports of the bridge's gateway.
type EgressGateway struct {
	ConnsPerAddress  int `yaml:"conns_per_address"`
	ListenerNewPerS  int `yaml:"listener_new_per_s"`
	ListenerNewBurst int `yaml:"listener_new_burst"`
}

// EgressProxy are the limits of the proxy and the ways it refuses. Refusals are in the order they
// are checked and come with RefusedHeader; HelloRefusals end a tunnel after the 200, so only the
// journal has them.
type EgressProxy struct {
	Conns         int                 `yaml:"conns"`
	ConnsTotal    int                 `yaml:"conns_total"`
	ConnectsPerS  int                 `yaml:"connects_per_s"`
	MiBPerS       int                 `yaml:"mib_per_s"`
	Connect       EgressRead          `yaml:"connect"`
	Hello         EgressRead          `yaml:"hello"`
	DialTimeoutMS int                 `yaml:"dial_timeout_ms"`
	IdleTimeoutMS int                 `yaml:"idle_timeout_ms"`
	RefusedHeader string              `yaml:"refused_header"`
	Refusals      Ordered[EgressCode] `yaml:"refusals"`
	HelloRefusals Ordered[Text]       `yaml:"hello_refusals"`
}

// EgressRead bounds what the proxy reads before it decides: Max is a size such as 8KiB.
type EgressRead struct {
	Max       string `yaml:"max"`
	TimeoutMS int    `yaml:"timeout_ms"`
}

// EgressCode is why a request did not go through: the proxy's HTTP status, 0 for a code only
// net/fetch has, the headers the answer carries besides the code's own, and what it means.
type EgressCode struct {
	Status  int      `yaml:"status"`
	Headers []string `yaml:"headers"`
	Ru      string   `yaml:"ru"`
	En      string   `yaml:"en"`
}

// EgressFetch is POST /api/v1/addon/net/fetch. SchemeRefusal is the value of egress_denied for a
// URL that is not https; its other values are refusals of the proxy. DeniedHeaders and
// DeniedHeaderPrefixes are headers neither the addon nor an inject.header sets; DroppedHeaders are
// left out of the addon's request without a refusal; RangeHeaders are refused next to a secret by
// reference that is not of sigv4. No inject.header names one of either. LimitName is the value of rate_limited for a request over Concurrent.
type EgressFetch struct {
	SchemeRefusal        string           `yaml:"scheme_refusal"`
	Methods              []string         `yaml:"methods"`
	TimeoutMS            IntRange         `yaml:"timeout_ms"`
	ResponseMax          string           `yaml:"response_max"`
	Unpacks              []string         `yaml:"unpacks"`
	SecretsMax           int              `yaml:"secrets_max"`
	Sigv4Max             int              `yaml:"sigv4_max"`
	Concurrent           EgressConcurrent `yaml:"concurrent"`
	LimitName            string           `yaml:"limit_name"`
	DeniedHeaders        []string         `yaml:"denied_headers"`
	DeniedHeaderPrefixes []string         `yaml:"denied_header_prefixes"`
	DroppedHeaders       []string         `yaml:"dropped_headers"`
	RangeHeaders         []string         `yaml:"range_headers"`
	Note                 Text             `yaml:"note"`
}

// EgressConcurrent bounds the requests of net/fetch on their way at once.
type EgressConcurrent struct {
	Install int `yaml:"install"`
	Panel   int `yaml:"panel"`
}

// SecretValue bounds the value of a secret: Max in bytes, MinWithHosts in characters for one by
// reference that goes out to hosts, MinDigits and MinHex for one of digits or hex digits alone.
type SecretValue struct {
	Max          int `yaml:"max"`
	MinWithHosts int `yaml:"min_with_hosts"`
	MinDigits    int `yaml:"min_digits"`
	MinHex       int `yaml:"min_hex"`
}

// Redaction are the forms of a secret's value the panel cuts out of an answer. PartMin is the
// fewest characters of a part of a url secret that is cut out on its own.
type Redaction struct {
	PartMin int           `yaml:"part_min"`
	Forms   Ordered[Text] `yaml:"forms"`
}

// SecretVerify is POST /api/v1/addon/secrets/{name}/verify and /hmac. The first of MACEncodings is
// the default. LimitName is the value of rate_limited past Failures.
type SecretVerify struct {
	Algs         Ordered[Text]  `yaml:"algs"`
	MACEncodings []string       `yaml:"mac_encodings"`
	Failures     VerifyFailures `yaml:"failures"`
	LimitName    string         `yaml:"limit_name"`
}

// VerifyFailures bounds the failed checks of one secret of an installation in a window such as 1h.
type VerifyFailures struct {
	Max    int    `yaml:"max"`
	Window string `yaml:"window"`
}

// VerifyEqual is the algorithm of /verify that compares the value itself: only for a secret
// without hosts, and no algorithm of /hmac.
const VerifyEqual = "equal"

// EgressJournal is the journal of an addon's way out: Kinds are the ways, OK the result of a
// connection that went through, Other the host of the rows past HostsPerHour.
type EgressJournal struct {
	KeepDays     int           `yaml:"keep_days"`
	HostsPerHour int           `yaml:"hosts_per_hour"`
	Other        string        `yaml:"other"`
	Kinds        []string      `yaml:"kinds"`
	OK           string        `yaml:"ok"`
	Fields       Ordered[Text] `yaml:"fields"`
}

// Results are what the result of a journal's row may be: OK, a refusal of the proxy, one of the
// ClientHello or a failure on the way.
func (f EgressFile) Results() []string {
	out := []string{f.Journal.OK}
	out = append(out, f.Proxy.Refusals.Keys...)
	out = append(out, f.Proxy.HelloRefusals.Keys...)
	return append(out, f.Failures.Keys...)
}
