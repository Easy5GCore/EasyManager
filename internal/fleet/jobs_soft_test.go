package fleet

import (
	"context"
	"errors"
	"testing"

	"github.com/Easy5GCore/EasyManager/internal/jobs"
)

// A step that ends softly keeps its own state in the stored job (failed is red, skipped is neutral), the next steps
// run, and the job ends succeeded. A plain error still fails the job and skips the rest.
func TestSoftStepStatesInTheRealRunner(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	ran := 0
	j, err := s.o.Jobs.Run(ctx, jobs.Spec{Kind: "test.soft", Title: "soft", Steps: []jobs.Step{
		{Name: "one", Do: func(sc *jobs.StepContext) error {
			sc.Detail("Failed: the product answered 403")
			return jobs.Soft(jobs.StepFailed, "the product answered 403")
		}},
		{Name: "two", Do: func(*jobs.StepContext) error { return jobs.Soft(jobs.StepSkipped, "does not own it") }},
		{Name: "three", Do: func(*jobs.StepContext) error { ran++; return nil }},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.o.Jobs.Get(ctx, j.ID)
	if err != nil || got.Status != jobs.StatusSucceeded || ran != 1 || len(got.Steps) != 3 {
		t.Fatalf("job %+v %v ran %d", got, err, ran)
	}
	if got.Steps[0].Status != jobs.StepFailed || got.Steps[1].Status != jobs.StepSkipped || got.Steps[2].Status != jobs.StepSucceeded {
		t.Errorf("step states: %q %q %q", got.Steps[0].Status, got.Steps[1].Status, got.Steps[2].Status)
	}
	if got.Steps[0].Error != "the product answered 403" {
		t.Errorf("the failed step says why: %q", got.Steps[0].Error)
	}
	j, _ = s.o.Jobs.Run(ctx, jobs.Spec{Kind: "test.hard", Title: "hard", Steps: []jobs.Step{
		{Name: "one", Do: func(*jobs.StepContext) error { return errors.New("boom") }},
		{Name: "two", Do: func(*jobs.StepContext) error { ran++; return nil }},
	}})
	if got, _ = s.o.Jobs.Get(ctx, j.ID); got.Status == jobs.StatusSucceeded || ran != 1 {
		t.Errorf("a plain error fails the job: %+v ran %d", got, ran)
	}
}
