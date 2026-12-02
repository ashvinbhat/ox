package web

import (
	"fmt"
	"net"
	"strings"
)

// DefaultAddr is where ox serve listens unless OX_ADDR says otherwise.
const DefaultAddr = "127.0.0.1:7400"

// CheckAddr refuses an address other machines can reach, unless allowRemote.
// The page shows Ashvin's asks and threads, and has no login yet.
func CheckAddr(addr string, allowRemote bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("address %q: %w", addr, err)
	}
	if allowRemote || loopback(host) {
		return nil
	}
	return fmt.Errorf("%s is not a loopback address, and ox serve has no login: anyone who reaches it sees your asks. Use 127.0.0.1, or pass --allow-remote", addr)
}

// Listen checks addr, then listens on it.
func Listen(addr string, allowRemote bool) (net.Listener, error) {
	if err := CheckAddr(addr, allowRemote); err != nil {
		return nil, err
	}
	return net.Listen("tcp", addr)
}

// loopback reports a host that only this machine reaches: localhost or a
// loopback IP. An empty host binds every interface, so it isn't one.
func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// loopbackHost reports a request Host header naming this machine. A page on
// another site can point its own name at 127.0.0.1 (DNS rebinding); its
// requests carry that name, so they're refused.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return loopback(host)
}
