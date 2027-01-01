package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/Moustafa-Elgammal/gamewarden/internal/compare"
)

// runCompare joins the studio's file with the agents file. It uses no key and no network. Exit codes as for agent-players.
func runCompare(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	var (
		playersFile = fs.String("players", "", "the studio's CSV file, one line for each player")
		agentsFile  = fs.String("agents", "", "the file that gwctl agent-players wrote")
		asJSON      = fs.Bool("json", false, "print JSON instead of text")
	)
	usage, code, done := parseFlags(fs, args, "gwctl compare --players FILE.csv --agents FILE.json [--json]", stderr)
	if done {
		return code
	}
	if *playersFile == "" || *agentsFile == "" {
		return usage("give --players and --agents")
	}
	report, err := compareFiles(*playersFile, *agentsFile)
	if err == nil {
		if *asJSON {
			e := json.NewEncoder(stdout)
			e.SetIndent("", "  ")
			e.SetEscapeHTML(false)
			err = e.Encode(report)
		} else {
			err = report.Text(stdout)
		}
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "gwctl compare:", err)
		return 1
	}
	return 0
}

func compareFiles(playersFile, agentsFile string) (*compare.Report, error) {
	a, err := os.Open(agentsFile) //nolint:gosec // the path that the user gave
	if err != nil {
		return nil, err
	}
	defer func() { _ = a.Close() }()
	agents, err := compare.ReadAgents(a)
	if err != nil {
		return nil, err
	}
	first, last, err := compare.ParseRange(agents.From, agents.To)
	if err != nil {
		return nil, err
	}
	p, err := os.Open(playersFile) //nolint:gosec // the path that the user gave
	if err != nil {
		return nil, err
	}
	defer func() { _ = p.Close() }()
	players, err := compare.ReadPlayers(p, first, last)
	if err != nil {
		return nil, fmt.Errorf("the players file: %w", err)
	}
	return compare.Build(agents, players), nil
}
