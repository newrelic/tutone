package config

import (
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v2"
)

func TestLoadConfig(t *testing.T) {
	t.Parallel()

	config, err := LoadConfig("doesnotexist")
	assert.Error(t, err)
	assert.Nil(t, config)

	config, err = LoadConfig("../../testdata/goodConfig_fixture.yml")
	assert.NoError(t, err)
	assert.NotNil(t, config)

	expected := &Config{
		LogLevel: "trace",
		Endpoint: "https://api222.newrelic.com/graphql",
		Auth: AuthConfig{
			Header: "Api-Key",
			EnvVar: "NEW_RELIC_API_KEY",
		},
		Cache: CacheConfig{
			Enable:     false,
			SchemaFile: "testing.schema.json",
		},
		Packages: []PackageConfig{
			{
				Name:       "alerts",
				Path:       "pkg/alerts",
				ImportPath: "github.com/newrelic/newrelic-client-go/pkg/alerts",
				Types: []TypeConfig{
					{
						Name: "AlertsMutingRuleConditionInput",
					},
					{
						Name:                  "AlertsPolicy",
						GenerateStructGetters: true,
					},
					{
						Name:              "ID",
						FieldTypeOverride: "string",
						SkipTypeCreate:    true,
					},
					{
						Name: "InterfaceImplementation",
						InterfaceMethods: []string{
							"Get() string",
						},
					},
				},
				Generators: []string{"typegen"},
				Queries: []Query{
					{
						Path: []string{
							"actor",
							"cloud",
						},
						Endpoints: []EndpointConfig{
							{
								Name:               "linkedAccounts",
								MaxQueryFieldDepth: 2,
								IncludeArguments:   []string{"provider"},
								ExcludeFields:      []string{"updatedAt"},
							},
						},
					},
				},
				Mutations: []MutationConfig{
					{
						Name:               "cloudConfigureIntegration",
						MaxQueryFieldDepth: 1,
					},
					{
						Name:               "cloudLinkAccount",
						MaxQueryFieldDepth: 1,
						ArgumentTypeOverrides: map[string]string{
							"accountId": "Int!",
							"accounts":  "CloudLinkCloudAccountsInput!",
						},
						ExcludeFields: []string{"updatedAt"},
					},
				},
			},
		},
		Generators: []GeneratorConfig{
			{
				Name: "typegen",
				// DestinationFile:
				// TemplateDir:
				FileName: "types.go",
				// TemplateName:
			},
		},
	}

	assert.Equal(t, config, expected)
}

func TestPackageConfig_GeneratesClient(t *testing.T) {
	t.Parallel()

	assert.True(t, (&PackageConfig{Generators: []string{"typegen", "nerdgraphclient"}}).GeneratesClient())
	assert.True(t, (&PackageConfig{Generators: []string{"nerdgraphclient"}}).GeneratesClient())
	assert.False(t, (&PackageConfig{Generators: []string{"typegen"}}).GeneratesClient())
	assert.False(t, (&PackageConfig{}).GeneratesClient())
}

func endpointPackage() *PackageConfig {
	return &PackageConfig{
		Name: "notifications",
		Queries: []Query{
			{Path: []string{"actor", "account", "aiNotifications"}, Endpoints: []EndpointConfig{{Name: "destinations"}, {Name: "channels"}}},
			{Path: []string{"actor", "organization", "aiNotifications"}, Endpoints: []EndpointConfig{{Name: "destinations"}, {Name: "channels"}}},
		},
	}
}

func TestAssignScopedMethodNames(t *testing.T) {
	t.Parallel()

	pkg := endpointPackage()
	original := endpointPackage()

	got := pkg.AssignScopedMethodNames()

	assert.Len(t, got, 4)
	assert.Equal(t, "GetDestinationsAccount", pkg.Queries[0].Endpoints[0].MethodName)
	assert.Equal(t, "GetChannelsAccount", pkg.Queries[0].Endpoints[1].MethodName)
	assert.Equal(t, "GetDestinationsOrganization", pkg.Queries[1].Endpoints[0].MethodName)
	assert.Equal(t, "GetChannelsOrganization", pkg.Queries[1].Endpoints[1].MethodName)
	assert.Empty(t, pkg.EndpointCollisions())

	// The config the package was copied from is not touched.
	assert.Equal(t, original.Queries, endpointPackage().Queries)
}

func TestAssignScopedMethodNames_ExplicitAndDerivedNamesWin(t *testing.T) {
	t.Parallel()

	pkg := endpointPackage()
	pkg.Queries[0].Endpoints[0].MethodName = "GetDestinationsAccount"
	// The account variant of channels is the existing GetChannels, so only the other is named.
	pkg.Queries[0].Endpoints[1].MethodName = "GetChannels"
	pkg.Queries[1].Endpoints[0].MethodName = "ListOrgDestinations"

	pkg.AssignScopedMethodNames()

	assert.Equal(t, "GetDestinationsAccount", pkg.Queries[0].Endpoints[0].MethodName)
	assert.Equal(t, "GetChannels", pkg.Queries[0].Endpoints[1].MethodName)
	assert.Equal(t, "ListOrgDestinations", pkg.Queries[1].Endpoints[0].MethodName)
	assert.Equal(t, "GetChannelsOrganization", pkg.Queries[1].Endpoints[1].MethodName)
}

func TestAssignScopedMethodNames_NothingToDo(t *testing.T) {
	t.Parallel()

	pkg := &PackageConfig{Queries: []Query{
		{Path: []string{"actor", "account"}, Endpoints: []EndpointConfig{{Name: "a"}}},
		{Path: []string{"actor", "organization"}, Endpoints: []EndpointConfig{{Name: "b"}}},
	}}

	assert.Empty(t, pkg.AssignScopedMethodNames())
	assert.Empty(t, pkg.Queries[0].Endpoints[0].MethodName)

	// Endpoints kept as they are take no part.
	kept := endpointPackage()
	kept.Queries[0].Endpoints[0].KeepExisting = true
	kept.Queries[0].Endpoints[1].KeepExisting = true
	kept.Queries[1].Endpoints[0].KeepExisting = true
	kept.Queries[1].Endpoints[1].KeepExisting = true

	assert.Empty(t, kept.AssignScopedMethodNames())

	// The same path twice cannot be told apart: the duplicate stays an error for the generator.
	same := &PackageConfig{Queries: []Query{
		{Path: []string{"actor"}, Endpoints: []EndpointConfig{{Name: "x"}}},
		{Path: []string{"actor"}, Endpoints: []EndpointConfig{{Name: "x"}}},
	}}

	assert.Empty(t, same.AssignScopedMethodNames())
}

func TestAssignScopedMethodNames_UsesEveryPositionThatDiffers(t *testing.T) {
	t.Parallel()

	pkg := &PackageConfig{Queries: []Query{
		{Path: []string{"actor", "account", "x"}, Endpoints: []EndpointConfig{{Name: "items"}}},
		{Path: []string{"actor", "organization", "x"}, Endpoints: []EndpointConfig{{Name: "items"}}},
		{Path: []string{"actor", "account", "y"}, Endpoints: []EndpointConfig{{Name: "items"}}},
	}}

	pkg.AssignScopedMethodNames()

	assert.Equal(t, "GetItemsAccountX", pkg.Queries[0].Endpoints[0].MethodName)
	assert.Equal(t, "GetItemsOrganizationX", pkg.Queries[1].Endpoints[0].MethodName)
	assert.Equal(t, "GetItemsAccountY", pkg.Queries[2].Endpoints[0].MethodName)
}

func TestLoadConfig_DeriveFromExisting(t *testing.T) {
	t.Parallel()

	cfg, err := LoadConfig(writeConfig(t, "packages:\n  - name: on\n  - name: off\n    derive_from_existing: false\n  - name: yes\n    derive_from_existing: true\n"))
	require.NoError(t, err)

	assert.True(t, cfg.Packages[0].GetDeriveFromExisting(), "on by default")
	assert.False(t, cfg.Packages[1].GetDeriveFromExisting())
	assert.True(t, cfg.Packages[2].GetDeriveFromExisting())
}

func TestLoadConfig_TransientKeysAreNotConfig(t *testing.T) {
	t.Parallel()

	for _, key := range []string{"keep_names", "kept_operations", "template_only"} {
		_, err := LoadConfig(writeConfig(t, "packages:\n  - name: p\n    "+key+": [x]\n"))
		assert.Error(t, err, key)
	}
}

func TestPackageConfig_KeepsOperation(t *testing.T) {
	t.Parallel()

	p := PackageConfig{KeptOperations: []string{"mutation:a", "endpoint:b"}}

	assert.True(t, p.KeepsOperation("mutation:a"))
	assert.True(t, p.KeepsOperation("endpoint:b"))
	assert.False(t, p.KeepsOperation("mutation:b"))
}

func TestEndpointConfig_MethodNames(t *testing.T) {
	t.Parallel()

	m, c := EndpointConfig{Name: "linkedAccounts"}.MethodNames()
	assert.Equal(t, "GetLinkedAccounts", m)
	assert.Equal(t, "GetLinkedAccountsWithContext", c)

	m, c = EndpointConfig{Name: "destinations", MethodName: "GetDestinationsAccount", ContextMethodName: "Ctx"}.MethodNames()
	assert.Equal(t, "GetDestinationsAccount", m)
	assert.Equal(t, "Ctx", c)
}

func TestPackageConfig_OptionalInputPointersEnabled(t *testing.T) {
	t.Parallel()

	var unset, on, off PackageConfig

	assert.NoError(t, yaml.Unmarshal([]byte("name: a\n"), &unset))
	assert.NoError(t, yaml.Unmarshal([]byte("optional_input_pointers: true\n"), &on))
	assert.NoError(t, yaml.Unmarshal([]byte("optional_input_pointers: false\n"), &off))

	assert.True(t, unset.OptionalInputPointersEnabled(), "default is on")
	assert.True(t, on.OptionalInputPointersEnabled())
	assert.False(t, off.OptionalInputPointersEnabled())

	var nilConfig *PackageConfig

	assert.True(t, nilConfig.OptionalInputPointersEnabled())
}

func TestLoadConfig_UpdateExisting(t *testing.T) {
	// Not parallel: the hook is on the standard logger.
	hook := logtest.NewGlobal()
	t.Cleanup(hook.Reset)

	yml := `packages:
  - name: p
    mutations:
      - name: m
        update_existing: true
    queries:
      - path: [actor]
        endpoints:
          - name: e
            update_existing: true
            rename_arguments: {cursor: after}
`
	cfg, err := LoadConfig(writeConfig(t, yml))
	require.NoError(t, err)

	assert.True(t, cfg.Packages[0].Mutations[0].UpdateExisting)
	assert.True(t, cfg.Packages[0].Queries[0].Endpoints[0].UpdateExisting)
	assert.Equal(t, map[string]string{"cursor": "after"}, cfg.Packages[0].Queries[0].Endpoints[0].RenameArguments)
	assert.Empty(t, hook.AllEntries())

	hook.Reset()

	both := "packages:\n  - name: p\n    mutations:\n      - name: m\n        update_existing: true\n        keep_existing: true\n"
	_, err = LoadConfig(writeConfig(t, both))
	require.NoError(t, err)

	require.Len(t, hook.AllEntries(), 1)
	assert.Equal(t, log.WarnLevel, hook.LastEntry().Level)
	assert.Contains(t, hook.LastEntry().Message, "update_existing")
}

func TestLoadConfig_AdditionalArgumentsMethod(t *testing.T) {
	// Not parallel: the hook is on the standard logger.
	hook := logtest.NewGlobal()
	t.Cleanup(hook.Reset)

	yml := `packages:
  - name: p
    mutations:
      - name: m
        additional_arguments_method: true
    queries:
      - path: [actor]
        endpoints:
          - name: e
            additional_arguments_method: true
`
	cfg, err := LoadConfig(writeConfig(t, yml))
	require.NoError(t, err)

	assert.True(t, cfg.Packages[0].Mutations[0].AdditionalArgumentsMethod)
	assert.True(t, cfg.Packages[0].Queries[0].Endpoints[0].AdditionalArgumentsMethod)
	assert.Empty(t, hook.AllEntries())

	// update_existing and keep_existing win over it, which is worth a warning.
	for _, other := range []string{"update_existing", "keep_existing"} {
		hook.Reset()

		both := "packages:\n  - name: p\n    mutations:\n      - name: m\n        additional_arguments_method: true\n        " + other + ": true\n"
		_, err = LoadConfig(writeConfig(t, both))
		require.NoError(t, err)

		var warned bool

		for _, e := range hook.AllEntries() {
			warned = warned || (e.Level == log.WarnLevel && strings.Contains(e.Message, "additional_arguments_method"))
		}

		assert.True(t, warned, other)
	}
}

func TestEndpointConfig_AdditionalArgumentsEndpoint(t *testing.T) {
	t.Parallel()

	e := EndpointConfig{
		Name:                      "destinations",
		MethodName:                "GetDestinationsAccount",
		ContextMethodName:         "GetDestinationsWithContextAccount",
		MaxQueryFieldDepth:        4,
		ExcludeArguments:          []string{"sorter"},
		IncludeArguments:          []string{"cursor"},
		ArgumentGoTypes:           map[string]string{"cursor": "*string"},
		AdditionalArgumentsMethod: true,
	}

	got := e.AdditionalArgumentsEndpoint()

	method, ctxMethod := got.MethodNames()
	assert.Equal(t, "GetDestinationsAccountWithAdditionalArguments", method)
	assert.Equal(t, "GetDestinationsAccountWithAdditionalArgumentsWithContext", ctxMethod)
	assert.Equal(t, "destinations", got.Name)
	assert.Equal(t, 4, got.MaxQueryFieldDepth)
	assert.True(t, got.IncludeOptionalArguments, "every optional argument can be unset")
	assert.Equal(t, []string{"sorter"}, got.ExcludeArguments)
	assert.Equal(t, map[string]string{"cursor": "*string"}, got.ArgumentGoTypes)
	assert.Empty(t, got.IncludeArguments)
	assert.False(t, got.AdditionalArgumentsMethod, "the second method has no second method")

	// Its settings are its own.
	got.ExcludeArguments[0] = "other"
	got.ArgumentGoTypes["cursor"] = "int"
	assert.Equal(t, []string{"sorter"}, e.ExcludeArguments)
	assert.Equal(t, "*string", e.ArgumentGoTypes["cursor"])

	plain := EndpointConfig{Name: "things"}.AdditionalArgumentsEndpoint()
	method, _ = plain.MethodNames()
	assert.Equal(t, "GetThingsWithAdditionalArguments", method)
}
