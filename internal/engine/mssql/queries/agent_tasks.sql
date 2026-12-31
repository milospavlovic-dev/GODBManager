-- The one-time jobs GODBManager made, and the jobs of plans that have run,
-- newest first, with their last run. @p1 is the category of the first, @p2 one
-- job or NULL for all, @p3 the category of plans.
-- The job of a plan that is asked for by itself was just started: Agent may
-- need some seconds to begin.
-- The times in msdb are local times of the server.
DECLARE @utc int = DATEDIFF(minute, GETDATE(), GETUTCDATE()), @now int, @since datetime;
SELECT TOP (1) @now = session_id, @since = agent_start_date FROM msdb.dbo.syssessions ORDER BY session_id DESC;
SELECT TOP (200)
       LOWER(CONVERT(varchar(36), j.job_id)), CASE WHEN c.name = @p3 THEN j.name ELSE COALESCE(j.description, j.name) END, COALESCE(SUSER_SNAME(j.owner_sid), N''),
       CASE WHEN a.start_execution_date IS NULL THEN CASE WHEN c.name <> @p3 AND j.date_created < @since THEN 'interrupted' ELSE 'queued' END
            WHEN a.stop_execution_date IS NULL THEN CASE WHEN a.session_id < @now THEN 'interrupted' ELSE 'running' END
            -- Agent keeps only so much history; the last outcome stays.
            WHEN COALESCE(h.run_status, o.last_run_outcome) = 1 THEN 'ok'
            WHEN COALESCE(h.run_status, o.last_run_outcome) = 3 THEN 'cancelled'
            ELSE 'failed' END,
       CONVERT(varchar(19), DATEADD(minute, @utc, j.date_created), 126) + 'Z',
       COALESCE(CONVERT(varchar(19), DATEADD(minute, @utc, a.start_execution_date), 126) + 'Z', ''),
       COALESCE(CONVERT(varchar(19), DATEADD(minute, @utc, a.stop_execution_date), 126) + 'Z', ''),
       COALESCE(h.message, N''),
       CAST(COALESCE(r.percent_complete, 0) AS int), COALESCE(r.command, N''), CAST(CASE WHEN c.name = @p3 THEN 1 ELSE 0 END AS bit)
  FROM msdb.dbo.sysjobs AS j
  JOIN msdb.dbo.syscategories AS c ON c.category_id = j.category_id
 OUTER APPLY (SELECT TOP (1) x.*
                FROM msdb.dbo.sysjobactivity AS x
               WHERE x.job_id = j.job_id AND x.start_execution_date IS NOT NULL
               ORDER BY x.session_id DESC, x.start_execution_date DESC) AS a
  LEFT JOIN msdb.dbo.sysjobhistory AS h ON h.instance_id = a.job_history_id
  LEFT JOIN msdb.dbo.sysjobservers AS o ON o.job_id = j.job_id AND o.server_id = 0
 OUTER APPLY (SELECT TOP (1) q.percent_complete, q.command
                FROM sys.dm_exec_sessions AS s
                JOIN sys.dm_exec_requests AS q ON q.session_id = s.session_id
               WHERE a.stop_execution_date IS NULL
                 AND s.program_name LIKE N'SQLAgent - TSQL JobStep (Job ' + CONVERT(nvarchar(34), CAST(j.job_id AS binary(16)), 1) + N' :%') AS r
 WHERE (c.name = @p1 OR c.name = @p3 AND (a.start_execution_date IS NOT NULL OR @p2 IS NOT NULL)) AND (@p2 IS NULL OR j.job_id = CONVERT(uniqueidentifier, @p2))
 ORDER BY COALESCE(a.start_execution_date, j.date_created) DESC;
