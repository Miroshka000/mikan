package settings

// Problem is something wrong with a value, which the admin sees at its field.
type Problem struct {
	// Field is a field of the form by its name, "" for the whole form.
	Field string `json:"field"`
	// Code is the addon's own: a-z, 0-9, _ and ., up to 64 characters.
	Code string `json:"code"`
	// Message is a plain text up to 500 characters by language, ru and en.
	Message map[string]string `json:"message,omitempty"`
}

// State is how the check of the addon went.
type State string

// The states the panel knows.
const (
	OK   State = "ok"
	Warn State = "warn" // it works, and something is not right
	Fail State = "fail"
)

// Status is what the addon answers to the button Check. Without a State it is OK when there are no
// problems and Fail when there are.
type Status struct {
	State    State     `json:"status"`
	Problems []Problem `json:"problems,omitempty"`
}
