# ADR-0011: Audit log i istorija čuvaju pun tekst upita (za sada)

**Status:** prihvaćeno · 2026-12-24 · dopunjuje ADR-0007 §3 (audit log)

## Kontekst
ADR-0007 beleži svaki izvršen upit i DBA akciju u audit log. FEATURES predviđa i istoriju upita i istoriju pozadinskih poslova sa celom skriptom.

T-SQL ponekad nosi tajne kao literale, na primer `CREATE LOGIN … WITH PASSWORD = '…'`, `CREATE MASTER KEY ENCRYPTION BY PASSWORD`, `CREATE CREDENTIAL … SECRET` ili `ENCRYPTBYPASSPHRASE('…')`. Zato je razmatrana redakcija (maskiranje) tih literala pre upisa.

## Odluka
- Audit log, istorija upita i istorija pozadinskih poslova za sada čuvaju **pun, doslovan tekst** onoga što je izvršeno. Redakcije nema.
- Do odluke o kontroli pristupa logu, fajlovi audit log-a i istorije imaju dozvole `0600` u data direktorijumu. Pošto aplikacija nema naloge (ADR-0016), čita ih onaj ko ima pristup data direktorijumu, a prikaz u aplikaciji se odlučuje u F3.
- Aplikacioni log (`slog`) i dalje ne sadrži tekst upita, lozinke ni DSN-ove (DEVELOPMENT §8.2). Tekst upita ide samo u audit log i istoriju.

## Otvoreno, za kasnije
1. **Kontrola pristupa logu:** ko sme da čita audit log (uloge iz F3), da li se log šifruje u mirovanju i kako se rotira i čuva.
2. **Maskiranje lozinki:** ako se kasnije odluči za njega, radi se preko `lang/tsql` leksera (posle `PASSWORD`, `SECRET`, `KEY_SOURCE`, `IDENTITY_VALUE`, `@password` …), a ne preko regex-a. To bi bio novi ADR koji dopunjuje ovaj.

## Posledice
+ Audit je potpun i doslovan: tačno se vidi šta je izvršeno.
+ Nema rizika da redakcija pokvari skriptu ili da nešto propusti.
− Tajne iz upita stoje u audit log-u i istoriji kao čist tekst, kao i u backup-ima data direktorijuma. Data direktorijum se zato tretira kao osetljiv podatak.
