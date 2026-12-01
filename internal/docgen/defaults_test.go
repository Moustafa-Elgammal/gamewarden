package docgen

import (
	"go/parser"
	"testing"
)

func TestRenderDefault(t *testing.T) {
	cases := []struct{ expr, want string }{
		{`"x"`, "`x`"},
		{`""`, ""},
		{`10`, "10"},
		{`true`, "true"},
		{`24*time.Hour`, "24h"},
		{`os.Getenv("GAMEWARDEN_REDIS_ADDR")`, "from `GAMEWARDEN_REDIS_ADDR`"},
		{`os.Getenv("GAMEWARDEN_OTEL_TRUST_TRACEPARENT") == "true"`, "`false`, or `true` when `GAMEWARDEN_OTEL_TRUST_TRACEPARENT=true`"},
	}
	for _, tc := range cases {
		t.Run(tc.expr, func(t *testing.T) {
			e, err := parser.ParseExpr(tc.expr)
			if err != nil {
				t.Fatal(err)
			}
			got, err := renderDefault(e)
			if err != nil || got != tc.want {
				t.Fatalf("renderDefault(%s) = %q, %v; want %q", tc.expr, got, err, tc.want)
			}
		})
	}
	for _, bad := range []string{`os.Getenv("X") != "true"`, `f()`, `a == "true"`} {
		e, _ := parser.ParseExpr(bad)
		if _, err := renderDefault(e); err == nil {
			t.Errorf("renderDefault(%s) rendered something; want an error so docgen fails loudly", bad)
		}
	}
}
