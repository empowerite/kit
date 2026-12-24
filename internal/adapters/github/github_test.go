package github

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/empowerite/kit/internal/ports"
)

var (
	ctx                 = context.Background()
	_   ports.Releases  = Releases{}
	_   ports.Downloads = Downloads{}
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
	m := memory(map[string]Answer{"https://api.github.com/repos/o/r/releases/latest": {200, aRelease}})
	if tag, err := NewReleases("", m).Newest(ctx, "o/r"); tag != "v0.11.0" || err != nil {
		t.Errorf("Newest = %q, %v; want v0.11.0", tag, err)
	}
	if _, sent := m.Headers()["Authorization"]; sent {
		t.Error("Newest sent an Authorization header with no token")
	}
}

func TestReleasesSayWhatGitHubSays(t *testing.T) {
	m := memory(map[string]Answer{
		"https://api.github.com/repos/o/r/releases/tags/v9": {404, `{"message": "Not Found"}`},
		"https://api.github.com/repos/o/r/releases/latest":  {403, `{"message": "API rate limit exceeded"}`},
		"https://api.github.com/repos/o/r/releases/tags/v1": {200, `not json`},
	})
	r := NewReleases("", m)
	if _, err := r.Assets(ctx, "o/r", "v9"); err == nil || err.Error() != "github: o/r has no release v9" {
		t.Errorf("Assets of a release that is not there gave %v", err)
	}
	if _, err := r.Newest(ctx, "o/r"); err == nil || !strings.Contains(err.Error(), "403: API rate limit exceeded") {
		t.Errorf("Newest gave %v; want what GitHub said", err)
	}
	if _, err := r.Assets(ctx, "o/r", "v1"); err == nil || !strings.HasPrefix(err.Error(), "github: ") {
		t.Errorf("Assets of what is not JSON gave %v", err)
	}
	if _, err := r.Newest(ctx, "o/none"); err == nil || !strings.Contains(err.Error(), "nothing at") {
		t.Errorf("Newest of what memory does not hold gave %v", err)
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
