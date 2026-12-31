# ADR-0023: Job-ovi SQL Server Agent-a

Status: prihvaćeno (2026-12-26)

## Odluka
- Na job-u u stablu: History, Start, Stop, Enable/Disable, Edit, Delete; na folderu New Job. Prozor za job ima vlasnika, operatora za mejl, korake i raspored (ista forma kao u dizajneru planova).
- **Job iz maintenance plana** može samo da se pokrene, zaustavi i pogleda. Ostalo se menja u planu, jer bi ga sledeće snimanje plana pregazilo. To proverava i server aplikacije.
- **Koraci se menjaju u mestu** (`sp_update_jobstep`, samo ono što je promenjeno). Tek kad je neki dodat, pomeren ili uklonjen, pišu se svi ponovo, sa svim svojstvima koja prozor ne prikazuje (proxy, izlazni fajl, flags, server, uspešan kod).
- Koraci koji **skaču** jedan na drugi (`on_*_action = 4`, ili početni korak nije prvi) mogu da se menjaju, ali ne i da se pomeraju, dodaju ili brišu, jer bi brojevi koraka pokazivali na pogrešne.
- Novi korak je T-SQL. Postojeći CmdExec, PowerShell i ostali se menjaju kao tekst.
- Raspored koji forma ne ume da prikaže ostaje kakav jeste. Zajednički raspored se samo odvaja od ovog job-a.
- Novi job podrazumevano pripada `sa`, da ne stane kad se obriše nečiji login; vlasnik može da se promeni, pa se ovde rešava i „login poseduje job-ove“ (ADR-0022).
- Snimanje se odbija ako je job promenjen na serveru posle otvaranja, ili dok radi. Dok radi, ne može ni da se obriše.
- **Istorija** je iz `sysjobhistory` (poslednjih 1000 redova za job), po pokretanjima, sa koracima ispod. Pokretanje koje traje prati se na 2 sekunde. Koliko istorije ima određuje Agent (podrazumevano 100 redova po job-u).

## Još nema
Alerts, više rasporeda na jednom job-u, kategorije, pokretanje od izabranog koraka, multiserver (MSX/TSX), proxy nalozi, Agent error log.
