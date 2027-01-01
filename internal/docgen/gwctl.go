package docgen

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Moustafa-Elgammal/gamewarden/internal/compare"
)

// preflightEnv says what gwctl preflight reads from the environment. The gateway reads the same
// variables for more, so envText does not fit here.
var preflightEnv = map[string]string{ //nolint:gosec // names of secrets, not secrets
	"GAMEWARDEN_SIGNING_SECRET": "The secret that the gateway signs backend calls with. Without it the backend checks do not run.",
	"GAMEWARDEN_REDIS_PASSWORD": "Password for Redis.",
}

const preflightIntro = `
### gwctl preflight

Checks the manifest, the backend, the gateway's public address, the identity provider, Redis and two
settings from outside. Each check gives ` + "`pass`, `fix` (repair it before a pilot) or `review`" + ` (a person must look,
or the check could not run). It sends ` + "`GET`" + ` for one read tool, reads public metadata, posts to ` + "`/mcp`" + `
without a token, and sends ` + "`PING` and `INFO`" + ` to Redis. It never calls an action.

It exits 0 when nothing is ` + "`fix`" + `, 1 when something is, and 2 for wrong usage. An address that you give and
whose checks cannot start is a ` + "`fix`" + `. The last line counts the checks that did not run. The
[first pilot guide](../guides/first-pilot.md) shows how to use it.

`

const agentPlayersIntro = `
### gwctl agent-players

Asks a running gateway which players used an agent, and writes them to a new JSON file for ` + "`gwctl compare`" + `. It needs
the admin key. It asks for each day on its own, also for the 92 days before the range, to find the players who used an
agent already.

The file holds player ids. Only the user who runs the command can read it, and a file that exists is never
overwritten. Delete it after use. It exits 0, 1 when it did not work (then there is no file), and 2 for wrong usage.

` + "```bash" + `
gwctl agent-players --gateway-url https://gw.example --from 2027-01-01 --to 2027-01-28 --out agents.json
` + "```" + `

`

const compareIntro = `
### gwctl compare

Puts players with an agent next to players without one. It needs no key and no network, so payments stay on the computer.
It prints no player id, and an error about a file names the line and never its text.

` + "```bash" + `
gwctl compare --players players.csv --agents agents.json
` + "```" + `

The CSV has one line for each player and this header:

` + "```text" + `
` + compare.Columns + `
` + "```" + `

- ` + "`group_date`" + ` is a UTC day in the range of the agents file. For a player with an agent, take the day on which the agent was
  linked. For a player without one, take a day in the same way for all, for example the day of a player with an agent
  who is similar.
- "Before" and "after" are equally long periods around that day, the same for all players.
- Spend is a number such as ` + "`12.50`" + `, in one currency for all. It is below zero when refunds were larger.
- At most 2,000,000 players and 256 MiB.

A player whose first call through an agent was before ` + "`group_date`" + ` is in neither group, because the time before is then not
one without an agent. The report says how many they are. A group with fewer than 30 players gets no numbers.

The 95 percent range is from Welch's t-test. **The report is a comparison, not a proof:** players who link an agent are often
the keener ones. A fair test offers the agent to a random half and compares the whole halves.
The folder [examples/compare](../../examples/compare/) has files with made up players to try it.

It exits 0, 1 when a file cannot be used, and 2 for wrong usage.

`

// gwctlDocs are the commands with flags, in the order of the page.
var gwctlDocs = []struct {
	file, intro string
	env         map[string]string
}{
	{"preflight.go", preflightIntro, preflightEnv},
	{"agentplayers.go", agentPlayersIntro, map[string]string{ //nolint:gosec // the name of a secret, not a secret
		"GAMEWARDEN_ADMIN_SECRET": "The secret of the admin key. Or give `--admin-secret-file`. There is no flag for the secret itself."}},
	{"compare.go", compareIntro, nil},
}

// gwctlDoc describes the flags and variables of one command, read from its source.
func gwctlDoc(root, file, intro string, env map[string]string) (string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(root, "cmd/gwctl", file), nil, 0)
	if err != nil {
		return "", err
	}
	var flags []flagInfo
	envs := map[string]bool{}
	var walkErr error
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || walkErr != nil {
			return walkErr == nil
		}
		if env, ok := getenvName(call); ok {
			envs[env] = true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if x, ok := sel.X.(*ast.Ident); ok && x.Name == "fs" && flagTypes[sel.Sel.Name] != "" {
			fi, err := flagFromCall(sel.Sel.Name, call)
			if err != nil {
				walkErr = fmt.Errorf("%s: %w", fset.Position(call.Pos()), err)
				return false
			}
			flags = append(flags, fi)
		}
		return true
	})
	if walkErr != nil {
		return "", walkErr
	}
	if len(flags) == 0 {
		return "", fmt.Errorf("no flags found in cmd/gwctl/%s: they must be defined on a flag set named fs", file)
	}

	var b strings.Builder
	b.WriteString(intro)
	sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
	rows := make([][]string, 0, len(flags))
	for _, f := range flags {
		def := f.Default
		if def == "" {
			def = "none"
		}
		rows = append(rows, []string{code("--" + f.Name), f.Type, def, f.Usage})
	}
	b.WriteString(mdTable([]string{"Flag", "Type", "Default", "Meaning"}, rows))
	if len(envs) == 0 {
		return b.String(), nil
	}
	b.WriteString("\nEnvironment variables:\n\n")
	rows = nil
	for _, e := range sortedKeys(envs) {
		t, ok := env[e]
		if !ok {
			return "", fmt.Errorf("environment variable %s has no description in docgen/gwctl.go", e)
		}
		rows = append(rows, []string{code(e), t})
	}
	b.WriteString(mdTable([]string{"Variable", "Meaning"}, rows))
	return b.String(), nil
}
