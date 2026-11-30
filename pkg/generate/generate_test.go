package generate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/newrelic/tutone/internal/config"
	"github.com/newrelic/tutone/internal/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var alphaAndBeta = []config.PackageConfig{{Name: "alpha"}, {Name: "beta"}}

func TestPackagesToGenerate_NoPackageFlags(t *testing.T) {
	t.Parallel()

	// What a run with neither flag passes: the --packages default.
	assert.Equal(t, []string{"alpha", "beta"}, packagesToGenerate(GeneratorOptions{PackageNames: []string{}}, alphaAndBeta))
	assert.Equal(t, []string{"alpha", "beta"}, packagesToGenerate(GeneratorOptions{}, alphaAndBeta))
}

func TestPackagesToGenerate_Packages(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"beta", "alpha"}, packagesToGenerate(GeneratorOptions{PackageNames: []string{"beta", "alpha"}}, alphaAndBeta))
}

func TestPackagesToGenerate_PackageWins(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"beta"}, packagesToGenerate(GeneratorOptions{PackageName: "beta", PackageNames: []string{"alpha"}}, alphaAndBeta))
}

func TestGenerate_NewOperationThatCannotBeGeneratedFails(t *testing.T) {
	// A new operation: its types are not in the schema, its path is not, its field is not.
	cases := map[string]func(p *config.PackageConfig){
		"types not in the schema": func(p *config.PackageConfig) {
			p.Mutations = append(p.Mutations, config.MutationConfig{Name: "gadgetCreate"})
		},
		"path not in the schema": func(p *config.PackageConfig) {
			p.Queries = append(p.Queries, config.Query{Path: []string{"actor", "nowhere"}, Endpoints: []config.EndpointConfig{{Name: "thing"}}})
		},
		"field not on the type": func(p *config.PackageConfig) {
			p.Queries[0].Endpoints = append(p.Queries[0].Endpoints, config.EndpointConfig{Name: "gizmo"})
		},
		"no such mutation": func(p *config.PackageConfig) {
			p.Mutations = append(p.Mutations, config.MutationConfig{Name: "noSuchMutation"})
		},
	}

	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "widgets")
			cfg := widgetConfig(t, dir)
			cfg.Packages[0].Mutations = cfg.Packages[0].Mutations[:1]
			change(&cfg.Packages[0])

			err := generateAndReview("widgets", cfg, widgetSchema(), GeneratorOptions{}, Report{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "package widgets")
			assert.Contains(t, err.Error(), "cannot generate 1 operation")
		})
	}
}

func TestGenerate_ExistingOperationThatCannotBeGeneratedIsKept(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "widgets")
	cfg := widgetConfig(t, dir)
	cfg.Packages[0].Mutations = cfg.Packages[0].Mutations[:1]

	require.NoError(t, generateAndReview("widgets", cfg, widgetSchema(), GeneratorOptions{}, Report{}))

	// The code has methods for a mutation the schema cannot resolve and for one it dropped.
	api := filepath.Join(dir, "widgets_api.go")
	appendToFile(t, api, "\nfunc (a *Widgets) GadgetCreate(g int) {}\n\nfunc (a *Widgets) GadgetCreateWithContext(ctx int, g int) { _ = gadgetCreateMutation }\n\nconst gadgetCreateMutation = ``\n\nfunc (a *Widgets) GoneMutation() {}\n")

	cfg.Packages[0].Mutations = append(cfg.Packages[0].Mutations, config.MutationConfig{Name: "gadgetCreate"}, config.MutationConfig{Name: "goneMutation"})

	report := Report{}
	require.NoError(t, generateAndReview("widgets", cfg, widgetSchema(), GeneratorOptions{ReportFile: filepath.Join(t.TempDir(), "r.json")}, report))
	assert.Contains(t, report["widgets"].Kept, "Widgets.GadgetCreate")
}

func appendToFile(t *testing.T, file, text string) {
	t.Helper()

	b, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, append(b, text...), 0o600))
}

func TestGenerate_PositionalStructLiteralKeepsTheExistingFields(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "widgets")
	cfg := widgetConfig(t, dir)
	cfg.Packages[0].Mutations = cfg.Packages[0].Mutations[:1]
	s := widgetSchema()

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{}, Report{}))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "build.go"), []byte("package widgets\n\nfunc build() Widget {\n\treturn Widget{\"a\", 1}\n}\n"), 0o600))

	// The schema adds a field to Widget.
	for _, typ := range s.Types {
		if typ.Name == "Widget" {
			typ.Fields = append(typ.Fields, schema.Field{Name: "color", Type: ref(schema.KindScalar, "String")})
		}
	}

	report := Report{}
	reportFile := filepath.Join(t.TempDir(), "r.json")

	require.NoError(t, generateAndReview("widgets", cfg, s, GeneratorOptions{ReportFile: reportFile}, report))

	types, err := os.ReadFile(filepath.Join(dir, "types.go"))
	require.NoError(t, err)
	assert.NotContains(t, string(types), "Color")

	p := report["widgets"]
	require.NotNil(t, p)
	assert.Contains(t, p.Kept, "Widget")
	require.Len(t, p.KeptReasons["Widget"], 1)
	assert.Contains(t, p.KeptReasons["Widget"][0], "build.go:4")
}
