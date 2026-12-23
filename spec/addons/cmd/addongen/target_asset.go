package main

import (
	"crypto/sha256"
	"encoding/hex"

	addonspec "mikan/spec/addons"
)

// The sha256 of the spec asset this contract packs into (addonspec.WriteAsset). The job of
// .github/workflows/addon-spec.yml that signs the asset runs none of the contract's code, so
// it cannot make the asset again; it signs only bytes of the sha256 the tagged commit keeps
// here, which ties what it signs to that commit and not to whatever the job that built it
// uploaded.
func init() { register(target{name: "asset", render: renderAssetSum}) }

func renderAssetSum(*addonspec.Contract) (map[string][]byte, error) {
	h := sha256.New()
	if err := addonspec.WriteAsset(h); err != nil {
		return nil, err
	}
	return map[string][]byte{addonspec.AssetSumFile: []byte(hex.EncodeToString(h.Sum(nil)) + "\n")}, nil
}
