package billing

import "testing"

// The address a link to a new subscription is sent to must be one mail reaches: a domain
// without a dot ("name@gmail", a typo) passes net/mail, and the buyer never gets the letter.
func TestBuyerEmail(t *testing.T) {
	for _, s := range []string{"buyer@example.com", "a.b+tag@mail.example.co.uk", "x@почта.рф", "user@xn--80a1acny.xn--p1ai"} {
		if !buyerEmail(s) {
			t.Errorf("%q is refused", s)
		}
	}
	for _, s := range []string{"fdsf@af", "buyer@gmail", "buyer@example.", "buyer@.com", "buyer@example..com", "buyer", "@example.com",
		"Buyer <buyer@example.com>", "buyer@example.com ", "buyer@exam ple.com"} {
		if buyerEmail(s) {
			t.Errorf("%q is taken", s)
		}
	}
}
