package api

import (
	"context"
	"maps"

	"mikan/internal/panel/addons/v3auth"
)

// auditActorOf is who acted when it is not the admin's own session; admins: the line keeps
// the admin's id. What an API key did says which key: the admin may hand keys to several
// scripts. What a support operator or an addon did is not the admin's: no admin id, the actor
// is the grant or the installation, whatever id the handler passed.
func auditActorOf(ctx context.Context) (who map[string]any, admins bool) {
	if p, ok := v3auth.PrincipalOf(ctx); ok {
		return addonAuditActor(p), false
	}
	if k, ok := apiKeyOf(ctx); ok {
		return map[string]any{"api_key": k.Prefix}, true
	}
	if actor, ok := supportActor(ctx); ok {
		return map[string]any{"actor": actor}, false
	}
	return nil, true
}

// withAuditActor is a copy of details with who acted over them: the line says who acted whatever
// the details hold.
func withAuditActor(details any, who map[string]any) map[string]any {
	m := map[string]any{}
	if d, isMap := details.(map[string]any); isMap {
		maps.Copy(m, d)
	} else if details != nil {
		m["details"] = details
	}
	maps.Copy(m, who)
	return m
}
