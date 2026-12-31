# ADR-0016: Bez naloga aplikacije, korisnika prijavljuje SQL Server

**Status:** prihvaćeno · 2026-12-25 · zamenjuje ADR-0012 i §2 iz ADR-0013, menja §3 iz ADR-0013

## Kontekst
ADR-0013 je uveo obavezan nalog u samoj aplikaciji, zbog sačuvanih lozinki i pristupa preko mreže. SSMS to nema: korisnik se prijavljuje samo na SQL Server, SQL ili domenskim nalogom. Pošto prava ionako dolaze samo iz SQL Server-a (ADR-0009), dodatni nalog korisniku ne daje ništa.

## Odluka
GODBManager nema korisnike, lozinke ni uloge. Režim zavisi od adrese na kojoj sluša.

### Lokalno (`127.0.0.1`)
- Nema prijave: otvara se aplikacija, pa Connect to Server, kao u SSMS-u. Sesija ne ističe.
- Nov prozor uvek počinje dijalogom Connect to Server. Skripte iz prošlog rada se vraćaju, ali se povezuju samo tabovi izabrane konekcije. Kad nema skripti, otvara se samo Object Explorer, bez praznog taba, kao u SSMS-u: upit otvara korisnik, a svaki povezan tab drži svoju sesiju na serveru. Osvežavanje stranice (dugmetom u browseru) ponovo otvara iste konekcije, sa novim sesijama.
- Port na loopback-u mogu da otvore i drugi korisnici iste mašine. Zato nov browser ulazi jednom, preko **jednokratnog linka** (`http://127.0.0.1:7080/#open=...`). Link se ispisuje u logu i u fajlu `open-link` (0600) u data direktorijumu. Posle upotrebe se odmah pravi nov.
- Browser se dalje prepoznaje po ključu u `HttpOnly` kolačiću. Uz njega strana šalje i svoj ključ iz `localStorage`: kolačić ide na sve portove istog računara, pa bi ga video i mogao da podmetne svaki program na njemu. Server čuva samo heš oba ključa, pa restart ne traži nov link.
- Konekcije pripadaju vlasniku `local` i iste su u svim njegovim browserima.

### Preko mreže (samo HTTPS)
- **Connect to Server je prijava.** Sesija počinje kad SQL Server prihvati login. Rok sesije je kao i do sada: 8 h bez aktivnosti, najviše 7 dana.
- Sačuvane konekcije pripadaju browseru. Ključ za lozinke izvodi se iz master ključa **i** oba ključa browsera, pa ih sam data direktorijum sa master ključem ne otkriva.
- Pre prijave neko može da pokuša konekciju, pa važi:
  - **obavezan spisak servera** (`-servers` / `GODBM_SERVERS`), bez kog aplikacija ne kreće van loopback-a. Poredi se tačan cilj (host i port, ili host i instanca). `*` dozvoljava sve i namenjen je samo mreži kojoj se veruje;
  - **ograničenje pokušaja**: 5 odbijenih prijava po IP adresi i login-u i 20 po IP adresi za 15 minuta. Broje se i pokušaji koji su u toku.

### Windows Authentication
NTLM sa ukucanim `DOMEN\korisnik` i lozinkom je dostupan odmah, a ne tek u F3. Prijava bez kucanja lozinke traži Kerberos (SPN, keytab, delegacija) i ostaje za kasnije.

### Prelazak sa starog formata
Format 1 (jedan nalog) se pri prvom pokretanju pretvara u format 2: konekcije i lozinke prelaze na vlasnika `local`, a nalog se briše. Stari fajl ostaje kao `godbmanager.json.v1.bak`. Ako lozinke ne mogu da se dešifruju (pogrešan master ključ), ništa se ne menja i aplikacija ne kreće.

## Posledice
+ Jedna prijava, ista kao u SSMS-u. U audit log ide SQL ili domenski login.
+ Otpada zavisnost od `x/crypto/argon2`.
− Preko mreže konekcije ne prelaze u drugi browser. Brisanje kolačića ili podataka strane znači ponovno unošenje, a stari zapisi ostaju u fajlu, bez mogućnosti da se dešifruju.
− Preko običnog HTTP-a strana ne može da proveri ko sluša na portu. Ako drugi korisnik istog računara zauzme port dok je GODBManager ugašen, a strana je ostala otvorena, dobija oba ključa. Na računaru koji deli više ljudi bezbedniji je servis sa HTTPS-om i pravim sertifikatom.
− Ko koristi otključan browser, koristi i konekcije sačuvane u njemu, kao kod otključanog računara sa SSMS-om.
− Nema administratora aplikacije: audit log i istoriju čita onaj ko ima pristup data direktorijumu. Uloge za to odlučuju se u F3.
