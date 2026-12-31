# ADR-0014: Jezik interfejsa i podržane verzije SQL Server-a

**Status:** prihvaćeno · 2026-12-24

## Odluka

### 1. Interfejs je na engleskom
- Svi tekstovi u UI-ju (meniji, dijalozi, poruke, statusna traka) su na engleskom, od prve verzije.
- Termini prate SSMS (Object Explorer, Results, Messages, Script As, Query Options …), da bi korisnik SSMS-a odmah znao gde je šta.
- Tekstovi se drže na jednom mestu po modulu (`web/js/i18n/en.js`), a ne razbacani po kodu, tako da je prevod kasnije moguć bez prepravljanja.
- Kod i komentari su na engleskom (DEVELOPMENT §8.2). Dokumentacija u `docs/` ostaje na srpskom.

### 2. Podržane verzije SQL Server-a
- **Minimum: SQL Server 2017.** SQL Server 2016 više nema podršku od Microsoft-a (jul 2026).
- Testira se na **2019, 2022 i 2025** (DEVELOPMENT §6). 2022 je glavna dev verzija.
- Na starijoj verziji od 2017 konekcija radi, ali aplikacija prikazuje upozorenje da verzija nije podržana. DBA funkcije čiji upiti ne rade na toj verziji su sakrivene preko capabilities (ADR-0006).
- Azure SQL Database i Azure SQL Managed Instance dolaze kasnije, kao poseban sloj capabilities (nema backup-a na disk, nema SQL Agent-a u Azure SQL Database …).

## Posledice
+ UI je odmah spreman za GitHub i korisnike van Srbije.
+ DMV i katalog upiti (ADR-0007 §4) mogu da računaju na kolone dostupne od 2017, pa je varijanti po verziji manje.
