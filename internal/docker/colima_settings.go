package docker

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ColimaSettings are the sizes of a virtual machine, as Colima's own file has
// them. In a request, 0 leaves one as it is.
type ColimaSettings struct {
	CPUs   int     `json:"cpus"`
	Memory float64 `json:"memory"` // GiB
	Disk   int     `json:"disk"`   // GiB
}

func (s ColimaSettings) text() string {
	return fmt.Sprintf("%s, %s GB of memory, %d GB of disk", coresText(float64(s.CPUs)), gigs(s.Memory), s.Disk)
}

func gigs(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }

// ColimaLimits are what the settings can be on this computer. 0 is not known.
type ColimaLimits struct {
	CPUs   int `json:"cpus"`
	Memory int `json:"memory"`
	Disk   int `json:"disk"`
}

const (
	gib = 1 << 30
	// leastLeft is the memory in GiB that macOS and the programs on it keep at
	// least: a quarter, and no less than this.
	leastLeft = 4
	// colimaBackups is how many backups of a settings file are kept.
	colimaBackups = 10
)

// memoryMost is the most memory for a virtual machine on a computer with so
// much, in GiB.
func memoryMost(all int64) int {
	if all <= 0 {
		return 0
	}
	have := float64(all) / gib
	return max(1, int(have-max(leastLeft, have/4)))
}

// colimaLimits asks this computer what it has.
func (x *Colima) colimaLimits(ctx context.Context) ColimaLimits {
	x.mu.Lock()
	l := x.limits
	x.mu.Unlock()
	if l.Memory == 0 {
		l.CPUs = runtime.NumCPU()
		if x.sys().goos == "darwin" {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if out, err := x.sys().run(ctx, "/usr/sbin/sysctl", "-n", "hw.memsize"); err == nil {
				n, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
				l.Memory = memoryMost(n)
			}
		}
		size, _ := disk(x.sys().home)
		l.Disk = int(size / gib)
		x.mu.Lock()
		x.limits = l
		x.mu.Unlock()
	}
	return l
}

// change is what q makes of the settings that are there. have is what the
// file says, and used what the machine was last started with.
func (l ColimaLimits) change(q, have, used ColimaSettings) (ColimaSettings, error) {
	to := ColimaSettings{cmp.Or(q.CPUs, have.CPUs), cmp.Or(q.Memory, have.Memory), cmp.Or(q.Disk, have.Disk)}
	no := func(format string, a ...any) (ColimaSettings, error) {
		return to, ctlRefuse(http.StatusBadRequest, "bad_settings", format, a...)
	}
	if to.CPUs != have.CPUs {
		switch {
		case to.CPUs < 1:
			return no("Colima needs at least 1 processor.")
		case l.CPUs > 0 && to.CPUs > l.CPUs:
			return no("This computer has %d processors.", l.CPUs)
		}
	}
	if to.Memory != have.Memory {
		switch {
		case !(to.Memory >= 1) || to.Memory != math.Trunc(to.Memory): // not a number, too
			return no("Memory is in whole GB, at least 1.")
		case l.Memory == 0:
			return no("ferrybox could not see how much memory this computer has, so it does not change that of Colima.")
		case to.Memory > float64(l.Memory):
			return no("Colima can have up to %d GB of memory on this computer. The rest is for the computer itself.", l.Memory)
		}
	}
	if to.Disk != have.Disk {
		// What the file asks for and the machine did not get yet can be taken back.
		least := cmp.Or(used.Disk, have.Disk)
		switch {
		case to.Disk < least:
			return no("The disk has %d GB, and can only become larger.", least)
		case l.Disk > 0 && to.Disk > l.Disk:
			return no("The disk of this computer has %d GB.", l.Disk)
		}
	}
	return to, nil
}

// The keys of the settings in Colima's file.
var colimaKeys = []string{"cpu", "memory", "disk"}

// colimaLine is a line like `memory: 8 # GiB`: before the number, the number,
// and after it.
var colimaLine = regexp.MustCompile(`^((cpu|memory|disk):[ \t]+)([0-9]+(?:\.[0-9]+)?)([ \t]*(?:[ \t]#[^\r\n]*)?\r?\n?)$`)

var anyColimaKey = regexp.MustCompile(`^["']?(cpu|memory|disk)["']?[ \t]*:`)

// parseColima reads the settings out of Colima's file. Only what it is sure
// about: a file that was written another way is the user's to change.
func parseColima(b []byte) (ColimaSettings, error) {
	var s ColimaSettings
	seen := map[string]bool{}
	for line := range bytes.Lines(b) {
		if bytes.HasPrefix(line, []byte("---")) && len(seen) > 0 || bytes.HasPrefix(line, []byte("...")) {
			return s, errors.New("it has more than one part")
		}
		key := anyColimaKey.FindSubmatch(line)
		if key == nil {
			continue
		}
		name := string(key[1])
		if seen[name] {
			return s, fmt.Errorf("it has %s twice", name)
		}
		seen[name] = true
		m := colimaLine.FindSubmatch(line)
		if m == nil {
			return s, fmt.Errorf("its %s is not a plain number", name)
		}
		n, err := strconv.ParseFloat(string(m[3]), 64)
		if err == nil && name != "memory" && n != math.Trunc(n) {
			err = errors.New("a fraction")
		}
		if err != nil {
			return s, fmt.Errorf("its %s is not a plain number", name)
		}
		switch name {
		case "cpu":
			s.CPUs = int(n)
		case "memory":
			s.Memory = n
		case "disk":
			s.Disk = int(n)
		}
	}
	for _, k := range colimaKeys {
		if !seen[k] {
			return s, fmt.Errorf("it does not say %s", k)
		}
	}
	return s, nil
}

// editColima is the file with new settings: only the numbers change.
func editColima(b []byte, to ColimaSettings) ([]byte, error) {
	have, err := parseColima(b)
	if err != nil {
		return nil, err
	}
	number := map[string]string{}
	if to.CPUs != have.CPUs {
		number["cpu"] = strconv.Itoa(to.CPUs)
	}
	if to.Memory != have.Memory {
		number["memory"] = gigs(to.Memory)
	}
	if to.Disk != have.Disk {
		number["disk"] = strconv.Itoa(to.Disk)
	}
	var out bytes.Buffer
	for line := range bytes.Lines(b) {
		if m := colimaLine.FindSubmatch(line); m != nil && number[string(m[2])] != "" {
			out.Write(m[1])
			out.WriteString(number[string(m[2])])
			out.Write(m[4])
			continue
		}
		out.Write(line)
	}
	return out.Bytes(), nil
}

// config is Colima's file of p's settings, and running the copy of what its
// machine was last started with.
func (p place) config() string {
	return filepath.Join(filepath.Dir(filepath.Dir(p.lima)), p.profile, "colima.yaml")
}
func (p place) running() string { return filepath.Join(p.lima, "colima.yaml") }

// colimaHome is Colima's own folder.
func (p place) colimaHome() string { return filepath.Dir(filepath.Dir(p.lima)) }

func readColima(file string) (ColimaSettings, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return ColimaSettings{}, err
	}
	return parseColima(b)
}

func badFile(p place, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return ctlRefuse(http.StatusConflict, "no_file", "Colima has no settings file for the profile %s. Start it once with `colima start`.", p.profile)
	}
	return ctlRefuse(http.StatusConflict, "odd_file", "ferrybox does not change the settings file of Colima: %v. Change it with `colima start --edit`.", err)
}

// saveSettings writes the settings into Colima's file, after a backup.
func (x *Colima) saveSettings(p place, to ColimaSettings) (backup string, err error) {
	file := p.config()
	if real, err := filepath.EvalSymlinks(file); err == nil {
		file = real // the file of somebody's dotfiles stays where it is
	}
	was, err := os.ReadFile(file)
	if err != nil {
		return "", badFile(p, err)
	}
	b, err := editColima(was, to)
	if err != nil {
		return "", badFile(p, err)
	}
	if bytes.Equal(b, was) {
		return "", nil
	}
	st, err := os.Stat(file)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(x.dir, "backups")
	backup = filepath.Join(dir, filepath.Base(p.lima)+"-"+x.now().Format("20060102-150405.000")+".yaml")
	if err := writeSurely(backup, was, 0o600); err != nil {
		return "", fmt.Errorf("the backup could not be written: %w", err)
	}
	x.dropBackups(dir, filepath.Base(p.lima))
	if now, err := os.ReadFile(file); err != nil || !bytes.Equal(now, was) {
		return backup, ctlRefuse(http.StatusConflict, "changed", "Something else changed the settings file of Colima just now. Try again.")
	}
	return backup, writeSurely(file, b, st.Mode().Perm())
}

var colimaBackup = regexp.MustCompile(`^(.+)-\d{8}-\d{6}\.\d{3}\.yaml$`)

func (x *Colima) dropBackups(dir, machine string) {
	entries, _ := os.ReadDir(dir) // by name, so the oldest is first
	entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool {
		m := colimaBackup.FindStringSubmatch(e.Name())
		return m == nil || m[1] != machine
	})
	for len(entries) > colimaBackups {
		_ = os.Remove(filepath.Join(dir, entries[0].Name()))
		entries = entries[1:]
	}
}

// writeSurely writes a file all or not at all, and it is on the disk when this
// returns.
func writeSurely(file string, b []byte, mode fs.FileMode) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	t, err := os.CreateTemp(dir, ".ferrybox-*")
	if err != nil {
		return err
	}
	_, err = t.Write(b)
	for _, do := range []func() error{func() error { return t.Chmod(mode) }, t.Sync} {
		if err == nil {
			err = do()
		}
	}
	if e := t.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(t.Name(), file)
	}
	if err != nil {
		os.Remove(t.Name())
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync() // not every system can
		d.Close()
	}
	return nil
}
