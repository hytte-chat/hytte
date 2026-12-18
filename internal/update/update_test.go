package update

import (
	"context"
	"testing"
)

func TestDefaultClientWrapper(t *testing.T) {
	c := defaultClient()
	if c.Repo != "hytte-chat/hytte" || c.BinaryName != "hytte" {
		t.Fatalf("unexpected default client: %+v", c)
	}
	if got, err := Check(context.Background(), "dev"); err != nil || got != "" {
		t.Fatalf("Check(dev) = (%q, %v), want ('', nil)", got, err)
	}
}
