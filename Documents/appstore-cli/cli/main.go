package main

import (
	"os"

	"github.com/dallaslabs/appctl/cli/cmd"
)

func main() {
	os.Exit(cmd.Execute())
}
