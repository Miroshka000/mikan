package autotune

import "encoding/json"

// Why is what the detector saw of an inbound when it changed it: the devices' activity, the
// mikan apps' reports, or both. An event keeps it as JSON (inbound_events.evidence), and the
// admin reads it as the reason of the change. The zero Why is an event the detector did not
// make: a move off a busy port, the stock site left, a target that failed its checks.
type Why struct {
	Activity *WhyActivity `json:"activity,omitempty"`
	Reports  *WhyReports  `json:"reports,omitempty"`
}

// WhyActivity is a Verdict as an event keeps it.
type WhyActivity struct {
	Blocked  int `json:"blocked"`
	Reached  int `json:"reached"`
	Networks int `json:"networks"`
}

// WhyReports is a ReportVerdict as an event keeps it.
type WhyReports struct {
	OK        int `json:"ok"`
	Blocked   int `json:"blocked"`
	Networks  int `json:"networks"`
	Handshake int `json:"handshake"`
	// Top are the networks of the blocked devices, the most first, at most WhyTop.
	Top []WhyNetwork `json:"top,omitempty"`
}

// WhyNetwork is one network of WhyReports.Top: its devreport.Network and how many of its
// devices were cut off.
type WhyNetwork struct {
	Operator string `json:"operator"`
	Name     string `json:"name,omitempty"`
	Country  string `json:"country,omitempty"`
	Region   string `json:"region,omitempty"`
	Blocked  int    `json:"blocked"`
}

// WhyTop is the most networks a Why names.
const WhyTop = 5

// Encode is w as inbound_events.evidence keeps it: "" for the zero Why.
func (w Why) Encode() string {
	if w.Activity == nil && w.Reports == nil {
		return ""
	}
	b, err := json.Marshal(w)
	if err != nil {
		return "" // plain structs of numbers and strings: never
	}
	return string(b)
}

// ParseWhy reads inbound_events.evidence. "", and what does not read (a shape of another
// version), is the zero Why: the reason of the change is then its event's alone.
func ParseWhy(s string) Why {
	var w Why
	if s == "" || json.Unmarshal([]byte(s), &w) != nil {
		return Why{}
	}
	return w
}
