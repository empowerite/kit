package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/empowerite/kit/internal/adapters/fake"
	"github.com/empowerite/kit/internal/sources"
	"github.com/empowerite/kit/internal/toolchain"
)

// forge gives releases and downloads that hold shellcheck 0.11.0, as kit's own list names its files.
func forge(t *testing.T) (*fake.Releases, fake.Downloads) {
	t.Helper()
	r, d := &fake.Releases{}, fake.Downloads{}
	release(t, r, d, "0.11.0")
	return r, d
}

// release puts a release of shellcheck in the forge, with each platform's file, as kit's own list names it.
func release(t *testing.T, r *fake.Releases, d fake.Downloads, version string) {
	t.Helper()
	list, err := sources.List()
	if err != nil {
		t.Fatal(err)
	}
	e := list["shellcheck"]
	for _, p := range sources.Platforms {
		name := strings.ReplaceAll(e.Files[p], "{version}", version)
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		w := tar.NewWriter(z)
		w.WriteHeader(&tar.Header{Name: "shellcheck-v" + version + "/shellcheck", Mode: 0o755, Size: 2})
		w.Write([]byte("sc"))
		w.Close()
		z.Close()
		url := "https://github.com/" + e.GitHub + "/releases/download/v" + version + "/" + name
		sum := sha256.Sum256(b.Bytes())
		r.Put(e.GitHub, "v"+version, name, url, "sha256:"+hex.EncodeToString(sum[:]))
		d[url] = b.Bytes()
	}
}

// kitSource is the lines of kit.yml that name kit's own list as the source kit.
const kitSource = "sources:\n  kit:\n    kind: kit\n"

// toolsDesk gives a desk at /r, whose kit.yml names kit's list as the source kit.
func toolsDesk(t *testing.T, presence *fake.Presence) toolchain.Desk {
	r, d := forge(t)
	files := fake.NewFiles()
	files.Write("/r/kit.yml", []byte(kitSource), 0o644)
	return toolchain.Desk{Dir: "/r", Files: files, Git: &fake.Git{RootDir: "/r", CommonDir: "/r/.git"},
		Releases: r, Downloads: d, Presence: presence, Clock: &fake.Clock{T: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)}}
}

func runTools(t *testing.T, d toolchain.Desk, args ...string) (int, string, string) {
	t.Helper()
	all, err := Commands()
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), all, Tools(func() (toolchain.Desk, error) { return d, nil }), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestToolsAddShowsThePlanAndAppliesItOnceApproved(t *testing.T) {
	presence := &fake.Presence{}
	d := toolsDesk(t, presence)
	code, out, err := runTools(t, d, "tools", "add", "kit:shellcheck")
	if code != 0 || err != "" || !strings.HasPrefix(out, "Plan  kit tools add kit:shellcheck@0.11.0, ") ||
		!strings.Contains(out, "  done      files  write kit.lock\n") {
		t.Errorf("tools add = %d, %q, %q; want the plan, then each step done", code, out, err)
	}
	if len(presence.Asked) != 1 {
		t.Errorf("tools add asked for presence %d times; want once", len(presence.Asked))
	}
	if yml, _ := d.Files.Read("/r/kit.yml"); string(yml) != kitSource+"tools:\n  - kit:shellcheck@0.11.0\n" {
		t.Errorf("kit.yml holds %q", yml)
	}
	code, out, _ = runTools(t, d, "tools", "add", "kit:shellcheck@0.11.0")
	if code != 0 || out != "kit: nothing to change: kit.yml and kit.lock hold it already\n" {
		t.Errorf("tools add of what is pinned = %d, %q", code, out)
	}
}

func TestAnApprovalWeakerThanTheMachinesOwnSaysSo(t *testing.T) {
	typed := &fake.Presence{}
	typed.Proof.Kind, typed.Proof.Weaker = "typed", true
	code, out, _ := runTools(t, toolsDesk(t, typed), "tools", "add", "kit:shellcheck")
	if code != 0 || !strings.Contains(out, "\nkit: approved by a typed answer, which is weaker than the machine's own proof that you are here\n  done") {
		t.Errorf("tools add approved by a typed answer = %d, %q; want it said to be weaker", code, out)
	}
	owner := &fake.Presence{}
	owner.Proof.Kind = "owner"
	if code, out, _ := runTools(t, toolsDesk(t, owner), "tools", "add", "kit:shellcheck"); code != 0 || strings.Contains(out, "weaker") {
		t.Errorf("tools add approved by the machine's own proof = %d, %q; want nothing said of weaker", code, out)
	}
	code, out, _ = runTools(t, toolsDesk(t, typed), "tools", "add", "kit:shellcheck", "--json")
	var got struct {
		Approval struct {
			Kind   string
			Weaker bool
		}
	}
	if json.Unmarshal([]byte(out), &got); code != 0 || got.Approval.Kind != "typed" || !got.Approval.Weaker {
		t.Errorf("tools add --json approved by a typed answer = %d, %q; want the approval said", code, out)
	}
}

func TestToolsAddWithPlanChangesNothing(t *testing.T) {
	presence := &fake.Presence{}
	d := toolsDesk(t, presence)
	code, out, _ := runTools(t, d, "tools", "add", "kit:shellcheck", "--plan")
	if code != 0 || !strings.Contains(out, "  files  write kit.yml\n") || len(presence.Asked) != 0 {
		t.Errorf("tools add --plan = %d, %q, asked %d times; want the plan, and no question", code, out, len(presence.Asked))
	}
	if yml, _ := d.Files.Read("/r/kit.yml"); string(yml) != kitSource {
		t.Error("tools add --plan wrote kit.yml")
	}
	code, out, _ = runTools(t, d, "tools", "add", "kit:shellcheck", "--plan", "--json")
	var got struct {
		Schema string
		Plan   struct{ Act string }
	}
	if json.Unmarshal([]byte(out), &got); code != 0 || got.Schema != "kit/plan" || got.Plan.Act != "tools add kit:shellcheck@0.11.0" {
		t.Errorf("tools add --plan --json = %d, %q", code, out)
	}
}

func TestToolsAddRefusesWithNoPresence(t *testing.T) {
	d := toolsDesk(t, &fake.Presence{Err: errors.New("presence: nobody is here to approve")})
	code, out, err := runTools(t, d, "tools", "add", "kit:shellcheck")
	if code != 1 || !strings.HasPrefix(out, "Plan  ") || err != "kit: presence: nobody is here to approve\n" {
		t.Errorf("tools add = %d, %q, %q; want the plan, then the refusal", code, out, err)
	}
	if yml, _ := d.Files.Read("/r/kit.yml"); string(yml) != kitSource {
		t.Error("tools add wrote kit.yml with no approval")
	}
}

func TestToolsAddSaysAResultAsJSON(t *testing.T) {
	d := toolsDesk(t, &fake.Presence{})
	d.Files.(*fake.Files).Fail["write /r/kit.lock"] = errors.New("disk full")
	code, out, _ := runTools(t, d, "tools", "add", "kit:shellcheck", "--json")
	var got struct {
		Result struct {
			Done    []map[string]any
			NotDone []map[string]any `json:"not_done"`
			Error   string
		}
	}
	json.Unmarshal([]byte(out), &got)
	if code != 1 || got.Result.Error != "disk full" || len(got.Result.NotDone) != 1 {
		t.Errorf("tools add --json = %d, %q; want the result, with kit.lock not done", code, out)
	}
	if code, out, err := runTools(t, toolsDesk(t, &fake.Presence{}), "tools", "add", "kit:shellcheck", "--json"); code != 0 ||
		!strings.Contains(out, `"error": ""`) || !strings.HasPrefix(err, "Plan  kit tools add kit:shellcheck@0.11.0, ") {
		t.Errorf("tools add --json = %d, %q, %q; want the plan on stderr, then the result with no error", code, out, err)
	}
}

func TestToolsLockLocksThePinsAgain(t *testing.T) {
	d := toolsDesk(t, &fake.Presence{})
	runTools(t, d, "tools", "add", "kit:shellcheck")
	d.Files.Write("/r/kit.lock", []byte("{\"tools\": {}}\n"), 0o644)
	code, out, err := runTools(t, d, "tools", "lock")
	if code != 0 || !strings.Contains(out, "  done      files  write kit.lock\n") {
		t.Errorf("tools lock = %d, %q, %q", code, out, err)
	}
}

func TestToolsLockAloneOpensAKitYmlOfTheFirstShape(t *testing.T) {
	d := toolsDesk(t, &fake.Presence{})
	d.Files.Write("/r/kit.yml", []byte("tools:\n  shellcheck: 0.11.0\n"), 0o644)
	if code, _, err := runTools(t, d, "tools", "add", "kit:shellcheck"); code != 1 ||
		!strings.Contains(err, "kit tools lock writes it so:\n\n  sources:\n") {
		t.Errorf("tools add on kit.yml of the first shape = %d, %q; want it refused, with the new lines", code, err)
	}
	code, out, err := runTools(t, d, "tools", "lock")
	if code != 0 || !strings.Contains(out, "  done      files  write kit.yml\n") {
		t.Errorf("tools lock = %d, %q, %q", code, out, err)
	}
	if yml, _ := d.Files.Read("/r/kit.yml"); string(yml) != kitSource+"tools:\n  - kit:shellcheck@0.11.0\n" {
		t.Errorf("kit.yml holds %q", yml)
	}
}

func TestToolsSayWhatStandsInTheirWay(t *testing.T) {
	d := toolsDesk(t, &fake.Presence{})
	for _, c := range []struct {
		desk func() (toolchain.Desk, error)
		args []string
		want string
	}{
		{func() (toolchain.Desk, error) { return d, errors.New("no machine") }, []string{"tools", "lock"}, "kit: no machine\n"},
		{func() (toolchain.Desk, error) {
			e := d
			e.Git = &fake.Git{Err: errors.New("git: /r is in no working tree of a clone")}
			return e, nil
		}, []string{"tools", "add", "x"}, "kit: git: /r is in no working tree of a clone\n"},
		{func() (toolchain.Desk, error) { return d, nil }, []string{"tools", "add", "kit:mystery"}, "kit: kit's list holds no mystery"},
		{func() (toolchain.Desk, error) {
			e := d
			e.Files = fake.NewFiles()
			e.Files.Write("/r/kit.yml", []byte(kitSource+"tools:\n  - kit:mystery@1.0.0\n"), 0o644)
			return e, nil
		}, []string{"tools", "lock"}, "kit: kit's list holds no mystery"},
		{func() (toolchain.Desk, error) {
			e := d
			e.Files = fake.NewFiles()
			e.Files.Write("/r/kit.yml", []byte("tools: [\n"), 0o644)
			return e, nil
		}, []string{"tools", "lock"}, "kit: kit.yml:"},
		{func() (toolchain.Desk, error) {
			e := d
			e.Files = fake.NewFiles()
			e.Files.(*fake.Files).Fail["read /r/kit.yml"] = errors.New("broken")
			e.Files.Write("/r/kit.yml", nil, 0o644)
			return e, nil
		}, []string{"tools", "add", "kit:shellcheck", "--plan"}, "kit: broken"},
	} {
		all, _ := Commands()
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), all, Tools(c.desk), c.args, &stdout, &stderr)
		if code != 1 || !strings.HasPrefix(stderr.String(), c.want) {
			t.Errorf("%q = %d, %q; want 1 and %q", c.args, code, stderr.String(), c.want)
		}
	}
}

// upgradable gives a desk whose repository pins kit:shellcheck@0.11, locked at 0.11.0, with 0.11.1 and 0.12.0
// released since.
func upgradable(t *testing.T) toolchain.Desk {
	t.Helper()
	d := toolsDesk(t, &fake.Presence{})
	if code, _, err := runTools(t, d, "tools", "add", "kit:shellcheck@0.11"); code != 0 {
		t.Fatalf("tools add = %d, %q", code, err)
	}
	for _, version := range []string{"0.11.1", "0.12.0"} {
		release(t, d.Releases.(*fake.Releases), d.Downloads.(fake.Downloads), version)
	}
	return d
}

func TestToolsOutdatedSaysEachPinThatIsBehind(t *testing.T) {
	d := upgradable(t)
	code, out, err := runTools(t, d, "tools", "outdated")
	if code != 0 || err != "" || out != "  pin                  locked  allowed  newest\n  kit:shellcheck@0.11  0.11.0  0.11.1   0.12.0\n" {
		t.Errorf("tools outdated = %d, %q, %q", code, out, err)
	}
	code, out, _ = runTools(t, d, "tools", "outdated", "shellcheck", "--json")
	var said struct {
		Schema   string
		Outdated []toolchain.Behind
	}
	if json.Unmarshal([]byte(out), &said); code != 0 || said.Schema != "kit/outdated" || len(said.Outdated) != 1 || said.Outdated[0].Allowed != "0.11.1" {
		t.Errorf("tools outdated --json = %d, %q", code, out)
	}
	if code, out, _ := runTools(t, d, "tools", "upgrade", "--bump"); code != 0 || !strings.Contains(out, "Plan  kit tools upgrade --bump, ") {
		t.Errorf("tools upgrade --bump = %d, %q", code, out)
	}
	if code, out, _ := runTools(t, d, "tools", "outdated"); code != 0 || out != "kit tools outdated: each pin is locked at the newest release\n" {
		t.Errorf("tools outdated of pins at the newest = %d, %q", code, out)
	}
	if code, _, err := runTools(t, d, "tools", "outdated", "lychee"); code != 1 || !strings.Contains(err, "no pin puts lychee on the PATH") {
		t.Errorf("tools outdated of what no pin holds = %d, %q", code, err)
	}
}

func TestToolsOutdatedSaysWhatTheSourceSays(t *testing.T) {
	d := upgradable(t)
	d.Releases = &fake.Releases{}
	if code, _, err := runTools(t, d, "tools", "outdated"); code != 1 || !strings.Contains(err, "has no release") {
		t.Errorf("tools outdated with no release = %d, %q", code, err)
	}
}

func TestToolsUpgradeAndRemoveAndWhy(t *testing.T) {
	d := upgradable(t)
	if code, out, _ := runTools(t, d, "tools", "upgrade", "shellcheck"); code != 0 || !strings.Contains(out, "Plan  kit tools upgrade shellcheck, ") {
		t.Errorf("tools upgrade = %d, %q", code, out)
	}
	if yml, _ := d.Files.Read("/r/kit.lock"); !strings.Contains(string(yml), `"version": "0.11.1"`) {
		t.Errorf("after tools upgrade, kit.lock is %s", yml)
	}
	code, out, err := runTools(t, d, "tools", "why", "shellcheck")
	if code != 0 || out != "kit:shellcheck@0.11 puts shellcheck on the PATH\n" {
		t.Errorf("tools why = %d, %q, %q", code, out, err)
	}
	if code, out, _ := runTools(t, d, "tools", "why", "shellcheck", "--json"); code != 0 || !strings.Contains(out, `"pin": "kit:shellcheck@0.11"`) {
		t.Errorf("tools why --json = %d, %q", code, out)
	}
	if code, _, err := runTools(t, d, "tools", "why", "lychee"); code != 1 || err != "kit: no pin puts lychee on the PATH: kit tools lists the pins\n" {
		t.Errorf("tools why of what no pin holds = %d, %q", code, err)
	}
	if code, out, _ := runTools(t, d, "tools", "remove", "kit:shellcheck"); code != 0 || !strings.Contains(out, "Plan  kit tools remove kit:shellcheck, ") {
		t.Errorf("tools remove = %d, %q", code, out)
	}
	if yml, _ := d.Files.Read("/r/kit.yml"); string(yml) != kitSource+"tools: []\n" {
		t.Errorf("after tools remove, kit.yml is %q", yml)
	}
}

func TestToolsUpgradeSaysWhyNothingMoves(t *testing.T) {
	d := upgradable(t)
	runTools(t, d, "tools", "upgrade")
	code, out, _ := runTools(t, d, "tools", "upgrade")
	if code != 0 || out != "kit: nothing to change: each pin is locked at the newest version it allows\n"+
		"  kit:shellcheck@0.11 is at 0.11.1, the newest it allows; 0.12.0 is out: kit tools upgrade --bump kit:shellcheck moves the pin\n" {
		t.Errorf("tools upgrade with nothing to move = %d, %q", code, out)
	}
	presence := d.Presence.(*fake.Presence)
	asked := len(presence.Asked)
	code, out, _ = runTools(t, d, "tools", "upgrade", "--json")
	var said struct{ Schema string }
	if json.Unmarshal([]byte(out), &said); code != 0 || said.Schema != "kit/plan" || len(presence.Asked) != asked {
		t.Errorf("tools upgrade --json with nothing to move = %d, %q, and asked for presence %d times; want none",
			code, out, len(presence.Asked)-asked)
	}
	if code, _, err := runTools(t, d, "tools", "upgrade", "lychee"); code != 1 || !strings.Contains(err, "no pin puts lychee") {
		t.Errorf("tools upgrade of what no pin holds = %d, %q", code, err)
	}
	if code, out, _ := runTools(t, d, "tools", "upgrade", "--bump", "--plan"); code != 0 || !strings.Contains(out, "pins kit:shellcheck@0.12") {
		t.Errorf("tools upgrade --bump --plan = %d, %q", code, out)
	}
}

func TestToolsUpgradeSaysWhatTheSourceSaysOfAnExactPin(t *testing.T) {
	// An exact pin locked already asks the source nothing to upgrade; to say why nothing moves, kit asks it.
	d := toolsDesk(t, &fake.Presence{})
	runTools(t, d, "tools", "add", "kit:shellcheck@0.11.0")
	d.Releases = &fake.Releases{}
	if code, _, err := runTools(t, d, "tools", "upgrade"); code != 1 || !strings.Contains(err, "has no release") {
		t.Errorf("tools upgrade with the source away = %d, %q", code, err)
	}
}
