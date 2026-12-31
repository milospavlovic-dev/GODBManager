-- Each database that can be backed up, with its last backups. msdb also has
-- backups made on other servers (a restore brings them) and those of an older
-- database with the same name: they do not count. Neither do copy-only ones.
SELECT d.name, d.recovery_model_desc,
       COALESCE(CONVERT(varchar(16), MAX(CASE WHEN b.type = 'D' THEN b.backup_finish_date END), 120), ''),
       COALESCE(CONVERT(varchar(16), MAX(CASE WHEN b.type = 'I' THEN b.backup_finish_date END), 120), ''),
       COALESCE(CONVERT(varchar(16), MAX(CASE WHEN b.type = 'L' THEN b.backup_finish_date END), 120), '')
  FROM sys.databases AS d
  LEFT JOIN msdb.dbo.backupset AS b
    ON b.database_name = d.name AND b.server_name = @@SERVERNAME AND b.is_copy_only = 0
   AND b.backup_finish_date >= d.create_date
 WHERE d.source_database_id IS NULL AND d.name <> N'tempdb'
 GROUP BY d.name, d.recovery_model_desc
 ORDER BY d.name;
