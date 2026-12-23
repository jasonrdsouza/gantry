package hostcfg

import (
	"os"
	"strings"
	"testing"
)

func load(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/valid.toml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The repo's real host.toml must always validate: it's what CI builds.
func TestRepoHostTOML(t *testing.T) {
	b, err := os.ReadFile("../../../host.toml")
	if err != nil {
		t.Skip("repo host.toml not present (e.g. inside the image build)")
	}
	if _, err := Parse(b); err != nil {
		t.Fatalf("repo host.toml is invalid:\n%v", err)
	}
}

func TestValid(t *testing.T) {
	h, err := Parse([]byte(load(t)))
	if err != nil {
		t.Fatalf("unexpected error:\n%v", err)
	}
	if got := h.Experiments[0].Branch; got != "main" {
		t.Errorf("default branch = %q, want main", got)
	}
}

// Post-quantum keys are accepted (D85): an ML-DSA admin key (OpenSSH
// 10.6) and a hybrid ML-KEM age recipient (age-keygen -pq).
func TestPostQuantumKeys(t *testing.T) {
	base := load(t)
	pub, err := os.ReadFile("testdata/mldsa44.pub")
	if err != nil {
		t.Fatal(err)
	}
	ed := `"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJmOTMA9nBu8bPJFNN8u5QYs5C8Ue2xxVsm6BXSH8TYf test@example"`
	pq := "age1pq1" + strings.Repeat("q", 1952)
	toml := strings.Replace(base, ed, `"`+strings.TrimSpace(string(pub))+`"`, 1)
	toml = strings.Replace(toml, `age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p`, pq, 1)
	if toml == base || !strings.Contains(toml, "ssh-mldsa44-ed25519") || !strings.Contains(toml, pq) {
		t.Fatal("test setup: keys not substituted")
	}
	if _, err := Parse([]byte(toml)); err != nil {
		t.Fatalf("post-quantum keys rejected:\n%v", err)
	}
	if _, err := Parse([]byte(strings.Replace(base, `age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p`, "age1pq1short", 1))); err == nil {
		t.Fatal("a truncated post-quantum recipient was accepted")
	}
}

func TestInvalid(t *testing.T) {
	cases := []struct {
		name, old, new, want string
	}{
		{"empty ssh_keys", `ssh_keys = ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJmOTMA9nBu8bPJFNN8u5QYs5C8Ue2xxVsm6BXSH8TYf test@example"]`, `ssh_keys = []`, "admin.ssh_keys: at least one"},
		{"garbage key", `AAAAC3NzaC1lZDI1NTE5AAAAIJmOTMA9nBu8bPJFNN8u5QYs5C8Ue2xxVsm6BXSH8TYf`, `AAAAnotakey`, "not a valid SSH public key"}, // gitleaks:allow (public test-fixture key fragment)
		{"private key", `"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJmOTMA9nBu8bPJFNN8u5QYs5C8Ue2xxVsm6BXSH8TYf test@example"`, `"-----BEGIN OPENSSH PRIVATE KEY-----"`, "looks like a private key"},
		{"empty ssh_from", `ssh_from = ["203.0.113.7/32"]`, `ssh_from = []`, "firewall.ssh_from: at least one"},
		{"ssh_from anywhere", `"203.0.113.7/32"`, `"0.0.0.0/0"`, "would allow SSH from anywhere"},
		{"ssh_from not cidr", `"203.0.113.7/32"`, `"203.0.113.7"`, "is not a CIDR prefix"},
		{"ssh_from host bits", `"203.0.113.7/32"`, `"203.0.113.7/24"`, "has host bits set"},
		{"public ssh", `public_ports = [80, 443]`, `public_ports = [22, 80, 443]`, "22 must not be public"},
		{"root admin", `user = "jason"`, `user = "root"`, "admin.user"},
		{"bad hostname", `hostname = "dsouza-lab"`, `hostname = "Dsouza_Lab"`, "hostname:"},
		{"bad timezone", `America/New_York`, `Mars/Olympus`, "timezone:"},
		{"untagged image", `gantry:stable"`, `gantry"`, "updates.image"},
		{"bad window", `reboot_window = ""`, `reboot_window = "4am"`, "updates.reboot_window"},
		{"secret outside dir", `"/etc/gantry/secrets/caddy.env"`, `"/home/jason/caddy.env"`, "caddy.private_hash_file"},
		{"secret traversal", `"/etc/gantry/secrets/caddy.env"`, `"/etc/gantry/secrets/../shadow"`, "caddy.private_hash_file"},
		{"age private key", `age_recipient = "age1`, `age_recipient = "AGE-SECRET-KEY-1`, "age private key"},
		{"gs prefix", `bucket = "example-backups"`, `bucket = "gs://example-backups"`, "without gs://"},
		{"unknown key (typo)", `max_use = "2G"`, "max_use = \"2G\"\nmax_usage = \"3G\"", "logs.max_usage: unknown key"},
		{"missing required", `reboot_window = ""`, `# reboot_window removed`, "updates.reboot_window: required"},
		{"backup key required", `credentials_file = "/etc/gantry/secrets/gcs-backup.json"`, `credentials_file = ""`, "backup.credentials_file: required"},
		{"keep one release", `keep_releases = 3`, `keep_releases = 1`, "launch.keep_releases"},
		{"bad cpu override", `public = false`, "public = false\ncpu_quota = \"lots\"", "experiment[0].cpu_quota"},
		{"domain with scheme", `public = false`, "public = false\ndomains = [\"https://a.example.com\"]", "experiment[0].domains[0]: \"https://a.example.com\" is not a valid domain"},
		{"domain wildcard", `public = false`, "public = false\ndomains = [\"*.example.com\"]", "is not a valid domain"},
		{"domain with braces", `public = false`, "public = false\ndomains = [\"a.example.com {\"]", "is not a valid domain"},
		{"domain uppercase", `public = false`, "public = false\ndomains = [\"A.example.com\"]", "is not a valid domain"},
		{"domain duplicate", `public = false`, "public = false\ndomains = [\"a.example.com\", \"a.example.com\"]", "is already used by experiment[0].domains[0]"},
		{"domain under ours", `public = false`, "public = false\ndomains = [\"other.lab.dsouza.io\"]", "is under caddy.domain"},
		{"exp path escape", `path = "hello"`, `path = "../hello"`, "experiment[0].path"},
		{"read path relative", `public = false`, "public = false\nread_paths = [\"run/gantry\"]", "experiment[0].read_paths[0]: \"run/gantry\" must be a clean absolute path"},
		{"read path unclean", `public = false`, "public = false\nread_paths = [\"/run/gantry/\"]", "must be a clean absolute path"},
		{"read path dotdot", `public = false`, "public = false\nread_paths = [\"/run/../etc\"]", "must be a clean absolute path"},
		{"read path root", `public = false`, "public = false\nread_paths = [\"/\"]", "not /"},
		{"read path space", `public = false`, "public = false\nread_paths = [\"/run/a b\"]", "may use only"},
		{"read path specifier", `public = false`, "public = false\nread_paths = [\"/run/%i\"]", "may use only"},
		{"read path colon", `public = false`, "public = false\nread_paths = [\"/run/a:rbind\"]", "may use only"},
		{"read path duplicate", `public = false`, "public = false\nread_paths = [\"/run/gantry\", \"/run/gantry\"]", "experiment[0].read_paths[1]: duplicate"},
		{"read path secrets", `public = false`, "public = false\nread_paths = [\"/etc/gantry/secrets/hello\"]", "would expose /etc/gantry/secrets"},
		{"read path above secrets", `public = false`, "public = false\nread_paths = [\"/etc\"]", "would expose /etc/gantry/secrets"},
		{"read path clones", `public = false`, "public = false\nread_paths = [\"/var/cache/launch/src\"]", "would expose /var/cache/launch"},
		{"read path other data", `public = false`, "public = false\nread_paths = [\"/var/lib/private/launch/notes\"]", "would expose /var/lib/private"},
		{"read path var", `public = false`, "public = false\nread_paths = [\"/var\"]", "would expose /var/cache/launch"},
		{"read path home", `public = false`, "public = false\nread_paths = [\"/var/home/jason\"]", "would expose /var/home"},
		{"read path caddy", `public = false`, "public = false\nread_paths = [\"/var/lib/caddy\"]", "would expose /var/lib/caddy"},
		{"read path host keys", `public = false`, "public = false\nread_paths = [\"/etc/ssh/ssh_host_ed25519_key\"]", "would expose /etc/ssh"},
		{"read path journal", `public = false`, "public = false\nread_paths = [\"/var/log\"]", "would expose /var/log/journal"},
		{"read path alerts", `public = false`, "public = false\nread_paths = [\"/var/lib/gantry/alerts\"]", "would expose /var/lib/gantry/alerts"},
		{"read path backup", `public = false`, "public = false\nread_paths = [\"/var/lib/gantry/backup\"]", "would expose /var/lib/gantry/backup"},
		{"read path gantry state", `public = false`, "public = false\nread_paths = [\"/var/lib/gantry\"]", "would expose /var/lib/gantry/alerts"},
		{"read path public posture", `public = false`, "public = true\nread_paths = [\"/var/lib/gantry/posture\"]", "to a public experiment"},
		{"read path public posture file", `public = false`, "public = true\nread_paths = [\"/var/lib/gantry/posture/report.json\"]", "to a public experiment"},
		{"read path public status", `public = false`, "public = true\nread_paths = [\"/run/gantry\"]", "would show /run/gantry to a public experiment"},
		{"read path public run", `public = false`, "public = true\nread_paths = [\"/run\"]", "would show /run/gantry to a public experiment"},
		{"exp name missing", `name = "hello"`, ``, "experiment[0].name: required"},
		{"exp name uppercase", `name = "hello"`, `name = "Hello"`, "experiment[0].name: \"Hello\" must be"},
		{"exp name too long", `name = "hello"`, `name = "` + strings.Repeat("a", MaxName+1) + `"`, "at most 24"},
		{"exp name ping", `name = "hello"`, `name = "ping"`, "reserved for Caddy's own ping site"},
		{"exp name logs", `name = "hello"`, `name = "logs"`, "reserved for the log viewer"},
		{"exp url scheme", `repo = "github.com/example/moonshots"`, `repo = "https://github.com/example/moonshots"`, "experiment[0].repo"},
	}
	base := load(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(base, c.old) {
				t.Fatalf("test setup: %q not found in testdata/valid.toml", c.old)
			}
			_, err := Parse([]byte(strings.Replace(base, c.old, c.new, 1)))
			if err == nil {
				t.Fatalf("expected error containing %q, got none", c.want)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error does not mention %q:\n%v", c.want, err)
			}
		})
	}
}

// read_paths accepts what the status page reads, and paths that sit
// beside a protected one without reaching it.
func TestReadPathsAllowed(t *testing.T) {
	src := strings.Replace(load(t), "public = false", "public = false\nread_paths = [\"/run/gantry\", \"/var/lib/gantry/posture\", \"/var/cache/launchpad\", \"/etc/gantry/secrets-not\"]", 1)
	h, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(h.Experiments[0].ReadPaths); got != 4 {
		t.Fatalf("got %d read paths, want 4", got)
	}
}

// A public experiment may still read paths that aren't about the box's
// weak spots (D106).
func TestPublicReadPathsAllowed(t *testing.T) {
	src := strings.Replace(load(t), "public = false", "public = true\nread_paths = [\"/var/lib/gantry/history\", \"/run/gantry-not\"]", 1)
	if _, err := Parse([]byte(src)); err != nil {
		t.Fatal(err)
	}
}

func TestDuplicateExperiment(t *testing.T) {
	add := func(entry string) error {
		_, err := Parse([]byte(load(t) + "\n[[experiment]]\n" + entry))
		return err
	}
	// Same folder and branch twice, even under another name: refused.
	err := add("name = \"hello2\"\nrepo = \"github.com/example/moonshots\"\npath = \"hello\"\npublic = true\n")
	if err == nil || !strings.Contains(err.Error(), "same repo, path and branch") {
		t.Errorf("same source twice: got %v", err)
	}
	// A name already taken: refused.
	err = add("name = \"hello\"\nrepo = \"github.com/example/other\"\npublic = true\n")
	if err == nil || !strings.Contains(err.Error(), `experiment[1].name: "hello" is already used by experiment[0]`) {
		t.Errorf("duplicate name: got %v", err)
	}
	// The same folder from another branch, under its own name: fine (D60).
	if err := add("name = \"hello-beta\"\nrepo = \"github.com/example/moonshots\"\npath = \"hello\"\nbranch = \"beta\"\npublic = false\n"); err != nil {
		t.Errorf("same folder, other branch: %v", err)
	}
}

// HostConfig drops experiments and round-trips through validation, so the
// copy in the image is itself a valid host.toml.
func TestHostConfig(t *testing.T) {
	h, err := Parse([]byte(load(t)))
	if err != nil {
		t.Fatal(err)
	}
	out, err := h.HostConfig()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains("\n"+string(out), "\n[[experiment]]") {
		t.Fatalf("host config still contains experiments:\n%s", out)
	}
	h2, err := Parse(out)
	if err != nil {
		t.Fatalf("host config does not validate:\n%v\n%s", err, out)
	}
	if len(h2.Experiments) != 0 {
		t.Fatalf("got %d experiments, want 0", len(h2.Experiments))
	}
	// Deterministic: the build fingerprint depends on it.
	again, _ := h.HostConfig()
	if string(again) != string(out) {
		t.Fatal("HostConfig output is not deterministic")
	}
}
