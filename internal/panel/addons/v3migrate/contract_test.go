package v3migrate

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/secure"
)

// transition is the directory of the examples of one move and of the cases the host runs too.
const transition = "../../../../testdata/addons-v3/migrate/transition/"

func example(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(transition + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// readStatus reads a mark as the host does.
func readStatus(data []byte) (Status, error) {
	var s Status
	if err := addontrust.DecodeStrict(data, statusMaxBytes, &s); err != nil {
		return Status{}, err
	}
	return s, s.check()
}

// Every field of the examples has its place in the types, and nothing else is written.
func TestExamplesAreReadWhole(t *testing.T) {
	plan, err := parsePlan(example(t, "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	done, err := readStatus(example(t, "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	need, err := readStatus(example(t, "need-plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	for name, read := range map[string]any{"plan.json": plan, "status.json": done, "need-plan.json": need} {
		written, err := json.Marshal(read)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := tree(t, written), tree(t, example(t, name)); !reflect.DeepEqual(got, want) {
			t.Errorf("%s is read as\n%v, want\n%v", name, got, want)
		}
	}
}

func tree(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

type transitionCase struct {
	Name, File, At string
	Edits          [][2]string
	Size           int
}

func (c transitionCase) document(t *testing.T) []byte {
	t.Helper()
	text := string(example(t, c.File))
	for _, edit := range c.Edits {
		if strings.Count(text, edit[0]) != 1 {
			t.Fatalf("%s stands %d times", edit[0], strings.Count(text, edit[0]))
		}
		text = strings.Replace(text, edit[0], edit[1], 1)
	}
	return []byte(text + strings.Repeat(" ", max(0, c.Size-len(text))))
}

func (c transitionCase) read(t *testing.T) error {
	t.Helper()
	var err error
	if c.File == "plan.json" {
		_, err = parsePlan(c.document(t))
	} else {
		_, err = readStatus(c.document(t))
	}
	return err
}

func TestTransitionCases(t *testing.T) {
	var table struct {
		Empty          json.RawMessage
		Taken, Refused []transitionCase
	}
	if err := json.Unmarshal(example(t, "cases.json"), &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Taken) == 0 || len(table.Refused) == 0 {
		t.Fatal("cases.json has no cases")
	}
	if _, err := parsePlan(table.Empty); err != nil {
		t.Errorf("the plan of a server that had no addons: %v", err)
	}
	for _, c := range table.Taken {
		t.Run(c.File+": "+c.Name, func(t *testing.T) {
			if err := c.read(t); err != nil {
				t.Error(err)
			}
		})
	}
	for _, c := range table.Refused {
		t.Run(c.File+": "+c.Name, func(t *testing.T) {
			if err := c.read(t); err == nil || c.At != "" && !strings.Contains(err.Error(), "at "+strconv.Quote(c.At)) {
				t.Errorf("%v, want a fault at %q", err, c.At)
			}
		})
	}
}

// v2Entry is an entry of the state of a host, for what the examples say of it.
type v2Entry struct {
	Version, Image, Digest, Source, Kind, Listen, Status, Reason, Token string

	PanelToken string `json:"panel_token"`
	Protocol   int
}

// The examples are of one server: the state before, the plan made of it, the mark and the state after.
// The tests of both sides take them for their own.
func TestExamplesTellOneMove(t *testing.T) {
	plan, err := parsePlan(example(t, "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	status, err := readStatus(example(t, "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	if status.PlanID != plan.ID {
		t.Errorf("the mark is of the plan %s, not %s", status.PlanID, plan.ID)
	}
	var before, after struct {
		Adapters map[string]v2Entry
		Installs map[string]struct{ Digest string }
		WantGen  int64 `json:"want_gen"`
	}
	for name, state := range map[string]any{"state-v2.json": &before, "state-moved.json": &after} {
		if err := json.Unmarshal(example(t, name), state); err != nil {
			t.Fatal(name, err)
		}
	}
	planned := map[string]bool{}
	for _, item := range plan.Adopt {
		was := before.Adapters[item.IID]
		if _, ok := OfficialOf(item.IID, was.Source, was.Image, was.Protocol); !ok {
			t.Errorf("%s goes over and is not official", item.IID)
		}
		if want := (PlanFrom{Protocol: max(was.Protocol, 1), Source: was.Source, Image: was.Image, Version: was.Version, Digest: was.Digest}); *item.From != want {
			t.Errorf("%s was %+v, the plan says %+v", item.IID, want, *item.From)
		}
		runs, ok := after.Installs[item.IID]
		if ok != (status.Installs[item.IID].Outcome == OutcomeMoved) || ok && runs.Digest != item.Digest {
			t.Errorf("%s: %+v after the outcome %q", item.IID, runs, status.Installs[item.IID].Outcome)
		}
		planned[item.IID] = true
	}
	for _, stop := range plan.Stop {
		was := before.Adapters[stop.IID]
		if want := (PlanStop{IID: stop.IID, Protocol: was.Protocol, Source: was.Source, Kind: was.Kind, Version: was.Version, Image: was.Image,
			Digest: was.Digest, Listen: was.Listen}); stop != want {
			t.Errorf("%s was %+v, the plan says %+v", stop.IID, want, stop)
		}
		planned[stop.IID] = true
	}
	ids := slices.Sorted(maps.Keys(planned))
	if had, told := slices.Sorted(maps.Keys(before.Adapters)), slices.Sorted(maps.Keys(status.Installs)); !slices.Equal(ids, had) || !slices.Equal(ids, told) {
		t.Errorf("the plan is of %q, the state of %q, the mark of %q", ids, had, told)
	}
	for iid, in := range status.Installs {
		entry, stays := after.Adapters[iid]
		if want := in.Outcome == OutcomeStopped || in.Outcome == OutcomeFailed; stays != want {
			t.Errorf("%s stays in the state after it was %s: %v", iid, in.Outcome, stays)
		}
		if stays && (entry.Status != "stopped" || entry.Reason != "protocol_removed" || entry.Token+entry.PanelToken+entry.Listen != "") {
			t.Errorf("%s stopped as %+v", iid, entry)
		}
	}
	if after.WantGen != status.WantGen {
		t.Errorf("the host has applied the want.json %d, the mark is of %d", after.WantGen, status.WantGen)
	}
}

// put writes data where the host puts the file.
func put(t *testing.T, dir, file string, data []byte) {
	t.Helper()
	path := at(dir, file)
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, fileMode); err != nil {
		t.Fatal(err)
	}
}

func TestReadPlanAndItsDocuments(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadPlan(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("no plan yet: %v", err)
	}
	body := []byte("{}\n")
	sum := secure.SHA256Hex(string(body))
	put(t, dir, DocumentDir+"/"+sum, body)
	if got, err := ReadDocument(dir, sum); err != nil || string(got) != string(body) {
		t.Errorf("the document reads as %q, %v", got, err)
	}
	other, long := strings.Repeat("a", 64), []byte(strings.Repeat(" ", documentMaxBytes+1))
	if _, err := ReadDocument(dir, other); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a document that is not there: %v", err)
	}
	put(t, dir, DocumentDir+"/"+other, body)
	put(t, dir, DocumentDir+"/"+secure.SHA256Hex(string(long)), long)
	put(t, dir, PlanFile, example(t, "plan.json"))
	for _, name := range []string{other, secure.SHA256Hex(string(long)), "", "../plan.json", strings.ToUpper(sum)} {
		if got, err := ReadDocument(dir, name); err == nil {
			t.Errorf("%q reads as %.20q", name, got)
		}
	}

	plan, err := ReadPlan(dir)
	if err != nil {
		t.Fatal(err)
	}
	// A plan the host has written since the panel read its own is not the panel's to take away.
	if err := RemovePlan(dir, strings.Repeat("0", 32)); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPlan(dir); err != nil {
		t.Errorf("another plan is gone: %v", err)
	}
	for range 2 {
		if err := RemovePlan(dir, plan.ID); err != nil {
			t.Fatal(err)
		}
	}
	if left, err := os.ReadDir(at(dir, "v3")); err != nil || len(left) != 0 {
		t.Errorf("after the plan is removed: %v, %v", left, err)
	}
	put(t, dir, PlanFile, []byte("{"))
	if err := RemovePlan(dir, plan.ID); err == nil {
		t.Error("a plan that does not read passes for removed")
	}
}

func TestWriteStatus(t *testing.T) {
	dir := t.TempDir()
	want, err := readStatus(example(t, "status.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []Status{{State: StateNeedPlan, At: 1}, want} {
		s.Format = 0
		if err := WriteStatus(dir, s); err != nil {
			t.Fatal(err)
		}
	}
	written := func() []byte {
		data, err := os.ReadFile(at(dir, StatusFile))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if got, err := readStatus(written()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("reads as %+v, %v", got, err)
	}
	was := written()
	many := Status{State: StateDone, PlanID: want.PlanID, At: 1, WantGen: 1, Installs: map[string]StatusInstall{}}
	for i := range 2000 {
		many.Installs["addon-"+strconv.Itoa(i)] = StatusInstall{Outcome: OutcomePendingConsent}
	}
	for name, s := range map[string]Status{"done by no plan": {State: StateDone, At: 1, WantGen: 1}, "too long for the host": many} {
		if err := WriteStatus(dir, s); err == nil {
			t.Errorf("a mark %s is written", name)
		}
	}
	if string(written()) != string(was) {
		t.Error("a mark that was refused took the place of the last one")
	}
}
