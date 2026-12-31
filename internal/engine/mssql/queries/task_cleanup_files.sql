    -- The full and differential backups that can still be restored from.
    TRUNCATE TABLE #godbm_good;
    INSERT #godbm_good (type, started, finished, uuid, base)
    SELECT s.type, s.backup_start_date, s.backup_finish_date, s.backup_set_uuid, s.differential_base_guid
      FROM msdb.dbo.backupset AS s
     WHERE s.database_name = @db AND s.server_name = @@SERVERNAME
       AND s.type IN ('D', 'I') AND s.is_copy_only = 0 AND s.is_damaged = 0
       AND EXISTS (SELECT 1 FROM msdb.dbo.backupmediafamily AS m WHERE m.media_set_id = s.media_set_id)
       AND NOT EXISTS (SELECT 1 FROM msdb.dbo.backupmediafamily AS m
                        OUTER APPLY sys.dm_os_file_exists(m.physical_device_name) AS f
                        WHERE m.media_set_id = s.media_set_id
                          AND (m.device_type NOT IN (2, 102) OR COALESCE(f.file_exists, 0) = 0
                            -- a later backup has overwritten the file
                            OR EXISTS (SELECT 1 FROM msdb.dbo.backupmediafamily AS o
                                         JOIN msdb.dbo.backupset AS k ON k.media_set_id = o.media_set_id
                                        WHERE o.physical_device_name = m.physical_device_name
                                          AND k.backup_set_id > s.backup_set_id AND k.position <= s.position)));
    SELECT @error = @@ERROR, @n = 0, @base = NULL, @logbase = NULL;
    TRUNCATE TABLE #godbm_files;
    -- The last full backup before @cutoff. It and all that is newer stay.
    SELECT TOP (1) @base = started FROM #godbm_good WHERE type = 'D' AND finished < @cutoff ORDER BY started DESC;
    -- Log backups are needed from the last full or differential backup before
    -- @logcutoff on: without the first ones the later ones are of no use.
    IF @logcutoff IS NULL
        SET @logbase = @base;
    ELSE
        SELECT TOP (1) @logbase = g.started
          FROM #godbm_good AS g
         WHERE g.finished < @logcutoff
           AND (g.type = 'D' OR EXISTS (SELECT 1 FROM #godbm_good AS b WHERE b.type = 'D' AND b.uuid = g.base))
         ORDER BY g.started DESC;
    IF @cutoff IS NOT NULL AND @base IS NULL
    BEGIN
        SET @age = DATEDIFF(day, @cutoff, GETDATE());
        RAISERROR(N'%s: no full or differential files to delete, no full backup is older than %d days', 0, 1, @db, @age) WITH NOWAIT;
    END;
    IF @base IS NOT NULL
    BEGIN
        SET @text = CONVERT(nvarchar(19), @base, 120);
        RAISERROR(N'%s: the full backup of %s and all newer full and differential backups stay', 0, 1, @db, @text) WITH NOWAIT;
    END;
    IF @logbase IS NOT NULL
    BEGIN
        SET @text = CONVERT(nvarchar(19), @logbase, 120);
        RAISERROR(N'%s: log backups since the backup of %s stay', 0, 1, @db, @text) WITH NOWAIT;
    END
    ELSE IF @logcutoff IS NOT NULL
    BEGIN
        SET @age = DATEDIFF(hour, @logcutoff, GETDATE());
        RAISERROR(N'%s: no log files to delete, no full or differential backup is older than %d hours', 0, 1, @db, @age) WITH NOWAIT;
    END;
    IF @base < COALESCE(@keep, '99991231') SET @keep = @base;
    IF @logbase < COALESCE(@keep, '99991231') SET @keep = @logbase;
    -- A differential backup is of no use without its full one.
    SELECT @oldest = MIN(b.started)
      FROM #godbm_good AS g JOIN #godbm_good AS b ON b.type = 'D' AND b.uuid = g.base
     WHERE g.started >= @logbase;
    IF @oldest < COALESCE(@keep, '99991231') SET @keep = @oldest;
    -- Nothing is older than 1900, so without a base nothing goes.
    SELECT @base = COALESCE(@base, '19000101'), @logbase = COALESCE(@logbase, '19000101');
    INSERT #godbm_files (name)
    SELECT m.physical_device_name
      FROM msdb.dbo.backupset AS s
      JOIN msdb.dbo.backupmediafamily AS m ON m.media_set_id = s.media_set_id
     CROSS APPLY sys.dm_os_file_exists(m.physical_device_name) AS f
     WHERE s.database_name = @db AND s.server_name = @@SERVERNAME
       AND s.is_copy_only = 0 AND s.backup_finish_date < CASE s.type WHEN 'L' THEN @logbase ELSE @base END
       AND m.device_type IN (2, 102) AND f.file_exists = 1
       AND LEFT(m.physical_device_name, LEN(@folder)) = @folder
       -- A file that also has a backup that stays, of any database, stays.
       AND NOT EXISTS (SELECT 1 FROM msdb.dbo.backupmediafamily AS o
                         JOIN msdb.dbo.backupset AS k ON k.media_set_id = o.media_set_id
                        WHERE o.physical_device_name = m.physical_device_name
                          AND (k.database_name <> @db OR k.server_name <> @@SERVERNAME OR k.is_copy_only = 1
                            OR k.backup_finish_date >= CASE k.type WHEN 'L' THEN @logbase ELSE @base END))
     GROUP BY m.physical_device_name
     ORDER BY MIN(s.backup_finish_date), m.physical_device_name;
    IF @@ERROR <> 0 SET @error = 50000;
    WHILE 1 = 1
    BEGIN
        SELECT TOP (1) @n = id, @file = name FROM #godbm_files WHERE id > @n ORDER BY id;
        IF @@ROWCOUNT = 0 BREAK;
        IF @dry = 1
        BEGIN
            RAISERROR(N'%s: would delete %s', 0, 1, @db, @file) WITH NOWAIT;
            SET @files += 1;
            CONTINUE;
        END;
        EXEC master.dbo.xp_delete_file 0, @file; -- it deletes only backup files
        IF EXISTS (SELECT 1 FROM sys.dm_os_file_exists(@file) WHERE file_exists = 1)
        BEGIN
            RAISERROR(N'%s: could not delete %s', 16, 1, @db, @file) WITH NOWAIT;
            SET @error = 50000;
        END
        ELSE
        BEGIN
            RAISERROR(N'%s: deleted %s', 0, 1, @db, @file) WITH NOWAIT;
            SET @files += 1;
        END;
    END;
    -- A file is found again only through its history, so that of the files that
    -- are still there stays too.
    SELECT @oldest = MIN(s.backup_finish_date)
      FROM msdb.dbo.backupset AS s
      JOIN msdb.dbo.backupmediafamily AS m ON m.media_set_id = s.media_set_id
     CROSS APPLY sys.dm_os_file_exists(m.physical_device_name) AS f
     WHERE s.database_name = @db AND s.server_name = @@SERVERNAME AND s.is_copy_only = 0
       AND m.device_type IN (2, 102) AND f.file_exists = 1
       AND LEFT(m.physical_device_name, LEN(@folder)) = @folder
       AND (@dry = 0 OR m.physical_device_name NOT IN (SELECT name FROM #godbm_files)) -- they would be gone
       -- A later backup may have overwritten the file.
       AND NOT EXISTS (SELECT 1 FROM msdb.dbo.backupmediafamily AS o
                         JOIN msdb.dbo.backupset AS k ON k.media_set_id = o.media_set_id
                        WHERE o.physical_device_name = m.physical_device_name
                          AND k.backup_set_id > s.backup_set_id AND k.position <= s.position);
    IF @oldest < COALESCE(@keep, '99991231') SET @keep = @oldest;
