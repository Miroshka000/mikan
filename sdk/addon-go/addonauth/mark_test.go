package addonauth

import "testing"

// A caller that edits the BodyScopes of a returned Mark must not open a field for everyone.
func TestMarkOfReturnsItsOwnBodyScopes(t *testing.T) {
	m, _ := MarkOf("update-user")
	if m.BodyScopes["disabled"] != "users:moderate" {
		t.Fatalf("update-user: body scopes %v", m.BodyScopes)
	}
	m.BodyScopes["disabled"] = "users:write"
	if again, _ := MarkOf("update-user"); again.BodyScopes["disabled"] != "users:moderate" {
		t.Fatalf("disabled is opened by %q after a caller's edit", again.BodyScopes["disabled"])
	}
}

// A caller that edits the Budget of a returned Mark must not change the contract's table: the
// panel keeps marks on its operations and writes them into its OpenAPI document.
func TestMarkOfReturnsItsOwnBudget(t *testing.T) {
	const op = "extend-user"
	m, ok := MarkOf(op)
	if !ok || len(m.Budget) == 0 {
		t.Fatalf("%s: no mark with a budget", op)
	}
	want := m.Budget[0]
	m.Budget[0] = "changed"
	if again, _ := MarkOf(op); again.Budget[0] != want {
		t.Fatalf("MarkOf(%s).Budget[0] = %q after a caller's edit, want %q", op, again.Budget[0], want)
	}
}
