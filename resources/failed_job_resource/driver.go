package failed_job_resource

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"go.laravel.com/queue"

	"github.com/goiridium/iridium/core/driver"
	"github.com/goiridium/iridium/core/driver/slicedriver"
)

// Driver reads the failed jobs of the app whose request it serves, and
// deletes them. Laravel lists every failed job at once, payloads included, so
// a query loads them all, then searches, sorts and pages them in memory. An
// app that keeps no failed jobs has none.
func Driver() driver.IDriver[FailedJob] { return failedJobs{} }

type failedJobs struct{}

// errWrite answers a create or an update: Laravel's workers record the failed
// jobs.
var errWrite = errors.New("failed_job_resource: failed jobs can't be created or changed, only retried and deleted")

func (failedJobs) Query(ctx context.Context, q driver.Query) (*driver.Page[FailedJob], error) {
	jobs, err := all(ctx)
	if err != nil {
		return nil, err
	}
	return slicedriver.New(&jobs, nil).Query(ctx, q)
}

func (failedJobs) FindByID(ctx context.Context, id string, _ ...string) (*FailedJob, error) {
	if store := queue.From(ctx).Failed(); store != nil {
		found, ok, err := store.Find(ctx, queue.JobID(id))
		if err != nil {
			return nil, err
		}
		if ok {
			job := failedJob(found)
			return &job, nil
		}
	}
	return nil, fmt.Errorf("failed job %q: %w", id, driver.ErrNotFound)
}

// FindByIDs finds a bulk action's selection with one query: each job once, in
// the order of ids, without those that are gone.
func (failedJobs) FindByIDs(ctx context.Context, ids []string, _ ...string) ([]*FailedJob, error) {
	jobs, err := all(ctx)
	if err != nil {
		return nil, err
	}
	var found []*FailedJob
	for _, id := range ids {
		i := slices.IndexFunc(jobs, func(j FailedJob) bool { return j.ID == id })
		if i >= 0 && !slices.Contains(found, &jobs[i]) {
			found = append(found, &jobs[i])
		}
	}
	return found, nil
}

// LookupDriver is the driver FindByIDs looks jobs up for: d (see
// driver.IFindByIDs).
func (d failedJobs) LookupDriver() driver.IDriver[FailedJob] { return d }

// Delete forgets failed jobs. One that is gone already stays gone.
func (failedJobs) Delete(ctx context.Context, jobs ...*FailedJob) error {
	store := queue.From(ctx).Failed()
	if store == nil {
		return nil
	}
	for _, job := range jobs {
		if _, err := store.Forget(ctx, queue.JobID(job.ID)); err != nil {
			return err
		}
	}
	return nil
}

func (failedJobs) Create(context.Context, ...*FailedJob) ([]*FailedJob, error) { return nil, errWrite }
func (failedJobs) Update(context.Context, ...*FailedJob) ([]*FailedJob, error) { return nil, errWrite }
func (failedJobs) Upsert(context.Context, ...*FailedJob) ([]*FailedJob, error) { return nil, errWrite }

// all is every failed job, the latest first.
func all(ctx context.Context) ([]FailedJob, error) {
	store := queue.From(ctx).Failed()
	if store == nil {
		return nil, nil
	}
	found, err := store.All(ctx)
	if err != nil {
		return nil, err
	}
	jobs := make([]FailedJob, len(found))
	for i, job := range found {
		jobs[i] = failedJob(job)
	}
	return jobs, nil
}
