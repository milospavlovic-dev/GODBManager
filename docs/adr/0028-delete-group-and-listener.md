# ADR-0028: brisanje availability grupe i listener

**Status:** prihvaćeno · 2026-12-28 · na Windows klasteru još nije probano

## Kontekst
Prvo pravljenje grupe na Windows klasteru je moralo da se ponovi, a grupa i zaostale kopije su brisane ručno. Listener se pravi posebno, na kraju, kad su baze u grupi (odluka korisnika).

## Odluka
Obe stavke su u meniju grupe i rade na primarnom, sa kog god servera da su otvorene. Skripta mora biti ista kao ona koju je korisnik video.

### Delete…
- Ime grupe mora da se ukuca, i to proverava i server.
- Baze na primarnom ostaju i rade. Bez klastera se grupa briše i na ostalim povezanim serverima, jer im to niko ne javlja.
- **Kopije na ostalim serverima se brišu samo ako korisnik to štiklira.** I tada samo baza koja je `RESTORING` i nije ni u jednoj grupi, što se proverava u istoj naredbi. Baza koja može da se koristi se ne dira.
- Bez primarnog se odbija, a Pacemaker grupa takođe, jer resurs prvo mora da se obriše u klasteru.

### Add Listener…
- Ime, port, i po jedna adresa za svaku mrežu klastera. Adresa i maska se proveravaju prema mrežama koje SQL Server zna.
- Posle naredbe se čeka do minut da listener bude `ONLINE`.
- Ako klaster ne može da napravi ime, poruka kaže da njegov nalog mora imati pravo da pravi računare u Active Directory-ju.
- Da li je adresa slobodna ne može da se proveri odavde, pa na to upozorava.
- Bez klastera se ime i adresa ne sele pri failover-u.

## Ograničenja
Nema DHCP adrese, izmene ni brisanja listenera. Provereno uživo na SQL Server 2022 na Linux-u bez klastera; deo za WSFC pokrivaju jedinični testovi.
