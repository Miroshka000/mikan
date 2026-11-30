#!/usr/bin/env bash
# Install only the subscription relay on a Linux host with Docker and nginx.
set -euo pipefail

fail() { printf 'mikan-sub: %s\n' "$*" >&2; exit 1; }

if [[ ${1:-} == --help ]]; then
  echo 'Usage: sudo bash install-sub.sh VERSION SUBSCRIPTION_DOMAIN PANEL_HTTPS_ORIGIN SUBSCRIPTION_PATH'
  exit 0
fi
[[ $# == 4 ]] || fail 'Expected a release version, subscription domain, panel HTTPS origin and subscription path. See --help.'
version=$1 domain=$2 upstream=$3 sub_path=$4
version_pattern='^[0-9]+(\.[0-9]+){2,3}(-[a-z][a-z0-9.-]*)?$'
label='[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?'
domain_pattern="^($label\.)+$label$"
origin_pattern='^https://([a-z0-9.-]+|\[[a-f0-9:]+\])(:[0-9]{1,5})?$'
[[ $version =~ $version_pattern ]] || fail 'Use a published Mikan release version.'
[[ ${#domain} -le 253 && $domain =~ $domain_pattern ]] || fail 'Enter a DNS name such as sub.example.com.'
[[ $upstream =~ $origin_pattern ]] || fail 'Use the HTTPS origin of the panel, including its port if needed.'
[[ $sub_path =~ ^[A-Za-z0-9_-]{8,64}$ ]] || fail 'Use the first path segment of the subscription links.'
[[ $(id -u) == 0 ]] || fail 'Run this installer with sudo.'
for cmd in curl docker nginx certbot systemctl ss flock; do
  command -v "$cmd" >/dev/null || fail "Install $cmd on this server and run the command again."
done
[[ -d /etc/nginx/sites-available && -d /etc/nginx/sites-enabled ]] || fail 'This installer requires nginx with sites-available and sites-enabled.'
systemctl is-active --quiet nginx || fail 'Start nginx before running this installer.'
docker info >/dev/null || fail 'Docker is unavailable.'

exec 9>/run/lock/mikan-sub-install.lock
flock -n 9 || fail 'Another mikan-sub installation is running.'

container=mikan-sub
port=18080
state=/etc/mikan-sub
site="/etc/nginx/sites-available/mikan-sub-$domain"
enabled="/etc/nginx/sites-enabled/mikan-sub-$domain"
cert="/etc/letsencrypt/live/$domain"
image="ghcr.io/miroshka000/mikan:$version"
[[ ! -e $state && ! -L $state && ! -e $site && ! -L $site && ! -e $enabled && ! -L $enabled ]] || fail 'An installation or configuration already exists. Inspect it before running a new installation.'
if docker container inspect "$container" >/dev/null 2>&1; then
  fail "Container $container already exists. Inspect it before running a new installation."
fi
[[ -z $(ss -H -ltn "sport = :$port") ]] || fail "TCP port $port is already in use."
listeners=$(ss -H -ltnp '( sport = :80 or sport = :443 )')
if [[ -n $listeners ]] && grep -qv '"nginx"' <<< "$listeners"; then
  fail 'A service other than nginx is listening on TCP 80 or 443.'
fi
nginx_config=$(nginx -T 2>&1) || fail 'Run nginx -t and fix the existing configuration first.'
# A server name can span lines or share a line with other directives.
if sed 's/#.*//' <<< "$nginx_config" | awk -v domain="$domain" '
  BEGIN { RS = "[;{}]" }
  $1 == "server_name" {
    for (i = 2; i <= NF; i++) {
      name = $i
      gsub(/["\047]/, "", name)
      if (tolower(name) == domain) found = 1
    }
  }
  END { exit !found }
'; then
  fail "nginx already has a site for $domain."
fi

# The script can be downloaded from a pipe or file. Read secrets from the terminal.
IFS= read -rs -p 'Mikan API key (Subscriptions): ' key </dev/tty || fail 'An interactive terminal is required.'
printf '\n'
[[ $key =~ ^mk_[A-Za-z0-9]{40}$ ]] || fail 'Expected an API key beginning with mk_ and containing 43 characters.'
headers=$(printf 'Authorization: Bearer %s\n' "$key" |
  curl -q -sS --max-time 15 -H @- -D - -o /dev/null "$upstream/$sub_path/relay/tg") || fail 'Cannot reach the panel over HTTPS.'
if ! grep -Eqi '^X-Mikan-Relay-Authenticated: 1[[:space:]]*$' <<< "$headers"; then
  fail 'The relay did not authenticate. Check the Subscriptions key, panel origin and subscription path. A recently revoked key can also cause a temporary IP block.'
fi
grep -Eq '^HTTP/[^ ]+ 200([[:space:]]|$)' <<< "$headers" || fail 'The panel accepted the key but the subscription page did not respond with HTTP 200.'
echo 'The panel accepted the subscription key.'

email=
if [[ ! -s $cert/fullchain.pem || ! -s $cert/privkey.pem ]]; then
  IFS= read -r -p 'Email for the Let’s Encrypt certificate: ' email </dev/tty || fail 'An interactive terminal is required.'
  [[ $email =~ ^[^[:space:]@]+@[^[:space:]@]+$ ]] || fail 'Enter an email address for Let’s Encrypt.'
fi
docker pull "$image" || fail "Cannot pull Mikan $version. Check the release and access to ghcr.io."

created_container= created_state= created_site= created_link= done_install=
cleanup() {
  if [[ -z $done_install ]]; then
    set +e
    [[ -z $created_link ]] || rm -f -- "$enabled"
    [[ -z $created_site ]] || rm -f -- "$site"
    if [[ -n $created_link ]]; then
      nginx -t && systemctl reload nginx
    fi
    [[ -z $created_container ]] || docker rm -f "$container" >/dev/null
    if [[ -n $created_state ]]; then
      rm -f -- "$state/relay.env"
      rmdir -- "$state"
    fi
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

umask 077
mkdir -- "$state"
created_state=1
printf 'MIKAN_SUB_TOKEN=%s\n' "$key" > "$state/relay.env"
unset key
docker create --name "$container" --restart unless-stopped --network host \
  --env-file "$state/relay.env" --entrypoint /usr/local/bin/mikan-sub "$image" \
  -http -listen "127.0.0.1:$port" -upstream "$upstream" -path "$sub_path" -trusted-proxies 127.0.0.1/32 >/dev/null
created_container=1
docker start "$container" >/dev/null

install -d -m 755 /var/www/mikan-sub/.well-known/acme-challenge
created_site=1
cat > "$site" <<EOF
server {
    listen 80;
    server_name $domain;
    access_log off;
    location ^~ /.well-known/acme-challenge/ { root /var/www/mikan-sub; }
    location / { return 301 https://$domain\$request_uri; }
}
EOF
ln -s -- "$site" "$enabled"
created_link=1
if [[ -n $email ]]; then
  nginx -t && systemctl reload nginx || fail 'Could not enable the nginx HTTP site.'
  certbot certonly --webroot -w /var/www/mikan-sub --cert-name "$domain" -d "$domain" \
    --email "$email" --agree-tos --non-interactive --deploy-hook 'nginx -t && systemctl reload nginx' ||
    fail 'Certificate issuance failed. Check the A record, TCP port 80 and any proxy in front of the domain.'
fi

cat >> "$site" <<EOF
server {
    listen 443 ssl;
    server_name $domain;
    ssl_certificate $cert/fullchain.pem;
    ssl_certificate_key $cert/privkey.pem;
    access_log off;
    location / {
        proxy_pass http://127.0.0.1:$port;
        proxy_http_version 1.1;
        proxy_set_header Host \$host;
        proxy_set_header X-Forwarded-Proto https;
        proxy_set_header X-Forwarded-For \$remote_addr;
    }
}
EOF
nginx -t && systemctl reload nginx || fail 'Could not enable the nginx HTTPS site.'
status=$(curl -q -sS --noproxy '*' --resolve "$domain:443:127.0.0.1" --retry 2 \
  --retry-connrefused --max-time 20 -o /dev/null -w '%{http_code}' "https://$domain/$sub_path/tg") || fail 'Local HTTPS verification failed.'
[[ $status == 200 ]] || fail "The new HTTPS endpoint returned HTTP $status."
done_install=1
echo "HTTPS and the relay are working locally on $domain."

# During a move the public DNS still points at the old server. Probe a real test
# subscription through the new server directly, without printing its token.
if IFS= read -rs -p 'Test subscription URL from this panel (Enter to skip): ' sample </dev/tty; then
  printf '\n'
  sample_pattern='^https://[^/]+/([A-Za-z0-9_-]{8,64})/([A-Za-z0-9]{24})([/?#].*)?$'
  if [[ $sample =~ $sample_pattern && ${BASH_REMATCH[1]} == "$sub_path" ]]; then
    status=$(printf 'url = "https://%s/%s/%s/info"\n' "$domain" "$sub_path" "${BASH_REMATCH[2]}" |
      curl -q -s --noproxy '*' --resolve "$domain:443:127.0.0.1" --config - --max-time 15 \
        -o /dev/null -w '%{http_code}') || status=000
    if [[ $status == 200 ]]; then
      echo 'Test subscription verified on this server.'
      exit 0
    fi
    echo "The test subscription returned HTTP $status."
  elif [[ -n $sample ]]; then
    echo 'The test link does not match the subscription path.'
  fi
fi
echo 'Verify a test subscription before switching client links.'
