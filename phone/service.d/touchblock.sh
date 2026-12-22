#!/system/bin/sh
# Magisk service.d: block the broken touchscreen on every boot.
# Undo: rm /data/adb/service.d/touchblock.sh, or boot in Magisk safe mode.
/data/adb/touchblock >/data/local/tmp/touchblock.log 2>&1 </dev/null &
