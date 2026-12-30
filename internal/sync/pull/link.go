package pull

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// LinkJob makes, or makes again, a job that backs up tenant on host (an
// ssh host, "" for this machine) with its sources, and its schedule: what
// PUT /v1/sync/pulls/{tenant}, PUT …/jobs/{job} and PUT
// /v1/sync/schedules/{tenant}/{job} do, in one call. A hook for Apps (part
// 9: an app's data service gets a Sync job by itself).
//
// It never takes over a backup someone made: ours are the jobs of tenant
// that Apps made before. With none, tenant must not be in Sync at all;
// else it must be a pulled app on the same host with no job but those and
// j. The connection is named after the host and made if it is not
// there; one of that name that leads to another host is refused.
//
// All or nothing: what can be checked is checked before anything is
// written, and a first link that fails after that takes away what it made
// (the tenant, the pulled app, the connection), so it can be made again.
func (p *Puller) LinkJob(ctx context.Context, tenant, host string, j Job, t Timing, ours []string) (sc Schedule, err error) {
	st, err := p.store()
	if err != nil {
		return Schedule{}, err
	}
	conn := host
	if conn == "" {
		conn = "local"
	}
	list, err := st.Connections(ctx)
	if err != nil {
		return Schedule{}, err
	}
	found := false
	for _, c := range list {
		if c.Name == conn {
			if c.Host != host {
				return Schedule{}, invalid("the Sync connection %s leads to %s, not %s", conn, c.Host, host)
			}
			found = true
		}
	}
	a := App{Tenant: tenant, Connection: conn, Runtime: RuntimeHost}
	if err := checkApp(a); err != nil {
		return Schedule{}, err
	}
	if !protocol.ValidName(tenant) {
		return Schedule{}, invalid("%q is not a valid app name", tenant)
	}
	if err := j.checkFields(); err != nil {
		return Schedule{}, err
	}
	if err := checkJob(a, j.Sources); err != nil {
		return Schedule{}, err
	}
	if err := t.check(); err != nil {
		return Schedule{}, err
	}
	old, err := st.App(ctx, tenant)
	if errors.Is(err, ErrUnknown) {
		ours = nil // its Sync app was removed on the Sync page: made again
	} else if err != nil && len(ours) > 0 {
		return Schedule{}, err
	}
	if len(ours) == 0 {
		s := p.Sync.Store()
		if s == nil {
			return Schedule{}, errOff
		}
		if err := s.AddPulledTenant(ctx, tenant); errors.Is(err, store.ErrTenantExists) {
			return Schedule{}, invalid("Sync has an app named %s already, which this one would take over", tenant)
		} else if err != nil {
			return Schedule{}, err
		}
		madeConn := !found
		defer func() {
			if err == nil {
				return
			}
			// Background: the request may be gone, what was made must go.
			bg := context.WithoutCancel(ctx)
			_ = st.RemoveApp(bg, tenant)
			if tn, e := s.Tenant(bg, tenant); e == nil {
				_ = s.RemoveTenant(bg, tenant, tn.Created)
			}
			if madeConn {
				_ = st.RemoveConnection(bg, conn)
			}
		}()
	} else {
		if old.Connection != conn || old.Runtime != RuntimeHost {
			return Schedule{}, invalid("the Sync app %s backs up from %s, not %s", tenant, old.Host, conn)
		}
		for _, o := range old.Jobs {
			if o.Job != j.Job && !slices.Contains(ours, o.Job) {
				return Schedule{}, invalid("the Sync app %s has another job, %s, which this one did not make", tenant, o.Job)
			}
		}
	}
	if !found {
		if err := st.AddConnection(ctx, conn, host); err != nil {
			return Schedule{}, err
		}
	}
	if err := st.SetApp(ctx, a); err != nil {
		return Schedule{}, err
	}
	if err := st.SetJob(ctx, tenant, j); err != nil {
		return Schedule{}, fmt.Errorf("the Sync app %s is made, its job not: %w", tenant, err)
	}
	return p.SetSchedule(ctx, tenant, j.Job, t)
}
