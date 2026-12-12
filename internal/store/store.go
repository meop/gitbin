package store

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/meop/golie/home"
	"github.com/meop/golie/layout"
)

// Dirs is the ~/.gitbin layout, an interface so commands can be tested with a fake filesystem.
type Dirs interface {
	BinDir() (string, error)
	ShimDir() (string, error)
	ExtractsDir() (string, error)
	ExtractDir(key string) (string, error)
	VersionFile(key string) (string, error)
	VersionDir(key, version string) (string, error)
	StageDir(key, version string) (string, error)
	ReleaseDir(source, version string) (string, error)
	ReleaseBaseDir() (string, error)
	RegistryDir(source string) (string, error)
	RegistryBaseDir() (string, error)
}

type LocalDirs struct{}

const testHomeEnv = "GITBIN_TEST_HOME"

func NewLocalDirs() *LocalDirs { return &LocalDirs{} }

func (*LocalDirs) BinDir() (string, error)                { return BinDir() }
func (*LocalDirs) ShimDir() (string, error)               { return ShimDir() }
func (*LocalDirs) ExtractsDir() (string, error)           { return ExtractsDir() }
func (*LocalDirs) ExtractDir(key string) (string, error)  { return ExtractDir(key) }
func (*LocalDirs) VersionFile(key string) (string, error) { return VersionFile(key) }
func (*LocalDirs) VersionDir(key, version string) (string, error) {
	return VersionDir(key, version)
}
func (*LocalDirs) StageDir(key, version string) (string, error) { return StageDir(key, version) }
func (*LocalDirs) ReleaseDir(source, version string) (string, error) {
	return ReleaseDir(source, version)
}
func (*LocalDirs) ReleaseBaseDir() (string, error) { return ReleaseBaseDir() }
func (*LocalDirs) RegistryDir(source string) (string, error) {
	return RegistryDir(source)
}
func (*LocalDirs) RegistryBaseDir() (string, error) { return RegistryBaseDir() }

// UserHomeDir is the user's real home, or an isolated home in tests. A test binary refuses to fall back to the real
// home, so a missed setup fails before it can modify ~/.gitbin or user fonts.
func UserHomeDir() (string, error) { return home.Dir(testHomeEnv) }

// UsingTestHome reports whether filesystem access is redirected to a test home, so OS-specific paths such as
// LOCALAPPDATA can stay under it.
func UsingTestHome() bool { return home.UsingTest(testHomeEnv) }

// Layout is ~/.gitbin as golie lays a state directory out. Only registry/ below is gitbin's own.
func Layout() (layout.Layout, error) {
	home, err := UserHomeDir()
	if err != nil {
		return layout.Layout{}, err
	}
	return layout.Layout{Root: filepath.Join(home, ".gitbin")}, nil
}

// Dir returns the root ~/.gitbin directory path without creating it.
func Dir() (string, error) {
	l, err := Layout()
	return l.Root, err
}

func gitbinSubDir(mkdir bool, elems ...string) (string, error) {
	base, err := Dir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(append([]string{base}, elems...)...)
	if mkdir {
		return dir, os.MkdirAll(dir, 0755)
	}
	return dir, nil
}

// TokenDir holds gitbin's tokens: one owner-only file per host, named for it.
func TokenDir() (string, error) {
	base, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "token"), nil
}

// ConfigPath is the optional config.toml of the user's preferences.
func ConfigPath() (string, error) {
	l, err := Layout()
	return l.ConfigPath(), err
}

// HTTPCacheDir holds the API answers gitbin keeps for its cache_ttl.
func HTTPCacheDir() (string, error) {
	l, err := Layout()
	return l.CacheDir(), err
}

// BinDir holds gitbin itself and its shims: everything meant to be on PATH.
func BinDir() (string, error) {
	l, err := Layout()
	if err != nil {
		return "", err
	}
	return l.BinDir()
}

// VendorDir holds the tools gitbin needs to work. Nothing here is on PATH: it is run by absolute path, so a vendored
// copy and one elsewhere on the system cannot disturb each other.
func VendorDir() (string, error) {
	l, err := Layout()
	if err != nil {
		return "", err
	}
	return l.VendorDir()
}

// ShimDir holds wedge's mallet stamper under vendor.
func ShimDir() (string, error) {
	l, err := Layout()
	if err != nil {
		return "", err
	}
	return l.ShimDir()
}

func ExtractsDir() (string, error) {
	l, err := Layout()
	return l.ExtractsDir(), err
}

// ExtractDir holds every version of key and its version file.
func ExtractDir(key string) (string, error) {
	l, err := Layout()
	return l.ExtractPath(key), err
}

// VersionFile is key's pointer file naming its installed version, which shims are stamped through.
func VersionFile(key string) (string, error) {
	l, err := Layout()
	return l.VersionFilePath(key), err
}

// VersionDir is where one version of key is unpacked.
func VersionDir(key, version string) (string, error) {
	l, err := Layout()
	return l.VersionPath(key, version), err
}

// StageDir is where a version of key is unpacked before it is placed.
func StageDir(key, version string) (string, error) {
	l, err := Layout()
	return l.StagePath(key, version), err
}

func ReleaseBaseDir() (string, error) {
	l, err := Layout()
	return l.DownloadsDir(), err
}

// RegistryBaseDir holds the registry files under registry/<source>/.
func RegistryBaseDir() (string, error) {
	return gitbinSubDir(false, "registry")
}

// SourceToRelPath converts a source ("github.com/owner/repo") to a relative path with the OS separator.
func SourceToRelPath(source string) string { return layout.SourceToRelPath(source) }

// RegistryDir is where source's registry files are kept. It is created.
func RegistryDir(source string) (string, error) {
	base, err := RegistryBaseDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, SourceToRelPath(source))
	return dir, os.MkdirAll(dir, 0755)
}

func ReleaseDir(source, ver string) (string, error) {
	l, err := Layout()
	if err != nil {
		return "", err
	}
	return l.DownloadDir(source, ver)
}

func SourceFromPath(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 3 {
		return ""
	}
	return parts[0] + "/" + parts[1] + "/" + parts[2]
}
