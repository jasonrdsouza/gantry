# Restoring from a backup

Each night `backup.service` uploads two archives to the `[backup]` bucket
(spec: Backups, D62):

| Object | What's in it | Kept |
| --- | --- | --- |
| `gantry-<UTC time>.tar.gz.age` | `/etc/gantry/secrets` and every `[backup] paths` entry (`/var/lib/launch`: each experiment's data) | 30 days |
| `logs/gantry-logs-<UTC time>.tar.gz.age` | the journal files closed since the previous night | 365 days |

The box can only create objects. Reading them takes your own Google
account, and decrypting them takes the age private key, which lives in
your password manager and never on the box. Everything below runs on the
laptop unless it says "on the box".

## 0. Prerequisites (laptop)

- `gcloud` signed in to an account that can read the bucket.
- `age` (`brew install age`).
- The age identity: the `AGE-SECRET-KEY-1…` line from the password
  manager, in a file only you can read, for the length of the restore:

  ```sh
  install -m 600 /dev/null ~/gantry-age.key
  # paste the key into ~/gantry-age.key with your editor
  ```

  Delete it at the end (step 5).

## 1. Find and download an archive

```sh
gcloud storage ls -l gs://dsouza-lab-backups/ | sort -k2 | tail -3
gcloud storage cp gs://dsouza-lab-backups/gantry-<time>.tar.gz.age .
```

## 2. Decrypt and unpack into a scratch directory

```sh
mkdir restore
age -d -i ~/gantry-age.key gantry-<time>.tar.gz.age | tar -xz -C restore
find restore -maxdepth 4
```

You get `restore/etc/gantry/secrets/…` and
`restore/var/lib/launch/<name>/…`. Experiments' directories are real
directories here: on the box each is a symlink into
`/var/lib/private/launch/` (DynamicUser), and the archive follows it.

## 3a. Bring one experiment's data back (box running)

Copy the experiment's directory to the box and swap it in while the
experiment is stopped. launch-sync is held off for the duration, so it
can't restart the experiment halfway through.

```sh
name=status
tar --no-mac-metadata --no-xattrs -C restore/var/lib/launch -c "$name" | ssh <box> "cat > /var/tmp/restore-$name.tar"
ssh -t <box> "
  set -e
  sudo systemctl stop launch-sync.timer launch@$name.service
  if sudo test -e /var/lib/private/launch/$name; then
    sudo mv /var/lib/private/launch/$name /var/lib/private/launch/$name.before-restore
  fi
  sudo tar -C /var/lib/private/launch -xf /var/tmp/restore-$name.tar
  sudo systemctl start launch@$name.service launch-sync.timer
  rm /var/tmp/restore-$name.tar
"
ssh <box> launch ls
```

systemd gives the restored files to the experiment's dynamic user when it
starts. Once the experiment looks right, remove
`/var/lib/private/launch/<name>.before-restore`.

## 3b. Rebuild a lost box (fresh host)

1. Install the box from the image (spec: Install and bring-up) and let
   it boot. With no data yet, launch-sync clones and builds every experiment in
   `host.toml`, and they start with empty data directories.
2. Put each secret back: for every file under `restore/etc/gantry/secrets`,
   place it at the same path on the box, root:root, mode 0600
   (`install/secrets.example` has the one-liner), then
   `sudo systemctl restart caddy`.
3. Restore each experiment's data with step 3a, once per directory under
   `restore/var/lib/launch`.
4. Run `scripts/verify-host.sh` on the box.

## 4. Read archived logs

```sh
mkdir logs
for f in gantry-logs-*.tar.gz.age; do
  age -d -i ~/gantry-age.key "$f" | tar -xz -C logs
done
```

Each night's archive holds only files closed since the previous one, so
untarring several into one directory gives the whole history with no
repeats. `journalctl` isn't on macOS, so read them on the box: the
decrypted files carry nothing the box can't already see, and copying them
there keeps the key on the laptop.

```sh
tar --no-mac-metadata --no-xattrs -C logs -c . | ssh <box> 'mkdir -p /var/tmp/logs && tar -C /var/tmp/logs -x'
ssh <box> journalctl --directory=/var/tmp/logs -u launch@status --no-pager
ssh <box> rm -rf /var/tmp/logs
```

## 5. Clean up

```sh
rm -f ~/gantry-age.key
rm -rf restore logs gantry-*.tar.gz.age
```
