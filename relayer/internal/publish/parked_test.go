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

// The index is 4,096 parts, by the first three hex digits of the wallet's key, and a head with the served buckets.
func TestParkedIndexParts(t *testing.T) {
	p := newPub(t)
	k := [32]byte{0: 0xab, 1: 0xcd}
	if got := ParkedPart(k); got != "abc" {
		t.Fatal(got)
	}
	w := base58.Encode(k[:])
	must(t, p.PutParkedPart("abc", map[string][][2]uint64{w: {{3, 7}}}))
	x, ok, err := p.GetParkedPart("abc")
	must(t, err)
	if !ok || !slices.Equal(x.Wallets[w], [][2]uint64{{3, 7}}) {
		t.Fatalf("%+v", x)
	}
	// a part as large as it comes is still read
	big := map[string][][2]uint64{}
	for i := range 30_000 {
		k := [32]byte{0: 0xab, 1: 0xc0, 30: byte(i >> 8), 31: byte(i)}
		big[base58.Encode(k[:])] = [][2]uint64{{1, uint64(i % 256)}}
	}
	must(t, p.PutParkedPart("abc", big))
	x, _, err = p.GetParkedPart("abc")
	must(t, err)
	if len(x.Wallets) != len(big) {
		t.Fatal(len(x.Wallets))
	}
	for _, bad := range []string{"ab", "ABC", "abcd", "../a", "xyz"} {
		if err := p.PutParkedPart(bad, nil); err == nil {
			t.Error(bad, "was written")
		}
	}
	must(t, p.PutParkedHead([][2]uint64{{0, 5}, {7, 7}}))
	h, ok, err := p.GetParkedHead()
	must(t, err)
	if !ok || h.Parts != 4096 || !slices.Equal(h.Buckets, [][2]uint64{{0, 5}, {7, 7}}) {
		t.Fatalf("%+v", h)
	}
}
