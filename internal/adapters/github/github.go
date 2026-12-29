package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/empowerite/kit/internal/ports"
)

// Answer is what an address answers: a status and a body.
type Answer struct {
	Status int
	Body   string
}

// Memory is a transport that answers from memory, by address, and keeps the headers of the last request. kit's tests
// use it, since no test the gate runs opens a connection, and a test may not name net/http.
type Memory struct {
	answers map[string]Answer
	mu      sync.Mutex
	headers map[string]string
}

func memory(answers map[string]Answer) *Memory { return &Memory{answers: answers} }

// Headers gives the headers of the last request.
func (m *Memory) Headers() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.headers
}

func (m *Memory) RoundTrip(req *http.Request) (*http.Response, error) {
	m.mu.Lock()
	m.headers = map[string]string{}
	for key := range req.Header {
		m.headers[key] = req.Header.Get(key)
	}
	m.mu.Unlock()
	a, ok := m.answers[req.URL.String()]
	if !ok {
		return nil, fmt.Errorf("nothing at %s", req.URL)
	}
	return &http.Response{StatusCode: a.Status, Body: io.NopCloser(bytes.NewReader([]byte(a.Body))), Request: req}, nil
}

// The longest kit waits: for an answer of GitHub's API, and for a whole download.
const (
	asking      = 30 * time.Second
	downloading = 10 * time.Minute
)

// asked is the most an answer of GitHub's API may hold.
const asked = 16 << 20

// client gives the client that sends through m, or through the machine's network where m is nil, and that waits no
// longer than timeout for a whole answer.
func client(m *Memory, timeout time.Duration) *http.Client {
	c := &http.Client{Timeout: timeout}
	if m != nil {
		c.Transport = m
	}
	return c
}

// get asks an address, with headers, and gives its status and its body, which it refuses past limit bytes.
func get(ctx context.Context, c *http.Client, url string, headers map[string]string, limit int64) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && int64(len(body)) > limit {
		err = fmt.Errorf("%s holds more than %d bytes", url, limit)
	}
	return resp.StatusCode, body, err
}

// Releases is GitHub's releases, read through its API, with a token where there is one.
type Releases struct {
	client *http.Client
	token  string
}

// NewReleases gives GitHub's releases, asked with token, or with none where it is "". m is nil for the real GitHub.
func NewReleases(token string, m *Memory) Releases { return Releases{client(m, asking), token} }

// release is what GitHub says of a release.
type release struct {
	Tag    string `json:"tag_name"`
	Assets []struct {
		Name   string  `json:"name"`
		URL    string  `json:"browser_download_url"`
		Digest *string `json:"digest"`
	} `json:"assets"`
}

func (r Releases) release(ctx context.Context, repo, path, missing string) (release, error) {
	var got release
	return got, api(ctx, r.client, r.token, repo, "/releases/"+path, missing, &got)
}

// absent is the error of api's where GitHub does not have what was asked for: repo has the missing words.
type absent struct{ repo, missing string }

func (a absent) Error() string { return "github: " + a.repo + " has " + a.missing }

// api asks GitHub's API for what path holds of repo, with token where there is one, and reads its answer into into.
// A repository or a thing that GitHub does not have is the missing words.
func api(ctx context.Context, c *http.Client, token, repo, path, missing string, into any) error {
	headers := map[string]string{"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28"}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	status, body, err := get(ctx, c, "https://api.github.com/repos/"+repo+path, headers, asked)
	switch {
	case err != nil:
		return fmt.Errorf("github: %w", err)
	case status == http.StatusNotFound:
		return absent{repo, missing}
	case status != http.StatusOK:
		var said struct{ Message string }
		json.Unmarshal(body, &said)
		return fmt.Errorf("github: %s: %d: %s", repo, status, said.Message)
	}
	if err := json.Unmarshal(body, into); err != nil {
		return fmt.Errorf("github: %s: %w", repo, err)
	}
	return nil
}

// Changes is GitHub's pull requests, read through its API, with a token where there is one.
type Changes struct {
	client *http.Client
	token  string
}

// NewChanges gives GitHub's pull requests, asked with token, or with none where it is "". m is nil for the real
// GitHub.
func NewChanges(token string, m *Memory) Changes { return Changes{client(m, asking), token} }

// Of asks for the pull requests of every state whose head is branch in repo itself, newest first, as GitHub gives
// them. A branch has few, so one page of a hundred holds them.
func (c Changes) Of(ctx context.Context, repo, branch string) ([]ports.Change, error) {
	owner, _, _ := strings.Cut(repo, "/")
	query := url.Values{"state": {"all"}, "head": {owner + ":" + branch}, "per_page": {"100"}}
	var got []struct {
		Number int     `json:"number"`
		State  string  `json:"state"`
		Merged *string `json:"merged_at"`
		URL    string  `json:"html_url"`
		Head   struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := api(ctx, c.client, c.token, repo, "/pulls?"+query.Encode(), "no such repository, or none this token can read", &got); err != nil {
		return nil, err
	}
	changes := []ports.Change{}
	for _, pr := range got {
		state := pr.State
		if pr.Merged != nil {
			state = "merged"
		}
		changes = append(changes, ports.Change{Number: pr.Number, State: state, Head: pr.Head.SHA, URL: pr.URL})
	}
	return changes, nil
}

// Holds asks GitHub to compare commit with head: head holds commit where it is commit, or is ahead of it. GitHub has
// no comparison where it does not have commit, or where the two share no history, and then head does not hold it. A
// comparison gives one commit to a page, since kit reads only its status.
func (c Changes) Holds(ctx context.Context, repo, head, commit string) (bool, error) {
	var got struct {
		Status string `json:"status"`
	}
	path := "/compare/" + url.PathEscape(commit) + "..." + url.PathEscape(head) + "?per_page=1"
	err := api(ctx, c.client, c.token, repo, path, "no comparison of "+commit+" with "+head, &got)
	if errors.As(err, &absent{}) {
		return false, nil
	}
	return got.Status == "identical" || got.Status == "ahead", err
}

func (r Releases) Assets(ctx context.Context, repo, tag string) (map[string]ports.Asset, error) {
	got, err := r.release(ctx, repo, "tags/"+tag, "no release "+tag)
	if err != nil {
		return nil, err
	}
	assets := map[string]ports.Asset{}
	for _, a := range got.Assets {
		digest := ""
		if a.Digest != nil {
			digest = *a.Digest
		}
		assets[a.Name] = ports.Asset{URL: a.URL, Digest: digest}
	}
	return assets, nil
}

// List reads every page of a repository's releases, a hundred to a page, until a page holds fewer: a prefix may
// allow a release on any of them. GitHub lists them newest first. A draft is no release yet, and is left out.
func (r Releases) List(ctx context.Context, repo string) ([]ports.Release, error) {
	var list []ports.Release
	for page := 1; ; page++ {
		var got []struct {
			Tag        string `json:"tag_name"`
			Prerelease bool   `json:"prerelease"`
			Draft      bool   `json:"draft"`
		}
		query := url.Values{"per_page": {"100"}, "page": {fmt.Sprint(page)}}
		if err := api(ctx, r.client, r.token, repo, "/releases?"+query.Encode(), "no releases", &got); err != nil {
			return nil, err
		}
		for _, release := range got {
			if !release.Draft {
				list = append(list, ports.Release{Tag: release.Tag, Prerelease: release.Prerelease})
			}
		}
		if len(got) < 100 {
			break
		}
	}
	if len(list) == 0 {
		return nil, absent{repo, "no release"}
	}
	return list, nil
}

// Downloads fetches what an address holds, following GitHub's redirects to where its files are kept.
type Downloads struct{ client *http.Client }

// NewDownloads gives downloads through m, or the real ones where m is nil.
func NewDownloads(m *Memory) Downloads { return Downloads{client(m, downloading)} }

func (d Downloads) Get(ctx context.Context, url string, limit int64) ([]byte, error) {
	status, body, err := get(ctx, d.client, url, nil, limit)
	switch {
	case err != nil:
		return nil, fmt.Errorf("download: %w", err)
	case status != http.StatusOK:
		return nil, fmt.Errorf("download: %s: %d", url, status)
	}
	return body, nil
}
