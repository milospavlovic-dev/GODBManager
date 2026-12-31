#!/bin/bash
# Installs GODBManager, or puts a newer version over the one that is here.
#
#   ./install.sh --desktop [--dir FOLDER] [--port PORT]
#       For the machine you sit at, no sudo. Program and data go to one folder
#       (~/GODBManager), with an entry in the application menu. Only this
#       machine can reach it.
#   sudo ./install.sh --service [--servers "sql01;sql02,1500"] [--port PORT]
#       For several people: a systemd service with HTTPS, under a user of its
#       own. Settings are in /etc/godbmanager.conf, data in
#       /var/lib/godbmanager.
#   ./install.sh --uninstall [--dir FOLDER]      the desktop one
#   sudo ./install.sh --uninstall --service      the service
#       Removes the program and leaves the data.
#
# Without --desktop or --service it asks. An update keeps data and settings.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
unit=/etc/systemd/system/godbmanager.service
conf=/etc/godbmanager.conf
bin=/usr/local/bin/godbmanager
mark="# Written by the install.sh of GODBManager."

die() { echo "install.sh: $*" >&2; exit 1; }
usage() { sed -n '2,/^set -/{/^set -/d;s/^# \{0,1\}//;p}' "${BASH_SOURCE[0]}"; }

mode='' remove='' dir='' port='' servers=''
while [ $# -gt 0 ]; do
  case "$1" in
    --desktop|--service) mode=${1#--} ;;
    --uninstall) remove=1 ;;
    --dir|--port|--servers)
      [ $# -ge 2 ] || die "$1 needs a value"
      printf -v "${1#--}" %s "$2"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "I don't know $1; see --help" ;;
  esac
  shift
done

if [ -n "$port" ] && { ! [[ $port =~ ^[1-9][0-9]{0,4}$ ]] || [ "$port" -gt 65535 ]; }; then
  die "the port is a number from 1 to 65535, not '$port'"
fi

if [ -z "$mode" ] && [ -z "$remove" ]; then
  [ -t 0 ] || die "say --desktop or --service"
  echo "GODBManager can be installed in two ways:"
  echo "  1) Desktop: for the machine you sit at. Only this machine can reach it."
  echo "  2) Service: for several people over the network, with HTTPS. Needs sudo."
  while [ -z "$mode" ]; do
    read -r -p "1 or 2: " answer || exit 1
    case "$answer" in 1) mode=desktop ;; 2) mode=service ;; esac
  done
fi
mode=${mode:-desktop}

if [ -z "$remove" ]; then
  [ "$(uname -s) $(uname -m)" = "Linux x86_64" ] || die "this package is for Linux on x86_64"
  [ -f "$here/godbmanager" ] || die "the program is not next to this script; unpack the whole package"
fi

# ---------------------------------------------------------------- desktop

apps=${XDG_DATA_HOME:-$HOME/.local/share}/applications
entry=$apps/godbmanager.desktop

# running prints the processes of the program in $dir, also after its file has
# been replaced.
running() {
  local p exe
  for p in /proc/[0-9]*; do
    exe=$(readlink "$p/exe" 2>/dev/null) || continue
    [ "${exe% (deleted)}" = "$dir/godbmanager" ] && echo "${p#/proc/}"
  done
  return 0
}

stop_running() {
  local pids; pids=$(running)
  [ -n "$pids" ] || return 0
  # shellcheck disable=SC2086 # one word for each process
  kill $pids 2>/dev/null || true
  for i in $(seq 2500); do # as long as it may wait for a failover to end
    [ -z "$(running)" ] && return 0
    [ "$i" != 20 ] || echo "Waiting for it to finish what must not stop halfway..."
    sleep 0.25
  done
  die "GODBManager is still running (process $pids)"
}

if [ "$mode" = desktop ]; then
  [ "$(id -u)" != 0 ] || die "install the desktop version as yourself, without sudo"
  if [ -z "$dir" ] && [ -f "$entry" ]; then
    dir=$(sed -n 's/^Path=//p' "$entry") # where it is now
  fi
  dir=$(realpath -m -- "${dir:-$HOME/GODBManager}")
  case "$dir" in *[!A-Za-z0-9/._+@-]*) die "the folder may have only letters without accents, digits and / . _ + @ -: $dir" ;; esac

  if [ -n "$remove" ]; then
    [ -f "$dir/godbmanager-open" ] || die "GODBManager is not in $dir; say where with --dir"
    stop_running
    for f in godbmanager godbmanager-open icon.svg port godbmanager.log LICENSE THIRD-PARTY-LICENSES.txt; do
      rm -f "${dir:?}/${f:?}"
    done
    grep -qsxF "Path=$dir" "$entry" && rm -f "${entry:?}"
    if rmdir "$dir" 2>/dev/null; then echo "Removed."; else echo "Removed. Your data is still in $dir"; fi
    exit 0
  fi

  # An uninstall leaves the folder data; ours has one of these files.
  if [ -e "$dir" ] && [ ! -f "$dir/godbmanager-open" ] && [ -n "$(ls -A "$dir")" ] &&
     ! { [ "$(ls -A "$dir")" = data ] && [ -f "$dir/data/godbmanager.json" -o -f "$dir/data/master.key" ]; }; then
    die "$dir has other files in it; choose another folder with --dir"
  fi
  port=${port:-$(cat "$dir/port" 2>/dev/null || echo 7080)}

  if [ -n "$(running)" ]; then
    now=$(cat "$dir/port" 2>/dev/null || echo 7080)
    answer=n
    if [ -t 0 ]; then
      echo "GODBManager is running. A restart closes its open sessions and transactions."
      read -r -p "Stop it now? [y/N] " answer || true
    fi
    case "$answer" in
      [yY]*) stop_running ;;
      *) echo "It is left running; the new version comes with its next start."
         [ "$port" = "$now" ] || die "to change the port, stop it first" ;;
    esac
  fi

  mkdir -p "$dir" "$apps"
  chmod 700 "$dir"
  # A new file each time: a program that runs cannot be written over.
  for f in godbmanager godbmanager-open; do install -m 755 "$here/$f" "$dir/$f.new"; mv -f "$dir/$f.new" "$dir/$f"; done
  install -m 644 "$here"/{icon.svg,LICENSE,THIRD-PARTY-LICENSES.txt} "$dir/"
  echo "$port" > "$dir/port"
  cat > "$entry" <<EOF
[Desktop Entry]
Type=Application
Name=GODBManager
Comment=Manage SQL Server in the browser
Exec=$dir/godbmanager-open
Path=$dir
Icon=$dir/icon.svg
Terminal=false
Categories=Development;Database;
EOF
  echo "Installed: $("$dir/godbmanager" -version), in $dir"
  echo "Start it from the application menu, or with $dir/godbmanager-open"
  exit 0
fi

# ---------------------------------------------------------------- service

[ "$(id -u)" = 0 ] || die "the service needs sudo"
[ -d /run/systemd/system ] || die "systemd does not run here"
[ -z "$dir" ] || die "--dir is only for the desktop version"

if [ -n "$remove" ]; then
  grep -qsxF "$mark" "$unit" || die "there is no service made by this script"
  systemctl disable --now godbmanager
  rm -f /etc/systemd/system/godbmanager.service /usr/local/bin/godbmanager
  rm -f /usr/local/share/doc/godbmanager/LICENSE /usr/local/share/doc/godbmanager/THIRD-PARTY-LICENSES.txt
  rmdir /usr/local/share/doc/godbmanager 2>/dev/null || true
  systemctl daemon-reload
  echo "Removed. Settings are still in $conf, data in /var/lib/godbmanager."
  exit 0
fi

if [ -f "$unit" ] && ! grep -qxF "$mark" "$unit"; then
  die "$unit was not made by this script; I don't want to change it"
fi

if [ -f "$conf" ]; then
  [ -z "$port$servers" ] || die "the settings are in $conf; change them there, then: systemctl restart godbmanager"
else
  if [ -z "$servers" ]; then
    [ -t 0 ] || die 'say which SQL Servers people may connect to: --servers "sql01;sql02,1500"'
    echo "Which SQL Servers may people connect to? Separate them with ; (* is any)."
    echo 'For example: sql01;sql02,1500;sql03\PROD'
    while [ -z "$servers" ]; do read -r -p "Servers: " servers || exit 1; done
  fi
  case "$servers" in *[\'$'\n']*) die "a server name cannot have a ' in it" ;; esac
  (umask 077; cat > "$conf" <<EOF
# Settings of GODBManager. After a change: systemctl restart godbmanager

# The address and port it listens on. Do not open the port to the internet.
GODBM_ADDR='0.0.0.0:${port:-7080}'

# The SQL Servers people may connect to, separated by ; (* is any).
GODBM_SERVERS='$servers'

# Windows logins (user@domain) may come from the domains of those servers,
# written with their full names, and from these, separated by ;
#GODBM_DOMAINS='other.lan'

# Your own certificate (PEM), readable by the user godbmanager-web. Without one
# it uses a certificate it makes itself, and browsers warn about it.
#GODBM_TLS_CERT='/etc/godbmanager/cert.pem'
#GODBM_TLS_KEY='/etc/godbmanager/key.pem'
EOF
  )
fi

# Not "godbmanager": that is the account for Pacemaker on a server of a cluster.
id godbmanager-web >/dev/null 2>&1 ||
  useradd --system --user-group --home-dir /var/lib/godbmanager --shell "$(command -v nologin || echo /usr/sbin/nologin)" godbmanager-web
install -m 755 "$here/godbmanager" "$bin.new"
mv -f "$bin.new" "$bin"
install -D -m 644 -t /usr/local/share/doc/godbmanager "$here/LICENSE" "$here/THIRD-PARTY-LICENSES.txt"

cat > "$unit" <<EOF
$mark
# Settings are in $conf.
[Unit]
Description=GODBManager, SQL Server in the browser
After=network-online.target
Wants=network-online.target

[Service]
User=godbmanager-web
StateDirectory=godbmanager
StateDirectoryMode=0700
WorkingDirectory=/var/lib/godbmanager
EnvironmentFile=$conf
ExecStart=$bin -data /var/lib/godbmanager/data
Restart=on-failure
# A failover that runs is finished first; the program waits up to 10 minutes.
TimeoutStopSec=11min
# For a port below 1024.
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable --quiet godbmanager
systemctl restart godbmanager

# A wrong setting ends the program at once, so look a moment later.
sleep 2
if ! systemctl is-active --quiet godbmanager; then
  journalctl -t godbmanager -n 3 --no-pager -o cat >&2 || true
  die "the service did not start; correct $conf, then: systemctl restart godbmanager"
fi
port=$(sed -n "s/^GODBM_ADDR=.*:\([0-9]*\)'\{0,1\}\$/\1/p" "$conf")
echo "Installed: $("$bin" -version). It runs as a service, now and after a restart."
echo "Open https://$(hostname):${port:-7080}/ (the browser warns about the certificate until you give your own)."
echo "Settings: $conf   Messages: journalctl -u godbmanager"
