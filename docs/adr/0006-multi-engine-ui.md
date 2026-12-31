# ADR-0006: Više engine-a u jednom UI-ju, vođeno mogućnostima (capabilities)

**Status:** prihvaćeno · 2026-12-22

## Kontekst
Planirani su veoma različiti sistemi:

| Engine | Model | Jezik | Šta se „istražuje“ | Tipičan prikaz rezultata |
|---|---|---|---|---|
| MSSQL | relacioni | T-SQL | server → baze → šeme → tabele... | tabela, plan, poruke |
| PostgreSQL | relacioni | SQL / PL/pgSQL | server → baze → šeme → tabele... | tabela, EXPLAIN |
| MongoDB | dokumenti | MQL (shell / JSON) | server → baze → kolekcije → indeksi | JSON stablo, tabela |
| Redis | ključ-vrednost | Redis komande | server → db0..15 → ključevi (po prefiksu) | vrednost po tipu (string, hash, list, set, zset, stream) |
| Kafka | stream (nije baza) | nema upitni jezik | cluster → brokeri, topici → particije, consumer grupe | strim poruka, offseti, lag |

Kafka je najbolji test dizajna: nema ni „bazu“, ni „upit“, ni „transakciju“ u SQL smislu. Ako dizajn podnese Kafku, podneće i sve ostalo.

## Razmatrane opcije
1. **Posebni tabovi ili radni prostori po engine-u** (MSSQL ekran, Redis ekran...). Jednostavno za start, ali rad na više sistema istovremeno postaje neprijatan, a UI se duplira.
2. **Zajednički UI koji pretpostavlja SQL**, gde ostali engine-i „glume“ SQL. Ovo puca već na Redis-u i Kafki.
3. **Jedan Object Explorer, a engine sam opisuje šta ume (capabilities).** UI je generički i gradi meni, tabove i prikaze iz tog opisa. Ovo je pristup alata kao DBeaver i DataGrip.

## Odluka: opcija 3

### 3.1 Object Explorer: jedno stablo, koren je konekcija
```
▾ 🟥 PROD-SQL01        (mssql · 2022 · sa)
    ▸ Databases
    ▸ Security
    ▸ SQL Server Agent
▾ 🐘 homelab-pg        (postgres · 17)
    ▸ Databases
▾ 🟥 redis-cache       (redis · 7.4)
    ▸ db0  (1.2k keys)
▾ ⚡ kafka-homelab      (kafka · 3 brokera)
    ▸ Brokers  ▸ Topics  ▸ Consumer groups
```
- Svaka konekcija ima ikonu i boju engine-a, a opciono i korisničku boju okruženja (prod = crveno).
- Postoji filter i grupisanje po engine-u, okruženju ili folderu (Registered Servers stil). Tako se dobija „odvojenost“ kad je korisnik želi, bez posebnih ekrana.
- **Stablo crta backend.** Čvor stiže kao podatak, pa frontend ne mora da zna šta je „tabela“, a šta „topic“:
```json
{"id":"mssql:c1/db:AdventureWorks/tbl:Sales.Order",
 "label":"Sales.Order","icon":"table","kind":"mssql.table",
 "hasChildren":true,"badges":["1.2M rows"],
 "actions":["open.select-top","open.edit-top","script.create","design.table","refresh"]}
```

### 3.2 Tabovi: tab je vezan za konekciju, a njegov tip određuju mogućnosti
Svaki tab ima `connectionId` i `kind`. U naslovu taba stoje ikona i boja engine-a, a statusna traka uvek pokazuje engine, server i bazu. Tako je u svakom trenutku jasno gde korisnik radi.

Generički tipovi tabova (engine ih uključuje kroz capabilities):

| Tip taba | MSSQL | Postgres | Mongo | Redis | Kafka |
|---|---|---|---|---|---|
| `query` (editor + rezultati) | T-SQL | SQL | MQL | komande | — |
| `table-data` (pregled/edit podataka) | ✔ | ✔ | kolekcija | — | — |
| `key-browser` | — | — | — | ✔ | — |
| `stream-viewer` (consume/produce) | — | — | change streams (kasnije) | Redis streams | ✔ topic |
| `designer` (tabela/indeks/šema) | ✔ | ✔ | indeksi, validacija | — | topic config |
| `plan` | showplan XML | EXPLAIN JSON | explain() | — | — |
| `activity` (sesije, opterećenje) | ✔ | ✔ | currentOp | INFO / CLIENT LIST | consumer lag |

### 3.3 Capability manifest
Pri otvaranju konekcije engine vraća opis mogućnosti. Taj opis vodi meni, toolbar i dostupne tabove:
```json
{
  "engine": "redis",
  "languages": [{"id":"redis-cli","name":"Redis commands","batchSeparator":null}],
  "features": {
    "databases": true, "schemas": false, "transactions": "multi-exec",
    "cancel": false, "plans": false, "scripting": false, "dataEdit": true
  },
  "tabKinds": ["query", "key-browser", "stream-viewer", "activity"],
  "resultKinds": ["table", "kv", "json", "text"]
}
```
Manifest se računa **po konekciji, u trenutku otvaranja**, u tri sloja:
1. **Engine:** šta tip sistema uopšte ume (Redis nema planove, Kafka nema upitni jezik).
2. **Verzija i edicija servera:** npr. Query Store postoji tek od SQL Server 2016, Express nema SQL Agent, a Azure SQL nema backup na disk.
3. **Prava korisnika:** bez `VIEW SERVER STATE` nema Activity Monitor-a, a bez `sysadmin` se ne vide server-level čvorovi.

Ako se nešto promeni (npr. `USE` druge baze sa drugim pravima), manifest se može osvežiti.

Pravilo: **UI nikad ne proverava `engine == "mssql"`.** Proverava se samo capability (`features.plans`, `tabKinds`). Novi engine se tako dodaje bez diranja generičkog UI-ja.

### 3.4 Rezultati: nekoliko tipova
Engine šalje rezultate kroz isti `ResultSink`, ali svaki result nosi `kind`:
- `table`: kolone + redovi (SQL, Mongo u tabelarnom prikazu)
- `json`: dokumenti (Mongo, JSON kolone)
- `kv`: vrednost sa Redis tipom
- `stream`: beskonačan niz poruka sa offsetom, partition-om i ključem (Kafka, Redis streams, kasnije change streams)
- `text`, `plan`, `message`, `error`

Viewer-i (grid, JSON stablo, KV panel, stream lista) su zajednički i mogu se kombinovati.

### 3.5 Backend
```go
type Engine interface {
    Name() string
    Open(ctx context.Context, p Profile) (Server, error)
}

type Server interface {
    Info(ctx context.Context) (ServerInfo, error)
    Capabilities(ctx context.Context) Capabilities // računa se pri otvaranju konekcije
    Session(ctx context.Context) (Session, error) // ErrUnsupported ako engine nema upitni jezik
    Close() error
}

// Opcioni interfejsi: engine implementira samo ono što ume.
// Server ih otkriva type assertion-om (kao io.WriterTo u stdlib-u).
type Explorer     interface { Children(ctx context.Context, ref NodeRef) ([]Node, error) }
type Splitter     interface { Split(script string) ([]Batch, error) }        // npr. GO kod SQL Server-a
type Scripter     interface { Script(ctx context.Context, ref NodeRef, kind string) (string, error) }
type Planner      interface { Plan(ctx context.Context, s Session, text string, actual bool) (Plan, error) }
type DataEditor   interface { /* edit redova/dokumenata/ključeva */ }
type StreamSource interface { Consume(ctx context.Context, req StreamRequest, sink StreamSink) error
                              Produce(ctx context.Context, msg Message) error }
type ActivitySource interface { Snapshot(ctx context.Context) (Activity, error) }

type Session interface {
    Execute(ctx context.Context, req Request, sink ResultSink) error // req.Language + req.Text
    Close() error
}
```
`Capabilities()` se delom računa iz ovih interfejsa, tako da manifest i kod ne mogu da se raziđu.

**Implementirano u F1b (2026-12-24):** `engine.Registry` (main registruje `mssql`; profil nosi ime engine-a), `Capabilities(ctx)` u tri sloja (za SQL Server: edicija i verzija iz `SERVERPROPERTY`, prava iz `IS_SRVROLEMEMBER('sysadmin')`, `HAS_PERMS_BY_NAME(... 'VIEW SERVER STATE')` i prava na `msdb.dbo.sp_help_job` za Agent), `Splitter` (deljenje po `GO` je posao engine-a, ne servera), čvorovi sa `actions`, `type` i `copy` (meni u Object Explorer-u se gradi samo iz njih), `Scripter.Script` sa vrstama `create` i `select-top`. Manifest stiže u porukama `opened` i `oe-connected`. Ako provera ne uspe, opciona mogućnost se prijavljuje kao nedostupna, nikad kao dostupna.

Struktura paketa:
```
internal/engine/            interfejsi, Capabilities, registry
internal/engine/mssql/      (+ internal/lang/tsql)
internal/engine/postgres/   (+ internal/lang/pgsql)
internal/engine/mongo/
internal/engine/redis/      RESP protokol (jednostavan, verovatno ga pišemo sami)
internal/engine/kafka/      Kafka protokol (kompleksan, verovatno biblioteka, kao ADR-0002)
```

### 3.6 Frontend
```
web/js/engines/
  registry.js         mapira engine → ikonu, boju, jezik editora, akcije čvorova
  mssql/  lang.js (T-SQL lekser)  actions.js
  postgres/  lang.js
  redis/  lang.js  key-browser.js
  kafka/  stream-viewer-ext.js
web/js/features/      generički: object-explorer, query, results/{grid,json,kv,stream}, plan, activity
```
Engine modul na frontendu je mali: jezik za editor (lekser i autocomplete izvor) i, po potrebi, poseban viewer. Sve ostalo je zajedničko.

## Posledice
+ Rad na više sistema istovremeno je prirodan (MSSQL i Redis tabovi jedan pored drugog).
+ Novi engine je novi paket u backendu i mali modul u frontendu, bez prepravljanja jezgra.
+ Razlike u mogućnostima su eksplicitne, pa UI ne nudi „Execution plan“ za Kafku.
− Generičke komponente su zahtevnije od pisanja posebnih ekrana. To se isplati od drugog engine-a nadalje.
− Engine-specifične stvari (SQL Agent, Kafka ACL) i dalje traže posebne dijaloge. One se uključuju preko `actions` na čvoru.

## Uticaj na ostale dokumente
- ARCHITECTURE §3.4: engine interfejsi zamenjeni ovim nacrtom.
- `internal/tsql` se seli u `internal/lang/tsql` (dijalekti po engine-u).
- Kafka i Redis ulaze u ROADMAP F5+, a odluka o drajverima se donosi tada.
