# ADR-0029: veza preko listenera

**Status:** prihvaćeno · 2026-12-28

## Kontekst
Ime servera se čitalo samo pri povezivanju. Veza preko listenera posle failover-a vodi na drugi server, a program je i dalje pisao ime starog. To ime se koristi u potvrdama, audit logu i pri izboru servera za failover.

## Odluka
- Veza je „preko listenera“ kad je adresa na koju je stigla upisana kao adresa listenera (`sys.availability_group_listener_ip_addresses`). Grupa bez klastera se ne računa: tamo je to adresa samog servera i ne seli se.
- Takva veza se na 5 sekundi pita na kom je serveru. U stablu piše `AWListener → WINSQL02`, a kad se preseli, stablo se osveži.
- **Prva izmena posle selidbe se odbija** uz poruku koja kaže gde listener sad vodi. Isto i kad server ne odgovori na pitanje. Čitanje se ne zaustavlja. Poziv koji program ne poznaje računa se kao izmena.
- Rad sa grupom (failover, popravka, brisanje, nova grupa) ide preko direktne veze sa istim serverom. Ako je nema, traži se da se korisnik poveže direktno: usred posla bi listener prešao na drugi server.
- Listener nije jedan od servera grupe: ne koristi se za automatsku popravku, pristup klasteru ni za izbor servera sa Agent-om.

## Ograničenje
Prava i mogućnosti (sysadmin, Agent) se čitaju samo pri povezivanju. Ako se login-i na serverima razlikuju, posle selidbe server sam odbije ono što nije dozvoljeno.

Pacemaker grupa kojoj je plivajuća adresa napravljena samo u klasteru, bez `ADD LISTENER` u SQL Server-u, ne prepoznaje se: SQL Server za tu adresu ne zna.
