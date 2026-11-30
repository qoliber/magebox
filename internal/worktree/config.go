package worktree

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"qoliber/magebox/internal/config"
)

// SuffixHost inserts ".<suffix>" before the final label (the TLD) of host:
// "shop.localhost" + "b2b-case" -> "shop.b2b-case.localhost". A host with no dot
// is treated as a bare TLD, so the suffix is prepended: "localhost" ->
// "b2b-case.localhost".
func SuffixHost(host, suffix string) string {
	idx := strings.LastIndex(host, ".")
	if idx == -1 {
		return suffix + "." + host
	}
	return host[:idx] + "." + suffix + host[idx:]
}

// DatabaseName returns the database of worktree name of a project whose own
// database is mainDB: "mystore" + "b2b-case" -> "mystore_b2b_case".
func DatabaseName(mainDB, name string) string {
	return identifier(mainDB) + "_" + identifier(name)
}

// identifier replaces the characters that need quoting in MySQL identifiers.
func identifier(s string) string {
	return strings.NewReplacer("-", "_", ".", "_").Replace(s)
}

// LocalConfig transforms a .magebox.yaml document into a worktree-specific
// .magebox.local.yaml, preserving the original comments and layout: it appends
// ".<suffix>" to the project name, inserts ".<suffix>" before the TLD of every
// domain host and sets database_name to the worktree's own database.
func LocalConfig(src []byte, suffix string) ([]byte, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(src, &root); err != nil {
		return nil, fmt.Errorf("failed to parse %s: %w", config.ConfigFileName, err)
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: unexpected document structure", config.ConfigFileName)
	}
	doc := root.Content[0]

	nameNode := mappingValue(doc, "name")
	if nameNode == nil || nameNode.Value == "" {
		return nil, fmt.Errorf("%s: name is required", config.ConfigFileName)
	}
	mainDB := strings.ReplaceAll(nameNode.Value, "-", "_")
	if dbNode := mappingValue(doc, "database_name"); dbNode != nil && dbNode.Value != "" {
		mainDB = dbNode.Value
	}
	setMappingValue(doc, "database_name", DatabaseName(mainDB, suffix))
	nameNode.Value += "." + suffix

	if domainsNode := mappingValue(doc, "domains"); domainsNode != nil && domainsNode.Kind == yaml.SequenceNode {
		for _, item := range domainsNode.Content {
			if item.Kind != yaml.MappingNode {
				continue
			}
			if hostNode := mappingValue(item, "host"); hostNode != nil {
				hostNode.Value = SuffixHost(hostNode.Value, suffix)
			}
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&root); err != nil {
		return nil, fmt.Errorf("failed to encode local config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("failed to encode local config: %w", err)
	}
	return buf.Bytes(), nil
}

// mappingValue returns the value node for key in a YAML mapping node, or nil.
func mappingValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// setMappingValue sets key to a scalar value, adding it after "name" when the
// mapping does not have it yet.
func setMappingValue(m *yaml.Node, key, value string) {
	if v := mappingValue(m, key); v != nil {
		v.Kind, v.Tag, v.Value, v.Style = yaml.ScalarNode, "!!str", value, 0
		return
	}
	pair := []*yaml.Node{
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: value},
	}
	at := len(m.Content)
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "name" {
			at = i + 2
			break
		}
	}
	m.Content = append(m.Content[:at], append(pair, m.Content[at:]...)...)
}

// HostPair maps a main project host to its worktree host.
type HostPair struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// HostPairs maps every host to its worktree variant. Longer hosts come first so
// a host is never rewritten through a shorter host it contains.
func HostPairs(hosts []string, name string) []HostPair {
	seen := make(map[string]bool)
	var pairs []HostPair
	for _, h := range hosts {
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		pairs = append(pairs, HostPair{Old: h, New: SuffixHost(h, name)})
	}
	sort.SliceStable(pairs, func(i, j int) bool { return len(pairs[i].Old) > len(pairs[j].Old) })
	return pairs
}
