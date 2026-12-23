package account

import (
	"mikan/internal/panel/billing"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// Text is what the shop says of one thing it sells, in the bot and in the Mini App alike.
type Text struct {
	Title string
	// Summary is its limits in a line, built by the panel.
	Summary string
	// Description is the admin's own text about it: plain text with line breaks, "" without one.
	Description string
}

// TariffText is tariff t for a term of days: on sale, as the trial or as the free plan.
func TariffText(t db.Tariff, days int64, lang string) Text {
	return Text{Title: t.Name, Summary: model.Describe(model.Tariff(t), days, lang), Description: t.Description}
}

// PackageText is a traffic package.
func PackageText(o billing.PackageOffer, lang string) Text {
	return Text{Title: o.Package.Name, Summary: model.DescribePackage(model.TrafficPackage(o.Package), o.Pool, lang)}
}

// DeviceText is one more device.
func DeviceText(o billing.DeviceOffer, lang string) Text {
	return Text{Title: model.DescribeDevice(lang), Summary: model.DescribeDeviceOffer(o.Model(), lang)}
}
