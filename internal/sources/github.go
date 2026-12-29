package sources

import (
	"encoding/json"
	"fmt"
)

// openGitHub opens a source of the kind github: GitHub releases, each by a template the source's entries: hold, keyed
// by the repository, in the shape of kit's list.
func openGitHub(c Config, desk Desk) (Source, error) {
	entries, ok := c.Settings["entries"]
	if !ok {
		return nil, fmt.Errorf("the source %s takes entries:, and has none", c.Name)
	}
	if err := settled(c, "entries"); err != nil {
		return nil, err
	}
	text, _ := json.Marshal(entries)
	var templates map[string]Template
	if err := json.Unmarshal(text, &templates); err != nil {
		return nil, fmt.Errorf("the source %s: entries: %v", c.Name, err)
	}
	for repo, t := range templates {
		t.GitHub = repo
		templates[repo] = t
	}
	return releases{c.Name, "github", "the entries of the source " + c.Name + " hold", templates, desk.Releases}, nil
}
