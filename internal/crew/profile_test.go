package crew

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ashvinbhat/ox/internal/config"
)

// backendProfile is a Maven repo's profile, as the backend's reads.
func backendProfile() *Profile {
	return &Profile{
		Repo:    "backend",
		Test:    "./mvnw -pl {module} -am -Dsurefire.failIfNoSpecifiedTests=false -Dtest={tests} test",
		Pass:    "BUILD SUCCESS",
		Hosts:   []string{"repo.maven.apache.org", "jitpack.io"},
		His:     []string{"./mvnw clean install"},
		PRTitle: "CB-{ticket}: {title}",
	}
}

func envOf(t *testing.T, out string) map[string]string {
	t.Helper()
	env := map[string]string{}
	for _, kv := range strings.Split(recorded(t, out, "env"), "\n") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	return env
}

type claudeSettingsFile struct {
	Sandbox struct {
		Filesystem struct{ AllowWrite, DenyRead []string }
		Network    struct {
			AllowedDomains []string
			HTTPProxyPort  int `json:"httpProxyPort"`
		}
	}
	Permissions struct{ Allow, Deny []string }
}

func TestAProfileGivesTheBuilderItsRecipeAndNothingElse(t *testing.T) {
	p := Brief{Goal: "Fix the segment name", Repo: "r", Profile: backendProfile()}.Prompt()
	for _, want := range []string{
		"with the repo's test recipe only, never the whole suite or another test command: ./mvnw -pl {module} -am -Dsurefire.failIfNoSpecifiedTests=false -Dtest={tests} test\n",
		"Fill in {module} with the module your change touches and {tests} with the tests that cover it",
		`their output holds the line "BUILD SUCCESS", whatever the exit code`,
		"Packages come only from repo.maven.apache.org, jitpack.io",
		"Never run these: ./mvnw clean install. They're Ashvin's to run",
		"Never create, copy or read a .env file",
		`"his": [`,
	} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	if strings.Contains(p, "Run the tests that cover your change.") {
		t.Error("a profile's prompt still leaves the tests to the agent")
	}
	plain := Brief{Goal: "g", Repo: "r"}.Prompt()
	if !strings.Contains(plain, "Run the tests that cover your change.") || strings.Contains(plain, "test recipe") {
		t.Errorf("a repo with no profile got a recipe:\n%s", plain)
	}
	none := Profile{Test: "go test ./..."}.Rules("the change")
	if !strings.Contains(none, "The sandbox has no network") || strings.Contains(none, "Fill in") {
		t.Errorf("a profile with no hosts or placeholders reads:\n%s", none)
	}
}

func TestAProfileRunPassesOnItsLineAndFlagsHisCommands(t *testing.T) {
	repo := newRepo(t)
	bin, out := fake(t, "claude-profile.jsonl", "README.md")
	a, _ := NewAgent("claude", Options{Bin: bin})

	e, evs := run(t, context.Background(), a, PolicyFrom(config.CrewConfig{}), Brief{Goal: "Fix the segment name", Repo: repo, Profile: backendProfile()})

	var verdicts []string
	for _, tx := range texts(evs, KindTests) {
		if strings.HasPrefix(tx, "passed") || strings.HasPrefix(tx, "failed") {
			verdicts = append(verdicts, tx)
		}
	}
	// The second test command piped through tail: exit 0, BUILD FAILURE.
	// The third held BUILD SUCCESS though a later command exited 1.
	if want := []string{"failed: [INFO] BUILD FAILURE", "passed: [INFO] BUILD SUCCESS"}; !slices.Equal(verdicts, want) {
		t.Errorf("verdicts = %q, want %q", verdicts, want)
	}
	r := e.Report
	if r.Status != StatusDone || !r.PassLine {
		t.Errorf("report = %+v, want done with the pass line", r)
	}
	if !slices.Contains(r.Unsure, "it ran ./mvnw clean install, which is Ashvin's to run") {
		t.Errorf("unsure = %q, want his full build flagged", r.Unsure)
	}
	if want := []string{"SegmentControllerIT: it needs the .env Mongo URL"}; !slices.Equal(r.His, want) {
		t.Errorf("his = %q, want %q", r.His, want)
	}

	var s claudeSettingsFile
	if err := readJSON(filepath.Join(e.Dir, "claude-settings.json"), &s); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Sandbox.Network.AllowedDomains, backendProfile().Hosts) || s.Sandbox.Network.HTTPProxyPort == 0 {
		t.Errorf("network = %+v, want the profile's hosts through ox's proxy", s.Sandbox.Network)
	}
	if !slices.Contains(s.Permissions.Deny, "Bash(./mvnw clean install:*)") {
		t.Errorf("deny = %q, want his full build denied", s.Permissions.Deny)
	}

	cache := realPath(filepath.Join(e.Dir, "cache"))
	env := envOf(t, out)
	if !strings.HasPrefix(env["MAVEN_OPTS"], "-Dmaven.repo.local="+filepath.Join(cache, "m2")) {
		t.Errorf("MAVEN_OPTS = %q, want Maven writing only the run's cache", env["MAVEN_OPTS"])
	}
	if env["npm_config_cache"] != filepath.Join(cache, "npm") || env["HUSKY"] != "0" {
		t.Errorf("npm_config_cache = %q, HUSKY = %q", env["npm_config_cache"], env["HUSKY"])
	}
	if realJava() != "" && env["JAVA_HOME"] != filepath.Join(cache, "java-home") {
		t.Errorf("JAVA_HOME = %q, want the run's java shim", env["JAVA_HOME"])
	}
}

func TestWithNoProfileTheExitCodeDecides(t *testing.T) {
	repo := newRepo(t)
	bin, _ := fake(t, "claude-profile.jsonl", "README.md")
	a, _ := NewAgent("claude", Options{Bin: bin})

	e, evs := run(t, context.Background(), a, PolicyFrom(config.CrewConfig{}), Brief{Goal: "Fix the segment name", Repo: repo})

	var verdicts []string
	for _, tx := range texts(evs, KindTests) {
		if strings.HasPrefix(tx, "passed") || strings.HasPrefix(tx, "failed") {
			verdicts = append(verdicts, tx)
		}
	}
	if want := []string{"failed: [INFO] BUILD FAILURE", "failed: [INFO] BUILD SUCCESS"}; !slices.Equal(verdicts, want) {
		t.Errorf("verdicts = %q, want %q", verdicts, want)
	}
	if e.Report.PassLine || len(e.Report.Unsure) != 0 {
		t.Errorf("report = %+v", e.Report)
	}
}

func TestTheProxyReachesOnlyTheRepoHosts(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("jar")) }))
	defer srv.Close()
	_, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "https://"), ":")

	px, err := startProxy([]string{"127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	pu, _ := url.Parse("http://127.0.0.1:" + strings.TrimPrefix(strings.TrimPrefix(px.ln.Addr().String(), "127.0.0.1"), ":"))
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(pu)
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	c := &http.Client{Transport: tr}

	resp, err := c.Get(srv.URL + "/jitpack/x.jar")
	if err != nil {
		t.Fatalf("a fetch from an allowed host failed: %v", err)
	}
	body := make([]byte, 3)
	resp.Body.Read(body)
	resp.Body.Close()
	if string(body) != "jar" {
		t.Errorf("fetched %q", body)
	}
	if _, err := c.Get("https://localhost:" + port + "/x.jar"); err == nil {
		t.Error("a fetch from a host not on the list went through")
	}
	if resp, err := (&http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}).Get("http://127.0.0.1:" + port + "/"); err == nil {
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("plain http got %d, want 403", resp.StatusCode)
		}
		resp.Body.Close()
	}
	if got := px.Close(); !slices.Equal(got, []string{"localhost", "127.0.0.1"}) {
		t.Errorf("refused = %q, want localhost, then plain http", got)
	}

	for host, want := range map[string]bool{"repo.example.com": true, "REPO.example.com.": true, "example.com": false, "badexample.com": false, "jitpack.io": true, "evil.jitpack.io": false} {
		if got := hostAllowed([]string{"*.example.com", "jitpack.io"}, host); got != want {
			t.Errorf("hostAllowed(%s) = %v, want %v", host, got, want)
		}
	}
}

// probeProxy is what an agent's fetch does in the sandbox: it reaches the
// network only through the proxy port in the run's settings.
const probeProxy = `while [ $# -gt 0 ]; do [ "$1" = --settings ] && f=$2; shift; done
port=$(sed -n 's/.*"httpProxyPort": *\([0-9]*\).*/\1/p' "$f")
curl -sS -o /dev/null -x "http://127.0.0.1:$port" https://pypi.org/simple/ || echo refused`

func TestAProxyRefusalIsBlockedAndUnsure(t *testing.T) {
	repo := newRepo(t)
	bin, out := fake(t, "claude-done.jsonl", "README.md")
	t.Setenv("FAKE_PROBE", probeProxy)
	a, _ := NewAgent("claude", Options{Bin: bin})

	e, evs := run(t, context.Background(), a, PolicyFrom(config.CrewConfig{}), Brief{Goal: "Add a line", Repo: repo, Profile: backendProfile()})

	if probe := recorded(t, out, "probe"); !strings.Contains(probe, "refused") {
		t.Fatalf("the probe got through: %s", probe)
	}
	if !slices.Contains(e.Report.Unsure, "the sandbox refused pypi.org: not one of the repo's hosts") {
		t.Errorf("unsure = %q", e.Report.Unsure)
	}
	if !slices.Contains(texts(evs, KindBlocked), "network · pypi.org: not one of the repo's hosts") {
		t.Errorf("blocked = %q", texts(evs, KindBlocked))
	}
}

func TestCodexGetsTheProfilesHostsAndNoReads(t *testing.T) {
	cache := "/runs/c1/cache"
	plain := strings.Join(codexArgs(cache, nil), " ")
	if !strings.Contains(plain, `sandbox_mode="workspace-write"`) || !strings.Contains(plain, "network_access=false") || strings.Contains(plain, "network_proxy") {
		t.Errorf("with no profile: %s", plain)
	}
	p := backendProfile()
	p.NoRead = []string{"/repos/backend/.env"}
	args := strings.Join(codexArgs(cache, p), " ")
	for _, want := range []string{
		"features.shell_snapshot=false",
		`default_permissions="ox"`,
		`permissions.ox.extends=":workspace"`,
		`permissions.ox.filesystem={"/runs/c1/cache"="write","/repos/backend/.env"="none"}`,
		"features.network_proxy=true",
		`permissions.ox.network={enabled=true,domains={"repo.maven.apache.org"="allow","jitpack.io"="allow"}}`,
	} {
		if !strings.Contains(args, want) {
			t.Errorf("codex args lack %s:\n%s", want, args)
		}
	}
	p.Hosts = nil
	if offline := strings.Join(codexArgs(cache, p), " "); strings.Contains(offline, "network") {
		t.Errorf("a profile with no hosts reaches the network: %s", offline)
	}
}

func TestARunNeverGetsTheMainCheckoutsSecrets(t *testing.T) {
	repo := newRepo(t)
	os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env\n"), 0o644)
	git(t, repo, "add", ".gitignore")
	git(t, repo, "commit", "-q", "-m", "ignore .env")
	os.WriteFile(filepath.Join(repo, ".env"), []byte("MONGO_URL=mongodb://prod\n"), 0o600)

	p := ProfileOf("backend", realPath(repo), config.RepoConfig{Test: "make test", CopyFiles: []string{".env", "../up", "/etc/passwd", "."}})
	env := filepath.Join(realPath(repo), ".env")
	if !slices.Equal(p.NoRead, []string{env}) {
		t.Fatalf("no-read = %q, want only the checkout's .env", p.NoRead)
	}

	bin, _ := fake(t, "claude-done.jsonl", "README.md")
	a, _ := NewAgent("claude", Options{Bin: bin})
	e, _ := run(t, context.Background(), a, PolicyFrom(config.CrewConfig{}), Brief{Goal: "Add a line", Repo: repo, Profile: &p})

	if _, err := os.Stat(filepath.Join(e.Worktree, ".env")); err == nil {
		t.Error("the run's worktree got the .env")
	}
	var s claudeSettingsFile
	if err := readJSON(filepath.Join(e.Dir, "claude-settings.json"), &s); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Sandbox.Filesystem.DenyRead, []string{env}) || !slices.Contains(s.Permissions.Deny, "Read(/"+env+")") {
		t.Errorf("sandbox denyRead = %q, deny = %q, want the .env unreadable", s.Sandbox.Filesystem.DenyRead, s.Permissions.Deny)
	}
	if len(s.Sandbox.Network.AllowedDomains) != 0 || s.Sandbox.Network.HTTPProxyPort != 0 {
		t.Errorf("a profile with no hosts reaches %+v", s.Sandbox.Network)
	}
}

func TestDraftProfileReadsTheRepo(t *testing.T) {
	backend := newRepo(t)
	os.WriteFile(filepath.Join(backend, "mvnw"), []byte("#!/bin/sh\n"), 0o755)
	os.WriteFile(filepath.Join(backend, "pom.xml"), []byte("<project><modules><module>commons</module></modules></project>\n"), 0o644)
	os.MkdirAll(filepath.Join(backend, "commons"), 0o755)
	os.WriteFile(filepath.Join(backend, "commons", "pom.xml"), []byte(`<project>
  <repositories>
    <repository><id>jitpack.io</id><url>https://jitpack.io</url></repository>
  </repositories>
  <distributionManagement><repository><url>https://nexus.internal/x</url></repository></distributionManagement>
</project>
`), 0o644)
	os.WriteFile(filepath.Join(backend, "CLAUDE.md"), []byte("# backend\n\nBuild with `./mvnw clean install`. Run all tests: `./mvnw test`.\n\n```bash\n$ ./mvnw -pl <module> -am -Dtest=<TestClass> test  # one class\n```\n"), 0o644)
	git(t, backend, "add", ".")
	git(t, backend, "commit", "-q", "-m", "maven")
	git(t, backend, "remote", "add", "origin", "git@github.com:CBX1/backend.git")

	rc, from := DraftProfile(backend)
	if from != "CLAUDE.md" || rc.Test != "./mvnw -pl {module} -am -Dtest={tests} test" {
		t.Errorf("test = %q from %s, want the targeted one from CLAUDE.md", rc.Test, from)
	}
	if rc.Pass != "BUILD SUCCESS" || !slices.Equal(rc.His, []string{"./mvnw clean install"}) || rc.PRTitle != "CB-{ticket}: {title}" {
		t.Errorf("draft = %+v", rc)
	}
	if !slices.Equal(rc.Hosts, []string{"repo.maven.apache.org", "jitpack.io"}) {
		t.Errorf("hosts = %q, want Central and the poms' repositories only", rc.Hosts)
	}

	front := t.TempDir()
	git(t, front, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(front, "package.json"), []byte(`{"name":"f"}`), 0o644)
	os.WriteFile(filepath.Join(front, "package-lock.json"), []byte(`{"packages":{"node_modules/a":{"resolved": "https://registry.npmjs.org/a/-/a-1.tgz"},"node_modules/b":{"resolved": "https://npm.pkg.github.com/b.tgz"}}}`), 0o644)
	os.WriteFile(filepath.Join(front, "AGENTS.md"), []byte("Unit: `npx vitest run --changed origin/main`\nE2E: `npx playwright test e2e/`\n"), 0o644)
	git(t, front, "remote", "add", "origin", "https://github.com/someone/front")
	rc, from = DraftProfile(front)
	if from != "AGENTS.md" || rc.Test != "npx vitest run --changed origin/main" || !slices.Equal(rc.His, []string{"npx playwright test"}) || rc.PRTitle != "{title}" {
		t.Errorf("frontend draft = %+v from %s", rc, from)
	}
	if !slices.Equal(rc.Hosts, []string{"registry.npmjs.org", "npm.pkg.github.com"}) {
		t.Errorf("frontend hosts = %q", rc.Hosts)
	}
	yml := ProfileYAML(rc)
	if strings.Contains(yml, "url") || !strings.Contains(yml, "test: npx vitest run --changed origin/main") {
		t.Errorf("draft YAML:\n%s", yml)
	}
}

func TestSavingAProfileKeepsOxYamlAndABackup(t *testing.T) {
	home := t.TempDir()
	repo := newRepo(t)
	git(t, repo, "remote", "add", "origin", "git@github.com:CBX1/backend.git")
	before := "# his comment\nslack_webhook_url: kept\nsome_key_ox_doesnt_know: 7\nrepos:\n    backend:\n        url: https://github.com/CBX1/backend\n        base_branch: main\n        copy_files:\n            - .env\n"
	os.WriteFile(filepath.Join(home, "ox.yaml"), []byte(before), 0o600)
	cp := ConfigProfiles{Home: home}

	if _, ok := cp.For(repo); ok {
		t.Fatal("a repo with no test recipe has a profile")
	}
	backup, err := cp.Save(repo, "test: ./mvnw -Dtest={tests} test\npass: BUILD SUCCESS\nhosts: [repo.maven.apache.org]\nhis: [./mvnw clean install]\npr_title: 'CB-{ticket}: {title}'\n")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(backup); string(b) != before || !strings.HasPrefix(filepath.Base(backup), "ox.yaml.before-profile-backend-") {
		t.Errorf("backup %s holds %q", backup, b)
	}
	if st, _ := os.Stat(backup); st.Mode().Perm() != 0o600 {
		t.Errorf("backup mode = %v", st.Mode().Perm())
	}
	after, _ := os.ReadFile(filepath.Join(home, "ox.yaml"))
	for _, want := range []string{"# his comment", "some_key_ox_doesnt_know: 7", "        copy_files:\n            - .env\n", "        test: ./mvnw -Dtest={tests} test\n", "        pr_title: 'CB-{ticket}: {title}'\n"} {
		if !strings.Contains(string(after), want) {
			t.Errorf("ox.yaml lacks %q:\n%s", want, after)
		}
	}
	p, ok := cp.For(repo)
	if !ok || p.Repo != "backend" || p.Pass != "BUILD SUCCESS" || !slices.Equal(p.His, []string{"./mvnw clean install"}) || len(p.NoRead) != 1 {
		t.Errorf("profile = %+v, %v", p, ok)
	}

	if _, err := cp.Save(repo, "test: make test\n"); err != nil {
		t.Fatal(err)
	}
	if p, _ := cp.For(repo); p.Test != "make test" || p.Pass != "" || len(p.Hosts) != 0 || p.PRTitle != "" {
		t.Errorf("a key the draft dropped stayed: %+v", p)
	}

	other := newRepo(t)
	if _, err := cp.Save(other, "test: make test\n"); err != nil {
		t.Fatal(err)
	}
	if p, ok := cp.For(other); !ok || p.Repo != filepath.Base(realPath(other)) || p.Test != "make test" {
		t.Errorf("a repo with no entry got %+v, %v", p, ok)
	}
	if _, err := cp.Save(other, "pass: ok\n"); err == nil {
		t.Error("a draft with no test recipe saved")
	}
}
