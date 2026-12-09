package lang

import (
	"fmt"
	"go/token"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/newrelic/tutone/internal/codegen"
	"github.com/newrelic/tutone/internal/config"
	"github.com/newrelic/tutone/internal/schema"
	"github.com/newrelic/tutone/internal/util"

	log "github.com/sirupsen/logrus"
)

// GolangGenerator is enough information to generate Go code for a single package.
type GolangGenerator struct {
	Types       []GoStruct
	PackageName string
	// FileName, GoPackageName and ClientTypeName are the file stem, the `package`
	// identifier and the client receiver type. They are separate from PackageName
	// because one config name cannot be right for all three.
	FileName       string
	GoPackageName  string
	ClientTypeName string
	Enums          []GoEnum
	Imports        []string
	Scalars        []GoScalar
	Interfaces     []GoInterface
	Mutations      []GoMethod
	Queries        []GoMethod
	// KeepExisting names what an existing file keeps as it is for the types set to
	// keep_existing (see KeptNames).
	KeepExisting []string
	// SkippedFields maps the Go name of a type to the Go names of the fields the
	// package config skips for it (see SkippedFields).
	SkippedFields map[string][]string
	// NarrowedInterfaces are the Go names of the interfaces the package narrows to
	// some implementations (see NarrowedInterfaces).
	NarrowedInterfaces []string
}

// SetPackageNaming fills the name fields from the package config.
func (g *GolangGenerator) SetPackageNaming(pkgConfig *config.PackageConfig) {
	g.PackageName = pkgConfig.Name
	g.FileName = pkgConfig.GetFileName()
	g.GoPackageName = pkgConfig.GetGoPackageName()
	g.ClientTypeName = pkgConfig.GetClientTypeName()
}

type GoStruct struct {
	Name             string
	Description      string
	Fields           []GoStructField
	StructTags       []string
	Implements       []string
	SpecialUnmarshal bool
	GenerateGetters  bool
}

type GoStructField struct {
	Name        string
	Type        string
	TypeName    string
	Tags        string
	TagKey      string
	Description string
	IsInterface bool
	IsList      bool
}

type GoEnum struct {
	Name        string
	Description string
	Values      []GoEnumValue
}

type GoEnumValue struct {
	Name        string
	Description string
}

type GoScalar struct {
	Name        string
	Description string
	Type        string
}

type GoInterface struct {
	Name          string
	Description   string
	Type          string
	PossibleTypes []GoInterfacePossibleType
	Methods       []string
}

type GoInterfacePossibleType struct {
	GoName      string
	GraphQLName string
}

type GoMethod struct {
	Description string
	Name        string
	// FieldName is the Go name of the GraphQL field the method reads from the
	// response. It is Name unless MethodName was overridden.
	FieldName string
	// MethodName is the complete Go name of a query method, e.g. "GetList".
	MethodName string
	// ContextMethodName is the Go name of the variant that takes a context.Context,
	// e.g. "GetListWithContext", for templates that generate one.
	ContextMethodName string
	// QueryConstName is the name of the constant holding the query string.
	QueryConstName string
	QueryVars      []QueryVar
	Signature      GoMethodSignature
	QueryString    string
	// ResponseObjectType is the name of the type for the API response.  Note that this is not the method return, but the API call response.
	ResponseObjectType string
	// ReturnAlias is the identifier that stands in for the return type in Signature.Return
	// when the type is not itself an exported identifier, e.g. `[]string`, `bool` or
	// `nrtime.EpochSeconds`. Templates print that entry as a field name as well as a type,
	// which only an identifier survives. It is replaced by ReturnType once the method is
	// rendered, and is empty when the return type is an identifier.
	ReturnAlias string
	// ReturnType is the Go type ReturnAlias stands for.
	ReturnType string
	// UnsetParams are the optional parameters whose variable is left out of the request
	// when the caller leaves it unset, so the API applies its default. A parameter of a
	// method generated with include_optional_arguments is unset when nil. An optional
	// argument of a query that the method takes as a plain value is unset at the zero
	// value of its type: sending "" as a cursor or 0 as a page size is not the same as
	// sending nothing.
	UnsetParams []UnsetParam
}

// UnsetParam is an optional parameter and the key of the request variable it fills. The
// variable is left out of the request when the parameter is unset.
type UnsetParam struct {
	// Param is the Go name of the parameter as the template prints it.
	Param string
	// Key is the name of the GraphQL variable.
	Key string
	// Unset is the Go expression that is true when the parameter is unset, with %s
	// where the parameter goes, e.g. "%s == nil" or "%s == \"\"". Empty means "%s == nil".
	Unset string
}

// MutationResultField is the name of the field that holds the result in the response
// struct of a mutation whose return type is a ReturnAlias.
const MutationResultField = "Result"

type GoMethodSignature struct {
	Input  []GoMethodInputType
	Return []string
	// ReturnSlice indicates if the response is a slice of objects or not.  Used to flag KindList.
	ReturnSlice bool
	// Return path is the fields on the response object that nest the results the given method will return.
	ReturnPath []string
}

type GoMethodInputType struct {
	Name string
	Type string
}

type QueryVar struct {
	Key   string
	Value string
	Type  string
}

// GenerateGoMethodQueriesForPackage uses the provided configuration to generate the GoMethod structs that contain the information about performing GraphQL queries.
func GenerateGoMethodQueriesForPackage(s *schema.Schema, genConfig *config.GeneratorConfig, pkgConfig *config.PackageConfig) (*[]GoMethod, error) {
	var methods []GoMethod

	for _, pkgQuery := range pkgConfig.Queries {
		typePath, err := s.LookupQueryTypesByFieldPath(pkgQuery.Path)
		if err != nil {
			if keptAllEndpoints(pkgConfig, pkgQuery) {
				log.WithFields(log.Fields{"path": pkgQuery.Path}).Warnf("%s; the existing code of its endpoints is kept as it is", err)
			} else {
				log.Error(err)
			}

			continue
		}

		returnPath, err := s.LookupQueryFieldsByFieldPath(pkgQuery.Path)
		if err != nil {
			return nil, err
		}

		inputFields := s.GetInputFieldsForQueryPath(pkgQuery.Path)

		// The endpoint we care about will always be on the last of the path elements specified.
		t := typePath[len(typePath)-1]

		// Find the intersection of the received endpoint and the field name on the last type in the path.
		// For example, given the following path...
		// actor { cloud { } }
		// ... we want to generate the method based on the Type of the field 'cloud'.
		for _, endpoint := range pkgQuery.Endpoints {
			// Kept as it is, so it also takes no part in the duplicate check below.
			if endpoint.KeepExisting || pkgConfig.KeepsOperation("endpoint:"+endpoint.Name) {
				continue
			}

			for _, field := range t.Fields {
				if field.Name == endpoint.Name {
					if err := checkEndpointArguments(endpoint, field); err != nil {
						return nil, err
					}

					method := goMethodForField(field, pkgConfig, inputFields, methodArgOptions{
						Exclude:         endpoint.ExcludeArguments,
						Rename:          endpoint.RenameArguments,
						GoTypes:         endpoint.ArgumentGoTypes,
						IncludeOptional: endpoint.IncludeOptionalArguments,
						OmitZero:        true,
						AlwaysSend:      endpoint.IncludeArguments,
						PathOrder:       pkgQuery.Path,
					})

					if err := checkUniqueParameters(method); err != nil {
						return nil, err
					}

					method.QueryString = s.GetQueryStringForEndpoint(typePath, pkgQuery.Path, endpoint)
					method.ResponseObjectType = endpointResponseName(endpoint)
					method.Signature.ReturnPath = returnPath

					method.FieldName = method.Name
					method.MethodName = "Get" + UpperFirst(method.Name)
					method.QueryConstName = "get" + method.Name + "Query"

					if endpoint.MethodName != "" {
						method.MethodName = endpoint.MethodName
						method.QueryConstName = lowerFirst(endpoint.MethodName) + "Query"
					}

					if endpoint.QueryConstName != "" {
						method.QueryConstName = endpoint.QueryConstName
					}

					method.ContextMethodName = method.MethodName + "WithContext"
					if endpoint.ContextMethodName != "" {
						method.ContextMethodName = endpoint.ContextMethodName
					}

					method.Description = withDeprecation(method.Description, field, method.MethodName, pkgConfig)

					methods = append(methods, method)
				}
			}
		}
	}

	if err := checkDuplicateMethodNames(pkgConfig.Name, methods, func(m GoMethod) string { return m.MethodName }); err != nil {
		return nil, err
	}

	sort.SliceStable(methods, func(i, j int) bool {
		return methods[i].MethodName < methods[j].MethodName
	})

	return &methods, nil
}

// ArgumentConfigError is a failure of the argument settings of one mutation or endpoint
// of a package config: a setting that names an argument the operation does not take, or
// excludes one the API requires. Its text is the message of the underlying error.
type ArgumentConfigError struct {
	// Kind is "mutation" or "endpoint".
	Kind string
	// Name is the name of the config entry and MethodName its method_name, for an endpoint.
	Name       string
	MethodName string
	// Argument is the GraphQL argument the setting names.
	Argument string
	Err      error
}

func (e *ArgumentConfigError) Error() string { return e.Err.Error() }

func (e *ArgumentConfigError) Unwrap() error { return e.Err }

func argumentConfigError(kind, name, methodName, argument string, err error) error {
	return &ArgumentConfigError{Kind: kind, Name: name, MethodName: methodName, Argument: argument, Err: err}
}

// checkEndpointArguments fails when exclude_arguments names something the
// endpoint does not take, or leaves out an argument the API requires.
func checkEndpointArguments(endpoint config.EndpointConfig, field schema.Field) error {
	for _, name := range endpoint.ExcludeArguments {
		found := false

		for _, a := range field.Args {
			if a.Name != name {
				continue
			}

			found = true

			// Only an argument that is itself non-null is required: `[Item!]` is an
			// optional list of non-null items, which IsRequired also reports.
			if !a.Type.IsNullable() {
				return argumentConfigError("endpoint", endpoint.Name, endpoint.MethodName, name, fmt.Errorf("endpoint %q: exclude_arguments names %q, which the API requires", endpoint.Name, name))
			}
		}

		if !found {
			return argumentConfigError("endpoint", endpoint.Name, endpoint.MethodName, name, fmt.Errorf("endpoint %q: exclude_arguments names %q, which is not an argument of the endpoint", endpoint.Name, name))
		}
	}

	for name := range endpoint.ArgumentGoTypes {
		found := false

		for _, a := range field.Args {
			if a.Name == name {
				found = true
			}
		}

		if !found {
			return argumentConfigError("endpoint", endpoint.Name, endpoint.MethodName, name, fmt.Errorf("endpoint %q: argument_go_types names %q, which is not an argument of the endpoint", endpoint.Name, name))
		}
	}

	for name := range endpoint.RenameArguments {
		found := false

		for _, a := range field.Args {
			if a.Name == name {
				found = true
			}
		}

		if !found {
			return argumentConfigError("endpoint", endpoint.Name, endpoint.MethodName, name, fmt.Errorf("endpoint %q: rename_arguments names %q, which is not an argument of the endpoint", endpoint.Name, name))
		}
	}

	return nil
}

// endpointResponseName is the name of the struct that wraps an endpoint's response.
// An endpoint with its own method name gets its own response struct too, so two
// endpoints that share a GraphQL name under different paths do not share one.
func endpointResponseName(e config.EndpointConfig) string {
	if e.MethodName != "" {
		return lowerFirst(e.MethodName) + "Response"
	}

	return fmt.Sprintf("%sResponse", e.Name)
}

// checkDuplicateMethodNames fails when two methods would get the same Go name,
// which would not compile. The usual cause is one endpoint name under two query
// paths, and the fix is method_name on one of them.
func checkDuplicateMethodNames(pkg string, methods []GoMethod, name func(GoMethod) string) error {
	seen := map[string]bool{}

	for _, m := range methods {
		n := name(m)
		if seen[n] {
			return fmt.Errorf("package %q: method %q is generated more than once; give the endpoints distinct names with method_name", pkg, n)
		}

		seen[n] = true
	}

	return nil
}

// UpperFirst capitalizes the first letter, as the templates' title function does.
func UpperFirst(s string) string {
	if s == "" {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}

	return strings.ToLower(s[:1]) + s[1:]
}

// GenerateGoMethodMutationsForPackage uses the provided configuration to generate the GoMethod structs that contain the information about performing GraphQL mutations.
func GenerateGoMethodMutationsForPackage(s *schema.Schema, genConfig *config.GeneratorConfig, pkgConfig *config.PackageConfig) (*[]GoMethod, error) {
	if !hasGeneratedMutation(pkgConfig.Mutations) {
		return nil, nil
	}

	mutations, err := generatedMutations(s, pkgConfig)
	if err != nil {
		return nil, err
	}

	if len(mutations) > 0 {
		methods := make([]GoMethod, 0, len(mutations))
		for _, m := range mutations {
			methods = append(methods, m.method)
		}

		sort.SliceStable(methods, func(i, j int) bool {
			return methods[i].Name < methods[j].Name
		})

		if err := checkDuplicateMethodNames(pkgConfig.Name, methods, func(m GoMethod) string { return m.Name }); err != nil {
			return nil, err
		}

		return &methods, nil
	}

	// Every mutation is kept as it is, so none is left to generate.
	if len(pkgConfig.KeptOperations) > 0 {
		return nil, nil
	}

	return nil, fmt.Errorf("no methods for package")
}

// generatedMutation is a mutation the package config generates: the schema field it
// calls and the method that calls it.
type generatedMutation struct {
	field  schema.Field
	method GoMethod
}

// generatedMutations makes a method for every mutation the package config generates, in
// config order.
func generatedMutations(s *schema.Schema, pkgConfig *config.PackageConfig) ([]generatedMutation, error) {
	var mutations []generatedMutation

	for _, pkgMutation := range pkgConfig.Mutations {
		// Kept as it is, so it also takes no part in the duplicate check by the caller.
		if pkgMutation.KeepExisting {
			continue
		}

		fields := s.LookupMutationsByPattern(pkgMutation.Name)

		if err := checkArgumentConfig(pkgMutation, fields); err != nil {
			return nil, err
		}

		for _, field := range fields {
			// The package has it and the schema cannot make it: it stays as it is.
			if pkgConfig.KeepsOperation("mutation:" + field.Name) {
				continue
			}

			method := goMethodForField(field, pkgConfig, nil, methodArgOptions{
				Exclude: pkgMutation.ExcludeArguments,
				Rename:  pkgMutation.RenameArguments,
				GoTypes: pkgMutation.ArgumentGoTypes,

				IncludeOptional: pkgMutation.IncludeOptionalArguments,
			})
			method.QueryString = s.GetQueryStringForMutation(&field, pkgMutation)
			method.Description = withDeprecation(method.Description, field, method.Name, pkgConfig)
			setReturnAlias(&method)

			if err := checkUniqueParameters(method); err != nil {
				return nil, err
			}

			mutations = append(mutations, generatedMutation{field: field, method: method})

			if add := pkgMutation.AdditionalMethod; add != nil && slices.Contains(add.Fields, field.Name) {
				sibling := additionalArgumentsMutation(s, field, pkgConfig, pkgMutation, add)

				if err := checkUniqueParameters(sibling); err != nil {
					return nil, err
				}

				mutations = append(mutations, generatedMutation{field: field, method: sibling})
			}
		}
	}

	return mutations, nil
}

// additionalArgumentsMutation is the second method of a mutation with additional_arguments_method:
// <Method>WithAdditionalArguments takes every argument of the schema, an optional one as
// something that can be unset. Its document returns the result under the name of the
// method, so that the response type the template writes for that name decodes it.
func additionalArgumentsMutation(s *schema.Schema, field schema.Field, pkgConfig *config.PackageConfig, cfg config.MutationConfig, add *config.AdditionalArgumentsMethod) GoMethod {
	method := goMethodForField(field, pkgConfig, nil, methodArgOptions{
		Exclude:         add.ExcludeArguments,
		Rename:          add.RenameArguments,
		GoTypes:         add.ArgumentGoTypes,
		IncludeOptional: true,
	})

	method.Name += config.AdditionalArgumentsSuffix
	method.Description = withDeprecation(method.Description, field, method.Name, pkgConfig)

	cfg.ExcludeArguments = add.ExcludeArguments
	method.QueryString = s.GetQueryStringForMutationAs(&field, cfg, lowerFirst(field.Name)+config.AdditionalArgumentsSuffix)

	setReturnAlias(&method)

	return method
}

// withDeprecation adds to the description of a method the "Deprecated:" paragraph that Go
// tools read, when the schema marks the operation @deprecated. Only a method the package
// does not have yet gets it: the doc comment of an existing method is not touched.
func withDeprecation(description string, field schema.Field, methodName string, pkgConfig *config.PackageConfig) string {
	if !field.IsDeprecated || pkgConfig.HasExistingMethod(methodName) {
		return description
	}

	reason := strings.Join(strings.Fields(field.DeprecationReason), " ")
	if reason == "" {
		reason = "this operation is marked as deprecated in the NerdGraph schema."
	}

	note := "// Deprecated: " + reason
	if description == "" {
		return note
	}

	return description + "\n//\n" + note
}

// setReturnAlias gives a method whose return type is not an exported identifier an
// identifier to be rendered with, which the rendered method gets the type back for.
// The templates use the return type as the name of the response's field too, so a
// type such as `[]string` would otherwise render `resp.[]string`.
func setReturnAlias(m *GoMethod) {
	returnType := m.Signature.Return[0]
	if token.IsIdentifier(returnType) && token.IsExported(returnType) {
		return
	}

	m.ReturnType = returnType
	m.ReturnAlias = "tutoneResult" + m.Name
	m.Signature.Return[0] = m.ReturnAlias
}

// hasGeneratedMutation reports whether any mutation is left for the generator, as
// opposed to none configured or all kept as they are.
func hasGeneratedMutation(mutations []config.MutationConfig) bool {
	for _, m := range mutations {
		if !m.KeepExisting {
			return true
		}
	}

	return false
}

// checkArgumentConfig fails when exclude_arguments or rename_arguments names an
// argument that none of the matched mutations has, so a typo cannot silently do
// nothing.
func checkArgumentConfig(cfg config.MutationConfig, mutations []schema.Field) error {
	has := func(name string) bool {
		for _, m := range mutations {
			for _, a := range m.Args {
				if a.Name == name {
					return true
				}
			}
		}

		return false
	}

	for _, name := range cfg.ExcludeArguments {
		if !has(name) {
			return argumentConfigError("mutation", cfg.Name, "", name, fmt.Errorf("mutation %q: exclude_arguments names %q, which is not an argument of any matching mutation", cfg.Name, name))
		}
	}

	for name := range cfg.RenameArguments {
		if !has(name) {
			return argumentConfigError("mutation", cfg.Name, "", name, fmt.Errorf("mutation %q: rename_arguments names %q, which is not an argument of any matching mutation", cfg.Name, name))
		}
	}

	for name := range cfg.ArgumentGoTypes {
		if !has(name) {
			return argumentConfigError("mutation", cfg.Name, "", name, fmt.Errorf("mutation %q: argument_go_types names %q, which is not an argument of any matching mutation", cfg.Name, name))
		}
	}

	return nil
}

// keptAllEndpoints reports whether every endpoint of the query is one the package keeps
// as it is, because the schema cannot make it.
func keptAllEndpoints(pkgConfig *config.PackageConfig, q config.Query) bool {
	if len(q.Endpoints) == 0 {
		return false
	}

	for _, e := range q.Endpoints {
		if !e.KeepExisting && !pkgConfig.KeepsOperation("endpoint:"+e.Name) {
			return false
		}
	}

	return true
}

// KeptNames returns the names an existing file keeps as they are for the expanded
// types that the package config sets to keep_existing: the Go name of each, which
// the merge also takes for its methods, and the other declarations the typegen
// template makes for it. That is the <Name>Types variable of an enum, and the
// <Name>Interface type and Unmarshal<Name>Interface function of an interface or a
// union. A type is matched to its config the way its other settings are, ignoring case.
func KeptNames(pkgConfig *config.PackageConfig, expandedTypes *[]*schema.Type) []string {
	kept := map[string]bool{}

	for _, t := range pkgConfig.Types {
		if t.KeepExisting {
			kept[strings.ToLower(t.Name)] = true
		}
	}

	if len(kept) == 0 || expandedTypes == nil {
		return nil
	}

	var names []string

	for _, t := range *expandedTypes {
		name := t.GetName()
		if !kept[strings.ToLower(name)] {
			continue
		}

		names = append(names, name)

		switch t.Kind {
		case schema.KindENUM:
			names = append(names, name+"Types")
		case schema.KindInterface, schema.KindUnion:
			names = append(names, name+"Interface", "Unmarshal"+name+"Interface")
		}
	}

	return names
}

// NarrowedInterfaces returns the Go names of the expanded interfaces the package config
// narrows with include_implementations on a type.
func NarrowedInterfaces(pkgConfig *config.PackageConfig, expandedTypes *[]*schema.Type) []string {
	if expandedTypes == nil {
		return nil
	}

	var names []string

	for _, t := range *expandedTypes {
		if t.Kind != schema.KindInterface {
			continue
		}

		if c := getTypeConfig(t.Name, pkgConfig.Types); c != nil && len(c.IncludeImplementations) > 0 {
			names = append(names, t.GetName())
		}
	}

	sort.Strings(names)

	return names
}

// SkippedFields returns, for each expanded type the package config gives
// skip_fields, the Go type name and the Go names of the fields it skips. Regenerating
// does not keep these fields: they are left out on purpose, not removed from the schema.
func SkippedFields(pkgConfig *config.PackageConfig, expandedTypes *[]*schema.Type) map[string][]string {
	if expandedTypes == nil {
		return nil
	}

	skipped := map[string][]string{}

	for _, t := range *expandedTypes {
		if c := getTypeConfig(t.Name, pkgConfig.Types); c != nil && len(c.SkipFields) > 0 {
			skipped[t.GetName()] = c.SkipFields
		}
	}

	return skipped
}

func GenerateGoTypesForPackage(s *schema.Schema, genConfig *config.GeneratorConfig, pkgConfig *config.PackageConfig, expandedTypes *[]*schema.Type) (*[]GoStruct, *[]GoEnum, *[]GoScalar, *[]GoInterface, error) {
	// TODO: Putting the types in the specified path should be optional
	//       Should we use a flag or allow the user to omit that field in the config? ¿Por que no lost dos?

	var structsForGen []GoStruct
	var enumsForGen []GoEnum
	var scalarsForGen []GoScalar
	var interfacesForGen []GoInterface
	var unionsForGen []GoInterface

	configNames := make(map[string]config.TypeConfig, len(pkgConfig.Types))

	// pivot the data
	for _, p := range pkgConfig.Types {
		configNames[strings.ToLower(p.Name)] = p
	}

	for _, t := range *expandedTypes {
		var interfaceMethods []string
		var generateGetters bool
		// Default scalars to string
		createAs := "string"

		if p, ok := configNames[strings.ToLower(t.GetName())]; ok {
			log.WithFields(log.Fields{
				"create_as":               p.CreateAs,
				"field_type_override":     p.FieldTypeOverride,
				"generate_struct_getters": p.GenerateStructGetters,
				"kind":                    t.Kind,
				"name":                    p.Name,
				"skip_type_create":        p.SkipTypeCreate,
			}).Debug("found type config")

			if p.SkipTypeCreate {
				log.WithFields(log.Fields{
					"name": p.Name,
				}).Debug("skipping")
				continue
			}

			generateGetters = p.GenerateStructGetters

			if p.CreateAs != "" {
				createAs = p.CreateAs
			}

			if len(p.InterfaceMethods) > 0 {
				interfaceMethods = p.InterfaceMethods
			}
		}

		switch t.Kind {
		case schema.KindInputObject, schema.KindObject, schema.KindInterface:
			xxx := GoStruct{
				Name:            t.GetName(),
				Description:     t.GetDescription(),
				GenerateGetters: generateGetters,
			}

			var fields []schema.Field
			fields = append(fields, t.Fields...)
			fields = append(fields, t.InputFields...)

			c := getTypeConfig(t.Name, pkgConfig.Types)

			if err := checkFieldConfigs(t.Name, c, fields); err != nil {
				return nil, nil, nil, nil, err
			}

			fieldErrs := []error{}
			for _, f := range fields {
				// Skip field if specified in the config
				if c != nil && util.StringInStrings(f.GetName(), c.SkipFields) {
					log.WithFields(log.Fields{
						"name": f.GetName(),
					}).Debug("skipping field")
					continue
				}

				xxx.Fields = append(xxx.Fields, getStructField(f, pkgConfig, t))
			}

			xxx.SpecialUnmarshal = hasInterfaceField(xxx.Fields)

			if len(fieldErrs) > 0 {
				log.Error(fieldErrs)
			}

			var implements []string
			for _, x := range t.Interfaces {
				implements = append(implements, x.GetName())
			}

			xxx.Implements = implements

			if t.Kind == schema.KindInterface {
				// Modify the struct type to avoid conflict with the interface type by the same name.
				// xxx.Name += "Type"

				// Ensure that the struct for the graphql interface implements the go interface
				xxx.Implements = append(xxx.Implements, t.GetName())

				interfacesForGen = append(interfacesForGen, goInterfaceForType(t, interfaceMethods))
			}

			sort.SliceStable(xxx.Fields, func(i, j int) bool {
				return xxx.Fields[i].Name < xxx.Fields[j].Name
			})

			structsForGen = append(structsForGen, xxx)
		case schema.KindUnion:
			if !unionHasGoType(getTypeConfig(t.Name, pkgConfig.Types)) {
				unionsForGen = append(unionsForGen, goInterfaceForType(t, interfaceMethods))
			}
		case schema.KindENUM:
			xxx := GoEnum{
				Name:        t.GetName(),
				Description: t.GetDescription(),
			}

			for _, v := range t.EnumValues {
				value := GoEnumValue{
					Name:        v.GetName(),
					Description: v.GetDescription(),
				}

				xxx.Values = append(xxx.Values, value)
			}
			// Alpha sort the ENUMs
			sort.SliceStable(xxx.Values, func(i, j int) bool {
				return xxx.Values[i].Name < xxx.Values[j].Name
			})

			enumsForGen = append(enumsForGen, xxx)
		case schema.KindScalar:
			if !t.IsGoType() {
				xxx := GoScalar{
					Description: t.GetDescription(),
					Name:        t.GetName(),
					Type:        createAs,
				}

				scalarsForGen = append(scalarsForGen, xxx)
			}
		// case schema.KindInterface:
		// 	xxx := GoInterface{
		// 		Description: t.GetDescription(),
		// 		Name:        t.GetName(),
		// 	}
		//
		// 	interfacesForGen = append(interfacesForGen, xxx)
		default:
			log.WithFields(log.Fields{
				"name": t.Name,
				"kind": t.Kind,
			}).Warn("kind not implemented")
		}
	}

	interfacesForGen = append(interfacesForGen, implementUnions(structsForGen, unionsForGen)...)

	constrained, err := constrainedResponseStructs(s, pkgConfig, expandedTypes)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	responses, err := argumentlessMutationResponseStructs(s, pkgConfig)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	setSpecialUnmarshal(constrained, interfacesForGen)
	setSpecialUnmarshal(responses, interfacesForGen)

	structsForGen = append(structsForGen, constrained...)
	structsForGen = append(structsForGen, responses...)

	// The same struct can come from more than one query path (e.g. Actor from
	// actor.cloud and actor.account.cloud). Declaring it twice does not compile.
	structsForGen, err = mergeStructsByName(structsForGen)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	handWritten, err := codegen.ScanHandWritten(pkgConfig.GetDestinationPath())
	if err != nil {
		return nil, nil, nil, nil, err
	}

	omitDeclaredUnmarshalers(structsForGen, handWritten.Methods)

	structsForGen, enumsForGen, scalarsForGen, interfacesForGen = omitHandWrittenTypes(
		structsForGen, enumsForGen, scalarsForGen, interfacesForGen, handWritten)

	sort.SliceStable(structsForGen, func(i, j int) bool {
		return structsForGen[i].Name < structsForGen[j].Name
	})

	breakRecursiveTypes(structsForGen)

	sort.SliceStable(enumsForGen, func(i, j int) bool {
		return enumsForGen[i].Name < enumsForGen[j].Name
	})

	sort.SliceStable(scalarsForGen, func(i, j int) bool {
		return scalarsForGen[i].Name < scalarsForGen[j].Name
	})

	sort.SliceStable(interfacesForGen, func(i, j int) bool {
		return interfacesForGen[i].Name < interfacesForGen[j].Name
	})

	return &structsForGen, &enumsForGen, &scalarsForGen, &interfacesForGen, nil
}

// goInterfaceForType describes the Go interface generated for a GraphQL interface
// or union: the template needs both names of each possible type, the one GraphQL
// uses and the one Go uses, so it can pick the type by __typename.
func goInterfaceForType(t *schema.Type, interfaceMethods []string) GoInterface {
	goInterface := GoInterface{
		Description: t.GetDescription(),
		Name:        t.GetName(),
	}

	for _, x := range t.PossibleTypes {
		goInterface.PossibleTypes = append(goInterface.PossibleTypes, GoInterfacePossibleType{
			GraphQLName: x.Name,
			GoName:      x.GetName(),
		})
	}

	// Require at least one auto-generated method, allow others
	goInterface.Methods = make([]string, 0, len(interfaceMethods)+1)
	goInterface.Methods = append(goInterface.Methods, "Implements"+t.GetName()+"()")
	goInterface.Methods = append(goInterface.Methods, interfaceMethods...)

	return goInterface
}

// isGoInterface reports whether the Go type of a field is the <Name>Interface
// generated for its GraphQL type, so the field is unmarshalled by __typename. That
// is every interface, and every union the package generates. A union the config
// names a Go type for, with field_type_override or skip_type_create, is that type.
func isGoInterface(f schema.Field, pkgConfig *config.PackageConfig) bool {
	if f.Type.IsInterface() {
		return true
	}

	if !f.Type.IsUnion() {
		return false
	}

	return !unionHasGoType(getTypeConfig(f.Type.GetTypeName(), pkgConfig.Types))
}

// unionHasGoType reports whether the config names the Go type of a union, so none
// is generated: field_type_override gives it and skip_type_create says it exists.
func unionHasGoType(c *config.TypeConfig) bool {
	return c != nil && (c.FieldTypeOverride != "" || c.SkipTypeCreate)
}

// hasInterfaceField reports whether a struct needs the UnmarshalJSON that picks
// the Go type of its interface fields.
func hasInterfaceField(fields []GoStructField) bool {
	for _, f := range fields {
		if f.IsInterface {
			return true
		}
	}

	return false
}

// unmarshalsInterfaceFields reports whether a struct gets an UnmarshalJSON for its
// interface fields. It does when it has some and the package generates the
// Unmarshal<Name>Interface function for each of them. A package may instead supply
// the Go type of an interface by hand, and no generated function can decode into it.
func unmarshalsInterfaceFields(fields []GoStructField, generated []GoInterface) bool {
	if !hasInterfaceField(fields) {
		return false
	}

	names := make(map[string]bool, len(generated))
	for _, g := range generated {
		names[g.Name] = true
	}

	for _, f := range fields {
		if f.IsInterface && !names[f.TypeName] {
			return false
		}
	}

	return true
}

// setSpecialUnmarshal gives the structs that unmarshalsInterfaceFields accepts an
// UnmarshalJSON for their interface fields.
func setSpecialUnmarshal(structs []GoStruct, generated []GoInterface) {
	for i := range structs {
		structs[i].SpecialUnmarshal = unmarshalsInterfaceFields(structs[i].Fields, generated)
	}
}

// omitDeclaredUnmarshalers clears SpecialUnmarshal on the structs whose UnmarshalJSON
// a hand-written file of the package already declares, so it is not declared twice.
func omitDeclaredUnmarshalers(structs []GoStruct, handWritten map[string]bool) {
	for i := range structs {
		if structs[i].SpecialUnmarshal && handWritten[structs[i].Name+".UnmarshalJSON"] {
			log.WithFields(log.Fields{
				"struct": structs[i].Name,
			}).Info("UnmarshalJSON is declared by hand in the package, so it is not generated")

			structs[i].SpecialUnmarshal = false
		}
	}
}

// omitHandWrittenTypes drops the types that a hand-written file of the package already
// declares. Generating one again would declare it twice and the package would not
// compile. The hand-written declaration is the one the package's own code is written
// against, and generated code refers to it by the same name. An enum is dropped with its
// <Name>Types variable, and an interface with its <Name>Interface type.
func omitHandWrittenTypes(structs []GoStruct, enums []GoEnum, scalars []GoScalar, interfaces []GoInterface,
	handWritten codegen.HandWritten) ([]GoStruct, []GoEnum, []GoScalar, []GoInterface) {
	declared := func(kind string, names ...string) bool {
		for _, name := range names {
			if handWritten.Types[name] || handWritten.Values[name] {
				log.WithFields(log.Fields{
					"kind": kind,
					"name": name,
				}).Info("declared by hand in the package, so it is not generated")

				return true
			}
		}

		return false
	}

	keptStructs := make([]GoStruct, 0, len(structs))
	for _, s := range structs {
		if !declared("struct", s.Name) {
			keptStructs = append(keptStructs, s)
		}
	}

	keptEnums := make([]GoEnum, 0, len(enums))
	for _, e := range enums {
		if !declared("enum", e.Name, e.Name+"Types") {
			keptEnums = append(keptEnums, e)
		}
	}

	keptScalars := make([]GoScalar, 0, len(scalars))
	for _, s := range scalars {
		if !declared("scalar", s.Name) {
			keptScalars = append(keptScalars, s)
		}
	}

	keptInterfaces := make([]GoInterface, 0, len(interfaces))
	for _, i := range interfaces {
		if !declared("interface", i.Name+"Interface") {
			keptInterfaces = append(keptInterfaces, i)
		}
	}

	return keptStructs, keptEnums, keptScalars, keptInterfaces
}

// implementUnions makes the generated members of each union implement its Go
// interface, and returns the unions with those members only. A member that is not
// generated, because the config skips it, is dropped: the interface's Unmarshal
// function could not name it.
func implementUnions(structs []GoStruct, unions []GoInterface) []GoInterface {
	index := make(map[string]int, len(structs))
	for i, st := range structs {
		index[st.Name] = i
	}

	for u := range unions {
		var members []GoInterfacePossibleType

		for _, m := range unions[u].PossibleTypes {
			i, ok := index[m.GoName]
			if !ok {
				log.WithFields(log.Fields{
					"union":  unions[u].Name,
					"member": m.GoName,
				}).Warn("union member is not generated, so it is left out of the union")

				continue
			}

			if !util.StringInStrings(unions[u].Name, structs[i].Implements) {
				structs[i].Implements = append(structs[i].Implements, unions[u].Name)
			}

			members = append(members, m)
		}

		unions[u].PossibleTypes = members
	}

	return unions
}

// argumentlessMutationResponseStructs makes the struct that holds the response of each
// generated mutation that sends no variables. The client template declares that struct
// only for a mutation with variables, but every method decodes into it. These structs
// decode a result that is an interface or a union by __typename; the one the template
// declares has no UnmarshalJSON, so it cannot.
func argumentlessMutationResponseStructs(s *schema.Schema, pkgConfig *config.PackageConfig) ([]GoStruct, error) {
	if !pkgConfig.GeneratesClient() || !hasGeneratedMutation(pkgConfig.Mutations) {
		return nil, nil
	}

	mutations, err := generatedMutations(s, pkgConfig)
	if err != nil {
		return nil, err
	}

	var structs []GoStruct

	for _, m := range mutations {
		if len(m.method.QueryVars) > 0 {
			continue
		}

		structs = append(structs, GoStruct{Name: m.method.Name + "QueryResponse", Fields: []GoStructField{mutationResultField(m, pkgConfig)}})
	}

	return structs, nil
}

// mutationResultField is the field of a mutation's response struct that holds its
// result. The method reads the field named after its return type, or the result field
// when the return type was given an alias. TagKey is the key of the result in the
// response, and the other settings are those of any struct field of the result's type,
// so UnmarshalJSON can decode an interface or a union by __typename.
func mutationResultField(m generatedMutation, pkgConfig *config.PackageConfig) GoStructField {
	typeName, err := m.field.GetTypeNameWithOverride(pkgConfig)
	if err != nil {
		log.Error(err)
	}

	field := GoStructField{
		Name:        m.method.Signature.Return[0],
		Type:        m.method.Signature.Return[0],
		Tags:        fmt.Sprintf("`json:\"%s\"`", m.method.Name),
		TagKey:      m.field.Name,
		TypeName:    typeName,
		IsInterface: isGoInterface(m.field, pkgConfig),
		IsList:      m.field.Type.IsList(),
	}

	if m.method.ReturnAlias != "" {
		field.Name, field.Type = MutationResultField, m.method.ReturnType
	}

	return field
}

func getStructField(f schema.Field, pkgConfig *config.PackageConfig, parentType *schema.Type) GoStructField {
	var typeName string
	var typeNamePrefix string
	var typeNameSuffix string
	var isList bool
	var err error

	typeName, err = f.GetTypeNameWithOverride(pkgConfig)
	if err != nil {
		log.Error(err)
	}

	// In the case we have a LIST type, we need to prefix the type with the slice
	// descriptor.
	if f.Type.IsList() {
		typeNamePrefix = "[]"
		isList = true
	}

	// Used to signal the template that the UnmarshalJSON should handle this field as an Interface.
	var isInterface bool

	// In the case a field type is of type Interface, we need to ensure we
	// append the term "Interface" to it, as is done in the "Implements"
	// below.
	if isGoInterface(f, pkgConfig) {
		typeNameSuffix = "Interface"
		isInterface = true
	}

	field := GoStructField{
		Description: f.GetDescription(),
		Name:        f.GetName(),
		TagKey:      f.Name,
		Tags:        f.GetTagsWithOverrides(*parentType, pkgConfig),
		IsInterface: isInterface,
		IsList:      isList,
		Type:        fmt.Sprintf("%s%s%s", typeNamePrefix, typeName, typeNameSuffix),
		TypeName:    typeName,
	}

	fc := getTypeConfig(parentType.Name, pkgConfig.Types).GetFieldConfig(f.Name)

	if optionalInputPointer(f, field, pkgConfig, parentType, fc) || optionalScalarPointer(f, field, pkgConfig, parentType, fc) {
		field.Type = "*" + field.Type
	}

	applyFieldConfig(&field, fc)

	// The documents select the field under its alias, so that is the name in the response.
	if alias := pkgConfig.FieldAlias(parentType.Name, f.Name); alias != "" {
		field.TagKey = alias
		field.Tags = strings.ReplaceAll(field.Tags, `"`+f.Name+`"`, `"`+alias+`"`)
		field.Tags = strings.ReplaceAll(field.Tags, `"`+f.Name+`,`, `"`+alias+`,`)
	}

	return field
}

// optionalInputPointer reports whether the field is an optional nested input: a nullable,
// non-list field of an input type whose own type is an input object. Go's encoding/json
// never omits a struct value, so as a value it is always sent, as an empty object when the
// caller sets nothing, and the API rejects that; a pointer is left out when nil. It is
// governed by the package's optional_input_pointers option, and a field's own
// `pointer: false` or `go_type` wins.
func optionalInputPointer(f schema.Field, field GoStructField, pkgConfig *config.PackageConfig, parentType *schema.Type, fc *config.FieldConfig) bool {
	if !pkgConfig.OptionalInputPointersEnabled() || parentType == nil || parentType.Kind != schema.KindInputObject {
		return false
	}

	if !f.Type.IsNullable() || f.Type.IsList() || !f.Type.IsInputObject() || field.IsList || field.IsInterface || nilable(field.Type) {
		return false
	}

	if fc != nil && (fc.GoType != "" || (fc.Pointer != nil && !*fc.Pointer)) {
		return false
	}

	return true
}

// optionalScalarPointer reports whether the field is an optional scalar of an input type that
// has to be a pointer for its zero value to be sent: a nullable boolean or number, or a
// nullable list of scalars. A value with omitempty is left out when it is false or 0, and a
// nil or empty list is left out, so the caller could never send them. A pointer is left out
// only when nil, and a pointer to an empty list is sent as [].
//
// A string is left as it is, as is an ID (which is generated as an int), a scalar that is
// not a plain Go number or boolean (a time, a map), and an enum. It is governed by the
// package's optional_scalar_pointers option, and a field's own `pointer: false` or `go_type`
// wins.
func optionalScalarPointer(f schema.Field, field GoStructField, pkgConfig *config.PackageConfig, parentType *schema.Type, fc *config.FieldConfig) bool {
	if !pkgConfig.OptionalScalarPointersEnabled() || parentType == nil || parentType.Kind != schema.KindInputObject {
		return false
	}

	if !f.Type.IsNullable() || field.IsInterface || strings.HasPrefix(field.Type, "*") {
		return false
	}

	if fc != nil && (fc.GoType != "" || (fc.Pointer != nil && !*fc.Pointer)) {
		return false
	}

	kinds := f.Type.GetKinds()
	if len(kinds) == 0 || kinds[len(kinds)-1] != schema.KindScalar {
		return false
	}

	// Only a field that is left out when empty needs the pointer: a field without omitempty is
	// sent as it is, an empty list as [].
	omitEmpty := strings.Contains(field.Tags, ",omitempty")
	if fc != nil && fc.OmitEmpty != nil {
		omitEmpty = *fc.OmitEmpty
	}

	if !omitEmpty {
		return false
	}

	if f.Type.IsList() {
		return field.IsList && strings.HasPrefix(field.Type, "[]")
	}

	return !field.IsList && f.Type.GetTypeName() != "ID" && numericOrBoolGoType(field.Type, f.Type.GetTypeName(), pkgConfig)
}

// numericOrBoolGoType reports whether goType, the type a field of the GraphQL scalar named
// scalarName is written with, is a boolean or a number: one of Go's, or the scalar's own
// declaration in the package when its create_as is one.
func numericOrBoolGoType(goType, scalarName string, pkgConfig *config.PackageConfig) bool {
	if builtinNumericOrBool[goType] {
		return true
	}

	if tc := getTypeConfig(scalarName, pkgConfig.Types); tc != nil && !tc.SkipTypeCreate && tc.FieldTypeOverride == "" {
		return builtinNumericOrBool[tc.CreateAs]
	}

	return false
}

var builtinNumericOrBool = map[string]bool{
	"bool": true, "int": true, "int8": true, "int16": true, "int32": true, "int64": true,
	"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true,
	"float32": true, "float64": true,
}

var tagValueRe = regexp.MustCompile(`(\w+:"[^",]*)(,[^"]*)?"`)

// applyFieldConfig applies a per-field override from the package config.
func applyFieldConfig(field *GoStructField, fc *config.FieldConfig) {
	if fc == nil {
		return
	}

	if fc.GoName != "" {
		field.Name = fc.GoName
	}

	if fc.GoType != "" {
		field.Type = fc.GoType
	}

	if fc.Pointer != nil && *fc.Pointer {
		switch {
		case field.IsInterface:
			log.WithFields(log.Fields{"field": field.TagKey}).Warn("pointer ignored for interface-typed field")
		case !strings.HasPrefix(field.Type, "*"):
			field.Type = "*" + field.Type
		}
	}

	if fc.OmitEmpty != nil {
		// Drop any existing omitempty first, so it is never doubled.
		field.Tags = strings.ReplaceAll(field.Tags, ",omitempty", "")

		if *fc.OmitEmpty {
			field.Tags = tagValueRe.ReplaceAllString(field.Tags, `$1,omitempty"`)
		}
	}
}

// constrainedResponseStructs is used to create response objects that contain
// fields that already exist in the expandedTypes.  This avoids creating full
// structs, and limits response objects to those types that are already
// referenced in the expandedTypes.
func constrainedResponseStructs(s *schema.Schema, pkgConfig *config.PackageConfig, expandedTypes *[]*schema.Type) ([]GoStruct, error) {
	var goStructs []GoStruct

	// Determine if the typeName received exists in the received expandedTypes list.
	isExpanded := func(expandedTypes *[]*schema.Type, typeName string) bool {
		for _, t := range *expandedTypes {
			if t.GetName() == typeName {
				return true
			}
		}

		return false
	}

	// Determine if the received typeName is in the  received schema.Type list.
	isInPath := func(types []*schema.Type, typeName string) bool {
		for _, t := range types {
			if t.GetName() == typeName {
				return true
			}
		}

		return false
	}

	// Build a response object for each one of the queries in the configuration.
	for _, query := range pkgConfig.Queries {
		// Retrieve the corresponding types for each of the field names in the query config.
		pathTypes, err := s.LookupQueryTypesByFieldPath(query.Path)
		if err != nil {
			if keptAllEndpoints(pkgConfig, query) {
				log.WithFields(log.Fields{"path": query.Path}).Warnf("%s; the existing code of its endpoints is kept as it is", err)
			} else {
				log.Error(err)
			}

			continue
		}

		// Ensure that all of the types that we will depend on in our response struct below are present.
		for i, t := range pathTypes {
			// Skip doing anything with this type if it has already been expanded.
			if isExpanded(expandedTypes, t.GetName()) {
				continue
			}

			xxx := GoStruct{
				Name:        t.GetName(),
				Description: t.GetDescription(),
			}

			// The generated methods read the endpoints from the last type of the path, so
			// it has them whatever their type is: a type the package supplies is not
			// expanded, and would leave the field out.
			last := i == len(pathTypes)-1

			for _, f := range t.Fields {
				if isExpanded(expandedTypes, f.Type.GetGoTypeName()) || isInPath(pathTypes, f.Type.GetName()) || (last && hasEndpoint(query, f.Name)) {
					xxx.Fields = append(xxx.Fields, getStructField(f, pkgConfig, t))
				}
			}

			goStructs = append(goStructs, xxx)
		}

		// The generated method reads resp.<Go name of the root field>, so the response
		// struct's field must carry that name. It is not always the type's name: the
		// root field `docs` returns `DocumentationFields`.
		rootFieldNames, err := s.LookupQueryFieldsByFieldPath(query.Path)
		if err != nil {
			return nil, err
		}

		// Ensure we have a response struct for each of the endpoints in our config.
		for _, endpoint := range query.Endpoints {
			xxx := GoStruct{
				Name: endpointResponseName(endpoint),
			}

			// For the top level response object, we only use the first field path
			// that is received from the user.
			firstType := pathTypes[0]

			field := GoStructField{
				Name: rootFieldNames[0],
				Type: firstType.GetName(),
				Tags: fmt.Sprintf("`json:\"%s\"`", query.Path[0]),
			}

			xxx.Fields = append(xxx.Fields, field)
			goStructs = append(goStructs, xxx)
		}
	}

	return goStructs, nil
}

// hasEndpoint reports whether the query has an endpoint of the given name.
func hasEndpoint(query config.Query, name string) bool {
	for _, endpoint := range query.Endpoints {
		if endpoint.Name == name {
			return true
		}
	}

	return false
}

// mergeStructsByName combines structs that share a name into one, keeping the
// order in which each struct and each field was first seen. Two fields with the
// same name must agree on their type; if they do not, the config needs an
// explicit decision, so this fails rather than choosing one.
func mergeStructsByName(structs []GoStruct) ([]GoStruct, error) {
	merged := make([]GoStruct, 0, len(structs))
	index := map[string]int{}

	for _, st := range structs {
		i, seen := index[st.Name]
		if !seen {
			index[st.Name] = len(merged)
			merged = append(merged, st)

			continue
		}

		dst := &merged[i]

		if dst.Description == "" {
			dst.Description = st.Description
		}

		dst.SpecialUnmarshal = dst.SpecialUnmarshal || st.SpecialUnmarshal
		dst.GenerateGetters = dst.GenerateGetters || st.GenerateGetters

		for _, impl := range st.Implements {
			if !util.StringInStrings(impl, dst.Implements) {
				dst.Implements = append(dst.Implements, impl)
			}
		}

		for _, f := range st.Fields {
			existing := -1

			for j := range dst.Fields {
				if dst.Fields[j].Name == f.Name {
					existing = j
					break
				}
			}

			if existing == -1 {
				dst.Fields = append(dst.Fields, f)
				continue
			}

			if dst.Fields[existing].Type != f.Type {
				return nil, fmt.Errorf("struct %q: field %q has conflicting types %q and %q across query paths", st.Name, f.Name, dst.Fields[existing].Type, f.Type)
			}
		}
	}

	return merged, nil
}

// breakRecursiveTypes turns by-value fields into pointers wherever structs
// contain each other by value, which Go rejects as an invalid recursive type.
// Slices, existing pointers and interface fields already break a cycle and are
// left alone. The structs must be sorted so the choice of field is stable.
func breakRecursiveTypes(structs []GoStruct) {
	index := make(map[string]int, len(structs))
	for i, st := range structs {
		index[st.Name] = i
	}

	const (
		unvisited = iota
		visiting
		done
	)

	state := make([]int, len(structs))

	var visit func(i int)

	visit = func(i int) {
		state[i] = visiting

		for j := range structs[i].Fields {
			f := &structs[i].Fields[j]

			if f.IsList || f.IsInterface || strings.HasPrefix(f.Type, "*") || strings.HasPrefix(f.Type, "[]") {
				continue
			}

			target, ok := index[f.Type]
			if !ok {
				continue
			}

			switch state[target] {
			case visiting:
				log.WithFields(log.Fields{
					"struct": structs[i].Name,
					"field":  f.Name,
				}).Info("making field a pointer to break a recursive type")

				f.Type = "*" + f.Type
			case unvisited:
				visit(target)
			}
		}

		state[i] = done
	}

	for i := range structs {
		if state[i] == unvisited {
			visit(i)
		}
	}
}

func getTypeConfig(name string, typeConfigs []config.TypeConfig) *config.TypeConfig {
	for i := range typeConfigs {
		if typeConfigs[i].Name == name {
			return &typeConfigs[i]
		}
	}

	return nil
}

// checkFieldConfigs fails when a fields: entry names a field the type does not
// have, so a typo cannot silently do nothing.
func checkFieldConfigs(typeName string, c *config.TypeConfig, fields []schema.Field) error {
	if c == nil {
		return nil
	}

	for _, fc := range c.Fields {
		found := false

		for _, f := range fields {
			if f.Name == fc.Name {
				found = true
			}
		}

		if !found {
			return fmt.Errorf("type %q: fields names %q, which is not a field of the type", typeName, fc.Name)
		}

		if err := checkFieldAlias(typeName, fc, fields); err != nil {
			return err
		}
	}

	return nil
}

var graphQLNameRe = regexp.MustCompile(`^[_A-Za-z][_0-9A-Za-z]*$`)

// checkFieldAlias fails when the alias of a field is not a GraphQL name or is the name of
// a field of the type, which the alias would then hide or collide with.
func checkFieldAlias(typeName string, fc config.FieldConfig, fields []schema.Field) error {
	if fc.Alias == "" {
		return nil
	}

	if !graphQLNameRe.MatchString(fc.Alias) {
		return fmt.Errorf("type %q: field %q: alias %q is not a GraphQL name", typeName, fc.Name, fc.Alias)
	}

	for _, f := range fields {
		if f.Name == fc.Alias {
			return fmt.Errorf("type %q: field %q: alias %q is the name of a field of the type", typeName, fc.Name, fc.Alias)
		}
	}

	return nil
}

// methodArgOptions are the per-mutation settings that change a method's arguments.
type methodArgOptions struct {
	// Exclude lists GraphQL argument names to leave out entirely.
	Exclude []string
	// Rename maps a GraphQL argument name to the Go parameter name.
	Rename map[string]string
	// GoTypes maps a GraphQL argument name to the Go type of its parameter.
	GoTypes map[string]string
	// IncludeOptional makes the parameter of an optional argument nilable, so a caller
	// can leave it unset (see config include_optional_arguments).
	IncludeOptional bool
	// OmitZero declares an optional argument that is not in AlwaysSend as unset at the
	// zero value of its Go type. It is for the endpoints of a query, whose optional
	// arguments are part of the request and which, without include_optional_arguments,
	// take them as plain values.
	OmitZero bool
	// AlwaysSend names the optional arguments that an endpoint has always sent, even at
	// the zero value (include_arguments), so that regenerating changes nothing for them.
	AlwaysSend []string
	// PathOrder is the query path, which gives the order in which the parameters of
	// the path fields come in the signature.
	PathOrder []string
}

// orderedPathNames returns the keys of inputFields in the order of pathOrder, each
// once. A key that is not in pathOrder follows, in alphabetical order.
func orderedPathNames(pathOrder []string, inputFields map[string][]schema.Field) []string {
	names := make([]string, 0, len(inputFields))
	seen := make(map[string]bool, len(inputFields))

	for _, name := range pathOrder {
		if _, ok := inputFields[name]; ok && !seen[name] {
			names = append(names, name)
			seen[name] = true
		}
	}

	var rest []string

	for name := range inputFields {
		if !seen[name] {
			rest = append(rest, name)
		}
	}

	sort.Strings(rest)

	return append(names, rest...)
}

var goKeywords = map[string]bool{
	"break": true, "case": true, "chan": true, "const": true, "continue": true,
	"default": true, "defer": true, "else": true, "fallthrough": true, "for": true,
	"func": true, "go": true, "goto": true, "if": true, "import": true,
	"interface": true, "map": true, "package": true, "range": true, "return": true,
	"select": true, "struct": true, "switch": true, "type": true, "var": true,
}

// safeParamName returns a name the templates can lower-case into a legal Go
// parameter. The templates lower-case the first letter, so an argument called
// `type` would become the keyword `type`.
func safeParamName(name string) string {
	if goKeywords[lowerFirst(name)] {
		return name + "Arg"
	}

	return name
}

// sharedPathInput returns the path input that has the parameter's name, as the templates
// spell it, and its type, or nil if there is none.
func sharedPathInput(pathInputs []GoMethodInputType, param GoMethodInputType) *GoMethodInputType {
	for i := range pathInputs {
		if lowerFirst(pathInputs[i].Name) == lowerFirst(param.Name) && pathInputs[i].Type == param.Type {
			return &pathInputs[i]
		}
	}

	return nil
}

// checkUniqueParameters fails when two parameters of a method would get the same name,
// which would not compile.
func checkUniqueParameters(m GoMethod) error {
	seen := map[string]bool{}

	for _, in := range m.Signature.Input {
		name := lowerFirst(in.Name)
		if seen[name] {
			return fmt.Errorf("method %q: parameter %q is declared more than once; exclude_arguments, or for a mutation rename_arguments, resolves it", m.Name, name)
		}

		seen[name] = true
	}

	return nil
}

// goMethodForField creates a new GoMethod based on a field.  Note that the
// implementation specific information like QueryString are not added to the
// method, and it is up to the caller to flavor the method accordingly.
//
// The received inputFields are to seed the initial objet.  This allows the
// caller to pass additional context about the received field's place in the
// schema that are used as a starting place for input variables, since the
// parent objects may require those inputs.
func goMethodForField(field schema.Field, pkgConfig *config.PackageConfig, inputFields map[string][]schema.Field, opts methodArgOptions) GoMethod {
	method := GoMethod{
		Name:        field.GetName(),
		FieldName:   field.GetName(),
		Description: field.GetDescription(),
	}

	// plainPathTypes holds the type each path parameter has before it is made optional,
	// which is what an endpoint argument of the same name is compared with.
	var plainPathTypes []string

	// Path fields are read in the order they have in the query path, outermost first,
	// so the parameters follow the query and do not move between runs.
	pathNames := orderedPathNames(opts.PathOrder, inputFields)

	for _, pathName := range pathNames {
		for _, f := range inputFields[pathName] {
			typeName, err := f.GetTypeNameWithOverride(pkgConfig)
			if err != nil {
				log.Error(err)
				continue
			}

			var prefix string
			if f.Type.IsList() {
				prefix = "[]"
			}

			inputType := GoMethodInputType{
				// Flavor the name of the input object with the field from the path
				// in which we were found.
				Name: fmt.Sprintf("%s%s", pathName, f.GetName()),
				Type: fmt.Sprintf("%s%s", prefix, typeName),
			}

			plainPathTypes = append(plainPathTypes, inputType.Type)

			// An argument of a path field is declared and sent like one of the
			// endpoint, so a method that takes it does not ignore it. An optional one
			// is left out when unset.
			if !f.Type.IsNonNull() {
				if opts.IncludeOptional {
					inputType.Type = optionalGoType(inputType.Type, f.Type.IsList())

					if nilable(inputType.Type) {
						method.UnsetParams = append(method.UnsetParams, UnsetParam{Param: lowerFirst(inputType.Name), Key: inputType.Name})
					}
				} else {
					method.UnsetParams = append(method.UnsetParams, UnsetParam{
						Param: lowerFirst(inputType.Name),
						Key:   inputType.Name,
						Unset: unsetCondition(inputType.Type),
					})
				}
			}

			method.Signature.Input = append(method.Signature.Input, inputType)

			method.QueryVars = append(method.QueryVars, QueryVar{
				Key:   inputType.Name,
				Value: inputType.Name,
				Type:  inputType.Type,
			})
		}
	}

	pathInputs := len(method.Signature.Input)

	var prefix, suffix string

	if field.Type.IsList() {
		prefix = "[]"
		method.Signature.ReturnSlice = true
	}

	if isGoInterface(field, pkgConfig) {
		suffix = "Interface"
	}

	returnTypeName, err := field.GetTypeNameWithOverride(pkgConfig)
	if err != nil {
		log.Error(err)
		returnTypeName = field.Type.GetName()
	}
	method.Signature.Return = []string{
		prefix + returnTypeName + suffix,
		"error",
	}

	for _, methodArg := range field.Args {
		if util.StringInStrings(methodArg.Name, opts.Exclude) {
			continue
		}

		typeName, err := methodArg.GetTypeNameWithOverride(pkgConfig)
		if err != nil {
			log.Error(err)
			continue
		}

		var methodArgPrefix string
		if methodArg.Type.IsList() {
			methodArgPrefix = "[]"
		}

		argName := methodArg.GetName()
		if renamed, ok := opts.Rename[methodArg.Name]; ok {
			argName = renamed
		}

		goType := fmt.Sprintf("%s%s", methodArgPrefix, typeName)
		if override, ok := opts.GoTypes[methodArg.Name]; ok {
			goType = override
		}

		inputType := GoMethodInputType{
			Name: safeParamName(argName),
			Type: goType,
		}

		// An argument that has the name and type of a parameter that the path
		// already takes, such as an `accountId` argument below `account(id:)`, is the
		// same value, so the method takes it once and sends it for both.
		plainInputs := make([]GoMethodInputType, pathInputs)
		for i, in := range method.Signature.Input[:pathInputs] {
			plainInputs[i] = GoMethodInputType{Name: in.Name, Type: plainPathTypes[i]}
		}

		if shared := sharedPathInput(plainInputs, inputType); shared != nil {
			method.QueryVars = append(method.QueryVars, QueryVar{
				Key:   methodArg.Name,
				Value: shared.Name,
				Type:  methodArg.Type.GetTypeName(),
			})

			continue
		}

		// The shared-input check above compares the type the argument has without this,
		// so an optional argument is matched as before.
		if opts.IncludeOptional && methodArg.Type.IsNullable() {
			if _, overridden := opts.GoTypes[methodArg.Name]; !overridden {
				inputType.Type = optionalGoType(inputType.Type, methodArg.Type.IsList())
			}

			if nilable(inputType.Type) {
				method.UnsetParams = append(method.UnsetParams, UnsetParam{Param: lowerFirst(inputType.Name), Key: methodArg.Name})
			}
		} else if opts.OmitZero && !methodArg.IsRequired() && !util.StringInStrings(methodArg.Name, opts.AlwaysSend) {
			// The query declares every argument. Without a value for this one the
			// request leaves it out, as it did when the query did not declare it.
			method.UnsetParams = append(method.UnsetParams, UnsetParam{
				Param: lowerFirst(inputType.Name),
				Key:   methodArg.Name,
				Unset: unsetCondition(inputType.Type),
			})
		}

		method.Signature.Input = append(method.Signature.Input, inputType)

		queryVar := QueryVar{
			Key:   methodArg.Name,
			Value: inputType.Name,
			Type:  methodArg.Type.GetTypeName(),
		}

		method.QueryVars = append(method.QueryVars, queryVar)
	}

	return method
}

// unsetCondition is the Go expression, with %s where the parameter goes, that is true
// when a parameter of the Go type holds no value: nil for what can be nil, the zero
// value of a basic type, and for any other type, such as an enum, an input object or a
// time, whether reflect finds the value to be its zero value. The reflect check looks
// at the value the address points to, so it cannot panic on a nil interface, and it
// treats a struct whose fields all hold their zero values as unset.
func unsetCondition(goType string) string {
	switch {
	case nilable(goType):
		return "%s == nil"
	case goType == "string":
		return `%s == ""`
	case goType == "bool":
		return "!%s"
	case isNumber(goType):
		return "%s == 0"
	default:
		return "reflect.ValueOf(&%s).Elem().IsZero()"
	}
}

// isNumber reports whether the Go type is a predeclared integer or float type.
func isNumber(goType string) bool {
	switch goType {
	case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "float32", "float64":
		return true
	}

	return false
}

// optionalGoType is the type of the parameter for a nullable argument whose Go type is
// goType: a pointer, so nil means unset. A list is a slice, which is nil already, and a
// type that is a pointer already, such as a field_type_override of "*Filter", stays.
func optionalGoType(goType string, isList bool) string {
	if isList || nilable(goType) {
		return goType
	}

	return "*" + goType
}

// nilable reports whether a value of the Go type can be nil, as far as the spelling
// of the type shows.
func nilable(goType string) bool {
	return strings.HasPrefix(goType, "*") || strings.HasPrefix(goType, "[]") ||
		strings.HasPrefix(goType, "map[") || goType == "interface{}" || goType == "any"
}
