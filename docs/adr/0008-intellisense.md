# ADR-0008: IntelliSense, bolji i pouzdaniji od SSMS-a

**Status:** prihvaćeno · 2026-12-22

## Kontekst: zašto IntelliSense u SSMS-u „nekad radi, nekad ne“
| # | Problem u SSMS-u | Uzrok |
|---|---|---|
| P1 | Nova tabela/kolona se ne vidi dok se ne pritisne `Ctrl+Shift+R` | keš metapodataka se ne osvežava sam |
| P2 | Sintaksna greška u jednom delu skripte ugasi predloge u ostatku | parser nije otporan na greške |
| P3 | `#temp` tabele, `@table` promenljive, `SELECT INTO`, CTE kolone i tabele kreirane ranije u istoj skripti su „Invalid object“ | ne prati simbole iz samog skripta |
| P4 | Ne radi na velikim skriptama | tvrdi limit veličine skripte |
| P5 | Ne radi u SQLCMD modu | parser ne razume `:setvar` / `$(var)` |
| P6 | Kolone se ne nude u SELECT listi dok FROM nije napisan | analiza ide samo levo od kursora |
| P7 | Spor ili zamrzne editor na šemama sa desetinama hiljada objekata | učitava sve unapred, sinhrono |
| P8 | Ne zna se *zašto* ne radi | nema indikatora stanja |
| P9 | Slab za cross-database (`OtherDb.dbo.T`) i sinonime | keš samo za trenutnu bazu |

## Odluka: arhitektura u 5 delova

### 1. Parser otporan na greške (rešava P2, P5, P6)
- Ručno pisan rekurzivni parser (bez generatora) nad našim lekserom, sa **oporavkom od grešaka**: kad naiđe na nešto neočekivano, preskoči do sledeće sigurne tačke (`;`, nova naredba po ključnoj reči, `GO`) i nastavi.
- Skripta se deli na batch-eve (`GO`), a batch-evi na naredbe. Greška u jednoj naredbi ne utiče na ostale.
- **Inkrementalno parsiranje:** posle svakog unosa ponovo se parsira samo izmenjena naredba.
- Analizira se **cela naredba oko kursora**, ne samo deo levo od njega. Zato `SELECT | FROM Sales.Orders o` već nudi kolone iz `o`.
- SQLCMD direktive i `$(var)` lekser prepoznaje kao posebne tokene.

### 2. Simboli iz same skripte, sa opsegom važenja (rešava P3)
Analizator prati sve što skripta sama definiše, po redu izvršavanja i opsegu:
- `CREATE TABLE` / `ALTER TABLE ADD` (i stalne i `#temp` / `##temp` tabele), `SELECT ... INTO #t` (kolone se izvode iz SELECT liste);
- `DECLARE @x`, `DECLARE @t TABLE (...)`, parametri procedure/funkcije koja se piše;
- CTE (`WITH x (a, b) AS`), izvedene tabele, `APPLY`, aliasi tabela i kolona;
- `CREATE VIEW` / `CREATE PROCEDURE` iz ranijeg batch-a u istom skriptu;
- `USE OtherDb` menja kontekst baze za naredbe ispod.

Lokalni simboli imaju prednost nad metapodacima sa servera, a `DROP` ih uklanja.

### 3. Keš metapodataka koji ne zastareva (rešava P1, P7, P9)
- **Po konekciji i po bazi, lenjo:** prvo se učitavaju samo imena objekata (brz, kompaktan upit). Kolone, parametri i FK-ovi se učitavaju po potrebi, za objekte koje kursor zaista dotakne.
- **Nikad ne blokira kucanje:** dok se nešto učitava, nude se ključne reči i lokalni simboli, a lista se dopuni kad podaci stignu.
- **Automatska invalidacija:**
  1. kad naš editor izvrši DDL, analizator zna koje objekte je dirao i osvežava baš njih;
  2. jeftin „verzija šeme“ upit (`MAX(modify_date)` + broj objekata iz `sys.objects`) proverava se pri fokusu taba i periodično (npr. svakih 30 s), pa izmene drugih korisnika stižu same;
  3. ručni refresh postoji, ali ne bi trebalo da bude potreban.
- **Cross-database i sinonimi:** `OtherDb.` lenjo učitava tu bazu, a sinonimi se razrešavaju do ciljnog objekta. Linked serveri se nude do nivoa koji provajder dozvoljava.
- Keš živi na backendu i deli se između tabova iste konekcije. Frontend dobija samo ono što traži.

### 4. Gde se računaju predlozi: Go → WebAssembly (rešava P4 i dupliranje koda)
- Lekser, parser i analizator pišu se **jednom, u Go-u** (`internal/lang/tsql`), i koriste ih:
  - **backend:** GO splitter, skriptovanje, validacija;
  - **browser:** isti paket se kompajlira u WebAssembly (`GOOS=js GOARCH=wasm`, standardni Go, bez dodatnih alata) i radi u Web Worker-u, van glavnog threada.
- Svaki pritisak tastera se obrađuje lokalno u browseru, bez mrežnog poziva. Do servera se ide samo po metapodatke koji još nisu u kešu.
- Ovo **zamenjuje plan o duplom lekseru (Go + JS)** iz ARCHITECTURE §3.5: jedan kod, nema razilaženja.
- Cena: WASM fajl je ~2–4 MB (učitava se jednom, keš browsera, gzip ~1 MB). Ako se pokaže kao problem, zamena je JS port samog analizatora.
- Nema limita veličine skripte. Inkrementalno parsiranje i Worker drže editor brzim i na skriptama od 50k+ linija.

### 5. Transparentnost (rešava P8)
Statusna traka ima indikator IntelliSense-a:
- 🟢 spreman · 🟡 učitavam metapodatke (`AdventureWorks: 1.2k/3.4k`) · 🔵 osvežavam · 🔴 greška (klik prikazuje razlog, npr. „nema VIEW DEFINITION na bazi X“).

Korisnik uvek zna da li predlozi rade i zašto ne rade.

## Šta nudimo, a SSMS nema ili radi loše
| Funkcija | Opis |
|---|---|
| **JOIN predlozi iz FK-ova** | posle `JOIN Sales.Customer c` nudi `ON c.CustomerID = o.CustomerID`; bez FK-a pogađa po imenima kolona |
| **Fuzzy pretraga** | `soh` → `SalesOrderHeader`, `cusid` → `CustomerID` (camel-hump i podniz) |
| **Rangiranje po upotrebi** | češće korišćeni objekti i kolone idu na vrh (po korisniku i bazi) |
| **Proširenje `*`** | `SELECT *` + Tab razvija listu kolona sa aliasom |
| **INSERT pomoć** | `INSERT INTO t (` nudi sve kolone. Posle `VALUES (` prikazuje koja vrednost ide u koju kolonu (tip, nullable, default) |
| **Potpis procedura/funkcija** | `EXEC proc` / `fn(` prikazuje parametre, tipove, OUTPUT i podrazumevane vrednosti, sa isticanjem trenutnog parametra |
| **Hover** | tip kolone, nullable, PK/FK, broj redova tabele, MS_Description |
| **Go to definition (F12)** | otvara definiciju view-a, procedure ili funkcije u novom tabu |
| **Semantičke greške** | podvlači nepostojeći objekat ili kolonu i dvosmislenu kolonu (`Ambiguous column`), ali samo kad je analizator siguran (ne u dinamičkom SQL-u, ne kad je objekat iz nepoznatog izvora) |
| **Upozorenja** | `DELETE`/`UPDATE` bez `WHERE`, `SELECT *` u view-u, poređenje sa `NULL` preko `=`, implicitna konverzija gde je tip poznat (opciono, može da se isključi) |
| **Snippets kroz isti popup** | `ssf` → `SELECT * FROM`, korisnički snippet-i |
| **Dinamički SQL** | opcija: sadržaj stringa u `sp_executesql N'...'` se analizira kao SQL |

## Testiranje
- **Korpus slučajeva:** `testdata/intellisense/*.sql` sa oznakom kursora i očekivanim predlozima:
  ```sql
  -- expect: OrderID, CustomerID, OrderDate
  SELECT o.| FROM Sales.Orders o
  ```
  Svaki slučaj iz tabele P1–P9 dobija regresioni test. Svaka prijavljena greška („ovde nije ponudio X“) postaje novi slučaj.
- Fuzz test parsera: nikad ne sme da padne ni da se zaglavi na proizvoljnom ulazu.
- Benchmark: predlozi za < 20 ms na skripti od 10k linija i šemi od 20k objekata.

## Više engine-a (ADR-0006)
Ista arhitektura (parser sa oporavkom, lokalni simboli, lenji keš, Worker) važi za sve engine-e. Engine daje samo dijalekat: gramatiku (pgsql), tabelu komandi (Redis: komanda → argumenti → tip ključa) ili model upita (Mongo: kolekcije → polja izvedena iz uzorka dokumenata).

## Posledice
+ Rešava konkretne, poznate slabosti SSMS-a, i to je zaštićeno testovima.
+ Jedan T-SQL parser za ceo sistem (skriptovanje, splitter, IntelliSense).
− Parser sa oporavkom za T-SQL je jedan od najvećih pojedinačnih zadataka u projektu, pa se radi postepeno (vidi ROADMAP).
− Uvodi WASM build korak. To je i dalje samo `go build`, bez dodatnih alata.
