package generate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/newrelic/tutone/internal/codegen"
	"github.com/newrelic/tutone/internal/config"
	"github.com/newrelic/tutone/internal/schema"
	"github.com/newrelic/tutone/pkg/lang"
	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v2"
)

// derivation is what reading a package's existing code decided for its regeneration.
type derivation struct {
	// pkg is the package config with everything derived laid under the explicit settings.
	pkg config.PackageConfig
	// derived is the report's account of what was derived, or nil when nothing was.
	derived map[string]any
	// keep names the declarations the existing code keeps as they are.
	keep codegen.Review
	// updateExisting names the methods whose signature a change is wanted for.
	updateExisting map[string]bool
	// accepted names, as Type.Field, the changes the schema made to the existing types that
	// the package accepts (accept_type_changes).
	accepted map[string]bool
}

// generateDerived regenerates a package whose files already exist so that its hand
// edits survive.
//
//  1. Pass 1 generates with the configured options into a copy of the package
//     directory, so the real files are not touched, and nothing is read from the
//     existing code but what the generator would read on a real run.
//  2. The overlays are derived from the existing files and the pass 1 output and laid
//     under the explicit config: field and type shapes, argument lists, names.
//  3. Pass 2 generates with the derived config into another copy. The review of its
//     output against the existing code names the declarations to keep.
//  4. Pass 3, the real one, generates with the derived config and those names.
//
// The package's names are derived before pass 1, since they decide which files the
// passes write.
func generateDerived(pkg config.PackageConfig, cfg *config.Config, s *schema.Schema, options GeneratorOptions, existing map[string][]byte, report Report) error {
	d, err := derivePackage(pkg, cfg, s, existing)
	if err != nil {
		return err
	}

	final := d.pkg
	final.KeepNames = d.keep.Keep

	if err := generateForPackage(pkg.Name, withPackage(cfg, final), s, options.IncludeIntegrationTest); err != nil {
		return err
	}

	unreachable, err := pruneUnreachableNewTypes(pkg.GetDestinationPath(), &pkg, existing)
	if err != nil {
		return fmt.Errorf("package %s: dropping unreachable generated types: %w", pkg.Name, err)
	}

	if len(unreachable) > 0 {
		log.WithFields(log.Fields{"package": pkg.Name, "types": unreachable}).Info("dropped generated types that nothing in the package reaches")
	}

	dropped, err := pruneUnusedNewTypes(pkg.GetDestinationPath(), existing)
	if err != nil {
		return fmt.Errorf("package %s: dropping unused generated types: %w", pkg.Name, err)
	}

	if len(dropped) > 0 {
		log.WithFields(log.Fields{"package": pkg.Name, "types": dropped}).Info("dropped generated types that nothing uses, since the methods that would use them are kept as they are")
	}

	carried, lost, err := carryComments(pkg.GetDestinationPath(), existing)
	if err != nil {
		return fmt.Errorf("package %s: carrying guard comments: %w", pkg.Name, err)
	}

	if len(lost) > 0 {
		log.WithFields(log.Fields{"package": pkg.Name, "count": len(lost)}).Warn("guard comments of the existing code could not be placed on the regenerated code; see lost_comments in the report")
	}

	if options.ReportFile == "" {
		return nil
	}

	out, err := readPackageSources(pkg.GetDestinationPath())
	if err != nil {
		return fmt.Errorf("reading the generated code of package %s: %w", pkg.Name, err)
	}

	review, err := codegen.ReviewExisting(existing, out, d.updateExisting)
	if err != nil {
		return fmt.Errorf("package %s: %w", pkg.Name, err)
	}

	p := report.Package(pkg.Name)

	p.Kept = append([]string{}, d.keep.Keep...)
	if len(d.keep.Reasons) > 0 {
		p.KeptReasons = d.keep.Reasons
	}

	review.Accept(d.accepted)

	p.ChangedExisting = append([]codegen.ChangedDecl{}, review.ChangedExisting...)
	p.AcceptedChanges = append([]codegen.ChangedDecl{}, review.AcceptedChanges...)
	p.DroppedUnusedTypes = dropped
	p.DroppedUnreachableTypes = unreachable
	p.CarriedComments = carried
	p.LostComments = lost

	if len(d.derived) > 0 {
		raw, err := json.Marshal(d.derived)
		if err != nil {
			return err
		}

		p.Derived = raw
	}

	return nil
}

// derivePackage runs passes 1 and 2 and the review.
func derivePackage(base config.PackageConfig, cfg *config.Config, s *schema.Schema, existing map[string][]byte) (*derivation, error) {
	level := log.GetLevel()

	defer quiet()()

	dir := base.GetDestinationPath()
	pkg := base
	derived := map[string]any{}

	// Names first: they decide the file names pass 1 writes and the receiver of its methods.
	naming, err := codegen.DerivePackageNaming(dir)
	if err != nil {
		return nil, fmt.Errorf("reading the names of package %s: %w", base.Name, err)
	}

	if keys := naming.ApplyTo(&pkg); len(keys) > 0 {
		set := map[string]string{}

		for _, k := range keys {
			switch k {
			case "file_name":
				set[k] = pkg.FileName
			case "go_package_name":
				set[k] = pkg.GoPackageName
			case "client_type_name":
				set[k] = pkg.ClientTypeName
			}
		}

		derived["naming"] = set
	}

	// One endpoint name under several paths: each takes the name of the existing method
	// for its path, and a variant without one the name its scope gives.
	names, err := deriveEndpointNames(&pkg, existing)
	if err != nil {
		return nil, fmt.Errorf("package %s: %w", base.Name, err)
	}

	if len(names) > 0 {
		derived["method_names"] = names
	}

	// An operation the package has that the schema lacks the types of cannot be generated,
	// only kept as it is. It is decided before pass 1, so no pass reports it as an error.
	keptOps, err := keepUnresolvedOperations(&pkg, s, existing)
	if err != nil {
		return nil, fmt.Errorf("package %s: %w", base.Name, err)
	}

	// Its warnings are for the user, whatever the passes are told to log.
	log.SetLevel(level)

	if added := addAdditionalArgumentsMethods(&pkg, s, existing); len(added) > 0 {
		derived["additional_arguments_methods"] = added
	}

	err = checkOperationsGenerate(&pkg, s, existing)

	quiet()

	if err != nil {
		return nil, err
	}

	// The aliases it chooses are for the documents it writes, not for the shapes of the
	// existing types it is compared with.
	first := pkg
	first.NoAutoFieldAliases = true

	pass1, err := runPass(first, cfg, s, dir)
	if err != nil {
		return nil, err
	}

	var notes []string

	accepted := map[string]bool{}

	if typesFile := typesFileName(cfg); pkg.HasGenerator("typegen") && existing[typesFile] != nil && pass1[typesFile] != nil {
		overlay, err := codegen.DeriveTypeOverlayWith(existing[typesFile], pass1[typesFile], codegen.TypeOverlayOptions{
			Aliases:           codegen.DocumentAliases(existing),
			AcceptTypeChanges: pkg.AcceptTypeChanges,
		})
		if err != nil {
			return nil, fmt.Errorf("package %s: deriving types: %w", base.Name, err)
		}

		for _, name := range overlay.Accepted {
			accepted[name] = true
		}

		for _, goName := range overlay.ResolveTypeNames(graphQLNameLookup(s)) {
			notes = append(notes, fmt.Sprintf("type %s is not in the schema any more, so its shape is not carried over", goName))
		}

		notes = append(notes, overlay.Skipped...)

		overlay.ApplyUnder(&pkg)

		if t := typesDerived(overlay); t != nil {
			derived["types"] = t
		}

		if overlay.KeepRemovedFields {
			derived["keep_removed_fields"] = true
		}
	}

	var ops codegen.OperationOverlay

	updateExisting := map[string]bool{}

	if pkg.GeneratesClient() {
		suffix := clientFileSuffix(cfg)

		for _, name := range slices.Sorted(mapKeys(pass1)) {
			if !strings.HasSuffix(name, suffix) || existing[name] == nil {
				continue
			}

			o, err := codegen.DeriveOperationOverlay(existing[name], pass1[name], pkg)
			if err != nil {
				return nil, fmt.Errorf("package %s: deriving methods of %s: %w", base.Name, name, err)
			}

			ops.Mutations = append(ops.Mutations, o.Mutations...)
			ops.Endpoints = append(ops.Endpoints, o.Endpoints...)
			ops.Notes = append(ops.Notes, o.Notes...)

			u, err := codegen.UpdateExistingMethods(existing[name], pkg)
			if err != nil {
				return nil, fmt.Errorf("package %s: %w", base.Name, err)
			}

			for k := range u {
				updateExisting[k] = true
			}
		}
	}

	// Pass 2. An argument setting the API does not accept, such as an exclusion of an
	// argument it requires, drops that operation's derived settings and is noted: the
	// method is then generated as the schema says.
	var (
		pass2 map[string][]byte
		final config.PackageConfig
	)

	for {
		final = codegen.MergeOperationOverlay(pkg, ops)

		pass2, err = runPass(final, cfg, s, dir)
		if err == nil {
			break
		}

		var argErr *lang.ArgumentConfigError
		if !errors.As(err, &argErr) || !dropOperation(&ops, argErr) {
			return nil, err
		}

		ops.Notes = append(ops.Notes, fmt.Sprintf("%s %q keeps the schema's signature: %v", argErr.Kind, argErr.Name, argErr.Err))
	}

	notes = append(notes, ops.Notes...)

	if o := operationsDerived(ops); o != nil {
		derived["operations"] = o
	}

	if len(notes) > 0 {
		derived["notes"] = notes
	}

	review, err := codegen.ReviewExisting(existing, pass2, updateExisting)
	if err != nil {
		return nil, fmt.Errorf("package %s: %w", base.Name, err)
	}

	// A declaration that differs from what the generator writes with the package's options
	// may still be what it writes from the template alone: the code was generated before
	// an option, such as narrowing an interface, was set. That is not a hand edit, and
	// regenerating it is what the options ask for.
	if len(review.Keep) > 0 {
		templateOnly := final
		templateOnly.TemplateOnly = true

		pass2T, err := runPass(templateOnly, cfg, s, dir)
		if err != nil {
			return nil, err
		}

		tr, err := codegen.ReviewExisting(existing, pass2T, updateExisting)
		if err != nil {
			return nil, fmt.Errorf("package %s: %w", base.Name, err)
		}

		var upgrades []string

		review.Keep = slices.DeleteFunc(review.Keep, func(name string) bool {
			if slices.Contains(tr.Keep, name) {
				return false
			}

			upgrades = append(upgrades, name)
			delete(review.Reasons, name)

			return true
		})

		if len(upgrades) > 0 {
			derived["generator_output"] = upgrades
		}
	}

	// An operation that sets update_existing is generated again whole: the method, its
	// WithContext variant and its document, which has to declare every variable the method
	// sends. Nothing of it is kept as a hand edit.
	review.Keep = slices.DeleteFunc(review.Keep, func(name string) bool {
		if !updateExisting[name] {
			return false
		}

		delete(review.Reasons, name)

		return true
	})

	// A struct that hand-written code builds without field names keeps its fields.
	positional, err := keepPositionalLiterals(dir, pkg.GetGoPackageName(), existing, pass2, &review)
	if err != nil {
		return nil, fmt.Errorf("package %s: %w", base.Name, err)
	}

	if len(positional) > 0 {
		derived["positional_literals"] = positional
	}

	for _, k := range keptOps {
		for _, name := range k.names {
			if !slices.Contains(review.Keep, name) {
				review.Keep = append(review.Keep, name)
			}

			if review.Reasons == nil {
				review.Reasons = map[string][]string{}
			}

			review.Reasons[name] = append(review.Reasons[name], k.reason)
		}
	}

	sort.Strings(review.Keep)

	if len(keptOps) > 0 {
		var ks []string
		for _, k := range keptOps {
			ks = append(ks, k.key)
		}

		derived["kept_operations"] = ks
	}

	return &derivation{pkg: final, derived: derived, keep: review, updateExisting: updateExisting, accepted: accepted}, nil
}

// deriveEndpointNames names the endpoints of pkg that share a method name with another
// one, see codegen.DeriveEndpointMethodNames and config.PackageConfig.AssignScopedMethodNames,
// and returns the report's account of it.
func deriveEndpointNames(pkg *config.PackageConfig, existing map[string][]byte) ([]map[string]any, error) {
	fromExisting, err := codegen.DeriveEndpointMethodNames(pkg, existing)
	if err != nil {
		return nil, err
	}

	var out []map[string]any

	for _, d := range fromExisting {
		e := map[string]any{"path": d.Path, "endpoint": d.Endpoint, "method_name": d.MethodName, "source": "existing code"}
		if d.ContextMethodName != "" {
			e["context_method_name"] = d.ContextMethodName
		}

		if d.QueryConstName != "" {
			e["query_const_name"] = d.QueryConstName
		}

		out = append(out, e)
	}

	for _, a := range pkg.AssignScopedMethodNames() {
		out = append(out, map[string]any{"path": a.Path, "endpoint": a.Endpoint, "method_name": a.MethodName, "source": "scope of the path"})
	}

	return out, nil
}

// addAdditionalArgumentsMethods makes pkg generate, for each operation that sets
// additional_arguments_method, the second method that takes every argument of the schema
// (see config.MutationConfig.AdditionalArgumentsMethod), and returns the report's account
// of the methods it adds. It runs after the endpoints have their method names. A mutation
// gets the settings its fields are generated with, an endpoint a sibling endpoint of the
// name of its method plus config.AdditionalArgumentsSuffix, so that the operation itself
// is generated, and kept, as it would be without the key. An operation the package has no
// method for yet is a warning. A second method the package already declares in a hand-written
// file gets nothing, so no name is declared twice. One that only generator output declares
// (a file marked Code generated ... DO NOT EDIT, from an earlier run) is generated again from
// the schema, so that it takes the arguments the schema has gained since: for a mutation it is
// listed in AdditionalMethod.Regenerated, for an endpoint its entry sets update_existing, and
// the review does not count it as a changed or kept declaration of the existing code.
func addAdditionalArgumentsMethods(pkg *config.PackageConfig, s *schema.Schema, existing map[string][]byte) []map[string]any {
	var out []map[string]any

	pkg.CloneQueries()
	pkg.Mutations = slices.Clone(pkg.Mutations)

	entry := log.WithField("package", pkg.Name)

	for i := range pkg.Mutations {
		m := &pkg.Mutations[i]
		if !m.AdditionalArgumentsMethod || m.UpdateExisting || m.KeepExisting {
			continue
		}

		var fields, regenerated []string

		for _, f := range s.LookupMutationsByPattern(m.Name) {
			sibling := f.Name + config.AdditionalArgumentsSuffix

			switch {
			case pkg.KeepsOperation("mutation:" + f.Name):
				entry.WithField("mutation", f.Name).Warn("additional_arguments_method has no effect: the operation's existing code is kept as it is")
			case !existingHasMutation(existing, f.Name):
				entry.WithField("mutation", f.Name).Warn("additional_arguments_method is ignored: the package has no method for this mutation yet, so the normal method is generated")
			case declaredByHand(existing, func(src []byte) bool { return codegen.HasMutationMethod(src, sibling) }):
				entry.WithField("mutation", f.Name).Warnf("the package declares %s in a hand-written file, so it is kept as it is and nothing is generated for it: an argument the schema added since is not in it", lang.UpperFirst(sibling))
			default:
				fields = append(fields, f.Name)
				report := map[string]any{"mutation": f.Name, "method": lang.UpperFirst(sibling)}

				if existingHasMutation(existing, sibling) {
					regenerated = append(regenerated, f.Name)
					report["regenerated"] = true
				}

				out = append(out, report)
			}
		}

		if len(fields) > 0 {
			m.AdditionalMethod = &config.AdditionalArgumentsMethod{
				Fields:           fields,
				Regenerated:      regenerated,
				ExcludeArguments: slices.Clone(m.ExcludeArguments),
				RenameArguments:  maps.Clone(m.RenameArguments),
				ArgumentGoTypes:  maps.Clone(m.ArgumentGoTypes),
			}
		}
	}

	for qi := range pkg.Queries {
		q := &pkg.Queries[qi]

		var added []config.EndpointConfig

		for _, e := range q.Endpoints {
			if !e.AdditionalArgumentsMethod || e.UpdateExisting || e.KeepExisting {
				continue
			}

			method, ctxMethod := e.MethodNames()
			sibling := e.AdditionalArgumentsEndpoint()
			siblingMethod, siblingCtx := sibling.MethodNames()

			switch {
			case pkg.KeepsOperation("endpoint:" + e.Name):
				entry.WithField("endpoint", e.Name).Warn("additional_arguments_method has no effect: the operation's existing code is kept as it is")
			case !existingHasMethod(existing, method, ctxMethod):
				entry.WithFields(log.Fields{"endpoint": e.Name, "method": method}).Warn("additional_arguments_method is ignored: the package has no method for this endpoint yet, so the normal method is generated")
			case declaredByHand(existing, func(src []byte) bool { return methodDeclared(src, siblingMethod, siblingCtx) }):
				entry.WithField("endpoint", e.Name).Warnf("the package declares %s in a hand-written file, so it is kept as it is and nothing is generated for it: an argument the schema added since is not in it", siblingMethod)
			default:
				report := map[string]any{"path": q.Path, "endpoint": e.Name, "method": siblingMethod}

				// Generated again whole, so no signature is derived from the existing one.
				if existingHasMethod(existing, siblingMethod, siblingCtx) {
					sibling.UpdateExisting = true
					report["regenerated"] = true
				}

				added = append(added, sibling)
				out = append(out, report)
			}
		}

		q.Endpoints = append(q.Endpoints, added...)
	}

	return out
}

// declaredByHand reports whether a file of existing that is not generator output (no
// "Code generated ... DO NOT EDIT" comment before the package clause) has what has finds.
func declaredByHand(existing map[string][]byte, has func(src []byte) bool) bool {
	for file, src := range existing {
		if strings.HasSuffix(file, ".go") && has(src) && !codegen.IsGeneratedSource(src) {
			return true
		}
	}

	return false
}

// methodDeclared reports whether the source declares the method or its WithContext variant.
func methodDeclared(src []byte, method, ctxMethod string) bool {
	_, ok, err := codegen.MethodDeclarations(src, method, ctxMethod)

	return err == nil && ok
}

// keepPositionalLiterals adds to review.Keep each struct type that the generated code gives
// other fields than the existing code and that hand-written code of the package, tests
// included, builds with a literal without field names, since a field the schema adds, or
// drops, breaks such a literal. The existing declaration is kept whole, so its fields stay as
// they are. The reason names the file and line of each literal. It returns the types kept.
func keepPositionalLiterals(dir, goPackage string, existing, generated map[string][]byte, review *codegen.Review) ([]string, error) {
	sources, err := readHandWrittenSources(dir)
	if err != nil {
		return nil, err
	}

	var kept []string

	for _, lit := range codegen.PositionalLiterals(sources, goPackage, codegen.StructTypes(generated)) {
		if !codegen.StructFieldsDiffer(existing, generated, lit.Type) {
			continue
		}

		if !slices.Contains(kept, lit.Type) {
			kept = append(kept, lit.Type)
		}

		if !slices.Contains(review.Keep, lit.Type) {
			review.Keep = append(review.Keep, lit.Type)
		}

		if review.Reasons == nil {
			review.Reasons = map[string][]string{}
		}

		review.Reasons[lit.Type] = append(review.Reasons[lit.Type],
			fmt.Sprintf("positional struct literal at %s:%d: its existing fields are kept, so a field the schema changed does not break it", lit.File, lit.Line))
	}

	sort.Strings(kept)

	return kept, nil
}

// readHandWrittenSources reads every Go file of dir, tests too, by name.
func readHandWrittenSources(dir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return map[string][]byte{}, nil
	}

	if err != nil {
		return nil, err
	}

	out := map[string][]byte{}

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}

		src, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}

		out[e.Name()] = src
	}

	return out, nil
}

// keptOperation is an operation of the existing code that the generation cannot make.
type keptOperation struct {
	key    string
	names  []string
	reason string
}

// keepUnresolvedOperations finds the operations of pkg that the schema has but does not
// have the types of, and that the existing client files already have a method for. It
// sets them in pkg.KeptOperations and returns the declarations to keep. One that the
// existing code lacks is a new operation that cannot be made, and stays an error.
func keepUnresolvedOperations(pkg *config.PackageConfig, s *schema.Schema, existing map[string][]byte) ([]keptOperation, error) {
	var out []keptOperation

	for _, u := range schema.UnresolvedOperations(s, pkg) {
		var (
			names []string
			found bool
		)

		for _, file := range slices.Sorted(mapKeys(existing)) {
			if !strings.HasSuffix(file, ".go") {
				continue
			}

			n, ok, err := codegen.MethodDeclarations(existing[file], u.MethodName, u.ContextMethodName)
			if err != nil {
				return nil, err
			}

			if ok {
				found = true
				names = append(names, n...)
			}
		}

		if !found {
			continue
		}

		pkg.KeptOperations = append(pkg.KeptOperations, u.Key())

		out = append(out, keptOperation{
			key:    u.Key(),
			names:  names,
			reason: fmt.Sprintf("not in the schema the generation key sees: %s", strings.Join(u.Missing, ", ")),
		})
	}

	return out, nil
}

// dropOperation removes the operation an argument error names from the overlay and
// reports whether there was one.
func dropOperation(ops *codegen.OperationOverlay, e *lang.ArgumentConfigError) bool {
	switch e.Kind {
	case "mutation":
		n := len(ops.Mutations)
		ops.Mutations = slices.DeleteFunc(ops.Mutations, func(m config.MutationConfig) bool { return m.Name == e.Name })

		return len(ops.Mutations) < n
	case "endpoint":
		n := len(ops.Endpoints)
		ops.Endpoints = slices.DeleteFunc(ops.Endpoints, func(o codegen.EndpointOverlay) bool {
			return o.Endpoint.Name == e.Name && o.Endpoint.MethodName == e.MethodName
		})

		return len(ops.Endpoints) < n
	}

	return false
}

// runPass generates pkg into a copy of the directory src and returns the Go files that
// come out, by name.
func runPass(pkg config.PackageConfig, cfg *config.Config, s *schema.Schema, src string) (map[string][]byte, error) {
	tmp, err := os.MkdirTemp("", "tutone-pass-")
	if err != nil {
		return nil, err
	}

	defer os.RemoveAll(tmp)

	dst := filepath.Join(tmp, "pkg")
	if err := copyDir(src, dst); err != nil {
		return nil, err
	}

	pkg.Path = dst
	pkg.KeepNames = nil

	if err := generateForPackage(pkg.Name, withPackage(cfg, pkg), s, false); err != nil {
		return nil, err
	}

	return readPackageSources(dst)
}

// copyDir copies the files of src, not its subdirectories, to the new directory dst.
func copyDir(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}

	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}

	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}

		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			return err
		}

		if err := os.WriteFile(filepath.Join(dst, e.Name()), b, 0o644); err != nil {
			return err
		}
	}

	return nil
}

// withPackage returns cfg with the first package of pkg's name replaced by pkg.
func withPackage(cfg *config.Config, pkg config.PackageConfig) *config.Config {
	c := *cfg
	c.Packages = slices.Clone(cfg.Packages)

	if i := slices.IndexFunc(c.Packages, func(p config.PackageConfig) bool { return p.Name == pkg.Name }); i >= 0 {
		c.Packages[i] = pkg
	}

	return &c
}

// quiet lowers the log level to errors for the passes that only prepare the real
// generation, so a run does not log everything three times. It returns the restore.
func quiet() func() {
	level := log.GetLevel()
	if level > log.ErrorLevel {
		log.SetLevel(log.ErrorLevel)
	}

	return func() { log.SetLevel(level) }
}

// typesFileName is the file the typegen generator writes.
func typesFileName(cfg *config.Config) string {
	for _, g := range cfg.Generators {
		if g.Name == "typegen" && g.FileName != "" {
			return g.FileName
		}
	}

	return "types.go"
}

// clientFileSuffix is what the client file names the nerdgraphclient generator writes
// all end in: its file name without any template in front.
func clientFileSuffix(cfg *config.Config) string {
	name := "nerdgraphclient.go"

	for _, g := range cfg.Generators {
		if g.Name == "nerdgraphclient" && g.FileName != "" {
			name = g.FileName
		}
	}

	if i := strings.LastIndex(name, "}}"); i >= 0 {
		name = name[i+2:]
	}

	return name
}

// graphQLNameLookup maps the Go name of a type to the name the config uses, which is
// the schema's.
func graphQLNameLookup(s *schema.Schema) func(string) (string, bool) {
	exact := map[string]string{}
	folded := map[string][]string{}

	for _, t := range s.Types {
		if t == nil {
			continue
		}

		exact[t.GetName()] = t.Name
		folded[strings.ToLower(t.GetName())] = append(folded[strings.ToLower(t.GetName())], t.Name)
	}

	return func(goName string) (string, bool) {
		if n, ok := exact[goName]; ok {
			return n, true
		}

		if c := folded[strings.ToLower(goName)]; len(c) == 1 {
			return c[0], true
		}

		return "", false
	}
}

func mapKeys[V any](m map[string]V) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// typesDerived renders the type entries of the overlay as the config spells them.
func typesDerived(o *codegen.TypeOverlay) any {
	if len(o.Types) == 0 {
		return nil
	}

	return generic(o.Types)
}

// operationsDerived renders the argument settings of the operation overlay as the
// config spells them.
func operationsDerived(o codegen.OperationOverlay) any {
	if o.Empty() {
		return nil
	}

	out := map[string]any{}

	if len(o.Mutations) > 0 {
		out["mutations"] = generic(o.Mutations)
	}

	if len(o.Endpoints) > 0 {
		var eps []any

		for _, e := range o.Endpoints {
			eps = append(eps, map[string]any{"path": e.Path, "endpoint": generic(e.Endpoint)})
		}

		out["endpoints"] = eps
	}

	return out
}

// generic turns a config value into JSON-ready data with the config's own key names.
func generic(v any) any {
	b, err := yaml.Marshal(v)
	if err != nil {
		return nil
	}

	var out any
	if err := yaml.Unmarshal(b, &out); err != nil {
		return nil
	}

	return stringKeys(out)
}

func stringKeys(v any) any {
	switch x := v.(type) {
	case map[any]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[fmt.Sprint(k)] = stringKeys(e)
		}

		return m
	case []any:
		for i := range x {
			x[i] = stringKeys(x[i])
		}
	}

	return v
}

// pruneUnusedNewTypes removes from the package's Go files each unexported type that this
// generation wrote and that nothing in the package refers to. It happens when a method is
// kept as it is, such as a hand-written GetDestinationsAccount that decodes into a response
// struct of its own: the generator still writes the response struct it would have used, and
// a linter that reports unused code fails on it.
//
// A type counts only if the existing code did not declare it, so hand-written and kept
// declarations, and anything already there, are never touched. A reference is any
// identifier of that name in any Go file of the package, tests included, so a type that
// something still uses stays. Removing one can leave another unused, so it repeats until
// nothing more goes. It returns the names removed, sorted.
func pruneUnusedNewTypes(dir string, existing map[string][]byte) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	declared := map[string]bool{}

	for _, src := range existing {
		for name := range unexportedTypes(src) {
			declared[name] = true
		}
	}

	var removed []string

	for {
		files := map[string][]byte{}

		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}

			src, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				return nil, err
			}

			files[e.Name()] = src
		}

		uses := identifierCounts(files)
		progress := false

		for _, name := range slices.Sorted(mapKeys(files)) {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}

			unused := map[string]bool{}

			for typ := range unexportedTypes(files[name]) {
				// The declaration itself is one use of the name.
				if !declared[typ] && uses[typ] <= 1 {
					unused[typ] = true
				}
			}

			if len(unused) == 0 {
				continue
			}

			out, gone, err := removeTypes(files[name], unused)
			if err != nil {
				return nil, err
			}

			if len(gone) == 0 {
				continue
			}

			if err := os.WriteFile(filepath.Join(dir, name), out, 0o644); err != nil {
				return nil, err
			}

			removed = append(removed, gone...)
			progress = true
		}

		if !progress {
			break
		}
	}

	sort.Strings(removed)

	return removed, nil
}

// unexportedTypes lists the unexported types a source declares at the top level.
func unexportedTypes(src []byte) map[string]bool {
	out := map[string]bool{}

	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		return out
	}

	for _, d := range f.Decls {
		if gen, ok := d.(*ast.GenDecl); ok && gen.Tok == token.TYPE {
			for _, spec := range gen.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok && !ts.Name.IsExported() {
					out[ts.Name.Name] = true
				}
			}
		}
	}

	return out
}

// identifierCounts counts every identifier in the files by name.
func identifierCounts(files map[string][]byte) map[string]int {
	counts := map[string]int{}

	for name, src := range files {
		f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			continue
		}

		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				counts[id.Name]++
			}

			return true
		})
	}

	return counts
}

// removeTypes cuts the declarations of the named types, with their doc comments, out of src
// and returns the source formatted and the names it cut.
func removeTypes(src []byte, names map[string]bool) ([]byte, []string, error) {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "x.go", src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, nil, err
	}

	type cut struct{ start, end int }

	var (
		cuts []cut
		gone []string
	)

	off := func(p token.Pos) int { return fset.Position(p).Offset }

	for _, d := range f.Decls {
		gen, ok := d.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}

		var drop []*ast.TypeSpec

		for _, spec := range gen.Specs {
			if ts, ok := spec.(*ast.TypeSpec); ok && names[ts.Name.Name] {
				drop = append(drop, ts)
			}
		}

		if len(drop) == 0 {
			continue
		}

		if len(drop) == len(gen.Specs) {
			start := gen.Pos()
			if gen.Doc != nil {
				start = gen.Doc.Pos()
			}

			cuts = append(cuts, cut{off(start), off(gen.End())})
		} else {
			for _, ts := range drop {
				start := ts.Pos()
				if ts.Doc != nil {
					start = ts.Doc.Pos()
				}

				cuts = append(cuts, cut{off(start), off(ts.End())})
			}
		}

		for _, ts := range drop {
			gone = append(gone, ts.Name.Name)
		}
	}

	if len(cuts) == 0 {
		return src, nil, nil
	}

	sort.Slice(cuts, func(i, j int) bool { return cuts[i].start > cuts[j].start })

	out := slices.Clone(src)
	for _, c := range cuts {
		out = append(out[:c.start], out[c.end:]...)
	}

	formatted, err := format.Source(out)
	if err != nil {
		return nil, nil, err
	}

	return formatted, gone, nil
}

// PackageReport is what a run found out about one package.
type PackageReport struct {
	// Derived is what was derived from the existing code to configure generation,
	// whatever shape the deriving code gives it. It is left out when nothing is set.
	Derived json.RawMessage `json:"derived,omitempty"`
	// Kept names the declarations of the existing code that a regeneration cannot
	// reproduce and must keep as they are, see codegen.Review. It is for the generation
	// a run makes before these are named, so it reports a run on the existing code or on
	// a first generation, not one that already keeps them.
	Kept []string `json:"kept"`
	// KeptReasons says why, for each name in Kept.
	KeptReasons map[string][]string `json:"kept_reasons,omitempty"`
	// ChangedExisting lists the exported declarations of the existing code that the
	// generated code declares differently or no longer.
	ChangedExisting []codegen.ChangedDecl `json:"changed_existing"`
	// AcceptedChanges lists the changes the schema made to the existing types that the
	// package accepts (accept_type_changes): the declarations are generated from the schema
	// and code that uses them has to be updated. Each is a changed declaration as in
	// ChangedExisting.
	AcceptedChanges []codegen.ChangedDecl `json:"accepted_changes"`
	// DroppedUnusedTypes are the unexported types the generation wrote and removed again
	// because nothing in the package uses them.
	DroppedUnusedTypes []string `json:"dropped_unused_types,omitempty"`
	// DroppedUnreachableTypes are the exported types the generation wrote and removed again
	// because nothing in the package reaches them, and the package did not have them before.
	DroppedUnreachableTypes []string `json:"dropped_unreachable_types,omitempty"`
	// CarriedComments are the guard comments of the existing code that were put on the
	// regenerated declarations they belonged to.
	CarriedComments []CommentReport `json:"carried_comments"`
	// LostComments are the guard comments that could not be placed on the regenerated
	// code, for a person to look at.
	LostComments []LostCommentReport `json:"lost_comments"`
}

// CommentReport is a carried comment and the declaration it is on. Reason is set for a
// hand-written doc comment that was kept whole, and left out for a guard comment.
type CommentReport struct {
	Where  string `json:"where"`
	Text   string `json:"text"`
	Reason string `json:"reason,omitempty"`
}

// LostCommentReport is a guard comment that was not carried, and why.
type LostCommentReport struct {
	Where  string `json:"where"`
	Text   string `json:"text"`
	Reason string `json:"reason"`
}

// Report is what `generate --report` writes: a PackageReport for each package
// generated, by the package's name.
type Report map[string]*PackageReport

// Package returns the report of the named package, adding it when it has none.
func (r Report) Package(name string) *PackageReport {
	p, ok := r[name]
	if !ok {
		p = &PackageReport{Kept: []string{}, ChangedExisting: []codegen.ChangedDecl{}, AcceptedChanges: []codegen.ChangedDecl{}, CarriedComments: []CommentReport{}, LostComments: []LostCommentReport{}}
		r[name] = p
	}

	return p
}

// Review sets what codegen.ReviewExisting finds in the package's code, before the
// generation (existing) and after (final), as file name to contents. Names in
// updateExisting are changes that are wanted, and are not reported as changed.
func (r Report) Review(name string, existing, final map[string][]byte, updateExisting map[string]bool) error {
	review, err := codegen.ReviewExisting(existing, final, updateExisting)
	if err != nil {
		return fmt.Errorf("package %s: %w", name, err)
	}

	p := r.Package(name)

	p.Kept = append([]string{}, review.Keep...)
	p.KeptReasons = review.Reasons
	p.ChangedExisting = append([]codegen.ChangedDecl{}, review.ChangedExisting...)

	if len(p.KeptReasons) == 0 {
		p.KeptReasons = nil
	}

	return nil
}

// Write writes the report to file as indented JSON, packages in name order.
func (r Report) Write(file string) error {
	out, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}

	if err := os.WriteFile(file, append(out, '\n'), 0o644); err != nil {
		return fmt.Errorf("writing report %s: %w", file, err)
	}

	return nil
}

// readPackageSources reads the Go files of dir, other than tests, by file name. A
// directory that does not exist yet has none.
func readPackageSources(dir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return map[string][]byte{}, nil
	}

	if err != nil {
		return nil, err
	}

	out := map[string][]byte{}

	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}

		src, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			return nil, err
		}

		out[n] = src
	}

	return out, nil
}

// carryComments puts the guard comments of the existing files onto the regenerated files
// of dir that have the same name, see codegen.CarryGuardComments, and returns what it
// carried and what it could not. It runs on the final output, after the declarations to
// keep were kept, so a declaration kept whole has its comments and none of them is lost.
func carryComments(dir string, existing map[string][]byte) ([]CommentReport, []LostCommentReport, error) {
	carried := []CommentReport{}
	lost := []LostCommentReport{}

	final, err := readPackageSources(dir)
	if err != nil {
		return nil, nil, err
	}

	for _, name := range slices.Sorted(mapKeys(final)) {
		old, ok := existing[name]
		if !ok {
			continue
		}

		out, c, l, err := codegen.CarryGuardComments(final[name], old)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}

		for _, x := range c {
			carried = append(carried, CommentReport{Where: x.Where, Text: x.Text, Reason: x.Reason})
		}

		for _, x := range l {
			lost = append(lost, LostCommentReport{Where: x.Where, Text: x.Text, Reason: x.Reason})
		}

		if !bytes.Equal(out, final[name]) {
			if err := os.WriteFile(filepath.Join(dir, name), out, 0o644); err != nil {
				return nil, nil, err
			}
		}
	}

	return carried, lost, nil
}
