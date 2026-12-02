package codegen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/newrelic/tutone/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func boolPtr(b bool) *bool { return &b }

func derive(t *testing.T, existing, generated string) *TypeOverlay {
	t.Helper()

	o, err := DeriveTypeOverlay([]byte("package p\n"+existing), []byte("package p\n"+generated))
	require.NoError(t, err)

	return o
}

func fieldOf(t *testing.T, o *TypeOverlay, typeName, json string) config.FieldConfig {
	t.Helper()

	for _, tc := range o.Types {
		if tc.Name == typeName {
			for _, f := range tc.Fields {
				if f.Name == json {
					return f
				}
			}
		}
	}

	t.Fatalf("no field option for %s.%s in %+v", typeName, json, o.Types)

	return config.FieldConfig{}
}

func TestDeriveTypeOverlay_Identical(t *testing.T) {
	src := "type A struct {\n\tX string `json:\"x,omitempty\"`\n}\n"
	o := derive(t, src, src)

	assert.Empty(t, o.Types)
	assert.False(t, o.KeepRemovedFields)
	assert.Empty(t, o.Skipped)
}

func TestDeriveTypeOverlay_PointerAddedIsPointerTrue(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tOn *bool `json:\"on,omitempty\"`\n\tIDs *[]string `json:\"ids,omitempty\"`\n}\n",
		"type A struct {\n\tOn bool `json:\"on,omitempty\"`\n\tIDs []string `json:\"ids,omitempty\"`\n}\n")

	assert.Equal(t, config.FieldConfig{Name: "on", Pointer: boolPtr(true)}, fieldOf(t, o, "A", "on"))
	assert.Equal(t, config.FieldConfig{Name: "ids", Pointer: boolPtr(true)}, fieldOf(t, o, "A", "ids"))
}

func TestDeriveTypeOverlay_PointerRemovedIsGoType(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tB B `json:\"b,omitempty\"`\n}\n",
		"type A struct {\n\tB *B `json:\"b,omitempty\"`\n}\n")

	assert.Equal(t, config.FieldConfig{Name: "b", GoType: "B"}, fieldOf(t, o, "A", "b"))
}

func TestDeriveTypeOverlay_PointerInsideSliceIsGoType(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tV *[]B `json:\"v,omitempty\"`\n}\n",
		"type A struct {\n\tV []*B `json:\"v,omitempty\"`\n}\n")

	assert.Equal(t, config.FieldConfig{Name: "v", GoType: "*[]B"}, fieldOf(t, o, "A", "v"))
}

func TestDeriveTypeOverlay_OmitEmpty(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tOff string `json:\"off\" yaml:\"off\"`\n\tOn string `json:\"on,omitempty\"`\n}\n",
		"type A struct {\n\tOff string `json:\"off,omitempty\" yaml:\"off,omitempty\"`\n\tOn string `json:\"on\"`\n}\n")

	assert.Equal(t, config.FieldConfig{Name: "off", OmitEmpty: boolPtr(false)}, fieldOf(t, o, "A", "off"))
	assert.Equal(t, config.FieldConfig{Name: "on", OmitEmpty: boolPtr(true)}, fieldOf(t, o, "A", "on"))
}

func TestDeriveTypeOverlay_GoName(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tEntityGuid string `json:\"entityGuid\"`\n}\n",
		"type A struct {\n\tEntityGUID string `json:\"entityGuid\"`\n}\n")

	assert.Equal(t, config.FieldConfig{Name: "entityGuid", GoName: "EntityGuid"}, fieldOf(t, o, "A", "entityGuid"))
	assert.False(t, o.KeepRemovedFields, "a renamed field is not a removed one")
	assert.Empty(t, o.Removed)
}

func TestDeriveTypeOverlay_OtherGoTypeIsGoType(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tT float64 `json:\"t,omitempty\"`\n}\n",
		"type A struct {\n\tT nrtime.Seconds `json:\"t,omitempty\"`\n}\n")

	assert.Equal(t, config.FieldConfig{Name: "t", GoType: "float64"}, fieldOf(t, o, "A", "t"))
}

func TestDeriveTypeOverlay_SeveralDifferencesOnOneField(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tOldName *bool `json:\"x\"`\n}\n",
		"type A struct {\n\tNewName bool `json:\"x,omitempty\"`\n}\n")

	assert.Equal(t, config.FieldConfig{Name: "x", GoName: "OldName", Pointer: boolPtr(true), OmitEmpty: boolPtr(false)}, fieldOf(t, o, "A", "x"))
}

func TestDeriveTypeOverlay_ListChangeIsTheSchemas(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tPrompt []string `json:\"prompt\"`\n}\n",
		"type A struct {\n\tPrompt string `json:\"prompt\"`\n}\n")

	assert.Empty(t, o.Types)
	require.Len(t, o.Skipped, 1)
	assert.Contains(t, o.Skipped[0], "A.Prompt")
}

func TestDeriveTypeOverlay_OnlyTypesInBoth(t *testing.T) {
	o := derive(t,
		"type Gone struct {\n\tX *int `json:\"x\"`\n}\n",
		"type New struct {\n\tX int `json:\"x\"`\n}\n")

	assert.Empty(t, o.Types)
}

func TestDeriveTypeOverlay_FieldsWithoutJSONNameAreLeftAlone(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tB\n\tX *int\n\tY int `json:\"-\"`\n}\n",
		"type A struct {\n\tX int\n\tY *int `json:\"-\"`\n}\n")

	assert.Empty(t, o.Types)
}

func TestDeriveTypeOverlay_BorrowedTypeWhenEveryUseAgrees(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tV []entities.Var `json:\"v,omitempty\"`\n}\ntype B struct {\n\tV *entities.Var `json:\"v,omitempty\"`\n}\n",
		"type A struct {\n\tV []Var `json:\"v,omitempty\"`\n}\ntype B struct {\n\tV *Var `json:\"v,omitempty\"`\n}\ntype Var struct {\n\tN string `json:\"n\"`\n}\n")

	assert.Equal(t, []config.TypeConfig{{Name: "Var", FieldTypeOverride: "entities.Var", SkipTypeCreate: true}}, o.Types)
}

func TestDeriveTypeOverlay_BorrowedTypeIsPerFieldWhenUsesDisagree(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tV entities.Var `json:\"v\"`\n}\ntype B struct {\n\tV Var `json:\"v\"`\n}\n",
		"type A struct {\n\tV Var `json:\"v\"`\n}\ntype B struct {\n\tV Var `json:\"v\"`\n}\ntype Var struct {\n\tN string `json:\"n\"`\n}\n")

	require.Len(t, o.Types, 1)
	assert.Equal(t, "A", o.Types[0].Name)
	assert.False(t, o.Types[0].SkipTypeCreate)
	assert.Equal(t, config.FieldConfig{Name: "v", GoType: "entities.Var"}, fieldOf(t, o, "A", "v"))
}

func TestDeriveTypeOverlay_BorrowedNeedsGeneratedToDeclareIt(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tV entities.Var `json:\"v\"`\n}\n",
		"type A struct {\n\tV Var `json:\"v\"`\n}\n")

	assert.Equal(t, config.FieldConfig{Name: "v", GoType: "entities.Var"}, fieldOf(t, o, "A", "v"))
}

func TestDeriveTypeOverlay_BorrowedNotWhenExistingDeclaresIt(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tV entities.Var `json:\"v\"`\n}\ntype Var struct{}\n",
		"type A struct {\n\tV Var `json:\"v\"`\n}\ntype Var struct{}\n")

	assert.Equal(t, config.FieldConfig{Name: "v", GoType: "entities.Var"}, fieldOf(t, o, "A", "v"))
}

func TestDeriveTypeOverlay_ScalarCreateAs(t *testing.T) {
	o := derive(t,
		"type Seconds *float64\ntype Same string\n",
		"type Seconds string\ntype Same string\n")

	assert.Equal(t, []config.TypeConfig{{Name: "Seconds", CreateAs: "*float64"}}, o.Types)
}

func TestDeriveTypeOverlay_EnumIsNotAScalar(t *testing.T) {
	enum := func(t2 string) string {
		return "type E " + t2 + "\nvar ETypes = struct {\n\tA E\n}{\n\tA: \"A\",\n}\n"
	}

	o := derive(t, enum("int"), enum("string"))

	assert.Empty(t, o.Types)
}

func TestDeriveTypeOverlay_RemovedFieldsAndValues(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tKept string `json:\"kept\"`\n\tGone int `json:\"gone\"`\n}\ntype E string\nvar ETypes = struct {\n\tA E\n\tB E\n}{\n\tA: \"A\",\n\tB: \"B\",\n}\n",
		"type A struct {\n\tKept string `json:\"kept\"`\n}\ntype E string\nvar ETypes = struct {\n\tA E\n}{\n\tA: \"A\",\n}\n")

	assert.True(t, o.KeepRemovedFields)
	assert.Equal(t, []string{"A.Gone", "ETypes.B"}, o.Removed)
	assert.Empty(t, o.Types)
}

func TestDeriveTypeOverlay_RemovedFieldWhoseGoNameIsTakenIsNotReported(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tName string `json:\"oldName\"`\n}\n",
		"type A struct {\n\tName string `json:\"name\"`\n}\n")

	assert.False(t, o.KeepRemovedFields, "keep_removed_fields cannot keep it: the Go name is in use")
}

func TestDeriveTypeOverlay_Deterministic(t *testing.T) {
	existing := "type B struct {\n\tZ *int `json:\"z\"`\n\tA *int `json:\"a\"`\n}\ntype A struct {\n\tX *int `json:\"x\"`\n}\n"
	generated := "type B struct {\n\tZ int `json:\"z\"`\n\tA int `json:\"a\"`\n}\ntype A struct {\n\tX int `json:\"x\"`\n}\n"

	first := derive(t, existing, generated)

	for i := 0; i < 5; i++ {
		assert.Equal(t, first, derive(t, existing, generated))
	}

	require.Len(t, first.Types, 2)
	assert.Equal(t, "A", first.Types[0].Name)
	assert.Equal(t, "a", first.Types[1].Fields[0].Name)
}

func TestDeriveTypeOverlay_InvalidSource(t *testing.T) {
	_, err := DeriveTypeOverlay([]byte("not go"), []byte("package p\n"))
	assert.ErrorContains(t, err, "existing")

	_, err = DeriveTypeOverlay([]byte("package p\n"), []byte("not go"))
	assert.ErrorContains(t, err, "generated")
}

func TestMergeTypeOverlay_ExplicitWins(t *testing.T) {
	explicit := []config.TypeConfig{
		{Name: "A", FieldTypeOverride: "x.A", Fields: []config.FieldConfig{{Name: "f", GoType: "mine", OmitEmpty: boolPtr(true)}}},
		{Name: "A", FieldTypeOverride: "second.A"},
	}
	overlay := []config.TypeConfig{
		{Name: "A", FieldTypeOverride: "y.A", SkipTypeCreate: true, CreateAs: "int", Fields: []config.FieldConfig{
			{Name: "f", GoType: "theirs", OmitEmpty: boolPtr(false), Pointer: boolPtr(true), GoName: "F"},
			{Name: "g", GoType: "G"},
		}},
		{Name: "B", Fields: []config.FieldConfig{{Name: "h", Pointer: boolPtr(true)}}},
	}

	merged := MergeTypeOverlay(explicit, overlay)

	require.Len(t, merged, 3)
	assert.Equal(t, "x.A", merged[0].FieldTypeOverride)
	assert.False(t, merged[0].SkipTypeCreate, "an explicit override decides where the type lives")
	assert.Equal(t, "int", merged[0].CreateAs)
	assert.Equal(t, []config.FieldConfig{
		{Name: "f", GoType: "mine", OmitEmpty: boolPtr(true), Pointer: boolPtr(true), GoName: "F"},
		{Name: "g", GoType: "G"},
	}, merged[0].Fields)
	assert.Equal(t, "second.A", merged[1].FieldTypeOverride, "later duplicates are untouched")
	assert.Equal(t, "B", merged[2].Name)

	// the inputs are not changed
	assert.Equal(t, "mine", explicit[0].Fields[0].GoType)
	assert.Len(t, explicit[0].Fields, 1)
	assert.Equal(t, "", explicit[0].Fields[0].GoName)
}

func TestMergeTypeOverlay_FillsAnEntryThatOnlySkips(t *testing.T) {
	merged := MergeTypeOverlay(
		[]config.TypeConfig{{Name: "A", SkipTypeCreate: true}},
		[]config.TypeConfig{{Name: "A", FieldTypeOverride: "x.A", SkipTypeCreate: true}})

	assert.Equal(t, []config.TypeConfig{{Name: "A", SkipTypeCreate: true, FieldTypeOverride: "x.A"}}, merged)
}

func TestMergeTypeOverlay_EmptyExplicit(t *testing.T) {
	overlay := []config.TypeConfig{{Name: "B", Fields: []config.FieldConfig{{Name: "h", GoName: "H"}}}}

	assert.Equal(t, overlay, MergeTypeOverlay(nil, overlay))
	assert.Nil(t, MergeTypeOverlay(nil, nil))
}

func TestTypeOverlay_ResolveTypeNames(t *testing.T) {
	o := &TypeOverlay{Types: []config.TypeConfig{{Name: "EntityGUID"}, {Name: "Gone"}}}

	unresolved := o.ResolveTypeNames(func(goName string) (string, bool) {
		return "EntityGuid", goName == "EntityGUID"
	})

	assert.Equal(t, []string{"Gone"}, unresolved)
	assert.Equal(t, []config.TypeConfig{{Name: "EntityGuid"}}, o.Types)
}

func TestTypeOverlay_ApplyUnder(t *testing.T) {
	p := &config.PackageConfig{Types: []config.TypeConfig{{Name: "A", Fields: []config.FieldConfig{{Name: "f", GoType: "mine"}}}}}
	o := &TypeOverlay{
		Types:             []config.TypeConfig{{Name: "A", Fields: []config.FieldConfig{{Name: "f", GoType: "theirs"}}}},
		KeepRemovedFields: true,
	}

	o.ApplyUnder(p)

	assert.True(t, p.KeepRemovedFields)
	assert.Equal(t, "mine", p.Types[0].Fields[0].GoType)
}

// The overlay's own settings must produce, when run through the same merge as the
// generator uses, a package config that names only fields that exist.
func TestDeriveTypeOverlay_NamesTheJSONNameOfEachField(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tAccountIDS []int `json:\"accountIds,omitempty\"`\n}\n",
		"type A struct {\n\tAccountIDs []int `json:\"accountIds,omitempty\"`\n}\n")

	assert.Equal(t, config.FieldConfig{Name: "accountIds", GoName: "AccountIDS"}, fieldOf(t, o, "A", "accountIds"))
}

func TestDeriveTypeOverlay_InterfaceMethodsAddedByHand(t *testing.T) {
	t.Parallel()

	existing := []byte("package p\n\ntype ThingInterface interface {\n\tImplementsThing()\n\t// GetID is hand-added.\n\tGetID() string\n\tLabel(prefix string) (string, error)\n}\n\ntype PlainInterface interface {\n\tImplementsPlain()\n}\n\ntype OnlyOldInterface interface {\n\tExtra()\n}\n")
	generated := []byte("package p\n\ntype ThingInterface interface {\n\tImplementsThing()\n}\n\ntype PlainInterface interface {\n\tImplementsPlain()\n}\n")

	o, err := DeriveTypeOverlay(existing, generated)
	require.NoError(t, err)
	require.Len(t, o.Types, 1)
	assert.Equal(t, "Thing", o.Types[0].Name)
	assert.Equal(t, []string{"GetID() string", "Label(prefix string) (string, error)"}, o.Types[0].InterfaceMethods)

	// An explicit interface_methods wins as a whole.
	explicit := []config.TypeConfig{{Name: "Thing", InterfaceMethods: []string{"Mine() int"}}}
	assert.Equal(t, []string{"Mine() int"}, MergeTypeOverlay(explicit, o.Types)[0].InterfaceMethods)

	// Without one the derived list is used.
	assert.Equal(t, o.Types[0].InterfaceMethods, MergeTypeOverlay([]config.TypeConfig{{Name: "Thing"}}, o.Types)[0].InterfaceMethods)
}

func writePackage(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()

	for name, src := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600))
	}

	return dir
}

func TestDerivePackageNaming(t *testing.T) {
	dir := writePackage(t, map[string]string{
		"agentapplications_api.go": "package agentapplications\n\nfunc (a *AgentApplications) Get() {}\nfunc (a *AgentApplications) Set() {}\nfunc (r *Response) UnmarshalJSON() {}\n",
		"types.go":                 "package agentapplications\n\nfunc (x *Thing) Do() {}\nfunc (x *Thing) Do2() {}\nfunc (x *Thing) Do3() {}\n",
		"types_test.go":            "package agentapplications_test\n",
		"broken.go":                "this does not parse",
	})

	n, err := DerivePackageNaming(dir)
	require.NoError(t, err)

	assert.Equal(t, PackageNaming{FileName: "agentapplications", GoPackageName: "agentapplications", ClientTypeName: "AgentApplications"}, n)
}

func TestDerivePackageNaming_NoGeneratedClientFile(t *testing.T) {
	dir := writePackage(t, map[string]string{
		"apiaccess.go": "package apiaccess\n\nfunc (a *APIAccess) Get() {}\nfunc (a APIAccess) Value() {}\nfunc helper() {}\n",
	})

	n, err := DerivePackageNaming(dir)
	require.NoError(t, err)

	assert.Equal(t, PackageNaming{GoPackageName: "apiaccess", ClientTypeName: "APIAccess"}, n)
}

func TestDerivePackageNaming_TwoApiFilesGiveNoFileName(t *testing.T) {
	dir := writePackage(t, map[string]string{
		"a_api.go": "package p\n",
		"b_api.go": "package p\n",
	})

	n, err := DerivePackageNaming(dir)
	require.NoError(t, err)

	assert.Empty(t, n.FileName)
	assert.Equal(t, "p", n.GoPackageName)
}

func TestDerivePackageNaming_EmptyAndMissingDirectory(t *testing.T) {
	n, err := DerivePackageNaming(t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, PackageNaming{}, n)

	_, err = DerivePackageNaming(filepath.Join(t.TempDir(), "missing"))
	assert.Error(t, err)
}

func TestPackageNaming_ApplyToSetsOnlyWhatDiffers(t *testing.T) {
	n := PackageNaming{FileName: "agentapplications", GoPackageName: "servicearchintelligence", ClientTypeName: "OrganizationManagement"}

	p := &config.PackageConfig{Name: "agentApplications"}
	assert.Equal(t, []string{"file_name", "go_package_name", "client_type_name"}, n.ApplyTo(p))
	assert.Equal(t, "agentapplications", p.FileName)
	assert.Equal(t, "servicearchintelligence", p.GoPackageName)
	assert.Equal(t, "OrganizationManagement", p.ClientTypeName)

	same := &config.PackageConfig{Name: "organization"}
	assert.Equal(t, []string{"go_package_name"}, PackageNaming{FileName: "organization", GoPackageName: "other", ClientTypeName: "Organization"}.ApplyTo(same))
}

func TestPackageNaming_ApplyToKeepsExplicitValues(t *testing.T) {
	p := &config.PackageConfig{Name: "x", FileName: "X", GoPackageName: "mine", ClientTypeName: "Mine"}

	assert.Empty(t, PackageNaming{FileName: "x", GoPackageName: "theirs", ClientTypeName: "Theirs"}.ApplyTo(p))
	assert.Equal(t, config.PackageConfig{Name: "x", FileName: "X", GoPackageName: "mine", ClientTypeName: "Mine"}, *p)
}

func TestPackageNaming_FileNameOnlyForTheSameNameInOtherLetters(t *testing.T) {
	p := &config.PackageConfig{Name: "scorecards"}

	assert.Empty(t, PackageNaming{FileName: "servicearchintelligence"}.ApplyTo(p))
	assert.Empty(t, p.FileName)
}

const existingNotifications = `package notifications

import "context"

func (a *Notifications) GetChannels(accountID int) (*R, error) {
	return a.GetChannelsWithContext(context.Background(), accountID)
}

func (a *Notifications) GetChannelsWithContext(ctx context.Context, accountID int) (*R, error) {
	vars := map[string]interface{}{"accountID": accountID}
	if err := a.client.NerdGraphQueryWithContext(ctx, getChannelsQuery, vars, &resp); err != nil {
		return nil, err
	}
	return nil, nil
}

const getChannelsQuery = ` + "`query($accountID: Int!) { actor { account(id: $accountID) { aiNotifications { channels { entities { id } } } } } }`" + `

func (a *Notifications) GetDestinationsOrganization() (*R, error) {
	return a.GetDestinationsWithContextOrganization(context.Background())
}

func (a *Notifications) GetDestinationsWithContextOrganization(ctx context.Context) (*R, error) {
	vars := map[string]interface{}{}
	if err := a.client.NerdGraphQueryWithContext(ctx, getDestinationsQueryOrganization, vars, &resp); err != nil {
		return nil, err
	}
	return nil, nil
}

const getDestinationsQueryOrganization = ` + "`query { actor { organization { aiNotifications { destinations { entities { id } } } } } }`" + `
`

func TestDeriveEndpointMethodNames(t *testing.T) {
	t.Parallel()

	pkg := config.PackageConfig{Name: "notifications", Queries: []config.Query{
		{Path: []string{"actor", "account", "aiNotifications"}, Endpoints: []config.EndpointConfig{{Name: "channels"}, {Name: "destinations"}}},
		{Path: []string{"actor", "organization", "aiNotifications"}, Endpoints: []config.EndpointConfig{{Name: "channels"}, {Name: "destinations"}}},
	}}

	got, err := DeriveEndpointMethodNames(&pkg, map[string][]byte{"notifications_api.go": []byte(existingNotifications)})
	require.NoError(t, err)

	// Only the endpoints the existing code has a method for, by the path of its document.
	require.Len(t, got, 2)
	assert.Equal(t, EndpointMethodName{Path: []string{"actor", "account", "aiNotifications"}, Endpoint: "channels", MethodName: "GetChannels"}, got[0])
	assert.Equal(t, "GetDestinationsOrganization", got[1].MethodName)
	assert.Equal(t, "GetDestinationsWithContextOrganization", got[1].ContextMethodName)
	assert.Equal(t, "getDestinationsQueryOrganization", got[1].QueryConstName)

	assert.Equal(t, "GetChannels", pkg.Queries[0].Endpoints[0].MethodName)
	assert.Equal(t, "GetDestinationsWithContextOrganization", pkg.Queries[1].Endpoints[1].ContextMethodName)

	// What is left collides and is named by its scope, the existing GetChannels untouched.
	pkg.AssignScopedMethodNames()

	assert.Equal(t, "GetChannels", pkg.Queries[0].Endpoints[0].MethodName)
	assert.Equal(t, "GetChannelsOrganization", pkg.Queries[1].Endpoints[0].MethodName)
	// destinations no longer collide once the organization one has its existing name.
	assert.Empty(t, pkg.Queries[0].Endpoints[1].MethodName)
}

func TestDeriveEndpointMethodNames_ExplicitNameWinsAndNoCollisionNoDerivation(t *testing.T) {
	t.Parallel()

	pkg := config.PackageConfig{Queries: []config.Query{
		{Path: []string{"actor", "organization", "aiNotifications"}, Endpoints: []config.EndpointConfig{{Name: "destinations", MethodName: "ListDestinations"}}},
		{Path: []string{"actor", "account", "aiNotifications"}, Endpoints: []config.EndpointConfig{{Name: "destinations", MethodName: "ListAccountDestinations"}}},
	}}

	got, err := DeriveEndpointMethodNames(&pkg, map[string][]byte{"a_api.go": []byte(existingNotifications)})
	require.NoError(t, err)
	assert.Empty(t, got)

	single := config.PackageConfig{Queries: []config.Query{
		{Path: []string{"actor", "organization", "aiNotifications"}, Endpoints: []config.EndpointConfig{{Name: "destinations"}}},
	}}

	got, err = DeriveEndpointMethodNames(&single, map[string][]byte{"a_api.go": []byte(existingNotifications)})
	require.NoError(t, err)
	assert.Empty(t, got, "an endpoint with a name of its own in the package keeps the default")
}

// apiParam is a parameter of a test method and the variable it fills.
type apiParam struct{ name, typ, key string }

// apiMethod renders a method and its WithContext variant the way the client template does.
func apiMethod(name string, params ...apiParam) string {
	var sig, call, vars strings.Builder

	for _, p := range params {
		fmt.Fprintf(&sig, "\t%s %s,\n", p.name, p.typ)
		fmt.Fprintf(&call, "\t\t%s,\n", p.name)
		fmt.Fprintf(&vars, "\t\t%q: %s,\n", p.key, p.name)
	}

	return fmt.Sprintf(`
func (a *Demo) %[1]s(
%[2]s) (*Result, error) {
	return a.%[1]sWithContext(context.Background(),
%[3]s	)
}

func (a *Demo) %[1]sWithContext(
	ctx context.Context,
%[2]s) (*Result, error) {
	vars := map[string]interface{}{
%[4]s	}
	if err := a.client.NerdGraphQueryWithContext(ctx, %[5]sQuery, vars, &resp); err != nil {
		return nil, err
	}
	return nil, nil
}
`, name, sig.String(), call.String(), vars.String(), strings.ToLower(name[:1])+name[1:])
}

func apiFile(body string) []byte {
	return []byte("package demo\n\nimport \"context\"\n\ntype Result struct{}\n" + body)
}

func queryConst(name, endpoint string, args ...string) string {
	var call strings.Builder

	for _, a := range args {
		fmt.Fprintf(&call, "\t%s: $%s,\n", a, a)
	}

	return fmt.Sprintf("\nconst %s = `query(\n) { actor { %s(\n%s) { id } } }`\n", name, endpoint, call.String())
}

func TestDeriveOperationOverlay_Endpoint(t *testing.T) {
	t.Parallel()

	pkg := config.PackageConfig{Queries: []config.Query{{
		Path:      []string{"actor"},
		Endpoints: []config.EndpointConfig{{Name: "items"}},
	}}}

	generated := apiFile(apiMethod("GetItems",
		apiParam{"cursor", "string", "cursor"},
		apiParam{"isCanceled", "bool", "isCanceled"},
		apiParam{"query", "string", "query"},
		apiParam{"sort", "[]SortInput", "sort"},
	) + queryConst("getItemsQuery", "items", "cursor", "isCanceled", "query", "sort"))

	cases := map[string]struct {
		existing []apiParam
		exclude  []string
		goTypes  map[string]string
		rename   map[string]string
	}{
		"unchanged": {
			existing: []apiParam{{"cursor", "string", ""}, {"isCanceled", "bool", ""}, {"query", "string", ""}, {"sort", "[]SortInput", ""}},
		},
		"arguments the method lacks are excluded": {
			existing: []apiParam{{"cursor", "string", ""}, {"query", "string", ""}},
			exclude:  []string{"isCanceled", "sort"},
		},
		"a pointer type is kept": {
			existing: []apiParam{{"cursor", "*string", ""}, {"isCanceled", "bool", ""}, {"query", "string", ""}, {"sort", "[]SortInput", ""}},
			goTypes:  map[string]string{"cursor": "*string"},
		},
		"a renamed parameter is kept": {
			existing: []apiParam{{"after", "string", ""}, {"isCanceled", "bool", ""}, {"query", "string", ""}, {"sort", "[]SortInput", ""}},
			rename:   map[string]string{"cursor": "after"},
		},
		"all three together": {
			existing: []apiParam{{"after", "*string", ""}, {"query", "string", ""}},
			exclude:  []string{"isCanceled", "sort"},
			goTypes:  map[string]string{"cursor": "*string"},
			rename:   map[string]string{"cursor": "after"},
		},
		"a renamed parameter with another type": {
			existing: []apiParam{{"cursor", "string", ""}, {"isCanceled", "bool", ""}, {"filter", "*Filter", ""}, {"sort", "[]SortInput", ""}},
			rename:   map[string]string{"query": "filter"},
			goTypes:  map[string]string{"query": "*Filter"},
		},
	}

	for name, tc := range cases {
		tc := tc

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			existing := apiFile(apiMethod("GetItems", tc.existing...))

			overlay, err := DeriveOperationOverlay(existing, generated, pkg)
			require.NoError(t, err)
			assert.Empty(t, overlay.Notes)

			if tc.exclude == nil && tc.goTypes == nil && tc.rename == nil {
				assert.True(t, overlay.Empty())
				return
			}

			require.Len(t, overlay.Endpoints, 1)

			e := overlay.Endpoints[0]
			assert.Equal(t, []string{"actor"}, e.Path)
			assert.Equal(t, "items", e.Endpoint.Name)
			assert.Equal(t, tc.exclude, e.Endpoint.ExcludeArguments)
			assert.Equal(t, tc.goTypes, e.Endpoint.ArgumentGoTypes)
			assert.Equal(t, tc.rename, e.Endpoint.RenameArguments)
		})
	}
}

func TestDeriveOperationOverlay_EndpointMethodName(t *testing.T) {
	t.Parallel()

	pkg := config.PackageConfig{Queries: []config.Query{{
		Path:      []string{"actor"},
		Endpoints: []config.EndpointConfig{{Name: "items", MethodName: "GetItemsActor"}},
	}}}

	generated := apiFile(apiMethod("GetItemsActor",
		apiParam{"cursor", "string", "cursor"}, apiParam{"query", "string", "query"}) +
		queryConst("getItemsActorQuery", "items", "cursor", "query"))
	existing := apiFile(apiMethod("GetItemsActor", apiParam{"query", "string", ""}))

	overlay, err := DeriveOperationOverlay(existing, generated, pkg)
	require.NoError(t, err)
	require.Len(t, overlay.Endpoints, 1)
	assert.Equal(t, "GetItemsActor", overlay.Endpoints[0].Endpoint.MethodName)
	assert.Equal(t, []string{"cursor"}, overlay.Endpoints[0].Endpoint.ExcludeArguments)
}

func TestDeriveOperationOverlay_PathParameterIsNotAnArgument(t *testing.T) {
	t.Parallel()

	pkg := config.PackageConfig{Queries: []config.Query{{
		Path:      []string{"actor", "account"},
		Endpoints: []config.EndpointConfig{{Name: "items"}},
	}}}

	// accountID fills the argument of the path field account(id:), not one of items.
	generated := apiFile(apiMethod("GetItems",
		apiParam{"accountID", "int", "accountID"}, apiParam{"cursor", "string", "cursor"}) +
		queryConst("getItemsQuery", "items", "cursor"))

	t.Run("an argument is dropped", func(t *testing.T) {
		t.Parallel()

		existing := apiFile(apiMethod("GetItems", apiParam{"accountID", "int", ""}))

		overlay, err := DeriveOperationOverlay(existing, generated, pkg)
		require.NoError(t, err)
		require.Len(t, overlay.Endpoints, 1)
		assert.Equal(t, []string{"cursor"}, overlay.Endpoints[0].Endpoint.ExcludeArguments)
	})

	t.Run("the path parameter is dropped", func(t *testing.T) {
		t.Parallel()

		existing := apiFile(apiMethod("GetItems", apiParam{"cursor", "string", ""}))

		overlay, err := DeriveOperationOverlay(existing, generated, pkg)
		require.NoError(t, err)
		assert.True(t, overlay.Empty())
		require.Len(t, overlay.Notes, 1)
		assert.Contains(t, overlay.Notes[0], "GetItems")
	})

	t.Run("the path parameter changes type", func(t *testing.T) {
		t.Parallel()

		existing := apiFile(apiMethod("GetItems", apiParam{"accountID", "string", ""}, apiParam{"cursor", "string", ""}))

		overlay, err := DeriveOperationOverlay(existing, generated, pkg)
		require.NoError(t, err)
		assert.True(t, overlay.Empty())
		assert.Len(t, overlay.Notes, 1)
	})
}

func TestDeriveOperationOverlay_Mutation(t *testing.T) {
	t.Parallel()

	pkg := config.PackageConfig{Mutations: []config.MutationConfig{{Name: "entityDelete"}, {Name: "entityCreate"}}}

	generated := apiFile(
		apiMethod("EntityDelete", apiParam{"iD", "string", "id"}, apiParam{"version", "int", "version"}, apiParam{"typeArg", "Kind", "type"}) +
			apiMethod("EntityCreate", apiParam{"name", "string", "name"}))
	existing := apiFile(
		apiMethod("EntityDelete", apiParam{"iD", "string", ""}, apiParam{"kind", "Kind", ""}) +
			apiMethod("EntityCreate", apiParam{"name", "string", ""}))

	overlay, err := DeriveOperationOverlay(existing, generated, pkg)
	require.NoError(t, err)
	assert.Empty(t, overlay.Notes)
	assert.Empty(t, overlay.Endpoints)
	require.Len(t, overlay.Mutations, 1)

	m := overlay.Mutations[0]
	assert.Equal(t, "entityDelete", m.Name)
	assert.Equal(t, []string{"version"}, m.ExcludeArguments)
	assert.Equal(t, map[string]string{"type": "kind"}, m.RenameArguments)
	assert.Empty(t, m.ArgumentGoTypes)
}

func TestDeriveOperationOverlay_MutationPattern(t *testing.T) {
	t.Parallel()

	pkg := config.PackageConfig{Mutations: []config.MutationConfig{{Name: "entity.*"}}}

	generated := apiFile(
		apiMethod("EntityA", apiParam{"id", "string", "id"}, apiParam{"version", "int", "version"}) +
			apiMethod("EntityB", apiParam{"id", "string", "id"}, apiParam{"version", "int", "version"}))

	t.Run("same change for every match", func(t *testing.T) {
		t.Parallel()

		existing := apiFile(apiMethod("EntityA", apiParam{"id", "string", ""}) + apiMethod("EntityB", apiParam{"id", "string", ""}))

		overlay, err := DeriveOperationOverlay(existing, generated, pkg)
		require.NoError(t, err)
		require.Len(t, overlay.Mutations, 1)
		assert.Equal(t, []string{"version"}, overlay.Mutations[0].ExcludeArguments)
	})

	t.Run("different changes cannot share one entry", func(t *testing.T) {
		t.Parallel()

		existing := apiFile(apiMethod("EntityA", apiParam{"id", "string", ""}) +
			apiMethod("EntityB", apiParam{"id", "string", ""}, apiParam{"version", "int", ""}))

		overlay, err := DeriveOperationOverlay(existing, generated, pkg)
		require.NoError(t, err)
		assert.Empty(t, overlay.Mutations)
		require.Len(t, overlay.Notes, 1)
		assert.Contains(t, overlay.Notes[0], "entity.*")
	})
}

func TestDeriveOperationOverlay_Skips(t *testing.T) {
	t.Parallel()

	generated := apiFile(apiMethod("EntityDelete", apiParam{"iD", "string", "id"}, apiParam{"version", "int", "version"}))
	existing := apiFile(apiMethod("EntityDelete", apiParam{"iD", "string", ""}))

	cases := map[string]config.MutationConfig{
		"update_existing": {Name: "entityDelete", UpdateExisting: true},
		"keep_existing":   {Name: "entityDelete", KeepExisting: true},
		"another name":    {Name: "somethingElse"},
	}

	for name, m := range cases {
		m := m

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			overlay, err := DeriveOperationOverlay(existing, generated, config.PackageConfig{Mutations: []config.MutationConfig{m}})
			require.NoError(t, err)
			assert.True(t, overlay.Empty())
		})
	}

	t.Run("a method only the schema has is new", func(t *testing.T) {
		t.Parallel()

		overlay, err := DeriveOperationOverlay(apiFile(""), generated, config.PackageConfig{Mutations: []config.MutationConfig{{Name: "entityDelete"}}})
		require.NoError(t, err)
		assert.True(t, overlay.Empty())
		assert.Empty(t, overlay.Notes)
	})
}

func TestDeriveOperationOverlay_AdditionalArgumentsMethodIsNotDerived(t *testing.T) {
	t.Parallel()

	// One entry matches both methods. The second takes every argument by design, so it
	// must not make the entry "mixed" and cost the first its kept signature.
	generated := apiFile(apiMethod("EntityDelete", apiParam{"iD", "string", "id"}, apiParam{"version", "int", "version"}) +
		apiMethod("EntityDelete"+config.AdditionalArgumentsSuffix, apiParam{"iD", "string", "id"}, apiParam{"version", "*int", "version"}))
	existing := apiFile(apiMethod("EntityDelete", apiParam{"iD", "string", ""}) +
		apiMethod("EntityDelete"+config.AdditionalArgumentsSuffix, apiParam{"iD", "string", ""}, apiParam{"version", "*int", ""}))

	overlay, err := DeriveOperationOverlay(existing, generated, config.PackageConfig{Mutations: []config.MutationConfig{{Name: "entityDelete.*"}}})
	require.NoError(t, err)
	assert.Empty(t, overlay.Notes)
	require.Len(t, overlay.Mutations, 1)
	assert.Equal(t, []string{"version"}, overlay.Mutations[0].ExcludeArguments)
}

func TestDeriveOperationOverlay_CannotKeep(t *testing.T) {
	t.Parallel()

	pkg := config.PackageConfig{Mutations: []config.MutationConfig{{Name: "move"}}}

	generated := apiFile(apiMethod("Move", apiParam{"from", "string", "from"}, apiParam{"to", "string", "to"}))

	cases := map[string][]apiParam{
		"swapped order":  {{"to", "string", ""}, {"from", "string", ""}},
		"extra by hand":  {{"from", "string", ""}, {"to", "string", ""}, {"note", "string", ""}},
		"unrelated name": {{"from", "string", ""}, {"to", "int", ""}, {"x", "int", ""}},
	}

	for name, params := range cases {
		params := params

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			overlay, err := DeriveOperationOverlay(apiFile(apiMethod("Move", params...)), generated, pkg)
			require.NoError(t, err)
			assert.True(t, overlay.Empty())
			assert.Len(t, overlay.Notes, 1)
		})
	}
}

func TestDeriveOperationOverlay_WithContextOnly(t *testing.T) {
	t.Parallel()

	// Only the variant with a context: its parameters after ctx are compared.
	pkg := config.PackageConfig{Mutations: []config.MutationConfig{{Name: "move"}}}
	generated := apiFile(apiMethod("Move", apiParam{"from", "string", "from"}, apiParam{"to", "string", "to"}))
	existing := apiFile(`
func (a *Demo) MoveWithContext(ctx context.Context, from string) (*Result, error) { return nil, nil }
`)

	overlay, err := DeriveOperationOverlay(existing, generated, pkg)
	require.NoError(t, err)
	require.Len(t, overlay.Mutations, 1)
	assert.Equal(t, []string{"to"}, overlay.Mutations[0].ExcludeArguments)
}

func TestDeriveOperationOverlay_Errors(t *testing.T) {
	t.Parallel()

	_, err := DeriveOperationOverlay([]byte("not go"), apiFile(""), config.PackageConfig{})
	assert.Error(t, err)

	_, err = DeriveOperationOverlay(apiFile(""), []byte("not go"), config.PackageConfig{})
	assert.Error(t, err)
}

func TestMergeOperationOverlay(t *testing.T) {
	t.Parallel()

	pkg := config.PackageConfig{
		Mutations: []config.MutationConfig{
			{Name: "a", ExcludeArguments: []string{"x"}, ArgumentGoTypes: map[string]string{"c": "*int"}},
			{Name: "b", UpdateExisting: true},
			{Name: "d", RenameArguments: map[string]string{"k": "kept"}},
		},
		Queries: []config.Query{{
			Path: []string{"actor"},
			Endpoints: []config.EndpointConfig{
				{Name: "items"},
				{Name: "items", MethodName: "GetItemsB", IncludeArguments: []string{"flag"}},
			},
		}},
	}

	overlay := OperationOverlay{
		Mutations: []config.MutationConfig{
			{Name: "a", ExcludeArguments: []string{"x", "y"}, ArgumentGoTypes: map[string]string{"c": "*string", "z": "*bool"}, RenameArguments: map[string]string{"y": "yy", "q": "qq"}},
			{Name: "b", ExcludeArguments: []string{"v"}},
			{Name: "d", ExcludeArguments: []string{"k"}},
		},
		Endpoints: []EndpointOverlay{
			{Path: []string{"actor"}, Endpoint: config.EndpointConfig{Name: "items", ExcludeArguments: []string{"cursor"}}},
			{Path: []string{"actor"}, Endpoint: config.EndpointConfig{Name: "items", MethodName: "GetItemsB", ExcludeArguments: []string{"flag", "cursor"}}},
			{Path: []string{"other"}, Endpoint: config.EndpointConfig{Name: "items", ExcludeArguments: []string{"nope"}}},
		},
	}

	merged := MergeOperationOverlay(pkg, overlay)

	// Explicit settings win, derived ones fill in, and an excluded argument takes no rename.
	assert.Equal(t, []string{"x", "y"}, merged.Mutations[0].ExcludeArguments)
	assert.Equal(t, map[string]string{"c": "*int", "z": "*bool"}, merged.Mutations[0].ArgumentGoTypes)
	assert.Equal(t, map[string]string{"q": "qq"}, merged.Mutations[0].RenameArguments)
	assert.Empty(t, merged.Mutations[1].ExcludeArguments, "update_existing takes no overlay")
	assert.Empty(t, merged.Mutations[2].ExcludeArguments, "an argument the config renames stays")
	assert.Equal(t, []string{"cursor"}, merged.Queries[0].Endpoints[0].ExcludeArguments)
	assert.Equal(t, []string{"cursor"}, merged.Queries[0].Endpoints[1].ExcludeArguments, "an always-sent argument stays")

	// The input is not changed.
	assert.Equal(t, []string{"x"}, pkg.Mutations[0].ExcludeArguments)
	assert.Equal(t, map[string]string{"c": "*int"}, pkg.Mutations[0].ArgumentGoTypes)
	assert.Empty(t, pkg.Queries[0].Endpoints[0].ExcludeArguments)
}

func TestMethodDeclarations(t *testing.T) {
	t.Parallel()

	src := "package demo\n\nimport \"context\"\n" + apiMethod("Make", apiParam{"name", "string", "name"}) +
		"\nconst makeQuery = `mutation { make }`\n"

	names, ok, err := MethodDeclarations([]byte(src), "Make", "MakeWithContext")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.ElementsMatch(t, []string{"Demo.Make", "Demo.MakeWithContext", "makeQuery"}, names)

	// The names are matched ignoring case, as the generator spells acronyms its own way.
	names, ok, err = MethodDeclarations([]byte(src), "MAKE", "MAKEWithContext")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Contains(t, names, "Demo.Make")

	names, ok, err = MethodDeclarations([]byte(src), "Other", "OtherWithContext")
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, names)
}

func TestUpdateExistingMethods(t *testing.T) {
	t.Parallel()

	src := "package demo\n\nimport \"context\"\n" +
		apiMethod("AlertsCreate", apiParam{"name", "string", "name"}) +
		apiMethod("AlertsDelete", apiParam{"id", "string", "id"}) +
		apiMethod("GetThings", apiParam{"id", "string", "id"})

	pkg := config.PackageConfig{
		Mutations: []config.MutationConfig{{Name: "alertsCreate", UpdateExisting: true}, {Name: "alertsDelete"}},
		Queries: []config.Query{{Path: []string{"actor"}, Endpoints: []config.EndpointConfig{
			{Name: "things", UpdateExisting: true},
		}}},
	}

	got, err := UpdateExistingMethods([]byte(src), pkg)
	require.NoError(t, err)

	// The document goes with the method: it is generated again too.
	assert.Equal(t, map[string]bool{
		"Demo.AlertsCreate": true, "Demo.AlertsCreateWithContext": true, "alertsCreateQuery": true,
		"Demo.GetThings": true, "Demo.GetThingsWithContext": true, "getThingsQuery": true,
	}, got)

	none, err := UpdateExistingMethods([]byte(src), config.PackageConfig{})
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestUpdateExistingMethods_RegeneratedAdditionalArgumentsMethod(t *testing.T) {
	t.Parallel()

	src := "package demo\n\nimport \"context\"\n" +
		apiMethod("AlertsCreate", apiParam{"name", "string", "name"}) +
		apiMethod("AlertsCreate"+config.AdditionalArgumentsSuffix, apiParam{"name", "string", "name"})

	pkg := config.PackageConfig{
		Mutations: []config.MutationConfig{{
			Name:                      "alertsCreate",
			AdditionalArgumentsMethod: true,
			AdditionalMethod:          &config.AdditionalArgumentsMethod{Fields: []string{"alertsCreate"}, Regenerated: []string{"alertsCreate"}},
		}},
	}

	got, err := UpdateExistingMethods([]byte(src), pkg)
	require.NoError(t, err)

	// Only the second method and its document: the base method is not touched.
	assert.Equal(t, map[string]bool{
		"Demo.AlertsCreateWithAdditionalArguments":            true,
		"Demo.AlertsCreateWithAdditionalArgumentsWithContext": true,
		"alertsCreateWithAdditionalArgumentsQuery":            true,
	}, got)

	// A second method that is generated for the first time has nothing to regenerate.
	pkg.Mutations[0].AdditionalMethod.Regenerated = nil

	none, err := UpdateExistingMethods([]byte(src), pkg)
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestPositionalLiterals(t *testing.T) {
	t.Parallel()

	files := map[string][]byte{
		"trace_observers.go": []byte(`package edge

func f() {
	_ = map[string]interface{}{
		"a": []CreateInput{{true, name, region}},
		"b": []*PtrInput{{id}},
		"c": CreateInput{Enabled: true},
		"d": &Plain{1, 2},
		"e": Empty{},
		"f": map[string]MapInput{"k": {1}},
		"g": other(Nested{x}),
		"h": NotGenerated{1},
	}
}
`),
		"types.go":  []byte("// Code generated by tutone: DO NOT EDIT\npackage edge\n\nvar x = CreateInput{1, 2, 3}\n"),
		"broken.go": []byte("package edge\n\nfunc ("),
		"x_test.go": []byte("package edge_test\n\nvar y = edge.CreateInput{1}\nvar z = CreateInput{1}\n"),
	}

	types := map[string]bool{"CreateInput": true, "PtrInput": true, "Plain": true, "Empty": true, "MapInput": true, "Nested": true}

	got := PositionalLiterals(files, "edge", types)

	var summary []string
	for _, l := range got {
		summary = append(summary, l.File+":"+l.Type)
	}

	assert.ElementsMatch(t, []string{
		"trace_observers.go:CreateInput",
		"trace_observers.go:PtrInput",
		"trace_observers.go:Plain",
		"trace_observers.go:MapInput",
		"trace_observers.go:Nested",
		"x_test.go:CreateInput",
	}, summary)

	for _, l := range got {
		if l.Type == "CreateInput" && l.File == "trace_observers.go" {
			assert.Equal(t, 5, l.Line)
		}
	}
}

func TestStructFieldsDiffer(t *testing.T) {
	t.Parallel()

	existing := map[string][]byte{"types.go": []byte("package p\n\ntype A struct {\n\tX bool `json:\"x\"`\n}\n\ntype B struct{ Y int }\n")}
	generated := map[string][]byte{"types.go": []byte("package p\n\ntype A struct {\n\tX bool `json:\"x\"`\n\tNew string `json:\"new\"`\n}\n\ntype B struct{ Y int }\n")}

	assert.True(t, StructFieldsDiffer(existing, generated, "A"))
	assert.False(t, StructFieldsDiffer(existing, generated, "B"))
	assert.False(t, StructFieldsDiffer(existing, generated, "Missing"))
	assert.Equal(t, map[string]bool{"A": true, "B": true}, StructTypes(generated))
}

func deriveWith(t *testing.T, existing, generated string, opts TypeOverlayOptions) *TypeOverlay {
	t.Helper()

	o, err := DeriveTypeOverlayWith([]byte("package p\n"+existing), []byte("package p\n"+generated), opts)
	require.NoError(t, err)

	return o
}

func TestDeriveTypeOverlay_AliasFromTheDocuments(t *testing.T) {
	existing := "type A struct {\n\tKind E `json:\"agentKind,omitempty\"`\n\tOther string `json:\"other,omitempty\"`\n}\n"
	generated := "type A struct {\n\tKind E `json:\"kind,omitempty\"`\n\tOther string `json:\"otherName,omitempty\"`\n}\n"

	// The documents select the field under the alias the struct is tagged with.
	o := deriveWith(t, existing, generated, TypeOverlayOptions{Aliases: []DocumentAlias{{Type: "A", Alias: "agentKind", Field: "kind"}}})

	assert.Equal(t, config.FieldConfig{Name: "kind", Alias: "agentKind"}, fieldOf(t, o, "A", "kind"))
	assert.Empty(t, o.Removed, "an aliased field is not a removed one")

	// The type condition of the fragment need not be given.
	o = deriveWith(t, existing, generated, TypeOverlayOptions{Aliases: []DocumentAlias{{Alias: "agentKind", Field: "kind"}}})
	assert.Equal(t, "agentKind", fieldOf(t, o, "A", "kind").Alias)

	// Without a document that does it, a different json name is no alias: the field is not carried over.
	for _, aliases := range [][]DocumentAlias{nil, {{Type: "B", Alias: "agentKind", Field: "kind"}}, {{Type: "A", Alias: "agentKind", Field: "other"}}} {
		o = deriveWith(t, existing, generated, TypeOverlayOptions{Aliases: aliases})
		assert.Empty(t, o.Types)
	}

	// The other differences of the field are derived under the schema's name for it.
	o = deriveWith(t, "type A struct {\n\tKind *E `json:\"agentKind\"`\n}\n", generated, TypeOverlayOptions{Aliases: []DocumentAlias{{Alias: "agentKind", Field: "kind"}}})
	assert.Equal(t, config.FieldConfig{Name: "kind", Alias: "agentKind", Pointer: boolPtr(true), OmitEmpty: boolPtr(false)}, fieldOf(t, o, "A", "kind"))
}

func TestMergeTypeOverlay_AliasFillsOnlyWhatIsUnset(t *testing.T) {
	overlay := []config.TypeConfig{{Name: "A", Fields: []config.FieldConfig{{Name: "x", Alias: "derived"}, {Name: "y", Alias: "derivedY"}}}}

	merged := MergeTypeOverlay([]config.TypeConfig{{Name: "A", Fields: []config.FieldConfig{{Name: "x", Alias: "explicit"}}}}, overlay)

	require.Len(t, merged, 1)
	assert.Equal(t, []config.FieldConfig{{Name: "x", Alias: "explicit"}, {Name: "y", Alias: "derivedY"}}, merged[0].Fields)
}

func TestDeriveTypeOverlay_AcceptTypeChanges(t *testing.T) {
	existing := "type A struct {\n" +
		"\tPrompt []string `json:\"prompt\"`\n" +
		"\tCount string `json:\"count,omitempty\"`\n" +
		"\tWide int `json:\"wide,omitempty\"`\n" +
		"\tChild Old `json:\"child,omitempty\"`\n" +
		"\tHand Mine `json:\"hand,omitempty\"`\n" +
		"\tEnabled string `json:\"enabled\"`\n" +
		"\tPtr *bool `json:\"ptr,omitempty\"`\n" +
		"\tGone string `json:\"gone\"`\n" +
		"\tFlag *string `json:\"flag,omitempty\"`\n" +
		"}\ntype Old struct{}\ntype Mine struct{}\n"
	generated := "type A struct {\n" +
		"\tPrompt string `json:\"prompt\"`\n" +
		"\tCount int `json:\"count,omitempty\"`\n" +
		"\tWide int64 `json:\"wide,omitempty\"`\n" +
		"\tChild New `json:\"child,omitempty\"`\n" +
		"\tHand Theirs `json:\"hand,omitempty\"`\n" +
		"\tEnabled Mode `json:\"enabled\"`\n" +
		"\tPtr bool `json:\"ptr,omitempty\"`\n" +
		"\tFlag bool `json:\"flag\"`\n" +
		"}\ntype Old struct{}\ntype New struct{}\ntype Theirs struct{}\ntype Mode string\n"

	// Without the option nothing changes: the shapes are pinned, a list change is the schema's.
	o := derive(t, existing, generated)
	assert.Empty(t, o.Accepted)
	assert.Equal(t, "string", fieldOf(t, o, "A", "count").GoType)
	assert.Equal(t, "Old", fieldOf(t, o, "A", "child").GoType)
	assert.True(t, o.KeepRemovedFields)
	assert.Equal(t, []string{"A.Gone"}, o.Removed)
	assert.Len(t, o.Skipped, 1)

	o = deriveWith(t, existing, generated, TypeOverlayOptions{AcceptTypeChanges: true})

	// A list that became a single value, a string that became a number, a struct that became another
	// struct, and a pointer to a string that became a bool. A field the schema dropped is not accepted:
	// it is kept as it is without the option.
	assert.Equal(t, []string{"A.Prompt", "A.Count", "A.Child", "A.Flag"}, o.Accepted)
	assert.True(t, o.KeepRemovedFields)
	assert.Equal(t, []string{"A.Gone"}, o.Removed)

	// What is a hand edit stays derived: another number type, a type of the package's own, a string where
	// the schema has an enum, a pointer.
	assert.Equal(t, config.FieldConfig{Name: "wide", GoType: "int"}, fieldOf(t, o, "A", "wide"))
	assert.Equal(t, config.FieldConfig{Name: "hand", GoType: "Mine"}, fieldOf(t, o, "A", "hand"))
	assert.Equal(t, config.FieldConfig{Name: "enabled", GoType: "string"}, fieldOf(t, o, "A", "enabled"))
	assert.Equal(t, config.FieldConfig{Name: "ptr", Pointer: boolPtr(true)}, fieldOf(t, o, "A", "ptr"))

	// The accepted ones have no option that pins the old shape.
	// Neither has its pointer nor its omitempty: a bool with omitempty and no pointer could not send false.
	for _, name := range []string{"prompt", "count", "child", "flag"} {
		for _, tc := range o.Types {
			assert.Nil(t, tc.GetFieldConfig(name), name)
		}
	}
}

func TestDeriveTypeOverlay_NewFieldTakesThePackagesSpelling(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tOwningTeamIDs []string `json:\"owningTeamIds\"`\n}\n",
		"type A struct {\n\tOwningTeamIds []string `json:\"owningTeamIds\"`\n}\n"+
			"type B struct {\n\tOwningTeamIds []string `json:\"owningTeamIds\"`\n\tNotes string `json:\"notes\"`\n}\n")

	assert.Equal(t, config.FieldConfig{Name: "owningTeamIds", GoName: "OwningTeamIDs"}, fieldOf(t, o, "B", "owningTeamIds"))
}

func TestDeriveTypeOverlay_NewFieldWithTwoSpellingsIsLeftAlone(t *testing.T) {
	o := derive(t,
		"type A struct {\n\tTeamIDs []string `json:\"teamIds\"`\n}\ntype C struct {\n\tTeamIds []string `json:\"teamIds\"`\n}\n",
		"type A struct {\n\tTeamIDs []string `json:\"teamIds\"`\n}\ntype C struct {\n\tTeamIds []string `json:\"teamIds\"`\n}\n"+
			"type B struct {\n\tTeamIds []string `json:\"teamIds\"`\n}\n")

	for _, tc := range o.Types {
		assert.NotEqual(t, "B", tc.Name, "no setting for B: the package spells teamIds two ways")
	}
}
