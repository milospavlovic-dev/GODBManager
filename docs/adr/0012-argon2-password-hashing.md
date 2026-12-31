# ADR-0012: argon2id za lozinke korisnika aplikacije

**Status:** zamenjeno sa ADR-0016 (aplikacija nema naloge) · 2026-12-24

## Kontekst
Korisnici GODBManager-a se prijavljuju lozinkom (ARCHITECTURE §3.6), a aplikacija je praktično proxy sa punim pristupom bazama. Heš lozinki mora biti otporan na offline napad ako neko dođe do data direktorijuma.

ARCHITECTURE je navodio `golang.org/x/crypto/argon2` kao „već tranzitivnu zavisnost go-mssqldb“. Čim ga importujemo direktno, on postaje direktna zavisnost u `go.mod`. Po pravilu DEVELOPMENT §8.2 („nova zavisnost = novi ADR“) to traži odluku.

## Razmatrano
| Opcija | Za | Protiv |
|---|---|---|
| `crypto/pbkdf2` (stdlib od Go 1.24) | bez zavisnosti | nije memory-hard, GPU napad je jeftin |
| bcrypt (`x/crypto/bcrypt`) | proveren, jednostavan | ista zavisnost kao argon2; limit od 72 bajta; nije memory-hard |
| scrypt (`x/crypto/scrypt`) | memory-hard | ista zavisnost; argon2id je noviji standard (RFC 9106) |
| **argon2id (`x/crypto/argon2`)** | memory-hard, preporuka RFC 9106 i OWASP | zavisnost (ali modul je već u `go.sum` preko go-mssqldb) |

## Odluka
- Koristi se **argon2id** iz `golang.org/x/crypto/argon2`. Importuje ga **samo** `internal/store`.
- Parametri: `m = 64 MiB`, `t = 3`, `p = 4`, so od 16 bajtova iz `crypto/rand`, ključ od 32 bajta (druga preporučena varijanta iz RFC 9106).
- Zapis je u PHC formatu: `$argon2id$v=19$m=65536,t=3,p=4$<so>$<heš>`. Parametri idu uz heš, pa se mogu menjati bez gubitka starih naloga. Pri uspešnoj prijavi, heš sa zastarelim parametrima se ponovo računa sa novim.
- Poređenje sa `crypto/subtle.ConstantTimeCompare`.
- **Zaštita memorije:** semafor ograničava broj istovremenih heširanja (npr. 4). Bez toga bi talas pokušaja prijave (64 MiB po pokušaju) mogao da potroši RAM. Ovo radi zajedno sa rate limit-om prijave po IP-u i nalogu (ARCHITECTURE §5).
- Ako `x/crypto` ikad prestane da bude tranzitivna zavisnost go-mssqldb, odluka ostaje ista, samo što modul ulazi u `go.sum` zbog nas.

## Posledice
+ Heš otporan na GPU napad i parametri koji se mogu pojačati kasnije.
+ U `go.sum` ne ulazi nov modul, samo nova direktna linija u `go.mod`.
− Prijava traje oko 50–150 ms i troši 64 MiB po pokušaju. Za alat sa malo korisnika to je prihvatljivo.

## Testiranje
- Unit testovi: heš → provera (ispravna i pogrešna lozinka), parsiranje PHC zapisa, odbijanje neispravnih zapisa, ponovno heširanje pri promeni parametara.
- Test semafora: N istovremenih prijava ne prelazi ograničenje.
