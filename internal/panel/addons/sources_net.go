package addons

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"mikan/internal/netaddr"
	"mikan/internal/panel/safefetch"
)

// How a source is fetched: https to public addresses only (safefetch), a short body, the
// redirects GitHub makes, and a GitHub repository's latest release.

// sourceNet is the panel's way out to sources. dev lets plain http reach 127.0.0.1 (the
// panel running for development); the github fields are where the shorthand looks, so tests
// can point them at a server of their own.
type sourceNet struct {
	dev        bool
	ghAPI      string          // https://api.github.com
	ghWeb      string          // https://github.com
	ghHosts    map[string]bool // origins that may hand over to the asset hosts
	assetHosts map[string]bool // where a release asset is served from
	client     *http.Client
}

func newSourceNet(dev bool) *sourceNet {
	n := &sourceNet{dev: dev, ghAPI: "https://api.github.com", ghWeb: "https://github.com",
		ghHosts: map[string]bool{"github.com": true, "api.github.com": true},
		assetHosts: map[string]bool{"github.com": true, "objects.githubusercontent.com": true, "release-assets.githubusercontent.com": true,
			"github-releases.githubusercontent.com": true}}
	n.client = &http.Client{Timeout: SourceTimeout, CheckRedirect: n.checkRedirect, Transport: safefetch.Transport(n.policy, SourceTimeout)}
	return n
}

// allowed says whether the panel may connect to a: public addresses only (safefetch.PublicAddr),
// and in development 127.0.0.1 too.
func (n *sourceNet) allowed(a netip.Addr) bool {
	if n.dev && netaddr.Unwrap(a) == netip.MustParseAddr("127.0.0.1") {
		return true
	}
	return safefetch.PublicAddr(a)
}

// policy is allowed on the address actually dialled, after the name was looked up, so a name
// cannot be turned into a private address between the check and the connection.
func (n *sourceNet) policy(a netip.Addr) error {
	if !n.allowed(a) {
		return ErrSourceAddress
	}
	return nil
}

// checkRedirect follows at most three redirects, never to plain http from https, and only to
// the host asked first; a GitHub address may hand over to GitHub's own asset hosts.
func (n *sourceNet) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 3 {
		return fmt.Errorf("%w: too many", ErrSourceRedirect)
	}
	first, to := via[0].URL, req.URL
	if to.Scheme != "https" && !(n.dev && first.Scheme == "http" && to.Scheme == "http") {
		return fmt.Errorf("%w: to %s", ErrSourceRedirect, to.Scheme)
	}
	if to.Host == first.Host || n.ghHosts[first.Host] && n.assetHosts[to.Host] {
		return nil
	}
	return fmt.Errorf("%w: to %s", ErrSourceRedirect, to.Hostname())
}

// get reads one file, at most limit bytes. A 404 is no error: status says so.
func (n *sourceNet) get(ctx context.Context, rawURL string, limit int64, accept string) (body []byte, status int, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrSourceURL, err)
	}
	req.Header.Set("User-Agent", "mikan-panel")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := n.client.Do(req)
	if err != nil {
		if errors.Is(err, ErrSourceAddress) || errors.Is(err, ErrSourceRedirect) {
			return nil, 0, err
		}
		return nil, 0, fmt.Errorf("%w: %v", ErrSourceUnreachable, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, resp.StatusCode, nil
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, resp.StatusCode, fmt.Errorf("%w: HTTP %d", ErrSourceRedirect, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, resp.StatusCode, fmt.Errorf("%w: HTTP %d", ErrSourceUnreachable, resp.StatusCode)
	case resp.ContentLength > limit:
		return nil, resp.StatusCode, ErrSourceTooLarge
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("%w: %v", ErrSourceUnreachable, err)
	}
	if int64(len(body)) > limit {
		return nil, resp.StatusCode, ErrSourceTooLarge
	}
	return body, resp.StatusCode, nil
}

// ghRepo is a source written as github.com/<owner>/<repo>.
type ghRepo struct{ owner, repo string }

func (r ghRepo) title() string { return r.owner + "/" + r.repo }

var (
	ghOwner = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	ghName  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
)

// parseURL gives a source's address as it is kept: github.com/<owner>/<repo>, or a full https
// URL (http://127.0.0.1:<port>/… in development). Anything with credentials, a query or a
// fragment is refused, and so is a host that is no public name or address.
func (n *sourceNet) parseURL(s string) (canonical string, gh *ghRepo, err error) {
	u, err := n.allowedURL(s)
	if err != nil {
		return "", nil, err
	}
	if u.Scheme == "https" && u.Host == "github.com" {
		// A repository, or a file of one of its releases; nothing else on github.com is a file.
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		switch {
		case len(parts) == 2:
			owner, repo := parts[0], strings.TrimSuffix(parts[1], ".git")
			if !ghOwner.MatchString(owner) || !ghName.MatchString(repo) || repo == "." || repo == ".." {
				return "", nil, ErrSourceURL
			}
			return "github.com/" + owner + "/" + repo, &ghRepo{owner, repo}, nil
		case len(parts) < 5 || parts[2] != "releases":
			return "", nil, ErrSourceURL
		}
	}
	// A file: its signature is the same address plus .sig, so it has a name.
	if u.Path == "" || strings.HasSuffix(u.Path, "/") {
		return "", nil, ErrSourceURL
	}
	return u.String(), nil, nil
}

// allowedURL is s as a URL the panel may fetch from, its host written one way (canonicalHost):
// https to a public name or address (plain http to 127.0.0.1 in development) with no
// credentials, query or fragment; github.com/… with no scheme is read as https. Anything else
// is ErrSourceURL.
func (n *sourceNet) allowedURL(s string) (*url.URL, error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 512 || strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return nil, ErrSourceURL
	}
	if !strings.Contains(s, "://") {
		if !strings.HasPrefix(strings.ToLower(s), "github.com/") {
			return nil, ErrSourceURL
		}
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.Hostname() == "" {
		return nil, ErrSourceURL
	}
	host := u.Hostname()
	switch {
	case u.Scheme == "https" && netaddr.PublicHost(host):
	case n.dev && u.Scheme == "http" && host == "127.0.0.1":
	default:
		return nil, ErrSourceURL
	}
	u.Host = canonicalHost(u)
	return u, nil
}

// defaultPort is the port a URL of the scheme connects to when it names none.
var defaultPort = map[string]string{"https": "443", "http": "80"}

// canonicalHost is u's host written one way: in lower case, without the dot that closes a full
// name and without the port its scheme connects to anyway. github.com:443 and GitHub.com. are
// github.com to DNS and to the connection, so they are to the rules that compare hosts too (a
// GitHub repository, GitHub's hand-over to its asset hosts), and a source is kept under one
// address however it was typed.
func canonicalHost(u *url.URL) string {
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	// A port is a number, which leading zeros do not change: :0443 connects to 443 too.
	if p, err := strconv.ParseUint(port, 10, 16); err == nil {
		port = strconv.FormatUint(p, 10)
	}
	if port != "" && port != defaultPort[u.Scheme] {
		host += ":" + port
	}
	return host
}

// ghAsset is a file of a GitHub release.
type ghAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// githubFiles finds the latest release's file (mikan-addon.json, else index.json) and its
// signature. Only downloads from the repository's own release page are followed.
func (n *sourceNet) githubFiles(ctx context.Context, r ghRepo) (file, sig string, err error) {
	api := fmt.Sprintf("%s/repos/%s/%s/releases/latest", n.ghAPI, r.owner, r.repo)
	body, status, err := n.get(ctx, api, SourceLimit, "application/vnd.github+json")
	if err != nil {
		return "", "", err
	}
	if status == http.StatusNotFound {
		return "", "", ErrSourceNotFound
	}
	var rel struct {
		Assets []ghAsset `json:"assets"`
	}
	if err := json.Unmarshal(body, &rel); err != nil {
		return "", "", fmt.Errorf("%w: release: %v", ErrSourceBadAnswer, err)
	}
	prefix := fmt.Sprintf("%s/%s/%s/releases/download/", n.ghWeb, r.owner, r.repo)
	find := func(name string) string {
		for _, a := range rel.Assets {
			// GitHub spells the owner and the repository as they were created, whatever the admin typed.
			if a.Name == name && len(a.URL) > len(prefix) && strings.EqualFold(a.URL[:len(prefix)], prefix) && !strings.ContainsAny(a.URL, "?#") {
				return a.URL
			}
		}
		return ""
	}
	for _, name := range []string{"mikan-addon.json", "index.json"} {
		if file = find(name); file != "" {
			return file, find(name + ".sig"), nil
		}
	}
	return "", "", ErrSourceNotFound
}

// SourceGet reads a file of a source, or of the catalog and the registry of protocol 3 (v3index),
// by the panel's way out to servers it does not trust: from a public address alone, at most
// limit bytes and SourceTimeout long. A 404 is no error: the status says so.
func (m *Manager) SourceGet(ctx context.Context, rawURL string, limit int64) (body []byte, status int, err error) {
	return m.srcNet().get(ctx, rawURL, limit, "")
}

// SourceFile is the address of a file of a source by the address the source is kept under: next
// to the file that names, or among the assets of the latest release of its repository.
func (m *Manager) SourceFile(address, file string) (string, error) {
	n := m.srcNet()
	canonical, gh, err := n.parseURL(address)
	if err != nil {
		return "", err
	}
	if gh != nil {
		return fmt.Sprintf("%s/%s/%s/releases/latest/download/%s", n.ghWeb, gh.owner, gh.repo, file), nil
	}
	return canonical[:strings.LastIndexByte(canonical, '/')+1] + file, nil
}

// repositoryPrefix begins the address of a source that is a repository: any other is kept with
// its scheme.
const repositoryPrefix = "github.com/"

// IsRepository says whether the address a source is kept under is a repository on GitHub.
func IsRepository(address string) bool { return strings.HasPrefix(address, repositoryPrefix) }

// SourceTitle is the name of a source whose documents give none: its repository or its host.
func (m *Manager) SourceTitle(address string) string {
	canonical, gh, err := m.srcNet().parseURL(address)
	switch {
	case err != nil:
		return address
	case gh != nil:
		return gh.title()
	}
	return hostTitle(canonical)
}

// CanonicalSourceURL is the address a source is kept under, or ErrSourceURL.
func (m *Manager) CanonicalSourceURL(raw string) (string, error) {
	c, _, err := m.srcNet().parseURL(raw)
	return c, err
}

func (m *Manager) srcNet() *sourceNet {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.src
}

// SetDev lets sources be fetched over plain http from 127.0.0.1: the panel running for
// development, where an addon author tries a source on their own machine.
func (m *Manager) SetDev(dev bool) {
	m.mu.Lock()
	m.src = newSourceNet(dev)
	m.mu.Unlock()
}
