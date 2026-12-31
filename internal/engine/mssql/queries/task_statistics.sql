-- The statistics of this database to update, as commands in #godbm_work. Those
-- that a rebuild has just made from all rows are left as they are.
INSERT #godbm_work (command, what)
SELECT N'UPDATE STATISTICS ' + QUOTENAME(SCHEMA_NAME(o.schema_id)) + N'.' + QUOTENAME(o.name) + N' ' + QUOTENAME(s.name)
       + COALESCE(N' WITH ' + NULLIF(STUFF(@with
           -- Without these the update would change the settings.
           + CASE WHEN s.no_recompute = 1 THEN N', NORECOMPUTE' ELSE N'' END
           + CASE WHEN s.is_incremental = 1 THEN N', INCREMENTAL = ON' ELSE N'' END, 1, 2, N''), N''), N''),
       N'update statistics ' + QUOTENAME(SCHEMA_NAME(o.schema_id)) + N'.' + QUOTENAME(o.name) + N'.' + QUOTENAME(s.name)
       + N' (' + CAST(COALESCE(p.modification_counter, 0) AS nvarchar(20)) + N' changes)'
  FROM sys.stats AS s
  JOIN sys.objects AS o ON o.object_id = s.object_id
  LEFT JOIN sys.indexes AS i ON i.object_id = s.object_id AND i.index_id = s.stats_id
 OUTER APPLY sys.dm_db_stats_properties(s.object_id, s.stats_id) AS p
 WHERE o.type IN ('U', 'V') AND o.is_ms_shipped = 0
   AND (i.index_id IS NULL OR i.type IN (1, 2, 7) AND i.is_disabled = 0 AND i.is_hypothetical = 0)
   AND (p.modification_counter > 0 OR @all = 1 AND (p.last_updated IS NULL OR p.last_updated < @since))
 ORDER BY p.modification_counter DESC;
