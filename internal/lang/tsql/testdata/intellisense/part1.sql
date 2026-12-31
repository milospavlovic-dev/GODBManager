-- Cases for IntelliSense (ADR-0008). A case begins with "-- case:". The
-- cursor is at the bar. Directives:
--   first:  the first suggestions, in this order
--   expect: suggestions that must be in the list
--   not:    suggestions that must not be in the list
--   none:   the list must be empty
--   soft:   Enter must not take a suggestion
-- Every reported "it did not offer X here" becomes a new case.

-- case: columns after an alias, before FROM is reached (P6)
-- first: BusinessEntityID, NationalIDNumber, Group
SELECT e.| FROM HumanResources.Employee e

-- case: columns without an alias
-- expect: NationalIDNumber, e
SELECT | FROM HumanResources.Employee e

-- case: a keyword right after the unfinished name on the next line
-- first: SalesOrderID
SELECT o.|
FROM Sales.SalesOrderHeader o
WHERE o.CustomerID = 1

-- case: columns through AS
-- first: CustomerID
SELECT * FROM Sales.SalesOrderHeader AS soh WHERE soh.cust|

-- case: camel humps
-- first: CustomerID
SELECT * FROM Sales.SalesOrderHeader AS soh WHERE soh.cusid|

-- case: camel humps for tables
-- first: Sales.SalesOrderHeader
SELECT * FROM soh|

-- case: a column in two tables is qualified
-- expect: o.CustomerID, c.CustomerID, OrderDate, PersonID
-- not: CustomerID
SELECT cus| , o| , p| FROM Sales.SalesOrderHeader o JOIN Sales.Customer c ON c.CustomerID = o.CustomerID

-- case: tables of a schema
-- expect: SalesOrderHeader, Customer
-- not: Employee, uspGetOrders, ufnTotal
SELECT * FROM Sales.|

-- case: tables of a schema with a statement below
-- expect: SalesOrderHeader
SELECT * FROM Sales.|
WHERE 1 = 1

-- case: tables after FROM
-- expect: Sales.Customer, dbo.vOrders, Sales, AdventureWorks, dbo.ufnLines
-- not: dbo.uspGetOrders, dbo.ufnTotal
SELECT * FROM |

-- case: tables after a comma
-- expect: Sales.Customer
SELECT * FROM Sales.SalesOrderHeader o, |

-- case: join target
-- first: Sales.Customer
SELECT * FROM Sales.SalesOrderHeader o JOIN cust|

-- case: both sides of ON
-- first: CustomerID = o.CustomerID, CustomerID
SELECT * FROM Sales.SalesOrderHeader o JOIN Sales.Customer c ON c.|

-- case: other database
-- expect: Sales, dbo
SELECT * FROM Other.|

-- case: other database, schema
-- first: Invoice
SELECT * FROM Other.dbo.|

-- case: other database, default schema
-- first: Invoice
SELECT * FROM Other..|

-- case: columns of a table in another database (P9)
-- first: InvoiceID
SELECT i.| FROM Other.dbo.Invoice i

-- case: USE above changes the database
-- first: InvoiceID
USE Other
GO
SELECT i.| FROM dbo.Invoice i

-- case: USE below does not
-- none:
SELECT i.| FROM dbo.Invoice i
GO
USE Other

-- case: databases after USE
-- first: AdventureWorks, Other
USE |

-- case: procedures after EXEC
-- expect: dbo.uspGetOrders
-- not: dbo.vOrders, Sales.Customer
EXEC |

-- case: procedures of a schema
-- expect: uspGetOrders
-- not: ufnTotal, vOrders
EXEC dbo.|

-- case: system procedures
-- first: sp_help
EXEC sp_he|

-- case: procedure with a return value
-- expect: dbo.uspGetOrders
DECLARE @rc int
EXEC @rc = usp|

-- case: an error above does not matter (P2)
-- first: NationalIDNumber
SELEC * FORM x WHERE ((
SELECT 'a FROM b' WHERE )) = 5
SELECT e.nat| FROM HumanResources.Employee e

-- case: an open parenthesis below does not matter
-- first: NationalIDNumber
SELECT e.nat| FROM HumanResources.Employee e WHERE e.BusinessEntityID IN (
SELECT * FROM Sales.Customer c

-- case: the next statement is separate without a semicolon
-- not: OrderDate, o
SELECT * FROM Sales.SalesOrderHeader o
SELECT | FROM HumanResources.Employee e

-- case: an unfinished FROM above another statement
-- expect: Sales.Customer
SELECT * FROM |
SELECT * FROM Sales.SalesOrderHeader

-- case: subquery sees the outer query
-- first: CustomerID
SELECT * FROM Sales.Customer c WHERE EXISTS (SELECT 1 FROM Sales.SalesOrderHeader o WHERE o.CustomerID = c.|)

-- case: subquery puts its own columns first
-- first: OrderDate
SELECT * FROM Sales.Customer c WHERE EXISTS (SELECT 1 FROM Sales.SalesOrderHeader o WHERE ord|)

-- case: derived table does not see its neighbours
-- not: c, PersonID
SELECT * FROM Sales.Customer c JOIN (SELECT | FROM Sales.SalesOrderHeader o) d ON 1 = 1

-- case: APPLY sees the tables to the left
-- first: CustomerID
SELECT * FROM Sales.Customer c CROSS APPLY (SELECT TOP 1 * FROM Sales.SalesOrderHeader o WHERE o.CustomerID = c.|) x

-- case: inside a function
-- expect: OrderDate
SELECT COUNT(|) FROM Sales.SalesOrderHeader o

-- case: inside a function that is not closed
-- expect: OrderDate
SELECT COUNT(|
FROM Sales.SalesOrderHeader o

-- case: after TOP
-- expect: OrderDate
SELECT TOP (10) | FROM Sales.SalesOrderHeader o

-- case: after TOP without parentheses
-- expect: OrderDate
SELECT TOP 10 | FROM Sales.SalesOrderHeader o

-- case: WHERE
-- first: OrderDate
SELECT * FROM Sales.SalesOrderHeader o WHERE ord|

-- case: ORDER BY
-- first: OrderDate
SELECT * FROM Sales.SalesOrderHeader o ORDER BY ord|

-- case: columns of INSERT
-- first: all 2 columns, CustomerID, PersonID
-- not: SELECT
INSERT INTO Sales.Customer (|

-- case: second column of INSERT
-- first: PersonID
INSERT INTO Sales.Customer (CustomerID, per|) VALUES (1, 2)

-- case: SELECT of INSERT does not see the target
-- not: PersonID
INSERT INTO Sales.Customer (CustomerID) SELECT | FROM Sales.SalesOrderHeader o

-- case: UPDATE SET
-- first: SalesOrderID, CustomerID, OrderDate
UPDATE Sales.SalesOrderHeader SET |

-- case: UPDATE through an alias
-- first: SalesOrderID, CustomerID, OrderDate
-- not: PersonID
UPDATE o SET | FROM Sales.SalesOrderHeader o JOIN Sales.Customer c ON c.CustomerID = o.CustomerID

-- case: second column of UPDATE
-- first: OrderDate
UPDATE Sales.SalesOrderHeader SET CustomerID = 1, ord|

-- case: value of UPDATE
-- expect: CustomerID
UPDATE Sales.SalesOrderHeader SET CustomerID = |

-- case: DELETE through an alias
-- first: PersonID
DELETE c FROM Sales.Customer c WHERE c.per|

-- case: MERGE
-- first: PersonID
MERGE Sales.Customer AS t USING Sales.SalesOrderHeader AS s ON t.CustomerID = s.CustomerID
WHEN MATCHED THEN UPDATE SET t.PersonID = s.SalesOrderID
WHEN NOT MATCHED THEN INSERT (CustomerID, per|

-- case: OUTPUT inserted
-- first: CustomerID
INSERT INTO Sales.Customer (PersonID) OUTPUT inserted.| VALUES (1)

-- case: trigger tables
-- first: CustomerID
CREATE TRIGGER t ON Sales.Customer AFTER INSERT, UPDATE AS
BEGIN
  SELECT i.| FROM inserted i
END

-- case: names that need brackets
-- first: Group
SELECT e.gr| FROM HumanResources.Employee e

-- case: a name begun with a bracket
-- first: Customer
SELECT * FROM Sales.[Cu|
WHERE [x] = 1

-- case: columns of a system view
-- first: name, object_id
SELECT t.| FROM sys.tables t

-- case: system views
-- expect: tables
SELECT * FROM sys.|

-- case: qualified by the table name
-- first: CustomerID
SELECT Customer.| FROM Sales.Customer

-- case: qualified by schema and table
-- first: CustomerID
SELECT Sales.Customer.| FROM Sales.Customer

-- case: scalar functions of a schema
-- first: ufnTotal
-- not: vOrders
SELECT dbo.| FROM Sales.Customer c

-- case: synonym
-- first: CustomerID
SELECT s.| FROM dbo.Clients s

-- case: table function
-- first: LineNumber
SELECT f.| FROM dbo.ufnLines(1, 2) AS f

-- case: a CTE hides a table with the same name
-- first: a
-- not: CustomerID
WITH Customer AS (SELECT 1 AS a) SELECT c.| FROM Customer c

-- case: inside a CTE
-- first: CustomerID
WITH x AS (SELECT c.| FROM Sales.Customer c) SELECT * FROM x

-- case: a new alias is not disturbed
-- soft:
SELECT * FROM Sales.SalesOrderHeader o|

-- case: after AS nothing
-- none:
SELECT CustomerID AS cus| FROM Sales.Customer

-- case: a new statement on its own line
-- first: SELECT
SELECT * FROM Sales.Customer
sel|

-- case: statement keywords
-- first: SELECT
s|

-- case: keywords after a table
-- first: WHERE
SELECT * FROM Sales.Customer c wh|

-- case: in a comment
-- none:
SELECT 1 -- sel|

-- case: in a string
-- none:
SELECT 'sel|'

-- case: after a comment that is closed
-- first: SELECT
/* x */ sel|

-- case: in a number
-- none:
SELECT 12|

-- case: types in DECLARE
-- first: NVARCHAR
DECLARE @x nv|

-- case: types in CREATE TABLE
-- first: INT
CREATE TABLE dbo.T (a in|)

-- case: a column name in CREATE TABLE
-- none:
CREATE TABLE dbo.T (a int, se|)

-- case: types in CAST
-- first: DATE, DATETIME
SELECT CAST(OrderDate AS dat|) FROM Sales.SalesOrderHeader

-- case: index columns
-- first: CustomerID, PersonID
CREATE INDEX ix ON Sales.Customer (|)

-- case: foreign key columns
-- first: CustomerID
ALTER TABLE Sales.SalesOrderHeader ADD CONSTRAINT fk FOREIGN KEY (CustomerID) REFERENCES Sales.Customer (|)

-- case: drop table
-- expect: Sales.Customer
DROP TABLE |

-- case: drop if exists
-- expect: Sales.Customer
DROP TABLE IF EXISTS |

-- case: drop procedure
-- expect: dbo.uspGetOrders
-- not: Sales.Customer
DROP PROCEDURE |

-- case: drop column
-- first: PersonID
ALTER TABLE Sales.Customer DROP COLUMN per|

-- case: table hints
-- first: NOLOCK
SELECT * FROM Sales.Customer WITH (nol|)

-- case: date parts
-- first: year
SELECT DATEADD(ye|, 1, OrderDate) FROM Sales.SalesOrderHeader

-- case: globals
-- first: @@ROWCOUNT
SELECT @@rowc|

-- case: inside a procedure
-- first: CustomerID
CREATE OR ALTER PROCEDURE dbo.p @a int AS
BEGIN
  IF @a = 1
    SELECT c.| FROM Sales.Customer c
  ELSE
    SELECT 2
END

-- case: CASE in a list
-- first: OrderDate
SELECT CASE WHEN o.CustomerID = 1 THEN 2 ELSE ord| END FROM Sales.SalesOrderHeader o

-- case: window
-- first: OrderDate
SELECT ROW_NUMBER() OVER (PARTITION BY ord| ORDER BY CustomerID) FROM Sales.SalesOrderHeader o

-- case: second query of UNION
-- expect: NationalIDNumber
-- not: OrderDate
SELECT OrderDate FROM Sales.SalesOrderHeader UNION ALL SELECT | FROM HumanResources.Employee

-- case: table hints do not end the FROM
-- first: CustomerID
SELECT c.| FROM Sales.SalesOrderHeader o WITH (NOLOCK) LEFT JOIN Sales.Customer c WITH (NOLOCK) ON 1 = 1

-- case: nested joins
-- first: PersonID
SELECT c.per| FROM Sales.SalesOrderHeader o LEFT JOIN (Sales.Customer c JOIN HumanResources.Employee e ON 1 = 1) ON 1 = 1

-- case: temporary table is not from the catalog
-- none:
SELECT t.| FROM #Customer t

-- case: an alias wins over a schema
-- first: CustomerID
SELECT dbo.| FROM Sales.Customer dbo
