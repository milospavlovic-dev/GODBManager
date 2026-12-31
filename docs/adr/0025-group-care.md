# ADR-0025: GODBManager sam popravlja repliku i prebacuje Pacemaker grupu

**Status:** prihvaćeno · 2026-12-27 · dopunjuje ADR-0024

## Kontekst
Klaster sam rešava pad primarnog. Ostaju dve stvari koje je radio čovek: replika koja se zaglavi posle promene uloga, a klaster to ne vidi, i planirani prelazak, koji Pacemaker prima samo na svojim serverima, ne preko T-SQL-a.

## Odluka
Oba rade samo u lokalnom režimu (`127.0.0.1`). Preko mreže su sačuvane lozinke zaključane i ključem iz kolačića (ADR-0016), pa server bez browser-a ne može da ih otvori.

### Automatska popravka
- Uključuje se po grupi, na dashboard-u. Traži sačuvane sysadmin konekcije ka **svim** serverima grupe.
- Radi u serveru GODBManager-a na 10 s, i kad browser nije otvoren. Replika koja je neprekidno zaglavljena 45 s dobija `SET (ROLE = SECONDARY)`, isto što radi i dugme Repair.
- Ne dira ništa kad primarni ne odgovara, kad postoje dva primarna ili kad je promena uloga u toku.
- Posle neuspele popravke čeka 20 min, posle uspele 2 min. Konekcija koja ne uspe ponavlja se sve ređe (1–30 min), da pogrešna lozinka ne zaključa login.
- Svaka popravka ide u audit log sa adresom `automatic`; na dashboard-u piše poslednja.

### Planirani prelazak kroz SSH
- Skripta se jednom pokrene na svakom čvoru. **Open Terminal** otvara terminal na računaru korisnika, prijavi se na čvorove i pokrene je; lozinke pita `ssh`, GODBManager ih ne vidi. Ako prijava ne uspe, može drugi nalog. Pravi nalog `godbmanager` bez lozinke. Ključ je `restrict` i vezan za jednu komandu, a `sudo` dozvoljava samo `/usr/local/sbin/godbm-cluster`.
- Ta skripta zna samo `status GRUPA` i `move GRUPA SERVER`, i sama proverava imena. Ograničenje koje prelazak napravi skida i kad se veza prekine.
- Ključ pravi GODBManager; čuva se šifrovan master ključem. Ključ svakog servera korisnik uporedi i prihvati, a drugačiji se posle odbija.
- Prelazak ide preko prvog čvora koji odgovara. Uspeh se ne sudi po izlazu komande, nego po tome da SQL Server kaže ko je primarni.
- Bez podešenog pristupa ostaje skripta za ručno pokretanje.

### Windows (WSFC)
Planirani prelazak tamo ide kroz T-SQL, bez SSH pristupa. Popravka (ručna i automatska) nije ponuđena: `SET (ROLE = SECONDARY)` nije probano na WSFC-u, gde uloge daje klaster.

## Odbačeno
- **pcsd API (port 2224):** traži lozinku naloga `hacluster`, a taj nalog sme sve u klasteru.
- **Pun `sudo` preko SSH:** ukraden data direktorijum bi dao root na svim čvorovima.

## Posledice
+ Nema čekanja da neko primeti zaglavljenu repliku.
− Radi samo dok je GODBManager upaljen.
− Nova zavisnost u upotrebi: `golang.org/x/crypto/ssh`. Modul je već bio tu zbog drajvera.
