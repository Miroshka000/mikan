package cli

import "testing"

func TestVersion(t *testing.T) {
	if got := newAuthor(t).mustRun("version"); got != "1.0.0-rc.1\n" {
		t.Errorf("version printed %q", got)
	}
	// A released binary is told its version, as Go knows that of go install alone.
	if got := OS("1.2.3").Version; got != "1.2.3" {
		t.Errorf("the version given at the build is %q", got)
	}
	if got := OS("").Version; got == "" {
		t.Error("a build by go install has no version")
	}
}
