-- name: LowerAddonApprovedEpochs :execrows
-- The approved updates of the very image that runs whose approval is of an epoch past the one the
-- host reports, iids and epochs in pairs: the host lost its state or is another server, and numbers
-- the epochs anew. Every process of the new numbering started after such an approval, so the update
-- is of the epoch before the reported one: the image the host starts anew takes it
-- (v3auth.Install.RunsNext), rather than once the new numbering outgrows the old one.
UPDATE addon_grants_v3 n SET approved_epoch = h.epoch - 1
FROM (SELECT unnest(sqlc.arg(iids)::TEXT[]) AS iid, unnest(sqlc.arg(epochs)::BIGINT[]) AS epoch) AS h
JOIN addon_grants_v3 c ON c.iid = h.iid AND c.slot = 'current'
WHERE n.iid = h.iid AND n.slot = 'next' AND n.digest = c.digest AND n.approved_epoch > h.epoch;
