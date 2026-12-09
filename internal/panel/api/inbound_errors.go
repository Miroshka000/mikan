package api

import (
	"errors"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/proto"
)

// How the domain's refusals of an inbound's change come back to the API: a field and a code
// the page shows on it.

// inboundError maps the domain's refusals of an inbound change to the API's codes. dest:
// the request set the REALITY target, and the simple form that does shows the
// template's errors on that field.
func inboundError(err error, dest bool) error {
	var edit *domain.EditError
	var name *domain.NameInUseError
	var pe *proto.Error
	var ne *nodeapi.Error
	switch {
	case errors.Is(err, domain.ErrUnknownInbound):
		return huma.Error404NotFound("not_found")
	case errors.Is(err, domain.ErrUnknownPreset):
		return refusal("unknown_preset")
	case errors.Is(err, domain.ErrUnknownNode):
		return fieldErr("body.node_id", "unknown_node")
	case errors.Is(err, domain.ErrNoLocalNode):
		return noLocalNode()
	case errors.Is(err, domain.ErrBadPort):
		return fieldErr("body.port", "bad_port")
	case errors.Is(err, domain.ErrPortRangeWide):
		return fieldErrValue("body.port", "port_range_wide", domain.MaxHopPorts)
	case errors.Is(err, domain.ErrSNI443Port):
		return fieldErr("body.port", "sni443_port_443")
	case errors.Is(err, domain.ErrBadListen):
		return fieldErr("body.listen", "bad_listen")
	case errors.Is(err, domain.ErrAutoPortListen):
		return fieldErr("body.auto_port", "auto_port_listen")
	case errors.Is(err, domain.ErrAutoSNIListen):
		return fieldErr("body.auto_sni", "auto_sni_listen")
	case errors.Is(err, domain.ErrInboundChanged):
		return huma.Error409Conflict("inbound_changed")
	case errors.Is(err, domain.ErrUnknownPool):
		return fieldErr("body.pool_id", "pool_not_found")
	case errors.As(err, &name):
		return huma.Error409Conflict("name_in_use", &huma.ErrorDetail{Location: "body.display_name", Message: "name_in_use", Value: name.Owner})
	case errors.As(err, &edit):
		return editError(edit)
	case dest && errors.As(err, &pe):
		return huma.Error422UnprocessableEntity("bad_dest", &huma.ErrorDetail{Location: "body.dest", Message: pe.Code})
	case dest && errors.As(err, &ne):
		return huma.Error422UnprocessableEntity("bad_dest", &huma.ErrorDetail{Location: "body.dest", Message: "config_mihomo"})
	}
	return configError(portError(cascadeError(err, "exit_node_id")))
}

// editError maps a form field the template does not take to the field of the request.
func editError(edit *domain.EditError) error {
	if edit.Field == "fields" {
		return huma.Error422UnprocessableEntity("invalid_config", &huma.ErrorDetail{Location: "body.fields." + edit.Err.Field, Message: edit.Err.Code, Value: edit.Err.Field})
	}
	if edit.Field == "client_formats" {
		return huma.Error422UnprocessableEntity("invalid_config", &huma.ErrorDetail{Location: "body.client_formats", Message: edit.Err.Code, Value: edit.Err.Field})
	}
	// The client endpoint names its part: body.client.sni.
	location := "body." + edit.Field
	if part, ok := strings.CutPrefix(edit.Err.Field, "mikan.client."); ok && edit.Field == "client" {
		location += "." + part
	}
	// And the CDN behind it: body.client.cdn.trusted.
	if part, ok := strings.CutPrefix(edit.Err.Field, "mikan.cdn"); ok && edit.Field == "client" {
		location += ".cdn" + part
	}
	// The XHTTP form names the setting: one location holds all of them.
	var value any
	if edit.Field == "xhttp" {
		key := edit.Err.Field
		for _, p := range []string{"xhttp-config.", "mikan.client.xhttp.xmux.", "mikan.client.xhttp."} {
			key = strings.TrimPrefix(key, p)
		}
		value = key
	}
	return huma.Error422UnprocessableEntity("bad_"+edit.Field, &huma.ErrorDetail{Location: location, Message: edit.Err.Code, Value: value})
}

// configError maps a template's refusal, mikan's own or the node's mihomo's, to the
// API's code; other errors pass through.
func configError(err error) error {
	var pe *proto.Error
	if errors.As(err, &pe) {
		value := pe.Field
		if pe.Detail != "" {
			value = pe.Detail
		}
		loc := "body.config"
		if pe.Field == "cert_pem" || pe.Field == "key_pem" || pe.Field == "client_formats" {
			loc = "body." + pe.Field
		}
		return huma.Error422UnprocessableEntity("invalid_config", &huma.ErrorDetail{Location: loc, Message: pe.Code, Value: value})
	}
	var ne *nodeapi.Error
	if errors.As(err, &ne) {
		return huma.Error422UnprocessableEntity("invalid_config", &huma.ErrorDetail{Location: "body.config", Message: "config_mihomo", Value: ne.Message})
	}
	return err
}

// portError is how the API reports a port something else holds; other errors pass
// through.
func portError(err error) error {
	var busy *domain.PortInUseError
	if !errors.As(err, &busy) {
		return err
	}
	var name any // another inbound's, for the text
	if busy.Kind == domain.PortInbound {
		name = busy.Name
	}
	return huma.Error409Conflict("port_in_use", &huma.ErrorDetail{Location: "body.port", Message: busy.Code(), Value: name})
}
