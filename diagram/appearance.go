package diagram

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// commandRunner runs a command and returns its standard output.
type commandRunner func(ctx context.Context, name string, args ...string) (string, error)

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).Output() // #nosec G204 -- fixed appearance probes
	return string(out), err
}

const appearanceProbeTimeout = 2 * time.Second

// DetectAppearance reports whether the host system prefers a light or dark
// appearance. It returns ThemeLight when the preference cannot be read.
func DetectAppearance(ctx context.Context) Theme {
	return detectAppearance(ctx, runtime.GOOS, runCommand, os.Getenv)
}

func detectAppearance(ctx context.Context, goos string, run commandRunner, getenv func(string) string) Theme {
	probe := func(name string, args ...string) (string, bool) {
		pctx, cancel := context.WithTimeout(ctx, appearanceProbeTimeout)
		defer cancel()
		out, err := run(pctx, name, args...)
		if err != nil {
			return "", false
		}
		return strings.TrimSpace(out), true
	}
	switch goos {
	case "darwin":
		// AppleInterfaceStyle is only set ("Dark") in dark mode; reading it
		// fails in light mode.
		if out, ok := probe("defaults", "read", "-g", "AppleInterfaceStyle"); ok && strings.EqualFold(out, "dark") {
			return ThemeDark
		}
		return ThemeLight
	case "windows":
		out, ok := probe("reg", "query", `HKCU\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, "/v", "AppsUseLightTheme")
		if ok && windowsPrefersDark(out) {
			return ThemeDark
		}
		return ThemeLight
	default:
		return detectFreedesktopAppearance(probe, getenv)
	}
}

func windowsPrefersDark(regOutput string) bool {
	for line := range strings.SplitSeq(regOutput, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && strings.EqualFold(fields[0], "AppsUseLightTheme") {
			return fields[2] == "0x0"
		}
	}
	return false
}

func detectFreedesktopAppearance(probe func(string, ...string) (string, bool), getenv func(string) string) Theme {
	// The XDG desktop portal is shared by GNOME, KDE, and most other
	// desktops: color-scheme 1 prefers dark, 2 prefers light, 0 has no
	// preference.
	if out, ok := probe("dbus-send", "--session", "--print-reply=literal", "--reply-timeout=1000",
		"--dest=org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop",
		"org.freedesktop.portal.Settings.Read", "string:org.freedesktop.appearance", "string:color-scheme"); ok {
		switch portalColorScheme(out) {
		case 1:
			return ThemeDark
		case 2:
			return ThemeLight
		}
	}
	if out, ok := probe("gsettings", "get", "org.gnome.desktop.interface", "color-scheme"); ok {
		if strings.Contains(out, "prefer-dark") {
			return ThemeDark
		}
		if strings.Contains(out, "prefer-light") {
			return ThemeLight
		}
	}
	if out, ok := probe("gsettings", "get", "org.gnome.desktop.interface", "gtk-theme"); ok && strings.Contains(strings.ToLower(out), "dark") {
		return ThemeDark
	}
	if strings.Contains(strings.ToLower(getenv("GTK_THEME")), "dark") {
		return ThemeDark
	}
	return ThemeLight
}

// portalColorScheme extracts the uint32 from a dbus-send reply such as
// "variant       variant          uint32 1". It returns 0 when absent.
func portalColorScheme(out string) int {
	fields := strings.Fields(out)
	for i, field := range fields {
		if field == "uint32" && i+1 < len(fields) {
			switch fields[i+1] {
			case "1":
				return 1
			case "2":
				return 2
			}
			return 0
		}
	}
	return 0
}
