-- Activity Monitor: user sessions, and system sessions that block somebody.
-- A session with several requests (MARS) shows the blocked one.
SELECT s.session_id,
       CONVERT(varchar(30), s.login_time, 126),
       s.is_user_process,
       CASE WHEN s.host_process_id = me.host_process_id AND s.host_name = me.host_name
             AND s.program_name = me.program_name AND s.original_login_name = me.original_login_name
            THEN 1 ELSE 0 END,
       COALESCE(s.login_name, N''),
       COALESCE(s.host_name, N''),
       COALESCE(s.program_name, N''),
       COALESCE(DB_NAME(COALESCE(r.database_id, s.database_id)), N''),
       COALESCE(r.status, s.status),
       CASE WHEN r.session_id IS NULL THEN 0 ELSE 1 END,
       COALESCE(r.command, N''),
       -- A parallel query can wait for its own threads.
       COALESCE(NULLIF(r.blocking_session_id, s.session_id), 0),
       COALESCE(r.wait_type, N''),
       CASE WHEN r.wait_type IS NULL THEN 0 ELSE r.wait_time END,
       COALESCE(r.wait_resource, N''),
       s.open_transaction_count,
       CAST(s.cpu_time AS bigint) + COALESCE(r.cpu_time, 0),
       s.logical_reads + COALESCE(r.logical_reads, 0),
       s.writes + COALESCE(r.writes, 0),
       CAST(s.memory_usage AS bigint) * 8,
       -- datetime differences in ms overflow int after 24 days
       CASE WHEN r.session_id IS NULL
            THEN DATEDIFF_BIG(ms, COALESCE(s.last_request_end_time, s.login_time), GETDATE())
            ELSE DATEDIFF_BIG(ms, r.start_time, GETDATE()) END,
       CAST(COALESCE(r.percent_complete, 0) AS int),
       COALESCE(LEFT(LTRIM(CASE WHEN r.session_id IS NULL OR r.statement_start_offset IS NULL THEN t.text
            ELSE SUBSTRING(t.text, r.statement_start_offset / 2 + 1,
                 (CASE WHEN r.statement_end_offset <= 0 THEN DATALENGTH(t.text) ELSE r.statement_end_offset END
                  - r.statement_start_offset) / 2 + 1) END), 500), N'')
  FROM sys.dm_exec_sessions AS s
  LEFT JOIN sys.dm_exec_sessions AS me ON me.session_id = @@SPID
 OUTER APPLY (SELECT TOP (1) q.*
                FROM sys.dm_exec_requests AS q
               WHERE q.session_id = s.session_id
               ORDER BY CASE WHEN q.blocking_session_id <> 0 THEN 0 ELSE 1 END, q.start_time) AS r
 OUTER APPLY (SELECT TOP (1) k.most_recent_sql_handle
                FROM sys.dm_exec_connections AS k
               WHERE k.session_id = s.session_id AND k.parent_connection_id IS NULL) AS c
 OUTER APPLY sys.dm_exec_sql_text(COALESCE(r.sql_handle, c.most_recent_sql_handle)) AS t
 WHERE s.session_id <> @@SPID
   AND (s.is_user_process = 1
        -- Not from sys.dm_exec_requests: that is ten times slower here.
        OR s.session_id IN (SELECT b.blocking_session_id FROM sys.dm_os_waiting_tasks AS b
                             WHERE b.blocking_session_id > 0 AND b.session_id <> b.blocking_session_id))
 ORDER BY s.session_id;
