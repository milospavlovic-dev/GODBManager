# ADR-0009: Prava korisnika dolaze samo iz SQL Server-a (bez read-only režima u aplikaciji)

**Status:** prihvaćeno · 2026-12-24 · zamenjuje stavku „Read-only režim“ iz ADR-0007 §3

## Kontekst
ADR-0007 je predvideo read-only režim konekcije u samoj aplikaciji (`ApplicationIntent=ReadOnly` + transakcija koja se vraća). Takav režim:
- ne štiti pouzdano: `ApplicationIntent=ReadOnly` deluje samo na čitljivu sekundarnu repliku u AG-u, a omotač transakcije se zaobilazi jednim `COMMIT`-om i na produkciji drži lock-ove;
- dodaje sloj prava koji SSMS nema, pa bi korisnik u GODBManager-u imao drugačija prava nego u SSMS-u.

## Odluka
Radi se kao u SSMS-u: **šta korisnik sme, određuje isključivo SQL Server**, preko naloga kojim se konektuje.
- SQL Server autentifikacija (korisničko ime i lozinka) ili Windows/AD autentifikacija (FEATURES.md, Povezivanje).
- Prava, role i odbijanja su ona koja su za taj login definisana na serveru. GODBManager ne dodaje svoja ograničenja, niti ih zaobilazi.
- Za rad samo za čitanje koristi se nalog sa pravima samo za čitanje, kao i u SSMS-u.
- Aplikacija nema read-only režim i ne proverava naredbe pre slanja.
- Capabilities (ADR-0006) i dalje sakrivaju funkcije za koje nalog nema prava (npr. Activity Monitor bez `VIEW SERVER STATE`). To je samo prikaz: ako korisnik ipak pokrene naredbu, SQL Server je taj koji je odbija.

Okruženje konekcije (dev/test/prod), boja i potvrda destruktivnih akcija iz dijaloga na prod konekciji (ADR-0007 §3) ostaju. To ne menja prava, samo smanjuje greške u radu.

## Posledice
+ Isto ponašanje kao SSMS: korisnik ima ista prava u oba alata.
+ Manje koda i nema lažnog osećaja sigurnosti.
− Zaštita od greške na produkciji zavisi od naloga koji korisnik izabere. To je isto kao u SSMS-u.
