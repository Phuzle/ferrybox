package pull

import "context"

// LinkJob makes, or makes again, a job that backs up tenant on host (an
// ssh host, "" for this machine) with its sources, and its schedule: what
// PUT /v1/sync/pulls/{tenant}, PUT …/jobs/{job} and PUT
// /v1/sync/schedules/{tenant}/{job} do, in one call. The connection is named
// after the host and made if it is not there. A hook for Apps (part 9: an
// app's data service gets a Sync job by itself).
func (p *Puller) LinkJob(ctx context.Context, tenant, host string, j Job, t Timing) (Schedule, error) {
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
	if !hasConnection(list, conn) {
		if err := st.AddConnection(ctx, conn, host); err != nil {
			return Schedule{}, err
		}
	}
	a := App{Tenant: tenant, Connection: conn, Runtime: RuntimeHost}
	if err := checkApp(a); err != nil {
		return Schedule{}, err
	}
	if err := p.addTenant(ctx, tenant); err != nil {
		return Schedule{}, err
	}
	if err := st.SetApp(ctx, a); err != nil {
		return Schedule{}, err
	}
	if err := st.SetJob(ctx, tenant, j); err != nil {
		return Schedule{}, err
	}
	return p.SetSchedule(ctx, tenant, j.Job, t)
}
