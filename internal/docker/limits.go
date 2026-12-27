package docker

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// minMemory is the least that Docker gives.
const minMemory = 6 << 20

// afterForce is how long a container that was given less than it uses gets
// to end, before its state is read. Tests shorten it.
var afterForce = 700 * time.Millisecond

// LimitsRequest is the body of PATCH …/limits. What is left out stays as it
// is, and 0 is no limit.
type LimitsRequest struct {
	Memory *int64   `json:"memory"` // bytes
	CPUs   *float64 `json:"cpus"`
	// Force allows less memory than the container uses now, which can end
	// it.
	Force bool `json:"force"`
}

// Limited is the answer: the container after it.
type Limited struct {
	Acted
	// Notes are what else there is to know, in plain sentences.
	Notes []string `json:"notes"`
}

// machineRoom is what Docker's machine has.
type machineRoom struct {
	Memory int64 `json:"MemTotal"`
	CPUs   int   `json:"NCPU"`
}

func roomOf(ctx context.Context, cl *Client) (machineRoom, error) {
	var r machineRoom
	err := cl.Get(ctx, "/info", nil, &r)
	return r, err
}

// fits says why a machine cannot give so much.
func (r machineRoom) fits(memory int64, cpus float64) error {
	switch {
	case memory != 0 && memory < minMemory:
		return ctlBad("Docker gives a container 6 MB of memory at least.")
	case r.Memory > 0 && memory > r.Memory:
		return ctlBad("Docker's machine has %s of memory: the limit cannot be more.", bytesText(r.Memory))
	case math.IsNaN(cpus) || cpus < 0 || cpus > 0 && cpus < 0.01:
		return ctlBad("The CPU limit is 0.01 cores at least.")
	case r.CPUs > 0 && cpus > float64(r.CPUs):
		return ctlBad("Docker's machine has %d cores: the limit cannot be more.", r.CPUs)
	}
	return nil
}

// limitChange is what Docker is sent. For Docker a 0 there is "leave it", so a
// limit that a container has cannot be taken away: the most it can get is all
// of the machine.
type limitChange struct {
	Memory     int64 `json:",omitempty"`
	MemorySwap int64 `json:",omitempty"`
	NanoCpus   int64 `json:",omitempty"`
	CpuPeriod  int64 `json:",omitempty"`
	CpuQuota   int64 `json:",omitempty"`
}

// memoryChange fills in the memory. Docker's MemorySwap is memory and swap
// together, and it refuses a memory limit above it, so both go along.
func (u *limitChange) memoryChange(b *ctlBox, want int64, r machineRoom) {
	mem, swap := b.HostConfig.Memory, b.HostConfig.MemorySwap
	none := mem == 0 || mem >= r.Memory
	if want == 0 {
		if none {
			return
		}
		want = r.Memory
	}
	u.Memory = want
	switch {
	case mem > 0 && swap == mem:
		u.MemorySwap = want // no swap stays no swap
	case mem > 0 && swap == -1:
		// Any swap stays that. It cannot become that: Docker takes a -1,
		// and then does not pass it on.
		u.MemorySwap = -1
	case none || swap == 0 || swap == 2*mem:
		u.MemorySwap = 2 * want // what docker run -m does
	default:
		// The swap on top of the memory stays as large as it was.
		u.MemorySwap = want + max(0, swap-mem)
	}
}

// cpuChange fills in the CPU, in the way the container already has it:
// Docker takes one of them only.
func (u *limitChange) cpuChange(b *ctlBox, want float64, r machineRoom) {
	if b.HostConfig.CpuPeriod > 0 || b.HostConfig.CpuQuota != 0 {
		if u.CpuPeriod, u.CpuQuota = b.period(), int64(math.Round(want*float64(b.period()))); want == 0 {
			u.CpuQuota = -1 // here Docker does have a word for no limit
		}
		return
	}
	if want == 0 && b.HostConfig.NanoCpus == 0 {
		return
	}
	if want == 0 {
		want = float64(r.CPUs)
	}
	u.NanoCpus = int64(math.Round(want * 1e9))
}

// setLimits changes the limits of the container ref.
func (c *Control) setLimits(ctx context.Context, ref string, q LimitsRequest, by string) (Limited, error) {
	if q.Memory == nil && q.CPUs == nil {
		return Limited{}, ctlBad("Say what to change: memory in bytes, or cpus. 0 is no limit.")
	}
	leave, err := c.turns.join("the limits of a container are being changed")
	if err != nil {
		return Limited{}, err
	}
	defer leave()
	cl, err := c.client()
	if err != nil {
		return Limited{}, err
	}
	base := context.WithoutCancel(ctx)
	ctx, cancel := context.WithTimeout(base, askFor)
	defer cancel()
	b, err := c.find(ctx, cl, ref)
	if err != nil {
		return Limited{}, err
	}
	r, err := roomOf(ctx, cl)
	if err != nil {
		return Limited{}, err
	}
	if r.Memory <= 0 || r.CPUs <= 0 {
		return Limited{}, ctlRefuse(http.StatusBadGateway, "docker", "Docker does not say how much its machine has.")
	}
	out := Limited{Notes: []string{}}
	var u limitChange
	var did []string
	if q.Memory != nil {
		if err := r.fits(*q.Memory, 0); err != nil {
			return Limited{}, err
		}
		if *q.Memory > 0 && b.state() != StateStopped {
			used, err := memoryUsed(ctx, cl, b.ID)
			if err != nil {
				return Limited{}, err
			}
			if used > *q.Memory {
				if !q.Force {
					e := ctlRefuse(http.StatusConflict, "below_use", "%s uses %s now, more than %s. Docker may end it at once. Send \"force\": true to do it all the same.",
						b.name(), bytesText(used), bytesText(*q.Memory))
					e.MemoryUsed = used
					return Limited{}, e
				}
				out.Notes = append(out.Notes, fmt.Sprintf("It used %s, more than its new limit, so Docker may end it.", bytesText(used)))
			}
		}
		u.memoryChange(b, *q.Memory, r)
		did = append(did, limitText("memory", *q.Memory > 0, bytesText(*q.Memory)))
	}
	if q.CPUs != nil {
		if err := r.fits(0, *q.CPUs); err != nil {
			return Limited{}, err
		}
		u.cpuChange(b, *q.CPUs, r)
		did = append(did, limitText("CPU", *q.CPUs > 0, coresText(*q.CPUs)))
	}
	if u != (limitChange{}) {
		var said struct{ Warnings []string }
		err := cl.Do(ctx, http.MethodPost, "/containers/"+b.ID+"/update", nil, u, &said)
		c.Engine.Refresh()
		if err != nil {
			c.record(b.name(), "Could not change the limits", by, "", err)
			return Limited{}, err
		}
		for _, w := range said.Warnings {
			out.Notes = append(out.Notes, "Docker says: "+c.words(w))
		}
		c.record(b.name(), "Changed the limits", by, strings.Join(did, ", "), nil)
		if u.Memory == r.Memory && q.Memory != nil && *q.Memory == 0 || u.NanoCpus > 0 && *q.CPUs == 0 {
			out.Notes = append(out.Notes, "Docker cannot take a limit away from a container that has one, so it may now use all that Docker's machine has. A new container starts without one.")
		}
		if q.Force && len(out.Notes) > 0 {
			select {
			case <-time.After(afterForce):
			case <-c.ctx.Done():
			}
		}
	}
	if out.Acted, err = c.after(base, cl, b.ID); err != nil {
		return Limited{}, err
	}
	// All of the machine is no limit.
	if out.MemLimit >= r.Memory {
		out.MemLimit = 0
	}
	if out.CPULimit >= float64(r.CPUs) {
		out.CPULimit = 0
	}
	return out, nil
}

// memoryUsed is what a running container uses now, as docker stats has it:
// without the files that the kernel only keeps at hand.
func memoryUsed(ctx context.Context, cl *Client, id string) (int64, error) {
	var s struct {
		Memory struct {
			Usage int64
			Stats struct {
				V2 int64 `json:"inactive_file"`
				V1 int64 `json:"total_inactive_file"`
			}
		} `json:"memory_stats"`
	}
	if err := cl.Get(ctx, "/containers/"+id+"/stats", url.Values{"stream": {"0"}, "one-shot": {"1"}}, &s); err != nil {
		return 0, err
	}
	m := s.Memory
	cache := m.Stats.V1
	if cache == 0 {
		cache = m.Stats.V2
	}
	if cache < m.Usage {
		return m.Usage - cache, nil
	}
	return m.Usage, nil
}

func limitText(of string, some bool, much string) string {
	if !some {
		return "no limit on " + of
	}
	return of + " " + much
}

// bytesText is n in the units docker run -m takes: 512 MB is 512<<20.
func bytesText(n int64) string {
	f, unit := float64(n), "B"
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		if f < 1024 {
			break
		}
		f, unit = f/1024, u
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", f), ".0") + " " + unit
}

func coresText(n float64) string {
	if n == 1 {
		return "1 core"
	}
	return fmt.Sprintf("%g cores", n)
}
