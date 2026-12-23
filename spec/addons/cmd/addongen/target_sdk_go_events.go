package main

import (
	"fmt"
	"strings"

	addonspec "mikan/spec/addons"
)

const (
	sdkGoEventsDir  = "sdk/addon-go/events"
	sdkGoEventsFile = sdkGoEventsDir + "/zz_events.go"
	sdkGoBotDir     = "sdk/addon-go/bot"
	sdkGoNoticeFile = sdkGoBotDir + "/zz_notice.go"
)

func init() { register(target{name: "sdk-go events", render: renderSDKGoEvents}) }

// renderSDKGoEvents writes the types of the events and of the notices to the bot's holder.
func renderSDKGoEvents(c *addonspec.Contract) (map[string][]byte, error) {
	m, err := buildSDKEvents(c)
	if err != nil {
		return nil, fmt.Errorf("events.yaml: %w", err)
	}
	events, err := sdkGoEvents(m)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", sdkGoEventsFile, err)
	}
	notice, err := sdkGoNotice(m)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", sdkGoNoticeFile, err)
	}
	return map[string][]byte{sdkGoEventsFile: events, sdkGoNoticeFile: notice}, nil
}

func sdkGoEvents(m *sdkEvents) ([]byte, error) {
	taken, err := handWrittenNames(sdkGoEventsDir)
	if err != nil {
		return nil, err
	}
	w := &goWriter{names: taken}
	w.b.WriteString("// The events an addon subscribes to.\nvar (\n")
	for _, e := range m.Events {
		name := sdkGoName(e.Name)
		if err := w.declare(name); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name, err)
		}
		fmt.Fprintf(&w.b, "\t// %s is %s, of the scope %s.\n\t%s = Type[%sData]{name: %q}\n", name, e.Name, e.Scope, name, name, e.Name)
	}
	w.b.WriteString(")\n")
	for _, e := range m.Events {
		if err := w.writeDeclared(sdkGoName(e.Name)+"Data", "is the data of "+e.Name+".", e.Data); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name, err)
		}
	}
	if err := w.writeDeclared(sdkMoneyType, "is an amount: Minor units of Currency, of which Exp digits stand after the point.", m.Money); err != nil {
		return nil, err
	}
	if err := w.writeDeclared("Gap", "says that the events between After and Resume are gone: the addon was behind for longer than the feed keeps them, and catches up with lists.", m.Gap); err != nil {
		return nil, err
	}
	return goSource("events", w.b.Bytes())
}

func sdkGoNotice(m *sdkEvents) ([]byte, error) {
	taken, err := handWrittenNames(sdkGoBotDir)
	if err != nil {
		return nil, err
	}
	w := &goWriter{names: taken}
	doc := "is a notice of the panel to one subscriber, which the bot's holder writes out and sends. Type is one of " +
		strings.Join(m.NoticeTypes, ", ") + " today; pass over any other. Vars are for the text alone: decide by the fields."
	if err := w.writeDeclared("Notice", doc, m.Notice); err != nil {
		return nil, err
	}
	return goSource("bot", w.b.Bytes())
}

// writeDeclared writes a type with its comment, name and what doc says of it.
func (w *goWriter) writeDeclared(name, doc string, fields []sdkField) error {
	if err := w.declare(name); err != nil {
		return err
	}
	w.b.WriteString("\n")
	writeComment(&w.b, "// ", name+" "+doc)
	return w.writeStruct(name, fields)
}
