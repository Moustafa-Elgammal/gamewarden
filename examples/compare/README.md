# Example for gwctl compare

Every player and every number here is made up by a script. Nothing is from a real game, and the result says nothing about
agents.

- `players.csv`: what a studio exports, one line for each player.
- `agents.json`: what `gwctl agent-players` writes.

```bash
docker compose run --rm dev go run ./cmd/gwctl compare --players examples/compare/players.csv --agents examples/compare/agents.json
```

Add `--json` for JSON. The columns and the rules are in the [reference](../../docs/reference/flags.md#gwctl-compare).
