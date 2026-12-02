package web

import (
	"strings"
	"testing"
)

func TestCheckAddrRefusesNonLoopbackWithoutFlag(t *testing.T) {
	remote := []string{"0.0.0.0:7400", ":7400", "[::]:7400", "192.168.1.20:7400", "ox.example.com:7400"}
	for _, addr := range remote {
		err := CheckAddr(addr, false)
		if err == nil || !strings.Contains(err.Error(), "--allow-remote") {
			t.Errorf("CheckAddr(%q, false) = %v, want a refusal naming --allow-remote", addr, err)
		}
		if err := CheckAddr(addr, true); err != nil {
			t.Errorf("CheckAddr(%q, true) = %v, want nil", addr, err)
		}
	}
	for _, addr := range []string{"127.0.0.1:7400", "localhost:7400", "[::1]:7400", "127.0.0.2:0"} {
		if err := CheckAddr(addr, false); err != nil {
			t.Errorf("CheckAddr(%q, false) = %v, want nil", addr, err)
		}
	}
	if err := CheckAddr("7400", false); err == nil {
		t.Error("CheckAddr(\"7400\") = nil, want an error for an address without a port")
	}
}

func TestListenBindsOnlyAfterTheCheck(t *testing.T) {
	if ln, err := Listen("0.0.0.0:0", false); err == nil {
		ln.Close()
		t.Fatal("Listen(0.0.0.0:0, false) bound every interface")
	}
	ln, err := Listen("127.0.0.1:0", false)
	if err != nil {
		t.Fatalf("Listen(127.0.0.1:0) = %v", err)
	}
	ln.Close()
}
