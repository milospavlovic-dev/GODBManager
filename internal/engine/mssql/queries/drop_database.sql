-- What decides whether the database @p1 can be deleted. It is kept small:
-- a slow server needs many seconds to compile a large query.
SELECT d.name, d.state_desc, d.user_access_desc,
       CAST(CASE WHEN d.database_id <= 4 OR d.is_distributor = 1 OR d.name = N'distribution' THEN 1 ELSE 0 END AS bit),
       CAST(CASE WHEN d.source_database_id IS NULL THEN 0 ELSE 1 END AS bit),
       CAST(CASE WHEN d.is_published = 1 OR d.is_merge_published = 1 THEN 1 ELSE 0 END AS bit),
       CAST(CASE WHEN d.replica_id IS NULL THEN 0 ELSE 1 END AS bit)
  FROM sys.databases AS d
 WHERE d.name = @p1
