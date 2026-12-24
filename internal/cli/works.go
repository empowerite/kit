package cli

import (
	"context"
	"fmt"

	"github.com/empowerite/kit/internal/plan"
	"github.com/empowerite/kit/internal/works"
)

// Works gives the handlers of the commands of a clone's works, on the desk that desk gives: cmd/kit's the real one,
// a test's its own.
func Works(desk func() (works.Desk, error)) map[string]Handler {
	return map[string]Handler{
		"tidy": func(ctx context.Context, call Call, out Out) int {
			d, err := desk()
			var p plan.Plan
			var kept []works.Kept
			if err == nil {
				p, kept, err = works.Tidy(ctx, d)
			}
			if err != nil {
				return fail(out, err)
			}
			doc, err := p.Doc(ctx)
			if err != nil {
				return fail(out, err)
			}
			kept = append([]works.Kept{}, kept...)
			if call.Options["plan"] != nil && out.JSON {
				return Print(out, "tidy", map[string]any{"plan": doc, "kept": kept})
			}
			if !out.JSON {
				plan.Print(out.Stdout, doc)
				printKept(out, kept)
			}
			if call.Options["plan"] != nil {
				return 0
			}
			// No step of the plan can lose work, so the plan alone approves it, and no proof of presence is asked.
			var applied plan.Result
			approval, err := plan.Accept(ctx, p)
			if err != nil {
				applied = plan.Result{NotDone: doc.Steps, Err: err}
			} else {
				applied = plan.Apply(ctx, p, approval)
			}
			status := 0
			if applied.Err != nil {
				status = 1
			}
			if out.JSON {
				Print(out, "tidy", map[string]any{"plan": doc, "kept": kept, "result": resultOf(applied)})
				return status
			}
			plan.PrintResult(out.Stdout, applied)
			return status
		},
	}
}

// printKept says each work kit keeps, and why.
func printKept(out Out, kept []works.Kept) {
	if len(kept) == 0 {
		return
	}
	fmt.Fprintln(out.Stdout, "Kept")
	widths := [2]int{}
	for _, k := range kept {
		widths = [2]int{max(widths[0], len(k.Branch)), max(widths[1], len(k.Path))}
	}
	for _, k := range kept {
		fmt.Fprintf(out.Stdout, "  %-*s  %-*s  %s\n", widths[0], k.Branch, widths[1], k.Path, k.Why)
	}
}
