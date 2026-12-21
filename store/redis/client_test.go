package redis

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestClient(t *testing.T, fake *fakeRedis) *Client {
	t.Helper()
	client := NewClient(Config{Addr: fake.addr(), IOTimeout: time.Second})
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestClientPingAuthSelect(t *testing.T) {
	fake := startFakeRedis(t)
	client := NewClient(Config{Addr: fake.addr(), Password: "secret", DB: 2})
	defer client.Close()

	if err := client.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	bad := NewClient(Config{Addr: fake.addr(), Password: "wrong"})
	defer bad.Close()
	if err := bad.Ping(context.Background()); err == nil {
		t.Fatal("Ping with wrong password succeeded")
	}
}

func TestClientSetGetDel(t *testing.T) {
	fake := startFakeRedis(t)
	client := newTestClient(t, fake)
	ctx := context.Background()

	if reply, err := client.Do(ctx, "SET", "k", "v"); err != nil || reply != "OK" {
		t.Fatalf("SET = %v, %v", reply, err)
	}
	if reply, err := client.Do(ctx, "GET", "k"); err != nil || reply != "v" {
		t.Fatalf("GET = %v, %v", reply, err)
	}
	if reply, err := client.Do(ctx, "GET", "missing"); err != nil || reply != nil {
		t.Fatalf("GET missing = %v, %v", reply, err)
	}
	if reply, err := client.Do(ctx, "DEL", "k"); err != nil || reply != int64(1) {
		t.Fatalf("DEL = %v, %v", reply, err)
	}
	if reply, err := client.Do(ctx, "DEL", "k"); err != nil || reply != int64(0) {
		t.Fatalf("second DEL = %v, %v", reply, err)
	}
}

func TestClientServerErrorKeepsConnection(t *testing.T) {
	fake := startFakeRedis(t)
	client := newTestClient(t, fake)
	ctx := context.Background()

	_, err := client.Do(ctx, "NOSUCHCOMMAND")
	var serverErr Error
	if !errors.As(err, &serverErr) {
		t.Fatalf("err = %v, want redis.Error", err)
	}
	// The same pooled connection must still work.
	if err := client.Ping(ctx); err != nil {
		t.Fatalf("Ping after server error: %v", err)
	}
}

func TestClientPoolReusesConnections(t *testing.T) {
	fake := startFakeRedis(t)
	client := newTestClient(t, fake)
	ctx := context.Background()

	for i := 0; i < 10; i++ {
		if err := client.Ping(ctx); err != nil {
			t.Fatalf("Ping: %v", err)
		}
	}
	if got := fake.connectionCount(); got != 1 {
		t.Fatalf("connections = %d, want 1 reused", got)
	}
}

func TestClientConcurrent(t *testing.T) {
	fake := startFakeRedis(t)
	client := newTestClient(t, fake)

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := context.Background()
			for j := 0; j < 20; j++ {
				if _, err := client.Do(ctx, "SET", fmt.Sprintf("k-%d-%d", i, j), "v"); err != nil {
					errs <- err
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("worker: %v", err)
	}
}

func TestClientDialError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	client := NewClient(Config{Addr: addr, DialTimeout: 200 * time.Millisecond})
	defer client.Close()
	if err := client.Ping(context.Background()); err == nil {
		t.Fatal("Ping to closed port succeeded")
	}
}

func TestClientClosed(t *testing.T) {
	fake := startFakeRedis(t)
	client := newTestClient(t, fake)
	_ = client.Close()
	if _, err := client.Do(context.Background(), "PING"); !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v, want ErrClosed", err)
	}
	if _, err := client.Do(context.Background()); err == nil {
		t.Fatal("empty command accepted")
	}
}

func TestClientContextDeadline(t *testing.T) {
	fake := startFakeRedis(t)
	client := newTestClient(t, fake)
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	time.Sleep(time.Millisecond)
	if err := client.Ping(ctx); err == nil {
		t.Fatal("Ping with expired context succeeded")
	}
}

func TestReadReplyMalformed(t *testing.T) {
	cases := []string{"?", "$abc\r\n", ":xyz\r\n", "*x\r\n", "+\n"}
	for _, raw := range cases {
		if _, err := readReply(bufio.NewReader(strings.NewReader(raw))); err == nil {
			t.Fatalf("readReply(%q) succeeded", raw)
		}
	}
}
