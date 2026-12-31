-- Activity Monitor: what one session runs, or ran last. @p3 = 1: its plan too.
SELECT COALESCE(t.text, N''), COALESCE(b.event_info, N''),
       CASE WHEN r.session_id IS NULL THEN N'' ELSE COALESCE(SUBSTRING(t.text, r.statement_start_offset / 2 + 1,
            (CASE WHEN r.statement_end_offset <= 0 THEN DATALENGTH(t.text) ELSE r.statement_end_offset END
             - r.statement_start_offset) / 2 + 1), N'') END,
       COALESCE(p.query_plan, N'')
  FROM sys.dm_exec_sessions AS s
 OUTER APPLY (SELECT TOP (1) q.*
                FROM sys.dm_exec_requests AS q
               WHERE q.session_id = s.session_id
               ORDER BY CASE WHEN q.blocking_session_id <> 0 THEN 0 ELSE 1 END, q.start_time) AS r
 OUTER APPLY (SELECT TOP (1) k.most_recent_sql_handle
                FROM sys.dm_exec_connections AS k
               WHERE k.session_id = s.session_id AND k.parent_connection_id IS NULL) AS c
 OUTER APPLY sys.dm_exec_sql_text(COALESCE(r.sql_handle, c.most_recent_sql_handle)) AS t
 OUTER APPLY sys.dm_exec_text_query_plan(CASE WHEN @p3 = 1 THEN r.plan_handle END, r.statement_start_offset, r.statement_end_offset) AS p
 OUTER APPLY sys.dm_exec_input_buffer(s.session_id, NULL) AS b
 WHERE s.session_id = @p1 AND CONVERT(varchar(30), s.login_time, 126) = @p2;
