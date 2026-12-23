package command

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"testing"
)

func TestTheStatusTellsWhoseFaultItIs(t *testing.T) {
	broken := errors.New("broken")
	for _, tc := range []struct {
		err  error
		want int
	}{
		{nil, 0},
		{broken, 1},
		{Usage(broken), 2},
		{fmt.Errorf("probe: %w", Usage(broken)), 2},
	} {
		if got := status(tc.err); got != tc.want {
			t.Errorf("%v ends with %d, want %d", tc.err, got, tc.want)
		}
	}
	if got := Usage(broken).Error(); got != "broken" {
		t.Errorf("the mark shows: %q", got)
	}
}

func TestListTakesAFlagMoreThanOnce(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var list List
	fs.Var(&list, "listen", "")
	if err := fs.Parse([]string{"-listen", "a", "-listen=b"}); err != nil || !slices.Equal(list, []string{"a", "b"}) {
		t.Errorf("%v (%v)", list, err)
	}
	if list.String() != "a b" {
		t.Errorf("%q", list.String())
	}
}
