package state

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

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
	return snapshot(v, false)
}

// PublicSnapshot serializes v to YAML, omits fields tagged `sen:"private"`,
// and flattens the remaining fields into a deterministic path-to-value map
// suitable for human- and agent-visible diffing.
func PublicSnapshot(v any) (Snap, error) {
	return snapshot(v, true)
}

func snapshot(v any, stripPrivate bool) (Snap, error) {
	raw, err := yaml.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("state snapshot marshal: %w", err)
	}

	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("state snapshot unmarshal: %w", err)
	}

	if stripPrivate {
		prunePrivate(reflect.ValueOf(v), doc, nil)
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

type docMap struct {
	strMap map[string]any
	anyMap map[any]any
}

func asDocMap(doc any) (docMap, bool) {
	switch m := doc.(type) {
	case map[string]any:
		return docMap{strMap: m}, true
	case map[any]any:
		return docMap{anyMap: m}, true
	default:
		return docMap{}, false
	}
}

func (m docMap) get(key string) (any, bool) {
	if m.strMap != nil {
		v, ok := m.strMap[key]
		return v, ok
	}
	if v, ok := m.anyMap[key]; ok {
		return v, true
	}
	for k, v := range m.anyMap {
		if fmt.Sprint(k) == key {
			return v, true
		}
	}
	return nil, false
}

func (m docMap) delete(key string) {
	if m.strMap != nil {
		delete(m.strMap, key)
		return
	}
	delete(m.anyMap, key)
	for k := range m.anyMap {
		if fmt.Sprint(k) == key {
			delete(m.anyMap, k)
		}
	}
}

func prunePrivate(rv reflect.Value, doc any, shadowed map[string]struct{}) {
	for rv.IsValid() && (rv.Kind() == reflect.Ptr || rv.Kind() == reflect.Interface) {
		if rv.IsNil() {
			return
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() || doc == nil {
		return
	}

	switch rv.Kind() {
	case reflect.Struct:
		m, ok := asDocMap(doc)
		if !ok {
			return
		}
		rt := rv.Type()
		outerNames := make(map[string]struct{}, rv.NumField())
		for i := range rv.NumField() {
			f := rt.Field(i)
			if isYAMLIgnored(f) {
				continue
			}
			name, inline := yamlFieldInfo(f)
			if !inline {
				outerNames[name] = struct{}{}
			}
		}

		for i := range rv.NumField() {
			f := rt.Field(i)
			if isYAMLIgnored(f) {
				continue
			}
			name, inline := yamlFieldInfo(f)
			private := hasSenOption(f, "private")

			if inline {
				merged := mergeShadowed(shadowed, outerNames)
				if private {
					deleteInlineKeys(rv.Field(i), m, merged)
				} else {
					prunePrivate(rv.Field(i), doc, merged)
				}
				continue
			}

			if _, isShadowed := shadowed[name]; isShadowed {
				continue
			}
			if private {
				m.delete(name)
				continue
			}
			if val, exists := m.get(name); exists {
				prunePrivate(rv.Field(i), val, nil)
			}
		}

	case reflect.Slice, reflect.Array:
		s, ok := doc.([]any)
		if !ok {
			return
		}
		n := min(rv.Len(), len(s))
		for i := range n {
			prunePrivate(rv.Index(i), s[i], nil)
		}

	case reflect.Map:
		m, ok := asDocMap(doc)
		if !ok {
			return
		}
		iter := rv.MapRange()
		for iter.Next() {
			k, ok := reflectKeyString(iter.Key())
			if !ok {
				continue
			}
			if _, isShadowed := shadowed[k]; isShadowed {
				continue
			}
			if val, exists := m.get(k); exists {
				prunePrivate(iter.Value(), val, nil)
			}
		}
	}
}

func deleteInlineKeys(rv reflect.Value, m docMap, shadowed map[string]struct{}) {
	for rv.IsValid() && (rv.Kind() == reflect.Ptr || rv.Kind() == reflect.Interface) {
		if rv.IsNil() {
			return
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return
	}

	switch rv.Kind() {
	case reflect.Struct:
		rt := rv.Type()
		outerNames := make(map[string]struct{}, rv.NumField())
		for i := range rv.NumField() {
			f := rt.Field(i)
			if isYAMLIgnored(f) {
				continue
			}
			name, inline := yamlFieldInfo(f)
			if !inline {
				outerNames[name] = struct{}{}
			}
		}
		for i := range rv.NumField() {
			f := rt.Field(i)
			if isYAMLIgnored(f) {
				continue
			}
			name, inline := yamlFieldInfo(f)
			if inline {
				deleteInlineKeys(rv.Field(i), m, mergeShadowed(shadowed, outerNames))
				continue
			}
			if _, isShadowed := shadowed[name]; isShadowed {
				continue
			}
			m.delete(name)
		}

	case reflect.Map:
		iter := rv.MapRange()
		for iter.Next() {
			k, ok := reflectKeyString(iter.Key())
			if !ok {
				continue
			}
			if _, isShadowed := shadowed[k]; isShadowed {
				continue
			}
			m.delete(k)
		}
	}
}

func mergeShadowed(a, b map[string]struct{}) map[string]struct{} {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	out := make(map[string]struct{}, len(a)+len(b))
	for k := range a {
		out[k] = struct{}{}
	}
	for k := range b {
		out[k] = struct{}{}
	}
	return out
}

func getYAMLTag(f reflect.StructField) string {
	tag := f.Tag.Get("yaml")
	if tag == "" {
		tag = f.Tag.Get("json")
	}
	return tag
}

func isYAMLIgnored(f reflect.StructField) bool {
	if f.PkgPath != "" && !f.Anonymous {
		return true
	}
	return getYAMLTag(f) == "-"
}

func yamlFieldInfo(f reflect.StructField) (name string, inline bool) {
	tag := getYAMLTag(f)
	name = strings.ToLower(f.Name)
	parts := strings.Split(tag, ",")
	if len(parts) > 0 && parts[0] != "" {
		name = parts[0]
	}
	for _, opt := range parts[1:] {
		if opt == "inline" {
			inline = true
		}
	}
	return name, inline
}

func hasSenOption(f reflect.StructField, want string) bool {
	tag := f.Tag.Get("sen")
	if tag == "" {
		return false
	}
	for opt := range strings.SplitSeq(tag, ",") {
		if strings.TrimSpace(opt) == want {
			return true
		}
	}
	return false
}

func reflectKeyString(k reflect.Value) (string, bool) {
	if k.CanInterface() {
		return fmt.Sprint(k.Interface()), true
	}
	switch k.Kind() {
	case reflect.String:
		return k.String(), true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(k.Int(), 10), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(k.Uint(), 10), true
	case reflect.Bool:
		return strconv.FormatBool(k.Bool()), true
	default:
		return "", false
	}
}
