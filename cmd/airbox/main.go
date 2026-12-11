// Command airbox is the Airbox CLI: WhatsApp and Instagram messages through the Airbox API, from a terminal.
package main

import (
	"os"

	"github.com/airboxhq/cli/internal/cli"
)

// version is set by GoReleaser from the release tag.
var version = "dev"

func main() {
	os.Exit(cli.Execute(version))
}
