package main

import (
	"context"
	"errors"
	"fmt"
	"ompig-slim/internal/acp"
	"ompig-slim/internal/agentstate"
	"ompig-slim/internal/broker"
	"ompig-slim/internal/contextprune"
	"ompig-slim/internal/loopguard"
	"ompig-slim/internal/modelauthor"
	"ompig-slim/internal/modelcontext"
	"ompig-slim/internal/selfupdate"
	"ompig-slim/internal/streamingrules"
	"ompig-slim/internal/workdesk"
	"ompig-slim/prompts"
	"os"
	"os/signal"
	"slices"
	"syscall"

	_ "github.com/MichaelKinsy/PiG/ai/all" // Register bundled providers, including Amazon Bedrock.
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/cli"
	"github.com/MichaelKinsy/PiG/coding/extension"
	_ "github.com/MichaelKinsy/PiG/coding/extension/builtin/todo"  // Register the todo built-in and its reminder.
	_ "github.com/MichaelKinsy/PiG/coding/extension/host/lispcell" // Register the stock Lisp extension builder.
	"github.com/MichaelKinsy/PiG/coding/extension/pigsdk"

	_ "modernc.org/sqlite" // Register the native driver used by shared Pi/OMP credentials.

	agentstateext "ompig-slim/internal/agentstate/ext"
	goalext "ompig-slim/internal/goalext"
)

// isDurableFastPath identifies durable subcommands that neither run turns nor
// touch provider credentials (anything other than `durable run` and `durable resume`).
func isDurableFastPath(args []string) bool {
	return len(args) > 0 && args[0] == "durable" && (len(args) < 2 || (args[1] != "run" && args[1] != "resume"))
}

// brokerStartupNeeded reports whether normal CLI execution can use broker-backed
// credentials. These fast paths are handled without opening the configured broker.
func brokerStartupNeeded(args []string) bool {
	if isDurableFastPath(args) {
		return false
	}
	if slices.Contains(args, "--offline") || slices.Contains(args, "--version") || slices.Contains(args, "-v") || slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		return false
	}
	return len(args) == 0 || args[0] != "diagnose"
}

// artifactMaintenanceNeeded reports whether startup may inspect local credentials
// to collect machine-local artifacts. Version, help, and non-run durable fast paths
// never pay for credential storage.
func artifactMaintenanceNeeded(args []string) bool {
	if isDurableFastPath(args) {
		return false
	}
	return !slices.Contains(args, "--version") && !slices.Contains(args, "-v") && !slices.Contains(args, "--help") && !slices.Contains(args, "-h")
}

func main() {
	args := os.Args[1:]
	// The updater runs the replacement binary with this private command before
	// swapping it into place. It must happen before normal CLI startup, because
	// loading extensions would otherwise observe the old staged SDK.
	if len(args) == 1 && args[0] == selfupdate.StageReplacementArg {
		if _, _, err := pigsdk.Sync(coding.ConfigRoot(), false); err != nil {
			fmt.Fprintln(os.Stderr, "stage extension SDKs:", err)
			os.Exit(1)
		}
		return
	}
	// Claim the archive-install self-update before PiG parses arguments:
	// PiG has no `upgrade` spelling, so it would read that word as a prompt and
	// fail on the missing model instead of updating. Everything this package
	// does not own is delegated to the trimmed coding runtime.
	if delegated, handled, code := selfupdate.Handle(args, coding.Version, os.Stdout, os.Stderr); handled {
		os.Exit(code)
	} else if delegated != nil {
		args = delegated
	}
	// Claimed here for the same reason as the self-updater above: PiG has no
	// `broker` subcommand, so it would read the word as a prompt and fail on the
	// missing model instead of configuring the hosted profile store. This is the
	// non-interactive provisioning path for containers, CI jobs and machines
	// configured by configuration management, which cannot answer /login.
	if handled, code := broker.HandleSetup(context.Background(), args, coding.DefaultAgentDir(), os.Stdin, os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	agentDir := coding.DefaultAgentDir()
	if artifactMaintenanceNeeded(args) && !broker.HasConfiguredConnection(agentDir) {
		// A crash can sit exactly between a local credential commit and profile
		// cleanup. Without a broker there is no later authoritative snapshot, so
		// startup performs that reconciliation before the first harness launch.
		acp.RegisterArtifactHandlers()
		if err := acp.ReconcileLocalArtifacts(context.Background(), agentDir); err != nil {
			fmt.Fprintln(os.Stderr, "acp artifact reconciliation:", err)
		}
	}
	// Load the saved /login connection (or environment override) and synchronize
	// preferences before PiG loads configuration, and install remote credential
	// discovery. Inference stays local; OAuth refresh belongs to the broker.
	// Commands that cannot use credentials must not pay for broker startup or its
	// exit flush; --offline also has to remain offline before PiG parses flags.
	//
	// syncedDocuments is handed to the interactive session below: a poll that
	// rewrites settings.json locally must reach a session that already loaded it,
	// or a model role assigned on another machine waits for a restart.
	var finishSync func() error
	var syncedDocuments <-chan struct{}
	var syncConflicts <-chan any
	if brokerStartupNeeded(args) {
		// The first broker snapshot is authoritative for accounts removed while
		// this client was offline. Install file-only ACP artifact cleanup before
		// it runs; no harness has launched yet, and Manager construction later
		// upgrades the registration to retire live processes as well.
		acp.RegisterArtifactHandlers()
		// One buffered slot coalesces signals: the receiver re-reads every document
		// from disk, so a second signal for the same files says nothing new, and a
		// full slot must never stall the worker holding the profile lock.
		documents := make(chan struct{}, 1)
		conflicts := make(chan broker.Conflict, 8)
		conflictEvents := make(chan any, 8)
		go func() {
			for conflict := range conflicts {
				conflictEvents <- conflict
			}
		}()
		var err error
		finishSync, err = broker.Start(context.Background(), agentDir, os.Stderr, func() {
			select {
			case documents <- struct{}{}:
			default:
			}
		}, conflicts)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		syncedDocuments = documents
		syncConflicts = conflictEvents
	}
	if len(args) > 0 && args[0] == "durable" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := workdesk.Run(ctx, args[1:], os.Stdout)
		stop()
		if finishSync != nil {
			err = errors.Join(err, finishSync())
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	harnesses, beforeExit := newHarnesses(finishSync)
	// PiG owns the terminal, signals, and delegated arguments. The inline
	// extensions below are hidden program machinery, not user-managed resources.
	cli.Main(args, &cli.MainOptions{
		SystemPromptPreamble: prompts.System(),
		SyncedDocuments:      syncedDocuments,
		SyncConflicts:        syncConflicts,
		ExtensionFactories:   inlineExtensions(agentDir, harnesses),
		BeforeExit:           beforeExit,
		NativeProviders:      harnesses.Providers,
		UsageProviders:       harnesses.UsageProviders,
		ProfileLogin: &cli.ProfileLoginOption{
			ID:                 broker.LoginProviderID,
			Name:               broker.LoginProviderName,
			Login:              broker.Login,
			HasSavedConnection: broker.HasSavedConnection,
			Logout:             broker.Logout,
		},
	})
}

// inlineExtensions returns the hidden program extensions wired into PiG.
func inlineExtensions(agentDir string, harnesses *acp.Manager) []extension.InlineExtension {
	return []extension.InlineExtension{
		extension.NamedInlineExtension{
			Name: "model-context", Factory: modelcontext.Extension, Hidden: true,
		},
		extension.NamedInlineExtension{
			Name: "model-author", Factory: modelauthor.Extension, Hidden: true,
		},
		extension.NamedInlineExtension{
			Name: "streaming-rules", Factory: streamingrules.Extension(agentDir), Hidden: true,
		},
		extension.NamedInlineExtension{
			Name: "tool-call-loop-guard", Factory: loopguard.Extension, Hidden: true,
		},
		extension.NamedInlineExtension{
			Name: "context-prune", Factory: contextprune.Extension, Hidden: true,
		},
		extension.NamedInlineExtension{
			Name: "goal", Factory: goalext.Extension, Hidden: true,
		},
		extension.NamedInlineExtension{
			Name: "acp", Factory: harnesses.Extension, Hidden: true,
		},
		extension.NamedInlineExtension{
			Name:    "agent-state",
			Factory: agentstateext.Extension(agentstate.NewPublisher()),
			Hidden:  true,
		},
	}
}

// newHarnesses creates the ACP harness manager, whose processes live until the
// program exits, and the exit hook that stops them before finishSync.
func newHarnesses(finishSync func() error) (*acp.Manager, func() error) {
	ctx, stop := context.WithCancel(context.Background())
	harnesses := acp.NewManager(ctx, coding.DefaultAgentDir(), os.Getenv)
	return harnesses, func() error {
		stop()
		err := harnesses.Close()
		if finishSync != nil {
			err = errors.Join(err, finishSync())
		}
		return err
	}
}
