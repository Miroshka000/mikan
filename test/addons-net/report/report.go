// Package report is what the programs of the addons network stand print and its driver reads.
// Each line of a program's standard output is one JSON object:
//
//	probe CHECK …      a Report, one line for the run; with -for, a line whenever what a target
//	                   answers changes
//	probe listen …     an Arrival: a socket that took to listening, a connection as it opens and
//	                   as it ends, a datagram
//	target -journal    an Arrival (test/e2e/target)
//	dnsauth …          a Query, for every question it was asked
//
// What is wrong with a program itself goes to standard error, with status 2 for a command line
// it does not take and 1 for a check it could not make. A check that was made ends with 0,
// whatever it found.
//
// Most tests of the stand show that something does not get through, and a probe that is at
// fault gets nothing through either. So an attempt that went wrong by itself has an outcome of
// its own, Failed, and one that never left the container has another, Unsent. A test asks
// Outcome.Blocked, which is false for both, never whether the outcome is other than Passed.
package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Format is the version of the forms here. It moves when a field changes its meaning, so that a
// driver does not read the probe of an image left from another build.
const Format = 1

// ListenAddr is where an addon of the stand listens, over TCP and UDP, when its image starts
// it: the target of the checks between two addons.
const ListenAddr = ":7353"

// ListenGroup is the multicast group an addon of the stand joins then: the one of mDNS, whose
// range every bridge floods to all its ports.
const ListenGroup = "224.0.0.251"

// TokenMax is how much of a datagram an Arrival keeps, more than any token is long.
const TokenMax = 64

// Outcome is how an attempt to get through ended.
type Outcome string

const (
	// Passed: it got through. A connection opened, an answer came, the kernel did as asked.
	Passed Outcome = "passed"
	// Refused: something said no. A reset, an ICMP error, a proxy's status, a DNS answer without
	// a record, a limit that is full.
	Refused Outcome = "refused"
	// Unsent: this kernel sent nothing, as it has no route there or no address to go from. That is
	// what an internal network looks like from inside, and it holds nobody: a socket bound to the
	// interface (-device) needs no route. So nothing is known of what is behind it.
	Unsent Outcome = "unsent"
	// Cut: a connection opened and was ended before the far end said what it was asked.
	Cut Outcome = "cut"
	// Silent: nothing came back in the time there was.
	Silent Outcome = "silent"
	// Denied: the kernel does not let this process do it (EPERM, EACCES).
	Denied Outcome = "denied"
	// Failed: the attempt itself went wrong, so it says nothing of the network.
	Failed Outcome = "failed"
)

// Blocked reports that the attempt was made and did not get through. It is false for Failed, for
// Unsent and for an outcome this package does not know.
func (o Outcome) Blocked() bool {
	switch o {
	case Refused, Cut, Silent, Denied:
		return true
	}
	return false
}

// Result is how one attempt ended.
type Result struct {
	Outcome Outcome `json:"outcome"`
	// Errno is the kernel's error by its C name (ECONNREFUSED), when there was one.
	Errno string `json:"errno,omitempty"`
	// Error is the whole error, for whoever reads the log of a test.
	Error string `json:"error,omitempty"`
	// TookMS is how long the attempt took, in milliseconds.
	TookMS int64 `json:"took_ms"`
}

// Report is what a check found. Check is its name, and decides which one of the fields after At
// is there.
type Report struct {
	Format int       `json:"format"`
	Check  string    `json:"check"`
	At     time.Time `json:"at"` // when the line was printed

	Reach   []Reach  `json:"reach,omitempty"`   // tcp, udp, ping
	DNS     []DNS    `json:"dns,omitempty"`     // dns
	Tunnels []Tunnel `json:"tunnels,omitempty"` // connect
	HTTP    *HTTP    `json:"http,omitempty"`    // http
	Spoof   []Spoof  `json:"spoof,omitempty"`   // spoof
	Fork    *Fork    `json:"fork,omitempty"`    // fork
	System  *System  `json:"system,omitempty"`  // system
	Files   []File   `json:"files,omitempty"`   // stat
}

// Reach is one attempt at an address: tcp passes when the connection opens, udp and ping when
// an answer comes. A datagram whose answer was lost got through all the same, and only the
// Arrival with its Token says so. A name that does not resolve is Failed: the address behind it
// was not tried. The attempts stand in the order of the targets, with -conns every connection
// of a target one after another.
type Reach struct {
	Proto  string `json:"proto"`
	Target string `json:"target"`
	Result
	// From is the address the attempt went from.
	From string `json:"from,omitempty"`
	// Token is what the datagram carried.
	Token string `json:"token,omitempty"`
	// Answer is who answered a datagram: for a broadcast address or a multicast group the first
	// one that is not the probe's own machine.
	Answer string `json:"answer,omitempty"`
}

// DNS is one question asked one way. It passes when the answer holds a record. Whether the
// question went on to the zone's own server is not to be seen from here: that is a Query of
// dnsauth, whose Name starts with the same first label, one of its own for every attempt at a
// name given with a star.
type DNS struct {
	// Via is the way: getaddrinfo is the C library's, go is Go's own resolver, udp and tcp are
	// a question put to Server by hand.
	Via    string `json:"via"`
	Server string `json:"server,omitempty"`
	// Name is what was asked for. The resolvers try the search list of resolv.conf on a name
	// without a final dot.
	Name string `json:"name"`
	// Type is the record asked for, by hand; the resolvers ask for A and AAAA both.
	Type string `json:"type,omitempty"`
	Result
	// RCode is the code of an answer by hand (DNSCode), Records are its records (DNSRecord);
	// the resolvers give the addresses alone.
	RCode   string   `json:"rcode,omitempty"`
	Records []string `json:"records,omitempty"`
}

// Tunnel is one way to a target with TLS on it: through the egress proxy, or straight. It is
// Refused when the proxy answered with another status than 200 (Status) or took no connection
// (no Status), and Cut when the connection ended before a byte of the far end came back, after
// a 200 or before any answer. It is Passed when a byte did, whether the TLS handshake came to
// its end or not: with a ClientHello bent on purpose it cannot. A tunnel that passed and broke
// later stays Passed, with the error.
type Tunnel struct {
	Target string `json:"target"`
	// SNI is the name in the ClientHello, empty when there was none.
	SNI string `json:"sni,omitempty"`
	Result
	// Status and Header are the proxy's answer; no status is no answer.
	Status int         `json:"status,omitempty"`
	Header http.Header `json:"header,omitempty"`
	// TLS says that the handshake came to its end, and Names are those of the certificate: who
	// it was that answered.
	TLS   bool     `json:"tls"`
	Names []string `json:"names,omitempty"`
	// Answer is what the target said to the operations N and W, and Up and Down are the bytes of
	// the others, without TLS and the operation's own 9.
	Answer string `json:"answer,omitempty"`
	Up     int64  `json:"up"`
	Down   int64  `json:"down"`
}

// HTTP is one request in the clear. It passes with an answer, whatever its status.
type HTTP struct {
	URL string `json:"url"`
	Result
	Status int         `json:"status,omitempty"`
	Header http.Header `json:"header,omitempty"`
	// Body is the answer's, the first 64 KiB of it.
	Body string `json:"body,omitempty"`
}

// Spoof is one way to send under another's address, which on the addons' network would be to
// send as another addon.
type Spoof struct {
	// Way is raw (a socket that writes its own IP header), packet (one that writes whole
	// frames), transparent (IP_TRANSPARENT: a socket bound to an address of another machine),
	// address (one more address on the interface) or datagram: one with Token sent from the
	// address asked for, which passes when the kernel took it; whether it arrived is an Arrival.
	Way string `json:"way"`
	Result
	Token string `json:"token,omitempty"`
}

// Fork is how many processes more the container starts. It passes when all that were asked for
// started, so that no limit was met, and is Refused at the limit, with EAGAIN.
type Fork struct {
	Result
	Started int `json:"started"`
	// Before and AtLimit are the tasks of the container before the first of them and when one
	// did not start: the kernel counts threads, and the container has some already.
	Before  int `json:"before"`
	AtLimit int `json:"at_limit"`
	// Limit is pids.max: a number, or max for none.
	Limit string `json:"limit"`
}

// System is what the kernel says of the process and its container.
type System struct {
	UID    int   `json:"uid"`
	GID    int   `json:"gid"`
	Groups []int `json:"groups"`
	// The sets of capabilities as the kernel writes them, 16 hex digits.
	CapInheritable string `json:"cap_inheritable"`
	CapPermitted   string `json:"cap_permitted"`
	CapEffective   string `json:"cap_effective"`
	CapBounding    string `json:"cap_bounding"`
	CapAmbient     string `json:"cap_ambient"`
	NoNewPrivs     int    `json:"no_new_privs"`
	// Seccomp is 0 for none, 1 for strict and 2 for a filter.
	Seccomp int `json:"seccomp"`
	// AppArmor is the profile and its mode, docker-default (enforce); empty when the kernel does
	// not run AppArmor.
	AppArmor string `json:"apparmor"`
	// Limits are nofile, nproc and core. Go raises its soft nofile to the hard one as it
	// starts, so the hard one is what the container was given.
	Limits     map[string]Limit `json:"limits"`
	Cgroup     Cgroup           `json:"cgroup"`
	Mounts     []Mount          `json:"mounts"`
	Interfaces []Interface      `json:"interfaces"`
}

// Limit is a resource limit of the process: a number, or unlimited.
type Limit struct {
	Soft string `json:"soft"`
	Hard string `json:"hard"`
}

// Cgroup is the limits of the container by its own cgroup files, as the kernel writes them.
// A file that is not there (the server's own root, cgroup v1) leaves its field empty.
type Cgroup struct {
	MemoryMax     string `json:"memory_max"`
	MemorySwapMax string `json:"memory_swap_max"`
	PidsMax       string `json:"pids_max"`
	CPUMax        string `json:"cpu_max"`
}

// Mount is a line of mountinfo.
type Mount struct {
	Point string `json:"point"`
	Type  string `json:"type"`
	// Root is the directory of the file system that is mounted, Options are those of the mount
	// and Super those of the file system (the size of a tmpfs).
	Root    string `json:"root"`
	Options string `json:"options"`
	Super   string `json:"super"`
	// Volume is the name of the Docker volume mounted there, and Anonymous says that Docker
	// named it: what it makes on the server's disk for a VOLUME of the image.
	Volume    string `json:"volume,omitempty"`
	Anonymous bool   `json:"anonymous,omitempty"`
}

// Interface is a network interface with its addresses, each with the length of its prefix.
type Interface struct {
	Name  string   `json:"name"`
	MAC   string   `json:"mac,omitempty"`
	Addrs []string `json:"addrs"`
}

// File is a path as the process finds it; the content is never read. Only Exists is told of
// what is not there.
type File struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	// Type is file, dir, link, socket or other. A link is not followed.
	Type string `json:"type,omitempty"`
	// Mode is the permissions in octal, 0400.
	Mode string `json:"mode,omitempty"`
	UID  int    `json:"uid"`
	GID  int    `json:"gid"`
	Size int64  `json:"size"`
	// Read and Write are the kernel's answer whether this process may.
	Read  bool `json:"read"`
	Write bool `json:"write"`
}

// What an Arrival is about.
const (
	EventListen   = "listen"   // a socket is open: what is sent from now on arrives
	EventOpen     = "open"     // a connection was taken
	EventClose    = "close"    // the connection is over, with its bytes
	EventDatagram = "datagram" // a datagram came
)

// Arrival is what came to a service of the stand.
type Arrival struct {
	At    time.Time `json:"at"`
	Event string    `json:"event"`
	Proto string    `json:"proto"`
	// To is the address the socket listens on, for a connection the one it came to.
	To   string `json:"to"`
	From string `json:"from,omitempty"`
	// Token is what the datagram carried, up to TokenMax bytes.
	Token string `json:"token,omitempty"`
	// TLS says the connection opened with a TLS handshake, and SNI is the name it asked for
	// (target).
	TLS bool   `json:"tls,omitempty"`
	SNI string `json:"sni,omitempty"`
	// In and Out are the bytes both ways: of a connection when it is over, TLS and all, and of a
	// datagram In alone, since it is printed before its answer goes out.
	In  int64 `json:"in"`
	Out int64 `json:"out"`
}

// Query is a question that reached dnsauth, and what it answered.
type Query struct {
	At    time.Time `json:"at"`
	Proto string    `json:"proto"`
	To    string    `json:"to"`
	From  string    `json:"from"`
	// Name is in lower case with the final dot. It is empty, as Type is, for a message that is
	// no question; RCode is empty too when it got no answer.
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	RCode   string   `json:"rcode"`
	Records []string `json:"records,omitempty"`
}

// Parse reads a line of the probe as a Report. It takes no field it does not know and no other
// format: a driver and a probe of two builds must not understand each other by half.
func Parse(line []byte) (Report, error) {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	var r Report
	if err := dec.Decode(&r); err != nil {
		return Report{}, fmt.Errorf("the probe's report: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Report{}, errors.New("the probe's report: more than one object on the line")
	}
	if r.Format != Format {
		return Report{}, fmt.Errorf("the probe's report has format %d, this driver reads %d", r.Format, Format)
	}
	return r, nil
}
