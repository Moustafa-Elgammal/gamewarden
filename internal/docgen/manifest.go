package docgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/gateway"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
)

// fieldDoc is the human text for one manifest field. The generator takes names and types from
// the Go structs and the text from here; a test fails when a struct field has no entry.
type fieldDoc struct {
	Required string
	Text     string
}

type structDoc struct {
	Title  string
	Intro  string
	Type   reflect.Type
	Fields map[string]fieldDoc
}

var tierText = map[core.Tier]string{
	core.TierRead:      "State, prices, advice. Rate limit only. Allowed for coach and operator grants.",
	core.TierSafe:      "Same rules as a human player. Cooldowns and rate limit apply.",
	core.TierMedium:    "Spends in-game currency. Daily caps apply.",
	core.TierSensitive: "Paid currency, gifts, deletion. Disabled: every call is refused with `tier_disabled`.",
}

var backendText = map[string]string{
	core.BackendHTTP:  "Signed REST call to the studio's backend (levels 0 and 1). The default.",
	core.BackendRelay: "Call sent over the player's game client WebSocket (see the relay section of the protocol page). Takes no `http` binding.",
}

func manifestStructs() []structDoc {
	return []structDoc{
		{"Manifest", "The top-level document. JSON or YAML. Unknown fields and duplicate keys are rejected.", reflect.TypeOf(manifest.Manifest{}), map[string]fieldDoc{
			"version": {"yes", "Format version. Must be `1`."},
			"game":    {"no", "A label for the game, shown in logs."},
			"tools":   {"yes", "The tools the agent may call. At least one."},
			"groups":  {"no", "Names of groups of players that may have other limits. The studio's server says who is in them."},
		}},
		{"Tool", "One capability a player's agent may call.", reflect.TypeOf(core.Tool{}), map[string]fieldDoc{
			"name":          {"yes", "Tool name, unique in the manifest. Must match the name pattern below."},
			"description":   {"yes", "What the tool does, written for the agent. Must not be blank."},
			"tier":          {"yes", "Risk class. Decides which policy controls apply. See tiers below."},
			"caps":          {"no", "Per-tool limits."},
			"confirm":       {"no", "When true, every call needs the player's approval first. Not allowed on `read` tools."},
			"backend":       {"no", "How the call reaches the game: `http` (default) or `relay`."},
			"http":          {"http backend only", "Maps the tool onto a backend REST endpoint. Required for `http` tools, must be absent (or empty) for `relay` tools."},
			"params":        {"no", "The tool's arguments, by name. Calls with other arguments are refused."},
			"economy":       {"no", "What the tool does to the game's economy, for the daily totals. Not on `read` tools."},
			"caps_by_group": {"no", "Other limits for groups of players, by the name of the group."},
			"seasons":       {"no", "Other limits for a time. They begin and end by themselves."},
		}},
		{"caps", "Optional per-tool limits. Zero or absent means not set. Read tools take no daily caps.", reflect.TypeOf(core.Caps{}), map[string]fieldDoc{
			"per_day_calls":       {"no", "Most successful calls per player per day."},
			"per_day_amount":      {"no", "Most units per player per day. Needs `amount_param`."},
			"amount_param":        {"with per_day_amount", "Name of an integer param whose value is added to the daily amount. It needs a `min` of 0 or more and must not be `optional`."},
			"cooldown_seconds":    {"no", "Seconds a player must wait after a successful call."},
			"game_per_day_calls":  {"no", "Most successful calls of all players together per day. Needs `per_day_calls`, and is at least 10 times as large. Not on `relay` tools."},
			"game_per_day_amount": {"no", "Most units of all players together per day. Needs `per_day_amount`, and is at least 10 times as large. Not on `relay` tools."},
		}},
		{"caps_by_group.<name>", "Other limits for one group of players. Zero or absent leaves the limit as it is. Only limits that `caps` has.", reflect.TypeOf(core.GroupCaps{}), map[string]fieldDoc{
			"per_day_calls":    {"no", "Instead of `caps.per_day_calls`."},
			"per_day_amount":   {"no", "Instead of `caps.per_day_amount`."},
			"cooldown_seconds": {"no", "Instead of `caps.cooldown_seconds`."},
		}},
		{"seasons[]", "A time with other limits. Two seasons of a tool never overlap.", reflect.TypeOf(core.Season{}), map[string]fieldDoc{
			"name":          {"yes", "What staff read."},
			"from":          {"yes", "When it begins, as RFC 3339 with a zone: `2027-01-10T00:00:00Z`."},
			"to":            {"yes", "When it ends. This moment is not included."},
			"caps":          {"no", "The limits in this time."},
			"caps_by_group": {"no", "The limits of groups in this time. Without it a group keeps its own limits."},
		}},
		{"seasons[].caps", "Limits for the time of a season. Zero or absent leaves the limit as it is. Only limits that `caps` has.", reflect.TypeOf(core.SeasonCaps{}), map[string]fieldDoc{
			"per_day_calls":       {"no", "Instead of `caps.per_day_calls`."},
			"per_day_amount":      {"no", "Instead of `caps.per_day_amount`."},
			"cooldown_seconds":    {"no", "Instead of `caps.cooldown_seconds`."},
			"game_per_day_calls":  {"no", "Instead of `caps.game_per_day_calls`."},
			"game_per_day_amount": {"no", "Instead of `caps.game_per_day_amount`."},
		}},
		{"economy", "What a tool does to the game's economy. Needs `result_field` or `caps.amount_param`. No limit depends on it.", reflect.TypeOf(core.Economy{}), map[string]fieldDoc{
			"flow":         {"yes", "`in` brings something into the game's economy, `out` takes something out."},
			"unit":         {"yes", "What is counted, such as `coins`. 1 to 32 characters."},
			"result_field": {"no", "A whole number at the top level of the game's answer. Without it `amount_param` is counted. Not on `relay` tools."},
		}},
		{"http", "Maps a tool onto a REST endpoint.", reflect.TypeOf(core.HTTPBinding{}), map[string]fieldDoc{
			"method": {"yes", "HTTP method."},
			"url":    {"yes", "A path starting with `/`, without `?` or `#`. `{name}` placeholders take their value from the param of the same name."},
		}},
		{"params.<name>", "One tool argument. The key in `params` is the argument name.", reflect.TypeOf(core.Param{}), map[string]fieldDoc{
			"type":     {"yes", "Argument type."},
			"enum":     {"no", "Allowed values. Strings only. Matching is exact."},
			"min":      {"no", "Smallest allowed value. Numbers only."},
			"max":      {"no", "Largest allowed value. Numbers only."},
			"optional": {"no", "When true the argument may be left out."},
		}},
	}
}

func manifestDoc() (string, error) {
	var b strings.Builder
	b.WriteString(Header)
	b.WriteString("# Manifest reference\n\n")
	b.WriteString("The manifest lists the tools a game exposes to a player's agent. This page is generated from the validator, so it matches the code. The format is described in prose in [Manifest](../MANIFEST.md), and a machine readable [JSON Schema](manifest.schema.json) is generated next to this page.\n\n")
	b.WriteString("Check a file with `gwctl validate manifest.yaml`. The validator reports every problem at once.\n\n")
	for _, s := range manifestStructs() {
		fields := jsonFields(s.Type)
		rows := make([][]string, 0, len(fields))
		for _, f := range fields {
			d, ok := s.Fields[f.Name]
			if !ok {
				return "", fmt.Errorf("manifest field %s.%s has no description in docgen/manifest.go", s.Title, f.Name)
			}
			rows = append(rows, []string{code(f.Name), f.Type, d.Required, d.Text})
		}
		if len(rows) != len(s.Fields) {
			return "", fmt.Errorf("docgen/manifest.go describes fields that %s no longer has", s.Title)
		}
		fmt.Fprintf(&b, "## %s\n\n%s\n\n", s.Title, s.Intro)
		b.WriteString(mdTable([]string{"Field", "Type", "Required", "Meaning"}, rows))
		b.WriteString("\n")
	}
	b.WriteString("## Tiers\n\n")
	var tiers [][]string
	for _, t := range core.Tiers {
		txt, ok := tierText[t]
		if !ok {
			return "", fmt.Errorf("tier %q has no description in docgen/manifest.go", t)
		}
		tiers = append(tiers, []string{code(string(t)), txt})
	}
	b.WriteString(mdTable([]string{"Tier", "Meaning"}, tiers))
	b.WriteString("\n## Backends\n\n")
	var backends [][]string
	for _, n := range []string{core.BackendHTTP, core.BackendRelay} {
		backends = append(backends, []string{code(n), backendText[n]})
	}
	b.WriteString(mdTable([]string{"Backend", "Meaning"}, backends))

	b.WriteString("\n## Rules\n\n")
	fmt.Fprintf(&b, "- Tool names match `%s` (lowercase, digits and underscores, 2 to 64 characters, starting with a letter) and are unique.\n", manifest.NamePattern())
	fmt.Fprintf(&b, "- `http.method` is one of %s.\n", codes(manifest.HTTPMethods()))
	b.WriteString("- `http.url` starts with `/` and has no `?` or `#`. Params that are not in the path become the query of a `GET` or `DELETE`. Every `{name}` placeholder needs a param of that name. Placeholder values that are missing, empty, `.` or `..` are refused at call time.\n")
	fmt.Fprintf(&b, "- Param `type` is one of %s. `enum` applies to `string` params only. `min` and `max` apply to `integer` and `number` params only, and `min` must not exceed `max`.\n", codes(manifest.ParamTypes()))
	b.WriteString("- `caps.per_day_amount` needs `caps.amount_param` naming an `integer` param with a `min` of 0 or more that is not `optional`.\n")
	b.WriteString("- `caps` values must not be negative.\n")
	b.WriteString("- `read` tools cannot set `confirm` and take no daily limits.\n")
	fmt.Fprintf(&b, "- A limit for the game (`caps.game_per_day_calls`, `caps.game_per_day_amount`) needs the limit per player of the same kind, and is at least %d times as large, so that a few players cannot use up the day for everybody. `gwctl validate` says how many players can. Not on `relay` tools, where the player's own client says what happened.\n", core.MinGamePlayers)
	fmt.Fprintf(&b, "- No limit is above %d. Up to there every store counts exactly. No cooldown is above %d seconds, which is 10 years.\n", int64(core.MaxLimit), core.MaxCooldownSeconds)
	fmt.Fprintf(&b, "- `economy` is for action tools. `unit` has 1 to %d characters. Without `result_field`, `caps.amount_param` must name an `integer` param with a `min` of 0 or more that is not `optional`.\n", manifest.MaxUnit)
	b.WriteString("- `relay` tools take no `http` binding.\n")
	fmt.Fprintf(&b, "- A YAML manifest is read up to %d MiB. The studio upload endpoint accepts up to 1 MiB.\n", manifest.MaxYAMLBytes>>20)
	fmt.Fprintf(&b, "- At call time a string argument is at most %d bytes.\n", gateway.MaxStringArg)
	m, err := manifest.ParseYAML(strings.NewReader(exampleManifest))
	if err != nil {
		return "", fmt.Errorf("docgen example manifest: %w", err)
	}
	raw, err := m.Marshal()
	if err != nil {
		return "", err
	}
	var asJSON bytes.Buffer
	if err := json.Indent(&asJSON, raw, "", "  "); err != nil {
		return "", err
	}
	b.WriteString("\n## Example\n\nYAML is the recommended authoring format:\n\n```yaml\n")
	b.WriteString(exampleManifest)
	b.WriteString("```\n\nThe same manifest as JSON, which is what the gateway stores and what `PUT /v1/studio/manifest` returns:\n\n```json\n")
	b.Write(asJSON.Bytes())
	b.WriteString("\n```\n")
	return b.String(), nil
}

const exampleManifest = `version: 1
game: city-demo
tools:
  - name: get_city_state
    description: Overview of the city.
    tier: read
    http: {method: GET, url: /api/v1/city}

  - name: sell_resource
    description: Sell a resource at the current price.
    tier: medium
    caps: {per_day_amount: 300, amount_param: quantity}
    http: {method: POST, url: /api/v1/market/sell}
    params:
      resource: {type: string, enum: [food, water]}
      quantity: {type: integer, min: 1, max: 1000}
`

// ManifestSchema returns the JSON Schema (2020-12) of the manifest, as indented JSON.
// Rules a schema cannot express (placeholders naming params, amount_param naming an integer
// param, min not above max, a limit for the game of 10 times the one per player, unique names) stay in the validator and are listed in manifest.md.
func ManifestSchema() ([]byte, error) {
	type m = map[string]any
	tiers := make([]string, len(core.Tiers))
	for i, t := range core.Tiers {
		tiers[i] = string(t)
	}
	limit := m{"type": "integer", "minimum": 0, "maximum": int64(core.MaxLimit)}
	cooldown := m{"type": "integer", "minimum": 0, "maximum": core.MaxCooldownSeconds}
	set := func(name string) m { // a limit that is there and not 0
		return m{"required": []string{name}, "properties": m{name: m{"minimum": 1}}}
	}
	schema := m{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"$id":                  "https://github.com/Moustafa-Elgammal/gamewarden/docs/reference/manifest.schema.json",
		"title":                "GameWarden manifest",
		"description":          "Generated by make docs-gen from the manifest validator. Do not edit.",
		"type":                 "object",
		"required":             []string{"version", "tools"},
		"additionalProperties": false,
		"properties": m{
			"version": m{"const": 1},
			"game":    m{"type": "string"},
			"tools":   m{"type": "array", "minItems": 1, "items": m{"$ref": "#/$defs/tool"}},
			"groups":  m{"type": "array", "items": m{"type": "string"}},
		},
		"$defs": m{
			"tool": m{
				"type":                 "object",
				"required":             []string{"name", "description", "tier"},
				"additionalProperties": false,
				"properties": m{
					"name":        m{"type": "string", "pattern": manifest.NamePattern()},
					"description": m{"type": "string", "pattern": `\S`},
					"tier":        m{"enum": tiers},
					"caps":        m{"$ref": "#/$defs/caps"},
					"confirm":     m{"type": "boolean"},
					"backend":     m{"enum": []string{core.BackendHTTP, core.BackendRelay}},
					"http":        m{"$ref": "#/$defs/http"},
					"params":      m{"type": "object", "additionalProperties": m{"$ref": "#/$defs/param"}},
					"economy":     m{"$ref": "#/$defs/economy"},

					"caps_by_group": m{"type": "object", "additionalProperties": m{"$ref": "#/$defs/group_caps"}},
					"seasons":       m{"type": "array", "items": m{"$ref": "#/$defs/season"}},
				},
				"allOf": []m{
					{
						"if": m{"required": []string{"backend"}, "properties": m{"backend": m{"const": core.BackendRelay}}},
						"then": m{"properties": m{
							"http":    m{"properties": m{"method": m{"maxLength": 0}, "url": m{"maxLength": 0}}},
							"caps":    m{"properties": m{"game_per_day_amount": m{"maximum": 0}, "game_per_day_calls": m{"maximum": 0}}},
							"economy": m{"properties": m{"result_field": m{"maxLength": 0}}},
						}},
						"else": m{"required": []string{"http"}, "properties": m{"http": m{
							"required":   []string{"method", "url"},
							"properties": m{"method": m{"minLength": 1}, "url": m{"minLength": 1}},
						}}},
					},
					{
						"if": m{"required": []string{"tier"}, "properties": m{"tier": m{"const": string(core.TierRead)}}},
						"then": m{"properties": m{
							"confirm": m{"const": false},
							"caps":    m{"properties": m{"per_day_amount": m{"maximum": 0}, "per_day_calls": m{"maximum": 0}, "game_per_day_amount": m{"maximum": 0}, "game_per_day_calls": m{"maximum": 0}}},
							"economy": m{"type": "null"}, // none
						}},
					},
					{
						"if": m{"required": []string{"economy"}},
						"then": m{"anyOf": []m{
							{"properties": m{"economy": m{"required": []string{"result_field"}, "properties": m{"result_field": m{"minLength": 1}}}}},
							{"required": []string{"caps"}, "properties": m{"caps": m{"required": []string{"amount_param"}, "properties": m{"amount_param": m{"minLength": 1}}}}},
						}},
					},
				},
			},
			"caps": m{
				"type":                 "object",
				"additionalProperties": false,
				"properties": m{
					"per_day_calls":       limit,
					"per_day_amount":      limit,
					"amount_param":        m{"type": "string"},
					"cooldown_seconds":    cooldown,
					"game_per_day_calls":  limit,
					"game_per_day_amount": limit,
				},
				"allOf": []m{
					{"if": set("per_day_amount"), "then": m{"required": []string{"amount_param"}}},
					{"if": set("game_per_day_calls"), "then": set("per_day_calls")},
					{"if": set("game_per_day_amount"), "then": set("per_day_amount")},
				},
			},
			"group_caps": m{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           m{"per_day_calls": limit, "per_day_amount": limit, "cooldown_seconds": cooldown},
			},
			"season": m{
				"type":                 "object",
				"required":             []string{"name", "from", "to"},
				"additionalProperties": false,
				"properties": m{
					"name": m{"type": "string", "minLength": 1},
					"from": m{"type": "string", "format": "date-time"},
					"to":   m{"type": "string", "format": "date-time"},
					"caps": m{
						"type":                 "object",
						"additionalProperties": false,
						"properties": m{"per_day_calls": limit, "per_day_amount": limit, "cooldown_seconds": cooldown,
							"game_per_day_calls": limit, "game_per_day_amount": limit},
					},
					"caps_by_group": m{"type": "object", "additionalProperties": m{"$ref": "#/$defs/group_caps"}},
				},
			},
			"economy": m{
				"type":                 "object",
				"required":             []string{"flow", "unit"},
				"additionalProperties": false,
				"properties": m{
					"flow":         m{"enum": []string{core.FlowIn, core.FlowOut}},
					"unit":         m{"type": "string", "minLength": 1, "maxLength": manifest.MaxUnit, "pattern": `^\S(.*\S)?$`},
					"result_field": m{"type": "string"},
				},
			},
			"http": m{
				"type":                 "object",
				"additionalProperties": false,
				"properties": m{
					"method": m{"type": "string", "enum": append(manifest.HTTPMethods(), "")},
					"url":    m{"type": "string", "pattern": `^(/[^?#]*)?$`},
				},
			},
			"param": m{
				"type":                 "object",
				"required":             []string{"type"},
				"additionalProperties": false,
				"properties": m{
					"type":     m{"enum": manifest.ParamTypes()},
					"enum":     m{"type": "array", "items": m{"type": "string"}},
					"min":      m{"type": "integer"},
					"max":      m{"type": "integer"},
					"optional": m{"type": "boolean"},
				},
				"allOf": []m{
					{"if": m{"required": []string{"enum"}}, "then": m{"properties": m{"type": m{"const": "string"}}}},
					{
						"if":   m{"anyOf": []m{{"required": []string{"min"}}, {"required": []string{"max"}}}},
						"then": m{"properties": m{"type": m{"enum": []string{"integer", "number"}}}},
					},
				},
			},
		},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(schema); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
