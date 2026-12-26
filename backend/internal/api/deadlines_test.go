package api_test

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"gitly/internal/api"
)

// TestRESTSlowBodyCutOff is a hostile test: a client that trickles its
// request body slower than the read deadline is cut off instead of holding
// the connection and handler until it finishes.
func TestRESTSlowBodyCutOff(t *testing.T) {
	env := newTestEnvOpts(t, false, api.WithRESTDeadlines(300*time.Millisecond, 2*time.Second))

	conn, err := net.Dial("tcp", env.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	const bodyLen = 100
	fmt.Fprintf(conn, "POST /api/v1/auth/login HTTP/1.1\r\nHost: localhost\r\nOrigin: http://localhost:3000\r\n"+
		"Content-Type: application/json\r\nContent-Length: %d\r\n\r\n", bodyLen)

	// Send one byte every 100ms: the whole body would take 10 seconds.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for i := 0; i < bodyLen; i++ {
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
			if _, err := conn.Write([]byte(" ")); err != nil {
				return
			}
		}
	}()

	start := time.Now()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err == nil {
		resp.Body.Close()
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatalf("server kept reading a trickled body for %v", time.Since(start))
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("server answered after %v, want it cut off near the 300ms read deadline", elapsed)
	}
}
