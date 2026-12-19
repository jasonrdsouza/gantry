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

## Keeping it current

The site states facts about gantry that live elsewhere in the repo. A PR
that changes one of these updates the page in the same PR (CLAUDE.md,
"Keep the site current"):

| The site says | Page | Source |
| --- | --- | --- |
| The tenets (seven of the spec's eight; the eighth is about building gantry) | Overview | `docs/spec.md` → Tenets |
| The two update tracks: daily image build, signing, the nightly update window, Fedora majors wait for a merge | Overview | `.github/workflows/build.yml`, `fedora-version-check.yml`, `host.toml` `[updates]` |
| Experiments are checked every 10 minutes | Overview, launch | `host.toml` `[launch] sync_interval` |
| The eight building blocks (bootc, the repo, Actions, Issues, launch, Caddy, rollbacks, backups) | Overview | the README's "How it works" |
| The `launch.toml` fields and what's rejected | launch | `launch/internal/manifest/manifest.go`, D44, D60 |
| The lifecycle: build to the side, swap, health check (30 s), roll back | launch | `launch/internal/syncer/`, D50 |
| The sandbox: own user, read-only releases, one writable directory, limits, loopback only | launch | `files/usr/lib/systemd/system/launch@.service`, D50 |
| Where state lives, what's backed up, logs kept a year | launch, Built in | spec → Experiments, D62, D63, D71 |
| What the status page shows | Built in | `experiments/status/README.md`, D61, D73; the screenshot from `screenshot.sh` |
| Alerts: one issue per failure with a link to its logs (no log lines), a comment at most hourly, the offline queue, self-closing | Built in | `launch/internal/alert/`, D43, D51, D80 |
| Backups: age, write-only credentials, 30 days and a year, restores tested, GCS today; `launch restore` is one command, decrypts on the laptop, streams over SSH | Built in, launch | D62, D63, D71, D82, `docs/acceptance.md` criteria 14 and 17 |
| The checks and their cadence: updates nightly (alert after 7 days), heartbeat daily, drift nightly, bots daily and weekly, cleanup monthly | Built in | the timers in `files/`, `.github/workflows/`, `host.toml`, D35, D68 |
| The tracks diagram: what flows from Fedora and from your push to the box, and alerts back to you | Overview | the same sources as the two tracks, D43 |
| The lifecycle loop: step 1 once, steps 2 to 5 every sync | launch | `host.toml` `[launch] sync_interval`, D50 |
| The day dial's times: heartbeat, update, drift and posture checks in the midnight hour (random within it), backup 03:30, image build ~04:20, reboot window 5 to 7am, toolchain check ~05:45, heartbeat watch every 6 hours, sync every 10 minutes | Built in | `host.toml` (`reboot_window`, `[backup] schedule`, `[drift] schedule`), the timers in `files/usr/lib/systemd/system/`, the crons in `.github/workflows/` |
| The backup picture: archives locked on the box, write-only bucket, kept 30 days, restored through the laptop over SSH | Built in | D62, D63, D71, D82 |
| The supply chain: signed image refused otherwise, toolchains in the image with a bump bot, experiments built on the box from lockfiles, the inventory | Security | spec → Host updates, Security posture; D40, D85; `toolchain-bump.yml` |
| Posture checks: one executable per check, ok/warn/FAIL, failures open issues, warnings fail on their date or after 90 days, waiting warnings; a page beside the status page with every check and the full inventory | Security, Built in | spec → Security posture, D85, D87, `launch/internal/posture/`, `experiments/status/posture.go` |
| Where post-quantum stands (TLS and SSH key exchange, CA and leaf keys, backups, SSH keys waiting on Fedora) and the sample `launch posture` output | Security | D85's first run (2026-12-18); rerun `sudo launch posture` before changing these |
| Trust and age (eMudhra, renewal against the certificate's lifetime, the issuing CA, distrusted roots only NSS honors, canary sites, Fedora's end of life, old Go builds) and the sample's counts | Security | D86, its run on the box (2026-12-18); `files/usr/lib/gantry/posture.d/` |
| Defense in depth: three ports, SSH from `ssh_from` only, the sandbox, root-only secrets and the secrets check, read-only OS and the drift check | Security | spec → Networking, State and secrets, Drift; D50 |
| Caddy's error page (in the Alerts section) | Built in | `files/usr/share/gantry/www/error.html`, D72 |
| The log viewer: journal filters, links to a line, follow, only Caddy can reach the journal | Built in, launch | `files/usr/share/gantry/logs/`, `render/services.go` (the `logs.` site), D79 |

Claims to keep honest: the whole fresh-box restore is described as done
because criterion 17 was shown on 2026-12-16 (D83). Installing from the
ISO (criterion 1) is still only built, not shown, until the move home.

