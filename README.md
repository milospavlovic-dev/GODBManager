<img src="web/icon.svg" width="96" alt="">

# GODBManager

Work with Microsoft SQL Server from a web browser, on Linux, in the way
you know from SQL Server Management Studio: Object Explorer, query tabs,
execution plans, backups, restores and jobs. It is one program with no
other parts to install.

![A query and its results](docs/screenshots/query.png)

> **Status:** first release, for Linux. It is developed and tested against
> SQL Server 2022 on Linux, and against SQL Server 2025 on Windows for
> Always On.
>
> SQL Server is the first engine, not the only one: PostgreSQL, MySQL and
> Redis are planned next. This version works with SQL Server only.
>
> Linux is the first system. Releases for Windows, then macOS, are planned.

## Why

SSMS runs only on Windows. GODBManager is for people who manage SQL Server
from Linux and want the same everyday tools, without a Windows machine for
it. It does not try to replace SSMS: many of its less used parts are not
here (see [What is missing](#what-is-missing)).

Two rules hold everywhere:
- **You see the T-SQL first.** Dialogs that create or change something show
  the script that will run.
- **SQL Server decides what you may do.** GODBManager has no users or roles
  of its own; it works with the rights of the login you connect with.

## Features

**Queries**
- Tabs with a session each, `GO`, several result sets, messages, cancel,
  Results to Text; the tab says on which server, in which database and as
  which login it runs.
- IntelliSense: tables, columns through aliases, `JOIN` conditions from
  foreign keys, `#temp` tables, CTEs and variables, parameters of
  functions and procedures.
- Estimated and actual execution plans, missing index suggestions,
  `.sqlplan` files; statistics of I/O and time for each statement.
- Save results as CSV, JSON or Excel; history of the queries you ran.
- Environments: mark a connection as development, test or production. It
  colors the tabs and the status bar, and production asks before `DROP`,
  `ALTER`, `DELETE` without `WHERE` and the like.

**Objects**
- Object Explorer, search by name or in the code, Script As, a script of a
  whole database, database diagrams.
- Edit Top 200 Rows, with the script shown before anything is written.

**Administration**
- Backup, and restore from the backup history or from files: to the last
  backup, a chosen one or a point in time, with the chain worked out for
  you.
- Maintenance plans that run in SQL Server Agent: CHECKDB, backup, indexes
  and statistics, clean-up, T-SQL, each part with its schedule.
- SQL Server Agent jobs with steps, schedules and history; operators;
  Database Mail.
- Logins, users and their roles, and the repair of orphaned users.
- Activity Monitor: processes, blocking, waits, file I/O and expensive
  queries.
- Always On availability groups: a dashboard, a wizard for a new group,
  its properties, listeners, planned and forced failover, repair of a stuck
  replica; on Windows clusters, on Pacemaker and without a cluster. Adding
  a replica or a database to an existing group is not there yet.

| Actual execution plan | Database diagram | Activity Monitor |
|---|---|---|
| ![Execution plan](docs/screenshots/plan.png) | ![Database diagram](docs/screenshots/diagram.png) | ![Activity Monitor](docs/screenshots/activity.png) |
| **Restore** | **Maintenance plan** | **Always On dashboard** |
| ![Restore](docs/screenshots/restore.png) | ![Maintenance plan](docs/screenshots/maintenance.png) | ![Always On dashboard](docs/screenshots/alwayson.png) |

## Requirements

- Linux on x86_64, and a current web browser.
- SQL Server 2017 or newer. It is tested on SQL Server 2022 on Linux and
  on SQL Server 2025 on Windows; the other versions have not been tested.
- SQL Server login, or Windows login with a typed name and password:
  `user@domain.name` signs in with Kerberos, `DOMAIN\user` with NTLM.
  Kerberos needs the name of the server (not its IP address), the DNS of the
  domain on this computer, and the SPNs of SQL Server in the domain.
  Microsoft Entra ID is not supported.

## Install

Download `GODBManager-<version>-linux-amd64.tar.gz` and `SHA256SUMS` from the
[releases](https://github.com/milospavlovic-dev/GODBManager/releases), then:

```bash
sha256sum -c SHA256SUMS
tar xzf GODBManager-*-linux-amd64.tar.gz
cd GODBManager-*-linux-amd64
./install.sh --desktop
```

That needs no `sudo`. Program and data go to `~/GODBManager`, and GODBManager
is in the application menu. Only your computer can reach it. It keeps
running after you close the browser, so that long jobs can end.

To update, run the `install.sh` of the new package. To remove it,
`./install.sh --uninstall`; your data stays in the folder.

### For several people

```bash
sudo ./install.sh --service --servers "sql01;sql02,1500"
```

This makes a systemd service on port 7080, with HTTPS and a certificate it
makes itself. `--servers` lists the SQL Servers people may connect to. They
get in with their SQL Server login, and each browser has its own saved
connections. The settings, also for your own certificate, are in
`/etc/godbmanager.conf`.

## Build and run

You need `make`, `curl` and `git`. Go is unpacked into the project folder
and changes nothing on your system:

```bash
git clone <this repository> GODBManager
cd GODBManager
mkdir -p .tools
curl -sSL https://go.dev/dl/go1.27.5.linux-amd64.tar.gz | tar -C .tools -xz
make build
./bin/godbmanager
```

It prints a link. Open it once in your browser: it lets that browser in,
because other users of the same computer can reach the port too. After
that, `http://127.0.0.1:7080/` is enough. Then connect to a server as in
SSMS.

Run it from the same folder each time, or say where its data is with
`-data`: saved connections, history and keys are kept there, in `data` by
default.

| Option | Variable | Default | Meaning |
|---|---|---|---|
| `-addr` | `GODBM_ADDR` | `127.0.0.1:7080` | the address it listens on |
| `-data` | `GODBM_DATA_DIR` | `data` | connections, history, keys |
| `-servers` | `GODBM_SERVERS` | | the servers it may connect to, separated by `;` |
| `-domains` | `GODBM_DOMAINS` | | more domains of Windows logins; those of `-servers` are always allowed |
| `-tls-cert`, `-tls-key` | `GODBM_TLS_CERT`, `GODBM_TLS_KEY` | | your certificate |

With an address other than `127.0.0.1` it uses HTTPS only and needs
`-servers`. `make installation` makes the package, in `dist`.

## Security

- Do not make the port reachable from the internet; from outside, use a
  VPN.
- Saved passwords are encrypted. In local use the key is in the data
  folder, so protect that folder as you would a password file.
- The history and the audit log hold the full text of the queries you ran,
  with any data written in them.

## What is missing

- Releases for Windows and macOS (planned), and Linux on ARM.
- Designers for tables, views and indexes; Query Store; Extended Events;
  permissions (`GRANT` / `DENY`); alerts.
- Database Mail has been tested only with a test mail server, without TLS.
- Other engines: PostgreSQL, MySQL and Redis are planned. The program is
  built for more than one: each engine is a separate part behind a common
  interface, and the screens show only what that engine can do.

## Development

```bash
make test        # Go tests
make test-web    # tests of the frontend, needs Node
make vet
```

The program is written in Go with its standard library and the
[go-mssqldb](https://github.com/microsoft/go-mssqldb) driver, and in plain
JavaScript without a framework or a build step. The design documents are in
Serbian: [architecture](docs/ARCHITECTURE.md) and [decisions](docs/adr/).

## How it was built

GODBManager comes from more than 20 years of work as a SQL Server DBA, and
from wanting the everyday parts of SSMS on Linux.

I built GODBManager with **Claude Code** (Anthropic) as the developer. I
decide what it does and how it should behave, from my own work as a SQL
Server DBA, and I try each feature before it is accepted. Claude Code
writes the Go and JavaScript code, the tests and most of the documentation.

The larger decisions are written down, with their reasons, in
[docs/adr](docs/adr/). The tests also run against real SQL Servers, with
backups, restores and failovers of availability groups.

## License

Copyright (C) 2026 Milos Pavlovic

GODBManager is free software, licensed under the
[GNU Affero General Public License v3.0 only](LICENSE) (AGPL-3.0-only).
You may use, study, change and share it. If you distribute a changed
version, or let others use it over a network, you must make your source
code available under the same license.

**Commercial license.** To build GODBManager into a product without the
AGPL's obligations, a separate commercial license is available. Contact
me through my GitHub profile.

GODBManager is not a Microsoft product. SQL Server is a trademark of
Microsoft.
