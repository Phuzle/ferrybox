package web

import (
	"io/fs"
	"os"
	"testing"
)

// CI's web job builds the dashboard first and sets FERRYBOX_EXPECT_DASHBOARD,
// so this checks the Go build really embeds it.
func TestApp(t *testing.T) {
	app := App()
	if os.Getenv("FERRYBOX_EXPECT_DASHBOARD") == "" {
		t.Skip("set FERRYBOX_EXPECT_DASHBOARD=1 after bun run build to check the embed")
	}
	if app == nil {
		t.Fatal("dist/app is not embedded")
	}
	index, err := fs.ReadFile(app, "index.html")
	if err != nil || len(index) == 0 {
		t.Fatalf("index.html: %v", err)
	}
	if assets, err := fs.ReadDir(app, "assets"); err != nil || len(assets) == 0 {
		t.Fatalf("assets: %v %d", err, len(assets))
	}
}
