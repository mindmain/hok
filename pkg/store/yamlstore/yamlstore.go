// Package yamlstore loads flat graph resources from YAML files, directories,
// and ordered overlay layers with strict schema validation.
package yamlstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/mindmain/hok/pkg/spi"
)

// Store implements spi.RawResourceStore for YAML base paths and ordered overlay layers.
type Store struct {
	layers [][]string
}

// New creates a Store with basePaths as layer 0 and each overlayPath as an independent
// subsequent overlay layer that may intentionally replace matching (Namespace, Kind, ID) entries.
func New(basePaths []string, overlayPaths ...string) *Store {
	layers := make([][]string, 0, 1+len(overlayPaths))
	if len(basePaths) > 0 {
		layers = append(layers, slices.Clone(basePaths))
	}
	for _, o := range overlayPaths {
		if strings.TrimSpace(o) == "" {
			continue
		}
		layers = append(layers, []string{o})
	}
	return &Store{layers: layers}
}

// NewWithLayers creates a Store with explicit path layers merged in order.
func NewWithLayers(layers [][]string) *Store {
	copied := make([][]string, 0, len(layers))
	for _, l := range layers {
		if len(l) == 0 {
			continue
		}
		copied = append(copied, slices.Clone(l))
	}
	return &Store{layers: copied}
}

// Load expands directories lexicographically, parses grouped and envelope YAML documents,
// rejects duplicate keys within the same layer, and merges overlay layers in order.
func (s *Store) Load(ctx context.Context) ([]spi.RawResource, error) {
	merged := make(map[spi.ResourceKey]spi.RawResource)
	order := make([]spi.ResourceKey, 0)

	for layerIdx, layerPaths := range s.layers {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("yamlstore load aborted: %w", err)
		}
		files, err := expandPaths(layerPaths)
		if err != nil {
			return nil, fmt.Errorf("layer %d: %w", layerIdx, err)
		}

		layerSeen := make(map[spi.ResourceKey]string)
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("yamlstore load aborted: %w", err)
			}
			resources, err := loadFile(file)
			if err != nil {
				return nil, err
			}
			for _, res := range resources {
				key := res.Key()
				if prevSrc, dup := layerSeen[key]; dup {
					return nil, fmt.Errorf("duplicate resource %s in layer %d (first: %s, duplicate: %s)", key, layerIdx, prevSrc, res.Source)
				}
				layerSeen[key] = res.Source
				if _, exists := merged[key]; !exists {
					order = append(order, key)
				}
				merged[key] = res
			}
		}
	}

	out := make([]spi.RawResource, 0, len(order))
	for _, k := range order {
		out = append(out, merged[k])
	}
	return out, nil
}

func expandPaths(paths []string) ([]string, error) {
	var files []string
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("stat %q: %w", p, err)
		}
		if !info.IsDir() {
			files = append(files, p)
			continue
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return nil, fmt.Errorf("read dir %q: %w", p, err)
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext == ".yaml" || ext == ".yml" {
				files = append(files, filepath.Join(p, e.Name()))
			}
		}
	}
	return files, nil
}

func loadFile(path string) ([]spi.RawResource, error) {
	// #nosec G304 -- config paths are explicitly supplied by the operator or library caller.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	var resources []spi.RawResource

	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		if doc.Kind == 0 || len(doc.Content) == 0 {
			continue
		}
		root := doc.Content[0]
		if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
			continue
		}
		res, err := parseDocument(path, root)
		if err != nil {
			return nil, err
		}
		resources = append(resources, res...)
	}

	return resources, nil
}

func parseDocument(path string, root *yaml.Node) ([]spi.RawResource, error) {
	switch root.Kind {
	case yaml.SequenceNode:
		out := make([]spi.RawResource, 0, len(root.Content))
		for _, item := range root.Content {
			res, err := parseEnvelopeNode(path, spi.DefaultNamespace, item)
			if err != nil {
				return nil, err
			}
			out = append(out, res)
		}
		return out, nil
	case yaml.MappingNode:
		if hasMappingKey(root, "kind") && hasMappingKey(root, "id") {
			res, err := parseEnvelopeNode(path, spi.DefaultNamespace, root)
			if err != nil {
				return nil, err
			}
			return []spi.RawResource{res}, nil
		}
		return parseGroupedDocument(path, root)
	default:
		return nil, fmt.Errorf("%s:%d: expected YAML mapping or sequence document", path, root.Line)
	}
}

func parseGroupedDocument(path string, root *yaml.Node) ([]spi.RawResource, error) {
	if root == nil || root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: expected mapping document", path)
	}

	ns := spi.DefaultNamespace
	sections := make(map[string]*yaml.Node)
	for i := 0; i+1 < len(root.Content); i += 2 {
		keyNode := root.Content[i]
		valNode := root.Content[i+1]
		key := keyNode.Value
		switch key {
		case "namespace", "funcs", "commands", "steps", "branches", "routes", "resources":
			sections[key] = valNode
		default:
			return nil, fmt.Errorf("%s:%d: invalid document schema: unknown field %q", path, keyNode.Line, key)
		}
	}

	if nsNode, ok := sections["namespace"]; ok && !isNullNode(nsNode) {
		var parsedNS string
		if err := decodeStrictNode(nsNode, &parsedNS); err != nil {
			return nil, fmt.Errorf("%s:%d: invalid namespace: %w", path, nsNode.Line, err)
		}
		if parsedNS != "" {
			ns = parsedNS
		}
	}

	var out []spi.RawResource
	appendMapSection := func(sectionKey string, kind spi.ResourceKind, allowInlineFunc bool) error {
		secNode, ok := sections[sectionKey]
		if !ok || secNode == nil || (secNode.Kind == yaml.ScalarNode && secNode.Tag == "!!null") {
			return nil
		}
		if secNode.Kind != yaml.MappingNode {
			return fmt.Errorf("%s:%d: %s must be a YAML mapping", path, secNode.Line, sectionKey)
		}
		entries := make(map[string]*yaml.Node, len(secNode.Content)/2)
		for i := 0; i+1 < len(secNode.Content); i += 2 {
			idNode := secNode.Content[i]
			valNode := secNode.Content[i+1]
			if _, dup := entries[idNode.Value]; dup {
				return fmt.Errorf("%s:%d: duplicate %s key %q", path, idNode.Line, sectionKey, idNode.Value)
			}
			entries[idNode.Value] = valNode
		}
		for _, id := range slices.Sorted(maps.Keys(entries)) {
			res, err := parseNamedResource(path, ns, kind, id, entries[id], allowInlineFunc)
			if err != nil {
				return err
			}
			out = append(out, res)
		}
		return nil
	}

	if err := appendMapSection("funcs", spi.KindFunc, true); err != nil {
		return nil, err
	}
	if err := appendMapSection("commands", spi.KindCommand, false); err != nil {
		return nil, err
	}
	if err := appendMapSection("steps", spi.KindStep, false); err != nil {
		return nil, err
	}
	if err := appendMapSection("branches", spi.KindBranch, false); err != nil {
		return nil, err
	}
	if err := appendMapSection("routes", spi.KindRoute, false); err != nil {
		return nil, err
	}

	if resNode, ok := sections["resources"]; ok && !isNullNode(resNode) {
		if resNode.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("%s:%d: resources must be a YAML sequence", path, resNode.Line)
		}
		for _, item := range resNode.Content {
			res, err := parseEnvelopeNode(path, ns, item)
			if err != nil {
				return nil, err
			}
			out = append(out, res)
		}
	}

	return out, nil
}

func parseNamedResource(path, ns string, kind spi.ResourceKind, id string, node *yaml.Node, allowInlineFunc bool) (spi.RawResource, error) {
	line := 0
	if node != nil {
		line = node.Line
	}
	if id == "" {
		return spi.RawResource{}, fmt.Errorf("%s:%d: %s resource id must not be empty", path, line, kind)
	}
	if node == nil || (node.Kind == yaml.ScalarNode && node.Tag == "!!null") {
		return spi.RawResource{
			Namespace: ns,
			Kind:      kind,
			ID:        id,
			Spec:      &yamlSpecDecoder{node: nil},
			Source:    fmt.Sprintf("%s:%d", path, line),
		}, nil
	}
	if node.Kind != yaml.MappingNode {
		return spi.RawResource{}, fmt.Errorf("%s:%d: %s.%s must be a YAML mapping", path, line, kind, id)
	}

	// Allow funcs to specify params/expr directly under the function ID without an extra "spec:" wrapper.
	if allowInlineFunc && !hasMappingKey(node, "spec") {
		return spi.RawResource{
			Namespace: ns,
			Kind:      kind,
			ID:        id,
			Spec:      &yamlSpecDecoder{node: cloneNode(node)},
			Source:    fmt.Sprintf("%s:%d", path, line),
		}, nil
	}

	var typ string
	var labels map[string]string
	var specNode *yaml.Node
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode := node.Content[i]
		valNode := node.Content[i+1]
		switch keyNode.Value {
		case "type":
			if err := decodeStrictNode(valNode, &typ); err != nil {
				return spi.RawResource{}, fmt.Errorf("%s:%d: invalid %s %q type: %w", path, keyNode.Line, kind, id, err)
			}
		case "labels":
			if err := decodeStrictNode(valNode, &labels); err != nil {
				return spi.RawResource{}, fmt.Errorf("%s:%d: invalid %s %q labels: %w", path, keyNode.Line, kind, id, err)
			}
		case "spec":
			specNode = cloneNode(valNode)
		default:
			return spi.RawResource{}, fmt.Errorf("%s:%d: invalid %s %q: unknown field %q", path, keyNode.Line, kind, id, keyNode.Value)
		}
	}

	return spi.RawResource{
		Namespace: ns,
		Kind:      kind,
		Type:      typ,
		ID:        id,
		Labels:    maps.Clone(labels),
		Spec:      &yamlSpecDecoder{node: specNode},
		Source:    fmt.Sprintf("%s:%d", path, line),
	}, nil
}

func parseEnvelopeNode(path, defaultNS string, node *yaml.Node) (spi.RawResource, error) {
	if node == nil || node.Kind != yaml.MappingNode {
		line := 0
		if node != nil {
			line = node.Line
		}
		return spi.RawResource{}, fmt.Errorf("%s:%d: resource envelope must be a YAML mapping", path, line)
	}

	var ns string
	var kind spi.ResourceKind
	var typ string
	var id string
	var labels map[string]string
	var specNode *yaml.Node

	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode := node.Content[i]
		valNode := node.Content[i+1]
		switch keyNode.Value {
		case "namespace":
			if err := decodeStrictNode(valNode, &ns); err != nil {
				return spi.RawResource{}, fmt.Errorf("%s:%d: invalid resource envelope namespace: %w", path, keyNode.Line, err)
			}
		case "kind":
			var rawKind string
			if err := decodeStrictNode(valNode, &rawKind); err != nil {
				return spi.RawResource{}, fmt.Errorf("%s:%d: invalid resource envelope kind: %w", path, keyNode.Line, err)
			}
			kind = spi.ResourceKind(rawKind)
		case "type":
			if err := decodeStrictNode(valNode, &typ); err != nil {
				return spi.RawResource{}, fmt.Errorf("%s:%d: invalid resource envelope type: %w", path, keyNode.Line, err)
			}
		case "id":
			if err := decodeStrictNode(valNode, &id); err != nil {
				return spi.RawResource{}, fmt.Errorf("%s:%d: invalid resource envelope id: %w", path, keyNode.Line, err)
			}
		case "labels":
			if err := decodeStrictNode(valNode, &labels); err != nil {
				return spi.RawResource{}, fmt.Errorf("%s:%d: invalid resource envelope labels: %w", path, keyNode.Line, err)
			}
		case "spec":
			specNode = cloneNode(valNode)
		default:
			return spi.RawResource{}, fmt.Errorf("%s:%d: invalid resource envelope: unknown field %q", path, keyNode.Line, keyNode.Value)
		}
	}

	if kind == "" {
		return spi.RawResource{}, fmt.Errorf("%s:%d: resource envelope missing 'kind'", path, node.Line)
	}
	if id == "" {
		return spi.RawResource{}, fmt.Errorf("%s:%d: resource envelope missing 'id'", path, node.Line)
	}
	if ns == "" {
		ns = defaultNS
	}
	if ns == "" {
		ns = spi.DefaultNamespace
	}
	return spi.RawResource{
		Namespace: ns,
		Kind:      kind,
		Type:      typ,
		ID:        id,
		Labels:    maps.Clone(labels),
		Spec:      &yamlSpecDecoder{node: specNode},
		Source:    fmt.Sprintf("%s:%d", path, node.Line),
	}, nil
}

type yamlSpecDecoder struct {
	node *yaml.Node
}

func (d *yamlSpecDecoder) Decode(target any) error {
	if d == nil || d.node == nil || d.node.Kind == 0 {
		return nil
	}
	if d.node.Kind == yaml.ScalarNode && d.node.Tag == "!!null" {
		return nil
	}
	return decodeStrictNode(d.node, target)
}

func decodeStrictNode(node *yaml.Node, target any) error {
	data, err := yaml.Marshal(node)
	if err != nil {
		return fmt.Errorf("marshal yaml node: %w", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(target); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func hasMappingKey(node *yaml.Node, key string) bool {
	if node == nil || node.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return true
		}
	}
	return false
}

func isNullNode(n *yaml.Node) bool {
	return n == nil || n.Kind == 0 || (n.Kind == yaml.ScalarNode && n.Tag == "!!null")
}

func cloneNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Content) > 0 {
		cp.Content = make([]*yaml.Node, len(n.Content))
		for i, child := range n.Content {
			cp.Content[i] = cloneNode(child)
		}
	}
	return &cp
}
