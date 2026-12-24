package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/adapters/fake"
	"github.com/empowerite/kit/internal/works"
)

// worksDesk gives a checkout of o/r at /r, with main out, a work whose change merged, and one whose change is open.
func worksDesk() (works.Desk, *fake.Git) {
	g := fake.NewClone("/r", "https://github.com/o/r.git").Work("1-done", "c1", "/r/worktrees/1-done").
		Work("2-open", "c2", "/r/worktrees/2-open")
	c := (&fake.Changes{}).Put("o/r", "1-done", 1, "merged", "c1").Put("o/r", "2-open", 2, "open", "c2")
	return works.Desk{Dir: "/r", Files: fake.NewFiles(), Git: g, Changes: c}, g
}

func runWorks(t *testing.T, d works.Desk, err error, args ...string) (int, string, string) {
	t.Helper()
	all, failed := Commands()
	if failed != nil {
		t.Fatal(failed)
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), all, Works(func() (works.Desk, error) { return d, err }), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestTidySweepsWithNoPresenceAndSaysHowToUndo(t *testing.T) {
	d, g := worksDesk()
	code, out, said := runWorks(t, d, nil, "tidy")
	for _, want := range []string{"Plan  kit tidy, ", "remove the worktree worktrees/1-done, whose change #1 merged",
		"Kept\n  2-open  worktrees/2-open  open\n", "  done      git  delete the branch 1-done, at c1",
		"To undo what was done:\n  git branch 1-done c1\n  git worktree add /r/worktrees/1-done 1-done\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("kit tidy said\n%s\nwant it to say %q", out, want)
		}
	}
	if code != 0 || said != "" || g.Heads["1-done"] != "" || g.Heads["2-open"] != "c2" {
		t.Errorf("kit tidy gave %d, %q, leaving %v", code, said, g.Heads)
	}
}

func TestTidyPlanChangesNothing(t *testing.T) {
	d, g := worksDesk()
	if code, out, _ := runWorks(t, d, nil, "tidy", "--plan"); code != 0 || !strings.Contains(out, "Kept") || len(g.Did) != 0 {
		t.Errorf("kit tidy --plan gave %d, %q, and did %q", code, out, g.Did)
	}
	code, out, _ := runWorks(t, d, nil, "tidy", "--plan", "--json")
	var said struct {
		Schema string
		Plan   struct{ Steps []struct{ Lossless bool } }
		Kept   []works.Kept
	}
	if err := json.Unmarshal([]byte(out), &said); err != nil || code != 0 || said.Schema != "kit/tidy" ||
		len(said.Plan.Steps) != 4 || !said.Plan.Steps[1].Lossless || said.Kept[0].Why != "open" || len(g.Did) != 0 {
		t.Errorf("kit tidy --plan --json gave %d, %s, %v", code, out, err)
	}
}

func TestTidyAsJSONSaysWhatItDidAndWhatItKept(t *testing.T) {
	d, _ := worksDesk()
	code, out, _ := runWorks(t, d, nil, "tidy", "--json")
	var said struct {
		Kept   []works.Kept
		Result struct{ Done []struct{ Undo string } }
	}
	if err := json.Unmarshal([]byte(out), &said); err != nil || code != 0 || len(said.Result.Done) != 4 ||
		said.Result.Done[2].Undo != "git branch 1-done c1" || len(said.Kept) != 1 {
		t.Errorf("kit tidy --json gave %d, %s, %v", code, out, err)
	}
}

func TestTidySaysWhereItStopped(t *testing.T) {
	d, g := worksDesk()
	g.Fails["remove /r/worktrees/1-done"] = errors.New("git worktree: fatal: it went wrong")
	code, out, _ := runWorks(t, d, nil, "tidy")
	if code != 1 || !strings.Contains(out, "not done  git  delete the branch 1-done") || !strings.Contains(out, "kit: git worktree: fatal: it went wrong") {
		t.Errorf("kit tidy where a step fails gave %d, %q", code, out)
	}
	if code, out, _ := runWorks(t, d, nil, "tidy", "--json"); code != 1 || !strings.Contains(out, `"error": "git worktree: fatal: it went wrong"`) {
		t.Errorf("kit tidy --json where a step fails gave %d, %q", code, out)
	}
	d.Changes.(*fake.Changes).Err = errors.New("github: down")
	if code, _, said := runWorks(t, d, nil, "tidy"); code != 1 || said != "kit: github: down\n" {
		t.Errorf("kit tidy where GitHub is down gave %d, %q", code, said)
	}
	if code, _, said := runWorks(t, d, errors.New("no folder"), "tidy"); code != 1 || said != "kit: no folder\n" {
		t.Errorf("kit tidy with no desk gave %d, %q", code, said)
	}
}

func TestTidyWithNothingToKeepSaysNothingOfIt(t *testing.T) {
	d, g := worksDesk()
	g = fake.NewClone("/r", "https://github.com/o/r.git").Work("1-done", "c1", "")
	d.Git = g
	if _, out, _ := runWorks(t, d, nil, "tidy", "--plan"); strings.Contains(out, "Kept") {
		t.Errorf("kit tidy with nothing kept said %q", out)
	}
}

func TestTidyRefusesAPlanWhoseFactsCannotBeRead(t *testing.T) {
	// Planning reads the branches once, and the plan's facts read them twice: git fails when the plan is shown, or
	// when it is approved.
	for before, want := range map[int]string{1: "", 3: "not done"} {
		d, g := worksDesk()
		g.Fails["branches"], g.Before["branches"] = errors.New("git for-each-ref: broken"), before
		code, out, said := runWorks(t, d, nil, "tidy")
		if code != 1 || !strings.Contains(out, want) || !strings.Contains(out+said, "git for-each-ref: broken") {
			t.Errorf("kit tidy whose facts cannot be read after %d reads gave %d, %q, %q", before, code, out, said)
		}
	}
}
