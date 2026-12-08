# Acceptance criteria: evidence log

The spec's acceptance criteria (docs/spec.md), each with its status and
the evidence that shows it working, not just configured. Updated as
milestones land. Milestone 8 fills in the rest and re-checks everything.

Status: ✅ demonstrated · 🟡 partly demonstrated · ⏳ not yet (milestone shown)

Runs: `https://github.com/jasonrdsouza/gantry/actions/runs/<id>`. Issues and
PRs are on this repo. Times are America/New_York unless marked UTC.

| # | Criterion | Status | Evidence |
|---|---|---|---|
| 1 | Installing from the ISO gives a working host; the only manual step is placing secrets | ⏳ M8 | The GCP host was installed with `bootc install to-existing-root` (2026-12-02, D24/D25), not the ISO. The ISO path is demonstrated at the move home, or in M8 |
| 2 | A commit to `main` reaches the host and reboots it within one timer cycle, unattended | ✅ | #16 merge build (run 47364243881) moved `:stable` to `20261204.9d8bbff` at ~10:27 on 2026-12-04. The box's timer fired at 12:40, staged 13 changed layers (216.5 MB) at 12:42:27, and booted the image at 12:43:17. No human step. The next publish (the 2026-12-05 daily, run 47552254770) also arrived unattended (booted 16:42) |
| 3 | A scheduled build with no changes publishes nothing and causes no reboot | ✅ | Run 46317031234 (2026-11-29): rebuilt from scratch, fingerprint `fb2fc590…` matched `:stable`, push skipped ("Image unchanged from :stable"). The 2026-12-04 18:09 schedule also skipped. Builds that *did* change (Fedora updates) published, as intended |
| 4 | A newer Fedora major opens an issue and a bump PR; the host doesn't change until it's merged | ⏳ M7 | |
| 5 | A failed build opens an issue | ✅ | #17 `build failed on main`, opened by the `report` job on 2026-12-04 (run 47364243881, the CI credentials bug fixed in #18). It was closed by a closing keyword in #18 rather than by the recovery path (D43) |
| 6 | `bootc rollback` returns to the previous image, and all services come back | ⏳ M8 | Not yet demonstrated |
| 7 | The image checks find no secrets and no `/var` content beyond empty directories | ✅ | `scripts/ci/check-image.sh` on every build, plus the "Image checks catch violations" step, which builds a deliberately bad image (secrets dir and a `/var` file) and requires the check to fail it |
| 8 | An anonymous pull works, and the host refuses an unsigned image | ✅ | Anonymous tag list and manifest fetch: HTTP 200 (2026-11-29, D22). Refusals on the box, 2026-12-06, enforced (D40/D41): `bootc switch …:sha-60a645b` → `cryptographic signature verification failed`. **Upgrade:** `:sigtest` signed (run 47675432630) and then unsigned (run 47675690275) → `bootc upgrade` → `A signature was required, but no signature exists`. `podman pull` of an unsigned gantry image and of `docker.io/library/alpine` are refused too |
| 9 | Reboot-to-ready time is measured and recorded in the README | 🟡 M8 | `systemd-analyze`: 53.6 s (2.0 s kernel + 5.0 s initrd + 46.6 s userspace) on 2026-12-02. Port 22 answered 56 s after an update reboot. Not yet in the README, and BIOS notes are for the home box |
| 10 | The README covers rebuild-from-scratch, recovery and the secrets list | ⏳ M8 | `install/secrets.example` exists |
| 11 | `status` ships end to end: `launch add` starts it, a commit to its folder rebuilds within one sync, a commit elsewhere does nothing, `launch rm` stops it, no reboot (D54) | 🟡 | 2026-12-08, all on `main`, no reboot. **Add:** #37 (`launch add`, auto-merged) → built, deployed and healthy within one sync. **Commit elsewhere:** #36 (docs only) merged 11:37; the 11:46 sync saw commit `8eeb0fc`, kept release `1dabd34993ca`, no build, no restart. **Rm:** #38 → within one sync the unit stopped, its Caddy site and certificate went away, its data was kept. **Re-add:** #40 → back and healthy, 401 from outside. **Pending:** a commit to `experiments/status/` on `main` rebuilding it (the first status dashboard PR) |

| 12 | Experiments can't read each other's data, write outside their state directory, or reach home directories; a broken build leaves the previous version running | ✅ | 2026-12-07, dev image, `status` and `other` deployed (#34): from inside `status`'s sandbox (`launch shell`, same user and SELinux context), the other experiment's data and directory, `/home/jason`, `/root`, secrets, launch's clones and state and other processes are denied; writing `/etc`, `/usr` or its own release fails; only its own state directory is writable. A broken build kept the old release serving, opened #33, and reverting closed it (D58). Go tests cover both |

| 13 | From the internet only 80/443 answer and 80 only redirects; SSH only from `ssh_from`; a private experiment returns 401 without the credential, works with it from any network, has a valid certificate; password, keyboard-interactive and root SSH are refused; a key added on the box doesn't work | 🟡 | 2026-12-02/03, from the internet: 22/80/443 open (22 from the home IP), 2019/5353/8080 closed; `http://` → 308 to https. SSH password, keyboard-interactive, `root` and other users are refused (server offers only `publickey`). **Private experiment:** `status.lab.dsouza.io` returned 401 without credentials and with wrong ones, with a valid Let's Encrypt cert (2026-12-07, #34; again 2026-12-08 after #40, and `status-two` during #39's test); a public experiment answered 200. **Pending:** SSH from a non-`ssh_from` address, logging in to a private experiment with the credential from another network, and a key added on the box being ignored |

| 14 | A nightly archive lands in the bucket, and a restore drill brings an experiment's data back with the off-box age key | ⏳ M6 | |
| 15 | A forced failure in host updates, experiment sync or build, and backup each opens an issue | 🟡 | Host updates: #9 (2026-12-02/03), forced `bootc-fetch-apply-updates` failure, closed by the next real run. **Sync:** #32 (2026-12-07, a test binary SELinux couldn't execute), closed by the next good sync. **Build:** #33 (a broken build), closed when the commit was reverted (D58). Backup: M6 |

| 16 | Hand edits to `/etc`, a directory in `/var/lib`, a user systemd unit, an extra enabled service, a runtime-only firewall change, SELinux set permissive, a writable `/usr`, a new user or password, an sshd drop-in or a setuid file in `/var` are each flagged by the drift check within a day; an invalid `host.toml` is rejected with an alert while the previous config stays live | ⏳ M5/M6 | Running on a local build is already alerted by `gantry-update-check` (#12, D38) |
| 17 | Wiping `/var/cache/launch` and rebooting restores every experiment from `host.toml` alone; on a fresh host, the latest archive restores every experiment's data and secret | 🟡 | **Wipe:** 2026-12-08 13:33, stopped launch's timers, `rm -rf /var/cache/launch` (15 MB: clones, releases, state, ports, Caddy routes), rebooted. 57 s after boot `status` was re-cloned, rebuilt to the same release (`6ab19776598a`), healthy, and 401 from outside; `verify-host` passed, no issues. **Fresh host from the archive:** M6 |

| 18 | A crash-looping experiment gives one issue with at most one comment per hour, closing itself once healthy | ✅ | 2026-12-07, an experiment that crashed 40 s after each start (#34): one issue (#31), no repeat comments over 6 failures and the start limit, stayed open through 3 syncs after the fix deployed, and closed itself after 10 stable minutes (D57). #30 is the pre-D57 behaviour (it flapped). Transient-unit and offline-queue evidence: #8, #14, #11, #15 |

| 19 | With the box powered off for 27 hours, the heartbeat workflow opens an issue | 🟡 | `heartbeat-check.yml` OK path ran 2026-12-04 (heartbeat 8 h old, no issue). The 27-hour power-off needs a day of downtime, scheduled by Jason |
| 20 | Logs from before an update reboot are still readable with `launch logs` after it | ✅ | 2026-12-08: after the reboot at 13:33, `launch logs status` (no sudo) showed `status`'s lines from both boots (13:32:46 before, 13:35:03 after), under `-- Boot` separators |

| 21 | A new Go patch release becomes an auto-merged PR, lands on the box, and every Go experiment rebuilds, with no manual step | ⏳ M7 | |
| 22 | A downloaded log archive decrypts and opens with `journalctl --directory`; consecutive nights don't repeat journal files | ⏳ M6 | |
| 23 | Manually disabling `build.yml` gets it re-enabled by the next heartbeat | 🟡 | The heartbeat lists workflows and re-enables any inactive one ("workflows all active" each run). Disabling `build.yml` needs Jason (the agent was blocked from disabling workflows) |

## Also demonstrated (not in the spec's list)

- **Verify before publishing (D42):** the 2026-12-05 daily build (run 47552254770) pushed, signed, verified the digest with the box's policy, and only then moved `:stable`.
- **Local builds can't be forgotten (D38):** #12 opened by itself while the box sat on a local build overnight, and closed when it was back on `:stable`.
- **No secrets in the journal (D31):** `verify-host` checks it every run.
