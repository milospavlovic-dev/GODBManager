-- JOIN suggestions from foreign keys. The format is described in part1.sql.
-- The database Shop has: Orders -> Customers, Orders -> Addresses twice,
-- Lines -> Orders, Shipments -> Lines on two columns, Staff -> Staff,
-- [Order Log] -> Orders; Notes, City and Country have no keys.

-- case: related tables come first after JOIN, in both directions
-- first: dbo.Addresses, dbo.Customers, dbo.Lines, dbo.Order Log, dbo.City
USE Shop
SELECT * FROM dbo.Orders o JOIN |

-- case: related tables of every table in the query
-- first: dbo.Addresses, dbo.Customers, dbo.Order Log, dbo.Shipments
USE Shop
SELECT * FROM dbo.Orders o JOIN dbo.Lines l ON l.OrderID = o.OrderID LEFT JOIN |

-- case: a related table wins among those that fit
-- first: dbo.Customers, dbo.City, dbo.Country
USE Shop
SELECT * FROM dbo.Orders o JOIN c|

-- case: related tables after the schema
-- first: Addresses, Customers, Lines
USE Shop
SELECT * FROM dbo.Orders o JOIN dbo.|

-- case: a table without keys gives the plain list
-- first: dbo.Addresses, dbo.City
USE Shop
SELECT * FROM dbo.Notes n JOIN |

-- case: the whole condition after ON
-- first: c.CustomerID = o.CustomerID
-- expect: c, o, c.CustomerID
USE Shop
SELECT * FROM dbo.Orders o JOIN dbo.Customers c ON |

-- case: the condition when the key is on the other side
-- first: o.CustomerID = c.CustomerID
USE Shop
SELECT * FROM dbo.Customers c JOIN dbo.Orders o ON |

-- case: two keys to the same table
-- first: a.AddressID = o.BillTo, a.AddressID = o.ShipTo
USE Shop
SELECT * FROM dbo.Orders o JOIN dbo.Addresses a ON |

-- case: a key of two columns
-- first: s.OrderID = l.OrderID AND s.LineNo = l.LineNo
USE Shop
SELECT * FROM dbo.Lines l JOIN dbo.Shipments s ON |

-- case: a table joined with itself, both ways
-- first: m.ManagerID = e.StaffID, m.StaffID = e.ManagerID
USE Shop
SELECT * FROM dbo.Staff e LEFT JOIN dbo.Staff m ON |

-- case: the third table, and what follows does not matter
-- first: l.OrderID = o.OrderID
-- not: c.CustomerID = o.CustomerID
USE Shop
SELECT * FROM dbo.Orders o JOIN dbo.Customers c ON c.CustomerID = o.CustomerID JOIN dbo.Lines l ON | WHERE o.OrderID = 1

-- case: a join in the middle
-- first: c.CustomerID = o.CustomerID
USE Shop
SELECT * FROM dbo.Orders o JOIN dbo.Customers c ON | JOIN dbo.Lines l ON l.OrderID = o.OrderID

-- case: after the alias
-- first: CustomerID = o.CustomerID, CustomerID
USE Shop
SELECT * FROM dbo.Orders o JOIN dbo.Customers c ON c.|

-- case: after the alias of the other table
-- first: CustomerID = c.CustomerID, OrderID
USE Shop
SELECT * FROM dbo.Orders o JOIN dbo.Customers c ON o.|

-- case: while the condition is typed
-- first: c.CustomerID = o.CustomerID
USE Shop
SELECT * FROM dbo.Orders o JOIN dbo.Customers c ON cust|

-- case: without aliases
-- first: Customers.CustomerID = Orders.CustomerID
USE Shop
SELECT * FROM dbo.Orders JOIN dbo.Customers ON |

-- case: no key, the primary key by its name
-- first: n.CustomerID = c.CustomerID
USE Shop
SELECT * FROM dbo.Customers c JOIN dbo.Notes n ON |

-- case: no key, Id and CountryId
-- first: k.Id = c.CountryId
-- not: k.Name = c.Name
USE Shop
SELECT * FROM dbo.City c JOIN dbo.Country k ON |

-- case: nothing in common is not guessed
-- not: s.Name = k.Name
-- expect: k, s, ShipmentID
USE Shop
SELECT * FROM dbo.Country k JOIN dbo.Shipments s ON |

-- case: in a subquery the tables around it do not count
-- first: a.AddressID = o.BillTo
USE Shop
SELECT * FROM dbo.Customers c WHERE EXISTS (SELECT 1 FROM dbo.Orders o JOIN dbo.Addresses a ON |)

-- case: MERGE
-- first: s.CustomerID = t.CustomerID
USE Shop
MERGE dbo.Orders AS t USING dbo.Customers AS s ON |

-- case: no condition after AND
-- not: c.CustomerID = o.CustomerID
-- expect: Name
USE Shop
SELECT * FROM dbo.Orders o JOIN dbo.Customers c ON c.CustomerID = o.CustomerID AND |

-- case: another database
-- first: c.CustomerID = o.CustomerID
SELECT * FROM Shop.dbo.Orders o JOIN Shop.dbo.Customers c ON |

-- case: related tables of another database
-- first: Addresses, Customers, Lines
SELECT * FROM Shop.dbo.Orders o JOIN Shop.dbo.|

-- case: objects after GRANT ON
-- expect: Sales.Customer, dbo.uspGetOrders
GRANT SELECT ON |
