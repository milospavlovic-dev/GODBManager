# ADR-0010: Podrazumevane SET opcije sesije kao u SSMS-u

**Status:** prihvaćeno · 2026-12-24

## Kontekst
SET opcije sesije utiču na rezultate, na greške i na izbor plana:
- **Plan cache:** `set_options` je deo ključa plana (`sys.dm_exec_plan_attributes`). Sesija sa drugačijim opcijama dobija svoj plan, sa svojim parameter sniffing-om. Najpoznatiji slučaj je `ARITHABORT`: SSMS ga uključuje, a većina drajvera ne. Odatle „u aplikaciji je sporo, u SSMS-u brzo“.
- **Ispravnost:** DML nad tabelama sa filtriranim indeksima, indeksiranim view-ovima i indeksiranim computed kolonama, kao i XML metode, traže `ANSI_NULLS`, `ANSI_PADDING`, `ANSI_WARNINGS`, `ARITHABORT`, `CONCAT_NULL_YIELDS_NULL` i `QUOTED_IDENTIFIER` na `ON` i `NUMERIC_ROUNDABORT` na `OFF`. Inače naredba pada.
- **Očekivanja korisnika:** DBA poredi naš rezultat i plan sa onim što vidi u SSMS-u. Ako se ponašanje razlikuje zbog opcija koje nije sam postavio, alat gubi poverenje.

go-mssqldb ne postavlja sve opcije kao SSMS (posebno `ARITHABORT`). Ne oslanjamo se na podrazumevane vrednosti drajvera ni baze.

## Odluka

### 1. Eksplicitan SET blok za svaku konekciju taba
Odmah po otvaranju konekcije taba (ARCHITECTURE §3.3), pre prvog korisničkog batch-a, šalje se:
```sql
SET ANSI_NULLS ON;
SET ANSI_PADDING ON;
SET ANSI_WARNINGS ON;
SET ARITHABORT ON;
SET CONCAT_NULL_YIELDS_NULL ON;
SET QUOTED_IDENTIFIER ON;
SET NUMERIC_ROUNDABORT OFF;
SET ANSI_NULL_DFLT_ON ON;
SET CURSOR_CLOSE_ON_COMMIT OFF;
SET IMPLICIT_TRANSACTIONS OFF;
SET XACT_ABORT OFF;
SET TEXTSIZE 2147483647;
SET LOCK_TIMEOUT -1;
SET DEADLOCK_PRIORITY NORMAL;
SET TRANSACTION ISOLATION LEVEL READ COMMITTED;
```
Blok je `.sql` fajl u `internal/engine/mssql/queries/` (ADR-0007 §4), pa je vidljiv i može da se otvori u editoru.

### 2. Query options
- **Izvor istine je SSMS.** Podrazumevane vrednosti i raspored prate SSMS dijalog *Tools > Options > Query Execution > SQL Server* (General, Advanced, ANSI) i *Query Results* (npr. maksimalan broj znakova po koloni u gridu). Lista iz §1 se jednom proverava prema pravoj SSMS sesiji na WIN1101 (`sys.dm_exec_sessions` za njen SPID). Ako se razlikuje, ispravlja se lista, ne SSMS.
- U F2 dijalog Query options (FEATURES.md) menja ove vrednosti po tabu i kao korisnička podrazumevana podešavanja.
- **Profil „kao aplikacija“:** jednim klikom tab dobija opcije tipične za aplikacioni drajver (npr. `ARITHABORT OFF`). DBA tako reprodukuje plan koji aplikacija stvarno koristi, umesto da dobije drugi plan i zaključi da je upit brz.
- Statusna traka prikazuje oznaku kad tab ne koristi podrazumevane opcije.

### 3. Pool za Object Explorer i metapodatke
Deljeni pool koristi `sp_reset_connection` pri vraćanju konekcije, pa SET opcije sa jedne upotrebe ne važe za sledeću. Upiti iz `queries/` kojima su opcije bitne (XML metode, upiti nad view-ovima sa opcijama) počinju potrebnim `SET` naredbama u istom batch-u.

### 4. Posle `sp_reset_connection` u tabu
Konekcija taba se ne vraća u pool dok je tab otvoren (ARCHITECTURE §3.3), pa se ne resetuje. Ako se konekcija ipak obnovi (pad mreže, ponovno povezivanje), SET blok se šalje ponovo, a korisnik dobija poruku da je stanje sesije (`#temp`, transakcija) izgubljeno.

## Posledice
+ Isti rezultati, iste greške i isti planovi kao u SSMS-u. DBA može da veruje poređenju.
+ Profil „kao aplikacija“ je DBA funkcija koju SSMS nema kao jedno dugme.
− Jedan dodatni round-trip pri otvaranju taba (zanemarljivo).

## Testiranje
- Integracioni test: posle otvaranja taba, `sys.dm_exec_sessions` za `@@SPID` (`arithabort`, `ansi_nulls`, `quoted_identifier`, `ansi_warnings`, `ansi_padding`, `concat_null_yields_null`, `transaction_isolation_level`, `lock_timeout`, `deadlock_priority`, `text_size`) odgovara tabeli iznad.
- Ručna provera, jednom: isti upit iz SSMS-a i iz GODBManager-a deli plan u cache-u (isti `plan_handle`, isti `set_options`).
- Integracioni test: `UPDATE` nad tabelom sa filtriranim indeksom prolazi.
