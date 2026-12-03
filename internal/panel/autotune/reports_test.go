package autotune

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"mikan/internal/panel/devreport"
	"mikan/internal/panel/store/db"
)

// carrier is a network the apps report from: an operator in a region.
type carrier struct{ operator, name, country, region string }

var (
	mts     = carrier{"250-01", "MTS RUS", "RU", "RU-MOW"}
	megafon = carrier{"250-02", "MegaFon", "RU", "RU-NVS"}
	beeline = carrier{"250-99", "Beeline", "RU", "RU-SPE"}
	nowhere = carrier{"", "", "", ""} // an app that did not name the operator: no place either
)

// why is c as a Why names it, with blocked devices cut off on it.
func (c carrier) why(blocked int) WhyNetwork {
	return WhyNetwork{Operator: c.operator, Name: c.name, Country: c.country, Region: c.region, Blocked: blocked}
}

// windowStart is where the window of the verdicts below begins: a bucket's start.
const windowStart = 1_800_000_000

// reportRow is a device_reports row of inbound 1 in the window's first bucket: devices on c
// checked it with outcome o, and blocked of them were cut off from it alone.
func reportRow(c carrier, o devreport.Outcome, devices, blocked int32) db.DeviceReport {
	return db.DeviceReport{Bucket: windowStart, InboundID: 1, NodeID: 1, Operator: c.operator, OperatorName: c.name, Country: c.country,
		Region: c.region, Outcome: string(o), Devices: devices, Blocked: blocked, LastAt: windowStart + 60}
}

// inBucket is r in the bucket that starts at bucket.
func inBucket(bucket int64, r db.DeviceReport) db.DeviceReport {
	r.Bucket, r.LastAt = bucket, bucket+60
	return r
}

func TestReportVerdict(t *testing.T) {
	bucket := int64(devreport.Bucket / time.Second)
	ofInbound2 := func(r db.DeviceReport) db.DeviceReport {
		r.InboundID = 2
		return r
	}
	for _, c := range []struct {
		name    string
		changed int64 // the inbound's last change; 0: an hour before the window
		rows    []db.DeviceReport
		reached int // the devices the node saw get through to it (Verdict.Reached)
		want    ReportVerdict
		// cut and handshakes are what CutOff and Handshakes say of the verdict.
		cut, handshakes bool
	}{
		{
			name: "blocked on three networks",
			rows: []db.DeviceReport{reportRow(mts, devreport.Timeout, 2, 2), reportRow(beeline, devreport.Timeout, 1, 1), reportRow(megafon, devreport.Timeout, 1, 1),
				reportRow(mts, devreport.OK, 3, 0)},
			want: ReportVerdict{OK: 3, Blocked: 4, Networks: 3, Top: []WhyNetwork{mts.why(2), megafon.why(1), beeline.why(1)}},
			cut:  true,
		},
		{
			name: "two networks are two subscriptions: not enough",
			rows: []db.DeviceReport{reportRow(mts, devreport.Timeout, 2, 2), reportRow(beeline, devreport.Timeout, 1, 1)},
			want: ReportVerdict{Blocked: 3, Networks: 2, Top: []WhyNetwork{mts.why(2), beeline.why(1)}},
		},
		{
			name: "one network, however many devices on it",
			rows: []db.DeviceReport{reportRow(mts, devreport.Timeout, 40, 40)},
			want: ReportVerdict{Blocked: 40, Networks: 1, Top: []WhyNetwork{mts.why(40)}},
		},
		{
			name: "an operator the app did not name is no network",
			rows: []db.DeviceReport{reportRow(nowhere, devreport.Timeout, 5, 5), reportRow(mts, devreport.Timeout, 1, 1)},
			want: ReportVerdict{Blocked: 6, Networks: 1, Top: []WhyNetwork{mts.why(1)}},
		},
		{
			name: "a quarter of those that get through: 3 blocked against 12",
			rows: []db.DeviceReport{reportRow(mts, devreport.Timeout, 1, 1), reportRow(beeline, devreport.Refused, 1, 1), reportRow(megafon, devreport.Timeout, 1, 1),
				reportRow(mts, devreport.OK, 7, 0), reportRow(beeline, devreport.OK, 5, 0)},
			want: ReportVerdict{OK: 12, Blocked: 3, Networks: 3, Top: []WhyNetwork{mts.why(1), megafon.why(1), beeline.why(1)}},
			cut:  true,
		},
		{
			name: "a few failing next to many that get through: 3 blocked against 13",
			rows: []db.DeviceReport{reportRow(mts, devreport.Timeout, 1, 1), reportRow(beeline, devreport.Refused, 1, 1), reportRow(megafon, devreport.Timeout, 1, 1),
				reportRow(mts, devreport.OK, 8, 0), reportRow(beeline, devreport.OK, 5, 0)},
			want: ReportVerdict{OK: 13, Blocked: 3, Networks: 3, Top: []WhyNetwork{mts.why(1), megafon.why(1), beeline.why(1)}},
		},
		{
			name:    "the devices the node saw get through count with the reports: 3 blocked against 12",
			rows:    []db.DeviceReport{reportRow(mts, devreport.Timeout, 1, 1), reportRow(beeline, devreport.Refused, 1, 1), reportRow(megafon, devreport.Timeout, 1, 1)},
			reached: 12,
			want:    ReportVerdict{Blocked: 3, Networks: 3, Top: []WhyNetwork{mts.why(1), megafon.why(1), beeline.why(1)}, Reached: 12},
			cut:     true,
		},
		{
			name:    "the node's own traffic outweighs the apps: 3 blocked against 13",
			rows:    []db.DeviceReport{reportRow(mts, devreport.Timeout, 1, 1), reportRow(beeline, devreport.Refused, 1, 1), reportRow(megafon, devreport.Timeout, 1, 1)},
			reached: 13,
			want:    ReportVerdict{Blocked: 3, Networks: 3, Top: []WhyNetwork{mts.why(1), megafon.why(1), beeline.why(1)}, Reached: 13},
		},
		{
			name: "failed where the node's other inbounds failed too",
			rows: []db.DeviceReport{reportRow(mts, devreport.Timeout, 4, 0), reportRow(beeline, devreport.DNS, 2, 0)},
			want: ReportVerdict{},
		},
		{
			name: "handshakes are the blocked devices' tls and reset failures",
			rows: []db.DeviceReport{reportRow(mts, devreport.TLS, 3, 2), reportRow(beeline, devreport.Reset, 1, 1), reportRow(megafon, devreport.TLS, 1, 1),
				reportRow(beeline, devreport.TLS, 5, 0), reportRow(mts, devreport.Timeout, 1, 1)},
			want:       ReportVerdict{Blocked: 5, Networks: 3, Handshake: 4, Top: []WhyNetwork{mts.why(3), megafon.why(1), beeline.why(1)}},
			cut:        true,
			handshakes: true,
		},
		{
			name: "timeouts mostly: the port, not the site",
			rows: []db.DeviceReport{reportRow(mts, devreport.TLS, 1, 1), reportRow(beeline, devreport.Timeout, 2, 2), reportRow(megafon, devreport.Timeout, 1, 1)},
			want: ReportVerdict{Blocked: 4, Networks: 3, Handshake: 1, Top: []WhyNetwork{beeline.why(2), mts.why(1), megafon.why(1)}},
			cut:  true,
		},
		{
			name: "a bucket that started before the window",
			rows: []db.DeviceReport{inBucket(windowStart-bucket, reportRow(mts, devreport.Timeout, 1, 1)), reportRow(beeline, devreport.Timeout, 1, 1)},
			want: ReportVerdict{Blocked: 1, Networks: 1, Top: []WhyNetwork{beeline.why(1)}},
		},
		{
			name:    "a bucket that started before the inbound's last change",
			changed: windowStart + 1,
			rows:    []db.DeviceReport{reportRow(mts, devreport.Timeout, 1, 1), inBucket(windowStart+bucket, reportRow(beeline, devreport.Timeout, 1, 1))},
			want:    ReportVerdict{Blocked: 1, Networks: 1, Top: []WhyNetwork{beeline.why(1)}},
		},
		{
			name: "another inbound's rows",
			rows: []db.DeviceReport{ofInbound2(reportRow(mts, devreport.Timeout, 1, 1)), reportRow(beeline, devreport.Timeout, 1, 1)},
			want: ReportVerdict{Blocked: 1, Networks: 1, Top: []WhyNetwork{beeline.why(1)}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := db.Inbound{ID: 1, UpdatedAt: windowStart - 3600}
			if c.changed != 0 {
				x.UpdatedAt = c.changed
			}
			got := reportVerdict(x, c.rows, windowStart)
			got.Reached = c.reached // what detect adds of the node's activity
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
			if got.CutOff() != c.cut || got.Handshakes() != c.handshakes {
				t.Fatalf("cut off %v, handshakes %v", got.CutOff(), got.Handshakes())
			}
		})
	}
}

// The networks of the blocked devices come the most first, then by their key, at most WhyTop
// of them; a network's name is the latest one its rows give, of any outcome.
func TestReportVerdictTop(t *testing.T) {
	x := db.Inbound{ID: 1}
	var rows []db.DeviceReport
	for _, n := range []struct {
		operator string
		blocked  int32
	}{{"250-07", 1}, {"250-02", 3}, {"250-05", 3}, {"250-03", 2}, {"250-04", 5}, {"250-06", 1}, {"250-01", 4}} {
		rows = append(rows, reportRow(carrier{n.operator, "", "RU", "RU-MOW"}, devreport.Timeout, n.blocked, n.blocked))
	}
	v := reportVerdict(x, rows, windowStart)
	var got []string
	for _, n := range v.Top {
		got = append(got, fmt.Sprintf("%s/%d", n.Operator, n.Blocked))
	}
	if want := []string{"250-04/5", "250-01/4", "250-02/3", "250-05/3", "250-03/2"}; v.Networks != 7 || !reflect.DeepEqual(got, want) {
		t.Fatalf("%d networks, top %v, want 7 and %v", v.Networks, got, want)
	}

	named := func(name string, lastAt int64, o devreport.Outcome, devices, blocked int32) db.DeviceReport {
		r := reportRow(mts, o, devices, blocked)
		r.OperatorName, r.LastAt = name, lastAt
		return r
	}
	v = reportVerdict(x, []db.DeviceReport{
		named("MTS", windowStart+60, devreport.Timeout, 1, 1),
		named("MTS RUS", windowStart+300, devreport.OK, 4, 0),
		named("", windowStart+500, devreport.Refused, 1, 1), // an app that named no operator
		reportRow(beeline, devreport.Timeout, 1, 1),
	}, windowStart)
	if want := []WhyNetwork{mts.why(2), beeline.why(1)}; !reflect.DeepEqual(v.Top, want) {
		t.Fatalf("top %+v, want %+v", v.Top, want)
	}
}

// Two networks the detector counts are two subscriptions: a subscription stays on the
// network it last counted from for longer than the detector looks back, a bucket included.
func TestReportLockOutlastsTheWindow(t *testing.T) {
	if window := DefaultOptions().Window; devreport.Lock <= window+devreport.Bucket {
		t.Fatalf("devreport.Lock %s, the window %s and a bucket %s", devreport.Lock, window, devreport.Bucket)
	}
}
