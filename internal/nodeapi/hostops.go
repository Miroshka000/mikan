package nodeapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"mikan/internal/textutil"
)

// What the panel and its nodes can show and do about the server they run on without SSH:
// their own logs, the host's `mikan doctor` and a restart of the containers. The doctor and
// the restart go through files that the host's systemd units watch (internal/hostchan);
// the node API only carries the questions.

// Limits of the log answer: a tail is at most the buffer's size.
const (
	DefaultLogTail = 200
	MaxLogTail     = 2000
)

// LogLine is one line of a process's log, with its secrets already cut out.
type LogLine struct {
	At    time.Time `json:"at"`
	Level string    `json:"level" doc:"DEBUG, INFO, WARN или ERROR"`
	Text  string    `json:"text" doc:"Строка целиком, как её пишет slog, без секретов"`
}

// Logs answers GET /v1/logs?tail=N: the last N lines, oldest first.
type Logs struct {
	Lines []LogLine `json:"lines"`
}

// The levels of a line of the host's report.
const (
	HostOK    = "ok"
	HostWarn  = "warn"
	HostError = "error"
)

// HostItem is one line of `mikan doctor`.
type HostItem struct {
	Level  string `json:"level" enum:"ok,warn,error"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty" doc:"Что сделать; пусто, если всё хорошо"`
}

// HostReport is what `mikan doctor --json` said about the server of a panel or a node:
// Docker, containers, ports, the firewall, the clock, DNS, GitHub and GHCR, disk and memory.
type HostReport struct {
	ID       string     `json:"id" doc:"Заявка, на которую это ответ"`
	At       string     `json:"at" doc:"RFC 3339"`
	Version  string     `json:"version"`
	Kind     string     `json:"kind" enum:"panel,node"`
	Errors   int        `json:"errors"`
	Warnings int        `json:"warnings"`
	Items    []HostItem `json:"items"`
}

// Limits of a report: the host writes a few dozen short lines; the panel keeps and shows
// whatever it reads, so a damaged file must not fill its pages.
const (
	MaxHostItems  = 64
	MaxHostField  = 200
	MaxHostDetail = 1000
)

// Clean returns the report with known levels and fields of a sane length, and the counts
// worked out from the items instead of taken from the file; false when it is no report
// of a panel or a node.
func (r HostReport) Clean() (HostReport, bool) {
	if r.Kind != "panel" && r.Kind != "node" {
		return HostReport{}, false
	}
	r.ID, r.At, r.Version = textutil.Clip(r.ID, 64), textutil.Clip(r.At, 64), textutil.Clip(r.Version, 64)
	items := make([]HostItem, 0, min(len(r.Items), MaxHostItems))
	r.Errors, r.Warnings = 0, 0
	for _, it := range r.Items {
		if len(items) == MaxHostItems {
			break
		}
		switch it.Level {
		case HostOK:
		case HostWarn:
			r.Warnings++
		case HostError:
			r.Errors++
		default:
			it.Level = HostWarn
			r.Warnings++
		}
		it.Label, it.Fix = textutil.Clip(it.Label, MaxHostField), textutil.Clip(it.Fix, MaxHostDetail)
		it.Detail = textutil.Clip(it.Detail, MaxHostDetail)
		items = append(items, it)
	}
	r.Items = items
	return r, true
}

// RestartAccepted answers POST /v1/restart: the request is written, and the host restarts
// the containers a moment later.
type RestartAccepted struct {
	ID string `json:"id"`
}

// Logs asks the node for the last tail lines of its log. Nodes that predate it answer 404
// (a *StatusError).
func (c *Client) Logs(ctx context.Context, tail int) (Logs, error) {
	var r Logs
	q := url.Values{"tail": {strconv.Itoa(tail)}}
	err := c.do(ctx, http.MethodGet, "/v1/logs?"+q.Encode(), nil, &r, 10*time.Second)
	return r, err
}

// HostDoctor has the host of the node run `mikan doctor` and returns its report; it takes
// up to a minute. Nodes that predate it answer 404, a host without the unit that runs it
// *Error{Code: CodeDoctorTimeout}, one that is being asked already CodeDoctorBusy.
func (c *Client) HostDoctor(ctx context.Context) (HostReport, error) {
	var r HostReport
	err := c.do(ctx, http.MethodPost, "/v1/doctor", nil, &r, 75*time.Second)
	return r, err
}

// HostRestart has the host of the node restart its containers, the node's included.
func (c *Client) HostRestart(ctx context.Context) (RestartAccepted, error) {
	var r RestartAccepted
	err := c.do(ctx, http.MethodPost, "/v1/restart", nil, &r, 10*time.Second)
	return r, err
}

// The codes of the host operations of a node.
const (
	// CodeDoctorTimeout: the host did not answer in time: its unit is missing (an older
	// installer: mikan update brings it) or stuck.
	CodeDoctorTimeout = "doctor_timeout"
	// CodeDoctorBusy: a doctor run is going on already.
	CodeDoctorBusy = "doctor_busy"
	// CodeRestartPending: an earlier restart request has not been taken yet.
	CodeRestartPending = "restart_pending"
	// CodeHostUnavailable: the node has no directory the host watches (tests, development).
	CodeHostUnavailable = "host_unavailable"
)

// The support terminal on a node: the panel opens a stream to the shell of the node's host
// through the node's API (the panel-only TLS channel), and reads the recordings the host's
// agent made. The stream is the agent's own frames (internal/hostchan), which the node only
// passes on.

// TerminalProtocol is the Upgrade of POST /v1/terminal: after the 101 answer the connection
// is the frame stream, until either side closes it.
const TerminalProtocol = "mikan-terminal"

// TerminalOpen is what the panel asks a node for: the grant the session belongs to, the
// target (node:<id>) and when the grant ends, in unix seconds; the host's agent ends the
// session then.
type TerminalOpen struct {
	GrantID   int64
	Target    string
	ExpiresAt int64
}

// RecordingInfo is one recording of a terminal session on a server.
type RecordingInfo struct {
	Name    string    `json:"name" doc:"<доступ>-<время>.cast"`
	GrantID int64     `json:"grant_id" doc:"Доступ, под которым шла сессия"`
	At      time.Time `json:"at" doc:"Когда сессия началась"`
	Size    int64     `json:"size" doc:"Байт"`
}

// RecordingList answers GET /v1/recordings, the newest first.
type RecordingList struct {
	Recordings []RecordingInfo `json:"recordings"`
}

// The codes of the terminal of a node.
const (
	// CodeTerminalBusy: a session is open on this node's server.
	CodeTerminalBusy = "terminal_busy"
	// CodeTerminalTimeout: the host's agent did not come up: its unit is missing (an older
	// installer: mikan update brings it).
	CodeTerminalTimeout = "terminal_timeout"
	// CodeTerminalOff: the node's host does not allow the support terminal; root there
	// allows it for a while: mikan support-access on --for 24h.
	CodeTerminalOff = "terminal_off"
	// CodeNoRecording: there is no such recording.
	CodeNoRecording = "no_recording"
)

// Terminal opens a terminal session on the node's host and returns its stream (frames, see
// hostchan.ReadFrame); closing it ends the session. Nodes that predate it answer 404 (a
// *StatusError); a node whose host has a session open *Error{Code: CodeTerminalBusy}, one
// whose host does not allow the terminal CodeTerminalOff, one whose host has no agent
// CodeTerminalTimeout or CodeHostUnavailable.
func (c *Client) Terminal(ctx context.Context, o TerminalOpen) (net.Conn, error) {
	q := url.Values{
		"grant":   {strconv.FormatInt(o.GrantID, 10)},
		"target":  {o.Target},
		"expires": {strconv.FormatInt(o.ExpiresAt, 10)},
	}
	req := &http.Request{
		Method: http.MethodPost, URL: &url.URL{Path: "/v1/terminal", RawQuery: q.Encode()}, Host: "node",
		Header: http.Header{"Connection": {"Upgrade"}, "Upgrade": {TerminalProtocol}},
	}
	// The node waits for its host's agent for about ten seconds before it answers.
	return c.upgrade(ctx, req, http.StatusSwitchingProtocols, 20*time.Second)
}

// Recordings lists the recordings on the node's host.
func (c *Client) Recordings(ctx context.Context) (RecordingList, error) {
	var r RecordingList
	err := c.do(ctx, http.MethodGet, "/v1/recordings", nil, &r, 10*time.Second)
	return r, err
}

// Recording returns one recording (an asciicast v2 file), at most MaxResponse bytes; a
// *Error{Code: CodeNoRecording} when the node has none of that name.
func (c *Client) Recording(ctx context.Context, name string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	path := "/v1/recordings/" + url.PathEscape(name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e Error
		if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e) == nil && e.Code != "" {
			return nil, &e
		}
		return nil, &StatusError{Method: http.MethodGet, Path: path, Status: resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxResponse {
		return nil, ErrTooLarge
	}
	return raw, nil
}
