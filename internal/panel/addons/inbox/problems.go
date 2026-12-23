package inbox

import (
	"encoding/json"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// What an addon shows the admin comes from a foreign process: the problems of configure and
// check and what it reports of itself. The panel takes it within the limits of inbox.yaml
// problems alone, 422 problems_invalid with a pointer otherwise, and keeps only what it shows,
// as plain text on one line.

// Verdict is the addon's answer to configure (§12.5): the values fit, or Problems say why they
// do not, each beside its field. It may give none.
type Verdict struct {
	OK       bool
	Problems []v3auth.AddonProblem
}

// adminLangs are the languages the admin's side has: a text in another one shows nowhere, so it
// is dropped unread.
var adminLangs = []string{string(spec.LangRu), string(spec.LangEn)}

// fieldName is the name of a field of a form (identifier in manifest.schema.json).
var fieldName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// VerdictOf reads the result of an answer to configure, {ok, problems}, which payment.check of the
// payments lane has too. Values that fit have no problems, whatever the addon lists beside them.
func VerdictOf(result json.RawMessage) (Verdict, error) {
	var in struct {
		OK       json.RawMessage `json:"ok"`
		Problems json.RawMessage `json:"problems"`
	}
	if err := decodeAt("/result", result, &in); err != nil {
		return Verdict{}, err
	}
	var ok *bool
	if err := decodeAt("/result/ok", in.OK, &ok); err != nil {
		return Verdict{}, err
	}
	if ok == nil {
		return Verdict{}, problemsInvalid("/result/ok")
	}
	problems, err := problemsOf(in.Problems, "/result/problems")
	if err != nil {
		return Verdict{}, err
	}
	if *ok {
		return Verdict{OK: true}, nil
	}
	return Verdict{Problems: problems}, nil
}

// checkOf reads the result of an answer to check, {status, problems}.
func checkOf(result json.RawMessage) (v3auth.CheckOutcome, error) {
	var in struct {
		Status   json.RawMessage `json:"status"`
		Problems json.RawMessage `json:"problems"`
	}
	if err := decodeAt("/result", result, &in); err != nil {
		return v3auth.CheckOutcome{}, err
	}
	var status v3auth.CheckStatus
	if err := decodeAt("/result/status", in.Status, &status); err != nil {
		return v3auth.CheckOutcome{}, err
	}
	switch status {
	case v3auth.CheckOK, v3auth.CheckWarn, v3auth.CheckFail:
	default:
		return v3auth.CheckOutcome{}, problemsInvalid("/result/status")
	}
	problems, err := problemsOf(in.Problems, "/result/problems")
	if err != nil {
		return v3auth.CheckOutcome{}, err
	}
	return v3auth.CheckOutcome{Status: status, Problems: problems}, nil
}

// ReportOf is what an addon reports of itself at at (report-addon-status) as the admin sees it,
// or the refusal of what breaks the rules, by its pointer in the body. A trouble has a code; that
// it is over needs none.
func ReportOf(status, code string, message map[string]string, at time.Time) (v3auth.AddonReport, error) {
	r := v3auth.AddonReport{Status: v3auth.ReportStatus(status), Code: code, At: at}
	switch {
	case r.Status != v3auth.ReportOK && r.Status != v3auth.ReportDegraded:
		return v3auth.AddonReport{}, problemsInvalid("/status")
	case (code != "" || r.Status == v3auth.ReportDegraded) && !answerCode.MatchString(code):
		return v3auth.AddonReport{}, problemsInvalid("/code")
	}
	var err error
	if r.Message, err = messageOf(message, "/message"); err != nil {
		return v3auth.AddonReport{}, err
	}
	return r, nil
}

// problemsOf reads a list of problems, at the pointer at in the answer.
func problemsOf(raw json.RawMessage, at string) ([]v3auth.AddonProblem, error) {
	var list []json.RawMessage
	if err := decodeAt(at, raw, &list); err != nil {
		return nil, err
	}
	if len(list) > spec.InboxProblemsMax {
		return nil, problemsInvalid(at)
	}
	problems := make([]v3auth.AddonProblem, len(list))
	for i, item := range list {
		p, err := problemOf(item, at+"/"+strconv.Itoa(i))
		if err != nil {
			return nil, err
		}
		problems[i] = p
	}
	return problems, nil
}

// problemOf reads one problem. A field the form cannot have makes it a problem of the form as a
// whole: the admin sees it all the same.
func problemOf(raw json.RawMessage, at string) (v3auth.AddonProblem, error) {
	var in struct {
		Field   json.RawMessage `json:"field"`
		Code    json.RawMessage `json:"code"`
		Message json.RawMessage `json:"message"`
	}
	if err := decodeAt(at, raw, &in); err != nil {
		return v3auth.AddonProblem{}, err
	}
	var p v3auth.AddonProblem
	if err := decodeAt(at+"/field", in.Field, &p.Field); err != nil {
		return v3auth.AddonProblem{}, err
	}
	if !fieldName.MatchString(p.Field) {
		p.Field = ""
	}
	if err := decodeAt(at+"/code", in.Code, &p.Code); err != nil {
		return v3auth.AddonProblem{}, err
	}
	if !answerCode.MatchString(p.Code) {
		return v3auth.AddonProblem{}, problemsInvalid(at + "/code")
	}
	var message map[string]string
	if err := decodeAt(at+"/message", in.Message, &message); err != nil {
		return v3auth.AddonProblem{}, err
	}
	var err error
	if p.Message, err = messageOf(message, at+"/message"); err != nil {
		return v3auth.AddonProblem{}, err
	}
	return p, nil
}

// messageOf is a text by language as the panel shows it; a language it says nothing in is not
// there. The limit is on the characters the addon sent.
func messageOf(text map[string]string, at string) (map[string]string, error) {
	shown := make(map[string]string, len(adminLangs))
	for _, lang := range adminLangs {
		if utf8.RuneCountInString(text[lang]) > spec.InboxMessageMax {
			return nil, problemsInvalid(at + "/" + lang)
		}
		if line := spec.CleanLine(text[lang], spec.InboxMessageMax); line != "" {
			shown[lang] = line
		}
	}
	return shown, nil
}

// decodeAt decodes raw, which is at the pointer at in the answer, into into: a value of another
// type is refused there, one left out leaves into as it is. A field the panel does not know is
// no mistake: a later minor may have it (§14.2).
func decodeAt(at string, raw json.RawMessage, into any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return problemsInvalid(at)
	}
	return nil
}

// problemsInvalid is the refusal of what is at the pointer at of an answer or a report.
func problemsInvalid(at string) error { return refuse(addonauth.CodeProblemsInvalid, at) }
