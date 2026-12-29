package config

import (
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

var nodeType = reflect.TypeOf(yaml.Node{})

// Decode decodes n into v, matching mapping keys to v's yaml tags
// case-insensitively (so MANGATHR_DATABASE_POSTGRES_DBNAME reaches dbName).
// A nil n leaves v untouched. Unknown keys are an error.
func Decode(n *yaml.Node, v any) error {
	if n == nil || n.Kind == 0 {
		return nil
	}
	canon(n, reflect.TypeOf(v))
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	// Round-trip through a decoder so KnownFields catches typos.
	b, err := yaml.Marshal(n)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// canon rewrites mapping keys in n to the exact yaml tag of the matching field of t.
func canon(n *yaml.Node, t reflect.Type) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if n.Kind == yaml.DocumentNode {
		for _, c := range n.Content {
			canon(c, t)
		}
		return
	}
	if t == nodeType {
		return
	}
	switch {
	case t.Kind() == reflect.Struct && n.Kind == yaml.MappingNode:
		fields := map[string]reflect.StructField{}
		collect(t, fields)
		for i := 0; i+1 < len(n.Content); i += 2 {
			if f, ok := fields[strings.ToLower(n.Content[i].Value)]; ok {
				n.Content[i].Value = tagName(f)
				canon(n.Content[i+1], f.Type)
			}
		}
	case t.Kind() == reflect.Map && n.Kind == yaml.MappingNode:
		for i := 1; i < len(n.Content); i += 2 {
			canon(n.Content[i], t.Elem())
		}
	case t.Kind() == reflect.Slice && n.Kind == yaml.SequenceNode:
		for _, c := range n.Content {
			canon(c, t.Elem())
		}
	case t.Kind() == reflect.Slice && n.Kind == yaml.ScalarNode && strings.HasPrefix(n.Value, "["):
		// A list from env or --set ("[en, fr]"). Only parsed where a list is
		// expected, so a password starting with '[' stays a string.
		var doc yaml.Node
		if yaml.Unmarshal([]byte(n.Value), &doc) == nil && len(doc.Content) > 0 {
			*n = *doc.Content[0]
			canon(n, t)
		}
	}
}

// collect maps lowercased yaml names to fields, flattening ",inline" structs.
func collect(t reflect.Type, fields map[string]reflect.StructField) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		switch {
		case strings.Contains(f.Tag.Get("yaml"), ",inline") && f.Type.Kind() == reflect.Struct:
			collect(f.Type, fields)
		case f.IsExported() && tagName(f) != "-":
			fields[strings.ToLower(tagName(f))] = f
		}
	}
}

func tagName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
	if name == "" {
		return strings.ToLower(f.Name)
	}
	return name
}

// Set assigns value at the dotted path in mapping node root, creating
// intermediate mappings. Existing keys match case-insensitively. The value is
// a scalar; Decode parses "[en, fr]" as a list where the field is a list.
func Set(root *yaml.Node, path, value string) error {
	val := &yaml.Node{Kind: yaml.ScalarNode, Value: value}

	n := root
	keys := strings.Split(path, ".")
	for i, k := range keys {
		if n.Kind != yaml.MappingNode {
			return fmt.Errorf("%s is not a mapping", strings.Join(keys[:i], "."))
		}
		var next *yaml.Node
		for j := 0; j+1 < len(n.Content); j += 2 {
			if strings.EqualFold(n.Content[j].Value, k) {
				next = n.Content[j+1]
				if i == len(keys)-1 {
					n.Content[j+1] = val
				}
				break
			}
		}
		if next == nil {
			next = &yaml.Node{Kind: yaml.MappingNode}
			if i == len(keys)-1 {
				next = val
			}
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k}, next)
		}
		n = next
	}
	return nil
}

// Redacted returns c as YAML with secret-looking values masked.
func (c *Config) Redacted() ([]byte, error) {
	var n yaml.Node
	if err := n.Encode(c); err != nil {
		return nil, err
	}
	redact(&n, false, c.secret)
	return yaml.Marshal(&n)
}

// redact masks secret-looking values under n, and every value under all
// (hook headers and env, postgres opts can each carry credentials) and every
// value that came from a ${VAR}.
func redact(n *yaml.Node, all bool, secret map[string]bool) {
	for i, c := range n.Content {
		sub := all
		if n.Kind == yaml.MappingNode && i%2 == 1 {
			k := strings.ToLower(n.Content[i-1].Value)
			sub = all || k == "headers" || k == "env" || k == "opts" ||
				strings.Contains(k, "password") || strings.Contains(k, "secret") ||
				strings.Contains(k, "token") || strings.Contains(k, "url")
		}
		if (sub || secret[c.Value]) && c.Kind == yaml.ScalarNode && c.Value != "" && (n.Kind != yaml.MappingNode || i%2 == 1) {
			c.Value, c.Tag, c.Style = "****", "!!str", 0
		}
		redact(c, sub, secret)
	}
}
