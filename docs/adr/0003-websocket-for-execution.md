# ADR-0003: Sopstveni WebSocket za izvršavanje upita

**Status:** prihvaćeno · 2026-12-22

## Kontekst
Izvršavanje upita mora da strimuje redove i poruke, da podrži cancel usred izvršavanja, i da kasnije gura live podatke (Activity Monitor, napredak backup-a). Standardna biblioteka nema WebSocket.

## Razmatrano
- **SSE + POST za cancel:** jednostavnije, ali jednosmerno, sa posebnim kanalom za kontrolu i ograničenjem broja konekcija po domenu na HTTP/1.1.
- **Long polling:** previše latencije i overhead-a.
- **WebSocket (RFC 6455), sopstvena implementacija:** dvosmerno, jedna konekcija po browser tabu, multipleks po editor tabu.

## Odluka
Pišemo `internal/ws` (handshake, frame-ovi, ping/pong, close) i jedan WS kanal po browser sesiji, sa porukama adresiranim po `tab` ID-u. Za backpressure se koristi `ack` mehanizam.

## Posledice
+ Prirodan model za streaming i cancel.
− Moramo pažljivo testirati parser frame-ova (fuzz test: `go test -fuzz`).
