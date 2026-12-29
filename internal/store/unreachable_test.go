package store

import (
	"context"
	"crypto/tls"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func dnsConnectErr(t *testing.T, host string) error {
	t.Helper()
	cfg, err := pgconn.ParseConfig("postgres://tester:wrong@" + host + ":5432/app?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.LookupFunc = func(context.Context, string) ([]string, error) {
		return nil, &net.DNSError{Err: "no such host", Name: host, Server: "127.0.0.11:53", IsNotFound: true}
	}
	_, err = pgconn.ConnectConfig(t.Context(), cfg)
	if err == nil {
		t.Fatal("expected DNS connect error")
	}
	return err
}

func dialConnectErr(t *testing.T) error {
	t.Helper()
	cfg, err := pgconn.ParseConfig("postgres://tester:wrong@db.test:5432/app?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.LookupFunc = func(context.Context, string) ([]string, error) {
		return []string{"127.0.0.1"}, nil
	}
	cfg.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	}
	_, err = pgconn.ConnectConfig(t.Context(), cfg)
	if err == nil {
		t.Fatal("expected dial connect error")
	}
	return err
}

// fakePGErrorConn returns a pipe whose server side replies to the PostgreSQL
// startup message with a FATAL ErrorResponse carrying code and message.
func fakePGErrorConn(t *testing.T, code, message string) (net.Conn, <-chan struct{}) {
	t.Helper()
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		var lenBuf [4]byte
		if _, err := io.ReadFull(server, lenBuf[:]); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint32(lenBuf[:]))
		if n > 4 && n <= 16<<10 {
			rest := make([]byte, n-4)
			if _, err := io.ReadFull(server, rest); err != nil {
				return
			}
		}
		var payload []byte
		payload = append(payload, 'S')
		payload = append(payload, "FATAL\x00"...)
		payload = append(payload, 'C')
		payload = append(payload, code...)
		payload = append(payload, 0, 'M')
		payload = append(payload, message...)
		payload = append(payload, 0, 0)
		msg := make([]byte, 5+len(payload))
		msg[0] = 'E'
		binary.BigEndian.PutUint32(msg[1:5], uint32(4+len(payload)))
		copy(msg[5:], payload)
		_, _ = server.Write(msg)
	}()
	return client, done
}

func pgServerConnectErr(t *testing.T, code, message string) error {
	t.Helper()
	cfg, err := pgconn.ParseConfig("postgres://tester:wrong@db.test:5432/app?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.LookupFunc = func(context.Context, string) ([]string, error) {
		return []string{"127.0.0.1"}, nil
	}
	var done <-chan struct{}
	cfg.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		conn, d := fakePGErrorConn(t, code, message)
		done = d
		return conn, nil
	}
	_, err = pgconn.ConnectConfig(t.Context(), cfg)
	if done != nil {
		<-done
	}
	if err == nil {
		t.Fatalf("expected server error %s", code)
	}
	return err
}

func tlsConnectErr(t *testing.T) error {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		server, err := ln.Accept()
		if err != nil {
			return
		}
		defer server.Close()
		var req [8]byte
		if _, err := io.ReadFull(server, req[:]); err != nil {
			return
		}
		_, _ = server.Write([]byte{'S'})
		var hello [4096]byte
		_, _ = server.Read(hello[:])
		_, _ = server.Write([]byte("not-a-tls-handshake"))
	}()

	cfg, err := pgconn.ParseConfig("postgres://tester:wrong@db.test:5432/app?sslmode=require")
	if err != nil {
		t.Fatal(err)
	}
	cfg.TLSConfig = &tls.Config{ServerName: "db.test", MinVersion: tls.VersionTLS12}
	cfg.LookupFunc = func(context.Context, string) ([]string, error) {
		return []string{"127.0.0.1"}, nil
	}
	cfg.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
	}
	_, err = pgconn.ConnectConfig(t.Context(), cfg)
	_ = ln.Close()
	<-done
	if err == nil {
		t.Fatal("expected TLS connect error")
	}
	return err
}

func mixedDNSPasswordErr(t *testing.T) error {
	t.Helper()
	cfg, err := pgconn.ParseConfig("postgres://tester:wrong@missing.invalid:5432,pw.test:5432/app?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.LookupFunc = func(_ context.Context, host string) ([]string, error) {
		if host == "missing.invalid" {
			return nil, &net.DNSError{Err: "no such host", Name: host, Server: "127.0.0.11:53", IsNotFound: true}
		}
		return []string{"127.0.0.1"}, nil
	}
	var done <-chan struct{}
	cfg.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		conn, d := fakePGErrorConn(t, "28P01", "password authentication failed")
		done = d
		return conn, nil
	}
	_, err = pgconn.ConnectConfig(t.Context(), cfg)
	if done != nil {
		<-done
	}
	if err == nil {
		t.Fatal("expected mixed connect error")
	}
	return err
}

func TestUnreachable(t *testing.T) {
	dnsErr := dnsConnectErr(t, "db.test")
	dialErr := dialConnectErr(t)
	wrongPassword := pgServerConnectErr(t, "28P01", "password authentication failed")
	unknownDB := pgServerConnectErr(t, "3D000", "database \"app\" does not exist")
	tlsErr := tlsConnectErr(t)
	mixedErr := mixedDNSPasswordErr(t)

	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"pgx dns error", dnsErr, true},
		{"wrapped pgx dns error", fmt.Errorf("connect to postgres: %w", dnsErr), true},
		{"pgx dial error", dialErr, true},
		{"wrong password", wrongPassword, false},
		{"unknown database", unknownDB, false},
		{"tls failure", tlsErr, false},
		{"dns joined with wrong password", mixedErr, false},
		{"lost query connreset", &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}, false},
		{"lost query epipe", syscall.EPIPE, false},
		{"other host dns", &net.DNSError{Err: "no such host", Name: "api.example.test", IsNotFound: true}, false},
		{"other host dial", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, false},
		{"other host url dial", &url.Error{Op: "Get", URL: "https://api.example.test", Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}, false},
		{"context canceled", context.Canceled, false},
	} {
		if got := Unreachable(tc.err); got != tc.want {
			t.Errorf("%s: Unreachable(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}

type fakeConnector struct {
	fn func(ctx context.Context) (driver.Conn, error)
}

func (f fakeConnector) Connect(ctx context.Context) (driver.Conn, error) { return f.fn(ctx) }
func (f fakeConnector) Driver() driver.Driver                            { return nil }

type fakeConn struct{}

func (fakeConn) Prepare(string) (driver.Stmt, error) { return nil, nil }
func (fakeConn) Close() error                        { return nil }
func (fakeConn) Begin() (driver.Tx, error)           { return nil, nil }

func TestConnectorConnectRetry(t *testing.T) {
	dnsErr := dnsConnectErr(t, "db.test")
	dialErr := dialConnectErr(t)
	wrongPassword := pgServerConnectErr(t, "28P01", "password authentication failed")
	unknownDB := pgServerConnectErr(t, "3D000", "database \"app\" does not exist")

	t.Run("recovers after transient dns and dial errors", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			failCount int
			err       error
			wantWait  time.Duration
		}{
			{"dns once", 1, dnsErr, 100 * time.Millisecond},
			{"dial twice", 2, dialErr, 300 * time.Millisecond},
		} {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var attempts atomic.Int32
				c := connector{fakeConnector{fn: func(context.Context) (driver.Conn, error) {
					if int(attempts.Add(1)) <= tc.failCount {
						return nil, tc.err
					}
					return fakeConn{}, nil
				}}}
				conn, err := c.connect(t.Context())
				if err != nil || conn == nil {
					t.Fatalf("%s: got (%v, %v), want connected", tc.name, conn, err)
				}
				if got := int(attempts.Load()); got != tc.failCount+1 {
					t.Fatalf("%s: attempts = %d, want %d", tc.name, got, tc.failCount+1)
				}
				if elapsed := time.Since(start); elapsed != tc.wantWait {
					t.Fatalf("%s: elapsed = %v, want %v", tc.name, elapsed, tc.wantWait)
				}
			})
		}
	})

	t.Run("persistent dns stops within limit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			var attempts atomic.Int32
			c := connector{fakeConnector{fn: func(context.Context) (driver.Conn, error) {
				attempts.Add(1)
				return nil, dnsErr
			}}}
			_, err := c.connect(t.Context())
			if !errors.Is(err, dnsErr) {
				t.Fatalf("got err %v, want %v", err, dnsErr)
			}
			if got := int(attempts.Load()); got != len(pgConnectDelays)+1 {
				t.Fatalf("attempts = %d, want %d", got, len(pgConnectDelays)+1)
			}
			if elapsed := time.Since(start); elapsed > pgConnectLimit {
				t.Fatalf("elapsed = %v, exceeded limit %v", elapsed, pgConnectLimit)
			}
		})
	})

	t.Run("slow attempts stop before exceeding limit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			var attempts atomic.Int32
			c := connector{fakeConnector{fn: func(context.Context) (driver.Conn, error) {
				attempts.Add(1)
				time.Sleep(450 * time.Millisecond)
				return nil, dnsErr
			}}}
			_, err := c.connect(t.Context())
			if !errors.Is(err, dnsErr) {
				t.Fatalf("got err %v, want %v", err, dnsErr)
			}
			if got := int(attempts.Load()); got != 2 {
				t.Fatalf("attempts = %d, want 2", got)
			}
			if elapsed := time.Since(start); elapsed != pgConnectLimit {
				t.Fatalf("elapsed = %v, want %v", elapsed, pgConnectLimit)
			}
		})
	})

	t.Run("canceled context stops retries at once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			start := time.Now()
			var attempts atomic.Int32
			done := make(chan error, 1)
			c := connector{fakeConnector{fn: func(context.Context) (driver.Conn, error) {
				attempts.Add(1)
				return nil, dnsErr
			}}}
			go func() {
				_, err := c.connect(ctx)
				done <- err
			}()
			synctest.Wait()
			cancel()
			err := <-done
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("got err %v, want context.Canceled", err)
			}
			if got := int(attempts.Load()); got != 1 {
				t.Fatalf("attempts = %d, want 1", got)
			}
			if elapsed := time.Since(start); elapsed != 0 {
				t.Fatalf("elapsed = %v, want 0", elapsed)
			}
		})
	})

	t.Run("deadline exceeded stops retries and keeps unreachable error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			start := time.Now()
			var attempts atomic.Int32
			c := connector{fakeConnector{fn: func(context.Context) (driver.Conn, error) {
				attempts.Add(1)
				return nil, dnsErr
			}}}
			_, err := c.connect(ctx)
			if !errors.Is(err, dnsErr) {
				t.Fatalf("got err %v, want %v", err, dnsErr)
			}
			if got := int(attempts.Load()); got != 1 {
				t.Fatalf("attempts = %d, want 1", got)
			}
			if elapsed := time.Since(start); elapsed != 50*time.Millisecond {
				t.Fatalf("elapsed = %v, want 50ms", elapsed)
			}
		})
	})

	t.Run("non-reachable errors are not retried", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  error
		}{
			{"wrong password", wrongPassword},
			{"unknown database", unknownDB},
		} {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var attempts atomic.Int32
				c := connector{fakeConnector{fn: func(context.Context) (driver.Conn, error) {
					attempts.Add(1)
					return nil, tc.err
				}}}
				_, err := c.connect(t.Context())
				if !errors.Is(err, tc.err) {
					t.Fatalf("%s: got err %v, want %v", tc.name, err, tc.err)
				}
				if got := int(attempts.Load()); got != 1 {
					t.Fatalf("%s: attempts = %d, want 1", tc.name, got)
				}
				if elapsed := time.Since(start); elapsed != 0 {
					t.Fatalf("%s: elapsed = %v, want 0", tc.name, elapsed)
				}
			})
		}
	})
}
