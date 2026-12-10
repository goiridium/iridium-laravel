package laravelfiles

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"go.laravel.com/storage"
)

// Sweep deletes the uploads waiting on the drivers' temp disks that were
// last changed more than olderThan ago: uploads abandoned before their form
// was saved. The plugin runs it hourly in each server, with Iridium's own.
func Sweep(ctx context.Context, olderThan time.Duration) error {
	cutoff := time.Now().Add(-olderThan)
	swept := map[string]bool{}
	var failed []error
	drivers.Range(func(_, v any) bool {
		temp := v.(*Driver).temp
		if !swept[temp] {
			swept[temp] = true
			failed = append(failed, sweep(ctx, storage.Use(temp), cutoff))
		}
		return true
	})
	return errors.Join(failed...)
}

func sweep(ctx context.Context, disk *storage.Disk, cutoff time.Time) error {
	var failed []error
	for file, err := range disk.AllFiles(ctx, TempPrefix) {
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return errors.Join(append(failed, err)...)
		}
		meta, err := disk.Stat(ctx, file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			failed = append(failed, err)
			continue
		}
		if meta.LastModified.IsZero() || !meta.LastModified.Before(cutoff) {
			continue
		}
		if err := ignoreMissing(disk.Delete(ctx, file)); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}
