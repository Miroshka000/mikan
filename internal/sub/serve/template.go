package serve

import (
	"errors"
	"strconv"

	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
)

// Template is the own template the profile in format is made of (Config.Templates): the
// one the deciding response rule names (named; 0 for none) when it is written for the
// format's core, else the core's default. sing-box and xray with none of their own are made
// of the Clash template picked the same way, read as they can (mihomo.TemplateParts), as
// they were before they had templates of their own; a simple one is their built-in profile
// of its routing. The zero Template is the built-in profile, and so it is for the formats of
// no core (the links, the page). Happ and INCY read their routing of the Clash one
// (routingHeader) whatever app asks; the profile itself is made of ProfileTemplate.
func Template(ts []model.Template, format string, named int64) model.Template {
	var c model.Core
	switch format {
	case FormatClash:
		c = model.CoreMihomo
	case FormatSingBox:
		c = model.CoreSingBox
	case FormatXray:
		c = model.CoreXray
	default:
		return model.Template{}
	}
	if t, ok := pickTemplate(ts, c, named); ok || c == model.CoreMihomo {
		return t
	}
	t, _ := pickTemplate(ts, model.CoreMihomo, named)
	return t
}

// ProfileTemplate is the own template the profile in format is made of for app: Template,
// but the zero one, the built-in profile, for a Clash app that takes no own profile
// (apps.App.TakesOwnProfile: Stash, an app of another core). A simple template is a built-in
// profile itself, and goes to such an app too. Which template a profile is made of is decided
// here, for Serve and the rule tester alike, and nowhere else.
func ProfileTemplate(ts []model.Template, format string, named int64, app apps.App) model.Template {
	t := Template(ts, format, named)
	if format == FormatClash && !app.TakesOwnProfile() && !t.Simple {
		return model.Template{}
	}
	return t
}

// pickTemplate is the template of core c the rule named, else c's default; false for none.
func pickTemplate(ts []model.Template, c model.Core, named int64) (model.Template, bool) {
	var def model.Template
	found := false
	for _, t := range ts {
		switch {
		case t.Core != c:
		case named != 0 && t.ID == named:
			return t, true
		case t.Default && !found:
			def, found = t, true
		}
	}
	return def, found
}

// render is the profile of renders of the template t, or the built-in one (of the zero
// Template) when t does not render for this user: saved templates are checked, and one that
// went bad for some user must not leave the user's apps without a profile. ex's trace hears
// of the fall back.
func (h *Handler) render(ex *exchange, t model.Template, of func(model.Template) ([]byte, error)) ([]byte, error) {
	if t.Err != nil && t.Body != "" {
		code := "template"
		var te *model.TemplateError
		if errors.As(t.Err, &te) && te.Code != "" {
			code = te.Code
		}
		h.Warn("template/"+strconv.FormatInt(t.ID, 10)+"/"+code, "subscription: an own template does not render, the built-in profile goes out",
			"template", t.ID, "core", t.Core, "err", t.Err)
		ex.trace.fellBack()
		return of(model.Template{})
	}
	body, err := of(t)
	var te *model.TemplateError
	if errors.As(err, &te) && t.Body != "" {
		h.Warn("template/"+strconv.FormatInt(t.ID, 10)+"/"+te.Code, "subscription: an own template does not render, the built-in profile goes out",
			"template", t.ID, "core", t.Core, "err", err)
		ex.trace.fellBack()
		return of(model.Template{})
	}
	if errors.Is(err, model.ErrNoProxies) && t.Body != "" {
		// The template's own choice of servers may leave none of this user's.
		if whole, err := of(model.Template{}); err == nil {
			ex.trace.fellBack()
			return whole, nil
		}
	}
	return body, err
}
