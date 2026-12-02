//go:build unit
// +build unit

package schema

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/newrelic/tutone/internal/config"
)

func unionTestSchema() *Schema {
	scalar := func(name string) TypeRef { return TypeRef{Kind: KindScalar, Name: name} }
	obj := func(name string) TypeRef { return TypeRef{Kind: KindObject, Name: name} }
	union := func(name string) TypeRef { return TypeRef{Kind: KindUnion, Name: name} }
	nonNullListOf := func(r TypeRef) TypeRef {
		list := TypeRef{Kind: KindList, OfType: &r}
		return TypeRef{Kind: KindNonNull, OfType: &list}
	}

	return &Schema{Types: []*Type{
		{Name: "Catalog", Kind: KindObject, Fields: []Field{
			{Name: "result", Type: union("SearchResult")},
			{Name: "results", Type: nonNullListOf(union("SearchResult"))},
			{Name: "name", Type: scalar("String")},
		}},
		{
			Name: "SearchResult", Kind: KindUnion,
			PossibleTypes: []TypeRef{obj("Template"), obj("Quickstart"), obj("Needy")},
		},
		{Name: "Template", Kind: KindObject, Fields: []Field{
			{Name: "id", Type: scalar("ID")},
			{Name: "owner", Type: obj("Owner")},
		}},
		{Name: "Quickstart", Kind: KindObject, Fields: []Field{
			{Name: "id", Type: scalar("ID")},
			{Name: "title", Type: scalar("String")},
		}},
		// Every field of Needy takes a required argument, so none can be selected.
		{Name: "Needy", Kind: KindObject, Fields: []Field{
			{Name: "page", Type: scalar("String"), Args: []Field{
				{Name: "number", Type: TypeRef{Kind: KindNonNull, OfType: &TypeRef{Kind: KindScalar, Name: "Int"}}},
			}},
		}},
		{Name: "Owner", Kind: KindObject, Fields: []Field{{Name: "email", Type: scalar("String")}}},
		{Name: "String", Kind: KindScalar},
		{Name: "ID", Kind: KindScalar},
		{Name: "Int", Kind: KindScalar},
	}}
}

func TestTypeRef_IsUnion(t *testing.T) {
	t.Parallel()

	wrapped := func(kind Kind, inner TypeRef) TypeRef { return TypeRef{Kind: kind, OfType: &inner} }

	cases := map[string]struct {
		ref  TypeRef
		want bool
	}{
		"union":                   {TypeRef{Kind: KindUnion, Name: "U"}, true},
		"non-null list of union":  {wrapped(KindNonNull, wrapped(KindList, TypeRef{Kind: KindUnion, Name: "U"})), true},
		"interface":               {TypeRef{Kind: KindInterface, Name: "I"}, false},
		"object":                  {TypeRef{Kind: KindObject, Name: "O"}, false},
		"list of scalar":          {wrapped(KindList, TypeRef{Kind: KindScalar, Name: "String"}), false},
		"non-null list of object": {wrapped(KindNonNull, wrapped(KindList, TypeRef{Kind: KindObject, Name: "O"})), false},
	}

	for name, tc := range cases {
		tc := tc

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.ref.IsUnion())
		})
	}
}

func TestType_GetQueryStringFields_Union(t *testing.T) {
	t.Parallel()

	s := unionTestSchema()
	catalog, err := s.LookupTypeByName("Catalog")
	require.NoError(t, err)

	got := catalog.GetQueryStringFields(s, 0, 3, false, nil)

	// A union has no fields of its own: the selection is __typename and one inline
	// fragment per member, in the order the schema lists them, each asking for
	// __typename too. Needy has nothing to select, which leaves its fragment's
	// second line blank.
	fragments := []string{
		"\t... on Template {",
		"\t\t__typename",
		"\t\tid",
		"\t\towner {",
		"\t\t\temail",
		"\t\t}",
		"\t}",
		"\t... on Quickstart {",
		"\t\t__typename",
		"\t\tid",
		"\t\ttitle",
		"\t}",
		"\t... on Needy {",
		"\t\t__typename",
		"\t\t",
		"\t}",
	}

	selection := func(name string) []string {
		return append(append([]string{name + " {", "\t__typename"}, fragments...), "}")
	}

	want := strings.Join(append(append([]string{"name"}, selection("result")...), selection("results")...), "\n")
	assert.Equal(t, want, got)
}

func TestType_GetQueryStringFields_UnionBeyondMaxDepthIsLeftOut(t *testing.T) {
	t.Parallel()

	s := unionTestSchema()
	catalog, err := s.LookupTypeByName("Catalog")
	require.NoError(t, err)

	assert.Equal(t, "name", catalog.GetQueryStringFields(s, 0, 0, false, nil))
}

func TestType_GetQueryStringFields_UnionMemberMissingFromTheSchemaIsSkipped(t *testing.T) {
	t.Parallel()

	s := unionTestSchema()
	union, err := s.LookupTypeByName("SearchResult")
	require.NoError(t, err)

	union.PossibleTypes = append(union.PossibleTypes, TypeRef{Kind: KindObject, Name: "Missing"})

	catalog, err := s.LookupTypeByName("Catalog")
	require.NoError(t, err)

	got := catalog.GetQueryStringFields(s, 0, 3, false, nil)
	assert.NotContains(t, got, "Missing")
	assert.Contains(t, got, "... on Quickstart {")
}

func expandedNames(t *testing.T, s *Schema, pkg *config.PackageConfig) []string {
	t.Helper()

	expanded, err := ExpandTypes(s, pkg)
	require.NoError(t, err)

	var names []string
	for _, e := range *expanded {
		names = append(names, e.Name)
	}

	return names
}

func TestExpandTypes_UnionExpandsItsMembers(t *testing.T) {
	t.Parallel()

	s := unionTestSchema()
	s.MutationType = &Type{Name: "RootMutationType", Kind: KindObject}

	names := expandedNames(t, s, &config.PackageConfig{Types: []config.TypeConfig{{Name: "SearchResult"}}})

	assert.ElementsMatch(t, []string{"SearchResult", "Template", "Quickstart", "Needy", "Owner", "String", "ID", "Int"}, names)
}

func TestExpandTypes_SkippedUnionExpandsNothing(t *testing.T) {
	t.Parallel()

	s := unionTestSchema()
	s.MutationType = &Type{Name: "RootMutationType", Kind: KindObject}

	names := expandedNames(t, s, &config.PackageConfig{Types: []config.TypeConfig{{Name: "SearchResult", SkipTypeCreate: true}}})

	assert.Empty(t, names)
}

func TestExpandTypes_UnionReachedThroughAField(t *testing.T) {
	t.Parallel()

	s := unionTestSchema()
	s.MutationType = &Type{Name: "RootMutationType", Kind: KindObject}

	names := expandedNames(t, s, &config.PackageConfig{Types: []config.TypeConfig{{Name: "Catalog"}}})

	assert.Contains(t, names, "SearchResult")
	assert.Contains(t, names, "Quickstart")
}

// conflictSchema has an interface whose implementations declare the same fields with
// different types: kind is nullable in the first and non-null in the second, code is a
// string in both, size is a list in the third.
func conflictSchema() *Schema {
	scalar := func(name string) TypeRef { return TypeRef{Kind: KindScalar, Name: name} }
	obj := func(name string) TypeRef { return TypeRef{Kind: KindObject, Name: name} }
	nonNull := func(r TypeRef) TypeRef { return TypeRef{Kind: KindNonNull, OfType: &r} }
	listOf := func(r TypeRef) TypeRef { return TypeRef{Kind: KindList, OfType: &r} }

	return &Schema{Types: []*Type{
		{Name: "RootQueryType", Kind: KindObject, Fields: []Field{{Name: "shop", Type: obj("Shop")}}},
		{Name: "Shop", Kind: KindObject, Fields: []Field{{Name: "item", Type: TypeRef{Kind: KindInterface, Name: "ShopItem"}}}},
		{
			Name: "ShopItem", Kind: KindInterface,
			Fields:        []Field{{Name: "id", Type: scalar("ID")}},
			PossibleTypes: []TypeRef{obj("ShopAlphaItem"), obj("ShopBetaGadgetItem"), obj("ShopGammaItem")},
		},
		{Name: "ShopAlphaItem", Kind: KindObject, Fields: []Field{
			{Name: "id", Type: scalar("ID")},
			{Name: "kind", Type: scalar("Kind")},
			{Name: "code", Type: scalar("String")},
		}},
		{Name: "ShopBetaGadgetItem", Kind: KindObject, Fields: []Field{
			{Name: "id", Type: scalar("ID")},
			{Name: "kind", Type: nonNull(scalar("Kind"))},
			{Name: "code", Type: scalar("String")},
		}},
		{Name: "ShopGammaItem", Kind: KindObject, Fields: []Field{
			{Name: "id", Type: scalar("ID")},
			{Name: "kind", Type: scalar("Kind")},
			{Name: "size", Type: listOf(scalar("Int"))},
		}},
		{Name: "Kind", Kind: KindENUM},
		{Name: "ID", Kind: KindScalar},
		{Name: "String", Kind: KindScalar},
		{Name: "Int", Kind: KindScalar},
	}}
}

func conflictPackage() *config.PackageConfig {
	return &config.PackageConfig{Queries: []config.Query{{
		Path:      []string{"shop"},
		Endpoints: []config.EndpointConfig{{Name: "item", MaxQueryFieldDepth: 2}},
	}}}
}

type testAliaser struct {
	aliases map[string]map[string]string
	plain   map[string]map[string]bool
}

func (a testAliaser) FieldAlias(typeName, field string) string { return a.aliases[typeName][field] }

func (a testAliaser) KeepsFieldName(typeName, field string) bool { return a.plain[typeName][field] }

func TestDetectFieldConflicts(t *testing.T) {
	t.Parallel()

	s := conflictSchema()

	got := s.DetectFieldConflicts(conflictPackage())

	// The last implementation to select a field sets its type. The second's kind differs in its
	// nullability, which GraphQL treats as another type, and takes the alias: its name without the
	// namespace it shares with the interface (Shop) and the field. code is the same everywhere,
	// size is only in one.
	assert.Equal(t, map[string]map[string]string{
		"ShopBetaGadgetItem": {"kind": "betaGadgetItemKind"},
	}, got)
}

func TestDetectFieldConflicts_TheLastImplementationKeepsTheName(t *testing.T) {
	t.Parallel()

	s := conflictSchema()

	for _, typ := range s.Types {
		if typ.Name == "ShopItem" {
			typ.PossibleTypes = typ.PossibleTypes[:2]
		}
	}

	// kind is nullable in ShopAlphaItem, which comes first, and non-null in ShopBetaGadgetItem.
	assert.Equal(t, map[string]map[string]string{
		"ShopAlphaItem": {"kind": "alphaItemKind"},
	}, s.DetectFieldConflicts(conflictPackage()))
}

func TestDetectFieldConflicts_NothingToFindWithoutAnEndpoint(t *testing.T) {
	t.Parallel()

	s := conflictSchema()

	assert.Empty(t, s.DetectFieldConflicts(&config.PackageConfig{}))
	assert.Nil(t, s.conflicts, "the collector is off again")
}

func TestType_GetQueryStringFields_Aliases(t *testing.T) {
	t.Parallel()

	s := conflictSchema()
	item, err := s.LookupTypeByName("ShopItem")
	require.NoError(t, err)

	// A configured alias is written as "<alias>: <field>" in the fragment of its type only.
	s.Aliases = testAliaser{aliases: map[string]map[string]string{"ShopBetaGadgetItem": {"kind": "betaKind"}}}

	got := item.GetQueryStringFields(s, 0, 2, false, nil)

	assert.Contains(t, got, "... on ShopBetaGadgetItem {\n\t__typename\n\tcode\n\tbetaKind: kind\n}")
	assert.Contains(t, got, "... on ShopAlphaItem {\n\t__typename\n\tcode\n\tkind\n}")
	assert.Contains(t, got, "... on ShopGammaItem {\n\t__typename\n\tkind\n", "the others keep the field as it is")

	// An aliased field is not in conflict any more.
	assert.Empty(t, s.DetectFieldConflicts(conflictPackage()))
}

func TestDetectFieldConflicts_FieldsThatKeepTheirNameAreNotAliased(t *testing.T) {
	t.Parallel()

	s := conflictSchema()
	pkg := conflictPackage()
	pkg.ExistingFieldNames = map[string]map[string]bool{"ShopBetaGadgetItem": {"kind": true}}

	s.Aliases = pkg

	// The existing code decodes the second implementation's kind under its own name, so the
	// implementation that is new takes the alias.
	got := s.DetectFieldConflicts(pkg)

	assert.Equal(t, map[string]map[string]string{"ShopAlphaItem": {"kind": "alphaItemKind"}, "ShopGammaItem": {"kind": "gammaItemKind"}}, got)
}

func TestTrimNamespace(t *testing.T) {
	t.Parallel()

	typ := func(name string, possible ...string) *Type {
		x := &Type{Name: name}
		for _, p := range possible {
			x.PossibleTypes = append(x.PossibleTypes, TypeRef{Name: p})
		}

		return x
	}

	assert.Equal(t, "AgentConfiguration", trimNamespace(typ("EntityManagementEntity"), typ("EntityManagementAgentConfigurationEntity")))
	assert.Equal(t, "Fleet", trimNamespace(typ("EntityManagementEntity"), typ("EntityManagementFleetEntity")))
	assert.Equal(t, "AssignErrorGroupError", trimNamespace(typ("ErrorsInboxResponseError"), typ("ErrorsInboxAssignErrorGroupError")))
	// A union named for what it holds shares nothing with its members but their own prefix.
	assert.Equal(t, "Template", trimNamespace(typ("SearchResult", "CatalogTemplate", "CatalogQuickstart"), typ("CatalogTemplate")))
	// Nothing left of the name: it stays whole.
	assert.Equal(t, "Entity", trimNamespace(typ("Entity"), typ("Entity")))
}

func TestConflictAlias_FallsBackToTheWholeNameWhenItCollides(t *testing.T) {
	t.Parallel()

	parent := &Type{Name: "ShopItem"}
	impl := &Type{Name: "ShopBetaItem", Fields: []Field{{Name: "betaItemKind"}, {Name: "kind"}}}

	assert.Equal(t, "shopBetaItemKind", conflictAlias(parent, impl, "kind"))
}
