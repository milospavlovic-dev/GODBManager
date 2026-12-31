-- The backups of the database @p1 made on this server, one row for each file.
SELECT UPPER(CONVERT(varchar(36), s.backup_set_uuid)),
       CASE s.type WHEN 'D' THEN 'full' WHEN 'I' THEN 'diff' ELSE 'log' END,
       CONVERT(varchar(19), s.backup_start_date, 120), CONVERT(varchar(19), s.backup_finish_date, 120),
       s.is_copy_only, s.position, CONVERT(varchar(30), s.first_lsn), CONVERT(varchar(30), s.last_lsn),
       COALESCE(UPPER(CONVERT(varchar(36), s.differential_base_guid)), ''),
       COALESCE(UPPER(CONVERT(varchar(36), s.first_recovery_fork_guid)), ''), COALESCE(UPPER(CONVERT(varchar(36), s.last_recovery_fork_guid)), ''),
       COALESCE(CONVERT(varchar(30), s.fork_point_lsn), ''),
       COALESCE(s.has_backup_checksums, 0), CAST(COALESCE(s.software_major_version, 0) AS int), COALESCE(s.is_damaged, 0),
       CAST(m.device_type AS int), COALESCE(m.physical_device_name, N''),
       CAST(COALESCE(f.file_exists, 0) AS bit),
       CAST(CASE WHEN EXISTS (SELECT 1 FROM msdb.dbo.backupmediafamily AS o
                                JOIN msdb.dbo.backupset AS k ON k.media_set_id = o.media_set_id
                               WHERE o.physical_device_name = m.physical_device_name
                                 AND k.backup_set_id > s.backup_set_id AND k.position <= s.position) THEN 1 ELSE 0 END AS bit)
  FROM msdb.dbo.backupset AS s
  JOIN msdb.dbo.backupmediafamily AS m ON m.media_set_id = s.media_set_id AND m.mirror = 0
 OUTER APPLY sys.dm_os_file_exists(m.physical_device_name) AS f
 WHERE s.database_name = @p1 AND s.server_name = @@SERVERNAME AND s.type IN ('D', 'I', 'L')
   AND s.backup_finish_date IS NOT NULL
 ORDER BY s.backup_set_id DESC, m.family_sequence_number;
