// Command relayer-tui is the relayer's operator interface in a terminal. It is a client of the control socket, as
// relayer ctl: the same configuration, the same user, the same secret file. It holds no key and adds no operation.
//
// It is a module of its own, so that nothing of it is linked into the relayer, whose build hash Registry admits.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/links"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

const defaultConfig = "/etc/credits-relayer/config.toml"

// link dials when asked, so that the interface also starts, and goes on, while the relayer is down.
type link struct {
	socket, secret string
	mu             sync.Mutex
	c              *control.Client
}

func (l *link) client() (*control.Client, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.c != nil {
		return l.c, nil
	}
	c, err := control.Dial(l.socket, l.secret)
	if err != nil {
		return nil, err
	}
	l.c = c
	return c, nil
}

// over runs f on the client; after a failure the secret is read again at the next call.
func over[T any](l *link, f func(*control.Client) (T, error)) (out T, err error) {
	c, err := l.client()
	if err != nil {
		return out, err
	}
	if out, err = f(c); err != nil {
		l.mu.Lock()
		l.c = nil
		l.mu.Unlock()
	}
	return out, err
}

func (l *link) Status(ctx context.Context) (control.Status, error) {
	return over(l, func(c *control.Client) (control.Status, error) { return c.Status(ctx) })
}

func (l *link) Pending(ctx context.Context) (control.Pending, error) {
	return over(l, func(c *control.Client) (control.Pending, error) { return c.Pending(ctx) })
}

func (l *link) Alignment(ctx context.Context) ([]loops.Alignment, error) {
	return over(l, func(c *control.Client) ([]loops.Alignment, error) { return c.Alignment(ctx) })
}

func (l *link) Incidents(ctx context.Context) ([]loops.Incident, error) {
	return over(l, func(c *control.Client) ([]loops.Incident, error) { return c.Incidents(ctx) })
}

func (l *link) Links(ctx context.Context, target string) (links.Report, error) {
	return over(l, func(c *control.Client) (links.Report, error) { return c.Links(ctx, target) })
}

func (l *link) Prepare(ctx context.Context, op control.Op) (control.Plan, error) {
	return over(l, func(c *control.Client) (control.Plan, error) { return c.Prepare(ctx, op) })
}

func (l *link) Execute(ctx context.Context, id string, sig []byte) (control.Result, error) {
	c, err := l.client()
	if err != nil {
		// nothing was asked of the relayer
		return control.Result{}, notSent{err}
	}
	return c.Execute(ctx, id, sig)
}

func dial(path string) (*link, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Control.Socket == "" {
		return nil, errors.New("control.socket is not set: the relayer serves no commands")
	}
	return &link{socket: cfg.Control.Socket, secret: filepath.Join(cfg.Keys.Dir, control.SecretFile)}, nil
}

func run(args []string) error {
	flags := flag.NewFlagSet("relayer-tui", flag.ContinueOnError)
	path := flags.String("config", defaultConfig, "the relayer's configuration")
	typedDir := flags.String("typed-data-dir", os.TempDir(), "where typed data for the Polygon wallet is written")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	l, err := dial(*path)
	if err != nil {
		return err
	}
	a := newApp(l, options{typedDir: *typedDir, tick: func() tea.Cmd {
		return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} })
	}})
	_, err = tea.NewProgram(a, tea.WithAltScreen()).Run()
	if a.running > 0 {
		fmt.Println("an operation was still running: the relayer runs it to its end. Read the outcome with " +
			"relayer ctl status before sending anything again.")
	}
	return err
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "relayer-tui:", err)
		os.Exit(1)
	}
}
