package schema

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	log "github.com/sirupsen/logrus"

	"github.com/newrelic/tutone/internal/config"
	"github.com/newrelic/tutone/internal/util"
)

// filterDescription uses a regex to parse certain data out of the
// description of an item
func filterDescription(description string) string {
	var ret string

	re := regexp.MustCompile(`(?s)(.*)\n---\n`)
	desc := re.FindStringSubmatch(description)

	if len(desc) > 1 {
		ret = desc[1]
	} else {
		ret = description
	}

	return strings.TrimSpace(ret)
}

// PrefixLineTab adds a \t character to the beginning of each line.
func PrefixLineTab(s string) string {
	var lines []string

	for _, t := range strings.Split(s, "\n") {
		lines = append(lines, fmt.Sprintf("\t%s", t))
	}

	return strings.Join(lines, "\n")
}

func formatDescription(name string, description string) string {
	if strings.TrimSpace(description) == "" {
		return ""
	}

	filtered := filterDescription(description)
	lines := strings.Split(filtered, "\n")

	var resultLines []string

	for i, l := range lines {
		if i == 0 && name != "" {
			resultLines = append(resultLines, fmt.Sprintf("// %s - %s", name, l))
		} else {
			resultLines = append(resultLines, fmt.Sprintf("// %s", l))
		}
	}

	return strings.Join(resultLines, "\n")
}

// typeNameInTypes determines if a name is already present in a set of config.TypeConfig
func typeNameInTypes(s string, types []config.TypeConfig) bool {
	for _, t := range types {
		if strings.EqualFold(t.Name, s) {
			return !(t.SkipTypeCreate)
		}
	}

	return false
}

// mutationNameInMutations determines if a name is already present in a set of config.MutationConfig.
func mutationNameInMutations(s string, mutations []config.MutationConfig) bool {
	for _, t := range mutations {
		if found, _ := regexp.MatchString(t.Name, s); found {
			return true
		}
	}

	return false
}

// hasType determines if a Type is already present in a slice of Type objects.
func hasType(t *Type, types []*Type) bool {
	if t == nil {
		log.Warn("hasType(nil)")
	}

	for _, tt := range types {
		if t.Name == tt.Name {
			return true
		}
	}

	return false
}

// ExpandTypes receives a set of config.TypeConfig, which is then expanded to include
// all the nested types from the fields.
func ExpandTypes(s *Schema, pkgConfig *config.PackageConfig) (*[]*Type, error) {
	if s == nil {
		return nil, fmt.Errorf("unable to expand types from nil schema")
	}

	if pkgConfig == nil {
		return nil, fmt.Errorf("unable to expand types from nil PackageConfig")
	}

	skipTypes := make([]string, 0, len(pkgConfig.Types))
	for _, t := range pkgConfig.Types {
		if t.SkipTypeCreate {
			skipTypes = append(skipTypes, t.Name)
		}
	}

	var err error
	expander := NewExpander(s, skipTypes)

	queries := []string{}
	for _, pkgQuery := range pkgConfig.Queries {
		for _, q := range pkgQuery.Endpoints {
			queries = append(queries, q.Name)
		}
	}

	kept := keptOperations(pkgConfig)

	for _, schemaType := range s.Types {
		if schemaType == nil {
			continue
		}

		// Constrain our handling to include only the type names which are mentioned in the configuration
		if typeNameInTypes(schemaType.Name, pkgConfig.Types) {
			log.WithFields(log.Fields{
				"schema_name": schemaType.GetName(),
			}).Debug("config type")

			err = expander.ExpandType(schemaType)
			if err != nil {
				log.Error(err)
			}
		}

		for _, field := range schemaType.Fields {
			if util.StringInStrings(field.Name, queries) {
				err = expander.ExpandTypeFromName(field.Type.GetTypeName())
				if err != nil {
					logUnresolved(keptNote(kept, "endpoint:"+field.Name), log.WithFields(log.Fields{"endpoint": field.Name}), err.Error())
				}
			}
		}
	}

	expandEndpointArguments(s, expander, pkgConfig, kept)

	var mutationFields []Field
	mutationFields = append(mutationFields, s.MutationType.Fields...)
	mutationFields = append(mutationFields, s.MutationType.InputFields...)

	for _, field := range mutationFields {
		// Constrain our handling to include only the mutation names which are mentioned in the configuration.
		if mutationNameInMutations(field.Name, pkgConfig.Mutations) {
			err = expander.ExpandTypeFromName(field.Type.GetTypeName())
			if err != nil {
				logUnresolved(mutationNote(kept, field.Name, pkgConfig), log.WithFields(log.Fields{
					"name":  field.Type.Name,
					"field": field.Name,
				}), fmt.Sprintf("unable to expand mutation field type: %s", err))
			}

			for _, mutationArg := range field.Args {
				err := expander.ExpandTypeFromName(mutationArg.Type.GetTypeName())
				if err != nil {
					logUnresolved(mutationNote(kept, field.Name, pkgConfig), log.WithFields(log.Fields{
						"name":     mutationArg.Name,
						"type":     mutationArg.Type,
						"mutation": field.Name,
					}), fmt.Sprintf("failed to expand mutation argument: %s", err))
				}
			}
		}
	}

	return expander.ExpandedTypes(), nil
}

// expandEndpointArguments expands the type of each argument of the configured query
// endpoints, as is done for the arguments of a mutation, so that a method that takes an
// argument never names a type the package does not declare. An argument the endpoint
// excludes is not a parameter, and its type is left out.
func expandEndpointArguments(s *Schema, expander *Expander, pkgConfig *config.PackageConfig, kept map[string]bool) {
	for _, pkgQuery := range pkgConfig.Queries {
		typePath, err := s.LookupQueryTypesByFieldPath(pkgQuery.Path)
		if err != nil || len(typePath) == 0 {
			// The generator reports a path it cannot follow.
			continue
		}

		parent := typePath[len(typePath)-1]

		for _, endpoint := range pkgQuery.Endpoints {
			if endpoint.KeepExisting {
				continue
			}

			for _, field := range parent.Fields {
				if field.Name != endpoint.Name {
					continue
				}

				for _, arg := range field.Args {
					if util.StringInStrings(arg.Name, endpoint.ExcludeArguments) {
						continue
					}

					if err := expander.ExpandTypeFromName(arg.Type.GetTypeName()); err != nil {
						logUnresolved(keptNote(kept, "endpoint:"+endpoint.Name), log.WithFields(log.Fields{
							"endpoint": endpoint.Name,
							"argument": arg.Name,
						}), fmt.Sprintf("failed to expand endpoint argument: %s", err))
					}
				}
			}
		}
	}
}

// formatGoName formats a name string using a few special cases for proper capitalization.
func formatGoName(name string) string {
	var fieldName string

	switch strings.ToLower(name) {
	case "ids":
		// special case to avoid the struct field Ids, and prefer IDs instead
		fieldName = "IDs"
	case "id":
		fieldName = "ID"
	case "accountid":
		fieldName = "AccountID"
	case "accountids":
		fieldName = "AccountIDs"
	case "userid":
		fieldName = "UserID"
	case "userids":
		fieldName = "UserIDs"
	case "ingestkeyids":
		fieldName = "IngestKeyIDs"
	case "userkeyids":
		fieldName = "UserKeyIDs"
	case "keyid":
		fieldName = "KeyID"
	case "policyid":
		fieldName = "PolicyID"
	default:
		caser := cases.Title(language.Und, cases.NoLower)
		fieldName = caser.String(name)
	}

	r := strings.NewReplacer(
		"Api", "API",
		"Guid", "GUID",
		"Nrql", "NRQL",
		"Nrdb", "NRDB",
		"Url", "URL",
		"ApplicationId", "ApplicationID",
	)

	fieldName = r.Replace(fieldName)

	return fieldName
}

// keptOperations is the set of operations the package config says to keep as they are
// because the schema does not have their types, see PackageConfig.KeptOperations.
func keptOperations(pkgConfig *config.PackageConfig) map[string]bool {
	kept := make(map[string]bool, len(pkgConfig.KeptOperations))
	for _, k := range pkgConfig.KeptOperations {
		kept[k] = true
	}

	return kept
}

// logUnresolved reports a type an operation needs that the schema does not have. When
// there is a note saying why it does not matter, it is a warning with that note;
// otherwise it is an error.
func logUnresolved(note string, entry *log.Entry, msg string) {
	if note != "" {
		entry.Warnf("%s; %s", msg, note)

		return
	}

	entry.Error(msg)
}

// keptNote is the note for an operation the package already has and keeps as it is,
// or empty.
func keptNote(kept map[string]bool, key string) string {
	if kept[key] {
		return "the operation's existing code is kept as it is"
	}

	return ""
}

// mutationNote is the note for a mutation whose types cannot be expanded, or empty when
// that is an error. A mutation the package keeps has one. So has one the package does
// not generate, which is here only because its name starts with the name of one it does:
// the names in the config match the whole name when the methods are made.
func mutationNote(kept map[string]bool, field string, pkgConfig *config.PackageConfig) string {
	if note := keptNote(kept, "mutation:"+field); note != "" {
		return note
	}

	for _, m := range pkgConfig.Mutations {
		if found, _ := regexp.MatchString("^(?:"+m.Name+")$", field); found {
			return ""
		}
	}

	return "the package does not generate this mutation, whose name only starts with one it does"
}

// UnresolvedOperation is a mutation or an endpoint of a package config whose types the
// schema does not have.
type UnresolvedOperation struct {
	// Kind is "mutation" or "endpoint", and Name the schema field, so Kind:Name is the
	// form PackageConfig.KeptOperations takes.
	Kind string
	Name string
	// MethodName is the Go name of the method the operation generates, and
	// ContextMethodName that of its WithContext variant.
	MethodName        string
	ContextMethodName string
	// Missing lists the names of the types that are not in the schema.
	Missing []string
}

// Key is the operation as PackageConfig.KeptOperations names it.
func (u UnresolvedOperation) Key() string { return u.Kind + ":" + u.Name }

// UnresolvedOperations finds the mutations and the endpoints of the package config that
// the schema has, but whose return type or an argument type it does not: they cannot be
// generated, only kept as they are. The operations the schema does not have at all are
// not listed.
func UnresolvedOperations(s *Schema, pkgConfig *config.PackageConfig) []UnresolvedOperation {
	var out []UnresolvedOperation

	missing := func(refs ...*TypeRef) []string {
		var names []string

		for _, r := range refs {
			name := r.GetTypeName()
			if _, err := s.LookupTypeByName(name); err != nil && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}

		return names
	}

	seen := map[string]bool{}

	if s.MutationType != nil {
		for _, m := range pkgConfig.Mutations {
			if m.KeepExisting {
				continue
			}

			for _, f := range s.LookupMutationsByPattern(m.Name) {
				refs := []*TypeRef{&f.Type}
				for i := range f.Args {
					refs = append(refs, &f.Args[i].Type)
				}

				u := UnresolvedOperation{Kind: "mutation", Name: f.Name, MethodName: f.GetName(), ContextMethodName: f.GetName() + "WithContext", Missing: missing(refs...)}
				if len(u.Missing) > 0 && !seen[u.Key()] {
					seen[u.Key()] = true

					out = append(out, u)
				}
			}
		}
	}

	for _, q := range pkgConfig.Queries {
		typePath, err := s.LookupQueryTypesByFieldPath(q.Path)
		if err != nil || len(typePath) == 0 {
			// The schema this generation sees has no such path.
			for _, e := range q.Endpoints {
				if e.KeepExisting {
					continue
				}

				method, ctxMethod := e.MethodNames()

				u := UnresolvedOperation{Kind: "endpoint", Name: e.Name, MethodName: method, ContextMethodName: ctxMethod, Missing: []string{"path " + strings.Join(q.Path, ".")}}
				if !seen[u.Key()] {
					seen[u.Key()] = true

					out = append(out, u)
				}
			}

			continue
		}

		parent := typePath[len(typePath)-1]

		for _, e := range q.Endpoints {
			if e.KeepExisting {
				continue
			}

			for _, f := range parent.Fields {
				if f.Name != e.Name {
					continue
				}

				refs := []*TypeRef{&f.Type}

				for i := range f.Args {
					if !util.StringInStrings(f.Args[i].Name, e.ExcludeArguments) {
						refs = append(refs, &f.Args[i].Type)
					}
				}

				method, ctxMethod := e.MethodNames()

				u := UnresolvedOperation{Kind: "endpoint", Name: e.Name, MethodName: method, ContextMethodName: ctxMethod, Missing: missing(refs...)}
				if len(u.Missing) > 0 && !seen[u.Key()] {
					seen[u.Key()] = true

					out = append(out, u)
				}
			}
		}
	}

	return out
}
