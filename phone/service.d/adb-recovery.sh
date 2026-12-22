#!/system/bin/sh
# Magisk service.d: on every boot make sure USB debugging is on and the trusted
# PC keys in /data/adb/recovery_adb_keys are authorized. Other PCs still need approval.
KEYS=/data/misc/adb/adb_keys
LOG=/data/local/tmp/adb-recovery.log

restore_keys() {
  while read -r key rest; do
    [ -n "$key" ] || continue
    grep -qF "$key" "$KEYS" 2>/dev/null && continue
    # A missing final newline would glue two keys together.
    [ -s "$KEYS" ] && [ -n "$(tail -c 1 "$KEYS")" ] && echo >>"$KEYS"
    echo "$key $rest" >>"$KEYS"
    echo "key restored" >>"$LOG"
  done </data/adb/recovery_adb_keys
  chown system:shell "$KEYS"
  chmod 640 "$KEYS"
  restorecon "$KEYS"
}

{
  echo "start $(date)" >"$LOG"
  restore_keys
  until [ "$(getprop sys.boot_completed)" = 1 ]; do sleep 2; done
  restore_keys
  settings put global development_settings_enabled 1
  settings put global adb_allowed_connection_time 0
  settings put global adb_enabled 1
  echo "done $(date) adb_enabled=$(settings get global adb_enabled)" >>"$LOG"
} &
