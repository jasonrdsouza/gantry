# shellcheck shell=bash
# gantry's host checks (spec: Drift, D59, D65): one function per check,
# each printing "ok", "warn" or "FAIL" lines and setting fail=1 on a
# failure. Sourced, never run: gantry-drift-check runs them all daily, and
# verify-host sources the copy in the booted image, so both always check
# the box against that image's expectations. Read-only throughout.
#
# Each area belongs to one check, so a change is reported once: check 1
# (/etc) leaves the account files to 9, /etc/systemd to 5 and
# /etc/selinux to 10.
#
# Allowlists: host decisions come from host.toml [drift], rendered into
# drift.conf. Facts about the image itself (what the installer, ostree or
# Fedora leave behind) are listed here, each with its reason. A finding is
# fixed by undoing it or putting it in git, never by allowlisting it on
# the box.

GANTRY_DRIFT_CONF=${GANTRY_DRIFT_CONF:-/usr/share/gantry/drift.conf}
fail=${fail:-0}
ok()   { echo "ok   $*"; }
warn() { echo "warn $*"; }
bad()  { echo "FAIL $*"; fail=1; }
check() { local d=$1; shift; if "$@" >/dev/null 2>&1; then ok "$d"; else bad "$d"; fi; }

# conf KEY: every value of KEY in drift.conf, one a line.
conf() { awk -v k="$1" '$1 == k { sub(/^[^ ]+ /, ""); print }' "$GANTRY_DRIFT_CONF"; }

# matches PATH PATTERN...: PATH equals a pattern (shell glob), or is
# inside a directory a pattern names.
matches() {
  local p=$1 pat; shift
  for pat in "$@"; do
    # shellcheck disable=SC2053 # the pattern is a glob on purpose
    [[ $p == $pat || $p == $pat/* ]] && return 0
  done
  return 1
}

# ostree's list of /etc files that differ from the image ("M path",
# "A path", "D path"), computed once per run.
config_diff() {
  [ -n "${_config_diff+x}" ] || _config_diff=$(ostree admin config-diff 2>&1) || _config_diff="ERROR $_config_diff"
  printf '%s\n' "$_config_diff"
}

describe() { case $1 in A) echo added ;; D) echo deleted ;; *) echo changed ;; esac; }

# 1. /etc files changed from the image, beyond the allowlists.
check_etc() {
  local builtin=(
    # Checked by content in 9: sysusers rewrites them at every boot.
    /etc/passwd /etc/passwd- /etc/group /etc/group- /etc/shadow /etc/shadow- /etc/gshadow /etc/gshadow-
    # Owned by 5 (units) and 10 (SELinux).
    /etc/systemd /etc/selinux
    # Written once by the installer.
    /etc/fstab /etc/locale.conf /etc/vconsole.conf
    # Stamps: systemd's ConditionNeedsUpdate, rpm-ostree's one-off fixup.
    /etc/.updated /etc/.rpm-ostree-shadow-mode-fixed2.stamp
    # Regenerated from the image's CA bundle by update-ca-trust at boot.
    /etc/pki/ca-trust/extracted
    # Created by the image's tmpfiles.d (their contents are host.toml's).
    /etc/gantry /etc/gantry/secrets
  )
  local allow st p n=0
  mapfile -t allow < <(conf etc_allow)
  while read -r st p; do
    [ -n "$st" ] || continue
    if [ "$st" = ERROR ]; then bad "etc: ostree admin config-diff failed: $p"; return; fi
    matches "/etc/$p" "${builtin[@]}" "${allow[@]}" && continue
    bad "etc: /etc/$p $(describe "$st") on the box (not from the image)"; n=$((n + 1))
  done < <(config_diff)
  [ $n -eq 0 ] && ok "etc: no changes from the image beyond the allowlist"
}

# 2. Booted exactly the image host.toml names, unlayered, unpinned, and
#    still enforcing signatures. With CHECKS_LOCAL_OK set (verify-host),
#    a local test build is a warning rather than a failure (D38).
check_deployment() {
  local want st img sig layers
  want=$(conf image)
  if ! st=$(bootc status --format=json 2>/dev/null); then bad "deployment: bootc status failed"; return; fi
  img=$(jq -r '.status.booted.image.image | "\(.transport):\(.image)"' <<< "$st")
  if [ "$img" = "registry:$want" ]; then
    ok "deployment: booted $want"
    sig=$(jq -r '.status.booted.image.image.signature // "none"' <<< "$st")
    if [ "$sig" = containerPolicy ]; then ok "deployment: signatures enforced (containerPolicy)"
    else bad "deployment: signatures not enforced (signature: $sig); switch with --enforce-container-sigpolicy"; fi
  elif [ -n "${CHECKS_LOCAL_OK:-}" ] && [[ $img == containers-storage:* ]]; then
    warn "deployment: booted a local build ($img); switch back to $want when testing is done"
  else
    bad "deployment: booted $img, not $want"
  fi
  check "deployment: image policy rejects by default" jq -e '.default == [{"type": "reject"}]' /usr/share/containers/policy.json
  check "deployment: no /etc/containers/policy.json overriding the image's" test ! -e /etc/containers/policy.json
  if jq -e '[.status.booted, .status.rollback, .status.staged] | any(.pinned? == true)' <<< "$st" >/dev/null; then
    bad "deployment: a deployment is pinned (ostree admin pin --unpin)"
  else ok "deployment: nothing pinned"; fi
  layers=$(rpm-ostree status --json 2>/dev/null | jq -r '.deployments[] | select(.booted)
    | [."requested-packages", ."requested-local-packages", ."requested-base-removals"] | flatten | join(" ")')
  if [ -z "$layers" ]; then ok "deployment: no local package layers"
  else bad "deployment: local package changes: $layers"; fi
}

# 3. /var/lib and /var/cache entries nothing declares: not the image's
#    tmpfiles.d, a unit's StateDirectory/CacheDirectory, or var_allow.
check_var() {
  local builtin=(
    # openssh-server's one-off host key migration stamp.
    /var/lib/.ssh-host-keys-migration
    # launch's builds: transient units (systemd-run), so no unit file
    # declares their CacheDirectory.
    /var/cache/launch-build
  )
  local allow declared base e n=0
  mapfile -t allow < <(conf var_allow)
  declared=$( {
    systemd-tmpfiles --cat-config 2>/dev/null | awk '$1 !~ /^#/ { print $2 }'
    grep -rhoE '^(StateDirectory|CacheDirectory)=.*' /usr/lib/systemd/system /etc/systemd/system /run/systemd/system 2>/dev/null \
      | cut -d= -f2 | tr ' ' '\n' | sed -E 's/:.*//' | while read -r d; do [ -n "$d" ] && echo "/var/lib/$d" && echo "/var/cache/$d"; done
  } | grep -E '^/var/(lib|cache)/' | sed -E 's#^(/var/(lib|cache)/[^/]+).*#\1#' | sort -u)
  for base in /var/lib /var/cache; do
    while read -r e; do
      [ -n "$e" ] || continue
      grep -qxF "$base/$e" <<< "$declared" && continue
      matches "$base/$e" "${builtin[@]}" "${allow[@]}" && continue
      bad "var: $base/$e is declared by nothing in the image"; n=$((n + 1))
    done < <(ls -A "$base")
  done
  [ $n -eq 0 ] && ok "var: every /var/lib and /var/cache entry is declared"
}

# 4. Files in the admin's and root's home directories beyond home_allow.
#    Directories alone are ignored; files and symlinks count.
check_homes() {
  local builtin=(
    # Fedora's build manifest, in root's home since install.
    buildinfo
  )
  local allow admin h prune pat f n=0
  mapfile -t allow < <(conf home_allow)
  admin=$(conf admin)
  for h in "/var/home/$admin" /var/roothome; do
    [ -d "$h" ] || continue
    prune=()
    for pat in "${builtin[@]}" "${allow[@]}"; do prune+=(-path "$h/$pat" -prune -o); done
    while read -r f; do
      [ -n "$f" ] || continue
      matches "$f" "${builtin[@]}" "${allow[@]}" && continue
      bad "homes: $h/$f is not in home_allow"; n=$((n + 1))
    done < <(find "$h" -mindepth 1 "${prune[@]}" \( -type f -o -type l \) -printf '%P\n' 2>/dev/null)
  done
  [ $n -eq 0 ] && ok "homes: nothing beyond home_allow"
}

# 5. Units enabled or added outside the image: in /etc/systemd (where the
#    image's presets put their symlinks, so ostree sees any change), or
#    for this boot only in /run/systemd/system (systemctl enable --runtime,
#    or a unit file dropped there). launch's rendered drop-in directories
#    belong there; generators (bootc's) use /run/systemd/generator*, which
#    isn't checked. User units in homes are check 4's.
check_units() {
  local st p rt n=0
  while read -r st p; do
    [[ $p == systemd/* ]] || continue
    bad "units: /etc/$p $(describe "$st") on the box (not from the image)"; n=$((n + 1))
  done < <(config_diff)
  rt=$(find /run/systemd/system -mindepth 1 \( -type l -o \( -type f -not -path '*.d/*' \) \) -printf '%P ' 2>/dev/null)
  if [ -n "$rt" ]; then bad "units: added for this boot only in /run/systemd/system: $rt"; n=$((n + 1)); fi
  [ $n -eq 0 ] && ok "units: only the image's units are enabled"
}

# 6. Kernel arguments beyond what the installer set and the image's
#    kargs.d adds.
check_kargs() {
  # Set by the installer and bootc for every boot: which kernel and root,
  # the deployment, and the serial console.
  local keys=" BOOT_IMAGE root rootflags rw ro boot ostree console " extra="" w f
  local image=()
  for f in /usr/lib/bootc/kargs.d/*.toml; do
    [ -e "$f" ] || continue
    mapfile -t -O "${#image[@]}" image < <(grep -oE '"[^"]+"' "$f" | tr -d '"')
  done
  for w in $(< /proc/cmdline); do
    [[ $keys == *" ${w%%=*} "* ]] && continue
    matches "$w" "${image[@]}" && continue
    extra+="$w "
  done
  if [ -z "$extra" ]; then ok "kargs: only the installer's and the image's"
  else bad "kargs: kernel arguments not from the image: $extra"; fi
}

# 7. The live firewall is the permanent one, and nothing else filters but
#    gantry's loopback rule (D97), which must be loaded as the image has it.
check_firewall() {
  local d kind
  # Runtime listings add status words and bind interfaces; neither is a rule.
  norm() { sed -E 's/ \((default, )?(active|disabled)\)$//; s/ \(default\)$//; /^[[:space:]]*interfaces:/d'; }
  for kind in zones policies; do
    d=$(diff <(firewall-cmd "--list-all-$kind" 2>&1 | norm) <(firewall-cmd --permanent "--list-all-$kind" 2>&1 | norm))
    if [ -z "$d" ]; then ok "firewall: live $kind match the permanent ones"
    else bad "firewall: live $kind differ from the permanent ones (firewall-cmd --reload undoes it): $(grep -E '^[<>]' <<< "$d" | head -5 | tr '\n' ' ')"; fi
  done
  d=$(nft list tables 2>&1 | grep -vx -e 'table inet firewalld' -e 'table inet gantry_loopback' | tr '\n' ' ')
  if [ -z "$d" ]; then ok "firewall: nftables holds only firewalld's and gantry's loopback tables"
  else bad "firewall: nftables tables neither firewalld nor gantry owns: $d"; fi
  # The loopback rule, as loopback.nft states it: one rule, refusing
  # experiment ports to all but root and Caddy. nft prints users by uid,
  # and Caddy's is allocated per box.
  local rule
  rule="oifname \"lo\" tcp dport 10000-10999 meta skuid != { 0, $(id -u caddy 2>/dev/null) } reject with tcp reset"
  d=$(nft list chain inet gantry_loopback output 2>/dev/null | grep -cxF $'\t\t'"$rule")
  if [ "$d" = 1 ] && [ "$(nft list chain inet gantry_loopback output 2>/dev/null | grep -v ' policy ' | grep -cE ' (reject|accept|drop|jump|goto)')" = 1 ]; then
    ok "firewall: experiments reach each other only through Caddy (gantry_loopback)"
  else bad "firewall: gantry_loopback isn't loaded as /usr/share/gantry/loopback.nft has it (systemctl restart gantry-loopback)"; fi
}

# 8. sshd's effective config, whatever drop-in or file it came from. Keys
#    live in the image, so this is the only way to let another one in.
check_sshd() {
  local u eff kv
  u=$(conf admin)
  if ! eff=$(sshd -T -C "user=$u,host=drift-check,addr=203.0.113.9" 2>&1); then bad "sshd: sshd -T failed: $eff"; return; fi
  for kv in "passwordauthentication no" "kbdinteractiveauthentication no" "permitrootlogin no" \
            "pubkeyauthentication yes" "authenticationmethods publickey" "hostbasedauthentication no" \
            "allowusers $u" "authorizedkeysfile /usr/share/gantry/ssh/%u.keys" \
            "authorizedkeyscommand none" "authorizedprincipalsfile none" "trustedusercakeys none"; do
    if grep -qix "$kv" <<< "$eff"; then ok "sshd: $kv"
    else bad "sshd: want '$kv', effective: '$(grep -i "^${kv%% *} " <<< "$eff" | head -1)'"; fi
  done
}

# 9. Accounts and privilege, by content (check 1 skips these files).
check_accounts() {
  local admin expected extra uid0 wheel open sudoers
  admin=$(conf admin)
  # The base image's users plus every sysusers.d user in the image (which
  # includes the admin). Dynamic users (launch-*) aren't in /etc/passwd.
  expected=$( { cut -d: -f1 /usr/etc/passwd; cat /usr/lib/sysusers.d/*.conf 2>/dev/null | awk '$1 ~ /^u/ { print $2 }'; } | sort -u)
  extra=$(cut -d: -f1 /etc/passwd | sort -u | comm -23 - <(echo "$expected") | tr '\n' ' ')
  if [ -z "$extra" ]; then ok "accounts: only the image's users"; else bad "accounts: users not from the image: $extra"; fi
  uid0=$(awk -F: '$3 == 0 && $1 != "root" { print $1 }' /etc/passwd | tr '\n' ' ')
  if [ -z "$uid0" ]; then ok "accounts: only root has UID 0"; else bad "accounts: UID 0 besides root: $uid0"; fi
  wheel=$(awk -F: '$1 == "wheel" { print $4 }' /etc/group)
  if [ "$wheel" = "$admin" ]; then ok "accounts: wheel is $admin only"; else bad "accounts: wheel is '$wheel', want '$admin'"; fi
  # Names only: a password hash is never printed.
  open=$(awk -F: '$2 !~ /^[!*]/ { print $1 }' /etc/shadow | tr '\n' ' ')
  if [ -z "$open" ]; then ok "accounts: every password locked"; else bad "accounts: password set or empty for: $open"; fi
  sudoers=$(find /etc/sudoers.d -mindepth 1 -maxdepth 1 ! -name gantry-admin -printf '%f ')
  if [ -z "$sudoers" ]; then ok "accounts: sudoers.d holds only gantry-admin"; else bad "accounts: sudoers.d also holds: $sudoers"; fi
}

# 10. SELinux enforcing, with the image's modules and booleans. The
#     compiled policy in /etc is rebuilt by ostree at each deploy from
#     these sources, so the sources are what's compared. A runtime-only
#     setsebool isn't caught: it needs root and is undone by the next
#     reboot (D65).
check_selinux() {
  local mode d st p
  mode=$(getenforce 2>&1)
  if [ "$mode" = Enforcing ]; then ok "selinux: enforcing"; else bad "selinux: $mode (setenforce 1 undoes it)"; fi
  check "selinux: SELINUX=enforcing in /etc/selinux/config" grep -qx 'SELINUX=enforcing' /etc/selinux/config
  d=""
  while read -r st p; do
    [[ $p == selinux/* ]] || continue
    case $p in
      selinux/targeted/active/commit_num | selinux/targeted/active/policy.kern | selinux/targeted/policy/policy.*) continue ;;
    esac
    d+="/etc/$p ($(describe "$st")) "
  done < <(config_diff)
  if [ -z "$d" ]; then ok "selinux: modules, booleans and config are the image's"
  else bad "selinux: changed from the image: $d"; fi
}

# 11. /usr read-only, with nothing mounted over it (bootc usr-overlay).
check_usr() {
  local opts
  opts=$(findmnt -no OPTIONS -T /usr)
  if findmnt -n /usr >/dev/null; then bad "usr: something is mounted on /usr ($(findmnt -no FSTYPE,OPTIONS /usr)); a reboot removes a usr-overlay"
  elif [[ ,$opts, == *,ro,* ]]; then ok "usr: read-only, no overlay"
  else bad "usr: mounted read-write ($opts)"; fi
}

# 12. Nothing but 22, 80 and 443 listening beyond loopback.
check_listeners() {
  local extra
  extra=$(ss -Hltnu | awk '{ print $5 }' | grep -Ev '^(127\.|\[::1\]|\[::ffff:127\.)' \
    | sed -E 's/.*:([0-9]+)$/\1/' | sort -un | grep -Evx '22|80|443' | tr '\n' ' ')
  if [ -z "$extra" ]; then ok "listeners: only 22, 80 and 443 beyond loopback"
  else bad "listeners: also listening beyond loopback on: $extra"; fi
}

# 13. No setuid or setgid files outside /usr. Every filesystem is
#     searched (/etc, /var and /boot are separate mounts, so -xdev from /
#     would miss them), except /usr (the image), /sysroot (the image's
#     ostree objects), the API filesystems, and container image storage,
#     whose setuid files work only inside containers (D65).
check_setuid() {
  local found
  found=$(find / \( -path /proc -o -path /sys -o -path /dev -o -path /usr -o -path /sysroot \
    -o -path /var/lib/containers -o -path '/var/home/*/.local/share/containers' -o -path /var/roothome/.local/share/containers \) -prune \
    -o -type f -perm /6000 -print 2>/dev/null | head -20 | tr '\n' ' ')
  if [ -z "$found" ]; then ok "setuid: none outside /usr"; else bad "setuid: setuid/setgid files outside /usr: $found"; fi
}

# The drift check: all of the above.
run_checks() {
  echo "== 1 /etc";        check_etc
  echo "== 2 deployment";  check_deployment
  echo "== 3 /var";        check_var
  echo "== 4 homes";       check_homes
  echo "== 5 units";       check_units
  echo "== 6 kargs";       check_kargs
  echo "== 7 firewall";    check_firewall
  echo "== 8 sshd";        check_sshd
  echo "== 9 accounts";    check_accounts
  echo "== 10 selinux";    check_selinux
  echo "== 11 /usr";       check_usr
  echo "== 12 listeners";  check_listeners
  echo "== 13 setuid";     check_setuid
}
