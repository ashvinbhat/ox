package backup

import (
	"strings"

	"gopkg.in/yaml.v3"
)

// secretKey reports a YAML key whose value a backup leaves blank: ox.yaml
// holds the Slack webhook and the feedback password inline.
func secretKey(k string) bool {
	k = strings.ToLower(k)
	if strings.HasSuffix(k, "_env") {
		return false // names an env var, holds no secret
	}
	for _, w := range []string{"password", "passwd", "secret", "token", "credential", "webhook", "api_key", "apikey", "authorization", "private_key"} {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

// blankYAML empties every value under a secret key and returns the keys it
// emptied, dotted from the top. A file with nothing to blank comes back as is.
func blankYAML(b []byte) ([]byte, []string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, nil, err
	}
	var keys []string
	var walk func(n *yaml.Node, path string)
	walk = func(n *yaml.Node, path string) {
		switch n.Kind {
		case yaml.DocumentNode, yaml.SequenceNode:
			for _, c := range n.Content {
				walk(c, path)
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				p := k.Value
				if path != "" {
					p = path + "." + k.Value
				}
				if !secretKey(k.Value) {
					walk(v, p)
					continue
				}
				if v.Kind == yaml.ScalarNode && v.Value == "" {
					continue
				}
				*v = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: ""}
				keys = append(keys, p)
			}
		}
	}
	walk(&doc, "")
	if len(keys) == 0 {
		return b, nil, nil
	}
	out, err := yaml.Marshal(&doc)
	return out, keys, err
}
