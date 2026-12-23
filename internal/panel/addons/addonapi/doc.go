// Package addonapi cuts the panel's OpenAPI document down to what addons of protocol v3 may
// call and see (spec §6.8). One reduction serves two readers: get-addon-openapi gives an
// installation the operations and the fields its grant opens, and the generator of the SDK's
// clients takes the document of every scope.
//
// The reduced document says of an answer exactly what v3auth.Projector leaves of it. It imports
// nothing of the generated contract, so the generator can run it before that is written: the
// field classes come from the caller.
package addonapi

// Field classes of fields.yaml (§9.1).
const (
	classPublic     = "public"
	classPII        = "pii"
	classCredential = "credential"
)

// optionalClasses are the classes a grant may open over public. Any other one, admin and secret
// among them, is closed whatever a Filter says.
var optionalClasses = []string{classCredential, classPII}

// Extensions of the document: the first five are what the panel writes on an operation, the
// others what the reduction adds to schemas.
const (
	extScope       = "x-mikan-scope"
	extBodyScopes  = "x-mikan-body-scopes"
	extAddonOnly   = "x-mikan-addon-only"
	extNever       = "x-mikan-never"
	extSessionOnly = "x-session-only"

	extClass = "x-mikan-class" // the class of an answer's field
	extEnum  = "x-mikan-enum"  // the values known today of an open list
)

// sessionOp is the handshake, the one operation a bootstrap opens rather than a token.
const sessionOp = "create-addon-session"

// The credentials of the addon listener as security schemes of the document.
const (
	schemeAccess    = "addonToken"
	schemeBootstrap = "addonBootstrap"
)

const description = "API панели mikan для аддонов протокола v3, на слушателе аддонов. Здесь только операции, которые аддон может вызвать, " +
	"и только поля ответов, которые он получит.\n\n" +
	"- `x-mikan-class` — класс поля ответа. `public` приходит всегда, `pii` и `credential` — если их открывает грант: клиент считает такое поле необязательным.\n" +
	"- `x-mikan-enum` — известные сейчас значения. Список открытый: новое значение приходит без смены версии API.\n" +
	"- Схема с суффиксом `In` — вариант для тела запроса, когда он отличается от варианта для ответа."

// Rules are what of the contract the reduction needs.
type Rules struct {
	// Classes are the classes of the answers' fields, by the schema's name in the document and
	// the field's JSON name (the openapi.* keys of fields.yaml). A field without one is left out.
	Classes map[string]map[string]string
}

// Filter narrows the document to one grant. The zero Filter keeps every operation an addon may
// ever have, with the fields of every class a grant may open.
type Filter struct {
	// Scopes are the field classes open under each granted scope; public is, named or not. An
	// operation of a scope not listed is left out, unless a listed one opens a field of its body.
	// nil: every scope with every class.
	Scopes map[string][]string
	// Parts are the classes open besides in the schemas another scope opens, by the schema's name;
	// they do not reach the schemas under it. With Scopes nil every class is open there too.
	Parts map[string][]string
	// Allows tells whether the grant lets the operation, by its operationId, be called at all;
	// nil: every operation of Scopes.
	Allows func(operationID string) bool
}
