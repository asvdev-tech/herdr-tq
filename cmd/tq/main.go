package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"go.asvdev.tech/herdr-tq/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM) // launchd sends SIGTERM
	defer stop()
	os.Exit(cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
