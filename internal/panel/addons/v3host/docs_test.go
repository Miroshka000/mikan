package v3host_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/secure"
)

// chainsOf are the chains of a test by ref; the network of the place of any other hangs.
type chainsOf map[string]v3index.HostChain

func (c chainsOf) HostChains(ctx context.Context, of []v3index.Listing) ([]v3index.HostChain, error) {
	chains := make([]v3index.HostChain, len(of))
	for i, l := range of {
		chain, has := c[l.Ref]
		switch {
		case !has:
			<-ctx.Done()
			chain.Err = ctx.Err()
		case (l.Kind == v3auth.SourceThirdParty) != (l.SourceID != 0):
			return nil, errors.New("a source goes by its id")
		}
		chains[i] = chain
	}
	return chains, nil
}

func document(name, body, sig string) v3index.Document {
	return v3index.Document{Name: name, Body: []byte(body), SHA256: secure.SHA256Hex(body), Sig: sig}
}

// A build that is to run and is not the admin's own comes with the documents of its chain, each a file by
// its sha256. One whose documents are not to be had goes without them, and holds up no other: want.json
// says what is to stop as well.
func TestWantNamesTheChains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newAsking(t)
		index, doc := document("source_index", `{"format":3}`, "c2ln"), document("addon_doc", `{"format":3,"ref":"acme/mailer"}`, "")
		chain := v3index.HostChain{URL: "https://addons.example/index.v3.json", Key: "ed25519:x", Documents: []v3index.Document{index, doc}}
		a.host = v3host.NewHost(v3host.HostOptions{Dir: a.dir, Grants: a.grants, Reader: a.reader, Wake: a.wake.call, Log: discard, Now: time.Now,
			Chains: chainsOf{"acme/mailer": chain, "acme/stopped": chain, "acme/own": chain,
				"acme/halved": {Documents: []v3index.Document{index}, Err: v3index.ErrNotKept}}})
		a.run()
		synctest.Wait() // the write of the start is over: one that asks for the chains as well takes its time
		mailer, own := running("mailer", "1.0.0", 1), running("own", "1.0.0", 1)
		mailer.SourceKind, mailer.SourceID, own.SourceKind = v3auth.SourceThirdParty, 7, v3auth.SourceLocal
		a.says(mailer, own, running("slow", "1.0.0", 1), running("halved", "1.0.0", 1), stopped(running("stopped", "1.0.0", 1)))
		began := time.Now()
		a.writeWant()
		if took := time.Since(began); took > 2*time.Second {
			t.Errorf("want.json waited %s for a chain", took)
		}
		want := a.want()
		if got := want.Installs["mailer"]; got.Source == nil || *got.Source != (v3host.WantSource{URL: chain.URL, Key: chain.Key}) ||
			!slices.Equal(got.Docs, []v3host.WantDoc{{Doc: "source_index", SHA256: index.SHA256, Sig: "c2ln"}, {Doc: "addon_doc", SHA256: doc.SHA256}}) {
			t.Errorf("mailer: %+v", got)
		}
		// The root of a place speaks without the doc that was not to be had.
		if got := want.Installs["halved"]; !slices.Equal(got.Docs, []v3host.WantDoc{{Doc: "source_index", SHA256: index.SHA256, Sig: "c2ln"}}) {
			t.Errorf("halved: %+v", got)
		}
		for _, iid := range []string{"own", "slow", "stopped"} {
			if got, there := want.Installs[iid]; !there || got.Docs != nil || got.Source != nil {
				t.Errorf("%s: %+v", iid, got)
			}
		}
		for _, d := range chain.Documents {
			if got := string(a.read(v3host.DocDir + "/" + d.SHA256)); got != string(d.Body) {
				t.Errorf("the file of the %s is %q", d.Name, got)
			}
		}

		// One the disk has spoilt is written again, and one nothing needs goes an hour later.
		a.write(v3host.DocDir+"/"+doc.SHA256, []byte("half a do"))
		a.writeWant()
		if got := string(a.read(v3host.DocDir + "/" + doc.SHA256)); got != string(doc.Body) {
			t.Errorf("the doc is %q", got)
		}
		a.says(v3store.Wanted{IID: "mailer", Removed: true})
		a.writeWant()
		if got := a.names(v3host.DocDir); len(got) != 2 {
			t.Errorf("documents %q right after nothing needs them", got)
		}
		time.Sleep(time.Hour)
		a.writeWant()
		if got := a.names(v3host.DocDir); len(got) != 0 {
			t.Errorf("documents %q an hour after", got)
		}
	})
}
