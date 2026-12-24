// Package panelapi is the panel of the addons network stand as its admin asks it: a session over
// HTTPS, and an addon of his own installed by it.
package panelapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// InstallsPath is where the installations of the panel are, each under its id.
	InstallsPath = "/api/v1/addon-installs"

	// timeout is more than the panel waits for its host, ten seconds for a stop.
	timeout   = 30 * time.Second
	answerMax = 4 << 20
)

// Site says where a panel is and who asks it. stand.sh gives it in the environment.
type Site struct {
	// URL is its address with the secret path of its admin.
	URL string
	// Name is what the panel's certificate is for, and Cert the file it is in.
	Name, Cert string
	// User is the admin, and PasswordFile has his password.
	User, PasswordFile string
}

// FromEnv is the panel of the stand; false: none runs there.
func FromEnv() (Site, bool) {
	s := Site{URL: os.Getenv("NETSTAND_PANEL"), Name: os.Getenv("NETSTAND_PANEL_NAME"), Cert: os.Getenv("NETSTAND_PANEL_CERT"),
		User: os.Getenv("NETSTAND_ADMIN"), PasswordFile: os.Getenv("NETSTAND_ADMIN_PASSWORD_FILE")}
	return s, s.URL != ""
}

// Client is a session of the admin's.
type Client struct {
	// Password is his, which the panel asks for again before what is dangerous.
	Password string

	base   string
	client *http.Client
	csrf   string
}

// Login opens a session.
func Login(ctx context.Context, s Site) (*Client, error) {
	password, err := os.ReadFile(s.PasswordFile)
	if err != nil {
		return nil, err
	}
	cert, err := os.ReadFile(s.Cert)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert) {
		return nil, fmt.Errorf("%s holds no certificate", s.Cert)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c := &Client{Password: strings.TrimSpace(string(password)), base: s.URL, client: &http.Client{Jar: jar, Timeout: timeout,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: s.Name, MinVersion: tls.VersionTLS12}}}}
	var me struct {
		CSRF string `json:"csrf_token"`
	}
	if err := c.Call(ctx, http.MethodPost, "/api/v1/auth/login", map[string]string{"username": s.User, "password": c.Password}, &me); err != nil {
		return nil, err
	}
	c.csrf = me.CSRF
	return c, nil
}

// StatusError is an answer of the panel's that is no success.
type StatusError struct {
	Status       int
	Method, Path string
	Body         string
	// Code is why, a word of the panel's.
	Code string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s %s: %d %s", e.Method, e.Path, e.Status, strings.TrimSpace(e.Body))
}

// IsRefusal says whether err is an answer of the panel's with the code.
func IsRefusal(err error, code string) bool {
	answer, ok := errors.AsType[*StatusError](err)
	return ok && answer.Code == code
}

// codeOf reads the code of a refusal: that of its first field, or of the whole.
func codeOf(problem []byte) string {
	var p struct {
		Detail string `json:"detail"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(problem, &p) != nil {
		return "" // no problem of the panel's: the body says what it is
	}
	if p.Detail == "validation" && len(p.Errors) > 0 {
		return p.Errors[0].Message
	}
	return p.Detail
}

// Call makes one request with in as its body, and reads the answer into out; either may be nil.
func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if c.csrf != "" {
		request.Header.Set("X-CSRF-Token", c.csrf)
	}
	response, err := c.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, answerMax))
	if err != nil {
		return err
	}
	if response.StatusCode/100 != 2 {
		return &StatusError{Status: response.StatusCode, Method: method, Path: path, Body: string(raw), Code: codeOf(raw)}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Card is the card of an installation, as much of it as the stand looks at.
type Card struct {
	IID         string `json:"iid"`
	State       string `json:"state"`
	StateReason string `json:"state_reason"`
	Grant       *struct {
		State  string `json:"state"`
		Reason string `json:"reason"`
	} `json:"grant"`
}

// Runs says whether the panel takes the installation for running: degraded is one that does less than
// it should, as the probe, which never asks for its work.
func (c Card) Runs() bool { return c.State == "running" || c.State == "degraded" }

// Cards are the installations of the panel.
func (c *Client) Cards(ctx context.Context) ([]Card, error) {
	var list struct {
		Installs []Card `json:"installs"`
	}
	err := c.Call(ctx, http.MethodGet, InstallsPath, nil, &list)
	return list.Installs, err
}

// Card is the installation iid.
func (c *Client) Card(ctx context.Context, iid string) (Card, error) {
	var card Card
	err := c.Call(ctx, http.MethodGet, InstallsPath+"/"+url.PathEscape(iid), nil, &card)
	return card, err
}

// Act does with the installation what the last word of its address says: suspend, resume, stop,
// start, remove. in is the body, nil for none.
func (c *Client) Act(ctx context.Context, iid, action string, in any) error {
	return c.Call(ctx, http.MethodPost, InstallsPath+"/"+url.PathEscape(iid)+"/"+action, in, nil)
}

// InstallLocal approves an addon of the admin's own by its manifest, with all it asks for: the window
// of consent first, then what it has shown. sig is the manifest's signature, "" for one of local/. What
// an addon of that name has left behind goes: it begins anew. It does not wait for the host to start it.
func (c *Client) InstallLocal(ctx context.Context, manifest, sig string) (Card, error) {
	return c.Approve(ctx, Approval{Manifest: manifest, Sig: sig})
}

// Approval is an addon of the admin's own and what he decides about it.
type Approval struct {
	Manifest, Sig string
	// Denied are the optional permissions he does not give; nil: as the window proposes.
	Denied []string
	// TakeHolder takes the bot from the addon that has it.
	TakeHolder bool
}

// Approve is InstallLocal with the admin's own choices.
func (c *Client) Approve(ctx context.Context, a Approval) (Card, error) {
	body := map[string]any{"manifest": a.Manifest, "sig": a.Sig}
	if a.Denied != nil {
		body["choices"] = map[string]any{"denied": a.Denied}
	}
	var window struct {
		ConsentSHA256 string `json:"consent_sha256"`
	}
	if err := c.Call(ctx, http.MethodPost, InstallsPath+"/consent", body, &window); err != nil {
		return Card{}, err
	}
	body["consent_sha256"], body["ack"], body["password"] = window.ConsentSHA256, true, c.Password
	if a.TakeHolder {
		body["take_holder"] = true
	}
	var card Card
	err := c.Call(ctx, http.MethodPost, InstallsPath, body, &card)
	if IsRefusal(err, "addon_not_confirmed") {
		body["discard_data"] = true
		err = c.Call(ctx, http.MethodPost, InstallsPath, body, &card)
	}
	return card, err
}

// Page opens an address the panel gives to others than its admin, such as that of a subscription, and gives
// its body. The name in it leads to this panel.
func (c *Client) Page(ctx context.Context, address string) ([]byte, error) {
	at, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	panel, err := url.Parse(c.base)
	if err != nil {
		return nil, err
	}
	name := at.Host
	at.Host = panel.Host
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, at.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Host = name
	response, err := (&http.Client{Transport: c.client.Transport, Timeout: timeout}).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, answerMax))
	if err == nil && response.StatusCode != http.StatusOK {
		err = fmt.Errorf("the page answers %d", response.StatusCode)
	}
	return raw, err
}

// WithKey asks the panel by a key of its API and nothing of the session, and gives the status.
func (c *Client) WithKey(ctx context.Context, path, key string) (int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+key)
	response, err := (&http.Client{Transport: c.client.Transport, Timeout: timeout}).Do(request)
	if err != nil {
		return 0, err
	}
	return response.StatusCode, response.Body.Close()
}
