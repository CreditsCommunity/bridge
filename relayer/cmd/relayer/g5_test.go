package main

// Review gate G5, M-2: genesis-sign does not sign a second, different genesis after the store was lost.

import (
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	byHand       = "-sign-without-own-url"
	genesisAsked = "genesis/own-url-unchecked"
)

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	must(t, filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), data, 0o644)
	}))
}

// signedFounder is one that signed the genesis; other gives the arguments of a different one (another t0).
func signedFounder(t *testing.T) (w *sim.World, r *rig, same, other []string) {
	t.Helper()
	w = activated(t, 3, []int{0, 1, 2})
	r = newRig(t, w, 0)
	t0 := w.NowMs() / 3_600_000 * 3_600_000
	same = append(genesisArgs(w), "-yes", "-t0", strconv.FormatInt(t0, 10))
	other = append(genesisArgs(w), "-yes", "-t0", strconv.FormatInt(t0-3_600_000, 10))
	_, err := r.run("genesis-sign", same...)
	must(t, err)
	return w, r, same, other
}

func (r *rig) published(t *testing.T) (publish.CertFile, bool) {
	t.Helper()
	p, err := publish.New(r.cfg.Publish.Dir, r.w.ChainID(), r.w.Bridge())
	must(t, err)
	f, ok, err := p.GetCert(cert.Genesis, "0")
	must(t, err)
	return f, ok
}

func refused(t *testing.T, r *rig, args []string, words ...string) {
	t.Helper()
	_, err := r.run("genesis-sign", args...)
	if err == nil {
		t.Fatal("signed")
	}
	for _, w := range words {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("%v: no %q", err, w)
		}
	}
}

func TestGenesisSignRefusesAnotherThanThePublishDirHolds(t *testing.T) {
	t.Parallel()
	_, r, _, other := signedFounder(t)
	before, _ := r.published(t)
	must(t, os.Remove(r.cfg.Store.Path))
	refused(t, r, other, "publish.dir", "another genesis")
	refused(t, r, append(other, byHand), "publish.dir", "another genesis")
	if after, _ := r.published(t); after != before {
		t.Fatal("the published genesis changed")
	}
}

func TestGenesisSignAsksTheOwnURLAfterALoss(t *testing.T) {
	t.Parallel()
	for name, recreate := range map[string]func(*testing.T, *rig){
		"by genesis-sign": func(*testing.T, *rig) {},
		"by bond": func(t *testing.T, r *rig) {
			r.run("bond", r.bondArgs(1)...) // what it answers is another matter: it made the store
			if _, err := os.Stat(r.cfg.Store.Path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, r, same, other := signedFounder(t)
			// the server's copy outlives this machine's files
			kept := t.TempDir()
			copyTree(t, r.cfg.Publish.Dir, kept)
			r.cfg.Publish.PublicURL = serve(t, kept)
			must(t, os.Remove(r.cfg.Store.Path))
			must(t, os.RemoveAll(r.cfg.Publish.Dir))
			recreate(t, r)
			refused(t, r, other, "public URL", "another genesis")
			// the mark stays: the second run is asked too, and by hand does not go round another hash
			refused(t, r, append(other, byHand), "public URL", "another genesis")
			if _, ok := r.published(t); ok {
				t.Fatal("published")
			}
			_, err := r.run("genesis-sign", same...)
			must(t, err)
		})
	}
}

func TestGenesisSignWithTheOwnURLUnreadable(t *testing.T) {
	t.Parallel()
	w := activated(t, 3, []int{0, 1, 2})
	for name, spoil := range map[string]func(*rig){
		"not answering": func(r *rig) {
			srv := httptest.NewServer(nil)
			srv.Close()
			r.cfg.Publish.PublicURL = srv.URL
		},
		"not set":     func(r *rig) { r.cfg.Publish.PublicURL = "" },
		"unreachable": func(r *rig) { r.cfg.Relayer.OwnURLUnreachable = true },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, w, 0)
			spoil(r)
			args := append(genesisArgs(w), "-yes", "-t0", thisHour(w))
			refused(t, r, args, "public URL", byHand, "second, different genesis")
			if _, ok := r.published(t); ok {
				t.Fatal("published")
			}
			out, err := r.run("genesis-sign", append(args, byHand)...)
			must(t, err)
			if _, ok := r.published(t); !ok || !strings.Contains(out, "second, different genesis") {
				t.Fatal(out)
			}
		})
	}
}

// A store that was there before is asked nothing: founders run the relayer before the genesis.
func TestGenesisSignOfAnOrdinaryStoreAsksNothing(t *testing.T) {
	t.Parallel()
	w := activated(t, 3, []int{0, 1, 2})
	r := newRig(t, w, 0)
	r.run("bond", r.bondArgs(1)...)
	s, err := r.op.open(r.cfg)
	must(t, err)
	must(t, s.store.SetFlag(genesisAsked, false)) // as `relayer run` leaves it
	must(t, s.store.Close())
	r.cfg.Publish.PublicURL = ""
	// the mark store-lost asks all the same
	lost := func(on bool) {
		s, err := r.op.open(r.cfg)
		must(t, err)
		must(t, s.store.SetFlag(store.FlagStoreLost, on))
		must(t, s.store.Close())
	}
	lost(true)
	refused(t, r, append(genesisArgs(w), "-yes", "-t0", thisHour(w)), "public URL", byHand)
	lost(false)
	_, err = r.run("genesis-sign", append(genesisArgs(w), "-yes", "-t0", thisHour(w))...)
	must(t, err)
}

// A signed genesis takes the mark of a new store away.
func TestSignedGenesisClearsTheMarkOfANewStore(t *testing.T) {
	t.Parallel()
	_, r, same, _ := signedFounder(t)
	r.cfg.Publish.PublicURL = ""
	_, err := r.run("genesis-sign", same...)
	must(t, err)
}
