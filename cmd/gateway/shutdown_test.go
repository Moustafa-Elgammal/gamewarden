package main

import (
	"bytes"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
)

// A call that runs when the gateway is told to stop gets its answer. One that takes too long is named in the log.
func TestShutdownLetsCallsFinish(t *testing.T) {
	for _, tc := range []struct {
		name     string
		wait     time.Duration
		finished bool
	}{{"enough time", 5 * time.Second, true}, {"too little", 20 * time.Millisecond, false}} {
		t.Run(tc.name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			srv := newServer("", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				close(started)
				<-release
				_, _ = io.WriteString(w, "done")
			}))
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go func() { _ = srv.Serve(l) }()
			answer := make(chan string, 1)
			go func() {
				res, err := http.Get("http://" + l.Addr().String())
				if err != nil {
					answer <- err.Error()
					return
				}
				defer func() { _ = res.Body.Close() }()
				b, _ := io.ReadAll(res.Body)
				answer <- string(b)
			}()
			<-started
			if tc.finished {
				time.AfterFunc(100*time.Millisecond, func() { close(release) })
			} else {
				defer func() { close(release); <-answer }()
			}
			var out bytes.Buffer
			shutdown(srv, tc.wait, slog.New(slog.NewTextHandler(&out, nil)))
			if said := strings.Contains(out.String(), "stopped before every call was finished"); said == tc.finished {
				t.Errorf("log = %q", out.String())
			}
			if tc.finished {
				if got := <-answer; got != "done" {
					t.Errorf("answer = %q", got)
				}
			}
		})
	}
}

// Kubernetes kills the pod when its time is over, so the chart has to give time for every step, and something more.
// A test in test/docs compares the runbook with the chart.
func TestTheChartWaitsForEveryStep(t *testing.T) {
	b, err := os.ReadFile("../../deploy/helm/gamewarden/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Drain int `yaml:"drainSeconds"`
		Grace int `yaml:"terminationGracePeriodSeconds"`
	}
	if err := yaml.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	const spare = 10 * time.Second
	need := time.Duration(v.Drain)*time.Second + finishCalls + writeTotals + writeQueue + flushSpans + spare
	if grace := time.Duration(v.Grace) * time.Second; v.Drain == 0 || grace < need {
		t.Errorf("terminationGracePeriodSeconds is %s, and a stop needs %s", grace, need)
	}
}
