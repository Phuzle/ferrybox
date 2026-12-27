package notifier

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// ShowRoute asks the dashboard's open tabs to show a page (internal/notify).
const ShowRoute = "/v1/tabs/show"

// Ask is the body of POST ShowRoute.
type Ask struct {
	// Path is the page, with its query.
	Path string `json:"path"`
	// Stay takes any tab, as it is: the dashboard was asked for, not a page.
	Stay bool `json:"stay,omitempty"`
}

// Tab is its answer: the address of the tab that shows the page, "" when no
// tab does.
type Tab struct {
	URL string `json:"url"`
}

// askFor bounds the question. The daemon gives the tabs less.
const askFor = 2 * time.Second

// ask is what the app in exe does on a click: it asks the daemon of its
// workspace for a tab that shows page. "" means: open a new one.
func ask(exe, page string, stay bool) string {
	u, err := url.Parse(page)
	if err != nil || !InBundle(exe) || !DashboardURL(page) {
		return ""
	}
	// <workspace>/Notifier/<name>.app/Contents/MacOS/ferrybox
	workspace := exe
	for range 5 {
		workspace = filepath.Dir(workspace)
	}
	ctx, cancel := context.WithTimeout(context.Background(), askFor)
	defer cancel()
	path := u.RequestURI()
	var tab Tab
	c := api.NewSocketClient(filepath.Join(workspace, "ferrybox.sock"))
	if err := c.Do(ctx, http.MethodPost, ShowRoute, Ask{Path: path, Stay: stay}, &tab); err != nil || !DashboardURL(tab.URL) {
		return ""
	}
	return tab.URL
}
