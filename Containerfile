# gantry: Jason's image-based server OS. Spec: docs/spec.md.
#
# ---------------------------------------------------------------------------
# Versions. Every version decision lives in this block, and bots edit only
# these lines.
#
# FEDORA_MAJOR    Jason moves it, by merging fedora-version-check's bump PR.
# GO_VERSION      toolchain-bump.yml moves it (latest Go 1.x; GOTOOLCHAIN=local
# GO_SHA256       on the build units keeps builds on exactly this version).
# The checksum is for the linux amd64 tarball from go.dev. esbuild, the other
# build tool, is pinned in launch/go.mod, where Dependabot moves it (D104).
# ---------------------------------------------------------------------------
ARG FEDORA_MAJOR=45
ARG GO_VERSION=1.27.5
ARG GO_SHA256=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91
# Set by CI to <date>.<short sha>; never a secret (no secrets as build args).
ARG IMAGE_VERSION=dev

# --- Toolchain: download and verify Go's upstream tarball -------------------
FROM quay.io/fedora/fedora:${FEDORA_MAJOR} AS toolchains
ARG GO_VERSION GO_SHA256
RUN dnf -y install tar gzip && dnf clean all
RUN set -eu; \
    mkdir -p /toolchains/go; \
    curl -fsSL -o /tmp/go.tgz "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz"; \
    echo "${GO_SHA256}  /tmp/go.tgz" | sha256sum -c -; \
    tar -C /toolchains/go --strip-components=1 -xzf /tmp/go.tgz; \
    rm /tmp/go.tgz

# --- launch: test, build, and render host.toml with the pinned Go -----------
FROM toolchains AS launch
ARG IMAGE_VERSION
# launch-sync's tests drive real git repos (launch/internal/syncer).
RUN dnf -y install git-core && dnf clean all
ENV PATH=/toolchains/go/bin:$PATH GOTOOLCHAIN=local CGO_ENABLED=0 \
    GOCACHE=/tmp/gocache GOMODCACHE=/tmp/gomod GOFLAGS=-mod=readonly
COPY launch/ /src/launch/
COPY host.toml /src/host.toml
# Tests read the real units: launch shell's the experiment unit
# (launch/internal/sandbox), the activity feed's every service, each of
# which it must show or leave out with a reason (launch/internal/syncer, D91).
COPY files/usr/lib/systemd/system/*.service /src/files/usr/lib/systemd/system/
# ...and the loopback rule beside drift check 7, which must agree with it
# and with launch's port range (launch/internal/ports, D97).
COPY files/usr/share/gantry/loopback.nft /src/files/usr/share/gantry/
COPY files/usr/libexec/gantry/checks.sh /src/files/usr/libexec/gantry/
WORKDIR /src/launch
RUN go vet ./... && go test ./... \
 && go build -trimpath -ldflags "-s -w -X main.version=${IMAGE_VERSION}" -o /out/launch . \
 && go build -trimpath -ldflags "-s -w" -o /out/gantry-alert ./cmd/gantry-alert \
 && go build -trimpath -ldflags "-s -w" -o /out/govulncheck golang.org/x/vuln/cmd/govulncheck \
 && go build -trimpath -ldflags "-s -w" -o /out/esbuild github.com/evanw/esbuild/cmd/esbuild \
 && /out/launch validate /src/host.toml \
 && /out/launch host-config /src/host.toml > /out/host.toml \
 && /out/launch render-image /src/host.toml /out/rootfs

# --- The OS image ------------------------------------------------------------
FROM quay.io/fedora/fedora-bootc:${FEDORA_MAJOR}
ARG FEDORA_MAJOR GO_VERSION IMAGE_VERSION

# Toolchains go in /usr/local, which Fedora bootc keeps as a plain directory
# inside the image (opt-usrlocal: root). If that ever becomes a symlink into
# /var, toolchains would stop updating, so fail loudly instead (D1).
RUN test ! -L /usr/local && test -d /usr/local

# One package layer. The upgrade picks up fixes published since the base
# image was last rebuilt. jq handles JSON for verify-host and the GitHub API (D23); which, tmux and
# htop are for the admin at the shell (D30).
# /run is a throwaway tmpfs mount for this step: on the host it's an empty
# tmpfs at every boot, so whatever package scriptlets write there (/run/dnf,
# /run/samba from samba-common 4.25.2, ...) could never be seen at runtime,
# and lint rejects it in the image. The mount keeps it out with no list to
# maintain (D64). /tmp must NOT be a mount: a kernel update builds its
# initramfs in /tmp and hard-links it into /usr/lib/modules, which fails
# across filesystems and ships a kernel that can't boot (D81). /tmp is
# emptied instead.
# /var is different: content there ships once at first install and never
# updates, so dnf's leftovers are removed explicitly, and the image checks
# require it empty (it's created on the host by tmpfiles.d). A kernel
# update also leaves files in /boot and /var/lib/rpm-state that bootc
# ignores (the kernel boots from /usr/lib/modules) and its lint rejects, so
# those go too (D56).
RUN --mount=type=tmpfs,target=/run \
    dnf -y install caddy age git-core firewalld jq which tmux htop \
                   systemd-journal-remote \
 && dnf -y upgrade \
 && dnf clean all \
 && rm -rf /var/lib/dnf /var/lib/rpm-state /var/cache/* /var/log/* /boot/* \
 && find /tmp -mindepth 1 -delete

COPY --from=toolchains /toolchains/go /usr/local/go
RUN mkdir -p /usr/local/bin \
 && ln -s ../go/bin/go ../go/bin/gofmt /usr/local/bin/
# Bundles TypeScript, JSX and CSS for experiments' web pages. A Go program,
# so it needs no JavaScript runtime or package manager (D104).
COPY --from=launch /out/esbuild /usr/local/bin/esbuild

COPY files/ /
# Git keeps only the executable bit, so files/ arrives with the modes the
# checkout's umask gave it: group-writable under Fedora's default (002)
# or `git archive`. sshd then refuses the keys file and sudo its
# drop-ins, and it only shows once the box has booted the image (D98).
# Nothing here may be group- or world-writable, so take those bits off
# whatever was copied, and the image is the same from any checkout.
RUN --mount=type=bind,source=files,target=/run/files \
    cd /run/files && find . -mindepth 1 ! -type l -printf '/%P\0' | xargs -0 chmod go-w
COPY --from=launch /out/launch /usr/bin/launch
# Alerts are Go, with tests against a fake GitHub (D39); same path the units use.
COPY --from=launch /out/gantry-alert /usr/libexec/gantry/alert
# The posture check's Go vulnerability scanner, a tool dependency in
# launch/go.mod so Dependabot moves it (D90).
COPY --from=launch /out/govulncheck /usr/libexec/gantry/govulncheck
COPY --from=launch /out/host.toml /usr/share/gantry/host.toml
# Config rendered from host.toml: hostname, timezone, admin user, sshd,
# sudo. See launch/internal/render/testdata/image/ for what it looks like.
COPY --from=launch /out/rootfs/ /

# Enable and disable units through presets (files/usr/lib/systemd/
# system-preset/40-gantry.preset). Package scriptlets only apply presets at
# install time, before files/ is copied, so apply ours here, to exactly the
# units the file names (D28).
RUN awk '$1 == "enable" || $1 == "disable" { print $2 }' \
      /usr/lib/systemd/system-preset/40-gantry.preset | xargs systemctl preset

# SELinux file contexts so Caddy (httpd_t) can read launch's rendered routes
# and static releases (D47). The policy store is in /etc/selinux on Fedora
# bootc (store-root), so the module ships like any /etc default; -n skips
# loading it into the build container's kernel.
RUN semodule -n -i /usr/share/selinux/packages/gantry/gantry.cil \
 && semodule -l | grep -qx gantry

# Toolchain manifest: launch-sync rebuilds experiments when this changes,
# and CI mirrors it in an image label for a quick look at exposure.
RUN esbuild_version=$(/usr/local/bin/esbuild --version) \
 && printf 'go %s\nesbuild %s\n' "${GO_VERSION}" "${esbuild_version}" > /usr/share/gantry/toolchains.txt

# The brand mark as the system icon named by os-release's LOGO (D72).
COPY brand/gantry-mark.svg /usr/share/icons/hicolor/scalable/apps/gantry.svg

# Name the distro, in the brand's orange: systemd prints "Welcome to
# Gantry" at boot in ANSI_COLOR. Keep ID=fedora and VERSION_ID: dnf and
# image-builder key on them. /etc/os-release is a symlink to this file.
RUN sed -i -E '/^(NAME|PRETTY_NAME|VARIANT|VARIANT_ID|IMAGE_ID|IMAGE_VERSION|ANSI_COLOR|LOGO)=/d' /usr/lib/os-release \
 && printf '%s\n' \
      'NAME="Gantry"' \
      "PRETTY_NAME=\"Gantry ${IMAGE_VERSION} (Fedora ${FEDORA_MAJOR})\"" \
      'VARIANT="Gantry"' \
      'VARIANT_ID=gantry' \
      'IMAGE_ID=gantry' \
      "IMAGE_VERSION=${IMAGE_VERSION}" \
      'ANSI_COLOR="0;38;2;217;72;15"' \
      'LOGO=gantry' >> /usr/lib/os-release

LABEL org.opencontainers.image.source="https://github.com/jasonrdsouza/gantry" \
      org.opencontainers.image.title="gantry" \
      org.opencontainers.image.description="Jason's image-based server OS (Fedora bootc)" \
      org.opencontainers.image.version="${IMAGE_VERSION}" \
      containers.bootc=1

RUN bootc container lint --fatal-warnings
