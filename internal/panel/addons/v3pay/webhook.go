package v3pay

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/secure"
)

// The bounds of a notification on its way to the adapter (points.yaml, payment.provider: webhook).
const (
	// WebhookBodyMax is the largest body, in bytes.
	WebhookBodyMax = 64 << 10
	// WebhookRetryAfter is when a provider is told to send again what no adapter could take.
	WebhookRetryAfter = 30 * time.Second
	// WebhooksMax is how many notifications of one method are in hand at once, each until billing has
	// asked for the status of its invoice. Whoever knows the address sends as many as they like, and the
	// lane they share with the invoices, refunds and checks of the method takes 16 and as many in its queue.
	WebhooksMax = 8
	// WebhooksPerSecond is how many of them an installation is given within a second. A forged one is out
	// of hand at once, yet its poll and its answer, and a check of its signature, are requests of the 20 a
	// second the adapter has for everything: more would leave it none to open an invoice with.
	WebhooksPerSecond = 5
	// WebhooksMaxOfAddress and WebhooksPerSecondOfAddress are the part of those one address takes, an IPv6
	// one with its /64: a stranger's flood from one leaves the rest to the provider.
	WebhooksMaxOfAddress       = 4
	WebhooksPerSecondOfAddress = 2
	// WebhooksPerSecondOfRefused is that part for WebhookRefusedFor after the adapter refused a notification
	// from the address. It is not none: a buyer may pay in the minute after the admin has put a wrong key right.
	WebhooksPerSecondOfRefused = 1
	WebhookRefusedFor          = time.Minute

	webhookNamesMax  = 64
	webhookHeaderMax = 16 << 10
)

// Headers a notification comes without, in small letters: they are of the connection, or of a proxy
// on the way that the sender may have forged. Where it came from is Notification.RemoteIP.
var (
	droppedHeaders = []string{"cookie", "authorization", "connection", "keep-alive", "te", "trailer", "transfer-encoding", "upgrade",
		"forwarded", "x-real-ip"}
	droppedPrefixes = []string{"proxy-", "x-forwarded-"}
)

// Notification is a provider's notification as it came to the panel.
type Notification struct {
	RemoteIP string // by the panel's own reading of the connection and of its trusted proxies
	Header   http.Header
	Body     []byte
}

type webhookBody struct {
	itemBody
	RemoteIP string              `json:"remote_ip"`
	Headers  map[string][]string `json:"headers"`
	// SecretHeaders has the name of the secret whose value a header came with.
	SecretHeaders map[string]string `json:"secret_headers"`
	Body          string            `json:"body_base64"`
}

// Webhook hands a provider's notification to its adapter and gives the invoice it is about, "" for one
// about none. It proves no payment: Status does. ErrBodyTooLarge and ErrTooManyHeaders refuse the
// notification itself; ErrNoMethod is an iid that takes none now, of which Known tells whether it is to
// come again. A method with a secret the panel cannot read takes none until the admin enters it: the
// panel could not tell the secret in a header from any other text.
func (s *Service) Webhook(ctx context.Context, iid string, n Notification) (string, error) {
	if len(n.Body) > WebhookBodyMax {
		return "", ErrBodyTooLarge
	}
	headers, err := passedHeaders(n.Header)
	if err != nil {
		return "", err
	}
	a, err := s.adapter(ctx, iid)
	if err != nil {
		return "", err
	}
	values, err := s.d.Secrets.Values(ctx, iid, a.build.secrets, a.build.declared)
	var unset *v3secrets.UnsetError
	if errors.As(err, &unset) {
		failed := &Error{Code: CodeUnavailable, Retry: true, cause: err}
		s.note(iid, failed)
		return "", failed
	}
	if err != nil {
		return "", err
	}
	held := takeSecrets(headers, a.build.secrets, values)
	dropSecretHeaders(headers, a.build.declared)
	body := webhookBody{itemBody: a.item(), RemoteIP: n.RemoteIP, SecretHeaders: held,
		Headers: headers, Body: base64.StdEncoding.EncodeToString(n.Body)}
	return ask(ctx, s, iid, item{id: itemID(kindWebhook, 0), kind: kindWebhook, body: body, personal: len(headers) > 0 || len(n.Body) > 0}, noticeOf)
}

// passedHeaders are the headers of a notification that go to its adapter, within the bounds of the
// contract.
func passedHeaders(header http.Header) (map[string][]string, error) {
	passed, size := map[string][]string{}, 0
	for name, values := range header {
		if dropped(name) {
			continue
		}
		size += len(name)
		for _, value := range values {
			size += len(value)
		}
		passed[name] = values
	}
	if len(passed) > webhookNamesMax || size > webhookHeaderMax {
		return nil, ErrTooManyHeaders
	}
	return passed, nil
}

func dropped(name string) bool {
	name = strings.ToLower(name)
	return slices.Contains(droppedHeaders, name) ||
		slices.ContainsFunc(droppedPrefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) })
}

// takeSecrets takes out of headers those that came with the very value of a secret, and gives which
// secret each had: the adapter learns that the sender knows the secret, and never the value (§8.14).
// values are of the secrets names, in their order.
func takeSecrets(headers map[string][]string, names, values []string) map[string]string {
	held := map[string]string{}
	for header, sent := range headers {
		for i, secret := range values {
			// Every pair is compared, so the time tells nothing of which matched.
			for _, value := range sent {
				if secure.Equal(value, secret) {
					held[header] = names[i]
				}
			}
		}
	}
	for header := range held {
		delete(headers, header)
	}
	return held
}

// dropSecretHeaders takes out of headers those the provider has its secrets in, whatever came there: it
// may be the key the admin has yet to enter.
func dropSecretHeaders(headers map[string][]string, declared map[string]manifest.Secret) {
	for _, secret := range declared {
		if secret.Inject != nil && secret.Inject.Header != "" {
			delete(headers, http.CanonicalHeaderKey(secret.Inject.Header))
		}
	}
}
