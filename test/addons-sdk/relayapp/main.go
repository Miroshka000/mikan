// Command relayapp is an application that knows HTTP and nothing of mikan's SDK: addon-relay stands
// before it in the container (spec §12.6) and has the panel's work come as requests. It gives days to
// every new subscription, as many as the admin has set.
//
// The first answer to an event is always a failure, after the days were given: the event comes again, and
// the subscription must not get them twice.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	listen = "127.0.0.1:8080"
	panel  = "http://127.0.0.1:8081/api/v1" // the relay, which adds the token
	// itemHeader names the item a call is made for. The relay makes the keys of the calls of it.
	itemHeader = "Mikan-Item"
	// unluckyDays is what the application does not take in the form, though the manifest does.
	unluckyDays = 13
	bodyMax     = 1 << 20
	callTimeout = 15 * time.Second
)

func main() {
	a := &app{panel: http.Client{Timeout: callTimeout}, failed: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mikan/v3/configure", a.configure)
	mux.HandleFunc("POST /mikan/v3/event", a.event)
	server := &http.Server{Addr: listen, Handler: mux, ReadHeaderTimeout: callTimeout}
	log.Fatal(server.ListenAndServe())
}

type app struct {
	panel http.Client

	mu     sync.Mutex
	failed map[string]bool // the items that had their failure
}

// configure looks at what the admin is about to save.
func (a *app) configure(w http.ResponseWriter, r *http.Request) {
	var item struct {
		Body struct {
			Settings struct {
				Days int `json:"days"`
			} `json:"settings"`
		} `json:"body"`
	}
	if !read(w, r, &item) {
		return
	}
	if item.Body.Settings.Days != unluckyDays {
		answer(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	answer(w, http.StatusOK, map[string]any{"ok": false, "problems": []any{map[string]any{
		"field": "days", "code": "unlucky", "message": map[string]string{"ru": "Не тринадцать", "en": "Not thirteen"}}}})
}

func (a *app) event(w http.ResponseWriter, r *http.Request) {
	var item struct {
		Body struct {
			Type    string `json:"type"`
			Subject struct {
				User int64 `json:"user"`
			} `json:"subject"`
		} `json:"body"`
	}
	if !read(w, r, &item) {
		return
	}
	if item.Body.Type != "user.created" {
		answer(w, http.StatusOK, struct{}{})
		return
	}
	tag := r.Header.Get(itemHeader)
	var saved struct {
		Values struct {
			Days int `json:"days"`
		} `json:"values"`
	}
	if !a.call(w, r, http.MethodGet, "/addon/settings", nil, &saved) {
		return
	}
	if !a.call(w, r, http.MethodPost, fmt.Sprintf("/users/%d/extend", item.Body.Subject.User), map[string]int{"days": saved.Values.Days}, nil) {
		return
	}
	if a.firstTime(tag) {
		answer(w, http.StatusInternalServerError, map[string]any{"code": "stand_failure", "retry": true})
		return
	}
	log.Println(strconv.Quote(tag), "has its days")
	answer(w, http.StatusOK, struct{}{})
}

func (a *app) firstTime(tag string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	had := a.failed[tag]
	a.failed[tag] = true
	return !had
}

// call asks the panel for the item of r. A refusal of the panel is the answer to the item, as it came: the
// relay knows the panel's codes.
func (a *app) call(w http.ResponseWriter, r *http.Request, method, path string, in, out any) (ok bool) {
	raw, err := json.Marshal(in)
	if err != nil {
		log.Panic(err) // numbers alone
	}
	request, err := http.NewRequestWithContext(r.Context(), method, panel+path, bytes.NewReader(raw))
	if err != nil {
		log.Panic(err)
	}
	request.Header.Set(itemHeader, r.Header.Get(itemHeader))
	request.Header.Set("Content-Type", "application/json")
	response, err := a.panel.Do(request)
	if err != nil {
		answer(w, http.StatusBadGateway, map[string]string{"code": "panel_unreachable"})
		return false
	}
	defer func() { _ = response.Body.Close() }()
	got, err := io.ReadAll(io.LimitReader(response.Body, bodyMax))
	if err == nil && response.StatusCode < http.StatusMultipleChoices && out != nil {
		err = json.Unmarshal(got, out)
	}
	if err != nil {
		answer(w, http.StatusBadGateway, map[string]string{"code": "panel_unreadable"})
		return false
	}
	if response.StatusCode >= http.StatusMultipleChoices {
		log.Printf("%s %s: %d", method, path, response.StatusCode)
		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		w.WriteHeader(response.StatusCode)
		_, _ = w.Write(got)
		return false
	}
	return true
}

func read(w http.ResponseWriter, r *http.Request, into any) (ok bool) {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyMax)).Decode(into)
	if err != nil {
		answer(w, http.StatusBadRequest, map[string]any{"code": "unreadable", "retry": false})
	}
	return err == nil
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // the relay waits for it no more
}
