package v3migrate

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3trust"
)

// Checked is a plan with what the documents beside it prove.
type Checked struct {
	Plan Plan
	// Bring are the versions of the official addons that go over or come new.
	Bring []Item
	// Stop are the addons that stay behind: those of the plan, and any it takes for official that is not.
	Stop []PlanStop
	// Refused are the versions the documents do not prove, or this panel does not run.
	Refused []Refused
}

// Item is a version of an official addon whose chain of trust holds.
type Item struct {
	PlanItem
	// Fresh: the server did not have the addon (Plan.Install).
	Fresh    bool
	Official Official
	Version  v3trust.Verified
	// Index is the catalog of the plan, by which the version is judged.
	Index *v3trust.Index
	// Asks is the check of the manifest.
	Asks spec.Checked

	hostFeatures []string // of the plan
}

// Refused is an official addon that does not go over by this plan.
type Refused struct {
	PlanItem
	Fresh bool
	Err   error // Code tells of it in one word
}

var (
	errNotOfficial = errors.New("v3migrate: it is no addon mikan builds")
	errOtherBuild  = errors.New("v3migrate: the plan names another build than the documents")
	errNotCovered  = errors.New("v3migrate: the adapter asks for more than the one of v1 had")
)

// Verify proves the official addons of a plan by the documents in dir, addons/ of the panel's data directory:
// the catalog, signed with the key the build pins and in force now, down to each manifest (§2.4), and that
// the manifest asks nothing this panel or the host of the plan does not give. It reads no database and no
// network. The host has proved the same before it wrote the plan, and the panel does not take its word.
//
// The error is of the plan as a whole: the catalog does not hold, or a document is not there
// (fs.ErrNotExist), as when the host has put a new plan in the place of this one meanwhile.
func (p Plan) Verify(dir string, catalog v3trust.Origin, now time.Time) (Checked, error) {
	c := Checked{Plan: p, Stop: slices.Clone(p.Stop)}
	if len(p.Adopt)+len(p.Install) == 0 {
		return c, nil
	}
	v := verifier{dir: dir, now: now, features: p.HostFeatures}
	if err := v.readIndex(*p.Docs, catalog); err != nil {
		return Checked{}, err
	}
	for _, item := range p.Adopt {
		if f := item.From; f != nil {
			if _, ok := OfficialOf(item.IID, f.Source, f.Image, f.Protocol); !ok {
				c.Stop = append(c.Stop, PlanStop{IID: item.IID, Protocol: f.Protocol, Source: f.Source, Version: f.Version, Image: f.Image, Digest: f.Digest})
				continue
			}
		}
		if err := c.add(&v, item, false); err != nil {
			return Checked{}, err
		}
	}
	for _, item := range p.Install {
		if err := c.add(&v, item, true); err != nil {
			return Checked{}, err
		}
	}
	return c, nil
}

// add proves item, or notes why it is refused. The error is of the plan as a whole.
func (c *Checked) add(v *verifier, item PlanItem, fresh bool) error {
	proved, err := v.prove(item)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return err
	case err != nil:
		c.Refused = append(c.Refused, Refused{PlanItem: item, Fresh: fresh, Err: err})
		return nil //nolint:nilerr // it is told with the item
	}
	proved.Fresh = fresh
	c.Bring = append(c.Bring, proved)
	return nil
}

// verifier proves the items of one plan.
type verifier struct {
	dir      string
	now      time.Time
	features []string
	index    *v3trust.Index
}

func (v *verifier) readIndex(d PlanDocs, catalog v3trust.Origin) error {
	files := map[string][]byte{}
	for _, sum := range []string{d.Index, d.IndexSig, d.Timestamp, d.TimestampSig} {
		b, err := ReadDocument(v.dir, sum)
		if err != nil {
			return err
		}
		files[sum] = b
	}
	// What the panel has seen of the catalog is not asked: the host may have read another mirror of it, and
	// a freshness of a few days bounds how old the plan's may be.
	root, err := v3trust.VerifyRoot(catalog, files[d.Index], files[d.IndexSig], v3trust.Seen{}, v.now)
	if err != nil {
		return fmt.Errorf("v3migrate: the catalog of the plan: %w", err)
	}
	stamp, err := v3trust.VerifyTimestamp(root, files[d.Timestamp], files[d.TimestampSig], v3trust.Seen{}, v.now)
	if err != nil {
		return fmt.Errorf("v3migrate: the catalog of the plan: %w", err)
	}
	v.index = &v3trust.Index{Root: root, Timestamp: stamp, Docs: map[string]*v3trust.Document{}}
	if err := v.index.CheckFresh(v.now); err != nil {
		return fmt.Errorf("v3migrate: the catalog of the plan: %w", err)
	}
	return nil
}

// prove is item with its chain of trust checked, and with what its manifest asks.
func (v *verifier) prove(item PlanItem) (Item, error) {
	i := slices.IndexFunc(officials, func(o Official) bool { return o.ID == item.IID && item.Ref == officialRef(o.ID) })
	if i < 0 {
		return Item{}, errNotOfficial
	}
	out := Item{PlanItem: item, Official: officials[i], Index: v.index, hostFeatures: v.features}
	doc, err := v.document(item)
	if err != nil {
		return Item{}, err
	}
	v.index.Docs[item.Ref] = doc
	body, err := ReadDocument(v.dir, item.ManifestSHA256)
	if err != nil {
		return Item{}, err
	}
	if out.Version, err = v3trust.Link(doc, item.Version, body); err != nil {
		return Item{}, err
	}
	if out.Version.IID != item.IID || out.Version.Digest != item.Digest {
		return Item{}, errOtherBuild
	}
	err = v.mayRun(&out)
	return out, err
}

// mayRun refuses a version the catalog speaks against, or that asks for what this panel, the host or the
// addon before it does not allow, and notes what it asks.
func (v *verifier) mayRun(item *Item) error {
	decision, err := v3trust.InstallVerdict(item.Version.Build(), v.now, v.index)
	if refused := decision.Refusal(); refused != nil {
		return refused
	}
	if err != nil {
		return err
	}
	checked, refused := spec.CheckManifest(item.Version.Manifest, spec.CheckEnv{Tier: spec.Tier(item.Version.Tier), PanelFeatures: spec.PanelFeatures(), HostFeatures: v.features})
	if refused != nil {
		return refused
	}
	if item.isAdapter() && !coversAdapter(checked, item.Version) {
		return errNotCovered
	}
	item.Asks = checked
	return nil
}

// document is the doc of the addon with that of its publisher.
func (v *verifier) document(item PlanItem) (*v3trust.Document, error) {
	b, err := ReadDocument(v.dir, item.DocSHA256)
	if err != nil {
		return nil, err
	}
	doc, err := v3trust.VerifyDocument(v.index.Root, item.Ref, b)
	if err != nil || item.PublisherDocSHA256 == "" {
		return doc, err
	}
	if b, err = ReadDocument(v.dir, item.PublisherDocSHA256); err != nil {
		return nil, err
	}
	return v3trust.VerifyPublisher(doc, b, v.now)
}

// officialRef is the ref of the official addon id in v3.
func officialRef(id string) string { return "getmikan/" + id }

func (i Item) isAdapter() bool { return len(i.Official.Secrets) > 0 }

// coversAdapter: the version is a payment adapter that asks no scope and never sees a secret itself. The
// admin approved no rights of an adapter of v1, so there is nothing that would stand for his consent to
// more.
func coversAdapter(checked spec.Checked, v v3trust.Verified) bool {
	m := v.Manifest
	byValue := false
	for _, s := range m.Secrets {
		byValue = byValue || s.Delivery == spec.DeliveryValue
	}
	return m.Contributes.Payment != nil && len(m.Permissions)+len(checked.Grant.Permissions) == 0 && !byValue
}
