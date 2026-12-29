package github

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/empowerite/kit/internal/ports"
)

var (
	ctx                 = context.Background()
	_   ports.Releases  = Releases{}
	_   ports.Downloads = Downloads{}
	_   ports.Changes   = Changes{}
)

const aRelease = `{"tag_name": "v0.11.0", "assets": [
  {"name": "a.tar.gz", "browser_download_url": "https://github.com/o/r/releases/download/v0.11.0/a.tar.gz", "digest": "sha256:abc"},
  {"name": "b.tar.gz", "browser_download_url": "https://github.com/o/r/releases/download/v0.11.0/b.tar.gz", "digest": null}]}`

func TestAssetsGivesEachFilesAddressAndGitHubsDigest(t *testing.T) {
	m := memory(map[string]Answer{"https://api.github.com/repos/o/r/releases/tags/v0.11.0": {200, aRelease}})
	r := NewReleases("a-token", m)
	got, err := r.Assets(ctx, "o/r", "v0.11.0")
	want := map[string]ports.Asset{
		"a.tar.gz": {URL: "https://github.com/o/r/releases/download/v0.11.0/a.tar.gz", Digest: "sha256:abc"},
		"b.tar.gz": {URL: "https://github.com/o/r/releases/download/v0.11.0/b.tar.gz"},
	}
	if err != nil || len(got) != 2 || got["a.tar.gz"] != want["a.tar.gz"] || got["b.tar.gz"] != want["b.tar.gz"] {
		t.Errorf("Assets = %+v, %v; want %+v, the second with no digest, as GitHub keeps none", got, err, want)
	}
	if h := m.Headers(); h["Authorization"] != "Bearer a-token" || h["Accept"] != "application/vnd.github+json" {
		t.Errorf("Assets sent the headers %v", h)
	}
}

func TestTheClientsWaitAWhileAndNoLonger(t *testing.T) {
	if got := NewReleases("", nil).client.Timeout; got != 30*time.Second {
		t.Errorf("GitHub's API is waited for %v; want 30s", got)
	}
	if got := NewDownloads(nil).client.Timeout; got != 10*time.Minute {
		t.Errorf("a download is waited for %v; want 10m", got)
	}
	if c := NewDownloads(nil).client; c.Transport != nil {
		t.Errorf("the real downloads go through %v; want the machine's network", c.Transport)
	}
}

func TestReleasesSendNoTokenWhereThereIsNone(t *testing.T) {
	m := memory(map[string]Answer{"https://api.github.com/repos/o/r/releases?page=1&per_page=100": {200, "[" + aRelease + "]"}})
	if list, err := NewReleases("", m).List(ctx, "o/r"); !reflect.DeepEqual(list, []ports.Release{{Tag: "v0.11.0"}}) || err != nil {
		t.Errorf("List = %+v, %v; want v0.11.0", list, err)
	}
	if _, sent := m.Headers()["Authorization"]; sent {
		t.Error("List sent an Authorization header with no token")
	}
}

func TestListPagesPastAHundredReleases(t *testing.T) {
	// cli/cli has more than a hundred releases: the newest a prefix allows may be on any page, so every page is read.
	page := func(from, n int) string {
		var each []string
		for i := from; i < from+n; i++ {
			each = append(each, fmt.Sprintf(`{"tag_name": "v1.%d.0", "prerelease": %v, "draft": %v}`, i, i == 3, i == 4))
		}
		return "[" + strings.Join(each, ",") + "]"
	}
	m := memory(map[string]Answer{
		"https://api.github.com/repos/cli/cli/releases?page=1&per_page=100": {200, page(0, 100)},
		"https://api.github.com/repos/cli/cli/releases?page=2&per_page=100": {200, page(100, 100)},
		"https://api.github.com/repos/cli/cli/releases?page=3&per_page=100": {200, page(200, 7)},
	})
	list, err := NewReleases("", m).List(ctx, "cli/cli")
	if err != nil || len(list) != 206 || list[205].Tag != "v1.206.0" || list[3] != (ports.Release{Tag: "v1.3.0", Prerelease: true}) ||
		list[4].Tag != "v1.5.0" {
		t.Errorf("List gave %d releases, %v; want every page's, and no draft", len(list), err)
	}
	m = memory(map[string]Answer{"https://api.github.com/repos/o/r/releases?page=1&per_page=100": {200, "[]"}})
	if _, err := NewReleases("", m).List(ctx, "o/r"); err == nil || err.Error() != "github: o/r has no release" {
		t.Errorf("List of a repository with no release gave %v", err)
	}
}

func TestReleasesSayWhatGitHubSays(t *testing.T) {
	m := memory(map[string]Answer{
		"https://api.github.com/repos/o/r/releases/tags/v9":             {404, `{"message": "Not Found"}`},
		"https://api.github.com/repos/o/r/releases?page=1&per_page=100": {403, `{"message": "API rate limit exceeded"}`},
		"https://api.github.com/repos/o/r/releases/tags/v1":             {200, `not json`},
	})
	r := NewReleases("", m)
	if _, err := r.Assets(ctx, "o/r", "v9"); err == nil || err.Error() != "github: o/r has no release v9" {
		t.Errorf("Assets of a release that is not there gave %v", err)
	}
	if _, err := r.List(ctx, "o/r"); err == nil || !strings.Contains(err.Error(), "403: API rate limit exceeded") {
		t.Errorf("List gave %v; want what GitHub said", err)
	}
	if _, err := r.Assets(ctx, "o/r", "v1"); err == nil || !strings.HasPrefix(err.Error(), "github: ") {
		t.Errorf("Assets of what is not JSON gave %v", err)
	}
	if _, err := r.List(ctx, "o/none"); err == nil || !strings.Contains(err.Error(), "nothing at") {
		t.Errorf("List of what memory does not hold gave %v", err)
	}
	if _, err := r.Assets(ctx, "o/none", "v1"); err == nil {
		t.Error("Assets of what memory does not hold gave no error")
	}
}

func TestDownloadsGetWhatAnAddressHolds(t *testing.T) {
	m := memory(map[string]Answer{"https://x/a": {200, "bytes"}, "https://x/gone": {404, "Not Found"}})
	d := NewDownloads(m)
	if got, err := d.Get(ctx, "https://x/a", 5); string(got) != "bytes" || err != nil {
		t.Errorf("Get = %q, %v; want bytes", got, err)
	}
	if _, err := d.Get(ctx, "https://x/a", 4); err == nil || err.Error() != "download: https://x/a holds more than 4 bytes" {
		t.Errorf("Get of more than the limit gave %v; want it refused", err)
	}
	if _, err := d.Get(ctx, "https://x/gone", 100); err == nil || err.Error() != "download: https://x/gone: 404" {
		t.Errorf("Get of what is gone gave %v", err)
	}
	if _, err := d.Get(ctx, "https://x/none", 100); err == nil {
		t.Error("Get of what memory does not hold gave no error")
	}
}

func TestTheRealClientOpensNothingForAnAddressNoMachineServes(t *testing.T) {
	// The address's scheme is one no client speaks, so the request ends before any connection opens. The nightly tier
	// reaches GitHub for real.
	for _, err := range []error{
		func() error { _, err := NewDownloads(nil).Get(ctx, "kit-none://x/a", 1); return err }(),
		func() error { _, err := NewDownloads(nil).Get(ctx, "::", 1); return err }(),
	} {
		if err == nil || !strings.HasPrefix(err.Error(), "download: ") {
			t.Errorf("Get gave %v; want a download error", err)
		}
	}
}

func TestAHeadHoldsACommitItIsOrIsAheadOf(t *testing.T) {
	compare := func(commit, head string) string {
		return "https://api.github.com/repos/o/r/compare/" + commit + "..." + head + "?per_page=1"
	}
	m := memory(map[string]Answer{
		compare("c1", "h"):       {200, `{"status": "ahead", "ahead_by": 2, "behind_by": 0}`},
		compare("h", "h"):        {200, `{"status": "identical"}`},
		compare("c2", "h"):       {200, `{"status": "behind"}`},
		compare("c3", "h"):       {200, `{"status": "diverged"}`},
		compare("never", "h"):    {404, `{"message": "Not Found"}`},
		compare("c4", "h"):       {500, `{"message": "broken"}`},
		compare("a%2Fb", "h%3F"): {200, `{"status": "identical"}`},
	})
	changes := NewChanges("a-token", m)
	for commit, want := range map[string]bool{"c1": true, "h": true, "c2": false, "c3": false, "never": false} {
		if held, err := changes.Holds(ctx, "o/r", "h", commit); held != want || err != nil {
			t.Errorf("Holds of %s = %v, %v; want %v", commit, held, err, want)
		}
	}
	if h := m.Headers(); h["Authorization"] != "Bearer a-token" {
		t.Errorf("Holds sent the headers %v", h)
	}
	if held, err := changes.Holds(ctx, "o/r", "h", "c4"); held || err == nil || !strings.Contains(err.Error(), "500: broken") {
		t.Errorf("Holds where GitHub fails = %v, %v; want an error", held, err)
	}
	// What kit puts in the address is escaped, though a commit and a head are names of hex.
	if held, err := changes.Holds(ctx, "o/r", "h?", "a/b"); !held || err != nil {
		t.Errorf("Holds of a commit whose name an address would take apart = %v, %v", held, err)
	}
}

func TestChangesOfABranchAreItsPullRequestsOfEveryState(t *testing.T) {
	pulls := "https://api.github.com/repos/o/r/pulls?head=o%3A4%2Fa+b&per_page=100&state=all"
	m := memory(map[string]Answer{pulls: {200, `[
  {"number": 3, "state": "open", "merged_at": null, "html_url": "https://github.com/o/r/pull/3", "head": {"sha": "c3"}},
  {"number": 2, "state": "closed", "merged_at": "2026-12-01T00:00:00Z", "html_url": "https://github.com/o/r/pull/2", "head": {"sha": "c2"}},
  {"number": 1, "state": "closed", "merged_at": null, "html_url": "https://github.com/o/r/pull/1", "head": {"sha": "c1"}}]`}})
	got, err := NewChanges("a-token", m).Of(ctx, "o/r", "4/a b")
	want := []ports.Change{
		{Number: 3, State: "open", Head: "c3", URL: "https://github.com/o/r/pull/3"},
		{Number: 2, State: "merged", Head: "c2", URL: "https://github.com/o/r/pull/2"},
		{Number: 1, State: "closed", Head: "c1", URL: "https://github.com/o/r/pull/1"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Of = %+v, %v; want %+v", got, err, want)
	}
	if h := m.Headers(); h["Authorization"] != "Bearer a-token" {
		t.Errorf("Of sent the headers %v", h)
	}
	m = memory(map[string]Answer{
		"https://api.github.com/repos/o/r/pulls?head=o%3Anone&per_page=100&state=all": {200, `[]`},
		"https://api.github.com/repos/o/r/pulls?head=o%3Agone&per_page=100&state=all": {404, `{"message": "Not Found"}`},
	})
	if got, err := NewChanges("", m).Of(ctx, "o/r", "none"); got == nil || len(got) != 0 || err != nil {
		t.Errorf("Of a branch with no pull request = %v, %v; want none, and not nil", got, err)
	}
	if _, err := NewChanges("", m).Of(ctx, "o/r", "gone"); err == nil || !strings.Contains(err.Error(), "none this token can read") {
		t.Errorf("Of a repository GitHub does not show gave %v", err)
	}
}
