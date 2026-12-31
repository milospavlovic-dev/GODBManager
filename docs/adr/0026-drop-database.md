# ADR-0026: Brisanje baze

Status: prihvaćeno (2026-12-28)

## Odluka
- **Drop Database…** je u meniju baze, i kad je offline ili u stanju RESTORING. Traži sysadmin, kao i Restore. Sistemske baze i `distribution` se ne brišu.
- **Pre pitanja** se vidi veličina, broj sesija, poslednji full backup ove baze na ovom serveru, a ako ga nema, iz kog je fajla vraćena. Backup starije baze istog imena se ne računa.
- **Prozor se otvara odmah.** Za skriptu je potreban jedan mali upit; podaci iz prethodne tačke stižu posebno i ništa ih ne čeka. Na sporom serveru već kompajliranje velikog upita traje, pa je prva verzija izgledala kao da ne radi.
- **Odbija se** baza u Availability grupi, sa mirroring-om, objavljena za replikaciju ili sa snapshot-ovima, uz razlog. Ništa od toga ne skidamo usput.
- **Zatvaranje konekcija** (`SINGLE_USER WITH ROLLBACK IMMEDIATE`) je posebna opcija i podrazumevano je isključena. Ako `DROP` posle toga ne uspe, baza se vraća u pristup koji je imala.
- **Istorija backup-a** podrazumevano ostaje, za razliku od SSMS-a: Restore iz nje vraća i baze koje više ne postoje.
- **Ime se kuca uvek**, ne samo na produkciji; proverava ga i server aplikacije. Izvršava se samo skripta koja je pokazana, i upisuje u audit log.
- Fajlovi offline baze ostaju na disku; dijalog ih nabraja.
