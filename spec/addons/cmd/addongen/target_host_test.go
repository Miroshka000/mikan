package main

import (
	"bytes"
	"strings"
	"testing"

	addonspec "mikan/spec/addons"
)

// contract is a fresh copy of the contract a test may change.
func contract(t *testing.T) *addonspec.Contract {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A field of a type the contract does not have stops both targets: Go or Rust alone would then
// have another file than the other.
func TestHostTargetsRefuseAnUnknownType(t *testing.T) {
	c := contract(t)
	c.Host.Types.Items["last"].Fields.Items["error"] = addonspec.HostField{Type: "text"}
	if _, err := renderHostGo(c); err == nil {
		t.Error("Go: a field of type text is written")
	}
	if err := writeRustHost(&bytes.Buffer{}, c.Host); err == nil {
		t.Error("Rust: a field of type text is written")
	}
}

// The host refuses an unknown field in what the panel writes and passes over one in its own files;
// it reads the installations of the panel's files one by one, so they come raw; a type has a
// default when all its fields have one, which State of addon.rs needs of the v3 keys; a field
// named by a keyword of Rust keeps its name in the file.
func TestRustHostTypes(t *testing.T) {
	var b bytes.Buffer
	if err := writeRustHost(&b, contract(t).Host); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]\n#[serde(deny_unknown_fields)]\npub struct WantInstall {",
		"#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]\npub struct StateV3 {",
		"#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]\npub struct Last {",
		"    pub r#ref: String,\n",
		"    pub r#gen: u64,\n",
		"    pub installs: BTreeMap<String, serde_json::Value>,\n",
		"    pub installs: BTreeMap<String, StateInstall>,\n",
		"    #[serde(default, skip_serializing_if = \"is_unset\")]\n    pub runtime: Option<RuntimeType>,\n",
		"    #[serde(default, skip_serializing_if = \"is_unset\")]\n    pub last: Option<Last>,\n",
		"pub const HANDSHAKE_DIR: &str = \"v3/handshakes\";\n",
		"pub const HANDSHAKE_EXT: &str = \".json\";\n",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q", want)
		}
	}
}

// The panel reads the installations of the host's files one by one too, and writes its own typed.
func TestGoHostTypes(t *testing.T) {
	files, err := renderHostGo(contract(t))
	if err != nil {
		t.Fatal(err)
	}
	src := string(files[hostGoFile])
	for _, want := range []string{
		"Installs map[string]WantInstall `json:\"installs\"`",
		"Installs map[string]json.RawMessage `json:\"installs,omitempty\"`",
		"Stops map[string]json.RawMessage `json:\"stops\"`",
		"Tier spec.Tier `json:\"tier\"`",
		"SourceKind v3auth.SourceKind `json:\"source_kind\"`",
		"Fallback *Fallback `json:\"fallback,omitempty\"`",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("no %q", want)
		}
	}
}

func TestHostPathOf(t *testing.T) {
	for p, want := range map[string]hostPath{
		"v3/want.json":             {whole: "v3/want.json"},
		"stop/<iid>":               {dir: "stop"},
		"v3/handshakes/<iid>.json": {dir: "v3/handshakes", ext: ".json"},
	} {
		if got := hostPathOf(p); got != want {
			t.Errorf("%s: %+v, want %+v", p, got, want)
		}
	}
}

// A line of a comment breaks between words and no later than commentWidth, unless a word alone is
// longer; the first word of a sentence that goes on is lowered but for a name in capitals.
func TestWriteComment(t *testing.T) {
	long := strings.Repeat("x", commentWidth)
	var b bytes.Buffer
	writeComment(&b, "// ", strings.Repeat("word ", 40)+long)
	for line := range strings.Lines(b.String()) {
		if !strings.HasPrefix(line, "// ") || len(line) > commentWidth+1 && line != "// "+long+"\n" {
			t.Errorf("line %q", line)
		}
	}
	for in, want := range map[string]string{"A name": "a name", "The host": "the host", "UID of it": "UID of it", "": "", "`x` is": "`x` is"} {
		if got := lowerFirst(in); got != want {
			t.Errorf("lowerFirst(%q) = %q, want %q", in, got, want)
		}
	}
}

// A size, a network or a window that does not read stops the generator, not the proxy.
func TestEgressTargetRefusesBadValues(t *testing.T) {
	for name, edit := range map[string]func(*addonspec.EgressFile){
		"size":    func(e *addonspec.EgressFile) { e.Proxy.Hello.Max = "16kb" },
		"network": func(e *addonspec.EgressFile) { e.Telegram.Networks = []string{"91.108.4.0"} },
		"window":  func(e *addonspec.EgressFile) { e.Verify.Failures.Window = "an hour" },
	} {
		c := contract(t)
		edit(&c.Egress)
		if _, err := renderEgress(c); err == nil {
			t.Errorf("a bad %s is written", name)
		}
	}
}

// The panel's rate limiter goes by these sets: a rate it does not know would count a call in
// mutations without a word.
func TestWriteRatedOpsRefusesAnUnknownRate(t *testing.T) {
	c := contract(t)
	c.AddonAPI.Areas[0].Operations[0].Rate = "reads"
	if err := (&panelWriter{}).writeRatedOps(c.AddonAPI); err == nil {
		t.Error("rate reads: no error")
	}
}
