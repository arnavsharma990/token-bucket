package redis

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRedis is a tiny in-process RESP server implementing the subset of
// commands the client and store use: PING, AUTH, SELECT, GET, SET (PX), DEL,
// PEXPIRE and the CAS EVAL script.
type fakeRedis struct {
	ln     net.Listener
	mu     sync.Mutex
	data   map[string]string
	expiry map[string]time.Time
	conns  int
	closed chan struct{}
}

func startFakeRedis(t *testing.T) *fakeRedis {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeRedis{
		ln:     ln,
		data:   make(map[string]string),
		expiry: make(map[string]time.Time),
		closed: make(chan struct{}),
	}
	go f.acceptLoop()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *fakeRedis) addr() string { return f.ln.Addr().String() }

func (f *fakeRedis) acceptLoop() {
	for {
		nc, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conns++
		f.mu.Unlock()
		go f.serve(nc)
	}
}

func (f *fakeRedis) connectionCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conns
}

func (f *fakeRedis) serve(nc net.Conn) {
	defer nc.Close()
	r := bufio.NewReader(nc)
	w := bufio.NewWriter(nc)
	for {
		args, err := readCommandFrom(r)
		if err != nil {
			return
		}
		f.handle(w, args)
		if err := w.Flush(); err != nil {
			return
		}
	}
}

// handle executes one command and writes its reply.
func (f *fakeRedis) handle(w *bufio.Writer, args []string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	cmd := strings.ToUpper(args[0])
	switch cmd {
	case "PING":
		writeSimple(w, "PONG")
	case "AUTH":
		if len(args) == 2 && args[1] == "secret" {
			writeSimple(w, "OK")
		} else {
			writeError(w, "WRONGPASS invalid password")
		}
	case "SELECT":
		writeSimple(w, "OK")
	case "GET":
		if v, ok := f.live(args[1]); ok {
			writeBulk(w, v)
		} else {
			writeNil(w)
		}
	case "SET":
		f.data[args[1]] = args[2]
		if len(args) >= 5 && strings.ToUpper(args[3]) == "PX" {
			ms, _ := strconv.Atoi(args[4])
			f.expiry[args[1]] = time.Now().Add(time.Duration(ms) * time.Millisecond)
		}
		writeSimple(w, "OK")
	case "DEL":
		if _, ok := f.live(args[1]); ok {
			delete(f.data, args[1])
			delete(f.expiry, args[1])
			writeInt(w, 1)
		} else {
			writeInt(w, 0)
		}
	case "PEXPIRE":
		ms, _ := strconv.Atoi(args[2])
		f.expiry[args[1]] = time.Now().Add(time.Duration(ms) * time.Millisecond)
		writeInt(w, 1)
	case "EVAL":
		f.handleEval(w, args)
	default:
		writeError(w, fmt.Sprintf("ERR unknown command '%s'", args[0]))
	}
}

// handleEval executes the store's CAS script (and rejects anything else).
func (f *fakeRedis) handleEval(w *bufio.Writer, args []string) {
	if !strings.Contains(args[1], "ARGV[3]") || len(args) != 7 {
		writeError(w, "ERR unknown script")
		return
	}
	key := args[3]
	expected := args[4]
	next := args[5]
	ttl := args[6]

	current, exists := f.live(key)
	if expected == "" {
		if exists {
			writeInt(w, 0)
			return
		}
	} else if !exists || current != expected {
		writeInt(w, 0)
		return
	}
	f.data[key] = next
	if ms, _ := strconv.Atoi(ttl); ms > 0 {
		f.expiry[key] = time.Now().Add(time.Duration(ms) * time.Millisecond)
	}
	writeInt(w, 1)
}

// live returns the value of key if it has not expired. Callers hold the lock.
func (f *fakeRedis) live(key string) (string, bool) {
	value, ok := f.data[key]
	if !ok {
		return "", false
	}
	if expiresAt, hasExpiry := f.expiry[key]; hasExpiry && time.Now().After(expiresAt) {
		delete(f.data, key)
		delete(f.expiry, key)
		return "", false
	}
	return value, true
}

/* --------------------------- RESP server helpers --------------------------- */

func readCommandFrom(r *bufio.Reader) ([]string, error) {
	header, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if len(header) < 3 || header[0] != '*' {
		return nil, fmt.Errorf("bad array header %q", header)
	}
	n, err := strconv.Atoi(strings.TrimRight(header[1:], "\r\n"))
	if err != nil {
		return nil, err
	}
	args := make([]string, n)
	for i := range args {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if len(line) < 3 || line[0] != '$' {
			return nil, fmt.Errorf("bad bulk header %q", line)
		}
		length, err := strconv.Atoi(strings.TrimRight(line[1:], "\r\n"))
		if err != nil {
			return nil, err
		}
		buf := make([]byte, length+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args[i] = string(buf[:length])
	}
	return args, nil
}

func writeSimple(w *bufio.Writer, s string) { fmt.Fprintf(w, "+%s\r\n", s) }
func writeError(w *bufio.Writer, s string)  { fmt.Fprintf(w, "-%s\r\n", s) }
func writeInt(w *bufio.Writer, n int64)     { fmt.Fprintf(w, ":%d\r\n", n) }
func writeBulk(w *bufio.Writer, s string)   { fmt.Fprintf(w, "$%d\r\n%s\r\n", len(s), s) }
func writeNil(w *bufio.Writer)              { fmt.Fprint(w, "$-1\r\n") }
