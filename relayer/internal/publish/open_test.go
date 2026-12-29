package publish

// The file of many signatures (spec 9.19, task R3): certs/<Type>/open.json.

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

func openSig(key string) OpenSig { return OpenSig{Key: key, Hash: testH, Sig: testSig} }

func keysOf(l []OpenSig) (out []string) {
	for _, s := range l {
		out = append(out, s.Key)
	}
	return out
}

func TestOpenFileServedAndRead(t *testing.T) {
	p, s := server(t, "")
	must(t, p.PutOpen(cert.Burn, []OpenSig{openSig("1"), openSig("2")}))
	got, err := NewPeers(testChain, testReg, true).Open(context.Background(), s.URL, cert.Burn)
	must(t, err)
	if strings.Join(keysOf(got), ",") != "1,2" || got[0] != openSig("1") {
		t.Fatal(got)
	}
	mine, ok, err := p.GetOpen(cert.Burn)
	must(t, err)
	if !ok || len(mine) != 2 {
		t.Fatal(ok, mine)
	}
}

// At most 256, the newest; and never more than a peer reads.
func TestOpenFileIsBounded(t *testing.T) {
	p := newPub(t)
	var l []OpenSig
	for i := range 300 {
		l = append(l, openSig(strconv.Itoa(i)))
	}
	must(t, p.PutOpen(cert.Burn, l))
	got, _, err := p.GetOpen(cert.Burn)
	must(t, err)
	if len(got) != 256 || got[0].Key != "44" || got[255].Key != "299" {
		t.Fatal(len(got), got[0].Key)
	}
	// long keys: the oldest go until the file is within a peer's limit
	long := base58.Encode(node[:]) + ":"
	l = nil
	for i := range 256 {
		l = append(l, openSig(long+strconv.Itoa(1_000_000_000+i)))
	}
	p2, s := server(t, "")
	must(t, p2.PutOpen(cert.RelayerStatus, l))
	got, err = NewPeers(testChain, testReg, true).Open(context.Background(), s.URL, cert.RelayerStatus)
	must(t, err)
	if len(got) == 0 || len(got) >= 256 || got[len(got)-1] != l[255] {
		t.Fatal(len(got))
	}
}

func TestOpenFileRefusesBadEntries(t *testing.T) {
	p := newPub(t)
	for name, s := range map[string]OpenSig{
		"key":  openSig("../x"),
		"hash": {Key: "1", Hash: "0x11", Sig: testSig},
		"sig":  {Key: "1", Hash: testH, Sig: "0x11"},
	} {
		if err := p.PutOpen(cert.Burn, []OpenSig{s}); err == nil {
			t.Error(name)
		}
	}
}

// A peer's file is not trusted: one bad entry costs only itself; of more than 256 the newest count; a file past a
// peer's limit (300 entries, 2 MB) counts nothing.
func TestPeerOpenFile(t *testing.T) {
	ctx := context.Background()
	entry := func(key string) string { return `{"key":"` + key + `","hash":"` + testH + `","sig":"` + testSig + `"}` }
	serve := func(body string) string {
		return peerServer(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }).URL
	}
	p := NewPeers(testChain, testReg, true)
	bad := []string{entry("x"), `{"key":"2","hash":"0x11","sig":"` + testSig + `"}`,
		`{"key":"3","hash":"` + testH + `","sig":"0x11"}`, `{"key":"4"}`, `7`, `null`,
		`{"key":"5","hash":"` + testH + `","sig":"` + testSig + `","more":1}`}
	got, err := p.Open(ctx, serve(`{"type":"Burn","sigs":[`+strings.Join(append(bad, entry("9")), ",")+`]}`), cert.Burn)
	must(t, err)
	if strings.Join(keysOf(got), ",") != "9" {
		t.Fatal(got)
	}
	var many []string
	for i := range 300 {
		many = append(many, entry(strconv.Itoa(i)))
	}
	got, err = p.Open(ctx, serve(`{"type":"Burn","sigs":[`+strings.Join(many[:280], ",")+`]}`), cert.Burn)
	must(t, err)
	if len(got) != 256 || got[0].Key != "24" {
		t.Fatal(len(got))
	}
	if _, err := p.Open(ctx, serve(`{"type":"Burn","sigs":[`+strings.Join(many, ",")+`]}`), cert.Burn); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	if _, err := p.Open(ctx, serve(`{"type":"Burn","sigs":[`+strings.Repeat(" ", 2<<20)+`]}`), cert.Burn); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	for _, body := range []string{`[]`, `{"sigs":[]}`, `{"type":"Mint","sigs":[]}`, `{"type":"Burn","sigs":[],"x":1}`} {
		if _, err := p.Open(ctx, serve(body), cert.Burn); !errors.Is(err, ErrBadAnswer) {
			t.Error(body, err)
		}
	}
}
