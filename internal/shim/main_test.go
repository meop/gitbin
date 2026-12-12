package shim

import (
	"os"
	"testing"

	"github.com/meop/gitbin/internal/faketool"
)

// TestMain lets the test binary stand in for a fake executable on windows.
func TestMain(m *testing.M) {
	faketool.Main()
	os.Exit(m.Run())
}
