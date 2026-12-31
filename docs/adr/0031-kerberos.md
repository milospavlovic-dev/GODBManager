# ADR-0031: Kerberos za prijavu kao korisnik@domen

**Status:** prihvaćeno · 2026-12-28 · dopunjuje ADR-0016

## Kontekst
Always On na Windows-u radi u domenu, a program je umeo samo NTLM (vidi ADR-0030 za pad Windows-a pri NTLM prijavi).

## Odluka
- Oblik imena bira način: `korisnik@domen.ime` je Kerberos, `DOMEN\korisnik` je NTLM kao i do sada. Nema novog polja. Nikad se ne prelazi sam sa Kerberosa na NTLM.
- Koristi se `krb5` iz go-mssqldb. Domen kontroleri se nalaze preko DNS-a domena, pa `/etc/krb5.conf` ne mora da postoji; ako postoji, koristi se.
- IP adresa i localhost se odbijaju uz objašnjenje: Kerberos traži ime servera.
- Odbijena prijava na domenu računa se kao odbijena prijava na SQL Server. Greške domena (SPN, sat, nema kontrolera) imaju svoje poruke.

## Uslovi
SPN `MSSQLSvc/ime:port` na nalogu SQL servisa, za svaki server i za listener; računar koristi DNS domena; satovi se razlikuju manje od 5 minuta.

## Ograničenje
Lozinka se i dalje kuca. Prijava bez lozinke nije podržana.
