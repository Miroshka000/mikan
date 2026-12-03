-- name: UpsertDeviceReports :exec
-- One counted report of a device: for each inbound it checked (each once), a row of its
-- bucket, network and outcome. The node is the inbound's own; an inbound gone meanwhile is
-- left out. The operator's name is kept as last given.
INSERT INTO device_reports (bucket, inbound_id, node_id, operator, operator_name, country, region, outcome, devices, blocked, ms_sum, ms_count, last_at)
SELECT sqlc.arg(bucket)::bigint, i.id, i.node_id, sqlc.arg(operator)::text, sqlc.arg(operator_name)::text, sqlc.arg(country)::text, sqlc.arg(region)::text,
       t.outcome, 1, CASE WHEN t.blocked THEN 1 ELSE 0 END, t.ms, CASE WHEN t.ms > 0 THEN 1 ELSE 0 END, sqlc.arg(at)::bigint
FROM (SELECT unnest(sqlc.arg(inbound_ids)::bigint[]) AS inbound_id, unnest(sqlc.arg(outcomes)::text[]) AS outcome,
             unnest(sqlc.arg(blocked)::boolean[]) AS blocked, unnest(sqlc.arg(ms)::bigint[]) AS ms) AS t
JOIN inbounds i ON i.id = t.inbound_id
ORDER BY i.id
ON CONFLICT (bucket, inbound_id, operator, country, region, outcome) DO UPDATE SET
  devices = device_reports.devices + excluded.devices,
  blocked = device_reports.blocked + excluded.blocked,
  ms_sum = device_reports.ms_sum + excluded.ms_sum,
  ms_count = device_reports.ms_count + excluded.ms_count,
  last_at = GREATEST(device_reports.last_at, excluded.last_at),
  operator_name = CASE WHEN excluded.operator_name <> '' THEN excluded.operator_name ELSE device_reports.operator_name END;

-- name: ListDeviceReportsSince :many
-- The apps' reports of every inbound in the buckets that started at or after a moment: the
-- block detector's evidence.
SELECT * FROM device_reports WHERE bucket >= $1;

-- name: ListNodeDeviceReports :many
-- The apps' reports of a node's inbounds in the buckets that started at or after a moment,
-- summed by inbound, network and outcome, for the admin; the operator's name is the one
-- reported last.
SELECT inbound_id, operator, country, region, outcome,
       CAST((array_agg(operator_name ORDER BY last_at DESC))[1] AS TEXT) AS operator_name,
       CAST(SUM(devices) AS BIGINT) AS devices, CAST(SUM(blocked) AS BIGINT) AS blocked,
       CAST(SUM(ms_sum) AS BIGINT) AS ms_sum, CAST(SUM(ms_count) AS BIGINT) AS ms_count,
       CAST(MAX(last_at) AS BIGINT) AS last_at
FROM device_reports
WHERE node_id = $1 AND bucket >= $2
GROUP BY inbound_id, operator, country, region, outcome
ORDER BY inbound_id, operator, country, region, outcome;

-- name: PruneDeviceReports :exec
DELETE FROM device_reports WHERE bucket < $1;
