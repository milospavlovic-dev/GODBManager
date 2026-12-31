# ADR-0022: Login-i i korisnici

Status: prihvaćeno (2026-12-26)

## Odluka
- **Jedan prozor za login** (Security → Logins): lozinka i pravila, default baza, uključen/isključen, otključavanje, server role i baze sa rolama u njima. Prozor za korisnika je u bazi (Security → Users).
- Server aplikacije poredi traženo stanje sa trenutnim i piše **samo razlike**, u jednoj transakciji: desi se sve ili ništa.
- **Lozinka:** u skripti koja se pokazuje stoji `N'<password>'`. Prava se ubacuje tek pri izvršavanju, kao tekst, a ne kao parametar, jer SQL Server iz trace-a skriva tekst naredbi sa lozinkom, a vrednosti parametara ne mora. Nema je u audit logu ni u odgovoru.
- **Ne možeš da isključiš sebe:** login kojim je veza otvorena (i Windows grupa preko koje je otvorena, `sys.login_token`) ne može da se isključi, preimenuje, obriše niti izbaci iz `sysadmin`. Role za `sa` se ne menjaju.
- **Siroče** je SQL korisnik sa login-om (`authentication_type = 1`) čiji SID ne postoji na serveru. U stablu piše `(no login)`. Popravlja se izborom login-a u prozoru korisnika, ili davanjem baze login-u istog imena; u oba slučaja `ALTER USER … WITH LOGIN`, pa role i prava ostaju. Korisnik napravljen sa `WITHOUT LOGIN` nije siroče i SQL Server mu ne da login.
- **Brisanje login-a** se odbija ako poseduje baze, job-ove, server role ili endpoint-e, ili je povezan; ispisuju se naredbe koje to rešavaju. Vlasništvo se ne menja samo. Korisnici u bazama ostaju, osim ako se izabere drugačije.
- **Brisanje korisnika** prvo daje njegove šeme i role `dbo`, jer SQL Server inače odbija.
- Kao i ostali admin deo, traži `sysadmin`.

## Još nema
Pojedinačna prava (GRANT / DENY / REVOKE) i njihov pregled, pravljenje rola, contained korisnici, Entra login-i, skripta login-a sa SID-om i hešom za drugi server. Windows login-i su provereni samo kroz skriptu, jer test server nije u domenu.
