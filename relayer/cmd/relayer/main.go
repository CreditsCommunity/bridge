// Command relayer: `relayer run` runs a relayer, `relayer version` says which build it is, and the other commands
// are the operator's setup commands (spec 5.14): `relayer setup` walks through them.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/version"
)

func main() {
	// first: the relayer starts itself as the stage that confines the replay executor
	archive.Stage()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 && os.Args[1] == "ctl" {
		code := ctl(ctx, os.Args[2:], os.Stdin, os.Stdout, os.Stderr, connectControl)
		stop()
		os.Exit(code)
	}
	if err := command(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "relayer:", err)
		os.Exit(1)
	}
}

func command(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	switch name {
	case "run":
		return runCommand(ctx, args[1:], out)
	case "links":
		return linksCommand(ctx, args[1:], out, nodeLinks)
	case "console-token":
		return consoleToken(args[1:], out)
	case "version":
		if len(args) > 1 {
			return fmt.Errorf("version: unexpected argument %q", args[1])
		}
		hash, err := version.Hash()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "tag %s\nversion %s\n", version.Tag, hash)
		return err
	}
	o := &operator{in: in, out: out, now: time.Now, load: loadConfig, connect: connect, version: version.Hash,
		loadSetup: loadSetupConfig, terminal: func() bool { return isTerminal(in) }}
	return o.run(ctx, args)
}
