package docgen

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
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

// preflightDoc describes the flags and variables of gwctl preflight, read from its source.
func preflightDoc(root string) (string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(root, "cmd/gwctl/preflight.go"), nil, 0)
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
		return "", fmt.Errorf("no flags found in cmd/gwctl/preflight.go: they must be defined on a flag set named fs")
	}

	var b strings.Builder
	b.WriteString(preflightIntro)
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
	b.WriteString("\nEnvironment variables:\n\n")
	rows = nil
	for _, e := range sortedKeys(envs) {
		t, ok := preflightEnv[e]
		if !ok {
			return "", fmt.Errorf("environment variable %s has no description in docgen/gwctl.go", e)
		}
		rows = append(rows, []string{code(e), t})
	}
	b.WriteString(mdTable([]string{"Variable", "Meaning"}, rows))
	return b.String(), nil
}
