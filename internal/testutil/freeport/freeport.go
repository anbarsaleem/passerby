// Package freeport finds addresses for tests of programs that open a port later.
package freeport

import (
	"fmt"
	"math/rand/v2"
	"net"
	"testing"
)

// Address returns a free address on this machine. Its port is below those that
// systems give out by themselves, so no other test server gets it meanwhile.
func Address(t testing.TB) string {
	t.Helper()
	var err error
	for range 100 {
		address := fmt.Sprintf("127.0.0.1:%d", 20000+rand.IntN(12000)) //nolint:gosec // G404: not a secret.
		var listener net.Listener
		if listener, err = new(net.ListenConfig).Listen(t.Context(), "tcp", address); err == nil {
			_ = listener.Close()
			return address
		}
	}
	t.Fatal("no free port: ", err)
	return ""
}
