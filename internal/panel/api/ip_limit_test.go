package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func TestTariffUserAndTemplateIPLimitAPI(t *testing.T) {
	f := newHostFixture(t, false)

	trBody := `{
		"name":"Pro",
		"duration_days":30,
		"reset_strategy":"period",
		"device_limit":3,
		"device_mode":"bound",
		"ip_limit":5
	}`
	tr := saveTariff(t, f, http.MethodPost, "/api/v1/tariffs", trBody, http.StatusCreated)
	if tr.IPLimit == nil || *tr.IPLimit != 5 {
		t.Fatalf("created tariff ip_limit: %+v, want 5", tr.IPLimit)
	}

	// Updating tariff without ip_limit keeps the stored value (pre-0.5.4.0 API client compatibility).
	omittedBody := `{"name":"Pro","duration_days":30,"reset_strategy":"period","device_limit":3,"device_mode":"bound"}`
	tr = saveTariff(t, f, http.MethodPut, fmt.Sprintf("/api/v1/tariffs/%d", tr.ID), omittedBody, http.StatusOK)
	if tr.IPLimit == nil || *tr.IPLimit != 5 {
		t.Fatalf("update omitting ip_limit must keep 5, got %+v", tr.IPLimit)
	}

	// Clearing tariff ip_limit requires explicit clear_ip_limit, then setting back to 5.
	clearBody := `{"name":"Pro","duration_days":30,"reset_strategy":"period","device_limit":3,"device_mode":"bound","clear_ip_limit":true}`
	tr = saveTariff(t, f, http.MethodPut, fmt.Sprintf("/api/v1/tariffs/%d", tr.ID), clearBody, http.StatusOK)
	if tr.IPLimit != nil {
		t.Fatalf("clear_ip_limit must clear tariff ip_limit, got %+v", tr.IPLimit)
	}
	tr = saveTariff(t, f, http.MethodPut, fmt.Sprintf("/api/v1/tariffs/%d", tr.ID), trBody, http.StatusOK)
	if tr.IPLimit == nil || *tr.IPLimit != 5 {
		t.Fatalf("restored tariff ip_limit: %+v, want 5", tr.IPLimit)
	}

	// Creating user on tariff inherits ip_limit=5.
	code, out := f.send(http.MethodPost, "/api/v1/users", fmt.Sprintf(`{"name":"vip","tariff_id":%d}`, tr.ID))
	if code != http.StatusCreated {
		t.Fatalf("create user: %d %s", code, out)
	}
	var u UserView
	if err := json.Unmarshal([]byte(out), &u); err != nil {
		t.Fatal(err)
	}
	if u.IPLimit == nil || *u.IPLimit != 5 {
		t.Fatalf("user ip_limit after create: %v, want 5", u.IPLimit)
	}

	// Patch user ip_limit -> 8, then ip_unlimited -> nil.
	code, out = f.send(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", u.ID), `{"ip_limit":8}`)
	if code != http.StatusOK {
		t.Fatalf("patch ip_limit: %d %s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &u); err != nil {
		t.Fatal(err)
	}
	if u.IPLimit == nil || *u.IPLimit != 8 {
		t.Fatalf("patched ip_limit: %v, want 8", u.IPLimit)
	}

	code, out = f.send(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", u.ID), `{"ip_unlimited":true}`)
	if code != http.StatusOK {
		t.Fatalf("clear ip_limit: %d %s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &u); err != nil {
		t.Fatal(err)
	}
	if u.IPLimit != nil {
		t.Fatalf("cleared ip_limit must be nil, got %v", *u.IPLimit)
	}

	// User template stores and returns ip_limit.
	code, out = f.send(http.MethodPost, "/api/v1/user-templates", fmt.Sprintf(`{"name":"Office","tariff_id":%d,"ip_limit":6}`, tr.ID))
	if code != http.StatusCreated {
		t.Fatalf("create user template: %d %s", code, out)
	}
	var tpl UserTemplateView
	if err := json.Unmarshal([]byte(out), &tpl); err != nil {
		t.Fatal(err)
	}
	if tpl.IPLimit == nil || *tpl.IPLimit != 6 {
		t.Fatalf("template ip_limit: %v, want 6", tpl.IPLimit)
	}
}
