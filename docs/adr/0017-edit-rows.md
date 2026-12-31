# ADR-0017: Izmena redova (Edit Top 200 Rows) preko skripte

**Status:** prihvaćeno · 2026-12-25

## Kontekst
SSMS u „Edit Top 200 Rows“ upisuje red čim korisnik pređe na drugi. Na produkciji je to lako pogrešiti, a T-SQL se ne vidi. ADR-0007 traži da svaka akcija prikaže skriptu pre izvršavanja.

## Odluka
- Izmene, novi redovi i brisanja se **skupljaju u gridu**. **Save** prikazuje jednu skriptu za sve, uz Run, Script to New Query Window i Copy Script.
- Skripta radi u **jednoj transakciji** (`XACT_ABORT ON`): ili prođe sve, ili ništa. Redosled je brisanja, izmene, novi redovi. Server pri Run ponovo pravi skriptu i izvršava je samo ako je ista kao prikazana.
- **Tuđe izmene se ne gaze.** `UPDATE` i `DELETE` traže red po ključu i porede vrednosti koje je korisnik video. Ako tabela ima `rowversion`, dovoljan je on. Izmenjene tekstualne kolone porede se binarno, pa se primeti i promena velikog u malo slovo. Ako red nije isti, skripta staje sa `THROW 51000` i grid označava taj red.
- **Ključ** je primarni ključ, inače prvi jedinstveni indeks bez filtera. Bez ključa se redovi samo prikazuju, ali mogu da se dodaju novi.
- **Samo za čitanje:** identity, izračunate, `rowversion`, `GENERATED ALWAYS`, šifrovane i maskirane kolone, `hierarchyid`, prostorni tipovi, `sql_variant`, `image`, i vrednosti duže od 65535 znakova (binarne preko 8000 bajtova).
- Vrednosti se unose u obliku koji ne zavisi od jezika sesije: `yyyy-MM-dd hh:mm:ss`, decimalna tačka, `0x...`. Sve ostalo se odbija pre slanja.
- Skripta se izvršava na sopstvenoj konekciji, koja se posle zatvara. Ako se prekine, SQL Server vraća transakciju.
- Dijalog sa skriptom (`web/js/ui/script-dialog.js`) je zajednički i koristiće ga DBA dijalozi iz F3.

## Posledice
+ Korisnik vidi šta će se izvršiti, a skripta može da se sačuva i pokrene na drugom serveru.
− Nema automatskog upisa po redu kao u SSMS-u. Zatvaranje taba sa nesačuvanim izmenama traži potvrdu.
− Predugačke vrednosti, i kolone čiji tip ne može da se poredi, ne učestvuju u proveri tuđih izmena. Pošto se ni ne menjaju, izmena reda ih ne gazi, ali brisanje reda ih ne proverava.
− Promena samo u razmacima na kraju teksta ne prepoznaje se kao tuđa izmena, jer ih SQL Server zanemaruje pri poređenju.
