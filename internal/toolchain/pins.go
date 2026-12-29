package toolchain

import (
	"bytes"
	"errors"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/empowerite/kit/internal/sources"
)

// Repin gives kit.yml's text with a pin written: the pin of the same tool, where kit.yml has one, takes its version,
// and a tool not yet pinned is added. The rest of the file, and its comments, are kept.
func Repin(text string, pin sources.Pin) (string, error) {
	doc, tools, err := pinsIn(text)
	if err != nil {
		return "", err
	}
	var pinned *yaml.Node
	if at := pinAt(tools, pin.Key()); at >= 0 {
		pinned = scalarOf(tools.Content[at])
	} else {
		pinned = &yaml.Node{Kind: yaml.ScalarNode}
		tools.Content = append(tools.Content, pinned)
	}
	pinned.Value, pinned.Tag, pinned.Style = pin.String(), "!!str", 0
	return encoded(doc)
}

// Unpin gives kit.yml's text with a pin taken out, with its settings and its comments. The rest of the file, and its
// comments, are kept.
func Unpin(text string, pin sources.Pin) (string, error) {
	doc, tools, err := pinsIn(text)
	if err != nil {
		return "", err
	}
	if at := pinAt(tools, pin.Key()); at >= 0 {
		tools.Content = slices.Delete(tools.Content, at, at+1)
	}
	if len(tools.Content) == 0 {
		// An empty list is written [], on the line of its key, where a comment of that line would end it: the
		// comment goes above.
		key := doc.Content[0].Content[slices.Index(doc.Content[0].Content, tools)-1]
		var said []string
		for _, comment := range []string{key.HeadComment, key.LineComment, tools.HeadComment, tools.LineComment} {
			if comment != "" {
				said = append(said, comment)
			}
		}
		key.HeadComment, key.LineComment, tools.HeadComment, tools.LineComment = strings.Join(said, "\n"), "", "", ""
		tools.Style = yaml.FlowStyle
	}
	return encoded(doc)
}

// pinsIn reads kit.yml's text, and gives it with its list of pins, made where it has none.
func pinsIn(text string) (*yaml.Node, *yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, nil, err
	}
	if len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	top := doc.Content[0]
	if top.Kind != yaml.MappingNode {
		return nil, nil, errors.New("kit.yml: it is not a mapping of keys to values")
	}
	tools := value(top, "tools", func() *yaml.Node { return &yaml.Node{Kind: yaml.SequenceNode} })
	if tools.Kind != yaml.SequenceNode {
		return nil, nil, errors.New("kit.yml: tools: is not a list of pins")
	}
	return &doc, tools, nil
}

// pinAt gives the index in the list of pins of the pin of a key, or -1 where the list has none.
func pinAt(tools *yaml.Node, key string) int {
	return slices.IndexFunc(tools.Content, func(item *yaml.Node) bool {
		was, err := sources.ParsePin(scalarOf(item).Value)
		return err == nil && was.Key() == key
	})
}

// scalarOf gives the node of an item's pin: the item, where it is the pin alone, or its pin: where it is a mapping.
func scalarOf(item *yaml.Node) *yaml.Node {
	for i := 0; item.Kind == yaml.MappingNode && i+1 < len(item.Content); i += 2 {
		if item.Content[i].Value == "pin" {
			return item.Content[i+1]
		}
	}
	return item
}

// encoded writes kit.yml's text, as kit writes YAML.
func encoded(doc *yaml.Node) (string, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	err := enc.Encode(doc)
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
