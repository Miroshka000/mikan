package api

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// A deletion that would leave a tariff of chosen servers with none is refused (tariff_servers),
// the tariff named: its last protocol chosen alone, the last protocol of the one node it chose
// whole, and that node while the node beside it has nothing on it. A node chosen whole is a
// server only with a protocol on it: one of two protocols goes, and so does the node once the
// one beside it has a protocol. A tariff with no server before a deletion does not stop it.
func TestDeletionLeavesEveryTariffAServer(t *testing.T) {
	f := newRoutingFixture(t)
	ctx := context.Background()
	tariffs, err := f.st.ListTariffs(ctx)
	if err != nil || len(tariffs) < 3 {
		t.Fatalf("the seeded tariffs: %d %v", len(tariffs), err)
	}
	single, whole, empty := tariffs[0], tariffs[1], tariffs[2]
	choose := func(tariff db.Tariff, in domain.ServersInput) {
		t.Helper()
		if err := domain.SetTariffServers(ctx, f.st, tariff.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	protocol := func(node int64, name string) db.Inbound {
		t.Helper()
		in, err := f.st.CreateInbound(ctx, db.CreateInboundParams{NodeID: node, Name: name, Preset: "custom", Port: "443", Config: "type: vless\n", CreatedAt: 1, UpdatedAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	path := func(in db.Inbound) string { return "/api/v1/inbounds/" + strconv.FormatInt(in.ID, 10) }
	refusedFor := func(path string, tariff db.Tariff) {
		t.Helper()
		p := f.refused(http.MethodDelete, path, nil, http.StatusConflict, "tariff_servers")
		if len(p.Errors) != 1 || p.Errors[0].Value != tariff.Name {
			t.Fatalf("DELETE %s: %+v, want %q alone named", path, p.Errors, tariff.Name)
		}
	}
	alone, a, b := protocol(1, "alone"), protocol(3, "a"), protocol(3, "b")
	choose(single, domain.ServersInput{Inbounds: []int64{alone.ID}})
	choose(whole, domain.ServersInput{Nodes: []int64{3}})
	choose(empty, domain.ServersInput{Nodes: []int64{2}}) // node 2 has no protocol

	refusedFor(path(alone), single)
	f.ok(http.MethodDelete, path(a), nil, http.StatusNoContent, nil)
	refusedFor(path(b), whole)

	choose(whole, domain.ServersInput{Nodes: []int64{3, 2}})
	refusedFor("/api/v1/nodes/3", whole)
	protocol(2, "c")
	f.ok(http.MethodDelete, "/api/v1/nodes/3", nil, http.StatusNoContent, nil)
}
