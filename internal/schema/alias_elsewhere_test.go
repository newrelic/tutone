//go:build unit
// +build unit

package schema

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/newrelic/tutone/internal/config"
)

// The fields of an implementation whose struct another package writes keep their name, so the
// implementation that this package writes takes the alias, and when none is written here no
// field is aliased.
func TestDetectFieldConflicts_ImplementationsDecodedByAnotherPackageKeepTheirNames(t *testing.T) {
	t.Parallel()

	t.Run("every implementation is written elsewhere", func(t *testing.T) {
		t.Parallel()

		s := conflictSchema()
		pkg := conflictPackage()
		pkg.OwnTypes = map[string]bool{"Shop": true}
		s.Aliases = pkg

		assert.Empty(t, s.DetectFieldConflicts(pkg))
	})

	t.Run("one implementation is written here", func(t *testing.T) {
		t.Parallel()

		s := conflictSchema()
		pkg := conflictPackage()
		pkg.OwnTypes = map[string]bool{"ShopAlphaItem": true}
		s.Aliases = pkg

		assert.Equal(t, map[string]map[string]string{"ShopAlphaItem": {"kind": "alphaItemKind"}}, s.DetectFieldConflicts(pkg))
	})

	t.Run("the types the package writes are not known", func(t *testing.T) {
		t.Parallel()

		s := conflictSchema()
		pkg := conflictPackage()
		s.Aliases = pkg

		assert.Equal(t, map[string]map[string]string{"ShopBetaGadgetItem": {"kind": "betaGadgetItemKind"}}, s.DetectFieldConflicts(pkg), "the same as without the setting")
	})
}

var _ = config.PackageConfig{}
