package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/azohra/gopro-yank/internal/cli"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli.Main(ctx, os.Args[1:], version))
}
