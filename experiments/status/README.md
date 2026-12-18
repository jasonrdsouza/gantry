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
   not separately.
5. **Experiments:** health, access, deployed commit and when, restarts,
   memory against its limit, and the problem with the command to run.
6. **Activity:** deploys, rollbacks, failed builds, removals, boots and
   image updates, newest first.

The judgement (thresholds, what counts as a problem) is in `view()` in
`main.go`, which the tests cover; `page.html` is layout only.
Thresholds: disk and memory warn at 80% and are problems at 90%; load
warns at 1 per CPU and is a problem at 2; the image is a problem past
`max_image_age_days`; the page warns when the file is over 3 minutes old.

## Running it locally

Against a sample with problems, or one where all is well:

    STATUS_FILE=testdata/status.json PORT=8080 go run .
    STATUS_FILE=testdata/ok.json PORT=8080 go run .

To render both samples to HTML (for screenshots):

    PREVIEW_DIR=/tmp/preview go test -run TestWritePreview .
