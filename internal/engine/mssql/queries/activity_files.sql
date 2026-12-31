-- Activity Monitor: I/O of every database file since the start of the server.
-- Hidden databases (model_msdb) have no rows in sys.master_files.
SELECT v.file_id, COALESCE(DB_NAME(v.database_id), N''), COALESCE(f.name, N''), COALESCE(f.physical_name, N''),
       CASE WHEN COALESCE(f.type, CASE WHEN v.file_id = 2 THEN 1 END) = 1 THEN 1 ELSE 0 END, v.size_on_disk_bytes,
       v.num_of_reads, v.num_of_bytes_read, v.io_stall_read_ms,
       v.num_of_writes, v.num_of_bytes_written, v.io_stall_write_ms
  FROM sys.dm_io_virtual_file_stats(NULL, NULL) AS v
  LEFT JOIN sys.master_files AS f ON f.database_id = v.database_id AND f.file_id = v.file_id
 ORDER BY 2, v.file_id;
