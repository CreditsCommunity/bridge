// Command relayer-e2e sets a test bridge up and runs a suite on it (plan Task 38). It exits 0 only when every scenario
// of the suite passed. Everything is local; it needs the environment run.sh sets.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/e2e/scenarios"
	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
)

func main() {
	// the network suite replays contract histories: this binary is then the stage of the executor, as the relayer is
	archive.Stage()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := command(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "relayer-e2e:", err)
		os.Exit(1)
	}
}

func command(ctx context.Context, args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "live" {
		return liveCommand(ctx, args[1:], out)
	}
	fl := flag.NewFlagSet("relayer-e2e", flag.ContinueOnError)
	mode := fl.String("mode", "harness", "harness or network")
	work := fl.String("work", "", "work directory (new or empty)")
	relayers := fl.Int("relayers", 3, "founders")
	suite := fl.String("suite", "smoke", "smoke|flows|votes|epoch|release|faults|faults-chain|recovery|operator|load|attacks*|stress-*|network*")
	report := fl.String("json", "", "report file")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *work == "" || *report == "" || fl.NArg() != 0 {
		return errors.New("usage: relayer-e2e -mode harness -work DIR -relayers N -suite smoke -json FILE")
	}
	if _, err := scenarios.Suite(*suite, nil); err != nil {
		return err
	}
	// the first scenario is the setup itself, so that its failure is in the report too
	var env *harness.Env
	defer func() {
		if env != nil {
			env.Close()
		}
	}()
	// a run with readers that runs short of memory is ended by the harness (harness/machine.go)
	ctx, abort := context.WithCancelCause(ctx)
	defer abort(nil)
	ctx = harness.WithAbort(ctx, abort)
	setup := scenarios.Scenario{Name: "setup", Run: func(ctx context.Context) (string, error) {
		var err error
		env, err = harness.Setup(ctx, *work, *mode, *relayers, *suite)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%d founders, ten contracts, vault %s", *relayers, env.Vault), nil
	}}
	r := scenarios.Run(ctx, *suite, []scenarios.Scenario{setup})
	if r.Passed {
		list, err := scenarios.Suite(*suite, env)
		if err != nil {
			return err
		}
		rest := scenarios.Run(ctx, *suite, list)
		r.Passed, r.Scenarios = rest.Passed, append(r.Scenarios, rest.Scenarios...)
	}
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		r.Passed = false
		r.Scenarios = append(r.Scenarios, scenarios.Result{Name: "machine", Details: cause.Error()})
	}
	if env != nil {
		env.Conclude()
		r.Facts = env.Facts
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if _, err := out.Write(data); err != nil {
		return err
	}
	if err := os.WriteFile(*report, data, 0o644); err != nil {
		return err
	}
	if !r.Passed {
		return errors.New("not passed")
	}
	return nil
}
