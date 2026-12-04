// Package nightshiftworker is the pinned Nightshift worker extension: the
// controller link and the worker tools a plain ompig-slim never loads. The
// link connects a resident worker to its controller over one outbound HTTP
// long poll; it opens no model profile and no credentials.
package nightshiftworker

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
)

// ExtensionID is the pin a worker selects with --extension and the host
// records in job.json. The link accepts no other.
const ExtensionID = "nightshift-worker@1"

const (
	defaultControlFile = "control.jsonl"
	defaultEventsFile  = "events.jsonl"
)

// Link runs the controller link as a standalone command until ctx ends, the
// controller says stop, or it refuses the token. Diagnostics go to the given
// writer as one JSON object per distinct failure.
func Link(ctx context.Context, args []string, diagnostics io.Writer) error {
	opts, err := parseLinkOptions(args)
	if err != nil {
		return err
	}
	return newLinker(opts, diagnostics).run(ctx)
}

func parseLinkOptions(args []string) (linkOptions, error) {
	var opts linkOptions
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			return opts, errors.New("usage: ompig-nightshift-worker link --state DIR --url URL --token-file FILE [--events-file FILE] [--control-file FILE]")
		}
	}
	flags := flag.NewFlagSet("link", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var state string
	flags.StringVar(&state, "state", "", "persistent workdesk directory (required)")
	flags.StringVar(&opts.url, "url", "", "controller link endpoint (required)")
	flags.StringVar(&opts.tokenPath, "token-file", "", "file holding the bearer token (required)")
	flags.StringVar(&opts.eventsPath, "events-file", "", "read committed worker events from this JSONL file")
	flags.StringVar(&opts.controlPath, "control-file", "", "write controller messages to this JSONL file")
	if err := flags.Parse(args); err != nil {
		return opts, fmt.Errorf("parse link flags: %w", err)
	}
	if state == "" {
		return opts, errors.New("--state is required")
	}
	if opts.url == "" || opts.tokenPath == "" {
		return opts, errors.New("link requires --url and --token-file")
	}
	if flags.NArg() != 0 {
		return opts, errors.New("link accepts no positional arguments")
	}
	var err error
	if opts.statePath, err = filepath.Abs(state); err != nil {
		return opts, err
	}
	if opts.eventsPath != "" {
		if opts.eventsPath, err = filepath.Abs(opts.eventsPath); err != nil {
			return opts, err
		}
	}
	if opts.controlPath != "" {
		if opts.controlPath, err = filepath.Abs(opts.controlPath); err != nil {
			return opts, err
		}
	}
	return opts, nil
}
