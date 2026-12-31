-- Activity Monitor: the most expensive statements in the plan cache. The
-- same statement with other literals has the same query_hash and counts once.
-- @p1 is the order, @p2 = 1 orders by the average of one execution.
WITH q AS (
    SELECT s.sql_handle, s.plan_handle, s.statement_start_offset AS so, s.statement_end_offset AS eo,
           SUM(s.execution_count)     OVER (PARTITION BY k.h) AS n,
           SUM(s.total_worker_time)   OVER (PARTITION BY k.h) AS cpu,
           SUM(s.total_elapsed_time)  OVER (PARTITION BY k.h) AS dur,
           SUM(s.total_logical_reads) OVER (PARTITION BY k.h) AS rd,
           SUM(s.total_logical_writes) OVER (PARTITION BY k.h) AS wr,
           COUNT(*)                   OVER (PARTITION BY k.h) AS plans,
           MAX(s.last_execution_time) OVER (PARTITION BY k.h) AS last_run,
           ROW_NUMBER() OVER (PARTITION BY k.h ORDER BY s.total_worker_time DESC) AS rn
      FROM sys.dm_exec_query_stats AS s
     CROSS APPLY (SELECT CASE WHEN s.query_hash = 0x0 THEN s.sql_handle + CAST(s.statement_start_offset AS binary(4))
                              ELSE CAST(s.query_hash AS varbinary(68)) END AS h) AS k
), top_q AS (
    SELECT TOP (50) *, ROW_NUMBER() OVER (ORDER BY
           CASE @p1 WHEN 'duration' THEN dur WHEN 'reads' THEN rd WHEN 'writes' THEN wr WHEN 'count' THEN n ELSE cpu END
           / CASE WHEN @p2 = 1 AND @p1 <> 'count' THEN CAST(n AS float) ELSE 1.0 END DESC) AS pos
      FROM q
     WHERE rn = 1 AND n > 0
     ORDER BY pos
)
SELECT COALESCE(SUBSTRING(t.text, q.so / 2 + 1,
           (CASE WHEN q.eo <= 0 THEN DATALENGTH(t.text) ELSE q.eo END - q.so) / 2 + 1), N''),
       COALESCE(DB_NAME(COALESCE(t.dbid, a.dbid)), N''),
       q.n, q.cpu / 1000, q.dur / 1000, q.rd, q.wr, q.plans,
       CONVERT(varchar(19), q.last_run, 120),
       CONVERT(varchar(130), q.plan_handle, 1), q.so, q.eo
  FROM top_q AS q
 OUTER APPLY sys.dm_exec_sql_text(q.sql_handle) AS t
 OUTER APPLY (SELECT TOP (1) CAST(p.value AS int) AS dbid
                FROM sys.dm_exec_plan_attributes(q.plan_handle) AS p WHERE p.attribute = N'dbid') AS a
 ORDER BY q.pos;
