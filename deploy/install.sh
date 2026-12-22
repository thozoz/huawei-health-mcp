#!/bin/sh
# Run as root in the Debian CT, from the folder holding kalorihuawei and
# kalorihuawei.service:  sh install.sh <phone-ip>:5555
set -eu
phone=${1:?usage: install.sh <phone-ip>:5555}
apt-get update -q
apt-get install -y -q adb ca-certificates curl
id kalorihuawei >/dev/null 2>&1 || useradd --system --home-dir /var/lib/kalorihuawei --shell /usr/sbin/nologin kalorihuawei
install -d -o root -g kalorihuawei -m 750 /etc/kalorihuawei
install -d -o kalorihuawei -g kalorihuawei -m 700 /var/lib/kalorihuawei /var/lib/kalorihuawei/.android
install -d -m 755 /var/lib/kalorihuawei-update
install -m 755 kalorihuawei /usr/local/bin/kalorihuawei
install -m 755 update.sh /usr/local/sbin/kalorihuawei-update
install -m 644 kalorihuawei.service kalorihuawei-update.service kalorihuawei-update.path /etc/systemd/system/
[ -e /etc/kalorihuawei/env ] || echo "PHONE=$phone" >/etc/kalorihuawei/env
[ -s /etc/kalorihuawei/token ] || head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' >/etc/kalorihuawei/token
[ -e /etc/kalorihuawei/pin ] || : >/etc/kalorihuawei/pin
chown root:kalorihuawei /etc/kalorihuawei/*
chmod 640 /etc/kalorihuawei/*
key=/var/lib/kalorihuawei/.android/adbkey
[ -e $key ] || runuser -u kalorihuawei -- env HOME=/var/lib/kalorihuawei adb keygen $key
systemctl daemon-reload
systemctl enable kalorihuawei
systemctl enable --now kalorihuawei-update.path
echo "Public adb key for the phone:"
cat $key.pub
