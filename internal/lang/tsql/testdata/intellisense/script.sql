Names that the script itself defines. The current database is AdventureWorks.

-- case: variables after @
-- first: @City, @CustomerID
-- not: @Rows
DECLARE @CustomerID int = 1, @City nvarchar(30)
DECLARE @Rows TABLE (a int)
SELECT * FROM Sales.Customer WHERE CustomerID = @c|

-- case: a lone at sign lists all of them
-- expect: @a, @b
-- not: @later
DECLARE @a int, @b dbo.Flag
SELECT @|
DECLARE @later int

-- case: a variable ends with its batch
-- none:
DECLARE @a int
GO
SELECT @|

-- case: a new variable has no suggestions
-- none:
DECLARE @a int
DECLARE @b int, @|

-- case: the type of the second variable
-- first: INT
DECLARE @a int, @b in|

-- case: the type after AS
-- first: NVARCHAR
DECLARE @a AS nv|

-- case: a variable is not visible in its own value
-- first: @a
-- not: @b
DECLARE @a int = 1, @b int = @|

-- case: a value with CASE and commas
-- expect: @a, @b, @c
DECLARE @a int = CASE WHEN 1 = 1 THEN 2 ELSE 3 END, @b int = COALESCE(1, 2), @c varchar(max) = 'x'
SELECT @|

-- case: statement after a declaration without semicolon
-- first: @a
DECLARE @a int
SET @|

-- case: FETCH INTO takes scalars
-- first: @id, @name
-- not: @t
DECLARE @id int, @name sysname, @t TABLE (a int)
FETCH NEXT FROM c INTO @|

-- case: EXEC result
-- first: @rc
DECLARE @rc int
EXEC @|

-- case: argument of a procedure
-- first: @rc
DECLARE @rc int
EXEC dbo.uspGetOrders @r|

-- case: parameters of a procedure
-- expect: @from, @to, @out, @local
CREATE OR ALTER PROCEDURE dbo.p @from date, @to date = NULL, @out int = 0 OUTPUT
AS
BEGIN
  DECLARE @local int
  SELECT * FROM Sales.SalesOrderHeader WHERE OrderDate > @|

-- case: parameters in parentheses
-- expect: @from, @to
CREATE PROC p (@from date, @to decimal(10, 2) = 1.5) WITH RECOMPILE AS SELECT @|

-- case: parameter type
-- first: INT
CREATE PROC p @a int, @b in|

-- case: a new parameter
-- none:
CREATE FUNCTION f (@|

-- case: function with a table variable
-- first: all 2 columns, CustomerID, Total
CREATE FUNCTION dbo.f (@id int) RETURNS @r TABLE (CustomerID int PRIMARY KEY, Total money) AS
BEGIN
  INSERT INTO @r (|

-- case: function parameters
-- first: @id
-- not: @r
CREATE FUNCTION dbo.f (@id int) RETURNS @r TABLE (CustomerID int) AS
BEGIN
  INSERT INTO @r SELECT @|

-- case: table variable in FROM
-- first: @orders
-- not: @n
DECLARE @orders TABLE (OrderID int), @n int
SELECT * FROM @|

-- case: table variable by its letters
-- first: @orders
DECLARE @orders TABLE (OrderID int)
SELECT * FROM ord|

-- case: columns of a table variable
-- first: OrderID, Order Total, Computed
-- not: CONSTRAINT, PRIMARY, CHECK
DECLARE @o TABLE (OrderID int IDENTITY(1, 1) NOT NULL, [Order Total] decimal(10, 2), Computed AS OrderID * 2, CHECK (OrderID > 0), PRIMARY KEY (OrderID))
SELECT x.| FROM @o AS x

-- case: columns of a table variable without alias
-- first: Total
DECLARE @o TABLE (OrderID int, Total money)
SELECT tot| FROM @o

-- case: UPDATE of a table variable
-- first: OrderID, Total
DECLARE @o TABLE (OrderID int, Total money)
UPDATE @o SET |

-- case: OUTPUT INTO a table variable
-- first: ID
DECLARE @o TABLE (ID int)
UPDATE Sales.Customer SET PersonID = 1 OUTPUT inserted.CustomerID INTO @o (|

-- case: temporary table in FROM
-- first: #orders
SELECT * FROM #o|
WHERE 1 = 1
GO
CREATE TABLE #orders (OrderID int, Total money)

-- case: temporary table through GO
-- first: OrderID, Total
CREATE TABLE #orders (
  OrderID int NOT NULL,
  Total money,
  CONSTRAINT pk PRIMARY KEY (OrderID)
)
GO
SELECT o.| FROM #orders o

-- case: temporary table name as qualifier
-- first: OrderID
CREATE TABLE #orders (OrderID int)
SELECT #orders.| FROM #orders

-- case: temporary table of tempdb
-- first: OrderID
CREATE TABLE tempdb..#orders (OrderID int)
SELECT o.| FROM tempdb.dbo.#orders o

-- case: DROP TABLE of a temporary table
-- first: #orders
CREATE TABLE #orders (OrderID int)
DROP TABLE IF EXISTS #|

-- case: a new temporary table
-- none:
CREATE TABLE #a (x int)
CREATE TABLE #|

-- case: the last definition counts
-- first: b
-- not: a, c
CREATE TABLE #t (a int)
GO
DROP TABLE #t
CREATE TABLE #t (b int)
GO
SELECT x.| FROM #t x
GO
CREATE TABLE #t (c int)

-- case: ALTER TABLE ADD
-- first: a, b, c
-- not: d
CREATE TABLE #t (a int)
ALTER TABLE #t ADD b int NULL, c varchar(10)
SELECT x.| FROM #t x
ALTER TABLE #t ADD d int

-- case: INSERT into a temporary table
-- first: all 2 columns, a, b
CREATE TABLE #t (a int, b int)
INSERT INTO #t (|

-- case: index of a temporary table
-- first: a, b
CREATE TABLE #t (a int, b int)
CREATE INDEX ix ON #t (|

-- case: SELECT INTO with a star
-- first: SalesOrderID, CustomerID, OrderDate, n
SELECT o.*, COUNT(*) OVER () AS n INTO #t FROM Sales.SalesOrderHeader o JOIN Sales.Customer c ON c.CustomerID = o.CustomerID
GO
SELECT t.| FROM #t t

-- case: SELECT INTO with names
-- first: CustomerID, Person, Year No, total, last
SELECT DISTINCT TOP (10) PERCENT o.CustomerID, c.PersonID AS Person, YEAR(o.OrderDate) [Year No], total = SUM(1), MAX(o.OrderDate) 'last'
INTO #t
FROM Sales.SalesOrderHeader o JOIN Sales.Customer c ON c.CustomerID = o.CustomerID
GROUP BY o.CustomerID
SELECT t.| FROM #t t

-- case: SELECT INTO from another database
-- first: InvoiceID, Total
USE Other
GO
SELECT * INTO #t FROM dbo.Invoice
GO
USE AdventureWorks
GO
SELECT t.| FROM #t t

-- case: SELECT INTO from a temporary table of the same name
-- first: a, b
CREATE TABLE #t (a int, b int)
SELECT * INTO #u FROM #t
SELECT x.| FROM #u x

-- case: SELECT INTO inside IF and UNION
-- first: a
-- not: b
IF 1 = 1
BEGIN
  SELECT 1 AS a INTO #t UNION ALL SELECT 2 AS b
END
SELECT x.| FROM #t x

-- case: a table that makes itself
-- none:
SELECT * INTO #t FROM #t
SELECT x.| FROM #t x

-- case: common table expression in FROM
-- first: big
WITH big AS (SELECT CustomerID FROM Sales.Customer)
SELECT * FROM b|

-- case: nothing typed after FROM
-- first: big
-- expect: Sales.Customer
WITH big AS (SELECT CustomerID FROM Sales.Customer)
SELECT * FROM |

-- case: columns of a common table expression
-- first: CustomerID, n
WITH big AS (SELECT CustomerID, COUNT(*) AS n FROM Sales.Customer GROUP BY CustomerID)
SELECT b.| FROM big b

-- case: column list of a common table expression
-- first: id, cnt
-- not: CustomerID
WITH big (id, cnt) AS (SELECT CustomerID, COUNT(*) FROM Sales.Customer GROUP BY CustomerID)
SELECT b.| FROM big b

-- case: one expression reads another
-- first: CustomerID, twice
WITH a AS (SELECT CustomerID FROM Sales.Customer), b AS (SELECT a.*, CustomerID * 2 AS twice FROM a)
SELECT x.| FROM b x

-- case: an expression sees only those before it
-- first: a
-- not: c
WITH a AS (SELECT 1 AS x), b AS (SELECT * FROM |), c AS (SELECT 2 AS y)
SELECT * FROM b

-- case: recursive expression
-- first: BusinessEntityID, level
WITH r AS (
  SELECT BusinessEntityID, 0 AS level FROM HumanResources.Employee
  UNION ALL
  SELECT e.BusinessEntityID, r.| FROM HumanResources.Employee e JOIN r ON 1 = 1
)
SELECT * FROM r

-- case: an expression ends with its statement
-- not: big
-- expect: Sales.Customer
WITH big AS (SELECT CustomerID FROM Sales.Customer)
SELECT * FROM big
SELECT * FROM |

-- case: UNION of an expression
-- first: big
WITH big AS (SELECT 1 AS a)
SELECT * FROM big UNION ALL
SELECT * FROM |

-- case: INSERT from an expression
-- first: big
WITH big AS (SELECT 1 AS a)
INSERT INTO Sales.Customer (CustomerID)
SELECT a FROM |

-- case: UPDATE of an expression
-- first: CustomerID, PersonID
WITH big AS (SELECT * FROM Sales.Customer)
UPDATE big SET |

-- case: columns of a derived table
-- first: CustomerID, n
SELECT d.| FROM (SELECT CustomerID, COUNT(*) n FROM Sales.SalesOrderHeader GROUP BY CustomerID) d

-- case: columns of a derived table without alias
-- expect: total
-- not: OrderDate
SELECT | FROM (SELECT CustomerID, SUM(1) AS total FROM Sales.SalesOrderHeader GROUP BY CustomerID) AS d

-- case: nested derived tables
-- first: z
SELECT o.| FROM (SELECT i.y AS z FROM (SELECT CustomerID AS y FROM Sales.Customer) i) o

-- case: derived table with VALUES
-- first: id, name
SELECT v.| FROM (VALUES (1, 'a'), (2, 'b')) AS v (id, name)

-- case: APPLY with a query
-- first: last
SELECT x.| FROM Sales.Customer c CROSS APPLY (SELECT TOP 1 o.OrderDate AS last FROM Sales.SalesOrderHeader o WHERE o.CustomerID = c.CustomerID) x

-- case: MERGE with VALUES
-- first: id, person
MERGE Sales.Customer AS t USING (VALUES (1, 2)) AS s (id, person) ON s.| = t.CustomerID

-- case: OPENJSON with columns
-- first: id, name
SELECT j.| FROM OPENJSON(@x) WITH (id int '$.id', name nvarchar(50) '$.name') AS j

-- case: STRING_SPLIT
-- first: value
SELECT s.| FROM STRING_SPLIT('a,b', ',') s

-- case: old style hint is not a column list
-- first: CustomerID
SELECT c.| FROM Sales.Customer c (NOLOCK)

-- case: join of a temporary table by its key
-- first: o.CustomerID = c.CustomerID
SELECT * INTO #orders FROM Sales.SalesOrderHeader
SELECT * FROM Sales.Customer c JOIN #orders o ON |

-- case: an ambiguous column with a table variable
-- expect: @o.CustomerID, c.CustomerID
DECLARE @o TABLE (CustomerID int)
SELECT | FROM @o JOIN Sales.Customer c ON 1 = 1
