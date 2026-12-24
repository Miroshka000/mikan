package v3migrate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/secure"
	"mikan/internal/release"
)

// Basis is what the host wrote a plan for.
type Basis string

// The values of Basis.
const (
	BasisUpdate     Basis = "update"      // an update from before v3
	BasisPostUpdate Basis = "post_update" // an image of v3 an older host started
	BasisRestore    Basis = "restore"     // data of before v3 that a restore brought back
	BasisRequest    Basis = "request"     // the panel asked (StateNeedPlan)
)

// Ack is how the admin confirmed that addons stop.
type Ack string

// The values of Ack.
const (
	AckNone     Ack = "none"
	AckTerminal Ack = "terminal"
	AckFlag     Ack = "flag"
)

// Holder is who has the bot once the move is over.
type Holder string

// The values of Holder.
const (
	HolderKeep     Holder = "keep"     // whoever has it now
	HolderOfficial Holder = "official" // the official bot
	HolderNone     Holder = "none"
)

// Plan is what becomes of the addons of protocols 1 and 2 on this server (plan.json): the host's word,
// confirmed by the admin. What it says of an official addon the panel verifies by the documents beside
// it; its own checks are of the form alone.
type Plan struct {
	Format int `json:"format" strict:"required"`
	// ID is another one in every plan the host writes.
	ID string `json:"id" strict:"required"`
	// At is when it was written, in unix milliseconds.
	At int64 `json:"at" strict:"required"`
	// Release is the version of mikan the server moves to.
	Release string `json:"release" strict:"required"`
	// FromRelease is the version before, "" when the host does not know it.
	FromRelease string `json:"from_release,omitempty"`
	Basis       Basis  `json:"basis" strict:"required"`
	Ack         Ack    `json:"ack" strict:"required"`
	Holder      Holder `json:"holder" strict:"required"`
	// HostFeatures is what the host can do (host_features.yaml): state.json does not tell before the mark.
	HostFeatures []string `json:"host_features" strict:"required"`
	// Docs are the signed documents of the catalog; nil only in a plan that brings no official addon.
	Docs *PlanDocs `json:"docs,omitempty"`
	// Adopt are the official addons that go over with their data.
	Adopt []PlanItem `json:"adopt" strict:"required"`
	// Install are official addons the server did not have. The iid of one is the catalog's: where a
	// stopped addon has it, the panel gives another.
	Install []PlanItem `json:"install" strict:"required"`
	// Stop are the addons that stay behind.
	Stop []PlanStop `json:"stop" strict:"required"`
	// OldBridge is the network the containers of protocol 2 ran in, nil where there was none.
	OldBridge *PlanBridge `json:"old_bridge,omitempty"`
}

// PlanDocs names the files of DocumentDir that prove the catalog; a .sig file is a document as well.
type PlanDocs struct {
	Index        string `json:"index" strict:"required"`
	IndexSig     string `json:"index_sig" strict:"required"`
	Timestamp    string `json:"timestamp" strict:"required"`
	TimestampSig string `json:"timestamp_sig" strict:"required"`
}

// PlanItem is a version of an official addon. Its hashes name files of DocumentDir; the signature of
// the manifest is in the addon's document.
type PlanItem struct {
	IID     string `json:"iid" strict:"required"`
	Ref     string `json:"ref" strict:"required"`
	Version string `json:"version" strict:"required"`
	// Digest is the image's.
	Digest         string `json:"digest" strict:"required"`
	ManifestSHA256 string `json:"manifest_sha256" strict:"required"`
	DocSHA256      string `json:"doc_sha256" strict:"required"`
	// PublisherDocSHA256 is "" where the addon's document names none.
	PublisherDocSHA256 string `json:"publisher_doc_sha256,omitempty"`
	// From is what the addon was; nil for an addon the server did not have, and for one the host runs as
	// protocol 3 while the database does not know it, as after a restore of the database alone.
	From *PlanFrom `json:"from"`
}

// PlanFrom is the entry of an addon in the state of the host before v3 (OfficialOf).
type PlanFrom struct {
	Protocol int    `json:"protocol" strict:"required"`
	Source   string `json:"source" strict:"required"`
	Image    string `json:"image" strict:"required"`
	Version  string `json:"version" strict:"required"`
	Digest   string `json:"digest" strict:"required"`
}

// PlanStop is an addon that stops, by its entry in the state of the host before v3. What the entry did
// not have in its form is "" here.
type PlanStop struct {
	IID      string `json:"iid" strict:"required"`
	Protocol int    `json:"protocol" strict:"required"`
	Source   string `json:"source" strict:"required"`
	Kind     string `json:"kind" strict:"required"`
	Version  string `json:"version" strict:"required"`
	Image    string `json:"image" strict:"required"`
	Digest   string `json:"digest" strict:"required"`
	// Listen is where the panel called it, on 127.0.0.1.
	Listen string `json:"listen" strict:"required"`
}

// PlanBridge is a network of Docker's.
type PlanBridge struct {
	Subnet string `json:"subnet" strict:"required"`
}

// ReadPlan reads the plan the host has put in dir, addons/ of the panel's data directory. The error is
// fs.ErrNotExist while there is none.
func ReadPlan(dir string) (Plan, error) {
	data, err := readFile(at(dir, PlanFile), planMaxBytes)
	if err != nil {
		return Plan{}, fmt.Errorf("v3migrate: %w", err)
	}
	p, err := parsePlan(data)
	if err != nil {
		return Plan{}, fmt.Errorf("v3migrate: %s: %w: %w", PlanFile, errPlanForm, err)
	}
	return p, nil
}

// errPlanForm: plan.json is no plan.
var errPlanForm = errors.New("not in the form of a plan")

func parsePlan(data []byte) (Plan, error) {
	var p Plan
	if err := addontrust.DecodeStrict(data, planMaxBytes, &p); err != nil {
		return Plan{}, err
	}
	if err := p.check(); err != nil {
		return Plan{}, err
	}
	return p, nil
}

// errOtherBytes: a file of DocumentDir is not what its name says.
var errOtherBytes = errors.New("the bytes are others")

// ReadDocument is the document of DocumentDir with these bytes, by a hash a plan names. The error is
// fs.ErrNotExist when it is not there: the host may have put a new plan in the place of the one read.
func ReadDocument(dir, sha256 string) ([]byte, error) {
	if !formSHA256.MatchString(sha256) {
		return nil, fmt.Errorf("v3migrate: %q is no sha256", sha256)
	}
	data, err := readFile(at(dir, DocumentDir+"/"+sha256), documentMaxBytes)
	if err != nil {
		return nil, fmt.Errorf("v3migrate: %w", err)
	}
	if len(data) > documentMaxBytes || secure.SHA256Hex(string(data)) != sha256 {
		return nil, fmt.Errorf("v3migrate: %s/%s: %w", DocumentDir, sha256, errOtherBytes)
	}
	return data, nil
}

// RemovePlan takes the plan of id away with its documents, once the move is over: over a database of
// before the move it would begin anew, by old versions. Another plan, which the host has put there since,
// stays.
func RemovePlan(dir, id string) error {
	p, err := ReadPlan(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || p.ID != id {
		return err
	}
	if err := os.Remove(at(dir, PlanFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("v3migrate: %w", err)
	}
	if err := os.RemoveAll(at(dir, DocumentDir)); err != nil {
		return fmt.Errorf("v3migrate: %w", err)
	}
	return nil
}

// check holds the plan to its form. A plan is taken whole or not at all.
func (p Plan) check() error {
	var c checker
	c.hold(p.Format == contractFormat, "/format", strconv.Itoa(contractFormat))
	c.hold(formPlanID.MatchString(p.ID), "/id", "32 hex digits")
	c.hold(p.At > 0, "/at", "a time in unix milliseconds")
	c.hold(release.IsV3(p.Release), "/release", "a release with addons v3")
	c.hold(isRelease(p.FromRelease), "/from_release", "a release")
	c.hold(slices.Contains([]Basis{BasisUpdate, BasisPostUpdate, BasisRestore, BasisRequest}, p.Basis), "/basis", "a basis")
	c.hold(slices.Contains([]Ack{AckNone, AckTerminal, AckFlag}, p.Ack), "/ack", "an ack")
	c.hold(p.Basis != BasisUpdate || len(p.Stop) == 0 || p.Ack != AckNone, "/ack", "the word of the admin that addons stop")
	c.hold(slices.Contains([]Holder{HolderKeep, HolderOfficial, HolderNone}, p.Holder), "/holder", "a holder")
	met := map[string]bool{}
	for i, name := range p.HostFeatures {
		c.hold(formHostFeature.MatchString(name) && !met[name], "/host_features/"+strconv.Itoa(i), "a name once")
		met[name] = true
	}
	c.hold(p.Docs != nil || len(p.Adopt)+len(p.Install) == 0, "/docs", "the documents of the catalog")
	p.Docs.check(&c)
	p.checkAddons(&c)
	c.hold(p.OldBridge == nil || isBridge(p.OldBridge.Subnet), "/old_bridge/subnet", "an IPv4 network")
	return c.err
}

// checkAddons: an addon of the server either goes over or stops, and what goes over is not installed.
func (p Plan) checkAddons(c *checker) {
	had, brought := map[string]bool{}, map[string]bool{}
	for i, item := range p.Adopt {
		at := "/adopt/" + strconv.Itoa(i)
		c.once(had, item.IID, at+"/iid")
		brought[item.IID] = true
		item.check(c, at)
	}
	for i, item := range p.Install {
		at := "/install/" + strconv.Itoa(i)
		c.once(brought, item.IID, at+"/iid")
		c.hold(item.From == nil, at+"/from", "null: the server did not have it")
		item.check(c, at)
	}
	for i, stop := range p.Stop {
		at := "/stop/" + strconv.Itoa(i)
		c.once(had, stop.IID, at+"/iid")
		stop.check(c, at)
	}
}

func (d *PlanDocs) check(c *checker) {
	if d == nil {
		return
	}
	c.hold(formSHA256.MatchString(d.Index), "/docs/index", "a sha256")
	c.hold(formSHA256.MatchString(d.IndexSig), "/docs/index_sig", "a sha256")
	c.hold(formSHA256.MatchString(d.Timestamp), "/docs/timestamp", "a sha256")
	c.hold(formSHA256.MatchString(d.TimestampSig), "/docs/timestamp_sig", "a sha256")
}

func (i PlanItem) check(c *checker, at string) {
	c.hold(v3trust.ValidRef(i.Ref), at+"/ref", "a ref")
	c.hold(v3trust.ValidVersion(i.Version), at+"/version", "a version")
	c.hold(release.ValidDigest(i.Digest), at+"/digest", "a digest")
	c.hold(formSHA256.MatchString(i.ManifestSHA256), at+"/manifest_sha256", "a sha256")
	c.hold(formSHA256.MatchString(i.DocSHA256), at+"/doc_sha256", "a sha256")
	c.hold(orNone(i.PublisherDocSHA256, formSHA256.MatchString), at+"/publisher_doc_sha256", "a sha256")
	if f := i.From; f != nil {
		checkEntry(c, at+"/from", f.Protocol, f.Source, f.Image, f.Version, f.Digest)
	}
}

func (s PlanStop) check(c *checker, at string) {
	checkEntry(c, at, s.Protocol, s.Source, s.Image, s.Version, s.Digest)
	c.hold(slices.Contains([]string{"", "payment", "bot", "ui", "generic"}, s.Kind), at+"/kind", "a kind of protocol 1 or 2")
	c.hold(orNone(s.Listen, isListen), at+"/listen", "127.0.0.1 and a port")
}

// checkEntry holds what the state of the host said of an addon of protocol 1 or 2 to its form.
func checkEntry(c *checker, at string, protocol int, source, image, version, digest string) {
	c.hold(protocol == 1 || protocol == 2, at+"/protocol", "1 or 2")
	c.hold(source == "" || source == addons.SourceCustom || source == addons.SourceExternal, at+"/source", "a source")
	c.hold(orNone(image, addons.ValidImage), at+"/image", "an image without a tag")
	c.hold(orNone(version, formV2Version.MatchString), at+"/version", "a version")
	c.hold(orNone(digest, release.ValidDigest), at+"/digest", "a digest")
}
