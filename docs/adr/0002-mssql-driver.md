# ADR-0002: go-mssqldb kao MSSQL drajver (privremeno)

**Status:** prihvaćeno · 2026-12-22 · direktnu upotrebu `golang.org/x/crypto/argon2` uređuje [ADR-0012](0012-argon2-password-hashing.md)

## Kontekst
Sopstvena implementacija TDS protokola (login, TLS, tipovi, NTLM/Kerberos, Attention) traje nedeljama pre nego što UI išta prikaže.

## Odluka
Koristimo `github.com/microsoft/go-mssqldb` (drajver, ne framework) **isključivo** unutar `internal/engine/mssql`. Nijedan drugi paket ga ne importuje.

## Posledice
+ Brzo dolazimo do upotrebljivog alata, a drajver je proveren u produkciji.
+ Sopstveni TDS drajver ostaje moguć kasnije: menja se samo jedan paket.
− Tranzitivne zavisnosti (golang.org/x/crypto, golang-sql/civil, sqlexp, uuid) ulaze u go.sum.
