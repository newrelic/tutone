package generate

import (
	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/newrelic/tutone/internal/util"
	"github.com/newrelic/tutone/pkg/fetch"
)

const (
	DefaultGenerateOutputFile = "types.go"
)

var (
	packageName            string
	packageNames           []string
	refetch                bool
	includeIntegrationTest bool
	reportFile             string
)

var Command = &cobra.Command{
	Use:   "generate",
	Short: "Generate code from GraphQL Schema",
	Long: `Generate code from GraphQL Schema

The generate command will generate code based on the
configured types in your .tutone.yml configuration file.
Use the --refetch flag when new types have been added to
your upstream GraphQL schema to ensure your generated code
is up to date with your configured GraphQL API.
`,
	Example: "tutone generate --config .tutone.yml",
	// Bound here, when generate runs: fetch's init binds the same key to fetch's --schema flag, and the
	// last binding wins.
	PreRunE: func(cmd *cobra.Command, args []string) error {
		return viper.BindPFlag("cache.schema_file", cmd.Flags().Lookup("schema"))
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true // flag mistakes, which need the usage text, are reported before RunE

		return Generate(GeneratorOptions{
			PackageName:            packageName,
			PackageNames:           packageNames,
			Refetch:                refetch,
			IncludeIntegrationTest: includeIntegrationTest,
			ReportFile:             reportFile,
		})
	},
}

func init() {
	Command.Flags().StringVarP(&packageName, "package", "p", "", "Go package name for the generated files")
	Command.Flags().StringSliceVar(&packageNames, "packages", []string{}, "List of package names to generate. Example: --packages=package1,package2")

	Command.Flags().StringP("schema", "s", fetch.DefaultSchemaCacheFile, "Schema file to read from")

	Command.Flags().String("types", DefaultGenerateOutputFile, "Output file for generated types")
	util.LogIfError(log.ErrorLevel, viper.BindPFlag("generate.type_file", Command.Flags().Lookup("types")))

	Command.Flags().BoolVar(&refetch, "refetch", false, "Force a refetch of your GraphQL schema to ensure the generated types are up to date.")
	Command.Flags().StringVar(&reportFile, "report", "", "Write a JSON report of the run to this file: for each package, the hand-written code a regeneration must keep and the exported declarations whose signature or shape changed. See docs/package-schema.md.")
	Command.Flags().BoolVar(&includeIntegrationTest, "include-integration-test", false, "Generate a basic scaffolded integration test file for the associated package.")
}
