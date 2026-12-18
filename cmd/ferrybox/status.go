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
)

func runStatus(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("status", stderr)
	wsFlag := fs.String("workspace", "", "workspace folder (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	asJSON := fs.Bool("json", false, "print the daemon's status as JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "ferrybox status: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	ws, err := daemon.ResolveWorkspace(*wsFlag)
	if err != nil {
		fmt.Fprintf(stderr, "ferrybox status: %v\n", err)
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := api.NewSocketClient(ws.SocketPath()).Status(ctx)
	if errors.Is(err, api.ErrNotRunning) {
		fmt.Fprintf(stderr, "ferrybox is not running (workspace %s).\nStart it with: ferrybox serve\n", ws.Dir)
		return exitError
	}
	if err != nil {
		fmt.Fprintf(stderr, "ferrybox status: %v\n", err)
		return exitError
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.Encode(st)
		return exitOK
	}
	fmt.Fprintf(stdout, "ferrybox %s is running (pid %d, up %s)\n", st.Version, st.PID, time.Duration(st.UptimeSeconds)*time.Second)
	fmt.Fprintf(stdout, "  workspace  %s\n", st.Workspace)
	fmt.Fprintf(stdout, "  dashboard  http://%s\n", st.HTTPAddr)
	fmt.Fprintf(stdout, "  socket     %s\n", st.Socket)
	var schema []string
	for _, d := range slices.Sorted(maps.Keys(st.Schema)) {
		schema = append(schema, fmt.Sprintf("%s %d", d, st.Schema[d]))
	}
	fmt.Fprintf(stdout, "  database   %s\n", strings.Join(schema, ", "))
	return exitOK
}
