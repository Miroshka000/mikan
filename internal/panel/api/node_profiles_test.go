package api

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/proto"
)

// A node that got nothing of a profile is told as the API refuses the same inbound alone:
// a code the web has words for, and what the words name. A failure of the panel's own is
// internal to the admin and goes whole to the log: its text (SQL, addresses) is not sent.
func TestApplyOutcomeSaysCodesNotErrors(t *testing.T) {
	var log bytes.Buffer
	h := &handlers{d: Deps{Log: slog.New(slog.NewTextHandler(&log, nil))}}
	const leak = `pq: duplicate key value violates unique constraint "inbounds_node_id_name_key"`
	for _, c := range []struct {
		err         error
		code, value string
	}{
		{nil, "", ""},
		{errors.New(leak), "internal", ""},
		{domain.ErrUnknownNode, "unknown_node", ""},
		{domain.ErrInboundChanged, "inbound_changed", ""},
		{&domain.PortInUseError{PortHolder: domain.PortHolder{Kind: domain.PortInbound, Name: "vless-xhttp"}}, "port_in_use", "vless-xhttp"},
		{&domain.PortInUseError{PortHolder: domain.PortHolder{Kind: domain.PortRelay}}, "port_relay", ""},
		{&domain.NameInUseError{Owner: "tuic"}, "name_in_use", "tuic"},
		{&proto.Error{Code: "reality_dest_private", Field: "reality-config.dest", Detail: "inside.example.org"}, "reality_dest_private", "inside.example.org"},
		{&nodeapi.Error{Code: "bad_request", Message: "listener: bad padding"}, "config_mihomo", "listener: bad padding"},
	} {
		r := domain.NodeApplyOutcome{NodeID: 2, Err: c.err}
		h.wordOutcome(&r)
		if r.Error != c.code || r.ErrorValue != c.value {
			t.Errorf("%v: %q %q, want %q %q", c.err, r.Error, r.ErrorValue, c.code, c.value)
		}
	}
	if !strings.Contains(log.String(), "inbounds_node_id_name_key") {
		t.Fatalf("the failure is not in the log: %s", log.String())
	}
}
