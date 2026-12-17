// Package credscan finds the panel's credentials in a value an addon would get: the settings an
// admin saves for it, the body of a ui.rpc call, and (step 10) the data addons v1 and v2 kept in
// the panel (spec §3.3, §10.5, §16.6). A value that holds one is refused with
// admin_credential_refused; what to answer is the caller's, the scan only says what and where.
//
// A value holds a credential when a string of it, an object's key included, has the shape of one
// whoever it belongs to: an API key (mk_ and 40 base62), a support token (ms_ and 40 base62), a
// webhook's secret (whsec_ and 40 base62), a Telegram bot's token, the addons' own tokens (mab_,
// mat_, mbt_ and 43 base64url). Or when it holds one of the panel's live secrets (PanelSecrets),
// compared with them as they are kept:
//
//	the bot's token           setting tg_token (tgate.KeyToken), by its part after the colon
//	the backups' password     setting tg_backup_password (tgbackup.KeyPassword)
//	a subscriptions' address  setting sub_path: the first segment of a URL's path, on any host
//	an API key                api_keys.hash, the hex sha256 of the whole key
//	a webhook's secret        webhook_endpoints.secret, kept as it is
//	a subscription's token    users.sub_token, and legacy_sub_tokens.token of imported links;
//	                          one Marzban or PasarGuard signed, by its signature, which settings
//	                          legacy_sub_kind and legacy_sub_secret check (panelimport.Verifier)
//	a node's join key         nodes.cert_sha256, the pin of the certificate in the key
//
// A string is read again with its %XX decoded, up to three times over: an address inside a link
// is percent-encoded, as the subscription page's links that add a subscription to an app carry it.
//
// LoadSecrets reads the panel's secrets: the five settings whole, and of the tables only the rows
// that match a word of the values, as users and legacy_sub_tokens grow with the panel, MaxLookups
// words a statement. A run of base64 longer than a kilobyte, an image say, is not taken apart
// into words. Scan then walks a value in a fixed order and stops at the first credential; a word
// LoadSecrets was not given is refused, not passed.
//
// A finding is its kind and its path, never the value: no credential found or compared leaves
// the package, in an answer, an error or a log line, and PanelSecrets print as nothing. A value
// an addon sends itself is scanned with PanelSecrets.Unguessable, so that its refusals answer no
// guess of a secret an admin chose.
//
// A scan has limits (MaxString, MaxNodes, MaxLookups, and the join keys it decodes). Past one it
// stops and reports KindTooLarge where it stopped: what lies past a limit would otherwise pass
// unchecked, a credential behind padding.
package credscan
