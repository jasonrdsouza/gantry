# bootc Home Server: Coding Agent Spec

Nov 28, 2026 · @Jason Dsouza

## Purpose

Build Jason a reproducible, image-based home server for hosting agent-written apps and experiments. One GitHub repo defines the OS, CI publishes it to GHCR, and a Fedora bootc host keeps itself updated. The first host is a Google Cloud VM; once Jason is happy with it, a home mini PC takes over from the same repo and eventually replaces dsouza-server. Experiments go on and off the box with one command, so trying something new never means rebuilding the OS. The box runs alongside the existing Ubuntu server (dsouza-server). The agent interviews Jason, writes the repos, sets up GHCR, and walks him through installing the box.

**Goals**

- A minimal server defined entirely in git, rebuildable from scratch.
- Unattended security updates with automatic reboot.
- A loud warning (GitHub issue) whenever a manual step is needed, such as a new Fedora major version.
- No state or secrets in the image, so publishing it publicly is safe.
- Adding an experiment, from its own repo or a folder in moonshots, takes one command and never touches the OS repo or reboots the box.
- Experiment data is backed up nightly as an encrypted archive in a cloud bucket, and a restore has been tested.

**Non-goals for v1**

- Migrating dsouza-server's services. That happens later, when the home box takes over.
- Public SSH or any public port beyond 80 and 443.
- Remote access beyond SSH from ssh\_from.
- Kubernetes, Ansible or multi-node orchestration.
- Raspberry Pi or other aarch64 hosts. x86\_64 only.

**How to work with Jason**

- Explain the why before the how: give each component a short mental model, then the config. He wants to understand the system, not only paste it.
- Work in small, testable increments: boot in a VM before touching hardware.
- Ask before decisions that are hard to undo: the distro name, repo name, disk layout, and wiping any disk.
- Prefer open standards and few moving parts. Don't add a tool without saying why it earns its place.

## Tenets

These decide anything this spec doesn't cover. Going against one needs a compelling reason, written down in `docs/decisions.md`: the native option can't do the job, or working around it would take more code than the alternative.

1. **Don't reinvent the wheel.** Use native Unix tools first: systemd for services, timers, schedules and sandboxing; journald for logs; sysusers and tmpfiles for users and directories; firewalld, ssh, git, tar and age for the rest. Before writing code, check whether the OS already does it. No cron, log shippers, process managers or agents that duplicate what's built in.
2. **Minimize dependencies.** Every outside service is one more thing to trust, run and secure, so GitHub is the default control plane. Code, configuration, CI, the image registry (GHCR), alerts (issues) and the heartbeat all live in GitHub. Don't add another service, dashboard or notification channel when a GitHub feature does the job.
3. **Unix philosophy.** Build our own primitives only when they earn it, and make each do one job. A new tool is justified when no native one fits and the glue would otherwise be repeated by hand. `launch` is the model: a thin layer over git and systemd that renders native config instead of replacing it. Keep such tools small, and keep what they produce inspectable with standard commands (`systemctl`, `journalctl`, `caddy`).
4. **Cattle, not pets.** The box can be rebuilt from git plus a backup: the OS from the Containerfile, configuration from `host.toml`, data from the latest archive. Nothing is configured by hand. A fix made over SSH goes back into git, or it doesn't count. Reinstalling on new hardware is routine, documented and tested.
5. **Declarative over imperative.** Desired state lives in files in git, and the box converges on it. Commands report and operate; they never hold state that isn't in git.
6. **Contained state.** Keep state small, explicit and backed up. Only experiment data, secrets and logs (kept for analysis) are backed up. Everything else can be rebuilt, so it isn't.
7. **Fail loudly, recover quietly.** Every failure becomes a GitHub issue, recovery closes it, and rolling back beats repairing in place.
8. **Question the assumption before adding machinery.** When a requirement forces extra hoops (a custom build, a private CA, a workaround on top of a workaround), first ask whether the requirement is real. Example: "LAN-only" would have meant a custom Caddy build or an internal CA; serving 80 and 443 publicly from day one removed both.
9. **Mechanism, not good intentions.** Upkeep happens because something runs it, not because someone remembers to. The image rebuilds daily and the box applies it in its window, bots move versions, and checks turn neglect into issues. When something needs a person, it arrives as an issue or a pull request, ideally with a deadline, never as a habit to keep up or a command to remember (D89).

## Mental model

The host OS is an OCI image, and every design rule below follows from where bootc keeps things.

- **`/usr` is the image.** It's read-only at runtime and replaced wholesale on each update, kernel included. Host changes go in the Containerfile, never onto the box.
- **`/etc` persists, with a 3-way merge.** The image ships defaults; local edits survive upgrades.
- **`/var` persists and updates never touch it.** All state lives here. Content an image puts in `/var` is only copied at first install, so `/var` directories are declared with `tmpfiles.d`.
- **Updates are transactional.** `bootc upgrade` stages a new deployment, a reboot switches to it, and `bootc rollback` returns to the previous one.
- **The host boots whatever the tag points to.** So the CI pipeline and the registry are inside the trust boundary, which is why images are signed and the host verifies them.

**Invariants the design relies on**

1. Building the repo at any commit on `main` yields a working host.
2. Replacing `/usr` loses nothing: state is in `/var`, and secrets are on the host, outside the image.
3. The published image is safe for anyone to pull.
4. Routine updates need no human. Anything non-routine opens a GitHub issue.
5. Nothing on the box is configured by hand. Its desired state is `host.toml` in git, and everything else is rendered from it.

## Architecture

```
 push to main / daily ─▶ build.yml: gitleaks, build, ─▶ fingerprint ──same──▶ done (no push,
                         lint + image checks, smoke      matches         no reboot)
                         test                            :stable?
                                                            │ differs
                                                            ▼
                              host reboots into it ◀── bootc timer ◀── push tags + cosign sign
                                                       fetches :stable

 weekly ─▶ fedora-version-check.yml ─▶ "Fedora N available" issue + bump PR ─▶ Jason merges ─▶ top row
```

The top row runs unattended on every push and every day. The bottom row runs weekly and stops at a PR, so a Fedora major upgrade reaches the host only after Jason merges it.

Experiments follow a separate, faster track that never reboots the box: see Experiments.

## Before handoff (Jason)

These steps create accounts, cost money or hold keys, so only Jason can do them. With them done, the agent can build, deploy and verify end to end without asking for access mid-way.

### Decide

- [ ] Distro name and slug. The repo, image and `host.toml` all use it, so it's needed before the repo exists.
- [ ] Hostname, GCP region and machine type.
- [ ] Where the agent runs. Decided: Claude Code on Jason's Mac mini, so it shares his home IP (already in `ssh_from`) and his SSH agent and needs no extra access path.

### Keys

- [ ] SSH public key for `[admin] ssh_keys`. If the agent gets its own key instead, add that key too, plus its IP to `ssh_from`.
- [ ] An age key pair (`age-keygen`). The public key goes in `[backup] age_recipient`. The private key goes in the password manager plus one offline copy; it never touches the box or the agent. Jason runs the restore drill himself, from steps the agent writes.
- [ ] A long random basic auth password, stored in the password manager. Its hash (`caddy hash-password`) goes on the box.

### Mac mini (where the agent runs)

- [ ] `git` and `gh` (`gh auth login`), so the agent can push branches, open PRs and read workflow runs. No Podman, QEMU or VMs: testing happens on the GCP VM.
- [ ] The Mac mini's SSH public key listed in `[admin] ssh_keys`, since the agent SSHes from there.
- [ ] Claude Code.

### GitHub

- [ ] Create `jasonrdsouza/gantry` (done: public, empty, at https://github.com/jasonrdsouza/gantry). Enable Actions and "Allow auto-merge". After the first build has run (GitHub only lets you require a check it has seen), add one ruleset on `main`: block force pushes and branch deletion, and require pull requests with the `build` check passing. Put Jason alone on the bypass list, so `launch add` and quick `host.toml` edits can go straight to `main` as one commit. The agent and the bots always go through PRs: the agent's are merged by Jason, the bump PRs auto-merge. Publishing stays gated on the build either way, and the box validates `host.toml` before applying it.
- [ ] A bot credential (a small GitHub App, or a fine-grained token) with Contents and Pull requests write on the repo, stored as the Actions secret `BOT_TOKEN`. Bump PRs must be opened with it, because PRs opened with the default `GITHUB_TOKEN` don't trigger workflows, so auto-merge would never fire.
- [ ] The box's alert token: fine-grained, OS repo only, Issues, Variables and Actions read/write. Note its expiry date.
- [ ] If moonshots or other experiment repos are private: a fine-grained token with Contents: read on just those repos.
- [ ] The agent's own GitHub access: push to the repo, and `gh` for issues, variables and workflow runs.

### Google Cloud

- [ ] A project with billing and a budget alert.
- [ ] A reserved static external IP.
- [ ] A Cloud Storage bucket in a different region from the VM, with lifecycle rules: delete data archives after 30 days and `logs/` after 365.
- [ ] A service account with Storage Object Creator on that bucket only. The box writes backups with a key for it (a host secret, the same on GCP and at home, D71); it can't read or delete archives, so a compromised box can't destroy them. Restores run from Jason's own credentials.
- [ ] The VM, from a stock Fedora image, with cloud firewall rules (80 and 443 from anywhere, 22 from the home IP) and the serial console enabled.

### DNS

- [ ] A wildcard record `*.lab.dsouza.io` pointing at the static IP.

### Secrets on the box

Once SSH works, Jason places these in `/etc/<slug>/secrets/` (root-owned, mode 0600). They're never in git, and the agent never needs to see them. It writes `install/secrets.example` listing each name, path, owner and consumer.

- [ ] `caddy.env` with `PRIVATE_AUTH_HASH`.
- [ ] The alert token.
- [ ] The experiment repo read token, if any repos are private.
- [ ] `gcs-backup.json`: a key for the backup service account (D71). Created straight onto the box, never saved elsewhere (`install/secrets.example`).

### What the agent gets

Public values for `host.toml` (SSH and age public keys, domain, home IP, bucket name, region, repo name), push access to the repo with `gh`, and SSH to the VM. Not the age private key, any token, or the password.

## Phase 1: interview

Jason has already settled most of the design. Confirm the decided items in one pass, then ask the open ones, a few at a time, with a proposed default for each. Record everything, with the reasoning, in `docs/decisions.md`.

**Decided**

| Topic | Decision |
| --- | --- |
| Role | Hosts agent-written apps and experiments; runs alongside dsouza-server |
| Base | Fedora, pinned major version |
| Apps | Built on the box from their own repo or a moonshots folder, run as sandboxed systemd services; toolchains baked into the OS image (see Experiments) |
| Exposure | 80 and 443 public from day one; SSH only from ssh\_from (home IP on GCP); experiments behind basic auth unless public = true |
| Remote access | SSH only, from ssh\_from |
| Updates | Auto-apply with reboot on the stock bootc timer |
| Alerts | GitHub issues and their email notifications only |
| Backups | Nightly age-encrypted tar.gz to a Google Cloud Storage bucket |
| VM testing | None locally: bring-up and testing happen on the GCP VM, using local builds on the box until the switch to :stable |
| Configuration | Declarative: one host.toml in the OS repo; nothing hand-edited on the box (see Configuration) |

**Still open**

| # | Ask | Proposed default |
| --- | --- | --- |
| 1 | Distro name and slug; hostname | Decided: gantry. Everywhere this spec says \<slug>, it means gantry (repo jasonrdsouza/gantry, image ghcr.io/jasonrdsouza/gantry). Hostname: dsouza-lab |
| 2 | GCP machine type and region now; home hardware later | Decided: e2-medium (2 shared vCPUs, 4 GB), 50 GB disk, us-east4; resize up if builds outgrow it. Home hardware is deferred and the spec must not depend on it |
| 3 | Name for the experiment tool and its manifest | Decided: `launch`, with a `launch.toml` manifest |
| 4 | Which language toolchains to bake in; whether moonshots and other experiment repos are private | Go, plus `esbuild` for web pages (D104; Node at first); support private repos through a read-only token |
| 5 | Bucket provider | Decided: a Google Cloud Storage bucket in a different region from the VM |
| 6 | Front door at home (deferred to the move home) | This box replaces dsouza-server as the front door. Check whether the home IP is static; if not, add a DDNS updater |
| 7 | Admin username and SSH public key(s) | Recorded in host.toml \[admin\]; public keys only |
| 8 | Repo visibility and signing | Decided: public repo (created at github.com/jasonrdsouza/gantry), public images, signed |

## Repository layout

`<slug>` is the distro slug from the interview. The repo, the image and `IMAGE_ID` all use it.

```
<slug>/
├── host.toml                  # desired state of the box (see Configuration)
├── Containerfile
├── .dockerignore              # default-deny; allowlist files/ only
├── brand/                     # logo, icons, colours (brand/README.md); the image takes the mark (D72)
├── README.md                  # build, install, recover, list of secrets
├── docs/decisions.md          # interview answers and why
├── files/                     # copied into the image root
│   ├── usr/lib/systemd/system-preset/  # which units are enabled
│   ├── usr/lib/systemd/system/          # units, timers, drop-ins (gantry-drift-check, gantry-backup, launch-sync, gantry-alert@)
│   ├── usr/libexec/<slug>/              # the scripts those units run, and checks.sh (drift check and verify-host)
│   ├── usr/share/<slug>/                # host.toml copy and rendered config
│   ├── usr/lib/tmpfiles.d/<slug>.conf   # every /var directory
│   ├── usr/lib/sysusers.d/<slug>.conf   # service users
│   └── etc/                   # only drop-ins for software that reads /etc alone (sshd_config.d, sudoers.d)
├── install/
│   └── secrets.example        # secret names, paths, owners; no values
├── scripts/
│   └── verify-host.sh         # run on the box after install or upgrade; runs the image's checks.sh
└── .github/workflows/
    ├── build.yml
    ├── fedora-version-check.yml
    ├── cleanup.yml
    ├── heartbeat-check.yml
    ├── iso.yml
    ├── pins-check.yml
    └── toolchain-bump.yml
```

The `launch` tool lives in this repo too, as `files/usr/bin/launch` plus its systemd units (`launch@.service`, `launch-sync.timer`) and `gantry-backup.timer`, so it ships and is versioned with the OS. Experiments about the box itself live here too, in `experiments/<name>/` (D54). The first, `status`, is the box's status page and serves as the working example and the end-to-end test. It answers "is everything OK?" at a glance on a phone: a verdict, the problems behind it, host meters (disk, memory, load), open alerts, each experiment's health and resources, and recent activity (experiments' deploys linked to their commits, and the box's own updates and built-in runs, marked apart; D91), all from `/run/gantry/status.json` (D53, D61). It wears the gantry brand (`brand/`, D72): Paper and Ink, the mark in its header, Space Grotesk for display text (bundled, no font service), favicons and a home-screen icon. SSH logins show a short summary from the same file (`/run/motd.d/gantry`). Load and memory show their last 24 hours and the disk its last 30 days, and a Network card shows traffic in and out (now, 24 hours, per day for 30 days, this month) and the box's public IP beside what DNS says for `ping.<domain>`, warning when they differ. launch records one sample a minute into `/var/lib/gantry/history/` and puts a ready-to-draw summary into `status.json` (D73).

## Image requirements

- `ARG FEDORA_MAJOR` appears once, at the top, and `FROM quay.io/fedora/fedora-bootc:${FEDORA_MAJOR}` uses it. Never `latest`.
- One package layer: `dnf -y install … && dnf -y upgrade && dnf clean all`. The upgrade picks up fixes published since the base image was last rebuilt.
- `COPY files/ /`, then enable units through presets, not ad-hoc `systemctl` calls.
- `/var` directories come from `tmpfiles.d` and service users from `sysusers.d`. No `RUN mkdir /var/...`.
- Labels: `org.opencontainers.image.source` (links the package to the repo), `org.opencontainers.image.version`, `containers.bootc=1`.
- The last instruction is `RUN bootc container lint` --fatal-warnings, so warnings such as a missing tmpfiles.d entry fail the build.
- **Language toolchains** (Go, plus `esbuild` for bundling web pages; no Node or npm, D104) are installed in the image, one place for their versions. All version decisions sit in one commented block of ARGs at the top of the Containerfile (FEDORA\_MAJOR; GO\_VERSION; GO\_SHA256 for the amd64 tarball), except tools written in Go, each saying whether a bot moves it or Jason does. Bots edit only those lines. Go installs from its upstream tarball into /usr/local, verified with sha256sum against the pinned checksum. `esbuild` is a tool dependency in `launch/go.mod`, built with that Go, so go.sum pins it and Dependabot moves it. Containerfile ENV doesn't reach the running host, so GOTOOLCHAIN=local is set on the launch build units (Environment=), not with ENV. CI writes a `toolchains.txt` manifest and an image label listing every toolchain and its version, so Jason can check his security exposure at a glance. Updates are automatic within safe bounds (see toolchain-bump.yml): Go tracks the latest 1.x release, relying on the Go 1 compatibility promise, from upstream tarballs pinned by version and checksum, with GOTOOLCHAIN=local so builds never download a different toolchain.
- **Config in `/usr` first,** as bootc's docs encourage: the Caddyfile in `/usr/share/<slug>/` (with a `caddy.service` drop-in pointing at it), journald and other systemd drop-ins in `/usr/lib/systemd/`, and the firewalld zone in `/usr/lib/firewalld/`. Only software that reads `/etc` alone gets files there, and then as new drop-in files (`sshd_config.d`), never edits to shared files. This keeps `/etc` nearly empty, so the 3-way merge and the drift check have little to do. Never put files in `/usr/etc`; the docs call it undefined behavior.

### Naming the distro

Yes, Jason can name it. The name lives in `/usr/lib/os-release`. Edit it in the Containerfile with `sed`, so Fedora's other fields stay intact:

- Set `NAME`, `PRETTY_NAME`, `VARIANT`, `VARIANT_ID`, `IMAGE_ID=<slug>`, and `IMAGE_VERSION`, which CI passes in as `<date>.<short sha>`.
- Keep `ID=fedora` and `VERSION_ID`. dnf, bootc-image-builder and other tools key on them, and changing them breaks things.
- Use the same slug for the repo and the image: `ghcr.io/jasonrdsouza/<slug>`.

The result: `/etc/os-release`, `hostnamectl` and the login banner show Jason's distro, while package tooling still sees Fedora. Ask for the name in the interview; don't pick one.

## Configuration

Everything about the box except secrets and data is declared in one file, `host.toml`, at the root of the OS repo. Git is the source of truth; the box reconciles to it.

```toml
hostname = "dsouza-lab"
timezone = "America/New_York"   # every schedule below is in this zone

[admin]
user = "jason"
ssh_keys = ["ssh-ed25519 AAAA... jason@laptop"]  # public keys, safe to commit

[updates]
image = "ghcr.io/jasonrdsouza/<slug>:stable"
reboot_window = ""           # empty: reboot whenever an update lands; e.g. "04:00-05:00"
max_image_age_days = 7       # alert if a newer :stable has gone unapplied this long (D35)

[caddy]
domain = "lab.dsouza.io"     # experiments get <name>.<domain>
private_user = "jason"       # basic auth user for private experiments
private_hash_file = "/etc/gantry/secrets/caddy.env"  # where the secret lives on the box; its value is never in git

[firewall]
public_ports = [80, 443]     # open to the internet
ssh_from = ["<home-ip>/32"]  # SSH only from here: home IP on GCP, the LAN at home

[logs]
max_use = "2G"
max_retention = "30day"

[backup]
bucket = "dsouza-lab-backups"   # GCS bucket name, no gs:// prefix
schedule = "03:30"
age_recipient = "age1..."    # public key, safe to commit
paths = ["/var/lib/launch"]
logs = true                  # also archive journald logs, incrementally
credentials_file = "/etc/gantry/secrets/gcs-backup.json"   # the backup service account's key (D71)

[drift]
schedule = "daily"
etc_allow = ["/etc/<slug>/secrets/*", "/etc/machine-id", "/etc/ssh/ssh_host_*"]
var_allow = []               # extra /var/lib or /var/cache entries beyond tmpfiles.d and launch
home_allow = [".bashrc", ".bash_profile", ".ssh/known_hosts"]

[alerts]
repo = "jasonrdsouza/<slug>"
token_file = "/etc/gantry/secrets/alert-token"

[launch]
sync_interval = "10min"
keep_releases = 3
repo_token_file = ""         # path to a read-only token for private experiment repos, if any (D48)
memory_max = "512M"          # defaults for every experiment
cpu_quota = "100%"

[[experiment]]
name = "hello"               # unique on the box: hello.<domain>, launch@hello (D60)
repo = "github.com/jasonrdsouza/moonshots"
path = "hello"
branch = "main"              # optional; default main
public = false               # exposure is decided here, not in the experiment's repo
# domains = ["hello.example.org"]  # optional: more names to serve it at, for DNS that points here (D111)
# memory_max = "1G"          # optional per-experiment overrides of the [launch] defaults
# read_paths = ["/run/gantry"]  # optional: paths mounted read-only into its sandbox, which hides the box's own state (D97); a public experiment can't have the status or posture files (D106)
```

Changes apply at two speeds:

| Section | How it's applied | Takes effect |
| --- | --- | --- |
| `hostname`, `timezone`, `[admin]`, `[updates]`, `[caddy]`, `[firewall]`, `[logs]`, `[backup]`, `[drift]`, `[alerts]`, `[launch]` | Copied into the image at build, without its \[\[experiment\]\] entries (`/usr/share/<slug>/host.toml`) and rendered into config at build or boot | At the next update reboot |
| `[[experiment]]` | `launch-sync` reads `host.toml` from `main` over git every `[launch] sync_interval` | Within one sync, no reboot |

Secrets are referenced by path, as \*\_file keys pointing into /etc/gantry/secrets/, never by value. At boot and in verify-host.sh, the box checks that every referenced file exists and is root-owned with mode 0600, and alerts if one is missing. A value in `host.toml` is a value the box uses: the bucket's lifecycle rules, the cloud firewall and DNS live outside the box, so they're documented in the README, not declared here.

**Rules**

- **Render, don't edit.** Per-experiment Caddy routes and systemd drop-ins are rendered from `host.toml` and each `launch.toml` by `launch render`. They are outputs, never edited by hand.
- **Never hand-edit `/etc` on the box.** bootc's 3-way merge stops updating a file that was changed locally, so it silently drifts from git. Services read config from `/usr` or from rendered files.
- **Detect drift; don't prevent it with custom machinery.** `/etc` stays persistent, the bootc default; transient `/etc` is what upstream recommends where possible, but v1 keeps persistent /etc (the Fedora image default) to avoid relocating machine-local state such as SSH host keys and machine-id. Revisit later; keeping config in /usr makes that switch easier. Most runtime-only changes (`sysctl`, `systemctl set-property`) vanish at the next update reboot on their own and aren't checked. The exceptions are the ones that weaken security until then, which can be days away: the firewall, SELinux, a writable `/usr` (`bootc usr-overlay`) and new listeners. A drift check on `[drift] schedule` (default daily) covers those and what survives a reboot, using only read-only commands. It ships in the image as gantry-drift-check.timer (daily, Persistent=true) and a oneshot gantry-drift-check.service running a short script as root, sandboxed read-only (ProtectSystem=strict, ProtectHome=read-only). It prints each finding (and only the findings) to the journal and exits non-zero, so the normal alert path opens one issue listing them all, and the next clean run closes it. It checks:
  1. `/etc` files changed from the image (`ostree admin config-diff`), apart from the \[drift\] allowlist in host.toml (secrets, machine identity, SSH host keys) and the account files, which check 9 covers by content because sysusers rewrites them at every boot.
  2. The booted deployment isn't exactly `:stable`, has local package layers, is pinned, or no longer enforces signatures (`bootc status` signature `containerPolicy`, and the policy in `/usr` rejecting by default).
  3. `/var/lib` and `/var/cache` entries not declared by the image's `tmpfiles.d` or owned by a known service or `launch`.
  4. Anything in the admin and root home directories beyond \[drift\] home\_allow, especially `~/.config/systemd`, `~/.ssh/authorized_keys` (ignored by sshd, but never expected) or scripts.
  5. Enabled units that aren't the image's presets or `launch@*`: changes under `/etc/systemd`, and units enabled or dropped in `/run/systemd/system` for this boot only (D65).
  6. `/proc/cmdline` differing from the image's `kargs.d`.
  7. The live firewall differing from the image's: firewalld's runtime zones and policies against its permanent ones (`firewall-cmd --list-all-zones` vs `--permanent --list-all-zones`, and the same for policies), any nftables table beyond firewalld's and gantry's loopback table (`nft list tables`), and that loopback table differing in any way from the image's (D97, D110).
  8. sshd's effective config (`sshd -T`) differing from the image's: password and keyboard-interactive auth off, no root login, publickey only, `AllowUsers` the admin, `AuthorizedKeysFile` in `/usr`, no `AuthorizedKeysCommand`, `AuthorizedPrincipalsFile` or `TrustedUserCAKeys`. Keys live in the image, so the only way to add one is to change this config.
  9. Accounts and privilege: the users are exactly root, the image's sysusers.d users and the admin; only root has UID 0; `wheel` holds only the admin; every password field is locked; `sudoers.d` holds only the image's file.
  10. SELinux: enforcing (`getenforce`), and the policy sources (modules, `booleans.local`, `config`) unchanged from the image's. The compiled policy is rebuilt at each deploy, so it isn't compared (D65).
  11. `/usr` mounted read-only, with no overlay (`findmnt /usr`).
  12. Nothing but 22, 80 and 443 listening on a non-loopback address (`ss`).
  13. No setuid or setgid files outside `/usr`, on every filesystem (`/etc`, `/var` and `/boot` are separate mounts, so not `-xdev`; D65).

  These checks live in one library in the image, `/usr/libexec/<slug>/checks.sh`: one function per check, each printing an `ok` or `FAIL` line. The drift check and `verify-host.sh` both run it (verify-host sources the copy in the booted image, so it always checks against that image's expectations), so the two can never disagree. verify-host adds the checks that only make sense right after a change, such as services having started. Fixing a finding means putting the change into git or deleting it, never allowlisting it on the box.
- **Validate before applying.** CI validates `host.toml` against a schema on every push. The box validates again before applying, and an invalid config is rejected with an alert while the previous one stays live.
- **Keep secrets out.** `host.toml` names secrets but never contains them. The age recipient and bucket name are public; the bucket credentials are not.
- **Adding an experiment is a commit.** `launch add` is a convenience on Jason's laptop that edits `host.toml` and opens an auto-merging PR (D55). On the box, `launch` only reports and operates (`ls`, `logs`, `shell`, `sync`, `rebuild`, `rollback`).

## Experiments

An `[[experiment]]` entry in `host.toml` puts an experiment on the box, whether it lives in its own repo, in a folder of the moonshots monorepo, or in `experiments/` in the OS repo (D54). The box builds it with toolchains baked into the OS image and runs it as a sandboxed systemd service. There are no registries, catalog repos or per-app CI. The `launch` CLI is a convenience on top of that file.

```
# on the laptop, in the OS repo checkout: edits host.toml and opens an
# auto-merging PR (D49, D55)
launch add github.com/jasonrdsouza/moonshots --path weather-viz [--name NAME] [--public]
launch rm weather-viz        # by name, as host.toml gives it

# on the box: report and operate, never change desired state
launch ls | launch logs <name> | launch shell <name> | launch sync
launch rebuild <name> | launch rollback <name> | launch backup
```

### The manifest

Each experiment's folder (the repo root, or its folder in moonshots) holds a `launch.toml`. The agent writes the schema, validates it in `launch`, and documents it in the README. Starting fields:

- `build`: the command that produces the runnable output, e.g. `go build -o bin/app .`
- `run`: the command to start it. It must listen on `$PORT` (assigned by `launch`) and should serve `/healthz`.
- `health`: optional path checked after each deploy, default `/healthz`; it must answer 2xx within 30 seconds (D44). A redirect doesn't count (D102).
- `static`: instead of `run`, a directory Caddy serves as files. Covers single-page apps with no backend.
- `env`: non-secret environment variables.
- `secrets`: names of secret files the service needs, from `/etc/<slug>/secrets/<name>/<secret>`, passed with `LoadCredential=` and read at `$CREDENTIALS_DIRECTORY/<secret>` (D44).
- `public`: not set here. Exposure is the host's decision, so public = true goes on the experiment's \[\[experiment\]\] entry in host.toml. A commit to an experiment repo can't make itself public.
- `name`: not set here either (D60). The \[\[experiment\]\] entry names the experiment on the box: its subdomain, its unit and user, and where its data lives. `launch add` uses the folder's name unless told otherwise. Names are unique on the box, so one folder can run twice from different branches under different names.

### What to build with

The image has Go and `esbuild`, and no JavaScript runtime or package manager (D104).

- **Backends:** Go. `build = "go build -o bin/app ."`, `run = "./bin/app"`.
- **Web pages, by default:** plain HTML, CSS and ES modules with no build step (`static = "public"`). A third-party library is copied into the repo as a single file.
- **Web pages in TypeScript or JSX, or that need bundling:** `esbuild`, e.g. `build = "mkdir -p dist && cp public/index.html dist/ && esbuild src/main.tsx --bundle --minify --outfile=dist/app.js"`, `static = "dist"`. It doesn't check types; do that on the laptop or in the experiment's own CI.
- **Anything that needs npm to build:** build it elsewhere and commit the output.

### How it runs

- **Source:** `launch-sync` keeps one clone per source repo under `/var/cache/launch/src/`, shared by every experiment from that repo. Clones are partial (`--filter=blob:none`) with sparse checkout, so a fetch moves only commit metadata and the files in use. Private repos use a read-only, fine-grained GitHub token stored as a host secret.
- **Change detection:** each sync fetches every source repo once, then compares the git tree hash of each experiment's path on its branch (`git rev-parse origin/<branch>:<path>`; the root for a standalone repo) with the hash last deployed. Equal means nothing under that folder changed, so commits elsewhere in moonshots trigger nothing. Shared code outside an experiment's folder is out of scope for v1.
- **Build to the side:** on a change, check out that tree into `/var/cache/launch/releases/<name>/<tree-hash>/` and run `build` there in a transient, sandboxed systemd unit with the experiment's own user. The build gets every restriction the running experiment has, and can't listen on any port (D105).
- **Swap on success:** only after a successful build, point `/var/cache/launch/releases/<name>/current` at the new release, restart the service, check `/healthz`, and record the deployed hash. A failed build or health check leaves (or puts back) the previous release and raises an alert.
- **A release can't point outside itself.** Before it's deployed, a release may hold only directories, regular files and symlinks that resolve inside it. Anything else is refused like a failed build: the previous release stays, and an alert says why (D100).
- **Rollback:** Keep the last \[launch\] keep\_releases releases per experiment (default 3). `launch rollback <name>` points `current` at the previous release and restarts. It stays pinned until the next change to that folder, or until Jason clears the pin.
- **Run:** a template unit, `launch@<name>.service`, runs `current` with `DynamicUser=yes`, `StateDirectory=launch/<name>` (its only writable data path, separate from releases), `ProtectSystem=strict`, `ProtectHome=yes`, `PrivateTmp=yes`, `NoNewPrivileges=yes`, `MemoryDenyWriteExecute=yes` (so nothing that compiles code as it runs, D105), all capabilities dropped, MemoryMax and CPUQuota from the \[launch\] defaults or the experiment's own override, and `Restart=on-failure`. Exposure (public) also comes from the experiment's host.toml entry.
- **Routing:** `launch render` writes a Caddy route per experiment (`reverse_proxy` to its port, or `file_server` for `static`) and restarts Caddy when the routes changed; there's no reload, because Caddy's admin API is off (D31, D46).
- **Reconcile:** `launch-sync.timer` runs every \[launch\] sync\_interval (default 10 minutes), and `launch sync` runs it on demand. It reads `host.toml` from `main`: new entries are cloned, built and started; removed entries are stopped, with their data kept until Jason purges it; existing entries go through change detection.
- **State is split by the systemd convention.** Everything derived (clones, releases, deployed hashes, rollback pins) lives under `/var/cache/launch`, systemd's place for regenerable data; losing it costs a rebuild, never a decision, and it isn't backed up. Each experiment's own data lives in its `StateDirectory`, reached at `/var/lib/launch/<name>` (with `DynamicUser`, a symlink into `/var/lib/private/launch/`). That's the only experiment data worth backing up.
- **Toolchain changes rebuild everything.** Each release records the toolchain versions it was built with. After an update reboot, `launch-sync` compares them with the booted image's `toolchains.txt` and rebuilds every experiment whose toolchain changed, even if its folder didn't. Security fixes in Go reach running experiments within one sync of the reboot.
- **Experiment dependencies** (Go modules, JavaScript libraries copied into the repo) are outside the box's scope. Enable Dependabot on moonshots and the other experiment repos; its merged PRs reach the box through normal change detection.

## Networking

The box serves the internet on 80 and 443 from day one, and nothing else. SSH stays on the LAN, and each experiment is private unless it opts in.

- **Public: 80 and 443 only.** Open to the internet from day one. Caddy, from Fedora's package (no custom build), is the only listener on them.
- **Certificates:** Let's Encrypt via Caddy's automatic HTTPS and the standard HTTP challenge on port 80. No DNS tokens, plugins or internal CA. Port 80 otherwise only redirects to HTTPS, and an HSTS header keeps browsers on HTTPS after the first visit.
- **SSH: trusted sources only, public key only.** Port 22 accepts connections only from `[firewall] ssh_from`: Jason's home IP while the box runs on GCP, the LAN once it moves home. sshd ships in the image with `PasswordAuthentication no`, `KbdInteractiveAuthentication no`, `PermitRootLogin no`, `AuthenticationMethods publickey`, and `AllowUsers` set to the `[admin]` user.
- **Keys come from `host.toml`.** The build renders `[admin] ssh_keys` into a root-owned, read-only file under `/usr/share/<slug>/ssh/`, and sshd's `AuthorizedKeysFile` points only there. Keys can't be added on the box, and a key change is a commit that lands at the next update reboot. The admin user is created from the same section with sysusers.
- **Lockout safety:** CI refuses to build if `[admin] ssh_keys` or `ssh_from` is empty or doesn't parse. If a bad key or a changed home IP locks Jason out anyway, recovery is the boot menu on a keyboard and screen at the box: pick the previous deployment, or fix `host.toml` and let the box update. GRUB shows its menu for about a second, so press Esc during boot to catch it; raise the timeout when gantry moves to a box at home (D99). On the GCP VM there is no boot menu to reach (GCP's serial console shows it but GRUB doesn't read keys from it), so recovery there is the rescue-VM repair in the GCP appendix.
- **Firewall:** the build renders a firewalld zone (target DROP) from `[firewall]`: http and https from anywhere, ssh from `ssh_from` only. It goes into `/usr/lib/firewalld/zones/` as the default zone (shipped as `public.xml`, the zone firewalld falls back to; D26) and is validated with firewalld's config check, so a bad zone fails CI. Everything else inbound is dropped; outbound stays open in v1. The cloud's own firewall rules mirror this and are set by hand (out of scope).
- **Experiments are private by default, behind basic auth.** For `public = false`, the rendered Caddy route wraps the experiment in Caddy's built-in `basic_auth`, the same pattern Jason uses on dsouza-server today. One shared credential covers all private experiments: the username is `[caddy] private_user` in `host.toml`, and the bcrypt hash is a host secret that reaches Caddy as an environment variable (`EnvironmentFile=`). The file is /etc/\<slug>/secrets/caddy.env (root-owned, mode 0600, holding only PRIVATE\_AUTH\_HASH, single-quoted because bcrypt hashes contain $), loaded by a caddy.service drop-in that ships in the image. Caddy is the one documented exception to LoadCredential=, because the Caddyfile reads secrets through environment variables. The hash is never in git, since a hash in a public repo can be attacked offline. Use a long random password, since there's no rate limiting. Private experiments work from anywhere and still get real certificates, because Caddy answers certificate challenges before auth. `public = true` drops the auth. Hostnames appear in public certificate logs either way, so names are never a secret.
- **Public hardening:** public experiments get standard security headers and access logging to the journal. Resource limits come from each experiment's systemd sandbox (MemoryMax plus a CPUQuota). Rate limiting would need a third-party Caddy module, so it's out of v1.
- **DNS:** a wildcard record (`*.<domain>`) pointing at the host's public address, so new experiments need no DNS changes. Use a dedicated subdomain (e.g. lab.dsouza.io) so the wildcard never catches names meant for other hosts. Names with no experiment get no site block and no certificate, so the wildcard adds no attack surface (on-demand TLS stays off). The one exception is `ping.<domain>`, which Caddy serves itself and answers `pong` (D52). On GCP that's a reserved static external IP. At home it's the home IP, with 80 and 443 forwarded on the router.
- **Other domains:** an experiment can also answer to names outside `<domain>`, listed in its `domains` (D111), so a service that moves here keeps its old address. Each name's DNS has to point at the box, best as a CNAME to `ping.<domain>` so it follows the box when it moves. Caddy gets each its own certificate, and the posture checks cover them all.
- **Experiment ports** (10000–10999, D45) are bound to `127.0.0.1`, and `SocketBindAllow=` limits each experiment to listening on its own port. On loopback anything local could connect, so an nftables rule (`/usr/share/gantry/loopback.nft`, loaded by `gantry-loopback.service` at boot) refuses connections to those ports except from Caddy and root (launch's health checks): experiments reach each other only through Caddy, private ones behind its login (D97). Caddy's config lives in the OS repo and imports the per-experiment routes `launch` renders.
- **Host check:** verify-host.sh fails if anything other than 22, 80 and 443 listens on a non-loopback address.
- **Error pages:** errors Caddy raises itself (an experiment down: 502, 503 or 504; a cancelled private sign-in: 401) get one gantry-branded page, `/usr/share/<slug>/www/error.html`, rendered with Caddy's built-in templates. A down experiment's page retries every 15 seconds. Errors an experiment returns itself pass through untouched (D72).

## State and secrets

Nothing that changes at runtime or grants access goes in the image, and CI enforces this rather than trusting care.

| What | Where it lives | In the image |
| --- | --- | --- |
| Packages, binaries, units, toolchains | `/usr` | Yes |
| Non-secret config (Caddyfile, journald, firewalld zone, sshd drop-in) | `/usr` wherever the software can read it from there; otherwise a new drop-in file in `/etc`, never an edited shared file | Yes |
| App data (databases, sync state, Caddy certs) | `/var/lib/<app>` | No; created by `tmpfiles.d` |
| Secrets (basic-auth hashes, API tokens) | `/etc/<slug>/secrets/`, root-owned, mode 0600 | Never |
| Admin user and SSH key | From host.toml \[admin\], rendered into the image at build | Yes (public keys only) |

**Delivering secrets (v1):** Jason copies each file into place over SSH. Units read them with systemd `LoadCredential=` (preferred) or `EnvironmentFile=`. `install/secrets.example` lists each secret's name, path, owner and the unit that reads it, with no values.

**Enforcement in CI**

- `.dockerignore` denies everything except `files/`.
- gitleaks scans the repo and fails the build on any hit.
- No secrets as build `ARG`s. If a build ever needs one, it uses BuildKit `--mount=type=secret` only.
- After the build, a check inspects the image and fails if `/etc/<slug>/secrets/` exists or if `/var` holds anything beyond empty directories.
- `bootc container lint` passes.

## Backups

Each night the box writes one age-encrypted tar.gz of its state and uploads it to a cloud bucket. The box holds only the age public key, so even a compromised box can't read old backups.

- **What:** only what can't be rebuilt: each experiment's data (`/var/lib/launch`, where `DynamicUser` makes each entry a symlink: tar follows that one and no others, since it runs as root and an experiment could link to anything; D101) and the host secrets (`/etc/<slug>/secrets`, including `caddy.env`), plus any other paths listed under `[backup]` in `host.toml`. Not backed up because they're rebuilt from git or regenerated: the OS, `host.toml` and experiment code, `/var/cache/launch` (clones and builds), and Caddy's certificates (reissued automatically).
- **Logs, on by default (`[backup] logs = true`):** logs are kept for later analysis, in a separate, incremental archive. Each night `journalctl --rotate` closes the active journal files, so every archived file is complete and never changes again. Only journal files closed since the last backup go into `logs/<slug>-logs-<time>.tar.gz.age` (gzipped: journald preallocates its files, D62), encrypted to the same age key. Each night's log archive is small, and history outlives the 30-day local journal. To analyse logs, download, decrypt and untar, then run `journalctl --directory=<dir>` with the usual filters.
- **Consistency:** every running experiment is stopped for the few seconds the tar takes, then started again. No per-experiment snapshot commands (D63).
- **Pipeline:** `launch backup` (D62) runs `tar -cz … | age -r <public key> > <slug>-<time>.tar.gz.age`, then uploads it over plain HTTP to the Cloud Storage JSON API (a single-request upload, which needs only `storage.objects.create`) in a bucket in a different region from the VM. The bearer token comes from the service-account key in `credentials_file`: `launch backup` signs a short-lived JWT with it and trades it at Google's token endpoint, so backups work the same on any host (D71); no Google CLI is installed. Run from `gantry-backup.timer` nightly, staggered away from update reboots.
- **Retention:** bucket lifecycle rules delete data archives after 30 days and log archives (the logs/ prefix) after 365 days. The box's service account can only create objects in that bucket: it can't read or delete archives.
- **Keys:** the age private key never touches the box. Jason keeps it in his password manager, plus one offline copy.
- **Size:** every archive is a full copy, which is fine while the data is small. Revisit if an experiment starts storing media.
- **Proof:** a documented restore drill ([docs/restore.md](restore.md): download, `age -d`, untar into a VM or scratch directory, start an experiment from it) is part of acceptance.
- **Failures** raise an alert through the same path as host update failures.

## Security posture

The drift check asks whether the box still matches its image. The posture check asks whether the image and the box are safe given what's known today, an answer that can change with nothing changing on the box: a new advisory, a CA losing trust, weak cryptography (D85).

- **Inventory:** each run works out the box's software supply chain with the tools it already has and writes it to `/var/lib/gantry/posture/inventory.json`: os-release, every RPM (`rpm -qa`), the image's toolchains (`toolchains.txt`), the Go modules inside `launch` (its build info), and each deployed experiment's commit, lockfiles and Go binaries. Nothing is stored between runs; a standard SBOM can come later if a scanner needs one.
- **Checks:** small executables in `/usr/lib/gantry/posture.d`, one file per check, named by what they check. Each has `# title:` and `# ref:` comments, reads the inventory (`$GANTRY_INVENTORY`) and host.toml or probes the box read-only, prints `ok`, `warn` or `FAIL` lines, and exits 0. Adding a check is adding a file in a PR. The first eight cover post-quantum and TLS posture: the TLS key exchange, certificate keys and TLS versions on every site Caddy serves, the SSH key exchange, host keys and admin keys, the backup encryption key and the system crypto policy. Five more cover trust and age: certificates renewing on time, certificate chains from the expected CA, roots the box still trusts after Mozilla distrusted them (and test sites it must refuse), the Fedora release's end of life, and Go programs built with an older Go than the image's (D86). One covers known vulnerabilities in Go programs (D90, below).
- **Warnings become failures.** A warning shows on the status page, not as an issue. It fails on the date the check gives (`[by YYYY-MM-DD]`), or 90 days after it was first seen, unless the check says it's waiting on something outside the box (`[waiting: ...]`, for a problem with no fix yet; nothing uses it since D108); its clock starts when that changes.
- **Runs:** `gantry-posture.timer`, daily and 20 minutes after boot, starts `gantry-posture.service` (`launch posture --run`, root, read-only except its own directory). A failure fails the unit, so the usual alert path opens an issue and the next clean run closes it. `sudo launch posture` runs it now.
- **Seeing it:** the status page's Security posture card shows what needs attention, and links a page (`/posture`) with every check, passing ones included, and the inventory: the OS, toolchains, gantry's Go programs and their modules, each experiment's commit, lockfiles and programs, and every package. The status app also serves the raw `report.json` as `/posture.json` and `inventory.json` as `/inventory.json`, behind the same login, for `jq` and agents (D87).
- **Known vulnerabilities (D90):** `govulncheck` scans every Go program in the inventory (gantry's own and each experiment's) against the Go vulnerability database, listing only vulnerabilities in code the program contains, each failing 30 days after the advisory was published. govulncheck is a tool dependency in `launch/go.mod`, built into the image at `/usr/libexec/gantry/govulncheck`, so Dependabot moves it. JavaScript libraries copied into an experiment's repo aren't matched (D104). RPMs aren't matched either: the image is rebuilt daily from Fedora's updates, and a stale image already alerts.

## CI workflows

Five workflows, plus the manual `signature-test.yml` (D41). Scheduled runs fail silently by default, so every failure opens or updates a GitHub issue.

### build.yml

- **Triggers:** push to `main`, pull requests (build and test only, no push), a daily schedule, and manual dispatch.
- **Steps:** gitleaks → build with `FEDORA_MAJOR` and `IMAGE_VERSION` args → lint and image checks (State and secrets) → smoke test (run the image as a container; check `os-release` and that key packages are present) → the repo's Go experiments' tests, run in the built image with its Go (D94) → push → sign by digest with cosign. amd64 only, since every host (GCP now, an x86 mini PC later) is amd64.
- **Tags:** three per build, pushed from `main` only. `stable` is what the host tracks, so moving it is what triggers an update. `<major>` (e.g. `43`) follows the newest build for that Fedora version and stays put after a major bump, as the escape hatch (`bootc switch gantry:43`). `sha-<short>` never moves and ties the image to its commit. Everyday rollback uses `bootc rollback`, not tags; dates live in the image's version label.
- **Permissions:** `contents: read`, `packages: write`. Use `GITHUB_TOKEN`, not a personal access token, to push; signing uses the `COSIGN_PRIVATE_KEY` secret (D40).
- **Don't reboot the box for nothing.** Rebuilds aren't byte-reproducible, so a daily push would make a new digest and a daily reboot even when nothing changed. After building, compute a fingerprint: the sorted `rpm -qa` list from the built image, plus a hash of the image's inputs from the repo (`Containerfile`, `files/`, and `host.toml` with its `[[experiment]]` entries removed). Store it as an image label. Before pushing, read the label on the current `:stable` with `skopeo inspect`; if it matches, skip the push and the job still succeeds. Excluding `[[experiment]]` matters: `launch-sync` reads those from git, so adding an experiment must never rebuild the image or reboot the box.
- **On failure:** open or update an issue labelled `build-failed`.

### fedora-version-check.yml

- **Weekly.** Find the newest released Fedora major from Fedora's Bodhi API (`https://bodhi.fedoraproject.org/releases/?state=current`, `id_prefix` FEDORA), then confirm `quay.io/fedora/fedora-bootc` has that tag (`skopeo list-tags`). Don't take the highest numeric tag: the registry also publishes rawhide under its future number (e.g. `46` while 45 is current).
- **Newer than the pinned major:** open one issue (dedupe by title) titled "Fedora N available", with an upgrade checklist, plus a PR that bumps `FEDORA_MAJOR`. The PR's build runs as a test. Merging it is the manual step, and the host follows on its own.
- **Pinned major two behind the newest:** label the issue `urgent`. Fedora releases reach end of life about four weeks after release N+2 ships.

### cleanup.yml

- Monthly. Delete untagged image versions older than 30 days, and tagged ones older than 30 days except the last 10 tagged and anything tagged `stable` or a Fedora major, so a rollback target exists. Delete the throwaway `:sigtest`, and each signature along with its image (D68).

### Dependabot

- Weekly PRs for the GitHub Actions the workflows pin by SHA and for the Go modules in this repo, reviewed and merged by hand (D68).
- Every `uses:` in the workflows is pinned to a full commit SHA, with its version in a comment, and every third-party container image CI runs is pinned by digest. The build fails on one that isn't, so the pinning can't slip (`scripts/ci/workflow-pins.sh`, D92, D96).

### pins-check.yml

- Weekly reminders for what ages without anything failing (D70): one issue 30 days before `BOT_TOKEN` expires, and one when cosign, bootc-image-builder or gitleaks, the three pins no bot moves, has a newer upstream release (gitleaks, D95). Each closes itself once it's dealt with.

### heartbeat-check.yml

- Every 6 hours. Opens (or comments on) an `alert` issue if the `HEARTBEAT` repo variable is more than 26 hours old, and closes it when the heartbeat resumes. See Alerts and logging.

### toolchain-bump.yml

- **Daily.** Checks the latest Go 1.x release (go.dev's release list).
- **Newer found:** opens a PR that bumps the version and checksum in the Containerfile, with GitHub auto-merge enabled. Bump PRs (here and in fedora-version-check.yml) are opened with BOT\_TOKEN, so the build check actually runs on them. The PR merges itself once `build.yml` passes, and the host picks it up through the normal update path. A failed build leaves the PR open and raises an alert.

## Host updates and notifications

The host tracks `ghcr.io/jasonrdsouza/<slug>:stable` and updates itself on the stock bootc timer, rebooting automatically. Jason chose this.

- **Timer:** keep `bootc-fetch-apply-updates.timer` enabled with its defaults. If \[updates\] reboot\_window is set, a rendered drop-in limits update reboots to that window; empty keeps the stock behavior.
- **Signature enforcement:** the host accepts only images signed by this repo's key (D40: the host's containers/image can't verify keyless GitHub-workflow identities, so the key-pair fallback below is in use). The image ships `/usr/share/containers/policy.json` (default reject; D41) and a `/usr/share/containers/registries.d` entry requiring a sigstore signature for `ghcr.io/jasonrdsouza/<slug>`; bootc's docs call enabling signatures a very good idea, but it isn't the default. The first switch uses `bootc switch --enforce-container-sigpolicy`. Confirm in the VM that an unsigned image is refused, both on switch and on upgrade. If keyless verification isn't supported on the host's version, use a cosign key pair: the public key goes in the image, the private key in a GitHub Actions secret.
- **Services come back on their own:** every unit is enabled, uses `Restart=on-failure`, and network-dependent units wait on `network-online.target`.
- **Host-side alerts:** add `OnFailure=` to the update service, plus a daily check that warns when a newer `:stable` has gone unapplied for more than \[updates\] max\_image\_age\_days (not the booted image's own age, which is legitimately old after a quiet week; D35). Both go through the alert path in Alerts and logging.
- **Health and rollback:** no greenboot. bootc's docs describe no automatic rollback, so this stays on the well-traveled path. `ostree-boot-complete.service` fails when a staged update didn't finalize, and that failure goes through the alert path like any other unit; the heartbeat covers a box that never comes back. Rollback is manual: `bootc rollback`, or the previous entry in the boot menu.
- **Measure the reboot:** record the time from reboot to all services ready in the README, and note the BIOS settings that shorten it.

## Alerts and logging

Every failure becomes a GitHub issue on the OS repo that closes itself on recovery, and every log goes to journald on the box. GitHub issue emails are Jason's only alert channel.

### Alerts

- **One path for everything.** A drop-in gives every unit that matters `OnFailure=gantry-alert@%n.service`: `bootc-fetch-apply-updates`, ostree-boot-complete, `launch-sync`, every `launch@<name>`, the build units, `backup`, the drift check and the posture check. `gantry-alert@` collects the unit name and exit status, and a link to the unit's logs in the log viewer at its last line, and calls the GitHub API. The repo, and so the issue, is public, so no log lines go into it (D80; originally the last 50 journal lines).
- **Token:** a fine-grained token limited to the OS repo, with Issues: write, Variables: write (heartbeat) and Actions: write (re-enabling disabled schedules) only. It's a host secret, named in `host.toml` under `[alerts]`.
- **Deduplication:** issue titles are stable, e.g. `[<hostname>] launch@weather-viz failed`, and carry an `alert` label. If a matching issue is open, a repeat failure adds a comment instead, at most one per unit per hour, so a crash loop can't flood the inbox.
- **Auto-close:** a matching `OnSuccess=` hook closes the open issue with a "recovered" comment the next time the unit succeeds. Open `alert` issues always reflect what is broken right now.
- **Offline queue:** if the API is unreachable, alerts queue under `/var/lib/<slug>/alerts/` and send, oldest first, when it's back.
- **Heartbeat:** a daily timer updates a repo variable (`HEARTBEAT`) with the current time and the booted image digest. A scheduled `heartbeat-check.yml` workflow opens an issue if it's more than 26 hours old. This covers what the box can't report itself: dead hardware, a power outage, or an update that never booted. The same daily heartbeat also keeps GitHub's schedules alive: in a public repo, GitHub disables scheduled workflows after 60 days without repository activity, and variable updates don't count. So the heartbeat lists the repo's workflows and re-enables any disabled one (`disabled_inactivity` or `disabled_manually`) through the API. It leaves other states alone, such as `deleted`, which GitHub keeps listing for a workflow file that's gone (D93). The box's systemd timer runs outside GitHub's scheduler, so the daily build, version checks and heartbeat check can't all go silent together. The heartbeat also opens an issue 30 days before a GitHub token on the box expires (the alert token, and `repo_token_file` when set), and closes it once the token is renewed (D95). If GitHub refuses `repo_token_file` outright (revoked, or already expired), it opens an issue at once (D106).

### Logging

- **journald only.** Experiments log to stdout and stderr, which land under `launch@<name>`. Builds, `launch-sync`, backups, bootc updates and Caddy access logs land there too. No log files, rotation config or log agents.
- **Retention:** the image ships a journald drop-in with `Storage=persistent` (logs survive update reboots), and `SystemMaxUse` and `MaxRetentionSec` rendered from `[logs]` (defaults 2G and 30 days).
- **Reading:** `launch logs <name>` wraps `journalctl -u launch@<name>`, with `-f` to follow and `--build` for the latest build output. From the laptop: `ssh <hostname> launch logs <name>`. Alert issues already include the relevant log tail, so this is rarely needed.
- **Backed up, not streamed.** Logs are backed up nightly for later analysis (see Backups), but nothing streams them off the box.
- **A web view:** `logs.<domain>`, private, built in rather than an experiment because reading the journal is privileged: systemd-journal-gatewayd on a Unix socket only Caddy can open, and a static page (D79) whose content security policy lets it run only its own files (D107).

## GHCR setup

GHCR needs almost no setup: the workflow's built-in token publishes, and a public package needs no credentials to pull.

1. **Repo:** done. Jason created it, public and empty, at [github.com/jasonrdsouza/gantry](https://github.com/jasonrdsouza/gantry). The repo and its images are public by decision.
2. Run `build.yml` once from `main`. The package appears under Jason's GitHub profile in Packages, linked to the repo through the `org.opencontainers.image.source` label.
3. In the package settings, confirm visibility is Public. A package pushed by a public repo's workflow and linked to it inherits the repo's visibility (D22); if it shows Private, set it to Public.
4. Verify an anonymous pull from a machine that isn't logged in: `podman pull ghcr.io/jasonrdsouza/<slug>:stable`.
5. Verify the signature: `cosign verify --key files/usr/share/gantry/cosign.pub` succeeds, and so does a pull with the box's own policy (`scripts/ci/verify-signature.sh accept`; D40).
6. **No pull credentials anywhere:** the image is public, so the box pulls anonymously, and `/etc/ostree/auth.json` is never created.

## Install and bring-up

Bring the box up directly on a GCP VM, which doubles as the test box. The home mini PC comes later and is installed from the same image.

1. **Bring-up happens on the GCP VM itself, with no local VMs.** The VM is cattle, so it doubles as the test box. Until bring-up is done, the agent iterates with bootc's documented local-build flow: on the VM, `podman build` the repo, then `bootc switch --transport containers-storage localhost/gantry:dev` and reboot. Signature enforcement stays off during this phase, because local images aren't signed. Run `scripts/verify-host.sh` after each change. When everything passes, rehearse an update and a rollback, then do the real switch to `ghcr.io/jasonrdsouza/gantry:stable` with `--enforce-container-sigpolicy`. From then on, the box only follows the normal pipeline. Lockout recovery on the VM is the rescue-VM repair in the GCP appendix (D99); the worst case is recreating the VM, re-placing secrets and restoring a backup.
2. **Installer ISO.** Run the manual `iso.yml` workflow: bootc-image-builder `--type anaconda-iso` on the signed `:stable` (image-builder, its successor, has no equivalent type yet; D69). Download the ISO from the run and write it to a USB stick. The admin user and SSH keys come from `host.toml` inside the image; disk layout and encryption are chosen in the installer.
3. **BIOS.** Secure Boot on, USB first in the boot order for the install, power-on after AC loss (so it recovers from outages), fast boot on.
4. **Install** to the OS disk. Get Jason's explicit yes before wiping any disk.
5. **First boot.** SSH in and check that `bootc status` shows the GHCR `stable` image with signature `containerPolicy`. If not (say the ISO was built from another reference), run `bootc switch --enforce-container-sigpolicy ghcr.io/jasonrdsouza/<slug>:stable` and reboot.
6. **Secrets.** Copy each one listed in `install/secrets.example` into place and restart the units that read them.
7. **Network.** Set the DHCP reservation, add any DNS records, and confirm Caddy gets certificates if anything is public.
8. **Verify.** Run `scripts/verify-host.sh`, then confirm the first unattended update in `journalctl -u bootc-fetch-apply-updates`.

### On Google Cloud (first host)

1. **Reserve a static external IP** and point the wildcard DNS record at it.
2. **Create the VM** one of two ways. Fastest: launch a stock Fedora image and run `bootc install to-existing-root --cleanup` with the published image (on Fedora Cloud's btrfs layout, also pass `--karg=rootflags=subvol=root`, and after the first boot delete `/sysroot/etc/bootc-destructive-cleanup` and the old `var` and `home` subvolumes, never `boot`; D25). Repeatable: build a `gce` disk image with image-builder, upload it to Cloud Storage, and create a custom image from it.
3. **Cloud firewall rules** (set by hand): 80 and 443 from anywhere, 22 from Jason's home IP. They mirror the box's own firewall.
4. **Enable the serial console.** It shows boot output, including GRUB's menu, but GRUB doesn't read keys from it, so it can't be used to pick the previous deployment (D99). If an image locks SSH out, recover from a rescue VM:
   1. Stop the VM, detach its boot disk, and attach it to a temporary VM in the same zone, with auto-delete off.
   2. Mount the disk's root partition, the btrfs volume labelled `fedora`. The two deployments are under `root/ostree/deploy/default/deploy/`, and each `.origin` file names its image.
   3. In `root/ostree/boot.N/default/<checksum>/`, the default boot entry boots symlink `0`. Point `0` at the good deployment and `1` at the bad one. Changing files in the bad deployment doesn't help: `/usr` boots from composefs, which keeps its own copy of the metadata.
   4. Reattach the disk as the VM's boot disk (device name `persistent-disk-0`, auto-delete on), start the VM, and delete the temporary one. Then switch back to `:stable` with `--enforce-container-sigpolicy`.
5. **Continue with First boot, Secrets and Verify** above. The GCP guest agent isn't needed: SSH keys come from `host.toml`, not instance metadata.

### Moving home later

Cattle, not pets: the move is a reinstall plus a restore, not a migration.

1. Install the home mini PC from the ISO, with `ssh_from` changed to the LAN in `host.toml`. Decide on disk encryption first: a box at home can be stolen, which would expose /var (experiment data, secrets). The standard answer is LUKS unlocked automatically by the TPM, set up by the installer. GCP doesn't need this, because Google encrypts persistent disks at rest by default.
2. Restore the latest backup archive and let `launch-sync` rebuild every experiment.
3. Run verify-host.sh, then point DNS at the home IP and forward 80 and 443 on the router.
4. Move dsouza-server's public services behind this box, retire the GCP VM, and keep its last backup.

## Acceptance criteria

The work is done when every item below has been demonstrated, not just configured.

- [ ] Installing from the ISO gives a working host. The only manual step is placing secrets.
- [ ] A commit to `main` reaches the host and reboots it within one timer cycle, unattended.
- [ ] A scheduled build with no changes publishes nothing and causes no reboot.
- [ ] A newer Fedora major opens an issue and a bump PR. The host doesn't change until the PR is merged.
- [ ] A failed build opens an issue.
- [ ] `bootc rollback` returns to the previous image, and all services come back.
- [ ] The image checks find no secrets and no `/var` content beyond empty directories.
- [ ] An anonymous pull works, and the host refuses an unsigned image.
- [ ] Reboot-to-ready time is measured and recorded in `docs/acceptance.md` (D76; originally the README).
- [ ] The README covers rebuild-from-scratch, recovery and the secrets list.
- [ ] The `status` experiment ships end to end: `launch add` (a commit to host.toml) starts it, a commit touching its folder rebuilds it within one sync cycle, a commit elsewhere in the repo does nothing, and `launch rm` stops it, all without a reboot.
- [ ] An experiment can't read another experiment's data, write outside its state directory, or reach home directories. A deliberately broken build leaves the previous version running.
- [ ] From the internet only 80 and 443 answer, and port 80 only redirects; SSH answers only from ssh\_from. A private experiment returns 401 without the shared credential, works with it from any network, and has a valid certificate. Password, keyboard-interactive and root SSH logins are refused, and a key added on the box doesn't work.
- [ ] A nightly archive lands in the bucket, and a restore drill brings an experiment's data back using the off-box age key.
- [ ] A forced failure in host updates, experiment sync or build, and backup each opens a GitHub issue.
- [ ] Hand-editing a file in `/etc`, dropping a directory in /var/lib, adding a user systemd unit, enabling an extra service, opening a port at runtime (`firewall-cmd` without `--permanent`), turning SELinux off, making `/usr` writable, adding a user or a password, an extra sshd drop-in, or a setuid file in `/var` is each flagged by the drift check within a day, and an invalid `host.toml` is rejected with an alert while the previous config stays live.
- [ ] Wiping `/var/cache/launch` and rebooting restores every experiment from `host.toml` alone, with data untouched. On a fresh host, restoring the latest archive brings back every experiment's data and every secret.
- [ ] A crash-looping experiment produces one issue with at most one comment per hour, and the issue closes itself once the experiment is healthy again.
- [ ] With the box powered off for 27 hours, the heartbeat workflow opens an issue.
- [ ] Logs from before an update reboot are still readable with `launch logs` after it.
- [ ] A new Go patch release becomes an auto-merged PR, lands on the box, and every Go experiment is rebuilt with it, with no manual step.
- [ ] A downloaded log archive decrypts and opens with `journalctl --directory`, and consecutive nights' archives don't repeat journal files.
- [ ] Manually disabling `build.yml` in the Actions tab gets it re-enabled by the next heartbeat.

## Appendix: GCP setup with gcloud

The Google Cloud checklist from Before handoff, as one script. Placeholders are in caps or angle brackets; check each flag against current `gcloud` docs before running. The DNS record is the one step outside GCP.

```sh
PROJECT=dsouza-lab
VM=dsouza-lab                             # the instance's name; any name works (a rebuild uses a new one, e.g. dsouza-lab-2): the box's hostname comes from host.toml
BILLING=XXXXXX-XXXXXX-XXXXXX              # gcloud billing accounts list
REGION=us-east4; ZONE=us-east4-a          # closest to Boston
BACKUP_REGION=us-central1                 # different region from the VM
HOME_IP=<home-ip>

# Project, billing, APIs, budget alert
gcloud projects create $PROJECT
gcloud billing projects link $PROJECT --billing-account=$BILLING
gcloud config set project $PROJECT
gcloud services enable compute.googleapis.com storage.googleapis.com iam.googleapis.com billingbudgets.googleapis.com
gcloud billing budgets create --billing-account=$BILLING --display-name=dsouza-lab \
  --budget-amount=50USD --filter-projects=projects/$PROJECT \
  --threshold-rule=percent=0.5 --threshold-rule=percent=1.0

# Backup bucket + lifecycle (data archives 30 days, logs 365)
gcloud storage buckets create gs://dsouza-lab-backups \
  --location=$BACKUP_REGION --uniform-bucket-level-access
cat > lifecycle.json <<'EOF'
{"rule": [
  {"action": {"type": "Delete"}, "condition": {"age": 30,  "matchesPrefix": ["gantry-"]}},
  {"action": {"type": "Delete"}, "condition": {"age": 365, "matchesPrefix": ["logs/"]}}
]}
EOF
gcloud storage buckets update gs://dsouza-lab-backups --lifecycle-file=lifecycle.json

# Write-only service account for backups
gcloud iam service-accounts create gantry-backup --display-name="gantry backups"
SA=gantry-backup@$PROJECT.iam.gserviceaccount.com
gcloud storage buckets add-iam-policy-binding gs://dsouza-lab-backups \
  --member=serviceAccount:$SA --role=roles/storage.objectCreator

# Static IP (point *.lab.dsouza.io at the address this prints)
gcloud compute addresses create dsouza-lab-ip --region=$REGION
gcloud compute addresses describe dsouza-lab-ip --region=$REGION --format='value(address)'

# Firewall: web from anywhere, SSH only from home
gcloud compute firewall-rules create gantry-web --allow=tcp:80,tcp:443 --target-tags=gantry
gcloud compute firewall-rules create gantry-ssh --allow=tcp:22 \
  --source-ranges=$HOME_IP/32 --target-tags=gantry
gcloud compute firewall-rules delete default-allow-ssh default-allow-rdp

# The VM (create when the agent is ready)
gcloud compute instances create $VM --zone=$ZONE \
  --machine-type=e2-medium --boot-disk-size=50GB \
  --image-family=fedora-cloud-45-x86-64 --image-project=fedora-cloud \
  --address=dsouza-lab-ip --tags=gantry \
  --no-service-account --no-scopes \
  --metadata=serial-port-enable=TRUE,ssh-keys="jason:$(cat ~/.ssh/id_ed25519.pub)"
```

**Notes**

- **The default network allows SSH from anywhere.** New projects come with `default-allow-ssh` (and `default-allow-rdp`) open to the whole internet, which the script deletes so the cloud firewall matches the box's own rules.
- **The starting image is only a launchpad.** It runs just long enough for the agent to do `bootc install to-existing-root` with the gantry image. Use stock Fedora Cloud, which the Fedora Cloud SIG publishes in the `fedora-cloud` project. Find the current x86_64 family with `gcloud compute images list --project=fedora-cloud --no-standard-images --filter="architecture=X86_64"`; since Fedora 42 the family names may carry an architecture suffix, so don't guess it. If no current Fedora image is published, fall back to `--image-family=centos-stream-10 --image-project=centos-cloud`, which works the same way as a launchpad.
- **First login:** before the install, the stock image accepts SSH keys from GCP metadata. The `ssh-keys` entry above lets the agent in as `jason` from the Mac mini. After the install, only the keys in `host.toml` work.
- **Grow the root first:** Fedora Cloud on GCE does not grow its root partition to the disk size (it stays ~10 GB). Before installing, grow it online: `sudo growpart /dev/sda 3 && sudo btrfs filesystem resize max /`.
- **Backup names must match the lifecycle prefixes:** data archives start with `gantry-` at the bucket root, and log archives live under `logs/`.
- **No VM service account:** backups use a key for `$SA` (D71), so the VM itself gets no identity: nothing on the box depends on the metadata server, and it runs the same as the home box.
- **Machine type:** `e2-medium` (2 shared vCPUs, 4 GB), chosen in the interview for cost. If on-box builds get slow or hit memory limits, stop the VM, `gcloud compute instances set-machine-type $VM --machine-type=e2-standard-2` (`gcloud compute instances list` shows the name), and start it again; nothing on the box changes.
