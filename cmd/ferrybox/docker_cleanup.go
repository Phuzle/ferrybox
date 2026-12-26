package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/docker"
)

var dockerCleanupCommands = []command{
	{"free", "remove it, after a question: free -cache -images", dockerCleanupFree},
}

const (
	cleanupPath = "/v1/docker/cleanup"
	// cleanupShown is how many of a group are printed without -all.
	cleanupShown = 10
	// cleanupWait is a little more than what the daemon gives Docker.
	cleanupWait = 11 * time.Minute
	readingSays = "Asking Docker what it keeps. This can take a while."
)

// cleanupGroups are the groups in words, and what freeing them costs.
var cleanupGroups = map[string][2]string{
	docker.CleanCache:      {"Build cache", "the next build takes longer"},
	docker.CleanImages:     {"Images nothing uses", "Docker downloads or builds them again when needed"},
	docker.CleanContainers: {"Stopped containers", "what they wrote inside themselves is lost, volumes stay"},
	docker.CleanVolumes:    {"Volumes nothing uses", "may hold data that exists nowhere else"},
}

func dockerCleanup(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "free" {
		return dockerCleanupFree(args[1:], stdout, stderr)
	}
	fs := newFlagSet("docker cleanup", stderr)
	fresh := fs.Bool("fresh", false, "ask Docker again, also when it was asked a moment ago")
	all := fs.Bool("all", false, fmt.Sprintf("print all, not only the %d biggest of each kind", cleanupShown))
	asJSON := fs.Bool("json", false, "print JSON, with all of them")
	if _, code, ok := syncArgs(fs, args, "[-fresh] [-all] [-json]\n       "+fs.Name()+" free -h\n\nShows what Docker keeps and nothing uses. It changes nothing.\n", 0, 0, stderr); !ok {
		return code
	}
	list, err := readCleanup(*fresh, *asJSON, stderr)
	if err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, list)
	}
	writeCleanup(stdout, list, *all, time.Now())
	return exitOK
}

func readCleanup(fresh, quiet bool, stderr io.Writer) (docker.CleanupList, error) {
	if !quiet {
		fmt.Fprintln(stderr, readingSays)
	}
	path := cleanupPath
	if fresh {
		path += "?fresh=1"
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupWait)
	defer cancel()
	var list docker.CleanupList
	err := dockerDo(ctx, http.MethodGet, path, nil, &list)
	return list, err
}

func cleanupAmount(size int64, about bool) string {
	if about {
		return "about " + dockerBytes(size)
	}
	return dockerBytes(size)
}

func cleanupSize(i docker.CleanupItem) string {
	if i.Unknown {
		return "not known"
	}
	return dockerBytes(i.Size)
}

// cleanupWhen is when it was last used; when that is not known, when it was
// made.
func cleanupWhen(i docker.CleanupItem, now time.Time) string {
	switch {
	case i.Used != nil:
		return "used " + shortDuration(now.Sub(*i.Used)) + " ago"
	case i.Made != nil:
		return "made " + shortDuration(now.Sub(*i.Made)) + " ago"
	}
	return "-"
}

func cleanupNote(i docker.CleanupItem) string {
	var parts []string
	if i.Kept != "" {
		parts = append(parts, i.Kept+": free leaves it")
	}
	if i.Probably != "" {
		parts = append(parts, "probably "+i.Probably)
	}
	if i.Project != "" {
		parts = append(parts, "project "+i.Project)
	}
	if i.Note != "" {
		parts = append(parts, i.Note)
	}
	return strings.Join(parts, "; ")
}

func writeCleanup(w io.Writer, list docker.CleanupList, all bool, now time.Time) {
	if len(list.Groups) == 0 {
		fmt.Fprintln(w, "Nothing to free: Docker keeps nothing that is not in use.")
		return
	}
	about := false
	for n, g := range list.Groups {
		if n > 0 {
			fmt.Fprintln(w)
		}
		about = about || g.About
		words := cleanupGroups[g.ID]
		fmt.Fprintf(w, "%s: %d, %s (%s)\n", words[0], len(g.Items), cleanupAmount(g.Size, g.About), words[1])
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		shown := g.Items
		if !all && len(shown) > cleanupShown {
			shown = shown[:cleanupShown]
		}
		for _, i := range shown {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", i.Name, cleanupSize(i), cleanupWhen(i, now), cleanupNote(i))
		}
		tw.Flush()
		if more := len(g.Items) - len(shown); more > 0 {
			fmt.Fprintf(w, "  and %d more: -all shows them\n", more)
		}
	}
	fmt.Fprintf(w, "\nRead %s ago.", shortDuration(now.Sub(list.At)))
	if about {
		fmt.Fprint(w, " Images and the build cache share parts, so their sizes are about right.")
	}
	fmt.Fprintf(w, "\nTo free some of it: %s docker cleanup free -h\n", prog)
}

func dockerCleanupFree(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker cleanup free", stderr)
	want := map[string]*bool{
		docker.CleanCache:      fs.Bool("cache", false, "the build cache"),
		docker.CleanImages:     fs.Bool("images", false, "all images that no container uses"),
		docker.CleanContainers: fs.Bool("containers", false, "all stopped containers, with what they wrote inside themselves; volumes stay"),
	}
	var volumes listFlag
	fs.Var(&volumes, "volume", "the volume with this `name`, and all data in it; can be there several times")
	yes := fs.Bool("y", false, "do not ask")
	asJSON := fs.Bool("json", false, "print what became of each as JSON, and no progress")
	if _, code, ok := syncArgs(fs, args, "[-cache] [-images] [-containers] [-volume name]... [-y] [-json]\n\nRemoves what Docker keeps and nothing uses. It asks first, and for each volume by\nitself. What is protected or part of ferrybox stays.\n", 0, 0, stderr); !ok {
		return code
	}
	if len(volumes) == 0 && !*want[docker.CleanCache] && !*want[docker.CleanImages] && !*want[docker.CleanContainers] {
		fmt.Fprintf(stderr, "%s: say what to free, with -cache, -images, -containers or -volume\n", fs.Name())
		return exitUsage
	}
	if !*yes && !stdinIsTTY() {
		fmt.Fprintf(stderr, "%s: this needs a yes, so without a terminal it needs -y\n", fs.Name())
		return exitError
	}
	list, err := readCleanup(false, *asJSON, stderr)
	if err != nil {
		return syncFail(fs, stderr, err)
	}
	ids := []string{}
	for _, g := range list.Groups {
		if on := want[g.ID]; on == nil || !*on {
			continue
		}
		for _, i := range g.Items {
			if i.Kept == "" {
				ids = append(ids, i.ID)
			}
		}
	}
	for _, name := range volumes {
		v, err := findVolume(list, name)
		if err != nil {
			return syncFail(fs, stderr, err)
		}
		if slices.Contains(ids, v.ID) {
			continue
		}
		if !*yes {
			probably := ""
			if v.Probably != "" {
				probably = ", probably " + v.Probably
			}
			if !confirm(stderr, fmt.Sprintf("Free the volume %s (%s%s)? Its data cannot be brought back.", strings.TrimPrefix(v.ID, "volume:"), cleanupSize(v), probably)) {
				continue
			}
		}
		ids = append(ids, v.ID)
	}
	if len(ids) == 0 {
		if *asJSON {
			return printJSON(stdout, stderr, docker.CleanupJob{State: docker.CleanDone, Items: []docker.CleanupResult{}})
		}
		fmt.Fprintln(stdout, "Nothing to free.")
		return exitOK
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ask, err := askCleanup(ctx, ids)
	if err != nil {
		return syncFail(fs, stderr, err)
	}
	if !*yes {
		writeAsk(stderr, ask)
		if !confirm(stderr, fmt.Sprintf("Free %s?", cleanupAmount(ask.Size, ask.About))) {
			return exitError
		}
	}
	var job docker.CleanupJob
	if err := dockerDo(ctx, http.MethodPost, cleanupPath+"?confirm="+url.QueryEscape(ask.Confirm), docker.CleanupRequest{IDs: ids}, &job); err != nil {
		return syncFail(fs, stderr, err)
	}
	if job, err = followCleanup(ctx, job, &cleanupProgress{w: stderr, tty: stdoutIsTTY(stderr), quiet: *asJSON}); err != nil {
		return syncFail(fs, stderr, err)
	}
	code := exitOK
	if job.State != docker.CleanDone || slices.ContainsFunc(job.Items, func(i docker.CleanupResult) bool { return i.State == docker.ItemFailed }) {
		code = exitError
	}
	if *asJSON {
		if c := printJSON(stdout, stderr, job); c != exitOK {
			return c
		}
		return code
	}
	writeFreed(stdout, stderr, job)
	return code
}

// findVolume is the unused volume with that whole name. One without a name
// also goes by the first 12 digits that the list shows, or more.
func findVolume(list docker.CleanupList, name string) (docker.CleanupItem, error) {
	for _, g := range list.Groups {
		if g.ID != docker.CleanVolumes {
			continue
		}
		var hits []docker.CleanupItem
		for _, i := range g.Items {
			whole := strings.TrimPrefix(i.ID, "volume:")
			if whole == name {
				return i, nil
			}
			if i.Name != whole && len(name) >= 12 && strings.HasPrefix(whole, name) {
				hits = append(hits, i)
			}
		}
		if len(hits) == 1 {
			return hits[0], nil
		}
	}
	return docker.CleanupItem{}, fmt.Errorf("there is no unused volume %s, so nothing was freed", name)
}

// askCleanup sends the list without a token: the answer is the question.
func askCleanup(ctx context.Context, ids []string) (docker.ConfirmCleanup, error) {
	var ask docker.ConfirmCleanup
	sock, err := dockerSocket()
	if err != nil {
		return ask, err
	}
	err = api.NewSocketClient(sock).Do(ctx, http.MethodPost, dockerAt(cleanupPath), docker.CleanupRequest{IDs: ids}, nil)
	var no *api.StatusError
	if errors.As(err, &no) && no.Code == http.StatusConflict && json.Unmarshal(no.Body, &ask) == nil && ask.Confirm != "" {
		return ask, nil
	}
	if err == nil {
		err = errors.New("the daemon answered without asking to confirm")
	}
	return ask, dockerPlain(err)
}

func writeAsk(w io.Writer, ask docker.ConfirmCleanup) {
	fmt.Fprintln(w, "This goes:")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	kinds := map[string]string{docker.CleanCache: "build cache", docker.CleanImages: "image", docker.CleanContainers: "container", docker.CleanVolumes: "volume"}
	for _, i := range ask.Items {
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", kinds[i.Group], i.Name, cleanupSize(i))
	}
	tw.Flush()
	if len(ask.Lost) > 0 {
		fmt.Fprintln(w, "It cannot be brought back:")
		for _, l := range ask.Lost {
			fmt.Fprintln(w, "  "+l)
		}
	}
}

// followCleanup waits for the end of a job. When ctx ends it is cancelled,
// which leaves what was not reached.
func followCleanup(ctx context.Context, job docker.CleanupJob, bar *cleanupProgress) (docker.CleanupJob, error) {
	path := cleanupPath + "/jobs/" + url.PathEscape(job.ID)
	defer bar.end()
	for asked := false; job.Ended == nil; {
		bar.show(job)
		select {
		case <-time.After(dockerRunPoll):
		case <-ctx.Done():
			if !asked {
				asked = true
				_ = dockerDo(context.Background(), http.MethodPost, path+"/cancel", nil, nil) // the end tells
			}
			time.Sleep(dockerRunPoll)
		}
		var now docker.CleanupJob
		if err := dockerDo(context.Background(), http.MethodGet, path, nil, &now); err != nil {
			return job, err
		}
		job = now
	}
	return job, nil
}

// cleanupProgress prints how far a job is: on a terminal one line that
// changes, else a line for each step.
type cleanupProgress struct {
	w          io.Writer
	tty, quiet bool
	state      string
	open       bool
}

func (b *cleanupProgress) show(j docker.CleanupJob) {
	if b.quiet || !b.tty && b.state == j.State {
		return
	}
	b.state = j.State
	text := map[string]string{docker.CleanChecking: "Looking at what is still unused", docker.CleanFreeing: "Freeing", docker.CleanMeasuring: "Asking Docker how much came free"}[j.State]
	if !b.tty {
		if text != "" {
			fmt.Fprintln(b.w, text)
		}
		return
	}
	for n, i := range j.Items {
		if i.State == docker.ItemFreeing {
			text = fmt.Sprintf("Freeing %d of %d: %s", n+1, len(j.Items), i.Name)
		}
	}
	fmt.Fprintf(b.w, "\r\x1b[K%s", text)
	b.open = true
}

func (b *cleanupProgress) end() {
	if b.open {
		fmt.Fprint(b.w, "\r\x1b[K")
		b.open = false
	}
}

func writeFreed(stdout, stderr io.Writer, j docker.CleanupJob) {
	counts := map[string]int{}
	for _, i := range j.Items {
		counts[i.State]++
		if i.Why != "" {
			w := stdout
			if i.State == docker.ItemFailed {
				w = stderr
			}
			fmt.Fprintf(w, "%s %s: %s\n", map[bool]string{true: "Failed", false: "Skipped"}[i.State == docker.ItemFailed], i.Name, i.Why)
		}
	}
	text, parts := "Nothing was freed", []string{}
	if n := counts[docker.ItemRemoved]; n > 0 {
		text = "Freed " + cleanupAmount(j.Freed, !j.Measured)
	}
	for _, c := range [][2]string{{docker.ItemRemoved, "removed"}, {docker.ItemSkipped, "skipped"}, {docker.ItemFailed, "failed"}, {docker.ItemLeft, "not reached"}} {
		if n := counts[c[0]]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, c[1]))
		}
	}
	if len(parts) > 0 {
		text += ": " + strings.Join(parts, ", ")
	}
	fmt.Fprintln(stdout, text+".")
	if j.State == docker.CleanCancelled {
		fmt.Fprintln(stderr, "Cancelled.")
	}
	if j.Error != "" {
		fmt.Fprintln(stderr, j.Error)
	}
}
