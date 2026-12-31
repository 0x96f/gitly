#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
INFRA_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
REPO_ROOT="$(cd "${INFRA_DIR}/.." && pwd)"

require_var() {
  local name="$1"
  if [[ -z "${!name:-}" ]]; then
    echo "sync-and-deploy: missing required environment variable: ${name}" >&2
    exit 1
  fi
}

require_var SERVER_ID
require_var SERVER_IP
require_var SERVER_HOST_PUBLIC_KEY
require_var DEPLOY_SSH_PRIVATE_KEY
require_var GITLY_DOMAIN
require_var GITLY_SSH_PORT
require_var GITLY_S3_ENDPOINT
require_var GITLY_S3_BUCKET
require_var GITLY_S3_ACCESS_KEY
require_var GITLY_S3_SECRET_KEY
require_var GITLY_SECRET_KEY
require_var BACKUP_RETENTION_DAYS
require_var BACKUP_CALENDAR

# Check that the VM's host key is one ssh-ed25519 key and nothing else. An extra
# line would add a second trusted key to known_hosts.
validate_host_key() {
  local LC_ALL=C
  local re='^ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI[A-Za-z0-9+/]{43}$'
  if [[ ! "$1" =~ $re ]]; then
    echo "sync-and-deploy: SERVER_HOST_PUBLIC_KEY must be a single ssh-ed25519 public key" >&2
    exit 1
  fi
}

# Print the authorized_keys line for the admin's public key. The comment is
# replaced with a fixed marker, so a later deploy can find and replace the line.
format_admin_key() {
  local LC_ALL=C
  local type_re='ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com'
  local re="^(${type_re}) (AAAA[A-Za-z0-9+/]+={0,2})( .*)?\$"
  if [[ "$1" == *$'\n'* || "$1" == *$'\r'* || ! "$1" =~ $re ]]; then
    echo "sync-and-deploy: ADMIN_SSH_PUBLIC_KEY must be a single valid SSH public key" >&2
    exit 1
  fi
  printf '%s %s gitly-admin-key\n' "${BASH_REMATCH[1]}" "${BASH_REMATCH[3]}"
}

validate_host_key "$SERVER_HOST_PUBLIC_KEY"
ADMIN_KEY_LINE=""
if [[ -n "${ADMIN_SSH_PUBLIC_KEY:-}" ]]; then
  ADMIN_KEY_LINE="$(format_admin_key "$ADMIN_SSH_PUBLIC_KEY")"
fi

# Format a KEY=VALUE line safely for Docker Compose .env files.
# Single quotes prevent $ expansion; fall back to double quotes with escaping if value contains '.
format_compose_env() {
  local key="$1"
  local val="$2"
  if [[ "$val" == *$'\n'* || "$val" == *$'\r'* ]]; then
    echo "sync-and-deploy: ${key} must not contain newlines" >&2
    exit 1
  fi
  if [[ "$val" != *"'"* ]]; then
    printf "%s='%s'\n" "$key" "$val"
  else
    local escaped="${val//\\/\\\\}"
    escaped="${escaped//\"/\\\"}"
    escaped="${escaped//\$/\\\$}"
    printf '%s="%s"\n' "$key" "$escaped"
  fi
}

# Format a KEY=VALUE line safely for systemd EnvironmentFile=.
format_systemd_env() {
  local key="$1"
  local val="$2"
  if [[ "$val" == *$'\n'* || "$val" == *$'\r'* ]]; then
    echo "sync-and-deploy: ${key} must not contain newlines" >&2
    exit 1
  fi
  local escaped="${val//\\/\\\\}"
  escaped="${escaped//\"/\\\"}"
  printf '%s="%s"\n' "$key" "$escaped"
}

umask 077
TMP_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

KEY_FILE="${TMP_DIR}/deploy_ed25519"
printf '%s\n' "$DEPLOY_SSH_PRIVATE_KEY" > "$KEY_FILE"
chmod 600 "$KEY_FILE"

KNOWN_HOSTS_DIR="${INFRA_DIR}/.sst"
mkdir -p "$KNOWN_HOSTS_DIR"
KNOWN_HOSTS_FILE="${KNOWN_HOSTS_DIR}/known_hosts-${SERVER_ID}"
# Pin the host key before the first connection. Cloud-init installs this key on
# new VMs. Keep a file that already has a pin: VMs created before Gitly generated
# the host key have a different key, and this file is the record of it.
if [[ ! -s "$KNOWN_HOSTS_FILE" ]]; then
  printf '%s %s\n' "$SERVER_IP" "$SERVER_HOST_PUBLIC_KEY" > "$KNOWN_HOSTS_FILE"
fi
chmod 600 "$KNOWN_HOSTS_FILE"

SSH_OPTS=(
  -i "$KEY_FILE"
  -o BatchMode=yes
  -o ConnectTimeout=10
  -o ServerAliveInterval=15
  -o ServerAliveCountMax=4
  -o StrictHostKeyChecking=yes
  # ssh splits this value on spaces, so it needs its own quotes.
  -o "UserKnownHostsFile=\"${KNOWN_HOSTS_FILE}\""
)

REMOTE="root@${SERVER_IP}"

# --- 1. Wait up to 3 minutes for SSH ---

echo "==> Waiting for SSH on ${SERVER_IP} (server ${SERVER_ID})..."
SSH_READY=0
SSH_ERROR_FILE="${TMP_DIR}/ssh-error"
for attempt in $(seq 1 36); do
  if ssh "${SSH_OPTS[@]}" "$REMOTE" true >/dev/null 2>"$SSH_ERROR_FILE"; then
    SSH_READY=1
    break
  fi
  echo "    SSH not ready yet (attempt ${attempt}/36), retrying in 5s..."
  sleep 5
done

if [[ "$SSH_READY" -ne 1 ]]; then
  if grep -q "Host key verification failed" "$SSH_ERROR_FILE"; then
    cat >&2 <<EOF
sync-and-deploy: the SSH host key of ${SERVER_IP} does not match the pinned key.
The deploy stopped before it sent any secrets.
Pinned key file: ${KNOWN_HOSTS_FILE}
This can mean that someone is intercepting the connection. It also happens when an
older VM is deployed from a machine that does not have its pinned key file.
Get the real key from the VM through the Hetzner web console and compare it.
See "Recover from a host key mismatch" in docs/deployment.md.
EOF
    exit 1
  fi
  echo "sync-and-deploy: timed out waiting for SSH on ${SERVER_IP}. Last SSH error:" >&2
  LC_ALL=C tr -cd '[:print:]\n' < "$SSH_ERROR_FILE" | tail -n 5 >&2
  exit 1
fi

# --- 2. Wait for cloud-init and verify required packages ---

echo "==> Waiting for cloud-init bootstrap and verifying Docker, Caddy, and boto3..."
ssh "${SSH_OPTS[@]}" "$REMOTE" 'bash -s' <<'EOF'
set -euo pipefail
if command -v cloud-init >/dev/null 2>&1; then
  cloud-init status --wait || true
fi
docker compose version
caddy version
python3 -c 'import boto3'
mkdir -p /opt/gitly /opt/gitly/data /opt/gitly/db /etc/gitly
# The backup service runs as uid/gid 10001 (the container's gitly user).
# systemd needs a host passwd/group entry for it, or the unit fails with 217/USER.
getent group 10001 >/dev/null || groupadd --system --gid 10001 gitly
getent passwd 10001 >/dev/null || useradd --system --uid 10001 --gid 10001 \
  --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin gitly
chown 10001:10001 /opt/gitly/data /opt/gitly/db
chmod 0700 /opt/gitly/data /opt/gitly/db
chown root:10001 /etc/gitly
chmod 0750 /etc/gitly
EOF

# Give the admin's personal key root access. The key is sent on stdin, never as
# part of the command. Only the line with our marker is replaced, so the deploy
# key and any keys added by hand stay. awk also ends a last line that has no newline.
REMOTE_ADMIN_KEY_CMD='set -euo pipefail
umask 077
IFS= read -r ADMIN_KEY_LINE
mkdir -p /root/.ssh
KEYS_TMP="$(mktemp /root/.ssh/.authorized_keys.XXXXXX)"
cleanup_keys() { rm -f "$KEYS_TMP"; }
trap cleanup_keys EXIT
if [ -f /root/.ssh/authorized_keys ]; then
  awk "!/ gitly-admin-key\$/" /root/.ssh/authorized_keys > "$KEYS_TMP"
fi
printf "%s\n" "$ADMIN_KEY_LINE" >> "$KEYS_TMP"
chmod 600 "$KEYS_TMP"
mv -f "$KEYS_TMP" /root/.ssh/authorized_keys'

if [[ -n "$ADMIN_KEY_LINE" ]]; then
  echo "==> Installing the admin SSH key..."
  printf '%s\n' "$ADMIN_KEY_LINE" | ssh "${SSH_OPTS[@]}" "$REMOTE" "$REMOTE_ADMIN_KEY_CMD"
fi

# --- 3. Render config files locally inside private TMP_DIR ---

GITLY_ENV_FILE="${TMP_DIR}/gitly.env"
{
  format_compose_env GITLY_HOST_DATA_DIR "/opt/gitly/data"
  format_compose_env GITLY_HOST_DB_DIR "/opt/gitly/db"
  format_compose_env GITLY_S3_ENDPOINT "$GITLY_S3_ENDPOINT"
  format_compose_env GITLY_S3_REGION "auto"
  format_compose_env GITLY_S3_BUCKET "$GITLY_S3_BUCKET"
  format_compose_env GITLY_S3_BASE_PATH "attachments/"
  format_compose_env GITLY_S3_ACCESS_KEY "$GITLY_S3_ACCESS_KEY"
  format_compose_env GITLY_S3_SECRET_KEY "$GITLY_S3_SECRET_KEY"
  format_compose_env GITLY_PUBLIC_URL "https://${GITLY_DOMAIN}"
  format_compose_env GITLY_GIT_HTTP_URL "https://${GITLY_DOMAIN}"
  format_compose_env GITLY_SSH_HOST "$GITLY_DOMAIN"
  format_compose_env GITLY_SSH_PORT "$GITLY_SSH_PORT"
  format_compose_env GITLY_ADMIN_USERNAME "${GITLY_ADMIN_USERNAME:-}"
  format_compose_env GITLY_ADMIN_EMAIL "${GITLY_ADMIN_EMAIL:-}"
  format_compose_env GITLY_ADMIN_PASSWORD "${GITLY_ADMIN_PASSWORD:-}"
  format_compose_env GITLY_MAIL_PROVIDER "${GITLY_MAIL_PROVIDER:-}"
  format_compose_env GITLY_CF_ACCOUNT_ID "${GITLY_CF_ACCOUNT_ID:-}"
  format_compose_env GITLY_CF_API_TOKEN "${GITLY_CF_API_TOKEN:-}"
  format_compose_env GITLY_RESEND_API_KEY "${GITLY_RESEND_API_KEY:-}"
  format_compose_env GITLY_MAIL_FROM "${GITLY_MAIL_FROM:-}"
  format_compose_env GITLY_MAIL_FROM_NAME "${GITLY_MAIL_FROM_NAME:-}"
  format_compose_env GITLY_INSTANCE_NAME "${GITLY_INSTANCE_NAME:-}"
  format_compose_env GITLY_INSTANCE_DESCRIPTION "${GITLY_INSTANCE_DESCRIPTION:-}"
  format_compose_env GITLY_SECURE_COOKIES "${GITLY_SECURE_COOKIES:-}"
  format_compose_env GITLY_SESSION_IDLE_TIMEOUT "${GITLY_SESSION_IDLE_TIMEOUT:-}"
  format_compose_env GITLY_TRUSTED_PROXIES "${GITLY_TRUSTED_PROXIES:-}"
  format_compose_env GITLY_ATTACHMENT_QUOTA "${GITLY_ATTACHMENT_QUOTA:-}"
  format_compose_env GITLY_MAX_PUSH_SIZE "${GITLY_MAX_PUSH_SIZE:-}"
  format_compose_env GITLY_MAX_DIFF_FILES "${GITLY_MAX_DIFF_FILES:-}"
  format_compose_env GITLY_MAX_REPO_SIZE "${GITLY_MAX_REPO_SIZE:-}"
  format_compose_env GITLY_REPO_QUOTA "${GITLY_REPO_QUOTA:-}"
  format_compose_env GITLY_SECRET_KEY "$GITLY_SECRET_KEY"
} > "$GITLY_ENV_FILE"

BACKUP_ENV_FILE="${TMP_DIR}/backup.env"
{
  format_systemd_env BACKUP_DB_PATH "/opt/gitly/db/gitly.db"
  format_systemd_env BACKUP_DATA_DIR "/opt/gitly/data"
  format_systemd_env BACKUP_S3_ENDPOINT "$GITLY_S3_ENDPOINT"
  format_systemd_env BACKUP_S3_REGION "auto"
  format_systemd_env BACKUP_S3_BUCKET "$GITLY_S3_BUCKET"
  format_systemd_env BACKUP_S3_PREFIX "backups/"
  format_systemd_env BACKUP_S3_ACCESS_KEY "$GITLY_S3_ACCESS_KEY"
  format_systemd_env BACKUP_S3_SECRET_KEY "$GITLY_S3_SECRET_KEY"
  format_systemd_env BACKUP_RETENTION_DAYS "$BACKUP_RETENTION_DAYS"
} > "$BACKUP_ENV_FILE"

BACKUP_SERVICE_FILE="${TMP_DIR}/gitly-backup.service"
cat > "$BACKUP_SERVICE_FILE" <<'EOF'
[Unit]
Description=Gitly daily backup to Cloudflare R2
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=oneshot
User=10001
Group=10001
EnvironmentFile=/etc/gitly/backup.env
ExecStart=/usr/bin/python3 /usr/local/bin/gitly-backup.py
Nice=10
IOSchedulingClass=best-effort
EOF

BACKUP_TIMER_FILE="${TMP_DIR}/gitly-backup.timer"
cat > "$BACKUP_TIMER_FILE" <<EOF
[Unit]
Description=Run Gitly daily backup to Cloudflare R2

[Timer]
OnCalendar=${BACKUP_CALENDAR}
Persistent=true
RandomizedDelaySec=300

[Install]
WantedBy=timers.target
EOF

CADDYFILE="${TMP_DIR}/Caddyfile"
cat > "$CADDYFILE" <<EOF
${GITLY_DOMAIN} {
    @git_http path_regexp ^/[^/]+/[^/]+(?:\.git(?:/.*)?|/(?:info/refs|git-upload-pack|git-receive-pack))$
    reverse_proxy @git_http 127.0.0.1:8080
    reverse_proxy 127.0.0.1:3000
}
EOF

# --- 4. Stream application source into /opt/gitly without touching data, db, or .env ---

echo "==> Syncing Gitly source to ${SERVER_IP}:/opt/gitly..."
REMOTE_SYNC_CMD='set -euo pipefail
STAGE_DIR="$(mktemp -d /opt/gitly/.sync.XXXXXX)"
cleanup_stage() { rm -rf "$STAGE_DIR"; }
trap cleanup_stage EXIT
tar -xzf - -C "$STAGE_DIR"
rm -rf \
  /opt/gitly/backend \
  /opt/gitly/web \
  /opt/gitly/deploy \
  /opt/gitly/Dockerfile.backend \
  /opt/gitly/Dockerfile.web
mv "$STAGE_DIR/backend" /opt/gitly/backend
mv "$STAGE_DIR/web" /opt/gitly/web
mv "$STAGE_DIR/deploy" /opt/gitly/deploy
mv "$STAGE_DIR/Dockerfile.backend" /opt/gitly/Dockerfile.backend
mv "$STAGE_DIR/Dockerfile.web" /opt/gitly/Dockerfile.web'

COPYFILE_DISABLE=1 tar \
  --exclude='node_modules' \
  --exclude='web/dist' \
  --exclude='web/.output' \
  --exclude='web/.tanstack' \
  --exclude='web/.vinxi' \
  --exclude='web/src/routeTree.gen.ts' \
  --exclude='backend/bin' \
  --exclude='__pycache__' \
  --exclude='.git' \
  --exclude='.env' \
  --exclude='.DS_Store' \
  -czf - \
  -C "$REPO_ROOT" \
  backend web deploy Dockerfile.backend Dockerfile.web \
  | ssh "${SSH_OPTS[@]}" "$REMOTE" "$REMOTE_SYNC_CMD"

# --- 5. Atomically install env files, backup script, systemd units, and Caddyfile ---

echo "==> Installing runtime configuration, backup timer, and Caddyfile..."
REMOTE_CFG_CMD='set -euo pipefail
umask 077
CFG_STAGE="$(mktemp -d /tmp/gitly-cfg.XXXXXX)"
cleanup_cfg() { rm -rf "$CFG_STAGE"; }
trap cleanup_cfg EXIT
tar -xzf - -C "$CFG_STAGE"

# Atomically install /opt/gitly/.env (0600, root:root)
install -m 0600 -o root -g root "$CFG_STAGE/gitly.env" /opt/gitly/.env.tmp
mv -f /opt/gitly/.env.tmp /opt/gitly/.env

# Atomically install /etc/gitly/backup.env (0640, root:10001)
install -m 0640 -o root -g 10001 "$CFG_STAGE/backup.env" /etc/gitly/backup.env.tmp
mv -f /etc/gitly/backup.env.tmp /etc/gitly/backup.env

# Install backup script and systemd timer/service
install -m 0755 -o root -g root /opt/gitly/deploy/backup.py /usr/local/bin/gitly-backup.py
install -m 0644 -o root -g root "$CFG_STAGE/gitly-backup.service" /etc/systemd/system/gitly-backup.service
install -m 0644 -o root -g root "$CFG_STAGE/gitly-backup.timer" /etc/systemd/system/gitly-backup.timer
systemctl daemon-reload
systemctl enable --now gitly-backup.timer

# Validate Caddyfile before replacing live configuration
caddy validate --config "$CFG_STAGE/Caddyfile" --adapter caddyfile
install -m 0644 -o root -g root "$CFG_STAGE/Caddyfile" /etc/caddy/Caddyfile.tmp
mv -f /etc/caddy/Caddyfile.tmp /etc/caddy/Caddyfile
systemctl enable --now caddy
systemctl reload caddy'

COPYFILE_DISABLE=1 tar \
  -czf - \
  -C "$TMP_DIR" \
  gitly.env backup.env gitly-backup.service gitly-backup.timer Caddyfile \
  | ssh "${SSH_OPTS[@]}" "$REMOTE" "$REMOTE_CFG_CMD"

# --- 6. Build and start Gitly containers and verify /healthz ---

echo "==> Building and starting Gitly via Docker Compose..."
ssh "${SSH_OPTS[@]}" "$REMOTE" 'bash -s' <<'EOF'
set -euo pipefail
cd /opt/gitly
docker compose \
  -p gitly \
  --env-file /opt/gitly/.env \
  -f deploy/docker-compose.r2.yml \
  up --build -d

echo "==> Waiting for Gitly backend /healthz..."
HEALTHY=0
for i in $(seq 1 30); do
  if curl -fsS http://127.0.0.1:8080/healthz >/dev/null 2>&1; then
    HEALTHY=1
    break
  fi
  sleep 2
done

if [ "$HEALTHY" -ne 1 ]; then
  echo "Gitly backend failed health check!" >&2
  docker compose \
    -p gitly \
    --env-file /opt/gitly/.env \
    -f deploy/docker-compose.r2.yml \
    ps -a >&2 || true
  docker compose \
    -p gitly \
    --env-file /opt/gitly/.env \
    -f deploy/docker-compose.r2.yml \
    logs --tail=80 backend web >&2 || true
  exit 1
fi

echo "==> Gitly is healthy: $(curl -fsS http://127.0.0.1:8080/healthz)"
EOF

echo "==> Deployment to https://${GITLY_DOMAIN} completed successfully."
