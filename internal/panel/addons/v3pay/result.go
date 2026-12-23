package v3pay

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/textutil"
)

const (
	// moneyExp is how many digits of an amount stand after the point: the panel counts in hundredths,
	// and so do all the currencies the adapters take (RUB, USD, EUR).
	moneyExp = 2
	// payURLMax bounds the address of a page of payment, in bytes.
	payURLMax = 2048
	// hostShown bounds a host as the admin sees it: a DNS name is no longer.
	hostShown = 253
)

// The statuses of an invoice at its provider. Refunded: the money went back, by a chargeback too.
const (
	StatusPending  = "pending"
	StatusPaid     = "paid"
	StatusCanceled = "canceled"
	StatusRefunded = "refunded"
)

var statuses = []string{StatusPending, StatusPaid, StatusCanceled, StatusRefunded}

// externalID is what an invoice is called at its provider.
var externalID = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)

// money is an amount as the items and their answers have it.
type money struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
	Exp      int    `json:"exp"`
}

// Invoice is an invoice opened at the provider: its id there and the page the buyer pays on.
type Invoice struct {
	ExternalID string
	PayURL     string
}

// Status is what the provider says of an invoice: one of the Status constants, with the amount in
// hundredths.
type Status struct {
	Status   string
	Amount   int64
	Currency string
}

// decode reads a result into into. A field the panel does not know is no mistake (§14.2), and none at
// all is an empty result.
func decode(result json.RawMessage, into any) error {
	if len(result) == 0 {
		return nil
	}
	if err := json.Unmarshal(result, into); err != nil {
		// The error of a JSON value names its type and field, and may have the value.
		return badAnswer("the result is not of its types")
	}
	return nil
}

// invoiceOf reads the answer to payment.invoice; hosts are the checkout_hosts of the adapter.
func invoiceOf(result json.RawMessage, hosts []string) (Invoice, error) {
	var in struct {
		ExternalID string `json:"external_id"`
		PayURL     string `json:"pay_url"`
	}
	if err := decode(result, &in); err != nil {
		return Invoice{}, err
	}
	switch {
	case !externalID.MatchString(in.ExternalID):
		return Invoice{}, badAnswer("external_id is none")
	case in.PayURL == "":
		return Invoice{}, badAnswer("there is no pay_url")
	}
	if err := checkPayURL(in.PayURL, hosts); err != nil {
		return Invoice{}, err
	}
	return Invoice{ExternalID: in.ExternalID, PayURL: in.PayURL}, nil
}

// checkPayURL wants address to lead the buyer to one of hosts, by https and no other way in.
func checkPayURL(address string, hosts []string) error {
	var host string
	u, err := url.Parse(address)
	if err == nil {
		host = spec.CleanLine(u.Hostname(), hostShown)
		name, err := manifest.NormalizeHost(u.Hostname())
		if err == nil && slices.Contains(hosts, name) && (u.Port() == "" || u.Port() == "443") &&
			textutil.ValidLink(address, textutil.LinkRules{MaxLen: payURLMax}) {
			return nil
		}
	}
	cause := errors.New("pay_url is no address of a page of payment")
	if host != "" {
		cause = errors.New("pay_url leads to " + host)
	}
	return &Error{Code: CodeCheckoutHost, host: host, cause: cause}
}

// statusOf reads the answer to payment.status.
func statusOf(result json.RawMessage) (Status, error) {
	var in struct {
		Status string `json:"status"`
		Amount *struct {
			Minor    *int64 `json:"minor"`
			Currency string `json:"currency"`
			Exp      *int   `json:"exp"`
		} `json:"amount"`
	}
	if err := decode(result, &in); err != nil {
		return Status{}, err
	}
	switch a := in.Amount; {
	case !slices.Contains(statuses, in.Status):
		return Status{}, badAnswer("status is none of the contract's")
	case a == nil || a.Minor == nil || a.Exp == nil || a.Currency == "":
		return Status{}, badAnswer("the amount is not whole")
	case *a.Minor < 0:
		return Status{}, badAnswer("the amount is below zero")
	case *a.Exp != moneyExp:
		return Status{}, badAnswer("the amount is not in hundredths")
	}
	return Status{Status: in.Status, Amount: *in.Amount.Minor, Currency: in.Amount.Currency}, nil
}

// noticeOf reads the answer to payment.webhook: the invoice the notification is about, "" for one that
// is about none.
func noticeOf(result json.RawMessage) (string, error) {
	var in struct {
		ExternalID *string `json:"external_id"`
	}
	if err := decode(result, &in); err != nil {
		return "", err
	}
	switch {
	case in.ExternalID == nil:
		return "", nil
	case !externalID.MatchString(*in.ExternalID):
		return "", badAnswer("external_id is none")
	}
	return *in.ExternalID, nil
}
