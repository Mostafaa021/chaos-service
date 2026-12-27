// Command chaosctl safely injects failures into services and measures how they
// behave. See docs/design.md and docs/request-flows.md.
package main

import (
	"github.com/Mostafaa021/chaos-service/internal/cli"
	"os"
)

func main() {
	os.Exit(cli.Execute())
}
