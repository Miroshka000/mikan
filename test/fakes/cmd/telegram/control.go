package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"mikan/test/fakes/telegram"
)

// maxControl bounds a request to the control.
const maxControl = 1 << 20

// newHandler is Telegram, with its control at /_/, which no bot's address starts with.
func newHandler(fake *telegram.Server) http.Handler {
	c := control{fake}
	mux := http.NewServeMux()
	mux.Handle("/", fake)
	mux.HandleFunc("POST /_/push", answer(c.push))
	mux.HandleFunc("POST /_/fail", answer(c.fail))
	mux.HandleFunc("POST /_/chat", answer(c.chat))
	mux.HandleFunc("GET /_/sent", c.sent)
	return mux
}

// control is how a stand plays the people of this Telegram and sees what the bot did:
//
//	POST /_/push {"from": 555, "text": "/start"}             a person writes
//	POST /_/push {"from": 555, "press": "menu", "message": 7} presses a button of a message
//	POST /_/push {"from": 555, "pay": "https://t.me/$…"}     pays an invoice in Stars
//	POST /_/push {"update": {…}}                             any update of the Bot API
//	POST /_/fail {"method": "sendMessage", "code": 429, "retry_after": 5, "times": 1}
//	                                                         refuses so many calls, 0 all from now on;
//	                                                         without a code the method works again
//	POST /_/chat {"id": -1001, "kind": "channel", "title": "News", "username": "news",
//	              "bot": "administrator", "members": {"555": {"status": "member"}}}
//	                                                         a group or a channel and who is in it; the bot
//	                                                         is administrator, member, left or kicked there
//	GET /_/sent?from=N                                       the calls of the bot after the first N
//	GET /_/sent?chat=555                                     the messages of a chat as they show now
type control struct{ fake *telegram.Server }

// answer is a handler of a JSON request: f's answer as JSON, or its error as a 400.
func answer[T any](f func(T) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var asked T
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxControl))
		dec.DisallowUnknownFields() // a field with a slip in its name would go unnoticed
		err := dec.Decode(&asked)
		var got any
		if err == nil {
			got, err = f(asked)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, got)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v) // a caller that left reads no answer
}

type pushed struct {
	From     int64          `json:"from"`
	Name     string         `json:"name"`
	Username string         `json:"username"`
	Lang     string         `json:"lang"`
	Text     string         `json:"text"`
	Press    string         `json:"press"`
	Message  int64          `json:"message"`
	Pay      string         `json:"pay"`
	Update   map[string]any `json:"update"`
}

var errPush = errors.New("a push is an update, or from and one of text, press and pay")

func (p pushed) valid() bool {
	n := 0
	for _, does := range []bool{p.Text != "", p.Press != "", p.Pay != "", p.Update != nil} {
		if does {
			n++
		}
	}
	return n == 1 && (p.From > 0) == (p.Update == nil)
}

func (p pushed) person() telegram.Person {
	who := telegram.Person{ID: p.From, FirstName: p.Name, Username: p.Username, Lang: p.Lang}
	if who.FirstName == "" {
		who.FirstName = "Dev"
	}
	return who
}

func (c control) push(p pushed) (any, error) {
	if !p.valid() {
		return nil, errPush
	}
	var sent telegram.Sent
	var charge string
	var err error
	switch {
	case p.Update != nil:
		sent, err = c.fake.Push(p.Update)
	case p.Press != "":
		sent, err = c.fake.Press(p.person(), p.Message, p.Press)
	case p.Pay != "":
		sent, charge, err = c.fake.Pay(p.person(), p.Pay)
	default:
		sent = c.fake.Say(p.person(), p.Text)
	}
	if err != nil {
		return nil, err
	}
	return struct {
		Update  int64  `json:"update"`
		Message int64  `json:"message,omitempty"`
		Charge  string `json:"charge,omitempty"`
	}{sent.Update, sent.Message, charge}, nil
}

type failure struct {
	Method      string `json:"method"`
	Code        int    `json:"code"`
	Description string `json:"description"`
	RetryAfter  int    `json:"retry_after"`
	Times       int    `json:"times"`
}

var errFail = errors.New("a failure has a method, a code from 400 to 599, and times and retry_after of 0 or more")

func (c control) fail(f failure) (any, error) {
	if f.Method != "" && f == (failure{Method: f.Method}) {
		c.fake.Allow(f.Method)
		return struct{}{}, nil
	}
	if f.Method == "" || f.Code < 400 || f.Code > 599 || f.Times < 0 || f.RetryAfter < 0 {
		return nil, errFail
	}
	refusal := telegram.Refusal{Code: f.Code, Description: f.Description, RetryAfter: f.RetryAfter}
	if f.Description == "" {
		refusal.Description = http.StatusText(f.Code)
	}
	c.fake.Refuse(f.Method, refusal, f.Times)
	return struct{}{}, nil
}

type group struct {
	ID       int64                    `json:"id"`
	Kind     string                   `json:"kind"`
	Title    string                   `json:"title"`
	Username string                   `json:"username"`
	Forum    bool                     `json:"forum"`
	Muted    bool                     `json:"muted"`
	Bot      string                   `json:"bot"`
	Members  map[int64]map[string]any `json:"members"`
}

var (
	kinds = map[string]bool{"group": true, "supergroup": true, "channel": true}
	roles = map[string]bool{"": true, "administrator": true, "member": true, "left": true, "kicked": true}

	errChat = errors.New("a chat has an id below 0, a kind of group, supergroup or channel, and a bot that is administrator, member, left or kicked")
)

func (c control) chat(g group) (any, error) {
	if g.ID >= 0 || !kinds[g.Kind] || !roles[g.Bot] {
		return nil, errChat
	}
	if g.Bot != "" {
		if g.Members == nil {
			g.Members = map[int64]map[string]any{}
		}
		// can_post_messages is a right of a channel's administrator alone; the panel asks for it.
		g.Members[telegram.DefaultBot.ID] = map[string]any{"status": g.Bot, "can_post_messages": g.Bot == "administrator"}
	}
	c.fake.AddGroups(telegram.Group{Chat: telegram.Chat{ID: g.ID, Kind: g.Kind, Title: g.Title, Username: g.Username}, Forum: g.Forum, Muted: g.Muted, Members: g.Members})
	return struct{}{}, nil
}

// madeCall is a call of the bot as the control shows it; of its files there are the names.
type madeCall struct {
	Method  string            `json:"method"`
	Body    map[string]any    `json:"body"`
	Files   map[string]string `json:"files,omitempty"`
	Refused *refusal          `json:"refused,omitempty"`
}

type refusal struct {
	Code        int    `json:"code"`
	Description string `json:"description"`
}

var errSent = errors.New("chat is the number of a chat, from is how many calls to leave out")

func (c control) sent(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	ofChat := query.Has("chat")
	asked := query.Get("from")
	if ofChat {
		asked = query.Get("chat")
	}
	n, err := strconv.ParseInt(cmp.Or(asked, "0"), 10, 64)
	switch {
	case err != nil, ofChat && n == 0, !ofChat && n < 0:
		http.Error(w, errSent.Error(), http.StatusBadRequest)
	case ofChat:
		writeJSON(w, map[string]any{"messages": append([]map[string]any{}, c.fake.Messages(n)...)})
	default:
		calls := []madeCall{}
		for _, call := range c.fake.Calls(int(n)) {
			calls = append(calls, shown(call))
		}
		writeJSON(w, map[string]any{"calls": calls, "unknown": append([]string{}, c.fake.Unknown()...)})
	}
}

func shown(call telegram.Call) madeCall {
	made := madeCall{Method: call.Method, Body: call.Body}
	for param, up := range call.Files {
		if made.Files == nil {
			made.Files = map[string]string{}
		}
		made.Files[param] = up.Name
	}
	if call.Refused != nil {
		made.Refused = &refusal{call.Refused.Code, call.Refused.Description}
	}
	return made
}
