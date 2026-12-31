# ADR-0021: Database Mail

Status: prihvaćeno (2026-12-26)

## Odluka
- Jedan prozor (Management → Database Mail): profil sa jednim nalogom, probni mejl i poslednjih 30 mejlova sa razlogom ako nisu otišli. Profil sa više naloga se vidi, a menja se samo prvi nalog.
- **Lozinka** ide serveru baze kao parametar `@password`. Nema je u skripti koja se pokazuje, u audit logu, u odgovoru servera ni u podešavanjima aplikacije, i ne može da se pročita nazad. SQL Server je čuva kao credential.
- Prazno polje znači „ostaje ista“ (`@no_credential_change = 1`), ali samo dok su mail server i korisničko ime isti. Inače bi neko mogao da pošalje sačuvanu lozinku na svoj server.
- Snimanje uključuje `Database Mail XPs` ako je isključen, a `show advanced options` vraća na staro. Profil i nalog se prave u jednoj transakciji.
- Port 465 se odbija: Database Mail ume samo STARTTLS.
- „Poslato“ znači da je mail server primio mejl, a ne da je stigao u sanduče; tako i piše.
- **Agent:** na Windows-u se profil postavlja sa `sp_set_sqlagent_properties`, važi posle restarta Agent-a. Na Linux-u je to podešavanje `mssql-conf`, pa se prikazuje komanda. Windows deo nije proveren na pravom serveru (Release 2).
- Brisanje profila briše i nalog, a sa njim i lozinku, ako ga drugi profil ne koristi.

## Provera
Test šalje mejlove probnom mail serveru (`internal/engine/mssql/testdata/smtp-sink.py`) koji ništa ne prosleđuje. Ako firewall ne pušta server baze do računara sa testom, pokreće se pored servera baze, uz `GODBM_TEST_SMTP_PORT` i `GODBM_TEST_SMTP_LOG`; inače se test preskače.

## Još nema
Više naloga u profilu, javni/privatni profili i prava, sistemski parametri (broj pokušaja, veličina priloga), brisanje starih mejlova.
