package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/storetest"
)

// `mikan admin ports` says the ports the panel listens on, for the installer: they stay open
// in ufw when the node beside the panel leaves and its ports close.
func TestPortsSaysThePanelsPorts(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	set := settings.New(st.Q)
	ports := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := portsCmd(ctx, set, &out); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String())
	}
	if got := ports(); got != `{"panel":0,"sub":0}` {
		t.Fatalf("neither set: %s", got)
	}
	for k, v := range map[string]any{settings.KeyPanelPort: 2053, settings.KeySubPort: 8443} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	if got := ports(); got != `{"panel":2053,"sub":8443}` {
		t.Fatalf("both set: %s", got)
	}
}
