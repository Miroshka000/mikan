package main

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
)

// One request draws the whole screen (the addons-v3/bot docs): before v3 the bot made 8–12 RPC
// calls for it. Only the parts the menu shows are expanded.
const accountExpand = "subscriptions,offers,balance"

// Response shapes below are a draft: the API reference generated from OpenAPI
// (the addons-v3/reference/scopes docs) fixes the field names. The example reads only what it shows.

type money struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
	Exp      int    `json:"exp"`
}

func (m money) String() string {
	if m.Exp <= 0 {
		return fmt.Sprintf("%d %s", m.Minor, m.Currency)
	}
	value := float64(m.Minor) / math.Pow10(m.Exp)
	return strconv.FormatFloat(value, 'f', m.Exp, 64) + " " + m.Currency
}

type subscriptionView struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Tariff string `json:"tariff"`
	Until  string `json:"until"`
	State  string `json:"state"`
}

type offerView struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"` // new, renew, package, device
	Title   string   `json:"title"`
	User    int64    `json:"user"` // subscription the offer applies to; 0 for a new one
	Price   money    `json:"price"`
	Methods []string `json:"methods"`
}

type accountView struct {
	Account       string             `json:"account"`
	Current       int64              `json:"current"`
	Subscriptions []subscriptionView `json:"subscriptions"`
	Offers        []offerView        `json:"offers"`
	Balance       *money             `json:"balance"`
}

func (v accountView) offer(id string) (offerView, bool) {
	for _, o := range v.Offers {
		if o.ID == id {
			return o, true
		}
	}
	return offerView{}, false
}

// fetchAccount reads the interlocutor's account. Every /api/v1/accounts/**
// call needs Mikan-Interaction of that very account (the addons-v3/runtime docs): a handle seen in an
// event alone gives 404.
func (b *bot) fetchAccount(ctx context.Context, mk *mikanField) (accountView, error) {
	var view accountView
	err := b.panel.do(ctx, panelRequest{
		method:      "GET",
		path:        "/api/v1/accounts/" + url.PathEscape(mk.Account) + "?expand=" + accountExpand,
		interaction: mk.Interaction,
	}, &view)
	return view, err
}

type invoiceRequest struct {
	Kind   string `json:"kind"`
	Offer  string `json:"offer"`
	User   int64  `json:"user,omitempty"`
	Method string `json:"method,omitempty"`
}

type invoiceReply struct {
	ID     string `json:"id"`
	PayURL string `json:"pay_url"`
}

// createInvoice asks the panel checkout for an invoice (billing:invoice). The
// pay_url of the reply is the only payment link the proxy lets through (the addons-v3/bot docs).
func (b *bot) createInvoice(ctx context.Context, mk *mikanField, keys *idemSeq, req invoiceRequest) (invoiceReply, error) {
	var reply invoiceReply
	err := b.panel.do(ctx, panelRequest{
		method:      "POST",
		path:        "/api/v1/accounts/" + url.PathEscape(mk.Account) + "/invoices",
		body:        req,
		interaction: mk.Interaction,
		idemKey:     keys.next(),
	}, &reply)
	return reply, err
}
