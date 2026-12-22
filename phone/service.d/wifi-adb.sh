#!/system/bin/sh
# Magisk service.d: ADB over Wi-Fi on port 5555, only for the IPs listed in
# /data/adb/adb_allow_ips (one per line). The firewall goes up before the port opens.
ALLOW=/data/adb/adb_allow_ips
LOG=/data/local/tmp/wifi-adb.log

firewall() {
  for t in iptables ip6tables; do
    $t -w 5 -N adb_tcp 2>/dev/null
    $t -w 5 -F adb_tcp || return 1
    $t -w 5 -A adb_tcp -i lo -j ACCEPT || return 1
  done
  while read -r ip; do
    [ -n "$ip" ] && { iptables -w 5 -A adb_tcp -s "$ip" -j ACCEPT || return 1; }
  done <"$ALLOW"
  for t in iptables ip6tables; do
    $t -w 5 -A adb_tcp -j DROP || return 1
    $t -w 5 -C INPUT -p tcp --dport 5555 -j adb_tcp 2>/dev/null ||
      $t -w 5 -I INPUT -p tcp --dport 5555 -j adb_tcp || return 1
  done
}

in_place() {
  iptables -w 5 -C INPUT -p tcp --dport 5555 -j adb_tcp 2>/dev/null &&
    ip6tables -w 5 -C INPUT -p tcp --dport 5555 -j adb_tcp 2>/dev/null
}

{
  until [ "$(getprop sys.boot_completed)" = 1 ]; do sleep 2; done
  if [ "$(getprop ro.adb.secure)" != 1 ] || ! firewall; then
    echo "$(date) firewall or ro.adb.secure check failed, port stays closed" >>"$LOG"
    exit 1
  fi
  setprop service.adb.tcp.port 5555
  setprop ctl.restart adbd
  echo "$(date) port 5555 open for: $(tr '\n' ' ' <"$ALLOW")" >"$LOG"
  # netd can rebuild the INPUT chain and drop our rule.
  while sleep 30; do
    in_place || { firewall && echo "$(date) firewall restored" >>"$LOG"; }
  done
} </dev/null >/dev/null 2>&1 &
