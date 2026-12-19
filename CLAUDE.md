# gantry

Jason's image-based server OS (Fedora bootc) and the tooling around it:
the Containerfile, `host.toml`, the `launch` tool, and the CI that builds,
signs and publishes `ghcr.io/jasonrdsouza/gantry`.

## Source of truth

- `docs/spec.md` is the spec. Read the relevant section before changing
  anything; it wins over this file and over habit.
- `docs/decisions.md` records interview answers and every deviation from
  the spec, with the reason. Read it alongside the spec.
- When the spec doesn't cover something, its **Tenets** decide. In short:
  1. Don't reinvent the wheel: native Unix tools first (systemd, journald,
     sysusers, tmpfiles, firewalld, ssh, git, tar, age, curl). No cron,
     log shippers, process managers or agents.
  2. Minimize dependencies: GitHub is the control plane (code, config,
     CI, GHCR, alerts as issues, heartbeat).
  3. Unix philosophy: build our own primitives only when they earn them;
     each does one job, stays small, and its output is inspectable with
     standard commands.
  4. Cattle, not pets: the box is rebuilt from git plus a backup. A fix
     made over SSH goes back into git, or it doesn't count.
  5. Declarative over imperative: declare state in git; the box
     reconciles. Commands never hold state.
  6. Contained state: keep state small, explicit and backed up.
  7. Fail loudly (a GitHub issue), recover quietly (it closes itself);
     roll back rather than repair in place.
  8. Question the requirement before adding machinery.
  9. Mechanism, not good intentions: upkeep runs itself; what needs a
     person arrives as an issue or a PR, never a command to remember.

## bootc rules that are easy to get wrong

- `/usr` is the image (read-only, replaced on update). `/etc` persists
  with a 3-way merge. `/var` persists and the image never updates it.
- Put config in `/usr` wherever the software can read it from there. In
  `/etc`, only add new drop-in files, never edit shared ones. Never use
  `/usr/etc`.
- Declare `/var` directories with `tmpfiles.d` and users with
  `sysusers.d`. Never `RUN mkdir /var/...`.
- Enable units through presets, not `systemctl enable`.
- No secrets in the image, in git or in build args, ever.

## Working rules

- **Branches and PRs only.** Never push to `main`. Small branches, a PR per
  milestone or smaller. Jason reviews and merges.
- **Why before how.** Every PR description opens with a short mental model
  of what the change does and why it's built that way, then the details
  and how it was tested.
- **No new tools or spec deviations without a written reason.** Add the
  entry to `docs/decisions.md` first, in the same PR.
- **The spec is wrong? Say so.** Propose an edit to `docs/spec.md` in a PR
  rather than silently diverging.
- **Stop and ask before anything hard to undo:** deleting cloud resources,
  wiping disks, changing repo settings, the first switch to `:stable`.
- **Secrets:** never ask for a value, never write one anywhere (files,
  commits, PR text, logs, commands). When one is needed, give its file
  name, path on the box, owner and mode, and Jason places it. Keep
  `install/secrets.example` current.
- **Jason's steps** (GitHub settings, tokens, the GCP appendix script,
  DNS, secrets on the box): when one comes up, say exactly what to do, then
  wait.
- **Demonstrate, don't just configure.** An acceptance criterion counts
  when it has been shown working on the box or in CI, with the evidence
  in the PR.
- **Keep the site current.** `experiments/site/` (gantry.lab.dsouza.io)
  explains gantry to newcomers. When a PR changes something it describes
  (a feature, a schedule, a default, the manifest, the sandbox, what's
  backed up, a tenet), update the site in the same PR. Its README maps
  each claim to its source. Say which in the PR description: "Site:
  updated" or "Site: nothing it describes changed". The site describes
  gantry, not this box, and names no language as part of gantry.

## Layout and commands

- `files/` is copied into the image root. `launch/` is the Go source for
  the `launch` binary (CLI, sync, render, validate); the Containerfile's
  builder stage compiles it to `/usr/bin/launch`. `go test ./...` in
  `launch/` runs on the Mac and in CI.
- `launch validate host.toml`: the one schema check, used by CI and by
  the box.
- `scripts/verify-host.sh`: run on the box after every install, switch or
  upgrade.
- Testing happens on the GCP VM (`dsouza-lab`), never in local VMs:
  `podman build` there, `bootc switch --transport containers-storage
  localhost/gantry:dev`, reboot, then run `verify-host.sh`.
