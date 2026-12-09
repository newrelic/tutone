package lang

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/newrelic/tutone/internal/config"
	"github.com/newrelic/tutone/internal/schema"
)

func TestGetStructField_OptionalScalarPointers(t *testing.T) {
	t.Parallel()

	scalar := func(name string) schema.TypeRef { return leafOf(schema.KindScalar, name) }
	nonNull := func(r schema.TypeRef) schema.TypeRef { return wrapped(schema.KindNonNull, r) }
	listOf := func(r schema.TypeRef) schema.TypeRef { return wrapped(schema.KindList, r) }

	input := &schema.Type{Name: "WidgetInput", Kind: schema.KindInputObject}
	output := &schema.Type{Name: "Widget", Kind: schema.KindObject}

	// A generation that keeps the shape of the fields the package has.
	on := &config.PackageConfig{KeepsExistingShapes: true}
	explicitOn, explicitOff := true, false
	off := &config.PackageConfig{KeepsExistingShapes: true, OptionalScalarPointers: &explicitOff}
	unknown := &config.PackageConfig{}
	explicit := &config.PackageConfig{OptionalScalarPointers: &explicitOn}
	typed := &config.PackageConfig{KeepsExistingShapes: true, Types: []config.TypeConfig{
		{Name: "Seconds", CreateAs: "float64"},
		{Name: "Label", CreateAs: "string"},
		{Name: "Clock", FieldTypeOverride: "nrtime.Seconds", SkipTypeCreate: true},
		{Name: "Bytes", FieldTypeOverride: "int64", SkipTypeCreate: true},
	}}
	fieldCfg := func(fc config.FieldConfig) *config.PackageConfig {
		return &config.PackageConfig{Types: []config.TypeConfig{{Name: "WidgetInput", Fields: []config.FieldConfig{fc}}}}
	}
	pointerFalse := false

	cases := map[string]struct {
		field    schema.Field
		pkg      *config.PackageConfig
		parent   *schema.Type
		wantType string
		wantTag  string
	}{
		"nullable boolean is a pointer": {
			schema.Field{Name: "active", Type: scalar("Boolean")}, on, input, "*bool", `json:"active,omitempty"`},
		"nullable int is a pointer": {
			schema.Field{Name: "height", Type: scalar("Int")}, on, input, "*int", `json:"height,omitempty"`},
		"nullable float is a pointer": {
			schema.Field{Name: "ttl", Type: scalar("Float")}, on, input, "*float64", `json:"ttl,omitempty"`},
		"custom scalar created as a number is a pointer": {
			schema.Field{Name: "timeout", Type: scalar("Seconds")}, typed, input, "*Seconds", `json:"timeout,omitempty"`},
		"custom scalar overridden with a builtin number is a pointer": {
			schema.Field{Name: "size", Type: scalar("Bytes")}, typed, input, "*int64", `json:"size,omitempty"`},
		"nullable list of strings is a pointer to the slice": {
			schema.Field{Name: "types", Type: listOf(scalar("String"))}, on, input, "*[]string", `json:"types,omitempty"`},
		"nullable list of ints is a pointer to the slice": {
			schema.Field{Name: "sizes", Type: listOf(scalar("Int"))}, on, input, "*[]int", `json:"sizes,omitempty"`},
		"nullable list of custom numbers is a pointer to the slice": {
			schema.Field{Name: "waits", Type: listOf(scalar("Seconds"))}, typed, input, "*[]Seconds", `json:"waits,omitempty"`},

		"required boolean stays a value": {
			schema.Field{Name: "active", Type: nonNull(scalar("Boolean"))}, on, input, "bool", `json:"active"`},
		"required list stays a slice": {
			schema.Field{Name: "types", Type: nonNull(listOf(scalar("String")))}, on, input, "[]string", `json:"types"`},
		"nullable list of non-null items has no omitempty, so it stays a slice": {
			schema.Field{Name: "types", Type: listOf(nonNull(scalar("String")))}, on, input, "[]string", `json:"types"`},
		"nullable string stays a value": {
			schema.Field{Name: "title", Type: scalar("String")}, on, input, "string", `json:"title,omitempty"`},
		"nullable ID stays a value": {
			schema.Field{Name: "parentId", Type: scalar("ID")}, on, input, "int", `json:"parentId,omitempty"`},
		"custom scalar created as a string stays a value": {
			schema.Field{Name: "label", Type: scalar("Label")}, typed, input, "Label", `json:"label,omitempty"`},
		"custom scalar that is not created stays a value": {
			schema.Field{Name: "when", Type: scalar("DateTime")}, typed, input, "DateTime", `json:"when,omitempty"`},
		"custom scalar from another package stays a value": {
			schema.Field{Name: "clock", Type: scalar("Clock")}, typed, input, "nrtime.Seconds", `json:"clock,omitempty"`},
		"enum stays a value": {
			schema.Field{Name: "state", Type: leafOf(schema.KindENUM, "State")}, on, input, "State", `json:"state,omitempty"`},
		"list of enums stays a slice": {
			schema.Field{Name: "states", Type: listOf(leafOf(schema.KindENUM, "State"))}, on, input, "[]State", `json:"states,omitempty"`},
		"list of input objects is the existing rule's": {
			schema.Field{Name: "links", Type: listOf(leafOf(schema.KindInputObject, "WidgetLinkInput"))}, on, input, "[]WidgetLinkInput", `json:"links,omitempty"`},
		"field of an output type is not touched": {
			schema.Field{Name: "active", Type: scalar("Boolean")}, on, output, "bool", `json:"active,omitempty"`},

		"option off changes nothing": {
			schema.Field{Name: "active", Type: scalar("Boolean")}, off, input, "bool", `json:"active,omitempty"`},
		"without the existing shapes being kept nothing changes by default": {
			schema.Field{Name: "active", Type: scalar("Boolean")}, unknown, input, "bool", `json:"active,omitempty"`},
		"option on is honoured whatever is kept": {
			schema.Field{Name: "active", Type: scalar("Boolean")}, explicit, input, "*bool", `json:"active,omitempty"`},
		"field pointer false wins": {
			schema.Field{Name: "active", Type: scalar("Boolean")}, fieldCfg(config.FieldConfig{Name: "active", Pointer: &pointerFalse}), input, "bool", `json:"active,omitempty"`},
		"field go_type wins": {
			schema.Field{Name: "active", Type: scalar("Boolean")}, fieldCfg(config.FieldConfig{Name: "active", GoType: "int"}), input, "int", `json:"active,omitempty"`},
		"field omitempty false keeps a value": {
			schema.Field{Name: "active", Type: scalar("Boolean")}, fieldCfg(config.FieldConfig{Name: "active", OmitEmpty: &pointerFalse}), input, "bool", `json:"active"`},
	}

	for name, tc := range cases {
		tc := tc

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := getStructField(tc.field, tc.pkg, tc.parent)

			assert.Equal(t, tc.wantType, got.Type)
			assert.Contains(t, got.Tags, tc.wantTag)
		})
	}
}

func TestGetStructField_OptionalScalarPointer_FieldPointerTrueIsNotDoubled(t *testing.T) {
	t.Parallel()

	yes := true
	pkg := &config.PackageConfig{KeepsExistingShapes: true, Types: []config.TypeConfig{{Name: "WidgetInput", Fields: []config.FieldConfig{{Name: "active", Pointer: &yes}}}}}
	input := &schema.Type{Name: "WidgetInput", Kind: schema.KindInputObject}

	got := getStructField(schema.Field{Name: "active", Type: leafOf(schema.KindScalar, "Boolean")}, pkg, input)

	assert.Equal(t, "*bool", got.Type)
}

// A field the package already has keeps its shape: the existing value-typed input field is
// recorded by the derivation as a go_type, which wins over the pointer.
func TestGetStructField_OptionalScalarPointer_DerivedShapeWins(t *testing.T) {
	t.Parallel()

	pkg := &config.PackageConfig{KeepsExistingShapes: true, Types: []config.TypeConfig{{Name: "WidgetInput", Fields: []config.FieldConfig{{Name: "active", GoType: "bool"}}}}}
	input := &schema.Type{Name: "WidgetInput", Kind: schema.KindInputObject}

	got := getStructField(schema.Field{Name: "active", Type: leafOf(schema.KindScalar, "Boolean")}, pkg, input)

	assert.Equal(t, "bool", got.Type)
	assert.Contains(t, got.Tags, `json:"active,omitempty"`)
}

func deprecatedSchema() *schema.Schema {
	return &schema.Schema{
		MutationType: &schema.Type{Name: "RootMutationType", Kind: schema.KindObject, Fields: []schema.Field{
			{Name: "thingOld", Description: "Does the old thing.", IsDeprecated: true, DeprecationReason: "Use thingNew.\nIt replaces this.", Type: leafOf(schema.KindObject, "Thing")},
			{Name: "thingBare", IsDeprecated: true, Type: leafOf(schema.KindObject, "Thing")},
			{Name: "thingKept", Description: "Already in the package.", IsDeprecated: true, DeprecationReason: "Gone soon.", Type: leafOf(schema.KindObject, "Thing")},
			{Name: "thingNew", Description: "Does the new thing.", Type: leafOf(schema.KindObject, "Thing")},
		}},
		Types: []*schema.Type{
			{Name: "Thing", Kind: schema.KindObject, Fields: []schema.Field{{Name: "id", Type: leafOf(schema.KindScalar, "String")}}},
			{Name: "String", Kind: schema.KindScalar},
		},
	}
}

func TestGenerateGoMethodMutations_DeprecatedOperation(t *testing.T) {
	t.Parallel()

	pkg := &config.PackageConfig{
		Name:            "things",
		ExistingMethods: map[string]bool{"ThingKept": true},
		Mutations:       []config.MutationConfig{{Name: "thing.*", MaxQueryFieldDepth: 1}},
	}

	methods, err := GenerateGoMethodMutationsForPackage(deprecatedSchema(), &config.GeneratorConfig{}, pkg)
	require.NoError(t, err)

	byName := map[string]GoMethod{}
	for _, m := range *methods {
		byName[m.Name] = m
	}

	assert.Equal(t, "// Does the old thing.\n//\n// Deprecated: Use thingNew. It replaces this.", byName["ThingOld"].Description)
	assert.Equal(t, "// Deprecated: this operation is marked as deprecated in the NerdGraph schema.", byName["ThingBare"].Description)
	assert.Equal(t, "// Already in the package.", byName["ThingKept"].Description, "a method the package has is not touched")
	assert.Equal(t, "// Does the new thing.", byName["ThingNew"].Description, "an operation that is not deprecated is not touched")
}

func TestGenerateGoMethodMutations_DeprecatedWithoutKnowingTheExistingCode(t *testing.T) {
	t.Parallel()

	pkg := &config.PackageConfig{Name: "things", Mutations: []config.MutationConfig{{Name: "thingKept", MaxQueryFieldDepth: 1}}}

	methods, err := GenerateGoMethodMutationsForPackage(deprecatedSchema(), &config.GeneratorConfig{}, pkg)
	require.NoError(t, err)
	require.Len(t, *methods, 1)

	assert.Contains(t, (*methods)[0].Description, "// Deprecated: Gone soon.")
}

func TestWithDeprecation_OnlyWhenTheSchemaDeprecatesIt(t *testing.T) {
	t.Parallel()

	pkg := &config.PackageConfig{}

	assert.Equal(t, "// d", withDeprecation("// d", schema.Field{}, "M", pkg))
	assert.Equal(t, "", withDeprecation("", schema.Field{DeprecationReason: "ignored when not flagged"}, "M", pkg))
	assert.Equal(t, "// Deprecated: why", withDeprecation("", schema.Field{IsDeprecated: true, DeprecationReason: " why "}, "M", pkg))
}

func TestGenerateGoMethodQueries_DeprecatedEndpoint(t *testing.T) {
	t.Parallel()

	obj := func(name string) schema.TypeRef { return schema.TypeRef{Kind: schema.KindObject, Name: name} }
	scalar := func(n string) schema.TypeRef { return schema.TypeRef{Kind: schema.KindScalar, Name: n} }

	s := &schema.Schema{
		MutationType: &schema.Type{Name: "RootMutationType", Kind: schema.KindObject},
		Types: []*schema.Type{
			{Name: "RootQueryType", Kind: schema.KindObject, Fields: []schema.Field{{Name: "actor", Type: obj("Actor")}}},
			{Name: "Actor", Kind: schema.KindObject, Fields: []schema.Field{
				{Name: "things", Description: "Lists things.", IsDeprecated: true, DeprecationReason: "Use items.", Type: scalar("String")},
				{Name: "items", Description: "Lists items.", IsDeprecated: true, DeprecationReason: "Use stuff.", Type: scalar("String")},
				{Name: "stuff", Description: "Lists stuff.", Type: scalar("String")},
			}},
			{Name: "String", Kind: schema.KindScalar},
		},
	}

	pkg := &config.PackageConfig{
		Name:            "things",
		ExistingMethods: map[string]bool{"GetItems": true},
		Queries: []config.Query{{Path: []string{"actor"}, Endpoints: []config.EndpointConfig{
			{Name: "things"}, {Name: "items"}, {Name: "stuff"},
		}}},
	}

	queries, err := GenerateGoMethodQueriesForPackage(s, &config.GeneratorConfig{}, pkg)
	require.NoError(t, err)

	byName := map[string]GoMethod{}
	for _, m := range *queries {
		byName[m.Name] = m
	}

	assert.Equal(t, "// Lists things.\n//\n// Deprecated: Use items.", byName["Things"].Description)
	assert.Equal(t, "// Lists items.", byName["Items"].Description, "the package has GetItems, so its comment is left as it is")
	assert.Equal(t, "// Lists stuff.", byName["Stuff"].Description)
}
