package egress

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"regexp"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/fsutil"
)

const (
	// PolicyFile is the name of the policy's file in its directory. The directory is what the
	// panel and the proxy share: a file mounted by itself stays the old one after a rename.
	PolicyFile = "policy.json"
	// PolicyFormat is the format of the policy's file: a change of the keys of Doc is another one.
	PolicyFormat = 1
	// PolicyMaxBytes bounds the file.
	PolicyMaxBytes = 4 << 20
	// policyMode: the file goes from the panel's user to the proxy's, and the directory it lies
	// in is closed to everybody else.
	policyMode = 0o644
)

// Doc is a policy as the panel builds it and as its file holds it.
type Doc struct {
	Format int `json:"format"`
	// Seq grows with every policy the panel makes, over its restarts too, and is above zero: by
	// it the panel sees which one the proxy goes by.
	Seq      int64          `json:"seq"`
	Closed   Closed         `json:"closed"`
	Installs []Installation `json:"installs"`
}

// Installation is what one installation may reach. The list belongs to the build the host runs;
// an installation that is stopped, suspended or removed has none.
type Installation struct {
	IID string `json:"iid"`
	// Addr is its address on the bridge. An external one has none and gives "": its process does
	// not go out through the proxy, so Write leaves it out and net/fetch alone knows it.
	Addr   string `json:"addr"`
	Rules  []Rule `json:"rules,omitempty"`
	Budget Budget `json:"budget"`
}

// Policy is a Doc that NewPolicy has checked. It does not change, so many goroutines may ask it;
// a nil one lets nothing out.
type Policy struct {
	seq      int64
	closed   closedSet
	installs []Installation // rules normalized
	byIID    map[string]*Installation
	byAddr   map[netip.Addr]*Installation
}

// validIID is the host's grammar of ids (§2.2).
var validIID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// NewPolicy checks doc and makes a Policy of it. subnet is the addons' bridge: every address of an
// installation lies in it, and no two have the same one, as the address is all the proxy knows
// a request by.
func NewPolicy(doc Doc, subnet netip.Prefix) (*Policy, error) {
	if doc.Format != PolicyFormat || doc.Seq < 1 {
		return nil, fmt.Errorf("egress: a policy of format %d with seq %d", doc.Format, doc.Seq)
	}
	closed, err := doc.Closed.compile()
	if err != nil {
		return nil, fmt.Errorf("egress: %w", err)
	}
	p := &Policy{seq: doc.Seq, closed: closed, installs: make([]Installation, len(doc.Installs)),
		byIID: make(map[string]*Installation, len(doc.Installs)), byAddr: make(map[netip.Addr]*Installation, len(doc.Installs))}
	for i, in := range doc.Installs {
		if err := p.add(i, in, subnet); err != nil {
			return nil, fmt.Errorf("egress: installation %q: %w", in.IID, err)
		}
	}
	return p, nil
}

func (p *Policy) add(i int, in Installation, subnet netip.Prefix) error {
	switch {
	case !validIID.MatchString(in.IID):
		return errors.New("no iid has this form")
	case p.byIID[in.IID] != nil:
		return errors.New("the iid is repeated")
	}
	if err := in.Budget.check(); err != nil {
		return err
	}
	rules := make([]Rule, len(in.Rules))
	for n, r := range in.Rules {
		var err error
		if rules[n], err = r.normalize(); err != nil {
			return err
		}
	}
	in.Rules = rules
	p.installs[i] = in
	p.byIID[in.IID] = &p.installs[i]
	if in.Addr == "" {
		return nil
	}
	a, err := netip.ParseAddr(in.Addr)
	switch {
	case err != nil:
		return err
	case !subnet.Contains(a):
		return fmt.Errorf("the address %s is outside the bridge's %s", a, subnet)
	case p.byAddr[a] != nil:
		return fmt.Errorf("the address %s is %s's", a, p.byAddr[a].IID)
	}
	p.byAddr[a] = &p.installs[i]
	return nil
}

// Load reads the policy's file: strict JSON of at most PolicyMaxBytes in which every
// installation has an address on the bridge. A file that is not wholly right gives an error and
// no Policy: the caller then lets nothing out.
func Load(path string, subnet netip.Prefix) (*Policy, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, PolicyMaxBytes+1))
	if err != nil {
		return nil, err
	}
	return parse(raw, subnet)
}

func parse(raw []byte, subnet netip.Prefix) (*Policy, error) {
	var doc Doc
	if err := addontrust.DecodeStrict(raw, PolicyMaxBytes, &doc); err != nil {
		return nil, fmt.Errorf("egress: the policy: %w", err)
	}
	for _, in := range doc.Installs {
		if in.Addr == "" {
			return nil, fmt.Errorf("egress: installation %q has no address", in.IID)
		}
	}
	return NewPolicy(doc, subnet)
}

// Doc is the policy as its file holds it, without the installations that have no address on the
// bridge: the proxy knows an installation by nothing else. Nothing of it is to be changed in place.
func (p *Policy) Doc() Doc {
	doc := Doc{Format: PolicyFormat, Seq: p.seq, Closed: p.closed.lists, Installs: []Installation{}}
	for _, in := range p.installs {
		if in.Addr != "" {
			doc.Installs = append(doc.Installs, in)
		}
	}
	return doc
}

// Write replaces the policy's file with its Doc, so that the proxy reads the old one or the whole
// new one.
func (p *Policy) Write(path string) error {
	raw, err := json.Marshal(p.Doc())
	if err != nil {
		return err
	}
	if len(raw) > PolicyMaxBytes {
		return fmt.Errorf("egress: the policy is %d bytes, over its limit of %d", len(raw), PolicyMaxBytes)
	}
	return fsutil.WriteFileAtomic(path, raw, policyMode)
}

// Seq is the policy's number, 0 without one.
func (p *Policy) Seq() int64 {
	if p == nil {
		return 0
	}
	return p.seq
}

// PanelNames are the panel's names, normalized: what Options.Names gives a Local.
func (p *Policy) PanelNames() []string {
	if p == nil {
		return nil
	}
	return p.closed.lists.Panel
}

// Installs are the installations of the policy, in its order; they are not to be changed.
func (p *Policy) Installs() []Installation {
	if p == nil {
		return nil
	}
	return p.installs
}

// Source is the installation that calls from addr, the peer's address of its connection; false:
// none does (CodeSource).
func (p *Policy) Source(addr netip.Addr) (Installation, bool) {
	if p == nil {
		return Installation{}, false
	}
	in, ok := p.byAddr[addr.Unmap()]
	if !ok {
		return Installation{}, false
	}
	return *in, true
}

// Verdict is the host of a request as the rest of it goes by: the name to dial, to compare the
// SNI with and to write in the journal.
type Verdict struct {
	// Host is the normalized name; "" when the request named none.
	Host string
	// Mask is the mask of the list that lets the host and the port through; "" when an exact
	// rule does, or none.
	Mask string
}

// Has says whether the policy knows the installation iid. Of one it does not know everything is closed.
func (p *Policy) Has(iid string) bool { return p != nil && p.byIID[iid] != nil }

// Allow says whether the installation iid may connect to host, as the request has it, at port:
// CodeOK, or the first rule it breaks, without a look at DNS. Only a name of the list gets a
// code that says more than CodeHost. Where the name leads is for AddrPolicy to judge.
func (p *Policy) Allow(iid, host string, port int) (Verdict, Code) {
	name, err := manifest.NormalizeHost(host)
	if err != nil {
		return Verdict{}, CodeHost
	}
	v := Verdict{Host: name}
	if !p.Has(iid) {
		return v, CodeHost
	}
	mask, code := match(p.byIID[iid].Rules, name, port)
	if code != CodeOK {
		return v, code
	}
	v.Mask = mask
	return v, p.closed.name(name)
}
