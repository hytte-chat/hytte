// Package update wraps hyttechat.com/hytte/pkg/update with hytte server defaults.
package update

import (
	"context"
	"io"

	pkgupdate "hyttechat.com/hytte/pkg/update"
)

// ReleasePubKeyHex is kept for backward compatibility with existing build
// -ldflags ("-X hyttechat.com/hytte/internal/update.ReleasePubKeyHex=...").
var ReleasePubKeyHex = pkgupdate.ReleasePubKeyHex

type (
	Release = pkgupdate.Release
	Asset   = pkgupdate.Asset
	Client  = pkgupdate.Client
)

func defaultClient() *Client {
	return &Client{
		Repo:       "hytte-chat/hytte",
		BinaryName: "hytte",
		PubKeyHex:  ReleasePubKeyHex,
	}
}

// Check returns the latest release tag if it is newer than current.
// Dev builds ("dev", "dev-...") return ("", nil) so local runs stay quiet.
func Check(ctx context.Context, current string) (string, error) {
	return defaultClient().Check(ctx, current)
}

// Run updates the currently running hytte binary in place and prints progress to out.
func Run(ctx context.Context, current string, out io.Writer) error {
	return defaultClient().Run(ctx, current, out)
}
