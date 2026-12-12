package cli

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/store"
)

type ctxKey struct{}

func cmdWithContext() *cobra.Command {
	cmd := &cobra.Command{}
	ctx := context.WithValue(context.Background(), ctxKey{}, true)
	cmd.SetContext(ctx)
	return cmd
}

// An already-expired context fails a fetch without touching the network.
func cmdWithExpiredContext() *cobra.Command {
	cmd := &cobra.Command{}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now())
	cancel()
	cmd.SetContext(ctx)
	return cmd
}

// writeFakeShim stamps what shim.IsShim looks for.
func writeFakeShim(t *testing.T, path string) {
	t.Helper()
	extracts, err := store.ExtractsDir()
	if err != nil {
		t.Fatal(err)
	}
	body := stampedBody(filepath.Join(extracts, "pkg", "1.0", "bin"))
	if err := os.WriteFile(path, body, 0755); err != nil {
		t.Fatal(err)
	}
}

func stampedBody(target string) []byte {
	n := make([]byte, 4)
	binary.LittleEndian.PutUint32(n, uint32(len(target)))
	return append(append([]byte("a wedge template"+target), n...), "SHIM"...)
}

// A test running a command's RunE directly has to hand ui the flags itself.
func setYes(v bool) {
	yes = v
	ui.SetAssumeYes(v)
}

func setDryRun(v bool) {
	dryRun = v
	ui.SetPreview(v)
}
