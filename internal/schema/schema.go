package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"text/template"

	log "github.com/sirupsen/logrus"

	"github.com/newrelic/tutone/internal/config"
	"github.com/newrelic/tutone/internal/util"
)

// QueryArg is the key value pair for an nerdgraph query argument on an endpoint.  These might be required, or not.
type QueryArg struct {
	Key   string
	Value string
}

// Schema contains data about the GraphQL schema as returned by the server
type Schema struct {
	MutationType     *Type   `json:"mutationType,omitempty"`
	QueryType        *Type   `json:"queryType,omitempty"`
	SubscriptionType *Type   `json:"subscriptionType,omitempty"`
	Types            []*Type `json:"types,omitempty"`

	// Aliases says under which name a field of a type is selected in the documents the
	// schema writes, see FieldAliaser. It is set for the package being generated.
	Aliases FieldAliaser `json:"-"`

	// conflicts, when set, collects the fields GetQueryStringFields finds two
	// implementations of an interface or union declare with different types, instead of
	// leaving them to the caller. See DetectFieldConflicts.
	conflicts map[string]map[string]string
}

// FieldAliaser says how a field of a GraphQL type is named in a response. *config.PackageConfig is one.
type FieldAliaser interface {
	// FieldAlias returns the alias the field is selected under, or empty.
	FieldAlias(typeName, field string) string
	// KeepsFieldName reports whether the field is not to be given an alias, because code
	// that exists already decodes it under its own name.
	KeepsFieldName(typeName, field string) bool
}

type queryStringData struct {
	Endpoint string
	// TypeName is used to identify the name of the type for use in a template if its needed..
	TypeName string
	// Arguments that are specific to an endpoint.
	EndpointArgs []QueryArg
	// The complete set of arguments for this query.
	QueryArgs []QueryArg
	Fields    string
	FieldPath []string
	// Selection is false for an endpoint of a scalar or enum type, which has no fields to select.
	Selection bool
}

type mutationStringData struct {
	MutationName string
	// Alias, when set, is the name the response returns the mutation's result under.
	Alias  string
	Args   []QueryArg
	Fields string
	// Selection is false for a mutation of a scalar or enum type, which has no fields to select.
	Selection bool
}

func ParseResponse(resp *http.Response) (*QueryResponse, error) {
	if resp == nil {
		return nil, errors.New("unable to parse nil HTTP response")
	}

	log.Debug("reading response")
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	log.Trace(string(body))

	log.Debug("unmarshal JSON")
	ret := QueryResponse{}
	err = json.Unmarshal(body, &ret)
	if err != nil {
		return nil, err
	}

	return &ret, nil
}

// Load takes a file and unmarshals the JSON into a Schema struct
func Load(file string) (*Schema, error) {
	if file == "" {
		return nil, errors.New("unable to load schema, no file specified")
	}
	log.WithFields(log.Fields{
		"schema_file": file,
	}).Debug("loading schema")

	jsonFile, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer jsonFile.Close()

	byteValue, _ := io.ReadAll(jsonFile)

	schema := Schema{}
	err = json.Unmarshal(byteValue, &schema)
	if err != nil {
		return nil, err
	}

	// Stats for logging
	var countTypes, countMutations, countQueries, countSubscriptions int
	countTypes = len(schema.Types)
	if schema.MutationType != nil {
		countMutations = len(schema.MutationType.Fields)
	}

	log.WithFields(log.Fields{
		"count_query":        countQueries,
		"count_subscription": countSubscriptions,
		"count_type":         countTypes,
		"count_mutation":     countMutations,
	}).Info("schema loaded")

	return &schema, nil
}

// Save writes the schema out to a file for later use.
func (s *Schema) Save(file string) error {
	if file == "" {
		return errors.New("unable to save schema, no file specified")
	}

	log.WithFields(log.Fields{
		"schema_file": file,
	}).Debug("saving schema")

	schemaFile, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return err
	}

	return os.WriteFile(file, schemaFile, 0644)
}

func (s *Schema) LookupRootMutationTypeFieldByName(name string) (*Field, error) {
	for _, f := range s.MutationType.Fields {
		if f.Name == name {
			return &f, nil
		}
	}

	return nil, fmt.Errorf("`RootMutationType.Field` by name %s not found", name)
}

func (s *Schema) LookupRootQueryTypeFieldByName(name string) (*Field, error) {
	for _, f := range s.QueryType.Fields {
		if f.Name == name {
			return &f, nil
		}
	}

	return nil, fmt.Errorf("`RootQueryType.Field` by name %s not found", name)
}

// LookupTypeByName digs in the schema for a type that matches the given name.
// This is commonly used for retrieving the Type of a TypeRef, since the name
// is the only piece of data to go on.
func (s *Schema) LookupTypeByName(typeName string) (*Type, error) {
	for _, t := range s.Types {
		if t.Name == typeName {
			return t, nil
		}
	}

	return nil, fmt.Errorf("type by name %s not found", typeName)
}

// LookupMutationByName searches for the specific mutation by name and returns
// a reference if found.
func (s *Schema) LookupMutationByName(mutationName string) (*Field, error) {
	for _, f := range s.MutationType.Fields {
		if f.Name == mutationName {
			return &f, nil
		}
	}

	return nil, fmt.Errorf("mutation by name %s not found", mutationName)
}

// LookupMutationsByPattern finds all matching mutations given the regexp
func (s *Schema) LookupMutationsByPattern(pattern string) []Field {
	var ret []Field

	if len(pattern) < 1 {
		return ret
	}

	if pattern[0] != '^' {
		pattern = `^` + pattern
	}
	if pattern[len(pattern)-1] != '$' {
		pattern += `$`
	}

	for _, f := range s.MutationType.Fields {
		if found, _ := regexp.MatchString(pattern, f.Name); found {
			ret = append(ret, f)
		}
	}

	return ret
}

// LookupQueryTypesByFieldPath is used to retrieve the types, when all you know is
// the path of field names to an endpoint.
func (s *Schema) LookupQueryTypesByFieldPath(fieldPath []string) ([]*Type, error) {
	types := make([]*Type, len(fieldPath))
	var err error

	startingT, err := s.LookupTypeByName("RootQueryType")
	if err != nil {
		return nil, err
	}

	fieldType := func(t *Type, fieldName string) (*Type, error) {
		for _, f := range t.Fields {
			if f.Name == fieldName {
				return s.LookupTypeByName(f.Type.GetTypeName())
			}
		}

		return nil, fmt.Errorf("no field name %s on type %s", fieldName, t.Name)
	}

	found := 0
	t := startingT

	for _, fieldName := range fieldPath {
		t, err = fieldType(t, fieldName)
		if err != nil {
			return nil, err
		}

		types[found] = t
		found++
	}

	return types, nil
}

// LookupQueryFieldsByFieldPath is used to turn a GraphQL field path into Golang
// struct path
func (s *Schema) LookupQueryFieldsByFieldPath(fieldPath []string) ([]string, error) {
	fields := make([]string, len(fieldPath))
	var err error

	startingT, err := s.LookupTypeByName("RootQueryType")
	if err != nil {
		return nil, err
	}

	fieldName := func(t *Type, fieldName string) (string, *Type, error) {
		for _, f := range t.Fields {
			if f.Name == fieldName {
				next, nameErr := s.LookupTypeByName(f.Type.GetTypeName())
				return f.GetName(), next, nameErr
			}
		}

		return "", nil, fmt.Errorf("no field name %s on type %s", fieldName, t.Name)
	}

	found := 0
	name := ""
	t := startingT

	for _, f := range fieldPath {
		name, t, err = fieldName(t, f)
		if err != nil {
			return nil, err
		}

		fields[found] = name
		found++
	}

	return fields, nil
}

// GetInputFieldsForQueryPath is intended to return the fields that are
// available as input arguments when performing a query using the received
// query path.  For example, a []string{"actor", "account"} would look at
// `actor { account { ...` for the representivate types at those schema levels
// and determine collect the available arguments for return.
func (s *Schema) GetInputFieldsForQueryPath(queryPath []string) map[string][]Field {
	fields := make(map[string][]Field)

	pathTypes, err := s.LookupQueryTypesByFieldPath(queryPath)
	if err != nil {
		log.Error(err)
	}

	// The first element of the path is a field of the root query type, which has no
	// parent in pathTypes, so its arguments are read from the root.
	if root, rootErr := s.LookupTypeByName("RootQueryType"); rootErr == nil && len(queryPath) > 0 {
		for _, f := range root.Fields {
			if f.Name == queryPath[0] && len(f.Args) > 0 {
				fields[queryPath[0]] = append(fields[queryPath[0]], f.Args...)
			}
		}
	}

	for i, t := range pathTypes {
		for _, f := range t.Fields {
			// before the last element
			if i+1 < len(queryPath) {
				pathName := queryPath[i+1]
				if f.Name == pathName {
					if len(f.Args) > 0 {
						fields[pathName] = append(fields[pathName], f.Args...)
					}
				}
			}
		}
	}

	return fields
}

// DetectFieldConflicts writes the documents of the package's endpoints and mutations once,
// without keeping them, and returns the fields that need an alias in them, as the name of
// the type to the field to the alias: the fields two implementations of an interface or
// union declare with different types, which GraphQL rejects under one response name. A
// field that Aliases gives an alias is not among them. The operations the package keeps as
// they are write no document, so they are left out.
func (s *Schema) DetectFieldConflicts(pkg *config.PackageConfig) map[string]map[string]string {
	s.conflicts = map[string]map[string]string{}

	defer func() { s.conflicts = nil }()

	for _, q := range pkg.Queries {
		typePath, err := s.LookupQueryTypesByFieldPath(q.Path)
		if err != nil || len(typePath) == 0 {
			continue
		}

		for _, e := range q.Endpoints {
			if e.KeepExisting || pkg.KeepsOperation("endpoint:"+e.Name) {
				continue
			}

			s.GetQueryStringForEndpoint(typePath, q.Path, e)
		}
	}

	for _, m := range pkg.Mutations {
		if m.KeepExisting {
			continue
		}

		for _, field := range s.LookupMutationsByPattern(m.Name) {
			if pkg.KeepsOperation("mutation:" + field.Name) {
				continue
			}

			s.GetQueryStringForMutation(&field, m)
		}
	}

	return s.conflicts
}

// QueryFieldsForTypeName will lookup a type by the received name, and return
// the query fields for that type, or log an error and return and empty string.
// The returned string is used in a mutation, so that the relevant fields are
// returned once the mutation is performed, or during a query for a given type.
func (s *Schema) QueryFieldsForTypeName(name string, maxDepth int, isMutation bool, excludeFields []string) string {
	t, err := s.LookupTypeByName(name)
	if err != nil {
		log.Errorf("failed to to retrieve type by name: %s", err)
		return ""
	}

	return t.GetQueryStringFields(s, 0, maxDepth, isMutation, excludeFields)
}

// BuildQueryArgsForEndpoint is meant to fill in the data necessary for a query(<args_go_here>)
// string.  i.e: query($guids: [String]!) { actor ...
//
// Every argument of the endpoint is declared, required or not. The Go method an endpoint
// generates takes every argument it has (less exclude_arguments), so a variable that the
// query leaves undeclared is one the method accepts and the request silently ignores. A
// caller that has no value for an optional argument does not send it: see
// lang.GoMethod.UnsetParams.
func (s *Schema) BuildQueryArgsForEndpoint(t *Type, fields []string) []QueryArg {
	args := []QueryArg{}

	for _, f := range t.Fields {
		if util.StringInStrings(f.Name, fields) {
			for _, a := range f.Args {
				args = append(args, s.GetQueryArg(a))
			}
		}
	}

	return args
}

// GetQueryStringForEndpoint packs a nerdgraph query header and footer around the set of query fields for a given type name and endpoint.
func (s *Schema) GetQueryStringForEndpoint(typePath []*Type, fieldPath []string, endpoint config.EndpointConfig) string {
	// We use the final type in the type path so that we can locate the field on
	// this type by the same name of the receveid endpoint.  Without this
	// information, we've no idea where to look for the endpoint, since the name
	// could be located in several places in the schema.
	t := typePath[len(typePath)-1]

	data := queryStringData{}

	// Set the TypeName so that we can create a special UnmarshalJSON where we need it.
	data.TypeName = t.GetName()
	data.Endpoint = endpoint.Name

	// Format the path arguments for the query. A path field names every one of its
	// arguments in a single call, e.g. account(id: $accountID), and each is declared
	// as the Go method takes it: required or not, with the list and non-null wrappers
	// the schema gives it.
	inputFields := s.GetInputFieldsForQueryPath(fieldPath)
	for _, pathName := range fieldPath {
		fields, ok := inputFields[pathName]
		if !ok {
			data.FieldPath = append(data.FieldPath, pathName)
			continue
		}

		calls := make([]string, 0, len(fields))

		for _, f := range fields {
			inputTypeName := fmt.Sprintf("%s%s", pathName, f.GetName())

			calls = append(calls, fmt.Sprintf("%s: $%s", f.Name, inputTypeName))
			data.QueryArgs = append(data.QueryArgs, QueryArg{
				Key:   inputTypeName,
				Value: s.GetQueryArg(f).Value,
			})
		}

		data.FieldPath = append(data.FieldPath, fmt.Sprintf("%s(%s)", pathName, strings.Join(calls, ", ")))
	}

	// Append to QueryArgs and EndpointArgs only after the parent field
	// requirements have been added so that they are last.
	args := s.BuildQueryArgsForEndpoint(t, []string{endpoint.Name})
	if len(endpoint.ExcludeArguments) > 0 {
		kept := args[:0:0]

		for _, a := range args {
			if !util.StringInStrings(a.Key, endpoint.ExcludeArguments) {
				kept = append(kept, a)
			}
		}

		args = kept
	}
	data.EndpointArgs = append(data.EndpointArgs, args...)
	// Append all the endpoint args to the query args
	data.QueryArgs = append(data.QueryArgs, data.EndpointArgs...)

	// Match the endpoint field
	for _, f := range t.Fields {
		if f.Name == endpoint.Name {
			data.Selection = !f.Type.IsLeaf()
			if !data.Selection {
				break
			}

			fieldType, lookupErr := s.LookupTypeByName(f.Type.GetTypeName())
			if lookupErr != nil {
				log.Error(lookupErr)
				return ""
			}

			if endpoint.MaxQueryFieldDepth > 0 {
				data.Fields = PrefixLineTab(fieldType.GetQueryStringFields(s, 0, endpoint.MaxQueryFieldDepth, false, endpoint.ExcludeFields))
			}
			break
		}
	}

	tmpl, err := template.New(t.GetName()).Funcs(util.GetTemplateFuncs()).Parse(queryHeaderTemplate)
	if err != nil {
		log.Error(err)
		return ""
	}

	var result bytes.Buffer

	err = tmpl.Execute(&result, data)
	if err != nil {
		log.Error(err)
		return ""
	}

	footer := queryFooter
	if !data.Selection {
		footer = leafQueryFooter
	}

	final := result.String() + footer + strings.Repeat(" }", len(data.FieldPath)-1)

	return final
}

// GetQueryArg returns the GraphQL formatted Query Argument
// including formatting for List and NonNull
//
// Example:
//
//	{
//	  "name": "tags",
//	  "type": { "kind": "NON_NULL", "ofType": { "kind": "LIST", "ofType": { "kind": "NON_NULL", "ofType": { "name": "TaggingTagInput", "kind": "INPUT_OBJECT" } } } }
//	}
//
//	[TaggingTagInput!]!
func (s *Schema) GetQueryArg(field Field) QueryArg {
	queryArg := QueryArg{
		Key:   field.Name,
		Value: field.Type.GetTypeName(),
	}

	kinds := field.Type.GetKinds()

	// Build backwards from the raw kinds, as we can have
	// multiple levels of non-null
	for k := len(kinds) - 1; k >= 0; k-- {
		switch kinds[k] {
		case KindNonNull:
			queryArg.Value += "!"
		case KindList:
			queryArg.Value = "[" + queryArg.Value + "]"
		default:
			continue
		}
	}

	return queryArg
}

// GetQueryStringForMutation packs a nerdgraph query header and footer around the set of query fields GraphQL mutation name.
func (s *Schema) GetQueryStringForMutation(mutation *Field, cfg config.MutationConfig) string {
	return s.GetQueryStringForMutationAs(mutation, cfg, "")
}

// GetQueryStringForMutationAs is GetQueryStringForMutation for a document that returns the
// result of the mutation under the alias, so that a method of another name than the field's
// can decode it. An empty alias writes none.
func (s *Schema) GetQueryStringForMutationAs(mutation *Field, cfg config.MutationConfig, alias string) string {
	log.WithFields(log.Fields{
		"depth": cfg.MaxQueryFieldDepth,
		"name":  mutation.Name,
	}).Trace("GetQueryStringForMutation")

	data := mutationStringData{
		MutationName: mutation.Name,
		Alias:        alias,
		Selection:    !mutation.Type.IsLeaf(),
	}

	for _, a := range mutation.Args {
		if util.StringInStrings(a.Name, cfg.ExcludeArguments) {
			continue
		}

		arg := s.GetQueryArg(a)
		if v, ok := cfg.ArgumentTypeOverrides[arg.Key]; ok {
			arg.Value = v
		}
		data.Args = append(data.Args, arg)
	}

	if data.Selection {
		fieldType, lookupErr := s.LookupTypeByName(mutation.Type.GetTypeName())
		if lookupErr != nil {
			log.Error(lookupErr)
			return ""
		}

		data.Fields = PrefixLineTab(fieldType.GetQueryStringFields(s, 0, cfg.MaxQueryFieldDepth, true, cfg.ExcludeFields))
	}

	tmpl, err := template.New(mutation.Name).Funcs(util.GetTemplateFuncs()).Parse(mutationHeaderTemplate)
	if err != nil {
		log.Error(err)
		return ""
	}

	var result bytes.Buffer

	err = tmpl.Execute(&result, data)
	if err != nil {
		log.Error(err)
		return ""
	}

	footer := mutationFooter
	if !data.Selection {
		footer = leafMutationFooter
	}

	final := result.String() + footer

	return final
}

// RecursiveLookupFieldByPath traverses the GraphQL query types
// based on the provided query fields path which represents a
// GraphQL query. This method returns the last field of the last "node"
// of the query tree "branch" - i.e. actor.apiAccess.key where `key`
// is the primary target "leaf".
//
// e.g. `query { actor { apiAccess { key }}}` would have a path of ["actor", "apiAccess", "key"]
func (s *Schema) RecursiveLookupFieldByPath(queryFieldPath []string, obj *Type) *Field {
	for _, q := range queryFieldPath {
		field, _ := obj.GetField(q)

		// If we've reached the end of the graphQL query branch
		// and the last query field name matches the one we're
		// searching for, we can return it here.
		if len(queryFieldPath) == 1 && queryFieldPath[0] == q {
			return field
		}

		matchingFieldType, _ := s.LookupTypeByName(field.Type.GetTypeName())

		// Reduce the slice of fields as we traverse and find matching data
		// so we can eventually stop the recursion when we reach the end.
		remainingFields := queryFieldPath[1:]

		found := s.RecursiveLookupFieldByPath(remainingFields, matchingFieldType)
		if found != nil && len(remainingFields) == 1 {
			return found
		}
	}

	return nil
}

var queryHeaderTemplate = `query{{ if .QueryArgs }}(
	{{- range .QueryArgs}}
	${{.Key}}: {{.Value}},
	{{- end}}
){{ end }} { {{ .FieldPath | join " { " }} { {{.Endpoint}}
  {{- if .EndpointArgs }}(
	{{-   range .EndpointArgs}}
	{{.Key}}: ${{.Key}},
	{{-   end}}
){{- end}}{{if .Selection}} {
{{.Fields}}
{{end}}`

var mutationHeaderTemplate = `mutation{{ if .Args }}(
	{{- range .Args}}
	${{.Key}}: {{.Value}},
	{{- end}}
){{ end }} { {{ if .Alias }}{{.Alias}}: {{ end }}{{.MutationName}}{{ if .Args }}(
	{{- range .Args}}
	{{.Key}}: ${{.Key}},
	{{- end}}
){{ end }}{{ if .Selection }} {
{{.Fields}}
{{ end }}`

var queryFooter = `} } }`
var mutationFooter = `} }`

// A scalar or enum endpoint has no selection set to close, and follows its name or arguments directly.
var leafQueryFooter = ` } }`
var leafMutationFooter = ` }`
