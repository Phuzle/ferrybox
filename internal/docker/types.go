package docker

import "time"

// Health is how Docker is, as far as this machine can tell.
type Health string

const (
	// Healthy: Docker answers.
	Healthy Health = "healthy"
	// Unreachable: Docker runs in its virtual machine, and only the way to it
	// from here is broken. Containers go on.
	Unreachable Health = "unreachable"
	// Fault: the virtual machine is up, and Docker in it does not answer
	// either; or it cannot be told.
	Fault Health = "fault"
	// Stopped: the virtual machine is not running.
	Stopped Health = "stopped"
	// Absent: there is no Docker on this machine that ferrybox knows of.
	Absent Health = "absent"
	// NoPermission: Docker runs on a server, and the user that ferrybox logs
	// in as may not use it.
	NoPermission Health = "no_permission"
	// Checking: not asked yet.
	Checking Health = "checking"
)

// Kinds of places.
const (
	KindLocal  = "local"
	KindServer = "server"
)

// Status is the body of GET /v1/docker.
type Status struct {
	Health Health `json:"health"`
	// Kind is "local" for this computer's Docker, "server" for one on a server.
	Kind string `json:"kind"`
	// Since is when it became so.
	Since time.Time `json:"since"`
	// Why says what was seen, in plain words; "" when healthy.
	Why string `json:"why,omitempty"`
	// Evidence are the checks behind it, for `ferrybox docker diagnose`.
	Evidence []Check `json:"evidence"`
	Socket   string  `json:"socket"`
	// Provider is "colima", "server", or "other" for a Docker that is just there.
	Provider string `json:"provider"`
	// Profile is Colima's.
	Profile string `json:"profile,omitempty"`
	Version string `json:"version,omitempty"`
	// Machine is what Docker runs on; nil before the first reading. While
	// Docker does not answer it is the last one, and At says from when.
	Machine *Machine  `json:"machine"`
	At      time.Time `json:"at"`
}

// Check is one thing that was tried.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Machine is the virtual machine, or this computer where Docker runs on it.
type Machine struct {
	CPUs       int     `json:"cpus"`
	CPU        float64 `json:"cpu"` // percent of all of them
	Memory     int64   `json:"memory"`
	MemoryUsed int64   `json:"memory_used"`
	Disk       int64   `json:"disk,omitempty"`
	DiskUsed   int64   `json:"disk_used,omitempty"`
	Arch       string  `json:"arch"`
	// ContainersOnly: CPU and MemoryUsed are what all containers use
	// together. The rest of a server is not measured.
	ContainersOnly bool `json:"containers_only,omitempty"`
}

// Container states, as the dashboard shows them.
const (
	StateRunning    = "running"
	StateStopped    = "stopped"
	StateRestarting = "restarting"
	StateUnhealthy  = "unhealthy"
	StatePaused     = "paused"
)

// Container is one container and what it uses now.
type Container struct {
	ID    string `json:"id"` // 64 hex digits
	Name  string `json:"name"`
	Image string `json:"image"`
	// Project and Service are Compose's.
	Project string `json:"project,omitempty"`
	Service string `json:"service,omitempty"`
	State   string `json:"state"`
	// Since is when it started, or stopped.
	Since time.Time `json:"since"`
	Exit  *int      `json:"exit,omitempty"` // of a stopped one
	// OOMKilled: Docker says that it last ended for memory. It forgets when
	// the container starts again.
	OOMKilled bool   `json:"oom_killed,omitempty"`
	Restarts  int    `json:"restarts"`
	Restart   string `json:"restart"` // the restart rule: no, on-failure, unless-stopped, always
	Ports     []Port `json:"ports"`
	// DependsOn are the names of the containers it needs (Compose).
	DependsOn []string `json:"depends_on"`
	// Usage is nil for one that does not run, and before the first reading.
	Usage    *Usage  `json:"usage"`
	MemPeak  int64   `json:"mem_peak"` // the most in 30 days
	MemLimit int64   `json:"mem_limit,omitempty"`
	CPULimit float64 `json:"cpu_limit,omitempty"` // cores
	Written  int64   `json:"written"`             // what it wrote inside itself
	LogSize  int64   `json:"log_size,omitempty"`
	LogCap   int64   `json:"log_cap,omitempty"`
	// Temporary marks a test container (label ferrybox.temporary, or one of
	// testcontainers').
	Temporary bool `json:"temporary,omitempty"`
	// tests is set for one that testcontainers made.
	tests *testMark
	// Protected: no rule stops it. It holds data others need, such as a
	// database, or the user said so.
	Protected bool `json:"protected,omitempty"`
}

// Port is a port of Docker's computer that leads into a container.
type Port struct {
	Host      int    `json:"host,omitempty"` // 0: not published
	Container int    `json:"container"`
	Protocol  string `json:"protocol"`
	// Open: other computers can reach it, not only that one.
	Open bool `json:"open,omitempty"`
}

// Usage is one reading.
type Usage struct {
	At        time.Time `json:"at"`
	CPU       float64   `json:"cpu"` // percent of one core
	Memory    int64     `json:"memory"`
	NetIn     float64   `json:"net_in"` // bytes a second
	NetOut    float64   `json:"net_out"`
	DiskRead  float64   `json:"disk_read"`
	DiskWrite float64   `json:"disk_write"`
}

// Containers is the body of GET /v1/docker/containers.
type Containers struct {
	Health Health `json:"health"`
	// At is when this was read. While Docker does not answer it is the last
	// known list.
	At         time.Time   `json:"at"`
	Containers []Container `json:"containers"`
}

// Series is the body of the history routes. Points are Step apart from From;
// a nil value is a time nobody measured.
type Series struct {
	From   time.Time  `json:"from"`
	Step   int64      `json:"step"` // seconds
	CPU    []*float64 `json:"cpu"`
	Memory []*float64 `json:"memory"`
	NetIn  []*float64 `json:"net_in,omitempty"`
	NetOut []*float64 `json:"net_out,omitempty"`
}
