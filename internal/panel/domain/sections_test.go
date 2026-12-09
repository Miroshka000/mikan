package domain

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/store/db"
	submodel "mikan/internal/sub/model"
)

// sectionGroups are a panel's groups as the sections meet them: the main one renamed.
var sectionGroups = submodel.GroupNames{Main: "Мой VPN"}.WithDefaults("ru")

// refused says whether err refuses field with code.
func refused(err error, field, code string) bool {
	var fe *FieldError
	return errors.As(err, &fe) && fe.Field == field && fe.Code == code
}

// A section's name is a group's: one a Clash app refuses, one of the profile's groups and one
// another section has in any case are refused; the prefix is kept as typed, short and without
// the marks a name may not have. A change checks what it sets alone.
func TestSectionNamesAndPrefixes(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, _, _ := setup(t, &now)
	ctx := context.Background()
	create := func(name, prefix string) (db.ServerSection, error) {
		return CreateSection(ctx, st, sectionGroups, SectionInput{Name: name, Prefix: prefix}, now)
	}
	fast, err := create("  Быстрые ", "⚡ ")
	if err != nil {
		t.Fatal(err)
	}
	if fast.Name != "Быстрые" || fast.Prefix != "⚡ " || fast.CreatedAt != now.Unix() {
		t.Fatalf("the name trimmed, the prefix as typed: %+v", fast)
	}
	for _, c := range []struct{ name, prefix, field, code string }{
		{"   ", "", "name", "name_blank"},
		{strings.Repeat("я", 49), "", "name", "name_too_long"},
		{"a,b", "", "name", "name_bad_char"},
		{"Line\tbreak", "", "name", "name_bad_char"},
		{"direct", "", "name", "name_reserved"},
		{"мой vpn", "", "name", "name_is_group"},
		{"АВТО", "", "name", "name_is_group"},
		{"Proxy", "", "name", "name_is_group"},
		{"БЫСТРЫЕ", "", "name", "section_name_taken"},
		{"Игры", strings.Repeat("я", SectionPrefixMax+1), "prefix", "section_prefix_too_long"},
		{"Игры", `"x"`, "prefix", "name_bad_char"},
		{"Игры", "a\nb", "prefix", "name_bad_char"},
	} {
		if _, err := create(c.name, c.prefix); !refused(err, c.field, c.code) {
			t.Errorf("%q %q: %v, want %s at %s", c.name, c.prefix, err, c.code, c.field)
		}
	}
	games, err := create("Игры", strings.Repeat("я", SectionPrefixMax))
	if err != nil {
		t.Fatalf("a prefix of %d letters: %v", SectionPrefixMax, err)
	}

	update := func(id int64, name, prefix *string) (db.ServerSection, error) {
		return UpdateSection(ctx, st, sectionGroups, id, SectionPatch{Name: name, Prefix: prefix})
	}
	if _, err := update(games.ID, ptr("быстрые"), nil); !refused(err, "name", "section_name_taken") {
		t.Fatalf("a rename to another's name: %v", err)
	}
	got, err := update(fast.ID, ptr("БЫСТРЫЕ"), nil)
	if err != nil || got.Name != "БЫСТРЫЕ" || got.Prefix != "⚡ " {
		t.Fatalf("its own name in another case, the prefix kept: %+v %v", got, err)
	}
	if got, err = update(fast.ID, nil, ptr("")); err != nil || got.Name != "БЫСТРЫЕ" || got.Prefix != "" {
		t.Fatalf("the prefix taken off, the name kept: %+v %v", got, err)
	}
	// A name the profile's groups took since is the admin's to change, not a prefix's bar.
	if _, err := st.DB.ExecContext(ctx, "UPDATE server_sections SET name = 'Мой VPN' WHERE id = $1", games.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := update(games.ID, nil, ptr("🎮 ")); err != nil {
		t.Fatalf("a prefix of a section whose name became a group's: %v", err)
	}
	if _, err := update(1<<40, ptr("Новый"), nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown section: %v", err)
	}
}

// The sections stop at SectionsMax; a new one goes last; a deleted one lets its servers go back
// to none and says how many there were.
func TestSectionsLimitAndDelete(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	var first db.ServerSection
	for i := range SectionsMax {
		sec, err := CreateSection(ctx, st, sectionGroups, SectionInput{Name: "s" + strconv.Itoa(i)}, now)
		if err != nil {
			t.Fatal(err)
		}
		if sec.Sort != int64(i+1) {
			t.Fatalf("section %d at %d", i, sec.Sort)
		}
		if i == 0 {
			first = sec
		}
	}
	if _, err := CreateSection(ctx, st, sectionGroups, SectionInput{Name: "one more"}, now); !errors.Is(err, ErrSectionLimit) {
		t.Fatalf("past the limit: %v", err)
	}

	in, err := s.Create(ctx, NewInbound{Preset: "vless_tls_ws"})
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"a.example.com", "b.example.com"} {
		if _, err := s.AddHost(ctx, in.ID, Host{Address: address, Section: &first.ID}); err != nil {
			t.Fatal(err)
		}
	}
	freed, err := DeleteSection(ctx, st, first.ID)
	if err != nil || freed != 2 {
		t.Fatalf("delete: %d %v", freed, err)
	}
	hosts, err := s.Hosts(ctx, in.ID)
	if err != nil || len(hosts) != 3 {
		t.Fatalf("the servers stay: %+v %v", hosts, err)
	}
	for _, h := range hosts {
		if h.SectionID.Valid {
			t.Fatalf("a deleted section's server is still in it: %+v", h)
		}
	}
	if _, err := DeleteSection(ctx, st, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted twice: %v", err)
	}
	if _, err := CreateSection(ctx, st, sectionGroups, SectionInput{Name: "s0"}, now); err != nil {
		t.Fatalf("a place and the name free again: %v", err)
	}
}

// A server goes to a section with its address for clients (the default one through the
// template's write too), stays where it is when the address leaves its section out, goes to
// none at 0, never to a section that is not there; the servers saved with their order get
// theirs at once.
func TestHostSections(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	fast, err := CreateSection(ctx, st, sectionGroups, SectionInput{Name: "Быстрые"}, now)
	if err != nil {
		t.Fatal(err)
	}
	games, err := CreateSection(ctx, st, sectionGroups, SectionInput{Name: "Игры"}, now)
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.Create(ctx, NewInbound{Preset: "vless_tls_ws"})
	if err != nil {
		t.Fatal(err)
	}
	sectionOf := func(hostID int64) int64 {
		t.Helper()
		h, err := st.Q.GetInboundHost(ctx, db.GetInboundHostParams{ID: hostID, InboundID: in.ID})
		if err != nil {
			t.Fatal(err)
		}
		return h.SectionID.Int64
	}
	a, err := s.AddHost(ctx, in.ID, Host{Address: "a.example.com", Section: &fast.ID})
	if err != nil || a.SectionID.Int64 != fast.ID {
		t.Fatalf("added into a section: %+v %v", a, err)
	}
	if b, err := s.AddHost(ctx, in.ID, Host{Address: "b.example.com"}); err != nil || b.SectionID.Valid {
		t.Fatalf("added without one: %+v %v", b, err)
	}
	gone := int64(1 << 40)
	if _, err := s.AddHost(ctx, in.ID, Host{Address: "c.example.com", Section: &gone}); !refused(err, "section_id", "section_not_found") {
		t.Fatalf("added into a section that is not there: %v", err)
	}

	if row, err := s.UpdateHost(ctx, in.ID, a.ID, Host{Address: "a2.example.com"}); err != nil || row.SectionID.Int64 != fast.ID || row.Address != "a2.example.com" {
		t.Fatalf("a change that leaves the section out keeps it: %+v %v", row, err)
	}
	if row, err := s.UpdateHost(ctx, in.ID, a.ID, Host{Address: "a2.example.com", Section: &games.ID}); err != nil || row.SectionID.Int64 != games.ID {
		t.Fatalf("moved to another section: %+v %v", row, err)
	}
	if _, err := s.UpdateHost(ctx, in.ID, a.ID, Host{Address: "a2.example.com", Section: &gone}); !refused(err, "section_id", "section_not_found") || sectionOf(a.ID) != games.ID {
		t.Fatalf("moved to a section that is not there: %v, now %d", err, sectionOf(a.ID))
	}
	none := int64(0)
	if row, err := s.UpdateHost(ctx, in.ID, a.ID, Host{Address: "a2.example.com", Section: &none}); err != nil || row.SectionID.Valid {
		t.Fatalf("out of its section: %+v %v", row, err)
	}

	hosts, err := s.Hosts(ctx, in.ID)
	if err != nil || len(hosts) != 3 {
		t.Fatalf("hosts: %+v %v", hosts, err)
	}
	def := hosts[0]
	if row, err := s.UpdateHost(ctx, in.ID, def.ID, Host{Address: "edge.example.com", Section: &fast.ID}); err != nil || row.SectionID.Int64 != fast.ID || row.Address != "edge.example.com" {
		t.Fatalf("the default host into a section: %+v %v", row, err)
	}
	if row, err := s.UpdateHost(ctx, in.ID, def.ID, Host{Address: "edge.example.com"}); err != nil || row.SectionID.Int64 != fast.ID {
		t.Fatalf("the default host keeps its section: %+v %v", row, err)
	}
	if _, err := s.UpdateHost(ctx, in.ID, def.ID, Host{Address: "edge.example.com", Section: &gone}); !refused(err, "section_id", "section_not_found") || sectionOf(def.ID) != fast.ID {
		t.Fatalf("the default host into a section that is not there: %v", err)
	}

	set := func(ids, sections []int64) error {
		return st.Tx(ctx, func(q *db.Queries) error {
			if err := LockHostSections(ctx, q, "section_ids", ids, sections); err != nil {
				return err
			}
			return q.SetHostSections(ctx, db.SetHostSectionsParams{Ids: ids, SectionIds: sections})
		})
	}
	ids := []int64{hosts[0].ID, hosts[1].ID, hosts[2].ID}
	if err := set(ids, []int64{0, games.ID}); !refused(err, "section_ids", "host_order_mismatch") {
		t.Fatalf("lists of two lengths: %v", err)
	}
	if err := set(ids, []int64{0, gone, fast.ID}); !refused(err, "section_ids", "section_not_found") || sectionOf(def.ID) != fast.ID {
		t.Fatalf("a section that is not there: %v", err)
	}
	if err := set(ids, []int64{0, games.ID, games.ID}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int64{0, games.ID, games.ID} {
		if got := sectionOf(ids[i]); got != want {
			t.Fatalf("host %d: section %d, want %d", ids[i], got, want)
		}
	}
}
