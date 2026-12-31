# ADR-0004: Strategija kod editora

**Status:** prihvaćeno · 2026-12-22

## Kontekst
Editor je srce alata, a bez biblioteka (CodeMirror, Monaco) ga pravimo sami.

## Odluka
Editor se pravi u tri koraka, iza istog JS interfejsa (`getValue`, `setValue`, `getSelection`, `onChange`, `setMarkers`, `revealLine`):
1. **v1 (F1):** `<textarea>` preko `<pre>` sa bojenjem sintakse (isti font i scroll sinhronizovan). Brzo i pouzdano za fajlove do ~5k linija.
2. **v2 (F2):** sopstveni model dokumenta (niz linija), virtualizovano renderovanje vidljivih linija i skriveni textarea za unos. Uz to dolaze IntelliSense popup, brace matching, markeri grešaka i višestruki undo stack.
3. **v3 (kasnije):** višestruki kursori, folding, minimap po potrebi.

## Posledice
+ F1 ne čeka na kompleksan editor.
− v1 ima ograničenja na vrlo velikim skriptama. To je prihvatljivo za MVP.
