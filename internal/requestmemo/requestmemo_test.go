package requestmemo

import (
	"context"
	"errors"
	"testing"
)

func TestDoRunsOncePerKeyInARequest(t *testing.T) {
	ctx := With(context.Background())
	runs := 0
	count := func() (int, error) { runs++; return runs, nil }
	for range 3 {
		if got, err := Do(ctx, "a", count); got != 1 || err != nil {
			t.Fatalf("Do(a) = %d, %v; want 1, nil", got, err)
		}
	}
	if got, _ := Do(ctx, "b", count); got != 2 {
		t.Errorf("Do(b) = %d; want a run of its own", got)
	}
	if With(ctx) != ctx {
		t.Error("With replaced the request's memo")
	}
	if got, _ := Do(With(context.Background()), "a", count); got != 3 {
		t.Errorf("another request's Do(a) = %d; want a run of its own", got)
	}
}

func TestDoKeepsTheError(t *testing.T) {
	ctx := With(context.Background())
	failed := errors.New("failed")
	runs := 0
	fail := func() (string, error) { runs++; return "", failed }
	for range 2 {
		if _, err := Do(ctx, "a", fail); !errors.Is(err, failed) {
			t.Fatalf("Do = %v", err)
		}
	}
	if runs != 1 {
		t.Errorf("fn ran %d times", runs)
	}
}

func TestDoWithoutAMemoRunsEachTime(t *testing.T) {
	runs := 0
	for range 2 {
		_, _ = Do(context.Background(), "a", func() (int, error) { runs++; return runs, nil })
	}
	if runs != 2 {
		t.Errorf("fn ran %d times without a memo; want 2", runs)
	}
}

// A call back into Do for the key being worked out gets ErrRunning instead
// of waiting for itself; once done, the value is kept.
func TestDoRefusesACallForTheKeyItIsWorkingOut(t *testing.T) {
	ctx := With(context.Background())
	var inner error
	got, err := Do(ctx, "a", func() (int, error) {
		_, inner = Do(ctx, "a", func() (int, error) { return 2, nil })
		return 1, nil
	})
	if got != 1 || err != nil || !errors.Is(inner, ErrRunning) {
		t.Fatalf("Do = %d, %v; the inner call = %v, want ErrRunning", got, err, inner)
	}
	if got, err := Do(ctx, "a", func() (int, error) { return 3, nil }); got != 1 || err != nil {
		t.Errorf("after the run, Do = %d, %v; want the kept 1", got, err)
	}
}

// A fn that panics leaves nothing behind: the next call runs again.
func TestDoForgetsAPanickingRun(t *testing.T) {
	ctx := With(context.Background())
	func() {
		defer func() { _ = recover() }()
		_, _ = Do(ctx, "a", func() (int, error) { panic("boom") })
	}()
	if got, err := Do(ctx, "a", func() (int, error) { return 4, nil }); got != 4 || err != nil {
		t.Errorf("after a panic, Do = %d, %v; want a new run", got, err)
	}
}
