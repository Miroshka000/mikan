// Package sdktest plays the scenarios of testdata/addons-v3/sdk: what an SDK has to send to the
// panel and what it gets back. The files are shared by the SDKs of every language, each with a
// small player of its own; README.md beside them says how to read one.
package sdktest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Case is one scenario.
type Case struct {
	Name string `json:"name"`
	// Manifest makes the case one of the whole SDK rather than of its runtime: its handlers use what
	// the SDK gives an author (Do). It is put over the manifest acme/referrals of
	// testdata/addons-v3/manifests/valid, which has no pages here unless there is a handler of ui.rpc.
	Manifest map[string]any `json:"manifest"`
	// Updates are what the loop of the bot's holder gets, one after the other: each goes through
	// FromUpdate to the handler "update".
	Updates []json.RawMessage `json:"updates"`
	// Session is put over the panel's usual answer to a handshake.
	Session map[string]any `json:"session"`
	// Bundle: the addon has pages, with this archive.
	Bundle string `json:"bundle"`
	// External: the process is no container of the host.
	External bool `json:"external"`
	// Handlers are what the handler of each kind does, one entry a call; the last one repeats.
	Handlers map[string][]Action `json:"handlers"`
	Steps    []Step              `json:"steps"`
	// StopAtMS is when the process gets SIGTERM; without it, once every step is served.
	StopAtMS int64 `json:"stop_at_ms"`
	Want     Want  `json:"want"`
}

// Action is one call of a handler.
type Action struct {
	Do      []Do         `json:"do"` // before the calls
	Calls   []APICall    `json:"calls"`
	SleepMS int64        `json:"sleep_ms"`
	Result  any          `json:"result"`
	Error   *ActionError `json:"error"` // of the author, with a code
	Fail    bool         `json:"fail"`  // any other error
	Panic   bool         `json:"panic"`
	// Problems are what configure and check find, Status the state check gives with them, "" for
	// one the SDK is to choose.
	Problems []Problem `json:"problems"`
	Status   string    `json:"status"`
	// From is the version lifecycle.migrate has to name.
	From string `json:"from"`
	// HTTP is what the application behind the pages, or behind the relay, answers.
	HTTP *HTTP `json:"http"`
}

// Problem is a problem of a form.
type Problem struct {
	Field   string            `json:"field"`
	Code    string            `json:"code"`
	Message map[string]string `json:"message"`
}

// HTTP is a request the application gets, checked as Expect says, and what it answers.
type HTTP struct {
	Want    *Expect           `json:"want"`
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    any               `json:"body"` // a string goes as it is, anything else as JSON
	// Down is how it does not answer: refused for a port nobody listens on, cut for an application
	// that ends with the request in its hands.
	Down string `json:"down"`
}

// Do is one use of what the SDK gives a handler: one of its fields is set. The handler fails with
// its error unless the case expects that very one.
type Do struct {
	// Settings are the settings in force: whole numbers by the field's name, null for one without
	// a value.
	Settings map[string]*int64 `json:"settings"`
	// Can is asked by the scope, with an object after a space.
	Can      map[string]bool `json:"can"`
	KV       *KV             `json:"kv"`
	Fetch    *Fetch          `json:"fetch"`
	Verify   *Verify         `json:"verify"`
	Degraded *Trouble        `json:"degraded"`
	// Recovered is the code of a trouble that is over.
	Recovered string `json:"recovered"`
	// Subject is the account the interaction is with, "" for none, and Linked the subscription the
	// panel linked by the update.
	Subject *string `json:"subject"`
	Linked  int64   `json:"linked"`
	// Error is the code of the refusal expected; not_found and conflict of the store; broken for no
	// answer at all.
	Error string `json:"error"`
}

// KV is an operation of the store: get, put, delete, incr, list by the prefix Key, or batch.
type KV struct {
	Op        string `json:"op"`
	Key       string `json:"key"`
	Value     string `json:"value"`
	TTLS      int64  `json:"ttl_s"`
	IfAbsent  bool   `json:"if_absent"`
	IfVersion int64  `json:"if_version"`
	By        int64  `json:"by"`
	Batch     []KV   `json:"batch"`
	// Want is the value read; of a list or a batch each key=value, or key:error, with a space
	// between, and the key alone for a write.
	Want string `json:"want"`
	// Version is that of the value read, or the sum of incr.
	Version int64 `json:"version"`
}

// Fetch is a request by net/fetch and the answer of the host.
type Fetch struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
	Secrets []string          `json:"secrets"`
	Status  int               `json:"status"`
	Answer  string            `json:"answer"`
}

// Verify is a check of a signature.
type Verify struct {
	Secret string `json:"secret"`
	Alg    string `json:"alg"`
	Data   string `json:"data"`
	MAC    string `json:"mac"`
	Valid  bool   `json:"valid"`
}

// Trouble is what the addon tells of itself.
type Trouble struct {
	Code    string            `json:"code"`
	Message map[string]string `json:"message"`
}

// ActionError is an answer the author chose.
type ActionError struct {
	Code  string `json:"code"`
	Retry bool   `json:"retry"`
}

// APICall is a call of the panel a handler makes. The handler fails with its error unless the
// case expects that very one.
type APICall struct {
	Op struct {
		ID          string `json:"id"`
		Method      string `json:"method"`
		Path        string `json:"path"`
		Scope       string `json:"scope"`
		Since       string `json:"since"`
		Rate        string `json:"rate"`
		Idempotency bool   `json:"idempotency"`
		Interaction bool   `json:"interaction"`
		Event       bool   `json:"event"`
		Silent      bool   `json:"silent"`
	} `json:"op"`
	Body  any    `json:"body"`
	Key   string `json:"key"`   // the name of the key, WithKey; behind the relay the whole key
	Times int    `json:"times"` // 1 when absent
	// Error is the code of the refusal expected, or scope, unsupported and key for a call that is
	// not sent.
	Error string `json:"error"`
}

// Step is a request the SDK has to make and the answer it gets.
type Step struct {
	ID     string `json:"id"`
	Expect Expect `json:"expect"`
	Reply  Reply  `json:"reply"`
	// After names a step that must have been served before. A poll waits for it.
	After string `json:"after"`
	// AtMS are the least and the most time from the start of the case the request may come at. A
	// poll that comes sooner waits.
	AtMS []int64 `json:"at_ms"`
	// AfterMS is how long the panel takes to answer.
	AfterMS int64 `json:"after_ms"`
	// Times is how many requests in a row the step takes, 1 when absent.
	Times int `json:"times"`
	// Rotate writes the next bootstrap into the file before the answer.
	Rotate bool `json:"rotate"`
	// Revokes: with this answer the installation loses its tokens, as when the addon has agreed to
	// stop. Every request after it gets 401 and serves no step.
	Revokes bool `json:"revokes"`
}

// Expect is a request. The body and the headers may have more than is said here; a header of
// null must be absent, and one that ends with * is a prefix.
type Expect struct {
	Method  string             `json:"method"`
	Path    string             `json:"path"`
	Headers map[string]*string `json:"headers"`
	Body    any                `json:"body"`
}

// Reply is an answer; Broken is a connection cut instead of one.
type Reply struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    any               `json:"body"`
	Broken  bool              `json:"broken"`
}

// Want is how the case ends.
type Want struct {
	// Exit is the code of the refusal the SDK gives up with; "" for an exit of its own accord.
	Exit string `json:"exit"`
	// Handled counts the calls of handlers by kind.
	Handled map[string]int `json:"handled"`
	// Sessions counts the handshakes, when it matters.
	Sessions int `json:"sessions"`
	// EndMS are the least and the most time from the start to the exit.
	EndMS []int64 `json:"end_ms"`
}

// Load reads the cases of a file of testdata/addons-v3/sdk; root is the repository's.
func Load(root, name string) ([]Case, error) {
	raw, err := os.ReadFile(filepath.Join(root, "testdata", "addons-v3", "sdk", name+".json"))
	if err != nil {
		return nil, err
	}
	var file struct {
		Cases []Case `json:"cases"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&file); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return file.Cases, nil
}

// Times is n, or 1 for none.
func Times(n int) int { return max(n, 1) }

// within tells whether at is in the bounds of milliseconds, if there are any.
func within(at time.Duration, bounds []int64) bool {
	return len(bounds) < 2 || (at.Milliseconds() >= bounds[0] && at.Milliseconds() <= bounds[1])
}
