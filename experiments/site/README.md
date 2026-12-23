# site

gantry's own website, at `gantry.<domain>` (public): what gantry is, why
it's built the way it is, the launch tool, and what's built in (D76). It's
a static experiment, so launch builds nothing and Caddy serves `public/`
as files.

- `public/index.html`, `public/launch/index.html`, `public/built-in/index.html`,
  `public/security/index.html`: the four pages, hand-written HTML sharing `public/style.css`. No build
  step, no framework. Each page sets the footer's year inline, and
  `public/motion.js` runs the animations (D84): the overview's track
  diagram, the launch liftoff and lifecycle, the built-in dial and backup
  cycle. Without it, or with reduced motion, each picture is still.
- **Brand:** the colours and type follow `brand/README.md`. The favicons are
  copies of `brand/`, and the font is the status page's copy of Space
  Grotesk (OFL, `public/fonts/OFL.txt`). A launch build sees only this
  folder, so they're copies, and `scripts/ci/site-check.sh` fails when one
  drifts from its original.
- **The screenshots** (`public/img/status-*.png`, `public/img/logs-*.png`)
  are rendered from sample data, never the live box: the status
  experiment's `testdata/ok.json`, and `logs-sample.jsonl`, a made-up
  journal served by a stand-in for gatewayd. After changing the status
  page or the log viewer, run `experiments/site/screenshot.sh` on a Mac
  with Chrome to redo them.

To preview locally: `cd experiments/site/public && python3 -m http.server`,
then open http://localhost:8000/.

## What it says

The site says what gantry does, and takes it as given that it works. So
no "this is tested" or "we've done this for real": vouching for one
feature makes a reader doubt the others. Don't bring up a problem nobody
would expect either, just to say gantry prevents it. Evidence belongs in
`docs/acceptance.md`, `docs/decisions.md` and the PRs.

## Keeping it current

The site states facts about gantry that live elsewhere in the repo. A PR
that changes one of these updates the page in the same PR (CLAUDE.md,
"Keep the site current"):

| The site says | Page | Source |
| --- | --- | --- |
| The tenets (eight of the spec's nine, under the site's own short titles: don't reinvent the wheel = 1, minimize dependencies = 2, Unix philosophy = 3, cattle not pets = 4, declarative over imperative = 5, contained state = 6, fail loudly = 7, mechanism not good intentions = 9; tenet 8, question the assumption, is about building gantry) | Overview | `docs/spec.md` → Tenets; D89 |
| The two update tracks: daily image build, signing, the nightly update window, Fedora majors wait for a merge | Overview | `.github/workflows/build.yml`, `fedora-version-check.yml`, `host.toml` `[updates]` |
| Experiments are checked every 10 minutes | Overview, launch | `host.toml` `[launch] sync_interval` |
| The eight building blocks (bootc, the repo, Actions, Issues, launch, Caddy, rollbacks, backups) | Overview | the README's "How it works" |
| The `launch.toml` fields and what's rejected | launch | `launch/internal/manifest/manifest.go`, D44, D60 |
| Addresses: `name.yourdomain` from one wildcard DNS record, a certificate each, and other `domains` set in `host.toml` | launch | spec → Networking (DNS, Other domains), D60, D111 |
| The lifecycle: build to the side, swap, health check (30 s), roll back | launch | `launch/internal/syncer/`, D50 |
| The sandbox: own user, read-only releases, one writable directory, limits, loopback only | launch | `files/usr/lib/systemd/system/launch@.service`, D50, D97; releases that link outside themselves are refused, `launch/internal/syncer/release.go`, D100; no writable-and-executable memory, D105 |
| Where state lives, what's backed up, logs kept a year | launch, Built in | spec → Experiments, D62, D63, D71 |
| What the status page shows | Built in | `experiments/status/README.md`, D61, D73, D91; the screenshot from `screenshot.sh` |
| Alerts: one issue per failure with a link to its logs (no log lines), a comment at most hourly, the offline queue, self-closing | Built in | `launch/internal/alert/`, D43, D51, D80 |
| Backups: age, write-only credentials, 30 days and a year, GCS today; `launch restore` is one command, decrypts on the laptop, streams over SSH | Built in, launch | D62, D63, D71, D82, `docs/acceptance.md` criteria 14 and 17 |
| The checks and their cadence: updates nightly (alert after 7 days), heartbeat daily, drift nightly, bots daily and weekly, cleanup monthly | Built in | the timers in `files/`, `.github/workflows/`, `host.toml`, D35, D68 |
| The tracks diagram: what flows from Fedora and from your push to the box, and alerts back to you | Overview | the same sources as the two tracks, D43 |
| The lifecycle loop: step 1 once, steps 2 to 5 every sync | launch | `host.toml` `[launch] sync_interval`, D50 |
| The day dial's times: heartbeat, update, drift and posture checks in the midnight hour (random within it), backup 03:30, image build ~04:20, reboot window 5 to 7am, toolchain check ~05:45, heartbeat watch every 6 hours, sync every 10 minutes | Built in | `host.toml` (`reboot_window`, `[backup] schedule`, `[drift] schedule`), the timers in `files/usr/lib/systemd/system/`, the crons in `.github/workflows/` |
| The backup picture: archives locked on the box, write-only bucket, kept 30 days, restored through the laptop over SSH | Built in | D62, D63, D71, D82 |
| Secure by default: signed images only (refused otherwise), guarded ports (the firewall denies by default; SSH from `ssh_from`, the web ports to Caddy, which serves HTTPS and proxies to experiments), key-only SSH for the admin user with keys from `host.toml`, password and root logins off, read-only `/usr` with SELinux enforcing, the system crypto policy with TLS 1.2+ and post-quantum key exchange, root-only secrets and the secrets check | Security | spec → Host updates (signature enforcement), Networking, State and secrets; `launch/internal/render/image.go` (sshd); D29, D50, D85 |
| Changes are code: settings come from the image and `host.toml`, changes reach the box from `main` through PRs, OS settings ship in the signed image, hand edits are reported by the nightly drift check; the `ssh_from` diff sample | Security | spec → Configuration, Drift; tenets 4 and 5 |
| Updates by mechanism: what applies itself (daily signed image applied in the reboot window, compiler releases auto-merged by toolchain-bump, experiments deployed on push with health-check rollback, certificates) and what waits for review (a Fedora major as an issue and PR, Dependabot PRs for gantry's and experiments' dependencies, reminder issues for pins and token expiry, anything loosening a default); failures open issues. No automatic OS rollback, so the page doesn't claim one | Security | spec → Host updates, CI workflows; D66, D67, D68, D70; `.github/workflows/` |
| The Security hero (the mark three times over: firewall, signed read-only OS, sandbox; requests ride the bar through Caddy), one night on the box (drift and posture checks in the midnight hour, backup 03:30, image built ~04:20, applied 05:00 to 07:00) and the isolation diagram (only the web ports reach Caddy, loopback to each experiment, other ports and unlisted SSH refused, no path between experiments) | Security | the timers in `files/usr/lib/systemd/system/`, `host.toml`, `build.yml`; spec → Networking; `launch@.service` |
| Isolated experiments: own dynamic user, one writable folder, no homes, other processes invisible, other experiments' code, private source, launch's records and the box's state hidden, loopback port open only to Caddy (a firewall rule; private ones behind basic auth), no capabilities or setuid or namespaces, a syscall filter, memory and CPU limits | Security | `files/usr/lib/systemd/system/launch@.service`, `files/usr/share/gantry/loopback.nft`, D97; spec → Networking, Experiments |
| Posture checks: drift (has the box changed?) vs posture (has the world changed?), known vulnerabilities in Go programs (D90, D104), failures open issues, warnings with deadlines (their date or 90 days), one file per check; the shortened sample output | Security | spec → Security posture; D85, D86, D90; a `sudo launch posture` run on the box (2026-12-18, before D104 took the checks from 15 to 14) |
| Posture checks (Built in): one executable per check, ok/warn/FAIL, failures open issues, warnings fail on their date or after 90 days, waiting warnings; a page beside the status page with every check and the full inventory | Built in | spec → Security posture, D85, D87, `launch/internal/posture/`, `experiments/status/posture.go` |
| Caddy's error page (in the Alerts section) | Built in | `files/usr/share/gantry/www/error.html`, D72 |
| The log viewer: journal filters, links to a line, follow, only Caddy can reach the journal | Built in, launch | `files/usr/share/gantry/logs/`, `render/services.go` (the `logs.` site), D79 |

Claims to keep honest: the whole fresh-box restore is described as done
because criterion 17 was shown on 2026-12-16 (D83). Installing from the
ISO (criterion 1) is still only built, not shown, until the move home.

