package repository

import (
	"database/sql"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
)

func TestDatabaseConnectTimeoutDefaults(t *testing.T) {
	for _, invalid := range []int{0, -1, 301} {
		cfg := &config.DatabaseConfig{ConnectTimeoutSeconds: invalid}
		if !strings.Contains(dsnFromCfg(cfg), "connect_timeout=10") {
			t.Fatal("missing bounded default")
		}
	}
}

func TestDatabaseConstructorsTimeoutStalledHandshake(t *testing.T) {
	for _, constructor := range []struct {
		name string
		open func(*config.DatabaseConfig) (*sql.DB, error)
	}{{"api", NewDB}, {"worker", NewBypassDB}, {"admin", NewAdminDB}} {
		for _, sslMode := range []string{"disable", "require"} {
			t.Run(constructor.name+"/"+sslMode, func(t *testing.T) {
				t.Parallel()
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
				host, port, _ := net.SplitHostPort(listener.Addr().String())
				cfg := &config.DatabaseConfig{Host: host, Port: port, User: "test", Password: "test", AdminUser: "test", AdminPassword: "test", DBName: "test", SSLMode: sslMode, ConnectTimeoutSeconds: 1}
				result := make(chan error, 1)
				start := time.Now()
				go func() {
					db, err := constructor.open(cfg)
					if db != nil {
						_ = db.Close()
					}
					result <- err
				}()
				_ = listener.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
				conn, err := listener.Accept()
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
				// Consume the startup/SSL request, then deliberately never reply.
				var header [4]byte
				if _, err := io.ReadFull(conn, header[:]); err != nil {
					t.Fatal(err)
				}
				size := binary.BigEndian.Uint32(header[:])
				if size < 8 || size > 4096 {
					t.Fatalf("invalid startup size %d", size)
				}
				if _, err := io.CopyN(io.Discard, conn, int64(size)-4); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-result:
					var timeout net.Error
					if !errors.As(err, &timeout) || !timeout.Timeout() {
						t.Fatalf("expected handshake timeout, got %v", err)
					}
					if elapsed := time.Since(start); elapsed < 800*time.Millisecond || elapsed > 3*time.Second {
						t.Fatalf("wrong timeout: %v", elapsed)
					}
				case <-time.After(3 * time.Second):
					_ = conn.Close()
					<-result
					t.Fatal("startup handshake ignored connect_timeout")
				}
			})
		}
	}
}
