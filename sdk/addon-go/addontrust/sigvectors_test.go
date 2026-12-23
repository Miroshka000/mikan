package addontrust

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"math/big"
	"os"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write testdata/addons-v3/signatures.json anew")

// The test keys of the vectors are RFC 8032's (7.1, TEST 1 and TEST 2): published, no secret.
const (
	seedA = "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"
	seedB = "4ccd089b28ff96da9db6c346ec114e0f5b8a319f35aba624da8cf6ed4fb8a6fb"
	// examplesKey is the test key of the SDK examples, as publish.mdx shows it to authors.
	examplesKey = "ed25519:MCowBQYDK2VwAyEA2Ms8lqKe/oZm3IE5CoD2uJxTPbLoCRKlr6kJYrFnDDI="
	// base64Alphabet is the standard one, by the value of each character.
	base64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
)

// vectorContexts names the contexts as trust.yaml names its documents.
var vectorContexts = map[string]Context{
	"manifest":          ContextManifest,
	"catalog_index":     ContextCatalogIndex,
	"catalog_timestamp": ContextCatalogTimestamp,
	"community_index":   ContextCommunityIndex,
	"source_index":      ContextSourceIndex,
	"publisher_rotate":  ContextPublisherRotate,
}

const sigVectorsComment = "Ed25519 signatures of trust v3 (spec/addons/trust.yaml, §2.3) as the panel (sdk/addon-go/addontrust) and the host check them; both run this table, so the two cannot drift. In sdk/addon-go, go test ./addontrust -run TestSignatureVectorsAreCurrent -update writes it. contexts: the context line of each signed document, by its name in trust.yaml. keys: a key as a document writes it; a key to take has its 32 bytes (raw, hex) and fingerprint (fp), a test key also its seed (hex: RFC 8032 test vectors, no secret); error: true is a key to refuse. sigs: the text of a signature in its form and the 64 bytes it holds (hex), or error: true. form: field is a signature in a document's field, manifest_sig and rotations[].sig: the base64 alone, as the trust schemas' $defs/sig has it. form: file is a .sig file next to a document: spaces, tabs, CR and LF after the base64 are dropped, nothing else. verify: a key's 32 bytes (pub, hex), a context by name, the signed document (msg, its text) and the signature (sig, base64). valid is what the strict check says: the context line before the bytes, no key or R of small order, S below L, points encoded canonically; a key of mixed order, a point of the subgroup plus one of small order, is taken, as there is no check of the subgroup. plain is what Go's crypto/ed25519.Verify says of the same bytes, and ed25519-dalek's verify with it: the equation and S below L, nothing more. So each forgery shows the check that stops it."

// sigVectors is signatures.json.
type sigVectors struct {
	Comment  string            `json:"_comment"`
	Contexts map[string]string `json:"contexts"`
	Keys     []keyVector       `json:"keys"`
	Sigs     []sigVector       `json:"sigs"`
	Verify   []verifyVector    `json:"verify"`
}

type keyVector struct {
	Name  string `json:"name"`
	Key   string `json:"key"`
	Seed  string `json:"seed,omitempty"`
	Raw   string `json:"raw,omitempty"`
	FP    string `json:"fp,omitempty"`
	Error bool   `json:"error,omitempty"`
}

type sigVector struct {
	Name  string `json:"name"`
	Form  string `json:"form"`
	Text  string `json:"text"`
	Hex   string `json:"hex,omitempty"`
	Error bool   `json:"error,omitempty"`
}

// The forms of a signature in sigs.
const (
	// sigField is a signature in a document's field: ParseSig.
	sigField = "field"
	// sigFile is a .sig file next to a document: ParseSigFile.
	sigFile = "file"
)

type verifyVector struct {
	Name    string `json:"name"`
	Pub     string `json:"pub"`
	Context string `json:"context"`
	Msg     string `json:"msg"`
	Sig     string `json:"sig"`
	Valid   bool   `json:"valid"`
	Plain   bool   `json:"plain"`
}

func readSigVectors(t *testing.T) sigVectors {
	t.Helper()
	raw, err := os.ReadFile(sigVectorsFile)
	if err != nil {
		t.Fatal(err)
	}
	var v sigVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Keys) == 0 || len(v.Sigs) == 0 || len(v.Verify) == 0 {
		t.Fatal("signatures.json has an empty table")
	}
	return v
}

func TestSignatureVectors(t *testing.T) {
	v := readSigVectors(t)
	lines := slices.Sorted(maps.Values(v.Contexts))
	if !slices.Equal(lines, slices.Sorted(slices.Values(stringsOf(contexts)))) {
		t.Errorf("contexts %q, want the Context constants", lines)
	}
	seeds := map[string][]byte{}
	for _, k := range v.Keys {
		checkKeyVector(t, k)
		if k.Seed != "" {
			seeds[k.Raw] = fromHex(t, k.Seed)
		}
	}
	for _, s := range v.Sigs {
		checkSigVector(t, s)
	}
	for _, c := range v.Verify {
		checkVerifyVector(t, v.Contexts, seeds, c)
	}
}

func stringsOf(cs []Context) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = string(c)
	}
	return out
}

func checkKeyVector(t *testing.T, k keyVector) {
	t.Helper()
	pub, err := ParsePublisherKey(k.Key)
	if k.Error != (err != nil) {
		t.Errorf("key %s: %v, want an error: %v", k.Name, err, k.Error)
		return
	}
	if err != nil {
		return
	}
	if hex.EncodeToString(pub) != k.Raw || Fingerprint(pub) != k.FP {
		t.Errorf("key %s: %x %s, want %s %s", k.Name, pub, Fingerprint(pub), k.Raw, k.FP)
	}
	if k.Seed != "" && !bytes.Equal(ed25519.NewKeyFromSeed(fromHex(t, k.Seed)).Public().(ed25519.PublicKey), pub) {
		t.Errorf("key %s is not the key of its seed", k.Name)
	}
}

func checkSigVector(t *testing.T, s sigVector) {
	t.Helper()
	var sig []byte
	var err error
	switch s.Form {
	case sigField:
		sig, err = ParseSig(s.Text)
	case sigFile:
		sig, err = ParseSigFile([]byte(s.Text))
	default:
		t.Errorf("sig %s: unknown form %q", s.Name, s.Form)
		return
	}
	if s.Error != (err != nil) {
		t.Errorf("sig %s as a %s: %v, want an error: %v", s.Name, s.Form, err, s.Error)
		return
	}
	if err == nil && hex.EncodeToString(sig) != s.Hex {
		t.Errorf("sig %s as a %s: %x, want %s", s.Name, s.Form, sig, s.Hex)
	}
}

func checkVerifyVector(t *testing.T, names map[string]string, seeds map[string][]byte, c verifyVector) {
	t.Helper()
	line, ok := names[c.Context]
	sig, err := ParseSig(c.Sig)
	if !ok || err != nil {
		t.Errorf("verify %s: context %q, sig %v", c.Name, c.Context, err)
		return
	}
	pub, msg := ed25519.PublicKey(fromHex(t, c.Pub)), []byte(c.Msg)
	if err := Verify(Context(line), pub, msg, sig); (err == nil) != c.Valid {
		t.Errorf("verify %s: %v, want valid %v", c.Name, err, c.Valid)
	}
	if plain := ed25519.Verify(pub, []byte(line+c.Msg), sig); plain != c.Plain {
		t.Errorf("verify %s: crypto/ed25519 says %v, want %v", c.Name, plain, c.Plain)
	}
	if seed, ok := seeds[c.Pub]; ok && c.Valid {
		again, err := Sign(Context(line), ed25519.NewKeyFromSeed(seed), msg)
		if err != nil || !bytes.Equal(again, sig) {
			t.Errorf("verify %s: Sign gives %x (%v), want the same signature", c.Name, again, err)
		}
	}
}

// The file is what buildSigVectors writes, so a vector can be added there and no signature
// is written by hand.
func TestSignatureVectorsAreCurrent(t *testing.T) {
	want := encodeSigVectors(t, buildSigVectors(t))
	if *update {
		if err := os.WriteFile(sigVectorsFile, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(sigVectorsFile)
	if err != nil {
		t.Fatal(err)
	}
	// A Windows checkout may turn LF into CRLF; the content is what counts.
	if !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
		t.Error("signatures.json is stale: go test ./addontrust -run TestSignatureVectorsAreCurrent -update")
	}
}

func buildSigVectors(t *testing.T) sigVectors {
	names := map[string]string{}
	for name, ctx := range vectorContexts {
		names[name] = string(ctx)
	}
	verify := verifyVectors(t)
	return sigVectors{
		Comment:  sigVectorsComment,
		Contexts: names,
		Keys:     keyVectors(t),
		Sigs:     sigTextVectors(t, verify[0].Sig),
		Verify:   verify,
	}
}

func keyVectors(t *testing.T) []keyVector {
	out := []keyVector{
		seededKeyVector(t, "test key A", seedA),
		seededKeyVector(t, "test key B", seedB),
	}
	examples, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(examplesKey, keyPrefix))
	if err != nil {
		t.Fatal(err)
	}
	mixed := mixedOrderKey(t)
	out = append(out,
		keyVectorOf("the test key of the SDK examples, as publish.mdx shows it", examplesKey, examples[len(keySPKI):]),
		keyVectorOf("test key A plus a point of order 8: a key of mixed order, which verify_strict takes", publisherKey(mixed), mixed),
	)
	for _, c := range []struct{ name, point string }{
		{"the zero key of the former SDK examples: y = 0, of order 4", "0000000000000000000000000000000000000000000000000000000000000000"},
		{"the identity, of order 1", "0100000000000000000000000000000000000000000000000000000000000000"},
		{"y = p - 1, of order 2", "ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"},
		{"y = 0 with the sign bit, of order 4", "0000000000000000000000000000000000000000000000000000000000000080"},
		{"a point of order 8", "26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05"},
		{"another point of order 8, with the sign bit", "c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac03fa"},
		{"y = p: the zero key encoded once more", "edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"},
		{"y = p + 3: a point of large order not encoded canonically, which crypto/ed25519 takes", "f0ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f"},
		{"the identity with the sign bit: x = 0 has no sign", "0100000000000000000000000000000000000000000000000000000000000080"},
		{"y = 2: no point of the curve", "0200000000000000000000000000000000000000000000000000000000000000"},
	} {
		out = append(out, keyVector{Name: c.name, Key: publisherKey(fromHex(t, c.point)), Error: true})
	}
	return append(out, keyFormVectors(t)...)
}

func seededKeyVector(t *testing.T, name, seed string) keyVector {
	pub := ed25519.NewKeyFromSeed(fromHex(t, seed)).Public().(ed25519.PublicKey)
	k := keyVectorOf(name+" (RFC 8032, 7.1)", publisherKey(pub), pub)
	k.Seed = seed
	return k
}

func keyVectorOf(name, key string, pub []byte) keyVector {
	sum := sha256.Sum256(pub)
	return keyVector{Name: name, Key: key, Raw: hex.EncodeToString(pub), FP: "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])}
}

// keyFormVectors are forms of a sound key that are refused all the same.
func keyFormVectors(t *testing.T) []keyVector {
	pub := ed25519.NewKeyFromSeed(fromHex(t, seedA)).Public().(ed25519.PublicKey)
	good := publisherKey(pub)
	text := strings.TrimPrefix(good, keyPrefix)
	der := func(b ...[]byte) string { return keyPrefix + base64.StdEncoding.EncodeToString(bytes.Join(b, nil)) }
	cases := []struct{ name, key string }{
		{"the 32 bytes without the DER around them", der(pub)},
		{"the DER of an X25519 key: another OID", der(fromHex(t, "302a300506032b656e032100"), pub)},
		{"a byte more", der([]byte(keySPKI), pub, []byte{0})},
		{"a byte less", der([]byte(keySPKI), pub[:31])},
		{"the prefix in capitals", "ED25519:" + text},
		{"no prefix", text},
		{"a space after the prefix", keyPrefix + " " + text},
		{"a space before the key", " " + good},
		{"a newline after the key", good + "\n"},
		{"a line break inside", good[:30] + "\n" + good[30:]},
		{"base64url", urlSafe(t, examplesKey)},
		{"the padding left out", strings.TrimSuffix(good, "=")},
		{"bits past the data in the last character", withTrailingBits(good)},
	}
	out := make([]keyVector, 0, len(cases))
	for _, c := range cases {
		out = append(out, keyVector{Name: c.name, Key: c.key, Error: true})
	}
	return out
}

// sigTextVectors are texts of one signature, sig in base64, in a document's field and in a
// .sig file: only the file may end in spaces, tabs, CR and LF.
func sigTextVectors(t *testing.T, sig string) []sigVector {
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		t.Fatal(err)
	}
	out := []sigVector{
		{Name: "base64 alone, as manifest_sig holds it", Form: sigField, Text: sig},
		{Name: "base64 and a newline, as a .sig file is written", Form: sigFile, Text: sig + "\n"},
		{Name: "base64 alone", Form: sigFile, Text: sig},
		{Name: "base64 and CRLF", Form: sigFile, Text: sig + "\r\n"},
		{Name: "spaces, tabs and blank lines after it", Form: sigFile, Text: sig + " \t\r\n\n  "},
	}
	for i := range out {
		out[i].Hex = hex.EncodeToString(raw)
	}
	for _, c := range []struct{ name, text string }{
		{"a newline after it, which only a .sig file may end in", sig + "\n"},
		{"CRLF after it", sig + "\r\n"},
		{"a space after it", sig + " "},
		{"a tab after it", sig + "\t"},
	} {
		out = append(out, sigVector{Name: c.name, Form: sigField, Text: c.text, Error: true})
	}
	return append(out, refusedSigVectors(t, sig, raw)...)
}

// refusedSigVectors are texts of the signature sig, whose bytes are raw, that neither form
// takes.
func refusedSigVectors(t *testing.T, sig string, raw []byte) []sigVector {
	b64 := base64.StdEncoding.EncodeToString
	var out []sigVector
	for _, c := range []struct{ name, text string }{
		{"a space before it", " " + sig},
		{"a newline before it", "\n" + sig},
		{"a line break inside it, which Go's base64 would skip", sig[:44] + "\n" + sig[44:]},
		{"a space inside it", sig[:44] + " " + sig[44:]},
		{"a no-break space after it", sig + "\u00a0"},
		{"a vertical tab after it", sig + "\v"},
		{"a form feed after it", sig + "\f"},
		{"base64url", urlSafe(t, sig)},
		{"the padding left out", strings.TrimRight(sig, "=")},
		{"bits past the data in the last character", withTrailingBits(sig)},
		{"63 bytes", b64(raw[:63])},
		{"65 bytes", b64(append(slices.Clone(raw), 0))},
		{"hex instead of base64", hex.EncodeToString(raw)},
		{"empty", ""},
		{"a newline alone", "\n"},
	} {
		for _, form := range []string{sigField, sigFile} {
			out = append(out, sigVector{Name: c.name, Form: form, Text: c.text, Error: true})
		}
	}
	return out
}

// urlSafe writes s in base64url; s must have a character the two alphabets write apart.
func urlSafe(t *testing.T, s string) string {
	out := strings.NewReplacer("+", "-", "/", "_").Replace(s)
	if out == s {
		t.Fatalf("%s reads the same in base64url", s)
	}
	return out
}

// withTrailingBits sets a bit past the data in the last character of padded base64: a lax
// decoder reads the same bytes.
func withTrailingBits(s string) string {
	body := strings.TrimRight(s, "=")
	last := strings.IndexByte(base64Alphabet, body[len(body)-1])
	return body[:len(body)-1] + string(base64Alphabet[last|1]) + s[len(body):]
}

// vectorMsg is the document each context signs in the vectors.
func vectorMsg(name string) string {
	if name == "manifest" {
		return `{"manifest": 3, "ref": "acme/hello", "version": "1.0.0"}`
	}
	return fmt.Sprintf(`{"format": 3, "seq": 1, "kind": %q}`, name)
}

func verifyVectors(t *testing.T) []verifyVector {
	keyA := ed25519.NewKeyFromSeed(fromHex(t, seedA))
	pubA := hex.EncodeToString(keyA.Public().(ed25519.PublicKey))
	names := contextNames(t)
	var out []verifyVector
	for _, name := range names {
		out = append(out, signedVector(name+" signed in its context", keyA, name, string(vectorContexts[name]), vectorMsg(name)))
	}
	manifestSig := out[slices.Index(names, "manifest")].Sig
	for _, name := range names {
		if name != "manifest" {
			out = append(out, verifyVector{Name: "the manifest's signature checked as " + name, Pub: pubA, Context: name,
				Msg: vectorMsg("manifest"), Sig: manifestSig})
		}
	}
	out = append(out,
		signedVector("the manifest signed over its bytes alone", keyA, "manifest", "", vectorMsg("manifest")),
		signedVector("the catalog index signed in the context of the v1 catalog", keyA, "catalog_index", "mikan catalog v1\n", vectorMsg("catalog_index")),
		verifyVector{Name: "a byte of the manifest changed after it was signed", Pub: pubA, Context: "manifest",
			Msg: strings.Replace(vectorMsg("manifest"), "1.0.0", "1.0.1", 1), Sig: manifestSig},
		verifyVector{Name: "the manifest's signature checked under test key B", Context: "manifest", Msg: vectorMsg("manifest"), Sig: manifestSig,
			Pub: hex.EncodeToString(ed25519.NewKeyFromSeed(fromHex(t, seedB)).Public().(ed25519.PublicKey))},
		mixedOrderVector(t, keyA, mixedOrderKey(t)),
	)
	out = append(out, forgedVectors(t, keyA)...)
	for i := range out {
		out[i].Plain = ed25519.Verify(fromHex(t, out[i].Pub), []byte(string(vectorContexts[out[i].Context])+out[i].Msg), mustBase64(t, out[i].Sig))
	}
	return out
}

// contextNames are the names of vectorContexts in the order of trust.yaml, which the
// generated contexts keep.
func contextNames(t *testing.T) []string {
	byContext := map[Context]string{}
	for name, ctx := range vectorContexts {
		byContext[ctx] = name
	}
	names := make([]string, 0, len(contexts))
	for _, ctx := range contexts {
		name, ok := byContext[ctx]
		if !ok {
			t.Fatalf("context %q has no name in vectorContexts", ctx)
		}
		names = append(names, name)
	}
	return names
}

// signedVector is msg signed by crypto/ed25519 after prefix and checked in the context of name:
// valid when prefix is that context.
func signedVector(title string, key ed25519.PrivateKey, name, prefix, msg string) verifyVector {
	sig := ed25519.Sign(key, []byte(prefix+msg))
	return verifyVector{Name: title, Pub: hex.EncodeToString(key.Public().(ed25519.PublicKey)), Context: name, Msg: msg,
		Sig: base64.StdEncoding.EncodeToString(sig), Valid: prefix == string(vectorContexts[name])}
}

// forgedVectors are signatures plain verification may take and the strict check refuses.
func forgedVectors(t *testing.T, key ed25519.PrivateKey) []verifyVector {
	identity := fromHex(t, "0100000000000000000000000000000000000000000000000000000000000000")
	nonCanonicalIdentity := fromHex(t, "eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f")
	msg := vectorMsg("manifest")
	good := ed25519.Sign(key, []byte(string(ContextManifest)+msg))
	plusL := new(big.Int).Add(littleEndian(good[32:]), groupL)
	return []verifyVector{
		searchForgery(t, "a forgery under the zero key of the former SDK examples", make([]byte, 32)),
		searchForgery(t, "a forgery under y = p, the zero key encoded once more",
			fromHex(t, "edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f")),
		vectorOf("under the identity as a key, R the identity and S zero sign every message",
			identity, msg, append(slices.Clone(identity), make([]byte, 32)...)),
		vectorOf("R of small order: the signer took the identity for R", key.Public().(ed25519.PublicKey), msg,
			signWithR(t, key, identity, msg)),
		vectorOf("S + L: the signature's S not reduced", key.Public().(ed25519.PublicKey), msg,
			append(slices.Clone(good[:32]), littleEndianBytes(plusL)...)),
		vectorOf("R not encoded canonically: the identity as y = p + 1", key.Public().(ed25519.PublicKey), msg,
			signWithR(t, key, nonCanonicalIdentity, msg)),
	}
}

func vectorOf(name string, pub []byte, msg string, sig []byte) verifyVector {
	return verifyVector{Name: name, Pub: hex.EncodeToString(pub), Context: "manifest", Msg: msg, Sig: base64.StdEncoding.EncodeToString(sig)}
}

// searchForgery finds a manifest and a signature of S zero and R of small order that plain
// verification takes under pub, a key of small order: crypto/ed25519 is the judge.
func searchForgery(t *testing.T, name string, pub []byte) verifyVector {
	for n := range 64 {
		msg := fmt.Sprintf(`{"manifest": 3, "ref": "evil/forged", "version": "1.0.%d"}`, n)
		for _, y := range smallOrderY {
			for _, sign := range []byte{0, 0x80} {
				r := y
				r[31] |= sign
				sig := append(r[:], make([]byte, 32)...)
				if ed25519.Verify(pub, []byte(string(ContextManifest)+msg), sig) {
					return vectorOf(name, pub, msg, sig)
				}
			}
		}
	}
	t.Fatalf("%s: no forgery found", name)
	return verifyVector{}
}

// signWithR signs msg in the manifest's context with R given: S = r + k*a with r = 0, which is
// sound for R the identity in any encoding of it.
func signWithR(t *testing.T, key ed25519.PrivateKey, r []byte, msg string) []byte {
	if len(r) != 32 {
		t.Fatalf("R of %d bytes", len(r))
	}
	k := challenge(r, key.Public().(ed25519.PublicKey), msg)
	s := new(big.Int).Mod(k.Mul(k, secretScalar(key)), groupL)
	return append(slices.Clone(r), littleEndianBytes(s)...)
}

// mixedOrderVector is a manifest signed under A + T, test key A plus a point T of order 8. With
// a, the secret of A, the equation [S]B = R + [k](A + T) holds when [k]T is the identity,
// that is when 8 divides k: the search takes the first manifest whose k does. verify_strict
// and crypto/ed25519 take it, so a host that refused keys of mixed order, as a check of the
// prime-order subgroup would, would refuse what the panel takes.
func mixedOrderVector(t *testing.T, key ed25519.PrivateKey, mixed []byte) verifyVector {
	base := basePoint(t)
	for n := range 64 {
		msg := fmt.Sprintf(`{"manifest": 3, "ref": "acme/mixed", "version": "1.0.%d"}`, n)
		r := nonce(key, msg)
		rPoint := base.times(r).encode()
		k := challenge(rPoint, mixed, msg)
		if new(big.Int).Mod(k, big.NewInt(8)).Sign() != 0 {
			continue
		}
		s := new(big.Int).Mul(k, secretScalar(key))
		s.Add(s, r).Mod(s, groupL)
		v := vectorOf("under test key A plus a point of order 8, a key of mixed order: a signature whose k is a multiple of 8, which verify_strict takes",
			mixed, msg, append(rPoint, littleEndianBytes(s)...))
		v.Valid = true
		return v
	}
	t.Fatal("no manifest whose k is a multiple of 8")
	return verifyVector{}
}

// secretScalar is a of RFC 8032, 5.1.5: the first half of the hash of key's seed, pruned.
func secretScalar(key ed25519.PrivateKey) *big.Int {
	h := sha512.Sum512(key.Seed())
	h[0] &= 248
	h[31] &= 127
	h[31] |= 64
	return littleEndian(h[:32])
}

// nonce is r of RFC 8032, 5.1.6: the hash of the second half of the hash of key's seed and of
// msg signed in the manifest's context, mod L.
func nonce(key ed25519.PrivateKey, msg string) *big.Int {
	h := sha512.Sum512(key.Seed())
	d := sha512.New()
	d.Write(h[32:])
	d.Write([]byte(string(ContextManifest) + msg))
	return new(big.Int).Mod(littleEndian(d.Sum(nil)), groupL)
}

// challenge is k of RFC 8032, 5.1.6: the hash of R, the key and msg signed in the manifest's
// context, mod L.
func challenge(r, pub []byte, msg string) *big.Int {
	h := sha512.New()
	h.Write(r)
	h.Write(pub)
	h.Write([]byte(string(ContextManifest) + msg))
	return new(big.Int).Mod(littleEndian(h.Sum(nil)), groupL)
}

// littleEndianBytes writes n, below 2^256, in 32 bytes as Ed25519 writes numbers.
func littleEndianBytes(n *big.Int) []byte {
	b := n.FillBytes(make([]byte, 32))
	slices.Reverse(b)
	return b
}

func mustBase64(t *testing.T, s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// encodeSigVectors lays the vectors out one a line.
func encodeSigVectors(t *testing.T, v sigVectors) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "{\n  \"_comment\": %s,\n  \"contexts\": %s,\n", compactJSON(t, v.Comment), compactJSON(t, v.Contexts))
	writeVectorList(t, &b, "keys", v.Keys, ",")
	writeVectorList(t, &b, "sigs", v.Sigs, ",")
	writeVectorList(t, &b, "verify", v.Verify, "")
	b.WriteString("}\n")
	return b.Bytes()
}

func writeVectorList[T any](t *testing.T, b *bytes.Buffer, name string, items []T, after string) {
	fmt.Fprintf(b, "  %q: [\n", name)
	for i, item := range items {
		sep := ","
		if i == len(items)-1 {
			sep = ""
		}
		fmt.Fprintf(b, "    %s%s\n", compactJSON(t, item), sep)
	}
	fmt.Fprintf(b, "  ]%s\n", after)
}

// compactJSON is v on one line; a no-break space is escaped, as it does not show.
func compactJSON(t *testing.T, v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(strings.TrimSuffix(b.String(), "\n"), "\u00a0", `\u00a0`)
}
