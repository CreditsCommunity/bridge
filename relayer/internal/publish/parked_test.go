package publish

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mr-tron/base58"
)

func parkedFile() ParkedFile {
	f := ParkedFile{Bucket: 3, Rows: make([]ParkedRow, 256), Taken: []int{}, Root: testH}
	for i := range f.Rows {
		k := [32]byte{0: 1, 30: byte(i >> 8), 31: byte(i)}
		f.Rows[i] = ParkedRow{Wallet: base58.Encode(k[:]), Amount: "0.020000"}
	}
	return f
}

// The format of a list, which a peer's is held to: 256 rows in the order of the keys, each above nothing and below 1
// csUSDC, and the taken indices; a taken row may be blank.
func TestParkedFileFormat(t *testing.T) {
	p := newPub(t)
	must(t, p.PutParked(parkedFile()))
	got, ok, err := p.GetParked(3)
	must(t, err)
	if !ok || got.Root != testH || len(got.Rows) != 256 {
		t.Fatal(ok, got.Root, len(got.Rows))
	}
	blank := parkedFile()
	blank.Rows[5], blank.Taken = ParkedRow{}, []int{5}
	must(t, p.PutParked(blank))
	for name, bad := range map[string]func(*ParkedFile){
		"255 rows":         func(f *ParkedFile) { f.Rows = f.Rows[:255] },
		"not sorted":       func(f *ParkedFile) { f.Rows[1], f.Rows[2] = f.Rows[2], f.Rows[1] },
		"a key twice":      func(f *ParkedFile) { f.Rows[2] = f.Rows[1] },
		"1 csUSDC":         func(f *ParkedFile) { f.Rows[0].Amount = "1.000000" },
		"nothing":          func(f *ParkedFile) { f.Rows[0].Amount = "0.000000" },
		"not a number":     func(f *ParkedFile) { f.Rows[0].Amount = "1e-3" },
		"not a wallet":     func(f *ParkedFile) { f.Rows[0].Wallet = "x" },
		"blank, not taken": func(f *ParkedFile) { f.Rows[5] = ParkedRow{} },
		"taken twice":      func(f *ParkedFile) { f.Taken = []int{1, 1} },
		"taken beyond":     func(f *ParkedFile) { f.Taken = []int{256} },
		"taken null":       func(f *ParkedFile) { f.Taken = nil },
		"root":             func(f *ParkedFile) { f.Root = "0x12" },
	} {
		f := parkedFile()
		bad(&f)
		if err := p.PutParked(f); err == nil {
			t.Error(name, "was published")
		}
	}
	must(t, p.RemoveParked(3))
	must(t, p.RemoveParked(3))
	if _, ok, _ := p.GetParked(3); ok {
		t.Fatal("not removed")
	}
}

func TestPeerParkedList(t *testing.T) {
	served := parkedFile()
	s := peerServer(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/parked/3.json") && !strings.HasSuffix(r.URL.Path, "/parked/4.json") {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(served)
	})
	peers := NewSelfPeers(testChain, testReg, true).(*Peers)
	got, err := peers.Parked(ctx, s.URL, 3)
	must(t, err)
	if !slices.Equal(got.Rows, served.Rows) {
		t.Fatal(got.Rows[:2])
	}
	if _, err := peers.Parked(ctx, s.URL, 4); !errors.Is(err, ErrBadAnswer) {
		t.Fatal("another bucket was taken", err)
	}
	served.Rows = served.Rows[:10]
	if _, err := peers.Parked(ctx, s.URL, 3); !errors.Is(err, ErrBadAnswer) {
		t.Fatal(err)
	}
}

// The index is one file up to 1 MB, then one file for each first character of the wallets.
func TestParkedIndex(t *testing.T) {
	p := newPub(t)
	small := map[string][][2]uint64{"2abc": {{0, 1}}, "3abc": {{0, 2}, {4, 9}}}
	must(t, p.PutParkedIndex(small))
	x, ok, err := p.GetParkedIndex("")
	must(t, err)
	if !ok || len(x.Wallets) != 2 || len(x.Split) != 0 {
		t.Fatalf("%+v", x)
	}
	big := map[string][][2]uint64{}
	for i := range 30_000 {
		k := [32]byte{0: byte(i % 200), 30: byte(i >> 8), 31: byte(i)}
		big[base58.Encode(k[:])] = [][2]uint64{{uint64(i / 256), uint64(i % 256)}}
	}
	must(t, p.PutParkedIndex(big))
	x, ok, err = p.GetParkedIndex("")
	must(t, err)
	if !ok || len(x.Wallets) != 0 || len(x.Split) < 2 {
		t.Fatalf("%d wallets, split %d", len(x.Wallets), len(x.Split))
	}
	n := 0
	for _, c := range x.Split {
		part, ok, err := p.GetParkedIndex(c)
		must(t, err)
		if !ok {
			t.Fatal("no part", c)
		}
		for w, at := range part.Wallets {
			if w[:1] != c || len(at) != 1 || at[0] != big[w][0] {
				t.Fatal(c, w, at)
			}
			n++
		}
	}
	if n != len(big) {
		t.Fatal(n, "wallets")
	}
}
