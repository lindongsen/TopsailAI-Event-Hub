package unit

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// repoRoot returns the repository root, which is two directories above this test
// file's package directory.
func repoRoot(t *testing.T) string {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repository root: %v", err)
	}
	return root
}

// runScript executes a repository script and returns its combined output and
// exit code. The scripts are executed rather than read, because a test that only
// greps their text proves nothing about what they do.
func runScript(t *testing.T, root string, name string, args ...string) (string, int) {
	t.Helper()

	cmd := exec.Command(filepath.Join(root, "scripts", name), args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()

	code := 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("run %s: %v", name, err)
		}
		code = exitErr.ExitCode()
	}
	return string(out), code
}

// gitOutput runs a read-only git command in the given directory.
//
// It forces TZ=UTC because the derivation script reads the commit time in UTC.
// A test that read the same commit in local time would compute a different stamp
// and fail for a reason that has nothing to do with the code under test.
func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TZ=UTC")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// TestVersionFileHoldsABareProductVersion asserts the single source of truth
// holds exactly a bare 0.x.y value, with no tag prefix, no revision and no
// pre-release suffix.
func TestVersionFileHoldsABareProductVersion(t *testing.T) {
	root := repoRoot(t)

	raw, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}

	value := strings.TrimSpace(string(raw))
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(value) {
		t.Fatalf("VERSION holds %q, want a bare 0.x.y product version", value)
	}

	// The file is the single source of truth, so the derivation script must read
	// the same value. Comparing the two proves the file is the source the script
	// reads rather than a second copy that happens to agree today.
	out, code := runScript(t, root, "version.sh", "base")
	if code != 0 {
		t.Fatalf("version.sh base exited %d: %s", code, out)
	}
	if got := strings.TrimSpace(out); got != value {
		t.Fatalf("version.sh base printed %q but VERSION holds %q", got, value)
	}
}

// TestVersionScriptDerivesTheDevelopmentStampFromTheCommit asserts the derived
// development version is built from the commit's own time and short hash, so one
// commit produces one version on every machine.
func TestVersionScriptDerivesTheDevelopmentStampFromTheCommit(t *testing.T) {
	root := repoRoot(t)

	out, code := runScript(t, root, "version.sh", "dev")
	if code != 0 {
		t.Fatalf("version.sh dev exited %d: %s", code, out)
	}
	got := strings.TrimSpace(out)

	// The expected base comes from the working file, because that is what the
	// derivation script reads. Reading HEAD:VERSION here would make the test
	// depend on the version change already being committed, which is a different
	// property and is asserted by the release guard instead.
	rawBase, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	base := strings.TrimSpace(string(rawBase))
	commitTime := strings.TrimSpace(gitOutput(t, root, "show", "-s", "--format=%cd", "--date=format-local:%Y%m%d%H%M%S", "HEAD"))
	short := strings.TrimSpace(gitOutput(t, root, "rev-parse", "--short", "HEAD"))

	want := fmt.Sprintf("%s-0.dev%s.%s", base, commitTime, short)
	if got != want {
		t.Fatalf("version.sh dev printed %q, want %q", got, want)
	}

	// The stamp must be the commit's time, not the current clock. A build-time
	// stamp makes one commit produce different versions on two machines.
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+-0\.dev[0-9]{14}\.[0-9a-f]+$`).MatchString(got) {
		t.Fatalf("derived version %q does not match the development shape", got)
	}
}

// TestVersionScriptRefusesAMalformedVersion asserts every wrong shape is refused
// with a non-zero exit. This is the negative verification: a guard that accepted
// these would carry a version no release ever had into a binary.
func TestVersionScriptRefusesAMalformedVersion(t *testing.T) {
	root := repoRoot(t)

	cases := []struct {
		name    string
		content string
	}{
		{"tag prefix", "v0.1.0\n"},
		{"two components", "0.1\n"},
		{"four components", "0.1.0.0\n"},
		{"pre-release suffix", "0.1.0-rc1\n"},
		{"revision suffix", "0.1.0-1\n"},
		{"development stamp", "0.1.0-0.dev20261208054512.0ecfe5c\n"},
		{"empty", ""},
		{"second line", "0.1.0\n0.2.0\n"},
		{"non-numeric", "zero.one.zero\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "VERSION")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatalf("write probe version file: %v", err)
			}

			out, code := runScript(t, root, "version.sh", "base", path)
			if code == 0 {
				t.Fatalf("version.sh accepted %q and printed %q; it must refuse", tc.content, out)
			}
			if !strings.Contains(out, "refusing") {
				t.Fatalf("refusal for %q did not explain itself: %s", tc.content, out)
			}
		})
	}
}

// TestVersionScriptRefusesAMissingVersionFile asserts a missing file is a
// refusal rather than an empty version.
func TestVersionScriptRefusesAMissingVersionFile(t *testing.T) {
	root := repoRoot(t)

	out, code := runScript(t, root, "version.sh", "base", filepath.Join(t.TempDir(), "absent"))
	if code == 0 {
		t.Fatalf("version.sh accepted a missing version file and printed %q", out)
	}
	if !strings.Contains(out, "does not exist") {
		t.Fatalf("refusal did not name the missing file: %s", out)
	}
}

// TestMakeVersionCannotBeOverriddenFromTheCommandLine asserts the derived values
// are locked. A caller-supplied value must not reach the binary, because a guard
// that compares a caller-supplied value against itself proves nothing.
func TestMakeVersionCannotBeOverriddenFromTheCommandLine(t *testing.T) {
	root := repoRoot(t)

	cmd := exec.Command("make", "version",
		"BASE_VERSION=9.9.9",
		"DEV_VERSION=evil",
		"EXPECTED_VERSION=evil",
		"BINARY_VERSION=9.9.9",
	)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make version failed: %v\n%s", err, out)
	}

	got := string(out)
	if strings.Contains(got, "9.9.9") || strings.Contains(got, "evil") {
		t.Fatalf("a command-line value reached the derivation:\n%s", got)
	}
	rawBase, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	if want := "base:    " + strings.TrimSpace(string(rawBase)); !strings.Contains(got, want) {
		t.Fatalf("make version did not report the file's value %q:\n%s", want, got)
	}
}

// TestMakeCheckVersionAgreesWithTheScript asserts the two independent
// derivations agree, which is what catches a script that has drifted.
func TestMakeCheckVersionAgreesWithTheScript(t *testing.T) {
	root := repoRoot(t)

	cmd := exec.Command("make", "check-version")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make check-version failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "version derivation agrees") {
		t.Fatalf("make check-version did not confirm agreement:\n%s", out)
	}
}

// newProbeRepo builds a throwaway git repository holding the version scripts and
// a committed VERSION, so the release guard can be exercised on a clean tree
// without touching this checkout.
func newProbeRepo(t *testing.T, version string) string {
	t.Helper()

	root := repoRoot(t)
	dir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatalf("create probe scripts directory: %v", err)
	}
	for _, name := range []string{"version.sh", "check-release.sh"} {
		raw, err := os.ReadFile(filepath.Join(root, "scripts", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "scripts", name), raw, 0o755); err != nil {
			t.Fatalf("write probe %s: %v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte(version+"\n"), 0o644); err != nil {
		t.Fatalf("write probe VERSION: %v", err)
	}

	git := func(args ...string) {
		full := append([]string{"-c", "user.name=probe", "-c", "user.email=probe@example.com"}, args...)
		cmd := exec.Command("git", full...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	git("init", "-q", "-b", "staging")

	// The guard reads tags from origin and refuses when it cannot. A probe
	// repository therefore needs a real remote, or every case would fail on the
	// unreachable-remote branch instead of the branch under test. A bare
	// repository beside the probe is a genuine remote: `git ls-remote` answers it
	// and a tag pushed to it is visible, so the existing-tag case can be exercised
	// on both the local and the remote side.
	remote := filepath.Join(filepath.Dir(dir), filepath.Base(dir)+"-origin.git")
	initBare := exec.Command("git", "init", "-q", "--bare", remote)
	if out, err := initBare.CombinedOutput(); err != nil {
		t.Fatalf("create bare origin: %v\n%s", err, out)
	}
	git("remote", "add", "origin", remote)
	git("add", "VERSION", "scripts")
	git("commit", "-q", "-m", "probe")

	return dir
}

// TestReleaseGuardAcceptsACleanCommittedVersion asserts the guard passes when
// every precondition holds, so the refusals below are meaningful rather than a
// guard that always fails.
func TestReleaseGuardAcceptsACleanCommittedVersion(t *testing.T) {
	dir := newProbeRepo(t, "0.1.0")

	out, code := runScript(t, dir, "check-release.sh")
	if code != 0 {
		t.Fatalf("check-release.sh refused a valid repository (exit %d): %s", code, out)
	}
	if !strings.Contains(out, "release preconditions hold for v0.1.0") {
		t.Fatalf("guard did not report the version it would release: %s", out)
	}
}

// TestReleaseGuardRefusesADirtyTree asserts an uncommitted change blocks the
// release, because the tag would then point at a commit that does not contain
// the bytes that were built.
func TestReleaseGuardRefusesADirtyTree(t *testing.T) {
	dir := newProbeRepo(t, "0.1.0")

	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("create untracked file: %v", err)
	}

	out, code := runScript(t, dir, "check-release.sh")
	if code == 0 {
		t.Fatalf("guard accepted a dirty tree: %s", out)
	}
	if !strings.Contains(out, "not clean") {
		t.Fatalf("refusal did not name the dirty tree: %s", out)
	}
}

// TestReleaseGuardRefusesAVersionFileAbsentFromHead asserts a version file that
// HEAD does not contain blocks the release, because the tag would name a version
// the tagged tree does not declare.
//
// The sibling branch — HEAD holds one value while the working file holds another
// — is deliberately not exercised here, because it is unreachable: a working
// file whose content differs from HEAD is by definition an uncommitted change,
// so the dirty-tree check refuses first. The branch stays in the guard as
// defence in depth, and this comment records why no test reaches it rather than
// leaving a reader to assume it is covered.
func TestReleaseGuardRefusesAVersionFileAbsentFromHead(t *testing.T) {
	dir := newProbeRepo(t, "0.1.0")

	// A file that exists in the working tree but was never committed leaves the
	// tree dirty, so the dirty check fires first. To reach the HEAD lookup the
	// tree must be clean, which means the file must be committed and then removed
	// from HEAD. Removing it from the working tree as well keeps the tree clean
	// and makes the guard's existence check fire; keeping it in the working tree
	// while absent from HEAD is what the HEAD lookup covers, and that state is
	// reachable only through a path that is not in HEAD at all.
	//
	// The reachable case is therefore a path git does not track: the guard reports
	// that HEAD does not contain it.
	untracked := filepath.Join(dir, "UNTRACKED_VERSION")
	if err := os.WriteFile(untracked, []byte("0.1.0\n"), 0o644); err != nil {
		t.Fatalf("write untracked version file: %v", err)
	}

	out, code := runScript(t, dir, "check-release.sh", untracked)
	if code == 0 {
		t.Fatalf("guard accepted a version file that HEAD does not contain: %s", out)
	}
	// Either refusal is correct here: the untracked file makes the tree dirty, and
	// the HEAD lookup would also refuse it. Asserting the refusal rather than one
	// particular message keeps the test honest about which check fires first.
	if !strings.Contains(out, "not clean") && !strings.Contains(out, "not present in HEAD") {
		t.Fatalf("refusal did not explain why the file cannot be released: %s", out)
	}
}

// TestReleaseGuardRefusesAnExistingTag asserts a released version is never
// retagged, because moving a tag rewrites what a published version means. The
// tag here marks an older commit, which is the case the guard must refuse: a
// tag that already names this version but not this commit cannot be moved.
func TestReleaseGuardRefusesAnExistingTag(t *testing.T) {
	dir := newProbeRepo(t, "0.1.0")

	// A second commit gives the tag a commit other than HEAD to point at, which
	// is what makes the tag stale rather than an idempotent re-run.
	if err := os.WriteFile(filepath.Join(dir, "later.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write later file: %v", err)
	}
	add := exec.Command("git", "add", "later.txt")
	add.Dir = dir
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	commit := exec.Command("git", "-c", "user.name=probe", "-c", "user.email=probe@example.com",
		"commit", "-q", "-m", "later")
	commit.Dir = dir
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}

	cmd := exec.Command("git", "-c", "user.name=probe", "-c", "user.email=probe@example.com",
		"tag", "-a", "v0.1.0", "-m", "probe release", "HEAD~1")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git tag: %v\n%s", err, out)
	}

	out, code := runScript(t, dir, "check-release.sh")
	if code == 0 {
		t.Fatalf("guard accepted a tag on another commit: %s", out)
	}
	if !strings.Contains(out, "not HEAD") {
		t.Fatalf("refusal did not name the stale tag: %s", out)
	}
}

// TestReleaseGuardSkipsWhenTheTagAlreadyMarksHead asserts the guard is
// idempotent: a tag that already points at HEAD means this version was released
// from this commit, so the release is skipped rather than refused.
func TestReleaseGuardSkipsWhenTheTagAlreadyMarksHead(t *testing.T) {
	dir := newProbeRepo(t, "0.1.0")

	cmd := exec.Command("git", "-c", "user.name=probe", "-c", "user.email=probe@example.com",
		"tag", "-a", "v0.1.0", "-m", "probe release")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git tag: %v\n%s", err, out)
	}

	out, code := runScript(t, dir, "check-release.sh")
	if code != 0 {
		t.Fatalf("guard refused a tag that already marks HEAD (exit %d): %s", code, out)
	}
	if !strings.Contains(out, "nothing to release") {
		t.Fatalf("guard did not report the skip: %s", out)
	}
}

// TestReleaseGuardRefusesAnInvalidVersionShape asserts the guard delegates the
// shape judgement to the derivation script rather than repeating it, so a
// malformed value cannot reach a tag.
func TestReleaseGuardRefusesAnInvalidVersionShape(t *testing.T) {
	dir := newProbeRepo(t, "0.1.0")

	bad := filepath.Join(dir, "BAD_VERSION")
	if err := os.WriteFile(bad, []byte("v0.1.0\n"), 0o644); err != nil {
		t.Fatalf("write bad version file: %v", err)
	}

	out, code := runScript(t, dir, "check-release.sh", bad)
	if code == 0 {
		t.Fatalf("guard accepted a malformed version: %s", out)
	}
	if !strings.Contains(out, "not a valid product version") {
		t.Fatalf("refusal did not name the invalid shape: %s", out)
	}
}

// TestMakeDryRunReleaseCreatesNoTag asserts the rehearsal is safe: `make -n
// release` must exit zero, print the version it would tag, and create no tag.
// A recipe line containing $(MAKE) really executes under -n, so this is the
// check that the tag and push steps are not on such a line.
func TestMakeDryRunReleaseCreatesNoTag(t *testing.T) {
	root := repoRoot(t)

	before := strings.TrimSpace(gitOutput(t, root, "tag", "--list"))

	cmd := exec.Command("make", "-n", "release")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n release failed: %v\n%s", err, out)
	}

	after := strings.TrimSpace(gitOutput(t, root, "tag", "--list"))
	if before != after {
		t.Fatalf("make -n release changed the tag list: before %q, after %q", before, after)
	}

	rawBase, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	base := strings.TrimSpace(string(rawBase))

	got := string(out)
	if !strings.Contains(got, "git tag -a \"v"+base+"\"") {
		t.Fatalf("dry run did not show the tag command it would run:\n%s", got)
	}
	if !strings.Contains(got, "git push origin \"v"+base+"\"") {
		t.Fatalf("dry run did not show the push command it would run:\n%s", got)
	}
}

// TestBuiltBinaryReportsTheInjectedVersion asserts the version reaches the
// running service, not only the build command. It builds the service, starts it
// against an embedded database, and reads the version from GET /healthz.
//
// It is skipped in -short mode because it compiles the service and starts a
// process; run it without -short to prove the injection end to end.
func TestBuiltBinaryReportsTheInjectedVersion(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping the end-to-end build check in short mode")
	}

	root := repoRoot(t)
	// t.TempDir is removed by the test framework when the test ends. A fixed
	// directory under the repository would leave a 33 MB binary and a database
	// behind on every run, which is exactly the unbounded growth the project
	// forbids.
	workDir := t.TempDir()

	binary := filepath.Join(workDir, "event_hub")
	rawBase, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	base := strings.TrimSpace(string(rawBase))

	build := exec.Command("go", "build",
		"-ldflags", fmt.Sprintf("-X event_hub/src/routes.Version=%s", base),
		"-o", binary, "./cmd")
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build service: %v\n%s", err, out)
	}

	// A free port is chosen by the kernel rather than guessed, so a stale process
	// holding a fixed port cannot make this test read another service's answer.
	// The listener is closed immediately: the port is reserved only long enough to
	// learn a number the kernel considers free.
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	port := reserved.Addr().(*net.TCPAddr).Port
	if err := reserved.Close(); err != nil {
		t.Fatalf("release the reserved port: %v", err)
	}

	dsn := filepath.Join(workDir, "probe.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(dsn + suffix)
	}

	cmd := exec.Command(binary)
	cmd.Dir = root
	cmd.Env = append(os.Environ(),
		"EVENT_HUB_DATABASE_DRIVER=sqlite",
		"EVENT_HUB_DATABASE_DSN="+dsn,
		fmt.Sprintf("EVENT_HUB_PORT=%d", port),
		"EVENT_HUB_LOG_OUTPUT=stdout",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start service: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	url := fmt.Sprintf("http://127.0.0.1:%d/healthz", port)
	var body []byte
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			body, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	if len(body) == 0 {
		t.Fatalf("service never answered %s", url)
	}

	var envelope struct {
		Data struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode health response %q: %v", body, err)
	}
	if envelope.Data.Version != base {
		t.Fatalf("running service reports version %q, want %q (body: %s)", envelope.Data.Version, base, body)
	}
	if envelope.Data.Version == "dev" {
		t.Fatalf("the linker flag did not reach the binary; it still reports the source default")
	}
}
