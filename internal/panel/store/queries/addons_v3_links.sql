-- name: ListAddonLinkSources :many
-- What a message of iid may link to besides the hosts it was given (§8.3): the addresses of the
-- invoices it made for recipient since the time given, each to be matched as a whole, and with
-- shop, for the holder of the bot, the texts of the admin's that the bot shows and that may have
-- an address in them: those of the tariffs, and why the recipient's top-ups were rejected. A
-- recipient of 0 is no account: the invoices of the website's visitors have that tg_id.
(SELECT 'invoice'::TEXT AS source, p.pay_url::TEXT AS body
 FROM payments p
 JOIN addon_object_access a ON a.iid = sqlc.arg(iid)::TEXT AND a.kind = 'payment' AND a.object_id = p.id::TEXT AND a.source = 'own'
 WHERE p.tg_id = sqlc.arg(recipient)::BIGINT AND p.tg_id > 0 AND p.created_at > sqlc.arg(since)::BIGINT AND p.pay_url <> ''
 ORDER BY p.id DESC LIMIT 200)
UNION ALL
(SELECT 'text', t.description
 FROM tariffs t
 WHERE sqlc.arg(shop)::BOOLEAN AND (position('.' IN t.description) > 0 OR position('@' IN t.description) > 0)
 ORDER BY t.id DESC LIMIT 1000)
UNION ALL
(SELECT 'text', u.reason
 FROM topups u
 WHERE sqlc.arg(shop)::BOOLEAN AND u.tg_id = sqlc.arg(recipient)::BIGINT AND u.tg_id > 0 AND u.status = 'rejected' AND u.reason <> ''
 ORDER BY u.id DESC LIMIT 20);
