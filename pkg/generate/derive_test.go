package generate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/newrelic/tutone/internal/config"
	"github.com/newrelic/tutone/internal/schema"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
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

// firstGeneration generates the widgets package with note left out of widgetCreate and,
// when withExpand is set, with an endpoint argument `expand` the schema has not had.
// The second generation, with the arguments back, is what the tests below are about.
func firstGeneration(t *testing.T, dir string, cfg *config.Config, s *schema.Schema) {
	t.Helper()

	cfg.Packages[0].Mutations = cfg.Packages[0].Mutations[:1]
	cfg.Packages[0].Mutations[0].ExcludeArguments = []string{"note"}
	cfg.Packages[0].Queries[0].Endpoints[0].ExcludeArguments = []string{"expand"}

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	cfg.Packages[0].Mutations[0].ExcludeArguments = nil
	cfg.Packages[0].Queries[0].Endpoints[0].ExcludeArguments = nil
}

// widgetSchemaWithExpand is widgetSchema with an optional argument on the endpoint.
func widgetSchemaWithExpand() *schema.Schema {
	s := widgetSchema()
	for _, t := range s.Types {
		if t.Name == "Actor" {
			t.Fields[0].Args = append(t.Fields[0].Args, schema.Field{Name: "expand", Type: ref(schema.KindScalar, "Boolean")})
		}
	}

	s.Types = append(s.Types, &schema.Type{Name: "Boolean", Kind: schema.KindScalar})

	return s
}

func TestGenerate_AdditionalArgumentsMethodLeavesTheExistingMethodAlone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "widgets")
	cfg := widgetConfig(t, dir)
	s := widgetSchemaWithExpand()

	firstGeneration(t, dir, cfg, s)

	api := filepath.Join(dir, "widgets_api.go")
	before, err := os.ReadFile(api)
	require.NoError(t, err)

	cfg.Packages[0].Mutations[0].AdditionalArgumentsMethod = true
	cfg.Packages[0].Queries[0].Endpoints[0].AdditionalArgumentsMethod = true

	report := Report{}
	reportFile := filepath.Join(t.TempDir(), "report.json")

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{ReportFile: reportFile}, report))
	require.NoError(t, report.Write(reportFile))

	after, err := os.ReadFile(api)
	require.NoError(t, err)

	text := string(after)

	// Everything that was there is there as it was.
	for _, block := range strings.Split(strings.TrimSpace(string(before)), "\n\n")[1:] {
		assert.Contains(t, text, block, "the existing methods and documents are untouched")
	}

	// The mutation: every argument, the optional one as a pointer that is not sent when unset, its own
	// document that returns the result under the name the response type decodes.
	assert.Contains(t, text, "func (a *Widgets) WidgetCreateWithAdditionalArguments(")
	assert.Contains(t, text, "note *string,")
	assert.Contains(t, text, "delete(vars, \"note\")")
	assert.Contains(t, text, "const WidgetCreateWithAdditionalArgumentsMutation = `")
	assert.Contains(t, text, "widgetCreateWithAdditionalArguments: widgetCreate(")
	assert.Contains(t, text, "$note: String")
	assert.Contains(t, text, "type WidgetCreateWithAdditionalArgumentsQueryResponse struct")
	assert.NotContains(t, between(text, "func (a *Widgets) WidgetCreate(", "func (a *Widgets) WidgetCreateWithAdditionalArguments("), "note")

	// The endpoint: its method named after the existing one, with its own document and response type.
	assert.Contains(t, text, "func (a *Widgets) GetWidgetWithAdditionalArguments(")
	assert.Contains(t, text, "const getWidgetWithAdditionalArgumentsQuery = `")
	assert.Contains(t, text, "getWidgetWithAdditionalArgumentsResponse")
	assert.Contains(t, text, "$expand: Boolean")
	assert.Contains(t, text, "expand *bool,")

	p := readReport(t, reportFile)["widgets"]
	require.NotNil(t, p)
	assert.Empty(t, p.ChangedExisting)
	assert.Contains(t, string(p.Derived), "additional_arguments_methods")

	// A third generation finds the methods declared: none appears twice, and it is stable from then on.
	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	again, err := os.ReadFile(api)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(again), "func (a *Widgets) WidgetCreateWithAdditionalArguments("))
	assert.Equal(t, 1, strings.Count(string(again), "func (a *Widgets) GetWidgetWithAdditionalArguments("))

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	stable, err := os.ReadFile(api)
	require.NoError(t, err)
	assert.Equal(t, string(again), string(stable))
}

func between(s, from, to string) string {
	i := strings.Index(s, from)
	j := strings.Index(s, to)

	if i < 0 || j < i {
		return ""
	}

	return s[i:j]
}

func TestGenerate_AdditionalArgumentsMethodIsIgnoredForANewOperation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "widgets")
	cfg := widgetConfig(t, dir)
	cfg.Packages[0].Mutations = cfg.Packages[0].Mutations[:1]
	cfg.Packages[0].Mutations[0].AdditionalArgumentsMethod = true
	cfg.Packages[0].Queries[0].Endpoints[0].AdditionalArgumentsMethod = true

	hook := logtest.NewGlobal()
	t.Cleanup(hook.Reset)

	// The package has no code: the normal methods are generated, with a warning each.
	require.NoError(t, generateAndReview("widgets", cfg, widgetSchema(), GeneratorOptions{}, Report{}))

	out, err := os.ReadFile(filepath.Join(dir, "widgets_api.go"))
	require.NoError(t, err)
	assert.Contains(t, string(out), "func (a *Widgets) WidgetCreate(")
	assert.Contains(t, string(out), "func (a *Widgets) GetWidget(")
	assert.NotContains(t, string(out), config.AdditionalArgumentsSuffix)

	var warned int

	for _, e := range hook.AllEntries() {
		if e.Level == log.WarnLevel && strings.Contains(e.Message, "additional_arguments_method is ignored") {
			warned++
		}
	}

	assert.Equal(t, 2, warned)
}

func TestGenerate_AdditionalArgumentsMethodAlreadyDeclaredByHand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "widgets")
	cfg := widgetConfig(t, dir)
	s := widgetSchemaWithExpand()

	firstGeneration(t, dir, cfg, s)

	// Hand-written, in a file of its own, as client-go's GetManagedAccountsWithAdditionalArguments is.
	byHand := "package widgets\n\nimport \"context\"\n\n" +
		"func (a *Widgets) GetWidgetWithAdditionalArguments(id string, expand *bool) (*Widget, error) {\n\treturn a.GetWidgetWithAdditionalArgumentsWithContext(context.Background(), id, expand)\n}\n\n" +
		"func (a *Widgets) GetWidgetWithAdditionalArgumentsWithContext(ctx context.Context, id string, expand *bool) (*Widget, error) {\n\treturn nil, nil\n}\n\n" +
		"func (a *Widgets) WidgetCreateWithAdditionalArguments(name string, note *string) (*Widget, error) {\n\treturn nil, nil\n}\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "widgets_api_.go"), []byte(byHand), 0o600))

	cfg.Packages[0].Mutations[0].AdditionalArgumentsMethod = true
	cfg.Packages[0].Queries[0].Endpoints[0].AdditionalArgumentsMethod = true

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	out, err := os.ReadFile(filepath.Join(dir, "widgets_api.go"))
	require.NoError(t, err)
	assert.NotContains(t, string(out), config.AdditionalArgumentsSuffix, "nothing is generated for a name the package declares")
}

func TestGenerate_AdditionalArgumentsMethodIsGeneratedAgainWhenTheSchemaGainsArguments(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "widgets")
	cfg := widgetConfig(t, dir)
	s := widgetSchemaWithExpand()

	firstGeneration(t, dir, cfg, s)

	cfg.Packages[0].Mutations[0].AdditionalArgumentsMethod = true
	cfg.Packages[0].Queries[0].Endpoints[0].AdditionalArgumentsMethod = true

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	api := filepath.Join(dir, "widgets_api.go")
	before, err := os.ReadFile(api)
	require.NoError(t, err)
	assert.NotContains(t, string(before), "tag", "the schema has not got the arguments yet")

	// The schema gains an optional argument on the mutation and on the endpoint.
	for _, f := range s.MutationType.Fields {
		if f.Name == "widgetCreate" {
			s.MutationType.Fields[0].Args = append(s.MutationType.Fields[0].Args, schema.Field{Name: "tag", Type: ref(schema.KindScalar, "String")})
		}
	}

	for _, ty := range s.Types {
		if ty.Name == "Actor" {
			ty.Fields[0].Args = append(ty.Fields[0].Args, schema.Field{Name: "limit", Type: ref(schema.KindScalar, "Int")})
		}
	}

	reportFile := filepath.Join(t.TempDir(), "report.json")
	report := Report{}

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{ReportFile: reportFile}, report))
	require.NoError(t, report.Write(reportFile))

	after, err := os.ReadFile(api)
	require.NoError(t, err)

	text := string(after)

	// The generated second methods take the new arguments, and send them only when set.
	mutation := between(text, "func (a *Widgets) WidgetCreateWithAdditionalArguments(", "type WidgetCreateWithAdditionalArgumentsQueryResponse")
	assert.Contains(t, mutation, "tag *string,")
	assert.Contains(t, mutation, "delete(vars, \"tag\")")
	assert.Contains(t, text, "$tag: String")

	endpoint := text[strings.Index(text, "func (a *Widgets) GetWidgetWithAdditionalArguments("):]
	assert.Contains(t, endpoint, "limit *int,")
	assert.Contains(t, endpoint, "$limit: Int")

	// The base methods are exactly as they were.
	for _, name := range []string{"WidgetCreate", "GetWidget"} {
		assert.Equal(t,
			between(string(before), "func (a *Widgets) "+name+"(", "func (a *Widgets) "+name+"WithContext("),
			between(text, "func (a *Widgets) "+name+"(", "func (a *Widgets) "+name+"WithContext("))
	}

	assert.NotContains(t, between(text, "func (a *Widgets) WidgetCreate(", "func (a *Widgets) WidgetCreateWithAdditionalArguments("), "tag")
	assert.NotContains(t, between(text, "func (a *Widgets) GetWidget(", "func (a *Widgets) GetWidgetWithAdditionalArguments("), "limit")

	// The regenerated declarations are what the key asks for, not changes to existing code.
	p := readReport(t, reportFile)["widgets"]
	require.NotNil(t, p)
	assert.Empty(t, p.ChangedExisting)
	assert.Empty(t, p.Kept)
	assert.Contains(t, string(p.Derived), `"regenerated": true`)

	// A hand edit of the sibling in the generated file is generator output too: it is generated again.
	replaceInFile(t, api, "{ widgetCreateWithAdditionalArguments: widgetCreate(", "{ created: widgetCreate(")

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	stable, err := os.ReadFile(api)
	require.NoError(t, err)
	assert.Equal(t, text, string(stable))

	// Any other existing declaration that changes still counts.
	for _, ty := range s.Types {
		if ty.Name == "Widget" {
			ty.Fields[1].Type = schema.TypeRef{Kind: schema.KindList, OfType: &schema.TypeRef{Kind: schema.KindScalar, Name: "Int"}}
		}
	}

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{ReportFile: reportFile}, report))
	require.NoError(t, report.Write(reportFile))

	changed := readReport(t, reportFile)["widgets"].ChangedExisting
	require.NotEmpty(t, changed)

	for _, c := range changed {
		assert.NotContains(t, c.Name, config.AdditionalArgumentsSuffix)
	}
}

func TestGenerate_AdditionalArgumentsMethodInAHandWrittenFileIsKeptWhenTheSchemaGainsArguments(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "widgets")
	cfg := widgetConfig(t, dir)
	s := widgetSchemaWithExpand()

	firstGeneration(t, dir, cfg, s)

	// No generated banner: hand-written, even though it sits in a file of the package.
	byHand := "package widgets\n\nimport \"context\"\n\n" +
		"func (a *Widgets) WidgetCreateWithAdditionalArguments(name string, note *string) (*Widget, error) {\n\treturn nil, nil\n}\n\n" +
		"func (a *Widgets) GetWidgetWithAdditionalArguments(id string, expand *bool) (*Widget, error) {\n\treturn a.GetWidgetWithAdditionalArgumentsWithContext(context.Background(), id, expand)\n}\n\n" +
		"func (a *Widgets) GetWidgetWithAdditionalArgumentsWithContext(ctx context.Context, id string, expand *bool) (*Widget, error) {\n\treturn nil, nil\n}\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "widgets_api_.go"), []byte(byHand), 0o600))

	cfg.Packages[0].Mutations[0].AdditionalArgumentsMethod = true
	cfg.Packages[0].Queries[0].Endpoints[0].AdditionalArgumentsMethod = true

	s.MutationType.Fields[0].Args = append(s.MutationType.Fields[0].Args, schema.Field{Name: "tag", Type: ref(schema.KindScalar, "String")})

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	out, err := os.ReadFile(filepath.Join(dir, "widgets_api.go"))
	require.NoError(t, err)
	assert.NotContains(t, string(out), config.AdditionalArgumentsSuffix)

	kept, err := os.ReadFile(filepath.Join(dir, "widgets_api_.go"))
	require.NoError(t, err)
	assert.Equal(t, byHand, string(kept))
}

func TestGenerate_UpdateExistingGeneratesTheDocumentAgain(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "widgets")
	cfg := widgetConfig(t, dir)
	s := widgetSchemaWithExpand()

	firstGeneration(t, dir, cfg, s)

	// The document is hand-shaped: an alias, which the generator does not write.
	api := filepath.Join(dir, "widgets_api.go")
	replaceInFile(t, api, "{ widgetCreate(", "{ created: widgetCreate(")

	// Without update_existing the existing method and its document stay as they are.
	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	kept, err := os.ReadFile(api)
	require.NoError(t, err)
	assert.Contains(t, string(kept), "created: widgetCreate(")
	assert.NotContains(t, string(kept), "$note")

	// With it, the method takes the schema's signature and the document is the generator's, so it
	// declares every variable the method sends.
	cfg.Packages[0].Mutations[0].UpdateExisting = true
	cfg.Packages[0].Mutations[0].IncludeOptionalArguments = true

	report := Report{}
	reportFile := filepath.Join(t.TempDir(), "report.json")

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{ReportFile: reportFile}, report))
	require.NoError(t, report.Write(reportFile))

	updated, err := os.ReadFile(api)
	require.NoError(t, err)

	text := string(updated)
	assert.Contains(t, text, "note *string,")
	assert.Contains(t, text, "$note: String")
	assert.NotContains(t, text, "created: widgetCreate(")

	p := readReport(t, reportFile)["widgets"]
	require.NotNil(t, p)
	assert.NotContains(t, p.Kept, "WidgetCreateMutation")
	assert.NotContains(t, p.Kept, "Widgets.WidgetCreate")
}

// shopSchema has an endpoint, actor.item, that returns an interface whose implementations
// declare kind with different nullability, which GraphQL does not accept under one name.
func shopSchema() *schema.Schema {
	nonNull := func(r schema.TypeRef) schema.TypeRef { return schema.TypeRef{Kind: schema.KindNonNull, OfType: &r} }

	return &schema.Schema{
		MutationType: &schema.Type{Name: "RootMutationType", Kind: schema.KindObject},
		Types: []*schema.Type{
			{Name: "RootQueryType", Kind: schema.KindObject, Fields: []schema.Field{{Name: "actor", Type: ref(schema.KindObject, "Actor")}}},
			{Name: "Actor", Kind: schema.KindObject, Fields: []schema.Field{{Name: "item", Type: ref(schema.KindInterface, "Item")}}},
			{
				Name: "Item", Kind: schema.KindInterface,
				Fields:        []schema.Field{{Name: "id", Type: ref(schema.KindScalar, "ID")}},
				PossibleTypes: []schema.TypeRef{ref(schema.KindObject, "BetaItem"), ref(schema.KindObject, "AlphaItem")},
			},
			{Name: "AlphaItem", Kind: schema.KindObject, Interfaces: []schema.TypeRef{ref(schema.KindInterface, "Item")}, Fields: []schema.Field{
				{Name: "id", Type: ref(schema.KindScalar, "ID")},
				{Name: "kind", Type: ref(schema.KindENUM, "Kind")},
			}},
			{Name: "BetaItem", Kind: schema.KindObject, Interfaces: []schema.TypeRef{ref(schema.KindInterface, "Item")}, Fields: []schema.Field{
				{Name: "id", Type: ref(schema.KindScalar, "ID")},
				{Name: "kind", Type: nonNull(ref(schema.KindENUM, "Kind"))},
			}},
			{Name: "Kind", Kind: schema.KindENUM, EnumValues: []schema.EnumValue{{Name: "SMALL"}, {Name: "LARGE"}}},
			{Name: "ID", Kind: schema.KindScalar},
		},
	}
}

func shopConfig(t *testing.T, dir string) *config.Config {
	t.Helper()

	cfg := widgetConfig(t, dir)
	cfg.Packages[0] = config.PackageConfig{
		Name:       "shop",
		Path:       dir,
		Generators: []string{"typegen", "nerdgraphclient"},
		Queries: []config.Query{{
			Path:      []string{"actor"},
			Endpoints: []config.EndpointConfig{{Name: "item", MaxQueryFieldDepth: 2}},
		}},
		Types: []config.TypeConfig{{Name: "Item"}},
	}

	return cfg
}

func TestGenerate_ConflictingFieldsOfImplementationsGetAnAlias(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shop")
	cfg := shopConfig(t, dir)
	s := shopSchema()

	require.NoError(t, generateAndReview("shop", cfg, s, GeneratorOptions{}, Report{}))

	types, err := os.ReadFile(filepath.Join(dir, "types.go"))
	require.NoError(t, err)

	api, err := os.ReadFile(filepath.Join(dir, "shop_api.go"))
	require.NoError(t, err)

	// The first implementation to select the field keeps its name, the second selects it under an
	// alias that its struct is tagged with.
	assert.Contains(t, string(types), "Kind Kind `json:\"kind,omitempty\"`")
	assert.Contains(t, string(types), "Kind Kind `json:\"betaItemKind\"`")
	assert.Contains(t, string(api), "... on BetaItem {\n\t\t__typename\n\t\tbetaItemKind: kind\n")
	assert.Contains(t, string(api), "... on AlphaItem {\n\t\t__typename\n\t\tkind\n")

	assert.Nil(t, s.Aliases, "the schema is shared by every package: nothing is left set")
	assert.Empty(t, cfg.Packages[0].AutoFieldAliases, "nothing leaks into the configuration")

	// A second run finds the aliases in the code it wrote and writes them again.
	require.NoError(t, generateAndReview("shop", cfg, s, GeneratorOptions{}, Report{}))

	again, err := os.ReadFile(filepath.Join(dir, "shop_api.go"))
	require.NoError(t, err)
	assert.Equal(t, string(api), string(again))
}

func TestGenerate_AliasOfTheExistingCodeIsKept(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shop")
	cfg := shopConfig(t, dir)
	s := shopSchema()

	require.NoError(t, generateAndReview("shop", cfg, s, GeneratorOptions{}, Report{}))

	// By hand: another alias, in the struct and in the document.
	replaceInFile(t, filepath.Join(dir, "types.go"), `json:"betaItemKind"`, `json:"bKind"`)
	replaceInFile(t, filepath.Join(dir, "shop_api.go"), "betaItemKind: kind", "bKind: kind")

	report := Report{}
	reportFile := filepath.Join(t.TempDir(), "report.json")

	require.NoError(t, generateAndReview("shop", cfg, s, GeneratorOptions{ReportFile: reportFile}, report))
	require.NoError(t, report.Write(reportFile))

	types, err := os.ReadFile(filepath.Join(dir, "types.go"))
	require.NoError(t, err)

	api, err := os.ReadFile(filepath.Join(dir, "shop_api.go"))
	require.NoError(t, err)

	assert.Contains(t, string(types), `json:"bKind"`)
	assert.Contains(t, string(api), "bKind: kind")
	assert.NotContains(t, string(api), "betaItemKind")

	p := readReport(t, reportFile)["shop"]
	require.NotNil(t, p)
	assert.Empty(t, p.ChangedExisting)
	assert.Empty(t, p.Kept, "the document says what the generator writes, so it is not kept as a hand edit")
	assert.Contains(t, string(p.Derived), "bKind")
	assert.Empty(t, cfg.Packages[0].Types[0].Fields, "nothing derived leaks into the configuration")
}

func TestGenerate_ExistingFieldNamesAreNotAliased(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shop")
	cfg := shopConfig(t, dir)
	s := shopSchema()

	// The package was written before the conflict was known: AlphaItem has kind under its own name,
	// and so has BetaItem, in the code a person kept.
	require.NoError(t, generateAndReview("shop", cfg, s, GeneratorOptions{}, Report{}))
	replaceInFile(t, filepath.Join(dir, "types.go"), `json:"betaItemKind"`, `json:"kind"`)
	replaceInFile(t, filepath.Join(dir, "shop_api.go"), "betaItemKind: kind", "kind")

	report := Report{}
	reportFile := filepath.Join(t.TempDir(), "report.json")

	require.NoError(t, generateAndReview("shop", cfg, s, GeneratorOptions{ReportFile: reportFile}, report))
	require.NoError(t, report.Write(reportFile))

	types, err := os.ReadFile(filepath.Join(dir, "types.go"))
	require.NoError(t, err)

	assert.NotContains(t, string(types), "betaItemKind")
	assert.Empty(t, readReport(t, reportFile)["shop"].ChangedExisting)
}

func TestGenerate_AcceptTypeChanges(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "widgets")
	cfg := widgetConfig(t, dir)
	cfg.Packages[0].Mutations = cfg.Packages[0].Mutations[:1]
	s := widgetSchema()

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	// By hand: a pointer, which stays whatever the schema does.
	replaceInFile(t, filepath.Join(dir, "types.go"), "Name string", "Name *string")

	// The schema turns size into a list of strings and drops name, which stays (keep_removed_fields).
	for _, typ := range s.Types {
		if typ.Name == "Widget" {
			listOf := schema.TypeRef{Kind: schema.KindList, OfType: &schema.TypeRef{Kind: schema.KindScalar, Name: "String"}}
			typ.Fields = []schema.Field{{Name: "size", Type: listOf}, {Name: "extra", Type: ref(schema.KindScalar, "String")}}
		}
	}

	run := func(accept bool) *PackageReport {
		// Each run starts from the same code.
		cfg := *cfg
		cfg.Packages = []config.PackageConfig{cfg.Packages[0]}
		cfg.Packages[0].AcceptTypeChanges = accept

		report := Report{}
		reportFile := filepath.Join(t.TempDir(), "report.json")

		require.NoError(t, generateAndReview("widgets", &cfg, s, GeneratorOptions{ReportFile: reportFile}, report))
		require.NoError(t, report.Write(reportFile))

		return readReport(t, reportFile)["widgets"]
	}

	before, err := os.ReadFile(filepath.Join(dir, "types.go"))
	require.NoError(t, err)

	refused := run(false)

	var names []string
	for _, c := range refused.ChangedExisting {
		names = append(names, c.Name)
	}

	assert.Equal(t, []string{"Widget.Size"}, names, "the list change is refused; the dropped field is kept")
	assert.Empty(t, refused.AcceptedChanges)

	// Start again from the code before the first run.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "types.go"), before, 0o600))

	accepted := run(true)

	assert.Empty(t, accepted.ChangedExisting)

	got := map[string]codegenChange{}
	for _, c := range accepted.AcceptedChanges {
		got[c.Name] = codegenChange{c.Before, c.After}
	}

	assert.Equal(t, map[string]codegenChange{
		"Widget.Size": {"int `json:\"size,omitempty\"`", "[]string `json:\"size,omitempty\"`"},
	}, got)

	after, err := os.ReadFile(filepath.Join(dir, "types.go"))
	require.NoError(t, err)

	assert.Contains(t, string(after), "[]string `json:\"size,omitempty\"`")
	assert.Contains(t, string(after), "Name *string", "a dropped field is not an accepted change: it is kept")
	assert.Contains(t, string(after), "Not in the NerdGraph schema")
}

type codegenChange struct{ before, after string }
