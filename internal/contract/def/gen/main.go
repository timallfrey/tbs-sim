// Command gen writes package contract's generated Go from contract.yaml.
// Run it with: go generate ./internal/contract
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/timallfrey/tbs-sim/internal/contract/def"
)

func main() {
	in := flag.String("in", "contract.yaml", "contract definition")
	out := flag.String("out", "zz_generated.go", "generated Go file")
	flag.Parse()
	c, err := def.Load(*in)
	if err == nil {
		var src []byte
		if src, err = c.GoSource(); err == nil {
			err = os.WriteFile(*out, src, 0o644)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}
