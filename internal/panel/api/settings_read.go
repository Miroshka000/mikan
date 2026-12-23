package api

import (
	"cmp"
	"context"
	"path/filepath"
	"time"

	"mikan/internal/frontpage"
	"mikan/internal/panel/acme"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/server"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/subsrc"
	"mikan/internal/proto"
	"mikan/internal/release"
	submodel "mikan/internal/sub/model"
	"mikan/internal/sub/routing"
)

// GET /settings: the settings as the admin's page shows them, section by section, each with
// the value it shows when nothing is saved.

func (h *handlers) readSettings(ctx context.Context) (SettingsView, error) {
	var v SettingsView
	for _, read := range []func(context.Context, *SettingsView) error{
		h.readTexts, h.readLangAndPorts, h.readSwitches, h.readSubPages, h.readAddresses, h.readCertificates,
	} {
		if err := read(ctx, &v); err != nil {
			return v, err
		}
	}
	return v, nil
}

// readTexts reads the settings kept as text, the subscriptions' routing among them, each
// with the value the page shows when it is not set.
func (h *handlers) readTexts(ctx context.Context, v *SettingsView) error {
	var err error
	get := func(key string, dst *string) {
		if err == nil {
			*dst, _, err = settings.Get[string](ctx, h.d.Settings, key)
		}
	}
	get(settings.KeyBrand, &v.Brand)
	get(settings.KeyPanelAppName, &v.PanelAppName)
	get(settings.KeySupportURL, &v.SupportURL)
	get(settings.KeySubTitle, &v.SubTitle)
	get(settings.KeyAnnounce, &v.Announce)
	get(settings.KeyAnnounceURL, &v.AnnounceURL)
	get(settings.KeySubMoveHost, &v.SubMoveHost)
	get(settings.KeySubFallbackHost, &v.SubFallbackHost)
	get(settings.KeyBrandAccent, &v.BrandAccent)
	get(settings.KeyBrandLogo, &v.BrandLogoURL)
	get(settings.KeyHappRouting, &v.HappRouting)
	get(settings.KeyHappProvider, &v.HappProviderID)
	get(settings.KeyHappCrypt, &v.HappCrypt)
	get(settings.KeyPublicHost, &v.PublicHost)
	get(settings.KeyDomain, &v.Domain)
	get(settings.KeySubDomain, &v.SubDomain)
	get(settings.KeyAddonsDomain, &v.AddonsDomain)
	if err == nil {
		v.SubExternal, _, err = settings.Get[bool](ctx, h.d.Settings, settings.KeySubExternal)
	}
	get(settings.KeyGroupMain, &v.SubGroupMain)
	get(settings.KeyGroupAuto, &v.SubGroupAuto)
	get(settings.KeyRouting, &v.SubRouting)
	get(settings.KeyRules, &v.SubRules)
	v.SubRouting = string(routing.ParseMode(v.SubRouting))
	if err == nil {
		v.SubRoutes, _, err = settings.Get[routing.Routes](ctx, h.d.Settings, settings.KeyRoutes)
	}
	get(settings.KeyFingerprint, &v.Fingerprint)
	if !proto.ValidFingerprint(v.Fingerprint) {
		v.Fingerprint = proto.DefaultFingerprint
	}
	get(settings.KeyTLSFragment, &v.TLSFragment)
	v.TLSFragment = cmp.Or(domain.TLSFragment(v.TLSFragment), "off")
	return err
}

// readLangAndPorts reads the panel's language with the names of the groups it gives, the
// nodes' default mode, and the ports.
func (h *handlers) readLangAndPorts(ctx context.Context, v *SettingsView) error {
	var err error
	if v.DefaultLang, err = h.d.Settings.Lang(ctx); err != nil {
		return err
	}
	g := submodel.GroupNames{Main: v.SubGroupMain, Auto: v.SubGroupAuto}.WithDefaults(v.DefaultLang)
	v.SubGroupMain, v.SubGroupAuto = g.Main, g.Auto
	v.RuleTargets = routing.RuleTargets(g)
	if v.DefaultLang == "" {
		v.DefaultLang = "auto"
	}
	if v.DefaultNodeMode, err = domain.DefaultNodeMode(ctx, h.d.Store.Q); err != nil {
		return err
	}
	if v.ModeWizardDone, _, err = settings.Get[bool](ctx, h.d.Settings, settings.KeyModeWizardDone); err != nil {
		return err
	}
	if v.PanelPort, _, err = settings.Get[int](ctx, h.d.Settings, settings.KeyPanelPort); err != nil {
		return err
	}
	if v.SubPort, _, err = settings.Get[int](ctx, h.d.Settings, settings.KeySubPort); err != nil {
		return err
	}
	if v.SubPort > 0 && h.d.SubPortError != nil {
		v.SubPortError = h.d.SubPortError()
	}
	v.QuietHourUTC, _, err = settings.Get[int](ctx, h.d.Settings, settings.KeyQuietHour)
	return err
}

// readSwitches reads the automatic fixes and the devices' rules, with the panel's last look
// at its address.
func (h *handlers) readSwitches(ctx context.Context, v *SettingsView) error {
	if h.d.AddressCheck != nil {
		st := h.d.AddressCheck()
		v.AddressCheck = &st
	}
	for _, sw := range []struct {
		dst *bool
		sw  settings.Switch
	}{
		{&v.AutoAddress, settings.AutoAddress}, {&v.AutoNodeAddress, settings.AutoNodeAddress}, {&v.AutoPort, settings.AutoPort},
		{&v.AutoSNI, settings.AutoSNI}, {&v.DeviceReports, settings.DeviceReports}, {&v.AnyPort, settings.AnyPort},
		{&v.SupportAccess, settings.SupportAccess}, {&v.WideScan, settings.WideScan}, {&v.DeviceBinding, settings.DeviceBinding},
		{&v.RequireHWID, settings.RequireHWID},
	} {
		on, err := h.d.Settings.On(ctx, sw.sw)
		if err != nil {
			return err
		}
		*sw.dst = on
	}
	var err error
	if v.DeviceUnbind, err = domain.LoadUnbindRules(ctx, h.d.Settings); err != nil {
		return err
	}
	if v.LinkReissue, err = domain.LoadReissueRules(ctx, h.d.Settings); err != nil {
		return err
	}
	v.PaymentAccess, err = domain.LoadPaymentAccess(ctx, h.d.Settings)
	return err
}

// readSubPages reads what the subscriptions give the apps and the pages show: the entry of an
// inactive subscription, the first page for strangers, the branding.
func (h *handlers) readSubPages(ctx context.Context, v *SettingsView) error {
	var err error
	if v.InactiveServer, err = h.d.Settings.On(ctx, settings.InactiveServer); err != nil {
		return err
	}
	if v.XrayJSON, err = h.d.Settings.On(ctx, settings.XrayJSON); err != nil {
		return err
	}
	if v.InactiveText, _, err = settings.Get[string](ctx, h.d.Settings, settings.KeyInactiveText); err != nil {
		return err
	}
	v.SubLogDays = subsrc.LogDays(ctx, h.d.Settings)
	if v.SiteTemplate, _, err = settings.Get[string](ctx, h.d.Settings, settings.KeySiteTemplate); err != nil {
		return err
	}
	v.SitePage = frontpage.Page(frontpage.Custom) != nil
	if h.d.DataDir != "" {
		v.SiteOwn = server.HasOwnSite(filepath.Join(h.d.DataDir, "www"))
	}
	if v.AppBranding, err = h.d.Settings.On(ctx, settings.AppBranding); err != nil {
		return err
	}
	if v.HappHideSettings, err = h.d.Settings.On(ctx, settings.HappHide); err != nil {
		return err
	}
	v.HappCrypt = cmp.Or(v.HappCrypt, "off")
	if v.Brand == "" {
		v.Brand = "VPN"
	}
	return nil
}

// readAddresses reads the panel's and the subscriptions' addresses. They carry the secret path
// segments: not for a key that may only read.
func (h *handlers) readAddresses(ctx context.Context, v *SettingsView) error {
	paths, err := h.d.Settings.Paths(ctx)
	if err != nil {
		return err
	}
	if hidesSecrets(ctx) {
		return nil
	}
	ep, err := h.d.Settings.Endpoint(ctx)
	if err != nil {
		return err
	}
	sub, err := h.d.Settings.SubEndpoint(ctx)
	if err != nil {
		return err
	}
	if u := ep.URL(); u != "" {
		v.AdminURL = u + "/" + paths.Admin + "/"
		v.SubInstallCommand = release.SubCommand(h.d.Version, u, paths.Sub)
	}
	if u := sub.URL(); u != "" {
		v.SubBaseURL = u + "/" + paths.Sub + "/"
	}
	return nil
}

// readCertificates reads the certificates of the panel, its former names, the subscription
// domain and the addons' domain, and the certificate authority's account.
func (h *handlers) readCertificates(ctx context.Context, v *SettingsView) error {
	v.Certificate = acme.Status{Kind: "self-signed", WantCA: acme.CALetsEncrypt}
	if h.d.Cert != nil {
		v.Certificate = h.d.Cert()
	}
	if err := h.readFormers(ctx, v); err != nil {
		return err
	}
	if h.d.SubCerts != nil && !v.SubExternal {
		st := h.d.SubCerts.Status()
		v.SubCertificate = &st
	}
	if h.d.AddonsCert != nil {
		st := h.d.AddonsCert()
		v.AddonsCertificate = &st
	}
	v.AddonsDomainReady = h.d.AddonsDomainReady != nil && h.d.AddonsDomainReady()
	var err error
	if v.ACMECA, err = acme.ChosenCA(ctx, h.d.Settings); err != nil {
		return err
	}
	if v.ACMEEmail, err = h.d.Settings.String(ctx, settings.KeyACMEEmail); err != nil {
		return err
	}
	if v.ACMEEABKID, err = h.d.Settings.String(ctx, settings.KeyACMEEABKID); err != nil {
		return err
	}
	hmac, err := h.d.Settings.String(ctx, settings.KeyACMEEABHMAC)
	if err != nil {
		return err
	}
	v.ACMEEABHMAC = hmac != ""
	return nil
}

// readFormers reads the panel's former names: with their certificates where the panel keeps
// them, else as saved.
func (h *handlers) readFormers(ctx context.Context, v *SettingsView) error {
	v.FormerDomains = []acme.FormerStatus{}
	if h.d.Formers != nil {
		v.FormerDomains = append(v.FormerDomains, h.d.Formers()...)
		return nil
	}
	list, err := h.d.Settings.Formers(ctx)
	if err != nil {
		return err
	}
	for _, f := range list {
		v.FormerDomains = append(v.FormerDomains, acme.FormerStatus{Name: f.Name, Sub: f.Sub, Since: time.Unix(f.Since, 0), Kind: "none"})
	}
	return nil
}
