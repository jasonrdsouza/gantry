package manifest

import (
	"strings"
	"testing"
)

func TestParseValid(t *testing.T) {
	m, err := Parse([]byte(`
build = "go build -o bin/hello ."
run = "./bin/hello"
secrets = ["api-key"]

[env]
GREETING = "hi"
`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Health != DefaultHealth {
		t.Errorf("health = %q, want default %q", m.Health, DefaultHealth)
	}
	if m.Env["GREETING"] != "hi" || len(m.Secrets) != 1 {
		t.Errorf("unexpected manifest: %+v", m)
	}
}

func TestParseStatic(t *testing.T) {
	m, err := Parse([]byte("build = \"esbuild src/main.tsx --bundle --outfile=dist/app.js\"\nstatic = \"dist\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Health != "" {
		t.Errorf("static got health %q", m.Health)
	}
}

func TestParseMultilineBuild(t *testing.T) {
	_, err := Parse([]byte("run = \"./x\"\nbuild = '''\ngo vet ./...\ngo build -o x .\n'''\n"))
	if err != nil {
		t.Fatal(err)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]struct{ toml, want string }{
		"neither":         {`health = "/x"`, "run: set run"},
		"both":            {"run = \"./x\"\nstatic = \"dist\"", "static: set run or static, not both"},
		"public":          {"run = \"./x\"\npublic = true", "exposure is the host's decision"},
		"name":            {"name = \"x\"\nrun = \"./x\"", "set name on the [[experiment]] entry in host.toml"},
		"unknown key":     {"run = \"./x\"\nport = 80", "port: unknown key"},
		"multiline run":   {"run = '''\na\nb\n'''", "run: must be one line"},
		"static escapes":  {"static = \"../other\"", "must be a clean path inside"},
		"static absolute": {"static = \"/etc\"", "must be a clean path inside"},
		"static quote":    {"static = \"dist\\\" {\"", "must be a clean path inside"},
		"static health":   {"static = \"dist\"\nhealth = \"/\"", "static experiments have no health check"},
		"static env":      {"static = \"dist\"\n[env]\nA = \"b\"", "env and secrets don't apply"},
		"bad health":      {"run = \"./x\"\nhealth = \"healthz\"", "must be a URL path"},
		"reserved env":    {"run = \"./x\"\n[env]\nPORT = \"1\"", "env.PORT: is set by launch"},
		"secret env":      {"run = \"./x\"\n[env]\nGITHUB_TOKEN = \"x\"", "env.GITHUB_TOKEN: looks like a secret"},
		"env newline":     {"run = \"./x\"\n[env]\nA = \"1\\n2\"", "env.A: value must be one line"},
		"bad secret":      {"run = \"./x\"\nsecrets = [\"../caddy.env\"]", "secrets[0]"},
		"dup secret":      {"run = \"./x\"\nsecrets = [\"a\", \"a\"]", "duplicate secret"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(c.toml))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want error containing %q", err, c.want)
			}
		})
	}
}

func TestBackupKeyExplained(t *testing.T) {
	_, err := Parse([]byte("run = \"./app\"\nbackup = \"./app snapshot\"\n"))
	if err == nil || !strings.Contains(err.Error(), "backup: unknown key (there are no backup commands") {
		t.Errorf("err = %v", err)
	}
}
