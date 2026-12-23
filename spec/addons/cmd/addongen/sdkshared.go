package main

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	addonspec "mikan/spec/addons"
)

// Doc comments of the clients that are no type's of the contract.
const (
	sdkMoneyNote  = "is an amount: minor units of currency, of which exp digits stand after the point."
	sdkGapNote    = "says that the events between after and resume are gone: the addon was behind for longer than the feed keeps them, and catches up with lists."
	sdkNoticeNote = "is a notice of the panel to one subscriber, which the bot's holder writes out and sends. Pass over a type you do not know. vars are for the text alone: decide by the fields."
)

// What the constants of the runtime are, in the words of every language.
const (
	sdkVersionsNote      = "The minors of the addon API the SDK speaks, oldest first."
	sdkPanelFeaturesNote = "The capabilities of a panel the SDK can use, which the handshake asks for."
	sdkOwnFeaturesNote   = "The capabilities an SDK may say of itself."
	sdkCodePatternNote   = "What a code an addon gives the admin looks like."
	sdkLanesNote         = "The lanes of the inbox."
	sdkKindsNote         = "The kinds of items, each with its lane."
	sdkRetryNote         = "the same request may succeed later without a change by the author or the admin."
)

// sdkClient is how a language without the Go SDK's packages has its generated files.
type sdkClient struct {
	dir, extension string
	files          func(*sdkModel) (map[string][]byte, error)
	events         func(*sdkEvents) ([]byte, error)
	contract       func(*sdkContract) []byte
}

// render writes the client of the addon API, its events and the constants of its runtime.
func (l sdkClient) render(c *addonspec.Contract) (map[string][]byte, error) {
	m, err := loadSDKModel(c)
	if err != nil {
		return nil, err
	}
	out, err := l.files(m)
	if err != nil {
		return nil, err
	}
	events, err := buildSDKEvents(c)
	if err != nil {
		return nil, fmt.Errorf("events.yaml: %w", err)
	}
	if out[path.Join(l.dir, "events"+l.extension)], err = l.events(events); err != nil {
		return nil, fmt.Errorf("the events: %w", err)
	}
	runtime, err := buildSDKContract(c)
	if err != nil {
		return nil, err
	}
	out[path.Join(l.dir, "contract"+l.extension)] = l.contract(runtime)
	return out, nil
}

// sdkContract is what the runtime of an SDK keeps to besides its operations and events: the same
// for TypeScript and Python as renderSDKRuntime writes for Go.
type sdkContract struct {
	Versions      []string // the minors of the addon API, oldest first
	PanelFeatures []string
	SDKFeatures   []string
	Numbers       []sdkNumber
	CodePattern   string
	Lanes         addonspec.Ordered[addonspec.InboxLane]
	Kinds         map[string]string // a kind's lane
	Codes         map[string]bool   // whether the same request may succeed later
}

// sdkNumber is a limit with the name of its constant.
type sdkNumber struct {
	Name, Note string
	Value      int64
}

func buildSDKContract(c *addonspec.Contract) (*sdkContract, error) {
	out := &sdkContract{CodePattern: c.Inbox.Problems.Code, Lanes: c.Inbox.Lanes, Kinds: map[string]string{}, Codes: map[string]bool{}}
	if err := out.features(c.Features); err != nil {
		return nil, fmt.Errorf("features.yaml: %w", err)
	}
	if err := out.numbers(c); err != nil {
		return nil, err
	}
	if _, err := regexp.Compile(out.CodePattern); err != nil {
		return nil, fmt.Errorf("inbox.yaml: problems.code: %w", err)
	}
	for name, kind := range c.Inbox.Kinds.Items {
		out.Kinds[name] = kind.Lane
	}
	for code, e := range c.Errors.Errors.Items {
		out.Codes[code] = e.Retry
	}
	return out, nil
}

func (s *sdkContract) features(f addonspec.FeaturesFile) error {
	var err error
	if s.Versions, err = panelAPIVersions(f.AddonAPI); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(f.Features.Items)) {
		one := f.Features.Items[name]
		switch {
		case one.Phase > sdkPhase:
		case one.Side == addonspec.FeatureSidePanel:
			s.PanelFeatures = append(s.PanelFeatures, name)
		case one.Side == addonspec.FeatureSideSDK:
			s.SDKFeatures = append(s.SDKFeatures, name)
		default:
			return fmt.Errorf("%s: side %q", name, one.Side)
		}
	}
	return nil
}

func (s *sdkContract) numbers(c *addonspec.Contract) error {
	answer, err := addonspec.ParseSize(c.Inbox.Answer.BodyMax)
	if err != nil {
		return fmt.Errorf("inbox.yaml: answer.body_max: %w", err)
	}
	s.Numbers = []sdkNumber{
		{"POLL_MAX_ITEMS", "Items a poll takes at most.", int64(c.Inbox.Poll.Max.Max)},
		{"POLL_WAIT_MAX_MS", "How long a poll waits at most.", int64(c.Inbox.Poll.WaitMS.Max)},
		{"PENDING_POLLS_MAX", "Polls of an installation that wait at once.", int64(c.Inbox.Poll.PendingMax)},
		{"ANSWER_BODY_MAX", "Bytes of the answer to an item.", answer.Bytes()},
		{"NET_FETCH_CONCURRENT", "Requests of net/fetch an installation has on their way at once.", int64(c.Egress.Fetch.Concurrent.Install)},
	}
	for _, n := range s.Numbers {
		if n.Value <= 0 {
			return fmt.Errorf("%s is not set", n.Name)
		}
	}
	return nil
}

// flags are the marks of op that are there or not, by the names both languages give them.
func (op sdkOperation) flags() []string {
	var out []string
	if op.Idempotency == "required" {
		out = append(out, "idempotency")
	}
	if op.interaction {
		out = append(out, "interaction")
	}
	if op.Event {
		out = append(out, "event")
	}
	if op.silent() {
		out = append(out, "silent")
	}
	return out
}

// silent tells an operation whose success may come without the answer it gives otherwise.
func (op sdkOperation) silent() bool {
	return op.Answer.Kind != sdkNone && (op.Event || len(op.Quiet) > 0 || op.losesObject())
}

// losesObject: by the time the call comes again under its key, its object may be out of the grant's
// reach, by the action itself for one, and the panel says no more than that the action is done.
func (op sdkOperation) losesObject() bool {
	return op.Idempotency == "required" && op.Object != nil
}

// sdkGroups are the operations that have a method, by their tag.
func sdkGroups(m *sdkModel) (map[string][]sdkOperation, error) {
	out := map[string][]sdkOperation{}
	for _, op := range m.Operations {
		if op.Group != sdkRuntimeGroup {
			out[op.Group] = append(out[op.Group], op)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no operation an addon may call")
	}
	return out, nil
}

// sdkNoticeFields are the fields of a notice; the values of its type stand apart in the contract.
func sdkNoticeFields(m *sdkEvents) []sdkField {
	out := slices.Clone(m.Notice)
	for i, f := range out {
		if f.Name != "type" {
			continue
		}
		for _, name := range m.NoticeTypes {
			out[i].Value.Enum = append(out[i].Value.Enum, tsString(name))
		}
	}
	return out
}

// sdkNames keeps each name of one scope of a generated file to one use.
type sdkNames map[string]bool

func newSDKNames(taken ...string) sdkNames {
	out := sdkNames{}
	for _, name := range taken {
		out[name] = true
	}
	return out
}

func (n sdkNames) declare(name string) error {
	if !isTSIdentifier(name) || strings.Contains(name, "$") { // the identifiers of Python too
		return fmt.Errorf("%q is no name of a client", name)
	}
	if n[name] {
		return fmt.Errorf("the name %s is taken", name)
	}
	n[name] = true
	return nil
}

// sdkWords are the words of a name of the API, in lower case: extend-user is extend and user.
func sdkWords(name string) []string {
	return strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// sdkCamel is a name of the API as TypeScript writes it: extendUser.
func sdkCamel(name string) string {
	words := sdkWords(name)
	for i, w := range words[min(1, len(words)):] {
		words[i+1] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, "")
}

// sdkSnake is a name of the API as Python writes it: extend_user.
func sdkSnake(name string) string { return strings.Join(sdkWords(name), "_") }
