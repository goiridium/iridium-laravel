package workflow_run_resource

import (
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"go.laravel.com/workflow"

	"github.com/goiridium/iridium/core/collections"
)

// WorkflowRun is a run of one of the app's workflows, as the pages show it.
type WorkflowRun struct {
	ID string
	// Workflow is the workflow's registered name, as label shows it.
	Workflow string
	Status   workflow.Status
	// Queue is the connection and the queue that advance the run, such as
	// redis:workflows.
	Queue string
	// Attributes are the run's labels, by name.
	Attributes []collections.Pair[string, string]
	// Error is the error that failed the run, or the reason it was cancelled.
	Error      string
	CreatedAt  time.Time
	FinishedAt time.Time // zero until it ends
	// WakeAt is when an unfinished run goes on, or zero while it waits for a
	// value.
	WakeAt time.Time
	Steps  []Step // only on the run's own page

	// purged is whether Laravel deleted the run's data when it ended, as
	// workflow.PurgeWhenFinished asks: its input, output and errors. Such a
	// run can't be retried.
	purged bool

	// input and output can hold personal data, so they stay out of the
	// exported fields, which tables and forms render: only the Data card
	// shows them (see ShowData).
	input, output string
}

// Step is a step, a sleep, a wait or an inbox read of a run, as its page
// shows it.
type Step struct {
	Name   string
	Kind   string
	Status workflow.Status
	Tries  string // "" for anything but a step
	Took   string // "" until it ends
	Error  string
}

// internalAttributes is how the attributes the plugin keeps on runs for
// itself start, such as iridiumlaravel.StartWorkflow's.
const internalAttributes = "iridium."

func workflowRun(r workflow.RunRecord, entries ...workflow.Entry) WorkflowRun {
	run := WorkflowRun{
		ID:         string(r.ID),
		Workflow:   label(r.Workflow),
		Status:     r.Status,
		Queue:      r.Connection + ":" + r.Queue,
		Error:      r.Error,
		CreatedAt:  r.CreatedAt,
		FinishedAt: r.FinishedAt,
		purged:     r.Purge && r.Status.Ended(),
		input:      r.Input,
		output:     r.Output,
	}
	if !r.Status.Ended() {
		run.WakeAt = r.WakeAt
	}
	for _, name := range slices.Sorted(maps.Keys(r.Attributes)) {
		if !strings.HasPrefix(name, internalAttributes) {
			run.Attributes = append(run.Attributes, collections.Pair[string, string]{Key: name, Value: r.Attributes[name]})
		}
	}
	for _, e := range entries {
		step := Step{Name: e.Name, Kind: string(e.Kind), Status: e.Status, Error: e.Error}
		if e.Kind == workflow.KindStep {
			step.Tries = fmt.Sprint(e.Tries)
		}
		if !e.FinishedAt.IsZero() {
			step.Took = took(e.FinishedAt.Sub(e.StartedAt))
		}
		run.Steps = append(run.Steps, step)
	}
	return run
}

// label is a workflow's registered name without the app/ that the names of
// the app's own workflows start with, as workflow:list prints it.
func label(name string) string { return strings.TrimPrefix(name, "app/") }

// took is a duration as workflow:show prints one.
func took(d time.Duration) string {
	units := func(size time.Duration, name string, part time.Duration, partName string) string {
		if rest := d % size / part; rest > 0 {
			return fmt.Sprintf("%d%s %d%s", d/size, name, rest, partName)
		}
		return fmt.Sprintf("%d%s", d/size, name)
	}
	const day = 24 * time.Hour
	switch {
	case d < time.Second:
		return fmt.Sprintf("%.1fms", float64(d.Microseconds())/1000)
	case d < time.Minute:
		return fmt.Sprintf("%.2fs", d.Seconds())
	case d < time.Hour:
		return units(time.Minute, "m", time.Second, "s")
	case d < day:
		return units(time.Hour, "h", time.Minute, "m")
	}
	return units(day, "d", time.Hour, "h")
}

// attributes is the run's labels on one line, for the table.
func (r *WorkflowRun) attributes() string {
	pairs := make([]string, len(r.Attributes))
	for i, p := range r.Attributes {
		pairs[i] = p.Key + "=" + p.Value
	}
	return strings.Join(pairs, ", ")
}

const hasntFailed = "Only a failed run can be retried."

// unretryable is why the run can't be retried, or "" for one that can.
func (r *WorkflowRun) unretryable() string {
	switch {
	case r.Status != workflow.Failed:
		return hasntFailed
	case r.purged:
		return "The run's data was deleted when it failed, so it can't be retried."
	}
	return ""
}

const hasEnded = "The run has already ended."

// uncancellable is why the run can't be cancelled, or "" for one that can.
func (r *WorkflowRun) uncancellable() string {
	if r.Status.Ended() {
		return hasEnded
	}
	return ""
}

// indented is raw, a JSON value Laravel keeps for a run, on lines of its own.
func indented(raw string) string {
	value := jsontext.Value(raw)
	if value.Indent(jsontext.WithIndent("  ")) != nil {
		return raw
	}
	return string(value)
}
