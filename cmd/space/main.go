// space runs a project's dev environment on a Tream space, driven from a laptop by a space.yaml.
// The same program, built for Linux, is also the agent the laptop installs on the space.
package main

import (
	"os"

	"github.com/tream-labs/spaces-cli/internal/cli"
)

// version is set at build time (-ldflags "-X main.version=v1.2.3").
var version = "dev"

func main() {
	os.Exit(cli.Main(os.Args[1:], version))
}
