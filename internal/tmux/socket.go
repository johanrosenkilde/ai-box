package tmux

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/testguard"
)

// SocketDir is the folder where tmux puts the sockets of named servers
// (`tmux -L`), given the environment of the tmux client.
func SocketDir(env []string) string {
	tmp := "/tmp"
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "TMUX_TMPDIR="); ok && v != "" {
			tmp = v
		}
	}
	return filepath.Join(tmp, fmt.Sprintf("tmux-%d", os.Getuid()))
}

// CheckSocketDir returns an error when the test guard is active and the
// socket folder of the environment is outside the temp folder. That includes
// the default folder, which belongs to the user's real tmux servers.
func CheckSocketDir(env []string) error {
	return testguard.CheckPath("tmux socket folder", SocketDir(env))
}

// SocketPath is the socket of a box's tmux server.
func SocketPath(env []string, boxID string) string {
	return filepath.Join(SocketDir(env), ServerName(boxID))
}

// SweepStaleSockets removes the ai-box-* sockets in dir that no server
// listens on, and returns how many it removed.
func SweepStaleSockets(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "ai-box-") || e.Type()&os.ModeSocket == 0 {
			continue
		}
		path := filepath.Join(dir, e.Name())
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			conn.Close()
			continue
		}
		if os.Remove(path) == nil {
			n++
		}
	}
	return n
}
