// Package devreport is the panel's side of what the mikan apps (MikanApp, Kabosu) report of
// their servers (#304): which of a subscription's servers got through and which did not,
// and on which network: the operator and the place the app names, never an address. The
// reports are summed per inbound, network, outcome and ten minutes (device_reports); the
// block detector (internal/panel/autotune) reads them beside the devices' activity, and the
// admin sees them by node. Who reported is never kept: devices and subscriptions are told
// apart by keyed hashes held in memory, whose key changes every day (the day before's lives
// on for Lock, for the holds that last past midnight alone).
package devreport

import "time"

const (
	// Bucket is the step the reports are summed by: a device counts once per bucket.
	Bucket = 10 * time.Minute
	// Keep is how long the sums are kept (autotune prunes them).
	Keep = 7 * 24 * time.Hour
	// Every is how often an app is asked to report (Ticket.Next), a jitter of up to a
	// minute aside.
	Every = 15 * time.Minute
	// Lock is how long a subscription stays on the network it last counted from: its reports
	// from another network do not count meanwhile, across midnight too. It is longer than the
	// detector's window (30 minutes) and a bucket together, so the networks the detector
	// counts in its window are as many subscriptions. The holds live in memory alone: for
	// Lock after the panel starts, a subscription's reports from before are not known.
	Lock = 45 * time.Minute
	// PerSubscription is the most devices of one subscription that count in a bucket. However
	// many of them tell an inbound cut off, the subscription tells it once per bucket (the
	// row's blocked).
	PerSubscription = 3
	// MaxResults is the most servers one report may tell of.
	MaxResults = 256
)

// BucketOf is the start of the bucket t falls in, unix seconds.
func BucketOf(t time.Time) int64 {
	step := int64(Bucket / time.Second)
	s := t.Unix()
	return s - (s%step+step)%step
}

// Outcome is how one check of a server ended, in the words of the apps' API and of the
// device_reports table.
type Outcome string

const (
	OK      Outcome = "ok"      // it got through
	Timeout Outcome = "timeout" // no answer in time: the packets are dropped on the way
	Reset   Outcome = "reset"   // the connection was cut (a TCP reset) once it began
	Refused Outcome = "refused" // the port refused the connection
	TLS     Outcome = "tls"     // the TLS (REALITY) handshake failed
	DNS     Outcome = "dns"     // the server's name did not resolve
	Other   Outcome = "other"   // any other failure
)

// Outcomes in the order the admin sees them.
var Outcomes = []Outcome{OK, Timeout, Reset, Refused, TLS, DNS, Other}

// ParseOutcome reads an app's word for an outcome. A failure the panel has no word for is
// Other, so that an app may name new ones; ok is false only for "", which is no outcome.
func ParseOutcome(s string) (Outcome, bool) {
	if s == "" {
		return "", false
	}
	for _, o := range Outcomes {
		if s == string(o) {
			return o, true
		}
	}
	return Other, true
}

// Failed: the check did not get through.
func (o Outcome) Failed() bool { return o != OK }

// Handshake: the connection opened and its TLS (REALITY) handshake failed or was cut, as a
// DPI does to a site's name it blocks; a new site may help where a new port does not.
func (o Outcome) Handshake() bool { return o == TLS || o == Reset }

// RawNetwork is the network as an app reports it (the "network" of the endpoint's JSON),
// unchecked: NormalizeNetwork makes a Network of it.
type RawNetwork struct {
	MCC      string `json:"mcc,omitempty"`      // mobile country code of the network, 3 digits
	MNC      string `json:"mnc,omitempty"`      // mobile network code, 2 or 3 digits
	ASN      int64  `json:"asn,omitempty"`      // the autonomous system the device's address is in
	Operator string `json:"operator,omitempty"` // the operator's name as the system gives it
	Country  string `json:"country,omitempty"`  // ISO 3166-1 alpha-2
	Region   string `json:"region,omitempty"`   // ISO 3166-2 subdivision, "RU-MOW"
}

// Network is where a device was, as its app said, normalized and bounded; never an address.
type Network struct {
	// Operator is the key of the operator: "250-01" (MCC-MNC), "AS8359", or the operator's
	// name in lower case (letters, digits and single spaces, at most 32 runes); "" unknown,
	// and then the rest is "" too.
	Operator string
	Name     string // the operator's name for the admin, cleaned, at most 48 runes; "" none
	Country  string // ISO 3166-1 alpha-2 in upper case; "" unknown
	Region   string // ISO 3166-2 in upper case, of Country; "" unknown
}

// Key is n as the two-networks rule tells networks apart (NetworkKey).
func (n Network) Key() string { return NetworkKey(n.Operator, n.Country, n.Region) }

// NetworkKey is a network as the two-networks rule tells them apart: the operator in its
// place. "" when the operator is unknown: such a report counts in the sums, but it is no
// network of its own.
func NetworkKey(operator, country, region string) string {
	if operator == "" {
		return ""
	}
	return operator + "|" + country + "|" + region
}

// Report is one device's report as the endpoint read it, mapped to the panel's inbounds
// through the subscription's current profile.
type Report struct {
	User    int64  // the subscription's user: hashed in memory, never kept
	HWID    string // the device's id (X-Hwid); "" for an app that sends none: hashed in memory, never kept
	Network Network
	// Results are the servers of the report that are servers of the profile now, in the
	// report's order; an inbound reached at several addresses may come more than once.
	Results []Result
}

// Result is the check of one server of the subscription's profile.
type Result struct {
	Inbound   int64
	Node      int64
	Transport string // "tcp" or "udp": domain.InboundNetwork of the inbound
	Outcome   Outcome
	Ms        int // the latency of a check that got through, milliseconds; 0 unknown
}

// Ticket is what the panel answers a report with.
type Ticket struct {
	// Counted: the report went into the sums. It does not when the device already counted
	// in this bucket, when its subscription counted PerSubscription devices in it, or when
	// the subscription counts from another network (Lock).
	Counted bool
	Next    time.Duration // when the app should report again
}
