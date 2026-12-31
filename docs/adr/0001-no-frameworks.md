# ADR-0001: Bez frameworka

**Status:** prihvaćeno · 2026-12-22

## Kontekst
Želimo potpunu kontrolu nad kodom, malo zavisnosti i jedan prenosiv binarni fajl za homelab.

## Odluka
- Backend koristi samo Go standardnu biblioteku (net/http, embed, database/sql, crypto, log/slog).
- Frontend je čist JS (ES moduli) bez build koraka, npm-a i UI biblioteka. Komponente pravimo kao nativne Custom Elements.
- Pomoćne stvari pišemo sami: router, middleware, WebSocket, grid, editor, tree, dijalozi.

## Posledice
+ Nema lanca zavisnosti, nema „npm audit“ problema, a kod je razumljiv od početka do kraja.
+ Deploy je jedan fajl.
− Više posla na stvarima koje frameworci daju besplatno (editor, grid). Rešava se fazama.
