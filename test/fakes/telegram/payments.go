package telegram

import (
	"strconv"
)

// invoice is an invoice in Stars the bot made a link to.
type invoice struct {
	payload string
	stars   int64
}

// checkout is a payment Telegram asked the bot about and has no answer to yet.
type checkout struct {
	buyer Person
	inv   invoice
}

// charge ids start with this; the number after it is the payment's.
const chargePrefix = "charge-"

// Pay is a person paying an invoice by its link: Telegram asks the bot (pre_checkout_query),
// and once the bot answers ok, tells it of the payment (successful_payment). The charge names
// the payment to Refund. An invoice may be paid more than once, as at Telegram.
func (s *Server) Pay(buyer Person, link string) (sent Sent, charge string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv := s.invoices[link]
	if inv == nil {
		return Sent{}, "", ErrNoInvoice
	}
	s.lastPay++
	id := strconv.Itoa(s.lastPay)
	s.checkouts[id] = checkout{buyer: buyer, inv: *inv}
	return s.push(map[string]any{"pre_checkout_query": map[string]any{"id": id, "from": buyer.user(), "currency": "XTR", "total_amount": inv.stars,
		"invoice_payload": inv.payload}}), chargePrefix + id, nil
}

// payment is a payment made, by its charge.
type payment struct {
	checkout
	refunded bool
}

// Refund is Telegram giving a payment's Stars back, at the buyer's request: the bot is told
// (refunded_payment).
func (s *Server) Refund(charge string) (Sent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.payments[charge]
	if p == nil || p.refunded {
		return Sent{}, ErrNoCharge
	}
	return s.giveBack(charge, p), nil
}

func (s *Server) giveBack(charge string, p *payment) Sent {
	p.refunded = true
	return s.writeLocked(p.buyer, map[string]any{"refunded_payment": p.receipt(charge)})
}

func (c checkout) receipt(charge string) map[string]any {
	return map[string]any{"currency": "XTR", "total_amount": c.inv.stars, "invoice_payload": c.inv.payload, "telegram_payment_charge_id": charge}
}

func createInvoiceLink(s *Server, call Call) (any, *Refusal) {
	prices, _ := call.Body["prices"].([]any)
	if call.Str("currency") != "XTR" || len(prices) != 1 || call.Str("payload") == "" || call.Str("title") == "" || call.Str("description") == "" {
		return nil, badRequest("an invoice in Stars has a title, a description, a payload and one price in XTR")
	}
	price, _ := prices[0].(map[string]any)
	stars := integer(price["amount"])
	if stars <= 0 {
		return nil, badRequest("CURRENCY_TOTAL_AMOUNT_INVALID")
	}
	link := "https://t.me/$invoice" + strconv.Itoa(len(s.invoices)+1)
	s.invoices[link] = &invoice{payload: call.Str("payload"), stars: stars}
	return link, nil
}

func answerPreCheckoutQuery(s *Server, call Call) (any, *Refusal) {
	id := call.Str("pre_checkout_query_id")
	c, open := s.checkouts[id]
	if !open {
		return nil, badRequest("query is too old and response timeout expired or query ID is invalid")
	}
	ok, _ := call.Body["ok"].(bool)
	if !ok && call.Str("error_message") == "" {
		return nil, badRequest("there is no error_message in the request")
	}
	delete(s.checkouts, id)
	if ok {
		charge := chargePrefix + id
		s.payments[charge] = &payment{checkout: c}
		s.writeLocked(c.buyer, map[string]any{"successful_payment": c.receipt(charge)})
	}
	return true, nil
}

func refundStarPayment(s *Server, call Call) (any, *Refusal) {
	charge := call.Str("telegram_payment_charge_id")
	p := s.payments[charge]
	switch {
	case p == nil || p.buyer.ID != call.Int("user_id"):
		return nil, badRequest("CHARGE_NOT_FOUND")
	case p.refunded:
		return nil, badRequest("CHARGE_ALREADY_REFUNDED")
	}
	s.giveBack(charge, p)
	return true, nil
}
