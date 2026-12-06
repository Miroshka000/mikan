package filters

import "errors"

// Why a download of an ingress list was not taken: the codes kept in ingress_lists.last_error,
// which the admin's page words (filters.lists.fail.*). The list keeps its last good download.
const (
	FailBlocked   = "address_blocked" // the address is no public one: this server's, its network's, a carrier's NAT
	FailDNS       = "dns"             // the name did not resolve
	FailRefused   = "refused"         // nothing listens at the address
	FailTimeout   = "timeout"         // no answer in time
	FailTLS       = "tls"             // the certificate or the handshake
	FailRedirect  = "redirect"        // a redirect to anything but https, or too many of them
	FailStatus    = "status"          // the server answered but 200
	FailTooBig    = "too_big"         // the answer is longer than maxListBody
	FailFormat    = "format"          // no network in it: an error page, a login form
	FailTooMany   = "too_many"        // more than MaxListNetworks networks, merged
	FailTooWide   = "too_wide"        // more addresses than maxListSpan4 or maxListSpan6, merged
	FailTotal     = "total"           // with the other enabled lists, more than MaxListsNetworks
	FailTotalWide = "total_wide"      // with the other enabled lists, more addresses than maxTotalSpan4 or maxTotalSpan6
	FailNetwork   = "network"         // the connection broke some other way
)

// listError is a download that was not taken, with the code that says why.
type listError struct {
	code string
	err  error
}

func (e *listError) Error() string {
	if e.err == nil {
		return "ingress list: " + e.code
	}
	return "ingress list: " + e.code + ": " + e.err.Error()
}

func (e *listError) Unwrap() error { return e.err }

// failCode is the code of a download's failure; "" for nil and for an error of anything else.
func failCode(err error) string {
	var le *listError
	if errors.As(err, &le) {
		return le.code
	}
	return ""
}
