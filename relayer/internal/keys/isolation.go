package keys

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
)

// ErrNotIsolated reports a process or a key layout that the node could reach.
var ErrNotIsolated = errors.New("relayer not isolated")

// CheckIsolation refuses to run unless the process (uid) is neither root nor
// the node's user, keys.dir is a 0700 directory of that uid outside the node's
// data directory, and every key file is a private regular file of that uid
// inside keys.dir. lookup returns the uid of a user name. Directories are
// compared by the files they are, not by their spelling, so symlinks do not
// get round a rule. insecure_same_user skips only the two "node's user" rules.
func CheckIsolation(cfg config.KeysCfg, keyFiles []string, uid int, lookup func(user string) (uid int, err error)) error {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("keys: %w: "+format, append([]any{ErrNotIsolated}, a...)...)
	}
	if uid == 0 {
		return refuse("the process runs as root (uid 0)")
	}
	if !cfg.InsecureSameUser && cfg.NodeUser != "" {
		node, err := lookup(cfg.NodeUser)
		if err != nil {
			return refuse("cannot look up keys.node_user: %w", err)
		}
		if node == uid {
			return refuse("the process runs as keys.node_user %q (uid %d)", cfg.NodeUser, uid)
		}
	}

	if !filepath.IsAbs(cfg.NodeDataDir) {
		return refuse("keys.node_data_dir must be an absolute path")
	}
	data, err := os.Stat(cfg.NodeDataDir)
	if err != nil {
		return refuse("cannot check keys.node_data_dir: %w", err)
	}
	if !data.IsDir() {
		return refuse("keys.node_data_dir %s is not a directory", cfg.NodeDataDir)
	}
	if !cfg.InsecureSameUser {
		if owner, ok := ownerUID(data); !ok || owner == uid {
			return refuse("the process runs as the owner of keys.node_data_dir (uid %d)", uid)
		}
	}

	if !filepath.IsAbs(cfg.Dir) {
		return refuse("keys.dir must be an absolute path")
	}
	realDir, err := filepath.EvalSymlinks(cfg.Dir)
	if err != nil {
		return refuse("cannot check keys.dir: %w", err)
	}
	dir, err := os.Stat(realDir)
	if err != nil {
		return refuse("cannot check keys.dir: %w", err)
	}
	if !dir.IsDir() || dir.Mode().Perm() != 0o700 {
		return refuse("keys.dir %s must be a directory of mode 0700, found %s", cfg.Dir, dir.Mode())
	}
	if owner, ok := ownerUID(dir); !ok || owner != uid {
		return refuse("keys.dir %s must be owned by uid %d, is owned by uid %d", cfg.Dir, uid, owner)
	}
	if inside, err := under(realDir, data); err != nil {
		return refuse("cannot check keys.dir: %w", err)
	} else if inside {
		return refuse("keys.dir %s is inside keys.node_data_dir %s", cfg.Dir, cfg.NodeDataDir)
	}

	for _, path := range keyFiles {
		// A ".." after a symlink means something else to the kernel than
		// to filepath, so only clean paths are accepted.
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return refuse("key file %q must be a clean absolute path", path)
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err != nil {
			return refuse("cannot check key file: %w", err)
		}
		if inside, err := under(parent, dir); err != nil {
			return refuse("cannot check key file: %w", err)
		} else if !inside {
			return refuse("key file %s is not inside keys.dir", path)
		}
		f, err := openSecure(path, uid)
		if err != nil {
			return refuse("%w", err)
		}
		f.Close()
	}
	return nil
}

// under reports whether the resolved directory p is dir or lies under it.
func under(p string, dir fs.FileInfo) (bool, error) {
	for {
		info, err := os.Stat(p)
		if err != nil {
			return false, err
		}
		if os.SameFile(info, dir) {
			return true, nil
		}
		up := filepath.Dir(p)
		if up == p {
			return false, nil
		}
		p = up
	}
}
