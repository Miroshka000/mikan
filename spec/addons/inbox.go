package addonspec

import "go.yaml.in/yaml/v3"

// InboxFile is inbox.yaml: the lanes of the inbox, its item kinds, the limits of a poll and
// the shapes of answers (§12.3).
type InboxFile struct {
	Format   int                `yaml:"format"`
	Poll     InboxPoll          `yaml:"poll"`
	Item     Ordered[Text]      `yaml:"item"`
	Answer   InboxAnswer        `yaml:"answer"`
	Problems InboxProblems      `yaml:"problems"`
	Lease    InboxLease         `yaml:"lease"`
	Lanes    Ordered[InboxLane] `yaml:"lanes"`
	Kinds    Ordered[InboxKind] `yaml:"kinds"`
}

// IntRange bounds a number; Default is 0 when the range has none.
type IntRange struct {
	Min     int `yaml:"min"`
	Max     int `yaml:"max"`
	Default int `yaml:"default"`
}

// InboxPoll bounds POST /api/v1/addon/inbox/poll. PendingMax is how many polls of one
// installation may wait at once; Order is the lanes in the order a poll fills its answer.
type InboxPoll struct {
	Max        IntRange `yaml:"max"`
	WaitMS     IntRange `yaml:"wait_ms"`
	PendingMax int      `yaml:"pending_max"`
	Order      []string `yaml:"order"`
	Note       Text     `yaml:"note"`
}

// InboxAnswer is POST /api/v1/addon/inbox/{lease}: its largest body and examples of both forms.
type InboxAnswer struct {
	BodyMax string    `yaml:"body_max"`
	OK      yaml.Node `yaml:"ok"`
	Error   yaml.Node `yaml:"error"`
	Note    Text      `yaml:"note"`
}

// InboxProblems limit the texts an addon shows the admin: problems of configure and check,
// error codes of answers and the status it reports. Code is an RE2 pattern; Note says what
// an answer over the limits gets.
type InboxProblems struct {
	Max        int    `yaml:"max"`
	MessageMax int    `yaml:"message_max"`
	Code       string `yaml:"code"`
	Note       Text   `yaml:"note"`
}

// InboxLease is the form of a lease: a prefix and the bits of randomness after it.
type InboxLease struct {
	Prefix string `yaml:"prefix"`
	Bits   int    `yaml:"bits"`
}

// Types of an item's id.
const (
	InboxIDInteger = "integer"
	InboxIDString  = "string"
)

// InboxLane is one lane. InFlight is how many items of an installation the lane holds at once;
// ExtendMaxMS is the longest a lease may live with its extensions; Point, when set, is the
// point an installation must have to get the lane.
type InboxLane struct {
	Since       string   `yaml:"since"`
	Phase       int      `yaml:"phase"`
	Title       Text     `yaml:"title"`
	ID          string   `yaml:"id"`
	InFlight    int      `yaml:"in_flight"`
	DeadlineMS  IntRange `yaml:"deadline_ms"`
	LeaseMS     int      `yaml:"lease_ms"`
	Extend      bool     `yaml:"extend"`
	ExtendMaxMS int      `yaml:"extend_max_ms"`
	Ack         bool     `yaml:"ack"`
	Point       string   `yaml:"point"`
	Note        Text     `yaml:"note"`
}

// InboxKind is one kind of item. Point and Part name the contribution that brings it; Event
// names the events.yaml entry its body carries (an event type, or notices). A kind with
// neither is the protocol's own and every installation gets it.
type InboxKind struct {
	Lane       string    `yaml:"lane"`
	Since      string    `yaml:"since"`
	Phase      int       `yaml:"phase"`
	Point      string    `yaml:"point"`
	Part       string    `yaml:"part"`
	Event      string    `yaml:"event"`
	DeadlineMS *IntRange `yaml:"deadline_ms"`
	Ctx        []string  `yaml:"ctx"`
	Title      Text      `yaml:"title"`
	Body       yaml.Node `yaml:"body"`
	Result     yaml.Node `yaml:"result"`
	Note       Text      `yaml:"note"`
}

// NoticesEvent is the Event of the kind that carries the holder's notices of events.yaml.
const NoticesEvent = "notices"
