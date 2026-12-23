package billing

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/model"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/server"
)

// Webhook serves the providers' notifications at <sub path>/pay/addon/<id>/<token>. The
// token keeps strangers from even reaching the checks; the adapter then checks what its
// provider offers (a signature, the source address) and the panel asks it about the
// invoice before it trusts anything. <sub path>/pay/yookassa/<token> and
// /pay/cryptobot/<token>, the URLs of the built-in providers that admins set in those
// dashboards before 0.4.4, lead to the adapters that took over.
func (s *Service) Webhook() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provider, token, ok := strings.Cut(strings.Trim(r.URL.Path, "/"), "/")
		var addon string
		switch provider {
		case "addon":
			addon, token, ok = strings.Cut(token, "/")
		case legacyYooKassa, legacyCryptoBot:
			addon = provider
		}
		if r.Method != http.MethodPost || !ok || model.AddonID(AddonPrefix+addon) == "" {
			http.NotFound(w, r)
			return
		}
		want, err := s.WebhookToken(r.Context())
		if err != nil {
			s.d.Log.Warn("billing: the token of the webhooks could not be read", "err", err)
			sendAgain(w)
			return
		}
		if !secure.Equal(token, want) {
			http.NotFound(w, r)
			return
		}
		// One byte over the bound tells a body that is too large: cut to it, a notification
		// would fail its signature.
		body, err := io.ReadAll(io.LimitReader(r.Body, v3pay.WebhookBodyMax+1))
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if len(body) > v3pay.WebhookBodyMax {
			tooLarge(w)
			return
		}
		// The provider's call is answered now; asking the adapter may take a while and the
		// provider retries on a slow answer.
		s.addonWebhook(context.WithoutCancel(r.Context()), w, r, addon, body)
	})
}

// sendAgain tells the provider to send its notification again: nobody could take it now.
func sendAgain(w http.ResponseWriter) {
	w.Header().Set("Retry-After", strconv.Itoa(int(v3pay.WebhookRetryAfter/time.Second)))
	http.Error(w, "retry", http.StatusServiceUnavailable)
}

func tooLarge(w http.ResponseWriter) {
	http.Error(w, "too large", http.StatusRequestEntityTooLarge)
}

func (s *Service) clientIP(r *http.Request) string {
	return server.ClientIP(r.Header, r.RemoteAddr, s.d.TrustProxy)
}
