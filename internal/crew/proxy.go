package crew

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// hostProxy is ox's own proxy for a crew Claude's sandbox: the sandbox lets
// commands reach only this port (sandbox.network.httpProxyPort), and the
// proxy opens an https tunnel only to the run's hosts. It notes each host
// it refused, for the run's report. Plain http goes nowhere. A known port with no password is what
// Java needs: the sandbox's own proxy has neither.
type hostProxy struct {
	ln    net.Listener
	srv   *http.Server
	hosts []string

	mu      sync.Mutex
	refused []string
}

// startProxy starts a proxy for hosts on a loopback port of its own.
func startProxy(hosts []string) (*hostProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("start the run's proxy: %w", err)
	}
	p := &hostProxy{ln: ln, hosts: hosts}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second}
	go p.srv.Serve(ln)
	return p, nil
}

// Port is the loopback port the proxy listens on.
func (p *hostProxy) Port() int { return p.ln.Addr().(*net.TCPAddr).Port }

// Close stops the proxy and says which hosts it refused, once each, in the
// order it refused them.
func (p *hostProxy) Close() []string {
	_ = p.srv.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.refused)
}

// hostAllowed says whether host is one of hosts: the same name, case
// aside, or under a "*.example.com" entry.
func hostAllowed(hosts []string, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, h := range hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == host || strings.HasPrefix(h, "*.") && strings.HasSuffix(host, h[1:]) {
			return true
		}
	}
	return false
}

func (p *hostProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		p.refuse(w, r.URL.Hostname(), "ox's proxy opens https tunnels only")
		return
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil || !hostAllowed(p.hosts, host) {
		p.refuse(w, host, host+" isn't one of the repo's hosts")
		return
	}
	up, err := (&net.Dialer{Timeout: 15 * time.Second}).DialContext(r.Context(), "tcp", r.Host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		up.Close()
		http.Error(w, "can't tunnel", http.StatusInternalServerError)
		return
	}
	conn, buf, err := hj.Hijack()
	if err != nil {
		up.Close()
		return
	}
	_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	go func() {
		_, _ = io.Copy(up, buf)
		_ = up.Close()
	}()
	_, _ = io.Copy(conn, up)
	_ = conn.Close()
}

func (p *hostProxy) refuse(w http.ResponseWriter, host, why string) {
	if host = strings.ToLower(host); host != "" {
		p.mu.Lock()
		if !slices.Contains(p.refused, host) {
			p.refused = append(p.refused, host)
		}
		p.mu.Unlock()
	}
	http.Error(w, "ox: "+why, http.StatusForbidden)
}
