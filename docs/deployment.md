# Deploying Gitly

Gitly runs in production on one Hetzner Cloud VM. Cloudflare provides DNS and R2 storage. One command, `make deploy`, creates the infrastructure and deploys the app. It uses [SST](https://sst.dev), and the code is in `infra/`.

This guide is for the person who runs the instance. For local development, the CLI, and all settings, see the [project README](../README.md). To run Gitly on another host, see [Other hosts](#other-hosts).

> [!WARNING]
> Repositories and the database are on the VM's disk. If the VM is deleted, you lose everything since the last [backup](#backups). Run `make deploy-diff` before you deploy an infrastructure change, and read [Changes that can delete data](#changes-that-can-delete-data).

## How it works

```text
browser, git over HTTPS ──► Caddy (:80, :443) ──┬──► web (127.0.0.1:3000) ──► backend
                                                └──► backend (127.0.0.1:8080), Git HTTP only
git over SSH ──► VM (:2222) ───────────────────────► backend

backend ──► /opt/gitly/db      SQLite database
        ──► /opt/gitly/data    repositories and the Git SSH host key
        ──► Cloudflare R2      attachments/

backup timer ──► Cloudflare R2 backups/
```

The deploy creates:

- **VM:** Ubuntu 24.04 with Docker, Caddy, and a 2 GB swap file. The default type is `cx23` (2 vCPU, 4 GB RAM, 40 GB disk) in `nbg1`.
- **Firewall:** Allows ping and inbound TCP `22`, `80`, `443`, and the Git SSH port (`2222`). Ports `3000` and `8080` listen on `127.0.0.1` only.
- **DNS:** `A` and `AAAA` records set to **DNS only**. Cloudflare's proxy is off, so Caddy manages the TLS certificates, Git SSH works on the same hostname, and Cloudflare's upload limit does not apply to pushes.
- **R2 bucket:** Holds `attachments/` and `backups/`. Only `backups/` expires.
- **App:** Two containers, `backend` and `web`, from `deploy/docker-compose.r2.yml`. The images are built on the VM.
- **Backup timer:** A systemd timer that runs once a day.

SST keeps its state in your Cloudflare account. The state includes the generated keys, so treat access to that account as access to the server.

Run only one backend for each instance. Repository locks are in memory, and SQLite has one writer. To handle more load, use a larger VM.

## First deploy

### Before you start

You need:

- `bun`, `ssh`, and `tar` on your machine.
- An SSH key pair. Create one with `ssh-keygen -t ed25519` if you have none.
- A domain whose DNS zone is in your Cloudflare account.
- These credentials:

| Setting | What it is |
| --- | --- |
| `HCLOUD_TOKEN` | Hetzner Cloud API token with Read & Write access |
| `CLOUDFLARE_API_TOKEN` | Cloudflare API token with `Account: Workers R2 Storage: Edit`, `Zone: Zone: Read`, and `Zone: DNS: Edit` |
| `CLOUDFLARE_DEFAULT_ACCOUNT_ID` | Cloudflare account ID |
| `R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY` | R2 S3 API credentials with `Object Read & Write` |

### Configure

1. Copy the example file and protect it:

   ```bash
   cp infra/.env.example infra/.env
   chmod 600 infra/.env
   ```

2. In `infra/.env`, set the credentials above and `GITLY_DOMAIN`, for example `git.example.com`.

   The deploy finds the Cloudflare zone from the last two parts of the domain. For a domain such as `git.example.co.uk`, set `CLOUDFLARE_ZONE_NAME=example.co.uk` or `CLOUDFLARE_ZONE_ID`.

3. Set the first admin: `GITLY_ADMIN_USERNAME`, `GITLY_ADMIN_EMAIL`, and `GITLY_ADMIN_PASSWORD` (at least 8 characters). You can also [create the admin later](#manage-admins).

4. Optional: set up email. See [Choosing an email provider](../README.md#choosing-an-email-provider).

`infra/.env.example` describes every setting. See [Settings](#settings) for how they work.

### Deploy

```bash
make deploy
```

The deploy may ask which [admin SSH key](#admin-ssh-key) to use. It then creates the infrastructure, waits for the VM to finish its setup, copies the source, builds the containers, and checks that the backend is healthy. At the end it prints the site URL and the VM's IP address.

### Check it

1. Open `https://<GITLY_DOMAIN>` and sign in. Admins must use [two-factor sign-in](backend/security.md#admins-and-two-factor). An authenticator app always works here, because the deploy sets `GITLY_SECRET_KEY`. Emailed codes also need email to be set up and a real admin address.
2. Create a repository. Add your public key under **Settings -> SSH Keys**, then clone it:

   ```bash
   git clone ssh://git@<GITLY_DOMAIN>:2222/<owner>/<repo>.git
   ```

3. From your own machine, check that `http://<VM_IP>:3000` and `http://<VM_IP>:8080` do not answer.
4. [Run a backup](#backups) and check that the archive is in R2.

## Update Gitly

Get the new code, preview the change, and deploy:

```bash
git pull
make deploy-diff
make deploy
```

`make deploy` sends the files in your working tree, including uncommitted changes. It updates the app only when the app source, the sync script, or a setting changed. To deploy anyway, run `FORCE_DEPLOY=1 make deploy`.

The site can be unavailable for a short time while the containers restart. Database migrations run when the backend starts.

**From a version without required admin two-factor:** If your database does not have the `012_session_confirmation.sql` migration yet, expect these changes:

- Admins with no two-factor method are signed out and must set one up.
- Admins can no longer use a password for Git over HTTPS. They need a personal access token or an SSH key.
- Scripts that change users through the API must first confirm the session with `POST /api/v1/admin/confirm`.

## Settings

Change settings in `infra/.env`, then run `make deploy`. Do not edit `/opt/gitly/.env` on the VM, because the next deploy overwrites it.

You can set any backend setting from the [README](../README.md#environment-variables), except the ones the deploy controls: listen addresses, data paths, storage, and public URLs. An empty value means the default.

Take care with these:

- **`GITLY_SECRET_KEY`** encrypts authenticator app secrets. The deploy generates one if it is empty. If you change it later, existing authenticator apps stop working. Keep a copy outside the VM, because backups do not include it. To read the current value, run this on the VM:

  ```bash
  grep GITLY_SECRET_KEY /opt/gitly/.env
  ```

- **`GITLY_SSH_PORT`** cannot be `22`. The VM's own SSH server uses that port, and the deploy needs it.
- **`STAGE`** selects the SST stage. The default is `production`. Each stage is a separate instance with its own VM, so give each one its own `GITLY_DOMAIN`.

### Changes that can delete data

Run `make deploy-diff` first. **Stop if it shows that `gitly-server` or `gitly-r2-bucket` will be replaced or deleted**, unless you intend that and have a backup.

- **VM:** `HCLOUD_LOCATION` replaces the VM. `HCLOUD_SERVER_TYPE` resizes it, which needs downtime. A larger disk cannot be made smaller again.
- **Bucket:** `GITLY_R2_BUCKET` and `GITLY_R2_LOCATION` can replace the bucket, which holds all attachments and backups.
- **Cloud-init and Hetzner SSH keys:** Changes to these in `infra/sst.config.ts` are ignored for an existing VM, because Hetzner could only apply them by replacing it. They reach new VMs only. Make the same change by hand on an existing VM.

## Access and SSH keys

Three different keys are used:

| Key | Purpose | Where it comes from |
| --- | --- | --- |
| Deploy key | Lets the deploy script sign in to the VM | Generated by SST |
| Admin key | Lets you sign in to the VM as `root` | Your own public key |
| Host key | Proves to the deploy script that it reached the right VM | Generated by SST for new VMs |

Git over SSH has its own host key, in `/opt/gitly/data`.

### Admin SSH key

`make deploy` and `make deploy-diff` choose your public key in this order:

1. **`HCLOUD_SSH_PUBLIC_KEY`**, if it is set. Use a path to a `.pub` file or a raw public key in quotes.
2. **`~/.ssh/*.pub`** otherwise:
   - One key: it is used.
   - Several keys: you must choose one. The deploy then prints the line to add to `infra/.env`, so it does not ask again. Without a terminal, such as in CI, it stops and lists the keys.
   - No key: it stops and tells you how to add one.

`make deploy` then gives the key root access, so you can sign in:

```bash
ssh root@<VM_IP>
```

If you change the key, the next deploy replaces the old one. It only replaces the line marked `gitly-admin-key` in `/root/.ssh/authorized_keys`. A key that an older Gitly version installed has no such mark, so remove it by hand.

### Host key check

The deploy sends secrets to the VM, so it first checks the VM's host key against `infra/.sst/known_hosts-<SERVER_ID>`. If the key does not match, it stops before it sends anything.

- **New VMs** get a host key from SST. You can deploy them from any machine that has the same `infra/.env`.
- **VMs created before SST generated the host key** keep their original key. The only record of it is the `known_hosts` file on the machine that deployed them. Keep a copy of that file.

### Recover from a host key mismatch

A mismatch is expected if you deploy an older VM from another machine, or if you deleted `infra/.sst`. Otherwise, someone may be intercepting the connection. Do not deploy until you know the reason.

If you have the original `known_hosts-<SERVER_ID>` file, copy it to `infra/.sst/`. If not, read the key from the VM without using SSH:

1. Open the server in the Hetzner Cloud console, start its web console, and log in as `root`. If you have no root password, reset it on the server's **Rescue** tab.
2. Print the host key:

   ```bash
   cat /etc/ssh/ssh_host_ed25519_key.pub
   ```

3. On your machine, replace the content of the file named in the error with one line. Use the VM's IP address and the first two parts of the key:

   ```text
   <VM_IP> ssh-ed25519 AAAA...
   ```

4. Run `make deploy` again.

Do not take the key from `ssh-keyscan` or an SSH prompt. An attacker on the network can fake both.

## Run and maintain

Sign in to the VM as `root` for the commands in this section. Define this helper first. It lasts until you sign out:

```bash
gitly_compose() {
  docker compose -p gitly --env-file /opt/gitly/.env \
    -f /opt/gitly/deploy/docker-compose.r2.yml "$@"
}
```

### Status and logs

```bash
gitly_compose ps
gitly_compose logs --tail=100 backend web
curl http://127.0.0.1:8080/healthz    # {"ok":true}
journalctl -u caddy -n 50             # HTTPS and certificates
df -h /                               # free disk space
```

### Manage admins

```bash
# Create an admin
gitly_compose exec backend gitly admin create \
  --username alice --email alice@example.com --password 'a-strong-password'

# Change an address when the inbox is lost or wrong
gitly_compose exec backend gitly admin set-email --username alice --email alice@example.com

# Turn off two-factor sign-in when the second factor is lost
gitly_compose exec backend gitly admin reset-2fa --username alice
```

### Backups

`gitly-backup.timer` runs at 03:00 UTC, with a random delay of up to 5 minutes. Set `GITLY_BACKUP_CALENDAR` to change the time. Backups are kept for 2 days. Set `GITLY_BACKUP_RETENTION_DAYS` to keep them longer.

Each run uploads `backups/gitly-backup-<time>.tar.gz` to R2. It needs free disk space on the VM for a copy of the database and the compressed archive.

| Data | In the archive? |
| --- | --- |
| Database, repositories, Git SSH host key | Yes |
| Attachments | No. They are only in `attachments/` in the same bucket |
| `GITLY_SECRET_KEY` and other settings | No. Keep `infra/.env` and the secret key somewhere safe |

The archives and attachments share one bucket. For protection against losing the bucket or the Cloudflare account, copy both to another provider.

Run a backup now and check the result:

```bash
systemctl start gitly-backup.service
journalctl -u gitly-backup.service -n 20
systemctl list-timers gitly-backup.timer
```

The log shows `uploaded s3://<bucket>/backups/...` when it worked.

### Restore a backup

If the VM still exists, start at step 1. If it was deleted outside SST, for example in the Hetzner console, SST does not know that yet. Update its state on your machine, then create a new VM:

```bash
(cd infra && set -a && source .env && set +a && bunx sst refresh --stage production)
make deploy-diff    # gitly-server should be created
make deploy
```

`gitly restore` replaces the database, the repositories, and the Git SSH host key with the ones in an archive. It does not download from R2. It also works on a fresh VM after `make deploy`.

Before you start:

- Keep `GITLY_SECRET_KEY` the same as when the backup was made, or authenticator apps will not work.
- Deploy a Gitly version that is at least as new as the one that made the backup. Older backups are migrated. Newer ones are refused.
- Check the free disk space with `df -h /`. The VM must hold the archive, the current data, and the restored data at the same time.
- Restore only an archive you trust. It replaces the whole database ([why this matters](backend/security.md#restoring-a-backup)).

1. Download the archive from the bucket's `backups/` folder in the Cloudflare dashboard. Copy it to the VM from your machine:

   ```bash
   scp gitly-backup-<time>.tar.gz root@<VM_IP>:/root/
   ```

2. On the VM, define `gitly_compose` as shown [above](#run-and-maintain). Stop the backup timer and Gitly:

   ```bash
   sudo systemctl stop gitly-backup.timer gitly-backup.service
   gitly_compose down
   ```

3. Restore. `--from -` reads the archive from stdin. `--force` allows it to replace the current data:

   ```bash
   gitly_compose run --rm -T backend restore --from - --force < /root/gitly-backup-<time>.tar.gz
   ```

   Read the warnings in the output. See [If restore warns or fails](#if-restore-warns-or-fails).

4. Start Gitly and the backup timer:

   ```bash
   gitly_compose up -d
   curl http://127.0.0.1:8080/healthz
   sudo systemctl start gitly-backup.timer
   ```

5. Sign in and open a few repositories. Restore keeps the old data as `<path>.pre-restore-<UTC time>` and never deletes it. If something is wrong, [go back to the old data](#go-back-to-the-old-data). When everything works, list the old copies:

   ```bash
   ls -ld /opt/gitly/db/*.pre-restore-* /opt/gitly/data/*.pre-restore-*
   ```

   Check that the list holds only copies you no longer need. Then delete them and the archive:

   ```bash
   rm -rf /opt/gitly/db/*.pre-restore-* /opt/gitly/data/*.pre-restore-*
   rm /root/gitly-backup-<time>.tar.gz
   ```

#### After a restore

- Everyone must sign in again. Resend open invites.
- Access tokens, SSH keys, and passwords are as they were at backup time. Anything you revoked or changed since then is valid again, so review it. Check user accounts, roles, and repository access too.
- Attachments are not in the archive. They stay in R2. Ones deleted since the backup stay missing.

#### If restore warns or fails

A warning does not stop the restore. It warns about:

- **Repositories:** one in the database has no files in the archive, or the archive has no `repos/` directory at all. One fails the `git fsck` connectivity check, which a push during the backup can cause. Or git is not installed, so none were checked.
- **Left out:** unexpected entries under `repos/`. Repo directories with no database row are dropped too, and the summary lists them.
- **Database:** rows that point to a missing row (foreign key violations).
- **Authenticator apps:** secrets that the current `GITLY_SECRET_KEY` cannot decrypt. Set the old key, or run `gitly admin reset-2fa` for those users.
- **SSH host key:** the archive has none. The current key stays. If there is none, a new one is made at start, and SSH clients warn about it.
- **Earlier restores:** an interrupted one was undone first. Or a killed one left a `.gitly-restore-*` staging directory, which you can delete if no other restore is running.
- **Disk:** the data is in place, but it could not be flushed to disk.

If a check fails, the current data stays in place. If the swap hits an error, restore puts the old data back. Fix the cause and run step 3 again, or go to step 4 to start Gitly with the old data.

If the output says the old data could not be put back, or restore is interrupted during the swap (for example by a reboot), Gitly refuses to start. Fix the cause and run step 3 again. It first puts the old data back, then restores.

#### Go back to the old data

Use this when a restore succeeded but turns out wrong, and you have not deleted the old copies. Anything written since the restore is then lost from the live server.

1. Stop the backup timer and Gitly, as in step 2.
2. Find the `<UTC time>` stamp in the paths that the restore printed, such as `20260131T030000Z`. Set it below and run the block. It moves the restored data into a new directory, then gives the old data its names back. It stops at the first error.

   ```bash
   (
     set -e
     stamp=<UTC time>
     db=/opt/gitly/db
     data=/opt/gitly/data
     aside=/opt/gitly/restored-$stamp
     ls -d "$db/gitly.db.pre-restore-$stamp" "$data/repos.pre-restore-$stamp"
     mkdir -m 700 "$aside"

     for f in "$db/gitly.db" "$db/gitly.db-wal" "$db/gitly.db-shm" "$db/gitly.db-journal" "$data/repos"; do
       if [ -e "$f" ]; then mv -n "$f" "$aside/"; fi
     done

     mv -n "$db/gitly.db.pre-restore-$stamp" "$db/gitly.db"
     for s in -wal -shm -journal; do
       f="$db/gitly.db.pre-restore-$stamp$s"
       if [ -e "$f" ]; then mv -n "$f" "$db/gitly.db$s"; fi
     done
     mv -n "$data/repos.pre-restore-$stamp" "$data/repos"

     key="$data/ssh_host_ed25519_key"
     if [ -e "$key.pre-restore-$stamp" ]; then
       if [ -e "$key" ]; then mv -n "$key" "$aside/"; fi
       mv -n "$key.pre-restore-$stamp" "$key"
     fi
   )
   ```

   A `-wal` file from the restored database must never stay beside the old `gitly.db`. The block moves it away first. The host key moves only if the restore saved one. When the archive had no key, the live key was never replaced.

3. Start Gitly and the timer, as in step 4. Delete `/opt/gitly/restored-<UTC time>` when you no longer need it.

## Remove an instance

> [!CAUTION]
> `make deploy-destroy` deletes the VM **on every stage, including `production`**, which is the default stage. SST's `retain` setting for production does not protect the Hetzner VM or the R2 bucket.

Take a backup and copy it and the attachments out of the bucket first. Then name the stage explicitly. If `infra/.env` sets `STAGE`, that value is used instead, so check it first:

```bash
STAGE=<stage> make deploy-destroy
```

## Troubleshooting

| Problem | What to do |
| --- | --- |
| `no SSH public key found` | Create a key, or set `HCLOUD_SSH_PUBLIC_KEY`. See [Admin SSH key](#admin-ssh-key) |
| `the SSH host key ... does not match the pinned key` | See [Recover from a host key mismatch](#recover-from-a-host-key-mismatch) |
| `timed out waiting for SSH` | Check in the Hetzner console that the VM is running, then deploy again. The error includes the last SSH message |
| `docker`, `caddy`, or `boto3` is missing during the deploy | The first-boot setup failed. On the VM, read `/var/log/cloud-init-output.log`, then run `/usr/local/sbin/gitly-bootstrap.sh` |
| `Gitly backend failed health check!` | Read the logs that the deploy prints. An invalid setting stops the backend at startup |
| The site has no valid certificate | Check that the domain resolves to the VM, and read the Caddy logs |

## Limits to know

- **Transfers:** Git transfers stop after 1 hour ([timeouts](backend/security.md#timeouts)).
- **Sizes:** By default, a push can be 1 GiB, a repository 3 GiB, and one user's repositories 10 GiB together. These limits are approximate, so watch the disk ([size limits](backend/git.md#repository-size-limits)).
- **Forks:** Each fork is a full copy and uses its own disk space.
- **Client addresses:** Rate limits use the client IP that Caddy passes on. Keep port `8080` closed to other machines. If you put another proxy in front, set `GITLY_TRUSTED_PROXIES` ([client IP](backend/security.md#client-ip-authclientip)).
- **Email:** Notification emails wait in memory and are lost if the backend crashes.

See [By design](by-design.md) for more behavior that can surprise you.

## Other hosts

The deploy supports only Hetzner Cloud and Cloudflare. On another host, use the [Docker Compose stack in the README](../README.md#docker-compose). It stores attachments and database copies in SeaweedFS on the same machine. Before you make it public:

- **Close the HTTP ports.** `docker-compose.yml` publishes `3000` and `8080` on all interfaces, and Docker's rules bypass `ufw`. Bind them to loopback in a `docker-compose.override.yml` (needs Compose 2.24.4 or newer):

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

- **Add HTTPS.** Put a reverse proxy such as Caddy in front of `127.0.0.1:3000`.
- **Set the public addresses.** Set `GITLY_PUBLIC_URL` and `GITLY_GIT_HTTP_URL` to the exact `https://` address, and `GITLY_SSH_HOST` to the hostname. Sign-in fails if `GITLY_PUBLIC_URL` does not match the address in the browser.
- **Prepare the data directory.** `./data` must belong to uid `10001`: `mkdir -p data && sudo chown 10001:10001 data`.
- **Back up off the machine.** Copy `./data`, the `seaweedfs-data` volume, and `.env`. See [Backup and restore](backend/setup.md#backup-and-restore).
