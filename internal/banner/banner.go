// Package banner prints hytte's startup banner.
package banner

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"hyttechat.com/hytte/internal/server"
)

var cabin = []string{
	`       (`,
	`        )`,
	`     __|_|___`,
	`    /        \`,
	`   /__________\`,
	`    | []  _  |`,
	`    |____| |_|`,
}

var logo = []string{
	` _           _   _`,
	`| |__  _   _| |_| |_ ___`,
	`| '_ \| | | | __| __/ _ \`,
	`| | | | |_| | |_| ||  __/`,
	`|_| |_|\__, |\__|\__\___|`,
	`       |___/`,
	``,
}

const (
	ansiAmber = "\033[38;5;214m"
	ansiBrown = "\033[38;5;137m"
	ansiDim   = "\033[2m"
	ansiReset = "\033[0m"
)

// Art draws the cabin next to the hytte logo, with version and tagline.
func Art(w io.Writer, version string) {
	color := colorEnabled(w)
	paint := func(code, s string) string {
		if !color || s == "" {
			return s
		}
		return code + s + ansiReset
	}
	logo := append([]string(nil), logo...)
	logo[len(logo)-1] = paint(ansiDim, "a warm little cabin for your team · "+version)
	fmt.Fprintln(w)
	for i, c := range cabin {
		fmt.Fprintf(w, "%s%s%s\n", paint(ansiBrown, c), strings.Repeat(" ", 19-len(c)), paint(ansiAmber, logo[i]))
	}
}

// Print prints the art and a summary of the active settings.
func Print(w io.Writer, version string, cfg server.Config) {
	color := colorEnabled(w)
	Art(w, version)
	fmt.Fprintln(w)

	onOff := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	tlsMode := "off"
	switch {
	case cfg.LetsEncrypt:
		tlsMode = "Let's Encrypt (" + strings.Join(cfg.LEDomains, ", ") + ")"
		if cfg.LEStaging {
			tlsMode += " [staging]"
		}
	case cfg.CertFile != "":
		tlsMode = "certificate " + cfg.CertFile
	case cfg.TLS:
		tlsMode = "self-signed"
	}
	db := cfg.DBPath
	if db == "" {
		db = filepath.Join(cfg.DataDir, "hytte.db")
	}
	registration := "set in the admin panel (default invite-only; add users with -u NAME)"
	if cfg.RegistrationFlag {
		registration = "invite-only (locked by -r=false)"
		if cfg.OpenRegistration {
			registration = "open (locked by -r)"
		}
	}

	tunnelMode := onOff(cfg.Tunnel)
	if cfg.TunnelToken != "" {
		tunnelMode = "named Cloudflare tunnel (" + cfg.Domain + ")"
	}
	rows := [][2]string{
		{"Listen", fmt.Sprintf("%s:%d", cfg.Bind, cfg.Port)},
	}
	if cfg.Domain != "" {
		rows = append(rows, [2]string{"Domain", cfg.Domain})
	}
	rows = append(rows,
		[2]string{"TLS", tlsMode},
		[2]string{"Tunnel", tunnelMode},
		[2]string{"Database", db},
		[2]string{"Registration", registration},
		[2]string{"Require MFA", requireMFA(cfg)},
		[2]string{"E2E", "always on (open via https:// or localhost)"},
		[2]string{"Giphy", onOff(cfg.GiphyKey != "")},
	)
	if strings.TrimSpace(cfg.MetricsBind) != "" {
		rows = append(rows, [2]string{"Metrics", fmt.Sprintf("http://%s/metrics", cfg.MetricsBind)})
	}
	if cfg.Huddle.TURNEnable {
		port := cfg.Huddle.TURNPort
		if port <= 0 {
			port = 3478
		}
		rows = append(rows, [2]string{"Huddles", fmt.Sprintf("WebRTC + embedded TURN (port %d UDP/TCP)", port)})
	} else if strings.TrimSpace(cfg.Huddle.TURNURL) != "" {
		rows = append(rows, [2]string{"Huddles", "WebRTC + external TURN"})
	}
	if strings.TrimSpace(cfg.BackupDir) != "" && cfg.BackupInterval > 0 {
		keep := "keep all"
		if cfg.BackupKeep > 0 {
			keep = fmt.Sprintf("keep %d", cfg.BackupKeep)
		}
		rows = append(rows, [2]string{"Backups", fmt.Sprintf("%s (every %s, %s)", cfg.BackupDir, cfg.BackupInterval, keep)})
	}
	for _, r := range rows {
		label := fmt.Sprintf("%-13s", r[0])
		if color {
			label = ansiDim + label + ansiReset
		}
		fmt.Fprintf(w, "  %s %s\n", label, r[1])
	}
	fmt.Fprintln(w)
}

// colorEnabled reports whether w is a terminal and NO_COLOR is unset.
func colorEnabled(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func requireMFA(cfg server.Config) string {
	if !cfg.RequireMFAFlag {
		return "set in the admin panel"
	}
	if cfg.RequireMFA {
		return "on (locked by --require-mfa)"
	}
	return "off (locked by --require-mfa=false)"
}
