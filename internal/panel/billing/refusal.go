package billing

import (
	"errors"

	"mikan/internal/panel/model"
	"mikan/internal/panel/promo"
)

// Refusal is the code the buyer is told for err: a refusal of the purchase (model.Refusal) or
// of a promo code (PromoRefusal). known is false for an error that is none of those (the
// provider failed, the panel did): that is told as "unavailable" and logged by the caller.
func Refusal(err error) (code string, known bool) {
	if code, known := model.Refusal(err); known {
		return code, true
	}
	if code := PromoRefusal(err); code != "" {
		return code, true
	}
	return "", false
}

// PromoRefusal is the code the buyer is told for a refusal of a promo code: why a code does not
// apply is never told (model.RefusalPromo for all of it, so codes cannot be probed), but a way to
// pay that takes no code is (model.RefusalPromoMethod): it is checked before the code and says
// nothing of it. "" for an error that refuses no code.
func PromoRefusal(err error) string {
	switch {
	case errors.Is(err, promo.ErrRefundUnsupported):
		return model.RefusalPromoMethod
	case promo.IsRefusal(err):
		return model.RefusalPromo
	}
	return ""
}
