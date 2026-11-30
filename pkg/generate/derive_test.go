package generate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/newrelic/tutone/internal/config"
	"github.com/newrelic/tutone/internal/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// widgetSchema has one endpoint, actor.widget(id: ID!), a mutation widgetCreate and a
// mutation gadgetCreate whose types the schema lacks.
func widgetSchema() *schema.Schema {
	nonNull := func(r schema.TypeRef) schema.TypeRef { return schema.TypeRef{Kind: schema.KindNonNull, OfType: &r} }

	return &schema.Schema{
		MutationType: &schema.Type{Name: "RootMutationType", Kind: schema.KindObject, Fields: []schema.Field{
			{Name: "widgetCreate", Type: ref(schema.KindObject, "Widget"), Args: []schema.Field{
				{Name: "name", Type: nonNull(ref(schema.KindScalar, "String"))},
				{Name: "note", Type: ref(schema.KindScalar, "String")},
			}},
			{Name: "gadgetCreate", Type: ref(schema.KindObject, "GadgetResult"), Args: []schema.Field{
				{Name: "gadget", Type: nonNull(ref(schema.KindInputObject, "GadgetInput"))},
			}},
		}},
		Types: []*schema.Type{
			{Name: "RootQueryType", Kind: schema.KindObject, Fields: []schema.Field{{Name: "actor", Type: ref(schema.KindObject, "Actor")}}},
			{Name: "Actor", Kind: schema.KindObject, Fields: []schema.Field{
				{Name: "widget", Type: ref(schema.KindObject, "Widget"), Args: []schema.Field{
					{Name: "id", Type: nonNull(ref(schema.KindScalar, "ID"))},
				}},
			}},
			{Name: "Widget", Kind: schema.KindObject, Fields: []schema.Field{
				{Name: "name", Type: ref(schema.KindScalar, "String")},
				{Name: "size", Type: ref(schema.KindScalar, "Int")},
			}},
			{Name: "ID", Kind: schema.KindScalar},
			{Name: "String", Kind: schema.KindScalar},
			{Name: "Int", Kind: schema.KindScalar},
		},
	}
}

func widgetConfig(t *testing.T, dir string) *config.Config {
	t.Helper()

	templates, err := filepath.Abs("../../templates")
	require.NoError(t, err)

	return &config.Config{
		Generators: []config.GeneratorConfig{
			{Name: "typegen", FileName: "types.go", TemplateDir: filepath.Join(templates, "typegen")},
			{Name: "nerdgraphclient", FileName: "{{.PackageName}}_api.go", TemplateDir: filepath.Join(templates, "nerdgraphclient")},
		},
		Packages: []config.PackageConfig{{
			Name:       "widgets",
			Path:       dir,
			Generators: []string{"typegen", "nerdgraphclient"},
			Mutations:  []config.MutationConfig{{Name: "widgetCreate", MaxQueryFieldDepth: 2}, {Name: "gadgetCreate"}},
			Queries: []config.Query{{
				Path:      []string{"actor"},
				Endpoints: []config.EndpointConfig{{Name: "widget", MaxQueryFieldDepth: 2}},
			}},
			Types: []config.TypeConfig{{Name: "Widget"}},
		}},
	}
}

func replaceInFile(t *testing.T, file, old, repl string) {
	t.Helper()

	b, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Contains(t, string(b), old)

	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(string(b), old, repl, 1)), 0o644))
}

func readReport(t *testing.T, file string) Report {
	t.Helper()

	b, err := os.ReadFile(file)
	require.NoError(t, err)

	var r Report

	require.NoError(t, json.Unmarshal(b, &r))

	return r
}

func TestGenerate_DerivesFromExistingCode(t *testing.T) {
	// Not parallel: generation logs on the standard logger and reads relative paths.
	dir := filepath.Join(t.TempDir(), "widgets")
	cfg := widgetConfig(t, dir)
	cfg.Packages[0].Mutations = cfg.Packages[0].Mutations[:1]
	s := widgetSchema()

	// The first generation has no code to derive from.
	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	types := filepath.Join(dir, "types.go")
	api := filepath.Join(dir, "widgets_api.go")

	// Hand edits: a pointer field, a parameter dropped from a method, a changed body.
	replaceInFile(t, types, "Size int", "Size *int")
	replaceInFile(t, api, "\tif err := a.client.NerdGraphQuery(getWidgetQuery", "\tif iD == 0 {\n\t\treturn nil, nil\n\t}\n\n\tif err := a.client.NerdGraphQuery(getWidgetQuery")

	report := Report{}
	reportFile := filepath.Join(t.TempDir(), "report.json")

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{ReportFile: reportFile}, report))
	require.NoError(t, report.Write(reportFile))

	// The pointer survives: it was derived, not configured.
	after, err := os.ReadFile(types)
	require.NoError(t, err)
	assert.Contains(t, string(after), "Size *int")

	// The body edit survives as a kept declaration.
	apiAfter, err := os.ReadFile(api)
	require.NoError(t, err)
	assert.Contains(t, string(apiAfter), "if iD == 0 {")

	p := readReport(t, reportFile)["widgets"]
	require.NotNil(t, p)

	assert.Contains(t, string(p.Derived), "size")
	assert.Contains(t, p.Kept, "Widgets.GetWidget")
	assert.Empty(t, p.ChangedExisting)

	// The configuration the package loaded is the one it was: nothing derived leaks into it.
	assert.Empty(t, cfg.Packages[0].Types[0].Fields)
	assert.Empty(t, cfg.Packages[0].KeepNames)
}

func TestGenerate_DeriveFromExistingCanBeSwitchedOff(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "widgets")
	cfg := widgetConfig(t, dir)
	cfg.Packages[0].Mutations = cfg.Packages[0].Mutations[:1]
	s := widgetSchema()

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	types := filepath.Join(dir, "types.go")
	replaceInFile(t, types, "Size int", "Size *int")

	off := false
	cfg.Packages[0].DeriveFromExisting = &off

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	after, err := os.ReadFile(types)
	require.NoError(t, err)
	assert.NotContains(t, string(after), "Size *int", "the generator's own shape is written back")
}

func TestKeepUnresolvedOperations(t *testing.T) {
	t.Parallel()

	cfg := widgetConfig(t, t.TempDir())
	pkg := cfg.Packages[0]

	// A new operation: the existing code has no method for it.
	kept, err := keepUnresolvedOperations(&pkg, widgetSchema(), map[string][]byte{"widgets_api.go": []byte("package widgets\n")})
	require.NoError(t, err)
	assert.Empty(t, kept)
	assert.Empty(t, pkg.KeptOperations)

	// An operation the package has.
	existing := "package widgets\n\nfunc (a *Widgets) GadgetCreate(g int) {}\n\nfunc (a *Widgets) GadgetCreateWithContext(ctx int, g int) { _ = gadgetCreateMutation }\n\nconst gadgetCreateMutation = ``\n"
	pkg = cfg.Packages[0]

	kept, err = keepUnresolvedOperations(&pkg, widgetSchema(), map[string][]byte{"widgets_api.go": []byte(existing)})
	require.NoError(t, err)
	require.Len(t, kept, 1)

	assert.Equal(t, []string{"mutation:gadgetCreate"}, pkg.KeptOperations)
	assert.Equal(t, "mutation:gadgetCreate", kept[0].key)
	assert.Contains(t, kept[0].names, "Widgets.GadgetCreate")
	assert.Contains(t, kept[0].names, "Widgets.GadgetCreateWithContext")
	assert.Contains(t, kept[0].reason, "not in the schema the generation key sees")
}

func TestPruneUnusedNewTypes(t *testing.T) {
	dir := t.TempDir()

	existing := map[string][]byte{"types.go": []byte("package p\n\ntype keptOld struct{}\ntype Old struct{}\n")}

	write := func(name, src string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600))
	}

	write("types.go", `package p

type Old struct{}

// keptOld was there, and nothing uses it.
type keptOld struct{}

// usedResponse is decoded into by a method.
type usedResponse struct{ Inner innerOnlyForUnused }

// unusedResponse is not.
type unusedResponse struct {
	Actor Actor `+"`json:\"actor\"`"+`
}

type innerOnlyForUnused struct{}

type Exported struct{}

type (
	groupedUsed   struct{}
	groupedUnused struct{}
)
`)
	write("api.go", "package p\n\nfunc f() { _ = usedResponse{}; _ = groupedUsed{} }\n")

	removed, err := pruneUnusedNewTypes(dir, existing)
	require.NoError(t, err)

	// innerOnlyForUnused is used by usedResponse; unusedResponse and groupedUnused are not.
	assert.Equal(t, []string{"groupedUnused", "unusedResponse"}, removed)

	got, err := os.ReadFile(filepath.Join(dir, "types.go"))
	require.NoError(t, err)
	assert.Contains(t, string(got), "type keptOld struct{}", "what the existing code declared stays")
	assert.Contains(t, string(got), "type usedResponse")
	assert.Contains(t, string(got), "type Exported")
	assert.Contains(t, string(got), "groupedUsed")
	assert.NotContains(t, string(got), "unusedResponse")
	assert.NotContains(t, string(got), "groupedUnused")
	assert.NotContains(t, string(got), "is not.", "its doc comment goes with it")

	// A reference from a test file keeps a type.
	write("types.go", "package p\n\ntype onlyTested struct{}\n")
	write("x_test.go", "package p\n\nvar _ = onlyTested{}\n")

	removed, err = pruneUnusedNewTypes(dir, existing)
	require.NoError(t, err)
	assert.Empty(t, removed)
}

func TestPruneUnusedNewTypes_RemovingOneFreesTheTypeItUsed(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "types.go"), []byte("package p\n\ntype outer struct{ in inner }\n\ntype inner struct{}\n"), 0o600))

	removed, err := pruneUnusedNewTypes(dir, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"inner", "outer"}, removed)
}

const reportExisting = `package demo

type Widget struct {
	Size int ` + "`json:\"size\"`" + `
}

const getQuery = ` + "`query { actor { who: name } }`" + `
`

const reportFinal = `package demo

type Widget struct {
	Size int64 ` + "`json:\"size\"`" + `
}

const getQuery = ` + "`query { actor { name } }`" + `
`

func TestReport_ReviewAndWrite(t *testing.T) {
	t.Parallel()

	report := Report{}

	require.NoError(t, report.Review("beta", map[string][]byte{"a.go": []byte(reportExisting)}, map[string][]byte{"a.go": []byte(reportFinal)}, nil))
	require.NoError(t, report.Review("alpha", map[string][]byte{}, map[string][]byte{}, nil))

	// What the deriving code sets.
	report.Package("alpha").Derived = json.RawMessage(`{"fields":[]}`)

	file := filepath.Join(t.TempDir(), "report.json")
	require.NoError(t, report.Write(file))

	raw, err := os.ReadFile(file)
	require.NoError(t, err)

	var got map[string]map[string]any

	require.NoError(t, json.Unmarshal(raw, &got))

	assert.Equal(t, map[string]any{"fields": []any{}}, got["alpha"]["derived"])
	assert.Equal(t, []any{}, got["alpha"]["kept"])
	assert.Equal(t, []any{}, got["alpha"]["changed_existing"])

	assert.NotContains(t, got["beta"], "derived")
	assert.Equal(t, []any{"getQuery"}, got["beta"]["kept"])
	assert.Equal(t, map[string]any{"getQuery": []any{"query.actor.name: alias who"}}, got["beta"]["kept_reasons"])
	assert.Equal(t, []any{
		map[string]any{"name": "Widget.Size", "before": "int `json:\"size\"`", "after": "int64 `json:\"size\"`"},
	}, got["beta"]["changed_existing"])

	// Packages are written in name order.
	assert.Less(t, strings.Index(string(raw), `"alpha"`), strings.Index(string(raw), `"beta"`))
}

func TestReport_UpdateExistingIsNotReported(t *testing.T) {
	t.Parallel()

	report := Report{}

	require.NoError(t, report.Review("beta", map[string][]byte{"a.go": []byte(reportExisting)}, map[string][]byte{"a.go": []byte(reportFinal)}, map[string]bool{"Widget": true}))

	assert.Empty(t, report["beta"].ChangedExisting)
}

func TestReport_InvalidSource(t *testing.T) {
	t.Parallel()

	err := Report{}.Review("beta", map[string][]byte{"a.go": []byte("package")}, nil, nil)

	assert.ErrorContains(t, err, "package beta")
}

func TestGenerateAndReview(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.go"), []byte(reportExisting), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a_test.go"), []byte("not go"), 0o600))

	cfg := &config.Config{Packages: []config.PackageConfig{{Name: "demo", Path: dir}, {Name: "fresh", Path: filepath.Join(dir, "missing")}}}
	report := Report{}

	for _, name := range []string{"demo", "fresh"} {
		require.NoError(t, generateAndReview(name, cfg, &schema.Schema{}, GeneratorOptions{ReportFile: "set"}, report))
	}

	// Nothing generates, so the code is as it was: nothing differs and nothing is kept.
	assert.Equal(t, []string{}, report["demo"].Kept)
	assert.Equal(t, 0, len(report["demo"].ChangedExisting))
	assert.Contains(t, report, "fresh")
}

func TestPackageSources(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a_test.go"), []byte("package a"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.md"), []byte("x"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub.go"), 0o700))

	got, err := readPackageSources(dir)
	require.NoError(t, err)
	assert.Equal(t, map[string][]byte{"a.go": []byte("package a")}, got)

	got, err = readPackageSources(filepath.Join(dir, "missing"))
	require.NoError(t, err)
	assert.Empty(t, got)
}
