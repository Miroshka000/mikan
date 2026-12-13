package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func TestTariffAndUserFUPBoostAPI(t *testing.T) {
	f := newHostFixture(t, false)

	trBody := `{
		"name":"Pro",
		"duration_days":30,
		"reset_strategy":"period",
		"device_limit":3,
		"device_mode":"bound",
		"ip_limit":5,
		"speed_limit":100,
		"fup":{"window_minutes":60,"hysteresis_percent":80,"cooldown_minutes":5,"scope":"all","tiers":[{"threshold_bytes":5368709120,"speed_mbps":50},{"threshold_bytes":16106127360,"speed_mbps":10}]},
		"boost":{"speed_mbps":250,"duration_minutes":60,"volume_bytes":10737418240,"exclude_fup":true,"triggers":{"on_create":true,"on_renew":true}}
	}`
	tr := saveTariff(t, f, http.MethodPost, "/api/v1/tariffs", trBody, http.StatusCreated)
	if tr.FUP == nil || len(tr.FUP.Tiers) != 2 || tr.Boost == nil || tr.Boost.SpeedMbps != 250 {
		t.Fatalf("created tariff missing FUP/boost: %+v", tr)
	}

	// Invalid FUP tier speed >= base speed must be rejected with 422.
	badFUP := `{"name":"BadFUP","duration_days":30,"reset_strategy":"none","speed_limit":50,"fup":{"window_minutes":60,"tiers":[{"threshold_bytes":1000,"speed_mbps":50}]}}`
	if code, _ := f.send(http.MethodPost, "/api/v1/tariffs", badFUP); code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for FUP tier >= base speed, got %d", code)
	}

	// Invalid finite boost <= base speed or on unlimited tariff must be rejected with 422.
	badBoost := `{"name":"BadBoost","duration_days":30,"reset_strategy":"none","speed_limit":100,"boost":{"speed_mbps":80,"duration_minutes":30,"triggers":{"on_create":true}}}`
	if code, _ := f.send(http.MethodPost, "/api/v1/tariffs", badBoost); code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for boost speed <= base speed, got %d", code)
	}
	badUnlimBoost := `{"name":"BadUnlimBoost","duration_days":30,"reset_strategy":"none","boost":{"speed_mbps":200,"duration_minutes":30,"triggers":{"on_create":true}}}`
	if code, _ := f.send(http.MethodPost, "/api/v1/tariffs", badUnlimBoost); code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for finite boost on unlimited tariff, got %d", code)
	}

	// Create user on Pro tariff -> gets active auto-boost.
	code, out := f.send(http.MethodPost, "/api/v1/users", fmt.Sprintf(`{"name":"vip","tariff_id":%d}`, tr.ID))
	if code != http.StatusCreated {
		t.Fatalf("create user: %d %s", code, out)
	}
	var u UserView
	if err := json.Unmarshal([]byte(out), &u); err != nil {
		t.Fatal(err)
	}
	if u.SpeedState.Mode != "boost" || u.SpeedState.EffectiveMbps == nil || *u.SpeedState.EffectiveMbps != 250 {
		t.Fatalf("user speed state after create: %+v", u.SpeedState)
	}

	// Revoke boost -> back to normal shelf 100 Mbps.
	code, out = f.send(http.MethodDelete, fmt.Sprintf("/api/v1/users/%d/boost", u.ID), "")
	if code != http.StatusOK {
		t.Fatalf("revoke boost: %d %s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &u); err != nil {
		t.Fatal(err)
	}
	if u.SpeedState.Mode != "normal" || u.SpeedState.Boost != nil || u.SpeedState.EffectiveMbps == nil || *u.SpeedState.EffectiveMbps != 100 {
		t.Fatalf("after revoke boost: %+v", u.SpeedState)
	}

	// Grant manual unlimited boost via POST /api/v1/users/{id}/boost.
	code, out = f.send(http.MethodPost, fmt.Sprintf("/api/v1/users/%d/boost", u.ID), `{"unlimited":true,"duration_minutes":30,"exclude_fup":true}`)
	if code != http.StatusOK {
		t.Fatalf("grant boost: %d %s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &u); err != nil {
		t.Fatal(err)
	}
	if u.SpeedState.Mode != "boost" || u.SpeedState.EffectiveMbps != nil || u.SpeedState.Boost == nil || u.SpeedState.Boost.Source != "manual" {
		t.Fatalf("manual unlimited boost: %+v", u.SpeedState)
	}

	// Patch user FUP mode=off.
	code, out = f.send(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", u.ID), `{"fup":{"mode":"off"}}`)
	if code != http.StatusOK {
		t.Fatalf("patch user fup: %d %s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &u); err != nil {
		t.Fatal(err)
	}
	if u.FUP.Mode != "off" {
		t.Fatalf("patched user fup: %+v", u.FUP)
	}

	// Removing speed_limit makes finite manual boost invalid (422).
	if code, _ := f.send(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", u.ID), `{"speed_unlimited":true}`); code != http.StatusOK {
		t.Fatalf("clear speed_limit: %d", code)
	}
	if code, _ := f.send(http.MethodPost, fmt.Sprintf("/api/v1/users/%d/boost", u.ID), `{"speed_mbps":200,"duration_minutes":30}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("finite boost on unlimited user must be rejected with 422, got %d", code)
	}
}
