# ADR-0024: Always On availability groups

**Status:** prihvaćeno · 2026-12-26 · u izradi

## Kontekst
Bez HA alat nije dovoljan DBA-u, pa Always On ide pre Release 1 (odluka korisnika, 2026-12-26). Ranije je stajao u F4 i F5.

## Odluka
Redom: dashboard, failover, rad sa postojećom grupom, čarobnjak za novu grupu, backup u planovima prema izabranoj replici. Log shipping dolazi kasnije.

### Dashboard
- Tab za jednu grupu, čita se na 5 s dok je vidljiv. Traži `VIEW SERVER STATE`.
- **Samo primarni server zna sve.** Zato dashboard, sa kog god servera da je otvoren, prikazuje stanje sa primarnog ako je i on povezan u Object Explorer-u. Ako nije, prikazuje ono što povezani serveri znaju o sebi, ostalo je „Not known here“, i piše na koji server se treba povezati.
- **Server se prepoznaje po `group_id`,** ne samo po imenu: drugi server može da ima isto ime i grupu istog imena.
- **Uloga je ona koju server kaže za sebe,** jer primarni i server u stanju „Resolving“ vodi kao sekundarni.
- **Redosled servera je uvek po imenu.** Da primarni ide prvi, posle failover-a bi tabela izgledala isto, pa korisnik ne bi primetio prelazak.
- **Brojke servera koji ne odgovara su stare.** SQL Server ih i dalje vraća, a `secondary_lag_seconds` je tada 0. Zato nose oznaku „(old)“.
- Gubitak podataka se računa kao razlika poslednjih commit-a (`last_commit_time`), kao u SSMS-u, i samo je procena.
- Problemi se ispisuju rečima: veza, pauza i razlog, baza koja nije sinhronizovana, nijedan server spreman za failover bez gubitka, commit-i koji čekaju.

### Planirani failover
Pokreće se sa primarnog. Traži sysadmin i konekciju u Object Explorer-u ka novom primarnom, a poželjno i ka ostalima. Skripta se pravi na serveru i pre pokretanja mora biti ista kao ona koju je korisnik video.

- **WSFC:** jedna komanda, `FAILOVER` na novom primarnom. Nije probano uživo, jer nemamo Windows klaster.
- **Pacemaker (`EXTERNAL`):** odbija se; prelazak ide alatima klastera.
- **Bez klastera (`NONE`):** SQL Server ume samo `FORCE_FAILOVER_ALLOW_DATA_LOSS`. Ovi koraci od toga prave prelazak bez gubitka, a provereni su na SQL Server 2022 pod stalnim upisom:
  1. `REQUIRED_SYNCHRONIZED_SECONDARIES_TO_COMMIT` = broj sinhronih sekundarnih, pa ponovna provera spremnosti. Od tada je svaki potvrđen commit i na novom primarnom.
  2. `OFFLINE` na starom primarnom. `SET (ROLE = SECONDARY)` na živom primarnom ne radi (greška 41104).
  3. `FORCE_FAILOVER_ALLOW_DATA_LOSS` na novom, pa vraćanje podešavanja iz tačke 1. Dok se ne vrati, baze novog primarnog nisu dostupne (greška 988).
  4. `SET (ROLE = SECONDARY)` na **svim** ostalim serverima. Bez toga treći server ume da ostane zaglavljen, a ni `RESUME` ga ne pokreće. Stari primarni to neko vreme odbija (greška 41104), dok ne nađe novi, pa se komanda ponavlja do 30 s.
  5. `RESUME` tek kad baza javi `SUSPEND_FROM_PARTNER`; raniji nema efekta. Bazu koju je pauzirao korisnik ne diramo.
- **Kraj loga se ne poredi:** pod upisom se razlikuje i kad ništa nije izgubljeno, zbog nepotvrđenih transakcija.
- **Ako novi ne preuzme,** stari ponovo postaje primarni, ali samo kad novi potvrdi da to nije. Inače bi mogla da postoje dva primarna, pa se staje i piše šta treba proveriti.
- Prelazak ide do kraja i kad se browser zatvori, i samo jedan odjednom.

### Pad servera
- Object Explorer na 5 s pita svaki povezani server da li odgovara (najviše 4 s). Onaj koji ne odgovara nosi crvenu oznaku „✖ DOWN“, a oznaka nestaje čim se vrati.
- **Spor server nije pao.** Pitanje koje traje duže od 4 s ide do kraja u pozadini (do 30 s); kad bi se prekinulo, spor server nikad ne bi završio kompajliranje i zauvek bi izgledao kao da ne odgovara. Ako odgovara na kratko pitanje, prikazuje se ono što o njemu zna primarni, uz napomenu.
- Dashboard servera koji je pao i dalje radi: stanje daju ostali povezani serveri.
- Serveri primete gubitak druge strane tek posle oko 10 s (`SESSION_TIMEOUT`). Dotle prinudni failover nije ponuđen.

### Prinudni failover
- Samo kad nijedan server koji odgovara nije primarni i kad je novi server izgubio vezu sa starim. Ako primarni radi, a nijedan server nije spreman, treba jedan prvo učiniti sinhronim; tako se ništa ne gubi.
- Prvi je ponuđen server sa najviše loga (`last_hardened_lsn`), a za ostale piše u kojim bazama kasne.
- Ime novog primarnog mora da se ukuca, i to proverava server, ne samo dijalog.
- Ako commit-i čekaju više sinhronih sekundarnih nego što ih je ostalo, taj broj se smanjuje, inače novi primarni ne bi primao izmene.

### Povratak starog primarnog
- Bez klastera se vraća **kao primarni i prima upise**, pa postoje dva. Novi je onaj sa većim `sequence_number`; dashboard prikazuje njega, a drugi prijavljuje i nudi **Rejoin**.
- Rejoin: `COPY_ONLY` kopija baza (može da se isključi), `OFFLINE`, `ROLE = SECONDARY`, `RESUME`. Izmene koje su samo na starom time nestaju iz grupe. Ako kopija ne uspe, ništa se ne menja.
- Server koji ne krene za novim primarnim ni posle `RESUME` dobija `ROLE = SECONDARY` ponovo, na svakih 7 s.
- Provereno uživo samo na SQL Server 2022 bez klastera. Prinudni failover u WSFC grupi nije proban.

### Grupa u klasteru (Pacemaker, WSFC)
- Automatski prelazak rade SQL Server i klaster, i kad GODBManager nije upaljen. GODBManager pokazuje i popravlja; prinudni failover odbija kad grupu vodi Pacemaker.
- **Can take over by itself:** sinhroni, povezani serveri na kojima su sve baze spremne (`is_failover_ready`). U WSFC-u i on i primarni moraju imati `FAILOVER_MODE = AUTOMATIC`. SQL Server ne vidi da li Pacemaker radi, pa to piše u opisu.
- **Ko je preuzeo:** promena se objavi na dashboard-u, a istorija se čita iz error loga svih povezanih servera (`to 'PRIMARY_NORMAL'`, sysadmin), samo kad se primarni promeni. U istoriji je i ponovni start na istom serveru.
- **Zaglavljena replika:** posle promene uloga sekundarni ume da ostane `CONNECTED`, a `NOT SYNCHRONIZING`, ili bez uloge. Pacemaker ga i dalje vidi kao ispravnog. `HADR RESUME` ne pomaže, ponovljeno `SET (ROLE = SECONDARY)` pomaže. Posle 30 s dashboard nudi **Repair**, koji to uradi i sačeka da izmene krenu.
- **Planirani prelazak u Pacemaker-u** ne može T-SQL-om, samo alatima klastera. Dijalog zato daje skriptu koja sama nađe resurs, prebaci ga, sačeka i skine ograničenje. Pokreće je korisnik na čvoru klastera.
- Popravku bez klika i prelazak kroz klaster na jedan klik opisuje ADR-0025.
- Izmereno na tri VM-a (Ubuntu 22.04, SQL Server 2022, Pacemaker 2.1.2, watchdog fencing): upisi rade ponovo 54–62 s posle pada, 0 izgubljenih potvrđenih upisa. Pauze od po 5 s su u Microsoft-ovom agentu.

## Test okruženje
`deploy/dev/ha`: tri SQL Server container-a sa grupom `godbm_ag` i `CLUSTER_TYPE = NONE`, odvojeno od dev servera. Podaci za prijavu su u `~/.config/godbmanager/ha.env`. Bez klastera nema automatskog failover-a, a listener je samo delimično podržan; to traži WSFC ili Pacemaker.

## Dopuna 2026-12-27: grupa kojoj fali server
Planirani prelazak **na** server koji nije dostupan ili nije sinhronizovan se odbija. Kad nije dostupan neki treći server, prelazak nije zabranjen, jer nekad ne može da čeka, ali traži da se ukuca ime novog primarnog. Proverava i server, ne samo prozor.

## Dopuna 2026-12-27: Properties
Podešavanja se menjaju na primarnom, po jednom naredbom `ALTER AVAILABILITY GROUP` za svaku izmenu, i to samo za ono što se promenilo. Redosled je bitan: Automatic se skida pre prelaska na asinhroni, a stavlja posle prelaska na sinhroni commit. Ako skripta više ne odgovara stanju grupe, ne izvršava se. Upozorava kad posle izmene manje servera može da preuzme. Koliko sekundarnih commit čeka u Pacemaker grupi održava njegov agent, pa se to tamo ne menja.

## Dopuna 2026-12-30: čija je istorija i failback klastera
- Svaki server u svom error logu ima samo svoja preuzimanja. Zato ispod istorije piše čiji log nije pročitan: server nije povezan, nije odgovorio ili login nije sysadmin.
- **Failback:** WSFC ume sam da vrati grupu na server koji mu je draži čim se on vrati, pa klijenti još jednom izgube vezu. Dashboard to javlja i daje PowerShell naredbu, a sam ništa ne menja. Podešavanje nije ni u jednom SQL pogledu, pa se čita iz registra (`HKLM\Cluster\Groups\<resource_group_id>`, `AutoFailbackType`). Čita se i ime grupe: ako ni ono ne može da se pročita, stanje je nepoznato i ništa se ne tvrdi.
- Oboje se čita kad se primarni ili povezani serveri promene i na **Refresh**, ne na svakih 5 s.
