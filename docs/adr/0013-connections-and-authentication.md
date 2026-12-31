# ADR-0013: Konekcije, autentifikacija i sačuvane lozinke

**Status:** prihvaćeno · 2026-12-24 · §2 zamenjen, §3 izmenjen u ADR-0016 (bez naloga aplikacije; vlasnik profila je lokalni korisnik ili browser; NTLM urađen u F2)

## Kontekst
GODBManager radi u browseru, a backend je na Linux serveru. SSMS radi na Windows mašini korisnika. Zato neke stvari iz SSMS-a ne mogu da se prenesu doslovno:
- **Windows/AD prijava:** SSMS koristi identitet ulogovanog Windows korisnika. Backend na Linux-u taj identitet iz browsera ne dobija sam od sebe.
- **Više korisnika na jednoj instanci:** prava dolaze iz SQL naloga (ADR-0009). Ako bi korisnik B mogao da upotrebi profil sa lozinkom korisnika A, radio bi sa pravima korisnika A.
- **„Remember password“:** korisnik očekuje da sačuva lozinku kao u SSMS-u. To znači da je aplikacija čuva i da mora znati koji korisnik je traži, pa su prijava i sesije u aplikaciji obavezne.

## Odluka

### 1. Načini prijave na SQL Server
| Način | Faza | Napomena |
|---|---|---|
| SQL Server autentifikacija | F1 | korisničko ime i lozinka |
| Windows/AD preko NTLM-a | F3 | korisnik ukuca `DOMEN\korisnik` i lozinku; go-mssqldb to podržava bez podešavanja domena. Prava su ista kao u SSMS-u, jer je isti AD nalog |
| Kerberos (pravi SSO, delegacija) | kasnije | traži SPN, keytab i podešavanje u AD-u; radi se samo ako se pokaže stvarna potreba |
| Microsoft Entra ID | F4 | go-mssqldb `azuread` |

### 2. Sesije i korisnici aplikacije
- Prijava u GODBManager je obavezna (ARCHITECTURE §5). Korisnik aplikacije ima sesiju (kolačić `HttpOnly`, `Secure`, `SameSite=Strict`, rotacija ID-a pri prijavi, idle timeout).
- Lozinke korisnika aplikacije se hešuju argon2id-om (ADR-0012).

### 3. Profili konekcija su lični
- Svaki profil pripada tačno jednom korisniku aplikacije. **Profili se ne dele** i nema „preuzimanja“ tuđeg profila, ni od strane admina aplikacije.
- **Remember password**, kao u SSMS-u: korisnik bira da li se lozinka čuva. Ako ne čuva, pita se pri svakom povezivanju i drži se samo u memoriji dok traje konekcija.
- Sačuvana lozinka se šifruje AES-256-GCM-om (ARCHITECTURE §3.6). ID vlasnika i ID profila idu kao *additional authenticated data*, pa se šifrovana lozinka ne može upotrebiti ni ako se zapis prekopira na drugog korisnika u store-u.
- Lozinka se nikad ne vraća browseru. Dijalog za izmenu profila prikazuje samo da lozinka postoji.
- Otvorene konekcije (tabovi, pozadinski poslovi) pripadaju sesiji i korisniku koji ih je otvorio. Drugi korisnik ne može da im pristupi.

### 4. Šifrovanje konekcije kao u SSMS-u
Dijalog za konekciju nudi iste opcije kao SSMS 20+:
- **Encrypt:** Mandatory (podrazumevano) / Optional / Strict (TDS 8.0, SQL Server 2022+);
- **Trust server certificate:** podrazumevano isključeno;
- **Host name in certificate:** opciono.

Za dev server sa self-signed sertifikatom korisnik sam uključuje „Trust server certificate“, kao u SSMS-u.

## Posledice
+ Ista prava kao u SSMS-u, i za SQL i za AD naloge.
+ Lozinka sačuvana za jednog korisnika ne može da se upotrebi pod drugim korisnikom.
− Bez Kerberos-a nema pravog SSO-a: AD korisnik kuca lozinku, ili je sačuva.
− Master ključ (ARCHITECTURE §3.6) štiti sve sačuvane lozinke. Gubitak ključa znači ponovno unošenje lozinki, a krađa ključa i data direktorijuma znači da su lozinke otkrivene.
