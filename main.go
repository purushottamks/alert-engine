// Command alertengine watches market data and alerts users when their rules fire.
package main

import (
	"os"

	"alertengine/cmd"
)

func main() {
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}
