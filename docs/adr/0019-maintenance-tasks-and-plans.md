# ADR-0019: Koraci održavanja, pozadinski poslovi i planovi

**Status:** prihvaćeno · 2026-12-25 · razrađuje ADR-0007 §1 i §2

## Kontekst
Backup, CHECKDB, održavanje indeksa i statistika i čišćenje trebaju i kao jednokratna radnja i kao deo plana koji se izvršava po rasporedu. SSMS to radi kroz SSIS pakete, koji se teško čitaju i menjaju van dizajnera.

## Odluka

### 1. Korak je osnovna jedinica
Svaka operacija održavanja je **korak** (`engine.Task`): vrsta, izbor baza i opcije. Iz koraka se pravi jedna samostalna T-SQL skripta (`TaskScript`, čista funkcija). Ista skripta se:
- pokreće odmah, kao job SQL Server Agent-a (§2);
- otvara u editoru ili kopira;
- ugrađuje u plan kao korak Agent job-a.

Spisak baza (sve, sistemske, korisničke, izabrane, sve osim izabranih) skripta računa **pri izvršavanju**, pa nova baza sama ulazi u plan. `tempdb` i snapshot-i se preskaču. Izabrana baza koja ne postoji ili nije dostupna je greška; kod ostalih izbora se nedostupna baza preskače uz poruku.

Greška u jednoj bazi ne prekida ostale, a skripta na kraju ipak pada i navodi baze koje nisu prošle.

**Bez `TRY/CATCH` oko DBCC-a.** Provereno 2026-12-25 na SQL Server 2022: `DBCC CHECKDB` nad oštećenom bazom unutar `TRY` ne šalje poruke o grešci i **ne ulazi u `CATCH`**, pa bi skripta prijavila uspeh. Uspeh se čita iz `@@ERROR`. Integracioni test ovo čuva na namerno oštećenoj bazi.

### 2. Gde se izvršava (odluka korisnika 2026-12-26)
**Posao radi server, a GODBManager ga samo pošalje i prati.** Podrazumevano se pravi SQL Server Agent job i odmah pokreće. Ne zavisi od browsera, od GODBManager-a ni od mreže do njega.
- Job ima jedan T-SQL korak, kategoriju `GODBManager task` i ceo izlaz u `msdb.dbo.sysjobstepslogs`. Neuspeh ide i u event log. Vidi se i u SSMS-u.
- Tab **Jobs** čita stanje i log sa servera i ne čuva ih kod nas. Vidi ih svaki `sysadmin`. Job ostaje dok ga neko ne obriše; stop i brisanje diraju samo job-ove iz naše kategorije.
- Provereno 2026-12-26: Agent **ne staje** na prvoj grešci unutar skripte. Nastavi sa sledećom bazom, označi job kao neuspešan i zapiše ceo izlaz. Isti oblik koraka zato važi i za planove.
- `$(` u skripti Agent čita kao token, pa se takva skripta odbija.

**Rezerva: pozadinski poslovi GODBManager-a (`internal/jobs`)**, gde Agent-a nema (Express) ili ne radi. Dijalog tada kaže zašto.
- Posao ima svoju sesiju ka bazi i drži konekciju otvorenom, pa ne zavisi od browsera, taba ni odjave.
- Najviše 3 posla istovremeno po serveru (`-jobs-per-server`), ostali čekaju u redu.
- Napredak: `percent_complete` iz `sys.dm_exec_requests` i poslednja poruka skripte.
- Istorija je u `jobs.jsonl` u data direktorijumu (dozvole `0600`): pun T-SQL, poruke i ishod, poslednjih 200 po vlasniku.
- Gašenje aplikacije prekida poslove i beleži ih kao *interrupted*. Posao bez zapisanog kraja (pad aplikacije) dobija isti ishod pri sledećem pokretanju.
- Svaki posao se piše u audit log.

### 3. Planovi
- Plan ima podplanove, svaki sa svojim rasporedom i listom koraka. Jedan podplan = jedan SQL Server Agent job, a korak plana = korak job-a. Radi i kad je GODBManager ugašen i vidi se u SSMS-u.
- Definicija plana se čuva u `msdb`, uz job. Ako je job izmenjen mimo dizajnera, dizajner upozorava i ne pregazi izmenu bez pitanja.
- Sopstvenog scheduler-a nema: backup ne sme da zavisi od toga da li naša aplikacija radi. Na Express-u ostaju pokretanje odmah i skripta.
- Restore nije korak plana.

### 4. Korak Backup
- Svaka baza dobija **nov fajl**: `Baza_FULL|DIFF|LOG_yyyymmdd_hhmmssmmm.bak|trn`. Ništa se ne pregazi. Milisekunde su u imenu jer bi dva backup-a u istoj sekundi završila u istom fajlu (našao integracioni test). Znaci koje Windows ne dozvoljava u imenu postaju `_`, uz ID baze.
- `CHECKSUM` i `RESTORE VERIFYONLY` su podrazumevano uključeni. Neuspela provera je neuspeh koraka.
- Log backup baze u SIMPLE modelu i diff/log za `master`: baza se preskače uz poruku, a ako je izabrana po imenu, to je greška.
- Log backup baze bez početnog full-a: korak prvo sam napravi full (zahtev korisnika 2026-12-26), pa log. Gleda se `last_log_backup_lsn`, pa važi i za novu bazu i za prelazak iz SIMPLE u FULL. Opcija se može isključiti.
- `xp_create_subdir` pri grešci ostavlja `@@ERROR = 0`. Zato se uspeh čita samo iz `BACKUP`-a.
- „Poslednji backup“ ne računa backup-e sa drugih servera (stižu u `msdb` sa restore-om), copy-only ni one starije od same baze.
- Putanja mora biti cela, jer bi relativna tiho otišla u podrazumevani folder servera.
- Još nema: izbor replike u Always On grupi, više fajlova, URL (F4). Brisanje starih fajlova je poseban korak.

### 5. Korak Indeksi i statistike
- Jedan korak za oba: rebuild već pravi statistiku iz svih redova, pa je naknadno ažuriranje po uzorku samo pogoršava. Zato se statistike biraju **posle** indeksa, a one koje je rebuild upravo napravio se ne diraju.
- Podrazumevano: reorganize od 5%, rebuild od 30%, bez indeksa manjih od 1000 strana, online gde edicija dozvoljava, statistike sa izmenama. Najveći indeksi idu prvi. Particije se obrađuju pojedinačno.
- Sa `ONLINE = ON` se ono što ne može online (`text`/`ntext`/`image` u tabeli) **reorganizuje**, a nikad ne zaključava. Ako ni to ne može (`ALLOW_PAGE_LOCKS = OFF`), preskače se uz poruku.
- `NORECOMPUTE` i `INCREMENTAL` se prenose u `UPDATE STATISTICS`, jer bi ih običan update ugasio.
- Agent radi sa `QUOTED_IDENTIFIER OFF`, pa bi filtrirani indeksi, indeksirani view-ovi i indeksi na computed kolonama padali. Skripta sama postavlja SET opcije. Integracioni test zato ide baš preko Agent-a.
- Vremensko ograničenje ne prekida započetu komandu, samo ne počinje novu.
- Još nema: columnstore, XML i spatial indeksi, RESUMABLE, `WAIT_AT_LOW_PRIORITY`.

### 6. Meni
Operacije nad celom bazom ili serverom su u podmeniju **Tasks**, kao u SSMS-u (i Generate Scripts). Nov korak ne produžava glavni meni (primedba korisnika 2026-12-26).

### 7. Korak Cleanup
- SSMS-ov cleanup briše svaki backup u folderu stariji od N dana, pa može da obriše i full od kog zavise noviji diff i log. Kod nas N dana znači: **restore na bilo koji trenutak u poslednjih N dana mora da ostane moguć**. Ostaje poslednji full pre tog roka i sve posle njega. Ako takvog full-a nema, ne briše se ništa.
- Log backup-i imaju **poseban rok, u satima** (zahtev korisnika 2026-12-26: full 5 dana, log 24 sata); 0 znači isto kao full. Ostaju od poslednjeg full-a ili diff-a pre tog roka, a ne tačno 24 sata, jer se bez prvih logova u lancu ni kasniji ne mogu vratiti. Rok za logove ne sme biti duži od roka za full.
- Taj full mora stvarno da postoji: na disku je, nije oštećen i nijedan kasniji backup ga nije pregazio (`WITH INIT`).
- Brišu se samo fajlovi koje `msdb` poznaje, sa ovog servera, u izabranom folderu i ispod njega. Nikad se ne brišu copy-only backup-i, fajl u kome je i backup koji ostaje (i druge baze), ni backup-i baza koje više ne postoje.
- Briše `xp_delete_file` (briše samo prave backup fajlove; proveren na Linux-u), a uspeh se čita iz toga da fajla više nema.
- Istorija backup-a i job-ova je za ceo server. Istorija backup-a ne sme da bude kraća od roka za fajlove i ne dira se ako fajlovi nisu svi očišćeni, jer se fajl bez istorije više ne može naći.
- Uz istoriju job-ova brišu se i završeni job-ovi iz kategorije `GODBManager task`. **Job-ovi planova zato moraju imati drugu kategoriju**; job koji ima raspored se svakako ne dira.
- Dijalog podrazumevano samo pokazuje šta bi obrisao (`@dry = 1`).

### 8. Dizajner plana (Management → Maintenance Plans)
- Plan nema svoju tabelu. Prvi red svakog koraka job-a je komentar sa definicijom (JSON) i kontrolnim zbirom, pa plan putuje sa `msdb`. Izmenjen korak ili korak dodat sa strane dizajner prikaže kao upozorenje i traži potvrdu pre nego što ga pregazi.
- Kategorija job-ova je `GODBManager plan`, a ne `GODBManager task` (vidi §7). Vlasnik je `sa` (SID `0x01`), da plan ne stane kad se obriše nečiji login.
- Snimanje je jedna transakcija, sa skriptom koja se prvo pokaže. Job zadržava svoj ID i istoriju. Ako je neko u međuvremenu promenio plan na serveru, snimanje se odbija. Dok job radi, plan se ne menja i ne briše.
- „Go on after a failed step“: Agent bi inače job sa uspelim poslednjim korakom proglasio uspešnim. Zato na kraju stoji korak `Result`, koji padne ako je bilo koji korak pao.
- Raspored koji dizajner ne ume da prikaže (više rasporeda, sekunde, „pri startu Agent-a“) ostaje kakav jeste. Za poslednji dan u mesecu postoji posebna opcija; 29–31 se ne nude, jer Agent preskače mesece bez tog dana.
- T-SQL korak je jedan batch (`GO` se odbija), sa `USE` na početku: ako baze nema, ne izvrši se ništa.
- Cleanup u planu podrazumevano briše (dry run bi pustio da se disk napuni), a u dijalogu za jednokratni posao samo pokazuje.
- **Mejl kad podplan padne** ide operatoru SQL Server Agent-a, izabranom za ceo plan. Izbor se čuva samo u job-ovima (`notify_level_email = 2`), pa preimenovan ili obrisan operator ne kvari plan. Operatori se prave pod SQL Server Agent → Operators. Aplikacija upozorava ako je Database Mail isključen ili nema profila; mail profil Agent-a na Linux-u (`mssql-conf`, `sqlagent.databasemailprofile`) ne može da vidi. Podešavanje Database Mail-a dolazi posle Restore-a.
- Još nema: uvoz SSMS planova, kopiranje plana na drugi server.

## Posledice
+ Jedan generator za dijalog, skriptu i plan; ono što je provereno ručnim pokretanjem je ono što plan izvršava.
+ Planovi su običan T-SQL u običnim job-ovima.
− Koraci za sada traže `sysadmin` (`features.maintenance`). SQL Server dozvoljava CHECKDB i backup i vlasniku baze; to se dodaje kad capabilities budu po bazi.
