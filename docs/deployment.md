# Deploying Gitly on a VM

This guide covers running Gitly in production on a single Linux VM (such as Hetzner Cloud) with Docker Compose, Caddy for HTTPS, and a domain or subdomain (for example `git.developer.com`) managed on Cloudflare.

For local development and the full environment variable reference, see the [project README](../README.md). For backup internals and upgrading older installs, see [backend/setup.md](backend/setup.md).

## One-command deployment with SST (Hetzner + Cloudflare DNS & R2)

The `infra/` directory provisions and deploys a full production stack in one command (`make deploy`, or `cd infra && bun run deploy`). SST uses `home: "cloudflare"` to store state in Cloudflare R2, so no AWS account is needed.

### What it provisions

- **Hetzner Cloud VM:** Default `cx23` running Ubuntu 24.04 with a 2 GB swap file, Docker Engine + Compose v2, and Caddy for automatic HTTPS.
- **Hetzner Cloud firewall:** Opens inbound TCP `22`, `80`, `443`, and `GITLY_SSH_PORT` (default `2222`). Ports `3000` and `8080` stay closed and bound to `127.0.0.1`.
- **Cloudflare DNS:** Creates `A` and `AAAA` records set to **DNS only** (grey cloud) so Caddy handles TLS, Git SSH works on the same host, and Git HTTPS pushes avoid Cloudflare's 100 MB upload cap.
- **Cloudflare R2 bucket:** Stores `attachments/` permanently and auto-expires `backups/` after 2 days (`GITLY_BACKUP_RETENTION_DAYS`).
- **2-container production stack:** Runs `deploy/docker-compose.r2.yml` (`backend` and `web` only, with no SeaweedFS or Litestream).
- **Daily backup timer:** Installs `gitly-backup.timer`, which runs `/usr/local/bin/gitly-backup.py` as uid `10001`. The deploy creates a host system user `gitly` with uid and gid `10001` so systemd can start the service.

### Prerequisites

- `bun` installed locally.
- **Hetzner Cloud API token** (`HCLOUD_TOKEN`, Read & Write).
- **Cloudflare API token** (`CLOUDFLARE_API_TOKEN`) with `Account: Workers R2 Storage: Edit`, `Zone: Zone: Read`, and `Zone: DNS: Edit`.
- **Cloudflare Account ID** (`CLOUDFLARE_DEFAULT_ACCOUNT_ID`).
- **Cloudflare R2 S3 API token** (`R2_ACCESS_KEY_ID` and `R2_SECRET_ACCESS_KEY`) with `Object Read & Write`.

### Quick start

1. Copy the env template and lock down its permissions:

   ```bash
   cp infra/.env.example infra/.env
   chmod 600 infra/.env
   ```

2. Open `infra/.env` and fill in the required fields (`HCLOUD_TOKEN`, `CLOUDFLARE_API_TOKEN`, `CLOUDFLARE_DEFAULT_ACCOUNT_ID`, `R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY`, and `GITLY_DOMAIN`). Optionally set `HCLOUD_SSH_PUBLIC_KEY` for admin SSH access or `GITLY_ADMIN_*` to bootstrap the first admin account ([Creating the admin user](#creating-the-admin-user)).

   Every backend setting in the env table of the README can be set in `infra/.env`, with the same name. The exceptions are the settings the deploy layout owns: `GITLY_HTTP_ADDR`, `GITLY_SSH_ADDR`, `GITLY_DATA_DIR`, `GITLY_DB_PATH`, `GITLY_REPOS_DIR`, `GITLY_STORAGE_TYPE`, `GITLY_S3_*`, `GITLY_PUBLIC_URL`, `GITLY_GIT_HTTP_URL`, and `GITLY_SSH_HOST`. The S3 values come from the R2 bucket, and the URLs and SSH host come from `GITLY_DOMAIN`. Use `GITLY_SSH_PORT` to change the SSH port. Leave a setting empty to get the backend default.

3. Provision and deploy:

   ```bash
   make deploy
   ```

   Re-run `make deploy` any time to push code or config updates. Run `make deploy-diff` to preview pending changes, or `make deploy-destroy` to tear down a non-production stage (`production` retains resources on removal).

### Creating the admin user

You can bootstrap the first admin user on first boot by setting `GITLY_ADMIN_USERNAME`, `GITLY_ADMIN_EMAIL`, and `GITLY_ADMIN_PASSWORD` in `infra/.env`. Admins need [two-factor sign-in](backend/security.md#admins-and-two-factor). The SST deploy sets `GITLY_SECRET_KEY` (it generates one if you leave it empty), so an admin can always use an authenticator app. For emailed codes, also set up email and a real `GITLY_ADMIN_EMAIL`. Alternatively, SSH into the VM and run:

```bash
cd /opt/gitly
docker compose -p gitly --env-file /opt/gitly/.env -f deploy/docker-compose.r2.yml exec backend gitly admin create \
  --username alice \
  --email alice@developer.com \
  --password 'replace-with-strong-password' \
  --display-name "Alice"
```

### Daily backups and restore

`gitly-backup.timer` runs daily at `03:00 UTC` (configurable via `GITLY_BACKUP_CALENDAR`). Each run executes `/usr/local/bin/gitly-backup.py` as uid `10001`, takes a WAL-consistent SQLite snapshot (`gitly.db`), and packs it with bare repositories (`repos/`) and the SSH host key (`ssh_host_ed25519_key`) into `backups/gitly-backup-YYYY-MM-DDTHHMMSSZ.tar.gz` in R2. Backups are kept for 2 days by default, enforced by both the R2 lifecycle rule on `backups/` and pruning in `backup.py`.

Run a backup manually over SSH at any time:

```bash
sudo systemctl start gitly-backup.service
```

To restore from a backup archive downloaded from R2 onto the VM:

1. Stop the containers:

   ```bash
   cd /opt/gitly
   docker compose -p gitly --env-file /opt/gitly/.env -f deploy/docker-compose.r2.yml down
   ```

2. Extract the archive to a temporary directory, copy `gitly.db` to `/opt/gitly/db/gitly.db` (removing any stale `gitly.db-wal` and `gitly.db-shm` files), and copy `repos/` and `ssh_host_ed25519_key` into `/opt/gitly/data/`.
3. Fix ownership and permissions for uid `10001`:

   ```bash
   sudo chown -R 10001:10001 /opt/gitly/db /opt/gitly/data
   sudo chmod 700 /opt/gitly/db /opt/gitly/data
   ```

4. Start the containers again:

   ```bash
   docker compose -p gitly --env-file /opt/gitly/.env -f deploy/docker-compose.r2.yml up -d
   ```

---

The sections below cover setting up a VM manually (including the default SeaweedFS + Litestream stack and Cloudflare orange-cloud proxying).

## Architecture on the VM

```text
browser / git HTTPS ──► Cloudflare (DNS only or proxy) ──► Caddy (:80, :443)
                                                               │
                                                               ▼
                                                    web (127.0.0.1:3000)
                                                               │  SSR + /api/* + Git HTTP
                                                               ▼
git SSH ──────────────► VM public IP (:2222) ──────► backend (127.0.0.1:8080, :2222)
                                                               │
                                         ┌─────────────────────┼─────────────────────┐
                                         ▼                     ▼                     ▼
                                  SQLite (gitly-db)    ./data/repos + key    SeaweedFS + Litestream
```

Caddy terminates TLS and proxies web traffic, `/api/*`, and Git Smart HTTP to the `web` container (`web/server.mjs`), which forwards `/api/*` and Git Smart HTTP to `backend`. Git SSH goes straight to the `backend` container's built-in Go SSH server. `seaweedfs` and `litestream` stay on Docker's internal `storage` network with no host ports exposed.

## System requirements (low traffic: ~1,000–1,500 visits/day)

1,000–1,500 visits per day averages well under 1 request per second, with brief bursts when users sign in, view diffs, or push code. A single small VM handles this comfortably.

| Tier            | vCPU   | RAM  | Disk            | Hetzner Cloud example                  | Best for                                                                                                |
| --------------- | ------ | ---- | --------------- | -------------------------------------- | ------------------------------------------------------------------------------------------------------- |
| **Recommended** | 2 vCPU | 4 GB | 40 GB+ NVMe SSD | **CX23** (x86_64) or **CAX11** (ARM64) | Docker Compose stack (`backend`, `web`, `seaweedfs`, `litestream`, Caddy) and building images on the VM |
| **Minimum**     | 2 vCPU | 2 GB | 20–40 GB SSD    | **CPX11** (x86_64)                     | Pre-built binaries without SeaweedFS (`GITLY_STORAGE_TYPE=local`); tight for on-VM Docker builds        |

### Why these numbers

- **Backend (Go + SQLite WAL):** ~20–50 MiB RAM at idle. Password logins and password-based Git HTTP auth use Argon2id (`64 MiB` memory, 4 threads per hash), so concurrent logins cause short RAM and CPU spikes. Every Git browse, diff, merge, clone, or push spawns the native `git` CLI.
- **Web UI (Node.js 24 SSR):** ~100–250 MiB RAM. SSR syntax highlighting (`@pierre/diffs` + `@pierre/highlights`) is capped at 400 KiB per file/patch and 25 files per patch.
- **SeaweedFS + Litestream:** ~150–300 MiB+ RAM for SeaweedFS (attachments and backup storage) and ~20–50 MiB RAM for Litestream.
- **Caddy:** ~30–50 MiB RAM.
- **On-VM builds:** Running `docker compose up --build` compiles the Go binary and bundles the web app with Bun, which peaks around 1.5–2 GB RAM. Add 2 GB of swap as a safety net on a 4 GB VM.
- **Disk:** Reserve ~5–10 GB for the OS, Docker images, and build cache. The rest holds bare repositories (`./data/repos`), attachments (`seaweedfs-data`), and Litestream snapshots (`seaweedfs-data`). Note that forks use `git clone --bare --no-hardlinks`, so each fork uses its own disk space. You can attach a Hetzner Volume later if repositories grow.

> [!NOTE]
> Gitly must run as a **single backend process** against one data directory. Repo locks live in process memory, and SQLite runs with a single writer connection. Scale up the VM rather than running multiple backend replicas.

## 1. Provision the VM and firewall

Create a VM running Ubuntu 24.04 LTS or Debian 12 with your SSH public key and a public IPv4 address (IPv6 is optional).

### Configure the cloud firewall

Set up a firewall in the Hetzner Cloud console (or your provider's panel) and attach it to the VM. Do not rely on `ufw` alone: Docker writes `iptables` rules that bypass `ufw` for published container ports.

| Direction | Protocol | Port   | Purpose                                        |
| --------- | -------- | ------ | ---------------------------------------------- |
| Inbound   | TCP      | `22`   | Host OpenSSH administration                    |
| Inbound   | TCP      | `80`   | HTTP redirect and Let's Encrypt ACME challenge |
| Inbound   | TCP      | `443`  | HTTPS (web UI, API, Git Smart HTTP)            |
| Inbound   | TCP      | `2222` | Gitly built-in Git SSH server                  |

Leave ports `3000` and `8080` closed. The backend believes `X-Forwarded-For` from private addresses for rate limits, so nothing but your proxies should reach port `8080` (see [Production caveats](#production-caveats-to-know)).

### Install Docker, Caddy, and swap

Connect to the VM over SSH and install Docker Engine (with the Compose v2 plugin) and Caddy. On Ubuntu 24.04 / Debian 12:

```bash
# Install Docker Engine + Compose v2 from Docker's official repository
# See https://docs.docker.com/engine/install/ubuntu/ for full steps
curl -fsSL https://get.docker.com | sudo sh
sudo usermod -aG docker "$USER"
```

Log out and back in so the `docker` group takes effect, then verify `docker compose version` works (Compose v2.24.4 or newer is needed for `!override` in step 3).

Install Caddy from the official repository:

```bash
sudo apt-get update
sudo apt-get install -y debian-keyring debian-archive-keyring apt-transport-https curl
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | sudo gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' | sudo tee /etc/apt/sources.list.d/caddy-stable.list
sudo apt-get update
sudo apt-get install -y caddy
```

Add a 2 GB swap file so Docker builds or large `git` operations do not hit out-of-memory kills:

```bash
sudo fallocate -l 2G /swapfile
sudo chmod 600 /swapfile
sudo mkswap /swapfile
sudo swapon /swapfile
echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab
```

## 2. Connect your domain or subdomain on Cloudflare

The examples below use the subdomain `git.developer.com`. To use an apex domain (`developer.com`) instead, use `@` as the DNS record name and replace `git.developer.com` with `developer.com` everywhere.

In the Cloudflare dashboard, open your domain (`developer.com`) and go to **DNS -> Records**. Choose **Option A** or **Option B** based on how you want to handle Git SSH and large pushes.

### Option A: DNS only (grey cloud) - recommended

This is the simplest setup. Web UI, Git HTTPS, and Git SSH all work on the same hostname (`git.developer.com`), Caddy manages Let's Encrypt certificates automatically, and Git pushes are not capped by Cloudflare's upload limit.

Add these records:

| Type                | Name                    | Content     | Proxy status              |
| ------------------- | ----------------------- | ----------- | ------------------------- |
| `A`                 | `git` (or `@` for apex) | `<VM_IPv4>` | **DNS only** (grey cloud) |
| `AAAA` _(optional)_ | `git` (or `@` for apex) | `<VM_IPv6>` | **DNS only** (grey cloud) |

### Option B: Proxied (orange cloud) - Cloudflare CDN and WAF

Use this if you want Cloudflare's proxy, DDoS protection, or WAF rules in front of the web UI. Keep two Cloudflare constraints in mind:

1. **Cloudflare does not proxy SSH** on standard plans. If `git.developer.com` is orange-clouded, `git clone ssh://git@git.developer.com:2222/...` will time out. You need a separate **DNS only** subdomain (such as `ssh.git.developer.com`) for Git SSH, which exposes the VM's IP in DNS.
2. **Cloudflare caps single HTTP uploads at 100 MB** on the Free plan. A `git push` over HTTPS larger than 100 MB fails with `413 Payload Too Large` at Cloudflare's edge. Use SSH for large pushes, or switch to Option A.

Add these records:

| Type                     | Name                          | Content     | Proxy status               |
| ------------------------ | ----------------------------- | ----------- | -------------------------- |
| `A`                      | `git` (or `@` for apex)       | `<VM_IPv4>` | **Proxied** (orange cloud) |
| `AAAA` _(optional)_      | `git` (or `@` for apex)       | `<VM_IPv6>` | **Proxied** (orange cloud) |
| `A` _(for Git SSH)_      | `ssh.git` (or `ssh` for apex) | `<VM_IPv4>` | **DNS only** (grey cloud)  |
| `AAAA` _(optional, SSH)_ | `ssh.git` (or `ssh` for apex) | `<VM_IPv6>` | **DNS only** (grey cloud)  |

Then configure TLS in Cloudflare:

1. Go to **SSL/TLS -> Overview** and set the encryption mode to **Full (strict)**. Never use **Flexible** (it sends plain HTTP to your VM and causes redirect loops).
2. Go to **SSL/TLS -> Origin Server -> Create Certificate** to generate a free 15-year Cloudflare Origin Certificate covering `git.developer.com` (or `*.developer.com` / `developer.com`). Save the certificate to `/etc/caddy/certs/origin.pem` and the private key to `/etc/caddy/certs/origin.key` on the VM, readable only by Caddy:

   ```bash
   sudo mkdir -p /etc/caddy/certs
   # Paste the certificate and private key into origin.pem and origin.key
   sudo chown -R caddy:caddy /etc/caddy/certs
   sudo chmod 600 /etc/caddy/certs/origin.key
   ```

   _(Using an Origin Certificate avoids Let's Encrypt HTTP-01 renewal issues behind Cloudflare's proxy. You can alternatively let Caddy get a Let's Encrypt certificate via the Cloudflare DNS-01 plugin.)_

### Verify DNS

Wait a minute and confirm DNS resolves before starting Caddy:

```bash
dig +short git.developer.com
```

With Option A, this returns your VM's IP address. With Option B, it returns Cloudflare proxy IPs (and `dig +short ssh.git.developer.com` returns your VM's IP).

## 3. Configure and start Gitly

Clone the repository onto the VM and prepare the data directory:

```bash
sudo mkdir -p /opt/gitly
sudo chown "$USER:$USER" /opt/gitly
git clone <your-gitly-repo-url> /opt/gitly
cd /opt/gitly
```

Create `./data` and give ownership to uid `10001`. The `backend` container runs as uid `10001` (`gitly`) and calls `chmod 0700` on `/var/lib/gitly/data` at startup; if Docker creates `./data` owned by `root`, the backend fails to start.

```bash
mkdir -p data
sudo chown 10001:10001 data
sudo chmod 700 data
```

### Create `.env`

Copy `.env.example` to `.env` and lock its permissions:

```bash
cp .env.example .env
chmod 600 .env
```

Generate five unique secrets (four for S3/Litestream, one for `GITLY_SECRET_KEY`):

```bash
openssl rand -hex 32     # run 4 times for the S3/Litestream keys
openssl rand -base64 48  # run once for GITLY_SECRET_KEY (must be >= 32 chars)
```

Edit `.env` with your production domain and generated secrets:

```dotenv
# Required: S3 credentials (use four different values from `openssl rand -hex 32`)
GITLY_S3_ACCESS_KEY=<unique-hex-1>
GITLY_S3_SECRET_KEY=<unique-hex-2>
LITESTREAM_S3_ACCESS_KEY=<unique-hex-3>
LITESTREAM_S3_SECRET_KEY=<unique-hex-4>

# Public URLs and HTTPS cookies
GITLY_PUBLIC_URL=https://git.developer.com
GITLY_GIT_HTTP_URL=https://git.developer.com
GITLY_SSH_HOST=git.developer.com        # Use ssh.git.developer.com if using Cloudflare Option B
GITLY_SSH_PORT=2222
# Cookies are Secure automatically because GITLY_PUBLIC_URL is https://.
# Set GITLY_SECURE_COOKIES only to override that.

# Optional: leave blank to create the admin via CLI after startup.
# Admins need two-factor sign-in: set GITLY_SECRET_KEY (below), or set up email
# and a real GITLY_ADMIN_EMAIL. Without one of these the backend does not start.
GITLY_ADMIN_USERNAME=
GITLY_ADMIN_EMAIL=
GITLY_ADMIN_PASSWORD=

# Optional: email. Email is off unless GITLY_MAIL_PROVIDER is cloudflare or resend.
# Cloudflare Email Service (requires Workers Paid plan) needs the three CF/FROM settings.
# Resend needs GITLY_RESEND_API_KEY and GITLY_MAIL_FROM.
GITLY_MAIL_PROVIDER=
GITLY_CF_ACCOUNT_ID=
GITLY_CF_API_TOKEN=
GITLY_RESEND_API_KEY=
GITLY_MAIL_FROM=
GITLY_MAIL_FROM_NAME=
# Optional: instance branding. Set both on the backend and the web server.
# The compose files and the SST deploy pass them to both.
# GITLY_INSTANCE_NAME=Gitly
# GITLY_INSTANCE_DESCRIPTION=Self-hosted git server and code collaboration

# Required for authenticator app (TOTP) 2FA. At least 32 characters.
# Keep a copy with your backups: losing it locks out TOTP users until an admin resets 2FA.
GITLY_SECRET_KEY=<output-from-openssl-rand-base64-48>
```

Why each URL setting matters:

- `GITLY_PUBLIC_URL` must match the exact origin browsers open (`https://git.developer.com`, no trailing slash). Gitly validates the `Origin` / `Referer` header against it for CSRF protection and uses it to build invite and password-reset links.
- `GITLY_GIT_HTTP_URL` sets the HTTPS clone URL shown in the UI. Setting it to `https://git.developer.com` works out of the box because `web/server.mjs` proxies Git Smart HTTP (`/:owner/:repo.git/...`) to the backend.
- The session cookie is `Secure` when `GITLY_PUBLIC_URL` starts with `https://`, so browsers only send it over HTTPS. Set `GITLY_SECURE_COOKIES=true` or `false` only to override that. On HTTPS the cookie is named `__Host-gitly_session`. Upgrading a deployment that now uses Secure cookies signs every user out once, because the old `gitly_session` cookie is no longer read.
- `GITLY_SESSION_IDLE_TIMEOUT` (default `24h`, from `5m` to `720h`) signs a web session out after that long with no request. Sessions also end 30 days after sign-in.
- Email is off when `GITLY_MAIL_PROVIDER` is empty. The other mail settings are then ignored, and the backend logs that. Set it to `cloudflare` or `resend`, and that provider must have all its settings: `GITLY_CF_ACCOUNT_ID`, `GITLY_CF_API_TOKEN`, and `GITLY_MAIL_FROM` for `cloudflare`, or `GITLY_RESEND_API_KEY` and `GITLY_MAIL_FROM` for `resend`. Otherwise the backend stops at startup. If you used Cloudflare email before `GITLY_MAIL_PROVIDER` existed, add `GITLY_MAIL_PROVIDER=cloudflare`. See [Choosing an email provider](../README.md#choosing-an-email-provider).

### Bind HTTP ports to loopback only

By default, `docker-compose.yml` publishes ports `3000` and `8080` on all network interfaces (`0.0.0.0`). On a public VM, bind them to `127.0.0.1` so all HTTP traffic goes through Caddy and TLS.

Create `docker-compose.override.yml` in `/opt/gitly` (it leaves `docker-compose.yml` untouched for `git pull` updates and is applied automatically by `docker compose`):

```yaml
services:
  backend:
    ports: !override
      - "127.0.0.1:8080:8080"
      - "2222:2222"
  web:
    ports: !override
      - "127.0.0.1:3000:3000"
```

Verify the merged port bindings before starting:

```bash
docker compose config | grep -A4 'ports:'
```

### Build and start the stack

```bash
docker compose up --build -d
```

Wait for the one-shot init jobs (`seaweedfs-init`, `volume-init`, `db-restore`) to finish and check health:

```bash
docker compose ps -a
curl http://127.0.0.1:8080/healthz
```

Expected response from `/healthz`:

```json
{ "ok": true }
```

### Create the first admin account

Admins need [two-factor sign-in](backend/security.md#admins-and-two-factor). Before the first start, put one of these in `.env`:

- Email settings that work, and a real address for the admin (not `@gitly.local`). The admin then signs in with emailed codes.
- `GITLY_SECRET_KEY` with at least 32 characters. The admin then sets up an authenticator app at the first sign-in.

Setting both is best. Without either, `gitly admin create` refuses, and a backend with `GITLY_ADMIN_USERNAME` set does not start.

```bash
docker compose exec backend gitly admin create \
  --username alice \
  --email alice@developer.com \
  --password 'replace-with-strong-password' \
  --display-name "Alice"
```

The password must be at least 8 characters.

If an admin loses access, run these on the server:

```bash
docker compose exec backend gitly admin set-email --username alice --email alice@developer.com   # lost or wrong inbox
docker compose exec backend gitly admin reset-2fa --username alice                               # lost authenticator app
```

With the SST stack, use the longer `docker compose -p gitly ...` command shown in [Creating the admin user](#creating-the-admin-user).

## 4. Configure Caddy

Edit `/etc/caddy/Caddyfile`.

### Option A (Cloudflare DNS only - automatic Let's Encrypt)

```caddyfile
git.developer.com {
    reverse_proxy 127.0.0.1:3000
}
```

### Option B (Cloudflare Proxied - Origin Certificate)

```caddyfile
git.developer.com {
    tls /etc/caddy/certs/origin.pem /etc/caddy/certs/origin.key
    reverse_proxy 127.0.0.1:3000
}
```

### Optional: route large Git HTTP transfers straight to the backend

`web/server.mjs` streams Git Smart HTTP requests to the backend, but it uses Node's default 5-minute `requestTimeout`. If you clone or push very large repositories over HTTPS, let Caddy send Git Smart HTTP paths straight to `127.0.0.1:8080`:

```caddyfile
git.developer.com {
    # Add `tls /etc/caddy/certs/origin.pem /etc/caddy/certs/origin.key` here if using Option B.
    @git_http path_regexp ^/[^/]+/[^/]+(?:\.git(?:/.*)?|/(?:info/refs|git-upload-pack|git-receive-pack))$
    reverse_proxy @git_http 127.0.0.1:8080
    reverse_proxy 127.0.0.1:3000
}
```

Validate and reload Caddy:

```bash
sudo caddy validate --config /etc/caddy/Caddyfile
sudo systemctl enable --now caddy
sudo systemctl reload caddy
```

## 5. Verify the deployment

1. **Web UI and cookies:** Open `https://git.developer.com` in a browser and sign in with your admin account. Enter the emailed code, or set up an authenticator app when asked. Create a test repository to confirm CSRF validation passes (`GITLY_PUBLIC_URL` matches) and check in browser DevTools that `__Host-gitly_session` has `HttpOnly`, `Secure`, and `Path=/`.
2. **Git over HTTPS:** Create a Personal Access Token (`glp_...`) under **Settings -> Access Tokens** with `repo:read` and `repo:write`, then clone and push:

   ```bash
   git clone https://git.developer.com/alice/test.git
   ```

   Enter your Gitly username (or `x-access-token`) and paste the `glp_...` token as the password. Admins and users with two-factor sign-in must use a PAT, not their account password.

3. **Git over SSH:** Add your SSH public key under **Settings -> SSH Keys**, then clone:

   ```bash
   # Option A (DNS only)
   git clone ssh://git@git.developer.com:2222/alice/test.git

   # Option B (Cloudflare Proxied, using the grey-cloud SSH subdomain)
   git clone ssh://git@ssh.git.developer.com:2222/alice/test.git
   ```

   Confirm the SSH host key exists on the VM (use `sudo` because `./data` is `0700` owned by uid `10001`) so the server keeps the same fingerprint across restarts:

   ```bash
   sudo ls -la /opt/gitly/data/ssh_host_ed25519_key
   ```

4. **Port exposure:** From another machine, verify `http://<VM_IP>:3000` and `http://<VM_IP>:8080` time out or refuse connections.

## Optional: serve Git SSH on port 22

If you want standard SCP-style clone URLs (`git@git.developer.com:alice/test.git`) instead of `ssh://...:2222/...`:

1. Move the VM's host OpenSSH server off port `22` (for example to `2200`):
   - Allow TCP `2200` in your Hetzner Cloud Firewall first.
   - Set `Port 2200` in `/etc/ssh/sshd_config` and restart SSH. On Ubuntu 24.04 with socket activation, update `ssh.socket` instead (`sudo systemctl edit ssh.socket`, override `ListenStream=` and `ListenStream=2200`, then run `sudo systemctl daemon-reload && sudo systemctl restart ssh.socket`).
   - **Verify you can open a new SSH session on port `2200`** before closing your current terminal.
2. Update `docker-compose.override.yml` to map host port `22` to container port `2222`:

   ```yaml
   services:
     backend:
       ports: !override
         - "127.0.0.1:8080:8080"
         - "22:2222"
     web:
       ports: !override
         - "127.0.0.1:3000:3000"
   ```

3. Set `GITLY_SSH_PORT=22` in `.env` and restart:

   ```bash
   docker compose up -d
   ```

4. Keep TCP `22` open in the firewall for Gitly SSH and `2200` for host administration (you can then close `2222`).

## Operations, backups, and caveats

### Backups

In the default Docker Compose stack, Litestream continuously replicates the SQLite database (`gitly-db` volume) to SeaweedFS (`seaweedfs-data` volume) **on the same VM**. To survive a lost VM, copy three things to off-VM storage (such as a Hetzner Storage Box, Cloudflare R2, or S3) on a regular schedule:

1. **`/opt/gitly/data`** - bare Git repositories (`./data/repos`) and the SSH host key (`./data/ssh_host_ed25519_key`).
2. **`seaweedfs-data` Docker volume** - issue/PR attachments, avatars, and the Litestream database replica.
3. **`/opt/gitly/.env`** - S3 keys and `GITLY_SECRET_KEY` (stored encrypted or in a password manager).

Keep repository backups and database backups close in time. Bare repositories are stored by numeric repo ID (`<id>.git`), so a restored database must match the repo directories on disk. For database restore steps, see [backend/setup.md#backup-and-restore](backend/setup.md#backup-and-restore).

### Updating Gitly

```bash
cd /opt/gitly
git pull
docker compose up --build -d
```

SQLite migrations run automatically when the backend starts.

**Before upgrading to required admin two-factor,** check these. They apply to installs whose database has no `012_session_confirmation.sql` migration yet.

- Admins with no two-factor method on are signed out.
- Each admin needs working email with a real address, or the server needs `GITLY_SECRET_KEY`. Without either, the backend starts and logs a warning, but those admins cannot use the web UI. Fix an address with `gitly admin set-email`.
- Admins who use their password for Git over HTTP need a personal access token or an SSH key. Create it before or after the upgrade, and update scripts and CI.
- Scripts that change users through the API must confirm the session at `POST /api/v1/admin/confirm` first.

### Production caveats to know

- **Client IP for rate limits:** Gitly's rate limiters key by client IP. The backend reads it from `X-Forwarded-For` only when the request comes from an address in `GITLY_TRUSTED_PROXIES`, walking the list from the right and skipping trusted proxies ([backend/security.md](backend/security.md#client-ip-authclientip)). The default trusts loopback and private ranges (`127.0.0.0/8`, `::1/128`, `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`), which covers Caddy on the host and the `web` container on the Docker network, for both the web route and the direct Git HTTP route. Caddy replaces any `X-Forwarded-For` sent by the client with the address it saw, and `web/server.mjs` appends its peer address. `CF-Connecting-IP`, `X-Real-IP`, and `Forwarded` are never read.
  - **Risk:** anyone who can reach the backend port (`8080`) from a trusted address, such as another container on the Docker network or another server on the same private network, can set `X-Forwarded-For` and pick their own rate-limit key. Keep `8080` bound to `127.0.0.1` and closed in the firewall, and set `GITLY_TRUSTED_PROXIES` to just your proxies' addresses (for example the Docker network's subnet) if other machines share that private network. `GITLY_TRUSTED_PROXIES=none` turns `X-Forwarded-For` off; then all clients behind the proxy share one bucket per limiter.
  - **Cloudflare proxied (Option B):** Caddy sees Cloudflare's addresses, not the client's. To key by the real client, set Caddy's global `servers { trusted_proxies static <Cloudflare IP ranges> }` option so Caddy keeps Cloudflare's `X-Forwarded-For`, and add the same ranges to `GITLY_TRUSTED_PROXIES` together with the private defaults (setting the variable replaces the defaults). Otherwise each Cloudflare edge address shares one bucket.
- **Failed password limits:** 20 failed password checks per account in 15 minutes, across web login, password change, two-factor settings, admin confirm, and Git over HTTPS, block that account's password checks until the window passes. Git over HTTPS with a password is also limited to 30 failures per client IP in 15 minutes and returns 429 when over a limit. Personal access tokens and SSH keys are never limited, so CI that uses a token is not affected.
- **Git push size limit:** One push may send at most `GITLY_MAX_PUSH_SIZE` (default and maximum 1 GiB) over HTTPS or SSH. A larger push is rejected and creates no refs. Each repo is also capped by `GITLY_MAX_REPO_SIZE` (default 3 GiB), and each user's repos together by `GITLY_REPO_QUOTA` (default 10 GiB). These caps are approximate, and concurrent pushes can overshoot ([backend/git.md](backend/git.md#repository-size-limits)). Still watch free disk space: the data disk also holds the database.
- **Diff file limit:** A commit, compare, or pull request diff with more than `GITLY_MAX_DIFF_FILES` changed files (default 5000, maximum 10000) shows as too large to display. Commits still show, and merging works up to a separate fixed limit of 100,000 changed files per side ([backend/git.md](backend/git.md#merge-size-limit)). Git uses memory for every changed path, so the limit stops a tiny malicious push from making Git use unbounded memory.
- **Timeouts:** REST API requests must send their body within 30 seconds and get their response within 60 seconds (uploads 5 and 6 minutes). Git HTTP transfers and downloads are cut off after 60 seconds without progress and after 1 hour in total. Git SSH connections close after 5 minutes without traffic, and each Git command stops after 1 hour ([backend/security.md](backend/security.md#timeouts)). Pushes or clones that take longer than an hour fail.
- **In-memory email queue:** Notification emails wait in a 256-slot in-memory queue and are lost if the backend crashes. Invite and admin reset emails are sent synchronously.
- **Cleanup:** At startup and every hour, the backend deletes expired and idle sessions and dead invite, reset, and two-factor records. It also removes or restores repo directories that a delete left behind ([backend/database.md](backend/database.md#cleanup)). Attachment objects of a deleted repo are deleted once. A failed delete is logged and not retried.
