package manifest

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The YAML authoring format must compile to exactly the structure JSON does.
func TestYAMLCityExampleEqualsJSON(t *testing.T) {
	j, err := LoadFile("../../examples/city/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	y, err := LoadFile("../../examples/city/manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(j, y) {
		jb, _ := j.Marshal()
		yb, _ := y.Marshal()
		t.Fatalf("yaml and json manifests differ\njson: %s\nyaml: %s", jb, yb)
	}
}

// Every manifest under examples/ (manifest.json, manifest.yaml, manifest.yml, or a name ending
// in one of those) must validate, and a JSON and YAML file that share a base name in one
// directory must describe the same manifest. YAML is the authoring format, so examples ship
// YAML first and may keep a JSON twin.
func TestExampleManifests(t *testing.T) {
	root := "../../examples"
	byBase := map[string]map[string]*Manifest{} // dir/base -> ext -> manifest
	found := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		ext := strings.ToLower(filepath.Ext(path))
		name := strings.TrimSuffix(d.Name(), filepath.Ext(path))
		if ext != ".json" && ext != ".yaml" && ext != ".yml" {
			return nil
		}
		if name != "manifest" && !strings.HasSuffix(name, "-lite") {
			return nil // other JSON or YAML files (compose files, keys) are not manifests
		}
		found++
		m, err := LoadFile(path)
		if err != nil {
			t.Errorf("%s does not validate: %v", path, err)
			return nil
		}
		key := filepath.Join(filepath.Dir(path), name)
		if byBase[key] == nil {
			byBase[key] = map[string]*Manifest{}
		}
		byBase[key][strings.TrimPrefix(strings.ReplaceAll(ext, ".yml", ".yaml"), ".")] = m
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Fatal("no example manifests found; is the path right?")
	}
	for key, exts := range byBase {
		j, y := exts["json"], exts["yaml"]
		if j == nil || y == nil {
			continue
		}
		if !reflect.DeepEqual(j, y) {
			jb, _ := j.Marshal()
			yb, _ := y.Marshal()
			t.Errorf("%s: json and yaml differ\njson: %s\nyaml: %s", key, jb, yb)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "city", "manifest.yaml")); err != nil {
		t.Errorf("the YAML city example is required: %v", err)
	}
}

const yamlGood = `
version: 1
tools:
  - name: get_state
    description: State.
    tier: read
    http: {method: GET, url: /state}
`

func TestParseYAMLRejects(t *testing.T) {
	tests := []struct {
		name, doc, want string
	}{
		{"unknown field", yamlGood + "    colour: red\n", "colour"},
		{"unknown top-level field", yamlGood + "extra: 1\n", "extra"},
		{"duplicate key", "version: 1\nversion: 1\ntools: []\n", "version"},
		{"wrong type", "version: one\ntools: []\n", "decode yaml"},
		{"semantic error still reported", strings.Replace(yamlGood, "tier: read", "tier: nuclear", 1), "unknown tier"},
		{"not a document", "- just\n- a list\n", "decode yaml"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseYAML(strings.NewReader(tc.doc))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestParseYAMLGood(t *testing.T) {
	m, err := ParseYAML(strings.NewReader(yamlGood))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Tools) != 1 || m.Tools[0].Name != "get_state" {
		t.Fatalf("unexpected manifest %+v", m)
	}
}

// What is written is what the gateway uses, or the manifest is refused and the line is named.
func TestYAMLIsReadAsItIsWritten(t *testing.T) {
	doc := func(number, text string) string {
		return "version: 1\ntools:\n  - name: abc\n    description: d\n    tier: safe\n    caps: {cooldown_seconds: " + number + "}\n" +
			"    http: {method: GET, url: /a}\n    params: {n: {type: string, enum: [" + text + ", zz]}}\n"
	}
	good := doc("30", "a")
	for _, tc := range []struct{ name, doc, want string }{ // want "" means that it is read
		{"a whole number", doc("30", "a"), ""},
		{"zero", doc("0", "a"), ""},
		{"a fraction", doc("1.9", "a"), "line 6: 1.9 "},
		{"less than one", doc(".5", "a"), "line 6: .5 "},
		{"a fraction of nothing", doc("1.0", "a"), "line 6: 1.0 "},
		{"octal", doc("017", "a"), "line 6: 017 "},
		{"octal, new form", doc("0o17", "a"), "line 6: 0o17 "},
		{"hexadecimal", doc("0x1F", "a"), "line 6: 0x1F "},
		{"binary", doc("0b11", "a"), "line 6: 0b11 "},
		{"underscores", doc("1_000", "a"), "line 6: 1_000 "},
		{"behind an anchor", "x: 1\n" + good, "x"}, // no place for one outside the tools
		{"an anchor in a tool", strings.Replace(doc("*n", "a"), "description: d", "description: &n 1.9", 1), "line 4: 1.9 "},
		{"with a tag", doc("!!int 1.9", "a"), "[6:30]"},
		{"digits in quotes", doc(`"30"`, "a"), ""},
		{"octal in quotes", doc(`"017"`, "a"), "017"},
		{"a fraction in quotes", doc(`"1.9"`, "a"), "1.9"},
		{"behind a name of its own", doc(`&a "1.9"`, "a"), "line 6: 1.9 "},
		{"text with a tag", doc(`!!str "1.9"`, "a"), "line 6: 1.9 "},
		{"a block", strings.Replace(good, "caps: {cooldown_seconds: 30}", "caps:\n      cooldown_seconds: |-\n        1.9", 1), "line 7: 1.9 "},
		{"a block with a line end", strings.Replace(good, "caps: {cooldown_seconds: 30}", "caps:\n      cooldown_seconds: |\n        1.9", 1), "[7:25]"},
		{"after a comment", strings.Replace(good, "caps: {cooldown_seconds: 30}", "caps:\n      cooldown_seconds: # soon\n        \"1.9\"", 1), "line 7: 1.9 "},
		{"too large", doc("18446744073709551616", "a"), "6"},
		{"too large in quotes", doc(`"9223372036854775808"`, "a"), "6"},
		{"no number", strings.Replace(good, "caps: {cooldown_seconds: 30}", "caps:\n      per_day_calls:", 1), "line 7: per_day_calls is empty"},
		{"null for a number", doc("null", "a"), "cooldown_seconds is empty"},
		{"an empty choice", doc("30", "null"), "line 8: a value in this list is empty"},
		{"an alias of itself", doc("&n *n", "a"), "6"},
		{"a field with a question mark", strings.Replace(good, "caps: {cooldown_seconds: 30}", "caps:\n      ? cooldown_seconds\n      : \"1.9\"", 1), "line 7: write the name"},
		{"a field with a tag", strings.Replace(doc(`"1.9"`, "a"), "cooldown_seconds", "!!str cooldown_seconds", 1), "line 6: write the name"},
		{"a field with an anchor", strings.Replace(doc(`"1.9"`, "a"), "cooldown_seconds", "&k cooldown_seconds", 1), "line 6: write the name"},
		{"a field that is an alias", strings.Replace(strings.Replace(doc(`"1.9"`, "a"), "cooldown_seconds", "*k ", 1), "description: d", "description: &k cooldown_seconds", 1), "line 6: write the name"},
		{"a field in quotes", strings.Replace(good, "cooldown_seconds", `"cooldown_seconds"`, 1), ""},
		{"a merge", strings.Replace(good, "caps: {cooldown_seconds: 30}", "caps:\n      <<: {cooldown_seconds: 30}", 1), ""},
		{"a power of ten", doc("1e3", "a"), "1e3"},
		{"a name for text that is no number", strings.Replace(doc("*n", "a"), "description: d", `description: &n "1.9"`, 1), "line 6: 1.9 "},
		{"a name for a number", strings.Replace(doc("*n", "a"), "description: d", `description: &n "30"`, 1), ""},
		{"a param with the name of a field", strings.Replace(good, "params: {n:", "params:\n      max:\n        type: string\n      min: {type: string}\n      x: {type: string}\n    # was {n:", 1), ""},
		{"text that is a number", doc("30", "1.10"), "line 8: 1.10 "},
		{"the same in quotes", doc("30", `"1.10"`), ""},
		{"words that other versions of YAML read", doc("30", "yes"), ""},
		{"a date", doc("30", "2027-01-01"), ""},
		{"a number inside a text", strings.Replace(good, "description: d", "description: At most 1.5 coins, or 007", 1), ""},
		{"a mark at the start", "---\n" + good, ""},
		{"a comment and a mark at the start", "# mine\n---\n" + good, ""},
		{"a mark at the end", good + "---\n", ""},
		{"an end mark", good + "...\n", ""},
		{"a second document", good + "---\n" + good, "line 9: a second document"},
		{"a second one after a comment", good + "---\n# more\n---\n" + good, "line 9: a second document"},
		{"a second one after an end mark", good + "...\n---\nversion: 1\n", "line 9: a second document"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(from string, err error) {
				t.Helper()
				if (err == nil) != (tc.want == "") || (err != nil && !strings.Contains(err.Error(), tc.want)) {
					t.Errorf("%s: want %q, got %v", from, tc.want, err)
				}
			}
			_, err := ParseYAML(strings.NewReader(tc.doc))
			check("ParseYAML", err)
			_, _, err = ParseDraft(strings.NewReader(tc.doc), true)
			check("ParseDraft", err)
		})
	}
}

// A gateway that ran with such a file runs on, and says so.
func TestAMisreadFileInUseKeepsRunning(t *testing.T) {
	doc := strings.Replace(yamlGood, "tier: read", "tier: read\n    caps: {cooldown_seconds: 1.9}", 1) + "---\nversion: 2\n"
	m, breaks, err := ParseInUse(strings.NewReader(doc), true)
	if err != nil || m.Tools[0].Caps.CooldownSeconds != 1 {
		t.Fatalf("%+v, %v", m, err)
	}
	if got := strings.Join(breaks, "\n"); !strings.Contains(got, "1.9") || !strings.Contains(got, "second document") {
		t.Errorf("breaks = %q", got)
	}
}

// Every number of a manifest is in wholeNumbers, also one that is added later.
func TestWholeNumbersAreKnown(t *testing.T) {
	have := map[string]bool{}
	var walk func(reflect.Type)
	walk = func(v reflect.Type) {
		switch v.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Map:
			walk(v.Elem())
		case reflect.Struct:
			for i := range v.NumField() {
				f := v.Field(i)
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				of := f.Type
				if of.Kind() == reflect.Pointer {
					of = of.Elem()
				}
				if of.Kind() >= reflect.Int && of.Kind() <= reflect.Float64 {
					have[name] = true
				}
				walk(f.Type)
			}
		default:
		}
	}
	walk(reflect.TypeFor[Manifest]())
	if !maps.Equal(have, wholeNumbers) {
		t.Errorf("the types have %v, wholeNumbers has %v", have, wholeNumbers)
	}
}
