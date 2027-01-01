package portal_test

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
)

// The pages say which limit counts for a group and in a season, with a copy of CapsAt in TypeScript. Both pass the
// same table, here and in web/portal/test/caps.test.js.
func TestThePagesAndTheGatewayAgreeOnLimits(t *testing.T) {
	src, err := os.ReadFile("../../web/portal/test/caps-at.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Sell  core.Tool
		Cases []struct {
			Name, Group string
			Tool        json.RawMessage
			Now         time.Time
			Want        core.Caps
		}
	}
	if err := json.Unmarshal(src, &table); err != nil {
		t.Fatal(err)
	}
	for _, c := range table.Cases {
		t.Run(c.Name, func(t *testing.T) {
			tool := table.Sell
			if string(c.Tool) != `"sell"` {
				tool = core.Tool{}
				if err := json.Unmarshal(c.Tool, &tool); err != nil {
					t.Fatal(err)
				}
			}
			if got := tool.CapsAt(c.Group, c.Now); !reflect.DeepEqual(got, c.Want) {
				t.Errorf("got %+v, want %+v", got, c.Want)
			}
		})
	}
}

// The pages have a test that changes every value of web/portal/test/full-tool.json and fails when one is not shown or
// not kept. A new field of a tool has to come into that file, so that nobody forgets the pages.
func TestThePagesKnowEveryFieldOfATool(t *testing.T) {
	raw, err := os.ReadFile("../../web/portal/test/full-tool.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Tool map[string]any }
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	var check func(path string, want reflect.Type, got any)
	check = func(path string, want reflect.Type, got any) {
		switch want.Kind() {
		case reflect.Pointer:
			check(path, want.Elem(), got)
		case reflect.Slice:
			if list, _ := got.([]any); len(list) == 0 {
				t.Errorf("%s is missing", path)
			} else {
				check(path, want.Elem(), list[0])
			}
		case reflect.Map: // one of them has to have everything
			m, _ := got.(map[string]any)
			for _, name := range []string{"subscriber", "quantity"} {
				if v, ok := m[name]; ok {
					check(path+"."+name, want.Elem(), v)
					return
				}
			}
			t.Errorf("%s is missing", path)
		case reflect.Struct:
			m, _ := got.(map[string]any)
			for i := range want.NumField() {
				name, _, _ := strings.Cut(want.Field(i).Tag.Get("json"), ",")
				check(path+"."+name, want.Field(i).Type, m[name])
			}
		default:
			if got == nil {
				t.Errorf("%s is missing", path)
			}
		}
	}
	check("tool", reflect.TypeFor[core.Tool](), file.Tool)
}
