// Command phoenix is the small client launcher that runs Claude Code through PhoenixProxy.
package main

import (
	"os"

	"github.com/Anony68/PhoenixProxyAPI/internal/launcher"
)

func main() {
	os.Exit(launcher.Main(os.Args[1:]))
}
