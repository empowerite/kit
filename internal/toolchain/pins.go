package toolchain

import (
	"bytes"
	"errors"

	"go.yaml.in/yaml/v4"

	"github.com/empowerite/kit/internal/sources"
)

// Repin gives kit.yml's text with a pin written: the pin of the same tool, where kit.yml has one, takes its version,
// and a tool not yet pinned is added. The rest of the file, and its comments, are kept.
func Repin(text string, pin sources.Pin) (string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return "", err
	}
	if len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	top := doc.Content[0]
	if top.Kind != yaml.MappingNode {
		return "", errors.New("kit.yml: it is not a mapping of keys to values")
	}
	tools := value(top, "tools", func() *yaml.Node { return &yaml.Node{Kind: yaml.SequenceNode} })
	if tools.Kind != yaml.SequenceNode {
		return "", errors.New("kit.yml: tools: is not a list of pins")
	}
	var pinned *yaml.Node
	for _, item := range tools.Content {
		at := item
		for i := 0; item.Kind == yaml.MappingNode && i+1 < len(item.Content); i += 2 {
			if item.Content[i].Value == "pin" {
				at = item.Content[i+1]
			}
		}
		if was, err := sources.ParsePin(at.Value); err == nil && was.Key() == pin.Key() {
			pinned = at
		}
	}
	if pinned == nil {
		pinned = &yaml.Node{Kind: yaml.ScalarNode}
		tools.Content = append(tools.Content, pinned)
	}
	pinned.Value, pinned.Tag, pinned.Style = pin.String(), "!!str", 0
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	err := enc.Encode(&doc)
	enc.Close()
	return b.String(), err
}

// value gives the value of a mapping's key, adding the key with the value made where the mapping has none.
func value(mapping *yaml.Node, key string, made func() *yaml.Node) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	v := made()
	mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, v)
	return v
}
