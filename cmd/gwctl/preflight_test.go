package main

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/redisconf/redistest"
	"github.com/Moustafa-Elgammal/gamewarden/pkg/agentsig"
)

const (
	marker   = "MARKER-do-not-print"
	cityFile = "../../examples/city/manifest.yaml"
)

var lastLine = regexp.MustCompile(`\n\d+ pass, \d+ fix, \d+ review\. \d+ of 26 checks did not run\n$`)

// binary is the built command. The tests run it, because libraries write to the process's own
// stderr too, past anything that a test in this process could hand to runPreflight.
var binary string

func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "gwctl")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer func() { _ = os.RemoveAll(dir) }()
		binary = filepath.Join(dir, "gwctl")
		if out, err := exec.Command("go", "build", "-buildvcs=false", "-o", binary, ".").CombinedOutput(); err != nil { //nolint:gosec // fixed arguments
			fmt.Fprintf(os.Stderr, "go build: %v\n%s", err, out)
			return 1
		}
		return m.Run()
	}())
}

// runBinary runs the command with marker as both secrets.
func runBinary(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	return runBinaryEnv(t, []string{"GAMEWARDEN_SIGNING_SECRET=" + marker, "GAMEWARDEN_REDIS_PASSWORD=" + marker}, args...)
}

func runBinaryEnv(t *testing.T, env []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	c := exec.Command(binary, append([]string{"preflight"}, args...)...) //nolint:gosec // the command under test
	var out, errOut bytes.Buffer
	c.Env, c.Stdout, c.Stderr = env, &out, &errOut
	var exit *exec.ExitError
	if err := c.Run(); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return c.ProcessState.ExitCode(), out.String(), errOut.String()
}

func cityBackend(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := agentsig.Verify(r, nil, func(string) []byte { return []byte(marker) }, time.Now(), 0); err != nil {
			http.Error(w, marker, http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(marker))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// Secrets sit in every variable and in the user part of every address, and what the servers answer
// holds one too. None may show, in a run that succeeds or in one that fails.
func TestPreflightNeverPrintsASecret(t *testing.T) {
	withUser := strings.Replace(cityBackend(t), "http://", "http://"+marker+":"+marker+"@", 1)
	for _, tc := range []struct {
		name string
		args []string
		code int
		want string
	}{
		{"success", []string{"--backend-url=" + withUser, "--backend-allow-private"}, 0, "pass    backend   a correctly signed request is accepted"},
		{"private address", []string{"--backend-url=" + withUser}, 1, "--backend-allow-private"},
		{"nobody answers", []string{"--backend-url=http://" + marker + ":" + marker + "@127.0.0.1:1", "--backend-allow-private",
			"--public-url=https://127.0.0.1:1", "--oidc-issuer=https://127.0.0.1:1", "--redis-addr=127.0.0.1:1"}, 1, "the connection was refused"},
		{"a password in every address", []string{"--backend-url=" + withUser, "--backend-allow-private", "--public-url=" + withUser,
			"--oidc-issuer=" + withUser, "--redis-addr=" + marker + "@127.0.0.1:6379", "--replicas=2", "--client-ip-header=" + marker}, 1, "--public-url cannot be used"},
		{"Redis address as a URL", []string{"--redis-addr=redis://:" + marker + "@redis:6379", "--redis-username=" + marker, "--redis-tls-ca-file=" + marker}, 1, "not a URL"},
		{"unknown read tool", []string{"--backend-url=" + withUser, "--read-tool=" + marker}, 2, "--read-tool"},
		{"two manifests", []string{withUser}, 2, "one manifest"},
		{"not a bool", []string{"--redis-tls=" + marker}, 2, "--redis-tls"},
		{"not a number", []string{"--replicas=" + marker}, 2, "--replicas"},
		{"not a duration", []string{"--timeout", marker + " for flag -player: parse error"}, 2, "--timeout"},
		{"unknown flag", []string{"--signing-secret=" + marker}, 2, "--signing-secret"},
		{"unknown flag that is a secret", []string{"--" + marker}, 2, "unknown flag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runBinary(t, append(tc.args, cityFile)...)
			all := out + errOut
			if code != tc.code {
				t.Errorf("exit code %d, want %d\n%s", code, tc.code, all)
			}
			if !strings.Contains(all, tc.want) {
				t.Errorf("no %q in\n%s", tc.want, all)
			}
			if strings.Contains(all, marker) || strings.Contains(all, "127.0.0.1") {
				t.Errorf("the output shows a secret or an address:\n%s", all)
			}
			if tc.code != 2 && (errOut != "" || !lastLine.MatchString(out)) {
				t.Errorf("want the counts on the last line and nothing on stderr:\n%s\nstderr: %s", out, errOut)
			}
		})
	}
}

// A server that says more than it announced, or speaks first, makes net/http and the Redis client
// write to stderr by themselves.
func TestPreflightPrintsNothingOfAChattyServer(t *testing.T) {
	serve := func(first, answer string) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func() {
					defer func() { _ = c.Close() }()
					_, _ = fmt.Fprint(c, first)
					b := make([]byte, 8192)
					for {
						if _, err := c.Read(b); err != nil {
							return
						}
						_, _ = fmt.Fprint(c, answer)
					}
				}()
			}
		}()
		return "http://" + ln.Addr().String()
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go redistest.Server{Pass: marker, User: "gw", Info: map[string]string{"persistence": "aof_enabled:1\r\n"}, Extra: "+" + marker}.Serve(ln)

	more := serve("", "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}"+marker)
	banner := serve(marker+"\r\n", "")
	for name, args := range map[string][]string{
		"more than Content-Length": {"--backend-url=" + more, "--backend-allow-private", "--public-url=" + more, "--oidc-issuer=" + more},
		"speaks first":             {"--backend-url=" + banner, "--backend-allow-private", "--public-url=" + banner, "--oidc-issuer=" + banner},
		"Redis says more":          {"--redis-addr=" + ln.Addr().String(), "--redis-username=gw"},
	} {
		t.Run(name, func(t *testing.T) {
			for range 5 { // the client's log depends on timing
				_, out, errOut := runBinary(t, append(args, cityFile)...)
				if errOut != "" || strings.Contains(out, marker) {
					t.Fatalf("stderr: %q\nstdout: %s", errOut, out)
				}
			}
		})
	}
}

// What was asked for and did not run is no good result, for the exit code and on the last line.
func TestPreflightAskedForButNotRun(t *testing.T) {
	backend := cityBackend(t)
	none, secret := []string{}, []string{"GAMEWARDEN_SIGNING_SECRET=" + marker} // nil would pass on this process's own
	for _, tc := range []struct {
		name string
		env  []string
		args []string
		code int
		last string
	}{
		{"nothing asked for", none, nil, 0, "2 pass, 0 fix, 24 review. 24 of 26 checks did not run"},
		{"no secret", none, []string{"--backend-url=" + backend, "--backend-allow-private"}, 1, "2 pass, 1 fix, 23 review. 24 of 26 checks did not run"},
		{"private backend", secret, []string{"--backend-url=" + backend}, 1, "2 pass, 1 fix, 23 review. 24 of 26 checks did not run"},
		{"unusable addresses", secret, []string{"--backend-url=x", "--public-url=x", "--oidc-issuer=x", "--redis-addr=x@x"}, 1,
			"2 pass, 4 fix, 20 review. 24 of 26 checks did not run"},
		{"no CA file", secret, []string{"--redis-addr=redis:6379", "--redis-tls", "--redis-tls-ca-file=/nope"}, 1, "2 pass, 1 fix, 23 review. 24 of 26 checks did not run"},
		{"the backend ran", secret, []string{"--backend-url=" + backend, "--backend-allow-private"}, 0, "11 pass, 0 fix, 15 review. 15 of 26 checks did not run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runBinaryEnv(t, tc.env, append(tc.args, cityFile)...)
			if code != tc.code || !strings.HasSuffix(out, "\n"+tc.last+"\n") {
				t.Errorf("exit code %d, want %d and %q\n%s%s", code, tc.code, tc.last, out, errOut)
			}
		})
	}
}

func TestPreflightUsage(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"no manifest", nil, 2},
		{"flag after the manifest", []string{cityFile, "--replicas=2"}, 2},
		{"unknown flag", []string{"--signing-secret=x", cityFile}, 2},
		{"no value", []string{"--player"}, 2},
		{"an action as read tool", []string{"--read-tool=collect_taxes", cityFile}, 2},
		{"no time", []string{"--timeout=0s", cityFile}, 2},
		{"unknown scope", []string{"--max-scope=admin", cityFile}, 2},
		{"help", []string{"-h"}, 0},
		{"broken manifest", []string{"main.go"}, 1},
		{"only a manifest", []string{cityFile}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runBinary(t, tc.args...)
			if code != tc.code {
				t.Errorf("exit code %d, want %d\n%s%s", code, tc.code, out, errOut)
			}
			if tc.code == 2 && errOut == "" {
				t.Error("wrong usage must say why")
			}
			if tc.name == "help" && !strings.Contains(errOut, "-redis-addr") {
				t.Errorf("help must list the flags: %s", errOut)
			}
		})
	}
}

// Text that comes from a file or a server cannot change what a terminal shows.
func TestPlain(t *testing.T) {
	if got, want := plain("a\x1b[2J\u009b2J\u202eb\nc d é"), "a?[2J?2J?b?c d é"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}
