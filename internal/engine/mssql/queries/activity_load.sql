-- Activity Monitor: the numbers of the overview. ms_ticks never goes back.
SELECT i.ms_ticks,
       i.cpu_count,
       i.process_kernel_time_ms + i.process_user_time_ms,
       (SELECT COUNT(*)
          FROM sys.dm_os_waiting_tasks AS w
          JOIN sys.dm_exec_sessions AS s ON s.session_id = w.session_id
         WHERE s.is_user_process = 1
           AND w.wait_type NOT IN (N'WAITFOR', N'SP_SERVER_DIAGNOSTICS_SLEEP', N'BROKER_RECEIVE_WAITFOR',
                                   N'CXCONSUMER', N'XE_LIVE_TARGET_TVF')),
       COALESCE((SELECT MAX(p.cntr_value)
          FROM sys.dm_os_performance_counters AS p
         WHERE p.counter_name = N'Batch Requests/sec' AND p.object_name LIKE N'%:SQL Statistics%'), 0)
  FROM sys.dm_os_sys_info AS i;
