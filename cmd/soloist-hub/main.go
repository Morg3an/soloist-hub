// Command soloist-hub is the secure gateway in front of a local Spotify Soloist daemon.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

const usage = `usage: soloist-hub <command> [flags]

commands:
  serve                   run the hub: follow Soloist and log listening history
  watch                   live view of Soloist's state in the terminal
  history [-limit 20]     recent plays and skips
  stats top [-days 30]    top tracks and artists
  data export [-format csv|json]
  data purge -yes         delete all listening history
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(ctx, os.Args[2:], os.Stderr)
	case "watch":
		err = watch(ctx, os.Args[2:], os.Stdout, os.Stderr)
	case "history":
		err = history(ctx, os.Args[2:], os.Stdout, os.Stderr)
	case "stats":
		err = stats(ctx, os.Args[2:], os.Stdout, os.Stderr)
	case "data":
		err = data(ctx, os.Args[2:], os.Stdout, os.Stderr)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "soloist-hub:", err)
		os.Exit(1)
	}
}
