#!/bin/bash
# One-time operation by a host administrator. Review and verify the installer first.
set -euo pipefail
test "$(id -u)" = 0
umask 077
cd /data/docker/ai-print3d/tls
tmp=$(mktemp -d)
trap 'rm -f "$tmp/archive" "$tmp/site" "$tmp/lego"; rmdir "$tmp"' EXIT
site=/etc/nginx/conf.d/3d.kuaxixing.com.conf
cp 3d.kuaxixing.com.conf "$tmp/site"
cp lego-linux.tar.gz "$tmp/archive"
echo "7cc659e72831edb002a772269b8c23eddb258f620ab2b3406bda52ea3223aa24  $tmp/archive" | sha256sum -c -
echo "7237f19ee7a5a35949ea11f95fc11f5c62b7ce801b48f3da2249139cac83d348  $tmp/site" | sha256sum -c -
test ! -e "$site" || cmp "$tmp/site" "$site"
tar -xOzf "$tmp/archive" lego > "$tmp/lego"
install -m 755 "$tmp/lego" /usr/local/bin/print3d-lego
install -d -m 755 -o print3ddeploy -g print3ddeploy /var/www/print3d/.well-known/acme-challenge
if [ ! -e "$site" ]; then
    install -m 0644 "$tmp/site" "$site"
    if ! nginx -t; then rm -f "$site"; exit 1; fi
fi
nginx -t
systemctl reload nginx
cat >/usr/local/bin/print3d-renew <<'RENEW'
#!/bin/bash
set -euo pipefail
cd /data/docker/ai-print3d/tls
if openssl x509 -in 3d.kuaxixing.com.crt -checkend 2592000 -noout; then exit 0; fi
umask 077
/usr/local/bin/print3d-lego run --domains 3d.kuaxixing.com --account-id print3d --accept-tos --http --http.webroot /var/www/print3d --path ./acme --renew-days 30
openssl x509 -in acme/certificates/3d.kuaxixing.com.crt -checkend 2592000 -noout
for suffix in crt key; do
  cp "3d.kuaxixing.com.$suffix" "previous.$suffix"
  install -m 600 "acme/certificates/3d.kuaxixing.com.$suffix" "3d.kuaxixing.com.$suffix"
done
RENEW
chmod 755 /usr/local/bin/print3d-renew
cat >/etc/systemd/system/print3d-renew.service <<'UNIT'
[Unit]
Description=Renew the 3d.kuaxixing.com certificate
After=network-online.target
[Service]
Type=oneshot
User=print3ddeploy
ExecStart=/usr/local/bin/print3d-renew
ExecStartPost=+/bin/bash -c 'if /usr/bin/find /data/docker/ai-print3d/tls/3d.kuaxixing.com.crt -mmin -5 -print | /usr/bin/grep -q .; then /usr/sbin/nginx -t && /usr/bin/systemctl reload nginx; fi'
UNIT
cat >/etc/systemd/system/print3d-renew.timer <<'UNIT'
[Unit]
Description=Check Print3D certificate daily
[Timer]
OnCalendar=daily
RandomizedDelaySec=45min
Persistent=true
[Install]
WantedBy=timers.target
UNIT
systemctl daemon-reload
systemctl enable --now print3d-renew.timer
systemctl is-active nginx print3d-renew.timer
