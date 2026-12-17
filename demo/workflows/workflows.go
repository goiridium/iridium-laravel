// Package workflows holds the app's workflows. The admin panel's Workflow
// runs page lists their runs, and filters them by this list.
package workflows

var All = []any{
	PromotePost{},
	ReviewPost{},
}
