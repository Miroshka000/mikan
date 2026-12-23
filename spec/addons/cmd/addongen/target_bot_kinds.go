package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"

	addonspec "mikan/spec/addons"
)

// botAttr is an attribute of a rule: whether a rule has it, and how it goes to Param.
type botAttr struct {
	name  string
	given func(addonspec.BotRule) bool
}

// The attributes a kind of rule may have.
var (
	botMin          = botAttr{"min", func(r addonspec.BotRule) bool { return r.Min != 0 }}
	botMax          = botAttr{"max", func(r addonspec.BotRule) bool { return r.Max != 0 }}
	botMaxBytes     = botAttr{"max_bytes", func(r addonspec.BotRule) bool { return r.MaxBytes != 0 }}
	botEnum         = botAttr{"enum", func(r addonspec.BotRule) bool { return len(r.Enum) > 0 }}
	botPattern      = botAttr{"pattern", func(r addonspec.BotRule) bool { return r.Pattern != "" }}
	botDenyPrefix   = botAttr{"deny_prefix", func(r addonspec.BotRule) bool { return r.DenyPrefix != "" }}
	botLinks        = botAttr{"links", func(r addonspec.BotRule) bool { return r.Links }}
	botPlaceholders = botAttr{"placeholders", func(r addonspec.BotRule) bool { return len(r.Placeholders) > 0 }}
	botWhole        = botAttr{"placeholders_whole", func(r addonspec.BotRule) bool { return len(r.PlaceholdersWhole) > 0 }}
	botAccepts      = botAttr{"accepts", func(r addonspec.BotRule) bool { return len(r.Accepts) > 0 }}
	botLedger       = botAttr{"ledger", func(r addonspec.BotRule) bool { return len(r.Ledger.Keys) > 0 }}
	botItems        = botAttr{"items", func(r addonspec.BotRule) bool { return r.Items != "" }}
	botFields       = botAttr{"fields", func(r addonspec.BotRule) bool { return len(r.Fields.Keys) > 0 }}
	botDenied       = botAttr{"denied", func(r addonspec.BotRule) bool { return len(r.Denied.Keys) > 0 }}
	botTypes        = botAttr{"types", func(r addonspec.BotRule) bool { return len(r.Types.Keys) > 0 }}
	botGranted      = botAttr{"granted", func(r addonspec.BotRule) bool { return len(r.Granted) > 0 }}

	botAttrs = []botAttr{
		botMin, botMax, botMaxBytes, botEnum, botPattern, botDenyPrefix, botLinks, botPlaceholders, botWhole,
		botAccepts, botLedger, botItems, botFields, botDenied, botTypes, botGranted,
	}
)

// botKind is what a kind of rule must have, what else it may have, and the JSON types it is for.
type botKind struct {
	must, may []botAttr
	types     []string
}

// botKinds are the kinds the proxy knows how to check. A rule of another kind, one without what
// its kind is about and one with an attribute its kind does not look at are refused.
var botKinds = map[string]botKind{
	addonspec.BotKindFlag:          {types: []string{"boolean"}},
	addonspec.BotKindPlain:         {must: []botAttr{botMaxBytes}, types: []string{"scalar", "string"}},
	addonspec.BotKindSaid:          {must: []botAttr{botMaxBytes}, types: []string{"string"}},
	addonspec.BotKindInteger:       {may: []botAttr{botMin, botMax}, types: []string{"integer"}},
	addonspec.BotKindString:        {may: []botAttr{botMax, botMaxBytes, botEnum, botPattern, botDenyPrefix}, types: []string{"string"}},
	addonspec.BotKindText:          {must: []botAttr{botMax, botLinks, botPlaceholders}, types: []string{"string"}},
	addonspec.BotKindEntities:      {must: []botAttr{botItems}, types: []string{"array"}},
	addonspec.BotKindObject:        {must: []botAttr{botFields}, may: []botAttr{botDenied, botGranted}, types: []string{"object"}},
	addonspec.BotKindVariant:       {must: []botAttr{botTypes}, types: []string{"object"}},
	addonspec.BotKindMarkup:        {must: []botAttr{botTypes, botGranted}, types: []string{"object"}},
	addonspec.BotKindArray:         {must: []botAttr{botItems}, may: []botAttr{botMin, botMax}, types: []string{"array"}},
	addonspec.BotKindRows:          {must: []botAttr{botItems, botMax}, types: []string{"array"}},
	addonspec.BotKindChat:          {types: []string{"integer"}},
	addonspec.BotKindThread:        {types: []string{"integer"}},
	addonspec.BotKindMessage:       {must: []botAttr{botLedger}, types: []string{"integer"}},
	addonspec.BotKindLink:          {may: []botAttr{botWhole}, types: []string{"string"}},
	addonspec.BotKindBotLink:       {types: []string{"string"}},
	addonspec.BotKindPlaceholder:   {must: []botAttr{botWhole}, types: []string{"string"}},
	addonspec.BotKindMedia:         {must: []botAttr{botAccepts}, may: []botAttr{botWhole}, types: []string{"input_file"}},
	addonspec.BotKindFileID:        {types: []string{"string"}},
	addonspec.BotKindRecipient:     {types: []string{"object"}},
	addonspec.BotKindCallbackQuery: {must: []botAttr{botMaxBytes}, types: []string{"string"}},
}

// checkBotRule holds a rule written out to its kind.
func checkBotRule(r addonspec.BotRule) error {
	k, ok := botKinds[r.Kind]
	if !ok {
		return fmt.Errorf("kind %q is not one the proxy checks", r.Kind)
	}
	if !slices.Contains(k.types, r.Type) {
		return fmt.Errorf("type %q of a rule of kind %s, want one of %v", r.Type, r.Kind, k.types)
	}
	allowed := map[string]bool{}
	for _, a := range k.must {
		allowed[a.name] = true
		if !a.given(r) {
			return fmt.Errorf("a rule of kind %s without %s", r.Kind, a.name)
		}
	}
	bounded := false
	for _, a := range k.may {
		allowed[a.name] = true
		bounded = bounded || a.given(r)
	}
	for _, a := range botAttrs {
		if a.given(r) && !allowed[a.name] {
			return fmt.Errorf("%s means nothing for a rule of kind %s", a.name, r.Kind)
		}
	}
	if r.Kind == addonspec.BotKindString && !bounded {
		return errors.New("a string without a limit: use kind plain")
	}
	if r.Min < 0 || r.Max < 0 || r.MaxBytes < 0 || r.Max != 0 && r.Min > r.Max {
		return fmt.Errorf("bounds min %d, max %d, max_bytes %d", r.Min, r.Max, r.MaxBytes)
	}
	if err := checkBotForms(r); err != nil {
		return err
	}
	_, err := regexp.Compile(r.Pattern)
	return err
}

// checkBotForms holds the fields, the closed fields, the forms and what stays in a granted chat to
// each other.
func checkBotForms(r addonspec.BotRule) error {
	for _, name := range r.Denied.Keys {
		if _, both := r.Fields.Get(name); both {
			return fmt.Errorf("the field %s is both in fields and in denied", name)
		}
	}
	for _, name := range r.Granted {
		_, field := r.Fields.Get(name)
		_, form := r.Types.Get(name)
		if !field && !form {
			return fmt.Errorf("granted: no field or type %q", name)
		}
	}
	for _, name := range r.Types.Keys {
		fields := r.Types.Items[name].Fields
		switch _, own := fields.Get(name); {
		case r.Kind == addonspec.BotKindMarkup && !own:
			return fmt.Errorf("the keyboard %s has no field of its name", name)
		case r.Kind == addonspec.BotKindVariant:
			if _, ok := fields.Get("type"); ok {
				return fmt.Errorf("the field type of %s is what chooses it", name)
			}
		}
	}
	return nil
}
