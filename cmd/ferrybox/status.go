package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
	"github.com/Phuzle/ferrybox/internal/setup"
)

func runStatus(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("status", stderr)
	wsFlag := fs.String("workspace", "", "workspace folder (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	asJSON := fs.Bool("json", false, "print the daemon's status as JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" status: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	ws, err := daemon.ResolveWorkspace(*wsFlag)
	if err != nil {
		fmt.Fprintf(stderr, prog+" status: %v\n", err)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := api.NewSocketClient(ws.SocketPath()).Status(ctx)
	svc, svcErr := serviceState(ctx, ws)
	if errors.Is(err, api.ErrNotRunning) {
		fmt.Fprintf(stderr, "ferrybox is not running (workspace %s).\n", ws.Dir)
		if svc != nil && svc.Loaded {
			fmt.Fprintf(stderr, "Its %s service %s is %s; see %s and run: "+prog+" doctor\n", svc.Manager, svc.Name, svc.Summary(), ws.LogPath())
		} else {
			fmt.Fprint(stderr, startHint())
		}
		return exitError
	}
	if err != nil {
		fmt.Fprintf(stderr, prog+" status: %v\n", err)
		return exitError
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.Encode(struct {
			api.Status
			Service *setup.State `json:"service,omitempty"`
		}{st, svc})
		return exitOK
	}
	fmt.Fprintf(stdout, "ferrybox %s is running (pid %d, up %s)\n", st.Version, st.PID, time.Duration(st.UptimeSeconds)*time.Second)
	if st.Namespace != "" {
		fmt.Fprintf(stdout, "  namespace  %s\n", st.Namespace)
	}
	fmt.Fprintf(stdout, "  workspace  %s\n", st.Workspace)
	fmt.Fprintf(stdout, "  dashboard  %s\n", dashboardAt(st.DashboardURL, st.HTTPAddr))
	fmt.Fprintf(stdout, "  socket     %s\n", st.Socket)
	var schema []string
	for _, d := range slices.Sorted(maps.Keys(st.Schema)) {
		schema = append(schema, fmt.Sprintf("%s %d", d, st.Schema[d]))
	}
	fmt.Fprintf(stdout, "  database   %s\n", strings.Join(schema, ", "))
	switch {
	case svcErr != nil:
		fmt.Fprintf(stdout, "  service    unknown (%v)\n", svcErr)
	case svc != nil:
		fmt.Fprintf(stdout, "  service    %s %s: %s\n", svc.Manager, svc.Name, svc.Summary())
	}
	if line := selfupdate.Describe(st.Update); line != "" {
		fmt.Fprintf(stdout, "  update     %s\n", line)
	}
	return exitOK
}

// startHint says how to start a daemon that is not running: the setup
// command that would work for this binary (with --allow-group-writable
// when only that gets past the binary check, as doctor suggests), or what
// to fix first when no setup would.
func startHint() string {
	setupCmd, check := serviceSetupAdvice()
	serve := prog + " serve (this terminal)"
	switch {
	case check != nil && check.level == "fail":
		return check.what + "\nFix that, then run: " + prog + " setup --service-only (background service); or start it now with: " + serve + "\n"
	case check != nil:
		return check.what + "\nStart it with: " + setupCmd + " (background service, accepting that) or " + serve + "\n"
	}
	return "Start it with: " + setupCmd + " (background service) or " + serve + "\n"
}
