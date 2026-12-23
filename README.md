<picture>
  <source media="(prefers-color-scheme: dark)" srcset="brand/png/readme-header-dark.png">
  <img alt="gantry: an immutable, config-driven homelab OS" src="brand/png/readme-header.png">
</picture>

# gantry

An immutable, config-driven, self-updating server OS, and the tooling that
runs experiments on it. The box is a Fedora bootc system built entirely
from this repo. Everything
it runs is declared here in git, and the box reconciles itself to what's on
`main`. Nothing is configured by hand, so the box can be rebuilt from this
repo plus the latest backup.

For an introduction to what gantry is and why it's built this way, see
its site, [gantry.lab.dsouza.io](https://gantry.lab.dsouza.io) (the source is
`experiments/site/`).

`docs/spec.md` is the source of truth, and `docs/decisions.md` records every
decision and deviation from it. This README is the operator's guide: how it
fits together, how to use it, and what to do when something breaks.

## How it works

Two things change on the box, and each has its own path:

```
the OS                                 experiments
──────                                 ───────────
Containerfile, files/, launch/,        [[experiment]] entries in host.toml,
host.toml (outside [[experiment]])     and each experiment's own repo/folder
        │                                      │
  PR → build.yml (build, lint, test)      launch-sync on the box, every 10 min:
        │  merge to main                    fetch, compare the folder's git tree,
  build.yml publishes and signs             build to the side in a sandbox,
  ghcr.io/jasonrdsouza/gantry:stable        swap on success, health-check,
        │                                   roll back on failure
  the box's bootc timer (05:00–07:00)          │
  fetches, verifies, stages, reboots    <name>.lab.dsouza.io, via Caddy
```

- **The OS is an image.** `/usr` is read-only and replaced on every update.
  `/etc` keeps local changes through a 3-way merge, but nothing should make
  any. `/var` holds the data. The box accepts only images signed with this
  repo's key. A build with no real change publishes nothing, so there's no
  reboot for nothing.
- **Experiments are reconciled, not deployed.** Each runs as
  `launch@<name>.service` with its own dynamic user and a tight sandbox. It
  listens on loopback, and Caddy serves it at `<name>.lab.dsouza.io`,
  behind basic auth unless its `host.toml` entry says `public = true`. Its
  only writable path is `/var/lib/launch/<name>`.
- **Failures become GitHub issues, and close themselves on recovery.** A
  failed unit, build, sync, backup or drift check, a missed heartbeat, or a
  failed scheduled workflow each opens one issue on this repo. GitHub's
  email for those issues is the only alert channel.
- **Bots keep it current:** `toolchain-bump` (Go releases,
  auto-merged), `fedora-version-check` (new Fedora: an issue and a PR you
  merge), Dependabot (actions and Go modules, merged by hand), `cleanup`
  (old registry versions).

## Layout

| Path | What |
| --- | --- |
| `Containerfile` | The image. Its top block pins Fedora and Go; `launch/go.mod` pins `esbuild` and `govulncheck`. |
| `host.toml` | The box's desired state: identity, admin, firewall, backups, drift allowlists, experiments. `launch validate host.toml` checks it. |
| `files/` | Copied into the image root: systemd units, gantry's scripts (`/usr/libexec/gantry`), configs, the signing public key, the log viewer (`/usr/share/gantry/logs`). |
| `launch/` | Go source of the `launch` tool: validate, render, sync, backup, the CLI. `go test ./...` runs on the Mac. |
| `experiments/status/` | The status page (`status.lab.dsouza.io`), also gantry's test experiment. |
| `experiments/site/` | The gantry site (`gantry.lab.dsouza.io`, public): static pages explaining gantry (D76). |
| `scripts/verify-host.sh` | Run on the box after any change; prints `ok`/`FAIL` per check. |
| `scripts/ci/` | What the workflows run: fingerprint, image checks, smoke test, bump scripts, cleanup. |
| `install/secrets.example` | The list of secrets (names, paths, formats, never values). |
| `docs/` | `spec.md`, `decisions.md`, `acceptance.md` (evidence per criterion, and the reboot-to-ready measurements), `restore.md`, `home-install.md` (the move home). |
| `brand/` | The logo, favicons, app icons and these README banners; `brand/README.md` has the colours and usage. The image takes the mark (the system icon); the status page and the site carry copies of the icons (D72, D76). |

## Day to day

### Experiments

An experiment is a folder (a repo root, or a folder in moonshots) with a
`launch.toml`:

```toml
build = "go build -o bin/app ."   # optional; runs in a sandbox, in the release dir
run = "./bin/app"                 # must listen on $PORT; or static = "dist" instead
health = "/healthz"               # optional (default /healthz); must answer 2xx within 30 s
env = { GREETING = "hi" }         # non-secret only; names that look secret are rejected
secrets = ["api-key"]             # read from $CREDENTIALS_DIRECTORY/api-key
```

The image builds with Go and `esbuild`; there's no Node or npm (D104). A
web page usually needs no build: `static = "public"` with plain HTML, CSS
and ES modules, and any library copied in as a single file. For
TypeScript, JSX or bundling:

```toml
build = "mkdir -p dist && cp public/index.html dist/ && esbuild src/main.tsx --bundle --minify --outfile=dist/app.js"
static = "dist"
```

Exactly one of `run` and `static` is set. `public` and `name` aren't
allowed here: exposure and naming are the host's decisions, made in its
`host.toml` entry (D60). Check a manifest with
`launch validate-manifest <dir>`.

From the OS repo checkout on the laptop (each opens a PR that merges
itself once CI passes, then deploys within one sync):

```sh
launch add github.com/jasonrdsouza/moonshots --path weather-viz [--name weather] [--public]
launch rm weather                 # stops it; its data stays on the box
launch restore jason@<box>        # put the newest backup back on a box (docs/restore.md)
```

On the box (`ssh dsouza-lab`):

```sh
launch ls                         # what runs, state, health, URLs (no sudo)
launch logs weather [-f]          # its journal; --build for its builds
sudo launch shell weather         # a shell in its exact sandbox
sudo launch sync                  # sync now instead of waiting up to 10 min
sudo launch rebuild weather       # rebuild even though nothing changed
sudo launch rollback weather      # previous release, pinned until the folder changes
sudo launch rollback --clear weather
sudo launch backup                # run tonight's backup now
sudo launch posture               # run the security posture checks now
```

The status page, `https://status.lab.dsouza.io` (private), shows the same
picture with host meters, open alerts and recent activity, plus the last 24
hours of load and memory, 30 days of disk, and a Network card: traffic in
and out, and the public IP beside what DNS says (D73).

### Logs

Everything logs to the journal. The log viewer,
`https://logs.lab.dsouza.io` (private), reads it in the browser (D79):
pick a unit, a time window, a boot or a severity, follow it live, and
search the entries shown. Click a line for all its fields; any value
filters by it, and "Copy link to this line" gives a URL that opens there.
On the box, `launch logs <name>` and `journalctl` read the same journal.

### Security posture

Once a day, `gantry-posture` works out the box's inventory (packages,
toolchains, what `launch` and each experiment are built from) into
`/var/lib/gantry/posture/inventory.json`, then runs each check in
`/usr/lib/gantry/posture.d` (D85). The status page's Security posture
card lists what they found, and `/posture` on the status page shows every
check and the inventory. Among the checks, `govulncheck` matches every Go
program, gantry's and experiments', against the Go vulnerability database
(D90). Drift asks whether the box has diverged from
its declared config; posture asks whether what counts as safe has
changed, with nothing on the box changing. A warning becomes a failure on its date, or
90 days after it first appeared, unless it's waiting on something outside
the box; a failure opens an alert issue. To add a check, add an
executable to `files/usr/lib/gantry/posture.d/` that prints `ok`, `warn`
or `FAIL` lines (the contract is in `launch/internal/posture`).

### The OS

Change the repo through a PR. When it merges, `build.yml` publishes
`:stable`, and the box installs it in its next update window
(05:00–07:00), rebooting for about a minute. To install it sooner:
`sudo systemctl start bootc-fetch-apply-updates.service`. After any change,
run `ssh dsouza-lab sudo bash -s < scripts/verify-host.sh`.

### Alerts and what they mean

| Issue | Meaning | Usually |
| --- | --- | --- |
| `[dsouza-lab] <unit> failed` (`alert`) | A unit on the box failed; the issue links to its logs in the log viewer, at the failing line (D80) | Fix the cause; the next success closes it |
| `[dsouza-lab] gantry-drift-check.service failed` | Something on the box differs from the image | Undo it, or put it in git. Never allowlist on the box |
| `[dsouza-lab] gantry-posture.service failed` | A security posture check failed, or a warning reached its date | `sudo launch posture` shows which; fix it in git, or the next run's pass closes it |
| `[dsouza-lab] gantry-update-check.service failed` | A newer `:stable` has gone unapplied for over 7 days (`max_image_age_days`, D35), or the box runs a local build | See why updates aren't landing (`journalctl -u bootc-fetch-apply-updates`), or switch back to `:stable` |
| `[dsouza-lab] heartbeat missing` (`alert`) | No heartbeat for 26 h: box down, unreachable, or an update didn't boot. Opened by GitHub's `heartbeat-check`, since the box can't report itself. | Check the box (serial console if SSH is down) |
| `build failed on main` (`build-failed`) | `main` didn't build; nothing was published | Fix and merge; the box keeps its current image |
| `<workflow> failed` (`workflow-failed`) | A scheduled workflow failed (bumps, Fedora check, cleanup) | Read the run; the next good run closes it |
| `Fedora N available` (`fedora-upgrade`) | A new Fedora is out; a bump PR is open | Work through the issue's checklist, then merge |
| `BOT_TOKEN expires <date>` (`reminder`) | The bump workflows' token expires within 30 days | Regenerate it and update the Actions secret (steps in the issue) |
| `[dsouza-lab] launch repo token refused` | GitHub rejects the token launch-sync reads private repos with: revoked or expired | Replace `launch-repo-token` (Secrets, below); the next heartbeat closes it |
| `cosign … is out`, `bootc-image-builder … is out` (`reminder`) | A pin kept on purpose has a newer upstream version | Check the issue's caveat, then move the pin in a PR, or close the issue to skip that version |

## Secrets

The box's secrets live in `/etc/gantry/secrets/`, `root:root`, mode `0600`
(the directory `0700`). They are never in git, the image or a log, and they
are included in the nightly backup. Place one over SSH:

```sh
ssh -t dsouza-lab 'sudo sh -c "umask 077; cat > /etc/gantry/secrets/<file>"'
```

| File | What | Read by |
| --- | --- | --- |
| `caddy.env` | `PRIVATE_AUTH_HASH='<bcrypt>'` from `caddy hash-password`: the private experiments' basic-auth password | Caddy |
| `alert-token` | Fine-grained GitHub token, this repo only: Issues, Variables, Actions read/write. Expires 2027-03-03; the heartbeat opens an issue 30 days before. | gantry-alert@, gantry-recover@, heartbeat, alert-flush |
| `gcs-backup.json` | Key for the `gantry-backup` service account: create objects in the backup bucket, nothing else. No expiry; to rotate or revoke, see `install/secrets.example` | gantry-backup.service |
| `launch-repo-token` | Fine-grained token, Contents read-only on private experiment repos | launch-sync's git; gantry-heartbeat, to check it still works and when it expires |
| `<experiment>/<secret>` | Whatever an experiment's `secrets` lists | that experiment |

Outside the box: `BOT_TOKEN` (an Actions secret: Contents and Pull
requests write, used by the bump workflows; pins-check opens an issue
30 days before it expires) and `COSIGN_PRIVATE_KEY` /
`COSIGN_PASSWORD` (Actions secrets that sign the image). The **age private
key**, which decrypts backups, lives only in the password manager and one
offline copy. Formats and details: `install/secrets.example`.

## Backups

Nightly at 03:30, `gantry-backup.service` uploads two age-encrypted archives to
`gs://dsouza-lab-backups` as the `gantry-backup` service account, with its
key `gcs-backup.json` (D71). That account can create objects but never read
or delete them:

- `gantry-<time>.tar.gz.age`: the secrets plus `/var/lib/launch`, every
  experiment's data. Running experiments are stopped for the second the tar
  takes (D63). Kept 30 days.
- `logs/gantry-logs-<time>.tar.gz.age`: journal files closed since the
  previous night. Kept 365 days.

Restoring a whole box is one command on the laptop, from the repo
checkout: `launch restore jason@<box>` puts back every secret and every
experiment's data from the newest archive (D82). Restoring one
experiment's data and reading archived logs are in
[`docs/restore.md`](docs/restore.md).

## Recovery

| Situation | What to do |
| --- | --- |
| An experiment broke after a change | `sudo launch rollback <name>`, then fix it in its repo; the pin clears when the folder changes. A failed build or health check already keeps the old release running. |
| The box misbehaves after an update | `sudo bootc rollback && sudo systemctl reboot` boots the previous image (tested: criterion 6). Fix forward in git; the next good image replaces it. |
| The box doesn't come back after a reboot | Rebuild it (below) and `launch restore`: about an hour. You lose what changed since the last nightly backup, and the status page's history, which isn't backed up (D73, D83). Picking the previous deployment in the boot menu also works if you can catch GRUB's 1-second menu (GCP: serial console; at home: a keyboard). |
| Locked out of SSH | Same serial console. Keys and the SSH config are in the image, so fix them in git. |
| `host.toml` on `main` is invalid | The sync is rejected with an alert, and the last good config stays live. Fix it on `main`. |
| A secret is lost | Re-place it (above). Its value is also in the latest backup. |
| The box is stolen | Assume its secrets are exposed (with TPM unlock, a skilled thief can read the disk; `docs/home-install.md`). Revoke `alert-token` and `launch-repo-token` on GitHub, delete the `gcs-backup.json` key in GCP, change the Caddy password, then rebuild from scratch with new ones. Backups are separately encrypted and safe. |
| The box is gone | Rebuild from scratch (below); `launch restore` brings back its secrets and data. |
| Testing an image on the box | Build there and `bootc switch --transport containers-storage localhost/gantry:dev`; afterwards `bootc switch --enforce-container-sigpolicy ghcr.io/jasonrdsouza/gantry:stable`, reboot, and clean up (`podman image rm`, `podman system prune -af --build`, `rm -rf /var/tmp/gantry-src`). While you're on the test build `verify-host` warns; back on `:stable`, it fails until the leftovers are gone. |

## Rebuild from scratch

Moving to the home mini PC (disk encryption with the TPM, BIOS settings,
the cutover) has its own runbook: [`docs/home-install.md`](docs/home-install.md).

1. **Cloud side, GCP:** `docs/spec.md` → Appendix: GCP setup with gcloud. That covers
   the VM, the firewall rules (SSH from `ssh_from` only; 80/443 open), the
   backup bucket and its write-only service account.
2. **Install:**
   - **On a VM:** launch a stock Fedora image and run
     `bootc install to-existing-root --cleanup` with
     `ghcr.io/jasonrdsouza/gantry:stable` (spec: Install and bring-up;
     D24/D25 cover the btrfs and cleanup details).
   - **On hardware:** run the `iso` workflow (Actions → iso → Run
     workflow), `gh run download <run> -n gantry-installer-iso`, and write
     the ISO to a USB stick. The installer holds the signed image and
     installs without a network. It stops at its storage screen to ask for
     the disk, and whether to encrypt it (`install/iso-config.toml`); nothing
     is wiped without that choice.
3. **First boot:** SSH in as the admin. If `bootc status` doesn't show
   `ghcr.io/jasonrdsouza/gantry:stable` with signature `containerPolicy`, run
   `sudo bootc switch --enforce-container-sigpolicy ghcr.io/jasonrdsouza/gantry:stable`
   and reboot.
4. **Secrets and data:** from the repo checkout on the laptop,
   `launch restore jason@<box>` puts back every secret and every
   experiment's data from the newest archive (`docs/restore.md`).
   launch-sync has already cloned and built every experiment from
   `host.toml`. With no archive (a first install), place each secret by
   hand (above); `gantry-secrets-check` reports which are missing.
5. **Check:** `sudo bash -s < scripts/verify-host.sh` passes.
