# ADR-0018: Skriptovanje cele baze

**Status:** prihvaćeno · 2026-12-25

## Kontekst
Script As (ADR-0005) radi za jedan objekat. Za kopiju strukture, poređenje i verzionisanje potrebna je skripta cele baze. SSMS to radi kroz *Script Database as* (samo baza) i *Generate Scripts* (objekti).

## Odluka
- **Script Database as** daje CREATE, DROP i DROP And CREATE. Za razliku od SSMS-a, gde CREATE pravi praznu bazu, ovde sadrži i sve objekte (odluka korisnika 2026-12-25). Ne nudi se za sistemske baze.
- **Generate Scripts** daje jednu skriptu svega u bazi. Isti generator, sa opcijama: CREATE DATABASE, korisnici/role/dozvole i drugo ime baze (tada i fajlovi dobijaju nova imena).
- **Redosled:** role i korisnici, šeme, full-text katalozi, XML schema kolekcije, particije, tipovi, sekvence, sinonimi, table tipovi; zatim tabele i moduli po zavisnostima iz `sys.sql_expression_dependencies` (tabela bez constraint-a, view sa indeksima, ručno napravljene statistike i full-text indeks uz tabelu); zatim DEFAULT i CHECK, strani ključevi, trigeri, security policy, extended properties, dozvole i na kraju DDL trigeri baze.
- **Ništa se ne prećutkuje:** što ne ume da se skriptuje (CLR, Service Broker, Always Encrypted, enkriptovani moduli, spatial indeksi ...) navodi se na vrhu skripte i u dijalogu. Jedan objekat sa greškom ne prekida ostatak.
- **Zaštita:** ako baza već postoji ili `USE` ne uspe, skripta uključuje `SET NOEXEC ON`. Bez toga bi ostatak kreirao objekte u master bazi. SQL Server tada ipak ispiše greške za preskočene naredbe.
- Generiše se na serveru sa najviše 3 konekcije, uz napredak, otkazivanje i ograničenje od 30 minuta. Jedna skripta baze po prozoru istovremeno.

## Provera
Kružni test: skripta pod drugim imenom se izvrši na istom serveru, pa se porede kataloški pogledi originala i kopije.

## Posledice
+ Kopija strukture baze u jednom koraku.
− Podaci (INSERT) i izbor pojedinačnih objekata dolaze kasnije.
− Loginovi su na nivou servera i nisu u skripti: `CREATE USER ... FOR LOGIN` traži da login već postoji.
− Fajlovi zadržavaju foldere i veličine originala; za drugi server treba ih prilagoditi.
