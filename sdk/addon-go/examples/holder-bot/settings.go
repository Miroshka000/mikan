package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	settingsPath      = "/api/v1/addon/settings"
	maxWelcomeRunes   = 1000
	statusCheckBudget = 8 * time.Second
	defaultWelcome    = "Здравствуйте! Это бот сервиса."
)

// botSettings mirrors the settings schema of mikan.addon.json. The panel draws
// the form and stores the values; the addon only reads and validates them.
type botSettings struct {
	Welcome    string `json:"welcome"`
	StaffPosts *bool  `json:"staff_posts"`
	StatusURL  string `json:"status_url"`
}

func (s botSettings) staffPosts() bool { return s.StaffPosts == nil || *s.StaffPosts }

func (s botSettings) withDefaults() botSettings {
	if s.Welcome == "" {
		s.Welcome = defaultWelcome
	}
	return s
}

// settingsStore is read by the update loop and written by the control loop.
type settingsStore struct {
	mu  sync.RWMutex
	cur botSettings
}

func (s *settingsStore) get() botSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur.withDefaults()
}

func (s *settingsStore) set(v botSettings) {
	s.mu.Lock()
	s.cur = v
	s.mu.Unlock()
}

// settingsReply is a draft shape of GET /api/v1/addon/settings (the addons-v3/runtime docs).
type settingsReply struct {
	Values botSettings `json:"values"`
}

func (b *bot) reloadSettings(ctx context.Context) error {
	var reply settingsReply
	if err := b.panel.do(ctx, panelRequest{method: http.MethodGet, path: settingsPath}, &reply); err != nil {
		return fmt.Errorf("read settings: %w", err)
	}
	b.settings.set(reply.Values)
	return nil
}

// problem is one field error shown next to the form field (the addons-v3/runtime docs).
type problem struct {
	Field   string            `json:"field,omitempty"`
	Code    string            `json:"code"`
	Message map[string]string `json:"message"`
}

func validateSettings(s botSettings) []problem {
	var problems []problem
	if n := len([]rune(s.Welcome)); n > maxWelcomeRunes {
		problems = append(problems, problem{Field: "welcome", Code: "too_long",
			Message: map[string]string{"ru": fmt.Sprintf("Не длиннее %d символов", maxWelcomeRunes)}})
	}
	if s.StatusURL != "" {
		if u, err := url.Parse(s.StatusURL); err != nil || u.Scheme != "https" || u.Host == "" {
			// Egress requires TLS (the addons-v3/proxy docs), so a plain http page could never be checked.
			problems = append(problems, problem{Field: "status_url", Code: "not_https",
				Message: map[string]string{"ru": "Нужен адрес https://"}})
		}
	}
	return problems
}

type configureBody struct {
	Settings   botSettings `json:"settings"`
	SecretsSet []string    `json:"secrets_set"`
}

type configureResult struct {
	OK       bool      `json:"ok"`
	Problems []problem `json:"problems,omitempty"`
}

// configure validates the values the admin is saving. They are only proposed:
// the admin may save others by force, so the bot takes the saved values when
// settings.changed comes (the addons-v3/runtime docs).
func (b *bot) configure(body json.RawMessage) (configureResult, error) {
	var in configureBody
	if err := json.Unmarshal(body, &in); err != nil {
		return configureResult{}, fmt.Errorf("configure body: %w", err)
	}
	if problems := validateSettings(in.Settings); len(problems) > 0 {
		return configureResult{OK: false, Problems: problems}, nil
	}
	return configureResult{OK: true}, nil
}

type checkResult struct {
	Status   string    `json:"status"` // ok, warn, fail
	Problems []problem `json:"problems,omitempty"`
}

// check backs the «Проверить» button: it opens the status page through the
// egress proxy, the same path any outgoing request of the addon takes.
func (b *bot) check(ctx context.Context) checkResult {
	s := b.settings.get()
	if s.StatusURL == "" {
		return checkResult{Status: "ok"}
	}
	ctx, cancel := context.WithTimeout(ctx, statusCheckBudget)
	defer cancel()
	if err := probe(ctx, b.egress, s.StatusURL); err != nil {
		return checkResult{Status: "warn", Problems: []problem{{Field: "status_url", Code: "unreachable",
			Message: map[string]string{"ru": "Страница статуса не открылась: " + err.Error()}}}}
	}
	return checkResult{Status: "ok"}
}
