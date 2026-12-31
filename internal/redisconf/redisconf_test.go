package redisconf

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Moustafa-Elgammal/gamewarden/internal/redisconf/redistest"
)

func TestRedisOptionsRefused(t *testing.T) {
	notPEM := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		cfg  Config
		want string
	}{
		{"password without address", Config{Password: "s3cret"}, EnvPassword + " is set but --redis-addr is not"},
		{"username without address", Config{Username: "gw"}, "--redis-username is set but"},
		{"tls without address", Config{TLS: true}, "--redis-tls is set but"},
		{"ca without address", Config{CAFile: "ca.pem"}, "--redis-tls-ca-file is set but"},
		{"url with a password", Config{Addr: "rediss://gw:s3cret@redis:6379"}, "host:port, not a URL"}, //nolint:gosec // a made-up password
		{"password in the address", Config{Addr: "s3cret@redis:6379"}, "host:port, not a URL"},
		{"username without password", Config{Addr: "redis:6379", Username: "gw"}, "--redis-username needs"},
		{"ca without tls", Config{Addr: "redis:6379", CAFile: "ca.pem"}, "needs --redis-tls"},
		{"tls without port", Config{Addr: "redis", TLS: true}, "must be host:port"},
		{"missing ca file", Config{Addr: "redis:6379", TLS: true, CAFile: notPEM + ".nope"}, "no such file"},
		{"ca file without a certificate", Config{Addr: "redis:6379", TLS: true, CAFile: notPEM}, "no certificate in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.cfg.Options()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "s3cret") {
				t.Errorf("the error shows the password: %v", err)
			}
			if strings.Contains(err.Error(), notPEM) {
				t.Errorf("the error shows the value of a setting: %v", err)
			}
		})
	}
}

func TestRedisOptionsUnchangedWithoutTheNewSettings(t *testing.T) {
	if o, err := (Config{}).Options(); o != nil || err != nil {
		t.Errorf("no address: got %v, %v, want nil, nil", o, err)
	}
	o, err := Config{Addr: "redis:6379"}.Options()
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
	go redistest.Server{User: "gw", Pass: "s3cret"}.Serve(ln)

	good := Config{Addr: ln.Addr().String(), Username: "gw", Password: "s3cret", TLS: true, CAFile: ca}
	for _, tc := range []struct {
		name string
		edit func(*Config)
		want string // part of the error, "" when it must connect
	}{
		{"right settings", func(*Config) {}, ""},
		{"wrong password", func(c *Config) { c.Password = "guess" }, "WRONGPASS"},
		{"no password", func(c *Config) { c.Username, c.Password = "", "" }, "NOAUTH"},
		{"certificate not trusted", func(c *Config) { c.CAFile = "" }, "certificate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := good
			tc.edit(&c)
			o, err := c.Options()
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
