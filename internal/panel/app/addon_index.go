package app

import (
	"fmt"
	"path/filepath"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/config"
)

// addonIndexDir is the folder of what the panel has read of the indexes of addons v3 in the data
// directory (v3index: data/panel/addons/v3/index on the host).
const addonIndexDir = "addons/v3/index"

// addonIndex wires the catalog, the registry and the sources of addons v3. Where addons v3 are off
// nothing of theirs is read: their catalog is not there before they are released.
func (w *wiring) addonIndex() {
	o := w.o
	if !o.AddonsV3 {
		return
	}
	options := v3index.Options{Catalog: o.addonsCatalogV3(), Registry: o.AddonsV3Registry, Net: w.p.Addons, Rows: w.st.Q, Log: o.Log, Now: o.Now}
	if options.Registry.URL == "" {
		options.Registry = v3index.Registry()
	}
	if o.DataDir != "" {
		options.Dir = filepath.Join(o.DataDir, addonIndexDir)
	}
	w.p.addonIndex = v3index.New(options)
	w.p.addonV3Workers = append(w.p.addonV3Workers, w.p.addonIndex.Run)
	w.deps.AddonIndex = w.p.addonIndex
}

// addonsCatalogV3 is the catalog of addons v3 this panel goes by.
func (o Options) addonsCatalogV3() v3index.Site {
	if o.AddonsV3Catalog.URL == "" {
		return v3index.Catalog()
	}
	return o.AddonsV3Catalog
}

// devAddonSites are the catalog and the registry a panel run for development takes the place of
// mikan's own by (config.AddonsSite); the zero Site for each that is not replaced. The keys of the
// build go with their addresses: another site has its own, and no floor of seq.
func devAddonSites(cfg config.Config) (catalog, registry v3index.Site, err error) {
	if site := cfg.AddonsCatalogV3; site.URL != "" {
		catalog = v3index.Site{URL: site.URL, Origin: v3trust.Origin{Kind: v3auth.SourceCatalog}}
		if catalog.Origin.Key, err = addontrust.ParsePublisherKey(site.Key); err != nil {
			return catalog, registry, fmt.Errorf("the key of the catalog of addons v3: %w", err)
		}
		if catalog.Origin.Publisher, err = addontrust.ParsePublisherKey(site.Publisher); err != nil {
			return catalog, registry, fmt.Errorf("the publisher's key of the catalog of addons v3: %w", err)
		}
	}
	if site := cfg.AddonsRegistryV3; site.URL != "" {
		registry = v3index.Site{URL: site.URL, Origin: v3trust.Origin{Kind: v3auth.SourceRegistry}}
		if registry.Origin.Key, err = addontrust.ParsePublisherKey(site.Key); err != nil {
			return catalog, registry, fmt.Errorf("the key of the registry of addons v3: %w", err)
		}
	}
	return catalog, registry, nil
}
