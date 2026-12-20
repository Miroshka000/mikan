package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/domain"
)

// The addresses of onlineWithDevice: the subscriber's online now, its device's last.
var (
	v3OnlineIPs = []string{"198.51.100.77", "2001:db8:1234:5678::9"}
	v3DeviceIP  = "203.0.113.45"
)

// onlineWithDevice makes a subscription the nodes report online from v3OnlineIPs, with a
// device bound from v3DeviceIP.
func (w *v3World) onlineWithDevice() int64 {
	w.t.Helper()
	ctx := context.Background()
	id := w.addUser("ann")
	u, err := w.st.Q.GetUser(ctx, id)
	if err != nil {
		w.t.Fatal(err)
	}
	devices := domain.NewDevices(w.st, domain.NewPool(w.st, w.now), noChanges{}, w.now)
	if _, err := devices.Bind(ctx, u, domain.DeviceInfo{HWID: "phone-0123456789", IP: v3DeviceIP}, false); err != nil {
		w.t.Fatal(err)
	}
	own, err := w.st.Q.GetSlot(ctx, u.SlotID.Int64)
	if err != nil {
		w.t.Fatal(err)
	}
	w.online.Store(&map[string]nodeapi.Online{own.Name: {IPs: v3OnlineIPs, Conns: 2}})
	return id
}

// ipsSeen are the addresses the card, the list and the bound devices of one subscription carry.
type ipsSeen struct {
	card, list []string
	device     string
}

// ipsVia reads the card, the list and the bound devices of the subscription id through get;
// bodies are the three answers as they came.
func ipsVia(t *testing.T, get func(path string) addonAnswer, id int64) (seen ipsSeen, bodies string) {
	t.Helper()
	var card struct {
		OnlineIPs []string `json:"online_ips"`
	}
	var list struct {
		Items []struct {
			OnlineIPs []string `json:"online_ips"`
		} `json:"items"`
	}
	var devices []struct {
		LastIP string `json:"last_ip"`
	}
	for path, into := range map[string]any{fmt.Sprintf("/api/v1/users/%d", id): &card, "/api/v1/users": &list,
		fmt.Sprintf("/api/v1/users/%d/bound-devices", id): &devices} {
		got := get(path)
		if got.status != http.StatusOK {
			t.Fatalf("%s: %d %s", path, got.status, got.body)
		}
		if err := json.Unmarshal([]byte(got.body), into); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		bodies += got.body
	}
	if len(list.Items) != 1 || len(devices) != 1 {
		t.Fatalf("list %s, bound devices %+v: want the one subscription and its one device", bodies, devices)
	}
	return ipsSeen{card: card.OnlineIPs, list: list.Items[0].OnlineIPs, device: devices[0].LastIP}, bodies
}

// An addon with pii gets the subscriber's addresses only as their networks, /24 and /48, in
// every answer outside traffic.detail:read that carries them: the card, the list, the bound
// devices. The admin's session gets them whole, as before (§9.1, §9.4).
func TestAddonV3IPsCutToNetworks(t *testing.T) {
	w := newV3World(t)
	id := w.onlineWithDevice()
	read := v3store.StoredPermission{Objects: []addonauth.Selector{addonauth.SelectorAll}, Fields: []addonauth.FieldClass{addonauth.ClassPII}}
	w.grant(map[string]v3store.StoredPermission{scopeUsersRead: read, "devices:read": read}, nil)

	networks := []string{"198.51.100.0/24", "2001:db8:1234::/48"}
	got, bodies := ipsVia(t, func(path string) addonAnswer { return w.addon(http.MethodGet, path, "") }, id)
	if want := (ipsSeen{card: networks, list: networks, device: "203.0.113.0/24"}); !reflect.DeepEqual(got, want) {
		t.Errorf("addon with pii: %+v, want %+v", got, want)
	}
	for _, ip := range append(slices.Clone(v3OnlineIPs), v3DeviceIP) {
		if strings.Contains(bodies, ip) {
			t.Errorf("an addon's answer holds %s whole", ip)
		}
	}

	admin := func(path string) addonAnswer {
		return call(w.via(v3Peer, false), http.MethodGet, path, "", "Cookie", auth.CookieName+"="+w.cookie)
	}
	if got, _ := ipsVia(t, admin, id); !reflect.DeepEqual(got, ipsSeen{card: v3OnlineIPs, list: v3OnlineIPs, device: v3DeviceIP}) {
		t.Errorf("the admin's session: %+v, want the addresses whole", got)
	}
}

// traffic.detail:read is the consent to see online IPs (§4.3): user-online gives them whole.
func TestAddonV3TrafficDetailKeepsIPs(t *testing.T) {
	w := newV3World(t)
	id := w.onlineWithDevice()
	// Official is getmikan/* of the catalog alone (§2.1, §2.5).
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/' || iid, tier = 'official', source_kind = 'catalog' WHERE iid = $1`, v3IID)
	w.grant(map[string]v3store.StoredPermission{"traffic.detail:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}}}, nil)
	got := w.addon(http.MethodGet, fmt.Sprintf("/api/v1/users/%d/online", id), "")
	expect(t, "user-online", got, http.StatusOK, "")
	var online []struct {
		IPs []string `json:"online_ips"`
	}
	if err := json.Unmarshal([]byte(got.body), &online); err != nil || len(online) != 1 || !slices.Equal(online[0].IPs, v3OnlineIPs) {
		t.Errorf("user-online: %s (%v), want %v whole", got.body, err, v3OnlineIPs)
	}
}
