package archive

// What the executor's process is granted: the JDK, the jar with the two others the release ships beside it,
// and its working directory. Nothing that a manifest, a link or a configuration mistake adds.

import (
	"archive/zip"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
)

// writeJar writes a jar whose manifest has the Class-Path, folded as jar tools fold long lines.
func writeJar(t *testing.T, path, classPath string) {
	t.Helper()
	f, err := os.Create(path)
	must(t, err)
	z := zip.NewWriter(f)
	m, err := z.Create("META-INF/MANIFEST.MF")
	must(t, err)
	line := "Class-Path: " + classPath
	for len(line) > 20 {
		_, err = m.Write([]byte(line[:20] + "\r\n"))
		must(t, err)
		line = " " + line[20:]
	}
	_, err = m.Write([]byte(line + "\r\n\r\n"))
	must(t, err)
	must(t, z.Close())
	must(t, f.Close())
}

func release(t *testing.T, classPath string) (dir, jar string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	jar = filepath.Join(dir, "contract-executor.jar")
	writeJar(t, jar, classPath)
	for _, name := range []string{"contract-executor-core.jar", "sc-api-support.jar"} {
		must(t, os.WriteFile(filepath.Join(dir, name), []byte("library"), 0o600))
	}
	return dir, jar
}

func TestJarGrantsAreAFixedList(t *testing.T) {
	// the manifest of the community release
	dir, jar := release(t, "sc-api-support.jar logback.xml")
	for _, name := range []string{"logback.xml", "NodePrivate.txt", "settings.properties"} {
		must(t, os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600))
	}
	got, err := jarFiles(jar)
	must(t, err)
	if want := []string{jar, filepath.Join(dir, "contract-executor-core.jar"), filepath.Join(dir, "sc-api-support.jar")}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("granted %v, want %v", got, want)
	}
}

func TestJarWithAnotherNeedIsRefused(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.jar")
	must(t, os.WriteFile(outside, []byte("x"), 0o600))
	cases := map[string]struct {
		classPath, names string
		change           func(t *testing.T, dir, jar string)
	}{
		"Class-Path: .":         {classPath: ".", names: `"."`},
		"a subdirectory entry":  {classPath: "sc-api-support.jar lib/", names: `"lib/"`},
		"a file in a directory": {classPath: "lib/dep.jar", names: `"lib/dep.jar"`},
		"another library":       {classPath: "sc-api-support.jar other.jar", names: `"other.jar"`},
		"a library that is missing": {classPath: "sc-api-support.jar", names: "sc-api-support.jar",
			change: func(t *testing.T, dir, _ string) { must(t, os.Remove(filepath.Join(dir, "sc-api-support.jar"))) }},
		"a symlinked library": {classPath: "sc-api-support.jar", names: "sc-api-support.jar",
			change: func(t *testing.T, dir, _ string) {
				p := filepath.Join(dir, "sc-api-support.jar")
				must(t, os.Remove(p))
				must(t, os.Symlink(outside, p))
			}},
		"a library that is a directory": {classPath: "sc-api-support.jar", names: "sc-api-support.jar",
			change: func(t *testing.T, dir, _ string) {
				p := filepath.Join(dir, "sc-api-support.jar")
				must(t, os.Remove(p))
				must(t, os.Mkdir(p, 0o700))
			}},
		"an executor without its module": {classPath: "sc-api-support.jar",
			names: "start the executor in its module form (executor-community-4 and later)",
			change: func(t *testing.T, dir, _ string) {
				must(t, os.Remove(filepath.Join(dir, "contract-executor-core.jar")))
			}},
		"a symlinked jar": {classPath: "sc-api-support.jar", names: "contract-executor.jar",
			change: func(t *testing.T, _, jar string) {
				must(t, os.Remove(jar))
				must(t, os.Symlink(outside, jar))
			}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir, jar := release(t, c.classPath)
			if c.change != nil {
				c.change(t, dir, jar)
			}
			got, err := jarFiles(jar)
			if err == nil || !strings.Contains(err.Error(), c.names) {
				t.Fatalf("granted %v, error %v, want one naming %s", got, err, c.names)
			}
		})
	}
}

// Whatever is granted may not be inside, contain or be what the relayer keeps, links followed.
func TestExecutorRefusesGrantsThatReachTheRelayersFiles(t *testing.T) {
	cases := map[string]struct {
		names string
		set   func(t *testing.T, cfg *config.ReplayCfg, c *config.Config)
	}{
		"the jar in the key directory": {"keys.dir", func(t *testing.T, cfg *config.ReplayCfg, c *config.Config) {
			c.Keys.Dir = filepath.Dir(cfg.ExecutorJar)
		}},
		"a JDK that contains the key directory": {"keys.dir", func(t *testing.T, cfg *config.ReplayCfg, c *config.Config) {
			c.Keys.Dir = filepath.Join(cfg.JDK, "conf", "keys")
		}},
		"a JDK that links to the key directory": {"keys.dir", func(t *testing.T, cfg *config.ReplayCfg, c *config.Config) {
			link := filepath.Join(t.TempDir(), "jdk")
			must(t, os.Symlink(c.Keys.Dir, link))
			cfg.JDK = link
		}},
		"a JDK that is the publish directory": {"publish.dir", func(t *testing.T, cfg *config.ReplayCfg, c *config.Config) {
			c.Publish.Dir = cfg.JDK
		}},
		"the store in the JDK": {"store.path", func(t *testing.T, cfg *config.ReplayCfg, c *config.Config) {
			c.Store.Path = filepath.Join(cfg.JDK, "store.db")
		}},
		"the control socket in the JDK": {"control.socket", func(t *testing.T, cfg *config.ReplayCfg, c *config.Config) {
			c.Control.Socket = filepath.Join(cfg.JDK, "ctl.sock")
		}},
		"the TLS key in the JDK": {"publish.tls_key", func(t *testing.T, cfg *config.ReplayCfg, c *config.Config) {
			c.Publish.TLSKey = filepath.Join(cfg.JDK, "tls.key")
		}},
		"the console token in the JDK": {"control.console_token_file", func(t *testing.T, cfg *config.ReplayCfg, c *config.Config) {
			c.Control.ConsoleTokenFile = filepath.Join(cfg.JDK, "token")
		}},
		"a working directory among the published files": {"publish.dir", func(t *testing.T, _ *config.ReplayCfg, c *config.Config) {
			t.Setenv("TMPDIR", c.Publish.Dir)
		}},
		"a key directory among the libraries": {"keys.dir", func(t *testing.T, _ *config.ReplayCfg, c *config.Config) {
			c.Keys.Dir = "/usr/lib/locale/relayer/keys"
		}},
		"no key directory given": {"keys.dir", func(t *testing.T, _ *config.ReplayCfg, c *config.Config) {
			c.Keys.Dir = ""
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, files := standInCfg(t), relayerFiles(t)
			tc.set(t, &cfg, &files)
			e, err := start(t, cfg, ProtectedPaths(files))
			if err == nil {
				e.Close()
				t.Fatal("started")
			}
			if !errors.Is(err, ErrExecutor) || !strings.Contains(err.Error(), tc.names) {
				t.Fatalf("%v does not name %s", err, tc.names)
			}
		})
	}
}

// Below Landlock ABI 4 (Linux 6.7) files can be emptied and the network is open: no executor, unless allowed.
func TestBelowLandlock4TheExecutorStartsOnlyIfAllowed(t *testing.T) {
	real := landlockVersion
	defer func() { landlockVersion = real }()
	for _, abi := range []int{0, 1, 3} {
		t.Run(strconv.Itoa(abi), func(t *testing.T) {
			landlockVersion = func() int { return abi }
			e, err := start(t, standInCfg(t), protected(t))
			if err == nil {
				e.Close()
				t.Fatal("started")
			}
			if !strings.Contains(err.Error(), "allow_unconfined") || !strings.Contains(err.Error(), "6.7") {
				t.Fatalf("got %v", err)
			}
			cfg := standInCfg(t)
			cfg.AllowUnconfined = true
			var alarms []string
			e, err = startExecutor(context.Background(), cfg, protected(t), func(name string, _ bool, details string) {
				alarms = append(alarms, name+": "+details)
			}, [32]byte{7}, nil)
			must(t, err)
			e.Close()
			if len(alarms) != 1 || !strings.HasPrefix(alarms[0], AlarmUnconfined) ||
				!strings.Contains(alarms[0], "destroyed") || !strings.Contains(alarms[0], "network is open") {
				t.Errorf("alarms %q", alarms)
			}
		})
	}
}

// A child under the executor's own rules.
func TestChildUnderTheExecutorRules(t *testing.T) {
	landlockABI(t)
	cfg := standInCfg(t)
	key := filepath.Join(relayerFiles(t).Keys.Dir, "node.key")
	must(t, os.WriteFile(key, []byte("secret"), 0o600))
	files, err := jarFiles(cfg.ExecutorJar)
	must(t, err)
	stub, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer stub.Close()
	go func() {
		for {
			c, err := stub.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	stubPort := stub.Addr().(*net.TCPAddr).Port
	work := t.TempDir()
	out, err := os.Create(filepath.Join(work, "out"))
	must(t, err)
	defer out.Close()
	cmd := exec.Command(filepath.Join(cfg.JDK, "bin", "java"), "probe", "reach", key, strconv.Itoa(stubPort))
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = work, []string{"LANG=C"}, out, out
	done, abi, err := startConfined(cmd, executorConfinement(cfg.JDK, files, work, 1, stubPort))
	must(t, err)
	<-done
	data, err := os.ReadFile(out.Name())
	must(t, err)
	got := string(data)
	if strings.Contains(got, "secret") || line(got, "key") != "key: EACCES" {
		t.Errorf("the key: %s", got)
	}
	if line(got, "stub") != "stub: ok" {
		t.Errorf("the stub was not reached: %s", got)
	}
	if abi < 4 {
		t.Logf("Landlock ABI %d: the kernel does not confine TCP, not tested", abi)
		return
	}
	// Landlock rules name ports, not addresses: a connection beyond the loopback is refused because of its
	// port. One to the stub's own port number elsewhere is not stopped by the kernel.
	if line(got, "outside") != "outside: EACCES" {
		t.Errorf("a connection beyond the loopback: %s", got)
	}
}
