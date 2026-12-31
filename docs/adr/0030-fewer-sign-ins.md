# ADR-0030: praćenje servera ne pravi nove prijave

**Status:** prihvaćeno · 2026-12-28

## Kontekst
Veza preko listenera se na 5 sekundi pita na kom je serveru (ADR-0029). To pitanje je išlo kroz vezu za upite, koja se namerno ne čuva, pa je svako pitanje pravilo dve nove prijave: 24 u minutu. U probi na Windows klasteru je jedan server, dok nije imao vezu sa domenom, pao baš pri NTLM prijavi ovog programa (`LsaSrv 5000`, pa `lsass.exe` c0000005 i restart Windows-a). Greška je u Windows-u i nije ponovljena, ali stalne prijave su povećale mogućnost da se desi.

## Odluka
- Pitanje ide kroz vezu koja se čuva (`meta`). Kad se listener preseli, stare veze se prekidaju, pa odgovor nije zastareo.
- Kad server odgovara, a prijava ne uspe, sledeća prijava na toj vezi čeka 5, 10, 20, pa najviše 30 sekundi. Dotle se vraća ista greška. Server koji se uopšte ne javlja pita se kao i do sada, jer do prijave ne dolazi.
- Otvaranje kartice i Connect uvek pokušavaju odmah.

## Ograničenje
Prijava kao `DOMEN\korisnik` je i dalje NTLM. Kerberos: ADR-0031.
