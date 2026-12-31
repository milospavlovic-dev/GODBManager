# ADR-0015: Dijagrami baza

**Status:** prihvaćeno · 2026-12-25

## Kontekst
SSMS ima Database Diagrams: dijagram tabela i veza (FK) u bazi, sačuvan u `dbo.sysdiagrams`. Definicija je binarni blob u nedokumentovanom formatu, pa SSMS dijagrame ne možemo pouzdano da čitamo, a ni da pišemo tako da ih SSMS otvori. Korisnik želi da dijagrami putuju sa backup-om baze.

## Odluka
1. **Prvi korak je prikaz.** Biraju se tabele, crtaju se kolone (PK/FK) i veze iz FK-ova, uz automatski raspored. Tabele se pomeraju mišem, dijagram se čuva, a izvoz je u SVG i PNG. Menjanje šeme iz dijagrama (nova tabela, kolona, FK) dolazi kasnije, zajedno sa Table designer-om i T-SQL pregledom (ADR-0007).
2. **Dijagram se čuva u samoj bazi,** u tabeli `dbo.godbm_diagrams`. Tako putuje sa backup-om, a vidi ga svako ko otvori bazu u GODBManager-u.
   - Definicija je JSON: tabele po imenu (šema + ime, ne `object_id`), njihov položaj i način prikaza. Tabela koje više nema se preskače, uz poruku.
   - Tabela se pravi tek pri prvom snimanju. Pre toga korisnik vidi tačan T-SQL i potvrđuje (ADR-0007), jer GODBManager ne menja šemu baze bez pitanja.
   - Tabela dobija extended property `microsoft_database_tools_support = 1`, kao `sysdiagrams`, pa je SSMS prikazuje među sistemskim tabelama.
   - Prava su ona koja login ima na SQL Server-u (ADR-0009). Za čitanje je dovoljan SELECT; za prvo snimanje treba CREATE TABLE i ALTER na šemi `dbo`.
3. **SSMS dijagrami se ne otvaraju.** `dbo.sysdiagrams` se ne dira.

## Posledice
+ Dijagram je deo baze: backup/restore, kopija baze, isti dijagram za ceo tim.
+ Format je otvoren (JSON), pa ga možemo menjati uz polje `version`.
− U bazi postoji jedna naša tabela. Pravi se samo uz potvrdu, a uklanja se sa `DROP TABLE dbo.godbm_diagrams`.
− Read-only login vidi dijagrame, ali ne može da ih snimi.
− Postojeći SSMS dijagrami se moraju nacrtati ponovo.
