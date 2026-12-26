package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// machineLimit bounds a reading of the machine.
const machineLimit = 15 * time.Second

// cpuCount are the kernel's counters since the machine started, in ticks.
type cpuCount struct{ busy, all uint64 }

// load is what is measured of the machine, next to what Docker says of it.
type load struct {
	counts      []cpuCount
	total, free int64 // memory; free is what programs can still get
	disk, used  int64
}

// plainPath is a path that needs no quotes in a shell.
var plainPath = regexp.MustCompile(`^/[A-Za-z0-9._/-]*$`)

// readLoad measures the machine that p's Docker runs on. For Colima that is
// one short ssh, about 30 ms of this computer's CPU time, which is why it is
// done once a minute and not with every round: the counters it reads give the
// average since the last time, so nothing is missed in between. The first
// time there is nothing to compare with, and it takes two readings a second
// apart.
func (s *system) readLoad(ctx context.Context, p place, root string, first bool) (load, error) {
	if !plainPath.MatchString(root) {
		root = "/var/lib/docker"
	}
	if p.lima != "" {
		script := "head -n 1 /proc/stat; "
		if first {
			script += "sleep 1; head -n 1 /proc/stat; "
		}
		out, err := s.inside(ctx, p, script+"head -n 3 /proc/meminfo; df -P -B1 "+root+" | tail -n 1")
		if err != nil && len(out) == 0 {
			return load{}, err
		}
		return parseLoad(string(out))
	}
	stat, err := os.ReadFile(filepath.Join(s.proc, "stat"))
	if err != nil {
		return load{}, errNoLoad
	}
	head := func(b []byte) string { l, _, _ := strings.Cut(string(b), "\n"); return l + "\n" }
	text := head(stat)
	if first {
		select {
		case <-ctx.Done():
			return load{}, ctx.Err()
		case <-time.After(time.Second):
		}
		if stat, err = os.ReadFile(filepath.Join(s.proc, "stat")); err != nil {
			return load{}, err
		}
		text += head(stat)
	}
	mem, err := os.ReadFile(filepath.Join(s.proc, "meminfo"))
	if err != nil {
		return load{}, err
	}
	l, err := parseLoad(text + string(mem))
	l.disk, l.used = disk(root)
	return l, err
}

// errNoLoad: Docker is there, but on a machine ferrybox cannot look into.
var errNoLoad = errors.New("the machine that Docker runs on cannot be measured")

func parseLoad(text string) (load, error) {
	var l load
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch {
		case f[0] == "cpu":
			var c cpuCount
			// user nice system idle iowait irq softirq steal; guests are in user.
			for i, v := range f[1:min(len(f), 9)] {
				n, err := strconv.ParseUint(v, 10, 64)
				if err != nil {
					return l, errors.New("/proc/stat is not as expected")
				}
				c.all += n
				if i != 3 && i != 4 && i != 7 {
					c.busy += n
				}
			}
			l.counts = append(l.counts, c)
		case f[0] == "MemTotal:":
			l.total = kilobytes(f[1])
		case f[0] == "MemAvailable:":
			l.free = kilobytes(f[1])
		case strings.HasPrefix(f[len(f)-1], "/") && len(f) >= 6: // df
			l.disk, _ = strconv.ParseInt(f[1], 10, 64)
			l.used, _ = strconv.ParseInt(f[2], 10, 64)
		}
	}
	if len(l.counts) == 0 || l.total == 0 {
		return l, errors.New("the machine's counters could not be read")
	}
	return l, nil
}

func kilobytes(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n * 1024
}

// share is the CPU use between two counts, in percent of all CPUs. ok is
// false when they do not belong together: the machine started again.
func share(a, b cpuCount) (percent float64, ok bool) {
	if b.all <= a.all || b.busy < a.busy {
		return 0, false
	}
	return 100 * float64(b.busy-a.busy) / float64(b.all-a.all), true
}

// arch is Docker's name for a processor, by any of its names.
func arch(s string) string {
	switch s {
	case "aarch64":
		return "arm64"
	case "x86_64":
		return "amd64"
	}
	return s
}

// logSizes asks how big the containers' logs are, by container ID. They
// belong to root: inside Colima's machine its user may ask as root, and where
// ferrybox may not, they stay unknown.
func (s *system) logSizes(ctx context.Context, p place, root string) map[string]int64 {
	if !plainPath.MatchString(root) {
		return nil
	}
	out := map[string]int64{}
	if p.lima == "" {
		for _, pattern := range []string{"*/*-json.log*", "*/local-logs/*"} {
			files, _ := filepath.Glob(filepath.Join(root, "containers", pattern))
			for _, f := range files {
				rel, err := filepath.Rel(filepath.Join(root, "containers"), f)
				st, serr := os.Stat(f)
				if err == nil && serr == nil {
					id, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
					out[id] += st.Size()
				}
			}
		}
		return out
	}
	list, _ := s.inside(ctx, p, "sudo -n find "+root+"/containers -maxdepth 3 -type f '(' -name '*-json.log*' -o -path '*/local-logs/*' ')' -printf '%s %P\\n'")
	for line := range strings.Lines(string(list)) {
		size, file, ok := strings.Cut(strings.TrimSpace(line), " ")
		n, err := strconv.ParseInt(size, 10, 64)
		if id, _, sub := strings.Cut(file, "/"); ok && sub && err == nil {
			out[id] += n
		}
	}
	return out
}
