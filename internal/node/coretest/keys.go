// Package coretest checks the proxies mikan writes for the core (mihomo, Citrus) against the
// core's own option types, for tests: the core's decoder passes over a key it does not know,
// so a misspelt key, or one of another type of proxy, leaves a setting out without a word.
package coretest

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/metacubex/mihomo/adapter/outbound"
)

// options are the core's option types of the proxies mikan writes, by the type a proxy names
// (the core's adapter.ParseProxy).
var options = map[string]reflect.Type{
	"direct":      reflect.TypeFor[outbound.DirectOption](),
	"socks5":      reflect.TypeFor[outbound.Socks5Option](),
	"http":        reflect.TypeFor[outbound.HttpOption](),
	"ss":          reflect.TypeFor[outbound.ShadowSocksOption](),
	"vless":       reflect.TypeFor[outbound.VlessOption](),
	"trojan":      reflect.TypeFor[outbound.TrojanOption](),
	"hysteria2":   reflect.TypeFor[outbound.Hysteria2Option](),
	"tuic":        reflect.TypeFor[outbound.TuicOption](),
	"anytls":      reflect.TypeFor[outbound.AnyTLSOption](),
	"trusttunnel": reflect.TypeFor[outbound.TrustTunnelOption](),
	"shadowquic":  reflect.TypeFor[outbound.ShadowQuicOption](),
	"mieru":       reflect.TypeFor[outbound.MieruOption](),
	"sudoku":      reflect.TypeFor[outbound.SudokuOption](),
	"snell":       reflect.TypeFor[outbound.SnellOption](),
}

// parserKeys are the keys the core's parser reads of a proxy of any type itself.
var parserKeys = map[string]reflect.Type{
	"type": reflect.TypeFor[string](),
	"smux": reflect.TypeFor[outbound.SingMuxOption](),
}

// UnknownKeys are the keys of proxy, a proxy as the core's config holds it, that the core
// does not read for its type, sorted: "key", or "key.inner" for a key of a map it holds. An
// error for a type the core has no proxy of here.
func UnknownKeys(proxy map[string]any) ([]string, error) {
	typ, _ := proxy["type"].(string)
	opt, ok := options[typ]
	if !ok {
		return nil, fmt.Errorf("no option type of the core for a proxy of type %q", typ)
	}
	fields := fieldsOf(opt)
	maps.Copy(fields, parserKeys)
	var out []string
	unknown(proxy, fields, "", &out)
	slices.Sort(out)
	return out, nil
}

// unknown adds the keys of m that fields has not to out, each after prefix, and those of the
// maps m holds for a struct of the core.
func unknown(m map[string]any, fields map[string]reflect.Type, prefix string, out *[]string) {
	for k, v := range m {
		f, ok := fields[k]
		if !ok {
			*out = append(*out, prefix+k)
			continue
		}
		for f.Kind() == reflect.Pointer {
			f = f.Elem()
		}
		if inner, isMap := v.(map[string]any); isMap && f.Kind() == reflect.Struct {
			unknown(inner, fieldsOf(f), prefix+k+".", out)
		}
	}
}

// fieldsOf are the keys the core's decoder fills the fields of struct typ from: a field's
// proxy tag, else its name, the fields of an embedded struct among them.
func fieldsOf(typ reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	for i := range typ.NumField() {
		f := typ.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			maps.Copy(out, fieldsOf(f.Type))
			continue
		}
		switch name, _, _ := strings.Cut(f.Tag.Get("proxy"), ","); name {
		case "-":
		case "":
			out[f.Name] = f.Type
		default:
			out[name] = f.Type
		}
	}
	return out
}
