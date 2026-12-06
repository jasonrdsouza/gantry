package manifest

import (
	"strings"
	"testing"
)

func TestParseValid(t *testing.T) {
	m, err := Parse([]byte(`
name = "hello"
build = "go build -o bin/hello ."
run = "./bin/hello"
secrets = ["api-key"]
backup = "sqlite3 $STATE_DIRECTORY/db .backup $STATE_DIRECTORY/db.bak"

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
	m, err := Parse([]byte("name = \"site\"\nbuild = \"npm ci && npm run build\"\nstatic = \"dist\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Health != "" {
		t.Errorf("static got health %q", m.Health)
	}
}

func TestParseMultilineBuild(t *testing.T) {
	_, err := Parse([]byte("name = \"x\"\nrun = \"./x\"\nbuild = '''\ngo vet ./...\ngo build -o x .\n'''\n"))
	if err != nil {
		t.Fatal(err)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]struct{ toml, want string }{
		"missing name":    {`run = "./x"`, "name: required"},
		"uppercase name":  {"name = \"Hello\"\nrun = \"./x\"", "name: \"Hello\" must be"},
		"long name":       {"name = \"" + strings.Repeat("a", MaxName+1) + "\"\nrun = \"./x\"", "at most 24"},
		"neither":         {`name = "x"`, "run: set run"},
		"both":            {"name = \"x\"\nrun = \"./x\"\nstatic = \"dist\"", "static: set run or static, not both"},
		"public":          {"name = \"x\"\nrun = \"./x\"\npublic = true", "exposure is the host's decision"},
		"unknown key":     {"name = \"x\"\nrun = \"./x\"\nport = 80", "port: unknown key"},
		"multiline run":   {"name = \"x\"\nrun = '''\na\nb\n'''", "run: must be one line"},
		"static escapes":  {"name = \"x\"\nstatic = \"../other\"", "must be a clean path inside"},
		"static absolute": {"name = \"x\"\nstatic = \"/etc\"", "must be a clean path inside"},
		"static quote":    {"name = \"x\"\nstatic = \"dist\\\" {\"", "must be a clean path inside"},
		"static health":   {"name = \"x\"\nstatic = \"dist\"\nhealth = \"/\"", "static experiments have no health check"},
		"static env":      {"name = \"x\"\nstatic = \"dist\"\n[env]\nA = \"b\"", "env and secrets don't apply"},
		"bad health":      {"name = \"x\"\nrun = \"./x\"\nhealth = \"healthz\"", "must be a URL path"},
		"reserved env":    {"name = \"x\"\nrun = \"./x\"\n[env]\nPORT = \"1\"", "env.PORT: is set by launch"},
		"secret env":      {"name = \"x\"\nrun = \"./x\"\n[env]\nGITHUB_TOKEN = \"x\"", "env.GITHUB_TOKEN: looks like a secret"},
		"env newline":     {"name = \"x\"\nrun = \"./x\"\n[env]\nA = \"1\\n2\"", "env.A: value must be one line"},
		"bad secret":      {"name = \"x\"\nrun = \"./x\"\nsecrets = [\"../caddy.env\"]", "secrets[0]"},
		"dup secret":      {"name = \"x\"\nrun = \"./x\"\nsecrets = [\"a\", \"a\"]", "duplicate secret"},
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

func TestCheckNames(t *testing.T) {
	errs := CheckNames("dsouza-lab",
		[]string{"hello", "dsouza-lab", "hello"},
		[]string{"moonshots//hello", "a//b", "other//hello"})
	got := strings.Join(errs, "\n")
	for _, want := range []string{"a//b: name \"dsouza-lab\" is the host's own status page", "other//hello: name \"hello\" is already used by moonshots//hello"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if len(errs) != 2 {
		t.Errorf("got %d errors, want 2", len(errs))
	}
}
