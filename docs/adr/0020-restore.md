# ADR-0020: Restore baze

Status: prihvaćeno (2026-12-26)

## Odluka
- **Izvor** je istorija u `msdb` (i za baze koje više ne postoje) ili fajlovi na serveru, koji se čitaju sa `RESTORE HEADERONLY`. Oba daju isti spisak backup-a, pa lanac računa isti kod.
- **Dokle:** poslednji backup, trenutak u vremenu ili izabrani backup.
- **Lanac se traži unazad**, od željenog kraja ka full-u, po LSN-u, a ne po vremenu. Posle vraćanja u prošlost log se račva: unapred postoje dva puta, a unazad uvek jedan. Poštuju se `recovery_fork_guid` i `fork_point_lsn`. Backup kog nema na disku, koji je oštećen ili pregažen ne koristi se; ako zbog toga poslednji backup nije dostupan, dijalog to kaže.
- **Trenutak mora biti pokriven** log backup-om koji je počeo posle njega. Ako nije, piše dokle backup-i stižu, umesto da baza tiho ostane na ranijem stanju.
- **Podrazumevano u novu bazu** (`Ime_restored`). Zamena postojeće se posebno uključuje i traži da se ukuca ime baze; to proverava i server aplikacije. Sistemske baze se ne zamenjuju.
- **Redosled kod zamene:** provera svih fajlova → `SINGLE_USER WITH ROLLBACK IMMEDIATE` → backup kraja loga `WITH NORECOVERY` (posle njega niko ne može ništa da upiše) → restore. Ako restore ne uspe pre nego što je išta pregaženo, stara baza se vraća online i u `MULTI_USER`.
- **MOVE** se piše za svaki fajl, i za onaj koji je dodat tek u nekom od logova. Putanja koja pripada drugoj bazi se odbija.
- **Browse** (2026-12-28) pokazuje diskove i foldere servera preko `sys.dm_os_enumerate_filesystem` i kreće od foldera upisanog fajla, a ako njega nema, od podrazumevanog backup foldera. Izbor zamenjuje spisak fajlova i odmah se čita. Vremena koja ta funkcija daje su UTC, pa se prevode na trenutni pomak servera (fajl iz drugog dela godine može da bude pomeren za sat). Folder koji nalog SQL Server-a ne sme da čita izgleda kao prazan; to prozor i kaže.
- Skripta se izvršava kao job (ADR-0019 §2). Ako se u međuvremenu pojavi nov backup, skripta više nije ona koja je pokazana i traži se nov pogled.

## Još nema
`STANDBY`, stranice i filegroup-e, striping iz fajlova (iz istorije radi), URL, uključivanje kraja loga u isti restore.
