package addonauth

import "testing"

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
