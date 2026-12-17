package failed_job_resource

import (
	"context"

	laravel "go.laravel.com"
	"go.laravel.com/queue"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
)

// Live returns the listener that refreshes the open Failed jobs tables when a
// job fails. Register it in Options.Listeners:
//
//	Listeners: append(listeners.All, failed_job_resource.Live()...),
//
// Jobs fail in the queue's workers, whose refreshes reach a browser through a
// relay: see iridiumlaravel's Plugin.RelayDatabase.
func Live() []laravel.Listener {
	return []laravel.Listener{laravel.Listen(refreshFailedJobs)}
}

func refreshFailedJobs(ctx context.Context, _ queue.JobFailed) error {
	// Laravel stops at a listener's first error, and a failed refresh
	// shouldn't stop the app's own listeners.
	if err := iridiumlaravel.Refresh(ctx, tableID); err != nil {
		laravel.Report(ctx, err)
	}
	return nil
}
