-- Top Go modules by number of distinct dependent modules (deps.dev public dataset).
-- Run manually in the BigQuery console or with `bq query --use_legacy_sql=false < scripts/top-seeds.sql`.
-- Never run from CI. Scans a large view: check the dry-run estimate first.
-- Paste the `module` column, in order, into crawler/seeds.txt.
SELECT
  Name AS module,
  -- Distinct dependent packages, counted on their latest resolved release only,
  -- so a dependent with 200 versions counts once.
  COUNT(DISTINCT Dependent.Name) AS dependents
FROM `bigquery-public-data.deps_dev_v1.DependentsLatest`
WHERE System = 'GO'
  AND MinimumDepth = 1 -- direct dependents only; transitive counts favour low-level utility modules
  AND DependentIsHighestReleaseWithResolution
GROUP BY Name
ORDER BY dependents DESC, module ASC
LIMIT 1000;
