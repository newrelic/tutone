package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadConfig_FieldOptionsAndExcludedArguments(t *testing.T) {
	t.Parallel()

	yml := `
packages:
  - name: logconfigurations
    types:
      - name: LogConfigurationsUpdateDataPartitionRuleInput
        fields:
          - name: enabled
            pointer: true
            omitempty: false
            go_type: "*bool"
            go_name: Enabled
    mutations:
      - name: entityManagementDelete
        exclude_arguments: [version]
`

	path := filepath.Join(t.TempDir(), "tutone.yml")
	require.NoError(t, os.WriteFile(path, []byte(yml), 0o600))

	cfg, err := LoadConfig(path)
	require.NoError(t, err)
	require.Len(t, cfg.Packages, 1)

	tc := cfg.Packages[0].GetTypeConfigByName("LogConfigurationsUpdateDataPartitionRuleInput")
	require.NotNil(t, tc)

	fc := tc.GetFieldConfig("enabled")
	require.NotNil(t, fc)
	require.NotNil(t, fc.Pointer)
	assert.True(t, *fc.Pointer)
	require.NotNil(t, fc.OmitEmpty)
	assert.False(t, *fc.OmitEmpty)
	assert.Equal(t, "*bool", fc.GoType)
	assert.Equal(t, "Enabled", fc.GoName)

	assert.Nil(t, tc.GetFieldConfig("missing"))
	assert.Equal(t, []string{"version"}, cfg.Packages[0].Mutations[0].ExcludeArguments)
}

func TestTypeConfig_GetFieldConfig_NilReceiver(t *testing.T) {
	t.Parallel()

	var tc *TypeConfig
	assert.Nil(t, tc.GetFieldConfig("x"))
}

func TestLoadConfig_FieldAliasAndAcceptTypeChanges(t *testing.T) {
	t.Parallel()

	yml := `
packages:
  - name: fleetcontrol
    accept_type_changes: true
    types:
      - name: EntityManagementAgentConfigurationEntity
        fields:
          - name: managedEntityType
            alias: agentConfigurationManagedEntityType
`

	path := filepath.Join(t.TempDir(), "tutone.yml")
	require.NoError(t, os.WriteFile(path, []byte(yml), 0o600))

	cfg, err := LoadConfig(path)
	require.NoError(t, err)

	pkg := cfg.Packages[0]
	assert.True(t, pkg.AcceptTypeChanges)
	assert.Equal(t, "agentConfigurationManagedEntityType", pkg.FieldAlias("EntityManagementAgentConfigurationEntity", "managedEntityType"))
	assert.Empty(t, pkg.FieldAlias("EntityManagementAgentConfigurationEntity", "name"))
	assert.Empty(t, pkg.FieldAlias("EntityManagementFleetEntity", "managedEntityType"))
}

func TestPackageConfig_FieldAlias(t *testing.T) {
	t.Parallel()

	var nilPkg *PackageConfig

	assert.Empty(t, nilPkg.FieldAlias("A", "x"))
	assert.False(t, nilPkg.KeepsFieldName("A", "x"))

	pkg := &PackageConfig{
		Types: []TypeConfig{
			{Name: "A", Fields: []FieldConfig{{Name: "x", Alias: "aX"}}},
			// Only the first entry of a type is read.
			{Name: "A", Fields: []FieldConfig{{Name: "y", Alias: "aY"}}},
		},
		AutoFieldAliases:   map[string]map[string]string{"A": {"x": "chosenX", "y": "chosenY"}, "B": {"x": "bX"}},
		ExistingFieldNames: map[string]map[string]bool{"B": {"z": true}},
	}

	assert.Equal(t, "aX", pkg.FieldAlias("A", "x"), "a configured alias wins over a chosen one")
	assert.Equal(t, "chosenY", pkg.FieldAlias("A", "y"))
	assert.Equal(t, "bX", pkg.FieldAlias("B", "x"))
	assert.True(t, pkg.KeepsFieldName("B", "z"))
	assert.False(t, pkg.KeepsFieldName("B", "x"))
}
