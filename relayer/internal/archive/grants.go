package archive

// What the executor's process may read is decided here and by nothing it could bring along: the JDK, the jar
// with the libraries the pinned release ships beside it, and none of it may reach what the relayer keeps.

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
)

// The executor releases ship these beside contract-executor.jar: the module of the executor's own classes and
// the library on the class path. The manifest also names logback.xml, which they do not ship and java does not
// load as a class path entry: it is not granted.
const coreJar = "contract-executor-core.jar"

var (
	jarLibraries   = []string{"sc-api-support.jar"}
	namedNotNeeded = []string{"logback.xml"}
)

// jarFiles is the jar, the core jar and the libraries, in this order, links followed: regular files directly in the jar's directory. A
// missing one, one that leads elsewhere, or a manifest that asks for something else is an error naming it.
func jarFiles(jar string) ([]string, error) {
	dir, err := filepath.EvalSymlinks(filepath.Dir(jar))
	if err != nil {
		return nil, fmt.Errorf("the directory of replay.executor_jar: %w", err)
	}
	var out []string
	for _, name := range append([]string{filepath.Base(jar), coreJar}, jarLibraries...) {
		p, err := filepath.EvalSymlinks(filepath.Join(dir, name))
		if err != nil && name == coreJar {
			return nil, fmt.Errorf("the executor needs %s beside its jar: start the executor in its module form "+
				"(executor-community-4 and later): %w", name, err)
		}
		if err != nil {
			return nil, fmt.Errorf("the executor needs %s beside its jar: %w", name, err)
		}
		if filepath.Dir(p) != dir {
			return nil, fmt.Errorf("%s leads out of the jar's directory, to %s", name, p)
		}
		if info, err := os.Lstat(p); err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s beside the executor jar is not a regular file", name)
		}
		out = append(out, p)
	}
	needs, err := classPath(out[0])
	if err != nil {
		return nil, err
	}
	for _, e := range needs {
		if !slices.Contains(jarLibraries, e) && !slices.Contains(namedNotNeeded, e) {
			return nil, fmt.Errorf("the manifest of the executor jar asks for %q: only %s are granted (another "+
				"executor release?)", e, strings.Join(jarLibraries, ", "))
		}
	}
	return out, nil
}

// classPath is the Class-Path of the jar's manifest, none for a file that is no zip (java refuses it itself).
func classPath(jar string) ([]string, error) {
	z, err := zip.OpenReader(jar)
	if errors.Is(err, zip.ErrFormat) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("replay.executor_jar: %w", err)
	}
	defer z.Close()
	f, err := z.Open("META-INF/MANIFEST.MF")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("replay.executor_jar: manifest: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<16))
	if err != nil {
		return nil, fmt.Errorf("replay.executor_jar: manifest: %w", err)
	}
	// a long line goes on in lines that start with a space
	text := strings.NewReplacer("\r\n ", "", "\n ", "", "\r\n", "\n").Replace(string(data))
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if entries, ok := strings.CutPrefix(line, "Class-Path:"); ok {
			out = append(out, strings.Fields(entries)...)
		}
	}
	return out, nil
}

// Protected is what the relayer keeps and the executor must have no way to: no grant may be one of these,
// lie in one or contain one. ProtectedPaths gives those of a configuration.
type Protected []config.NamedPath

// ProtectedPaths are the private and the served paths of c.
func ProtectedPaths(c config.Config) Protected { return append(c.PrivatePaths(), c.ServedPaths()...) }

// realPath is path with the links of its existing part followed.
func realPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rest := ""
	for p := abs; ; p = filepath.Dir(p) {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) || p == filepath.Dir(p) {
			return "", err
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
}

func contains(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// check refuses grants that reach the protected paths. Without the key directory nothing is granted: the
// check would say nothing.
func (p Protected) check(grants []string) error {
	if !slices.ContainsFunc(p, func(n config.NamedPath) bool { return n.Name == "keys.dir" && n.Path != "" }) {
		return errors.New("keys.dir is not among the protected paths (WithProtected)")
	}
	for _, kept := range p {
		if kept.Path == "" {
			continue
		}
		q, err := realPath(kept.Path)
		if err != nil {
			return fmt.Errorf("%s: %w", kept.Name, err)
		}
		for _, grant := range grants {
			g, err := realPath(grant)
			if err != nil {
				return fmt.Errorf("%s: %w", grant, err)
			}
			if contains(q, g) || contains(g, q) {
				return fmt.Errorf("the executor may not be granted %s: it reaches %s (%s)", grant, kept.Name, kept.Path)
			}
		}
	}
	return nil
}
