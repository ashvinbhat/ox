package crew

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// toolEnv points the package managers a run may use at the run's own
// cache, as goEnv does Go: the shared caches are read, never written,
// since a later build outside the sandbox would trust what a run planted
// there. Maven reads ~/.m2/repository after its own (maven.repo.local.tail)
// and writes only <cache>/m2; npm caches in <cache>/npm; husky stays off,
// as ox commits with hooks off. When the run reaches hosts, Java gets the
// sandbox's proxy from a shim (javaShim), since Java reads no proxy
// variable.
func toolEnv(cache string, proxied bool) []string {
	opts := "-Dmaven.repo.local=" + filepath.Join(cache, "m2")
	if home, err := os.UserHomeDir(); err == nil {
		shared := filepath.Join(home, ".m2", "repository")
		if st, err := os.Stat(shared); err == nil && st.IsDir() && !strings.ContainsAny(shared, " \t") {
			opts += " -Dmaven.repo.local.tail=" + shared
		}
	}
	env := []string{
		"MAVEN_OPTS=" + opts,
		"npm_config_cache=" + filepath.Join(cache, "npm"),
		"HUSKY=0",
	}
	if proxied {
		if home := javaShim(cache); home != "" {
			env = append(env, "JAVA_HOME="+home)
		}
	}
	return env
}

// realJava is the java a shim runs: $JAVA_HOME's, else the one on PATH.
func realJava() string {
	if jh := os.Getenv("JAVA_HOME"); jh != "" {
		if p := filepath.Join(jh, "bin", "java"); isExec(p) {
			return realPath(p)
		}
	}
	if p, err := exec.LookPath("java"); err == nil {
		return realPath(p)
	}
	return ""
}

func isExec(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

// javaShim writes <cache>/java-home/bin/java, which hands Java the
// sandbox's proxy from HTTPS_PROXY (host and port; Maven's resolver told to
// use them) and runs the real java, and returns <cache>/java-home for
// JAVA_HOME; "" when there's no java.
func javaShim(cache string) string {
	java := realJava()
	if java == "" || strings.Contains(java, "'") {
		return ""
	}
	home := filepath.Join(cache, "java-home")
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		return ""
	}
	script := `#!/bin/sh
# Written by ox for a crew run. Java reads no proxy variable, so this hands
# it the sandbox's proxy, then runs the real java.
p="${HTTPS_PROXY:-${https_proxy:-}}"
if [ -n "$p" ]; then
	p="${p#*://}"; p="${p%%/*}"; p="${p##*@}"
	set -- "-Dhttps.proxyHost=${p%:*}" "-Dhttps.proxyPort=${p##*:}" \
		"-Dhttp.proxyHost=${p%:*}" "-Dhttp.proxyPort=${p##*:}" \
		"-Dhttp.nonProxyHosts=localhost|127.0.0.1|[::1]" \
		"-Daether.connector.http.useSystemProperties=true" "$@"
fi
exec '` + java + `' "$@"
`
	if err := os.WriteFile(filepath.Join(home, "bin", "java"), []byte(script), 0o755); err != nil {
		return ""
	}
	return home
}
