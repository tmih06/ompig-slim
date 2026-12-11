package main

import (
	"context"
	"errors"
	"fmt"
	"ompig-slim/internal/appinit"
	"ompig-slim/internal/broker"
	"ompig-slim/internal/nightshiftworker"
	"ompig-slim/internal/workdesk"
	"os"
	"os/signal"
	"syscall"

	_ "github.com/MichaelKinsy/PiG/ai/all" // Register the same providers as ompig-slim.
	"github.com/MichaelKinsy/PiG/coding"
	_ "modernc.org/sqlite" // Register the shared credential database driver.
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) (err error) {
	if len(args) == 0 {
		return errors.New("usage: ompig-nightshift-worker durable|link|--version|--extension-id")
	}
	switch args[0] {
	case "--version":
		return printValue(coding.Version)
	case "--extension-id":
		return printValue(nightshiftworker.ExtensionID)
	case "link":
		return nightshiftworker.Link(ctx, args[1:], os.Stderr)
	case "durable":
		if appinit.DurableRunsWork(args) {
			finish, startErr := broker.Start(ctx, coding.DefaultAgentDir(), os.Stderr, nil)
			if startErr != nil {
				return startErr
			}
			if finish != nil {
				defer func() { err = errors.Join(err, finish()) }()
			}
		}
		return workdesk.RunWithExtension(ctx, args[1:], os.Stdout, nightshiftworker.Extension())
	default:
		return fmt.Errorf("unknown worker command %q; use durable or link", args[0])
	}
}

func printValue(value string) error {
	if _, err := fmt.Fprintln(os.Stdout, value); err != nil {
		return fmt.Errorf("write worker information: %w", err)
	}
	return nil
}
