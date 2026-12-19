package subsrc

import (
	"context"
	"encoding/base64"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	submodel "mikan/internal/sub/model"
	"mikan/internal/sub/ready"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/xray"
)

func TestGeoWeightChecksAndCaching(t *testing.T) {
	now := time.Unix(1700000000, 0)
	h := NewHandler(nil, nil, nil, func() time.Time { return now }, nil, false)
	var calls atomic.Int32
	h.SetGeoSizer(func(_ context.Context, rawURL string) (int64, error) {
		calls.Add(1)
		switch rawURL {
		case "https://example.com/big-geosite.dat":
			return 40 << 20, nil
		case "https://example.com/big-geoip.dat":
			return 20 << 20, nil
		case "https://example.com/small-geosite.dat":
			return 5 << 20, nil
		case "https://example.com/small-geoip.dat":
			return 4 << 20, nil
		}
		return 0, errors.New("offline")
	})

	ctx := context.Background()

	// Pinned runetfreedom auto routing exceeds 50 MiB without network calls.
	auto := h.CheckHappGeo(ctx, xray.HappRoutingAuto)
	if auto == nil || !auto.Exceeds || auto.Total != 73703302+17963090 || calls.Load() != 0 {
		t.Fatalf("auto happ routing: %+v calls=%d", auto, calls.Load())
	}

	// Custom heavy Happ link exceeds 50 MiB and caches subsequent lookups.
	heavyLink := "happ://routing/onadd/" + base64.StdEncoding.EncodeToString([]byte(`{"Geositeurl":"https://example.com/big-geosite.dat","Geoipurl":"https://example.com/big-geoip.dat"}`))
	w1 := h.CheckHappGeo(ctx, heavyLink)
	w2 := h.CheckHappGeo(ctx, heavyLink)
	if w1 == nil || !w1.Exceeds || w1.Total != 60<<20 || w2.Total != 60<<20 || calls.Load() != 2 {
		t.Fatalf("heavy link caching: w1=%+v w2=%+v calls=%d", w1, w2, calls.Load())
	}

	// Lightweight iOS preset uses no geo files.
	iosLight, _ := ready.Get("ios-light")
	if gw := h.templatePreviewGeo(ctx, submodel.CoreXray, []byte(iosLight.Body), xray.HappRoutingAuto, false); gw != nil {
		t.Fatalf("ios-light should have nil geo weight, got %+v", gw)
	}

	// Xray template with geosite + auto Happ routing exceeds 50 MiB.
	xrayGeo := `{"routing":{"rules":[{"domain":["geosite:category-ru"],"outboundTag":"direct"}]}}`
	if gw := h.templatePreviewGeo(ctx, submodel.CoreXray, []byte(xrayGeo), xray.HappRoutingAuto, false); gw == nil || !gw.Exceeds || gw.Total != pinnedGeoSizes[routing.RunetfreedomGeosite] {
		t.Fatalf("xray geosite + auto: %+v", gw)
	}

	// Clash profile with default MetaCubeX sizes stays under 50 MiB.
	clashDefault := "rules:\n  - GEOSITE,category-ru,DIRECT\n  - GEOIP,RU,DIRECT\n  - MATCH,VPN\n"
	if gw := h.templatePreviewGeo(ctx, submodel.CoreMihomo, []byte(clashDefault), "", false); gw == nil || gw.Exceeds || gw.Total == 0 {
		t.Fatalf("clash default: %+v", gw)
	}

	// Clash profile with heavy custom geox-url exceeds 50 MiB.
	clashHeavy := "geodata-mode: true\ngeox-url:\n  geosite: https://example.com/big-geosite.dat\n  geoip: https://example.com/big-geoip.dat\nrules:\n  - MATCH,VPN\n"
	if gw := h.templatePreviewGeo(ctx, submodel.CoreMihomo, []byte(clashHeavy), "", false); gw == nil || !gw.Exceeds || gw.Total != 60<<20 {
		t.Fatalf("clash heavy: %+v", gw)
	}
}
