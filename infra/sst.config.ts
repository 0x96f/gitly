/// <reference path="./.sst/platform/config.d.ts" />

export default $config({
  app(input) {
    return {
      name: "gitly",
      removal: input?.stage === "production" ? "retain" : "remove",
      home: "cloudflare",
      providers: {
        hcloud: { package: "@pulumi/hcloud", version: "1.45.0" },
        cloudflare: "6.15.0",
        command: { package: "@pulumi/command", version: "1.3.0" },
        tls: { package: "@pulumi/tls", version: "5.6.4" },
        random: { package: "@pulumi/random", version: "4.21.7" },
      },
    };
  },
  async run() {
    const fs = await import("node:fs");
    const os = await import("node:os");
    const path = await import("node:path");
    const crypto = await import("node:crypto");

    // --- Helpers for reading and validating environment variables ---

    const requireEnv = (name: string): string => {
      const val = process.env[name]?.trim();
      if (!val) {
        throw new Error(`Missing required environment variable: ${name}`);
      }
      return val;
    };

    const optionalEnv = (name: string, fallback = ""): string => {
      const val = process.env[name]?.trim();
      return val && val.length > 0 ? val : fallback;
    };

    const assertMaxChars = (name: string, val: string, max: number): string => {
      if ([...val].length > max) {
        throw new Error(`${name} must be at most ${max} characters`);
      }
      return val;
    };

    const assertNoControlChars = (name: string, val: string): string => {
      if (/[\r\n\0]/.test(val)) {
        throw new Error(`${name} must not contain newline or NUL characters`);
      }
      return val;
    };

    // --- Required configuration ---

    // Validate provider credentials early so errors are clear before planning.
    requireEnv("HCLOUD_TOKEN");
    requireEnv("CLOUDFLARE_API_TOKEN");

    const cfAccountId = assertNoControlChars(
      "CLOUDFLARE_DEFAULT_ACCOUNT_ID",
      requireEnv("CLOUDFLARE_DEFAULT_ACCOUNT_ID"),
    );
    const r2AccessKeyId = assertNoControlChars(
      "R2_ACCESS_KEY_ID",
      requireEnv("R2_ACCESS_KEY_ID"),
    );
    const r2SecretAccessKey = assertNoControlChars(
      "R2_SECRET_ACCESS_KEY",
      requireEnv("R2_SECRET_ACCESS_KEY"),
    );

    const domain = requireEnv("GITLY_DOMAIN").toLowerCase().replace(/\.$/, "");
    if (
      !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$/.test(
        domain,
      )
    ) {
      throw new Error(
        `GITLY_DOMAIN must be a valid DNS hostname (got "${domain}")`,
      );
    }

    // --- Optional configuration & defaults ---

    const stageSlug = $app.stage
      .toLowerCase()
      .replace(/[^a-z0-9-]+/g, "-")
      .replace(/^-+|-+$/g, "");
    if (!stageSlug) {
      throw new Error(`Invalid SST stage name: "${$app.stage}"`);
    }
    const resourcePrefix = `gitly-${stageSlug}`;

    const serverType = assertNoControlChars(
      "HCLOUD_SERVER_TYPE",
      optionalEnv("HCLOUD_SERVER_TYPE", "cx23"),
    );
    const location = assertNoControlChars(
      "HCLOUD_LOCATION",
      optionalEnv("HCLOUD_LOCATION", "nbg1"),
    );

    const rawSshPort = optionalEnv("GITLY_SSH_PORT", "2222");
    if (!/^\d+$/.test(rawSshPort)) {
      throw new Error(
        `GITLY_SSH_PORT must be an integer between 1 and 65535 (got "${rawSshPort}")`,
      );
    }
    const sshPort = Number(rawSshPort);
    if (!Number.isInteger(sshPort) || sshPort < 1 || sshPort > 65535) {
      throw new Error(
        `GITLY_SSH_PORT must be an integer between 1 and 65535 (got "${rawSshPort}")`,
      );
    }
    if (sshPort === 22) {
      throw new Error(
        "GITLY_SSH_PORT cannot be 22 because host OpenSSH uses port 22 for SST deployments; use 2222 or another port",
      );
    }

    const r2BucketName = optionalEnv("GITLY_R2_BUCKET", resourcePrefix).toLowerCase();
    if (!/^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$/.test(r2BucketName)) {
      throw new Error(
        `GITLY_R2_BUCKET must be 3-63 lowercase letters, digits, or hyphens (got "${r2BucketName}")`,
      );
    }

    const r2Location = optionalEnv("GITLY_R2_LOCATION");
    if (
      r2Location &&
      !["apac", "eeur", "enam", "weur", "wnam", "oc"].includes(r2Location)
    ) {
      throw new Error(
        `GITLY_R2_LOCATION must be one of apac, eeur, enam, weur, wnam, oc (got "${r2Location}")`,
      );
    }

    const rawRetentionDays = optionalEnv("GITLY_BACKUP_RETENTION_DAYS", "2");
    if (!/^\d+$/.test(rawRetentionDays)) {
      throw new Error(
        `GITLY_BACKUP_RETENTION_DAYS must be an integer >= 1 (got "${rawRetentionDays}")`,
      );
    }
    const backupRetentionDays = Number(rawRetentionDays);
    if (!Number.isInteger(backupRetentionDays) || backupRetentionDays < 1) {
      throw new Error(
        `GITLY_BACKUP_RETENTION_DAYS must be an integer >= 1 (got "${rawRetentionDays}")`,
      );
    }

    const backupCalendar = assertNoControlChars(
      "GITLY_BACKUP_CALENDAR",
      optionalEnv("GITLY_BACKUP_CALENDAR", "*-*-* 03:00:00 UTC"),
    );

    const explicitSecretKey = optionalEnv("GITLY_SECRET_KEY");
    if (explicitSecretKey) {
      assertNoControlChars("GITLY_SECRET_KEY", explicitSecretKey);
      if (explicitSecretKey.length < 32) {
        throw new Error("GITLY_SECRET_KEY must be at least 32 characters long");
      }
    }

    const adminUsername = assertNoControlChars(
      "GITLY_ADMIN_USERNAME",
      optionalEnv("GITLY_ADMIN_USERNAME"),
    );
    const adminEmail = assertNoControlChars(
      "GITLY_ADMIN_EMAIL",
      optionalEnv("GITLY_ADMIN_EMAIL"),
    );
    const adminPassword = assertNoControlChars(
      "GITLY_ADMIN_PASSWORD",
      process.env.GITLY_ADMIN_PASSWORD ?? "",
    );

    // Email is off when GITLY_MAIL_PROVIDER is empty. There is no default.
    const mailProvider = assertNoControlChars(
      "GITLY_MAIL_PROVIDER",
      optionalEnv("GITLY_MAIL_PROVIDER", "").trim().toLowerCase(),
    );
    if (
      mailProvider !== "" &&
      mailProvider !== "cloudflare" &&
      mailProvider !== "resend"
    ) {
      throw new Error(
        `GITLY_MAIL_PROVIDER must be empty, "cloudflare" or "resend", got "${mailProvider}"`,
      );
    }
    const cfMailAccountId = assertNoControlChars(
      "GITLY_CF_ACCOUNT_ID",
      optionalEnv("GITLY_CF_ACCOUNT_ID"),
    );
    const cfMailApiToken = assertNoControlChars(
      "GITLY_CF_API_TOKEN",
      optionalEnv("GITLY_CF_API_TOKEN"),
    );
    const resendApiKey = assertNoControlChars(
      "GITLY_RESEND_API_KEY",
      optionalEnv("GITLY_RESEND_API_KEY"),
    );
    const mailFrom = assertNoControlChars(
      "GITLY_MAIL_FROM",
      optionalEnv("GITLY_MAIL_FROM"),
    );
    const mailFromName = assertNoControlChars(
      "GITLY_MAIL_FROM_NAME",
      optionalEnv("GITLY_MAIL_FROM_NAME"),
    );
    // Instance branding. Empty means the default. Both the backend and the web
    // server read these, so the deploy script passes them to both.
    const instanceName = assertMaxChars(
      "GITLY_INSTANCE_NAME",
      assertNoControlChars(
        "GITLY_INSTANCE_NAME",
        optionalEnv("GITLY_INSTANCE_NAME"),
      ),
      64,
    );
    const instanceDescription = assertMaxChars(
      "GITLY_INSTANCE_DESCRIPTION",
      assertNoControlChars(
        "GITLY_INSTANCE_DESCRIPTION",
        optionalEnv("GITLY_INSTANCE_DESCRIPTION"),
      ),
      200,
    );

    // Optional backend settings. Empty means the backend default, and the
    // backend rejects invalid values at startup.
    const backendSecureCookies = assertNoControlChars(
      "GITLY_SECURE_COOKIES",
      optionalEnv("GITLY_SECURE_COOKIES"),
    );
    const backendSessionIdleTimeout = assertNoControlChars(
      "GITLY_SESSION_IDLE_TIMEOUT",
      optionalEnv("GITLY_SESSION_IDLE_TIMEOUT"),
    );
    const backendTrustedProxies = assertNoControlChars(
      "GITLY_TRUSTED_PROXIES",
      optionalEnv("GITLY_TRUSTED_PROXIES"),
    );
    const backendAttachmentQuota = assertNoControlChars(
      "GITLY_ATTACHMENT_QUOTA",
      optionalEnv("GITLY_ATTACHMENT_QUOTA"),
    );
    const backendMaxPushSize = assertNoControlChars(
      "GITLY_MAX_PUSH_SIZE",
      optionalEnv("GITLY_MAX_PUSH_SIZE"),
    );
    const backendMaxDiffFiles = assertNoControlChars(
      "GITLY_MAX_DIFF_FILES",
      optionalEnv("GITLY_MAX_DIFF_FILES"),
    );
    const backendMaxRepoSize = assertNoControlChars(
      "GITLY_MAX_REPO_SIZE",
      optionalEnv("GITLY_MAX_REPO_SIZE"),
    );
    const backendRepoQuota = assertNoControlChars(
      "GITLY_REPO_QUOTA",
      optionalEnv("GITLY_REPO_QUOTA"),
    );

    // With a provider selected, its required settings must all be set. With
    // no provider, other mail settings are ignored and email stays off.
    if (mailProvider !== "") {
      const requiredMailVars: Record<string, string> =
        mailProvider === "resend"
          ? { GITLY_RESEND_API_KEY: resendApiKey, GITLY_MAIL_FROM: mailFrom }
          : {
              GITLY_CF_ACCOUNT_ID: cfMailAccountId,
              GITLY_CF_API_TOKEN: cfMailApiToken,
              GITLY_MAIL_FROM: mailFrom,
            };
      if (Object.values(requiredMailVars).some((v) => !v)) {
        throw new Error(
          `GITLY_MAIL_PROVIDER=${mailProvider} requires ${Object.keys(requiredMailVars).join(", ")} to all be set`,
        );
      }
    }

    // Check that text is one SSH public key and return it as "<type> <base64>",
    // without the comment. Errors never include the text, because it could be a
    // private key.
    const parseSshPublicKey = (source: string, text: string): string => {
      if (text.includes("PRIVATE KEY")) {
        throw new Error(
          `${source} is a private key. Use the public key (the .pub file) instead`,
        );
      }
      const key = text.trim();
      const match =
        /^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(?:256|384|521)|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com)[ \t]+([A-Za-z0-9+/]+={0,2})(?:[ \t][^\r\n\0]*)?$/.exec(
          key,
        );
      // The key data starts with its own type name. It must match the type in front.
      const data = Buffer.from(match?.[2] ?? "", "base64");
      const typeLength = data.length > 4 ? data.readUInt32BE(0) : 0;
      if (
        !match ||
        data.length <= 4 + typeLength ||
        data.toString("latin1", 4, 4 + typeLength) !== match[1]
      ) {
        throw new Error(`${source} is not a valid SSH public key`);
      }
      return `${match[1]} ${match[2]}`;
    };

    // Optional personal SSH public key (raw key string or local path like
    // ~/.ssh/id_ed25519.pub). scripts/deploy.sh picks one and sets this.
    const rawPersonalSshKey = optionalEnv("HCLOUD_SSH_PUBLIC_KEY");
    let personalSshPublicKey = "";
    if (
      /^(?:ssh-|ecdsa-|sk-)[^\s/]*\s/.test(rawPersonalSshKey) ||
      /PRIVATE KEY|[\r\n\0]/.test(rawPersonalSshKey)
    ) {
      personalSshPublicKey = parseSshPublicKey(
        "HCLOUD_SSH_PUBLIC_KEY",
        rawPersonalSshKey,
      );
    } else if (rawPersonalSshKey) {
      const expandedPath = rawPersonalSshKey.startsWith("~/")
        ? path.join(os.homedir(), rawPersonalSshKey.slice(2))
        : rawPersonalSshKey;
      if (!fs.statSync(expandedPath, { throwIfNoEntry: false })?.isFile()) {
        throw new Error(
          `HCLOUD_SSH_PUBLIC_KEY file not found: ${expandedPath}`,
        );
      }
      personalSshPublicKey = parseSshPublicKey(
        `HCLOUD_SSH_PUBLIC_KEY file ${expandedPath}`,
        fs.readFileSync(expandedPath, "utf8"),
      );
    }

    // Resolve Cloudflare zone ID directly or by zone name / apex of GITLY_DOMAIN.
    const explicitZoneId = optionalEnv("CLOUDFLARE_ZONE_ID");
    const derivedZoneName = domain.split(".").slice(-2).join(".");
    const zoneName = optionalEnv("CLOUDFLARE_ZONE_NAME", derivedZoneName)
      .toLowerCase()
      .replace(/\.$/, "");

    const zoneId: $util.Input<string> = explicitZoneId
      ? explicitZoneId
      : cloudflare.getZoneOutput({
          filter: {
            name: zoneName,
            account: { id: cfAccountId },
          },
        }).id;

    // --- Persistent secrets & deploy SSH key ---

    const generatedSecretKey = explicitSecretKey
      ? undefined
      : new random.RandomPassword("gitly-secret-key", {
          length: 48,
          special: false,
        });

    const gitlySecretKey: $util.Output<string> = generatedSecretKey
      ? generatedSecretKey.result
      : $util.secret(explicitSecretKey);

    const deployKey = new tls.PrivateKey("gitly-deploy-key", {
      algorithm: "ED25519",
    });

    // The VM's OpenSSH host key. Cloud-init installs it on a new VM, and the
    // deploy script pins its public key before the first connection.
    const hostKey = new tls.PrivateKey("gitly-host-key", {
      algorithm: "ED25519",
    });
    const hostPublicKey = hostKey.publicKeyOpenssh.apply((key) => key.trim());

    const commonLabels: Record<string, string> = {
      app: "gitly",
      stage: stageSlug,
      "managed-by": "sst",
    };

    // --- Hetzner Cloud SSH key, Firewall, and VM ---

    // Only the deploy key is registered with Hetzner. Hetzner rejects a public key
    // that the project already has, so registering the personal key could fail the
    // deploy. The deploy script adds the personal key to authorized_keys instead.

    const deploySshKey = new hcloud.SshKey("gitly-deploy-ssh-key", {
      name: `${resourcePrefix}-deploy`,
      publicKey: deployKey.publicKeyOpenssh.apply((key) => key.trim()),
      labels: commonLabels,
    });

    const allSourceIps = ["0.0.0.0/0", "::/0"];
    const firewallRules: hcloud.types.input.FirewallRule[] = [
      {
        description: "ICMP ping",
        direction: "in",
        protocol: "icmp",
        sourceIps: allSourceIps,
      },
      {
        description: "OpenSSH admin",
        direction: "in",
        protocol: "tcp",
        port: "22",
        sourceIps: allSourceIps,
      },
      {
        description: "HTTP (ACME and HTTPS redirect)",
        direction: "in",
        protocol: "tcp",
        port: "80",
        sourceIps: allSourceIps,
      },
      {
        description: "HTTPS (Caddy)",
        direction: "in",
        protocol: "tcp",
        port: "443",
        sourceIps: allSourceIps,
      },
      {
        description: "Gitly Git SSH",
        direction: "in",
        protocol: "tcp",
        port: String(sshPort),
        sourceIps: allSourceIps,
      },
    ];

    // Ports 3000 and 8080 remain closed on the firewall and bound to 127.0.0.1.
    const firewall = new hcloud.Firewall("gitly-firewall", {
      name: `${resourcePrefix}-fw`,
      rules: firewallRules,
      labels: commonLabels,
    });

    // Cloud-init runs only on the first boot of a new VM. It installs the host key
    // and the base packages. Keep runtime config out of it: the deploy script
    // handles that. The VM ignores later changes to this (see gitly-server below).
    const hostPrivateKeyYaml = hostKey.privateKeyOpenssh.apply((key) =>
      key
        .trim()
        .split(/\r?\n/)
        .map((line) => `    ${line}`)
        .join("\n"),
    );
    const userData = $interpolate`#cloud-config
ssh_keys:
  ed25519_private: |
${hostPrivateKeyYaml}
  ed25519_public: ${hostPublicKey}
package_update: true
write_files:
  - path: /usr/local/sbin/gitly-bootstrap.sh
    permissions: "0755"
    content: |
      #!/usr/bin/env bash
      set -euo pipefail
      export DEBIAN_FRONTEND=noninteractive

      # 1. Configure 2 GB swap file if not already present.
      if [ ! -f /swapfile ]; then
        fallocate -l 2G /swapfile
        chmod 600 /swapfile
        mkswap /swapfile
      fi
      if ! swapon --show | grep -q '/swapfile'; then
        swapon /swapfile
      fi
      if ! grep -q '^/swapfile ' /etc/fstab; then
        echo '/swapfile none swap sw 0 0' >> /etc/fstab
      fi

      # 2. Install base utilities, Python 3 + boto3 for backups, and apt keyring tools.
      apt-get update -y
      apt-get install -y \
        ca-certificates \
        curl \
        gnupg \
        debian-keyring \
        debian-archive-keyring \
        apt-transport-https \
        python3 \
        python3-boto3

      # 3. Install Docker Engine + Compose v2 plugin.
      if ! command -v docker >/dev/null 2>&1; then
        curl -fsSL https://get.docker.com | sh
      fi

      # 4. Install Caddy from the official apt repository.
      if ! command -v caddy >/dev/null 2>&1; then
        curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' \
          | gpg --dearmor --yes -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
        curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' \
          > /etc/apt/sources.list.d/caddy-stable.list
        chmod o+r /usr/share/keyrings/caddy-stable-archive-keyring.gpg /etc/apt/sources.list.d/caddy-stable.list
        apt-get update -y
        apt-get install -y caddy
      fi

      # 5. Prepare Gitly data, database, and backup config directories.
      mkdir -p /opt/gitly /opt/gitly/data /opt/gitly/db /etc/gitly
      chown 10001:10001 /opt/gitly/data /opt/gitly/db
      chmod 0700 /opt/gitly/data /opt/gitly/db
      chown root:10001 /etc/gitly
      chmod 0750 /etc/gitly

      # 6. Enable Docker and Caddy services.
      systemctl enable --now docker
      systemctl enable --now caddy
runcmd:
  - /usr/local/sbin/gitly-bootstrap.sh
`;

    const server = new hcloud.Server(
      "gitly-server",
      {
        name: resourcePrefix,
        image: "ubuntu-24.04",
        serverType,
        location,
        sshKeys: [deploySshKey.id],
        firewallIds: [firewall.id.apply((id) => Number(id))],
        publicNets: [
          {
            ipv4Enabled: true,
            ipv6Enabled: true,
          },
        ],
        userData,
        labels: commonLabels,
      },
      {
        // Hetzner cannot change these two on a running VM. Without ignoreChanges, any
        // change to them deletes the VM with all its data and creates an empty one.
        // New VMs still get the current values. Do not remove this.
        ignoreChanges: ["userData", "sshKeys"],
      },
    );

    // --- Cloudflare DNS (grey cloud / DNS-only for Caddy TLS, Git SSH, unlimited pushes) ---

    const dnsA = new cloudflare.DnsRecord("gitly-dns-a", {
      zoneId,
      name: domain,
      type: "A",
      content: server.ipv4Address,
      ttl: 1,
      proxied: false,
      comment: `Managed by SST (${resourcePrefix})`,
    });

    const dnsAAAA = new cloudflare.DnsRecord("gitly-dns-aaaa", {
      zoneId,
      name: domain,
      type: "AAAA",
      content: server.ipv6Address,
      ttl: 1,
      proxied: false,
      comment: `Managed by SST (${resourcePrefix})`,
    });

    // --- Cloudflare R2 bucket & lifecycle rule strictly for backups/ ---

    const r2Bucket = new cloudflare.R2Bucket("gitly-r2-bucket", {
      accountId: cfAccountId,
      name: r2BucketName,
      ...(r2Location ? { location: r2Location } : {}),
      storageClass: "Standard",
    });

    // Verified from @pulumi/cloudflare/types/input.d.ts:
    // R2BucketLifecycleRuleDeleteObjectsTransition.condition.maxAge is in SECONDS.
    // Scope strictly to "backups/" so "attachments/" objects are never expired.
    const r2Lifecycle = new cloudflare.R2BucketLifecycle(
      "gitly-r2-lifecycle",
      {
        accountId: cfAccountId,
        bucketName: r2Bucket.name,
        rules: [
          {
            id: "expire-gitly-backups",
            enabled: true,
            conditions: {
              prefix: "backups/",
            },
            deleteObjectsTransition: {
              condition: {
                type: "Age",
                maxAge: backupRetentionDays * 86400,
              },
            },
            abortMultipartUploadsTransition: {
              condition: {
                type: "Age",
                maxAge: 86400,
              },
            },
          },
        ],
      },
      { dependsOn: [r2Bucket] },
    );

    // --- Deterministic deploy hash over app sources + config ---

    const infraDir = process.cwd();
    const repoRoot = path.resolve(infraDir, "..");

    const excludedDirNames = new Set([
      "node_modules",
      ".git",
      ".output",
      ".tanstack",
      ".vinxi",
      "__pycache__",
    ]);
    const excludedRelPaths = new Set([
      "web/dist",
      "web/src/routeTree.gen.ts",
      "backend/bin",
      "data",
      ".env",
    ]);

    const hash = crypto.createHash("sha256");

    const walkAndHash = (relPath: string): void => {
      const normalized = relPath.split(path.sep).join("/");
      if (excludedRelPaths.has(normalized)) {
        return;
      }

      const fullPath = path.join(repoRoot, relPath);
      if (!fs.existsSync(fullPath)) {
        return;
      }

      const stat = fs.lstatSync(fullPath);
      if (stat.isSymbolicLink()) {
        hash.update(`L:${normalized}\0`);
        hash.update(fs.readlinkSync(fullPath));
        hash.update("\0");
        return;
      }

      if (stat.isDirectory()) {
        const entries = fs
          .readdirSync(fullPath, { withFileTypes: true })
          .sort((a, b) => a.name.localeCompare(b.name));

        for (const entry of entries) {
          if (entry.name === ".DS_Store" || entry.name === ".env") {
            continue;
          }
          if (entry.isDirectory() && excludedDirNames.has(entry.name)) {
            continue;
          }
          walkAndHash(path.join(relPath, entry.name));
        }
        return;
      }

      if (stat.isFile()) {
        hash.update(`F:${normalized}\0`);
        hash.update(fs.readFileSync(fullPath));
        hash.update("\0");
      }
    };

    for (const target of [
      "backend",
      "web",
      "deploy",
      "Dockerfile.backend",
      "Dockerfile.web",
      "infra/scripts/sync-and-deploy.sh",
    ]) {
      walkAndHash(target);
    }

    const r2Endpoint = `https://${cfAccountId}.r2.cloudflarestorage.com`;

    hash.update(
      JSON.stringify({
        domain,
        sshPort,
        r2Endpoint,
        r2BucketName,
        r2AccessKeyHash: crypto
          .createHash("sha256")
          .update(r2AccessKeyId)
          .digest("hex"),
        r2SecretKeyHash: crypto
          .createHash("sha256")
          .update(r2SecretAccessKey)
          .digest("hex"),
        backupRetentionDays,
        backupCalendar,
        personalSshPublicKey,
        adminUsername,
        adminEmail,
        adminPasswordHash: crypto
          .createHash("sha256")
          .update(adminPassword)
          .digest("hex"),
        cfMailAccountId,
        cfMailApiTokenHash: crypto
          .createHash("sha256")
          .update(cfMailApiToken)
          .digest("hex"),
        mailProvider,
        resendApiKeyHash: crypto
          .createHash("sha256")
          .update(resendApiKey)
          .digest("hex"),
        mailFrom,
        mailFromName,
        instanceName,
        instanceDescription,
        backendSecureCookies,
        backendSessionIdleTimeout,
        backendTrustedProxies,
        backendAttachmentQuota,
        backendMaxPushSize,
        backendMaxDiffFiles,
        backendMaxRepoSize,
        backendRepoQuota,
        forceDeploy:
          process.env.FORCE_DEPLOY === "1" ? String(Date.now()) : "",
      }),
    );

    const deployHash = hash.digest("hex");

    // --- Sync source, write config/systemd/Caddy, build & start Gitly ---

    new command.local.Command(
      "gitly-deploy",
      {
        create: "./scripts/sync-and-deploy.sh",
        update: "./scripts/sync-and-deploy.sh",
        dir: infraDir,
        addPreviousOutputInEnv: false,
        triggers: [
          deployHash,
          server.id,
          server.ipv4Address,
          r2Bucket.name,
          gitlySecretKey,
        ],
        environment: {
          SERVER_ID: server.id,
          SERVER_IP: server.ipv4Address,
          SERVER_HOST_PUBLIC_KEY: hostPublicKey,
          DEPLOY_SSH_PRIVATE_KEY: deployKey.privateKeyOpenssh,
          ADMIN_SSH_PUBLIC_KEY: personalSshPublicKey,
          GITLY_DOMAIN: domain,
          GITLY_SSH_PORT: String(sshPort),
          GITLY_S3_ENDPOINT: r2Endpoint,
          GITLY_S3_BUCKET: r2Bucket.name,
          GITLY_S3_ACCESS_KEY: r2AccessKeyId,
          GITLY_S3_SECRET_KEY: $util.secret(r2SecretAccessKey),
          GITLY_SECRET_KEY: gitlySecretKey,
          GITLY_ADMIN_USERNAME: adminUsername,
          GITLY_ADMIN_EMAIL: adminEmail,
          GITLY_ADMIN_PASSWORD: $util.secret(adminPassword),
          GITLY_MAIL_PROVIDER: mailProvider,
          GITLY_CF_ACCOUNT_ID: cfMailAccountId,
          GITLY_CF_API_TOKEN: $util.secret(cfMailApiToken),
          GITLY_RESEND_API_KEY: $util.secret(resendApiKey),
          GITLY_MAIL_FROM: mailFrom,
          GITLY_MAIL_FROM_NAME: mailFromName,
          GITLY_INSTANCE_NAME: instanceName,
          GITLY_INSTANCE_DESCRIPTION: instanceDescription,
          GITLY_SECURE_COOKIES: backendSecureCookies,
          GITLY_SESSION_IDLE_TIMEOUT: backendSessionIdleTimeout,
          GITLY_TRUSTED_PROXIES: backendTrustedProxies,
          GITLY_ATTACHMENT_QUOTA: backendAttachmentQuota,
          GITLY_MAX_PUSH_SIZE: backendMaxPushSize,
          GITLY_MAX_DIFF_FILES: backendMaxDiffFiles,
          GITLY_MAX_REPO_SIZE: backendMaxRepoSize,
          GITLY_REPO_QUOTA: backendRepoQuota,
          BACKUP_RETENTION_DAYS: String(backupRetentionDays),
          BACKUP_CALENDAR: backupCalendar,
        },
      },
      {
        dependsOn: [server, dnsA, dnsAAAA, r2Lifecycle],
      },
    );

    const sshCloneExample = `git clone ssh://git@${domain}:${sshPort}/owner/repo.git`;

    return {
      url: `https://${domain}`,
      sshCloneExample,
      serverIp: server.ipv4Address,
      serverIpv6: server.ipv6Address,
      r2Bucket: r2Bucket.name,
      backupRetentionDays,
    };
  },
});
