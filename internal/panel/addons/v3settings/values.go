package v3settings

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3secrets"
)

// The codes of what the panel itself does not take of a value, beside those of the form
// (manifest.Problem). The list is closed: the admin's side has a text for each.
const (
	ProblemNotFound   = "not_found"  // no such object of the panel (x-mikan-ref)
	ProblemNotPublic  = "not_public" // a host of a private or special-use zone
	ProblemTelegram   = "telegram"   // a host of Telegram, which egress never opens
	ProblemCharacters = "characters" // a text with a NUL, which the database keeps in no document
)

// Problem is a value that is not taken.
type Problem struct {
	// Path is where among the values, as credscan writes one: "menu_hosts[2]"; "" is the form as a
	// whole.
	Path string
	// Secret names the secret the problem is of, "" for one of the values.
	Secret string
	Code   string
	// Host is the one ProblemNotPublic and ProblemTelegram are about, "" with another code.
	Host string
}

// ProblemsError: the form or the panel does not take the values, and nothing saves them.
type ProblemsError struct {
	// Problems are at most as many as an addon's answer to configure may have.
	Problems []Problem
}

func (e *ProblemsError) Error() string {
	first := e.Problems[0]
	return fmt.Sprintf("v3settings: %d problems, the first %s at %q", len(e.Problems), first.Code, cmp.Or(first.Secret, first.Path))
}

// CredentialError: a value holds a credential no addon gets (§10.5). It says what kind and where,
// never what.
type CredentialError struct {
	Found credscan.Finding
	// InSecrets: Found.Path is the name of a secret, not a place among the values.
	InSecrets bool
}

func (e *CredentialError) Error() string {
	return fmt.Sprintf("v3settings: a credential (%s) at %q", e.Found.Kind, e.Found.Path)
}

// checkCredentials refuses values that hold a credential of the panel's, by its value, or one of
// anyone's, by its shape. The values are the admin's own, so they are held to the secrets he chose
// as well (credscan.PanelSecrets.Unguessable). So are the secrets he entered, though for an addon that
// takes payments by their values alone (v3secrets.Changes.Credential).
func (s *Service) checkCredentials(ctx context.Context, values map[string]any, entered v3secrets.Changes, payments bool) error {
	secrets, err := credscan.LoadSecrets(ctx, s.store.Q, values)
	if err != nil {
		return err
	}
	if found := credscan.Scan(values, secrets); found != nil {
		return &CredentialError{Found: *found}
	}
	found, err := entered.Credential(ctx, s.store.Q, payments)
	if err != nil {
		return err
	}
	if found != nil {
		return &CredentialError{Found: *found, InSecrets: true}
	}
	return nil
}

// checkValues refuses values of iid that the form does not take, by what it made of them (checked), or
// that the panel does not: an object there is not, a host that may not be opened, a text it cannot keep.
// ofSecrets are the problems of the secrets entered beside them, to be told at once.
func (s *Service) checkValues(ctx context.Context, iid string, checked manifest.Checked, values map[string]any, ofSecrets []v3secrets.Problem) error {
	var problems []Problem
	for _, p := range checked.Problems {
		problems = append(problems, Problem{Path: pathOf(p.Pointer), Code: p.Code})
	}
	problems = append(problems, unkeepable("", values)...)
	for _, h := range checked.Hosts {
		if code := closedHost(h); code != "" {
			problems = append(problems, Problem{Path: h.Field, Code: code, Host: h.Host})
		}
	}
	missing, err := s.missingObjects(ctx, iid, checked.Refs)
	if err != nil {
		return err
	}
	problems = append(problems, missing...)
	for _, p := range ofSecrets {
		problems = append(problems, Problem{Secret: p.Name, Code: p.Code})
	}
	if len(problems) == 0 {
		return nil
	}
	return &ProblemsError{Problems: problems[:min(len(problems), spec.InboxProblemsMax)]}
}

// unkeepable are the problems of the texts of v, at path, that hold a NUL.
func unkeepable(path string, v any) []Problem {
	var problems []Problem
	switch v := v.(type) {
	case string:
		if strings.ContainsRune(v, 0) {
			problems = append(problems, Problem{Path: path, Code: ProblemCharacters})
		}
	case []any:
		for i, item := range v {
			problems = append(problems, unkeepable(atIndex(path, i), item)...)
		}
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(v)) {
			problems = append(problems, unkeepable(atName(path, name), v[name])...)
		}
	}
	return problems
}

func atIndex(path string, i int) string { return path + "[" + strconv.Itoa(i) + "]" }

func atName(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// pathOf writes a JSON pointer into the values as a path. A number in it is the index of an array:
// no field of a form is named by one.
func pathOf(pointer string) string {
	var path string
	for _, token := range strings.Split(pointer, "/")[1:] {
		if i, err := strconv.Atoi(token); err == nil {
			path = atIndex(path, i)
			continue
		}
		path = atName(path, strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~"))
	}
	return path
}

// wholeNumbers is values with each number that has no fraction written as an integer. JSON has one
// kind of number, and the form takes 7.0 for a whole one, but an addon reads a field of type integer
// into an integer of its language, which 7.0 is not.
func wholeNumbers(values map[string]any) map[string]any {
	out := make(map[string]any, len(values))
	for name, v := range values {
		out[name] = wholeNumber(v)
	}
	return out
}

// maxExactInt bounds the integers a float64 holds one by one, 2^53: past it a number stays as it is
// written.
const maxExactInt = 1 << 53

func wholeNumber(v any) any {
	switch v := v.(type) {
	case map[string]any:
		return wholeNumbers(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = wholeNumber(item)
		}
		return out
	case json.Number:
		if !strings.ContainsAny(v.String(), ".eE") {
			return v
		}
		var x float64
		if err := addontrust.DecodeStrict([]byte(v), len(v), &x); err != nil || x != math.Trunc(x) || math.Abs(x) >= maxExactInt {
			return v
		}
		return json.Number(strconv.FormatInt(int64(x), 10))
	}
	return v
}
