package filters

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"syscall"

	"mikan/internal/panel/safefetch"
)

// maxListBody bounds a list's download (safefetch: https from public addresses alone, every
// address checked as it is dialled).
const maxListBody = 2 << 20

// What is wrong with an address the admin gives for a list. The API words each of them.
var (
	ErrListURL       = safefetch.ErrURL
	ErrListURLScheme = safefetch.ErrURLScheme
	ErrListURLLocal  = safefetch.ErrURLLocal
)

// getList downloads a list: its body, the status of the answer (0 when there was none) and,
// when the download is not taken, a *listError that says why.
func getList(ctx context.Context, f *safefetch.Client, rawURL string) ([]byte, int, error) {
	var body bytes.Buffer
	status, err := f.Fetch(ctx, rawURL, "text/plain, */*;q=0.5", maxListBody, &body)
	if err != nil {
		return nil, status, &listError{code: netFailure(err), err: err}
	}
	return body.Bytes(), status, nil
}

// netFailure is the code for a download that was not taken.
func netFailure(err error) string {
	var status *safefetch.StatusError
	var dns *net.DNSError
	var verify *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	switch {
	case errors.As(err, &status):
		return FailStatus
	case errors.Is(err, safefetch.ErrTooBig):
		return FailTooBig
	case errors.Is(err, safefetch.ErrBlocked):
		return FailBlocked
	case errors.Is(err, safefetch.ErrRedirect):
		return FailRedirect
	case errors.As(err, &dns):
		return FailDNS
	case errors.As(err, &verify), errors.As(err, &record), errors.As(err, &alert):
		return FailTLS
	case safefetch.Timeout(err):
		return FailTimeout
	case errors.Is(err, syscall.ECONNREFUSED):
		return FailRefused
	}
	return FailNetwork
}
