#!/bin/bash
# Lets GODBManager move an availability group in this Pacemaker cluster.
# Run it once on each server of the cluster:  sudo bash install.sh
#
# It makes the account "godbmanager" without a password. The key below can
# only start the script /usr/local/sbin/godbm-cluster, which shows the state
# of the cluster and moves the primary of a group, and nothing else.
# To take it all back: sudo userdel -r godbmanager; sudo rm /usr/local/sbin/godbm-cluster /etc/sudoers.d/godbmanager
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "Run it with sudo." >&2; exit 1; }
command -v crm_resource >/dev/null || { echo "Pacemaker is not installed here." >&2; exit 1; }

cat > /usr/local/sbin/godbm-cluster <<'SCRIPT'
#!/bin/bash
# Of GODBManager. The only argument: "status GROUP" or "move GROUP SERVER".
set -u
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
# A lost connection must not leave the move half done.
trap '' HUP PIPE
read -r what group node rest <<< "${1:-}"
name='^[A-Za-z0-9_][A-Za-z0-9_.-]*$'
no() { echo "$1" >&2; exit 2; }
[[ -z $rest && $group =~ $name ]] || no "Not allowed."
res=$(cibadmin --query --node-path --xpath "//nvpair[@name='ag_name' and @value='$group']" 2>/dev/null | grep -oP "/(clone|master)\[@id='\K[^']+" | head -n 1)
[ -n "$res" ] || no "The group $group is not in the cluster of this server, or Pacemaker does not run on it."
case $what in
status)
  [ -z "$node" ] || no "Not allowed."
  crm_mon -1
  ;;
move)
  [[ $node =~ $name ]] || no "Not allowed."
  crm_node -l | awk '{print $2}' | grep -qxF -- "$node" || no "$node is not a server of this cluster."
  role=--master
  crm_resource --help-all 2>/dev/null | grep -q -e '--promoted' && role=--promoted
  # The preference is only for this move: afterwards the cluster chooses freely.
  trap 'crm_resource --resource "$res" --clear >/dev/null 2>&1' EXIT
  crm_resource --resource "$res" --move --node "$node" $role 2>&1 || no "Pacemaker refused the move."
  crm_resource --wait --timeout=180s 2>&1 || no "The cluster did not settle in 3 minutes."
  ;;
*) no "Not allowed." ;;
esac
SCRIPT
chown root:root /usr/local/sbin/godbm-cluster
chmod 755 /usr/local/sbin/godbm-cluster

id godbmanager >/dev/null 2>&1 || useradd --system --create-home --shell /bin/bash godbmanager
home=$(getent passwd godbmanager | cut -d: -f6)
install -d -m 700 -o godbmanager -g "$(id -gn godbmanager)" "$home/.ssh"
# Each GODBManager that is used with this cluster has its own line.
keys=$home/.ssh/authorized_keys
IFS= read -r line <<'KEY'
restrict,command="sudo -n /usr/local/sbin/godbm-cluster \"$SSH_ORIGINAL_COMMAND\"" @PUBLIC_KEY@
KEY
touch "$keys"
grep -qxF -- "$line" "$keys" || printf '%s\n' "$line" >> "$keys"
chown godbmanager: "$keys"
chmod 600 "$keys"

t=$(mktemp)
echo 'godbmanager ALL=(root) NOPASSWD: /usr/local/sbin/godbm-cluster' > "$t"
visudo -cqf "$t"
install -m 440 -o root -g root "$t" /etc/sudoers.d/godbmanager
rm -f "$t"

echo "Ready. The SSH keys of this server, to compare with what GODBManager shows:"
for k in /etc/ssh/ssh_host_*_key.pub; do ssh-keygen -lf "$k"; done
