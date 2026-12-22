#!/system/bin/sh
# Magisk service.d: let LineageOS charging control (Settings > Battery) work on
# the A21s. Its service runs as "system" but the charge switch belongs to root.
# Undo: rm /data/adb/service.d/charge-limit.sh and reboot.
node=/sys/class/power_supply/battery/batt_slate_mode
until [ "$(getprop sys.boot_completed)" = 1 ]; do sleep 5; done
chown system:system "$node"
# The service gave up when its first write failed, so switch it off and on.
if [ "$(settings --lineage get system charging_control_enabled)" = 1 ]; then
  sleep 10
  settings --lineage put system charging_control_enabled 0
  sleep 3
  settings --lineage put system charging_control_enabled 1
fi
