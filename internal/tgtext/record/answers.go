//go:build tgrecord

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"

	"mikan/internal/tgtext"
)

// answersFile is where the answers are kept, in the directory of the samples.
const answersFile = "recorded/answers.json"

// text is what a sample has to send.
type text struct {
	Mode string          `json:"mode,omitempty"`
	Text string          `json:"text"`
	Sent []tgtext.Entity `json:"sent,omitempty"`
}

// answer is what Telegram made of a text: a message, or the description of a refusal. An
// account is in it by its id alone, whatever else Telegram told of it.
type answer struct {
	Text        string          `json:"text,omitempty"`
	Entities    []tgtext.Entity `json:"entities,omitempty"`
	Description string          `json:"description,omitempty"`
}

type record struct {
	text
	Answer answer `json:"answer"`
}

type answers []record

// readTexts are the texts of every file of samples in dir, each once.
func readTexts(dir string) ([]text, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var all answers
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var texts []text
		if err := json.Unmarshal(raw, &texts); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		for _, t := range texts {
			if len(t.Sent) == 0 {
				t.Sent = nil // the file of answers does not tell one from the other
			}
			if !all.has(t) {
				all = append(all, record{text: t})
			}
		}
	}
	out := make([]text, len(all))
	for i, r := range all {
		out[i] = r.text
	}
	return out, nil
}

func readAnswers(file string) (answers, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out answers
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return out, nil
}

func (a answers) has(t text) bool {
	for _, r := range a {
		if reflect.DeepEqual(r.text, t) {
			return true
		}
	}
	return false
}

// write keeps the answers one a line, so that a new recording shows what changed.
func (a answers) write(file string) error {
	var out bytes.Buffer
	out.WriteString("[")
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	for i, r := range a {
		if i > 0 {
			out.WriteString(",")
		}
		out.WriteString("\n")
		if err := encoder.Encode(r); err != nil {
			return err
		}
		out.Truncate(out.Len() - 1) // the line feed of Encode, which the comma goes before
	}
	out.WriteString("\n]\n")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, out.Bytes(), 0o600)
}
