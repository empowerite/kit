//go:build nightly

package github

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

func TestShellchecksReleaseForReal(t *testing.T) {
	r := NewReleases(os.Getenv("GH_TOKEN"), nil)
	assets, err := r.Assets(ctx, "koalaman/shellcheck", "v0.11.0")
	a := assets["shellcheck-v0.11.0.linux.x86_64.tar.gz"]
	if err != nil || a.Digest != "sha256:b7af85e41cc99489dcc21d66c6d5f3685138f06d34651e6d34b42ec6d54fe6f6" {
		t.Fatalf("Assets gave %+v, %v; want GitHub's digest of the file", a, err)
	}
	body, err := NewDownloads(nil).Get(ctx, a.URL, 64<<20)
	sum := sha256.Sum256(body)
	if err != nil || "sha256:"+hex.EncodeToString(sum[:]) != a.Digest {
		t.Errorf("Get gave %d bytes, %v; want the file GitHub keeps the digest of", len(body), err)
	}
}

func TestKitsOwnChangesForReal(t *testing.T) {
	// The branch of #64 merged as #70, and GitHub keeps its last commit.
	got, err := NewChanges(os.Getenv("GH_TOKEN"), nil).Of(ctx, "empowerite/kit", "64-the-toolchains-minor-findings")
	if err != nil || len(got) != 1 || got[0].Number != 70 || got[0].State != "merged" ||
		!strings.HasPrefix(got[0].Head, "3e72e6f") {
		t.Errorf("Of = %+v, %v; want #70, merged, at 3e72e6f", got, err)
	}
}
