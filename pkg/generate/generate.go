package generate

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"

	"github.com/newrelic/tutone/generators/command"
	"github.com/newrelic/tutone/generators/nerdgraphclient"
	"github.com/newrelic/tutone/generators/typegen"
	"github.com/newrelic/tutone/internal/codegen"
	"github.com/newrelic/tutone/internal/config"
	"github.com/newrelic/tutone/internal/schema"
	"github.com/newrelic/tutone/pkg/fetch"
	log "github.com/sirupsen/logrus"
	"github.com/spf13/viper"
)

type GeneratorOptions struct {
	PackageName            string
	PackageNames           []string
	Refetch                bool
	IncludeIntegrationTest bool
	// ReportFile, when set, is the file a JSON report of the run is written to, see Report.
	ReportFile string
}

// Generate reads the configuration file and executes generators relevant to a particular package.
func Generate(options GeneratorOptions) error {
	schemaFile := viper.GetString("cache.schema_file")

	_, err := os.Stat(schemaFile)

	// Fetch a new schema if it doesn't exist or if --refetch flag has been provided.
	if os.IsNotExist(err) || options.Refetch {
		err = fetch.Fetch(
			viper.GetString("endpoint"),
			viper.GetBool("auth.disable"),
			viper.GetString("auth.header"),
			viper.GetString("auth.api_key_env_var"),
			schemaFile,
			options.Refetch,
		)
		if err != nil {
			return err
		}
	}

	log.WithFields(log.Fields{
		"schema_file": schemaFile,
	}).Info("Loading generation config")

	// load the config
	cfg, err := config.LoadConfig(viper.ConfigFileUsed())
	if err != nil {
		return err
	}

	log.Debugf("config: %+v", cfg)

	// package is required
	if len(cfg.Packages) == 0 {
		return fmt.Errorf("an array of packages is required")
	}

	// Load the schema
	s, err := schema.Load(schemaFile)
	if err != nil {
		return err
	}

	log.WithFields(log.Fields{
		"count_packages":   len(cfg.Packages),
		"count_generators": len(cfg.Generators),
		// "count_mutation":     len(cfg.Mutations),
		// "count_query":        len(cfg.Queries),
		// "count_subscription": len(cfg.Subscriptions),
	}).Info("starting code generation")

	report := Report{}

	for _, packageName := range packagesToGenerate(options, cfg.Packages) {
		if err := generateAndReview(packageName, cfg, s, options, report); err != nil {
			return err
		}
	}

	if options.ReportFile != "" {
		return report.Write(options.ReportFile)
	}

	return nil
}

// generateAndReview generates one package. A package whose files exist and that
// derives from them is generated in passes, see generateDerived. When a report is asked
// for, what the generation did to the package's existing code is reviewed.
func generateAndReview(packageName string, cfg *config.Config, s *schema.Schema, options GeneratorOptions, report Report) error {
	pkg := findPackageConfigByName(packageName, cfg.Packages)
	if pkg == nil {
		return generateForPackage(packageName, cfg, s, options.IncludeIntegrationTest)
	}

	existing, err := readPackageSources(pkg.GetDestinationPath())
	if err != nil {
		return fmt.Errorf("reading the existing code of package %s: %w", packageName, err)
	}

	pkg.ExistingMethods = declaredMethodNames(existing)
	pkg.KeepsExistingShapes = pkg.GetDeriveFromExisting() && pkg.GetPreserveHandWritten()

	if len(existing) > 0 && pkg.GetDeriveFromExisting() && pkg.GetPreserveHandWritten() {
		return generateDerived(*pkg, cfg, s, options, existing, report)
	}

	// Two endpoints of one name under different paths get the names their scopes give.
	named := *pkg
	named.AssignScopedMethodNames()
	addAdditionalArgumentsMethods(&named, s, existing)

	if err := checkOperationsGenerate(&named, s, existing); err != nil {
		return err
	}

	cfg = withPackage(cfg, named)

	if err := generateForPackage(packageName, cfg, s, options.IncludeIntegrationTest); err != nil {
		return err
	}

	if _, err := pruneUnreachableNewTypes(pkg.GetDestinationPath(), pkg, existing); err != nil {
		return fmt.Errorf("package %s: dropping unreachable generated types: %w", packageName, err)
	}

	if _, err := pruneUnusedNewTypes(pkg.GetDestinationPath(), existing); err != nil {
		return fmt.Errorf("package %s: dropping unused generated types: %w", packageName, err)
	}

	if options.ReportFile == "" {
		return nil
	}

	final, err := readPackageSources(pkg.GetDestinationPath())
	if err != nil {
		return fmt.Errorf("reading the generated code of package %s: %w", packageName, err)
	}

	return report.Review(packageName, existing, final, nil)
}

// packagesToGenerate returns the package named by --package, else the packages named by --packages, else
// every configured package. --packages defaults to an empty list, so an empty list means it was not given.
func packagesToGenerate(options GeneratorOptions, packages []config.PackageConfig) []string {
	if options.PackageName != "" {
		return []string{options.PackageName}
	}

	if len(options.PackageNames) > 0 {
		return options.PackageNames
	}

	names := make([]string, 0, len(packages))
	for _, p := range packages {
		names = append(names, p.Name)
	}

	return names
}

func findPackageConfigByName(name string, packages []config.PackageConfig) *config.PackageConfig {
	for _, p := range packages {
		if p.Name == name {
			return &p
		}
	}

	return nil
}

func generatePkgTypes(pkgConfig *config.PackageConfig, cfg *config.Config, s *schema.Schema) error {
	allGenerators := map[string]codegen.Generator{
		// &terraform.Generator{},
		"typegen":         &typegen.Generator{},
		"nerdgraphclient": &nerdgraphclient.Generator{},
		"command":         &command.Generator{},
	}

	log.WithFields(log.Fields{
		"name":          pkgConfig.Name,
		"generators":    pkgConfig.Generators,
		"count_type":    len(pkgConfig.Types),
		"count_imports": len(pkgConfig.Imports),
	}).Info("generating package")

	for _, generatorName := range pkgConfig.Generators {
		ggg, err := getGeneratorByName(generatorName, allGenerators)
		if err != nil {
			log.Error(err)
			continue
		}

		genConfig, err := getGeneratorConfigByName(generatorName, cfg.Generators)
		if err != nil {
			log.Error(err)
			continue
		}

		if ggg != nil && genConfig != nil {
			g := *ggg

			log.WithFields(log.Fields{
				"generator": generatorName,
			}).Info("starting generator")

			err = g.Generate(s, genConfig, pkgConfig)
			if err != nil {
				return fmt.Errorf("failed to call Generate() for provider %T: %s", generatorName, err)
			}

			err = g.Execute(genConfig, pkgConfig)
			if err != nil {
				return fmt.Errorf("failed to call Execute() for provider %T: %s", generatorName, err)
			}
		}
	}

	return nil
}

func generateForPackage(packageName string, cfg *config.Config, s *schema.Schema, includeIntegrationTest bool) error {
	pkg := findPackageConfigByName(packageName, cfg.Packages)
	if pkg == nil {
		return fmt.Errorf("[Error] package %s not found", packageName)
	}

	pkg.IncludeIntegrationTest = includeIntegrationTest

	warnUnknownTypes(s, pkg)

	if err := skipUnionsWithGoType(s, pkg); err != nil {
		return err
	}

	// Narrow interfaces for this package only; the schema is shared across packages.
	restore, err := applyImplementationFilters(s, pkg)
	if err != nil {
		return err
	}
	defer restore()

	// The same for the names the documents select fields under.
	defer applyFieldAliases(s, pkg)()

	return generatePkgTypes(pkg, cfg, s)
}

// applyFieldAliases makes the documents the schema writes select the package's fields under
// their aliases, see config.FieldConfig.Alias. A field of an implementation that two
// implementations of an interface or union declare with different types, and that has no
// alias, is given one (config.PackageConfig.AutoFieldAliases): GraphQL rejects the document
// otherwise. It must run after the interfaces are narrowed. The returned function takes the
// aliases off the shared schema again.
func applyFieldAliases(s *schema.Schema, pkg *config.PackageConfig) (restore func()) {
	s.Aliases = pkg
	pkg.AutoFieldAliases = nil
	pkg.ExistingFieldNames = nil
	pkg.OwnTypes = nil

	// A struct the package has keeps the names its fields decode under: an alias would change
	// the code, which is what keeping hand-written code is for.
	if pkg.GetDeriveFromExisting() && pkg.GetPreserveHandWritten() {
		if existing, err := readPackageSources(pkg.GetDestinationPath()); err == nil {
			pkg.ExistingFieldNames = existingFieldNames(s, existing)
		}
	}

	if pkg.NoAutoFieldAliases {
		return func() { s.Aliases = nil }
	}

	pkg.OwnTypes = ownTypeNames(s, pkg)

	if conflicts := s.DetectFieldConflicts(pkg); len(conflicts) > 0 {
		pkg.AutoFieldAliases = conflicts

		for _, typeName := range slices.Sorted(mapKeys(conflicts)) {
			log.WithFields(log.Fields{"package": pkg.Name, "type": typeName, "aliases": conflicts[typeName]}).Info("aliased fields that another implementation of the same interface declares with a different type")
		}
	}

	return func() { s.Aliases = nil }
}

// declaredMethodNames lists the names of the methods the sources declare.
func declaredMethodNames(sources map[string][]byte) map[string]bool {
	names := map[string]bool{}

	for name, src := range sources {
		f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			continue
		}

		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil {
				names[fn.Name.Name] = true
			}
		}
	}

	return names
}

// ownTypeNames returns the GraphQL names of the types the package writes a struct for: the
// types it expands, less those it leaves to another package (skip_type_create).
func ownTypeNames(s *schema.Schema, pkg *config.PackageConfig) map[string]bool {
	if s == nil || s.MutationType == nil {
		return nil
	}

	defer quiet()()

	expanded, err := schema.ExpandTypes(s, pkg)
	if err != nil || expanded == nil {
		// Not known, so every field is treated as before.
		return nil
	}

	own := map[string]bool{}

	for _, t := range *expanded {
		own[t.Name] = true
	}

	return own
}

// existingFieldNames maps the name of each GraphQL type the existing code has a struct for
// to the json names of the struct's fields.
func existingFieldNames(s *schema.Schema, existing map[string][]byte) map[string]map[string]bool {
	structs := codegen.StructJSONNames(existing)
	out := map[string]map[string]bool{}

	for _, t := range s.Types {
		if names, ok := structs[t.GetName()]; ok && t.Kind == schema.KindObject {
			out[t.Name] = names
		}
	}

	return out
}

// getGeneratorConfigByName retrieve the *config.GeneratorConfig from the given set or errros.
func getGeneratorConfigByName(name string, matchSet []config.GeneratorConfig) (*config.GeneratorConfig, error) {
	for _, g := range matchSet {
		if g.Name == name {
			return &g, nil
		}
	}

	return nil, fmt.Errorf("no generatorConfig with name %s found", name)
}

// getGeneratorByName retrieve the *generator.Generator from the given set or errros.
func getGeneratorByName(name string, matchSet map[string]codegen.Generator) (*codegen.Generator, error) {
	for n, g := range matchSet {
		if n == name {
			return &g, nil
		}
	}

	return nil, fmt.Errorf("no generator named %s found", name)
}

// checkOperationsGenerate fails when an endpoint or a mutation of the package that is
// not kept as it is cannot be generated from the schema: its path, field or mutation is
// not there, or a type it needs is not. A new or updated operation that cannot be made
// must not leave the run looking successful. An operation the existing code already has a
// method for is kept with a warning instead, which is what keeps the code of a schema
// that shows less than the one it was made from. In a package that has code, an endpoint
// or mutation name the schema does not have at all is a warning too. The error names the
// package, each operation and its cause.
func checkOperationsGenerate(pkg *config.PackageConfig, s *schema.Schema, existing map[string][]byte) error {
	var problems []string

	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	// Types the schema lacks, for the operations it has.
	for _, u := range schema.UnresolvedOperations(s, pkg) {
		if pkg.KeepsOperation(u.Key()) {
			continue
		}

		add("%s %q: not in the schema: %s", u.Kind, u.Name, strings.Join(u.Missing, ", "))
	}

	for _, q := range pkg.Queries {
		typePath, pathErr := s.LookupQueryTypesByFieldPath(q.Path)

		for _, e := range q.Endpoints {
			if e.KeepExisting || pkg.KeepsOperation("endpoint:"+e.Name) {
				continue
			}

			// A path the schema lacks is reported above, with the types it lacks.
			if pathErr != nil || len(typePath) == 0 {
				continue
			}

			last := typePath[len(typePath)-1]
			if slices.ContainsFunc(last.Fields, func(f schema.Field) bool { return f.Name == e.Name }) {
				continue
			}

			cause := fmt.Sprintf("no field %q on type %s", e.Name, last.Name)

			// In a package that has code, an entry the schema has no field for is one the
			// schema dropped, or one that never was (client-go's maintenancewindow has such
			// a stale entry): a warning, as it was. In a new package everything is new.
			method, ctxMethod := e.MethodNames()
			if len(existing) > 0 {
				log.WithFields(log.Fields{"package": pkg.Name, "endpoint": e.Name, "path": q.Path}).Warnf("%s; nothing is generated for it and the existing code, if any, is kept as it is (existing method: %t)", cause, existingHasMethod(existing, method, ctxMethod))

				continue
			}

			add("endpoint %q (path %s): %s", e.Name, strings.Join(q.Path, "."), cause)
		}
	}

	if s.MutationType != nil {
		for _, m := range pkg.Mutations {
			if m.KeepExisting || len(s.LookupMutationsByPattern(m.Name)) > 0 {
				continue
			}

			if len(existing) > 0 {
				log.WithFields(log.Fields{"package": pkg.Name, "mutation": m.Name}).Warnf("the schema has no such mutation; nothing is generated for it and the existing code, if any, is kept as it is (existing method: %t)", existingHasMutation(existing, m.Name))

				continue
			}

			add("mutation %q: the schema has no mutation of this name", m.Name)
		}
	}

	if len(problems) == 0 {
		return nil
	}

	return fmt.Errorf("package %s: cannot generate %d operation(s) that are new or changed:\n  %s", pkg.Name, len(problems), strings.Join(problems, "\n  "))
}

// existingHasMethod reports whether a client file of the existing code declares a method.
func existingHasMethod(existing map[string][]byte, method, ctxMethod string) bool {
	for file, src := range existing {
		if !strings.HasSuffix(file, ".go") {
			continue
		}

		if methodDeclared(src, method, ctxMethod) {
			return true
		}
	}

	return false
}

// existingHasMutation reports whether the existing code has a method for a mutation that
// the config names by pattern.
func existingHasMutation(existing map[string][]byte, pattern string) bool {
	for file, src := range existing {
		if !strings.HasSuffix(file, ".go") {
			continue
		}

		if codegen.HasMutationMethod(src, pattern) {
			return true
		}
	}

	return false
}
