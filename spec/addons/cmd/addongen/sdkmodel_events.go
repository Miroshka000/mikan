package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	addonspec "mikan/spec/addons"

	"go.yaml.in/yaml/v3"
)

// sdkVar is the kind of a variable of a notice: a string, or an amount of money.
const sdkVar sdkKind = "var"

const (
	sdkMoneyType = "Money"
	eventGap     = "gap"
)

// sdkEvents are the events and the notices to the bot's holder as the SDKs type them.
type sdkEvents struct {
	Events []sdkEvent // by name: those an addon of sdkPhase subscribes to
	Gap    []sdkField // the body of the item gap, which is no event of the feed
	Money  []sdkField
	Notice []sdkField // the body of the item bot.notice
	// NoticeTypes are the values of the notice's type known today.
	NoticeTypes []string
}

type sdkEvent struct {
	Name  string
	Scope string
	Data  []sdkField // in the order of events.yaml, those of an included field set last
}

// buildSDKEvents reads events.yaml. A field of a class a grant may keep closed is not Required.
func buildSDKEvents(c *addonspec.Contract) (*sdkEvents, error) {
	subscribed, err := subscribedEvents(c)
	if err != nil {
		return nil, err
	}
	out, r := &sdkEvents{}, eventReader{types: c.Events.Types}
	for _, name := range slices.Sorted(maps.Keys(subscribed)) {
		if subscribed[name].phase > sdkPhase {
			continue
		}
		data, err := r.data(c, c.Events.Events.Items[name].Data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out.Events = append(out.Events, sdkEvent{Name: name, Scope: subscribed[name].scope, Data: data})
	}
	gap, ok := c.Events.Events.Get(eventGap)
	if !ok {
		return nil, errors.New("no event gap")
	}
	if out.Gap, err = r.data(c, gap.Data); err != nil {
		return nil, fmt.Errorf("gap: %w", err)
	}
	money, ok := c.Events.Types.Get("money")
	if !ok {
		return nil, errors.New("no type money")
	}
	for _, name := range slices.Sorted(maps.Keys(money.Shape)) {
		v, err := r.value(money.Shape[name], nil)
		if err != nil {
			return nil, fmt.Errorf("money.%s: %w", name, err)
		}
		out.Money = append(out.Money, sdkField{Name: name, Value: v, Required: true})
	}
	if err := r.notices(out, c.Events.Notices); err != nil {
		return nil, fmt.Errorf("notices: %w", err)
	}
	return out, nil
}

type eventReader struct {
	types addonspec.Ordered[addonspec.FieldType]
}

func (r eventReader) data(c *addonspec.Contract, d addonspec.EventData) ([]sdkField, error) {
	sets := []addonspec.EventData{d}
	if d.Include != "" {
		set, ok := c.Events.Fieldsets.Get(d.Include)
		if !ok {
			return nil, fmt.Errorf("no field set %q", d.Include)
		}
		sets = append(sets, set)
	}
	var out []sdkField
	for _, set := range sets {
		for _, name := range set.Fields.Keys {
			f := set.Fields.Items[name]
			v, err := r.value(f.Type, f.Values)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			out = append(out, sdkField{Name: name, Value: v, Class: f.Class, Required: !f.Optional && f.Class == "public"})
		}
	}
	return out, nil
}

// value is the type of events.yaml called name.
func (r eventReader) value(name string, values []any) (sdkValue, error) {
	switch name {
	case "list<string>":
		return sdkValue{Kind: sdkList, Elem: &sdkValue{Kind: sdkString}}, nil
	case "map<string,string|money>":
		return sdkValue{Kind: sdkMap, Elem: &sdkValue{Kind: sdkVar}}, nil
	case "money":
		return sdkValue{Kind: sdkObject, Object: sdkMoneyType}, nil
	}
	t, ok := r.types.Get(name)
	if !ok {
		return sdkValue{}, fmt.Errorf("no type %q", name)
	}
	v := sdkValue{}
	for _, one := range values {
		text, err := json.Marshal(one)
		if err != nil {
			return v, err
		}
		v.Enum = append(v.Enum, string(text))
	}
	switch {
	case t.JSON == "integer":
		v.Kind = sdkInt
	case t.JSON == "boolean":
		v.Kind = sdkBool
	case t.JSON == "string" && strings.HasPrefix(t.Format, "RFC 3339"):
		v.Kind = sdkTime
	case t.JSON == "string":
		v.Kind = sdkString
	default:
		return v, fmt.Errorf("the type %s is %s in JSON", name, t.JSON)
	}
	return v, nil
}

// notices reads the part of events.yaml the contract keeps raw. The holder gets every field that
// is not optional, whatever its class: it sees the recipient by the proxy's nature.
func (r eventReader) notices(out *sdkEvents, n yaml.Node) error {
	var in struct {
		Body addonspec.Ordered[struct {
			addonspec.EventField `yaml:",inline"`
			Ru                   string `yaml:"ru"`
		}] `yaml:"body"`
		Types addonspec.Ordered[any] `yaml:"types"`
	}
	if err := n.Decode(&in); err != nil {
		return err
	}
	for _, name := range in.Body.Keys {
		f := in.Body.Items[name]
		v, err := r.value(f.Type, f.Values)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		out.Notice = append(out.Notice, sdkField{Name: name, Value: v, Required: !f.Optional})
	}
	out.NoticeTypes = in.Types.Keys
	if len(out.Notice) == 0 || len(out.NoticeTypes) == 0 {
		return errors.New("no body or no types")
	}
	return nil
}
