package addonspec

// FeaturesFile is features.yaml: the minor of the addon API the contract describes and the
// capabilities of the panel and the SDK above it (§12.2, §14.1).
type FeaturesFile struct {
	Format   int              `yaml:"format"`
	AddonAPI string           `yaml:"addon_api"`
	Features Ordered[Feature] `yaml:"features"`
}

// Sides of a feature: who offers it.
const (
	// FeatureSidePanel is offered by the panel: the handshake may return it and
	// engines.features of a manifest may name it.
	FeatureSidePanel = "panel"
	// FeatureSideSDK is what an SDK says of itself; the panel only keeps it.
	FeatureSideSDK = "sdk"
)

// Feature is one capability. Phase is the phase of the release plan in which its side offers it.
type Feature struct {
	Side    string   `yaml:"side"`
	Since   string   `yaml:"since"`
	Phase   int      `yaml:"phase"`
	Title   Text     `yaml:"title"`
	Summary Text     `yaml:"summary"`
	Spec    []string `yaml:"spec"`
}
