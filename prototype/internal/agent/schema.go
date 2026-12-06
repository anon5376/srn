package agent

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// Schema is the JSON-Schema subset SRN capability descriptors use:
// type (object|string|number|integer|boolean|array), properties, required,
// additionalProperties(false only), maxLength, minimum, maximum, enum, items, maxItems.
type Schema struct {
	Type                 string             `json:"type"`
	Properties           map[string]*Schema `json:"properties,omitempty"`
	Required             []string           `json:"required,omitempty"`
	AdditionalProperties *bool              `json:"additionalProperties,omitempty"`
	MaxLength            *int               `json:"maxLength,omitempty"`
	Minimum              *float64           `json:"minimum,omitempty"`
	Maximum              *float64           `json:"maximum,omitempty"`
	Enum                 []any              `json:"enum,omitempty"`
	Items                *Schema            `json:"items,omitempty"`
	MaxItems             *int               `json:"maxItems,omitempty"`
}

// Validate checks raw JSON against the schema. Unknown fields are rejected
// unless additionalProperties is explicitly true (default here: reject).
func (s *Schema) Validate(raw json.RawMessage) error {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return fmt.Errorf("schema: invalid JSON: %w", err)
	}
	return s.check("$", v)
}

func (s *Schema) check(path string, v any) error {
	switch s.Type {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: want object", path)
		}
		for _, r := range s.Required {
			if _, ok := m[r]; !ok {
				return fmt.Errorf("%s: missing required %q", path, r)
			}
		}
		for k, x := range m {
			ps, ok := s.Properties[k]
			if !ok {
				if s.AdditionalProperties != nil && *s.AdditionalProperties {
					continue
				}
				return fmt.Errorf("%s: unexpected field %q", path, k)
			}
			if err := ps.check(path+"."+k, x); err != nil {
				return err
			}
		}
	case "string":
		str, ok := v.(string)
		if !ok {
			return fmt.Errorf("%s: want string", path)
		}
		if s.MaxLength != nil && utf8.RuneCountInString(str) > *s.MaxLength {
			return fmt.Errorf("%s: longer than %d", path, *s.MaxLength)
		}
	case "number", "integer":
		f, ok := v.(float64)
		if !ok {
			return fmt.Errorf("%s: want number", path)
		}
		if s.Type == "integer" && f != float64(int64(f)) {
			return fmt.Errorf("%s: want integer", path)
		}
		if s.Minimum != nil && f < *s.Minimum {
			return fmt.Errorf("%s: below minimum", path)
		}
		if s.Maximum != nil && f > *s.Maximum {
			return fmt.Errorf("%s: above maximum", path)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s: want boolean", path)
		}
	case "array":
		a, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s: want array", path)
		}
		if s.MaxItems != nil && len(a) > *s.MaxItems {
			return fmt.Errorf("%s: more than %d items", path, *s.MaxItems)
		}
		for i, x := range a {
			if s.Items != nil {
				if err := s.Items.check(fmt.Sprintf("%s[%d]", path, i), x); err != nil {
					return err
				}
			}
		}
	default:
		return fmt.Errorf("%s: unsupported schema type %q", path, s.Type)
	}
	if len(s.Enum) > 0 {
		for _, e := range s.Enum {
			if fmt.Sprint(e) == fmt.Sprint(v) {
				return nil
			}
		}
		return fmt.Errorf("%s: not in enum", path)
	}
	return nil
}

func ParseSchema(raw json.RawMessage) (*Schema, error) {
	var s Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return &s, nil
}
