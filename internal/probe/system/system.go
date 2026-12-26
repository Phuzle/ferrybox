// Package system reads what a Linux server says about itself in /proc, /sys
// and its cgroups. It starts nothing and needs no rights. Its parsers run
// everywhere, on recorded trees; only Linux has something real to read.
package system

import (
	"bufio"
	"bytes"
	"math"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
)

// Facts is what does not change while the server runs.
type Facts struct {
	OS     string
	Kernel string
	BootID string
	Boot   time.Time
}

// Reading is the server at one moment. Most of it are counters: Between makes
// figures of two of them.
type Reading struct {
	At         time.Time // with the monotonic clock
	Boot       time.Time
	Cores      int
	busy       uint64
	total      uint64
	Load       float64
	Memory     int64
	Available  int64
	Swap       int64
	SwapFree   int64
	Disks      []probe.Disk
	io         map[string][2]uint64 // by disk: bytes read and written
	net        map[string][2]uint64 // by interface: bytes in and out
	Kills      uint64               // all that was ever ended for lack of memory
	Containers map[string]Container // by the first 12 characters of the ID
}

// Container is what its cgroup says.
type Container struct {
	Path   string // of the cgroup
	Inode  uint64 // another one: it was started again
	CPU    uint64 // microseconds
	Memory int64
	Limit  int64
	Kills  uint64
}

// Reader reads one server, again and again.
type Reader struct {
	Root string // "" is the real one
	// Space is how full the file system of a path is.
	Space func(path string) (size, used int64, ok bool)

	buf     []byte
	round   int
	disks   map[string]bool // whether a block device is a real one
	nets    map[string]bool // whether an interface is counted
	mounts  []string
	parents []string // cgroups that have, or may get, containers
	watch   *watch
	was     map[string]Container // as last read
	kills   uint64
}

// New is a Reader of this server.
func New() *Reader { return &Reader{Space: space} }

// read reads a file into the reader's buffer: good until the next call.
func (r *Reader) read(name string) []byte {
	if r.buf == nil {
		r.buf = make([]byte, 16<<10)
	}
	b, err := readInto(r.Root+name, &r.buf)
	if err != nil {
		return nil
	}
	return b
}

func number(b []byte) uint64 {
	var n uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			break
		}
		if n > (math.MaxUint64-9)/10 {
			return math.MaxUint64
		}
		n = n*10 + uint64(c-'0')
	}
	return n
}

func signed(n uint64) int64 { return int64(min(n, math.MaxInt64)) }

// field finds "name value" at the start of a line.
func field(b []byte, name string) (uint64, bool) {
	for len(b) > 0 {
		var line []byte
		line, b, _ = bytes.Cut(b, []byte{'\n'})
		if len(line) > len(name) && string(line[:len(name)]) == name && (line[len(name)] == ' ' || line[len(name)] == ':') {
			return number(bytes.TrimLeft(line[len(name)+1:], " ")), true
		}
	}
	return 0, false
}

// Facts reads what stays.
func (r *Reader) Facts() Facts {
	f := Facts{
		OS:     "Linux",
		Kernel: strings.TrimSpace(string(r.read("/proc/sys/kernel/osrelease"))),
		BootID: strings.TrimSpace(string(r.read("/proc/sys/kernel/random/boot_id"))),
	}
	if t, ok := field(r.read("/proc/stat"), "btime"); ok {
		f.Boot = time.Unix(signed(t), 0)
	}
	s := bufio.NewScanner(bytes.NewReader(r.read("/etc/os-release")))
	for s.Scan() {
		if v, ok := strings.CutPrefix(s.Text(), "PRETTY_NAME="); ok {
			f.OS = cut(strings.Trim(v, `"'`), 80)
		}
	}
	return f
}

func cut(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "")
	}
	return s
}

// Every so many readings the lists of devices, mounts and cgroups are made
// anew: at 15 seconds each, a minute and 5 minutes.
const (
	mountsEvery  = 4
	devicesEvery = 20
)

// Read reads everything once.
func (r *Reader) Read(now time.Time) Reading {
	if r.round%devicesEvery == 0 {
		r.disks, r.nets = nil, nil
		r.parents = nil
	}
	if r.round%mountsEvery == 0 {
		r.mounts = r.findMounts()
	}
	r.round++
	x := Reading{At: now, Cores: 1}
	r.cpu(&x)
	r.memory(&x)
	load, _, _ := bytes.Cut(r.read("/proc/loadavg"), []byte{' '})
	if f, err := strconv.ParseFloat(string(load), 64); err == nil && f >= 0 && f < 1e6 {
		x.Load = f
	}
	x.Kills, _ = field(r.read("/proc/vmstat"), "oom_kill")
	for _, m := range r.mounts {
		if size, used, ok := r.Space(r.Root + m); ok && size > 0 {
			x.Disks = append(x.Disks, probe.Disk{Mount: m, Size: size, Used: used})
		}
	}
	x.io, x.net = r.diskIO(), r.network()
	x.Containers = r.containers(x.Kills != r.kills || r.round%mountsEvery == 0)
	r.was, r.kills = x.Containers, x.Kills
	return x
}

func (r *Reader) cpu(x *Reading) {
	b := r.read("/proc/stat")
	cores := 0
	for i := 0; len(b) > 0; i++ {
		var line []byte
		line, b, _ = bytes.Cut(b, []byte{'\n'})
		if !bytes.HasPrefix(line, []byte("cpu")) {
			break
		}
		if i > 0 {
			cores++
			continue
		}
		// user nice system idle iowait irq softirq steal; guest is in user.
		rest := bytes.TrimLeft(line[3:], " ")
		for n := 0; n < 8 && len(rest) > 0; n++ {
			var v []byte
			v, rest, _ = bytes.Cut(rest, []byte{' '})
			t := number(v)
			x.total += t
			if n != 3 && n != 4 {
				x.busy += t
			}
		}
	}
	x.Cores = max(cores, 1)
	if t, ok := field(b, "btime"); ok {
		x.Boot = time.Unix(signed(t), 0)
	}
}

func (r *Reader) memory(x *Reading) {
	b := r.read("/proc/meminfo")
	for _, f := range []struct {
		name string
		to   *int64
	}{{"MemTotal", &x.Memory}, {"MemAvailable", &x.Available}, {"SwapTotal", &x.Swap}, {"SwapFree", &x.SwapFree}} {
		v, _ := field(b, f.name)
		*f.to = signed(min(v, 1<<50)) << 10
	}
	x.Available = min(x.Available, x.Memory)
	x.SwapFree = min(x.SwapFree, x.Swap)
}

// diskIO counts whole, real disks: a partition, a RAID and a volume are parts
// of them, and would count twice.
func (r *Reader) diskIO() map[string][2]uint64 {
	out := map[string][2]uint64{}
	if r.disks == nil {
		r.disks = map[string]bool{}
		list, _ := os.ReadDir(r.Root + "/sys/block")
		for _, d := range list {
			if _, err := os.Stat(r.Root + "/sys/block/" + d.Name() + "/device"); err == nil {
				r.disks[d.Name()] = true
			}
		}
	}
	b := r.read("/proc/diskstats")
	for len(b) > 0 {
		var line []byte
		line, b, _ = bytes.Cut(b, []byte{'\n'})
		// major minor name reads merged SECTORS ms writes merged SECTORS
		var f [10][]byte
		if fields(line, f[:]) < 10 || !r.disks[string(f[2])] {
			continue
		}
		out[string(f[2])] = [2]uint64{number(f[5]) * 512, number(f[9]) * 512}
	}
	return out
}

// fields splits at spaces into f without making anything.
func fields(line []byte, f [][]byte) (n int) {
	for n < len(f) {
		line = bytes.TrimLeft(line, " \t")
		if len(line) == 0 {
			break
		}
		i := bytes.IndexAny(line, " \t")
		if i < 0 {
			i = len(line)
		}
		f[n], line = line[:i], line[i:]
		n++
	}
	return n
}

// virtual are interfaces between a server and its own containers and tunnels:
// what goes through them also goes through the real one, or never leaves.
var virtual = []string{"lo", "veth", "docker", "br-", "virbr", "cni", "flannel", "cali", "vxlan", "tun", "tap", "wg", "tailscale", "dummy", "ifb", "podman", "lxc", "lxd", "kube", "nodelocal", "sit", "ip6tnl", "bond", "team"}

func (r *Reader) network() map[string][2]uint64 {
	b := r.read("/proc/net/dev")
	out := map[string][2]uint64{}
	for len(b) > 0 {
		var line []byte
		line, b, _ = bytes.Cut(b, []byte{'\n'})
		name, rest, ok := bytes.Cut(line, []byte{':'})
		var f [9][]byte
		if !ok || fields(rest, f[:]) < 9 {
			continue
		}
		out[string(bytes.TrimSpace(name))] = [2]uint64{number(f[0]), number(f[8])}
	}
	if r.nets == nil || slices.ContainsFunc(keys(out), func(n string) bool { _, known := r.nets[n]; return !known }) {
		r.nets = r.pick(keys(out))
	}
	for name := range out {
		if !r.nets[name] {
			delete(out, name)
		}
	}
	return out
}

// pick says which interfaces count: those with a device behind them, or, in a
// container, where none has, those that are not known to be virtual.
func (r *Reader) pick(names []string) map[string]bool {
	real, rest := map[string]bool{}, map[string]bool{}
	found := false
	for _, n := range names {
		_, err := os.Stat(r.Root + "/sys/class/net/" + n + "/device")
		real[n] = err == nil
		found = found || real[n]
		rest[n] = !slices.ContainsFunc(virtual, func(v string) bool { return strings.HasPrefix(n, v) })
	}
	if found {
		return real
	}
	return rest
}

func keys(m map[string][2]uint64) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// maxDisks is how many disks are told apart.
const maxDisks = 8

// onDisk are file systems on a disk of this server. Those of a network are
// left out: asking a server that is gone how full it is can hang for ever.
var onDisk = []string{"ext2", "ext3", "ext4", "xfs", "btrfs", "zfs", "f2fs", "bcachefs", "jfs", "reiserfs"}

// findMounts are the mounted disks, "/" first. The same file system mounted
// twice is one, and /boot is none: it is small and full by design.
func (r *Reader) findMounts() []string {
	type mount struct{ dev, at string }
	var all []mount
	b := r.read("/proc/self/mountinfo")
	for len(b) > 0 {
		var line []byte
		line, b, _ = bytes.Cut(b, []byte{'\n'})
		// id parent major:minor root mountpoint options [tags] - type source
		left, right, ok := bytes.Cut(line, []byte(" - "))
		var f [5][]byte
		if !ok || fields(left, f[:]) < 5 {
			continue
		}
		kind, _, _ := bytes.Cut(right, []byte{' '})
		m := mount{string(f[2]), unescape(string(f[4]))}
		if m.at == "/" {
			// Whatever it is: in a container it is an overlay.
			all = append(all, m)
			continue
		}
		if !slices.Contains(onDisk, string(kind)) || m.at == "/boot" || strings.HasPrefix(m.at, "/boot/") {
			continue
		}
		// A folder of a disk mounted elsewhere, as Docker does it. btrfs
		// mounts its parts like this too, and is told apart by its device.
		if string(f[3]) != "/" && string(kind) != "btrfs" {
			continue
		}
		all = append(all, m)
	}
	slices.SortStableFunc(all, func(a, b mount) int {
		if len(a.at) != len(b.at) {
			return len(a.at) - len(b.at)
		}
		return strings.Compare(a.at, b.at)
	})
	var out []string
	seen := map[string]bool{}
	for _, m := range all {
		if !seen[m.dev] && !slices.Contains(out, m.at) && len(out) < maxDisks && len(m.at) < 256 {
			seen[m.dev] = true
			out = append(out, m.at)
		}
	}
	return out
}

// unescape undoes the kernel's \040 for a space, and the like.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

const cgroups = "/sys/fs/cgroup"

// deepest is how far down containers are looked for: rootless Docker's are at
// user.slice/user-1000.slice/user@1000.service/user.slice/docker-….scope.
const deepest = 7

// containerID is the ID in a cgroup's name, or "": docker-<64 hex>.scope and
// the like for Docker, Podman and containerd under systemd, else the ID alone.
func containerID(name string) string {
	name = strings.TrimSuffix(name, ".scope")
	if len(name) < 64 || strings.Contains(name, "conmon") {
		return ""
	}
	id := name[len(name)-64:]
	if len(name) > 64 && name[len(name)-65] != '-' && name[len(name)-65] != ':' {
		return ""
	}
	for _, c := range []byte(id) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return ""
		}
	}
	return id[:12]
}

// containers finds and reads them. All cgroups are looked through now and
// then; in between only those that had containers, and the usual places. all
// also reads what seldom changes: their limits, and who was ended for lack of
// memory, which nobody was as long as the server's own count stands still.
func (r *Reader) containers(all bool) map[string]Container {
	found := map[string]string{}
	look := func(dir string) (below []string, ok bool) {
		list, err := readDirs(r.Root + dir)
		if err != nil {
			return nil, false
		}
		for _, name := range list {
			if id := containerID(name); id != "" {
				found[id] = dir + "/" + name
				ok = true
			} else {
				below = append(below, dir+"/"+name)
			}
		}
		return below, ok
	}
	if r.parents == nil {
		r.parents = []string{}
		type level struct {
			dir  string
			deep int
		}
		for todo := []level{{cgroups, 0}}; len(todo) > 0; {
			l := todo[0]
			todo = todo[1:]
			below, ok := look(l.dir)
			if ok || slices.Contains([]string{"system.slice", "machine.slice", "docker"}, path.Base(l.dir)) {
				r.parents = append(r.parents, l.dir)
			}
			if l.deep < deepest {
				for _, d := range below {
					todo = append(todo, level{d, l.deep + 1})
				}
			}
		}
		if r.watch != nil {
			r.watch.on(r.parents)
		}
	} else {
		for _, dir := range r.parents {
			look(dir)
		}
	}
	out := make(map[string]Container, len(found))
	for id, dir := range found {
		if c, ok := r.container(dir, r.was[id], all); ok {
			out[id] = c
		}
	}
	return out
}

func (r *Reader) container(dir string, was Container, all bool) (Container, bool) {
	c := Container{Path: dir, Inode: inode(r.Root + dir)}
	b := r.read(dir + "/cpu.stat")
	if b == nil {
		return c, false // gone meanwhile
	}
	c.CPU, _ = field(b, "usage_usec")
	c.Memory = signed(number(r.read(dir + "/memory.current")))
	if v, ok := field(r.read(dir+"/memory.stat"), "inactive_file"); ok {
		c.Memory = max(c.Memory-signed(v), 0)
	}
	if !all && was.Path == dir && was.Inode == c.Inode {
		c.Limit, c.Kills = was.Limit, was.Kills
		return c, true
	}
	if b := r.read(dir + "/memory.max"); len(b) > 0 && b[0] != 'm' {
		c.Limit = signed(number(b))
	}
	c.Kills, _ = field(r.read(dir+"/memory.events"), "oom_kill")
	return c, true
}

// Watch begins to notice every start of a container, also of one that ends
// before the next Read. Without it (no such thing here) Read still sees most.
func (r *Reader) Watch() error {
	w, err := newWatch(r.Root)
	if err == nil {
		r.watch = w
	}
	return err
}

// Started is how often each container was started since the last call.
func (r *Reader) Started() map[string]int {
	if r.watch == nil {
		return nil
	}
	return r.watch.take()
}

// Between makes the figures of the time between two readings. at is the time
// that they are said to be of.
func Between(a, b Reading, at int64, step int) probe.Sample {
	seconds := b.At.Sub(a.At).Seconds()
	s := probe.Sample{At: at, Step: step, Load: b.Load, Memory: b.Memory - b.Available, Swap: b.Swap - b.SwapFree}
	if seconds <= 0 {
		return s
	}
	if b.total > a.total && b.busy >= a.busy {
		s.CPU = round(min(100*float64(b.busy-a.busy)/float64(b.total-a.total), 100))
	}
	s.Read, s.Write = rates(a.io, b.io, seconds)
	s.NetIn, s.NetOut = rates(a.net, b.net, seconds)
	for _, d := range b.Disks {
		s.Disks = append(s.Disks, d.Used)
	}
	for id, c := range b.Containers {
		u := probe.Use{Memory: c.Memory, Limit: c.Limit}
		from := uint64(0)
		if was, ok := a.Containers[id]; ok && was.Inode == c.Inode && was.CPU <= c.CPU {
			from = was.CPU
		}
		u.CPU = math.Round(min(100*float64(c.CPU-from)/1e6/seconds/float64(b.Cores), 100)*1000) / 1000
		if s.Containers == nil {
			s.Containers = make(map[string]probe.Use, len(b.Containers))
		}
		s.Containers[id] = u
	}
	return s
}

func round(f float64) float64 { return math.Round(f*100) / 100 }

// rates adds up what those in both readings did. A counter that went back
// began anew.
func rates(a, b map[string][2]uint64, seconds float64) (x, y int64) {
	var sum [2]uint64
	for name, now := range b {
		was, ok := a[name]
		for i := range sum {
			if ok && now[i] >= was[i] {
				sum[i] += now[i] - was[i]
			}
		}
	}
	return int64(float64(sum[0]) / seconds), int64(float64(sum[1]) / seconds)
}

// Own is what this process uses: CPU time so far, and memory.
func (r *Reader) Own() (cpu time.Duration, memory int64) {
	cpu = usage()
	var f [2][]byte
	if fields(r.read("/proc/self/statm"), f[:]) == 2 {
		memory = signed(number(f[1])) * int64(os.Getpagesize())
	}
	return cpu, memory
}

// Mounts are the paths of the last reading's disks.
func Mounts(d []probe.Disk) []string {
	out := make([]string, len(d))
	for i := range d {
		out[i] = d[i].Mount
	}
	return out
}

// SetTicks sets the CPU's counters: how much of total it was busy. It is for
// tests of what uses readings.
func (r *Reading) SetTicks(busy, total uint64) { r.busy, r.total = busy, total }
