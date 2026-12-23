package clientjs

import (
	"bytes"
	"os"
	"testing"
)

// CI and the release build the client first and set FERRYBOX_EXPECT_CLIENT,
// so this checks the Go build really embeds it.
func TestPullClient(t *testing.T) {
	b := PullClient()
	if os.Getenv("FERRYBOX_EXPECT_CLIENT") == "" {
		t.Skip("set FERRYBOX_EXPECT_CLIENT=1 after bun run build:pull to check the embed")
	}
	if !bytes.Contains(b, []byte("FBXPULL1")) {
		t.Fatalf("pull/client.cjs is not embedded (%d bytes)", len(b))
	}
}
