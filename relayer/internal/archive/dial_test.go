//go:build amd64 || arm64

package archive

// The executor runs as the relayer's user: the kernel, not the file rules, has to keep it from the unix
// sockets of that user, the operator's control socket among them.

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// TestConfinedDialer is the child of TestChildCannotReachUnixSockets.
func TestConfinedDialer(t *testing.T) {
	a := os.Args
	if len(a) < 4 || a[len(a)-3] != "dial" {
		t.Skip("only as a confined child")
	}
	path, port := a[len(a)-2], a[len(a)-1]
	say := func(what string, err error) { fmt.Printf("%s: %v\n", what, err) }
	dial := func(network, address string) error {
		c, err := net.Dial(network, address)
		if err == nil {
			_ = c.Close()
		}
		return err
	}
	say("unix", dial("unix", path))
	say("unixgram", dial("unixgram", path+".gram"))
	say("abstract", dial("unix", "@relayer-test-"+port))
	_, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	say("socket", err)
	// the JVM makes a connected pair of stream sockets to interrupt blocked reads
	_, err = syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	say("stream pair", err)
	// a datagram socket of a pair could be connected elsewhere
	_, err = syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	say("datagram pair", err)
	say("tcp", dial("tcp", net.JoinHostPort("127.0.0.1", port)))
}

func TestChildCannotReachUnixSockets(t *testing.T) {
	landlockABI(t)
	cfg := standInCfg(t)
	files, err := jarFiles(cfg.ExecutorJar)
	must(t, err)
	work, err := os.MkdirTemp("", "dial")
	must(t, err)
	defer os.RemoveAll(work)
	// even a socket in the child's own directory
	path := filepath.Join(work, "ctl.sock")
	stream, err := net.Listen("unix", path)
	must(t, err)
	defer stream.Close()
	gram, err := net.ListenPacket("unixgram", path+".gram")
	must(t, err)
	defer gram.Close()
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer tcp.Close()
	port := tcp.Addr().(*net.TCPAddr).Port
	abstract, err := net.Listen("unix", "@relayer-test-"+strconv.Itoa(port))
	must(t, err)
	defer abstract.Close()
	for _, l := range []net.Listener{stream, tcp, abstract} {
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				_ = c.Close()
			}
		}()
	}
	out, err := os.Create(filepath.Join(work, "out"))
	must(t, err)
	defer out.Close()
	cmd := exec.Command(filepath.Join(cfg.JDK, "bin", "java"), "-test.run=^TestConfinedDialer$", "-test.v", "--", "dial", path, strconv.Itoa(port))
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = work, []string{}, out, out
	done, _, err := startConfined(cmd, executorConfinement(cfg.JDK, files, work, 1, port))
	must(t, err)
	<-done
	data, err := os.ReadFile(out.Name())
	must(t, err)
	got := string(data)
	for _, what := range []string{"unix", "unixgram", "abstract", "socket", "datagram pair"} {
		if !strings.Contains(got, "\n"+what+": ") || strings.Contains(got, "\n"+what+": <nil>") ||
			!strings.Contains(line(got, what), "permission denied") {
			t.Errorf("%s: %s", what, line(got, what))
		}
	}
	for _, what := range []string{"stream pair", "tcp"} {
		if !strings.Contains(got, "\n"+what+": <nil>") {
			t.Errorf("%s: %s\n%s", what, line(got, what), got)
		}
	}
}

func line(out, what string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, what+": ") {
			return l
		}
	}
	return "(no line)"
}
