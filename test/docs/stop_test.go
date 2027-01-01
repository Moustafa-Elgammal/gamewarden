package docs

import (
	"os"
	"regexp"
	"strconv"
	"testing"

	"github.com/goccy/go-yaml"
)

// Docker kills a gateway when its time is over, like Kubernetes, and has no time in which nobody sends requests any more. So the
// runbook names at least what the chart has without that.
func TestTheRunbookWaitsAsLongAsTheChart(t *testing.T) {
	chart, err := os.ReadFile("../../deploy/helm/gamewarden/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Drain int `yaml:"drainSeconds"`
		Grace int `yaml:"terminationGracePeriodSeconds"`
	}
	if err := yaml.Unmarshal(chart, &v); err != nil || v.Grace == 0 {
		t.Fatal("the chart has no terminationGracePeriodSeconds", err)
	}
	runbook, err := os.ReadFile("../../docs/RUNBOOK.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{`docker stop -t (\d+)`, `stop_grace_period: (\d+)s`} {
		m := regexp.MustCompile(text).FindSubmatch(runbook)
		if m == nil {
			t.Errorf("the runbook has no %s", text)
			continue
		}
		if s, _ := strconv.Atoi(string(m[1])); s < v.Grace-v.Drain {
			t.Errorf("the runbook says %s, and the chart gives %d seconds", m[0], v.Grace-v.Drain)
		}
	}
}
