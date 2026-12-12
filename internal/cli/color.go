package cli

import (
	"github.com/fatih/color"

	"github.com/meop/gitbin/internal/config"
)

var defaultColorNames = map[string]color.Attribute{
	"black":   color.FgBlack,
	"red":     color.FgRed,
	"green":   color.FgGreen,
	"yellow":  color.FgYellow,
	"blue":    color.FgBlue,
	"magenta": color.FgMagenta,
	"cyan":    color.FgCyan,
	"white":   color.FgWhite,
}

// colorfn returns nil for a disabled or unknown role.
func colorfn(cfg *config.Settings, role string) func(string) string {
	if cfg == nil || cfg.NoColor {
		return nil
	}
	name := ""
	if cfg.Color != nil {
		name = cfg.Color[role]
	}
	attr, ok := defaultColorNames[name]
	if !ok {
		return nil
	}
	fn := color.New(attr).SprintFunc()
	return func(s string) string { return fn(s) }
}
