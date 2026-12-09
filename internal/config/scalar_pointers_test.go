package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"gopkg.in/yaml.v2"
)

func TestPackageConfig_OptionalScalarPointersEnabled(t *testing.T) {
	t.Parallel()

	parse := func(doc string) *PackageConfig {
		var c PackageConfig

		assert.NoError(t, yaml.Unmarshal([]byte(doc), &c))

		return &c
	}

	assert.False(t, parse("name: a\n").OptionalScalarPointersEnabled(), "off when it is not known that the existing shapes are kept")
	assert.True(t, (&PackageConfig{KeepsExistingShapes: true}).OptionalScalarPointersEnabled(), "on by default when the generation keeps the existing shapes")
	assert.True(t, parse("optional_scalar_pointers: true\n").OptionalScalarPointersEnabled(), "an explicit setting wins")
	assert.False(t, (&PackageConfig{KeepsExistingShapes: true, OptionalScalarPointers: boolRef(false)}).OptionalScalarPointersEnabled())
	assert.False(t, parse("optional_scalar_pointers: false\n").OptionalScalarPointersEnabled())

	var nilConfig *PackageConfig

	assert.False(t, nilConfig.OptionalScalarPointersEnabled())
}

func TestPackageConfig_DecodedElsewhere(t *testing.T) {
	t.Parallel()

	var nilConfig *PackageConfig

	assert.False(t, nilConfig.DecodedElsewhere("X"))
	assert.False(t, nilConfig.KeepsFieldName("X", "f"))

	unknown := &PackageConfig{}

	assert.False(t, unknown.DecodedElsewhere("DashboardEntityOutline"), "unknown which types the package writes: as before")
	assert.False(t, unknown.KeepsFieldName("DashboardEntityOutline", "createdAt"))

	known := &PackageConfig{
		OwnTypes:           map[string]bool{"Local": true},
		ExistingFieldNames: map[string]map[string]bool{"Local": {"createdAt": true}},
	}

	assert.True(t, known.DecodedElsewhere("DashboardEntityOutline"), "its struct is another package's")
	assert.True(t, known.KeepsFieldName("DashboardEntityOutline", "createdAt"))
	assert.False(t, known.DecodedElsewhere("Local"))
	assert.False(t, known.KeepsFieldName("Local", "updatedAt"), "a type the package writes is aliased as before")
	assert.True(t, known.KeepsFieldName("Local", "createdAt"), "and an existing field keeps its name as before")
}

func TestPackageConfig_HasExistingMethod(t *testing.T) {
	t.Parallel()

	var nilConfig *PackageConfig

	assert.False(t, nilConfig.HasExistingMethod("A"))
	assert.False(t, (&PackageConfig{}).HasExistingMethod("A"))
	assert.True(t, (&PackageConfig{ExistingMethods: map[string]bool{"A": true}}).HasExistingMethod("A"))
	assert.False(t, (&PackageConfig{ExistingMethods: map[string]bool{"A": true}}).HasExistingMethod("B"))
}

func boolRef(b bool) *bool { return &b }
