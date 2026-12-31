# ADR-0007: DBA operacije (dijalog → skripta, pozadinski poslovi, bezbednost na produkciji)

**Status:** prihvaćeno · 2026-12-22 · stavku „Read-only režim“ iz §3 zamenjuje [ADR-0009](0009-permissions-from-sql-server.md) (bez read-only režima, prava samo iz SQL Server-a); audit log dopunjuje [ADR-0011](0011-audit-log-full-text.md)

## Kontekst
Alat koriste i DBA-i: backup/restore, indeksi, security, CHECKDB, Agent. Te operacije se razlikuju od običnog upita:
- **dugo traju** (backup od 500 GB, rebuild, CHECKDB), a web browser se zatvara, gubi mrežu ili ide u sleep;
- **opasne su** (restore preko postojeće baze, DROP LOGIN, kill, shrink);
- DBA **mora da vidi i sačuva tačan T-SQL**, za change management, ponavljanje na drugom serveru i Agent job.

## Odluka

### 1. Svaki dijalog je generator T-SQL-a
Nijedan DBA dijalog ne radi „magiju“ iza scene. Dijalog popunjava model, a backend od njega gradi skriptu. Na dnu svakog dijaloga stoje tri dugmeta (kao „Script“ u SSMS-u):
- **Run:** izvrši (kao pozadinski posao, ako je dugotrajno);
- **Script to new tab:** otvori skriptu u editoru;
- **Copy script**.

Pre izvršavanja destruktivne operacije uvek se prikazuje generisana skripta (preview).

Generatori su čiste funkcije u Go-u (`internal/engine/mssql/admin/`), npr. `BuildBackup(BackupOptions) (string, error)`, pa se lako testiraju golden testovima.

### 2. Pozadinski poslovi (`internal/jobs`)
Dugotrajne operacije ne vise na WebSocket konekciji browsera:
- Posao se pokreće na serveru aplikacije, dobija ID i ima **sopstvenu konekciju** ka bazi.
- Ako se browser zatvori, posao nastavlja. Posle ponovnog otvaranja korisnik vidi listu poslova i napredak.
- Napredak se čita iz `sys.dm_exec_requests.percent_complete` (backup, restore, DBCC, rollback, index rebuild) i iz `STATS = n` poruka.
- Postoji cancel. Za resumable rebuild postoji i pause/resume.
- Istorija poslova (ko, šta, kada, trajanje, rezultat, cela skripta) čuva se u store-u.
- Ograničenje broja istovremenih poslova po serveru je podesivo.
- ⚠ Ako se GODBManager restartuje usred posla, SQL Server nastavlja izvršavanje dok se konekcija ne prekine. Za zaista duge operacije predlaže se „Run as Agent job“ (F3), koji ne zavisi od našeg procesa.

### 3. Bezbednost na produkciji
- Konekcija ima **okruženje** (dev / test / prod) i boju. Prod je uočljiv u tabu, statusnoj traci i dijalozima.
- **Potvrda destruktivnih akcija** na prod konekcijama traži da se ukuca ime baze/objekta (kao GitHub „delete repo“). Važi za DROP, restore sa REPLACE, kill, shrink, failover, offline, disable login.
- **Read-only režim** konekcije: dozvoljeni su samo SELECT i metapodaci. Ostvaruje se kombinacijom `ApplicationIntent=ReadOnly`, a gde je moguće i transakcijom koja se vraća (rollback). Dodatno je preporučeno da DBA koristi nalog sa ograničenim pravima, jer naša provera nije zamena za prava u bazi.
- **Audit log aplikacije:** svaki izvršen upit i DBA akcija se beleže (korisnik, konekcija, server, skripta, vreme, rezultat). Log je append-only u data direktorijumu.

### 4. DBA upiti kao fajlovi, a ne stringovi u kodu
DMV i katalog upiti (fragmentacija, blokiranje, backup istorija...) žive kao `.sql` fajlovi u `internal/engine/mssql/queries/` i ugrađuju se preko `embed`:
- čitljivi su i testiraju se kao SQL;
- po potrebi postoje varijante po verziji (`backup_history.sql`, `backup_history.2016.sql`), a bira se prema `ServerInfo`;
- DBA može da ih otvori u editoru („Show query“) i nauči odakle podaci dolaze.

### 5. Vezu sa capabilities (ADR-0006)
Svaka DBA funkcija ima svoj capability, uslovljen verzijom, edicijom i pravima (npr. `admin.backup` traži `db_backupoperator` ili više; `monitor.activity` traži `VIEW SERVER STATE`). UI prikazuje samo ono što korisnik zaista može da izvrši. Opciono se prikazuje i zašto nešto nije dostupno („potrebno: VIEW SERVER STATE“).

## Posledice
+ DBA dobija transparentnost (uvek vidi T-SQL) i alat kome može da veruje na produkciji.
+ Dugotrajne operacije su otporne na probleme browsera.
+ Generatori i upiti se lako testiraju i proširuju.
− Pozadinski poslovi i audit log dodaju stanje na serveru aplikacije (data dir mora biti trajni volume u Docker-u).
