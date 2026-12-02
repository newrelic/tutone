package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"

	log "github.com/sirupsen/logrus"

	"github.com/newrelic/tutone/internal/util"
)

// Type defines a specific type within the schema
type Type struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Kind        Kind   `json:"kind,omitempty"`

	EnumValues    []EnumValue `json:"enumValues,omitempty"`
	Fields        []Field     `json:"fields,omitempty"`
	InputFields   []Field     `json:"inputFields,omitempty"`
	Interfaces    []TypeRef   `json:"interfaces,omitempty"`
	PossibleTypes []TypeRef   `json:"possibleTypes,omitempty"`
	SkipFields    []string    `json:"skipFields,omitempty"`
}

// Save writes the schema out to a file
func (t *Type) Save(file string) error {
	if file == "" {
		return errors.New("unable to save schema, no file specified")
	}

	log.WithFields(log.Fields{
		"schema_file": file,
	}).Debug("saving schema")

	schemaFile, err := json.MarshalIndent(t, "", " ")
	if err != nil {
		return err
	}

	return os.WriteFile(file, schemaFile, 0644)
}

// GetDescription formats the description into a GoDoc comment.
func (t *Type) GetDescription() string {
	if strings.TrimSpace(t.Description) == "" {
		return ""
	}

	return formatDescription(t.GetName(), t.Description)
}

// GetName returns the name of a Type, formatted for Go title casing.
func (t *Type) GetName() string {
	return formatGoName(t.Name)
}

// IsGoType is used to determine if a type in NerdGraph is already a native type of Golang.
func (t *Type) IsGoType() bool {
	goTypes := []string{
		"int",
		"string",
		"bool",
		"boolean",
	}

	name := strings.ToLower(t.GetName())

	for _, x := range goTypes {
		if x == name {
			return true
		}
	}

	return false
}

func (t *Type) GetQueryStringFields(s *Schema, depth, maxDepth int, isMutation bool, excludeFields []string) string {
	depth++

	var lines []string

	sort.SliceStable(t.Fields, func(i, j int) bool {
		return t.Fields[i].Name < t.Fields[j].Name
	})

	parentFieldNames := []string{}

	if s.conflicts != nil {
		t.recordFieldConflicts(s, depth, maxDepth, isMutation, excludeFields)
	}

	for _, field := range t.Fields {
		// If any of the arguments for a given field are required, then we
		// currently skip the field in the query since we are not handling the
		// parameters necessary to fill that out.
		if !isMutation && field.HasRequiredArg() {
			log.WithFields(log.Fields{
				"depth":      depth,
				"isMutation": isMutation,
				"name":       field.Name,
			}).Trace("skipping, field has at least one required arg")
			continue
		}

		// Explicitly skip these via config
		if util.StringInStrings(field.Name, excludeFields) {
			log.WithFields(log.Fields{
				"depth":      depth,
				"isMutation": isMutation,
				"name":       field.Name,
			}).Trace("skipping, field excluded via configuration")
			continue
		}

		kinds := field.Type.GetKinds()
		lastKind := kinds[len(kinds)-1]

		switch lastKind {
		case KindObject, KindInterface, KindUnion:
			if depth > maxDepth {
				continue
			}

			typeName := field.Type.GetTypeName()

			subT, err := s.LookupTypeByName(typeName)
			if err != nil {
				log.Error(err)
				continue
			}

			// Recurse first so if we have no children, we skip completely
			// and don't end up with `field { }` (invalid)
			subTContent := subT.GetQueryStringFields(s, depth, maxDepth, isMutation, excludeFields)
			subTLines := strings.Split(subTContent, "\n")
			if subTContent == "" || len(subTLines) < 1 {
				log.WithFields(log.Fields{
					"depth":      depth,
					"isMutation": isMutation,
					"name":       field.Name,
				}).Trace("skipping, all sub-fields require arguments")
				continue
			}

			// Add the field
			lines = append(lines, s.selectionName(t.Name, field.Name)+" {")
			if lastKind == KindInterface || lastKind == KindUnion {
				lines = append(lines, "\t__typename")
			}

			// Add the sub-fields
			for _, b := range subTLines {
				lines = append(lines, fmt.Sprintf("\t%s", b))
			}

			lines = append(lines, "}")

		default:
			name := s.selectionName(t.Name, field.Name)

			lines = append(lines, name)
			parentFieldNames = append(parentFieldNames, name)
		}
	}

	for _, possibleType := range t.PossibleTypes {
		possibleT, err := s.LookupTypeByName(possibleType.Name)
		if err != nil {
			log.Error(err)
			// skip appending this query fragment if not found
			continue
		}

		lines = append(lines, fmt.Sprintf("... on %s {", possibleType.Name))
		lines = append(lines, "\t__typename")

		possibleTContent := possibleT.GetQueryStringFields(s, depth, maxDepth, isMutation, excludeFields)

		possibleTLines := strings.Split(possibleTContent, "\n")
		for _, b := range possibleTLines {
			// Here we skip the fields that are already expressed on the parent type.
			// Since we are enumerating the interface types on the type, we want to
			// reduce the query complexity, while still retaining all of the data.
			// This allows us to rely on the parent types fields and avoid increasing
			// the complexity by enumerating all fields on the PossibleTypes as well.
			if util.StringInStrings(b, parentFieldNames) {
				continue
			}

			lines = append(lines, fmt.Sprintf("\t%s", b))
		}
		lines = append(lines, "}")
	}

	return strings.Join(lines, "\n")
}

// selectionName is how the field of the type is written in a selection: "<alias>: <field>"
// when the package gives it an alias.
func (s *Schema) selectionName(typeName, field string) string {
	if s.Aliases == nil {
		return field
	}

	if alias := s.Aliases.FieldAlias(typeName, field); alias != "" {
		return alias + ": " + field
	}

	return field
}

// fieldShape is how a field's type shows in a response: its list and non-null wrappers, and
// for a scalar or an enum the type, which GraphQL requires to be the same for two fields
// of one response name. An object type is any object: what it selects is merged.
func fieldShape(f Field) string {
	var shape []string

	for r := &f.Type; r != nil; r = r.OfType {
		switch r.Kind {
		case KindNonNull, KindList:
			shape = append(shape, string(r.Kind))
		case KindScalar, KindENUM:
			shape = append(shape, "leaf "+r.Name)
		default:
			shape = append(shape, "object")
		}
	}

	return strings.Join(shape, "/")
}

// recordFieldConflicts finds, among the implementations the selection of t writes as
// inline fragments, the fields of one name whose type differs from the type the last
// implementation that selects the field gives it. GraphQL rejects a document that selects
// them under one response name, so each such field of the earlier implementation is recorded
// with the alias it needs: the implementation's name, without the namespace it shares with
// the interface and without an Entity suffix, in lower camel case, followed by the field's
// name, e.g. agentConfigurationManagedEntityType. A field that has an alias already is not
// recorded. Fields the interface itself declares are selected once, on the interface.
func (t *Type) recordFieldConflicts(s *Schema, depth, maxDepth int, isMutation bool, excludeFields []string) {
	type candidate struct {
		impl  *Type
		field Field
		name  string
		// plain is a field that keeps its own name: it is not aliased, so the others are.
		plain bool
	}

	own := map[string]bool{}

	for _, f := range t.Fields {
		own[f.Name] = true
	}

	var plain, rest []candidate

	for _, possible := range t.PossibleTypes {
		impl, err := s.LookupTypeByName(possible.Name)
		if err != nil {
			continue
		}

		for _, f := range impl.Fields {
			if own[f.Name] || util.StringInStrings(f.Name, excludeFields) || (!isMutation && f.HasRequiredArg()) {
				continue
			}

			// The same rule as GetQueryStringFields: an object is selected only within the depth.
			if !f.Type.IsLeaf() && depth+1 > maxDepth {
				continue
			}

			c := candidate{impl: impl, field: f, name: f.Name}

			// An aliased field has a response name of its own.
			if s.Aliases != nil {
				if alias := s.Aliases.FieldAlias(impl.Name, f.Name); alias != "" {
					c.name = alias
				}

				c.plain = c.name == f.Name && s.Aliases.KeepsFieldName(impl.Name, f.Name)
			}

			if c.plain {
				plain = append(plain, c)
			} else {
				rest = append(rest, c)
			}
		}
	}

	// The fields that keep their name set the types the others are compared with, and then
	// the last implementation does: it keeps the name, so that the one that is first among
	// the implementations of an interface gets the alias, as agentConfigurationManagedEntityType.
	slices.Reverse(rest)

	seen := map[string]string{}

	for _, c := range append(plain, rest...) {
		shape := fieldShape(c.field)

		prev, ok := seen[c.name]
		if !ok {
			seen[c.name] = shape

			continue
		}

		if prev == shape || c.plain || c.name != c.field.Name {
			continue
		}

		if s.conflicts[c.impl.Name] == nil {
			s.conflicts[c.impl.Name] = map[string]string{}
		}

		s.conflicts[c.impl.Name][c.field.Name] = conflictAlias(t, c.impl, c.field.Name)
	}
}

// conflictAlias is the alias of the field of an implementation, see recordFieldConflicts.
// It falls back to the whole name of the implementation when the short form is the name of
// one of its fields.
func conflictAlias(parent, impl *Type, field string) string {
	alias := lowerFirst(trimNamespace(parent, impl)) + upperFirst(field)
	if slices.ContainsFunc(impl.Fields, func(f Field) bool { return f.Name == alias }) {
		alias = lowerFirst(impl.Name) + upperFirst(field)
	}

	return alias
}

// trimNamespace is the name of the implementation without the words it shares at the
// start with the name of the interface or union (its namespace: EntityManagement for
// EntityManagementAgentConfigurationEntity of EntityManagementEntity), and without an
// Entity suffix. A union whose name shares nothing with its members gives the words all
// its members share. It is the whole name when nothing would be left.
func trimNamespace(parent, impl *Type) string {
	words := camelWords(impl.Name)
	parentWords := camelWords(parent.Name)
	shared := 0

	for shared < len(words)-1 && shared < len(parentWords) && parentWords[shared] == words[shared] {
		shared++
	}

	if shared == 0 {
		shared = len(words) - 1

		for _, p := range parent.PossibleTypes {
			other := camelWords(p.Name)

			i := 0
			for i < shared && i < len(other) && other[i] == words[i] {
				i++
			}

			shared = i
		}
	}

	rest := words[shared:]
	if len(rest) > 1 && rest[len(rest)-1] == "Entity" {
		rest = rest[:len(rest)-1]
	}

	return strings.Join(rest, "")
}

var camelWordRe = regexp.MustCompile(`[A-Z]+[a-z0-9]*|[a-z0-9]+`)

func camelWords(name string) []string {
	return camelWordRe.FindAllString(name, -1)
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}

	return strings.ToLower(s[:1]) + s[1:]
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}

func (t *Type) GetField(name string) (*Field, error) {
	for _, f := range t.Fields {
		if f.Name == name {
			return &f, nil
		}
	}

	return nil, fmt.Errorf("field '%s' not found", name)
}
