# ADR-0027: čarobnjak za novu availability grupu

**Status:** prihvaćeno · 2026-12-28 · na Windows klasteru još nije proban

## Kontekst
Grupa se pravi na više servera odjednom: endpoint, login-i, prava, backup, `CREATE`, `JOIN`, kopiranje baza. Ručno se lako preskoči korak, a greška se vidi tek kasnije. SSMS ima čarobnjak, pa ga očekuju i korisnici GODBManager-a.

## Odluka
Desni klik na **Availability Groups** → **New Availability Group…**. Tri strane: serveri, baze, pregled koraka i skripte. Server na kome je otvoren postaje primarni.

- **Ostali serveri su oni povezani u Object Explorer-u kao sysadmin.** GODBManager ne traži nove podatke za prijavu. Server koji ne može u grupu vidi se sa razlogom (Always On isključen, drugi klaster, starija verzija, izdanje).
- **Endpoint:** postojeći se koristi. Ako ga nema, pravi se na portu 5022 sa Windows prijavom, a nalozi ostalih servera dobijaju login i `CONNECT`. Za naloge samog Windows-a to je nalog mašine (`DOMEN\SERVER$`). Van domena i na Linux-u prvo treba napraviti endpoint sa sertifikatom.
- **WSFC:** nalog `NT AUTHORITY\SYSTEM` dobija prava kojima klaster prati grupu. Ime se čita po SID-u, jer se razlikuje po jeziku Windows-a.
- **Baze:** koja nije u FULL recovery modelu ili nema pun backup biva pripremljena u istom prolazu. Backup ide u podrazumevani folder servera kao `<baza>_before_ag.bak` i nikad ne briše postojeći fajl. Na FULL se upozorava zbog rasta loga.
- **Kopiranje:** automatic seeding. Pre početka se proverava da na ostalima nema baze ni fajlova istog imena, i upozorava ako folder ne postoji.
- **Prvo prazna grupa, pa `JOIN`, pa baze,** da greška na jednoj bazi ne obori celu grupu.
- **Greške:** do `CREATE` se staje i može ponovo, jer urađeni koraci ne smetaju. Posle toga se radi dokle može, a ostatak se ispisuje sa komandama.
- Kao i kod failover-a: skripta mora biti ista kao ona koju je korisnik video, ide do kraja i kad se browser zatvori, piše se u audit log.

## Ograničenja
- Firewall ne može da se otvori T-SQL-om; čarobnjak daje PowerShell komandu.
- Nema listenera, Pacemaker grupe, Basic grupe (Standard izdanje), ni baza sa TDE.
- Provereno uživo na SQL Server 2022 na Linux-u bez klastera (tri servera). Deo za WSFC i Windows naloge pokriven je samo jediničnim testovima.
