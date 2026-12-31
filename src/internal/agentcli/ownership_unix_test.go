//go:build !windows

package agentcli

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func workRootOwner(t *testing.T, root string) (int, int) {
	t.Helper()
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("work root stat has no ownership info")
	}
	return int(stat.Uid), int(stat.Gid)
}

func TestContainerTaskOwnershipUsesWorkRootOwnerWhenRoot(t *testing.T) {
	root := newTestWorkRoot(t, workRootOptions{})
	wantUID, wantGID := workRootOwner(t, root.Root)

	oldEUID, oldChown := processEUID, chownPath
	t.Cleanup(func() { processEUID, chownPath = oldEUID, oldChown })

	// Non-root: never chowns; relies on host/container user match.
	processEUID = func() int { return 1000 }
	need, uid, gid, err := containerTaskOwnership(root.Root)
	if err != nil || need || uid != 0 || gid != 0 {
		t.Fatalf("non-root ownership = (%v,%d,%d,%v)", need, uid, gid, err)
	}

	// Root: chowns to the work-root directory owner.
	processEUID = func() int { return 0 }
	need, uid, gid, err = containerTaskOwnership(root.Root)
	if err != nil || !need || uid != wantUID || gid != wantGID {
		t.Fatalf("root ownership = (%v,%d,%d,%v), want (%d,%d)", need, uid, gid, err, wantUID, wantGID)
	}

	// Missing work root is an error when root.
	if _, _, _, err := containerTaskOwnership(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing work root should error")
	}
}

func TestContainerIngestChownsCopiedTaskEntriesWhenRoot(t *testing.T) {
	isolateEnv(t)
	rec := &ingestRecorder{}
	server := newIngestServer(t, rec, nil)
	root := newTestWorkRoot(t, workRootOptions{container: true, centerURL: server.URL, localAPIURL: server.URL, servers: []*httptest.Server{server}})
	src, hash := writeSource(t, t.TempDir(), "doc.txt", "doc content")
	req := map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": "own", "summary": "ownership", "tags": []any{"own"}},
		"files": []any{map[string]any{
			"path":            "doc.txt",
			"local_disk_path": src,
			"summary":         "doc",
			"content_hash":    hash,
			"classification":  "L1",
		}},
	}
	wantUID, wantGID := workRootOwner(t, root.Root)

	oldEUID, oldChown := processEUID, chownPath
	t.Cleanup(func() { processEUID, chownPath = oldEUID, oldChown })
	processEUID = func() int { return 0 }
	var mu sync.Mutex
	type chownCall struct {
		path     string
		uid, gid int
	}
	var calls []chownCall
	chownPath = func(path string, uid, gid int) error {
		mu.Lock()
		calls = append(calls, chownCall{path: path, uid: uid, gid: gid})
		mu.Unlock()
		return nil
	}

	res := runAgent(t, "", "ingest", "--work-root", root.Root, "--request", writeRequestFile(t, t.TempDir(), req))
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("root container ingest: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 4 {
		t.Fatalf("chown calls = %d, want 4 (rootDir, taskDir, pidFile, copied file): %+v", len(calls), calls)
	}
	rootDir := filepath.Join(root.Root, ".ingest-tmp")
	var sawRootDir, sawTaskDir, sawPID, sawCopy bool
	for _, call := range calls {
		if call.uid != wantUID || call.gid != wantGID {
			t.Errorf("chown %s to %d:%d, want %d:%d", call.path, call.uid, call.gid, wantUID, wantGID)
		}
		switch {
		case call.path == rootDir:
			sawRootDir = true
		case strings.HasPrefix(call.path, rootDir+string(filepath.Separator)+"task."):
			rest := strings.TrimPrefix(call.path, rootDir+string(filepath.Separator))
			if strings.Contains(rest, string(filepath.Separator)) {
				if strings.HasSuffix(call.path, ".owner-pid") {
					sawPID = true
				} else if strings.HasSuffix(call.path, "0001-doc.txt") {
					sawCopy = true
				}
			} else {
				sawTaskDir = true
			}
		}
	}
	if !sawRootDir || !sawTaskDir || !sawPID || !sawCopy {
		t.Errorf("missing chown targets: root=%v task=%v pid=%v copy=%v calls=%+v", sawRootDir, sawTaskDir, sawPID, sawCopy, calls)
	}
}
