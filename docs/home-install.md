# Moving home: installing the mini PC

The runbook for moving gantry from the GCP VM to the home mini PC (a
Beelink Mini S12 Pro, Intel N100). The spec's plan (Install and bring-up →
Moving home later) is a reinstall plus a restore, not a migration: the home
box is a fresh install from the ISO, given the GCP box's last backup.

The move also completes the three acceptance criteria deferred to it:
1 (installing from the ISO), 17 (a fresh host restored from the archive)
and 19 (the heartbeat alert after a long outage). Record the evidence in
`docs/acceptance.md` as each one is shown.

## 1. Before the move: work to do in git

These are PRs, done and merged before install day:

- [ ] **Backups without GCP.** At home there's no metadata server, so the
      box needs a service-account key: `[backup] credentials_file`, with
      `launch backup` minting its access token from the key (a signed JWT
      exchanged at Google's token endpoint, D5). This isn't built yet; until
      it is, `launch backup` refuses to run with `credentials_file` set
      (D62). The key is a new host secret: a key for the existing write-only
      `gantry-backup` service account, placed at
      `/etc/gantry/secrets/gcs-backup.json`, root:root 0600. Add it to
      `install/secrets.example`.
- [ ] **`host.toml` for home:**
  - `ssh_from`: the home LAN (e.g. `192.168.1.0/24`), not the home IP.
  - `[backup] credentials_file = "/etc/gantry/secrets/gcs-backup.json"`.
  - Keep `hostname = "dsouza-lab"` unless there's a reason to change it.
    The alert issue titles and the heartbeat use it, so keeping it means
    open alerts carry over cleanly.
- [ ] **The front door** (spec decision 6). Check whether the home IP is
      static. If not, add a DDNS updater before pointing DNS at home.
- [ ] **A fresh ISO** close to the day: Actions → iso → Run workflow, then
      `gh run download <run-id> -n gantry-installer-iso`. Check the
      `.sha256`. The ISO installs whatever `:stable` was when it was built,
      and the box updates itself on its first update window anyway.

## 2. BIOS settings (once, on the mini PC)

Usually Del (or F7 for the boot menu) at power-on. Record what you set in
the README's Measurements section:

- [ ] **Intel PTT** enabled (Security or Advanced → "TPM device: PTT"). This
      is the N100's firmware TPM 2.0, needed for unattended disk unlock.
- [ ] **Secure Boot** enabled, with the factory default keys. The ISO boots
      through Microsoft-signed shim.
- [ ] **Power on after AC loss** → On, so a power cut ends with the box
      booting by itself.
- [ ] **Boot order:** the internal disk first (pick the USB stick once from
      the boot menu for the install). Fast boot on if offered.

## 3. Install from the USB stick

1. Write the ISO (on the Mac, double-check the disk number):
   ```sh
   diskutil list                       # find the stick, e.g. /dev/disk4
   diskutil unmountDisk /dev/disk4
   sudo dd if=gantry-<version>-installer.iso of=/dev/rdisk4 bs=4m status=progress
   ```
2. Boot the mini PC from the stick, with a keyboard and monitor attached.
3. Anaconda starts with our kickstart (`install/iso-config.toml`). Language,
   time zone and the payload are preset. It stops at **Installation
   Destination**:
   - pick the internal disk, with automatic partitioning (btrfs);
   - tick **Encrypt my data** and set a strong passphrase. This is the
     **recovery key**: save it in the password manager before continuing.
     You'll need it whenever the TPM refuses to unlock (step 5).
4. Begin installation. It deploys the embedded image with no network, then
   switches the box to follow `ghcr.io/jasonrdsouza/gantry:stable` with
   signature enforcement. Reboot and remove the stick.
5. **Criterion 1 check:** if Anaconda *didn't* stop at the storage screen,
   or wiped a disk without asking, stop and fix `install/iso-config.toml`
   before trusting the ISO again.

## 4. First boot

The first boot asks for the LUKS passphrase at the console; the TPM comes
next. Then, over SSH from the LAN:

```sh
sudo bootc status          # ghcr.io/jasonrdsouza/gantry:stable, signature containerPolicy
ls /dev/tpmrm0 && systemd-cryptenroll --tpm2-device=list
lsblk -f                   # find the crypto_LUKS partition
```

**Enroll the TPM** so reboots unlock unattended. Binding to PCR 7 means
"the same Secure Boot state", which survives kernel and image updates:

```sh
sudo systemd-cryptenroll --tpm2-device=auto --tpm2-pcrs=7 /dev/<luks partition>
sudo systemctl reboot      # should come back with no passphrase prompt
```

Things that may need a fix here, as PRs:

- [ ] **No passphrase prompt after the reboot?** If it still asks, the
      image's initramfs may lack TPM support (dracut's `tpm2-tss` module).
      That's a Containerfile change, not a fix on the box.
- [ ] **Drift check 6 (kernel arguments).** Anaconda adds `rd.luks.uuid=…`
      (and possibly other `rd.luks.*` keys). Add those keys to the
      installer's allowed keys in `checks.sh`, with the reason, so they
      aren't flagged.
- **What this protects, and what it doesn't (decided 2026-12-11).** TPM
  unlock bound to PCR 7 protects the disk when it's separated from the box
  (a pulled drive, an RMA, e-waste). It doesn't protect against someone who
  steals the whole box and knows Linux: powered on, it decrypts itself, and
  editing the boot entry (`init=/bin/bash`) or booting another signed OS
  gets around the locked logins. Stronger options (a TPM PIN, a passphrase
  at every boot, network-bound unlock) cost unattended reboots or another
  machine; this trade-off is accepted. If the box is stolen, follow the
  README's recovery table.
- [ ] **Firmware or Secure Boot database updates** change PCR 7. The box
      will then ask for the passphrase once at the console. Afterwards,
      re-seal:
      `sudo systemd-cryptenroll --wipe-slot=tpm2 --tpm2-device=auto --tpm2-pcrs=7 /dev/<luks partition>`.

## 5. Restore from the GCP box (criterion 17)

1. On the GCP box, take a last backup: `sudo launch backup`.
2. Place the secrets on the home box: every file under
   `etc/gantry/secrets` in that archive, plus the new `gcs-backup.json`
   (step 1), with `install/secrets.example`'s one-liner.
   `gantry-secrets-check` and `verify-host` confirm them.
3. Restore each experiment's data: `docs/restore.md` step 3a, per
   directory under `var/lib/launch`. launch-sync has already cloned and
   built every experiment from `host.toml`.
4. Run `sudo launch backup` on the home box once, to prove its credentials
   work, then `verify-host` (all checks, drift included).

## 6. Cut over

1. **Router:** a DHCP reservation for the box; forward TCP 80 and 443 to
   it. Nothing else: SSH stays LAN-only (`ssh_from`). At home, firewalld is
   the only firewall in front of SSH (tested alone on GCP, criterion 13).
2. **DNS:** point `lab.dsouza.io` and `*.lab.dsouza.io` at the home IP
   (or the DDNS name). Caddy gets new certificates on first request.
   Check `ping.lab.dsouza.io` and the status page from outside, e.g. a
   phone on cellular.
3. **The heartbeat test (criterion 19):** stop the GCP VM **at least 27
   hours before** the home box's first heartbeat. `heartbeat-check` opens
   `[dsouza-lab] heartbeat missing`, and it closes itself when the home box
   (same hostname) sends its first heartbeat. Otherwise, run the GCP box
   until the home box is up, and test 19 separately.
4. **Measure** reboot-to-ready on the home box (the README's Measurements
   recipe) and replace the GCP numbers.
5. **Retire the GCP VM:** stop it, keep its last archive (the bucket keeps
   it 30 days; download a copy to keep longer), then delete the VM, its
   disk and the firewall rules. Delete them only after the home box has
   run cleanly for a while: that's the one hard-to-undo step.
6. Move dsouza-server's public services behind this box (spec step 4).
