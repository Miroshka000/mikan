package subsrc

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// Every kind of secret a report is cleaned of goes, and what is around it stays: the admin reads
// the logs to see what failed.
func TestRedactPatterns(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"uuid", "user 2f1b9f0e-1111-4222-8333-444455556666 joined", "user ••• joined"},
		{"uuid in capitals", "id=2F1B9F0E-1111-4222-8333-444455556666;", "id=•••;"},
		{"bearer header", "Authorization: Bearer abcdefghijkl", "Authorization: •••"},
		{"bearer in a sentence", "sent bearer abcdefghijkl to the panel", "sent bearer ••• to the panel"},
		{"basic header", "authorization: Basic dXNlcjpwYXNzd29yZA== next", "authorization: ••• next"},
		{"private key", "key -----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n-----END PRIVATE KEY----- end", "key ••• end"},
		{"rsa private key", "-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA\n-----END RSA PRIVATE KEY-----\nnext line", "•••\nnext line"},
		{"private key cut short", "ok\n-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIIr\nmore", "ok\n•••"},
		{"yaml", "    password: hunter2hunter2\n    port: 443", "    password: •••\n    port: 443"},
		{"yaml quoted", `    password: "hunter 2"`, `    password: "•••"`},
		{"json", `{"uuid":"s000123-key","name":"DE"}`, `{"uuid":"•••","name":"DE"}`},
		{"json spaced", `{"private_key": "aGVsbG8=", "mtu": 1408}`, `{"private_key": "•••", "mtu": 1408}`},
		{"json with an escaped quote", `{"password":"a\"b","x":1}`, `{"password":"•••","x":1}`},
		{"json inside a log value", `body="{\"token\":\"abcdef\"}" status=200`, `body="{\"token\":\"•••\"}" status=200`},
		{"single quotes", `{'secret': 'abc def'}`, `{'secret': '•••'}`},
		{"query", "GET /api?token=abcdef&page=2 200", "GET /api?token=•••&page=2 200"},
		{"flow mapping", "- {name: DE, type: hysteria2, auth: abcdef, obfs-password: xyz, up: 50}", "- {name: DE, type: hysteria2, auth: •••, obfs-password: •••, up: 50}"},
		{"a name with words before it", "access_token=abcdef X-Hwid: 0123456789ab", "access_token=••• X-Hwid: •••"},
		{"a link's password", "dial https://admin:hunter2@host:8080/x failed", "dial https://•••@host:8080/x failed"},
		{"a share link", "import trojan://hunter2hunter2@203.0.113.5:443?sni=a.example#DE", "import trojan://•••@203.0.113.5:443?sni=a.example#DE"},
		{"a shadowsocks link", "ss://2022-blake3-aes-128-gcm:c2VydmVy:dXNlcg==@203.0.113.5:8388#DE", "ss://•••@203.0.113.5:8388#DE"},
		{"a subscription link", "fetch https://vpn.example.com/s3cr3t/AbCdEfGhIjKlMnOpQrStUvWx failed", "fetch https://vpn.example.com/s3cr3t/••• failed"},
		{"a subscription link with a query", `url="https://vpn.example.com/AbCdEfGhIjKlMnOpQrStUv12?format=clash"`, `url="https://vpn.example.com/•••?format=clash"`},
		{"a subscription link ending a sentence", "see https://h.example/s/AbCdEfGhIjKlMnOpQrStUvWx.", "see https://h.example/s/•••."},
	} {
		if got := redact(c.in, nil); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

// The value of every secret's name goes in each of the three forms, in any case; the name stays.
func TestRedactEveryName(t *testing.T) {
	for _, name := range []string{"password", "passwd", "pass", "uuid", "secret", "token", "psk", "pre-shared-key", "pre_shared_key", "private-key", "private_key",
		"privatekey", "short-id", "short_id", "auth", "authorization", "obfs-password", "hwid"} {
		for _, n := range []string{name, strings.ToUpper(name)} {
			for _, form := range []string{"%s: v4lue1", "%s=v4lue1", `"%s": "v4lue1"`} {
				in := fmt.Sprintf(form, n)
				if got := redact(in, nil); strings.Contains(got, "v4lue1") || !strings.Contains(got, n) || !strings.Contains(got, redactMark) {
					t.Errorf("%q: %q", in, got)
				}
			}
		}
	}
}

// Ordinary lines are not touched: the core's connections, errors, versions, times, a hash, a
// public key, a link whose last segment is no token, names that only start like a secret's.
func TestRedactLeavesOrdinaryLines(t *testing.T) {
	for _, line := range []string{
		`time="2026-12-03T10:00:00.123456789+03:00" level=info msg="[TCP] 192.168.1.5:51234 --> www.google.com:443 match RuleSet(google) using DE-1"`,
		`level=warning msg="[UDP] dial DE-1 (match Match/) 10.0.0.2:5353 --> 8.8.8.8:53 error: context deadline exceeded"`,
		"Mixed(http+socks) proxy listening at: 127.0.0.1:7890",
		"2026-12-03 10:00:01.123 I/MikanApp: subscription updated, 5 servers, core 1.19.32",
		"\tat com.getmikan.app.vpn.CoreService.start(CoreService.kt:120)",
		"dial tcp 203.0.113.5:443: i/o timeout",
		"sha256 0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0 ok",
		"reality public-key: Z84J2IelR9ch3k8VtlVhhs5ycBUlXA7wHBWcBrjqnAw short: 5",
		"bypass: true, passwordless: false, tokens: 5, authority: none, uuid4 ok",
		"GET https://vpn.example.com/s3cr3t/AbCdEfGhIjKlMnOpQrStUvW 404",
		"GET https://vpn.example.com/s3cr3t/AbCdEfGhIjKlMnOpQrStUvWxY 404",
		"open https://example.com/docs/getting-started/abcdefghijklmnopqrstuvwx-y ok",
		"the bearer of bad news",
		"Сервер не отвечает, попробуйте позже: таймаут 10 с",
	} {
		if got := redact(line, nil); got != line {
			t.Errorf("an ordinary line changed:\n%s\n%s", line, got)
		}
	}
}

// The subscription's secrets go as they are, wherever they stand, the longest first: one that
// holds another goes whole. A short one or none at all changes nothing.
func TestRedactSecrets(t *testing.T) {
	secrets := []string{"", "short", "hunter2hunter2", "hunter2hunter2-and-more", "AbCdEfGhIjKlMnOpQrStUvWx", "hunter2hunter2"}
	in := "a hunter2hunter2-and-more b xhunter2hunter2x c AbCdEfGhIjKlMnOpQrStUvWx/info d short e"
	want := "a ••• b x•••x c •••/info d short e"
	if got := redact(in, secrets); got != want {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
	if got := redact("nothing to cut", []string{"", "abc"}); got != "nothing to cut" {
		t.Errorf("no secret: %q", got)
	}
}

// What is not text goes before anything is kept: the control characters but the line breaks
// and tabs (a NUL PostgreSQL would refuse), and bytes that are no UTF-8.
func TestRedactControl(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"a\x00b\x1bc\r\n\td\x7f\u0085e", "abc\n\tde"},
		{"ok \xff\xfe end", "ok \uFFFD end"},
		{"ясно\n", "ясно\n"},
	} {
		got := redact(c.in, nil)
		if got != c.want || !utf8.ValidString(got) {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
}

// The logs past their bound keep their end, from the start of a line; a single line longer than
// the bound is kept from a character's start; what fits is kept whole.
func TestReportTail(t *testing.T) {
	if tail, cut := reportTail("one\ntwo\n"); tail != "one\ntwo\n" || cut {
		t.Errorf("short logs: %q %v", tail, cut)
	}
	exact := strings.Repeat("x", maxReportLogs)
	if tail, cut := reportTail(exact); tail != exact || cut {
		t.Errorf("logs of the bound itself: cut %v", cut)
	}
	var b strings.Builder
	for i := 0; b.Len() <= maxReportLogs+1000; i++ {
		fmt.Fprintf(&b, "line %06d of the core\n", i)
	}
	logs := b.String()
	tail, cut := reportTail(logs)
	if !cut || len(tail) > maxReportLogs || !strings.HasSuffix(logs, tail) || !strings.HasPrefix(tail, "line ") || logs[len(logs)-len(tail)-1] != '\n' {
		t.Errorf("long logs: cut %v, %d bytes, starts %q", cut, len(tail), tail[:min(len(tail), 20)])
	}
	// The cut falls right after a line break: nothing more goes.
	aligned := strings.Repeat("a", 99) + "\n" + strings.Repeat("b\n", maxReportLogs/2)
	if tail, cut := reportTail(aligned); !cut || len(tail) != maxReportLogs || !strings.HasPrefix(tail, "b\n") {
		t.Errorf("a cut at a line's start: %v %d %q", cut, len(tail), tail[:4])
	}
	// Three bytes a letter: the bound falls inside one, which goes.
	giant := "start\n" + strings.Repeat("€", maxReportLogs/3+7)
	tail, cut = reportTail(giant)
	if !cut || len(tail) != maxReportLogs-1 || !utf8.ValidString(tail) || !strings.HasSuffix(giant, tail) {
		t.Errorf("one giant line: cut %v, %d bytes, valid %v", cut, len(tail), utf8.ValidString(tail))
	}
}
