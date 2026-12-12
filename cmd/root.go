// Package cmd holds the run modes of the engine.
package cmd

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

// Execute runs the command line.
func Execute() error {
	root := &cobra.Command{Use: "alertengine", Short: "Real-time market alert engine", SilenceUsage: true}
	root.AddCommand(serveCommand())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return root.ExecuteContext(ctx)
}
