# Manifest

A running gateway takes its manifest from the store: `--manifest` only seeds a fresh deployment.
After that, upload new versions and roll back through `/v1/studio/manifest` (see PROTOCOL.md).
[Add your manifest to the gateway](guides/add-your-manifest.md) walks through both, step by step.

A manifest lists the tools a game exposes. Write it in YAML, which is the authoring format
used in every example and tutorial. The gateway also reads JSON, which is what it stores and what
the studio API returns. Both formats compile to the same structure and both reject unknown
fields and duplicate keys. The format is chosen by the file extension: `.yaml` or `.yml` is YAML,
anything else is JSON. For an upload, send `Content-Type: application/yaml` for YAML and
`application/json` for JSON.

```yaml manifest
version: 1
game: city-demo
tools:
  - name: sell_resource
    description: Sell food, water or materials at the current sell price.
    tier: medium
    caps: {per_day_amount: 300, amount_param: quantity}
    http: {method: POST, url: /api/v1/market/sell}
    params:
      resource: {type: string, enum: [food, water, materials]}
      quantity: {type: integer, min: 1, max: 1000}
```

The same manifest as JSON:

```json manifest
{
  "version": 1,
  "game": "city-demo",
  "tools": [
    {
      "name": "sell_resource",
      "description": "Sell food, water or materials at the current sell price.",
      "tier": "medium",
      "caps": { "per_day_amount": 300, "amount_param": "quantity" },
      "http": { "method": "POST", "url": "/api/v1/market/sell" },
      "params": {
        "resource": { "type": "string", "enum": ["food", "water", "materials"] },
        "quantity": { "type": "integer", "min": 1, "max": 1000 }
      }
    }
  ]
}
```

`examples/city/manifest.yaml` is the full city example. It has a JSON twin, `manifest.json`, and
a test keeps the two identical.

Tips for clean YAML files: one block per tool, small maps such as `http`, `caps` and each param on
one line, and quote a value that contains a colon followed by a space, or starts with a special character (a description
like `"Overview: coins and food"`). A typo in a key is reported with its line and column.

## Fields

| Field | Rules |
|---|---|
| `version` | Must be `1` |
| `tools[].name` | `^[a-z][a-z0-9_]{1,63}$`, unique |
| `tools[].description` | Required. The agent reads it, so write it for the agent |
| `tools[].tier` | `read`, `safe`, `medium` or `sensitive` (sensitive is disabled in v1) |
| `tools[].backend` | Optional. `http` (default) sends a signed REST call. `relay` sends the call over the player's game client WebSocket (see PROTOCOL.md, Relay) and takes no `http` binding |
| `tools[].http` | `method` GET, POST, PUT, PATCH or DELETE. `url` is a path starting with `/`, without `?` or `#`; `{name}` placeholders take values from params |
| `tools[].params` | `type` is `string`, `integer`, `number` or `boolean`. Optional: `enum` (strings), `min`/`max` (numbers), `optional` |
| `tools[].confirm` | Optional boolean. `true` makes every call wait for the player's approval (see DECISIONS.md, Confirmations). Not allowed on `read` tools |
| `tools[].caps` | `per_day_calls`, `per_day_amount` + `amount_param`, `cooldown_seconds`, and for all players together `game_per_day_calls` and `game_per_day_amount`. Read tools take no daily caps |
| `tools[].economy` | Optional. `flow` (`in` or `out`), `unit`, and `result_field`. See [what a tool does to the economy](#what-a-tool-does-to-the-economy). Not on `read` tools |
| `groups` | Optional. At most 20 names of groups of players, each like a tool name |
| `tools[].caps_by_group` | Optional. Other limits for a group named in `groups`. See [groups and seasons](#groups-and-seasons) |
| `tools[].seasons` | Optional. Other limits for a time, at most 20 for a tool |

Unknown fields are rejected so typos fail loudly. `gwctl validate` reports every problem
at once.

## Numbers in YAML

Write a whole number in digits only: `30`, not `1.9`, `1e3`, `017`, `0x1F` or `1_000`. YAML has many ways to write a
number, and some of them would become another limit than the one you meant. Text that looks like a number goes in quotes:
`enum: ["1.10", "2.0"]`. A file holds one manifest, so a second document after `---` is refused too. So is a
number that is empty, such as `per_day_calls:` with nothing after it, and an empty choice in a list. The error names the line.

A gateway that already starts with such a file keeps running with the values it read before, and names each one in a
warning with `breaks newer rules`.

## Rules added after 0.5.1

- `http.url` has no `?` and no `#`. A param that is not in the path is sent as the query of a `GET` or
  `DELETE` anyway. For a fixed value such as `?owner=self`, let the backend set it from the signed player.
- The param named by `amount_param` has a `min` of 0 or more and is not `optional`.

They hold for everything new: `gwctl validate`, uploads and rollbacks. A manifest that already runs, the
stored active one or the file a gateway starts with, goes on being served, with a warning in the log
that names each tool to change. On such a tool a call without the amount, or with a negative one, is
`invalid_arguments`, and an argument in a query is always one value.

In the studio portal, a new draft of such tools opens as usual. It lists what to correct, and each tool can
be saved on its own. Publishing works when every tool keeps the rules.

## Size limits

A manifest can have at most 1 MiB. YAML has limits of its own, because a short YAML file can stand for a
huge document: at most 50,000 values (about 1,000 tools), 20 levels of nesting, and 1 MiB with every
alias (`*name`) written out. An upload in YAML can have 256 KiB. Send a larger one as JSON. An error message lists the first 50
problems and the number of the others.

## Request mapping

- `GET` and `DELETE`: remaining params become the query string.
- Other methods: remaining params become a JSON body.
- Params used in `{placeholders}` are removed from the query or body.

## Caps

`per_day_amount` counts units of the integer param named by `amount_param` (for example
`quantity`), not coin value. Value-based caps need a price from the backend and are an
open decision (see DECISIONS.md). A day begins at midnight UTC.

### Limits for the whole game

The fields in this section and the next two need a gateway from v0.8.0 on. An earlier one refuses a manifest that has
them.

A cap is for one player. 10,000 players who each sell 300 units a day sell 3 million, and nobody broke a rule. A limit for
the game counts all players together:

```yaml manifest
version: 1
tools:
  - name: sell_resource
    description: Sell units of one resource at the current price.
    tier: medium
    caps:
      per_day_amount: 300            # one player
      amount_param: quantity
      game_per_day_amount: 2000000   # all players together
    http: {method: POST, url: /api/v1/market/sell}
    params:
      resource: {type: string, enum: [food, water, materials]}
      quantity: {type: integer, min: 1, max: 1000}
```

| Field | Counts in a UTC day, for all players | Refused with |
|---|---|---|
| `game_per_day_calls` | calls of the tool | `game_daily_call_cap` |
| `game_per_day_amount` | the sum of `amount_param` | `game_daily_amount_cap` |

- Each needs the limit for one player of the same kind, and is at least 10 times as large. So a few players cannot use up the
  day for everybody. `gwctl validate` says how many players can.
- Not on `relay` tools, also not in a season. There the player's own client says what happened, and a limit for everybody needs
  the word of your server.
- It is at most 9007199254740991, like every limit for a day.
- The limits for one player are checked first. A call that they refuse does not count for the game.
- The gateway counts every action tool, also without such a limit. A limit that you add at noon knows the morning.
  For amounts it needs `amount_param`. You can set that without `per_day_amount`: then the amount is counted, and no call is
  refused for it.
- The agent reads that the limit of the game is reached. The message does not say how much is used or left.
- When the agent leaves during a call of such a tool, the gateway still waits for your game's answer, and that decides whether
  the call counts.
- The count is in Redis. When Redis loses its data, the whole game gets the limit of a day once more, so
  [give it persistence](RUNBOOK.md#backup-and-retention).

### What a tool does to the economy

`economy` tells the gateway what to add up. It is for your eyes only, and no limit depends on it:

```yaml
economy: {flow: in, unit: coins, result_field: earned}
```

| Field | Meaning |
|---|---|
| `flow` | `in` when the tool brings something into the game's economy, such as a sale to the game. `out` when it takes something out, such as a purchase from the game |
| `unit` | What is counted, 1 to 32 characters. Use the same word in every tool: `coins` and `Coins` are two units |
| `result_field` | A whole number at the top level of your backend's answer. Without it the gateway adds up `amount_param` |

One of `result_field` and `amount_param` must be there. Without `result_field`, the param has a `min` of 0 or more and is
not `optional`. A `relay` tool cannot have `result_field`, because its answer comes
from the player's own client.

An answer without the field does not change the call. Neither does a value that is not a whole number from 0 to
9007199254740991, written in plain digits: `120` counts, `"120"` and `120.0` do not. The call then counts as `unmeasured`, and staff see how many there are.

## Groups and seasons

Not every player needs the same limits, and not every week. Name your groups, and give a tool other numbers for them or
for a time:

```yaml manifest
version: 1
groups: [established, subscriber]
tools:
  - name: sell_resource
    description: Sell units of one resource at the current price.
    tier: medium
    caps: {per_day_amount: 50, amount_param: quantity, game_per_day_amount: 2000000}
    caps_by_group:
      established: {per_day_amount: 300}
      subscriber: {per_day_amount: 600}
    seasons:
      - name: winter-event
        from: 2027-01-10T00:00:00Z
        to: 2027-01-20T00:00:00Z
        caps: {per_day_amount: 100, game_per_day_amount: 5000000}
        caps_by_group: {subscriber: {per_day_amount: 1500}}
    http: {method: POST, url: /api/v1/market/sell}
    params:
      resource: {type: string, enum: [food, water, materials]}
      quantity: {type: integer, min: 1, max: 1000}
```

- **Put the strict limit into `caps`, and let groups raise it.** The gateway cannot tell a new player from one that it was not told
  about. So a new account has the strict limit from its first call, also when your request is late or fails. A group that is
  stricter than `caps` is allowed, and `gwctl validate` warns about it.
- **Only what `caps` has can change.** So a player without a group always has a limit too.
- **What you leave out stays.** `0` also means "left out", so a group cannot remove a limit by mistake.
- A group can set `per_day_calls`, `per_day_amount` and `cooldown_seconds`. The `caps` of a season can also set the two
  limits for the game.
- A season begins at `from` and ends before `to`, by itself. Both times need a zone, such as `Z`. A season has at most 92
  days, and two seasons of one tool never overlap.
- What a player used today stays counted when a season begins or ends.
- A season that is over may stay in the manifest. It does nothing.
- The limit for the game is at least 10 times the limit for one player, whatever group and season you combine.
- Groups need Postgres (`--postgres-url`). With `--dev-auth` nobody can set a group, so every player has the limits in `caps`.

Only your backend says who is in a group, see [PROTOCOL.md](PROTOCOL.md#studio-player-group-endpoint).

### Which limit counts

For each number on its own, the gateway takes the first of these that is set:

1. the season, for the player's group
2. the tool's `caps_by_group`, for the player's group. When the season makes the limit in `caps` stricter, the stricter one of the
   group's and the season's
3. the season's `caps`
4. the tool's `caps`

With the manifest above, a player can sell this much a day:

| | No group | `established` | `subscriber` |
|---|---|---|---|
| Before and after the event | 50 | 300 | 600 |
| During the event | 100 | 300 | 1500 |

Established players stay at 300 during the event. This is on purpose: a season that **raises** a limit does not raise it for a
group that has its own. Name the group in the season when you want that.

A season that **lowers** a limit holds for groups too, unless it names them. With `caps: {per_day_amount: 20}` in the season,
everybody but subscribers could sell 20. For a cooldown, the longer one is the stricter.
