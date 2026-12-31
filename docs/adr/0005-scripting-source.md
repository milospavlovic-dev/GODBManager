# ADR-0005: Skriptovanje objekata kao u SSMS-u

**Status:** prihvaćeno · 2026-12-24 (predlog od 2026-12-22)

## Kontekst
SSMS skriptuje preko SMO (.NET), koji nam nije dostupan. Moramo sami generisati DDL iz kataloških pogleda (`sys.tables`, `sys.columns`, `sys.indexes`, `sys.foreign_keys`, `sys.sql_modules` ...).

## Odluka
Script As se ponaša kao u SSMS-u: isti meni, iste opcije i isti izlaz.
- **Moduli** (procedure, view-ovi, funkcije, trigeri): `sys.sql_modules.definition` (originalni tekst) + `SET ANSI_NULLS` / `SET QUOTED_IDENTIFIER` zaglavlje, kao SSMS.
- **Tabele:** sopstveni generator u Go-u (`internal/engine/mssql/script.go`, jer je DDL specifičan za SQL Server): kolone, tipovi, identity, computed, default, PK/UK/FK/CHECK, indeksi, a kasnije particionisanje i kompresija.
- **Opcije skriptovanja:** iste kao SSMS *Tools > Options > SQL Server Object Explorer > Scripting*, sa istim podrazumevanim vrednostima (npr. uključeno skriptovanje indeksa, triggera i FK-ova; `USE [db]` na vrhu; zaglavlje sa opisom).
- **Faze:** F1b skriptuje CREATE (tabele, view-ovi, procedure, funkcije) sa podrazumevanim SSMS opcijama. F2 donosi ceo Script As meni (ALTER, DROP, DROP And CREATE, SELECT, INSERT, UPDATE, DELETE) i dijalog sa opcijama.
- **Provera:** golden testovi. Skripta iz GODBManager-a se poredi sa SSMS izlazom za iste objekte iz AdventureWorks2022 i WideWorldImporters. Pored toga, skripta se primeni na praznu bazu i katalog se uporedi sa originalom.

## Dopuna 2026-12-25: ceo Script As meni
- Koje vrste skripti čvor nudi određuje engine (`Node.Scripts`), a UI ih samo prikazuje. Sistemski objekti nude samo CREATE (osim tabela), SELECT i EXECUTE.
- INSERT, UPDATE, DELETE i SELECT za funkcije koriste SSMS oznake `<ime, tip,>`. Nepopunjena oznaka je sintaksna greška, pa nedovršen UPDATE ili DELETE ne može da se izvrši. Preskaču se identity, computed, rowversion i GENERATED ALWAYS kolone.
- **Ime iz kataloga:** `sys.sql_modules` posle `sp_rename` čuva staro ime. Skripta zato uvek nosi stvarno ime objekta, inače bi ALTER promenio neki drugi objekat.
- **Indeksirani view:** `ALTER VIEW` briše njegove indekse, pa ih ALTER skripta ponovo kreira.
- **DROP TABLE:** temporal tabeli se prvo isključuje verzionisanje, a history tabela ostaje. Strani ključevi drugih tabela koji blokiraju DROP navode se u komentaru i ne brišu se sami.
- Kao u SSMS-u sa podrazumevanim opcijama, DROP And CREATE ne vraća podatke ni dozvole (GRANT) nad objektom.

## Posledice
+ DBA dobija isti izlaz kao u SSMS-u, pa skripte iz oba alata mogu da se porede i kombinuju.
− Verno skriptovanje svih opcija je veliki posao (ROADMAP, Rizici). Kreće se od čestih slučajeva.
