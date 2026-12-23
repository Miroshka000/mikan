package panelapi

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// The admin approves what the window has shown him, in his session, lets go of what an addon of that
// name has left, and hears why he may not.
func TestInstallLocal(t *testing.T) {
	const manifest = `{"ref": "local/probe"}`
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "s", Path: "/", Secure: true})
		_, _ = io.WriteString(w, `{"csrf_token": "c"}`)
	})
	asked := func(w http.ResponseWriter, r *http.Request) map[string]any {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if cookie, err := r.Cookie("session"); err != nil || cookie.Value != "s" || r.Header.Get("X-CSRF-Token") != "c" {
			t.Errorf("%s comes without the session", r.URL.Path)
		}
		if body["manifest"] != manifest {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"detail": "manifest_invalid"}`)
			return nil
		}
		return body
	}
	mux.HandleFunc("POST /api/v1/addon-installs/consent", func(w http.ResponseWriter, r *http.Request) {
		if asked(w, r) != nil {
			_, _ = io.WriteString(w, `{"consent_sha256": "seen"}`)
		}
	})
	mux.HandleFunc("POST /api/v1/addon-installs", func(w http.ResponseWriter, r *http.Request) {
		if body := asked(w, r); body["consent_sha256"] != "seen" || body["ack"] != true || body["password"] != "secret" {
			t.Errorf("the approval is %v", body)
		} else if body["discard_data"] != true {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"detail": "validation", "errors": [{"message": "addon_not_confirmed", "location": "body.transfer_data", "value": "probe"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"iid": "probe", "state": "installing"}`)
	})
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	dir := t.TempDir()
	site := Site{URL: server.URL, Name: "example.com", Cert: filepath.Join(dir, "cert"), User: "admin", PasswordFile: filepath.Join(dir, "password")}
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	for file, text := range map[string][]byte{site.Cert: cert, site.PasswordFile: []byte("secret\n")} {
		if err := os.WriteFile(file, text, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	client, err := Login(t.Context(), site)
	if err != nil {
		t.Fatal(err)
	}
	if card, err := client.InstallLocal(t.Context(), manifest, ""); err != nil || card.IID != "probe" {
		t.Errorf("the card is %+v, %v", card, err)
	}
	if _, err := client.InstallLocal(t.Context(), "{}", ""); !IsRefusal(err, "manifest_invalid") {
		t.Errorf("a refused manifest gives %v", err)
	}
}
