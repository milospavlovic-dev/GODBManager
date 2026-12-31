-- The fragmented indexes of this database, as commands in #godbm_work.
DECLARE @id int = DB_ID();
INSERT #godbm_work (command, what)
SELECT N'ALTER INDEX ' + QUOTENAME(i.name) + N' ON ' + QUOTENAME(SCHEMA_NAME(o.schema_id)) + N'.' + QUOTENAME(o.name)
       + CASE a.act WHEN 2 THEN N' REBUILD' WHEN 1 THEN N' REORGANIZE' END -- NULL: only the message
       + CASE WHEN p.parts > 1 THEN N' PARTITION = ' + CAST(f.partition_number AS nvarchar(10)) ELSE N'' END
       + CASE a.act WHEN 2 THEN @with ELSE N'' END,
       CASE a.act WHEN 2 THEN N'rebuild ' WHEN 1 THEN N'reorganize ' ELSE N'skipped, it can be neither reorganized (ALLOW_PAGE_LOCKS is OFF) nor rebuilt online: ' END
       + QUOTENAME(SCHEMA_NAME(o.schema_id)) + N'.' + QUOTENAME(o.name) + N'.' + QUOTENAME(i.name)
       + CASE WHEN p.parts > 1 THEN N' partition ' + CAST(f.partition_number AS nvarchar(10)) ELSE N'' END
       + N' (' + CAST(CAST(f.avg_fragmentation_in_percent AS int) AS nvarchar(10)) + N'% of ' + CAST(f.page_count AS nvarchar(20)) + N' pages)'
  FROM sys.dm_db_index_physical_stats(@id, NULL, NULL, NULL, 'LIMITED') AS f
  JOIN sys.indexes AS i ON i.object_id = f.object_id AND i.index_id = f.index_id
  JOIN sys.objects AS o ON o.object_id = i.object_id
 CROSS APPLY (SELECT COUNT(*) AS parts FROM sys.partitions AS x WHERE x.object_id = i.object_id AND x.index_id = i.index_id) AS p
 -- text, ntext and image keep a clustered index from being rebuilt online.
 CROSS APPLY (SELECT CASE WHEN @online = 0 THEN 1
                          WHEN i.type = 1 AND EXISTS (SELECT 1 FROM sys.columns AS c WHERE c.object_id = i.object_id AND c.system_type_id IN (34, 35, 99)) THEN 0
                          ELSE 1 END AS rebuild) AS can
 CROSS APPLY (SELECT CASE WHEN @rebuild > 0 AND f.avg_fragmentation_in_percent >= @rebuild
                               THEN CASE WHEN can.rebuild = 1 THEN 2 WHEN i.allow_page_locks = 1 THEN 1 ELSE 0 END
                          WHEN i.allow_page_locks = 1 THEN 1
                          WHEN @rebuild > 0 AND can.rebuild = 1 THEN 2
                          ELSE 0 END AS act) AS a
 WHERE f.alloc_unit_type_desc = N'IN_ROW_DATA' AND f.index_level = 0
   AND i.type IN (1, 2) AND i.is_disabled = 0 AND i.is_hypothetical = 0
   AND o.type IN ('U', 'V') AND o.is_ms_shipped = 0
   AND f.page_count >= @pages
   AND (@reorganize > 0 AND f.avg_fragmentation_in_percent >= @reorganize
     OR @rebuild > 0 AND f.avg_fragmentation_in_percent >= @rebuild)
 ORDER BY f.page_count DESC;
