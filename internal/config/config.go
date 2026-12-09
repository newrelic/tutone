package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v2"
)

// Config is the information keeper for generating go structs from type names.
type Config struct {
	// LogLevel sets the logging level
	LogLevel string `yaml:"log_level,omitempty"`
	// Endpoint is the URL for the GraphQL API
	Endpoint string `yaml:"endpoint"`
	// Auth contains details about how to authenticate to the API in the case that it's required.
	Auth AuthConfig `yaml:"auth"`
	// Cache contains information on how and where to store the schema.
	Cache CacheConfig `yaml:"cache"`
	// Packages contain the information on how to break up the schema into code packages.
	Packages []PackageConfig `yaml:"packages,omitempty"`
	// Generators configure the work engine of this project.
	Generators []GeneratorConfig `yaml:"generators,omitempty"`
}

// AuthConfig is the information necessary to authenticate to the NerdGraph API.
type AuthConfig struct {
	// Header is the name of the API request header that is used to authenticate.
	Header string `yaml:"header,omitempty"`
	// EnvVar is the name of the environment variable to attach to the above header.
	EnvVar string `yaml:"api_key_env_var,omitempty"`
}

// CacheConfig is the information necessary to store the NerdGraph schema in JSON.
type CacheConfig struct {
	// Enable or disable the schema caching.
	Enable bool `yaml:",omitempty"`
	// SchemaFile is the location where the schema should be cached.
	SchemaFile string `yaml:"schema_file,omitempty"`
}

// PackageConfig is the information about a single package, which types to include from the schema, and which generators to use for this package.
type PackageConfig struct {
	// Name is the string that is used to refer to the name of the package.
	Name string `yaml:"name,omitempty"`
	// Path is the relative path within the project.
	Path string `yaml:"path,omitempty"`
	// ImportPath is the full path used for importing this package into a Go project
	ImportPath string `yaml:"import_path,omitempty"`
	// Types is a list of Type configurations to include in the package.
	Types []TypeConfig `yaml:"types,omitempty"`
	// Mutations is a list of Method configurations to include in the package.
	Mutations []MutationConfig `yaml:"mutations,omitempty"`
	// Generators is a list of names that reference a generator in the Config struct.
	Generators []string `yaml:"generators,omitempty"`
	// Imports is a list of strings to represent what pacakges to import for a given package.
	Imports []string `yaml:"imports,omitempty"`

	Commands []Command `yaml:"commands,omitempty"`

	Queries []Query `yaml:"queries,omitempty"`

	// FileName is the stem available to generator file name templates as
	// {{.FileName}}. It defaults to Name. Set it when the file on disk is spelled
	// differently from the package, e.g. Name "agentApplications" with FileName
	// "agentapplications", so Linux and macOS agree on the file.
	FileName string `yaml:"file_name,omitempty"`
	// GoPackageName is the identifier on the generated `package` line. It defaults
	// to Name lowercased. Set it when the Go package differs from the config name,
	// e.g. Name "scorecards" written to a folder holding package "servicearchintelligence".
	GoPackageName string `yaml:"go_package_name,omitempty"`
	// ClientTypeName is the receiver type of the generated client methods. It
	// defaults to Name with its first letter upper-cased. Set it when the client
	// type is not the package name, e.g. "OrganizationManagement" for "organization".
	ClientTypeName string `yaml:"client_type_name,omitempty"`
	// PreserveHandWritten controls whether regenerating a file keeps the top-level
	// declarations the generator does not produce, and those marked DO NOT DELETE
	// or DO NOT REGENERATE. Defaults to true.
	PreserveHandWritten *bool `yaml:"preserve_hand_written,omitempty"`
	// KeepRemovedFields keeps, when regenerating the types file, the struct fields
	// and enum values the existing declaration has and the schema no longer lists,
	// each marked with a note that the schema does not list it, so code that uses
	// them keeps compiling. It adds nothing the existing file lacks. It needs
	// PreserveHandWritten. Defaults to false.
	KeepRemovedFields bool `yaml:"keep_removed_fields,omitempty"`
	// OptionalInputPointers makes a field of an input type that is a nullable, non-list
	// input object a pointer, so an unset one is left out of the request instead of sent
	// as an empty object, which Go's encoding/json would do for a value even with
	// omitempty. A field's own `pointer: false` wins. Defaults to true.
	OptionalInputPointers *bool `yaml:"optional_input_pointers,omitempty"`

	// OptionalScalarPointers makes a field of an input type that is a nullable boolean,
	// number (Boolean, Int, Float, or a custom scalar the package creates as or overrides
	// with a Go number) a pointer, and a nullable list of scalars a pointer to the slice, so
	// that false, 0 and an empty list can be sent and an unset field is left out. A field's
	// own `pointer: false` or `go_type` wins. When unset it is on only for a generation that
	// keeps the shape of every field the package already has (KeepsExistingShapes), so only a
	// field that is new gets the pointer, and off otherwise.
	OptionalScalarPointers *bool `yaml:"optional_scalar_pointers,omitempty"`

	// DeriveFromExisting makes a regeneration read the package's existing code and
	// configure the generation so that hand edits survive it: field and argument
	// shapes, types taken from other packages, names, and the hand-written code a
	// declaration keeps. What the config sets explicitly always wins. It only has an
	// effect when the package's files already exist. Defaults to true.
	DeriveFromExisting *bool `yaml:"derive_from_existing,omitempty"`

	// AcceptTypeChanges accepts the changes the schema made to the types the package
	// already has: a field that became a list or a single value, or took another scalar
	// or named type. A field the schema dropped is not one of them: keep_removed_fields
	// decides whether it is kept. A regeneration that derives from the existing code
	// keeps a hand edit of a field, such as its pointer or its omitempty, and refuses a
	// schema change to it: the change is reported as changed_existing. With this set,
	// those fields are generated from the schema (with their pointer and omitempty), the
	// rest of the type keeps what was derived, and the changes are reported as
	// accepted_changes. They break code that uses the fields. Defaults to false.
	AcceptTypeChanges bool `yaml:"accept_type_changes,omitempty"`

	// Transient property which is set by using the --include-integration-test flag.
	IncludeIntegrationTest bool

	// KeepNames is set by a regeneration that derives from the existing code: the
	// declarations the existing files keep as they are, in the form MergeHandWritten
	// takes. It is never read from the config file.
	KeepNames []string `yaml:"-"`

	// TemplateOnly is set for the pass of a regeneration that writes what the template
	// alone writes: the rewrites the package's options ask for (narrowed interfaces,
	// leaving unset arguments out) are not made. It is never read from the config file.
	TemplateOnly bool `yaml:"-"`

	// AutoFieldAliases is set by a generation for the fields that need an alias in the
	// package's documents and that no types entry gives one: the name of the GraphQL type
	// to the field names to their alias. See FieldAlias. It is never read from the config
	// file.
	AutoFieldAliases map[string]map[string]string `yaml:"-"`

	// NoAutoFieldAliases is set for the pass of a regeneration that shows what the generator
	// writes for the schema alone, which leaves the choice of aliases (AutoFieldAliases) out. It
	// is never read from the config file.
	NoAutoFieldAliases bool `yaml:"-"`

	// ExistingFieldNames is set by a generation that keeps the existing code: the struct
	// fields the package already has, as the name of the GraphQL type to the field names
	// that the struct decodes under their own name. Such a field is never given an alias by
	// the generation, see FieldAlias. It is never read from the config file.
	ExistingFieldNames map[string]map[string]bool `yaml:"-"`

	// OwnTypes is set by a generation that looks for the fields that need an alias: the
	// GraphQL names of the types the package writes a struct for. It is never read from the
	// config file.
	OwnTypes map[string]bool `yaml:"-"`

	// KeepsExistingShapes is set by a generation of a package that derives from its existing
	// code and keeps its hand-written code: the shape of every field the package already has
	// is kept, whatever the generator would write for it now. What the generator newly writes
	// can then take a shape the existing code does not have without changing the existing
	// code, see OptionalScalarPointers. It is never read from the config file.
	KeepsExistingShapes bool `yaml:"-"`

	// ExistingMethods is set by a generation that reads the package's existing code: the names
	// of the methods the package already has. A method that is not among them is new, and
	// only a new method gets what a generation adds to the code of an operation that the
	// existing code did not have (the notice that the schema deprecates it). It is nil when
	// the existing code was not read, and then every method counts as new. It is never read
	// from the config file.
	ExistingMethods map[string]bool `yaml:"-"`

	// KeptOperations is set by a regeneration that derives from the existing code: the
	// operations the package already has, as "mutation:<field>" or "endpoint:<name>", whose
	// types the schema does not have. Their code is kept as it is, and a failure to expand
	// their types is a warning, not an error. It is never read from the config file.
	KeptOperations []string `yaml:"-"`
}

// OptionalInputPointersEnabled reports whether nullable input-object fields of input
// types are generated as pointers. It is on unless the package turns it off.
func (c *PackageConfig) OptionalInputPointersEnabled() bool {
	return c == nil || c.OptionalInputPointers == nil || *c.OptionalInputPointers
}

// HasExistingMethod reports whether the package's existing code has a method of the name.
func (c *PackageConfig) HasExistingMethod(name string) bool {
	return c != nil && c.ExistingMethods[name]
}

// OptionalScalarPointersEnabled reports whether nullable scalar fields and lists of scalars
// of input types are generated as pointers. A package that sets optional_scalar_pointers
// decides for itself; otherwise it is on when the generation keeps the shape of the fields
// the package already has (KeepsExistingShapes), and off when it does not know that.
func (c *PackageConfig) OptionalScalarPointersEnabled() bool {
	if c == nil {
		return false
	}

	if c.OptionalScalarPointers != nil {
		return *c.OptionalScalarPointers
	}

	return c.KeepsExistingShapes
}

// GetFileName returns the stem for generated file names.
func (c *PackageConfig) GetFileName() string {
	if c.FileName != "" {
		return c.FileName
	}

	return c.Name
}

// GetGoPackageName returns the identifier for the generated `package` line.
func (c *PackageConfig) GetGoPackageName() string {
	if c.GoPackageName != "" {
		return c.GoPackageName
	}

	return strings.ToLower(c.Name)
}

// GetClientTypeName returns the receiver type for generated client methods.
func (c *PackageConfig) GetClientTypeName() string {
	if c.ClientTypeName != "" {
		return c.ClientTypeName
	}

	return c.DefaultClientTypeName()
}

// DefaultClientTypeName is the receiver type a template that predates client_type_name
// writes: its `title` of the package name.
func (c *PackageConfig) DefaultClientTypeName() string {
	//nolint:staticcheck // matches the template's sprig `title`, which keeps existing output unchanged
	return strings.Title(c.Name)
}

// HasGenerator reports whether the package uses the named generator.
func (c *PackageConfig) HasGenerator(name string) bool {
	for _, g := range c.Generators {
		if g == name {
			return true
		}
	}

	return false
}

// GeneratesClient reports whether the package has the nerdgraphclient generator, which
// makes the methods that call the API.
func (c *PackageConfig) GeneratesClient() bool {
	for _, g := range c.Generators {
		if g == "nerdgraphclient" {
			return true
		}
	}

	return false
}

// GetPreserveHandWritten reports whether hand-written declarations are kept, defaulting to true.
func (c *PackageConfig) GetPreserveHandWritten() bool {
	return c.PreserveHandWritten == nil || *c.PreserveHandWritten
}

// KeepsOperation reports whether key, "mutation:<field>" or "endpoint:<name>", is in KeptOperations.
func (c *PackageConfig) KeepsOperation(key string) bool {
	return slices.Contains(c.KeptOperations, key)
}

// GetDeriveFromExisting reports whether a regeneration derives its options from the existing code, defaulting to true.
func (c *PackageConfig) GetDeriveFromExisting() bool {
	return c.DeriveFromExisting == nil || *c.DeriveFromExisting
}

// Query is the information necessary to build a query method.  The Paths
// reference the the place in the hierarchy, while the names reference the
// objects within those paths to query.
type Query struct {
	// Path is the path of TypeNames in GraphQL that precede the objects being queried.
	Path []string `yaml:"path,omitempty"`
	// Names is a list of TypeName entries that will be found at the above Path.
	Endpoints []EndpointConfig `yaml:"endpoints,omitempty"`
}

type Command struct {
	Name              string        `yaml:"name,omitempty"`
	FileName          string        `yaml:"fileName,omitempty"`
	ShortDescription  string        `yaml:"shortDescription,omitempty"`
	LongDescription   string        `yaml:"longDescription,omitempty"`
	Example           string        `yaml:"example,omitempty"`
	InputType         string        `yaml:"inputType,omitempty"`
	ClientPackageName string        `yaml:"clientPackageName,omitempty"`
	ClientMethod      string        `yaml:"clientMethod,omitempty"`
	Flags             []CommandFlag `yaml:"flags,omitempty"`
	Subcommands       []Command     `yaml:"subcommands,omitempty"`
	GraphQLPath       []string      `yaml:"path,omitempty"`
}

type CommandFlag struct {
	Name         string `yaml:"name,omitempty"`
	Type         string `yaml:"type,omitempty"`
	DefaultValue string `yaml:"defaultValue"`
	Description  string `yaml:"description"`
	VariableName string `yaml:"variableName"`
	Required     bool   `yaml:"required"`
}

// GeneratorConfig is the information necessary to execute a generator.
type GeneratorConfig struct {
	// Name is the string that is used to reference a generator.
	Name string `yaml:"name,omitempty"`
	// TemplateDir is the path to the directory that contains all of the templates.
	TemplateDir string `yaml:"templateDir,omitempty"`
	// FileName is the target file that is to be generated.
	FileName string `yaml:"fileName,omitempty"`
	// TemplateName is the name of the template within the TemplateDir.
	TemplateName string `yaml:"templateName,omitempty"`
	// TemplateURL is a URL to a downloadable file to use as a Go template
	TemplateURL string `yaml:"templateURL,omitempty"`
}

// MutationConfig is the information about the GraphQL mutations.
type MutationConfig struct {
	// Name is the name of the GraphQL method.
	Name                  string            `yaml:"name"`
	MaxQueryFieldDepth    int               `yaml:"max_query_field_depth,omitempty"`
	ArgumentTypeOverrides map[string]string `yaml:"argument_type_overrides,omitempty"`
	ExcludeFields         []string          `yaml:"exclude_fields,omitempty"`
	// ExcludeArguments lists GraphQL argument names to leave out of the generated
	// method signature and query string, for optional arguments that must not be
	// sent when the caller has no value (e.g. entityManagementDelete's `version`).
	// A name that matches no argument of the mutation is an error.
	ExcludeArguments []string `yaml:"exclude_arguments,omitempty"`
	// RenameArguments maps a GraphQL argument name to the Go parameter name, for
	// arguments whose default name is unusable (Go keywords get a safe name
	// automatically, but a chosen name keeps existing call sites readable).
	RenameArguments map[string]string `yaml:"rename_arguments,omitempty"`
	// ArgumentGoTypes maps a GraphQL argument name to the Go type of its parameter,
	// e.g. {cursor: "*string"} so a caller can pass nil for "not set". An unknown
	// name is an error.
	ArgumentGoTypes map[string]string `yaml:"argument_go_types,omitempty"`
	// IncludeOptionalArguments makes the method take the mutation's optional
	// (nullable) arguments as pointers, or as the slice they are for a list, so a
	// caller can leave one unset. An unset argument is left out of the request's
	// variables, so the API applies its own default instead of receiving the
	// type's zero value. exclude_arguments still removes an argument and
	// argument_go_types still sets a parameter's type. It changes the parameter
	// types of an existing method, so use it on mutations a package is adding.
	IncludeOptionalArguments bool `yaml:"include_optional_arguments,omitempty"`
	// KeepExisting leaves the mutation out of generation. Its method and query
	// constant stay in the file as hand-written code, for a mutation that was
	// renamed or reshaped by hand.
	KeepExisting bool `yaml:"keep_existing,omitempty"`
	// UpdateExisting makes the method take the signature the schema gives it now, as
	// configured here, instead of the one the existing file's method has. Without it,
	// regenerating keeps the existing parameters: arguments the method lacks are left
	// out, and the Go types and names it uses are kept (see DeriveOperationOverlay).
	UpdateExisting bool `yaml:"update_existing,omitempty"`
	// AdditionalArgumentsMethod is for a mutation the package already has a method for,
	// when the schema has since gained arguments. The method stays exactly as it is, and
	// a second method, <Method>WithAdditionalArguments with its WithContext variant and
	// its own document, takes every argument of the schema (see AdditionalArgumentsSuffix).
	// An optional argument is a pointer, or a slice for a list, and is not sent when
	// unset, as with include_optional_arguments; exclude_arguments, rename_arguments and
	// argument_go_types set here apply to it too. A second method that generator output
	// (a file marked Code generated ... DO NOT EDIT) already declares is generated again
	// from the schema each run; one in a hand-written file is kept as it is and nothing
	// is generated for it. The key is ignored, with a warning, for a mutation the package
	// has no method for yet, or together with update_existing or keep_existing.
	AdditionalArgumentsMethod bool `yaml:"additional_arguments_method,omitempty"`
	// AdditionalMethod is set by a regeneration for the mutation fields that get the
	// method of AdditionalArgumentsMethod, with the settings the entry has before
	// anything derived from the existing code is laid under them. It is never read from
	// the config file.
	AdditionalMethod *AdditionalArgumentsMethod `yaml:"-"`
}

// AdditionalArgumentsSuffix is what a method with the additional arguments of an operation
// has after the name of the method the package already has, e.g.
// GetManagedAccountsWithAdditionalArguments next to GetManagedAccounts.
const AdditionalArgumentsSuffix = "WithAdditionalArguments"

// AdditionalArgumentsMethod is what generates the second method of a mutation that sets
// additional_arguments_method: the fields it is for and the argument settings the entry
// itself gave.
type AdditionalArgumentsMethod struct {
	// Fields are the names of the schema fields that get the method.
	Fields []string
	// Regenerated are the Fields whose method the package already declares in generator
	// output, which is generated again from the schema, so that it takes the arguments the
	// schema has gained since.
	Regenerated      []string
	ExcludeArguments []string
	RenameArguments  map[string]string
	ArgumentGoTypes  map[string]string
}

// MethodNames are the Go names of the endpoint's method and of its WithContext variant,
// as the generator names them.
func (e EndpointConfig) MethodNames() (method, ctxMethod string) {
	name := e.Name
	if name != "" {
		name = strings.ToUpper(name[:1]) + name[1:]
	}

	method = "Get" + name

	if e.MethodName != "" {
		method = e.MethodName
	}

	ctxMethod = method + "WithContext"
	if e.ContextMethodName != "" {
		ctxMethod = e.ContextMethodName
	}

	return method, ctxMethod
}

type EndpointConfig struct {
	Name               string `yaml:"name,omitempty"`
	MaxQueryFieldDepth int    `yaml:"max_query_field_depth,omitempty"`
	// IncludeArguments names optional arguments that are always sent, even at the zero
	// value of their type. The query declares every argument the method takes whether
	// or not it is listed; an optional one that is not listed is left out of the
	// request when it holds no value.
	IncludeArguments []string `yaml:"include_arguments,omitempty"`
	ExcludeFields    []string `yaml:"exclude_fields,omitempty"`
	// ExcludeArguments lists GraphQL argument names to leave out of the generated
	// method signature and query string, for optional arguments the caller never
	// sets (e.g. accountManagement's `isCanceled`). A name that is not an argument
	// of the endpoint is an error.
	ExcludeArguments []string `yaml:"exclude_arguments,omitempty"`
	// ArgumentGoTypes maps a GraphQL argument name to the Go type of its parameter,
	// e.g. {cursor: "*string"}. An unknown name is an error.
	ArgumentGoTypes map[string]string `yaml:"argument_go_types,omitempty"`
	// RenameArguments maps a GraphQL argument name to the Go parameter name. An unknown
	// name is an error.
	RenameArguments map[string]string `yaml:"rename_arguments,omitempty"`
	// UpdateExisting makes the method take the signature the schema gives it now, as
	// configured here, instead of the one the existing file's method has (see
	// MutationConfig.UpdateExisting).
	UpdateExisting bool `yaml:"update_existing,omitempty"`
	// AdditionalArgumentsMethod is for an endpoint the package already has a method for,
	// when the schema has since gained arguments: the method stays exactly as it is, and a
	// second endpoint, <Method>WithAdditionalArguments, takes every argument of the schema
	// as include_optional_arguments does (see MutationConfig.AdditionalArgumentsMethod).
	AdditionalArgumentsMethod bool `yaml:"additional_arguments_method,omitempty"`
	// IncludeOptionalArguments makes the method take each optional (nullable) argument
	// of the endpoint and of its path fields as a pointer, or as the slice it is for a
	// list, so a caller can leave it unset or send a zero value on purpose. An unset argument is
	// left out of the request's variables, so the API applies its own default (e.g.
	// `first: 10`) instead of receiving null. exclude_arguments still removes an
	// argument and argument_go_types still sets a parameter's type. It changes the
	// parameter types of an existing method, so use it on endpoints a package is
	// adding.
	IncludeOptionalArguments bool `yaml:"include_optional_arguments,omitempty"`
	// MethodName is the complete Go method name (e.g. "GetDestinationsAccount").
	// It defaults to "Get" plus the endpoint name. Set it on each of two endpoints
	// that share a name under different query paths.
	MethodName string `yaml:"method_name,omitempty"`
	// QueryConstName is the name of the constant that holds the query, read from the
	// existing code when it spells it other than "get" + MethodName + "Query". It is
	// never read from the config file.
	QueryConstName string `yaml:"-"`
	// ContextMethodName is the Go name of the variant that takes a context.Context,
	// for templates that generate one. It defaults to MethodName plus "WithContext".
	// Set it when an existing exported name puts the suffix elsewhere, e.g.
	// "GetDestinationsWithContextAccount" next to "GetDestinationsAccount".
	ContextMethodName string `yaml:"context_method_name,omitempty"`
	// IncludeImplementations narrows the interface this endpoint returns to the
	// named implementations, for this package only.
	IncludeImplementations []string `yaml:"include_implementations,omitempty"`
	// KeepExisting leaves the endpoint out of generation, so its methods and query
	// constant in the file stay as hand-written code. It is for endpoints renamed by
	// hand, such as two that share a name under different paths and would otherwise
	// fail as a duplicate method name. The types and the endpoint's response struct,
	// which the hand-written methods use, are still generated.
	KeepExisting bool `yaml:"keep_existing,omitempty"`
	// ArgumentTypeOverrides is accepted for existing configs and has no effect:
	// it has always been ignored on endpoints (only mutations use it). It stays a
	// known key so those configs keep loading under strict parsing.
	//
	// Deprecated: remove it from the config.
	ArgumentTypeOverrides []map[string]string `yaml:"argument_type_overrides,omitempty"`
}

// TypeConfig is the information about which types to render and any data specific to handling of the type.
type TypeConfig struct {
	// InterfaceMethods is a list of additional methods that are added to an interface definition. The methods are not
	// defined in the code, so must be implemented by the user.
	InterfaceMethods []string `yaml:"interface_methods,omitempty"`
	// Name of the type (required)
	Name string `yaml:"name"`
	// FieldTypeOverride is the Golang type to override whatever the default detected type would be for a given field.
	FieldTypeOverride string `yaml:"field_type_override,omitempty"`
	// CreateAs is used when creating a new scalar type to determine which Go type to use.
	CreateAs string `yaml:"create_as,omitempty"`
	// SkipTypeCreate skips creating the Go type, usually along with FieldTypeOverride.
	// A union with it is not generated at all, and its fields keep the type the
	// package has for it.
	SkipTypeCreate bool `yaml:"skip_type_create,omitempty"`
	// SkipFields allows the user to skip generating specific fields within a type.
	SkipFields []string `yaml:"skip_fields,omitempty"`
	// GenerateStructGetters enables the auto-generation of field getters for all fields on a struct.
	// i.e. if a struct has a field `name` then a function would be created called `GetName()`
	GenerateStructGetters bool `yaml:"generate_struct_getters,omitempty"`
	// Applies to all fields of the struct
	StructTags *StructTags `yaml:"struct_tags,omitempty"`
	// Fields holds per-field overrides, for when a whole-type setting such as
	// StructTags is too broad.
	Fields []FieldConfig `yaml:"fields,omitempty"`
	// IncludeImplementations narrows this interface or union type to the named
	// implementations, for this package only.
	IncludeImplementations []string `yaml:"include_implementations,omitempty"`
	// KeepExisting keeps the type's declaration in the existing file exactly as it
	// is, as if it were marked DO NOT REGENERATE, and so the declarations made for
	// it: its methods, an enum's <Name>Types variable, and an interface's
	// <Name>Interface type and Unmarshal<Name>Interface function. The type is still
	// expanded, so types that refer to it are generated as before, and anything the
	// file does not declare yet is generated normally.
	KeepExisting bool `yaml:"keep_existing,omitempty"`
}

// FieldConfig overrides how a single field of a generated struct is rendered.
// Unset options leave the default behaviour untouched.
type FieldConfig struct {
	// Name is the GraphQL field name (e.g. "enabled"), not the Go name.
	Name string `yaml:"name"`
	// Pointer makes the Go type a pointer when true. It is ignored for
	// interface-typed fields, which are handled by a generated UnmarshalJSON.
	Pointer *bool `yaml:"pointer,omitempty"`
	// OmitEmpty adds (true) or removes (false) `omitempty` on this field's tags.
	OmitEmpty *bool `yaml:"omitempty,omitempty"`
	// GoType replaces the whole Go type of the field, slice and pointer markers included.
	GoType string `yaml:"go_type,omitempty"`
	// GoName replaces the Go field name.
	GoName string `yaml:"go_name,omitempty"`
	// Alias is the name the field is selected under in the package's documents, as
	// "<alias>: <field>", and the name of its json tag, for a type whose implementations
	// declare the field with different types, which GraphQL does not accept without an alias
	// (e.g. managedEntityType selected as agentConfigurationManagedEntityType). Without it,
	// the alias is derived from the existing code, or chosen for a conflict in a document
	// the generation writes (see PackageConfig.FieldAlias).
	Alias string `yaml:"alias,omitempty"`
}

// GetFieldConfig returns the override for the named GraphQL field, or nil.
func (t *TypeConfig) GetFieldConfig(name string) *FieldConfig {
	if t == nil {
		return nil
	}

	for i := range t.Fields {
		if t.Fields[i].Name == name {
			return &t.Fields[i]
		}
	}

	return nil
}

// FieldAlias returns the alias the field of the GraphQL type is selected under and tagged
// with, or empty when it has none: the one a types entry's field sets, else the one a
// generation chose (AutoFieldAliases). A generation chooses none for a field of the type
// that the existing code has under its own name (ExistingFieldNames).
func (c *PackageConfig) FieldAlias(typeName, field string) string {
	if c == nil {
		return ""
	}

	for _, t := range c.Types {
		if t.Name != typeName {
			continue
		}

		if fc := t.GetFieldConfig(field); fc != nil && fc.Alias != "" {
			return fc.Alias
		}

		break
	}

	return c.AutoFieldAliases[typeName][field]
}

// KeepsFieldName reports whether the existing code decodes the field of the type under its
// own name, so that the generation does not choose an alias for it (see AutoFieldAliases).
func (c *PackageConfig) KeepsFieldName(typeName, field string) bool {
	if c == nil {
		return false
	}

	return c.ExistingFieldNames[typeName][field] || c.DecodedElsewhere(typeName)
}

// DecodedElsewhere reports whether a response of the GraphQL type is decoded into a struct
// that this package does not write: the generation knows the types it writes (OwnTypes) and
// the type is not one of them, as one that skip_type_create leaves to another package
// (entities.DashboardEntityOutline) is not. That struct was written for the plain field
// names, so a field of the type is never given an alias. Unknown when OwnTypes is not set.
func (c *PackageConfig) DecodedElsewhere(typeName string) bool {
	return c != nil && c.OwnTypes != nil && !c.OwnTypes[typeName]
}

type StructTags struct {
	// Set the type of struct tags - e.g. ["json"] or for multiple ["json", "yaml", etc...]
	// Note this will apply to ALL fields within the struct. Use with caution.
	Tags []string `yaml:"tags"`

	// Set to `false` to exclude `omitempty` from struct tags
	// Note this will apply to ALL fields within the struct. Use with caution.
	OmitEmpty *bool `yaml:"omitempty"`
}

const (
	DefaultCacheEnable     = false
	DefaultCacheSchemaFile = "schema.json"
	DefaultLogLevel        = "info"
	DefaultAuthHeader      = "Api-Key"
	DefaultAuthEnvVar      = "TUTONE_API_KEY"
)

// LoadConfig will load a config file at the specified path or error.
func LoadConfig(file string) (*Config, error) {
	if file == "" {
		return nil, errors.New("config file name required")
	}
	log.WithFields(log.Fields{
		"file": file,
	}).Debug("loading package definition")

	yamlFile, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}

	// Strict, so a misspelled or unsupported key fails loudly and names the key
	// instead of being dropped, which would silently change what is generated.
	var config Config
	err = yaml.UnmarshalStrict(yamlFile, &config)
	if err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", file, err)
	}
	log.Tracef("definition: %+v", config)

	warnIgnoredKeys(&config)

	return &config, nil
}

func (c *PackageConfig) GetDestinationPath() string {
	if c.Path != "" {
		return c.Path
	}

	return "./"
}

func (c *PackageConfig) GetTypeConfigByName(name string) *TypeConfig {
	for _, typeConfig := range c.Types {
		if typeConfig.Name == name {
			return &typeConfig
		}
	}

	return nil
}

// warnIgnoredKeys tells the user about settings that load but do nothing.
func warnIgnoredKeys(c *Config) {
	for _, p := range c.Packages {
		for _, name := range duplicateTypeNames(p.Types) {
			log.WithFields(log.Fields{
				"package": p.Name,
				"type":    name,
			}).Warn("type is configured more than once; only the first entry is used, so settings on later ones are ignored")
		}

		for _, q := range p.Queries {
			for _, e := range q.Endpoints {
				if len(e.ArgumentTypeOverrides) > 0 {
					log.WithFields(log.Fields{
						"package":  p.Name,
						"endpoint": e.Name,
					}).Warn("argument_type_overrides on an endpoint is ignored; only mutations use it. Remove it")
				}
			}
		}

		if names := updateExistingKept(p); len(names) > 0 {
			log.WithFields(log.Fields{
				"package": p.Name,
				"entries": names,
			}).Warn("update_existing has no effect together with keep_existing; the existing code is kept as it is")
		}

		if names := additionalArgumentsIgnored(p); len(names) > 0 {
			log.WithFields(log.Fields{
				"package": p.Name,
				"entries": names,
			}).Warn("additional_arguments_method has no effect together with update_existing or keep_existing; update_existing changes the existing method and keep_existing leaves it alone")
		}

		if names := keepExistingNames(p); len(names) > 0 && !p.GetPreserveHandWritten() {
			log.WithFields(log.Fields{
				"package": p.Name,
				"entries": names,
			}).Warn("keep_existing needs preserve_hand_written, which is false; the existing code is replaced, not kept")
		}

		if p.KeepRemovedFields && !p.GetPreserveHandWritten() {
			log.WithFields(log.Fields{
				"package": p.Name,
			}).Warn("keep_removed_fields needs preserve_hand_written, which is false; the existing code is replaced, not kept")
		}

		if p.AcceptTypeChanges && !(p.GetDeriveFromExisting() && p.GetPreserveHandWritten()) {
			log.WithFields(log.Fields{
				"package": p.Name,
			}).Warn("accept_type_changes needs derive_from_existing and preserve_hand_written; without them the package's types are generated from the schema anyway and nothing is reported as accepted")
		}
	}
}

// keepExistingNames returns the types, mutations and endpoints the package sets to keep_existing.
func keepExistingNames(p PackageConfig) []string {
	var names []string

	for _, t := range p.Types {
		if t.KeepExisting {
			names = append(names, t.Name)
		}
	}

	for _, m := range p.Mutations {
		if m.KeepExisting {
			names = append(names, m.Name)
		}
	}

	for _, q := range p.Queries {
		for _, e := range q.Endpoints {
			if e.KeepExisting {
				names = append(names, e.Name)
			}
		}
	}

	return names
}

// additionalArgumentsIgnored returns the mutations and endpoints that set additional_arguments_method
// together with update_existing or keep_existing, which win over it.
func additionalArgumentsIgnored(p PackageConfig) []string {
	var names []string

	for _, m := range p.Mutations {
		if m.AdditionalArgumentsMethod && (m.UpdateExisting || m.KeepExisting) {
			names = append(names, m.Name)
		}
	}

	for _, q := range p.Queries {
		for _, e := range q.Endpoints {
			if e.AdditionalArgumentsMethod && (e.UpdateExisting || e.KeepExisting) {
				names = append(names, e.Name)
			}
		}
	}

	return names
}

// updateExistingKept returns the mutations and endpoints that set both update_existing and keep_existing.
func updateExistingKept(p PackageConfig) []string {
	var names []string

	for _, m := range p.Mutations {
		if m.UpdateExisting && m.KeepExisting {
			names = append(names, m.Name)
		}
	}

	for _, q := range p.Queries {
		for _, e := range q.Endpoints {
			if e.UpdateExisting && e.KeepExisting {
				names = append(names, e.Name)
			}
		}
	}

	return names
}

// duplicateTypeNames returns the type names that appear in more than one entry.
// Lookups use the first entry, so settings on a later one are silently ignored.
func duplicateTypeNames(types []TypeConfig) []string {
	seen := map[string]bool{}
	reported := map[string]bool{}

	var dups []string

	for _, t := range types {
		if seen[t.Name] && !reported[t.Name] {
			dups = append(dups, t.Name)
			reported[t.Name] = true
		}

		seen[t.Name] = true
	}

	return dups
}

// EndpointRef locates an endpoint of a package config: Queries[Query].Endpoints[Endpoint].
type EndpointRef struct {
	Query    int
	Endpoint int
}

// EndpointNameAssignment is a method name given to an endpoint that had none.
type EndpointNameAssignment struct {
	Path       []string
	Endpoint   string
	MethodName string
}

// CloneQueries gives the package its own copy of Queries and of each query's
// endpoints, so a change to an endpoint does not reach the config it came from.
func (c *PackageConfig) CloneQueries() {
	out := make([]Query, len(c.Queries))

	for i, q := range c.Queries {
		out[i] = q
		out[i].Endpoints = slices.Clone(q.Endpoints)
	}

	c.Queries = out
}

// AdditionalArgumentsEndpoint is the endpoint that makes the second method of one that sets
// additional_arguments_method: the same field and the argument settings the entry gave, with
// every optional argument taken as include_optional_arguments does, under the name of the
// method plus AdditionalArgumentsSuffix. Its query constant and response type take their
// names from it.
func (e EndpointConfig) AdditionalArgumentsEndpoint() EndpointConfig {
	method, _ := e.MethodNames()

	return EndpointConfig{
		Name:                     e.Name,
		MaxQueryFieldDepth:       e.MaxQueryFieldDepth,
		ExcludeFields:            slices.Clone(e.ExcludeFields),
		ExcludeArguments:         slices.Clone(e.ExcludeArguments),
		ArgumentGoTypes:          maps.Clone(e.ArgumentGoTypes),
		RenameArguments:          maps.Clone(e.RenameArguments),
		IncludeImplementations:   slices.Clone(e.IncludeImplementations),
		IncludeOptionalArguments: true,
		MethodName:               method + AdditionalArgumentsSuffix,
	}
}

// generatesEndpoint reports whether the endpoint is one the generator writes a method for.
func (c *PackageConfig) generatesEndpoint(e EndpointConfig) bool {
	return !e.KeepExisting && !c.KeepsOperation("endpoint:"+e.Name)
}

// EndpointCollisions groups the endpoints that the generator would give the same method
// name: one endpoint name under several query paths, the case a method_name is for.
// An endpoint kept as it is takes no part. Each group lists its endpoints in config
// order, and the groups come in the order of their first endpoint.
func (c *PackageConfig) EndpointCollisions() [][]EndpointRef {
	byName := map[string][]EndpointRef{}

	var order []string

	for qi, q := range c.Queries {
		for ei, e := range q.Endpoints {
			if !c.generatesEndpoint(e) {
				continue
			}

			method, _ := e.MethodNames()
			if _, seen := byName[method]; !seen {
				order = append(order, method)
			}

			byName[method] = append(byName[method], EndpointRef{Query: qi, Endpoint: ei})
		}
	}

	var out [][]EndpointRef

	for _, name := range order {
		if len(byName[name]) > 1 {
			out = append(out, byName[name])
		}
	}

	return out
}

// AssignScopedMethodNames gives each endpoint that would share its method name with
// another one in the package, and that has no method_name, the name
// "Get" + the endpoint name capitalised + the scope of its path capitalised, such as
// GetChannelsOrganization for channels under actor.organization.aiNotifications.
//
// The scope is made of the path elements, in order, at the positions where the paths of
// the colliding endpoints differ: for [actor account aiNotifications] and
// [actor organization aiNotifications] that is the second element, Account and
// Organization. An endpoint with a method_name, explicit or derived from the existing
// code, keeps it. Endpoints whose paths do not differ are left alone, and the duplicate
// stays the error it is. It changes the package's own copy of Queries, never the config it came from,
// and returns what it set.
func (c *PackageConfig) AssignScopedMethodNames() []EndpointNameAssignment {
	var out []EndpointNameAssignment

	collisions := c.EndpointCollisions()
	if len(collisions) == 0 {
		return nil
	}

	c.CloneQueries()

	for _, group := range collisions {
		differing := differingPositions(c, group)
		if len(differing) == 0 {
			continue
		}

		for _, ref := range group {
			e := &c.Queries[ref.Query].Endpoints[ref.Endpoint]
			if e.MethodName != "" {
				continue
			}

			var scope strings.Builder

			for _, i := range differing {
				if i < len(c.Queries[ref.Query].Path) {
					scope.WriteString(upperFirst(c.Queries[ref.Query].Path[i]))
				}
			}

			e.MethodName, _ = e.MethodNames()
			e.MethodName += scope.String()

			out = append(out, EndpointNameAssignment{Path: slices.Clone(c.Queries[ref.Query].Path), Endpoint: e.Name, MethodName: e.MethodName})
		}
	}

	return out
}

// differingPositions are the positions at which the paths of the group are not all the same.
func differingPositions(c *PackageConfig, group []EndpointRef) []int {
	longest := 0

	for _, ref := range group {
		longest = max(longest, len(c.Queries[ref.Query].Path))
	}

	var out []int

	for i := range longest {
		seen := map[string]bool{}

		for _, ref := range group {
			p := c.Queries[ref.Query].Path

			el := ""
			if i < len(p) {
				el = p[i]
			}

			seen[el] = true
		}

		if len(seen) > 1 {
			out = append(out, i)
		}
	}

	return out
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}
