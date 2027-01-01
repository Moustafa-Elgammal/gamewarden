// Command gwctl is the developer CLI: validate and inspect manifests, check a running setup, and
// compare players with and without an agent.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
)

// version is set at release time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version", "--version", "-version":
		fmt.Println(version)
	case "validate":
		if len(os.Args) != 3 {
			usage()
			os.Exit(2)
		}
		m, err := manifest.LoadFile(os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		reportValid(os.Stdout, m)
	case "tools":
		if len(os.Args) != 3 {
			usage()
			os.Exit(2)
		}
		m, err := manifest.LoadFile(os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		for _, t := range m.Tools {
			fmt.Printf("%-10s %s\n", t.Tier, t.Name)
		}
	case "preflight":
		os.Exit(runPreflight(os.Args[2:], os.Stdout, os.Stderr))
	case "agent-players":
		os.Exit(runAgentPlayers(os.Args[2:], os.Stdout, os.Stderr))
	case "compare":
		os.Exit(runCompare(os.Args[2:], os.Stdout, os.Stderr))
	default:
		usage()
		os.Exit(2)
	}
}

// reportValid also says how safe the limits for the whole game are, and what is rarely meant.
func reportValid(w io.Writer, m *manifest.Manifest) {
	_, _ = fmt.Fprintf(w, "ok: %d tools\n", len(m.Tools))
	for _, l := range m.GameLimits() {
		_, _ = fmt.Fprintf(w, "%s: %s of %d can be used up by %d players who each use their %d\n", l.Tool, l.Name, l.Limit, l.Players, l.PerPlayer)
	}
	for _, text := range m.Warnings() {
		_, _ = fmt.Fprintln(w, "warning:", text)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gwctl version | validate <manifest.yaml|manifest.json> | tools <manifest.yaml|manifest.json> | preflight [flags] <manifest.yaml|manifest.json> | agent-players [flags] | compare [flags]")
}
