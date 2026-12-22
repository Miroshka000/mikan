package v3migrate

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// officialVectors is testdata/addons-v3/migrate/official-v2.json, which the host's tests run too.
type officialVectors struct {
	Comment  string `json:"_comment"`
	Official []struct {
		ID       string   `json:"id"`
		Image    string   `json:"image"`
		Protocol int      `json:"protocol"`
		Secrets  []string `json:"secrets"`
	} `json:"official"`
	Cases []struct {
		Name     string `json:"name"`
		ID       string `json:"id"`
		Source   string `json:"source"`
		Image    string `json:"image"`
		Protocol int    `json:"protocol"`
		Official bool   `json:"official"`
	} `json:"cases"`
}

func readOfficial(t *testing.T) officialVectors {
	t.Helper()
	b, err := os.ReadFile("../../../../testdata/addons-v3/migrate/official-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var v officialVectors
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The panel's table is the one the host reads, line by line.
func TestOfficialTableIsTheSharedOne(t *testing.T) {
	want := make([]Official, 0, len(officials))
	for _, o := range readOfficial(t).Official {
		line := Official{ID: o.ID, Image: o.Image, Protocol: o.Protocol}
		if len(o.Secrets) > 0 {
			line.Secrets = o.Secrets
		}
		want = append(want, line)
	}
	if !reflect.DeepEqual(officials, want) {
		t.Errorf("the panel has %+v, the shared table %+v", officials, want)
	}
	for _, o := range officials {
		if got, ok := OfficialOf(o.ID, "", o.Image, o.Protocol); !ok || !reflect.DeepEqual(got, o) {
			t.Errorf("%s is %+v, %t", o.ID, got, ok)
		}
	}
}

// An entry that differs from a line of the table in anything at all is not mikan's: the rights and
// the data of the official one would go to other code.
func TestOfficialOf(t *testing.T) {
	cases := readOfficial(t).Cases
	taken := 0
	for _, tc := range cases {
		got, ok := OfficialOf(tc.ID, tc.Source, tc.Image, tc.Protocol)
		if ok != tc.Official || ok && got.ID != tc.ID || !ok && !reflect.DeepEqual(got, Official{}) {
			t.Errorf("%s: %+v, %t; want %t", tc.Name, got, ok, tc.Official)
		}
		if ok {
			taken++
		}
	}
	if taken == 0 || taken == len(cases) {
		t.Errorf("%d of %d cases are official: the table proves nothing", taken, len(cases))
	}
}
