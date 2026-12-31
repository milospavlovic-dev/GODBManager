# Runs in a terminal of the user: a file that is there until the servers are
# done, script (base64), account or "", host port...
mark=$1 script=$2 user=$3
shift 3
trap 'rm -f "$mark"' EXIT
bad=0
while [ $# -gt 1 ]; do
  host=$1 port=$2
  shift 2
  as=$user
  while :; do
    printf '\n\033[1m== %s%s\033[0m\n' "${as:+$as@}" "$host"
    ssh -t -o ConnectTimeout=10 -p "$port" ${as:+-l "$as"} -- "$host" \
      "sh -c 'f=\$(mktemp) && echo $script | base64 -d > \"\$f\" && sudo bash \"\$f\"; s=\$?; rm -f \"\$f\"; exit \$s'"
    s=$?
    if [ $s = 0 ]; then user=$as; break; fi
    if [ $s = 255 ]; then
      printf '\n\033[31mSSH could not log in to %s. The reason is above.\033[0m\n' "$host"
    else
      printf '\n\033[31mThe script did not finish on %s. It needs an account that may use sudo.\033[0m\n' "$host"
    fi
    printf 'Type another account, press Enter to try again, or type - to leave this server out: '
    IFS= read -r a || exit 1
    case $a in
      -) bad=1; break ;;
      -*) printf 'That is not an account.\n' ;;
      ?*) as=$a ;;
    esac
  done
done
rm -f "$mark"
if [ $bad = 0 ]; then
  printf '\n\033[32mAll servers are ready. Compare the keys above with the ones in GODBManager.\033[0m\n'
else
  printf '\nSome servers were left out.\n'
fi
printf 'Press Enter to close this window. '
read -r a
