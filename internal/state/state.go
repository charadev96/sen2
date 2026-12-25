package state

import (
	"fmt"
	"reflect"
	"sort"

	"github.com/goccy/go-yaml"
)

// Snap is a flattened, path-addressed snapshot of a serializable state struct.
type Snap map[string]any

// Change represents a single field transition between two snapshots.
type Change struct {
	Path string `yaml:"path"`
	From any    `yaml:"from"`
	To   any    `yaml:"to"`
}

// Snapshot serializes v to YAML and flattens its exported fields into a
// deterministic path-to-value map suitable for diffing.
func Snapshot(v any) (Snap, error) {
	raw, err := yaml.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("state snapshot marshal: %w", err)
	}

	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("state snapshot unmarshal: %w", err)
	}

	out := make(Snap)
	flatten("", doc, out)
	return out, nil
}

// Diff returns all sorted field changes between before and after.
func Diff(before, after Snap) []Change {
	keys := make(map[string]struct{}, len(before)+len(after))
	for k := range before {
		keys[k] = struct{}{}
	}
	for k := range after {
		keys[k] = struct{}{}
	}

	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)

	var changes []Change
	for _, k := range sorted {
		prev, okPrev := before[k]
		next, okNext := after[k]
		if okPrev == okNext && reflect.DeepEqual(prev, next) {
			continue
		}
		changes = append(changes, Change{
			Path: k,
			From: prev,
			To:   next,
		})
	}
	return changes
}

// EncodeWithID marshals v as a YAML mapping with an "id" key prepended.
func EncodeWithID(id string, v any) ([]byte, error) {
	raw, err := yaml.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("state encode marshal: %w", err)
	}

	var items yaml.MapSlice
	if err := yaml.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("state encode map: %w", err)
	}

	out := make(yaml.MapSlice, 0, len(items)+1)
	out = append(out, yaml.MapItem{Key: "id", Value: id})
	for _, item := range items {
		if item.Key == "id" {
			continue
		}
		out = append(out, item)
	}

	return yaml.Marshal(out)
}

// ExtractID reads the top-level "id" field from a serialized opponent mapping.
func ExtractID(data []byte) (string, error) {
	var header struct {
		ID string `yaml:"id"`
	}
	if err := yaml.Unmarshal(data, &header); err != nil {
		return "", fmt.Errorf("state extract id: %w", err)
	}
	if header.ID == "" {
		return "", fmt.Errorf("state extract id: missing id field")
	}
	return header.ID, nil
}

// Decode unmarshals YAML state data into dst (typically a pointer to an
// opponent struct). Unknown fields such as "id" are ignored.
func Decode(data []byte, dst any) error {
	if err := yaml.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("state decode: %w", err)
	}
	return nil
}

// Clone deep-copies src into dst via a YAML round-trip.
func Clone(src, dst any) error {
	raw, err := yaml.Marshal(src)
	if err != nil {
		return fmt.Errorf("state clone marshal: %w", err)
	}
	if err := yaml.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("state clone unmarshal: %w", err)
	}
	return nil
}

func flatten(prefix string, v any, out Snap) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			path := k
			if prefix != "" {
				path = prefix + "." + k
			}
			flatten(path, val, out)
		}
	case map[any]any:
		for k, val := range x {
			ks := fmt.Sprint(k)
			path := ks
			if prefix != "" {
				path = prefix + "." + ks
			}
			flatten(path, val, out)
		}
	case []any:
		for i, val := range x {
			path := fmt.Sprintf("%s[%d]", prefix, i)
			flatten(path, val, out)
		}
	default:
		if prefix != "" {
			out[prefix] = x
		}
	}
}
