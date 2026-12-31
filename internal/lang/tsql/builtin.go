package tsql

import "strings"

// builtinSignature returns the parameters and the result of a built-in
// function. A parameter in brackets is optional, "..." repeats the last one.
func builtinSignature(name string) (params []string, returns string, ok bool) {
	s, ok := builtinSignatures[strings.ToUpper(name)]
	if !ok {
		return nil, "", false
	}
	args, returns, _ := strings.Cut(s, "→")
	if args = strings.TrimSpace(args); args != "" {
		params = strings.Split(args, ", ")
	}
	return params, strings.TrimSpace(returns), true
}

// One function in each line: name, parameters, → type of the result.
var builtinSignatures = func() map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(`ABS numeric_expression → the type of the argument
ACOS float_expression → float
APP_NAME → nvarchar(128)
APPROX_COUNT_DISTINCT expression → bigint
ASCII character_expression → int
ASIN float_expression → float
ATAN float_expression → float
ATN2 float_expression, float_expression → float
AVG [ALL | DISTINCT] expression → numeric
CAST expression AS data_type → data_type
CEILING numeric_expression → the type of the argument
CHAR integer_expression → char(1)
CHARINDEX expression_to_find, expression_to_search, [start_location] → int
CHECKSUM * | expression, ... → int
CHECKSUM_AGG [ALL | DISTINCT] expression → int
CHOOSE index, value_1, [value_2], ... → the type with the highest precedence
COALESCE expression, ... → the type with the highest precedence
COL_LENGTH 'table', 'column' → smallint
COL_NAME table_id, column_id → nvarchar(128)
COMPRESS expression → varbinary(max)
CONCAT string_value_1, string_value_2, ... → string
CONCAT_WS separator, argument_1, argument_2, ... → string
CONTEXT_INFO → varbinary(128)
CONVERT data_type, expression, [style] → data_type
COS float_expression → float
COT float_expression → float
COUNT * | [ALL | DISTINCT] expression → int
COUNT_BIG * | [ALL | DISTINCT] expression → bigint
CUME_DIST → float
CURSOR_STATUS 'local' | 'global' | 'variable', 'cursor_name' → smallint
DATABASEPROPERTYEX database, property → sql_variant
DATALENGTH expression → int
DATEADD datepart, number, date → the type of date
DATEDIFF datepart, startdate, enddate → int
DATEDIFF_BIG datepart, startdate, enddate → bigint
DATEFROMPARTS year, month, day → date
DATENAME datepart, date → nvarchar
DATEPART datepart, date → int
DATETIME2FROMPARTS year, month, day, hour, minute, seconds, fractions, precision → datetime2(precision)
DATETIMEFROMPARTS year, month, day, hour, minute, seconds, milliseconds → datetime
DATETRUNC datepart, date → the type of date
DATE_BUCKET datepart, number, date, [origin] → the type of date
DAY date → int
DB_ID ['database_name'] → int
DB_NAME [database_id] → nvarchar(128)
DECOMPRESS expression → varbinary(max)
DEGREES numeric_expression → numeric
DENSE_RANK → bigint
DIFFERENCE character_expression, character_expression → int
EOMONTH start_date, [month_to_add] → date
ERROR_LINE → int
ERROR_MESSAGE → nvarchar(4000)
ERROR_NUMBER → int
ERROR_PROCEDURE → nvarchar(128)
ERROR_SEVERITY → int
ERROR_STATE → int
EXP float_expression → float
FILEGROUP_NAME filegroup_id → nvarchar(128)
FILE_NAME file_id → nvarchar(128)
FIRST_VALUE [scalar_expression] → the type of the argument
FLOOR numeric_expression → the type of the argument
FORMAT value, format, [culture] → nvarchar
FORMATMESSAGE msg_number | 'msg_string' | @msg_variable, [param_value], ... → nvarchar
GENERATE_SERIES start, stop, [step] → table (value)
GETDATE → datetime
GETUTCDATE → datetime
GREATEST expression_1, [expression_2], ... → the type with the highest precedence
GROUPING column_expression → tinyint
GROUPING_ID column_expression, ... → int
HASHBYTES 'MD2 | MD4 | MD5 | SHA | SHA1 | SHA2_256 | SHA2_512', input → varbinary(8000)
HAS_PERMS_BY_NAME securable, securable_class, permission, [sub-securable], [sub-securable_class] → int
HOST_NAME → nvarchar(128)
IIF boolean_expression, true_value, false_value → the type with the highest precedence
INDEX_COL 'table', index_id, key_id → nvarchar(128)
ISDATE expression → int
ISJSON expression, [json_type_constraint] → int
ISNULL check_expression, replacement_value → the type of check_expression
ISNUMERIC expression → int
IS_MEMBER 'group' | 'role' → int
IS_SRVROLEMEMBER 'role', ['login'] → int
JSON_MODIFY expression, path, new_value → nvarchar
JSON_QUERY expression, [path] → nvarchar(max)
JSON_VALUE expression, path → nvarchar(4000)
LAG scalar_expression, [offset], [default] → the type of scalar_expression
LAST_VALUE [scalar_expression] → the type of the argument
LEAD scalar_expression, [offset], [default] → the type of scalar_expression
LEAST expression_1, [expression_2], ... → the type with the highest precedence
LEFT character_expression, integer_expression → varchar | nvarchar
LEN string_expression → int
LOG float_expression, [base] → float
LOG10 float_expression → float
LOWER character_expression → varchar | nvarchar
LTRIM character_expression, [characters] → varchar | nvarchar
MAX [ALL | DISTINCT] expression → the type of the argument
MIN [ALL | DISTINCT] expression → the type of the argument
MONTH date → int
NCHAR integer_expression → nchar(1)
NEWID → uniqueidentifier
NEWSEQUENTIALID → uniqueidentifier
NTILE integer_expression → bigint
NULLIF expression, expression → the type of the first argument
OBJECTPROPERTY id, property → int
OBJECTPROPERTYEX id, property → sql_variant
OBJECT_DEFINITION object_id → nvarchar(max)
OBJECT_ID 'object_name', ['object_type'] → int
OBJECT_NAME object_id, [database_id] → sysname
OBJECT_SCHEMA_NAME object_id, [database_id] → sysname
OPENJSON jsonExpression, [path] → table (key, value, type)
ORIGINAL_LOGIN → sysname
PARSE string_value AS data_type [USING culture] → data_type
PATINDEX '%pattern%', expression → int
PERCENTILE_CONT numeric_literal → float
PERCENTILE_DISC numeric_literal → the type of the ORDER BY column
PERCENT_RANK → float
PERMISSIONS [objectid], ['column'] → int
PI → float
POWER float_expression, y → the type of the first argument
QUOTENAME 'character_string', ['quote_character'] → nvarchar(258)
RADIANS numeric_expression → numeric
RAND [seed] → float
RANK → bigint
REPLACE string_expression, string_pattern, string_replacement → varchar | nvarchar
REPLICATE string_expression, integer_expression → varchar | nvarchar
REVERSE string_expression → varchar | nvarchar
RIGHT character_expression, integer_expression → varchar | nvarchar
ROUND numeric_expression, length, [function] → numeric
ROW_NUMBER → bigint
RTRIM character_expression, [characters] → varchar | nvarchar
SCHEMA_ID ['schema_name'] → int
SCHEMA_NAME [schema_id] → sysname
SCOPE_IDENTITY → numeric(38,0)
SERVERPROPERTY 'property' → sql_variant
SESSIONPROPERTY 'option' → sql_variant
SESSION_CONTEXT N'key' → sql_variant
SIGN numeric_expression → the type of the argument
SIN float_expression → float
SOUNDEX character_expression → varchar
SPACE integer_expression → varchar
SQRT float_expression → float
SQUARE float_expression → float
STDEV [ALL | DISTINCT] expression → float
STDEVP [ALL | DISTINCT] expression → float
STR float_expression, [length], [decimal] → varchar
STRING_AGG expression, separator → varchar | nvarchar
STRING_ESCAPE text, type → nvarchar(max)
STRING_SPLIT string, separator, [enable_ordinal] → table (value, ordinal)
STUFF character_expression, start, length, replace_with → varchar | nvarchar
SUBSTRING expression, start, length → varchar | nvarchar | varbinary
SUM [ALL | DISTINCT] expression → numeric
SUSER_ID ['login'] → int
SUSER_NAME [server_user_id] → nvarchar(128)
SUSER_SNAME [server_user_sid] → nvarchar(128)
SWITCHOFFSET datetimeoffset_expression, timezoneoffset_expression → datetimeoffset
SYSDATETIME → datetime2(7)
SYSDATETIMEOFFSET → datetimeoffset(7)
SYSUTCDATETIME → datetime2(7)
TAN float_expression → float
TIMEFROMPARTS hour, minute, seconds, fractions, precision → time(precision)
TODATETIMEOFFSET datetime_expression, timezoneoffset_expression → datetimeoffset
TRANSLATE inputString, characters, translations → varchar | nvarchar
TRIM [LEADING | TRAILING | BOTH] [characters FROM] string → varchar | nvarchar
TRY_CAST expression AS data_type → data_type, or NULL
TRY_CONVERT data_type, expression, [style] → data_type, or NULL
TRY_PARSE string_value AS data_type [USING culture] → data_type, or NULL
TYPE_ID 'type_name' → int
TYPE_NAME type_id → sysname
UNICODE 'ncharacter_expression' → int
UPPER character_expression → varchar | nvarchar
USER_ID ['user'] → int
USER_NAME [id] → nvarchar(128)
VAR [ALL | DISTINCT] expression → float
VARP [ALL | DISTINCT] expression → float
XACT_STATE → smallint
YEAR date → int`, "\n") {
		name, sig, _ := strings.Cut(l, " ")
		m[name] = sig
	}
	return m
}()
