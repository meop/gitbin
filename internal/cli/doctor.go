package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/gh"
	"github.com/meop/gitbin/internal/gitlab"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/gitbin/internal/token"
	"github.com/meop/golie/doctor"
	"github.com/meop/golie/ui"
	"github.com/meop/golie/vendored"
)

func newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "doctor",
		Aliases: []string{"do", "doc"},
		Short:   "Check system health and configuration",
		Args:    cobra.NoArgs,
		RunE:    runDoctor,
	}
}

func runDoctor(cmd *cobra.Command, args []string) error {
	// doctor must inspect configuration even when things are broken, so it skips initCommand, which fails fast and locks.
	cfg, err := config.LoadSettings()
	if err != nil {
		ui.Fail("could not load settings: %v", err)
		return errSilent
	}

	ui.SetColorResolver(func(role string) func(string) string { return colorfn(cfg, role) })
	pass, warn, fail := doctor.Pass, doctor.Warn, doctor.Fail
	doctor.Start("gitbin")

	if err := config.CheckLock(); err != nil {
		warn("lock", err.Error())
	} else {
		pass("lock", "no concurrent process detected")
	}

	for _, h := range []struct {
		host, prov string
		user       func(context.Context, string, string) (string, error)
	}{
		{"github.com", provider.GitHub, gh.New().User},
		{"gitlab.com", provider.GitLab, gitlab.New().User},
	} {
		tok, src := token.Lookup(h.host, h.prov)
		switch {
		case tok != "":
			if login, err := h.user(cmd.Context(), h.host, tok); err != nil {
				fail(h.host, fmt.Sprintf("the token from %s: %v", src, err))
			} else {
				pass(h.host, fmt.Sprintf("logged in as %s — the token from %s", login, src))
			}
		case h.host == "github.com":
			warn(h.host, "no token, so requests are anonymous and limited; `gitbin auth login` keeps one")
		}
	}
	if dir, r, err := wedgeRelease(); err != nil {
		fail(vendored.Label("wedge"), err.Error())
	} else {
		doctor.Vendored("wedge", r, dir, "gitbin pull")
	}

	gitbinDir, err := store.Dir()
	if err != nil {
		ui.Fail("could not determine gitbin directory: %v", err)
		return errSilent
	}

	manifestPath := filepath.Join(gitbinDir, "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if os.IsNotExist(err) {
		warn("manifest.json", "not present — "+manifestPath)
	} else if err != nil {
		fail("manifest.json", err.Error())
	} else {
		var v any
		if jsonErr := json.Unmarshal(data, &v); jsonErr != nil {
			fail("manifest.json", "invalid JSON")
		} else {
			pass("manifest.json", "present — "+manifestPath)
		}
	}

	configPath := filepath.Join(gitbinDir, "config.toml")
	data, err = os.ReadFile(configPath)
	if os.IsNotExist(err) {
		warn("config.toml", "not present (using defaults) — "+configPath)
	} else if err != nil {
		fail("config.toml", err.Error())
	} else {
		var v map[string]any
		if tomlErr := toml.Unmarshal(data, &v); tomlErr != nil {
			fail("config.toml", "invalid TOML")
		} else {
			pass("config.toml", "present — "+configPath)
		}
	}

	for _, source := range cfg.Sources() {
		if v, dir, err := config.RegistryVersion(source); err != nil {
			fail(config.RegistryLabel(source), err.Error())
		} else if v == "" {
			warn(config.RegistryLabel(source), "not present — `gitbin pull` installs it")
		} else {
			pass(config.RegistryLabel(source), doctor.Present(v, dir))
		}
	}

	reg, regErr := config.LoadRegistry()
	if regErr != nil {
		fail("registry", regErr.Error())
	} else {
		pass("registry", fmt.Sprintf("%d packages, %d hosts", len(reg.Pkgs), len(reg.Hosts)))
		for _, host := range slices.Sorted(maps.Keys(reg.Conflicts)) {
			fail("registry", reg.Conflicts[host].Error())
		}
	}

	manifest, manifestErr := config.LoadManifest()
	pkgsDir, pkgsErr := store.ExtractsDir()
	binDir, binDirErr := store.BinDir()

	if manifestErr == nil && manifest != nil && pkgsErr == nil {
		var staleExtracts, missingShims, missingFonts []string
		for key, pkg := range manifest.Extracts {
			if _, serr := os.Stat(filepath.Join(pkgsDir, key)); os.IsNotExist(serr) {
				staleExtracts = append(staleExtracts, key)
			}
			if binDirErr == nil {
				for shimName := range pkg.AllBins() {
					if _, serr := os.Lstat(filepath.Join(binDir, shimName)); os.IsNotExist(serr) {
						missingShims = append(missingShims, shimName)
					}
				}
			}
		}
		if fontsDir, ferr := userFontDir(); ferr == nil {
			for key, pkg := range manifest.Extracts {
				for fontName, fontPath := range pkg.AllFonts() {
					if !fontInstalled(fontPath, fontsDir) {
						missingFonts = append(missingFonts, key+"/"+fontName)
					}
				}
			}
		}
		if len(staleExtracts) == 0 && len(missingShims) == 0 && len(missingFonts) == 0 {
			pass("installed packages", fmt.Sprintf("%d installed", len(manifest.Extracts)))
		} else {
			for _, key := range staleExtracts {
				warn("installed packages", key+" — extract dir missing")
			}
			for _, shimName := range missingShims {
				warn("installed packages", shimName+" — shim missing")
			}
			for _, name := range missingFonts {
				warn("installed packages", name+" — font missing")
			}
		}
	}

	if binDirErr == nil {
		if slices.Contains(filepath.SplitList(os.Getenv("PATH")), binDir) {
			pass("PATH", binDir+" is on PATH")
		} else {
			fail("PATH", binDir+" is not on PATH — shims won't be found")
		}
	}

	if releaseDir, err := store.ReleaseBaseDir(); err == nil {
		pass("cache", doctor.Size(releaseDir)+" — "+releaseDir)
	}

	return nil
}
