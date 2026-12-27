package system

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
)

// tree is a recorded /proc and /sys that a test can change.
type tree struct {
	t    *testing.T
	root string
}

func (tr tree) put(name, text string) {
	tr.t.Helper()
	p := filepath.Join(tr.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		tr.t.Fatal(err)
	}
}

func (tr tree) dir(name string) {
	tr.t.Helper()
	if err := os.MkdirAll(filepath.Join(tr.root, filepath.FromSlash(name)), 0o755); err != nil {
		tr.t.Fatal(err)
	}
}

func id64(n int) string { return fmt.Sprintf("%012x%052x", n, 0) }

// recorded unpacks testdata: "-- path --" and then the file.
func recorded(t *testing.T, name string) (tree, map[string]string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	tr := tree{t, t.TempDir()}
	container := map[string]string{}
	parts := strings.Split("\n"+string(b), "\n-- ")
	for _, p := range parts[1:] {
		name, text, _ := strings.Cut(p, " --\n")
		if f, ok := strings.CutPrefix(name, "CONTAINER/"); ok {
			container[f] = text
			continue
		}
		tr.put(name, text+"\n")
	}
	return tr, container
}

func reader(tr tree) *Reader {
	return &Reader{Root: tr.root, Space: func(p string) (int64, int64, bool) {
		return 100, int64(len(strings.TrimPrefix(filepath.ToSlash(p), filepath.ToSlash(tr.root)))), true
	}}
}

func TestRecorded(t *testing.T) {
	tr, c := recorded(t, "ubuntu-24.04-docker.txt")
	for _, d := range []string{"vda", "vdb", "vdc"} {
		tr.dir("/sys/block/" + d + "/device")
	}
	tr.dir("/sys/block/loop0")
	tr.dir("/sys/class/net/eth0/device")
	// Where Docker puts its containers, and what is there besides.
	for _, d := range []string{"init.scope", "docker/buildkit", "docker/buildx", "system.slice/docker.service", "system.slice/ssh.service", "user.slice/user-501.slice/session-4.scope"} {
		tr.dir("/sys/fs/cgroup/" + d)
	}
	places := map[int]string{
		1: "docker/" + id64(1),
		2: "system.slice/docker-" + id64(2) + ".scope",
		3: "machine.slice/libpod-" + id64(3) + ".scope",
		4: "user.slice/user-1000.slice/user@1000.service/user.slice/docker-" + id64(4) + ".scope",
		5: "kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod1.slice/cri-containerd-" + id64(5) + ".scope",
	}
	for _, p := range places {
		for f, text := range c {
			tr.put("/sys/fs/cgroup/"+p+"/"+f, text)
		}
	}
	// Not one: Podman's helper, and a container in a container.
	tr.dir("/sys/fs/cgroup/machine.slice/libpod-conmon-" + id64(6) + ".scope")
	tr.dir("/sys/fs/cgroup/docker/" + id64(1) + "/system.slice/docker-" + id64(7) + ".scope")

	r := reader(tr)
	f := r.Facts()
	if f.OS != "Ubuntu 24.04.4 LTS" || f.Kernel != "6.8.0-117-generic" || f.Boot.Year() != 2026 {
		t.Errorf("%+v", f)
	}
	at := time.Now()
	a := r.Read(at)
	if a.Cores != 8 || a.Memory != 16733798400 || a.Available <= 0 || a.Available > a.Memory || a.Swap != 0 || a.Load <= 0 || a.Kills == 0 {
		t.Errorf("%+v", a)
	}
	// The disk of Docker once, not once for each of its folders; not /boot.
	if m := Mounts(a.Disks); !reflect.DeepEqual(m, []string{"/", "/mnt/lima-colima"}) {
		t.Errorf("mounts: %v", m)
	}
	if len(a.io) != 3 || a.io["vda"][0] != 5582841365*512 && a.io["vda"][0] == 0 {
		t.Errorf("disks: %v", a.io)
	}
	if len(a.net) != 1 || a.net["eth0"][0] == 0 || a.net["eth0"][1] == 0 {
		t.Errorf("interfaces: %v", a.net)
	}
	if len(a.Containers) != len(places) {
		t.Errorf("containers: %+v", a.Containers)
	}
	for n := range places {
		x := a.Containers[id64(n)[:12]]
		if x.CPU != 1446641450 || x.Memory <= 0 || x.Memory >= 61333504 || x.Limit != 0 {
			t.Errorf("container %d: %+v", n, x)
		}
	}

	// 15 seconds later: 6 s of CPU for the first, a limit for the second, and
	// the third is gone. A new one has had 3 s.
	tr.put("/sys/fs/cgroup/"+places[1]+"/cpu.stat", "usage_usec 1452641450\n")
	tr.put("/sys/fs/cgroup/"+places[2]+"/memory.max", "268435456\n")
	os.RemoveAll(filepath.Join(tr.root, "sys/fs/cgroup", places[3]))
	tr.put("/sys/fs/cgroup/docker/"+id64(9)+"/cpu.stat", "usage_usec 3000000\n")
	r.round = mountsEvery - 1 // as if a minute was over
	b := r.Read(at.Add(15 * time.Second))
	s := Between(a, b, 1000, 15)
	if u := s.Containers[id64(1)[:12]]; u.CPU != 5 {
		t.Errorf("CPU of one: %v", u.CPU)
	}
	if u := s.Containers[id64(2)[:12]]; u.CPU != 0 || u.Limit != 256<<20 {
		t.Errorf("limit: %+v", u)
	}
	if u := s.Containers[id64(9)[:12]]; u.CPU != 2.5 {
		t.Errorf("CPU of a new one: %v", u.CPU)
	}
	if _, ok := s.Containers[id64(3)[:12]]; ok || len(s.Containers) != 5 {
		t.Errorf("%+v", s.Containers)
	}
	if s.At != 1000 || s.Step != 15 || s.CPU != 0 || s.Memory != a.Memory-a.Available || len(s.Disks) != 2 {
		t.Errorf("%+v", s)
	}
}

func TestRates(t *testing.T) {
	tr := tree{t, t.TempDir()}
	tr.put("/proc/stat", "cpu  100 0 100 700 100 0 0 0 50 0\ncpu0 1 1\ncpu1 1 1\nbtime 1700000000\n")
	tr.put("/proc/meminfo", "MemTotal: 1000 kB\nMemFree: 1 kB\nMemAvailable:    400 kB\nSwapTotal: 100 kB\nSwapFree: 40 kB\n")
	tr.put("/proc/loadavg", "1.50 1 1 1/100 5\n")
	tr.put("/proc/diskstats", "8 0 sda 1 1 1000 1 1 1 2000 1 1\n8 1 sda1 1 1 1000 1 1 1 2000 1 1\n253 0 dm-0 1 1 1000 1 1 1 2000 1 1\n")
	tr.dir("/sys/block/sda/device")
	tr.dir("/sys/block/dm-0")
	// As in a container: no interface has a device.
	tr.put("/proc/net/dev", "h|\nh|\n    lo: 5 0 0 0 0 0 0 0 5 0\n  eth0:1000 0 0 0 0 0 0 0 3000 0 0 0 0 0 0 0\n veth12: 9 0 0 0 0 0 0 0 9 0\n")
	r := reader(tr)
	at := time.Now()
	a := r.Read(at)
	tr.put("/proc/stat", "cpu  130 0 110 750 110 0 0 0 80 0\ncpu0 1 1\ncpu1 1 1\nbtime 1700000000\n")
	tr.put("/proc/diskstats", "8 0 sda 1 1 1100 1 1 1 2010 1 1\n8 1 sda1 1 1 9000 1 1 1 9000 1 1\n")
	tr.put("/proc/net/dev", "h|\nh|\n  eth0:2000 0 0 0 0 0 0 0 100 0 0 0 0 0 0 0\n")
	s := Between(a, r.Read(at.Add(10*time.Second)), 7, 15)
	want := probe.Sample{At: 7, Step: 15, CPU: 40, Load: 1.5, Memory: 600 << 10, Swap: 60 << 10, Read: 5120, Write: 512, NetIn: 100}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("%+v\nwant %+v", s, want)
	}
	// Two at the same time make no figures, and nothing falls over.
	Between(a, a, 7, 15)
	Between(Reading{}, a, 7, 15)
}

func TestNothingThere(t *testing.T) {
	r := reader(tree{t, t.TempDir()})
	a := r.Read(time.Now())
	r.Facts()
	if a.Cores != 1 || len(a.Containers) != 0 {
		t.Errorf("%+v", a)
	}
}

func TestContainerID(t *testing.T) {
	id := strings.Repeat("0123456789abcdef", 4)
	for name, want := range map[string]string{
		id: id[:12], "docker-" + id + ".scope": id[:12], "system.slice:docker:" + id: id[:12],
		"libpod-conmon-" + id + ".scope": "", "x" + id: "", id[1:]: "", strings.ToUpper(id): "", "docker.service": "", "": "",
	} {
		if got := containerID(name); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	if unescape(`/mnt/my\040disk\`) != `/mnt/my disk\` {
		t.Error(unescape(`/mnt/my\040disk\`))
	}
}

func FuzzParse(f *testing.F) {
	f.Add("cpu  1 2 3 4\ncpu0 1\nbtime 5\n", "8 0 sda 1 1 1000 1 1 1 2000 1 1", "eth0: 1 2 3 4 5 6 7 8 9", "26 1 253:1 / / rw shared:1 - ext4 /dev/root rw")
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, stat, disk, net, mounts string) {
		tr := tree{t, dir}
		tr.put("/proc/stat", stat)
		tr.put("/proc/meminfo", stat)
		tr.put("/proc/diskstats", disk)
		tr.put("/proc/net/dev", net)
		tr.put("/proc/self/mountinfo", mounts)
		tr.dir("/sys/block/sda/device")
		r := reader(tr)
		at := time.Now()
		s := Between(r.Read(at), r.Read(at.Add(time.Second)), 1, 15)
		if s.CPU < 0 || s.CPU > 100 || s.Memory < 0 || s.Read < 0 {
			t.Errorf("%+v", s)
		}
	})
}
