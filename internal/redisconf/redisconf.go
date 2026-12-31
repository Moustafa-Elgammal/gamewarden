// Package redisconf turns the --redis-* settings into client options. The gateway and gwctl
// preflight share it, so both read the settings by the same rules.
package redisconf

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strings"

	"github.com/redis/go-redis/v9"
)

// EnvPassword comes from the environment, never from a flag, so it stays out of process listings.
const EnvPassword = "GAMEWARDEN_REDIS_PASSWORD" //nolint:gosec // an environment variable name, not a credential

// Config is the --redis-* flags and the password.
type Config struct {
	Addr     string
	Username string // Redis ACL user; empty is Redis's "default" user
	Password string
	TLS      bool
	CAFile   string // PEM bundle to trust instead of the system's
}

// Options checks the settings and builds the client options. A setting that would have no effect
// is an error, so a deployment never runs without the protection it asked for. Without an address
// and without other settings it returns nil, nil. No error repeats
// the value of a setting.
func (c Config) Options() (*redis.Options, error) {
	if c.Addr == "" {
		for _, s := range []struct {
			name string
			set  bool
		}{
			{"--redis-username", c.Username != ""}, {EnvPassword, c.Password != ""},
			{"--redis-tls", c.TLS}, {"--redis-tls-ca-file", c.CAFile != ""},
		} {
			if s.set {
				return nil, fmt.Errorf("%s is set but --redis-addr is not", s.name)
			}
		}
		return nil, nil
	}
	if strings.Contains(c.Addr, "://") || strings.Contains(c.Addr, "@") {
		return nil, fmt.Errorf("--redis-addr takes host:port, not a URL: put the password in %s and turn TLS on with --redis-tls", EnvPassword)
	}
	if c.Username != "" && c.Password == "" {
		return nil, fmt.Errorf("--redis-username needs %s", EnvPassword)
	}
	if c.CAFile != "" && !c.TLS {
		return nil, errors.New("--redis-tls-ca-file needs --redis-tls")
	}
	o := &redis.Options{Addr: c.Addr, Username: c.Username, Password: c.Password}
	if !c.TLS {
		return o, nil
	}
	host, _, err := net.SplitHostPort(c.Addr)
	if err != nil {
		return nil, errors.New("--redis-addr must be host:port")
	}
	o.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
	if c.CAFile != "" {
		pem, err := os.ReadFile(c.CAFile)
		if err != nil {
			var pe *fs.PathError // its text holds the path
			if errors.As(err, &pe) {
				err = pe.Err
			}
			return nil, fmt.Errorf("--redis-tls-ca-file: %w", err)
		}
		o.TLSConfig.RootCAs = x509.NewCertPool()
		if !o.TLSConfig.RootCAs.AppendCertsFromPEM(pem) {
			return nil, errors.New("--redis-tls-ca-file: no certificate in the file")
		}
	}
	return o, nil
}
