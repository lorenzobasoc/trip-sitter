package proc

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestStartWaitsForExitAndWritesLog(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "echo.log")
	p, err := Start(context.Background(), t.TempDir(), "echo hi", os.Environ(), logPath)
	if err != nil {
		t.Fatal(err)
	}
	<-p.Done()
	if p.Err() != nil {
		t.Fatalf("Err = %v", p.Err())
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hi") {
		t.Fatalf("log = %q, voluto \"hi\"", data)
	}
}

func TestStopKillsRunningProcess(t *testing.T) {
	p, err := Start(context.Background(), t.TempDir(), "sleep 30", os.Environ(), filepath.Join(t.TempDir(), "sleep.log"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("Stop ha impiegato %s", d)
	}
	select {
	case <-p.Done():
	default:
		t.Fatal("processo ancora vivo dopo Stop")
	}
}

func TestWaitHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(srv.Close)
	if err := WaitHTTP(context.Background(), srv.URL, 2*time.Second); err != nil {
		t.Fatalf("WaitHTTP su server attivo: %v", err)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://127.0.0.1:" + strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	if err := WaitHTTP(context.Background(), closed, 300*time.Millisecond); err == nil {
		t.Fatal("WaitHTTP su porta chiusa: nessun errore")
	}
}

func TestProcWaitHTTPFailsFastWithOutput(t *testing.T) {
	p, err := Start(context.Background(), t.TempDir(), "echo 'SyntaxError: boom' >&2; exit 1", os.Environ(), filepath.Join(t.TempDir(), "bad.log"))
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://127.0.0.1:" + strconv.Itoa(freeClosedPort(t))
	start := time.Now()
	err = p.WaitHTTP(context.Background(), closed, 20*time.Second)
	if d := time.Since(start); err == nil || d > 5*time.Second || !strings.Contains(err.Error(), "SyntaxError: boom") {
		t.Fatalf("err = %v dopo %s, voluti l'output del processo subito", err, d)
	}
}

func freeClosedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
