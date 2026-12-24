package api

import "mikan/internal/panel/addons/v3auth"

// matrixCatalogOps are the operations on what the admin sells and gives by: an addon reaches what it
// made itself, or everything.
var matrixCatalogOps = []matrixOp{
	{op: "update-tariff", objects: catalogInReach(v3auth.ResourceTariff)},
	{op: "archive-tariff", objects: catalogInReach(v3auth.ResourceTariff)},
	{op: "update-package", objects: catalogInReach(v3auth.ResourcePackage)},
	{op: "archive-package", objects: catalogInReach(v3auth.ResourcePackage)},
	{op: "update-promocode", objects: promocodesInReach, body: `{"code": "WINTER@n", "name": "", "description": "", "type": "percent", "value": 20, "currency": "", "enabled": true, "max_uses": 100,
		"per_user_limit": 1, "discount_ttl": 0, "min_order": 0, "max_discount": 0, "tariff_ids": [], "first_purchase_only": false, "new_users_only": false}`},
	{op: "enable-promocode", objects: promocodesInReach},
	{op: "delete-promocode", objects: promocodesInReach},
	{op: "update-campaign", objects: catalogInReach(v3auth.ResourceCampaign)},
	{op: "delete-campaign", objects: catalogInReach(v3auth.ResourceCampaign)},
}

// promocodesInReach are codes with an end to their uses: no addon turns on one without.
func promocodesInReach(w *matrixWorld) matrixObjects {
	codes := catalogInReach(v3auth.ResourcePromocode)(w)
	w.exec(`UPDATE promo_codes SET max_uses = 100`)
	return codes
}

// catalogInReach makes an object of kind the installation created and one another installation did,
// whose number is that of an account the installation has.
func catalogInReach(kind string) func(w *matrixWorld) matrixObjects {
	return func(w *matrixWorld) matrixObjects {
		in, out := w.made(kind), w.made(kind)
		w.own(kind, in)
		w.exec(`INSERT INTO addon_object_access (iid, kind, object_id, source) VALUES ($1, $2, $3::BIGINT::TEXT, 'own'), ($4, $5, $3::BIGINT::TEXT, 'own')
			ON CONFLICT DO NOTHING`, matrixOther, kind, out, v3IID, v3auth.ResourceAccount)
		return matrixObjects{in: in, out: out, missing: int64(matrixMissing)}
	}
}
