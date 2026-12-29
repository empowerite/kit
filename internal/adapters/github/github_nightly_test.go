//go:build nightly

package github

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/empowerite/kit/internal/ports"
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

func TestListPagesPastAHundredReleasesForReal(t *testing.T) {
	// cli/cli has had more than a hundred releases since 2020, v1.0.0 among its first.
	list, err := NewReleases(os.Getenv("GH_TOKEN"), nil).List(ctx, "cli/cli")
	if err != nil || len(list) <= 100 || !slices.ContainsFunc(list, func(r ports.Release) bool { return r.Tag == "v1.0.0" }) {
		t.Errorf("List gave %d releases, %v; want more than a hundred, v1.0.0 among them", len(list), err)
	}
}

func TestKitsOwnChangesForReal(t *testing.T) {
	// The branch of #64 merged as #70, and GitHub keeps its last commit.
	got, err := NewChanges(os.Getenv("GH_TOKEN"), nil).Of(ctx, "empowerite/kit", "64-the-toolchains-minor-findings")
	if err != nil || len(got) != 1 || got[0].Number != 70 || got[0].State != "merged" ||
		!strings.HasPrefix(got[0].Head, "3e72e6f") {
		t.Errorf("Of = %+v, %v; want #70, merged, at 3e72e6f", got, err)
	}
	// The branch of #47 stood two commits behind the last head of #57, its change, which comes from it.
	changes := NewChanges(os.Getenv("GH_TOKEN"), nil)
	head, behind := "14bfd668ae6b930c19378168306bd2ee58861b9c", "72bf6a7541fb9488ad66aa8315f748d9e0e7e063"
	if held, err := changes.Holds(ctx, "empowerite/kit", head, behind); !held || err != nil {
		t.Errorf("Holds of a commit #57's head comes from = %v, %v; want true", held, err)
	}
	if held, err := changes.Holds(ctx, "empowerite/kit", behind, head); held || err != nil {
		t.Errorf("Holds of a commit that comes after the head = %v, %v; want false", held, err)
	}
	if held, err := changes.Holds(ctx, "empowerite/kit", head, strings.Repeat("0", 40)); held || err != nil {
		t.Errorf("Holds of a commit GitHub does not have = %v, %v; want false", held, err)
	}
}
