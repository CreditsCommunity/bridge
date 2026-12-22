// Package keys loads the relayer's private keys and checks that the process
// and its key files are isolated from the Credits node.
//
// Key material is kept inside closures, so that no format verb, JSON encoder or
// log handler can reach it, not even by reflection over a struct that holds a
// key. Errors never quote the content of a key file.
package keys

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"syscall"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"
)

// ErrInsecureKeyFile reports a key file that is not a private regular file of
// the process's user.
var ErrInsecureKeyFile = errors.New("insecure key file")

// maxKeyFile is well above both formats (88 and 64 characters).
const maxKeyFile = 256

// openSecure opens a key file for reading and checks the file it opened, so
// that nothing can change between the check and the read. It does not follow a
// symlink in the last component.
func openSecure(path string, uid int) (*os.File, error) {
	// O_NONBLOCK: opening a FIFO must not hang.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, fmt.Errorf("keys: key file %s: %w: it is a symlink", path, ErrInsecureKeyFile)
	}
	if err != nil {
		return nil, fmt.Errorf("keys: key file: %w", err)
	}
	refuse := func(format string, a ...any) (*os.File, error) {
		f.Close()
		return nil, fmt.Errorf("keys: key file %s: %w: "+format, append([]any{path, ErrInsecureKeyFile}, a...)...)
	}
	info, err := f.Stat()
	if err != nil {
		return refuse("%v", err)
	}
	if !info.Mode().IsRegular() {
		return refuse("it is not a regular file")
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return refuse("mode %04o gives access to group or others (perm & 0077 must be 0)", perm)
	}
	if owner, ok := ownerUID(info); !ok || owner != uid {
		return refuse("it is owned by uid %d, not %d", owner, uid)
	}
	return f, nil
}

func ownerUID(info fs.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, false
	}
	return int(st.Uid), true
}

// readKey returns the content of a key file without surrounding white space.
func readKey(path string) ([]byte, error) {
	f, err := openSecure(path, os.Getuid())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxKeyFile+1))
	if err != nil {
		return nil, fmt.Errorf("keys: key file: %w", err)
	}
	if len(b) > maxKeyFile {
		return nil, fmt.Errorf("keys: key file %s: too long", path)
	}
	return bytes.TrimSpace(b), nil
}

// NodeKey is the node wallet's ed25519 key. Printing it shows the public key.
type NodeKey struct {
	public [32]byte
	sign   func([]byte) []byte
}

// LoadNodeKey reads a key in the format of the node's NodePrivate.txt: the
// base58 of the 64-byte ed25519 secret (seed, then public key).
func LoadNodeKey(path string) (*NodeKey, error) {
	text, err := readKey(path)
	if err != nil {
		return nil, err
	}
	defer clear(text)
	// The decoder's error would quote a character of the key.
	bad := fmt.Errorf("keys: key file %s: not a base58 ed25519 secret key of 64 bytes", path)
	raw, err := base58.Decode(string(text))
	if err != nil {
		return nil, bad
	}
	defer clear(raw)
	if len(raw) != ed25519.PrivateKeySize {
		return nil, bad
	}
	priv := ed25519.NewKeyFromSeed(raw[:ed25519.SeedSize])
	if !bytes.Equal(priv, raw) {
		return nil, fmt.Errorf("keys: key file %s: the public half does not match the seed", path)
	}
	k := &NodeKey{sign: func(msg []byte) []byte { return ed25519.Sign(priv, msg) }}
	copy(k.public[:], priv[ed25519.SeedSize:])
	return k, nil
}

// Public returns the public key.
func (k *NodeKey) Public() [32]byte { return k.public }

// Sign returns the 64-byte ed25519 signature of msg.
func (k *NodeKey) Sign(msg []byte) []byte { return k.sign(msg) }

// The printing methods have value receivers, so that they cover both a key and
// a pointer to it.

// String implements fmt.Stringer.
func (k NodeKey) String() string { return "NodeKey(" + base58.Encode(k.public[:]) + ")" }

// Format implements fmt.Formatter: every verb prints the redacted form.
func (k NodeKey) Format(s fmt.State, _ rune) { io.WriteString(s, k.String()) }

// MarshalText implements encoding.TextMarshaler with the redacted form.
func (k NodeKey) MarshalText() ([]byte, error) { return []byte(k.String()), nil }

// MarshalJSON implements json.Marshaler with the redacted form.
func (k NodeKey) MarshalJSON() ([]byte, error) { return json.Marshal(k.String()) }

// ECKey is a secp256k1 key: the Polygon signing key or the submitter key.
// Printing it shows the address. Its file holds the 32-byte secret as 64 hex
// digits.
type ECKey struct {
	address common.Address
	private func() *ecdsa.PrivateKey
}

func newECKey(priv *ecdsa.PrivateKey) *ECKey {
	return &ECKey{
		address: crypto.PubkeyToAddress(priv.PublicKey),
		private: func() *ecdsa.PrivateKey { return priv },
	}
}

// LoadECKey reads an ECKey file.
func LoadECKey(path string) (*ECKey, error) {
	text, err := readKey(path)
	if err != nil {
		return nil, err
	}
	defer clear(text)
	// The decoders' errors would quote the key.
	bad := fmt.Errorf("keys: key file %s: not a secp256k1 secret key of 64 hex digits", path)
	var raw [32]byte
	defer clear(raw[:])
	if len(text) != hex.EncodedLen(len(raw)) {
		return nil, bad
	}
	if _, err := hex.Decode(raw[:], text); err != nil {
		return nil, bad
	}
	priv, err := crypto.ToECDSA(raw[:])
	if err != nil {
		return nil, bad
	}
	return newECKey(priv), nil
}

// GenerateECKey creates a new key in a new file of mode 0600. It never
// replaces an existing file.
func GenerateECKey(path string) (*ECKey, error) {
	priv, err := crypto.GenerateKey()
	if err != nil {
		return nil, fmt.Errorf("keys: generate: %w", err)
	}
	if err := writeNew(path, priv); err != nil {
		return nil, fmt.Errorf("keys: generate: %w", err)
	}
	return newECKey(priv), nil
}

// writeNew makes the key durable before the caller learns its address.
func writeNew(path string, priv *ecdsa.PrivateKey) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		f.Close()
		if err != nil {
			os.Remove(path)
		}
	}()
	// The umask may have removed bits of the mode.
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	raw := crypto.FromECDSA(priv)
	text := hex.AppendEncode(nil, raw)
	defer clear(raw)
	defer clear(text)
	if _, err := f.Write(append(text, '\n')); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Address returns the key's Ethereum address.
func (k *ECKey) Address() common.Address { return k.address }

var halfN = new(big.Int).Rsh(crypto.S256().Params().N, 1)

// SignDigest returns (r, s, v) with low s and v in {27, 28}.
func (k *ECKey) SignDigest(digest [32]byte) ([65]byte, error) {
	var out [65]byte
	sig, err := crypto.Sign(digest[:], k.private())
	if err != nil {
		return out, fmt.Errorf("keys: sign: %w", err)
	}
	// Both hold for go-ethereum's signers but for a negligible chance of
	// v = 29 or 30, which the contracts would refuse.
	if new(big.Int).SetBytes(sig[32:64]).Cmp(halfN) > 0 || sig[64] > 1 {
		return out, errors.New("keys: sign: signature out of form")
	}
	copy(out[:], sig)
	out[64] += 27
	return out, nil
}

// Private returns the secret key, for the transaction submitter only. The
// returned value has no redaction: never print or encode it.
func (k *ECKey) Private() *ecdsa.PrivateKey { return k.private() }

// String implements fmt.Stringer.
func (k ECKey) String() string { return "ECKey(" + k.address.Hex() + ")" }

// Format implements fmt.Formatter: every verb prints the redacted form.
func (k ECKey) Format(s fmt.State, _ rune) { io.WriteString(s, k.String()) }

// MarshalText implements encoding.TextMarshaler with the redacted form.
func (k ECKey) MarshalText() ([]byte, error) { return []byte(k.String()), nil }

// MarshalJSON implements json.Marshaler with the redacted form.
func (k ECKey) MarshalJSON() ([]byte, error) { return json.Marshal(k.String()) }
