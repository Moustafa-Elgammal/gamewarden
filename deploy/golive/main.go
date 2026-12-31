// Command golive checks a Helm values file against docs/guides/go-live-checklist.md. It reads the
// file merged over the chart's defaults, the way Helm does, and lists what is wrong ("fix") and
// what deserves a second look ("review"). It exits 1 when there is anything to fix.
//
//	make golive-check VALUES=my-values.yaml
package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: golive <chart values.yaml> <your values.yaml, or - for stdin>")
		os.Exit(2)
	}
	defaults, err := os.ReadFile(os.Args[1]) //nolint:gosec // the file the person running it names
	if err != nil {
		fmt.Fprintln(os.Stderr, "golive:", err)
		os.Exit(2)
	}
	var own []byte
	if os.Args[2] == "-" {
		own, err = io.ReadAll(os.Stdin)
	} else {
		own, err = os.ReadFile(os.Args[2]) //nolint:gosec // the file the person running it names
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "golive:", err)
		os.Exit(2)
	}
	found, err := check(defaults, own)
	if err != nil {
		fmt.Fprintln(os.Stderr, "golive:", err)
		os.Exit(2)
	}
	fixes := 0
	for _, f := range found {
		fmt.Println(f)
		if f.fix {
			fixes++
		}
	}
	fmt.Printf("%d to fix, %d to review. A values file cannot show everything: see docs/guides/go-live-checklist.md\n", fixes, len(found)-fixes)
	if fixes > 0 {
		os.Exit(1)
	}
}
