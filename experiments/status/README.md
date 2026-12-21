# status

The box's status page, at `status.<domain>` (private). It renders
`/run/gantry/status.json`, which launch keeps current: launch-sync writes it
after every sync, and launch-status.timer refreshes uptime, unit states and
health checks every minute (D53). `GET /status.json` returns the file as is.

It's also gantry's test experiment: the acceptance checks in
`docs/acceptance.md` add it, change it, break it and remove it.

## What it shows (D61)

Mobile first, one server-rendered page that refreshes itself every minute
(no JavaScript):

1. **A verdict:** "All good", or how many problems (red) and warnings
   (amber), each linking to where it shows. An experiment and its open
   alert count once.
2. **Host:** disk (`/var`), memory and load as bars, plus the image, its
   age, any update staged for the next boot, the rollback image, Fedora
   and the kernel.
3. **Alerts:** the GitHub issues the box has open.
4. **Security posture (D85):** how many posture checks pass, and each
   warning or failure with when it fails (or what it's waiting for) and a
   link to why. Failures, warnings due within 14 days and a report over 3
   days old reach the verdict; the posture unit's alert counts with them,
   not separately. It links the posture page.

`GET /posture` is the posture page (D87): every check, worst first, with
all its findings (passing ones folded away), then the inventory: the OS
and toolchains, gantry's Go programs and their modules, each experiment's
commit, lockfiles and programs (any built with an older Go than the
image's marked), and every package, with a filter. `GET /posture.json`
and `GET /inventory.json` return `report.json` and `inventory.json` from
`/var/lib/gantry/posture` (`POSTURE_DIR`) as is; `seen.json` isn't served,
since the report carries each finding's first-seen date.
5. **Experiments:** health, access, deployed commit and when, restarts,
   memory against its limit, and the problem with the command to run.
6. **Activity:** newest first. The box's own events (boots, image
   updates, and each built-in's runs, linked to its log) carry the
   gantry mark. An experiment's (deploys, rollbacks, failed builds,
   removals) carry its name, with the commit linked to GitHub (D91).

The judgement (thresholds, what counts as a problem) is in `view()` in
`main.go`, which the tests cover; `page.html` is layout only.
Thresholds: disk and memory warn at 80% and are problems at 90%; load
warns at 1 per CPU and is a problem at 2; the page warns when the file
is over 3 minutes old. The image's age is shown but never judged: builds
skip unchanged images, so an old image can be the right one, and an
update the box isn't applying is `gantry-update-check`'s alert (D35, D93).

## Running it locally

Against a sample with problems, or one where all is well:

    STATUS_FILE=testdata/status.json POSTURE_DIR=testdata/posture PORT=8080 go run .
    STATUS_FILE=testdata/ok.json PORT=8080 go run .

To render both samples to HTML (for screenshots):

    PREVIEW_DIR=/tmp/preview go test -run TestWritePreview .
