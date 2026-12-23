package api

import (
	"context"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
	"mikan/internal/tgtext"
)

// The bot's holder may send subscribers the addresses of the catalog's texts, as the admin wrote
// them (package links). An addon with catalog:write writes those texts too, so it puts no link in
// them: a tariff of its own with a stranger's address would open that address to it past
// bot.links and the consent (К4).

// addonCatalogText refuses a text of the catalog with a link of any kind in it, unless it is the
// one that stands there already: the admin's own text an addon gives back.
func addonCatalogText(field, text, was string) error {
	if text == was {
		return nil
	}
	parsed, err := tgtext.Parse(tgtext.Plain, text)
	if err != nil {
		return err
	}
	found := tgtext.Links(parsed)
	if len(found) == 0 {
		return nil
	}
	return addonProblem(addonauth.CodeLinkHostDenied, &huma.ErrorDetail{Location: "body." + field,
		Message: string(addonauth.CodeLinkHostDenied), Value: links.HostOf(found[0].URL)})
}

// addonShownName refuses an addon the name of a subscription or a device with a link in it: the
// panel and the bot show it to the subscriber as they show the catalog's texts, and Telegram makes
// links of the addresses. was is the name before, "" for a new one; anyone else passes.
func addonShownName(ctx context.Context, field, name, was string) error {
	if _, ok := v3auth.PrincipalOf(ctx); !ok {
		return nil
	}
	return addonCatalogText(field, strings.TrimSpace(name), was)
}

// addonTariffTexts are the texts buyers see of a tariff, each as it is stored; was is the tariff
// before.
func addonTariffTexts(b tariffBody, was db.Tariff) error {
	description, err := cleanDescription(b.Description)
	if err != nil {
		return err
	}
	for _, t := range []struct{ field, text, was string }{
		{"name", strings.TrimSpace(b.Name), was.Name},
		{"description", description, was.Description},
		{"price_label", b.PriceLabel, was.PriceLabel},
	} {
		if err := addonCatalogText(t.field, t.text, t.was); err != nil {
			return err
		}
	}
	return nil
}
