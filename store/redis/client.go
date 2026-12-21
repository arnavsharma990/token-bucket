// Package redis provides a Redis-backed Store for the token bucket limiter.
// It speaks RESP2 over a pooled TCP connection and performs compare-and-swap
// with a Lua script, so any number of processes share one consistent view of
// every bucket. No external dependencies.
package redis

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"time"
)

// Config controls a Client.
type Config struct {
	// Addr is the Redis address, e.g. "127.0.0.1:6379".
	Addr string
	// Password authenticates with AUTH when non-empty.
	Password string
	// DB selects a database with SELECT when non-zero.
	DB int
	// DialTimeout bounds connection establishment. Default 2s.
	DialTimeout time.Duration
	// IOTimeout bounds each command round trip. Default 2s.
	IOTimeout time.Duration
	// PoolSize is the number of idle connections kept. Default 8.
	PoolSize int
}

func (c Config) withDefaults() Config {
	if c.Addr == "" {
		c.Addr = "127.0.0.1:6379"
	}
	if c.DialTimeout <= 0 {
		c.DialTimeout = 2 * time.Second
	}
	if c.IOTimeout <= 0 {
		c.IOTimeout = 2 * time.Second
	}
	if c.PoolSize <= 0 {
		c.PoolSize = 8
	}
	return c
}

// Error is an error reply from the server ("-ERR ...").
type Error string

// Error implements error.
func (e Error) Error() string { return "redis: " + string(e) }

// ErrClosed is returned after Close.
var ErrClosed = errors.New("redis: client closed")

// Client is a minimal pooled RESP2 client. It is safe for concurrent use.
type Client struct {
	cfg    Config
	idle   chan *conn
	closed atomic.Bool
}

// NewClient returns a client for cfg. Connections open lazily.
func NewClient(cfg Config) *Client {
	cfg = cfg.withDefaults()
	return &Client{cfg: cfg, idle: make(chan *conn, cfg.PoolSize)}
}

// Do executes one command and returns its reply: string for simple and bulk
// strings, int64 for integers, []any for arrays, nil for nil bulk strings.
// Server error replies return an Error.
func (c *Client) Do(ctx context.Context, args ...string) (any, error) {
	if c.closed.Load() {
		return nil, ErrClosed
	}
	if len(args) == 0 {
		return nil, errors.New("redis: empty command")
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		cn, err := c.getConn(ctx)
		if err != nil {
			return nil, err
		}
		reply, err := cn.do(ctx, args...)
		if err != nil {
			var serverErr Error
			if errors.As(err, &serverErr) {
				c.putConn(cn) // the connection is still healthy
				return nil, err
			}
			cn.Close()
			lastErr = err
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue // retry once on a fresh connection
		}
		c.putConn(cn)
		return reply, nil
	}
	return nil, lastErr
}

// Ping checks connectivity.
func (c *Client) Ping(ctx context.Context) error {
	reply, err := c.Do(ctx, "PING")
	if err != nil {
		return err
	}
	if s, _ := reply.(string); s != "PONG" {
		return fmt.Errorf("redis: unexpected ping reply %v", reply)
	}
	return nil
}

// Close drains the pool. In-flight commands finish on their own.
func (c *Client) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	for {
		select {
		case cn := <-c.idle:
			cn.Close()
		default:
			return nil
		}
	}
}

func (c *Client) getConn(ctx context.Context) (*conn, error) {
	select {
	case cn := <-c.idle:
		return cn, nil
	default:
	}
	return dial(ctx, c.cfg)
}

func (c *Client) putConn(cn *conn) {
	select {
	case c.idle <- cn:
	default:
		cn.Close()
	}
}

// conn is one Redis connection.
type conn struct {
	nc       net.Conn
	r        *bufio.Reader
	w        *bufio.Writer
	ioTimout time.Duration
}

func dial(ctx context.Context, cfg Config) (*conn, error) {
	dialer := net.Dialer{Timeout: cfg.DialTimeout}
	nc, err := dialer.DialContext(ctx, "tcp", cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("redis: dial %s: %w", cfg.Addr, err)
	}
	cn := &conn{
		nc:       nc,
		r:        bufio.NewReader(nc),
		w:        bufio.NewWriter(nc),
		ioTimout: cfg.IOTimeout,
	}
	if cfg.Password != "" {
		if _, err := cn.do(ctx, "AUTH", cfg.Password); err != nil {
			cn.Close()
			return nil, err
		}
	}
	if cfg.DB != 0 {
		if _, err := cn.do(ctx, "SELECT", strconv.Itoa(cfg.DB)); err != nil {
			cn.Close()
			return nil, err
		}
	}
	return cn, nil
}

func (c *conn) Close() error { return c.nc.Close() }

// do writes one command and reads its reply.
func (c *conn) do(ctx context.Context, args ...string) (any, error) {
	deadline := time.Now().Add(c.ioTimout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	if err := c.nc.SetDeadline(deadline); err != nil {
		return nil, err
	}

	if err := writeCommand(c.w, args); err != nil {
		return nil, err
	}
	if err := c.w.Flush(); err != nil {
		return nil, err
	}
	return readReply(c.r)
}

// writeCommand encodes a command as a RESP array of bulk strings.
func writeCommand(w *bufio.Writer, args []string) error {
	if _, err := fmt.Fprintf(w, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, arg := range args {
		if _, err := fmt.Fprintf(w, "$%d\r\n", len(arg)); err != nil {
			return err
		}
		if _, err := w.WriteString(arg); err != nil {
			return err
		}
		if _, err := w.WriteString("\r\n"); err != nil {
			return err
		}
	}
	return nil
}

// readReply decodes one RESP2 reply.
func readReply(r *bufio.Reader) (any, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if len(line) < 3 || line[len(line)-2:] != "\r\n" {
		return nil, fmt.Errorf("redis: malformed reply %q", line)
	}
	payload := line[1 : len(line)-2]

	switch line[0] {
	case '+':
		return payload, nil
	case '-':
		return nil, Error(payload)
	case ':':
		n, err := strconv.ParseInt(payload, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("redis: bad integer %q", payload)
		}
		return n, nil
	case '$':
		n, err := strconv.Atoi(payload)
		if err != nil {
			return nil, fmt.Errorf("redis: bad bulk length %q", payload)
		}
		if n < 0 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return string(buf[:n]), nil
	case '*':
		n, err := strconv.Atoi(payload)
		if err != nil {
			return nil, fmt.Errorf("redis: bad array length %q", payload)
		}
		if n < 0 {
			return nil, nil
		}
		array := make([]any, n)
		for i := range array {
			if array[i], err = readReply(r); err != nil {
				return nil, err
			}
		}
		return array, nil
	default:
		return nil, fmt.Errorf("redis: unknown reply type %q", line[0])
	}
}
