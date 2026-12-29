package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/empowerite/kit/internal/plan"
	"github.com/empowerite/kit/internal/sources"
	"github.com/empowerite/kit/internal/toolchain"
)

// Tools gives the handlers of the commands of the toolchain, on the desk that desk gives: cmd/kit's the real one, a
// test's its own.
func Tools(desk func() (toolchain.Desk, error)) map[string]Handler {
	return map[string]Handler{
		"tools add": func(ctx context.Context, call Call, out Out) int {
			return act(ctx, call, out, desk, false, func(d toolchain.Desk, r toolchain.Repo) (plan.Plan, error) {
				p, _, err := toolchain.Add(ctx, d, r, call.Args[0], call.Options["unconfirmed"] != nil)
				return p, err
			}, nil)
		},
		"tools lock": func(ctx context.Context, call Call, out Out) int {
			// The lock writes a kit.yml of the first shape anew, so it alone opens one.
			return act(ctx, call, out, desk, true, func(d toolchain.Desk, r toolchain.Repo) (plan.Plan, error) {
				return toolchain.Relock(ctx, d, r, call.Options["unconfirmed"] != nil)
			}, nil)
		},
		"tools remove": func(ctx context.Context, call Call, out Out) int {
			return act(ctx, call, out, desk, false, func(d toolchain.Desk, r toolchain.Repo) (plan.Plan, error) {
				return toolchain.Remove(ctx, d, r, call.Args[0])
			}, nil)
		},
		"tools upgrade": func(ctx context.Context, call Call, out Out) int {
			return act(ctx, call, out, desk, false, func(d toolchain.Desk, r toolchain.Repo) (plan.Plan, error) {
				return toolchain.Upgrade(ctx, d, r, strings.Join(call.Args, ""), call.Options["bump"] != nil,
					call.Options["unconfirmed"] != nil)
			}, func(d toolchain.Desk, r toolchain.Repo) ([]string, error) {
				behind, err := toolchain.Outdated(ctx, d, r, strings.Join(call.Args, ""))
				lines := []string{"kit: nothing to change: each pin is locked at the newest version it allows"}
				for _, b := range behind {
					lines = append(lines, "  "+b.Said())
				}
				return lines, err
			})
		},
		"tools outdated": func(ctx context.Context, call Call, out Out) int {
			d, r, err := opened(ctx, call, desk)
			var behind []toolchain.Behind
			if err == nil {
				behind, err = toolchain.Outdated(ctx, d, r, strings.Join(call.Args, ""))
			}
			if err != nil {
				return fail(out, err)
			}
			if out.JSON {
				return Print(out, "outdated", map[string]any{"outdated": append([]toolchain.Behind{}, behind...)})
			}
			if len(behind) == 0 {
				fmt.Fprintln(out.Stdout, "kit tools outdated: each pin is locked at the newest release")
				return 0
			}
			rows := [][4]string{{"pin", "locked", "allowed", "newest"}}
			for _, b := range behind {
				rows = append(rows, b.Row())
			}
			widths := [3]int{}
			for _, row := range rows {
				widths = [3]int{max(widths[0], len(row[0])), max(widths[1], len(row[1])), max(widths[2], len(row[2]))}
			}
			for _, row := range rows {
				fmt.Fprintf(out.Stdout, "  %-*s  %-*s  %-*s  %s\n", widths[0], row[0], widths[1], row[1], widths[2], row[2], row[3])
			}
			return 0
		},
		"tools why": func(ctx context.Context, call Call, out Out) int {
			_, r, err := opened(ctx, call, desk)
			var pin sources.Pin
			if err == nil {
				pin, err = toolchain.Why(r, call.Args[0])
			}
			if err != nil {
				return fail(out, err)
			}
			if out.JSON {
				return Print(out, "why", map[string]string{"program": call.Args[0], "pin": pin.String()})
			}
			fmt.Fprintf(out.Stdout, "%s puts %s on the PATH\n", pin, call.Args[0])
			return 0
		},
		"trust": func(ctx context.Context, call Call, out Out) int {
			d, r, err := opened(ctx, call, desk)
			var p plan.Plan
			var changes []string
			if err == nil {
				p, changes, err = toolchain.TrustPlan(ctx, d, r)
			}
			if err != nil {
				return fail(out, err)
			}
			d.Once = false
			if toolchain.Allowed(ctx, d, r) == nil {
				// The person trusts what the clone holds already: there is nothing to approve.
				if out.JSON {
					return Print(out, "trust", map[string]any{"trusted": true, "changes": []string{}})
				}
				fmt.Fprintln(out.Stdout, "kit trusts this clone already, as it holds now: there is nothing to approve.")
				return 0
			}
			if out.JSON && call.Options["plan"] == nil {
				for _, line := range changes {
					fmt.Fprintln(out.Stderr, line)
				}
			}
			if !out.JSON {
				if len(changes) == 0 {
					fmt.Fprintln(out.Stdout, "This clone holds nothing kit would fetch or run.")
				} else {
					fmt.Fprintln(out.Stdout, "What changed since you last trusted this clone:")
				}
				for _, line := range changes {
					fmt.Fprintln(out.Stdout, "  "+line)
				}
				if state := toolchain.DirenvState(ctx, d, r.Root); strings.Contains(state, ".envrc:") {
					fmt.Fprintln(out.Stdout, state)
				}
			}
			doc, _ := p.Doc(ctx)
			return decide(ctx, call, out, d, p, doc)
		},
		"tools check": func(ctx context.Context, call Call, out Out) int {
			d, r, err := opened(ctx, call, desk)
			var found, noted []toolchain.Finding
			if err == nil {
				found, noted, err = toolchain.CheckAll(ctx, d, r)
			}
			if err != nil {
				return fail(out, err)
			}
			status := 0
			if len(found) > 0 {
				status = 1
			}
			if out.JSON {
				Print(out, "check", map[string]any{"findings": append([]toolchain.Finding{}, found...),
					"notes": append([]toolchain.Finding{}, noted...)})
				return status
			}
			for _, f := range found {
				fmt.Fprintf(out.Stdout, "%s: %s\n  why  %s\n  fix  %s\n", f.Where, f.What, f.Why, f.Fix)
			}
			for _, f := range noted {
				fmt.Fprintf(out.Stdout, "note: %s: %s\n  why  %s\n  fix  %s\n", f.Where, f.What, f.Why, f.Fix)
			}
			if status == 0 {
				fmt.Fprintln(out.Stdout, "kit tools check: ok: each tool is pinned, and locked by its digest for the four platforms")
			}
			return status
		},
		"tools": func(ctx context.Context, call Call, out Out) int {
			d, r, err := opened(ctx, call, desk)
			var listed []toolchain.Listed
			if err == nil {
				listed, err = toolchain.Tools(d, r)
			}
			if err != nil {
				return fail(out, err)
			}
			if out.JSON {
				return Print(out, "tools", map[string]any{"tools": append([]toolchain.Listed{}, listed...)})
			}
			widths := [3]int{}
			for _, l := range listed {
				widths = [3]int{max(widths[0], len(l.Name)), max(widths[1], len(l.Version)), max(widths[2], len(l.Where))}
			}
			for _, l := range listed {
				fmt.Fprintf(out.Stdout, "  %-*s  %-*s  %-*s  %s\n", widths[0], l.Name, widths[1], l.Version, widths[2], l.Where, l.State)
			}
			return 0
		},
		"tools fetch": func(ctx context.Context, call Call, out Out) int {
			d, r, err := opened(ctx, call, desk)
			var p plan.Plan
			if err == nil {
				p, err = toolchain.Fetch(ctx, d, r)
			}
			if err != nil {
				return fail(out, err)
			}
			doc, _ := p.Doc(ctx)
			applied := plan.Hydrate(ctx, p)
			status := 0
			if applied.Err != nil {
				status = 1
			}
			if out.JSON {
				Print(out, "plan", map[string]any{"plan": doc, "result": resultOf(applied)})
				return status
			}
			plan.PrintResult(out.Stdout, applied)
			return status
		},
		"tools path": func(ctx context.Context, call Call, out Out) int {
			d, r, err := opened(ctx, call, desk)
			var path string
			if err == nil {
				path, err = toolchain.Path(ctx, d, r, call.Args[0])
			}
			if err != nil {
				return fail(out, err)
			}
			if out.JSON {
				return Print(out, "path", map[string]string{"tool": call.Args[0], "path": path})
			}
			fmt.Fprintln(out.Stdout, path)
			return 0
		},
		"tools where": func(ctx context.Context, call Call, out Out) int {
			d, r, err := opened(ctx, call, desk)
			var dir string
			if err == nil {
				dir, err = toolchain.Where(ctx, d, r, call.Args[0])
			}
			if err != nil {
				return fail(out, err)
			}
			if out.JSON {
				return Print(out, "where", map[string]string{"tool": call.Args[0], "where": dir})
			}
			fmt.Fprintln(out.Stdout, dir)
			return 0
		},
		"exec": func(ctx context.Context, call Call, out Out) int {
			d, r, err := opened(ctx, call, desk)
			if err != nil {
				return fail(out, err)
			}
			if err := toolchain.Exec(ctx, d, r, call.Args, out.Stderr); err != nil {
				fail(out, err)
				return 127
			}
			return 0
		},
		"env": func(ctx context.Context, call Call, out Out) int {
			shell := "bash"
			if given := call.Options["shell"]; given != nil {
				shell = given[0]
			}
			d, r, err := opened(ctx, call, desk)
			if err != nil {
				return fail(out, err)
			}
			said, err := toolchain.Env(shell, r.Root)
			if err != nil {
				fail(out, err)
				return 2
			}
			p, err := toolchain.Fetch(ctx, d, r)
			if err == nil {
				err = plan.Hydrate(ctx, p).Err
			}
			if err != nil {
				return fail(out, err)
			}
			if out.JSON {
				return Print(out, "env", map[string]any{"path_add": []string{r.Root + "/.kit/bin"}, "watch": []string{"kit.yml", "kit.lock"}})
			}
			fmt.Fprint(out.Stdout, said)
			return 0
		},
	}
}

// opened gives the desk, and the repository it is in. --trust=checkout trusts the checkout for this run alone.
func opened(ctx context.Context, call Call, desk func() (toolchain.Desk, error)) (toolchain.Desk, toolchain.Repo, error) {
	d, err := desk()
	if err != nil {
		return d, toolchain.Repo{}, err
	}
	switch given := call.Options["trust"]; {
	case given == nil:
	case given[0] == "checkout":
		d.Once = true
	default:
		return d, toolchain.Repo{}, fmt.Errorf("--trust takes checkout, and nothing else")
	}
	r, err := toolchain.Open(ctx, d)
	return d, r, err
}

// resultOf gives what apply did, as JSON says it.
func resultOf(applied plan.Result) result {
	said := result{append([]plan.Step{}, applied.Done...), append([]plan.Step{}, applied.NotDone...), ""}
	if applied.Err != nil {
		said.Error = applied.Err.Error()
	}
	return said
}

// fail says an error on stderr, and gives the status of a command that could not do what it was asked.
func fail(out Out, err error) int {
	fmt.Fprintf(out.Stderr, "kit: %v\n", err)
	return 1
}

// result is what apply did, as JSON says it.
type result struct {
	Done    []plan.Step `json:"done"`
	NotDone []plan.Step `json:"not_done"`
	Error   string      `json:"error"`
}

// act plans an act on the repository the desk is in, shows the plan, and, unless --plan, asks the person to approve
// it and applies it. Where first is true, the act takes a kit.yml of the first shape, which it writes anew. A plan of
// no step asks nothing, and says so: in the lines nothing gives, where it is not nil.
func act(ctx context.Context, call Call, out Out, desk func() (toolchain.Desk, error), first bool,
	planned func(toolchain.Desk, toolchain.Repo) (plan.Plan, error), nothing func(toolchain.Desk, toolchain.Repo) ([]string, error)) int {
	d, r, err := opened(ctx, call, desk)
	if shape := (*sources.FirstShape)(nil); first && errors.As(err, &shape) {
		err = nil
	}
	if err != nil {
		return fail(out, err)
	}
	p, err := planned(d, r)
	if err != nil {
		return fail(out, err)
	}
	doc, _ := p.Doc(ctx)
	switch {
	case len(doc.Steps) > 0:
		return decide(ctx, call, out, d, p, doc)
	case out.JSON:
		// A plan of no step changes nothing, so there is nothing to approve.
		return Print(out, "plan", map[string]any{"plan": doc})
	case nothing == nil:
		fmt.Fprintln(out.Stdout, "kit: nothing to change: kit.yml and kit.lock hold it already")
		return 0
	}
	lines, err := nothing(d, r)
	if err != nil {
		return fail(out, err)
	}
	for _, line := range lines {
		fmt.Fprintln(out.Stdout, line)
	}
	return 0
}

// decide shows a plan, and, unless --plan, asks the person to approve it with presence, and applies it.
func decide(ctx context.Context, call Call, out Out, d toolchain.Desk, p plan.Plan, doc plan.Doc) int {
	switch {
	case call.Options["plan"] != nil && out.JSON:
		return Print(out, "plan", map[string]any{"plan": doc})
	case !out.JSON:
		plan.Print(out.Stdout, doc)
	case call.Options["plan"] == nil:
		// The JSON is said once the act is done; the person sees the plan before they are asked to approve it.
		plan.Print(out.Stderr, doc)
	}
	if call.Options["plan"] != nil {
		return 0
	}
	var applied plan.Result
	approval, err := plan.Approve(ctx, p, d.Presence)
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
		said := map[string]any{"plan": doc, "result": resultOf(applied)}
		if err == nil {
			said["approval"] = approval.Proof
		}
		Print(out, "plan", said)
		return status
	}
	if err != nil {
		return fail(out, err)
	}
	if approval.Proof.Weaker {
		fmt.Fprintf(out.Stdout, "kit: approved by a %s answer, which is weaker than the machine's own proof that you are here\n",
			approval.Proof.Kind)
	}
	plan.PrintResult(out.Stdout, applied)
	return status
}
