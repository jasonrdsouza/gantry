# Decisions

Interview answers and design decisions, with the reasoning behind each.
`docs/spec.md` is the source of truth; this file records how its open
questions were answered and any deliberate deviation from it. Newest
entries are appended at the bottom of each section.

## Confirmed from the spec (2026-11-29)

Jason confirmed the spec's "Decided" table as written:

| Topic | Decision |
| --- | --- |
| Role | Hosts agent-written apps and experiments; runs alongside dsouza-server |
| Base | Fedora bootc, pinned major via `ARG FEDORA_MAJOR` |
| Name | Distro, repo and image are all `gantry`: `jasonrdsouza/gantry`, `ghcr.io/jasonrdsouza/gantry` |
| Visibility | Public repo, public images, cosign-signed |
| Apps | Built on the box by `launch` (manifest `launch.toml`), run as sandboxed `launch@<name>` units; toolchains baked into the image |
| Exposure | 80/443 public from day one; SSH key-only from `ssh_from`; experiments behind basic auth unless `public = true` |
| Updates | Stock `bootc-fetch-apply-updates.timer`, auto-reboot |
| Alerts | GitHub issues (and their emails) plus the heartbeat variable |
| Backups | Nightly age-encrypted tar.gz to a GCS bucket in another region |
| Testing | No local VMs; bring-up on the GCP VM with local builds, then the switch to `:stable` |
| Configuration | One declarative `host.toml`; nothing hand-edited on the box |
| Agent | Claude Code on Jason's Mac mini (home IP, his SSH agent, `gh`) |

## Decisions

### D1. Toolchains install under `/usr/local`, as the spec says

I first flagged `/usr/local` as a symlink into `/var` on bootc, which
would have broken toolchain updates. Checking the sources showed that's
wrong for Fedora bootc: the base image's `minimal/postprocess-conf.yaml`
(gitlab.com/fedora/bootc/base-images) sets `opt-usrlocal: "root"`, so
`/usr/local` and `/opt` are plain directories lifecycled with the image,
which is also what the bootc upstream filesystem docs recommend for base
images. The OSTree-era `/usr/local -> /var/usrlocal` symlink applies to
Silverblue-style systems, not here. No spec change. The Containerfile
still asserts `test ! -L /usr/local` so a future base-image change fails
the build instead of silently shipping toolchains into `/var`.

### D2. Go for `launch` and the renderer

`launch` (CLI, `launch-sync`, `launch render`) and the build-time renderer
that turns `host.toml` into sshd, firewalld, Caddy, journald and sysusers
config are one Go program. Why: Go is already a baked-in toolchain, so it
adds nothing to the image; it compiles to one static binary that runs the
same on the box, in CI and on Jason's Mac (`launch add`); and TOML parsing
and schema checks need a real parser, which shell can't do sanely. It's
built in a builder stage of the Containerfile and copied to
`/usr/bin/launch`. Dependencies stay minimal: a TOML library and the
standard library.

### D3. Validation lives in the same binary

`launch validate host.toml` (and `launch validate launch.toml`) is the one
schema implementation. CI runs it on every push; the box runs it before
applying a config and alerts if it fails, keeping the previous config live.
Why: one implementation means CI and the box can never disagree about
what's valid, and it avoids adding a separate schema tool and a JSON
Schema file to keep in sync with the Go types.

### D4. Spec fixes

- Architecture diagram: the broken embed is replaced with a text diagram.
- Mangled formatting in the drift-check and journald retention bullets fixed.
- GCP launchpad image: stock Fedora Cloud from the `fedora-cloud` project
  instead of CentOS Stream 10, matching "Before handoff". The family name
  is looked up at VM creation time (it may carry an arch suffix since F42),
  with CentOS Stream 10 as a documented fallback.

### D5. Backups upload with curl to the GCS JSON API; no rclone, no gcloud

Jason preferred dropping rclone as a dependency. Options considered:

- `gcloud storage cp`, Google's recommended client: not in Fedora's repos,
  so it means adding Google's dnf repo and a large Python CLI to the image,
  and its parallel composite uploads need `storage.buckets.get`, which the
  create-only service account doesn't have (or a config tweak to turn them
  off).
- `curl` to the documented JSON API upload endpoint with a bearer token
  from the VM metadata server. A single-request upload needs only
  `storage.objects.create`, so it works with the write-only service account
  as-is, and curl is already in the image. **Chosen** (Tenet 1).

`[backup] bucket` is now the plain bucket name (`dsouza-lab-backups`)
rather than rclone's `remote:bucket`. At home there's no metadata server:
`credentials_file` will point to a service-account key and the box will
mint the token with openssl (a signed JWT exchanged at Google's token
endpoint). That's built at the move home, not in v1.

### D6. Hostname: `dsouza-lab`

The spec default. It matches `lab.dsouza.io` and the GCP names in the
appendix, and appears in alert titles (`[dsouza-lab] launch@hello failed`).

### D7. GCP: e2-medium in us-east4, 50 GB disk; backups in us-central1

Jason chose e2-medium (2 shared vCPUs, 4 GB) over the spec's non-burstable
8 GB default, for cost. Trade-off accepted knowingly: Go builds are fine
at this size, but large npm builds may be slow or tight on memory, and the
CPU is burstable. The fix is cheap and non-destructive: stop the VM,
change the machine type, start it. Spec updated (open question 2,
appendix).

### D8. Toolchains: Go and Node; private experiment repos supported

(Node was dropped in D104.)

Go tracks the latest 1.x; Node is pinned to an LTS line and takes its
patches and minors automatically. The line is Node 26 ("Lithium", Active
LTS since October 2026, supported into 2029); the interview said 24, but 26
had already become the current LTS, and starting on the newest line
postpones the first major move the longest. The read-only
token path (`[launch] git_token_file`, renamed `repo_token_file` in D48) is built in v1 so private repos
work; it stays empty if every experiment repo is public.

### D9. Admin: `jason`, starting with the Mac mini's key

`[admin] user = "jason"`. The agent reads the Mac mini's public key from
`~/.ssh/*.pub` when it writes `host.toml` in milestone 1; Jason adds other
devices' public keys in the same PR or later. Public keys only.

### D10. Reboot window: none while iterating; 04:00-05:00 once stable

Start with `[updates] reboot_window = ""` (stock bootc behavior: reboot when
an update lands). While the system is being built, fast feedback matters
more than avoiding a mid-day blip: a merge should reach the box within one
stock timer cycle, not the next morning. Before the switch to `:stable` the
window would be moot anyway, because local builds give the timer nothing
to pull.

The window drop-in is still built in milestone 3. Once things have
stabilized, Jason sets `reboot_window = "04:00-05:00"` America/New_York,
outside the 03:30 backup. How it works: the stock
`bootc-fetch-apply-updates.service` fetches, stages and reboots in one
step, so the drop-in moves its timer into the window (`OnCalendar` 04:00
with a randomized delay inside the hour), and downloads move into the
window too. Splitting "stage anytime" from "reboot in the window" would
need a second unit, which isn't worth it (Tenet 8).

### D11. GCP budget alert: $50/month

Expected spend is about $34/month: e2-medium ~$25, a 50 GB disk ~$5 and an
in-use static IPv4 ~$3.65. A $30 budget would fire its 100% alert every
month. $50 leaves room for egress and a resize to e2-standard-2. Thresholds
stay at 50% and 100%. Spec appendix updated.

### D12. Home front door: deferred

Plan of record for the move home: gantry replaces dsouza-server as the
front door; check whether the home IP is static, and add a DDNS updater if
it isn't. Nothing in v1 depends on this.

### D13. Go source lives in `launch/`; `.dockerignore` allows it too

The spec's layout places the binary at `files/usr/bin/launch`, but a
compiled binary shouldn't be committed. Instead the Go module lives in
`launch/` at the repo root, and a builder stage in the Containerfile
compiles it into `/usr/bin/launch`. `.dockerignore` stays default-deny but
allowlists `launch/` (Go sources only) and `host.toml` alongside `files/`,
since the build compiles the one and renders the other. The units and
scripts stay in `files/` exactly as the spec lays out.

## Milestone 1

### D14. Fedora 45 is the pin; the highest numeric tag isn't a release

quay.io/fedora/fedora-bootc publishes a `46` tag that is rawhide (same
digest as `:rawhide`); Bodhi's current releases are 43-45. The spec's
fedora-version-check ("find the highest numeric major version") would
have opened "Fedora 46 available" for a development branch. Spec edited:
the check takes the newest *released* major from Fedora's Bodhi API
(`state=current`) and confirms the bootc tag exists for it.

### D15. Sign before tagging, in the legacy signature format

`build.yml` pushes the immutable `sha-<short>` tag, signs that digest,
and only then moves `:<major>` and `:stable` to it (registry-side
`skopeo copy --preserve-digests`). That way the box can never see an
unsigned `:stable`. It's a small reorder of the spec's "push → sign".

cosign v3 defaults to the new Sigstore bundle format. The host verifies
with containers/image (`policy.json` plus `use-sigstore-attachments` in
`registries.d`), which only reads the legacy attached-signature format. So
CI signs with `--new-bundle-format=false --use-signing-config=false`, with
cosign pinned (v3.1.7 since 2026-12-23). Those flags are deprecated upstream. If a future
cosign drops them, either the host's containers/image will have gained
bundle support or we pin cosign. Milestone 4 shows the host refusing an
unsigned image either way.

### D16. The failure-issue job gets `issues: write`

The spec gives build.yml `contents: read`, `packages: write` and
`id-token: write`. Opening the `build-failed` issue needs `issues: write`,
so a separate `report` job holds only that permission and the build job
keeps exactly the spec's three. It runs only for main (push, schedule or
dispatch), not for pull requests, whose failures are already visible on
the PR. It also closes the issue on the next good build (Tenet 7).

### D17. Fingerprint inputs

The fingerprint hashes the sorted `rpm -qa` from the built image, the
image's own `/usr/share/gantry/host.toml`, and the git blobs of
`Containerfile`, `.dockerignore`, `files/` and `launch/`. `launch/` is
added because the binary is built from it (D13). The image's `host.toml`
copy already has `[[experiment]]` removed, so adding an experiment can't
change the fingerprint. `IMAGE_VERSION` (the date) is deliberately
excluded. The label is added by a FROM-only `podman build --label`, which
changes no layers.

### D18. gitleaks runs from its pinned container image

`ghcr.io/gitleaks/gitleaks:v8.30.1` runs over the full git history,
instead of `gitleaks-action`. It's the same scanner, but no third-party
action and no license key question. The image tag pins the version.

### D19. The SSH key's comment is neutral

The Mac mini key's comment was an email address. In the public repo it's
`jason@mac-mini`. Comments don't affect authentication.

## Milestone 2

### D20. Admin access: sysusers user, keys in /usr, passwordless sudo

`launch render-image` renders from `[admin]` at build time:
- `sysusers.d`: user `jason` with a fixed UID 1000, home `/var/home/jason`,
  a member of `wheel`, and a locked password. The fixed UID keeps file
  ownership stable across reinstalls and restores. The home directory
  comes from `tmpfiles.d`.
- `/usr/share/gantry/ssh/jason.keys`: root-owned and read-only, replaced
  with the image.
- `sshd_config.d/40-gantry.conf`: key-only, `AllowUsers jason`, and
  `AuthorizedKeysFile` pointing only at that file. It's numbered 40 so it
  wins over Fedora's `50-redhat.conf`, because sshd keeps the first value
  it reads for each keyword.
- `sudoers.d/gantry-admin`: `NOPASSWD`. The account has no password (keys
  are the only way in), so sudo can't ask for one. SSH access already
  requires an allowed source IP plus a key, which is the same posture as
  stock cloud images.

Also `/etc/hostname` and the `/etc/localtime` symlink, from `hostname`
and `timezone`.

### D21. Milestone 2 does admin access before the first install

The plan had users and sshd in milestone 3. But after
`bootc install to-existing-root`, only the image's own users and keys
work, so installing the milestone 1 image would have locked us out.
Admin access moved into milestone 2, ahead of the install, and the smoke
test now checks it in CI: `sshd -T` effective settings, `visudo -c`,
`systemd-sysusers` creating the user. Firewall, Caddy, journald and the
reboot window stay in milestone 3.

### D22. GHCR package visibility follows the repo

The spec said new packages start private and need setting to Public. Here
the package was public as soon as the first build pushed it: a package
published by a public repo's workflow, and linked to it by
`org.opencontainers.image.source`, inherits the repo's visibility. Spec
step changed to "confirm it's Public". An anonymous tag list and manifest
fetch both returned 200 on 2026-11-29.

### D23. jq in the image

`verify-host.sh` reads `bootc status --format=json`, and the alert path
(milestone 4) builds and parses GitHub API JSON with curl. jq is the
small standard tool for that, and fedora-bootc has no python3. Shell
string surgery on JSON would be the fragile alternative.

### D24. First install: published `:stable`, signatures not yet enforced

The VM is installed with `bootc install to-existing-root` from
`ghcr.io/jasonrdsouza/gantry:stable`, once this milestone is merged and
published. Iteration after that uses the spec's local-build flow
(`podman build` on the box, then `bootc switch --transport
containers-storage`). Signature enforcement stays off until the real switch
in milestone 4, which is the one Jason approves.

Found on the VM before installing:
- Fedora Cloud 45 on GCE did **not** grow the root partition. It was 9.9 GB
  of the 50 GB disk, which is too small for on-box image builds. It's
  grown online first with `growpart` and `btrfs filesystem resize`.
- The root is the btrfs subvolume `root` (`rootflags=subvol=root`).
  `/var`, `/home` and `/boot` are separate subvolumes.
- The appendix was updated: it enables `iam.googleapis.com`, scopes the
  budget to the project (`--filter-projects`), and passes the Mac mini's
  public key as `ssh-keys` metadata so the agent can reach the launchpad
  as `jason`.

### D25. GCP install keeps `--cleanup`, plus two post-boot steps

`bootc install to-existing-root --cleanup` is the upstream path for
installing alongside an existing OS, and it stays in the procedure. On
Fedora Cloud for GCE, `/var` and `/home` are separate btrfs subvolumes.
`fedora-bootc-destructive-cleanup` assumes the old `/var` is inside the
old root. It removes the old packages, then fails at the container prune.
It never deletes its flag file `/sysroot/etc/bootc-destructive-cleanup`,
so it would fail on every boot, and each failure becomes an alert.

After the first boot on GCP: delete that flag file, and delete the old
`var` and `home` subvolumes from the btrfs top level (`subvolid=5`).
Never delete the `boot` subvolume: GRUB loads the kernel from it. Done on
2026-12-02; it freed 2.9 GB, and a reboot showed 0 failed units. A home
install from the ISO goes onto a fresh disk and doesn't hit this. Worth
an upstream bootc issue.

## Milestone 3

### D26. The firewall zone ships as `public.xml` in /usr

firewalld reads the default zone name only from
`/etc/firewalld/firewalld.conf`, a shared /etc file we don't edit, and
falls back to `public`. So the rendered zone ships as
`/usr/lib/firewalld/zones/public.xml`, replacing the package's version
of that file in the image. It's still the spec's zone: target DROP, the
`public_ports` open to all, and SSH only as source-restricted rich rules.
Every build copies it after the package layer, so package updates can't
win. `firewall-offline-cmd --check-config` runs in CI, and `verify-host`
fails if anything appears in `/etc/firewalld/zones/`.

### D27. A private host status page: `<hostname>.<domain>`

The spec says names with no experiment get no site block. The one
exception is `dsouza-lab.lab.dsouza.io`, which answers "dsouza-lab ok"
behind the shared basic auth. Without any site, Caddy listens on nothing
until milestone 5, so certificates, the port-80 redirect, HSTS and the
401 can't be shown working. With it, they can, now and after every
update. It's private and returns a fixed string.

*Superseded by D52 in milestone 5c:* the page is now `ping.<domain>`,
public, answering `pong`.

### D28. Presets are applied at build to the units our preset file names

Package scriptlets apply presets only when a package is installed, which
happens before `files/` (and our preset file) are copied. So the image
build runs `systemctl preset` on exactly the units that
`40-gantry.preset` names, enabling or disabling each. The resulting
symlinks ship in the image and reach existing hosts through the /etc
merge. Every other unit keeps the base image's presets. (The first
version used `preset-all --preset-mode=enable-only`, which can't apply
a `disable` line; avahi needed one, see D29.)

### D29. Caddy serves HTTP/1.1 and HTTP/2 only; no mDNS or LLMNR

HTTP/3 runs over UDP 443, which neither the box's zone nor the cloud
firewall opens, so Caddy doesn't advertise it. systemd-resolved's mDNS
(5353) and LLMNR (5355) listened on every interface; a resolved drop-in
turns both off. The base image also runs avahi-daemon, a second mDNS
responder on 5353, which the preset file disables. With both changes
only 22, 80 and 443 listen. `verify-host` found the listeners on the
first install, and found avahi on the milestone 3 test build.

### D30. Admin conveniences: which, tmux, htop; heavier tools come from a container

fedora-bootc is minimal, and the host can't `dnf install` (`/usr` is the
image). Three small tools ship in the image for everyday use at the
shell: `which`, `htop`, and `tmux`, which keeps long-running commands
alive across a dropped SSH connection. Occasional heavy debugging tools
(`strace`, `perf`, ...) don't go in the image. They come from a
throwaway container (`podman run --rm -it ... fedora:45`), documented in
the README. The image stays small, and nothing installed for one session
outlives it.

### D31. Caddy: no admin API, and never `--environ`

Two problems surfaced when the milestone 3 image ran on the box.

- **`--environ` leaked the basic-auth hash.** Fedora's `caddy.service`
  runs `caddy run --environ`, which prints the whole environment,
  including `PRIVATE_AUTH_HASH`, to the journal at every start. Our drop-in
  copied that line, and the hash was written once per restart attempt.
  Journal lines are quoted in alert issues (milestone 4, a public repo) and
  archived nightly (milestone 6), so it would have spread further. Fixed:
  `ExecStart` has no `--environ`. The smoke test asserts that, and
  `verify-host` fails if any `*HASH=`/`*TOKEN=`/`*SECRET=`/`*PASSWORD=` line
  appears in the current boot's journal. It counts matches and never prints
  them. The exposed hash was rotated (2026-12-02), and so was the earlier one
  that a careless check printed. Rule for the agent: never read a secret
  file or a secret-loading unit's logs with anything that can print values.
- **The admin API couldn't bind, and shouldn't exist.** SELinux runs Caddy
  as `httpd_t`, which may bind only web ports, so the default
  `localhost:2019` admin endpoint was denied and Caddy crash-looped. Rather
  than add SELinux policy: `admin off`. On TCP loopback, every local
  process, including every experiment, could have used the admin API to
  reconfigure Caddy, for example to drop basic auth. Caddy's config changes
  only at image build or when `launch render` writes routes, and a restart
  (well under a second, certificates kept in `/var/lib/caddy`) covers both.
  `ExecReload` is cleared, so `launch` restarts Caddy instead.

### D32. The image owns /etc/subuid and /etc/subgid

Rootless podman (`gantry-sandbox`) needs subordinate ID ranges for the
admin. sysusers doesn't create them, so `jason` had none, and rootless
podman fell back to a single ID mapping that can't even unpack a normal
image. Both files come from the `setup` package, ship empty, and were
unchanged on the host. Like `/etc/hostname`, the image now owns their
whole contents, rendered from `[admin]`: `jason:524288:65536`, Fedora's
`useradd` default for the first user. Rootless podman keeps its image
cache in `~/.local/share/containers` (199 MB for one Fedora image), which
is added to `[drift] home_allow`.

Tested on the box: inside the sandbox, `root` maps to `jason` (uid 1000),
and uids 1-65536 map to 524288-589823, never to another real host user.
The sandbox has internet access, and it can reach the box's own services
through `host.containers.internal` (22 and 443 answered). That's no
escalation, since `jason` can reach them anyway. It means the sandbox
protects the host from the experiment, not the reverse.

### D33. Host conveniences are `gantry-*` scripts, not `launch` subcommands

`launch` stays the experiment tool. Host conveniences ship as small,
readable scripts:

- `gantry-debug`: a privileged, throwaway Fedora shell (`--privileged
  --pid=host --net=host`). It's root on the host with a different toolbox,
  and says so every time. The first version mounted host `/` "read-only"
  at `/host`. On the box, `/var` under it was writable (a submount), and in
  any case a privileged container with host PIDs can write anywhere
  through `/proc/1/root`. So the mount was dropped: host files are at
  `/proc/1/root`, read-write, and the banner says so. A protection that
  doesn't protect is worse than none.
- `gantry-sandbox`: a rootless, unprivileged, throwaway Fedora shell for
  one-off experiments, with `-p PORT` published on 127.0.0.1 only. It
  refuses to run as root.

Both use `quay.io/fedora/fedora:<VERSION_ID>`, so the userspace matches
the host's Fedora. The one experiment-scoped helper, `launch shell
<name>` (a shell inside an experiment's own systemd sandbox, via
`systemd-run` with the same properties), belongs in `launch` and comes in
milestone 5.

## Milestone 4

### D34. Caddy alerts too

The spec lists which units alert (updates, ostree-boot-complete,
launch-sync, launch@, builds, backup, drift check). Caddy isn't on the
list, but if Caddy is down, every site is down. So it gets
`OnFailure=alert@`. Caddy runs continuously, so "recovered" means
"started": an `ExecStartPost=` starts `recover@caddy.service`, which
makes no API call unless an alert is actually open.

### D35. The image-age alert checks for unapplied updates, not the image's age

The spec says to warn when the booted image is older than `[updates]
max_image_age_days`. But builds skip unchanged images (the fingerprint),
so a quiet week leaves the box correctly on an old image. That would be
a false alarm every quiet week. The failure worth catching is a newer
`:stable` the box isn't applying. So `gantry-update-check` (daily) fails
when the registry's `:stable` differs from the booted digest *and* was
published more than `max_image_age_days` ago. It's skipped while booted
from a local build. Spec and `host.toml` comment updated.

### D36. How alerts work

- **Code:** `alert@.service` and `recover@.service` run
  `/usr/libexec/gantry/alert`, about 150 lines of bash with curl and jq. It
  isn't part of `launch`, which stays the experiment tool (D33).
- **The token** comes in through `LoadCredential=`, and reaches curl as a
  config line on stdin. It's never in argv, the environment or a log.
- **One issue per unit,** found by its exact title (`[dsouza-lab] <unit>
  failed`) among open issues, and labelled `alert`. A repeat failure
  comments at most once per hour per unit: a per-unit timestamp lives
  under `/var/lib/gantry/alerts/last/`.
- **Recovery** closes the issue with a "Recovered" comment. A marker
  under `/var/lib/gantry/alerts/open/` means a frequently succeeding unit
  (launch-sync every 10 minutes) makes no API call unless an alert is open.
- **Offline queue:** if GitHub is unreachable, the operation is queued as
  JSON under `/var/lib/gantry/alerts/queue/`. Every alert run, and
  `gantry-alert-flush.timer` (every 15 minutes, skipped when the queue is
  empty), sends the queue oldest first before anything new, so an open
  can never overtake an older close.
- **Log tails** are the last 50 journal lines. They go through `redact`
  first, which blanks token-shaped, bcrypt-shaped and `NAME=value` secret
  lines (D31), and lines are capped at 300 characters.
- **`gantry-secrets-check`** runs at boot. It can't alert if the alert
  token itself is the missing secret. That case shows in `verify-host`,
  and after 26 hours, as a missing heartbeat.

### D37. Alert token expiry: 2027-03-03

The token placed on 2026-12-02 expires on 2027-03-03, about 90 days
later. The heartbeat reads the expiry from GitHub's
`github-authentication-token-expiration` response header and opens
`[dsouza-lab] alert token expires soon` 30 days ahead, around
2027-02-01. The next heartbeat after a new token is in place closes it.

### D38. Local builds are for testing, and can't be left behind

Testing a PR on the box uses the spec's bring-up flow: `podman build` on
the box, then `bootc switch --transport containers-storage
localhost/gantry:dev`. Nothing unmerged is published, and the previous
deployment stays as the rollback. Jason's condition (2026-12-03): fine,
as long as it's cleaned up and the box can't accidentally be left that
way.

- **Can't be left that way:** `gantry-update-check` (daily) fails while
  booted from anything but a registry. The resulting alert issue says how
  to switch back, and closes itself once the box is on `:stable` again.
  The milestone 6 drift check covers it as well.
- **Cleaned up:** after switching back, run `podman image rm
  localhost/gantry:dev`, `podman system prune -af --build`, and `rm -rf
  /var/tmp/gantry-src`. `verify-host` fails if those leftovers remain while
  booted from the registry, and warns (rather than fails) while booted
  from a local build mid-test.
  - Changed 2026-12-22: it was `prune -f`, which skips the paused steps
    of an interrupted build and every image they hold (`--build` removes
    them), and `verify-host` only looked for images named
    `localhost/gantry`. So a killed test build left 13 unnamed images
    and 14 paused steps unnoticed. Now any image in root's podman store
    fails it, except the plain Fedora image `gantry-debug` keeps.
    Nothing prunes on a timer: only a test build leaves images behind,
    and until the test ends they're a useful cache.
- **Signature enforcement (milestone 4b)** keeps allowing the
  `containers-storage` transport, so this flow keeps working. Only root on
  the box can use it, and root could change the policy anyway. The alert
  above is what keeps it honest.

### D39. Bash for thin glue, Go once a script holds state or logic

The host scripts started out as bash. They're mostly glue over native
tools, readable on the box, need no build step, and fedora-bootc has no
python. The rule since 2026-12-04:

- **Bash** for scripts under ~100 lines that keep no state of their own
  and mostly call other tools: `secrets-check`, `update-check`,
  `heartbeat`.
- **Go** once a script keeps state, does real logic on JSON or HTTP, or
  needs tests to be trustworthy. The toolchain and builder stage already
  exist, so this adds nothing to the image.

`alert` crossed that line: queue, markers, rate limits, ordering, and
two bugs that only the box caught. It's now `launch/cmd/gantry-alert`,
installed at the same path (`/usr/libexec/gantry/alert`), with the same
command-line interface and the same on-disk state, so units, the
heartbeat and the box's existing state carry over unchanged. Its tests
run against an in-memory fake of the GitHub API, which simulates the list
lag and outages. Disabling the remembered-number lookup (the #10 bug)
makes three of them fail. It's a separate binary from `launch`, which
stays the experiment tool (D33). The milestone 6 drift check will likely
start in Go for the same reasons.

### D40. Signing with a cosign key pair, because the box can't verify keyless signatures

The spec prefers keyless signing and names a key pair as the fallback
"if keyless verification isn't supported on the host's version". It
isn't supported. bootc verifies through containers/image (`policy.json`),
whose keyless (`fulcio`) option can only match a certificate's
`subjectEmail` (`prSigstoreSignedFulcio` in `policy_types.go`, and
`fulcio_cert.go` checks only `EmailAddresses`). A GitHub Actions
certificate identifies the workflow by a URI, with no email. An upstream
PR adding URI support for exactly this case (containers/image#2235,
"Accept URI for Sigstore Signed Images") was opened in January 2024,
never merged, and closed in the August 2025 monorepo move. `cosign verify
--certificate-identity` *does* handle such certificates, but bootc
doesn't use cosign.

So:
- **Keys:** Jason generated the pair (2026-12-03) with a password. The
  private key and password are the Actions secrets `COSIGN_PRIVATE_KEY` and
  `COSIGN_PASSWORD`, with a copy of both in his password manager. The
  public key ships in the image at `/usr/share/gantry/cosign.pub`.
- **CI** signs with `--key env://COSIGN_PRIVATE_KEY`, still in the legacy
  attachment format (D15), and no longer needs `id-token: write`. After
  publishing it verifies twice: with cosign, and with the box's own
  `policy.json` via `skopeo` (`scripts/ci/verify-signature.sh`). On every
  run, PRs included, it confirms that policy *rejects* `sha-60a645b`, an
  image signed keylessly before this change.
- **Revisit** if containers/image gains URI identities: going keyless
  again would be a `policy.json` and `build.yml` change.
  - Rechecked 2026-12-23, with cosign v3.1.7: still blocked. The limit is
    in containers/image, not cosign, so no cosign release can lift it.
    Upstream still matches only `subjectEmail`. The request is
    container-libs issue 34, and an open PR, 625, would match the
    workflow by a certificate field (`buildSignerURI`). It also has to
    be merged, released and in the box's bootc before gantry can use it.

**Rotating the key** (if it leaks, or periodically; the new one should be RSA-3072, D108). The box trusts only
the key in the image it's running, so the new key has to be trusted
before anything is signed with it:
1. Generate a new pair. Commit the new public key alongside the old one,
   and change the policy entry to `keyPaths: [old, new]`. CI signs this
   image with the old key, and the box takes it.
2. Switch the secrets to the new key. The next image is signed with the
   new one, which the box now accepts.
3. Remove the old public key from the policy and the image.

If the key leaks, use the same procedure, but fast. A stolen key alone
isn't enough to get an image onto the box: the attacker would also need
write access to the GHCR package.

### D41. The signature policy lives in /usr, rejects by default, and allows two exceptions

Fedora 45's containers-common keeps the default policy at
`/usr/share/containers/policy.json`, with no `/etc` copy. Lookup order is
`~/.config`, then `/etc/containers`, then `/usr/share/containers`. Ours
replaces that `/usr` file, as with firewalld (D26): it's immutable on the
box, and `verify-host` fails if an `/etc/containers/policy.json` ever
appears to shadow it. The `registries.d` entry enabling sigstore
attachments for our repo is a new file in
`/usr/share/containers/registries.d/`. The spec said `/etc`; spec
updated.

The policy:
- **`default: reject`.** `bootc --enforce-container-sigpolicy` requires
  a default that refuses unsigned images.
- **`ghcr.io/jasonrdsouza/gantry`:** `sigstoreSigned` with our key,
  `signedIdentity: matchRepository`. cosign signs the digest, and the box
  pulls by tag (`:stable`), so the identity has to match the repository,
  not the exact tag. Residual risk: someone with write access to the GHCR
  package could point `:stable` at an *older* signed image (a rollback).
  Signing tags wouldn't help, since every past `:stable` would carry the
  same identity. Accepted; it needs a compromised GitHub account.
- **`containers-storage`:** accept anything. Local builds for testing
  (D38) need it. Only root can use it, and the daily update check alerts
  while the box is on one.
- **`quay.io/fedora/fedora` and `quay.io/fedora/fedora-bootc` only:**
  accept anything. Image builds (`FROM`), `gantry-sandbox` and
  `gantry-debug` pull these, and Fedora doesn't sign them (no `.sig` tags
  in either repo, checked 2026-12-04), so there's no key to pin. Other
  repos under `quay.io/fedora/` are rejected. This isn't new trust: CI
  already builds every gantry image on an unverified
  `fedora-bootc:<major>` and signs the result. Our signature means "built
  by gantry's CI", not "the Fedora base is genuine", which holds for any
  Fedora-based OS. Pinning bases by digest was rejected: it would add a
  bump bot and delay Fedora's security fixes (Tenet 8). **Revisit** if
  Fedora starts signing these images: switch both to `sigstoreSigned`
  with Fedora's key.
- The Red Hat registry entries from Fedora's default policy are kept
  as-is. Everything else, docker.io included, is refused.

`signature-test.yml` (manual only) publishes a throwaway `:sigtest`
tag, signed or deliberately unsigned (a new digest each run), so the
box can be shown refusing an unsigned image on **upgrade**, not just on
switch.

### D42. Verify before publishing, not after

The first key-signed publish (#16's merge) moved `:stable` and *then*
failed its box-policy check. The failure was a CI credentials problem,
not the signature, but it showed an ordering weakness. If signing ever
broke in a way cosign accepts but the box's policy refuses (a cosign
update changing the signature format, say), CI would already have
published an image the enforcing box rejects. The box would sit on its
old image, and we'd only hear about it from the 7-day update check.

`build.yml` now pushes the immutable `sha-` tag, signs that digest,
verifies **the digest** with cosign and with an anonymous pull under the
box's own policy, and only then moves `:<major>` and `:stable`, checking
afterwards that `:stable` resolves to exactly the verified digest. A
failure leaves `:stable` where it was and opens `build failed on main`.
The policy pull is anonymous (`--src-no-creds`), like the box's. That
also avoids the root-owned `auth.json` left by `sudo podman login`,
which caused the original failure.

### D43. Merges don't close issues; recovery does

GitHub's "auto-close issues with merged linked pull requests" setting is
**off** (Jason, 2026-12-04). It turned out to matter when #18's
description said "closes #17": merging it closed the `build failed on
main` issue before the build ran, so the alert system's own close path,
with its "Recovered: <run>" comment, never ran. Every issue this repo
produces should close on the system's state, not on a merge: a unit
succeeding, a build passing, the heartbeat resuming, and later, the box
running the new Fedora. Belt and braces: PR text never uses closing
keywords next to alert issue numbers.

Acceptance evidence is collected in `docs/acceptance.md` as milestones
land, so milestone 8 re-checks it rather than reconstructing it.

## Milestone 5

### D44. The `launch.toml` schema

The spec's starting fields, with the details it left to the agent:

- **`name`**: moved to host.toml's `[[experiment]]` entry (D60), with
  the same rules: lowercase letters, digits and hyphens, starting with a
  letter, at most 24 characters. It becomes the hostname label, the unit
  `launch@<name>` and the dynamic user `launch-<name>`, and user names are
  limited to 31 characters. It must be unique on the box and can't be
  `ping`, Caddy's own site (D52).
- **`build`**: optional (a static site may need none), run with
  `/usr/bin/sh -c` in the release directory. It may span several lines.
- **`run`** or **`static`**, exactly one. `run` is a single line, run
  with `/usr/bin/sh -c` so `./bin/app --flag` works. `static` is a clean
  path inside the experiment's folder, served by Caddy with an
  `index.html` fallback for single-page apps.
- **`health`** (new): the path checked after a deploy, default
  `/healthz`. It must return 2xx within 30 seconds, or the deploy is
  rolled back. Static experiments have no health check. It's a field
  rather than a fixed path so an app that can't serve `/healthz` can name
  another path, rather than skipping the check.
- **`env`**: non-secret variables. Names that launch or systemd set
  (`PORT`, `HOST`, `HOME`, `PATH`, `STATE_DIRECTORY`, ...) are refused, as
  are names that look like secrets (`*_TOKEN`, `*SECRET`, `*PASSWORD`,
  `*API_KEY`, ...): those belong in `secrets`, so the value stays out of
  git.
- **`secrets`**: file names under `/etc/gantry/secrets/<name>/`, passed
  with `LoadCredential=`, so the experiment reads
  `$CREDENTIALS_DIRECTORY/<secret>` and the value never enters its
  environment.
- **`backup`**: kept for milestone 6.
- **`public`** is refused with a pointer to `host.toml`: a commit to an
  experiment can't make itself public.

Unknown keys are errors, as in `host.toml`. `launch validate-manifest
<dir>` runs the same check by hand.

### D45. Experiment ports: 10000–10999, recorded, and enforced

Each experiment gets the lowest free port from 10000 upward, and keeps
it across syncs (recorded in `/var/cache/launch`). The range is above
1024 because experiments have no capabilities, below Linux's ephemeral
range (32768+), and clear of the ports common tools default to. If the
cache is lost, ports may be reassigned; that's harmless because routes
and units are rendered from the same allocation. Ports something else
already uses are skipped.

The unit sets `PORT` and `HOST=127.0.0.1` (a hint many frameworks
read), and `SocketBindAllow=tcp:<port>` plus `SocketBindDeny=any`, so an
experiment can listen on its own port and nothing else. Binding to
0.0.0.0 on that port is still possible; the firewall drops it from
outside, and verify-host flags any non-loopback listener.

### D46. Where launch's rendered files live

- **Unit drop-ins:**
  `/run/systemd/system/launch@<name>.service.d/50-launch.conf`, holding
  the command, port, env, secrets and limits. `/run` is wiped at boot, and
  launch-sync rewrites the drop-ins on every run, including the first
  one after boot. So nothing is written to `/etc`, nothing can drift
  there, and a removed experiment leaves no stale unit config. The
  sandbox itself is the same for every experiment, so it lives in the
  image's `launch@.service` template, where CI checks it.
- **Caddy sites:** `/var/cache/launch/caddy/<name>.caddy`, imported by the
  image's Caddyfile with a glob. A glob that matches nothing is fine, so
  Caddy starts before the first sync.
- **Clones, releases, ports, deployed hashes, pins:** `/var/cache/launch/`,
  regenerable (the spec's state split). Clones and launch's records are
  hidden from experiments (`InaccessiblePaths=`).

Routes change only when experiments are added, removed or change
exposure, and then launch-sync restarts Caddy (a second or two for every
site). A reload would need the admin API, which stays off (D31).

The shared header snippet now also sends `X-Content-Type-Options`,
`Referrer-Policy` and `X-Frame-Options: SAMEORIGIN` and drops `Server`
(spec: "public hardening"). It applies to every site, private ones
included, since there's no reason to treat them differently.

### D47. A small SELinux module so Caddy can read launch's files

Caddy runs confined as `httpd_t`. Tested on the box (2026-12-06):
`httpd_t` can't read files labeled `var_t`, the default under
`/var/cache`, so it couldn't read rendered routes or serve static
releases. (`httpd_can_network_connect` is already on, so proxying to
loopback ports works.)

The fix is a two-rule CIL module,
`files/usr/share/selinux/packages/gantry/gantry.cil`, installed at build
with `semodule -n -i`. It labels `/var/cache/launch/caddy` as
`httpd_config_t` (Caddy's config type) and `/var/cache/launch/releases`
as `usr_t`, and nothing else. Releases were first labeled
`httpd_sys_content_t`, and a box test showed systemd (`init_t`) then
can't follow the `current` symlink to start an experiment
(`status=200/CHDIR`). `usr_t`, the label of read-only content in `/usr`,
is readable by both Caddy and systemd, and fits what a release is:
read-only code. Tested on the box with both labels (2026-12-06): a
sandboxed experiment and a static site both served through Caddy with
real certificates, and no denials. Fedora bootc keeps the policy
store in `/etc/selinux` (`store-root`), so the module ships like any
`/etc` default and updates with the image. New files inherit their
directory's label. A release moved in from elsewhere keeps its old
label, so launch-sync runs `restorecon -R` on it after the move.

Alternatives rejected:
- Rendering routes into `/etc/caddy/Caddyfile.d`, which already has the
  right label, writes to `/etc` and would trip the drift check.
- Disabling SELinux for Caddy, or `setenforce 0`, removes a real layer.
- `semanage fcontext` needs the Python tooling in the image.

### D48. The private-repo token is `launch-repo-token`

`[launch] git_token_file` is renamed `repo_token_file`, and the file is
`/etc/gantry/secrets/launch-repo-token` (root:root 0600). The name says
who uses it (launch) and for what (reading repos), the same pattern as
`alert-token`, which writes alert issues. It's a fine-grained token with
Contents: read-only on the private experiment repos (moonshots is
private) and nothing else. Only launch-sync's `git fetch` uses it, never
a build or an experiment.

### D49. Sync behaviour, decided before it's built

- **`launch add` and `rm` open a PR.** `main` requires a PR (the
  ruleset), so they commit to a branch `launch/add-<name>` (or
  `launch/rm-<name>`) and run `gh pr create --fill` with auto-merge on.
  Once CI validates `host.toml`, the PR merges itself, and the box picks
  it up within one sync. Experiment-only changes don't change the image
  fingerprint, so nothing is published and nothing reboots.
- **Fetch failures alert after 3 in a row** (about 30 minutes), so short
  GitHub outages don't open and close issues all day. An invalid
  `host.toml`, a failed build or a failed health check alerts at once.
- **Crash-loop recovery means healthy at a sync.** A long-running unit
  has no "success" event, and every restart of a crash-looping app is a
  start. `launch@` alerts through `OnFailure=`, which fires on every
  failed start, not only when the start limit is hit (seen on the box:
  #21). The alert's hourly limit keeps that to one issue and at most one
  comment an hour. launch-sync closes the issue (`gantry-alert
  resolve`) once the experiment is active and its health check passes
  (and, since D57, it has run 10 minutes without a restart).
  It also clears the failed state, so an experiment that hit the start
  limit is retried on each sync.

### D50. How launch-sync builds, deploys and reports

- **Root, with a sandbox for everything it starts.** launch-sync manages
  units, Caddy and file ownership, so it runs as root (with
  `ProtectSystem=strict`, writable only in `/var/cache`, the alert state
  and `/run/systemd/system`). Builds and experiments never run as root.
- **host.toml comes from the OS repo, which is `[alerts] repo`.** The spec
  defines the OS repo as where alerts go, so no new key is needed.
- **The private-repo token reaches git through a credential helper** that
  `cat`s the file, and only when GitHub asks for credentials. It's never
  in argv, the environment or a git config, and builds never see it. Git
  runs with no user or system config and never prompts.
- **One clone per repo, no working copy kept.** Partial clones
  (`--filter=blob:none`), shared by every experiment from that repo. A
  build does a sparse checkout of just that folder (one batched blob
  fetch), then `git archive` copies the folder's tree into the build
  directory, without `.git`.
- **Builds run as the experiment's dynamic user** in a transient unit,
  `launch-build-<name>.service`, with the same sandbox as the run unit.
  Its one writable path is `CacheDirectory=launch-build/<name>` (the
  source, plus Go and npm caches kept between builds). launch-sync
  exports the folder to a root-owned, world-readable staging directory,
  and the build unit copies it into its own directory as its first step.
  So every file there belongs to the build user from the start, and root
  never writes into it. The first version had root write the source
  there and relied on systemd's recursive chown to hand it over. On the
  box that chown failed with "Permission denied" (`status=239`), so it
  was dropped. `GOTOOLCHAIN=local` means Go never downloads a
  toolchain; only the image's Go is used.
- **Build limits are fixed: 2G memory, 200% CPU, 20 minutes.** Compilers
  need more memory than most experiments use at runtime, so the
  experiment's `memory_max` doesn't apply to its build.
- **Releases are root-owned and read-only.** After a good build the
  source directory is moved to `releases/<name>/<release>`, chowned to
  root with group and other write removed, and relabeled (`restorecon`,
  D47). A running experiment can't change its own code.
- **Release names are `<tree hash>-<toolchains hash>`.** A Go or Node
  bump changes every name, so every experiment rebuilds without extra
  bookkeeping. A pinned (rolled-back) release is rebuilt from its
  recorded commit.
- **A release that fails its health check, or fails to build, isn't
  retried** until the folder (or the toolchains) change, or `launch
  rebuild` is run. Otherwise each sync would redeploy it, fail and roll
  back again, or spend a build's CPU every 10 minutes (seen on the box: a
  broken build ran on every sync).
- **Each experiment's problems go in one issue,** `[<host>] launch: <name>
  can't deploy`: an invalid `launch.toml`, a duplicate name, a missing
  branch or path, or a failed health check. A problem without a usable
  name is filed under its source. Whatever was running keeps running.
  launch-sync remembers which of these issues it has open and resolves
  any that a run doesn't report again, so an issue closes whether the
  problem was fixed or the entry was removed. Build failures (the build
  unit) and crash loops (`launch@<name>`) have their own issues through
  the usual unit alert path.
- **Manual commands go through the unit.** `sudo launch sync` starts
  `launch-sync.service` and prints that run's log, so a manual sync has
  the same sandbox and alerts as a timer sync. `rebuild` and `rollback`
  record their request under the launch lock, then run a sync.
- **`launch sync --run --ref <branch>`** reads `host.toml` from another
  branch of the OS repo. It exists for box tests with experiments that
  shouldn't be on `main`. The timer always uses `main`.
- **The sync timer starts 15 seconds after the timer itself starts**
  (`OnActiveSec`), and the rendered drop-in only adds the interval. The
  first version's drop-in began with an empty `OnUnitInactiveSec=` to
  replace a default. In systemd, an empty assignment resets every timer
  setting, so it also removed the boot trigger. The timer was left with
  only an interval, which counts from a run that never happened, so it
  never fired. Found on the box: experiments would not have started after
  a reboot.

### D51. Alert processes take a lock

Found during the 5b box test. A sync's `alert open` and a build's
`recover@` hook ran at the same moment, and both flushed the offline
queue. Both sent the same queued entry, and the second then failed to
remove it, which lost the `open`. The alert tool now takes an exclusive
`flock` on `/var/lib/gantry/alerts/lock` for every open, resolve and
flush. Resolving with nothing open still skips the lock and the API.
`TestConcurrentFlushesSendEachEntryOnce` runs four flushes at once
against a shared queue; it fails without the lock.

### D52. Caddy's own site is `ping.<domain>`, public, answering `pong`

D27's `<hostname>.<domain>` was a placeholder name, and an odd one. A
site Caddy serves itself is still worth keeping: it shows certificates,
the port-80 redirect and the security headers working even when launch
is broken or nothing is deployed. So it's now `ping.<domain>`, which
answers `pong`. It's public because a fixed `pong` reveals nothing, and
an outside uptime checker can use it. The basic-auth check moves to the
private `status` experiment (D54). `ping` is reserved: no experiment
can take the name. The hostname is no longer reserved.

### D53. `/run/gantry/status.json`: one status file for people and pages

The status page needs facts an experiment's sandbox rightly hides:
uptime, the booted image, every experiment's state and health. Rather
than loosen the sandbox for one experiment, the OS publishes them:

- **launch-sync writes the whole file** at the end of every run. It holds
  the hostname, image version (`IMAGE_VERSION`), boot time, the last
  sync's time and result, and for each experiment its URL, access,
  source, release, commit, pin, port, unit state, health, and this run's
  problem, if any.
- **launch-status.timer refreshes the live parts every minute** (`launch
  status-refresh`): uptime, unit states and health checks. It skips while
  a sync holds the launch lock, since the sync rewrites the file when it
  finishes. It doesn't alert: failures already alert through their own
  units, and the file says when it was last refreshed.
- **World-readable, in `/run`.** `/run/gantry` (tmpfiles, 0755) and the
  file (0644). Nothing in it is secret: names, sources, ports and states
  that any local process could already learn. It's rewritten within a
  minute of boot, so `/run` is the right place; it isn't a record.
- **`launch ls` prints it,** so it needs no sudo and works as `ssh box
  launch ls`, and `launch ls --json` prints the file. The status
  experiment renders the same file. One source, two views.

### D54. Experiments can live in this repo; `status` is the test experiment

The spec put a `hello` experiment in moonshots as the working example
and end-to-end test. Some experiments are about the box itself, so they
belong next to it, in `experiments/<name>/` here. The first is `status`,
the box's status page (`status.<domain>`, private), which renders
D53's file. It replaces `hello`: it goes through the same fetch, build,
deploy and health-check path as any experiment, and it keeps running
afterwards as a canary.

- This repo is public, so fetching it needs no token. The private-repo
  path is shown by the 5b test and by every real moonshot.
- Experiments here have no CI of their own (spec: no per-app CI). The
  box's build is the check, and a failed build opens an issue. Their
  files aren't in the image, so changing one never publishes or reboots.
- The acceptance tests break it on purpose (crash loop, failed build),
  so the page is down while they run.

### D55. How `launch add`, `rm`, `ls`, `logs` and `shell` work

- **`add` and `rm` edit `host.toml` as it is on `origin/main`,** in a
  temporary git worktree on a new `launch/add-<name>` or
  `launch/rm-<name>` branch. They commit, push, open the PR and turn on
  auto-merge (D49). The PR's title is short (`launch add status
  (private)`, `launch rm status`); its body says where the experiment
  comes from, its URL, when the box applies it, how to undo it and, for
  `add`, the new entry. The commit message is the same text. The checkout they run in
  is never touched, so uncommitted work there doesn't matter. The edit
  is textual: comments and layout stay as written, and the result is
  parsed and validated before it's committed.
- **`rm <name>` removes the entry with that name** (D60; it first matched
  folder names, which could be ambiguous). Comment lines directly above
  the entry go with it.
- **`logs` wraps `journalctl`** for `launch@<name>` (or
  `launch-build-<name>` with `--build`), across boots, with extra
  options passed through. No sudo: the admin is in `wheel`, which can
  read the system journal.
- **`shell` reads the experiment's real unit files** (the `launch@`
  template and its rendered drop-in) and passes every `[Service]`
  setting to `systemd-run --pty`, except those about running the app
  (`ExecStart`, `Restart`, ...). The unit files stay the only list of
  sandbox settings, so the shell can't drift from what the experiment
  gets.

### D56. The package layer also clears kernel-update leftovers

On 2026-12-07 Fedora shipped kernel 7.3.8, and `dnf -y upgrade` in the
package layer updated the base image's kernel. The kernel's scriptlets
left `symvers-*.xz` in `/boot` and a directory in `/var/lib/rpm-state`.
bootc ignores both (it boots the kernel and initramfs from
`/usr/lib/modules/<version>/`), but `bootc container lint
--fatal-warnings` rejects them, so the build on main failed and nothing
was published (#28). The layer now removes `/boot/*` and
`/var/lib/rpm-state` along with dnf's other leftovers. Keeping the
upgrade is still right: it's how kernel fixes reach the box between
base image rebuilds.

### D57. A crash loop counts as recovered after 10 stable minutes

D49 said a crash-looping experiment has recovered when it's active and
healthy at a sync. On the box, that closed the issue too early. The
sync found the unit failed (start limit hit), restarted it, and its
health check passed in the seconds before the next crash. So the issue
closed, and the next crash opened a new one: a slow crash loop would
have opened and closed an issue every sync. launch-sync now resolves
`launch@<name>`'s issue only when the unit is healthy *and* has been
active for at least 10 minutes without a restart (systemd's
`ActiveEnterTimestamp`, which every restart resets, including
`Restart=on-failure`'s). A fixed experiment's issue therefore closes one
or two syncs after the fix deploys, not at once.

### D58. Moving past a failed build closes its issue

A failed build's issue (`launch-build-<name>.service`) closed only
through the build unit's `OnSuccess=`, so only when a later build
succeeded. On the box, reverting the broken commit returned the folder
to a release that was already built: nothing built, and the issue would
have stayed open forever. launch-sync now resolves that issue itself
when the folder's release differs from the failed one and needs no
build.

## Milestone 6

### D59. The drift check also covers runtime security changes, from one shared library

The spec let runtime-only changes go because the next update reboot
undoes them. For most that's fine, but some weaken security until then,
and the next reboot can be a week away (longer with a pinned image).
`verify-host.sh` reads permanent config and runs only when someone
starts it, so it misses them too. The drift check gains seven checks and
one extension, all still read-only:

- **Live firewall (7).** firewalld's runtime zones and policies must
  match the permanent ones, and nftables must hold no table firewalld
  doesn't own (`nft` rules bypass firewalld). `firewall-cmd --add-port`
  without `--permanent` opens a real hole until a reload. If testing
  turns up a legitimate extra table (for example podman's netavark during
  a build), it is named in the script with the reason.
- **Effective sshd config (8).** Keys already live in `/usr`, and sshd
  reads only that file, so a key can't be added without changing sshd's
  config. sshd uses the first value it reads, so a `30-*.conf` drop-in
  beats our `40-gantry.conf`. Check 1 sees the new file, but `sshd -T`
  checks the outcome, whatever route led to it.
- **Accounts and privilege (9).** sysusers rewrites `/etc/passwd`,
  `group` and `shadow` at boot, so check 1 would flag them every day and
  they'd end up allowlisted, which would hide a new user, a new `wheel`
  member or a password. They're excluded from check 1 and checked by
  content instead: the expected users only, UID 0 only for root, `wheel`
  only the admin, every password locked (keys only, D20).
- **SELinux (10).** `setenforce 0` is runtime-only, like the firewall,
  and removes the experiments' confinement. Enforcing, default booleans,
  and only the image's modules (D47).
- **Read-only `/usr` (11).** `bootc usr-overlay` makes `/usr` writable
  until reboot, so `sshd` or `launch` could be replaced in place.
- **Listeners (12).** The firewall blocks other ports, but a new
  non-loopback listener means something is running that shouldn't be.
- **setuid/setgid outside `/usr` (13).** A classic way to keep root, and
  none should exist.
- **Signature enforcement (extends 2).** The box must still verify
  images (`containerPolicy`, D40/D41).

Left out on purpose (Tenet 8): process allowlists and file-integrity
scanners (`/usr` is the image, and checks 11 and 13 cover the rest),
login alerting (the firewall limits SSH to known sources), and `sysctl`
comparison (noisy, and the values that matter are kernel defaults).

**One library, two callers.** Most of these checks already exist in
`verify-host.sh`. Copying them into the drift check would let the two
drift apart, so they move into `/usr/libexec/gantry/checks.sh`: one bash
function per check, each printing `ok` or `FAIL` lines, in bash because
each is a few read-only commands (D39). The daily drift-check.service
runs it. `verify-host.sh` sources the copy in the booted image rather
than the repo's, so it checks the box against that image's expectations,
and adds only the checks that make sense right after a change, such as
services having started.

The fix for any finding is the usual one: undo it (`firewall-cmd
--reload`, `setenforce 1`, a reboot) or put it in git. Never allowlist it
on the box.

### D60. An experiment's name lives in host.toml

D44 put `name` in the experiment's `launch.toml`, but host.toml held no
names. `launch rm` runs on the laptop and edits only host.toml, so it had
to guess the name from the folder (`experiments/status` → `status`),
which breaks when a folder and its name differ and is ambiguous when two
folders share a last element. Reading host.toml didn't tell you what was
running, or under what names.

The name now lives only on the `[[experiment]]` entry, and `launch.toml`
rejects a `name` key with a pointer here:

```toml
[[experiment]]
name = "status"
repo = "github.com/jasonrdsouza/gantry"
path = "experiments/status"
public = false
```

- **It's the host's decision, like `public`.** The name sets the
  subdomain, the unit, the sandbox user and the data directory: how this
  box runs the experiment, not how to build it. An experiment repo can
  no longer take a name another experiment has.
- **One copy, not two.** Keeping it in both files would need a rule for
  when they disagree.
- **Checked where host.toml is checked.** `launch validate host.toml`
  (CI on every push, and the box before applying) enforces the rules and
  uniqueness, so a clash is caught at the PR, not at sync. Sync no longer
  needs its own name check, and a problem with an experiment (an
  unreadable repo, an invalid `launch.toml`) is reported under its name
  instead of under its source.
- **One folder, several branches.** host.toml may list the same folder
  from different branches under different names (`weather` and
  `weather-beta`); only the same folder from the same branch twice is
  refused.
- **`launch add` writes it,** defaulting to the folder's name (or the
  repo's, at a repo's root); `--name` overrides it. **`launch rm <name>`**
  matches it exactly.

Renaming is a host.toml edit and, as before, moves the experiment to a
new data directory. A release built from a commit older than this change
has `name` in its `launch.toml` and no longer parses, so a rollback past
it fails loudly instead of deploying. No experiment was deployed when
this landed, so nothing needed migrating.

### D61. The status page: what it shows, and where each figure comes from

The `status` experiment is the box's dashboard, read mostly on a phone.
Its job is "is everything OK?" first, details second.

**Contents,** top to bottom: a verdict (problems in red, warnings in
amber, each linking to its section), host meters (disk, memory, load),
host facts (image and age, staged update, rollback image, Fedora,
kernel), open alerts, one card per experiment (health, access, deployed
commit and when, restarts, memory against its limit, the problem and the
command to run), and recent activity. An experiment's open alert is
shown on its card and counted once, not twice.

**Still sandboxed.** The page reads only `/run/gantry/status.json`, so
every new figure is published by launch (D53), not fetched by the
experiment:

- **Every minute** (`launch-status`, still read-only apart from
  `/run/gantry`): load, CPUs, memory and kernel from `/proc`; disk from
  `statfs` on `/var`; image build time, staged and rollback images from
  `bootc status` (0.3 s, and it works inside the unit's sandbox); each
  experiment's memory, limit, restarts and start time from `systemctl
  show`; open alerts from the alert tool's `open/` directory (one file
  per issue, holding its number; its mtime is when it opened).
- **Every sync** (`launch-sync`): commit links, deploy times (the
  `current` symlink's mtime) and the activity feed.

**The activity feed** is a capped file, `activity.json` in launch's state
directory: the newest 50 events, of which the status file carries 20.
launch-sync records deploys, failed builds, failed health checks with
their rollback, removals and `launch rollback`; and, on its first run in
each boot (a new kernel boot ID), the boot, or an update when the image
changed. It isn't a log (the journal is); it's a summary for people, and
losing it (a wiped cache) loses history, never a decision. D91 adds
built-in runs and commit links.

**Judgement in Go, layout in HTML.** Thresholds and what counts as a
problem are in `view()`, tested; the template only lays it out.
Thresholds: disk and memory warn at 80% and are problems at 90%; load
warns at 1 per CPU and is a problem at 2; the image is a problem past
`max_image_age_days` (the same limit `gantry-update-check` alerts on);
a status file over 3 minutes old is a warning.

**Design.** Cards rather than tables, so it fits a phone; color only for
meaning (green OK, amber look at it, red down or failing, grey neutral);
light and dark follow the system; no JavaScript, no graphs. Graphs need
stored time series, which is a monitoring stack (Tenet 1); the current
snapshot plus the journal is enough.

**Experiment state in its own directory.** launch's own files
(`ports.json`, `problems.json`, `activity.json`, the last good host.toml,
counters, the lock) used to share `state/` with each experiment's
`<name>.json`, so an experiment named `ports` would have shared the port
map's file: each save clobbering the other, and the experiment invisible
to removal. Rather than reserve names, each experiment's files (its state
and flags like `<name>.rebuild`) now live in `state/experiments/`, so no
name can collide. launch doesn't convert the old layout: `status` was the
only experiment deployed, so its one state file was moved by hand once.

### D62. Backups are `launch backup` in Go, uploading with net/http; the logs archive is gzipped too

The spec describes the backup as a shell pipeline: `tar | age`, then
`curl` to the Cloud Storage JSON API (D5). It's built as a launch
subcommand instead, run by `backup.service` as `launch backup --run`
(`sudo launch backup` runs it now and shows the log).

**Why Go (D39: Go once a script holds logic or state).** The backup
isn't one pipeline. It finds the running experiments and stops them
(D63), holds launch's lock so launch-sync can't restart or swap them
meanwhile, starts them again the moment tar has read everything (even
when tar fails or the unit is stopped), skips dangling data symlinks
left by removed experiments, and remembers which journal files are
already uploaded. Each of those is a branch a shell script
would get wrong quietly; in launch they're unit-tested with a fake host.

**Still tar and age.** The archive is made by the real `tar` and `age`,
piped together, so a restore needs nothing but those two.

**net/http instead of curl.** D5's choice was the plain JSON API with a
metadata-server token, no Google SDK or CLI; that stands. Inside a Go
program, shelling out to curl would add a process and turn HTTP errors
into exit codes. Two requests do it: the token, then a single-request
upload (`uploadType=media`, needing only `storage.objects.create`). The
upload sets `ifGenerationMatch=0`, so it never overwrites, and a retry
after a lost reply (an object already there) counts as done. Network
errors, 429 and 5xx are retried twice; a 403 isn't, and its message
(which permission is missing) goes into the alert.

**Object names** carry the UTC time, not just the date
(`gantry-20261209-033000.tar.gz.age`), so a manual run never collides
with the night's.

**The logs archive is gzipped** (`logs/gantry-logs-<time>.tar.gz.age`,
not the spec's `.tar.age`). journald preallocates its files, so even a
quiet night's closed files are mostly empty space, and the contents
compress about 4x (measured on the box: 64 MB to 16 MB). The first
archive, 192 MB uncompressed, is the whole journal so far; later ones
hold only the files closed since.

**Which journal files are closed:** archived ones (`<name>@<ids>.journal`)
and ones journald set aside after an unclean shutdown (`.journal~`).
After `journalctl --rotate`, neither is ever written again. The names
already uploaded are kept in `/var/lib/gantry/backup/logs-sent`, one a
line, and pruned to the files still on disk. Losing the list costs one
large archive that repeats old files, never a missing one.

**credentials_file** (the home box, D5) isn't built; if it's set, the
backup fails with a message saying so rather than silently skipping.

### D63. No backup commands: experiments are stopped for the tar

The spec had an optional `backup` command in `launch.toml`, run before
the nightly tar to write a consistent snapshot (`sqlite3 .backup`), so an
experiment could keep running. It's dropped; every running experiment is
stopped while tar reads its data and started again straight after.

**What a command would buy:** a few seconds of uptime at 03:30. On this
box tar takes under a second (it grows with the data: about 10-30 s per
GB), and nobody uses personal apps at that hour.

**Who'd need it:** apps that record continuously (a sensor logger, an
MQTT broker) and would miss readings, though most devices retry; apps
with slow starts or long-lived connections, where a nightly restart is
wasteful but harmless; and large data, where tar takes minutes, which
needs incremental backups rather than a snapshot hook anyway (spec:
Backups > Size).

**What it costs:** a manifest field to document, a code path (a command
run in the experiment's sandbox, with a fallback to stopping), and a
restore that has to know which file is the clean copy. A stop is always
consistent; a snapshot command is only as good as its author, and a wrong
one makes backups that look fine and don't restore (Tenet 8).

A `launch.toml` that sets `backup` fails validation with a pointer to
this entry, rather than being silently ignored. If an always-recording
experiment ever needs it, the hook comes back with that experiment as
its test.

### D64. The package step mounts tmpfs on /run and /tmp instead of deleting what scriptlets leave there

`bootc container lint` rejects any content in `/run` or `/tmp` in the
image. Package scriptlets sometimes create directories there: `/run/dnf`
always, and `/run/samba` since samba-common 4.25.2, which broke the build
on 2026-12-09 (#47) with no change on our side. The fix then was another
path on the cleanup `rm -rf`; the next package to do it would break the
build again, at a random time.

Instead the package step runs with `--mount=type=tmpfs,target=/run` and
`--mount=type=tmpfs,target=/tmp` (a standard BuildKit/buildah flag on
`RUN`, no new tool). Whatever scriptlets write there goes to a tmpfs that
disappears with the step. This mirrors the host, where both are empty
tmpfs at every boot, so nothing written there at build time could ever
be seen at runtime; anything a package needs there it recreates from its
own tmpfiles.d entry (samba ships `d /run/samba`).

`/var` keeps its explicit cleanup on purpose: content there ships at first
install and then never updates, so a package leaving something in `/var`
is worth a failed check, not a silent mount.

**Amended by D81:** the `/tmp` mount is gone. It broke the kernel's
initramfs, and `/tmp` is emptied after the step instead.

### D65. How the drift checks decide what's expected

D59 set out the 13 checks. Running them against the real box decided how
each one tells "from the image" apart from "done on the box":

- **One owner per area.** Check 1 (`ostree admin config-diff`) leaves
  the account files to 9, `/etc/systemd` to 5 and `/etc/selinux` to 10,
  so a change is reported once, by the check that explains it best.
- **Two kinds of allowlist.** Host decisions stay in `host.toml [drift]`
  (secrets, machine-id, SSH host keys, the admin's dotfiles), rendered at
  build into `/usr/share/gantry/drift.conf` as plain `key value` lines so
  the shell never parses TOML. Facts about the image itself sit in
  `checks.sh` with their reason: the installer's `fstab`, `locale.conf`
  and `vconsole.conf`; systemd's and rpm-ostree's stamp files; the CA
  bundle `update-ca-trust` regenerates at boot; openssh's host-key
  migration stamp in `/var/lib`; launch's build cache (transient units
  declare it, not unit files); Fedora's `/root/buildinfo`.
- **SELinux compares sources, not the compiled policy.** ostree rebuilds
  `/etc/selinux/targeted/policy/policy.*` (and `active/policy.kern`,
  `commit_num`) at every deploy from the merged module store and
  booleans, so those always differ from the image's copy. The sources
  (`active/modules/`, `booleans.local`, `config`) are what's compared:
  `semodule -i` or `setsebool -P` changes them. `semanage` isn't in the
  image, and a runtime-only `setsebool` (no `-P`) isn't caught: it needs
  root, and the next reboot undoes it.
- **Runtime units are the ones in `/run/systemd/system`.** `systemctl
  list-unit-files` reports bootc's generator units as "enabled-runtime",
  which is normal. A `systemctl enable --runtime` or a unit file dropped
  in `/run/systemd/system` is what's flagged; launch's rendered drop-in
  directories there are expected.
- **Kernel arguments** are the installer's keys (`BOOT_IMAGE`, `root`,
  `rootflags`, `rw`, `boot`, `ostree`, `console`) plus anything in the
  image's `kargs.d` (none so far).
- **Firewall runtime vs permanent** ignores what the runtime listing adds
  that isn't a rule: status words (`active`, `disabled`) and the bound
  interface.
- **Users** are the base image's (`/usr/etc/passwd`, ostree's pristine
  copy) plus every `sysusers.d` user. Dynamic users (`launch-*`) come
  from systemd, not `/etc/passwd`, so they're never counted. Password
  checks print account names only.
- **setuid/setgid: every filesystem, files only.** The spec's `find /
  -xdev` would stop at `/`, but `/etc`, `/var` and `/boot` are separate
  mounts here, so it would have checked almost nothing. The search
  skips `/usr` (the image), `/sysroot` (the image's ostree objects), the
  API filesystems and container image storage, whose setuid files only
  work inside containers. Setgid directories (the journal's) are normal
  and not files.
- **The drift check prints findings only.** The alert quotes the unit's
  last 50 journal lines, and roughly 40 `ok` lines would push the
  findings out of the issue. verify-host prints every line.
- **`AuthorizedKeysCommand none` is gone from the sshd drop-in.** It's
  sshd's default, and setting it logged `No user for
  AuthorizedKeysCommand specified` on every login. Check 8 asserts the
  effective value instead, so nothing can set one unnoticed.

## Milestone 7

### D66. How toolchain-bump.yml behaves

(The Node parts were dropped in D104.)

The spec sets the job: daily, newest Go 1.x and newest Node in the pinned
line, a PR with auto-merge opened with BOT_TOKEN, a reminder issue 90
days before the Node line's end of life. Details settled while building
it:

- **Logic in a script, the workflow thin.** `scripts/ci/toolchain-bump.sh`
  does the work and runs anywhere (report-only without `--apply`), so it
  was dry-run on the laptop before the workflow ever ran. It edits only
  the `ARG` lines of the Containerfile's version block.
- **Checksums from the publishers.** Go's from go.dev's release JSON,
  Node's from the release's `SHASUMS256.txt`; the build checks each
  tarball against them. (Cross-checked by hand for the first bump against
  `dl.google.com`'s `.sha256` file.)
- **One PR for both toolchains**, named after the target versions
  (`bot/toolchains-go1.27.5-node26.15.0`): one build, one reboot, one
  rebuild of the experiments. A newer release closes the superseded PR.
- **Keeping a PR moving.** `main` requires branches to be up to date
  before merging, so a bump PR overtaken by another merge would never
  auto-merge; each daily run brings its open PR up to date.
- **A failed build alerts.** build.yml reports failures only on `main`.
  For the spec's "a failed build leaves the PR open and raises an
  alert", the next daily run fails when its open PR has a failing check,
  so the usual issue opens; it closes when the PR is fixed or closed.
- **A PR closed by hand stays closed.** The run doesn't reopen versions
  whose PR was closed unmerged; the next newer release opens a new one.
- **Least privilege.** The bot token (Contents and Pull requests write)
  only pushes the branch, opens the PR, enables auto-merge and updates the
  branch. Reading, labelling and issues use the workflow's own token.
- **Failures of scheduled workflows** go through `scripts/ci/report-run.sh`:
  one issue per workflow, labelled `workflow-failed`, closed by the next
  good run. fedora-version-check and cleanup use it too.
- **The Node reminder** names the next LTS line from Node's own schedule.
  From Node 27, every major line gets an LTS date, so the next line after
  26 is 27.

### D67. How fedora-version-check.yml behaves

- **Released and published.** The target is the newest major in Bodhi's
  current releases (D14) that also has a `quay.io/fedora/fedora-bootc`
  tag (`skopeo list-tags`). A release whose bootc image isn't out yet is
  reported and waits for a later run.
- **An issue and a PR, no auto-merge.** "Fedora N available" carries the
  upgrade checklist (what to skim, test on the box with a local build,
  merge, the old major's tag as the escape hatch). The PR, opened with
  BOT_TOKEN so its build runs, only moves `FEDORA_MAJOR`; its build is the
  first test, and merging it is the decision to upgrade. Neither uses a
  closing keyword: the issue closes when the checklist is done.
- **Urgent once.** At two majors behind, the issue gets the `urgent` label
  and one comment saying why; later weekly runs don't repeat it.
- **Idempotent.** A later run finds the open issue and PR (by title and
  branch) and leaves them alone.
- **A `base` input for testing.** Run by hand, it can read the pin from
  another branch and open its PR against that branch, so the issue, PR
  and urgent paths can be shown while `main` is current, without touching
  `main`. Scheduled runs always use `main`.
### D68. What cleanup.yml deletes, and Dependabot for this repo

**Cleanup.** The spec says to delete untagged versions older than 30 days
and always keep the last 10 tagged. Every published build adds a
`sha-<commit>` tag, so read literally, tagged versions would pile up
forever. The rules (`scripts/ci/cleanup.sh`, dry run unless `--delete`):

- untagged versions over 30 days old go (the spec's rule);
- tagged images over 30 days old go too, except the newest 10 tagged and
  anything tagged `stable` or with a bare Fedora major (`45`, the escape
  hatch after a major bump), so a rollback target always exists;
- the throwaway `:sigtest` image (D41) goes on every run;
- a signature (`sha256-<digest>.sig`, cosign's legacy tag format, D15)
  goes exactly when the image it signs goes, so no kept image loses its
  signature and no signature outlives its image.

The scheduled run deletes; a manual run prints the plan unless asked to
delete. The box never needs a registry copy of an old image to roll back
(`bootc rollback` uses the previous deployment on disk); the kept tags
are for switching to a known build on purpose.

**Dependabot** (`.github/dependabot.yml`), weekly and grouped into one PR
per ecosystem: the GitHub Actions the workflows use, pinned by commit SHA
so they'd otherwise never move, and the Go modules of `launch` and the
status experiment. These are reviewed and merged by hand, not
auto-merged: an action runs with the workflow's permissions, so a change
to one is a supply-chain change. The spec only mentioned Dependabot for
experiment repos; this covers what the OS repo itself pins. Go, Node and
Fedora are left to toolchain-bump.yml and fedora-version-check.yml.

## Milestone 8

### D69. The installer ISO: bootc-image-builder's anaconda-iso, from a manual workflow

The spec said to build the ISO with image-builder `--type anaconda-iso`.
osbuild's docs (read 2026-12-11) say otherwise:

- `anaconda-iso` is a bootc-image-builder type. bootc-image-builder is
  deprecated in favour of image-builder, but its ISOs are "still used and
  maintained"; image-builder itself doesn't offer the type.
- image-builder's replacement, `generic-iso`, takes an *installer* image
  that you build: a Containerfile with Anaconda and its dependencies, a
  boot menu (`iso.yaml`), a kickstart and several setup steps, with
  examples only for rawhide.
- image-builder can't yet create LUKS layouts for bootable containers;
  the spec wants TPM-unlocked encryption at home.

Jason chose the legacy route: `.github/workflows/iso.yml`, run by hand
shortly before an install, runs bootc-image-builder `--type anaconda-iso`
on the signed `:stable` and attaches the ISO to the run for 7 days.
Nothing is published, and it never runs on a schedule. Before building,
the image is copied into local storage by skopeo under the box's own
signature policy, so the ISO can only contain an image the box would
accept. The workflow also runs on PRs that change it, so an edit is
proven before merge.

The ISO is self-contained (no network needed to install). Users and SSH
keys are in the image; the one install-time file is
`install/iso-config.toml`, a kickstart for Anaconda. It's needed because
bootc-image-builder's default kickstart runs `clearpart --all` and
`autopart` (booting the stick would wipe every disk in the machine without
asking) and points the installed box at `:stable` without signature
enforcement. Ours has no storage commands, so Anaconda stops at its storage
screen, where the disk and "Encrypt my data" are chosen (the encryption
decision belongs to install day; spec: Move home), sets the time zone, and
switches with `--enforce-container-sigpolicy`. The builder still includes
its base kickstart, whose own `%post` switches without enforcement, but
ours runs after it, so ours wins. The workflow fails if the kickstart ever
partitions on its own or lacks the enforcing switch. Whether Anaconda stops
at the storage screen as intended is shown only on install day
(criterion 1). After first boot the box tracks `:stable` and updates
itself, so an older ISO still installs a current box.

**Pinned by digest.** The builder is pinned to the 2026-11-24 image, not
`:latest`: the 2026-12-07 image's rpm (4.19.1.1-30, from CentOS Stream
10) can't read one Fedora 45 package (`adwaita-mono-fonts`), so every
Fedora 45 ISO build fails (osbuild/image-builder#2879,
rpm-software-management/rpm#4413). Our first run hit exactly that. Move
the pin to a newer image once a fixed rpm ships; the PR that does it
runs the workflow, so the new pin is proven first.

If bootc-image-builder disappears before the move, the fallback is a stock
Fedora network-install ISO with a kickstart using Anaconda's `bootc`
command against `ghcr.io/jasonrdsouza/gantry:stable`: no ISO to build,
but unproven until install day. The boot test of whichever route is used
is criterion 1, at the move home.

### D70. pins-check.yml: reminders for BOT_TOKEN's expiry and the pins no bot moves

The spec covers the alert token's expiry (the heartbeat, D37) but not
`BOT_TOKEN`'s, and two pins had nothing watching them. An inventory of
what this repo pins, and what moves each:

| Pin | Moved by |
| --- | --- |
| Action SHAs, Go modules | Dependabot, weekly PRs (D68) |
| Go, Node within `NODE_MAJOR` | toolchain-bump.yml, daily, auto-merged (D66) |
| `NODE_MAJOR` | toolchain-bump.yml's end-of-life issue |
| `FEDORA_MAJOR` | fedora-version-check.yml, weekly (D67) |
| cosign `cosign-release` (build.yml, signature-test.yml) | **pins-check.yml** |
| bootc-image-builder `BIB` digest (iso.yml) | **pins-check.yml** |
| `BOT_TOKEN` expiry | **pins-check.yml** |

pins-check.yml runs weekly and opens one issue per thing needing a
person, labelled `reminder`, and closes it once that's done: the same
"fail loudly, recover quietly" shape as the alerts.

- **`BOT_TOKEN`.** The heartbeat can't check it: it's an Actions secret
  and never reaches the box. The workflow makes one read call with it and
  reads GitHub's `github-authentication-token-expiration` header, as the
  heartbeat does for the alert token. 30 days ahead it opens
  `BOT_TOKEN expires <date>`; a renewed token (a later date) closes it. A
  refused token fails the run, so the run's `workflow-failed` issue says
  so the same week rather than when a bump next needs it.
- **cosign and bootc-image-builder** are both pinned on purpose (D15's
  deprecated signing flags; D69's rpm regression), so no bot should move
  them. The workflow compares each with upstream (cosign's latest GitHub
  release; the builder's `:latest` image date) and opens
  `cosign vX is out (pinned vY)` or
  `bootc-image-builder <date> is out (pinned <date>)`, with what to check
  before moving it. The title names the newest version, so closing the
  issue without moving the pin means "not this one": it doesn't reopen
  until something newer ships.
- **Weekly, not daily.** Thirty days' warning gives four runs; upstream
  releases don't need faster notice.
- **On a PR that changes it** the workflow runs as a dry run, printing
  what it would open or close, so a change is proven before merge.

### D71. Backups authenticate with a service-account key, on GCP too

The spec had two ways for backups to authenticate. On GCP, the VM's
attached service account, with tokens from the metadata server. At home, a
key file for the same account (`credentials_file`), not yet built
(D62). Now there's one: the key, everywhere. The metadata-server code is
gone, and the GCP VM gets no service account (spec appendix:
`--no-service-account --no-scopes`).

- **Why move the GCP box too.** The key path is then proven by weeks of
  nightly backups before the move, instead of first running during a
  restore on install day. The move home becomes copying files: the key
  is a host secret, so it's in the backup archive and is restored with
  the others. And there's one code path to keep working, not one per
  platform (tenets 3 and 8).
- **How.** `launch backup` reads the key, signs a JWT (RS256: issuer the
  account's email, audience the key's `token_uri`, scope
  `devstorage.read_write`, one hour) and trades it at Google's token
  endpoint for an access token (RFC 7523). Go's standard library only:
  no SDK, no CLI (D5). There's no narrower OAuth scope for "create
  objects"; the account's IAM role (Storage Object Creator on one bucket)
  is the real limit.
- **What it costs.** The key is a long-lived secret, where metadata tokens
  lasted an hour and were never stored. It's acceptable because the
  account can only add objects: a leaked key can't read or delete backups.
  It's root:root 0600 like the other secrets, it's in the age-encrypted
  archive, and it can be deleted in GCP at any time. Keys don't expire, so
  rotation is by hand (`install/secrets.example`); no reminder, as there's
  no date to warn about.
- **Errors.** A bad or missing key file, or a key Google refuses
  (`invalid_grant`: deleted, disabled, or the clock is off), fails at once
  without retries; a token-endpoint outage (429, 5xx) is retried like an
  upload. `credentials_file` is now required by `launch validate`, and
  verify-host checks the file is a service-account key (type and account
  only, never the private part). `gantry-secrets-check` already checks its
  owner and mode, as for every `*_file` in host.toml.

### D72. The brand: on the status page, Caddy's error page, os-release and the SSH login

The brand kit (`brand/`, merged in #67) is applied where gantry shows itself:

- **Status page.** Paper and Ink replace the blue-grey palette, and the
  header shows the mark, the wordmark and the hostname. Space Grotesk sets
  the verdict, headings, experiment names and percentages; running text
  stays in system fonts, which read better at small sizes. The font is
  bundled (`experiments/status/static/fonts/`, OFL, pinned to upstream
  commit 03507d0): no request to a font service, and it works offline.
  The status card takes a soft wash of the state colour instead of a
  coloured left edge (option A of four, chosen by Jason).
- **Orange means the brand, never a state.** The mark's orange sat too
  close to the old warn (orange-brown) and bad (red-orange) colours, so
  states moved: warn is amber, bad is crimson, ok stays green. Orange marks
  only the logo, link underlines and hover, and keyboard focus.
- **Icons.** The status app serves the favicon (SVG that follows light and
  dark, plus .ico), an apple-touch-icon and a web manifest with 192 and
  512 px icons, so "Add to Home Screen" gets the gantry icon. They're copies
  of `brand/` files, because `go:embed` can't reach outside the
  experiment's module and the box builds the experiment from a sparse clone
  of its own folder. `TestBrandCopies` fails CI when the copies drift.
- **Caddy's error page.** One static template,
  `/usr/share/gantry/www/error.html`, through `handle_errors` in
  `gantry_common`, so every experiment's site has it. It covers errors
  Caddy raises itself: 502, 503 and 504 (the experiment is down or
  restarting; the page retries every 15 seconds), 401 (shown when a private
  sign-in is cancelled) and anything else. Errors an experiment returns
  itself pass through as they are. It uses Caddy's built-in `templates`
  handler for the experiment name and status code: no new module, no
  scripts, no outside requests. The lockup is inlined with `currentColor`,
  so no font is needed.
- **The OS.** os-release gets `ANSI_COLOR="0;38;2;217;72;15"` (systemd
  prints "Welcome to Gantry" in orange at boot) and `LOGO=gantry`, with the
  mark installed as `/usr/share/icons/hicolor/scalable/apps/gantry.svg`.
  That's the one `brand/` file the image takes: `.dockerignore` allows
  exactly it, and it joins the fingerprint's inputs.
- **The SSH login line.** Whenever launch writes `/run/gantry/status.json`,
  it also writes `/run/motd.d/gantry`: the image and host, then open
  alerts, healthy experiments and a failed sync if any, coloured, with the
  status page's link. pam_motd (already in Fedora's sshd PAM stack) prints
  the files in `/run/motd.d` at login; no new unit, no shell profile. A
  symlink from `/usr/lib/motd.d` was tried first, but pam_motd ignores
  symlinks (found on the box). It states facts and leaves the verdict to
  the status page, so the two can't disagree.
- **Skipped (tenet 8):** boot splash and GRUB themes (a headless box
  rarely shows them), Anaconda branding (a custom product image for a
  screen seen once), coloured `launch` output (plain text pipes and greps
  better), and a shared stylesheet for experiments (they stay
  independent; the status page is the example to copy).

### D73. History for the status page: load, memory, disk and network

The status page showed only the present. It now shows the recent past
too, chosen with Jason against a mockup:

- **What's shown.** Load and memory over the last 24 hours, with each
  one's peak and when it was. The disk over the last 30 days, with its
  growth per week, since the question for a disk is whether it's creeping
  towards full. A new Network card: current traffic in and out, the last
  24 hours (in above the axis, out below, on a log scale from 10 kbit/s to
  1 Gbit/s so an update download and a quiet hour both stay readable),
  traffic per day for 30 days, today's and this month's totals, and the
  public IP beside DNS. The host meters now run load, memory, disk.
- **Traffic, not capacity.** "Network speed" means the traffic the box is
  actually moving, from the kernel's byte counters for the
  default-route interface (`/proc/net/route`, `/proc/net/dev`). There's no
  speed test: it would push tens of MB through a third-party server, which
  GCP bills as egress and which competes with real use at home.
- **Public IP and DNS.** Neither box can see its own public address (GCP
  and the home router both translate it), so launch asks Cloudflare:
  `https://1.1.1.1/cdn-cgi/trace` answers with the address the request
  came from (`ip=…`), one small HTTPS GET with the standard library, hourly
  (after a failure, every 10 minutes). It's not a formally documented API;
  if it changes, the page shows the address as unknown and nothing else
  breaks. Cloudflare's DNS query (`whoami.cloudflare`, TXT, CHAOS class) is
  the fallback, but needs a DNS library Go's standard one lacks. In the
  same check launch resolves `ping.<domain>` through Cloudflare's
  DNS-over-HTTPS (`https://1.1.1.1/dns-query`, its JSON API, A records),
  not the box's resolver: home routers often answer the lab's names with
  the box's LAN address, which would make the check warn every hour while
  the public record is fine, and HTTPS means the answer can't be forged on
  the way. Again one standard-library GET. When the public IP isn't
  among the answers the page warns: at home with a changing IP, that's DNS
  no longer pointing at the box.
- **One sample a minute, grouped for display.** launch-status already
  runs every minute, so a sample costs nothing. The history file keeps the
  last 24 hours of minutes (load, memory in use, network rates) and a line
  for each of the last 31 days (bytes in and out, disk in use). For the
  page, launch groups the minutes into 288 five-minute buckets, about one
  per pixel at phone width, and keeps each bucket's peak so a short burst
  still shows. A bucket with no samples is a gap (the box was off), and
  the graph breaks there instead of drawing across it.
- **Where it lives.** `/var/lib/gantry/history/history.json`, beside the
  alert and backup bookkeeping: `/run` is wiped at every boot and the box
  reboots for most updates, and `/var/cache` is for what can be rebuilt,
  which history can't. It isn't backed up: it's this machine's own
  record, so after the box is replaced it starts fresh. launch-status may
  write that directory and nothing else new.
- **The page stays read-only.** The status experiment still reads only
  `/run/gantry/status.json`: launch puts the summary there (about 20 KB),
  and the page draws it as inline SVG on the server, with no script and no
  charting library. Hovering a graph shows the hour's figures through SVG
  titles. In and out are blue and aqua, the pair that stays clear of the
  brand's orange and the state colours; position and labels identify them
  too.
- **Counters across reboots.** The kernel's counters restart at zero on
  every boot, so launch stores the boot ID with the last reading; after a
  reboot the new value is all new bytes. A changed interface counts
  nothing for that minute. No default route (the network is down at
  home) records the minute without network figures and logs a line,
  without failing launch-status.
- **All text in Space Grotesk.** The page is short labels and numbers, not
  paragraphs, so the brand font throughout reads fine; identifiers (unit
  names, versions, commits) stay monospaced (D72 had used system fonts for
  running text).

### D74. Authenticated time (NTS): considered, not done

chrony takes time over plain NTP, which isn't authenticated, from servers
it finds through DNS or DHCP. Everything else the box fetches is covered
by TLS or signatures, so time is the one input someone on the path could
quietly change. NTS (NTP with TLS-authenticated servers, in chrony 4.9)
closes that, and was built and tested: four NTS servers from four
operators, authenticated sources only, and a drift check that the
selected source is NTS. Jason decided against merging it (Tenet 8):

- **The exposure is small.** On GCP chrony's main source is the metadata
  server, which is link-local and not reachable from the internet. At
  home an attacker has to be on the path: the ISP, or someone on the LAN
  spoofing ARP. chrony only steps the clock in its first three updates;
  after that it slews slowly.
- **The payoff is mostly an outage, not a compromise.** A clock pushed far
  off makes TLS certificates and the backup token look invalid, so
  things fail loudly. It can't get a forged image, backup or alert
  accepted: TLS, cosign signatures and age still have to verify, and
  image signature checks don't depend on the time.
- **The cost is real.** Fedora's `/etc/chrony.conf` has no include
  directory, so NTS meant a whole forked config in `/usr`, a chronyd
  drop-in, a new drift check and a sandbox exception for it. And a new
  failure mode: with fallback off (which is the point), a network that
  blocks NTS (TCP 4460) leaves the box with no time source at all.

Considered alongside, and also not done:

- **DNSSEC validation.** Little to add when TLS and signatures already
  authenticate everything fetched, and systemd-resolved's DNSSEC mode
  breaks on some networks.
- **DNS-over-TLS for the whole box.** A privacy gain (the ISP can't see
  the names looked up), not a security one, and a box that can't resolve
  anything if port 853 is blocked. Worth revisiting at home only if ISP
  privacy matters. The status page's public-IP check already uses
  DNS-over-HTTPS for the one answer it has to trust (D73).

The NTS work was kept on an `nts` branch, ready to revive, until
2026-12-18, when Jason had it deleted (last commit `bbf4959`). Reviving
it means rebuilding it from this entry: a forked `chrony.conf` in `/usr`
with four NTS servers and authenticated sources only, a chronyd drop-in,
and a drift check that the selected source is NTS. Worth doing if the
box moves to a network it trusts less.

### D75. History every minute, including during a sync

D73 meant a sample a minute; the box recorded about 55 an hour, for two
reasons found on the first morning of data:

- **The timer slipped.** `OnUnitActiveSec=1min` counts from the previous
  run, and systemd may fire up to `AccuracySec` (5 s) late, so each run
  came 65 s after the last. launch-status.timer now uses
  `OnCalendar=minutely` with `AccuracySec=1s`: on the minute, every
  minute.
- **A sync skipped the minute.** The refresh skips while a sync holds
  launch's lock, because the sync will write the whole status file when
  it finishes and an older refresh mustn't overwrite it. But the skip
  took the history sample with it, losing about one minute in ten, and
  during a long build several in a row, just when load and memory are
  most worth seeing. Only the refresh writes the history (a sync only
  reads it, to carry the summary forward), so the lock was never needed
  for it. The refresh now records the minute first, whether or not a
  sync is running or has run since boot, and writes the status file only
  when the lock is free.

The history keeps its own guarantee of one writer: a lock file beside it
(`history.json.lock`), held from reading the file to replacing it.
systemd never runs launch-status twice at once, so in practice only a
hand-run `launch status-refresh` could race it. Readers need no lock,
since the file is replaced in one step. Network totals were never wrong:
each sample measures from the last counter reading, however long ago.
verify-host now checks that no minute has been missed since boot.

### D76. The gantry site: a built-in static experiment at `gantry.<domain>`

gantry needed a front door for someone new to it: what it is, why it's
built the way it is, the launch tool, and what's built in. The README is
the operator's guide, and the spec and this file are the detailed record;
none of them is a good first read. Shaped with Jason against three
mockups:

- **Where it lives.** `experiments/site/`, run like `status` (D54), as
  `[[experiment]] name = "gantry"`, so it's at `gantry.lab.dsouza.io`. It
  is public: a landing page behind a password defeats the point, and the
  repo it describes is public already.
- **Static, hand-written, no build.** `launch.toml` is `static = "public"`,
  so nothing runs and Caddy serves the files. Three pages (overview,
  launch, built in) share one stylesheet. A site generator would be a new
  tool to earn its place (Tenet 3) for three pages. The one script on
  each page sets the footer's year.
- **Why not Caddy templates for the year.** The error page uses Caddy's
  `templates` (D72), but that's gantry's own file. Turning templates on
  for static experiments would let any experiment's files run template
  functions inside Caddy, including reading Caddy's environment, which
  holds the private sites' password hash. One line of JavaScript is
  safer.
- **Written for a newcomer.** It describes gantry rather than this box
  (no "Jason's"), names no language as part of gantry (toolchains are
  whatever the image ships), and states only what's been shown: a whole
  fresh-box restore is described as written up, not as done, until the
  move home (criterion 17).
- **Brand (D72).** Colours, mark and Space Grotesk as on the status page.
  The favicons and the font are copies, because a launch build sees only
  the experiment's folder. `scripts/ci/site-check.sh`, run by build.yml,
  fails when a copy drifts from its original or a page links to a local
  file that doesn't exist.
- **The status page screenshot** is rendered from the status experiment's
  sample data, never the live box, by `experiments/site/screenshot.sh`
  (headless Chrome at phone width, light and dark). The sample data's
  public IP is now a documentation address (203.0.113.10) instead of the
  box's real one.
- **The README** now describes gantry rather than "Jason's" OS and points
  to the site. Its Measurements section moved to the end of
  `docs/acceptance.md`, beside criterion 9's evidence, and the spec's
  criterion 9 now says the measurements are recorded there.

### D77. The minute refresh doesn't run `bootc status`

Measuring the journal for the log viewer showed that about half of a
quiet hour was SELinux denials: `chcon -t invalid_bootcinstall_testlabel_t`
denied (`mac_admin`), an AVC and a SELINUX_ERR, twice a minute.

- **The cause.** `launch status-refresh` runs `bootc status --format=json`
  every minute for the status page's image fields. Run normally, bootc
  enters SELinux's `install_t` domain. launch-status.service has
  `NoNewPrivileges=yes`, which blocks domain transitions, so bootc 1.17
  starts without `install_t`, runs its relabel self-test (`chcon` with a
  deliberately invalid label), fails, re-executes a relabeled copy of
  itself, and tests again. Each call logs both denials twice, though the
  status itself comes back fine. launch-sync doesn't set
  `NoNewPrivileges`, so its call is quiet. drift-check and update-check
  do set it, but run once a night, which is negligible.
- **The fix: the refresh keeps the image fields the sync wrote.** The
  booted image's build time, a staged update and the rollback image only
  change when an update is staged or the box reboots, and launch-sync
  asks bootc every 10 minutes (and writes the status first after every
  boot). So the minute refresh no longer asks. A newly staged update now
  shows on the status page within 10 minutes rather than one.
- **Not done: dropping `NoNewPrivileges`.** That would silence it by
  letting bootc enter `install_t`, a domain allowed to relabel anything,
  from a service that only reads, every minute. Nor a `dontaudit` rule in
  gantry's SELinux module: it would hide the same denial from every
  unconfined service, including ones that matter.

### D78. launch leaves a static experiment's unit alone

Each sync asked systemd whether `launch@<name>.service` was active for a
static experiment, to stop one that used to run. A static experiment has
no drop-in, so the question made systemd load the bare template, which
has no `ExecStart=`, and log "Service has no ExecStart=, ExecStop=, or
SuccessAction=. Refusing." twice. Since the gantry site (D76) went live,
that was every sync, around 300 lines a day. Found surveying the journal
before building the log viewer.

- **Static experiments: no unit calls.** Nothing runs, so there's nothing
  to ask.
- **Run to static: the unit stops with its drop-in.** `staleDropIns`
  removes the drop-in of any experiment that no longer runs a process,
  and now stops and resets that unit first, while the drop-in still
  defines it.
- **Removal:** stops and resets the unit only when it has a drop-in, which
  a static experiment never does.

### D79. A log viewer at `logs.<domain>`, on systemd's journal gateway

The spec left "a web view" of the journal for later, as an experiment.
It's now a private built-in: a page at `logs.<domain>` that reads the
journal through `systemd-journal-gatewayd`. It exists for two moments:
following an alert to the lines around it, and checking what an
experiment has been doing. It's also what lets alerts stop pasting log
lines into issues on a public repo (next PR).

- **Built in, not an experiment.** Reading the journal is privileged, and
  every experiment runs equally untrusted (its own dynamic user, no
  journal access). A viewer experiment would need an exception to that,
  or settle for logs exported to it, without live follow or any history.
  So the journal stays with systemd, and the page is static files in the
  image.
- **gatewayd, not our own journalctl wrapper.** systemd's journal gateway
  is a small read-only HTTP server for the journal (Fedora's
  `systemd-journal-remote` package; journal-remote and journal-upload
  stay off). Its API covers journalctl's queries: any `FIELD=value` match
  (values of one field OR'd), this or any boot, `/boots`, a time window
  (`Range: realtime=since:until`), paging by cursor
  (`Range: entries=cursor:skip:count`), follow, and a field's values
  (`/fields/_SYSTEMD_UNIT`). All in systemd v262, read from its source.
  Its one gap is text search, which the page does in the browser over the
  entries it fetched (at most 2,000 per page, about 2 MB of JSON, 250 KB
  compressed), and says so. A journalctl wrapper would have added
  `--grep` at the cost of our own privileged code; not worth it.
- **Only Caddy reaches it.** gatewayd has no access control of its own,
  so it doesn't listen on TCP: a drop-in replaces the stock socket's port
  19531 with `/run/gantry/journal-gateway.sock`, root:caddy 0660. Caddy
  checks the private password and passes through only GET `/entries`,
  `/boots` and `/fields/*` (not `/machine` or `/browse`), compressed, and
  flushed as they come so follow streams. gatewayd itself runs as
  systemd's stock unit: its own user in the journal group,
  `PrivateNetwork=yes`, socket-activated. An experiment's dynamic user
  can't open the socket (verify-host checks).
- **SELinux: one file context.** Caddy (`httpd_t`) may not write to a
  socket labelled `var_run_t`, so gantry's module labels this socket
  `httpd_var_run_t`, Caddy's own run files. Tested on the box: denied
  before, and with the label Caddy reached gatewayd with no other denial.
- **`logs` is reserved,** like `ping` (D52): no experiment can take the
  name.
- **The page.** One HTML file with its script inline, in the brand (D72),
  no libraries. The URL holds the view (unit, field matches, severity,
  time window or `at=<cursor>`, boot, search, follow), so every view can
  be linked, and the back button works. It opens on the last hour of
  everything. Clicking a line shows all its fields; any value filters by
  it (so "only this run" is `_SYSTEMD_INVOCATION_ID=`), and the line's
  link is `?at=<cursor>`, which shows 40 entries either side. A linked
  line lasts as long as the journal keeps it: 30 days (`[logs]`).

### D80. Alerts link to the logs instead of quoting them; the status page links them too

The gantry repo is public, so its issues are too, and every failed-unit
alert pasted the unit's last 50 journal lines into one (redacted for
secret-looking values, D31, but still whatever the unit printed). With
the log viewer (D79), the issue can point at the logs instead, and the
lines stay on the box behind the private password.

- **The issue body:** the unit's result, exit status and image, as
  before, and a link to `logs.<domain>/?unit=<unit>&at=<cursor>`: the
  viewer opens on the unit's lines with that one marked and 40 either
  side. The cursor is the unit's own last line (`_SYSTEMD_UNIT=`), its
  error, rather than systemd's lines about it, which the viewer's unit
  filter leaves out. With no output from the unit, the link shows its
  last day. The redaction code went with the quoted lines: nothing from
  the journal goes into an issue now.
- **A link lasts as long as the journal keeps the line**, 30 days
  (`[logs]`); the issue still says which unit failed and how, after that.
- **`alert body <unit>`** prints what a failure alert would post and
  sends nothing, without the token: a way to check the message (it's how
  this was tested on the box) without opening an issue.
- **The status page** links each running experiment to its logs and its
  build log (`launch@<name>`, `launch-build-<name>`), each open alert
  that names a unit, and the viewer from its footer. launch puts the
  viewer's address in `status.json` (`logs_url`), and without it the page
  shows no links, so the page works on a box whose image predates it.
- **The site** shows the viewer on the Built in page, a phone screenshot
  of an alert's link landing on the failed line, rendered like the status
  page's from sample data: `experiments/site/logs-sample.jsonl`, a
  made-up journal, served to the real page by a stand-in for gatewayd in
  `screenshot.sh`. The real journal holds the admin's address (SSH
  logins), so it's never used.
- **Two viewer fixes found taking that screenshot:** on a phone the time
  and the unit ran together (the time column was too narrow), and a
  linked line always offered "more before these"; it now does only when
  the 40 entries before it were all there.

### D81. The package step doesn't mount /tmp; the image checks require an initramfs per kernel

**What happened (2026-12-16).** The daily build picked up kernel 7.3.9.
Its scriptlet builds the initramfs with dracut through `rpm-ostree
kernel-install`, which writes the file under `/tmp` and hard-links it
into `/usr/lib/modules/<kernel>/`. D64 had made `/tmp` a tmpfs mount for
the package step, so the link crossed filesystems and failed: `Running
dracut: Invalid cross-device link (os error 18)`. A failed scriptlet
doesn't fail dnf, so the build went green and published an image whose
kernel had no initramfs. The box applied it at 06:29 and panicked at boot
("Unable to mount root fs"), before any userspace, so no alert could
fire. Every earlier image since D64 (2026-12-08) kept its base image's
kernel and initramfs; this was the first kernel update since.

**Decision.**
- The package step mounts tmpfs on `/run` only. `/tmp` stays on the
  image's own filesystem during the step and is emptied after it
  (`find /tmp -mindepth 1 -delete`), which keeps D64's point (nothing a
  scriptlet leaves there ships, and there's no list of paths to keep up)
  without breaking the kernel.
- `check-image.sh` fails an image where any kernel in `/usr/lib/modules`
  lacks a non-empty `initramfs.img`. The fix above stops this cause; the
  check stops any other cause from reaching the box. build.yml's "checks
  catch violations" step removes the initramfs from a derived image to
  prove the check bites.

**Recovery** was the README's: the serial console, the previous
deployment in the boot menu.

**Still no automatic rollback (decided 2026-12-16).** This is the
failure the spec's "no greenboot" choice leaves open: an image that can't
reach userspace can't report a problem or roll itself back. GRUB boot
counting would catch it, but only with `panic=N` added so a panicked
kernel reboots, and the box would then fetch the same broken `:stable`
again unless updates also paused. It would also mean our own code in the
boot path. The cheaper place to stop a bad image is before it's
published, which the initramfs check now does for the likely cause.
What it can't catch is an image that has all its parts but still doesn't
boot (a kernel regression on this hardware, a missing driver, an early
mount or SELinux failure), because CI runs the image as a container and
never boots it. If one of those reaches the box, the next step is to boot
the image under QEMU in CI before publishing, not to add rollback on the
box. Until then, recovery is the README's serial-console path.

### D82. `launch restore`: one laptop command puts a backup back on a box

The restore runbook (docs/restore.md) was a dozen manual steps: download,
decrypt, untar on the laptop, then per secret and per experiment a copy
over SSH with the right owner, modes, SELinux labels and the experiment
stopped. Doing it for real after 2026-12-16's outage (D81) showed how easy
each detail is to get wrong, and the move home needs it again. That's
enough use, and enough risk in doing it by hand, for a small primitive
(tenet 3).

**Shape.** Two halves of one command, like `launch add` (D55) on the
laptop side:
- **Laptop:** `launch restore <ssh destination> [--archive NAME]
  [--identity FILE] [--force]`, in the repo checkout. It reads the bucket
  and `age_recipient` from host.toml, checks the identity's public key
  against it (`age-keygen -y`), picks the newest `gantry-*` archive, and
  runs `gcloud storage cat | age -d | ssh <box> sudo launch restore
  --receive`. The tools are gcloud, age and ssh (tenet 1); no GCS or age
  library. The default identity is `~/.ssh/id_age`.
- **Box:** `launch restore --receive` reads the tar.gz from stdin under
  launch's lock. It accepts only directories and regular files inside the
  secrets directory or a `[backup]` path, writes each to a staging path
  beside its destination, and places nothing until the whole stream has
  been read. Then it renames into place (same mount, so a rename: D81's
  lesson about cross-device links), relabels with `restorecon`, and
  restarts what it stopped.

**Choices.**
- **The decrypted archive exists only in the pipe.** The old runbook left
  a decrypted copy, secrets included, in a folder on the laptop. Now the
  key stays on the laptop and the plaintext isn't written there at all.
  On the box it's staged root-only next to its destination and renamed,
  so it never sits in a world-readable place.
- **Existing data is moved aside, never deleted** (`<name>.before-restore-
  <time>`), and an empty directory, which is what launch-sync leaves on a
  fresh box, is simply replaced. So the command is safe to run on a box
  that already has data, without a guard that would always fire on a
  fresh box.
- **Secrets merge, and a differing one is a conflict.** Overwriting a
  secret loses its value, so a secret whose contents differ from the
  archive's stops the restore before anything changes, and `--force`
  replaces it. Secrets only the box has are kept.
- **Everything in the archive, not one experiment.** Restoring a single
  experiment on a live box stays the manual step 3a; an `--only` flag can
  come if that turns out to be common.
- **Two guards against the wrong machine.** A mistyped destination that
  happened to accept any SSH key would receive the decrypted archive. So
  ssh runs with `StrictHostKeyChecking=yes` (only hosts already in
  `known_hosts`, which a real new box is after its install), and before
  decrypting, `launch restore --check` on the box reports its hostname,
  image and what it holds. A hostname other than host.toml's is refused,
  and Jason confirms the plan (`--yes` skips that). A deliberately
  malicious host could fake the report, but it would have to be one
  already trusted in `known_hosts`. A fresh box has no earlier secret to
  prove itself with, so that's as far as this can go.
- **Jason runs it.** It handles secrets, so it's his command, the same
  way he placed them by hand before (spec: Before handoff, the restore
  drill).

### D83. The 2026-12-16 rebuild: a new VM, and GRUB's timeout stays

**What was done.** The box was left unbootable by D81's image. Picking
the previous deployment from the boot menu over the serial console didn't
work: GRUB's menu waits 1 second, and neither gcloud's serial session nor
the web console got a key to it in time. So the box was rebuilt instead,
which also exercised the backups:

1. The old VM was stopped and its static IP detached.
2. A new VM, `dsouza-lab-2`, was created from the appendix with the same
   IP, installed with `bootc install to-existing-root` (D24/D25), and
   switched to the signed `:stable`.
3. `launch restore` (D82) put back the secrets and data.
4. `verify-host`, the drift checks and a manual backup all passed.
5. The old VM and its disk were deleted.

This is criterion 17's fresh-host restore, shown on GCP rather than at the
move home.

**The instance name changed, the hostname didn't.** The host is still
`dsouza-lab` (host.toml), so alert titles and the heartbeat carry on. The
appendix now takes the instance name as `$VM`, because a rebuild needs a
new name while the old instance still exists.

**GRUB's 1-second menu stays.** Making it longer was considered and
dropped. The timeout is in the static `grub.cfg` that bootupd writes to
`/boot` at install, and nothing updates it after that. The file GRUB
reads after it (`/boot/grub2/custom.cfg`) could override it, but `/boot`
is mounted read-only, so the image would need a unit that remounts `/boot`
at boot to write it. That's machinery in the boot path, for a recovery
path that just proved slower than the alternative. Rebuild plus `launch
restore` took about an hour and needed no console timing. The README's
recovery table now says so.


### D84. The site gets pictures: four animations and a diagram, in one small script

The site (D76) was all text and cards. Shaped with Jason over several
previews (2026-12-17), each page now has pictures of what it describes:

- **Overview:** a diagram of the two tracks (Fedora → Actions → GHCR →
  the box; you → the experiment repo → the box → Caddy; the box → Issues
  → you), with pulses moving along them.
- **launch:** the liftoff, a small 3D scene drawn into SVG each frame.
  From straight above it is the mark; the view tilts to show the ring as
  the top of a launch tower, the bar as its arm and the dot as the nose
  of a rocket, which lifts off. The lifecycle is now one row of steps
  with a loop from step 5 back to 2, lit in turn.
- **Built in:** a 24-hour dial of the checks (with the example
  `host.toml`'s times), and the backup cycle: nightly archives into the
  bucket, then a restore through the laptop. The sections are reordered
  (checks first) and alternate sides.

This deviates from D76's "the one script on each page sets the footer's
year". The animations live in `public/motion.js`: plain JavaScript, no
library, no build step, loaded with `defer`. Without it, or with reduced
motion, every picture is still and complete, so the script adds motion
and never content. The diagram's pulses are SVG animations the script
only pauses.

### D85. Security posture: an inventory and a folder of checks

Jason asked for something that knows the box's supply chain and checks
it for problems that need attention, and that makes it easy to add a
check when a new advisory appears (the NSA's post-quantum advisory of
2026-12-01, and Chrome's plan to stop trusting ECDSA P-256 CAs on
2027-03-15, were the prompts). Shaped with Jason on 2026-12-17/18:

- **Separate from the drift check.** Drift asks whether the box matches
  its image; its answer only changes when something on the box does.
  Posture asks whether the box is safe given what's known today, which
  changes with no change on the box.
- **The inventory is worked out on the box**, each run, with tools the
  image already has, and written to `/var/lib/gantry/posture/`
  (`inventory.json`). It covers what an image SBOM can't: experiments
  built on the box, and the box's live settings. A standard SBOM
  (CycloneDX/SPDX from CI) is deferred until a scanner needs one.
- **Checks are executables in a `.d` folder**, the old Unix drop-in
  convention, each printing `ok`/`warn`/`FAIL` lines like the drift
  checks. A tiny runner (`launch posture --run`, in Go because it also
  builds the inventory and keeps first-seen dates) runs them, writes the
  report and judges the warnings.
- **Not OpenSCAP.** It's Fedora's native compliance scanner, with a large
  upstream rule set, but custom checks are XCCDF and OVAL XML built with
  its own toolchain, OVAL can't probe what a TLS or SSH handshake
  actually negotiates, and its profiles assume a mutable, traditional
  server, so many rules would fail by design on bootc. It can become one
  check in the folder later.
- **Warnings show on the status page; failures open issues.** So that
  warnings can't be ignored for ever, each fails on the check's own date
  (`[by 2027-03-15]`) or 90 days after it was first seen, unless the
  check says it's waiting on something outside the box
  (`[waiting: ...]`); the clock starts when that changes. The card puts
  a warning on the verdict 14 days before it fails. First-seen dates are
  in `seen.json`, not backed up: losing them only restarts the clocks.
- **One alert for the unit**, like the drift check: gantry-posture.service
  fails, its issue links to the log, and the next clean run closes it.
- **Names.** "audit" is taken on Linux (auditd, `/etc/audit/rules.d`),
  and "sre" names a role and suggests uptime, so it's kept for a later
  agent that proposes new checks. New units gantry ships are `gantry-*`;
  launch's are `launch-*`. Renaming the older bare units (`backup`,
  `drift-check`, `alert@`, `recover@`) is a separate change.
- **Post-quantum keys are accepted in host.toml:** an ML-DSA admin key
  (`ssh-mldsa44-ed25519`, OpenSSH 10.6) and a hybrid age recipient
  (`age1pq1...`, `age-keygen -pq`, age 1.3), so acting on the checks'
  advice is a host.toml change. Neither is switched here.
- **What the first run found (2026-12-18, on the box):** Caddy negotiates
  X25519MLKEM768, its CAs are P-384, TLS 1.0/1.1 are refused, sshd
  prefers mlkem768x25519-sha256 and offers no SHA-1, and the crypto
  policy is DEFAULT and in force. Warnings: the certificate's own key is
  P-256 (Caddy can issue P-384), backups are encrypted to a classical
  X25519 age key (the biggest real exposure: archives kept up to a year
  are what someone would record now to decrypt later), and two waiting
  on Fedora's DEFAULT crypto policy, which doesn't yet allow
  ssh-mldsa44-ed25519 for sshd (only the experimental TEST-PQ module
  does): the admin key and an ML-DSA host key. `update-crypto-policies
  --is-applied` isn't used: it compares `state/current` with the whole
  config file, comments included, so it reports "NOT applied" on a stock
  box; `--check` regenerates the policy and compares the real files.
- **Next:** govulncheck and `npm audit` as checks over the inventory
  (Jason chose the two ecosystem tools over osv-scanner); RPMs aren't
  matched, since the image is rebuilt daily and a stale one alerts.

### D86. Five more posture checks, and the TLS checks cover every site

The line between the two daily checks, as Jason put it on 2026-12-18:
drift is for whether the box has diverged from its declared config;
posture is for whether the world, and what counts as safe, has changed.
These checks were chosen by that test, with recent news as the prompt:
eMudhra's eight intermediate CA keys turned out to be recoverable from
their public certificates (2026-10), Chrome will stop trusting P-256 CAs
on 2027-03-15, and Let's Encrypt is shortening certificates to 64 days
(2027-02) and then 45 (2028).

- **certificate-renewal:** warns when a site's certificate has less than
  a quarter of its lifetime left and fails under an eighth. Caddy renews
  at about a third, so either means renewal is failing. It's measured
  against each certificate's own lifetime, not a number of days, so it
  keeps working as lifetimes shrink.
- **fedora-release:** warns 90 days before the base image's end of life
  and fails from that date. The date is `SUPPORT_END` in os-release, so
  there's no table to maintain. fedora-version-check already opens the
  bump PR; this makes sure it's merged in time.
- **stale-builds:** warns for any Go program (launch, the experiments'
  binaries, from the inventory) built with an older Go than the image's.
  A toolchain change already rebuilds every experiment, so this catches
  the ones left behind: a build that failed after a bump, or a pinned
  release. Newer is fine, since go.mod can ask for a newer toolchain.
  The text doesn't name the image's version, so a toolchain bump doesn't
  restart the warning's clock.
- **tls-chain-issuer:** fails if a site's certificate doesn't verify
  against the box's trust store, and warns if its chain goes through
  any CA other than Let's Encrypt (ISRG). Caddy falls back to ZeroSSL
  when Let's Encrypt fails, and ZeroSSL's ECC CA is one of those Chrome's
  P-256 distrust catches. The expected CA is a line in the check, not a
  host.toml setting: changing CA is rare enough that a PR is the right
  amount of ceremony.
- **trust-store:** what the box itself trusts for its outbound fetches.
  - *Distrust dates.* Mozilla sets `nss-server-distrust-after` on a root
    it distrusts, and Fedora carries it, but only NSS honors it. OpenSSL,
    curl and Go read the plain bundle and trust the root fully until
    Fedora drops it, which can take a year or more. (Entrust's roots,
    distrusted after 2024-11-30, are out of the bundle now.) The check
    warns for each root past its date and fails 398 days after it, when
    no certificate issued before the date can still be valid. The fix
    then is to add the root to the image's blocklist in
    `/usr/share/pki/ca-trust-source/blocklist/`.
  - *Canaries.* Public test sites the box must refuse:
    `untrusted-root.badssl.com` and the two eMudhra test sites. Each new
    incident with a public test site adds a line. A site that can't be
    reached isn't tested.
  - *On the box on 2026-12-18*, four roots are past their dates and
    still in the bundle: Izenpe.com, Firmaprofesional, DigiCert Trusted
    Root G4 and emSign Root CA - G1. They fail from 2027-05-18 to
    2027-12-19. The canaries all pass: Fedora's bundle has neither
    emSign ECC Root CA - G3 nor AAA Certificate Services, so the
    compromised eMudhra intermediates and their Sectigo cross-signs
    don't verify. That was tested before it was assumed. OpenSSL and Go
    don't check revocation, so without that, the cross-signs would have
    been trusted.
- **The TLS checks cover every site:** key exchange, versions and
  certificate keys now probe each HTTPS name Caddy serves: ping.<domain>,
  each experiment's URL and the log viewer, all from the status file.
- **Not added:** HSTS headers (a policy choice, and hard to undo for a
  domain) and CAA records (an outside DNS lookup), both deferred. Pinning
  GitHub Actions is already done: every `uses:` is pinned to a commit and
  Dependabot updates them. That belongs to CI, not the box, so it's not
  a posture check. Recent npm worm waves move `npm audit` ahead of
  govulncheck in phase 2: GitHub's advisory database flags known-
  malicious versions, and Go has no install-time hooks.

### D87. The status app serves the posture report and inventory, and a page for them

Jason asked to read the inventory without SSH, and for a version that
works on a phone. The status app now serves three things, all behind
the status page's login like `status.json`:

- **`/posture.json` and `/inventory.json`**: `report.json` and
  `inventory.json` from `/var/lib/gantry/posture`, as is, for `jq`, the
  later agent, or a scanner. `seen.json` isn't served: it's the runner's
  memory of first-seen dates, and the report already carries them.
- **`/posture`**: a page in the status page's style. It shows every check,
  worst first, with all its findings, and the passing checks are folded
  into one row each. Then comes the inventory: the OS and toolchains,
  gantry's Go programs and their modules, each experiment's commit
  (linked), lockfiles and programs (any built with an older Go than the
  image's in amber, as stale-builds warns), and every package with a
  filter. The filter is the only script on the page, and the list works
  without it. The Security posture card links the page.
- **No new access.** The status experiment's sandbox could already read
  the folder: its files are world-readable, and the sandbox doesn't hide
  it. The inventory lists every package version, which is useful to an
  attacker, so these routes must stay private if the status page ever
  becomes public. They share the status page's basic auth.
- The two pages share one stylesheet (`style.html`), so they can't drift
  apart.

### D88. Every unit gantry ships is gantry-* or launch-*

D85 set the rule for new units (launch's are `launch-*`, everything else
gantry ships is `gantry-*`) and left the four older bare names for a
separate change. This is that change: `backup` → `gantry-backup`,
`drift-check` → `gantry-drift-check` (like `gantry-update-check` and
`gantry-secrets-check`), `alert@` → `gantry-alert@`, `recover@` →
`gantry-recover@`. With that, `systemctl list-units 'gantry-*' 'launch*'`
shows everything gantry added to the box, and nothing gantry ships can be
confused with a unit a package might bring.

- **Done while no alert was open** (2026-12-18). Alert issues are keyed
  by unit name, so an open `backup.service` issue would never have
  closed after the rename. Closed issues keep their old titles; that's
  history.
- **Enabling follows D28.** The renamed timers are in the preset file,
  so the image's `/etc` carries the new enable symlinks and drops the
  old ones. The `/etc` merge replays only local changes onto the new
  image's defaults, so on the box the old symlinks go and the new ones
  arrive. The timers' `Persistent=` stamps don't carry over, so each
  renamed timer first runs at its next scheduled time.
- **Unchanged:** the scripts in `/usr/libexec/gantry/` (`drift-check`,
  `checks.sh`) keep their names, since that folder already says gantry,
  and the drift unit's runtime folder follows the unit name.
- **No aliases for the old names.** The log viewer's unit list files
  units under "gantry" by prefix only, so entries left in the journal
  from the old units show under "System" until the journal rotates them
  out. They're still readable there.

### D89. A ninth tenet, and a Security page about principles

Jason, 2026-12-18:

- **Tenet 9, "Mechanism, not good intentions."** Upkeep happens because
  something runs it, not because someone remembers to. gantry already
  worked this way: the daily image build, updates applied in the reboot
  window, toolchain-bump, Dependabot, pins-check, fedora-version-check,
  and the posture deadlines. Writing it down makes it the test for new
  work: anything that needs a person should arrive as an issue or a PR,
  ideally with a deadline, never as a command someone has to remember.
  It's in the spec (Tenets), CLAUDE.md's summary, and the homepage,
  which now shows eight of the nine. Tenet 8 is about building gantry
  rather than using it.
- **The homepage's tenet titles are sharper** (Jason's wording): "Don't
  reinvent the wheel", "Minimize dependencies", "Unix philosophy",
  "Cattle, not pets", "Declarative over imperative", "Contained state",
  "Fail loudly, recover quietly", "Mechanism, not good intentions". The
  spec keeps its fuller statements; the site README maps each title to
  its tenet.
- **The Security page explains how gantry works, not what was built
  last.** The earlier page leaned on specifics: where post-quantum
  stood, the eMudhra-prompted checks, the supply chain piece by piece.
  It now follows five principles:
  - secure defaults: signed images, three ports, key-only SSH, a
    read-only OS, the crypto policy, secrets;
  - loosening a default is a reviewed code change;
  - updates by mechanism: what applies itself and what waits for
    review, in general terms;
  - experiment isolation;
  - posture checks as the guard against new threats, set against the
    drift check ("has the box changed?" against "has the world
    changed?").

  The specifics stay where they're maintained: D85 and D86, the checks
  themselves, and the box's `/posture` page. The headline is "Secure
  defaults, automated updates, proactive remediation". Three pictures
  break up the text, drawn in the site's existing style:
  - the hero is the mark three times over, as the firewall, the signed
    OS and the sandbox, with requests riding the bar in through Caddy;
  - one night on the box: checks, backup, build, apply;
  - an isolation diagram: one door, loopback, no path between
    experiments.
- **The tenets in the spec and CLAUDE.md take the site's titles.** Each
  keeps its fuller statement under the new title. Jason reviews through
  the site, so it's the blueprint: where it and the spec or code
  disagree, that's a bug to fix.
- **An audit of the site against the spec and code** (2026-12-18)
  fixed:
  - backups described without logs (homepage card and decision,
    Security timeline);
  - "One step waits for you" (major versions wait, not just Fedora);
  - the Built-in page's bots, which said toolchain PRs wait (they merge
    themselves);
  - its posture card's post-quantum emphasis;
  - a claim that a Node line arrives as a PR (it's a reminder issue;
    `NODE_MAJOR` moves by hand).
- **No automatic OS rollback is claimed.** The spec has none (Host
  updates: no greenboot). A failed update opens an issue, and rolling
  back is `bootc rollback`. Only experiments roll back on their own,
  when a health check fails.

### D90. Known vulnerabilities: npm audit and govulncheck as posture checks

(`npm-audit` was dropped with Node in D104.)

Phase 2 of the posture check (D85). Jason chose each ecosystem's own
tool over osv-scanner, and npm first, since npm is where supply-chain
attacks spread (install hooks, the 2025–2026 worm waves).

- **`npm-audit`** runs `npm audit --json --package-lock-only` in the
  folder of each experiment's `package-lock.json` or
  `npm-shrinkwrap.json` (from the inventory). `--package-lock-only`
  reads just the lockfile, with no `node_modules` and no install
  scripts, and npm runs with a throwaway home and cache.
  - Each advisory is one line, keyed by its GHSA ID, so the text doesn't
    change between runs and its clock holds.
  - **Critical** fails at once. GitHub's database rates known-malicious
    versions critical, so a compromised package fails the day it's
    known.
  - **High** warns, and fails 90 days after it first appears (the
    default Grace). npm's report gives no publication date to work
    from.
  - **Moderate and low** are counted in one line, not listed.
  - yarn and pnpm lockfiles aren't checked; no experiment uses them.
- **`govulncheck`** runs `govulncheck -mode=binary -json` on every Go
  program in the inventory: launch, the alert tool, govulncheck itself,
  and each experiment's binaries.
  - Only **symbol-level** findings are listed, meaning vulnerable code
    the program contains. Binary mode works on the stripped release
    builds too: Go keeps enough symbol information. Advisories that
    touch a module the program includes but code it doesn't use are
    counted.
  - Each listed finding fails **30 days after the advisory was
    published**. That date is in the advisory, so the deadline is fixed
    and an old, known vulnerability fails at once. Standard-library
    fixes reach the box within a day (toolchain-bump, and a toolchain
    change rebuilds every experiment), and module fixes come through
    Dependabot.
- **govulncheck in the image.** It isn't packaged by Fedora, so it's a
  `tool` dependency in `launch/go.mod` (x/vuln v1.11.0), built in the
  existing builder stage and installed at
  `/usr/libexec/gantry/govulncheck`. go.sum pins it, Dependabot moves
  it, and none of it is linked into launch.
- **Network:** both tools call out (the npm registry, vuln.go.dev). If
  either can't, the check warns with stable text, so a long outage
  eventually fails, and a missing govulncheck fails at once (a broken
  image). The service now asks for `network-online.target`, and a
  check's time limit is 5 minutes, up from 2. On the box all 15 checks
  take about 5 seconds.
- **The inventory covers all of gantry's Go programs**, adding
  `/usr/libexec/gantry/alert` and `govulncheck` to `/usr/bin/launch`.
- **Tested on the box** (2026-12-18) against a test inventory:
  - lodash 4.17.15 and minimist 1.2.0 gave one critical failure and
    three high warnings;
  - a launch built with Go 1.27.4 gave six standard-library findings,
    fixed in 1.27.5, due 2027-01-07;
  - the box's real programs (Go 1.27.5) came out clean;
  - with the scanner or the registry unreachable, the checks warned and
    claimed no clean result.

### D91. The activity feed shows built-in runs, and links commits

Jason asked for three things in the status page's activity feed (D61):
commits he can click through to, the box's own events set apart from
experiments', and more of the box's own activity, such as when the
built-ins run.

- **Built-in runs come from systemd, not from the built-ins.** Each
  sync asks `systemctl show` for the last run of each built-in service:
  backup, drift check, posture check, update check, bootc's image update,
  heartbeat and secrets check. That's when it left inactive, when it
  next settled (inactive or failed), and its `Result`. A run that ended
  since the last one recorded (`runs.json` in launch's state) becomes
  an event: "backup ran in 14s", or "backup failed after 41s
  (exit-code)", which the page marks red. No built-in changed, and no
  new tool was added: systemd already keeps this.
  - systemd keeps only each unit's last run, and only in the current
    boot. launch-sync runs every 10 minutes and the built-ins at most
    daily, so no run is missed in practice. A run that a reboot
    interrupts shows up as the reboot.
  - **The rule for which units show.** A job that does a piece of
    upkeep and finishes, where a run is news in itself, is shown. A
    unit that would flood the feed (it runs every few minutes), or whose
    work the feed or the page already shows another way, is left out.
    Shown: backup, drift check, posture check, update check, image
    update, heartbeat, secrets check. Left out: launch-sync (its work
    is the deploys already in the feed), launch-status (every minute),
    gantry-alert-flush (every 15 minutes, idle unless alerts are
    queued), gantry-alert@ and gantry-recover@ (the failure is already
    a red line, and the issue is on the Alerts card), launch@ (a
    long-running service; its health is on its card), and the
    transient launch-build units (builds are already deploy or
    failed-build lines).
  - **The rule is enforced, not remembered.** `Builtins` and
    `LeftOut` in `launch/internal/syncer/activity.go` hold the two
    lists, each left-out unit with its reason.
    `TestEveryServiceIsClassified` fails the build when a `.service`
    file in `files/usr/lib/systemd/system/` is in neither list, or when
    a list names a unit the image no longer ships. The builder stage
    copies those unit files in so the test runs where `go test` runs.
  - A run is recorded minutes after it ends, so the feed is now ordered
    by when things happened, not when they were noticed.
  - The feed keeps 100 events (was 50) and the status file carries 30
    (was 20), because built-ins add about seven a day.
- **Commits link to GitHub.** Deploys, failed builds and `launch
  rollback` events carry the short commit and its GitHub URL (`commit`,
  `commit_url` in `status.json`), and the page links the commit where
  the text names it. Events recorded before this change keep their
  text, without a link, until they age out. A health-check rollback
  names releases, not commits, so it isn't linked.
- **The box and experiments look different.** The box's events
  (updates, boots, built-in runs) carry the gantry mark, with muted
  text. An experiment's carry a dot and its name in a pill. A failed
  run turns its mark and text red. Each built-in's line links to that
  unit's log in the log viewer (D79).
- **The commit shown is still `main`'s at the time of the sync.** A
  deploy labelled with a commit that didn't touch the experiment's
  folder (because another merge landed first) is expected. Jason chose
  to keep that rather than look up the commit that last changed the
  folder.

### D92. CI fails on an action that isn't pinned to a commit SHA

Every `uses:` in the workflows was already pinned to a full commit SHA
with the version in a comment (`actions/checkout@3d3c42e… # v7.0.1`),
and Dependabot moves the pins weekly (D68). Nothing checked that it
stays that way. A tag (`@v4`) or branch (`@main`) can be moved by the
action's owner, or by whoever takes over their account, to code that
then runs with this repo's tokens. That's how the March 2025
tj-actions/changed-files compromise spread. A new workflow, or a hand
edit written the usual way, would quietly undo the pinning.

`scripts/ci/actions-pinned.sh` (now `workflow-pins.sh`, D96) runs in the build job, beside shellcheck
and the site checks, on every PR and push. It fails, with an error
annotation on the line, on any `uses:` that isn't one of these:

- `owner/repo[/path]@<40-hex SHA>`, an action or a reusable workflow;
- `./path`, an action in this repo;
- `docker://image@sha256:<64-hex digest>`.

It's a grep and a sed, not a new tool: actionlint and zizmor do this and
much more, but would be a dependency to pin and update for one rule
(tenets 1, 2 and 8). It's mechanism over good intentions (tenet 9): the
rule is enforced by the build rather than remembered in review.

Tested on the repo's eight workflows (all pass) and on a file of
deliberately bad cases: a tag, a branch, a short SHA, a docker tag and a
missing ref each fail; a reusable workflow, a quoted pin, a local action,
a docker digest and a non-list `uses:` key pass; and text containing
"uses:" inside a string is ignored.

### D93. Fixes from an outside review

Jason had another model review the codebase. Each finding was checked
against the code and the box; all five were real.

- **`launch rollback` events had no commit link (a D91 bug).** The link
  looked up the experiment's repo in the image's host.toml, which carries
  no experiments, so on the box it never found one. It now takes the repo
  from the experiment's saved source (`github.com/owner/repo/path@branch`).
  The rollback test checks the link, and asserts that the syncer under
  test, like the box, has no experiments in its host.toml.
- **A healthy experiment's problem line could read "<name>: healthy".**
  An experiment over its memory threshold, or with an open alert, but
  with no problem text fell back to its status. The line now says, in
  order: its problem, a state that isn't healthy (down, failed, not
  deployed), "memory N% of its limit", or "open alert: <unit>".
- **The status page judged the image's age, against D35.** It turned
  the verdict red once the booted image was older than
  `max_image_age_days`. D35 decided the image's age isn't the signal,
  because builds skip unchanged images and a quiet week leaves the box
  correctly on an old image. The page now shows the age without judging
  it. An update the box isn't applying is `gantry-update-check`'s alert,
  which the page already shows. `image_max_age_days` is gone from
  `status.json`; `host.toml` keeps it for `update-check`.
- **`update-check`'s hint for leaving a local build lacked
  `--enforce-container-sigpolicy`.** Following it would have left
  signature enforcement off. It now matches the README (and the README's
  `podman system prune -af`), as does the spec's first-boot step.
- **The heartbeat tried to re-enable every workflow that wasn't
  active.** GitHub keeps listing a deleted workflow as `deleted`, which
  can't be enabled, so deleting one would have failed the heartbeat every
  day. It now re-enables only `disabled_inactivity` and
  `disabled_manually`. Jason weighed re-enabling inactivity only, so a
  workflow he turns off on purpose stays off, but kept manual too:
  GitHub's inactivity disable can't be caused on demand, and a manual
  disable is how acceptance criterion 23 shows the re-enable path working.
  The filter was tested against a sample API response: inactivity and
  manual are re-enabled; active, deleted and disabled_fork are left alone.

### D94. CI runs the repo's Go experiments' tests, in the built image

Another finding from the outside review (D93). `experiments/status` has
tests (the page, its charts, its brand copies), but nothing in CI ran
them: the image's build tests only `launch/`, and the experiment's
`launch.toml` build on the box only compiles. Even the Dependabot PRs
that bump its modules ran no tests of it.

`scripts/ci/experiment-tests.sh` runs `go vet` and `go test` for every
`experiments/*/go.mod`, in the build job, right after the smoke test. It
runs them inside the image just built, with the repo mounted read-only,
so they use exactly the Go the box builds experiments with, with no
setup-go action to pin and no second Go version to keep in step. A new
Go experiment is covered without editing anything. The Containerfile
doesn't change, so neither does the image's fingerprint, and a
status-only change still doesn't reboot the box.

### D95. The repo token's expiry is watched; gitleaks is pinned by digest

Two more findings from the outside review (D93), bundled with D94.

**`launch-repo-token` expiry.** The box holds three GitHub tokens with
an expiry date. The heartbeat watched the alert token, and pins-check
watched `BOT_TOKEN`, each opening an issue 30 days ahead (D70). Nothing
watched `[launch] repo_token_file`, which lets launch-sync read private
experiment repos (D48). When it expired, private syncs would just stop.
- The heartbeat now checks it too, whenever host.toml sets the file. It
  reads the token's expiry from the header GitHub sends with any call
  the token makes, using the call pins-check already makes for
  `BOT_TOKEN`: reading the public OS repo, which needs no extra
  permission.
- Its issue, "[<host>] launch repo token expires soon", works exactly
  like the alert token's, through the same helper: it opens at 30 days,
  closes once the token is renewed, and does nothing when there's no
  header.
- The heartbeat already runs daily as root, so this is the smallest
  change. A posture check would have repeated the issue machinery the
  heartbeat already has.
- `secrets.example` and the README's secrets table name the heartbeat as
  a reader.
- Tested on the box with stub headers and a stub alert tool: 20 days
  left opens the issue, 200 days resolves it, and no header leaves it
  alone. The first real read happens at the heartbeat after this ships.

**gitleaks by digest.** `build.yml` ran gitleaks as
`ghcr.io/gitleaks/gitleaks:v8.30.1`, a tag that could be moved. It runs
over the whole repo on every PR and push, and no bot tracks it, because
Dependabot doesn't read image names in workflow `env`.
- It's now pinned as `:v8.30.1@sha256:c00b6bd0…`, the tag's digest on
  2026-12-21; v8.30.1 is still the latest release. With both, the
  digest decides what runs, and the tag documents what it is.
- pins-check gains a third pin, beside cosign and bootc-image-builder:
  a reminder when gitleaks has a newer release, closed once the pin
  catches up. A `GITLEAKS_IMAGE` line not in `<image>:<vX.Y.Z>@sha256:`
  form fails the run.
- pins-check's PR dry run now also runs on changes to `build.yml`, so a
  malformed line is caught before merge.

### D96. The pin lint covers container images too

D92's lint checked only `uses:` lines, so it missed the gitleaks image
D95 pinned. That image is run with `docker run "$GITLEAKS_IMAGE"`, and
its name was a tag in `env:`. Container images are the same risk as
actions: a moved tag runs someone else's code over the whole repo. D92
named actions only and didn't ask what else the workflows pull in.

`scripts/ci/actions-pinned.sh` is renamed `workflow-pins.sh` and also
checks container images. It fails the build on:

- a workflow value that is, in full, an image reference without
  `@sha256:<digest>`: `env:` entries such as `GITLEAKS_IMAGE` and `BIB`,
  and `image:` under `container:` or `services:`;
- a literal image without a digest in a `docker` or `podman` `run` or
  `pull`, in a workflow or in `scripts/ci/`. A `$variable` is checked
  where it's set.

Exempt:

- **gantry's own image** (`ghcr.io/jasonrdsouza/…`). Its tags are the
  point (`:stable` is what the box follows), and the box and CI verify
  its signature (D40).
- **The Containerfile's Fedora base.** Its tag is followed on purpose,
  so the daily build picks up Fedora's updates. The lint reads workflows
  and CI scripts, not the Containerfile.

Text that merely mentions an image, such as an issue body or an `echo`,
isn't a value or a run, so it isn't flagged.

Tested on the repo (20 files pass) and on fixtures. These fail: a tag in
`env:`, a quoted tag, `container.image`, `podman run` with a tag, and a
`docker run` in a script. These pass: a digest with or without a tag
and with a trailing comment, gantry's own image with and without a tag,
`docker run "$VAR"`, `podman pull` of gantry's image, a URL, text in an
`echo`, a comment, and `skopeo inspect`. Run on `build.yml` as it was on
main, it flags the old gitleaks line.

### D97. Experiments can't reach each other except through Caddy

Another finding from the outside review (D93). The Security page said a
broken or compromised experiment "can't reach the others or the box",
and the spec said experiment ports were reachable "only by Caddy".
Neither was true. Tested on the box (2026-12-21), from a throwaway unit
with an experiment's sandbox:

- **Loopback.** `curl 127.0.0.1:10000` got the private status page, HTTP
  200, with no login. Caddy enforces the login, and any local process
  could skip Caddy. That's the same loopback threat D31 cited for turning
  off Caddy's admin API.
- **Files.** Every release under `/var/cache/launch/releases` (755), the
  box's full package inventory and posture report, and `status.json`
  (all 644) were readable. Secrets, alerts and backups (700) and other
  experiments' data (DynamicUser, 700) weren't.

**Loopback: an nftables rule, matched on the connecting socket's
owner.** `/usr/share/gantry/loopback.nft`, loaded at boot by
`gantry-loopback.service` (a oneshot, before Caddy and launch-sync), in
its own table `inet gantry_loopback` beside firewalld's. It refuses
(TCP reset) any connection out through `lo` to ports 10000–10999 unless
its socket belongs to root (launch's health checks) or `caddy`. Loopback
traffic is always made on the box, so `meta skuid` always applies.
- firewalld can't match on a socket's owner, hence a table of its own.
  Loading it twice is harmless (`destroy table` first).
- Rejected: Unix sockets per experiment would change every experiment's
  "listen on `$PORT`" contract. A network namespace per experiment would
  cut off its internet access.
- **The cost:** an experiment can't call another one's port, even on
  purpose. It goes through the public URL and Caddy, and through the
  login for a private one, which is the intended path anyway.
- **The same goes for the admin account.** `curl 127.0.0.1:<port>`
  needs `sudo`. `ssh -L` straight to an experiment's port is refused,
  because sshd makes the connection as the admin. A `gantry-sandbox`
  port published in 10000–10999 would be unreachable, so
  `gantry-sandbox` refuses one with a message. The way to see an
  experiment is its URL.
- Drift check 7 now allows this table, and fails unless it holds exactly
  the image's rule. nft prints users back as UIDs, and Caddy's UID is
  allocated per box, so the check fills it in with `id -u caddy`.
- A Go test (`launch/internal/ports`) fails if the rule's port range
  differs from launch's, or if check 7 looks for a different rule. The
  builder stage copies both files in for it.
- `gantry-loopback.service` is in the activity feed's `LeftOut` (D91): it
  loads a fixed rule once at boot, and a failure is an alert.

**Files: each experiment sees only its own release.** `launch@.service`
replaces `InaccessiblePaths=` for the clones and launch's records with
`TemporaryFileSystem=/var/cache/launch:ro` plus
`BindReadOnlyPaths=/var/cache/launch/releases/%i`, so other releases,
the clones, launch's records and Caddy's routes are all absent. It also
mounts `TemporaryFileSystem=/var/lib/gantry:ro /run/gantry:ro`, so
the status file, posture report, inventory and history are absent too.
- Builds (`launch-build-<name>`) get the same treatment. They run
  third-party code, such as npm install scripts, and see only their own
  staged tree.
- **Exceptions are declared in host.toml, as paths:** `read_paths` on
  an `[[experiment]]` lists paths mounted back into its sandbox,
  read-only, rendered as `BindReadOnlyPaths=`. The status page sets
  `read_paths = ["/run/gantry", "/var/lib/gantry/posture"]`.
  - It's generic on purpose. Jason first chose a status-only flag
    (`reads_box_status`) over special-casing the name `status`, then
    preferred a list of paths, so a future experiment that needs to read
    something fits the same key rather than needing a new one.
  - **Guardrails in `launch validate`, which CI runs.** Each path must
    be clean and absolute, not `/`, and use only letters, digits and
    `. _ @ + / -`. That keeps it one literal unit-file word: no
    whitespace, quotes, `%` specifiers or `:` mount options. No
    duplicates. And it may not equal, sit inside, or sit above a
    protected path (`hostcfg.ProtectedPaths`): the secrets directory,
    `/var/cache/launch`, experiments' data (`/var/lib/launch`,
    `/var/lib/private`), homes, and `/dev`, `/proc` and `/sys`. "Above"
    catches `/etc` or `/var`, which would show what's below.
  - **Read-only, always.** There is no writable form.
  - **Unix permissions still apply inside the mount,** so the guardrails
    are a second line: secrets and alerts are 700 root and would stay
    unreadable. The guardrails stop a typo or a bad idea before the box.
  - **Name a directory for a file that's replaced by rename,** as
    `status.json` and the posture files are: a mount of the file would
    keep showing the old one. That's why the status page names
    `/run/gantry`, not the file.
  - A missing path fails the experiment's start, which opens the usual
    alert, rather than quietly mounting nothing.
- `launch shell` reads the same unit files (D33), so it gets the new
  sandbox without changes.

Tested on the box before shipping, with throwaway units and network
namespaces, never the host's firewall:
- A sandbox built this way saw only its own release, and an empty
  `/var/lib/gantry` and `/run/gantry`. The opted-in one read
  `status.json` and the posture files.
- The rule passed `nft -c`, loads twice cleanly, and prints back as
  `{ 0, 977 }`.
- Drift check 7's new logic passed with the rule loaded, and failed with
  Caddy dropped from it or the table missing.

End to end on a local build of the image (2026-12-21), with launch-sync
synced from the branch:
- `gantry-loopback` is active, and the rule printed back as `skuid != { 0, 977 }`.
- **The status unit** (which uses `read_paths`) saw, from inside its own namespace:
  - in `/var/cache/launch`, only `releases`, holding only `status`;
  - in `/var/lib/gantry`, only `posture`;
  - in `/run/gantry`, `status.json` (it read the hostname) and the gateway socket. The socket is 660 root:caddy, so it can't be used from inside.
- **The status port:** root (health checks) and caddy each got HTTP 200, and the page rendered the box's status. Caddy answered HTTPS with 401 (the login), and logged no errors dialing the status port. The admin user was refused.
- **Another experiment's sandbox** (the template's lines with `%i=gantry`) saw only its own release, and an empty `/var/lib/gantry` and `/run/gantry`. Its connection to the status port was refused at once, while `https://example.com` still returned 200.
- **A forced rebuild** of the status page succeeded in the new build sandbox.
- verify-host passed, including drift check 7's two new lines. It failed only `launch-sync.timer active`, because the timer was stopped for the test.

A first attempt locked SSH out of the box. The source was copied with
`git archive`, whose default umask of 002 made `/usr/share/gantry`
group-writable in the image, and sshd's StrictModes refused the keys
file. Changing modes on disk didn't help, because `/usr` boots from
composefs, which keeps its own copy of the metadata. The box came back
by repointing the default boot entry at the signed deployment from a
rescue VM. Local builds now come from a `git clone`, and the built
image's permissions are compared with the booted image before any
switch.

**It lands in two PRs, in order.** launch-sync reads host.toml from
`main` within minutes of a merge, but the box gets a new `launch` only
at its next image update, and `launch` rejects keys it doesn't know. So
`read_paths` in host.toml would fail every sync until then. The
first PR teaches `launch` the key and nothing else. The second, merged
once the box runs that image, sets the key for the status page and adds
the hiding and the loopback rule. The status page then gets its
exemption within one sync, before the image that hides the box's state
reaches the box.

### D98. The image build takes group and world write off what it copies from files/

Git stores only a file's executable bit, so `files/` arrives in the
build with the modes the checkout's umask gave it. CI's checkout uses
022, so its images were always right. But Fedora's default umask for
an ordinary user is 002, and so is `git archive`'s, and either gives
group-writable files and directories. `COPY files/ /` carries those
modes into the image. sshd's StrictModes then refuses the admin's keys
file, which sits under a group-writable `/usr/share/gantry`, and sudo
ignores group-writable drop-ins. Neither shows in the build, CI or the
tests. It shows only once the box has booted the image.

This happened on 2026-12-21, testing D97 with the documented local
build on the box (spec: Bring-up). SSH was locked out until the boot
entry was repaired from a rescue VM (D97 has the details).

The Containerfile now runs `chmod go-w` on every path copied from
`files/`, listed from a bind mount of `files/` right after the copy.
- Nothing in `files/` can legitimately need those bits, since git can't
  record them, so this never changes an intended mode. The image comes
  out the same from any checkout.
- Rejected: failing the build instead. The only remedy it could offer
  is "re-clone with another umask", and there's no other mistake it
  would catch.
- Rejected: `COPY --chmod`, which sets one mode for everything and
  would strip the executable bits.
- A smoke-test check backs it up: every directory from `/` down to the
  keys file, and the file itself, is owned by root and writable by no
  one else.

### D99. Lockout recovery: no boot menu on GCP; a keyboard at home

The spec named GCP's serial console as the way to reach the boot menu
and boot the previous deployment. On 2026-12-21 it didn't work (D97,
D98). The serial console shows GRUB's menu, but GRUB doesn't read keys
from it: neither arrow keys nor GRUB's own Ctrl+N and Space did
anything. The menu also shows for only about a second. The box came
back from a rescue VM, by repointing the default boot entry at the
good deployment. That procedure is now in the GCP appendix.

The GCP VM is temporary, and gantry is moving to a box at home. There,
a keyboard and screen reach the boot menu, so the documented manual
recovery works again. So:
- **No change to GRUB's serial input on the VM.** It's work for a
  machine that's going away.
- **When gantry moves home, raise GRUB's timeout** to a few seconds, so
  the menu can be caught without pressing Esc at exactly the right
  moment. It's a few seconds on every reboot, including the nightly
  update's, which nobody watches.
- **Automatic rollback on an unhealthy boot,** such as greenboot, was
  considered. It would cover a lockout while Jason is away from home.
  The spec chose against it ("Health and rollback": no greenboot), and
  that stands for now. It's worth revisiting at the move, once it's
  confirmed to work with bootc on Fedora 45.

### D100. A release that points outside itself is refused

A security audit (2026-12-22) found that launch left symlinks in
releases as they were. Caddy serves a static experiment's release
directly and follows symlinks, so a link to `/var/lib/caddy` would have
published Caddy's TLS private keys, and one to another experiment's
release would have skipped its login. The link could be committed, or
made by a compromised build. No release on the box had one.

`checkRelease` runs on the exported folder before the build, and on the
build's result before it becomes a release. It allows directories,
regular files, and symlinks that resolve inside the release through
however many links. It refuses the rest: links that lead out, every
absolute link, and pipes, sockets and devices.
- **The resolving is Go's `os.Root`,** which fails at the first step
  that would leave the directory. Comparing paths as text isn't enough,
  because a link can leave through another link.
- **The release directory itself must be real.** A build owns the
  directory above its source, so it could swap the source for a link to
  anywhere. The audit didn't mention this one.
- **Refused before the move, not after.** Whatever sits in
  `releases/<name>/<release>` gets deployed, so a check after the move
  would be too late. For the same reason, a release whose permissions
  can't be set is now removed.
- **It opens the "can't deploy" issue.** The build unit succeeded, so
  its own alert never fires. The issue names the path inside the
  release, and stays open until the folder is fixed. Like a failed
  build, a refused release isn't retried until something changes.
- **The cost:** tools that make absolute links, such as Python virtual
  environments, can't be deployed. The rule covers every experiment, not
  only static ones, because root also reads files in releases (the
  posture checks).
- Rejected: telling Caddy not to follow symlinks. Its `file_server` has
  no such setting, and `current` is itself a symlink.

### D101. Backups don't follow experiments' symlinks, and restore skips them

The nightly tar ran as root with `--dereference`, needed because
`DynamicUser` makes each `/var/lib/launch/<name>` a symlink. But that
follows every symlink, including ones an experiment makes in its own
data. A link to a host secret or another experiment's data was archived
as an ordinary file in that experiment's folder, and a restore would
have handed it over. A link to `/` would have archived the whole disk.
The security audit found this (2026-12-22). No experiment had a link.

**The backup** now follows one kind of link: an entry directly in a
`[backup]` path that leads into `/var/lib/private`, which only root can
write to. It does that by naming `<link>/.` as the thing to archive. A
plain trailing slash doesn't work: GNU tar strips it and stores only the
link, which would have been an empty backup (tested on the box).
Everything else is stored as it is.
- `--hard-dereference` stores a second hard link to a file as a file.
- A secret that isn't a plain file would now be archived without its
  contents, so the backup fails with its name, after uploading the rest.

**Restore** used to refuse the whole archive if it held one link or
special file. Tar already stored pipes and hard links that way, so one
experiment could have made every backup unusable by `launch restore`.
Now they're skipped and listed, and everything else is restored. Paths
outside the secrets and `[backup]` paths are still refused.
- **The cost:** symlinks in an experiment's data don't come back. An
  experiment that needs one should make it when it starts.
- Rejected: recreating the links that stay inside the experiment's own
  folder. It needs resolving links in a half-written tree, for something
  no experiment does (Tenet 8).
- Archives made before this may hold a second hard link, or a second
  symlink to the same file, as a hard link. Restoring one skips and
  lists those.

### D102. What launch does as root with addresses it's given

Three small fixes from the security audit (2026-12-22). In each, launch,
running as root, trusted a remote end further than it needed to.

- **Health checks don't follow redirects.** The check runs as root, which
  the loopback rule lets through (D97). An experiment could answer with a
  redirect to another experiment's port or a machine on the home network,
  and learn from its own health whether that address answered 2xx. A
  redirect now counts as unhealthy. **The cost:** a `health` path that
  redirects, say to a login page, has to be changed to one that answers
  directly.
- **The repo token goes only to github.com.** The credential helper was
  set for every host, so a repo hosted elsewhere that asked for a login
  would have been sent the GitHub token. It's now set for
  `https://github.com` alone. Private repos elsewhere never worked, since
  a GitHub token is no use there.
- **Stalled git transfers are given up** after a minute under 1 KB/s.
  launch-sync holds launch's lock while it fetches, and the nightly
  backup waits for that lock.

### D103. The posture check can't see the host's secrets

`gantry-posture.service` runs as root with the network, and some of its
checks parse files that experiments ship: lockfiles and Go programs. A
bug in one of those parsers could have read `/etc/gantry/secrets`. No
check needs a secret, so the unit now hides the directory
(`InaccessiblePaths=`). From the security audit (2026-12-22).

A future check that needs a secret should be given that one file with
`LoadCredential=`, as launch-sync is with its alert token.

Running govulncheck as an ordinary user was considered too, and waits
until the box hosts code Jason didn't write.

### D104. Node and npm leave the image; esbuild builds web pages

The image shipped Node and npm so experiments could build web pages. npm
was the riskiest thing on the box: a build ran install scripts from
hundreds of packages nobody had read. It also cost upkeep: a pinned
major line, its own bump logic, an end-of-life reminder and a posture
check, plus 233 MB in the image. No deployed experiment used any of it
(Tenets 2 and 8).

**What replaces it.** Most pages need no build at all: HTML, CSS and ES
modules, with a library copied in as one file. For TypeScript, JSX or
bundling, the image has `esbuild`. It's one Go program of 12 MB that
fetches nothing and runs no install scripts.
- **It's a `tool` dependency in `launch/go.mod`,** like govulncheck
  (D90). go.sum pins it, and none of it is linked into launch. Dependabot
  opens its updates and Jason merges them, where Node's patches used to
  merge themselves. That's acceptable for a tool that runs only in the
  build sandbox (Tenet 9 is still met: the update arrives as a PR).
- **It's listed in `toolchains.txt`,** so a new version rebuilds every
  experiment. `govulncheck` and `stale-builds` cover it too.
- The image label that lists toolchains is now set by CI from that file.
  esbuild's version isn't a build argument, and repeating it as one would
  make two places to change.

**What's lost:**
- An experiment that needs npm to build can't be built here. It has to be
  reworked, or have its output committed. Five folders in moonshots have
  a `package.json` (funes, llm_council, memory-forge, muesli, peerlink).
  None is deployed, and Jason will rework them.
- JavaScript copied into a repo gets no vulnerability alerts. `npm audit`
  only ever read npm lockfiles, and no deployed experiment had one.
- esbuild doesn't check TypeScript's types.

**What it allows:** Node was the reason experiments couldn't be denied
writable-and-executable memory. That follows in its own PR.

### D105. Builds get the runtime sandbox, and neither gets writable-and-executable memory

From the security audit (2026-12-22) and its addendum.

**Builds.** D50 said a build has the same sandbox as the experiment, but
the unit had since gained a system-call filter and more that builds
lacked. Builds run the least trusted code on the box, so they now get
all of it: `SystemCallFilter=@system-service`,
`SystemCallArchitectures=native`, `RestrictAddressFamilies=`,
`RestrictRealtime=` and `RemoveIPC=`.
- `SystemCallErrorNumber=EPERM` comes with the filter, as in the unit.
  Without it a blocked call kills the build instead of failing the call.
- `SocketBindDeny=any`: a build can't listen on a port. This would have
  broken some npm build tools, but those are gone (D104). A build that
  runs tests against a local server fails; run those in the experiment's
  own CI.
- **A test compares the two.** It fails if `launch@.service` has a
  restriction builds lack, unless the test lists why.

**Both** get `MemoryDenyWriteExecute=yes`, so memory can't be writable
and executable at once, which is how injected code usually runs. Node's
JIT was the reason it was off (D104).
- **The cost:** a program that compiles code as it runs won't work, such
  as a Go program using a WebAssembly runtime with a JIT. If one is ever
  needed, that's the time to decide whether to make it an option in
  `host.toml`.

### D106. Guardrails: what experiments may read, a live loopback test, a refused repo token

The last fixes from the security audit (2026-12-22). None closes a hole
that's open today; each catches a mistake earlier.

- **More paths `read_paths` may never reach** (D97): `/var/lib/caddy`
  (certificates' private keys), `/etc/ssh`, `/var/log/journal`, and
  gantry's alert and backup records. File permissions already guard
  most of these; the list stops a bad line in `host.toml` at CI.
- **A public experiment can't read `/var/lib/gantry/posture` or
  `/run/gantry`.** The posture report lists what's weak on the box and
  every package version. The audit named only the report, but
  `status.json` in `/run/gantry` carries the same findings. The status
  page reads both and is private; making it public now fails
  `launch validate`.
- **verify-host tries the loopback rule for real.** The drift check
  compares the rule's text. verify-host now also connects to an
  experiment's port, as root (must work) and as a throwaway user (must be
  refused).
- **A refused repo token opens an issue.** D95 reads the token's expiry
  from a header, but a revoked token gets HTTP 401 and no header, so
  nothing was said about it. The heartbeat now opens "launch repo token
  refused" on a 401 and closes it on a 200. Any other answer, such as
  GitHub being down, changes nothing. It's a separate issue from the
  expiry one because alerts are matched by title.

### D107. The log viewer has a content security policy

Deferred from the security audit (2026-12-22), added a day later.

Anyone on the internet can put text in the journal, because Caddy logs
the path of every request. The log viewer builds its page from that text,
in the browser of someone who is signed in and can read the whole
journal. It escapes everything it shows (D79), but one missed escape
would let a request's path run as script there.

- **The policy** lets the page load and connect to only its own files, so
  an injected script doesn't run and has nowhere to send anything.
  Journal responses get one that allows nothing at all.
- **The script and styles moved out of `index.html`** into `app.js` and
  `style.css`, because the policy blocks inline ones. `site-check.sh` fails if
  one comes back. The files are served `no-cache`, so a page never runs
  with an older script.
- **Not on the error page,** which has inline styles and shows no
  journal text.
- **Only the log viewer.** Experiments decide their own policy: gantry
  can't know what their pages load.

### D108. A posture check for the image signing key, and which key types work

Jason asked on 2026-12-23 whether the signing key (D40) has the weakness
the posture checks flag in other keys. It does. `cosign generate-key-pair`
makes ECDSA P-256 keys, and the NSA's advisory of 2026-12-01 steers
everyone off 256-bit elliptic curves, P-256 and Ed25519 alike. Filippo
Valsorda reads it as a classical attack, not a quantum one, with P-384 and
RSA-3072 as stopgaps until ML-DSA. The public key is in this public repo.
A forged signature isn't enough by itself: getting an image to the box
also takes write access to the GHCR package.

**Which types work was tested,** not assumed: cosign v3.1.7 signing with
CI's flags (but no transparency-log upload), throwaway keys, a local
registry, and the box's skopeo 1.25.1 with a policy shaped like ours.

| Key | The box |
| --- | --- |
| ECDSA P-256 | accepts |
| **RSA-3072, RSA-4096** | **accepts** |
| ECDSA P-384 | **refuses**: "invalid signature" |
| Ed25519 | refuses |
| ML-DSA-65 | not possible: cosign can't import the key |

- P-384 fails because containers/image always checks against a SHA-256
  digest, and cosign signs with SHA-384 for a P-384 key. cosign's own
  verify passes, so only the box's policy shows the problem.
- A policy trusting both the P-256 and an RSA-3072 key (`keyPaths`)
  accepted signatures from either, so D40's rotation steps work.
- **ML-DSA:** cosign has an open issue (5269) and a prototype PR (5270)
  aimed at v4. containers/image uses a sigstore library from before
  ML-DSA support, and would also need the new bundle format.

**The check,** `image-signing-key`, reads the trusted keys from the box's
signature policy. A 256-bit curve or RSA under 3072 warns.

**Every other key now has a check too,** so none is forgotten:

| Key | Check |
| --- | --- |
| Image signing | `image-signing-key` (new) |
| Let's Encrypt account | `acme-account-key` (new) |
| SSH keys on the GitHub account that owns this repo | `github-ssh-keys` (new) |
| Backup upload (Google service account) | `backup-upload-key` (new) |
| Site certificates and their CAs | `tls-certificates` |
| Backup encryption | `backup-encryption` |
| SSH admin and host keys | `ssh-admin-keys`, `ssh-host-keys` |

- **The account key** isn't covered by Caddy's `key_type`, and Caddy
  keeps it for good, so a better default won't replace it.
- **GitHub keys** can push to this repo, and the box runs what it builds.
  GitHub publishes them, so the check needs no token. Deploy keys aren't
  public, so they aren't covered.
- **The upload key** is a secret, which checks can't see (D103), so
  `launch backup` records its type, never the key. RSA-2048 passes: it isn't
  a 256-bit curve, it's what Google makes, and the key can only add
  objects to the bucket.

**Jason's plan (2026-12-23):** wait for vendors to change their defaults,
and change the SSH and backup keys together once Fedora allows ML-DSA SSH
keys. The usual 90-day deadline stays on these warnings on purpose:
late March 2027 is about when the large vendors plan to have moved, so
whatever hasn't been fixed by then fails, opens an issue, and gets
decided by hand.

**The two SSH checks get the same deadline,** 2027-03-23. They used to
wait on Fedora with none, because ML-DSA was the only fix they knew of.
RSA-3072 is one too, so they now accept it: an RSA-3072 or P-384 admin
key, or an sshd that offers only host keys that strong. If Fedora allows
ML-DSA first, they ask for that instead, with the usual 90 days.

### D109. sshd offers only its RSA-3072 host key, and ML-DSA when it can

Fedora's sshd creates and offers P-256, Ed25519 and RSA-3072 host keys.
The first two are on the 256-bit curves D108 is about. The box's
`sshd` drop-in now names the host keys to use: RSA-3072, and the
ML-DSA one for when it exists and Fedora's crypto policy allows it.

- **Not against Fedora's grain.** `HostKey` is the setting for this, in
  a drop-in gantry already ships. The crypto policy still decides the
  algorithms. Fedora still creates the other two keys; they sit unused,
  and deleting them would only make it create them again.
- **The costs:** gantry owns the list, so a later key type needs a PR.
  sshd logs that it can't load the ML-DSA key until there is one. A machine
  that has saved only one of the old keys sees a host key warning.
- **Each client has to forget the old keys too,** or whoever breaks one
  could still pose as the box to it. OpenSSH does that by itself after
  connecting (`UpdateHostKeys`, on by default in most setups).
- The admin key is separate, and still waits for ML-DSA (D108).

### D110. The audit's follow-up: what changed and what didn't

The auditor's second pass, after its first findings landed, sent seven
small items. None was a hole anyone outside could use. Four changed:

- **Drift check 7 compares the whole loopback table** with
  `loopback.nft`. It used to look for the one rule, and still passed with
  an extra rule ahead of it, an extra chain, a policy of drop, or the rule
  on the wrong hook.
- **`gantry-loopback` starts after `systemd-sysusers`,** since its rule
  names the `caddy` user. The image already ships that user, so this
  couldn't fail; now it doesn't depend on that.
- **The error page escapes the host name.** Caddy already refuses a Host
  header with HTML in it (400).
- **Alert keys must be plain file names.** The audit also wanted
  backslashes refused. They're allowed: systemd uses them in unit names,
  and refusing one would lose that unit's alert.

Three didn't:

- **Escaping the dates in the status page's charts:** gantry writes them
  itself, in one fixed format.
- **Dropping `docker-daemon` from the signature policy:** there's no
  Docker on the box, and anyone who could add it could edit the policy.
- **The posture count on the site:** it's a dated sample.

### D111. An experiment can have other domains

Every experiment is served at `<name>.<domain>` and nowhere else, so a
service that already has an address couldn't move here without breaking
its links. Jason wants to move cubby from another machine and keep
`cubby.dsouza.io`, which public links and scripts use.

**Now** an `[[experiment]]` entry can list `domains`. Caddy serves the
experiment at all its names, with the same exposure and a certificate
each. It's in host.toml rather than the experiment's repo, like `public`:
which names this box answers to is the box's decision (D60).

- **Not a redirect at Cloudflare,** which needs no change here but breaks
  scripts: `curl` follows none by default, and drops the password when
  told to. It would also live outside git.
- **Refused:** anything but a plain lowercase name, a name listed twice,
  and names under `<domain>`, which could take another experiment's.
- **DNS stays by hand.** gantry holds no DNS credentials, and a name
  changes about once. Point it at the box when the entry merges: until
  then Caddy can't get its certificate, and the posture check on
  certificates fails.
- **Cloudflare's proxy can stay on.** Caddy gets certificates through it
  over HTTP, and Cloudflare's SSL mode should be Full (strict). The box
  then logs Cloudflare's addresses as the visitors'.
- **The image goes first.** A box whose `launch` predates this refuses
  the key and fails every sync, so an entry can use `domains` only once
  the box runs an image that has it.
