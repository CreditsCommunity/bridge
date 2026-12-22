package keys

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
)

type layout struct {
	cfg   config.KeysCfg
	files []string
	uid   int
	nodes map[string]int // users known to lookup
	root  string         // holds the key directory
}

func (l *layout) lookup(name string) (int, error) {
	if uid, ok := l.nodes[name]; ok {
		return uid, nil
	}
	return 0, errors.New("unknown user " + strconv.Quote(name))
}

// correct is a layout that passes. NodeDataDir is /usr: a directory that
// exists and belongs to another user.
func correct(t *testing.T) *layout {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "keys")
	mkdir(t, dir, 0o700)
	l := &layout{
		cfg:   config.KeysCfg{Dir: dir, NodeDataDir: "/usr", NodeUser: "node"},
		uid:   os.Getuid(),
		nodes: map[string]int{"node": os.Getuid() + 1},
		root:  root,
	}
	for _, n := range []string{"node.key", "signer.key"} {
		p := filepath.Join(dir, n)
		put(t, p, "test", 0o600)
		l.files = append(l.files, p)
	}
	return l
}

func mkdir(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

func chmod(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func TestIsolationRules(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("needs a non-root user")
	}
	for _, tc := range []struct {
		name string
		want string // rule named in the message; empty: accepted
		mut  func(t *testing.T, l *layout)
	}{
		{"correct", "", func(t *testing.T, l *layout) {}},
		{"root", "uid 0", func(t *testing.T, l *layout) { l.uid = 0 }},
		{"root, insecure", "uid 0", func(t *testing.T, l *layout) { l.uid = 0; l.cfg.InsecureSameUser = true }},
		{"node user", "node_user", func(t *testing.T, l *layout) { l.nodes["node"] = l.uid }},
		{"unknown node user", "node_user", func(t *testing.T, l *layout) { l.cfg.NodeUser = "nobody-here" }},
		{"no node user", "", func(t *testing.T, l *layout) { l.cfg.NodeUser = "" }},
		{"owner of node data", "owner of keys.node_data_dir", func(t *testing.T, l *layout) {
			l.cfg.NodeDataDir = t.TempDir()
		}},
		{"owner of node data through a link", "owner of keys.node_data_dir", func(t *testing.T, l *layout) {
			link := filepath.Join(l.root, "data")
			symlink(t, t.TempDir(), link) // the link's target is ours
			l.cfg.NodeDataDir = link
		}},
		{"node data absent", "node_data_dir", func(t *testing.T, l *layout) {
			l.cfg.NodeDataDir = filepath.Join(l.root, "absent")
		}},
		{"same user allowed", "", func(t *testing.T, l *layout) {
			l.cfg.InsecureSameUser = true
			l.cfg.NodeDataDir = t.TempDir()
			l.nodes["node"] = l.uid
		}},
		{"dir 0750", "mode 0700", func(t *testing.T, l *layout) { chmod(t, l.cfg.Dir, 0o750) }},
		{"dir 0500", "mode 0700", func(t *testing.T, l *layout) {
			chmod(t, l.cfg.Dir, 0o500)
			t.Cleanup(func() { chmod(t, l.cfg.Dir, 0o700) }) // for TempDir's removal
		}},
		{"dir of another uid", "owned by", func(t *testing.T, l *layout) { l.uid = os.Getuid() + 7 }},
		{"dir is a file", "keys.dir", func(t *testing.T, l *layout) { l.cfg.Dir = l.files[0] }},
		{"dir absent", "keys.dir", func(t *testing.T, l *layout) { l.cfg.Dir += "-absent" }},
		{"dir relative", "keys.dir", func(t *testing.T, l *layout) { l.cfg.Dir = "." }},
		{"dir through a link", "", func(t *testing.T, l *layout) {
			link := filepath.Join(l.root, "link")
			symlink(t, l.cfg.Dir, link)
			l.cfg.Dir = link
			l.files = []string{filepath.Join(link, "node.key")}
		}},
		{"dir under node data", "inside keys.node_data_dir", func(t *testing.T, l *layout) {
			l.cfg.InsecureSameUser = true
			l.cfg.NodeDataDir = l.root
		}},
		{"dir is node data", "inside keys.node_data_dir", func(t *testing.T, l *layout) {
			l.cfg.InsecureSameUser = true
			l.cfg.NodeDataDir = l.cfg.Dir
		}},
		{"dir a link into node data", "inside keys.node_data_dir", func(t *testing.T, l *layout) {
			l.cfg.InsecureSameUser = true
			l.cfg.NodeDataDir = t.TempDir()
			real := filepath.Join(l.cfg.NodeDataDir, "k")
			mkdir(t, real, 0o700)
			put(t, filepath.Join(real, "node.key"), "test", 0o600)
			link := filepath.Join(l.root, "link")
			symlink(t, real, link)
			l.cfg.Dir = link
			l.files = []string{filepath.Join(link, "node.key")}
		}},
		{"parent of dir a link into node data", "inside keys.node_data_dir", func(t *testing.T, l *layout) {
			l.cfg.InsecureSameUser = true
			l.cfg.NodeDataDir = t.TempDir()
			mkdir(t, filepath.Join(l.cfg.NodeDataDir, "k"), 0o700)
			link := filepath.Join(l.root, "link")
			symlink(t, l.cfg.NodeDataDir, link)
			l.cfg.Dir = filepath.Join(link, "k")
			l.files = nil
		}},
		{"node data a link above dir", "inside keys.node_data_dir", func(t *testing.T, l *layout) {
			l.cfg.InsecureSameUser = true
			link := filepath.Join(t.TempDir(), "data")
			symlink(t, l.root, link)
			l.cfg.NodeDataDir = link
		}},
		{"key outside", "inside keys.dir", func(t *testing.T, l *layout) {
			p := filepath.Join(l.root, "out.key")
			put(t, p, "test", 0o600)
			l.files = append(l.files, p)
		}},
		{"key in a sibling", "inside keys.dir", func(t *testing.T, l *layout) {
			p := l.cfg.Dir + "2"
			mkdir(t, p, 0o700)
			put(t, filepath.Join(p, "k"), "test", 0o600)
			l.files = append(l.files, filepath.Join(p, "k"))
		}},
		{"key in a subdirectory", "", func(t *testing.T, l *layout) {
			p := filepath.Join(l.cfg.Dir, "sub")
			mkdir(t, p, 0o700)
			put(t, filepath.Join(p, "k"), "test", 0o600)
			l.files = append(l.files, filepath.Join(p, "k"))
		}},
		{"key behind a linked subdirectory", "inside keys.dir", func(t *testing.T, l *layout) {
			out := filepath.Join(l.root, "out")
			mkdir(t, out, 0o700)
			put(t, filepath.Join(out, "k"), "test", 0o600)
			symlink(t, out, filepath.Join(l.cfg.Dir, "sub"))
			l.files = append(l.files, filepath.Join(l.cfg.Dir, "sub", "k"))
		}},
		{"key path with dot-dot through a link", "clean absolute path", func(t *testing.T, l *layout) {
			out := filepath.Join(l.root, "out", "deep")
			mkdir(t, out, 0o700)
			put(t, filepath.Join(l.root, "out", "node.key"), "test", 0o600)
			symlink(t, out, filepath.Join(l.cfg.Dir, "sub"))
			l.files = []string{l.cfg.Dir + "/sub/../node.key"}
		}},
		{"key relative", "clean absolute path", func(t *testing.T, l *layout) { l.files = []string{"node.key"} }},
		{"symlinked key", "symlink", func(t *testing.T, l *layout) {
			p := filepath.Join(l.cfg.Dir, "link.key")
			symlink(t, l.files[0], p)
			l.files = append(l.files, p)
		}},
		{"key 0640", "0077", func(t *testing.T, l *layout) { chmod(t, l.files[1], 0o640) }},
		{"key absent", "key file", func(t *testing.T, l *layout) { l.files = append(l.files, l.files[0]+"x") }},
		{"key is a directory", "regular file", func(t *testing.T, l *layout) {
			p := filepath.Join(l.cfg.Dir, "sub")
			mkdir(t, p, 0o700)
			l.files = append(l.files, p)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := correct(t)
			tc.mut(t, l)
			err := CheckIsolation(l.cfg, l.files, l.uid, l.lookup)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, ErrNotIsolated) {
				t.Fatalf("got %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not name %q", err, tc.want)
			}
		})
	}
}

// A key file owned by another user cannot be made without root, so the owner
// rule is checked on the function both the loaders and CheckIsolation use.
func TestOpenSecureRefusesOtherOwner(t *testing.T) {
	p := filepath.Join(t.TempDir(), "k")
	put(t, p, "test", 0o600)
	_, err := openSecure(p, os.Getuid()+1)
	if !errors.Is(err, ErrInsecureKeyFile) || !strings.Contains(err.Error(), "owned by") {
		t.Fatal(err)
	}
}
