package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestRedisOptionsRefused(t *testing.T) {
	notPEM := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		cfg  redisConfig
		want string
	}{
		{"password without address", redisConfig{Password: "s3cret"}, envRedisPassword + " is set but --redis-addr is not"},
		{"username without address", redisConfig{Username: "gw"}, "--redis-username is set but"},
		{"tls without address", redisConfig{TLS: true}, "--redis-tls is set but"},
		{"ca without address", redisConfig{CAFile: "ca.pem"}, "--redis-tls-ca-file is set but"},
		{"url with a password", redisConfig{Addr: "rediss://gw:s3cret@redis:6379"}, "host:port, not a URL"}, //nolint:gosec // a made-up password
		{"password in the address", redisConfig{Addr: "s3cret@redis:6379"}, "host:port, not a URL"},
		{"username without password", redisConfig{Addr: "redis:6379", Username: "gw"}, "--redis-username needs"},
		{"ca without tls", redisConfig{Addr: "redis:6379", CAFile: "ca.pem"}, "needs --redis-tls"},
		{"tls without port", redisConfig{Addr: "redis", TLS: true}, "must be host:port"},
		{"missing ca file", redisConfig{Addr: "redis:6379", TLS: true, CAFile: notPEM + ".nope"}, "no such file"},
		{"ca file without a certificate", redisConfig{Addr: "redis:6379", TLS: true, CAFile: notPEM}, "no certificate in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.cfg.options()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "s3cret") {
				t.Errorf("the error shows the password: %v", err)
			}
		})
	}
}

func TestRedisOptionsUnchangedWithoutTheNewSettings(t *testing.T) {
	if o, err := (redisConfig{}).options(); o != nil || err != nil {
		t.Errorf("no address: got %v, %v, want nil, nil", o, err)
	}
	o, err := redisConfig{Addr: "redis:6379"}.options()
	if err != nil || o.Addr != "redis:6379" || o.TLSConfig != nil || o.Username != "" || o.Password != "" {
		t.Errorf("plain address: got %+v, %v", o, err)
	}
}

// TestRedisConnects talks to a tiny Redis stand-in that wants a user, a password and TLS.
func TestRedisConnects(t *testing.T) {
	web := httptest.NewTLSServer(nil) // only for its certificate, valid for 127.0.0.1
	defer web.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: web.Certificate().Raw})
	if err := os.WriteFile(ca, block, 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: web.TLS.Certificates, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go serveFakeRedis(ln, "gw", "s3cret")

	good := redisConfig{Addr: ln.Addr().String(), Username: "gw", Password: "s3cret", TLS: true, CAFile: ca}
	for _, tc := range []struct {
		name string
		edit func(*redisConfig)
		want string // part of the error, "" when it must connect
	}{
		{"right settings", func(*redisConfig) {}, ""},
		{"wrong password", func(c *redisConfig) { c.Password = "guess" }, "WRONGPASS"},
		{"no password", func(c *redisConfig) { c.Username, c.Password = "", "" }, "NOAUTH"},
		{"certificate not trusted", func(c *redisConfig) { c.CAFile = "" }, "certificate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := good
			tc.edit(&c)
			o, err := c.options()
			if err != nil {
				t.Fatal(err)
			}
			o.MaxRetries = -1
			rdb := redis.NewClient(o)
			defer func() { _ = rdb.Close() }()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err = rdb.Ping(ctx).Err()
			if tc.want == "" && err != nil {
				t.Fatalf("ping: %v", err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func serveFakeRedis(ln net.Listener, user, pass string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = c.Close() }()
			r, authed := bufio.NewReader(c), false
			for {
				cmd, err := readCommand(r)
				if err != nil {
					return
				}
				reply := "+OK"
				switch name := strings.ToLower(cmd[0]); {
				case name == "hello":
					reply = "-ERR unknown command 'HELLO'" // an old server: the client falls back to AUTH
				case name == "auth":
					authed = len(cmd) == 3 && cmd[1] == user && cmd[2] == pass
					if !authed {
						reply = "-WRONGPASS invalid username-password pair or user is disabled."
					}
				case !authed:
					reply = "-NOAUTH Authentication required."
				case name == "ping":
					reply = "+PONG"
				}
				if _, err := fmt.Fprintf(c, "%s\r\n", reply); err != nil {
					return
				}
			}
		}()
	}
}

// readCommand reads one RESP array of bulk strings.
func readCommand(r *bufio.Reader) ([]string, error) {
	number := func() (int, error) {
		line, err := r.ReadString('\n')
		if err != nil || len(line) < 2 {
			return 0, io.ErrUnexpectedEOF
		}
		return strconv.Atoi(strings.TrimSpace(line[1:]))
	}
	n, err := number()
	if err != nil || n < 1 {
		return nil, io.ErrUnexpectedEOF
	}
	out := make([]string, n)
	for i := range out {
		size, err := number()
		if err != nil {
			return nil, err
		}
		buf := make([]byte, size+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		out[i] = string(buf[:size])
	}
	return out, nil
}
