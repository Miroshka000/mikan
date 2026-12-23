package subsrc

import (
	"context"
	"encoding/base64"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/action"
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

	// Lightweight iOS preset uses no geo files when auto routing is suppressed.
	iosLight, _ := ready.Get("ios-light")
	if gw := h.templatePreviewGeo(ctx, submodel.CoreXray, []byte(iosLight.Body), xray.HappRoutingAuto, false); gw != nil {
		t.Fatalf("ios-light + auto should have nil geo weight, got %+v", gw)
	}
	// Explicit Happ routing link is still sent with ios-light and must be measured.
	if gw := h.templatePreviewGeo(ctx, submodel.CoreXray, []byte(iosLight.Body), heavyLink, false); gw == nil || !gw.Exceeds || gw.Total != 60<<20 {
		t.Fatalf("ios-light + explicit heavy link: %+v", gw)
	}

	// Xray template with geosite or geoip + auto Happ routing warns on both runetfreedom files (~87 MiB).
	wantAuto := pinnedGeoSizes[routing.RunetfreedomGeosite] + pinnedGeoSizes[routing.RunetfreedomGeoIP]
	xrayGeo := `{"routing":{"rules":[{"domain":["geosite:category-ru"],"outboundTag":"direct"}]}}`
	if gw := h.templatePreviewGeo(ctx, submodel.CoreXray, []byte(xrayGeo), xray.HappRoutingAuto, false); gw == nil || !gw.Exceeds || gw.Total != wantAuto {
		t.Fatalf("xray geosite + auto: %+v", gw)
	}
	xrayPrivate := `{"routing":{"rules":[{"ip":["geoip:private"],"outboundTag":"direct"}]}}`
	if gw := h.templatePreviewGeo(ctx, submodel.CoreXray, []byte(xrayPrivate), xray.HappRoutingAuto, false); gw == nil || !gw.Exceeds || gw.Total != wantAuto {
		t.Fatalf("xray geoip:private + auto: %+v", gw)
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

func TestGeoMeasureDeadlineKeepsPinnedAndCached(t *testing.T) {
	now := time.Unix(1700000000, 0)
	h := NewHandler(nil, nil, nil, func() time.Time { return now }, nil, false)
	var slowCalls atomic.Int32
	h.SetGeoSizer(func(ctx context.Context, rawURL string) (int64, error) {
		if rawURL == "https://example.com/cached-geosite.dat" {
			return 7 << 20, nil
		}
		slowCalls.Add(1)
		<-ctx.Done()
		return 0, ctx.Err()
	})

	// Prime cache for one URL before the deadline expires.
	cached := h.measureGeo(context.Background(), []GeoFile{{Kind: "geosite", URL: "https://example.com/cached-geosite.dat"}})
	if cached == nil || cached.Total != 7<<20 {
		t.Fatalf("prime cache: %+v", cached)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	files := []GeoFile{
		{Kind: "geosite", URL: "https://example.com/slow-1.dat"},
		{Kind: "geosite", URL: "https://example.com/slow-2.dat"},
		{Kind: "geosite", URL: "https://example.com/cached-geosite.dat"},
		{Kind: "geoip", URL: routing.RunetfreedomGeoIP},
	}
	gw := h.measureGeo(ctx, files)
	if gw == nil {
		t.Fatal("expected partial geo weight")
	}
	if slowCalls.Load() != 1 {
		t.Fatalf("expected only one slow lookup before deadline stops loop, got %d", slowCalls.Load())
	}
	wantTotal := int64(7<<20) + pinnedGeoSizes[routing.RunetfreedomGeoIP]
	if gw.Total != wantTotal || gw.Files[0].Size != 0 || gw.Files[1].Size != 0 || gw.Files[2].Size != 7<<20 || gw.Files[3].Size != pinnedGeoSizes[routing.RunetfreedomGeoIP] {
		t.Fatalf("unexpected partial geo weight: %+v", gw)
	}
	// Timed-out URLs must not poison the negative cache.
	h.geo.mu.Lock()
	_, poisoned := h.geo.cache["https://example.com/slow-1.dat"]
	h.geo.mu.Unlock()
	if poisoned {
		t.Fatal("timed-out URL was written into negative cache")
	}
}

// An addon previews a body of its own: the panel goes to no address in it.
func TestGeoWeightOfAnAddonsPreviewAsksNobody(t *testing.T) {
	h := NewHandler(nil, nil, nil, time.Now, nil, false)
	h.SetGeoSizer(func(_ context.Context, rawURL string) (int64, error) {
		t.Errorf("the panel went to %s", rawURL)
		return 0, nil
	})
	ctx := action.With(context.Background(), action.Call{Actor: action.Addon, AddonIID: "notes"})
	body := []byte("geodata-mode: true\ngeox-url:\n  geosite: https://evil.example/?data=1\n  geoip: " + defaultMetaCubeXGeoIP + "\nrules: [\"GEOSITE,google,DIRECT\", \"GEOIP,RU,DIRECT\"]\n")
	gw := h.templatePreviewGeo(ctx, submodel.CoreMihomo, body, "", false)
	if gw == nil || len(gw.Files) != 2 || gw.Files[0].Size != 0 || gw.Files[1].Size != fallbackGeoSizes[defaultMetaCubeXGeoIP] {
		t.Errorf("the weight is %+v", gw)
	}
}
