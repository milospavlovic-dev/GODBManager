# GODBManager — Arhitektura

> Web alat za upravljanje bazama podataka po uzoru na SQL Server Management Studio.
> Jedan Go binarni fajl, radi u browseru, self-hosted. Prvo MSSQL (SQL Server 2017+, ADR-0014), kasnije PostgreSQL i (možda) NoSQL. Interfejs je na engleskom (ADR-0014).

## 1. Principi

1. **Bez frameworka.** Backend koristi samo Go standardnu biblioteku (`net/http`, `html/template`, `embed`, `crypto/*`, `database/sql`). Frontend je čist JavaScript (ES moduli), HTML i CSS, bez build koraka, bez npm-a i bez bundlera.
2. **Minimalne zavisnosti.** Eksterni paketi su dozvoljeni samo za ono što je protokol ka bazi, i to iza našeg interfejsa. Trenutno je dozvoljen samo `github.com/microsoft/go-mssqldb` sa svojim tranzitivnim zavisnostima (ADR-0002).
3. **Jedan binarni fajl.** Frontend se ugrađuje kroz `embed.FS`, pa je deploy jedan fajl ili jedan mali Docker image.
4. **Engine apstrakcija od prvog dana.** UI i API ne znaju da je baza MSSQL. Zna samo `internal/engine/mssql`. Tako PostgreSQL kasnije dolazi kao novi paket, bez prepravljanja ostatka.
5. **Bezbednost je osnovna funkcija.** Aplikacija je praktično proxy sa punim pristupom bazama. Zato je podrazumevano zatvorena (localhost, preko mreže ulaz samo uz prijavu na SQL Server, šifrovani kredencijali).
6. **DBA-i su ravnopravni korisnici.** Backup/restore, indeksi, security, planovi i monitoring su jezgro, a ne dodatak. Svaki dijalog generiše vidljiv T-SQL, dugotrajne operacije su pozadinski poslovi, a produkcija je zaštićena potvrdama i audit log-om (ADR-0007).

## 2. Pregled sistema

```
 Browser (vanilla JS SPA)
 ┌────────────────────────────────────────────────────────────┐
 │ Object Explorer │ Editor tabovi (T-SQL) │ Rezultati / Poruke│
 │ (tree)          │ (naš editor)          │ (virtuelni grid)  │
 └───────┬──────────────────────┬─────────────────────────────┘
         │ HTTPS (REST/JSON)    │ WebSocket (naša RFC 6455 impl.)
         │ metapodaci, profili  │ izvršavanje upita, streaming, cancel
 ┌───────▼──────────────────────▼─────────────────────────────┐
 │ internal/server  — routing, auth, CSRF, sesije, statika    │
 │ internal/ws      — WebSocket server (bez biblioteka)       │
 │ internal/session — korisničke sesije → konekcije → tabovi  │
 │ internal/engine  — interfejsi (Engine, Conn, Metadata ...) │
 │   └─ mssql       — implementacija preko go-mssqldb         │
 │   └─ postgres    — (kasnije)                               │
 │ internal/lang/*  — dijalekti: tsql (lekser, GO, SQLCMD)    │
 │ internal/script  — generisanje DDL skripti (CREATE/ALTER)  │
 │ internal/jobs    — pozadinski poslovi (backup, CHECKDB...) │
 │ internal/audit   — append-only log izvršenih akcija        │
 │ internal/store   — config, korisnici, šifrovani profili    │
 └───────┬────────────────────────────────────────────────────┘
         │ TDS (go-mssqldb)
     SQL Server (GODockerHV / ostali serveri)
```

## 3. Backend

### 3.1 HTTP sloj (`internal/server`)
- `net/http` ServeMux sa Go 1.22+ šablonima (`GET /api/connections/{id}`), bez routera treće strane.
- Middleware lanac pišemo sami: logovanje (`log/slog`), recover, auth, CSRF, security headeri (CSP, X-Frame-Options), limit veličine zahteva.
- REST se koristi za stanje i metapodatke (profili, Object Explorer čvorovi, skriptovanje, svojstva objekata).
- WebSocket se koristi za sve što je dugotrajno ili se strimuje (izvršavanje upita, napredak backup-a, Activity Monitor).

### 3.2 WebSocket (`internal/ws`)
Standardna biblioteka nema WebSocket, pa ga pišemo sami (RFC 6455):
- handshake (`Sec-WebSocket-Accept`), frame parser, maskiranje, fragmentacija, ping/pong, close kodovi;
- samo text frame-ovi sa JSON porukama (binarni po potrebi kasnije);
- testira se tabelarnim testovima, uključujući neispravne frame-ove.

Protokol poruka (`/ws/query`, `internal/server/protocol.go`):
```json
// klijent → server
{"type":"open","tab":"t1","profile":"<id>","database":"WideWorldImporters"}  // otvara sesiju (SPID); database i password su opcioni
{"type":"execute","tab":"t1","sql":"SELECT ...","line":1}     // line = linija u editoru gde počinje sql (selekcija)
{"type":"execute","tab":"t1","sql":"...","line":1,"plan":"estimated"}  // ili "actual" (Ctrl+L / Ctrl+M, ako caps.features.plans)
{"type":"cancel","tab":"t1"}
{"type":"ack","tab":"t1"}                                    // potvrda jednog "rows" paketa
{"type":"close","tab":"t1"}
{"type":"oe-connect","tab":"oe:<profil>","profile":"<id>"}   // Object Explorer konekcija (deli pool korisnika za profil)
{"type":"oe-children","tab":"oe:<profil>","req":7,"node":{"kind":"columns","db":"AdventureWorks2022","id":1765581328}}
{"type":"oe-children","tab":"oe:<profil>","req":8,"node":{"kind":"agreplicas","name":"AG1"}}  // name: objekti bez numeričkog id-a (availability group)
{"type":"oe-script","tab":"oe:<profil>","req":9,"node":{"kind":"table","db":"...","id":...},"script":"create"}  // ili "select-top"
{"type":"oe-call","tab":"oe:<profil>","req":11,"call":"diagram.model","db":"AdventureWorks2022","data":{"tables":[{"schema":"Sales","name":"Customer"}]}}
                                                             // diagram.tables|related|model|load|save|delete|create-store (ADR-0015)
                                                             // data.rows|script|apply (ADR-0017), script.database|cancel (ADR-0018); greška izmene ima code "change" i data.index
{"type":"oe-close","tab":"oe:<profil>"}
// server → klijent
{"type":"oe-result","tab":"oe:<profil>","req":11,"data":{...}}  // ili "error"; code "nostore" + data.script kad baza nema tabelu za dijagrame
{"type":"opened","tab":"t1","spid":"51","database":"AdventureWorks2022","server":{...},"caps":{...}}  // caps = capability manifest (ADR-0006)
{"type":"batch","tab":"t1","batch":0,"line":1,"repeat":1}
{"type":"resultset","tab":"t1","rs":0,"columns":[{"name":"id","type":"int","nullable":false}]}
{"type":"plan","tab":"t1","plan":"<ShowPlanXML ...>"}          // plan u formatu engine-a (SQL Server: showplan XML), pripada poslednjem "batch"-u; najviše 500 po izvršavanju
{"type":"rows","tab":"t1","rs":0,"rows":[["1","a"],["2",null]]}  // paketi od 500 redova, vrednosti kao tekst (kao SSMS grid)
{"type":"message","tab":"t1","error":false,"text":"Changed database context to ..."}
{"type":"message","tab":"t1","error":true,"number":208,"class":16,"state":1,"line":3,"text":"Invalid object name ..."}
{"type":"affected","tab":"t1","count":2}
{"type":"done","tab":"t1","elapsedMs":42,"database":"AdventureWorks2022","errors":0,"cancelled":false}
{"type":"fail","tab":"t1","text":"..."}                      // greška aplikacije, ne SQL greška; "code":"password" traži lozinku
{"type":"oe-connected","tab":"oe:<profil>","name":"HVD01","server":{...},"caps":{...}}
{"type":"oe-nodes","tab":"oe:<profil>","req":7,"nodes":[{"kind":"column-pk","label":"BusinessEntityID (PK, FK, int, not null)","copy":"BusinessEntityID","actions":["copy.name"],...}]}
{"type":"oe-script","tab":"oe:<profil>","req":9,"text":"USE [...]\nGO\n..."}
{"type":"oe-nodes","tab":"oe:<profil>","req":8,"error":"The server principal ... (Microsoft SQL Server, Error: 916)"}
```
Object Explorer čvorove učitava na zahtev, upitima nad katalogom (`sys.*` sa imenima iz tri dela), preko posebnog malog pool-a koji ne menja stanje sesije. Engine ne filtrira ništa: šta login ne sme da vidi, SQL Server ne vrati (ADR-0009).
Linije grešaka su apsolutne linije editora (početak batch-a + linija u batch-u), osim za greške unutar procedure, koje ostaju linije procedure, kao u SSMS-u. Vrednosti formatira backend: datumi, `decimal`, `uniqueidentifier`, binarni podaci (`0x...`) i `bigint` stižu kao tekst, pa JavaScript ne gubi preciznost. Tekst se seče na 65535 znakova (XML na 2 MB), kao u SSMS gridu.

Backpressure: server šalje redove u paketima, a klijent potvrđuje svaki paket (`ack`). Posle 8 nepotvrđenih paketa server čeka, da bi upit od 10 miliona redova ostao bezbedan za memoriju browsera.

### 3.3 Sesije i konekcije (`internal/session`)
SSMS semantika zahteva da **svaki editor tab ima svoju stalnu konekciju (SPID)**. Od toga zavise `SET` opcije, `#temp` tabele, otvorene transakcije i `USE db`.
- `database/sql` pool **ne** koristimo direktno za tabove. Svaki tab drži jedan `*sql.Conn` dobijen iz pool-a i vraća ga tek kad se tab zatvori.
- Object Explorer i metapodaci koriste zaseban, deljeni pool po serveru.
- Cancel radi preko `context.CancelFunc`, a go-mssqldb na to šalje TDS Attention. Retry drajvera je isključen (`disableretry=true`), jer bi tihi retry na novoj konekciji izgubio stanje taba.
- Neaktivne konekcije zatvara janitor goroutine (podesiv timeout). Ako je transakcija otvorena, korisnik dobija upozorenje.
- Poruke (`PRINT`, `RAISERROR`, broj redova) i više result set-ova čitamo preko `sqlexp.ReturnMessage` iz go-mssqldb.
- ⚠ Ceo model zavisi od toga da cancel ne odbaci konekciju iz pool-a (`driver.ErrBadConn`). To je prvi integracioni test (ROADMAP F1a): posle cancel-a isti `@@SPID`, `#temp` tabela postoji, `@@TRANCOUNT` sačuvan. Cancel, kao u SSMS-u, ne radi rollback otvorene transakcije.
- Svaka nova konekcija taba dobija podrazumevane SET opcije kao u SSMS-u (ADR-0010).
- **Prekid veze** (`mssql/link.go`; KILL, greška nivoa 20+, restart servera, mreža): drajver tada ne šalje poruku, pa bi `ReturnMessage` čekao zauvek. Zato mrežnu vezu taba pratimo sami (`Connector.Dialer`), `Execute` vraća `ErrSessionLost`, a tab dobija poruku `lost` i novu sesiju u istoj bazi. Upit se ne ponavlja sam.
- **Pool prati konekciju:** kad se izmene baza, lozinka ili šifrovanje sačuvane konekcije, novi tabovi dobijaju nov pool, a otvoreni zadržavaju stari. Drugi server ili login je druga konekcija, pa otvoreni tabovi zadržavaju svoje okruženje (dev/test/prod).
- **Baza taba posle prekida:** nova sesija se vraća u bazu u kojoj je tab bio. Ako to ne uspe, `opened` nosi `databaseError`, a skripta koja je čekala vezu se ne izvršava, da ne bi radila u pogrešnoj bazi.
- **Redovi** idu klijentu u grupama od najviše 500, 1 MB ili 300 ms. Klijent koji 60 s ne prima podatke gubi vezu, da ne bi držao upit i njegove lokove. Najveća skripta je 64 MB.
- **Objekat posle DROP i CREATE** ima nov ID; čvor u stablu šalje i ime, pa se tada nalazi po imenu.

### 3.4 Engine apstrakcija (`internal/engine`)
Detaljno u **[ADR-0006](adr/0006-multi-engine-ui.md)**. Ukratko:
- `Engine` → `Server` (konekcija) → `Explorer` (uvek) + `Session` (ako engine ima upitni jezik).
- Mogućnosti koje nemaju svi engine-i (skriptovanje, planovi, edit podataka, strimovi, activity) su **opcioni interfejsi**, a server ih otkriva type assertion-om.
- `Capabilities()` manifest govori UI-ju koje tabove, menije i prikaze rezultata da ponudi. UI nikad ne proverava ime engine-a.
- Object Explorer čvorove (labela, ikona, `kind`, `actions`) šalje backend, pa je stablo na frontendu generičko.
- `ResultSink` prenosi rezultate sa `kind` oznakom (`table`, `json`, `kv`, `stream`, `text`, `plan`, `message`, `error`). Engine nikad ne bufferuje ceo rezultat.

Batch razdvajanje (`GO`, `GO 5`) i SQLCMD direktive su dijalekat. Zato ih radi engine-specifičan paket (`internal/lang/tsql`), a ne generički sloj.

### 3.5 T-SQL alati (`internal/lang/tsql`)
- **Lekser:** ključne reči, identifikatori (`[x]`, `"x"`), stringovi (`N'..'`), komentari (`--`, ugnježdeni `/* */`), brojevi, operatori.
- **Batch splitter:** `GO [n]` na sopstvenoj liniji, van stringova i komentara. Pamti offset linije da bi greške pokazivale tačnu liniju u editoru.
- **SQLCMD mod (kasnije):** `:setvar`, `$(var)`, `:connect`, `:r`.
- **Parser otporan na greške i analizator simbola** za IntelliSense (ADR-0008).
- Isti Go paket se kompajlira u **WebAssembly** i radi u Web Worker-u u browseru (bojenje sintakse, IntelliSense). Postoji jedan kod za lekser i parser, bez JS duplikata (ADR-0008).
- **IntelliSense, kako radi (ADR-0008, deo 1):** `tsql.Complete(skripta, pozicija, baza, katalog)` u Go-u nalazi naredbu oko kursora i vraća predloge i spisak onoga što mu nedostaje (`Need`: baze, objekti baze, kolone objekata). Browser to traži preko poruke `names` (`databases`, `objects`, `columns`), predaje Worker-u i pita ponovo. Tabela se nikad ne učitava unapred: imena objekata po bazi, a kolone tek kad ih naredba dotakne.
- Upiti za imena idu preko konekcija za katalog, sa `READ UNCOMMITTED` i `LOCK_TIMEOUT 3000`, pa ih otvorena transakcija sa DDL-om ne zaustavlja. Svaka lista objekata ima verziju (broj, `MAX(modify_date)` i kontrolni zbir). Provera verzije ide posle svakog izvršavanja, pri povratku u prozor ili tab i svakih 30 s. `Ctrl+Shift+R` čita sve ponovo.
- **JOIN predlozi** (`join.go`): FK-ovi stižu sa listom objekata baze. Posle `JOIN` prve su tabele povezane FK-om sa tabelama iz upita, u oba smera, a posle `ON` ceo uslov, i za ključeve od više kolona. Bez FK-a uslov se pogađa po primarnom ključu i imenima kolona i to piše pored njega.
- **Imena iz skripte** (`local.go`): promenljive i parametri važe u svom batch-u i tek ispod deklaracije; `#temp` tabele se traže u celoj skripti, kroz `GO`, i važi poslednja definicija iznad kursora (sa `ALTER TABLE ... ADD`); CTE se vidi samo u svojoj naredbi. Kolone za `SELECT INTO`, CTE i izvedene tabele računaju se iz njihovog `SELECT`-a, pa se i one, kad treba, traže od kataloga preko `Need`. Ne vide se: `#temp` tabele napravljene u proceduri ili u drugoj skripti, kolone tabelarnih korisničkih tipova i rezultat `PIVOT`-a.
- **Potpisi i hover** (`hint.go`, `builtin.go`; u browseru `hints.js`): `SignatureAt` nalazi poziv oko kursora (funkcija ili `EXEC`) i parametar koji se piše, po redosledu ili po imenu. `HoverAt` opisuje reč pod mišem. Podaci o objektu (parametri, opis `MS_Description`, broj redova) stižu pozivom `info`, tek kad zatrebaju. Broj redova je približan (`sys.partitions`) i čita se ponovo ako je stariji od 30 s. Podrazumevane vrednosti parametara SQL Server ne drži u katalogu, pa se čitaju iz definicije; za šifrovane module i bez prava na definiciju se ne vide. Promena samog opisa ne menja verziju šeme: vidi se posle `Ctrl+Shift+R`. Potpisi ugrađenih funkcija su spisak u kodu; test proverava da ga ima svaka obojena funkcija.
- **Spiskovi kolona** (`fill.go`): predlog vrste `fill` menja `*` spiskom kolona ili upisuje spisak za `INSERT`. Ako kolone makar jedne tabele nisu poznate, ne nudi se ništa, jer bi delimičan spisak bio pogrešan. Koje kolone server sam popunjava kaže `NameColumn.Auto`, a koje `SELECT *` ne vraća `NameColumn.Hidden`. Enter ovaj predlog ne prihvata dok ga korisnik ne izabere. Uz `VALUES (` potpis pokazuje kolone, a kod širokih tabela samo devet oko kursora.
- **Parovi** (`pair.go`): `PairAt` radi nad tokenima, pa zagrade u stringovima i komentarima ne smetaju, a par ne prelazi `GO`. Editor pita worker tek kad je kursor uz zagradu, `BEGIN`, `CASE` ili `END`.
- **Velika slova** (`upper.go`): T-SQL reč se posle razmaka, zagrade ili novog reda piše velikim slovima, kao poseban korak za Ctrl+Z. Menja se samo ono što na tom mestu ne može biti ime: rezervisane reči uvek, funkcije pred zagradom, a nerezervisane reči samo iza određenih reči. Tip podatka se menja samo tamo gde se tip i piše (`CAST(x AS date)`, `DECLARE`, definicija kolone), jer i kolona može da se zove `date`. `sysname`, `geography`, `geometry` i `hierarchyid` ostaju malim slovima: server ih traži po imenu, pa ih instanca osetljiva na velika i mala slova možda ne bi našla. Nalepljen tekst se ne menja.
- **Find/Replace** (`find.js`, `search.js`; samo u browseru): traka iznad editora (`Ctrl+F`, `Ctrl+H`), a poslednja pretraga važi za sve tabove. Pogoci se boje u posebnom sloju ispod teksta (`.marks`). Trenutni pogodak je selekcija editora, kao u SSMS-u, pa ga i Execute vidi kao selekciju. Cela reč računa `@`, `#` i `$` kao deo imena, pa `Id` ne nalazi `@Id`. Regex radi u posebnom Worker-u i prekida se posle 2 s, jer loš izraz inače može da zaustavi stranicu. U zameni rade `$1`, `${ime}`, `$&`, `\n` i `\t`. Replace All je jedna izmena, dakle jedan `Ctrl+Z`. Za 100 i više linija ide preko `insertHTML`, jer `insertText` u Chromium-u usporava sa kvadratom broja linija (2.000 linija oko 8 s); posle toga se proverava da je tekst tačno onaj koji treba.
- **Izvoz rezultata** (`results/export.js`, `core/zip.js`; samo u browseru): fajl se pravi od redova koji su već u gridu, pa se upit ne izvršava ponovo. Dok upit radi, izvoz nije dostupan. Server uz kolonu šalje `kind` (`number`, `bool`, `date`, `time`, `datetime`, `datetimeoffset`), pa UI ne tumači tipove engine-a (ADR-0006). CSV: UTF-8 sa BOM-om, `NULL` je prazno polje, a prazan string `""`. JSON: brojevi zadržavaju sve cifre, `bit` je `true`/`false`, datumi su ISO 8601, a kolone istog imena dobijaju sufiks (`Id`, `Id_2`). XLSX: brojevi preko 15 cifara, datumi pre marta 1900. i `datetimeoffset` idu kao tekst, jer ih Excel ne može čuvati bez gubitka; preko 1.048.575 redova nastavlja se na novom listu. Vrednosti skraćene zbog ograničenja grida (65.535 znakova, XML 2 MB) ili Excel ćelije (32.767) prijavljuju se u Messages.
- **Pretraga objekata** (`engine.Searcher`, `mssql/search.go`, `explorer/search.js`): poziv `search` preko Object Explorer konekcije. Poredi bez obzira na velika i mala slova i akcente (`sifra` nalazi `Šifra`), u bazi bilo koje kolacije. Ceo server se pretražuje po 3 baze odjednom, a baza koja ne može da se pročita navodi se u rezultatu. Svaki pogodak nosi putanju kroz stablo, pa klijent ne zna gde se koja vrsta objekta nalazi. Najviše 300 pogodaka.
- **Okruženja i potvrda na prod-u** (ADR-0007 §3): okruženje je polje sačuvane konekcije (`store.Profile.Environment`) i stiže klijentu uz `opened` i `oe-connected`; `core/env.js` ga pamti po konekciji. Pre izvršavanja na prod-u server aplikacije traži opasne naredbe (`engine.RiskFinder`, `tsql.Risks`) i, ako ih ima, ne izvršava ništa nego šalje `confirm`; klijent posle potvrde šalje istu skriptu sa `confirmed`. Provera je na serveru da ne zavisi od WASM-a. Pita se za `DROP`, `TRUNCATE`, `ALTER`, `DELETE`/`UPDATE` bez `WHERE`, `MERGE` sa `WHEN NOT MATCHED BY SOURCE` bez dodatnog uslova, `RESTORE`, `KILL`, `SHUTDOWN`, `RECONFIGURE`, `DENY`/`REVOKE`, opasne `DBCC` i za SQL u stringu (`EXEC ('...')`, `sp_executesql N'...'`). Kad podaci mogu da se izgube, kuca se ime baze (uzima se u obzir `USE` u skripti). Ne pita se za `#temp` i `@tabele`, Parse ni procenjeni plan. Ne vidi se šta radi procedura koja se poziva ni SQL sastavljen u promenljivoj: ovo je pomoć korisniku, a ne zaštita (ADR-0009).
- **Execute posle pretrage:** pogodak je selekcija, a Execute izvršava selekciju. Ako je selekciju napravio Find (`Find.madeSelection`), prvo se bira: cela skripta ili samo pogodak, na svakoj konekciji.
- **Istorija upita** (`internal/history`, `features/history/history.js`): jedan fajl po vlasniku, `data/history/<hash>.jsonl`, dozvole `0600`, pun tekst (ADR-0011). Upisuje server aplikacije, pre početka izvršavanja, a na kraju dopisuje ishod, trajanje i broj redova; ako se aplikacija prekine, stavka ostaje kao „Not finished“. Parse i procenjeni plan se ne upisuju. Pri zatvaranju taba čuva se i njegov tekst, ako nije u fajlu ni već izvršen. Kad fajl pređe 32 MB, skraćuje se na najnovijih 16 MB (najviše 10.000 stavki). Od skripte preko 4 MB čuva se samo početak. Greška pri upisu ne zaustavlja upit. Vlasnik vidi i briše samo svoju istoriju. Izmene iz Edit Top 200 i dijagrama nisu u istoriji.
- **Query options** (ADR-0010 §2; `mssql/options.go`, `query/options.js`): engine opisuje opcije (`Capabilities.Options`, `OptionPresets`), a klijent od toga crta dijalog, pa ne zna nijednu SET naredbu. Tab pamti samo ono što nije podrazumevano i šalje to uz `open` (i posle ponovnog povezivanja) ili porukom `options`; `SetOptions` tada postavlja sve opcije, izmenjene i ostale. Ako ne uspe, važe stare opcije, a skripta koja čeka se ne izvršava. `SET` u skripti i dalje menja sesiju, kao u SSMS-u, a dijalog to ne vidi. Timeout meri server aplikacije, za svaki batch posebno. Podrazumevane opcije za nove tabove su u `localStorage` browsera.
- **Results to Text** (`results/text-result.js`): isti redovi kao za grid, ispisani u kolonama, sa porukama na mestu gde su stigle. Kolona je široka koliko i njene vrednosti (SSMS uzima širinu tipa), a vrednost se seče na 256 znakova (Options…). Prikazuje se do 50.000 redova po izvršavanju, uz poruku koliko ih je izostavljeno.
- **Statistics** (`mssql/statistics.go`, `results/statistics.js`): engine prepoznaje poruke po broju (3612, 3613, 3615, 3642) i uz `Message` šalje i brojeve (`Message.Stats`), sa nazivima kolona kako ih je server napisao, pa radi na svakom jeziku. Tekst ostaje i u Messages. Klijent grupiše po liniji i proceduri; vreme naredbi u proceduri ne ulazi u zbir, jer ga već sadrži `EXECUTE`.
- **Vrednost u tabu** (`document/`): `format.js` uvlači i boji XML i JSON nad samim tekstom, bez parsiranja u objekte, pa se cifre i dupli ključevi ne menjaju. Tab je `Editor` u režimu samo za čitanje. Delovi rezultata `FOR XML`/`FOR JSON` spajaju se u gridu u jednu vrednost. Showplan i `.sqlplan` fajl otvara `plan/plan-tab.js`. Ovi tabovi se ne čuvaju posle ponovnog učitavanja stranice.
- **List Indexes** (`mssql/index_list.go`): engine piše upit, a klijent ga otvara u novom tabu i izvršava, kao Select Top 1000. Koristi samo kataloške poglede, pa ne traži `VIEW DATABASE STATE`.
- **Fajlovi** (`query/files.js`): na lokalnoj mašini i preko HTTPS-a koristi se File System Access API, pa Save piše u isti fajl; inače je Save preuzimanje. Kodni raspored (UTF-8 sa BOM-om ili bez, UTF-16) i `CRLF` ostaju kakvi su bili. Fajl koji nije Unicode čita se kao Windows-1250, uz poruku. Pre upisa se proverava da li ga je neko drugi menjao. Posle ponovnog učitavanja stranice pravo na upis je izgubljeno, pa prvi Save pita za mesto. Skripta preko 1 MB se ne čuva u browseru, pa se ni veza sa fajlom ne vraća, da se fajl ne bi prepisao.
- **Promena baze i Parse:** poruka `use` menja bazu na konekciji taba (`DatabaseSwitcher`), odgovor je `database`. `F5` pritisnut u međuvremenu čeka odgovor, a ako promena ne uspe, skripta se ne izvršava. Parse je `execute` sa `plan: "parse"` (`Features.Parse`, `SET PARSEONLY ON`).
- Predlog se prihvata samo sa Tab, Enter ili klikom. Gde korisnik možda piše novo ime (alias), Enter ne prihvata ništa.
- Ograničenje auto-osvežavanja IntelliSense keša (ADR-0008 §3): „verzija šeme“ iz `sys.objects` ne vidi izmene korisničkih tipova (`sys.types`), XML šema ni prava. Za njih ostaje osvežavanje posle sopstvenog DDL-a i ručni refresh.

### 3.6 Skladište (`internal/store`)
- Bez eksterne baze. Koristi se jedan JSON fajl u data direktorijumu, upisan atomski (temp fajl, pa rename).
- **Nema korisnika aplikacije** (ADR-0016). Čuvaju se heševi ključeva browsera kojima se veruje u lokalnom režimu.
- **Profili konekcija:** pripadaju lokalnom vlasniku ili, preko mreže, browseru (ADR-0016). Sačuvane lozinke ka bazama se šifruju AES-256-GCM, sa ID-om vlasnika i profila kao additional data. Sačuvana lozinka važi samo za svoj server i login: kad se u Connect prozoru promeni jedno od ta dva, mora ponovo da se ukuca. Ključ dolazi iz `GODBM_MASTER_KEY` ili iz fajla ključa sa dozvolama 0600.
- Istorija upita i podešavanja čuvaju se po vlasniku konekcija (ADR-0016).

## 4. Frontend (`web/`)

Bez frameworka, ali sa jasnom strukturom:
```
web/
  index.html
  css/            tokens.css (boje, teme: light/dark), layout.css, components/*.css
  js/
    core/         dom.js (h() helper), events.js (pub/sub), store.js (reaktivno stanje),
                  api.js (fetch + CSRF), ws.js (reconnect, multiplex po tabu), keys.js (prečice)
    ui/           naši Web Components (Custom Elements, nativni u browseru):
                  <g-splitter> <g-tabs> <g-tree> <g-grid> <g-menu> <g-dialog> <g-toolbar> <g-statusbar>
    editor/       naš kod editor: lexer.js, highlighter, cursor/selection, undo/redo,
                  find/replace, brace matching; IntelliSense UI (popup, hover, potpisi)
    wasm/         tsql.wasm.gz (cmd/tsqlwasm, iz internal/lang/tsql) + wasm_exec.js; worker je
                  js/features/query/tsql.worker.js: lekser i analizator (bojenje, IntelliSense) van glavnog threada
    features/     generičko: object-explorer/, query/, results/{grid,json,kv,stream}/, plan/, activity/, designer/ ...
    engines/      registry.js + po engine-u mali modul: jezik editora, ikone, posebni viewer-i (ADR-0006)
    app.js        bootstrap
```

Najveće komponente koje sami pravimo, poređane po težini:
1. **Kod editor.** Tekst se drži u modelu (niz linija), a renderuju se samo vidljive linije (virtualizacija). Unos ide preko skrivenog `<textarea>` (IME i clipboard rade nativno). Prvi korak je overlay (`textarea` sa obojenim `<pre>` ispod) za MVP, a puni sopstveni editor dolazi kad zatreba (ADR-0004).
2. **Virtuelni data grid.** Milioni redova, fiksni header, promena širine kolona, selekcija ćelija i opsega, kopiranje sa i bez headera, NULL prikaz, editovanje (Edit Top 200).
3. **Vizuelizacija execution plana.** Parsira se showplan XML (`DOMParser`), crta SVG stablo operatora, a tooltip prikazuje cenu, broj redova i upozorenja.
4. **Docking layout.** Splitteri, tabovi i paneli koji se mogu zatvoriti. Raspored se pamti u `localStorage`.

**Prozori** (`core/windows.js`): svaki prozor browsera ima svoje tabove i svoje servere u stablu. Tabovi zatvorenog prozora prelaze u sledeći koji se otvori (Web Locks govori koji su prozori još otvoreni).

**Granice grida i editora:** browser ne crta element viši od 17 do 33 miliona piksela, pa se preko 15 miliona redovi pomeraju srazmerno traci (`Grid.ratio`); crtaju se samo vidljivi redovi i kolone. Kucanje u skripti od 20.000 linija traje oko 0,2 s po slovu, jer `textarea` računa raspored celog teksta; to rešava tek sopstveni editor (ADR-0004).

**Osvežavanje (odluka 2026-12-25):** `F5` u upitu je uvek Execute, a u Object Explorer-u (kad ima fokus) Refresh. `F5` i `Ctrl+R` nikad ne osvežavaju stranicu, jer bi to prekinulo sve sesije tabova; u dijalogu i meniju ne rade ništa. Redovi u Edit Top 200 čitaju se ponovo samo dugmetom Refresh. Novu verziju otvorena stranica primeti po polju `build` iz `/api/state` i nudi dugme Reload, uz upozorenje na upite koji rade, otvorene transakcije i nesačuvane izmene.

Prečice treba da prate SSMS jer su korisnicima ugrađene u prste: `F5`/`Ctrl+E` izvrši, `Ctrl+L` estimated plan, `Ctrl+M` actual plan, `Ctrl+R` sakrij rezultate, `Ctrl+K Ctrl+C` komentar, `Alt+Break` cancel, `Ctrl+N` novi upit.

Browser ne dozvoljava neke prečice (`Ctrl+N`, `Ctrl+W`, `Ctrl+T`). Za njih postoje alternative, a za radnu verziju opcioni „app mode“ (PWA instalacija, u kojoj browser propušta više prečica).

## 5. Bezbednost

| Pretnja | Mera |
|---|---|
| Neovlašćen pristup alatu = pristup bazama | Podrazumevano sluša na `127.0.0.1`, a nov browser ulazi samo preko jednokratnog linka; van loopback-a samo HTTPS, prijava na SQL Server i obavezan spisak servera (ADR-0016) |
| Krađa sesije | `HttpOnly` + `Secure` + `SameSite=Strict` kolačić; rotacija ID-a pri prijavi; idle timeout. Kolačić nije dovoljan: traži se i ključ strane iz `localStorage` (ADR-0016) |
| CSRF | Token po sesiji za sve ne-GET zahteve; provera `Origin` na WebSocket handshake-u |
| XSS (podaci iz baze u UI) | Nikad `innerHTML` sa podacima, samo `textContent`; strog CSP bez inline skripti (`script-src 'self' 'wasm-unsafe-eval'`: dozvoljen je samo WASM sa našeg servera, ne `eval`) |
| Curenje lozinki ka bazama | AES-GCM šifrovanje u mirovanju; lozinke se nikad ne vraćaju klijentu; ne loguju se |
| Tajne u tekstu upita (`CREATE LOGIN ... PASSWORD`, ključevi, sertifikati) | Audit log i istorija čuvaju pun tekst (ADR-0011): fajlovi `0600`, čita ih samo onaj ko ima pristup data direktorijumu; data direktorijum je osetljiv podatak. Tekst upita nikad ne ide u `slog` |
| Korisnik dobije više prava nego u SSMS-u | Prava određuje samo SQL Server, preko naloga konekcije; aplikacija ne dodaje ni ne zaobilazi prava (ADR-0009) |
| Saobraćaj | Ugrađen TLS (`-tls-cert`, `-tls-key`, inače self-signed u `data/tls/`), HSTS; iza reverse proxy-ja (`--trust-proxy`) kasnije |
| Brute force | Preko mreže rate limit odbijenih prijava po IP adresi i SQL login-u |
| Server-side putanje (backup/restore) | Putanje važe na SQL Server mašini; UI to jasno označava |

## 6. Konfiguracija i deploy
- Flagovi i env promenljive (`GODBM_ADDR`, `GODBM_DATA_DIR`, `GODBM_MASTER_KEY`, `GODBM_TLS_CERT` ...), bez config framework-a.
- `deploy/Dockerfile`: multi-stage build, finalni image je `scratch` ili `distroless/static`, a binarni fajl se gradi sa `CGO_ENABLED=0`.
- `deploy/dev/docker-compose.yml`: SQL Server Developer za razvoj (na GODockerHV).
- Health endpoint `GET /healthz`. Prometheus metrike (`/metrics`) kasnije, u tekstualnom formatu koji pišemo ručno.

## 7. Testiranje
- **Unit:** `go test ./...` za lekser, splitter, WebSocket frame-ove, šifrovanje i middleware.
- **Integracioni:** build tag `integration`, rade protiv pravog SQL Servera (`GODBM_TEST_DSN`). Pokrivaju Object Explorer upite, više result set-ova, poruke, cancel i tipove podataka (svi MSSQL tipovi: `datetimeoffset`, `sql_variant`, `hierarchyid`, `geography`, `xml`, `varbinary(max)` ...).
- **Frontend:** mali sopstveni test runner (`web/test/index.html`) za čiste module (lekser, store, grid model).
- **Ručna regresija:** checklist u `docs/FEATURES.md` po fazama.
