package failed_job_resource

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/queue"

	"github.com/goiridium/iridium/core/context/ctxbase"
	"github.com/goiridium/iridium/core/notification"
)

// refusal is why a job wasn't retried, in words for the user.
type refusal string

func (r refusal) Error() string { return string(r) }

const (
	isGone      refusal = "it was already retried or deleted"
	isRetrying  refusal = "it is being retried already"
	isCancelled refusal = "its batch was cancelled, so the queue would drop it without running it"
	isHeld      refusal = "it is a unique job, and another one is waiting or running"
	isReported  refusal = "of an error, which the app's log has"
)

// retry puts a failed job back on the queue it failed on, as queue:retry
// does. Laravel pushes the job before it forgets the failure, so two retries
// at once could run it twice: the lock lets one through, and the other then
// finds the job gone.
func retry(ctx context.Context, id queue.JobID) error {
	ran, err := cache.Lock("iridium-laravel:retry-failed-job:"+string(id), time.Minute).
		Run(ctx, func(ctx context.Context) error { return retryLocked(ctx, id) })
	if err == nil && !ran {
		return isRetrying
	}
	return err
}

func retryLocked(ctx context.Context, id queue.JobID) error {
	store := queue.From(ctx).Failed()
	if store == nil {
		return isGone
	}
	job, ok, err := store.Find(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return isGone
	}
	if queue.From(ctx).CheckConnection(job.Connection) != nil {
		return refusal("its queue connection, " + job.Connection + ", isn't configured any more")
	}
	cancelled, err := batchCancelled(ctx, job)
	if err != nil {
		return err
	}
	if cancelled {
		return isCancelled
	}
	err = queue.Retry(ctx, job)
	// Laravel has no error type for a held lock, only these words.
	if err != nil && strings.HasSuffix(err.Error(), "holds its unique lock") {
		return isHeld
	}
	return err
}

// batchCancelled reports whether job belongs to a cancelled batch. A worker
// skips the jobs of one, and Laravel has forgotten the failure by then, so
// retrying such a job would lose it.
func batchCancelled(ctx context.Context, job queue.FailedJob) (bool, error) {
	var p struct {
		Batch queue.BatchID `json:"batch"`
	}
	// Retry answers for a payload that can't be read.
	if json.Unmarshal(job.Payload, &p) != nil || p.Batch == "" {
		return false, nil
	}
	batch, ok, err := queue.FindBatch(ctx, p.Batch)
	if err != nil || !ok {
		return false, err
	}
	return batch.Cancelled(), nil
}

// retryJobs retries jobs, the oldest failure first as queue:retry all does,
// and tells the user how it went. A job that can't be retried doesn't stop
// the others.
func retryJobs(ctx ctxbase.CustomContext, jobs []FailedJob) (retried int) {
	c := ctx.GetRequest().Context()
	jobs = slices.Clone(jobs)
	slices.SortStableFunc(jobs, func(a, b FailedJob) int { return a.FailedAt.Compare(b.FailedAt) })

	var why []refusal
	refused := map[refusal]int{}
	for _, job := range jobs {
		err := retry(c, queue.JobID(job.ID))
		if err == nil {
			retried++
			continue
		}
		reason, ok := errors.AsType[refusal](err)
		if !ok {
			laravel.Report(c, fmt.Errorf("retrying the failed job %s: %w", job.ID, err))
			reason = isReported
		}
		if refused[reason]++; refused[reason] == 1 {
			why = append(why, reason)
		}
	}

	switch {
	case len(jobs) == 1 && retried == 1:
		notification.New("Job retried").Success().Send(ctx)
	case len(jobs) == 1:
		notification.New("The job wasn't retried").Danger().Description("Because " + string(why[0]) + ".").Send(ctx)
	case retried == len(jobs):
		notification.New(fmt.Sprintf("%d jobs retried", retried)).Success().Send(ctx)
	default:
		var lines []string
		for _, reason := range why {
			lines = append(lines, fmt.Sprintf("%d not retried, because %s.", refused[reason], reason))
		}
		notification.New(fmt.Sprintf("%d of %d jobs retried", retried, len(jobs))).Warning().
			Description(strings.Join(lines, " ")).Send(ctx)
	}
	return retried
}
