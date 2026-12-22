package syncer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jasonrdsouza/gantry/launch/internal/history"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
	"github.com/jasonrdsouza/gantry/launch/internal/status"
)

// fakeSys records what launch-sync asks of the host. Builds really run
// (sh -c in the exported tree), so releases contain real build output.
type fakeSys struct {
	calls   []string
	builds  int
	active  map[string]bool
	healthy func(port int) bool
	// since is when each unit was last (re)started; ActiveSince reports
	// it minus age, so tests choose how long units seem to have run.
	since map[string]time.Time
	age   time.Duration
	// runs is each built-in's last run, for LastRun.
	runs map[string]status.Run
}

func (f *fakeSys) Build(b BuildSpec) error {
	f.builds++
	f.calls = append(f.calls, "build "+b.Name)
	os.MkdirAll(b.Dir, 0o755)
	c := exec.Command("sh", "-c", BuildScript, "launch-build", b.Staging, b.Cmd)
	c.Dir = b.Dir
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("build: %v: %s", err, out)
	}
	return nil
}

func (f *fakeSys) Systemctl(args ...string) error {
	f.calls = append(f.calls, "systemctl "+strings.Join(args, " "))
	if len(args) == 2 {
		switch args[0] {
		case "restart", "start":
			f.active[args[1]] = true
			f.since[args[1]] = time.Now()
		case "stop":
			delete(f.active, args[1])
		}
	}
	return nil
}

func (f *fakeSys) Active(unit string) bool {
	f.calls = append(f.calls, "is-active "+unit)
	return f.active[unit]
}
func (f *fakeSys) Restorecon(string) error { return nil }
func (f *fakeSys) ActiveSince(unit string) time.Time {
	if !f.active[unit] {
		return time.Time{}
	}
	return f.since[unit].Add(-f.age)
}
func (f *fakeSys) Unit(unit string) status.UnitInfo {
	if f.active[unit] {
		return status.UnitInfo{State: "active", Memory: 42 << 20, MemoryMax: 512 << 20, Restarts: 1, Since: f.ActiveSince(unit)}
	}
	return status.UnitInfo{State: "inactive"}
}
func (f *fakeSys) LastRun(unit string) (status.Run, bool) {
	r, ok := f.runs[unit]
	return r, ok
}
func (f *fakeSys) Disk(string) (uint64, uint64, bool) { return 100 << 30, 31 << 30, true }
func (f *fakeSys) Bootc() (status.Bootc, bool) {
	f.calls = append(f.calls, "bootc status")
	return status.Bootc{Built: time.Date(2026, 12, 8, 17, 57, 0, 0, time.UTC), Rollback: "20261207.8a671c0"}, true
}
func (f *fakeSys) PortBusy(int) bool { return false }
func (f *fakeSys) Alert(args ...string) error {
	f.calls = append(f.calls, "alert "+args[0]+" "+args[1])
	return nil
}
func (f *fakeSys) Healthy(port int, _ string, _ time.Duration) bool {
	return f.healthy == nil || f.healthy(port)
}

func (f *fakeSys) did(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T, dir string) *repo {
	r := &repo{t, dir}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.git("init", "-q", "-b", "main")
	r.git("config", "uploadpack.allowFilter", "true")
	r.git("config", "uploadpack.allowAnySHA1InWant", "true")
	return r
}

func (r *repo) git(args ...string) string {
	r.t.Helper()
	c := exec.Command("git", args...)
	c.Dir = r.dir
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := c.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *repo) write(files map[string]string) {
	r.t.Helper()
	for p, content := range files {
		full := filepath.Join(r.dir, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "change")
}

type env struct {
	t     *testing.T
	s     *Syncer
	sys   *fakeSys
	host  *repo
	moon  *repo
	hostT string // host.toml template, without experiments
}

const helloToml = `build = "mkdir -p bin && printf '#!/bin/sh\necho v1\n' > bin/hello && chmod +x bin/hello"
run = "./bin/hello"
`

func setup(t *testing.T) *env {
	t.Helper()
	base, err := os.ReadFile("../hostcfg/testdata/valid.toml")
	if err != nil {
		t.Fatal(err)
	}
	// Host-level settings only; experiments come from the "main" branch.
	hostT := string(base[:bytes.LastIndex(base, []byte("[[experiment]]"))])
	img, err := hostcfg.Parse([]byte(hostT))
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	e := &env{t: t, hostT: hostT, sys: &fakeSys{active: map[string]bool{}, since: map[string]time.Time{}, age: time.Hour}}
	e.host = newRepo(t, filepath.Join(tmp, "repos", "gantry"))
	e.moon = newRepo(t, filepath.Join(tmp, "repos", "moonshots"))
	e.moon.write(map[string]string{"hello/launch.toml": helloToml, "hello/main.go": "v1", "other/x": "1"})
	e.setExperiments(`[[experiment]]
name = "hello"
repo = "github.com/example/moonshots"
path = "hello"
public = false
`)
	e.s = &Syncer{
		Root: filepath.Join(tmp, "root"), Host: img, Toolchains: []byte("go 1.27.4\nesbuild 0.28.2\n"), Ref: "main",
		Sys: e.sys, Out: os.Stderr,
		Git: &Git{Dir: filepath.Join(tmp, "root", "var/cache/launch/src"), URL: func(r string) string {
			return "file://" + filepath.Join(tmp, "repos", filepath.Base(r))
		}},
	}
	return e
}

func (e *env) setExperiments(exps string) {
	e.host.write(map[string]string{"host.toml": e.hostT + exps})
}

func (e *env) sync() error {
	e.t.Helper()
	e.sys.calls = nil
	return e.s.Run()
}

func (e *env) state(name string) *State {
	st, err := store{e.s.StateDir()}.load(name)
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

func (e *env) file(p string) string {
	b, _ := os.ReadFile(filepath.Join(e.s.Root, p))
	return string(b)
}

func (e *env) current(name string) string { return currentRelease(e.s.releases(name)) }

func TestDeployAndChangeDetection(t *testing.T) {
	e := setup(t)
	if err := e.sync(); err != nil {
		t.Fatal(err)
	}
	// Built, deployed, rendered, started.
	if e.sys.builds != 1 || !e.sys.did("systemctl restart launch@hello.service") {
		t.Fatalf("first sync: builds=%d calls=%v", e.sys.builds, e.sys.calls)
	}
	rel := e.current("hello")
	if out := e.file("var/cache/launch/releases/hello/current/bin/hello"); !strings.Contains(out, "echo v1") {
		t.Errorf("release has no build output: %q", out)
	}
	if !strings.Contains(e.file("var/cache/launch/caddy/hello.caddy"), "reverse_proxy 127.0.0.1:10000") {
		t.Error("route not rendered")
	}
	if !strings.Contains(e.file("run/systemd/system/launch@hello.service.d/50-launch.conf"), `ExecStart=/usr/bin/sh -c "./bin/hello"`) {
		t.Error("drop-in not rendered")
	}
	if !e.sys.did("systemctl restart caddy.service") || !e.sys.did("systemctl daemon-reload") {
		t.Errorf("caddy/daemon-reload not run: %v", e.sys.calls)
	}

	// A commit elsewhere in the repo: nothing happens.
	e.moon.write(map[string]string{"other/x": "2"})
	if err := e.sync(); err != nil {
		t.Fatal(err)
	}
	if e.sys.builds != 1 || e.sys.did("systemctl restart") || e.sys.did("systemctl daemon-reload") {
		t.Fatalf("commit elsewhere caused work: builds=%d calls=%v", e.sys.builds, e.sys.calls)
	}

	// A commit to the folder: rebuild and redeploy, no Caddy restart.
	e.moon.write(map[string]string{"hello/main.go": "v2"})
	if err := e.sync(); err != nil {
		t.Fatal(err)
	}
	if e.sys.builds != 2 || !e.sys.did("systemctl restart launch@hello.service") || e.sys.did("systemctl restart caddy") {
		t.Fatalf("folder change: builds=%d calls=%v", e.sys.builds, e.sys.calls)
	}
	if e.current("hello") == rel {
		t.Error("current didn't move")
	}
	if st := e.state("hello"); len(st.History) != 2 || st.Release != e.current("hello") {
		t.Errorf("state: %+v", st)
	}
	// keep_releases = 3: after four deploys, history and disk hold three.
	e.moon.write(map[string]string{"hello/main.go": "v3"})
	e.sync()
	e.moon.write(map[string]string{"hello/main.go": "v4"})
	e.sync()
	ents, _ := os.ReadDir(e.s.releases("hello"))
	if st := e.state("hello"); len(st.History) != 3 || len(ents) != 4 { // 3 + current
		t.Errorf("pruning: history=%v, dir has %d entries", st.History, len(ents))
	}
}

func TestBrokenBuildKeepsPrevious(t *testing.T) {
	e := setup(t)
	e.sync()
	rel := e.current("hello")
	e.moon.write(map[string]string{"hello/launch.toml": strings.Replace(helloToml, `build = "`, `build = "exit 1; `, 1)})
	if err := e.sync(); err != nil {
		t.Fatalf("a broken build must not fail the sync: %v", err)
	}
	if e.current("hello") != rel || e.sys.did("systemctl restart launch@hello") {
		t.Errorf("broken build replaced the running release: %v", e.sys.calls)
	}
	// Not rebuilt every sync while nothing changed.
	builds := e.sys.builds
	e.sync()
	if e.sys.builds != builds {
		t.Error("a failed build was retried without a change")
	}
	// Reverting the breakage returns to a release that's already built:
	// nothing builds, so the sync closes the build's issue itself.
	e.moon.write(map[string]string{"hello/launch.toml": helloToml})
	e.sync()
	if e.sys.builds != builds || e.state("hello").BuildFailed != "" || !e.sys.did("alert resolve launch-build-hello.service") {
		t.Errorf("revert: builds=%d state=%+v calls=%v", e.sys.builds-builds, e.state("hello"), e.sys.calls)
	}
	// A fix builds and deploys.
	e.moon.write(map[string]string{"hello/launch.toml": strings.Replace(helloToml, `build = "`, `build = "exit 1; `, 1)})
	e.sync()
	// A fix builds and deploys.
	e.moon.write(map[string]string{"hello/launch.toml": helloToml, "hello/main.go": "v2"})
	e.sync()
	if e.current("hello") == rel || e.state("hello").BuildFailed != "" {
		t.Errorf("fixed build not deployed: %+v", e.state("hello"))
	}
}

func TestFailedHealthRollsBack(t *testing.T) {
	e := setup(t)
	e.sync()
	good := e.current("hello")
	e.moon.write(map[string]string{"hello/main.go": "v2"})
	e.sys.healthy = func(int) bool { return false }
	e.sync()
	if e.current("hello") != good {
		t.Fatalf("not rolled back: current=%s want %s", e.current("hello"), good)
	}
	st := e.state("hello")
	if st.Failed == "" || st.Failed == good || st.Release != good {
		t.Errorf("state after failed deploy: %+v", st)
	}
	if !e.sys.did("alert open launch-hello") {
		t.Errorf("no deploy alert: %v", e.sys.calls)
	}
	// Not retried on the next sync, even once healthy...
	e.sys.healthy = nil
	builds := e.sys.builds
	e.sync()
	if e.current("hello") != good || e.sys.builds != builds {
		t.Error("failed release was retried without a change")
	}
	// ...until launch rebuild.
	if err := e.s.Rebuild("hello"); err != nil {
		t.Fatal(err)
	}
	e.sync()
	if e.current("hello") == good || e.sys.builds != builds+1 {
		t.Errorf("rebuild didn't redeploy: current=%s builds=%d", e.current("hello"), e.sys.builds)
	}
	if !e.sys.did("alert resolve launch-hello") || !e.sys.did("alert recover launch@hello.service") {
		t.Errorf("recovery not reported: %v", e.sys.calls)
	}
}

func TestToolchainChangeRebuilds(t *testing.T) {
	e := setup(t)
	e.sync()
	e.s.Toolchains = []byte("go 1.27.5\nesbuild 0.28.2\n")
	e.sync()
	if e.sys.builds != 2 || !e.sys.did("systemctl restart launch@hello.service") {
		t.Errorf("toolchain change didn't rebuild: builds=%d", e.sys.builds)
	}
}

func TestInvalidHostTomlKeepsLastGood(t *testing.T) {
	e := setup(t)
	e.sync()
	e.host.write(map[string]string{"host.toml": e.hostT + "bogus = 1\n"})
	err := e.sync()
	if err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("want an invalid-config error, got %v", err)
	}
	if e.sys.did("systemctl stop launch@hello") || e.file("var/cache/launch/caddy/hello.caddy") == "" {
		t.Error("an invalid host.toml took the experiment down")
	}
}

func TestRemoveStopsAndKeepsNothingButData(t *testing.T) {
	e := setup(t)
	e.sync()
	e.setExperiments("")
	if err := e.sync(); err != nil {
		t.Fatal(err)
	}
	if !e.sys.did("systemctl stop launch@hello.service") || e.file("var/cache/launch/caddy/hello.caddy") != "" ||
		e.file("run/systemd/system/launch@hello.service.d/50-launch.conf") != "" || exists(e.s.releases("hello")) {
		t.Errorf("not removed: %v", e.sys.calls)
	}
	if e.state("hello").Source != "" {
		t.Error("state kept")
	}
}

func TestRollbackPinsUntilFolderChanges(t *testing.T) {
	e := setup(t)
	e.sync()
	first := e.current("hello")
	e.moon.write(map[string]string{"hello/main.go": "v2"})
	e.sync()
	if len(e.s.Host.Experiments) != 0 {
		t.Fatal("the image's host.toml has no experiments; the test must match")
	}
	if _, err := e.s.Rollback("hello", false); err != nil {
		t.Fatal(err)
	}
	e.sync()
	if e.current("hello") != first {
		t.Fatalf("rollback didn't deploy the previous release")
	}
	// The rollback event links its commit, from the saved source alone.
	var rb *status.Event
	for i, ev := range e.status().Activity {
		if ev.Kind == "rollback" {
			rb = &e.status().Activity[i]
			break
		}
	}
	if rb == nil || rb.Commit == "" || !strings.HasPrefix(rb.CommitURL, "https://github.com/example/moonshots/commit/") {
		t.Errorf("rollback event: %+v", rb)
	}
	// Commits elsewhere keep the pin.
	e.moon.write(map[string]string{"other/x": "3"})
	e.sync()
	if e.current("hello") != first {
		t.Fatal("pin lost on an unrelated commit")
	}
	// The pin survives a toolchain change (rebuilt from the pinned commit).
	e.s.Toolchains = []byte("go 9\n")
	e.sync()
	if got := e.file("var/cache/launch/releases/hello/current/main.go"); got != "v1" {
		t.Fatalf("pinned rebuild used the wrong commit: main.go=%q", got)
	}
	// A change to the folder clears it.
	e.moon.write(map[string]string{"hello/main.go": "v3"})
	e.sync()
	if got := e.file("var/cache/launch/releases/hello/current/main.go"); got != "v3" {
		t.Fatalf("pin not cleared by a folder change: main.go=%q", got)
	}
	if e.state("hello").PinCommit != "" {
		t.Error("pin still set")
	}
}

func TestStaticAndProblems(t *testing.T) {
	e := setup(t)
	e.moon.write(map[string]string{
		"site/launch.toml": "static = \".\"\n", "site/index.html": "hi",
		// Still names itself, as launch.toml did before D60.
		"bad/launch.toml": "name = \"bad\"\nrun = \"./x\"\n",
	})
	e.setExperiments(`[[experiment]]
name = "hello"
repo = "github.com/example/moonshots"
path = "hello"
public = false

[[experiment]]
name = "site"
repo = "github.com/example/moonshots"
path = "site"
public = true

[[experiment]]
name = "bad"
repo = "github.com/example/moonshots"
path = "bad"
public = false
`)
	if err := e.sync(); err != nil {
		t.Fatalf("per-experiment problems must not fail the sync: %v", err)
	}
	if !strings.Contains(e.file("var/cache/launch/caddy/site.caddy"), "file_server") || e.sys.did("systemctl restart launch@site") {
		t.Error("static site not served as files")
	}
	// Nothing asks systemd about a static experiment's unit: it has no
	// ExecStart=, and loading it logs "Refusing" (D78).
	for _, c := range e.sys.calls {
		if strings.Contains(c, "launch@site") && !strings.HasPrefix(c, "alert ") {
			t.Errorf("touched the static experiment's unit: %q", c)
		}
	}
	// A problem is reported under the name host.toml gives, even when the
	// experiment's own launch.toml can't be read.
	if e.sys.did("alert open launch-hello") || !e.sys.did("alert open launch-bad") {
		t.Errorf("invalid manifest misreported: %v", e.sys.calls)
	}
	if b := e.statusOf("bad"); b.State != status.NotDeployed || !strings.Contains(b.Problem, "launch.toml is invalid") || b.URL == "" {
		t.Errorf("bad in status: %+v", b)
	}
	if e.current("hello") == "" {
		t.Error("the first hello should still deploy")
	}
	// Removing the broken entries closes their issues.
	e.sys.calls = nil
	e.setExperiments(`[[experiment]]
name = "hello"
repo = "github.com/example/moonshots"
path = "hello"
public = false
`)
	e.sync()
	for _, c := range e.sys.calls {
		if strings.Contains(c, "launch@site") && !strings.HasPrefix(c, "alert ") {
			t.Errorf("removing the static experiment touched its unit: %q", c)
		}
	}
	if !e.sys.did("alert resolve launch-bad") {
		t.Errorf("launch-bad not resolved after removal: %v", e.sys.calls)
	}
	// And a quiet sync touches no issues.
	e.sync()
	if e.sys.did("alert open") || e.sys.did("alert resolve launch-bad") {
		t.Errorf("quiet sync touched issues: %v", e.sys.calls)
	}
}

// An experiment whose launch.toml breaks keeps its last release running,
// found by the name host.toml gives it (D60), and says why in the status.
func TestInvalidManifestKeepsPrevious(t *testing.T) {
	e := setup(t)
	e.sync()
	rel := e.current("hello")
	e.moon.write(map[string]string{"hello/launch.toml": helloToml + "port = 80\n"})
	if err := e.sync(); err != nil {
		t.Fatal(err)
	}
	if e.current("hello") != rel || !e.sys.did("alert open launch-hello") {
		t.Errorf("release %s (want %s), calls %v", e.current("hello"), rel, e.sys.calls)
	}
	if h := e.statusOf("hello"); h.State != "active" || h.Release != rel || !strings.Contains(h.Problem, "launch.toml is invalid") {
		t.Errorf("hello in status: %+v", h)
	}
}

func (e *env) kinds() []string {
	var out []string
	for _, ev := range e.status().Activity {
		out = append(out, ev.Kind+" "+ev.Name)
	}
	return out
}

// The activity feed (D61): boots, image updates and what launch did,
// newest first, kept across syncs and capped.
func TestActivity(t *testing.T) {
	e := setup(t)
	write := func(rel, content string) {
		p := filepath.Join(e.s.Root, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(content), 0o644)
	}
	write("proc/sys/kernel/random/boot_id", "boot-1\n")
	write("usr/lib/os-release", "IMAGE_VERSION=20261207.aaaaaaa\n")
	e.sync()
	if got := strings.Join(e.kinds(), ","); got != "deploy hello,boot " {
		t.Fatalf("first sync: %s", got)
	}
	if ev := e.status().Activity[0]; ev.Text != "deployed "+ev.Commit || len(ev.Commit) != 7 ||
		!strings.HasPrefix(ev.CommitURL, "https://github.com/example/moonshots/commit/"+ev.Commit) {
		t.Errorf("deploy names and links its commit: %+v", ev)
	}
	// A quiet sync in the same boot adds nothing.
	e.sync()
	if n := len(e.status().Activity); n != 2 {
		t.Errorf("quiet sync added events: %v", e.kinds())
	}
	// A broken build, then removal.
	e.moon.write(map[string]string{"hello/launch.toml": strings.Replace(helloToml, `build = "`, `build = "exit 1; `, 1)})
	e.sync()
	e.setExperiments("")
	e.sync()
	if got := strings.Join(e.kinds()[:2], ","); got != "removed hello,build-failed hello" {
		t.Errorf("after build failure and removal: %v", e.kinds())
	}
	// A reboot into a new image is an update; into the same image, a boot.
	write("proc/sys/kernel/random/boot_id", "boot-2\n")
	write("usr/lib/os-release", "IMAGE_VERSION=20261208.bbbbbbb\n")
	e.sync()
	if ev := e.status().Activity[0]; ev.Kind != "update" || ev.Text != "booted new image 20261208.bbbbbbb (was 20261207.aaaaaaa)" {
		t.Errorf("update: %+v", ev)
	}
	write("proc/sys/kernel/random/boot_id", "boot-3\n")
	e.sync()
	if ev := e.status().Activity[0]; ev.Kind != "boot" || ev.Text != "booted 20261208.bbbbbbb" {
		t.Errorf("boot: %+v", ev)
	}
	// The minute refresh keeps the feed.
	if err := e.s.RefreshStatus(); err != nil || len(e.status().Activity) != 6 {
		t.Errorf("refresh dropped activity: %v %v", err, e.kinds())
	}
	// The file is capped, and the status file carries the newest few.
	for i := 0; i < ActivityKeep; i++ {
		write("proc/sys/kernel/random/boot_id", fmt.Sprintf("boot-x%d\n", i))
		e.sync()
	}
	var feed []status.Event
	b, _ := os.ReadFile(filepath.Join(e.s.StateDir(), activityFile))
	json.Unmarshal(b, &feed)
	if len(feed) != ActivityKeep || len(e.status().Activity) != ActivityShow {
		t.Errorf("kept %d (want %d), showing %d (want %d)", len(feed), ActivityKeep, len(e.status().Activity), ActivityShow)
	}
}

// Every service the image ships is either shown in the activity feed or
// left out with a reason (D91), so a new built-in can't be forgotten.
func TestEveryServiceIsClassified(t *testing.T) {
	units, err := filepath.Glob("../../../files/usr/lib/systemd/system/*.service")
	if err != nil || len(units) == 0 {
		t.Fatalf("no services found: %v", err)
	}
	shown := map[string]bool{}
	for _, b := range Builtins {
		shown[b.Unit] = true
		if _, left := LeftOut[b.Unit]; left {
			t.Errorf("%s is both shown and left out", b.Unit)
		}
	}
	inImage := map[string]bool{}
	for _, u := range units {
		name := filepath.Base(u)
		inImage[name] = true
		if _, left := LeftOut[name]; !shown[name] && !left {
			t.Errorf("%s is new: add it to Builtins in activity.go if a run of it is news in itself, "+
				"or to LeftOut with the reason if it would flood the feed or its work already shows elsewhere (D91)", name)
		}
	}
	for name := range LeftOut {
		if !inImage[name] {
			t.Errorf("LeftOut lists %s, which the image no longer has", name)
		}
	}
	for _, b := range Builtins {
		if strings.HasPrefix(b.Unit, "gantry-") && !inImage[b.Unit] {
			t.Errorf("Builtins lists %s, which the image no longer has", b.Unit)
		}
	}
}

// Built-ins' runs join the feed once each, in time order, failures marked.
func TestActivityBuiltinRuns(t *testing.T) {
	e := setup(t)
	at := func(m int) time.Time { return time.Date(2026, 12, 21, 3, m, 0, 0, time.UTC) }
	e.sys.runs = map[string]status.Run{
		"gantry-backup.service":      {Start: at(0), End: at(2), Result: "success"},
		"gantry-posture.service":     {Start: at(5), End: at(6), Result: "exit-code"},
		"gantry-heartbeat.service":   {Start: at(7)}, // still running
		"gantry-alert-flush.service": {Start: at(1), End: at(1), Result: "success"},
	}
	e.sync()
	var runs []status.Event
	for _, ev := range e.status().Activity {
		if ev.Unit != "" {
			runs = append(runs, ev)
		}
	}
	if len(runs) != 2 ||
		runs[0].Kind != "run-failed" || runs[0].Text != "posture check failed after 1m0s (exit-code)" || !runs[0].Time.Equal(at(6)) ||
		runs[1].Kind != "ran" || runs[1].Text != "backup ran in 2m0s" || runs[1].Unit != "gantry-backup.service" {
		t.Fatalf("runs: %+v", runs)
	}
	// The same runs aren't recorded again; the heartbeat is once it ends.
	e.sys.runs["gantry-heartbeat.service"] = status.Run{Start: at(7), End: at(8), Result: "success"}
	e.sync()
	runs = nil
	for _, ev := range e.status().Activity {
		if ev.Unit != "" {
			runs = append(runs, ev)
		}
	}
	if len(runs) != 3 || runs[0].Text != "heartbeat ran in 1m0s" {
		t.Errorf("second sync: %+v", runs)
	}
}

// Experiment state lives under experiments/, so any valid name works,
// including the names of launch's own files (D61).
func TestNamesCantCollideWithLaunchFiles(t *testing.T) {
	e := setup(t)
	e.moon.write(map[string]string{"ports/launch.toml": helloToml, "ports/main.go": "v1"})
	e.setExperiments(`[[experiment]]
name = "hello"
repo = "github.com/example/moonshots"
path = "hello"
public = false

[[experiment]]
name = "ports"
repo = "github.com/example/moonshots"
path = "ports"
public = false
`)
	if err := e.sync(); err != nil {
		t.Fatal(err)
	}
	e.sync()
	if e.current("ports") == "" || e.current("hello") == "" {
		t.Fatalf("not both deployed: ports %q hello %q", e.current("ports"), e.current("hello"))
	}
	m := store{e.s.StateDir()}.ports()
	if m["hello"] == 0 || m["ports"] == 0 || m["hello"] == m["ports"] {
		t.Errorf("port map: %v", m)
	}
}

func TestReleaseName(t *testing.T) {
	a := ReleaseName("0123456789abcdef", []byte("go 1"))
	if !strings.HasPrefix(a, "0123456789ab-") || a == ReleaseName("0123456789abcdef", []byte("go 2")) {
		t.Errorf("bad release name %q", a)
	}
}

func (e *env) status() *status.Status {
	e.t.Helper()
	st, err := status.Read(e.s.StatusPath())
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

func (e *env) statusOf(name string) status.Experiment {
	e.t.Helper()
	for _, x := range e.status().Experiments {
		if x.Name == name {
			return x
		}
	}
	e.t.Fatalf("%s not in status", name)
	return status.Experiment{}
}

func TestStatusFile(t *testing.T) {
	e := setup(t)
	// Before any sync there's no lock file: the refresh records history
	// but writes no status and, read-only towards launch's state, creates
	// no lock file.
	if err := e.s.RefreshStatus(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.s.StateDir(), "lock")); !os.IsNotExist(err) {
		t.Errorf("refresh created the lock file: %v", err)
	}
	if _, err := os.Stat(e.s.StatusPath()); !os.IsNotExist(err) {
		t.Errorf("refresh before a sync wrote the status: %v", err)
	}
	minutes := func() int {
		hf, err := history.Load(filepath.Join(e.s.Root, history.Path))
		if err != nil {
			t.Fatal(err)
		}
		return len(hf.Minutes)
	}
	if n := minutes(); n != 1 {
		t.Errorf("a refresh before any sync recorded %d minutes, want 1", n)
	}
	os.MkdirAll(filepath.Join(e.s.Root, "usr/lib"), 0o755)
	os.WriteFile(filepath.Join(e.s.Root, "usr/lib/os-release"), []byte("ID=fedora\nIMAGE_VERSION=20261206.abc1234\n"), 0o644)
	e.setExperiments(`[[experiment]]
name = "hello"
repo = "github.com/example/moonshots"
path = "hello"
public = true

[[experiment]]
name = "missing"
repo = "github.com/example/moonshots"
path = "missing"
`)
	if err := e.sync(); err != nil {
		t.Fatal(err)
	}
	st := e.status()
	if st.LogsURL != "https://logs."+e.s.Host.Caddy.Domain {
		t.Errorf("logs_url = %q", st.LogsURL)
	}
	if st.Hostname != e.s.Host.Hostname || st.Image != "20261206.abc1234" || !st.Sync.OK || len(st.Experiments) != 2 {
		t.Fatalf("status: %+v", st)
	}
	h := e.statusOf("hello")
	if h.Name != "hello" || !h.Public || h.State != "active" || !h.Healthy || h.Port != 10000 || h.Health != "/healthz" ||
		h.Release != e.current("hello") || h.Commit == "" || h.Problem != "" || !strings.HasPrefix(h.URL, "https://hello.") {
		t.Errorf("hello: %+v", h)
	}
	if h.Deployed.IsZero() || h.Memory != 42<<20 || h.MemoryMax != 512<<20 || h.CommitURL != "https://github.com/example/moonshots/commit/"+h.Commit {
		t.Errorf("hello's deploy and unit figures: %+v", h)
	}
	if st.Host.DiskTotal == 0 || st.Host.Rollback == "" || st.Alerts != nil {
		t.Errorf("host: %+v alerts %+v", st.Host, st.Alerts)
	}
	m := e.statusOf("missing")
	if m.State != status.NotDeployed || !strings.Contains(m.Problem, `path "missing" not found`) {
		t.Errorf("missing: %+v", m)
	}
	if fi, _ := os.Stat(e.s.StatusPath()); fi.Mode().Perm() != 0o644 {
		t.Errorf("status file mode %v, want world-readable", fi.Mode().Perm())
	}

	// A broken build: still running the old release, with the problem noted.
	e.moon.write(map[string]string{"hello/launch.toml": strings.Replace(helloToml, `build = "`, `build = "exit 1; `, 1)})
	e.sync()
	if h := e.statusOf("hello"); !h.Healthy || !strings.Contains(h.Problem, "failed to build") {
		t.Errorf("after broken build: %+v", h)
	}

	// The minute refresh never runs bootc status (D77): it keeps the image
	// fields the sync wrote.
	before := e.status().Host
	e.sys.calls = nil
	if err := e.s.RefreshStatus(); err != nil {
		t.Fatal(err)
	}
	for _, c := range e.sys.calls {
		if c == "bootc status" {
			t.Error("the refresh ran bootc status")
		}
	}
	if h := e.status().Host; h.Rollback != before.Rollback || !h.ImageBuilt.Equal(before.ImageBuilt) || h.Rollback == "" {
		t.Errorf("refresh lost the image fields: %+v, had %+v", h, before)
	}

	// The minute refresh updates live fields only, and leaves the status
	// alone during a sync, but still records the minute's history (D75).
	e.sys.healthy = func(int) bool { return false }
	unlock, _ := Lock(e.s.StateDir())
	if _, err := TryLock(e.s.StateDir()); !errors.Is(err, ErrBusy) {
		t.Errorf("read-only TryLock during a sync: %v, want ErrBusy", err)
	}
	if err := e.s.RefreshStatus(); err != nil {
		t.Fatal(err)
	}
	if !e.statusOf("hello").Healthy {
		t.Error("refresh wrote the status while the lock was held")
	}
	if n := minutes(); n != 3 {
		t.Errorf("refresh during a sync: %d minutes, want 3", n)
	}
	unlock()
	if err := e.s.RefreshStatus(); err != nil {
		t.Fatal(err)
	}
	if h := e.statusOf("hello"); h.Healthy || h.Release == "" {
		t.Errorf("after refresh: %+v", h)
	}

	// Each refresh records a minute of history (D73), with network figures
	// once the counters exist (the refreshes above had none), and
	// summarises it into the status; a sync only carries the summary forward.
	put := func(p, c string) {
		os.MkdirAll(filepath.Join(e.s.Root, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(e.s.Root, p), []byte(c), 0o644)
	}
	put("proc/net/route", "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\n ens4\t00000000\t0100960A\t0003\t0\t0\t100\n")
	put("proc/net/dev", "h1\nh2\n  ens4: 5000 1 0 0 0 0 0 0 700 1 0 0 0 0 0 0\n")
	if err := e.s.RefreshStatus(); err != nil {
		t.Fatal(err)
	}
	hf, err := history.Load(filepath.Join(e.s.Root, history.Path))
	if err != nil || len(hf.Minutes) != 5 || hf.Last == nil || hf.Last.Iface != "ens4" || hf.Last.Rx != 5000 {
		t.Fatalf("history after a refresh: %v %+v", err, hf)
	}
	if hs := e.status().History; hs == nil || len(hs.Buckets) != 288 || hs.Iface != "ens4" {
		t.Errorf("status history: %+v", hs)
	}
	e.sync()
	if hs := e.status().History; hs == nil || hs.Iface != "ens4" {
		t.Errorf("a sync keeps the summary: %+v", hs)
	}
	if hf2, _ := history.Load(filepath.Join(e.s.Root, history.Path)); len(hf2.Minutes) != len(hf.Minutes) {
		t.Errorf("a sync must not record a sample: %d", len(hf2.Minutes))
	}
}

func TestCrashLoopRecoversOnlyWhenStable(t *testing.T) {
	e := setup(t)
	e.sys.age = 0 // units seem to have just started
	e.sync()
	unit := "launch@hello.service"
	// Crashed and hit the start limit: the sync restarts it and it answers
	// its health check, but it has only just started, so the issue stays.
	delete(e.sys.active, unit)
	e.sync()
	if !e.sys.did("systemctl restart "+unit) || e.sys.did("alert recover "+unit) {
		t.Fatalf("restarted crash-looper reported recovered: %v", e.sys.calls)
	}
	// Still up StableFor later, untouched: now it has recovered.
	e.sys.age = StableFor + time.Minute
	e.sync()
	if e.sys.did("systemctl restart "+unit) || !e.sys.did("alert recover "+unit) {
		t.Errorf("stable experiment not reported recovered: %v", e.sys.calls)
	}
}

// An experiment that switches from run to static has its unit stopped when
// its drop-in goes, and isn't asked about again (D78).
func TestRunToStatic(t *testing.T) {
	e := setup(t)
	e.setExperiments(`[[experiment]]
name = "hello"
repo = "github.com/example/moonshots"
path = "hello"
`)
	if err := e.sync(); err != nil {
		t.Fatal(err)
	}
	dropIn := filepath.Join(e.s.Root, "run/systemd/system/launch@hello.service.d")
	if _, err := os.Stat(dropIn); err != nil {
		t.Fatalf("no drop-in for a running experiment: %v", err)
	}
	e.moon.write(map[string]string{"hello/launch.toml": "static = \".\"\n", "hello/index.html": "hi"})
	e.sys.calls = nil
	if err := e.sync(); err != nil {
		t.Fatal(err)
	}
	if !e.sys.did("systemctl stop launch@hello.service") {
		t.Errorf("the old unit wasn't stopped: %v", e.sys.calls)
	}
	if _, err := os.Stat(dropIn); !os.IsNotExist(err) {
		t.Errorf("drop-in still there: %v", err)
	}
	e.sys.calls = nil
	e.sync()
	for _, c := range e.sys.calls {
		if strings.Contains(c, "launch@hello") && !strings.HasPrefix(c, "alert ") {
			t.Errorf("a later sync touched the static experiment's unit: %q", c)
		}
	}
}
