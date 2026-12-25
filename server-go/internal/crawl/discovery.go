package crawl

import "context"

func (r *Runtime) RunDiscovery(parent context.Context, kind string, ids []int64) (int64, error) {
	return r.runDiscovery(parent, kind, "scheduled", ids)
}

func (r *Runtime) RunHumbleBackfill(parent context.Context, ids []int64) (int64, error) {
	return r.runDiscovery(parent, "hb_backfill", "automatic", ids)
}

func (r *Runtime) runDiscovery(parent context.Context, kind, trigger string, ids []int64) (int64, error) {
	ctx, release, e := r.begin(parent)
	if e != nil {
		return 0, e
	}
	defer r.dispatchPending(parent)
	defer release()
	regions, e := r.planner.Regions(ctx, nil)
	if e != nil {
		return 0, e
	}
	ids, e = r.planner.ResolveScope(ctx, "appids", ids)
	if e != nil {
		return 0, e
	}
	tasks := makeBatches(ids, regions)
	if len(tasks) == 0 {
		return 0, nil
	}
	id, _, e := r.runJob(ctx, 0, kind, "appids", "", trigger, tasks, regions, nil)
	return id, e
}
