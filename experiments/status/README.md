# status

The box's status page, at `status.<domain>` (private). It renders
`/run/gantry/status.json`, which launch keeps current: launch-sync writes it
after every sync, and launch-status.timer refreshes uptime, unit states and
health checks every minute (D53). `GET /status.json` returns the file as is.

It's also gantry's test experiment: the acceptance checks in
`docs/acceptance.md` add it, change it, break it and remove it.

Run it locally against a sample file:

    STATUS_FILE=testdata/status.json PORT=8080 go run .
