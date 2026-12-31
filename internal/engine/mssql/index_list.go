package mssql

import (
	"context"
	"strings"
)

// indexList is the query behind List Indexes. It reads only catalog views,
// so it needs no right beyond seeing the table, and runs on SQL Server 2008
// and later (no STRING_AGG).
const indexList = `USE {db}
GO
SELECT ISNULL(i.name, N'') AS [Index],
       i.type_desc AS [Type],
       CASE WHEN i.is_primary_key = 1 THEN 'Primary key' WHEN i.is_unique_constraint = 1 THEN 'Unique constraint'
            WHEN i.is_unique = 1 THEN 'Unique' ELSE '' END AS [Unique],
       ISNULL(STUFF((SELECT N', ' + c.name + CASE WHEN ic.is_descending_key = 1 THEN N' DESC' ELSE N'' END
                     FROM sys.index_columns AS ic
                     JOIN sys.columns AS c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
                     WHERE ic.object_id = i.object_id AND ic.index_id = i.index_id AND ic.key_ordinal > 0
                     ORDER BY ic.key_ordinal
                     FOR XML PATH(''), TYPE).value('.', 'nvarchar(max)'), 1, 2, N''), N'') AS [Key columns],
       ISNULL(STUFF((SELECT N', ' + c.name
                     FROM sys.index_columns AS ic
                     JOIN sys.columns AS c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
                     WHERE ic.object_id = i.object_id AND ic.index_id = i.index_id AND ic.is_included_column = 1
                     ORDER BY ic.index_column_id
                     FOR XML PATH(''), TYPE).value('.', 'nvarchar(max)'), 1, 2, N''), N'') AS [Included columns],
       ISNULL(i.filter_definition, N'') AS [Filter],
       p.[Rows],
       a.[Total MB],
       a.[Used MB],
       p.[Partitions],
       p.[Compression],
       i.fill_factor AS [Fill factor],
       CASE WHEN i.is_disabled = 1 THEN 'Yes' ELSE '' END AS [Disabled],
       STATS_DATE(i.object_id, i.index_id) AS [Statistics updated]
FROM sys.indexes AS i
OUTER APPLY (SELECT SUM(p.rows) AS [Rows], COUNT(*) AS [Partitions],
                    CASE WHEN MIN(p.data_compression_desc) = MAX(p.data_compression_desc) THEN MIN(p.data_compression_desc) ELSE N'(mixed)' END AS [Compression]
             FROM sys.partitions AS p
             WHERE p.object_id = i.object_id AND p.index_id = i.index_id) AS p
OUTER APPLY (SELECT CAST(SUM(u.total_pages) / 128.0 AS decimal(18, 2)) AS [Total MB], CAST(SUM(u.used_pages) / 128.0 AS decimal(18, 2)) AS [Used MB]
             FROM sys.partitions AS p
             JOIN sys.allocation_units AS u ON u.container_id = CASE WHEN u.type = 2 THEN p.partition_id ELSE p.hobt_id END
             WHERE p.object_id = i.object_id AND p.index_id = i.index_id) AS a
WHERE i.object_id = OBJECT_ID({name}) AND i.is_hypothetical = 0
ORDER BY i.index_id;
`

func (s *server) scriptIndexList(ctx context.Context, db string, id int64) (string, error) {
	rows, err := s.query(ctx, db, `
SELECT sc.name, o.name
FROM {db}.sys.all_objects AS o
JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
WHERE o.object_id = @p1`, id)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var schema, name string
	for rows.Next() {
		if err := rows.Scan(&schema, &name); err != nil {
			return "", serverError(err)
		}
	}
	if err := rows.Err(); err != nil {
		return "", serverError(err)
	}
	if name == "" {
		return "", errObjectGone
	}
	object := "N'" + strings.ReplaceAll(quoteName(schema)+"."+quoteName(name), "'", "''") + "'"
	return strings.NewReplacer("{db}", quoteName(db), "{name}", object).Replace(indexList), nil
}
