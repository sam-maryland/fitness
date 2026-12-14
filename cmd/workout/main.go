// Command workout is the CLI and MCP server.
package main

import (
	"os"
	"time"

	"github.com/sam-maryland/fitness/internal/cli"
	"github.com/sam-maryland/fitness/internal/store"
	"github.com/sam-maryland/fitness/internal/store/sqlite"
)

var version = "dev" // set by -ldflags "-X main.version=..."

func main() {
	os.Exit(cli.Main(os.Args[1:], cli.Env{
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Getenv:  os.Getenv,
		Version: version,
		Now:     time.Now,
		Open: func(path string) (store.Store, error) {
			return sqlite.Open(path)
		},
	}))
}
