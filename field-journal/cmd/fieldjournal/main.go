// Command fieldjournal runs the Field Journal CLI and local web service.
package main

import (
	"os"

	"github.com/cec406/Projects/field-journal/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:], os.Stdout, os.Stderr))
}
