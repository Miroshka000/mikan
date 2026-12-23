// Package layer is what the layers over the client of the panel share: kv, settings and secrets
// call operations of the runtime, which the areas of api leave out.
package layer

import "github.com/Miroshka000/mikan/sdk/addon-go/api"

// Operation is an operation of the addon API by its operationId. One the SDK does not know is a
// mistake of the layer's.
func Operation(id string) *api.Operation {
	op, known := api.OperationOf(id)
	if !known {
		panic("no operation " + id + " in the addon API")
	}
	return &op
}
