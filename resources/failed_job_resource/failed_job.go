package failed_job_resource

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"
	"time"

	"go.laravel.com/queue"
)

// FailedJob is a job Laravel's queue gave up on, as the pages show it.
type FailedJob struct {
	ID string
	// Job is the job's registered name, without the app/ that the names of
	// the app's own jobs start with, as queue:failed prints it.
	Job string
	// Queue is the connection and the queue the job failed on, such as
	// redis:emails.
	Queue string
	// Error is the error that failed the job for good.
	Error    string
	FailedAt time.Time

	// payload is the job as Laravel queued it. It can hold personal data, so
	// it stays out of the exported fields, which tables and forms render:
	// only the Payload card shows any of it (see ShowPayload).
	payload []byte
}

func failedJob(j queue.FailedJob) FailedJob {
	return FailedJob{
		ID:       string(j.ID),
		Job:      strings.TrimPrefix(j.Name(), "app/"),
		Queue:    j.Connection + ":" + j.Queue,
		Error:    j.Error,
		FailedAt: j.FailedAt,
		payload:  j.Payload,
	}
}

// headline is the first line of the job's error, for the table.
func (j *FailedJob) headline() string {
	line, _, _ := strings.Cut(strings.TrimSpace(j.Error), "\n")
	return strings.TrimSpace(line)
}

// data is the job's own fields as indented JSON, or "" for a payload that
// can't be read. The payload's other parts stay out: the rest of the job's
// chain, and the context values Laravel carries with it, some of them hidden
// from its own logs.
func (j *FailedJob) data() string {
	var p struct {
		Data jsontext.Value `json:"data"`
	}
	if json.Unmarshal(j.payload, &p) != nil || p.Data.Indent(jsontext.WithIndent("  ")) != nil {
		return ""
	}
	return string(p.Data)
}
