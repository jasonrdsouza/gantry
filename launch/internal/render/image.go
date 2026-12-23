// Package render turns host.toml into native config files. It never
// replaces a tool: it writes the same files a person would write by hand
// (sysusers.d, tmpfiles.d, sshd_config.d, sudoers.d), so the result is
// inspectable with the tools that read them.
package render

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
)

// File is one rendered file (or symlink, when Link is set), at a path
// relative to the image root.
type File struct {
	Path    string
	Mode    fs.FileMode
	Content string
	Link    string
}

const header = "# Rendered from host.toml at image build by `launch render-image`.\n# Do not edit: change host.toml in git.\n"

// AdminUID is fixed so the admin's files keep their owner across reinstalls
// and restores.
const AdminUID = 1000

// SubIDStart and SubIDCount are the admin's subordinate UID/GID range,
// Fedora's useradd defaults for the first user.
const (
	SubIDStart = 524288
	SubIDCount = 65536
)

// KeysDir holds the admin's authorized keys, inside the read-only image.
// sshd reads keys only from here, so a key added on the box does nothing.
const KeysDir = "usr/share/gantry/ssh"

// Image renders the build-time files: everything host.toml decides that
// must be in the image (and so lands at the next update reboot).
func Image(h *hostcfg.Host) []File {
	u := h.Admin.User
	files := []File{
		{Path: "etc/hostname", Mode: 0o644, Content: h.Hostname + "\n"},
		{Path: "etc/localtime", Link: "../usr/share/zoneinfo/" + h.Timezone},

		// The admin user. sysusers creates it on every boot if missing, with a
		// locked password: SSH keys are the only way in.
		{Path: "usr/lib/sysusers.d/gantry-admin.conf", Mode: 0o644, Content: header +
			fmt.Sprintf("u %s %d \"gantry admin\" /var/home/%s /bin/bash\n", u, AdminUID, u) +
			fmt.Sprintf("m %s wheel\n", u)},
		{Path: "usr/lib/tmpfiles.d/gantry-admin.conf", Mode: 0o644, Content: header +
			fmt.Sprintf("d /var/home/%s 0700 %s %s -\n", u, u, u)},

		// Authorized keys live in /usr: root-owned, read-only, replaced with
		// the image. A key change is a commit.
		{Path: KeysDir + "/" + u + ".keys", Mode: 0o644, Content: header +
			strings.Join(h.Admin.SSHKeys, "\n") + "\n"},

		// sshd uses the first value it reads for each keyword, and Fedora's
		// own drop-in is 50-redhat.conf, so 40- wins. No AuthorizedKeysCommand
		// line: none is the default, and setting it logged an error on every
		// login; the drift check asserts the effective value (check 8).
		// The HostKey lines leave out Fedora's P-256 and Ed25519 host keys,
		// which are on 256-bit curves (D109). The ML-DSA one comes into use
		// once it exists and Fedora's crypto policy allows it.
		{Path: "etc/ssh/sshd_config.d/40-gantry.conf", Mode: 0o600, Content: header +
			"PasswordAuthentication no\n" +
			"KbdInteractiveAuthentication no\n" +
			"PermitRootLogin no\n" +
			"PubkeyAuthentication yes\n" +
			"AuthenticationMethods publickey\n" +
			"AllowUsers " + u + "\n" +
			"AuthorizedKeysFile /" + KeysDir + "/%u.keys\n" +
			"HostKey /etc/ssh/ssh_host_rsa_key\n" +
			"HostKey /etc/ssh/ssh_host_mldsa44_ed25519_key\n"},

		// Subordinate IDs so the admin can run rootless podman
		// (gantry-sandbox). sysusers doesn't create them, and setup ships
		// both files empty, so the image owns their contents (D32).
		{Path: "etc/subuid", Mode: 0o644, Content: fmt.Sprintf("%s:%d:%d\n", u, SubIDStart, SubIDCount)},
		{Path: "etc/subgid", Mode: 0o644, Content: fmt.Sprintf("%s:%d:%d\n", u, SubIDStart, SubIDCount)},

		// The admin has no password, so sudo can't ask for one (D20).
		{Path: "etc/sudoers.d/gantry-admin", Mode: 0o440, Content: header +
			u + " ALL=(ALL) NOPASSWD: ALL\n"},
	}
	files = append(files, FirewallZone(h), Caddyfile(h), Journald(h), SyncTimer(h), BackupTimer(h), DriftTimer(h), DriftConf(h))
	if f, ok := RebootWindow(h); ok {
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

// Write materializes files under root, refusing to overwrite anything.
func Write(root string, files []File) error {
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if f.Link != "" {
			if err := os.Symlink(f.Link, p); err != nil {
				return err
			}
			continue
		}
		fh, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, f.Mode)
		if err != nil {
			return err
		}
		if _, err := fh.WriteString(f.Content); err != nil {
			fh.Close()
			return err
		}
		if err := fh.Close(); err != nil {
			return err
		}
		if err := os.Chmod(p, f.Mode); err != nil { // umask-proof
			return err
		}
	}
	return nil
}
