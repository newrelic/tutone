package codegen

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/newrelic/tutone/internal/config"
)

// TypeOverlay is the type configuration that makes the generator reproduce the
// shapes an existing types file already has, derived from the file itself.
//
// It is built from the existing file and from what the generator wrote for the same
// package without it, and it is laid under the package's explicit configuration with
// MergeTypeOverlay or ApplyUnder: whatever the explicit configuration sets, it keeps.
type TypeOverlay struct {
	// Types holds one entry for each type that needs a setting, in the config's own
	// structs. Until ResolveTypeNames runs, an entry's Name is the Go name of the type
	// as the types file spells it. The config names the GraphQL type, which differs for
	// a few (EntityGuid is written EntityGUID).
	Types []config.TypeConfig

	// KeepRemovedFields is true when the existing file has a struct field or an enum
	// value that the generator no longer writes and that no field option brings back.
	// The package then needs keep_removed_fields.
	KeepRemovedFields bool

	// Removed lists those fields and values, as Type.Member.
	Removed []string

	// Skipped lists the differences the overlay leaves to the generator, each with
	// the reason: a field that changed between a list and a single value was changed
	// by the schema, not by hand, and keeping the old shape would send the API a
	// request it no longer accepts.
	Skipped []string

	// Accepted lists, as Type.GoName, the fields the schema changed (a list or a single
	// value, another scalar or named type), whose change the package accepts
	// (accept_type_changes): they are generated from the schema, and the report lists the
	// change. It is empty unless the options ask for it.
	Accepted []string
}

// TypeOverlayOptions are what DeriveTypeOverlayWith reads besides the two files.
type TypeOverlayOptions struct {
	// Aliases are the aliases the existing documents select fields under, see
	// DocumentAliases. A struct field whose json name is an alias the documents use for a
	// field the generated struct has under another name keeps that name, as the field's
	// alias.
	Aliases []DocumentAlias

	// AcceptTypeChanges is the package's accept_type_changes.
	AcceptTypeChanges bool
}

// fieldShape is how a struct field of a types file is spelled.
type fieldShape struct {
	goName    string
	typ       string
	json      string
	omitEmpty bool
}

// DeriveTypeOverlay compares the existing types file with the generated one and
// returns the type configuration under which the generator writes the existing file's
// shapes.
//
// Fields are matched by their json name, in the struct types both files declare. For a
// matched field it records
//
//   - go_name, when the Go name differs (EntityGuid, where the generator writes EntityGUID);
//   - pointer: true, when the existing type is the generated one made a pointer,
//     and go_type, with the existing type as written, for any other difference in the type;
//   - omitempty, true or false, when the json tag differs.
//
// A type the existing file takes from another package (entities.DashboardVariable)
// where the generator declares its own (DashboardVariable) is recorded once for the
// type, as skip_type_create with field_type_override, when every field of that type
// agrees; otherwise each field gets go_type. A scalar the file declares over another
// Go type than the generator uses is recorded as create_as.
//
// A field the existing file has under a json name the generated file lacks, and an enum
// value likewise, is not a shape to configure: the overlay reports it in Removed and
// sets KeepRemovedFields, which keeps it. A field whose list-ness differs between the
// files is not carried over; see Skipped.
//
// A field whose json name is an alias that the existing documents select the field of the
// generated struct under (DocumentAliases), a field of the same Go name, is matched to it,
// and records alias.
//
// With AcceptTypeChanges, a field the schema changed is not shaped like the existing one,
// and is listed in Accepted instead: a field that changed between a list and a single
// value, between builtin scalars of different families (string, a number, bool), or to a
// struct, enum or scalar of the generated types that is another type than the existing
// field's. Such a field is generated as the schema has it, with its pointer and omitempty.
// A field the schema dropped is not one of them: keep_removed_fields keeps it as it does
// without the option. Differences that are hand edits stay as derived.
//
// Both inputs must be valid Go. The overlay is the same for the same inputs.
func DeriveTypeOverlay(existing, generated []byte) (*TypeOverlay, error) {
	return DeriveTypeOverlayWith(existing, generated, TypeOverlayOptions{})
}

// DeriveTypeOverlayWith is DeriveTypeOverlay with options.
func DeriveTypeOverlayWith(existing, generated []byte, opts TypeOverlayOptions) (*TypeOverlay, error) {
	fset := token.NewFileSet()

	oldFile, err := parser.ParseFile(fset, "existing.go", existing, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parsing existing source: %w", err)
	}

	newFile, err := parser.ParseFile(fset, "generated.go", generated, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parsing generated source: %w", err)
	}

	d := &typeDeriver{
		overlay:     &TypeOverlay{},
		aliases:     opts.Aliases,
		accept:      opts.AcceptTypeChanges,
		fields:      map[string]map[string]*config.FieldConfig{},
		oldDeclared: declaredTypes(oldFile),
		newDeclared: declaredTypes(newFile),
		borrowed:    map[string]*borrowedType{},
		local:       map[string]bool{},
	}

	oldStructs := structTypes(oldFile)
	newStructs := structTypes(newFile)

	for _, name := range slices.Sorted(maps.Keys(newStructs)) {
		if old, ok := oldStructs[name]; ok {
			d.compareStruct(name, old, newStructs[name])
		}
	}

	d.matchSpelling(oldStructs, newStructs)

	d.compareInterfaces(fset, oldFile, newFile)
	d.compareScalars(oldFile, newFile)
	d.compareEnums(oldFile, newFile)
	d.settleBorrowed()

	return d.finish(), nil
}

// borrowedType is a type the existing file takes from another package.
type borrowedType struct {
	// qualified is each spelling the existing file uses for it.
	qualified map[string]bool
	// uses are the fields that spell it that way.
	uses []borrowedUse
}

type borrowedUse struct {
	typeName, jsonName, goType string
}

type typeDeriver struct {
	overlay *TypeOverlay

	// fields maps a type to its field options by json name.
	fields map[string]map[string]*config.FieldConfig
	// types are the type-level settings, by Go name.
	types map[string]*config.TypeConfig

	oldDeclared map[string]bool
	newDeclared map[string]bool

	borrowed map[string]*borrowedType
	// local is the set of types some matched field spells the same in both files.
	local map[string]bool

	aliases []DocumentAlias
	accept  bool
}

func (d *typeDeriver) typeConfig(name string) *config.TypeConfig {
	if d.types == nil {
		d.types = map[string]*config.TypeConfig{}
	}

	if d.types[name] == nil {
		d.types[name] = &config.TypeConfig{Name: name}
	}

	return d.types[name]
}

// interfaceMethods maps each interface type of the file to the methods it lists by name,
// each as written in a config's interface_methods: "GetID() string". Embedded interfaces
// are not methods and are left out.
func interfaceMethods(fset *token.FileSet, file *ast.File) map[string]map[string]string {
	out := map[string]map[string]string{}

	for _, d := range file.Decls {
		gen, ok := d.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}

		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}

			it, ok := ts.Type.(*ast.InterfaceType)
			if !ok {
				continue
			}

			methods := map[string]string{}

			for _, m := range it.Methods.List {
				ft, ok := m.Type.(*ast.FuncType)
				if !ok || len(m.Names) != 1 {
					continue
				}

				methods[m.Names[0].Name] = m.Names[0].Name + strings.TrimPrefix(types.ExprString(ft), "func")
			}

			out[ts.Name.Name] = methods
		}
	}

	return out
}

// compareInterfaces derives interface_methods: the methods an interface the existing file
// declares has and the generated one lacks were added by hand. The type is named as the
// config does, without the Interface the generator adds to its Go name.
func (d *typeDeriver) compareInterfaces(fset *token.FileSet, oldFile, newFile *ast.File) {
	oldMethods := interfaceMethods(fset, oldFile)
	newMethods := interfaceMethods(fset, newFile)

	for _, name := range slices.Sorted(maps.Keys(newMethods)) {
		old, ok := oldMethods[name]
		if !ok {
			continue
		}

		var added []string

		for _, m := range slices.Sorted(maps.Keys(old)) {
			if _, ok := newMethods[name][m]; !ok {
				added = append(added, old[m])
			}
		}

		if len(added) > 0 {
			d.typeConfig(strings.TrimSuffix(name, "Interface")).InterfaceMethods = added
		}
	}
}

func (d *typeDeriver) fieldConfig(typeName, jsonName string) *config.FieldConfig {
	if d.fields[typeName] == nil {
		d.fields[typeName] = map[string]*config.FieldConfig{}
	}

	if d.fields[typeName][jsonName] == nil {
		d.fields[typeName][jsonName] = &config.FieldConfig{Name: jsonName}
	}

	return d.fields[typeName][jsonName]
}

func (d *typeDeriver) skip(format string, args ...any) {
	d.overlay.Skipped = append(d.overlay.Skipped, fmt.Sprintf(format, args...))
}

// matchSpelling gives a field the existing file does not have yet the Go name the
// existing file spells its json name with elsewhere, when that is the one spelling it uses
// and differs from the generated name only in letter case: a new owningTeamIds field is
// OwningTeamIDs, as the package's other owningTeamIds fields are, not OwningTeamIds.
func (d *typeDeriver) matchSpelling(oldStructs, newStructs map[string]*ast.StructType) {
	spelled := map[string]map[string]bool{}

	for _, st := range oldStructs {
		for _, f := range fieldShapes(st) {
			if spelled[f.json] == nil {
				spelled[f.json] = map[string]bool{}
			}

			spelled[f.json][f.goName] = true
		}
	}

	for _, name := range slices.Sorted(maps.Keys(newStructs)) {
		had := map[string]bool{}

		if old, ok := oldStructs[name]; ok {
			for _, f := range fieldShapes(old) {
				had[f.json] = true
			}
		}

		for _, f := range fieldShapes(newStructs[name]) {
			names := spelled[f.json]
			if had[f.json] || len(names) != 1 {
				continue
			}

			for only := range names {
				if only != f.goName && strings.EqualFold(only, f.goName) {
					d.fieldConfig(name, f.json).GoName = only
				}
			}
		}
	}
}

// compareStruct matches the fields of one struct that both files declare.
func (d *typeDeriver) compareStruct(typeName string, old, generated *ast.StructType) {
	oldFields := fieldShapes(old)
	newFields := fieldShapes(generated)

	newByJSON := map[string]fieldShape{}
	newGoNames := map[string]bool{}

	for _, f := range newFields {
		newByJSON[f.json] = f
		newGoNames[f.goName] = true
	}

	for _, e := range oldFields {
		g, ok := newByJSON[e.json]
		if !ok {
			// The documents select the field under an alias, and the struct tags it so.
			if a, found := d.aliasedField(typeName, e, newFields); found {
				g, ok = a, true

				d.fieldConfig(typeName, a.json).Alias = e.json

				e.json = a.json
			}
		}

		if !ok {
			if newGoNames[e.goName] {
				continue
			}

			d.overlay.Removed = append(d.overlay.Removed, typeName+"."+e.goName)

			continue
		}

		if e.goName != g.goName {
			d.fieldConfig(typeName, e.json).GoName = e.goName
		}

		// A field generated from the schema takes its omitempty from it as well: a bool with
		// omitempty and no pointer could not send false.
		if d.compareType(typeName, e, g) {
			continue
		}

		if e.omitEmpty != g.omitEmpty {
			omit := e.omitEmpty
			d.fieldConfig(typeName, e.json).OmitEmpty = &omit
		}
	}
}

// aliasedField finds the generated field that the existing field is, when the existing
// field's json name is an alias the documents select that field under: the generated
// struct has a field of the same Go name under the name the alias is for.
func (d *typeDeriver) aliasedField(typeName string, e fieldShape, generated []fieldShape) (fieldShape, bool) {
	for _, g := range generated {
		if g.goName != e.goName || g.json == e.json {
			continue
		}

		for _, a := range d.aliases {
			if a.Alias == e.json && a.Field == g.json && (a.Type == "" || strings.EqualFold(a.Type, typeName)) {
				return g, true
			}
		}
	}

	return fieldShape{}, false
}

func (d *typeDeriver) accepted(typeName, goName string) {
	d.overlay.Accepted = append(d.overlay.Accepted, typeName+"."+goName)
}

// compareType records what makes the generated type of a field the existing one. It
// reports whether the field is one the package accepts the schema's change to: it is
// generated as the schema has it, with none of the existing field's shape.
func (d *typeDeriver) compareType(typeName string, e, g fieldShape) bool {
	if e.typ == g.typ {
		if base := baseType(g.typ); !strings.Contains(base, ".") {
			d.local[base] = true
		}

		return false
	}

	ePrefix, eBase := splitType(e.typ)
	gPrefix, gBase := splitType(g.typ)

	if strings.Count(ePrefix, "[]") != strings.Count(gPrefix, "[]") {
		if d.accept {
			d.accepted(typeName, e.goName)

			return true
		}

		d.skip("%s.%s: the schema changed it between a list and a single value (%s, generated %s)", typeName, e.goName, e.typ, g.typ)

		return false
	}

	switch {
	case eBase == gBase && e.typ == "*"+g.typ:
		pointer := true
		d.fieldConfig(typeName, e.json).Pointer = &pointer
	case ePrefix == gPrefix && isBorrowedFrom(eBase, gBase) && d.newDeclared[gBase] && !d.oldDeclared[gBase]:
		b := d.borrowed[gBase]
		if b == nil {
			b = &borrowedType{qualified: map[string]bool{}}
			d.borrowed[gBase] = b
		}

		b.qualified[eBase] = true
		b.uses = append(b.uses, borrowedUse{typeName: typeName, jsonName: e.json, goType: e.typ})
	case d.accept && d.schemaChanged(eBase, gBase):
		d.accepted(typeName, e.goName)

		return true
	default:
		d.fieldConfig(typeName, e.json).GoType = e.typ
	}

	return false
}

// schemaChanged reports whether the existing base type of a field differs from the generated
// one because the schema gave the field another type, not because the type was edited by
// hand: both are builtin scalars of different families, or both are declared by the generated
// file, which writes only what the schema has, and are not the same type. A hand-written type,
// one taken from another package, or a builtin where the schema has a named type, is an edit.
func (d *typeDeriver) schemaChanged(existing, generated string) bool {
	if e, g := scalarFamily(existing), scalarFamily(generated); e != "" || g != "" {
		return e != "" && g != "" && e != g
	}

	return existing != generated && d.newDeclared[existing] && d.newDeclared[generated]
}

// scalarFamily groups the builtin scalar types of Go by what they hold: string, number or
// bool. It is empty for any other type.
func scalarFamily(t string) string {
	switch t {
	case "string":
		return "string"
	case "bool":
		return "bool"
	case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "float32", "float64":
		return "number"
	}

	return ""
}

// isBorrowedFrom reports whether existing is generated qualified with a package name.
func isBorrowedFrom(existing, generated string) bool {
	pkg, name, ok := strings.Cut(existing, ".")

	return ok && pkg != "" && name == generated && !strings.Contains(generated, ".")
}

// settleBorrowed turns the borrowed types into a type-level setting where every use of
// the type in the matched fields agrees, and into a field option otherwise.
func (d *typeDeriver) settleBorrowed() {
	for _, name := range slices.Sorted(maps.Keys(d.borrowed)) {
		b := d.borrowed[name]

		if len(b.qualified) == 1 && !d.local[name] {
			qualified := slices.Collect(maps.Keys(b.qualified))[0]
			tc := d.typeConfig(name)
			tc.FieldTypeOverride = qualified
			tc.SkipTypeCreate = true

			continue
		}

		for _, u := range b.uses {
			d.fieldConfig(u.typeName, u.jsonName).GoType = u.goType
		}
	}
}

// compareScalars records create_as for a scalar the existing file declares over another
// Go type than the generator does.
func (d *typeDeriver) compareScalars(oldFile, newFile *ast.File) {
	oldScalars := scalarTypes(oldFile)
	newScalars := scalarTypes(newFile)
	tables := enumTables(newFile)

	for _, name := range slices.Sorted(maps.Keys(newScalars)) {
		old, ok := oldScalars[name]
		if !ok || old == newScalars[name] {
			continue
		}

		// An enum is declared over a string too, and has a table of its values.
		if _, isEnum := tables[name+"Types"]; isEnum {
			continue
		}

		d.typeConfig(name).CreateAs = old
	}
}

// compareEnums finds the enum values the existing file has and the generated one lacks.
func (d *typeDeriver) compareEnums(oldFile, newFile *ast.File) {
	oldTables := enumTables(oldFile)
	newTables := enumTables(newFile)

	for _, name := range slices.Sorted(maps.Keys(newTables)) {
		old, ok := oldTables[name]
		if !ok {
			continue
		}

		have := map[string]bool{}

		for _, f := range newTables[name].fields.Fields.List {
			for _, n := range f.Names {
				have[n.Name] = true
			}
		}

		for _, f := range old.fields.Fields.List {
			for _, n := range f.Names {
				if !have[n.Name] {
					d.overlay.Removed = append(d.overlay.Removed, name+"."+n.Name)
				}
			}
		}
	}
}

// finish collects the derived settings into the overlay, in a fixed order.
func (d *typeDeriver) finish() *TypeOverlay {
	names := map[string]bool{}

	for n := range d.fields {
		names[n] = true
	}

	for n := range d.types {
		names[n] = true
	}

	for _, name := range slices.Sorted(maps.Keys(names)) {
		tc := config.TypeConfig{Name: name}

		if t := d.types[name]; t != nil {
			tc = *t
		}

		for _, j := range slices.Sorted(maps.Keys(d.fields[name])) {
			tc.Fields = append(tc.Fields, *d.fields[name][j])
		}

		d.overlay.Types = append(d.overlay.Types, tc)
	}

	slices.Sort(d.overlay.Removed)
	d.overlay.KeepRemovedFields = len(d.overlay.Removed) > 0

	return d.overlay
}

// fieldShapes lists the named fields of a struct that have a json name.
func fieldShapes(s *ast.StructType) []fieldShape {
	var shapes []fieldShape

	for _, f := range s.Fields.List {
		if len(f.Names) != 1 {
			continue
		}

		name := jsonName(f)
		if name == "" {
			continue
		}

		tag, _ := strconv.Unquote(f.Tag.Value)
		_, opts, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ",")

		shapes = append(shapes, fieldShape{
			goName:    f.Names[0].Name,
			typ:       types.ExprString(f.Type),
			json:      name,
			omitEmpty: slices.Contains(strings.Split(opts, ","), "omitempty"),
		})
	}

	return shapes
}

// splitType separates the pointer and slice markers a Go type starts with from the type
// they apply to.
func splitType(t string) (prefix, base string) {
	for {
		switch {
		case strings.HasPrefix(t, "*"):
			prefix += "*"
			t = t[1:]
		case strings.HasPrefix(t, "[]"):
			prefix += "[]"
			t = t[2:]
		default:
			return prefix, t
		}
	}
}

func baseType(t string) string {
	_, base := splitType(t)

	return base
}

// declaredTypes is the set of type names the file declares.
func declaredTypes(file *ast.File) map[string]bool {
	out := map[string]bool{}

	for _, n := range typeNames(file) {
		out[n] = true
	}

	return out
}

// scalarTypes maps each type the file declares over a type that is not a struct or an
// interface to that type as written.
func scalarTypes(file *ast.File) map[string]string {
	out := map[string]string{}

	for _, d := range file.Decls {
		gen, ok := d.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}

		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Assign.IsValid() {
				continue
			}

			switch ts.Type.(type) {
			case *ast.StructType, *ast.InterfaceType:
				continue
			}

			out[ts.Name.Name] = types.ExprString(ts.Type)
		}
	}

	return out
}

// MergeTypeOverlay lays overlay under explicit and returns the result, leaving both
// untouched. An explicit setting always stands; the overlay only fills what explicit
// leaves unset. The first entry for a type is the one the generator reads, so the overlay
// merges into that one. An overlay type the explicit list lacks is added at the end.
func MergeTypeOverlay(explicit, overlay []config.TypeConfig) []config.TypeConfig {
	if len(explicit) == 0 && len(overlay) == 0 {
		return nil
	}

	merged := make([]config.TypeConfig, len(explicit))

	for i := range explicit {
		merged[i] = explicit[i]
		merged[i].Fields = slices.Clone(explicit[i].Fields)
	}

	for _, o := range overlay {
		i := slices.IndexFunc(merged, func(t config.TypeConfig) bool { return t.Name == o.Name })
		if i < 0 {
			o.Fields = slices.Clone(o.Fields)
			merged = append(merged, o)

			continue
		}

		fillTypeConfig(&merged[i], o)
	}

	return merged
}

func fillTypeConfig(dst *config.TypeConfig, o config.TypeConfig) {
	// The override and skip_type_create go together: they say where the type lives.
	if dst.FieldTypeOverride == "" && !dst.SkipTypeCreate {
		dst.FieldTypeOverride = o.FieldTypeOverride
		dst.SkipTypeCreate = o.SkipTypeCreate
	} else if dst.FieldTypeOverride == "" && o.FieldTypeOverride != "" {
		dst.FieldTypeOverride = o.FieldTypeOverride
	}

	if dst.CreateAs == "" {
		dst.CreateAs = o.CreateAs
	}

	// An explicit list wins as a whole.
	if len(dst.InterfaceMethods) == 0 {
		dst.InterfaceMethods = o.InterfaceMethods
	}

	for _, f := range o.Fields {
		i := slices.IndexFunc(dst.Fields, func(x config.FieldConfig) bool { return x.Name == f.Name })
		if i < 0 {
			dst.Fields = append(dst.Fields, f)

			continue
		}

		x := &dst.Fields[i]
		if x.Pointer == nil {
			x.Pointer = f.Pointer
		}

		if x.OmitEmpty == nil {
			x.OmitEmpty = f.OmitEmpty
		}

		if x.GoType == "" {
			x.GoType = f.GoType
		}

		if x.GoName == "" {
			x.GoName = f.GoName
		}

		if x.Alias == "" {
			x.Alias = f.Alias
		}
	}
}

// ResolveTypeNames replaces the Go type names of the overlay's entries with the names
// the config uses, which lookup returns for a Go name. An entry whose name lookup does
// not know is dropped, and its Go name is returned: the schema no longer has the type.
func (o *TypeOverlay) ResolveTypeNames(lookup func(goName string) (string, bool)) []string {
	var unresolved []string

	kept := o.Types[:0:0]

	for _, t := range o.Types {
		name, ok := lookup(t.Name)
		if !ok {
			unresolved = append(unresolved, t.Name)

			continue
		}

		t.Name = name
		kept = append(kept, t)
	}

	o.Types = kept

	return unresolved
}

// ApplyUnder lays the overlay under the package's explicit configuration. The entries'
// names must be resolved. keep_removed_fields is switched on when the overlay needs it
// and the package does not set it.
func (o *TypeOverlay) ApplyUnder(p *config.PackageConfig) {
	p.Types = MergeTypeOverlay(p.Types, o.Types)

	if o.KeepRemovedFields {
		p.KeepRemovedFields = true
	}
}

// PackageNaming is how an existing package spells the names the generator would
// otherwise derive from the package's config name. A field is empty when the package
// does not show it.
type PackageNaming struct {
	// FileName is the stem of the package's `<stem>_api.go` file.
	FileName string
	// GoPackageName is the identifier on the `package` line of the package's files.
	GoPackageName string
	// ClientTypeName is the receiver type of the package's client methods.
	ClientTypeName string
}

// clientMethodsNotCounted are the methods any type has, which say nothing about which
// type is the client.
var clientMethodsNotCounted = []string{"UnmarshalJSON", "MarshalJSON", "String", "Error", "GetName", "Unwrap"}

// DerivePackageNaming reads the Go files of an existing package directory, tests left
// out, and returns the names it uses: the most common `package` identifier, the stem
// of its single `*_api.go` file, and the receiver type most of its exported pointer
// methods have, counting those of the `*_api.go` files alone when there are any. A directory with no Go files gives the zero value. Files that do not
// parse are skipped, as the directory may hold work in progress.
func DerivePackageNaming(dir string) (PackageNaming, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return PackageNaming{}, fmt.Errorf("reading package directory: %w", err)
	}

	var (
		naming   PackageNaming
		apiFiles []string
	)

	packages := map[string]int{}
	receivers := map[string]int{}
	apiReceivers := map[string]int{}

	fset := token.NewFileSet()

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}

		if stem, ok := strings.CutSuffix(name, "_api.go"); ok {
			apiFiles = append(apiFiles, stem)
		}

		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}

		packages[file.Name.Name]++

		for _, d := range file.Decls {
			if r := clientReceiver(d); r != "" {
				receivers[r]++

				if strings.HasSuffix(name, "_api.go") {
					apiReceivers[r]++
				}
			}
		}
	}

	naming.GoPackageName = mostCommon(packages)

	// The generated client file is the best witness; without one, any file will do.
	if len(apiReceivers) > 0 {
		receivers = apiReceivers
	}

	naming.ClientTypeName = mostCommon(receivers)

	if len(apiFiles) == 1 {
		naming.FileName = apiFiles[0]
	}

	return naming, nil
}

// clientReceiver returns the receiver type name of an exported method with a pointer
// receiver, or empty for anything else.
func clientReceiver(d ast.Decl) string {
	fn, ok := d.(*ast.FuncDecl)
	if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 || !fn.Name.IsExported() || slices.Contains(clientMethodsNotCounted, fn.Name.Name) {
		return ""
	}

	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return ""
	}

	id, ok := star.X.(*ast.Ident)
	if !ok || !id.IsExported() {
		return ""
	}

	return id.Name
}

// mostCommon is the key with the highest count, the smallest key on a tie, or empty.
func mostCommon(counts map[string]int) string {
	best, bestCount := "", 0

	for _, k := range slices.Sorted(maps.Keys(counts)) {
		if counts[k] > bestCount {
			best, bestCount = k, counts[k]
		}
	}

	return best
}

// ApplyTo fills the naming keys the package config does not set, with those names that
// differ from what the generator derives from the config name, so a package whose files
// spell as the generator would is left as it is. The file stem is taken only when it is
// the package name spelled in other letters, which is the only difference file_name is
// for. It returns the keys it set.
func (n PackageNaming) ApplyTo(p *config.PackageConfig) []string {
	var set []string

	if p.FileName == "" && n.FileName != "" && n.FileName != p.Name && strings.EqualFold(n.FileName, p.Name) {
		p.FileName = n.FileName

		set = append(set, "file_name")
	}

	if p.GoPackageName == "" && n.GoPackageName != "" && n.GoPackageName != p.GetGoPackageName() {
		p.GoPackageName = n.GoPackageName

		set = append(set, "go_package_name")
	}

	if p.ClientTypeName == "" && n.ClientTypeName != "" && n.ClientTypeName != p.DefaultClientTypeName() {
		p.ClientTypeName = n.ClientTypeName

		set = append(set, "client_type_name")
	}

	return set
}

// EndpointMethodName is a method name read from the existing code for an endpoint.
type EndpointMethodName struct {
	Path              []string
	Endpoint          string
	MethodName        string
	ContextMethodName string
	QueryConstName    string
}

// existingQueryMethod is a client method of the existing code that sends a query, with
// the root path of its GraphQL document.
type existingQueryMethod struct {
	// base is the method callers use, context the one that takes the context and sends
	// the query, path the fields the document selects first at each level.
	base    string
	context string
	path    []string
	// query is the constant that holds the query.
	query string
}

// DeriveEndpointMethodNames sets method_name, and context_method_name where the existing
// code spells it differently from method_name + "WithContext", on each endpoint of pkg
// that shares its method name with another and has no method_name of its own. The name
// is that of the existing Get* method whose GraphQL document starts with the endpoint's
// path and name, such as GetDestinationsOrganization for
// actor.organization.aiNotifications.destinations. An endpoint without such a method
// keeps its default name. pkg's Queries are copied first, so the config it came from is
// not changed. It returns what it set.
func DeriveEndpointMethodNames(pkg *config.PackageConfig, existing map[string][]byte) ([]EndpointMethodName, error) {
	collisions := pkg.EndpointCollisions()
	if len(collisions) == 0 {
		return nil, nil
	}

	var methods []existingQueryMethod

	for _, file := range slices.Sorted(maps.Keys(existing)) {
		if !strings.HasSuffix(file, ".go") {
			continue
		}

		m, err := existingQueryMethods(existing[file])
		if err != nil {
			return nil, err
		}

		methods = append(methods, m...)
	}

	pkg.CloneQueries()

	var out []EndpointMethodName

	for _, group := range collisions {
		for _, ref := range group {
			q := pkg.Queries[ref.Query]
			e := &pkg.Queries[ref.Query].Endpoints[ref.Endpoint]

			if e.MethodName != "" {
				continue
			}

			want := append(slices.Clone(q.Path), e.Name)

			i := slices.IndexFunc(methods, func(m existingQueryMethod) bool {
				return len(m.path) >= len(want) && slices.Equal(m.path[:len(want)], want)
			})
			if i < 0 {
				continue
			}

			e.MethodName = methods[i].base

			d := EndpointMethodName{Path: slices.Clone(q.Path), Endpoint: e.Name, MethodName: e.MethodName}

			if methods[i].query != "" && methods[i].query != lowerFirstLetter(e.MethodName)+"Query" {
				e.QueryConstName = methods[i].query
				d.QueryConstName = e.QueryConstName
			}

			if methods[i].context != e.MethodName+"WithContext" {
				e.ContextMethodName = methods[i].context
				d.ContextMethodName = e.ContextMethodName
			}

			out = append(out, d)
		}
	}

	return out, nil
}

// existingQueryMethods lists the Get* methods of a client file that send a query, by
// the root path of the query. The method that sends it takes a context; the method
// callers use is the one that calls it with context.Background(), or, when the file has
// none, the name without "WithContext". Two methods of one path give the first by name.
func existingQueryMethods(src []byte) ([]existingQueryMethod, error) {
	p, err := parseAPIFile(src)
	if err != nil {
		return nil, err
	}

	var out []existingQueryMethod

	for _, name := range slices.Sorted(maps.Keys(p.funcs)) {
		if !strings.HasPrefix(name, "Get") {
			continue
		}

		fn := p.funcs[name]

		constName := p.queryConstName(name, name)
		if constName == "" || fn.Body == nil || !hasContextParam(fn) {
			continue
		}

		doc, ok := p.constString(constName)
		if !ok {
			continue
		}

		root := queryRootPath(doc)
		if len(root) == 0 {
			continue
		}

		base := ""

		for _, caller := range slices.Sorted(maps.Keys(p.funcs)) {
			if caller != name && callsWithBackground(p.funcs[caller], name) {
				base = caller

				break
			}
		}

		if base == "" {
			base = strings.Replace(name, "WithContext", "", 1)
			if base == name {
				continue
			}
		}

		out = append(out, existingQueryMethod{base: base, context: name, path: root, query: constName})
	}

	return out, nil
}

// hasContextParam reports whether the first parameter of fn is a context.Context.
func hasContextParam(fn *ast.FuncDecl) bool {
	if fn.Type.Params == nil || len(fn.Type.Params.List) == 0 {
		return false
	}

	sel, ok := fn.Type.Params.List[0].Type.(*ast.SelectorExpr)
	if !ok {
		return false
	}

	id, ok := sel.X.(*ast.Ident)

	return ok && id.Name == "context" && sel.Sel.Name == "Context"
}

// callsWithBackground reports whether fn calls a method called name with
// context.Background() as the first argument.
func callsWithBackground(fn *ast.FuncDecl, name string) bool {
	if fn == nil || fn.Body == nil {
		return false
	}

	found := false

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || found || len(call.Args) == 0 {
			return !found
		}

		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != name {
			return true
		}

		arg, ok := call.Args[0].(*ast.CallExpr)
		if !ok {
			return true
		}

		if s, ok := arg.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Background" {
			found = true
		}

		return true
	})

	return found
}

// queryRootPath is the chain of fields a query document selects from its operation
// down: the name of the first field of each selection set, until a field without one.
// A document that does not parse has none.
func queryRootPath(doc string) []string {
	d, err := parseGraphQL(doc)
	if err != nil || len(d.ops) == 0 || d.ops[0].kind != "query" {
		return nil
	}

	var out []string

	sel := d.ops[0].sel

	for len(sel) > 0 {
		var next *gqlSelection

		for _, s := range sel {
			if s.kind == selField {
				next = s

				break
			}
		}

		if next == nil {
			break
		}

		out = append(out, next.name)
		sel = next.sel
	}

	return out
}

func lowerFirstLetter(s string) string {
	if s == "" {
		return s
	}

	return strings.ToLower(s[:1]) + s[1:]
}

// OperationOverlay holds the argument settings derived for a package's mutations and
// query endpoints from the methods its existing client file already has. It is laid
// under the explicit config (see MergeOperationOverlay).
type OperationOverlay struct {
	// Mutations has one entry per mutation config entry that gets settings. Name is
	// the Name of the entry in the package config, and only the argument settings
	// are filled.
	Mutations []config.MutationConfig
	// Endpoints has one entry per endpoint config entry that gets settings.
	Endpoints []EndpointOverlay
	// Notes explain each method whose existing signature could not be kept by
	// settings, so it is generated as the schema says.
	Notes []string
}

// EndpointOverlay is the overlay of one endpoint entry, found by its query path, name and
// method name.
type EndpointOverlay struct {
	// Path is the query path of the entry.
	Path []string
	// Endpoint carries Name and MethodName of the entry and the derived argument settings.
	Endpoint config.EndpointConfig
}

// Empty reports whether the overlay changes nothing.
func (o OperationOverlay) Empty() bool {
	return len(o.Mutations) == 0 && len(o.Endpoints) == 0
}

// methodParam is one parameter of a method as the source spells it.
type methodParam struct {
	name string
	typ  string
}

// signatureOverlay is what it takes for the generated parameters to become the existing ones.
type signatureOverlay struct {
	exclude []string
	goTypes map[string]string
	rename  map[string]string
}

func (s signatureOverlay) empty() bool {
	return len(s.exclude) == 0 && len(s.goTypes) == 0 && len(s.rename) == 0
}

func (s signatureOverlay) equal(o signatureOverlay) bool {
	if len(s.exclude) != len(o.exclude) || len(s.goTypes) != len(o.goTypes) || len(s.rename) != len(o.rename) {
		return false
	}

	for i := range s.exclude {
		if s.exclude[i] != o.exclude[i] {
			return false
		}
	}

	for k, v := range s.goTypes {
		if o.goTypes[k] != v {
			return false
		}
	}

	for k, v := range s.rename {
		if o.rename[k] != v {
			return false
		}
	}

	return true
}

// parsedAPIFile is a client file reduced to what the derivation reads.
type parsedAPIFile struct {
	src   []byte
	fset  *token.FileSet
	funcs map[string]*ast.FuncDecl
	file  *ast.File
}

func parseAPIFile(src []byte) (*parsedAPIFile, error) {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "api.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}

	p := &parsedAPIFile{src: src, fset: fset, file: f, funcs: map[string]*ast.FuncDecl{}}

	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil {
			p.funcs[fn.Name.Name] = fn
		}
	}

	return p, nil
}

func (p *parsedAPIFile) text(n ast.Node) string {
	return strings.Join(strings.Fields(string(p.src[p.fset.Position(n.Pos()).Offset:p.fset.Position(n.End()).Offset])), " ")
}

// params lists the parameters of a method, without the context of a WithContext variant
// when dropCtx is set.
func (p *parsedAPIFile) params(fn *ast.FuncDecl, dropCtx bool) []methodParam {
	var out []methodParam

	for _, field := range fn.Type.Params.List {
		typ := p.text(field.Type)

		if len(field.Names) == 0 {
			out = append(out, methodParam{name: "_", typ: typ})
			continue
		}

		for _, n := range field.Names {
			out = append(out, methodParam{name: n.Name, typ: typ})
		}
	}

	if dropCtx && len(out) > 0 {
		out = out[1:]
	}

	return out
}

// signature returns the parameters of a method and its WithContext variant, from the base
// method, or from the variant without its context when the file has no base method.
func (p *parsedAPIFile) signature(method, ctxMethod string) ([]methodParam, bool) {
	if fn, ok := p.funcs[method]; ok {
		return p.params(fn, false), true
	}

	if fn, ok := p.funcs[ctxMethod]; ok {
		return p.params(fn, true), true
	}

	return nil, false
}

// varKeys maps each parameter of the method to the GraphQL variables it fills, read from
// the `vars` map the method builds.
func (p *parsedAPIFile) varKeys(method, ctxMethod string) map[string][]string {
	fn := p.funcs[ctxMethod]
	if fn == nil {
		fn = p.funcs[method]
	}

	if fn == nil || fn.Body == nil {
		return nil
	}

	keys := map[string][]string{}
	found := false

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if found {
			return false
		}

		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}

		if _, isMap := lit.Type.(*ast.MapType); !isMap {
			return true
		}

		found = true

		for _, el := range lit.Elts {
			kv, ok := el.(*ast.KeyValueExpr)
			if !ok {
				continue
			}

			k, kok := kv.Key.(*ast.BasicLit)
			v, vok := kv.Value.(*ast.Ident)

			if !kok || !vok || k.Kind != token.STRING {
				continue
			}

			if key, err := strconv.Unquote(k.Value); err == nil {
				keys[v.Name] = append(keys[v.Name], key)
			}
		}

		return false
	})

	return keys
}

// resolve returns the name of the method that has name, ignoring case: the generator
// spells acronyms in the name of a field (Guid as GUID) that the config spells otherwise.
func (p *parsedAPIFile) resolve(name string) string {
	if _, ok := p.funcs[name]; ok {
		return name
	}

	for n := range p.funcs {
		if strings.EqualFold(n, name) {
			return n
		}
	}

	return name
}

// queryConstName returns the name of the constant that the method sends as its query, the
// argument that comes before `vars` in the call.
func (p *parsedAPIFile) queryConstName(method, ctxMethod string) string {
	fn := p.funcs[ctxMethod]
	if fn == nil {
		fn = p.funcs[method]
	}

	if fn == nil || fn.Body == nil {
		return ""
	}

	name := ""

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || name != "" {
			return name == ""
		}

		for i := 1; i < len(call.Args); i++ {
			if v, ok := call.Args[i].(*ast.Ident); ok && v.Name == "vars" {
				if q, ok := call.Args[i-1].(*ast.Ident); ok {
					name = q.Name
				}
			}
		}

		return true
	})

	return name
}

// constString returns the value of a string constant of the file.
func (p *parsedAPIFile) constString(name string) (string, bool) {
	for _, d := range p.file.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}

		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Names) == 0 || vs.Names[0].Name != name || len(vs.Values) == 0 {
				continue
			}

			if lit, ok := vs.Values[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil {
					return s, true
				}
			}
		}
	}

	return "", false
}

var queryArgument = regexp.MustCompile(`(\w+)\s*:\s*\$\w+`)

// endpointArguments returns the names of the arguments the query passes to the endpoint
// field, which are the ones exclude_arguments and the other argument options act on.
// The arguments of the fields on the path to it are not among them.
func endpointArguments(query, endpoint string) map[string]bool {
	args := map[string]bool{}

	// The declaration of the variables comes first and ends where the selection starts.
	if i := strings.Index(query, ") {"); i >= 0 {
		query = query[i+3:]
	}

	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(endpoint) + `\s*\(([^)]*)\)`)

	m := re.FindStringSubmatch(query)
	if m == nil {
		return args
	}

	for _, a := range queryArgument.FindAllStringSubmatch(m[1], -1) {
		args[a[1]] = true
	}

	return args
}

// genParam is a generated parameter with the arguments it fills, or none when it is not an
// argument of the operation (a parameter of the query path).
type genParam struct {
	methodParam
	// args are the GraphQL argument names the parameter fills.
	args []string
}

func (g genParam) isArgument() bool { return len(g.args) > 0 }

// deriveSignature finds what turns the generated parameters into the existing ones.
// isArg reports whether a variable name is an argument of the operation.
func deriveSignature(existing, generated []methodParam, keys map[string][]string, isArg func(string) bool) (signatureOverlay, error) {
	gen := make([]genParam, len(generated))
	names := map[string]bool{}

	for i, g := range generated {
		gen[i].methodParam = g
		names[g.name] = true

		argOnly := len(keys[g.name]) > 0

		for _, k := range keys[g.name] {
			if !isArg(k) {
				argOnly = false
			}
		}

		if argOnly {
			gen[i].args = keys[g.name]
		}
	}

	m, n := len(existing), len(gen)
	if m > n {
		return signatureOverlay{}, fmt.Errorf("it takes %d parameters and the schema gives %d", m, n)
	}

	negInf := math.Inf(-1)

	score := func(e methodParam, g genParam) float64 {
		nameEq := e.name == g.name
		typeEq := e.typ == g.typ

		if !g.isArgument() {
			// Nothing in the config changes a parameter of the query path.
			if nameEq && typeEq {
				return 4
			}

			return negInf
		}

		// A new name that is another parameter's name would swap two parameters.
		if !nameEq && names[e.name] {
			return negInf
		}

		s := 0.0

		if nameEq {
			s += 4
		}

		switch {
		case typeEq:
			s += 2
		case strings.TrimPrefix(e.typ, "*") == strings.TrimPrefix(g.typ, "*"):
			s++
		}

		return s
	}

	// dp[i][j]: the best score matching the first i existing parameters to the first j
	// generated ones, where every generated parameter left unmatched is an argument.
	dp := make([][]float64, m+1)
	for i := range dp {
		dp[i] = make([]float64, n+1)
		for j := range dp[i] {
			dp[i][j] = negInf
		}
	}

	dp[0][0] = 0

	for j := 0; j < n; j++ {
		if gen[j].isArgument() {
			dp[0][j+1] = dp[0][j]
		}
	}

	for i := 0; i <= m; i++ {
		for j := 0; j < n; j++ {
			if i > 0 && gen[j].isArgument() && dp[i][j] > dp[i][j+1] {
				dp[i][j+1] = dp[i][j]
			}

			if i < m && dp[i][j] > negInf {
				if s := score(existing[i], gen[j]); s > negInf && dp[i][j]+s > dp[i+1][j+1] {
					dp[i+1][j+1] = dp[i][j] + s
				}
			}
		}
	}

	if dp[m][n] == negInf {
		return signatureOverlay{}, fmt.Errorf("its parameters (%s) cannot be matched in order to the schema's (%s) by name and type, or a parameter of the query path is missing",
			overlayJoinParams(existing), overlayJoinParams(generated))
	}

	// Walk back to see which generated parameter each existing one took.
	matched := make([]int, m)
	i, j := m, n

	for j > 0 {
		if i > 0 && dp[i][j] > negInf {
			if s := score(existing[i-1], gen[j-1]); s > negInf && dp[i-1][j-1] > negInf && dp[i-1][j-1]+s == dp[i][j] {
				matched[i-1] = j - 1
				i--
				j--

				continue
			}
		}

		j--
	}

	taken := make([]bool, n)
	for _, j := range matched {
		taken[j] = true
	}

	out := signatureOverlay{goTypes: map[string]string{}, rename: map[string]string{}}

	for j, g := range gen {
		if !taken[j] {
			out.exclude = append(out.exclude, g.args...)
		}
	}

	for i, e := range existing {
		g := gen[matched[i]]
		if !g.isArgument() {
			continue
		}

		for _, arg := range g.args {
			if e.name != g.name {
				out.rename[arg] = e.name
			}

			if e.typ != g.typ {
				out.goTypes[arg] = e.typ
			}
		}
	}

	return out, nil
}

func overlayJoinParams(ps []methodParam) string {
	parts := make([]string, len(ps))
	for i, p := range ps {
		parts[i] = p.name + " " + p.typ
	}

	return strings.Join(parts, ", ")
}

func overlayUpperFirst(s string) string {
	if s == "" {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}

// endpointMethodNames are the Go names of an endpoint's method and its WithContext
// variant, as the generator names them.
func endpointMethodNames(e config.EndpointConfig) (method, ctxMethod string) {
	return e.MethodNames()
}

// matchesMutation reports whether a mutation config entry, whose name is a pattern
// matched against the whole mutation name, generates the method.
func matchesMutation(pattern, method string) bool {
	if pattern == "" {
		return false
	}

	if pattern[0] != '^' {
		pattern = "^" + pattern
	}

	if pattern[len(pattern)-1] != '$' {
		pattern += "$"
	}

	// The method is spelled the Go way (NRQL for Nrql), the pattern the GraphQL way.
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return false
	}

	return re.MatchString(method)
}

// DeriveOperationOverlay finds, for each method that both the existing and the generated
// client file declare, what has to be configured on its mutation or endpoint so that
// regenerating keeps the existing parameters:
//
//   - exclude_arguments for each schema argument the existing method does not take,
//   - argument_go_types for each parameter whose Go type differs,
//   - rename_arguments for each parameter whose name differs.
//
// The methods are found in pkg: an endpoint by its method name, a mutation by the
// pattern its name gives. A method that is only in one file, or whose operation sets
// update_existing or keep_existing, is left alone. A method whose parameters cannot be
// kept by these settings (more of them than the schema gives, another order, a parameter
// of the query path dropped) is reported in Notes and generated as the schema says.
// Both files are read as the generator wrote them: generatedAPIGo is the output for pkg
// without the overlay.
func DeriveOperationOverlay(existingAPIGo, generatedAPIGo []byte, pkg config.PackageConfig) (OperationOverlay, error) {
	var overlay OperationOverlay

	existing, err := parseAPIFile(existingAPIGo)
	if err != nil {
		return overlay, fmt.Errorf("existing client file: %w", err)
	}

	generated, err := parseAPIFile(generatedAPIGo)
	if err != nil {
		return overlay, fmt.Errorf("generated client file: %w", err)
	}

	claimed := map[string]bool{}

	// derive reads one method pair. ok is false when either file lacks it.
	derive := func(method, ctxMethod string, isArg func(string) bool) (sig signatureOverlay, ok bool) {
		method, ctxMethod = generated.resolve(method), generated.resolve(ctxMethod)
		claimed[method] = true
		claimed[ctxMethod] = true

		have, haveOK := existing.signature(method, ctxMethod)
		want, wantOK := generated.signature(method, ctxMethod)

		if !haveOK || !wantOK {
			return signatureOverlay{}, false
		}

		sig, err := deriveSignature(have, want, generated.varKeys(method, ctxMethod), isArg)
		if err != nil {
			overlay.Notes = append(overlay.Notes, fmt.Sprintf("method %s keeps the schema's signature: %v", method, err))
			return signatureOverlay{}, false
		}

		return sig, true
	}

	for _, q := range pkg.Queries {
		for _, e := range q.Endpoints {
			method, ctxMethod := endpointMethodNames(e)

			if e.KeepExisting || e.UpdateExisting {
				claimed[method], claimed[ctxMethod] = true, true
				continue
			}

			query, _ := generated.constString(generated.queryConstName(generated.resolve(method), generated.resolve(ctxMethod)))
			args := endpointArguments(query, e.Name)

			sig, ok := derive(method, ctxMethod, func(k string) bool { return args[k] })
			if !ok || sig.empty() {
				continue
			}

			overlay.Endpoints = append(overlay.Endpoints, EndpointOverlay{
				Path: q.Path,
				Endpoint: config.EndpointConfig{
					Name:             e.Name,
					MethodName:       e.MethodName,
					ExcludeArguments: sig.exclude,
					ArgumentGoTypes:  overlayNilIfEmpty(sig.goTypes),
					RenameArguments:  overlayNilIfEmpty(sig.rename),
				},
			})
		}
	}

	// Mutations: the methods of the generated file that no endpoint claimed.
	var methods []string

	for name, fn := range generated.funcs {
		if fn.Recv != nil && !claimed[name] && !strings.HasSuffix(name, "WithContext") && !isAdditionalArgumentsMethod(generated, name) {
			methods = append(methods, name)
		}
	}

	sort.Strings(methods)

	type derived struct {
		sig     signatureOverlay
		methods []string
	}

	byEntry := map[int]*derived{}
	mixed := map[int]bool{}

	for _, method := range methods {
		entry := -1

		for i, m := range pkg.Mutations {
			if matchesMutation(m.Name, method) {
				entry = i
				break
			}
		}

		if entry < 0 || pkg.Mutations[entry].KeepExisting || pkg.Mutations[entry].UpdateExisting {
			continue
		}

		sig, ok := derive(method, method+"WithContext", func(string) bool { return true })
		if !ok {
			continue
		}

		if d, seen := byEntry[entry]; seen {
			if !d.sig.equal(sig) {
				mixed[entry] = true
			}

			d.methods = append(d.methods, method)

			continue
		}

		byEntry[entry] = &derived{sig: sig, methods: []string{method}}
	}

	for i, m := range pkg.Mutations {
		d, ok := byEntry[i]
		if !ok {
			continue
		}

		if mixed[i] {
			overlay.Notes = append(overlay.Notes, fmt.Sprintf("mutation %q matches methods %s whose existing signatures differ, so one setting cannot keep them all; name each mutation in its own entry", m.Name, strings.Join(d.methods, ", ")))
			continue
		}

		if d.sig.empty() {
			continue
		}

		overlay.Mutations = append(overlay.Mutations, config.MutationConfig{
			Name:             m.Name,
			ExcludeArguments: d.sig.exclude,
			ArgumentGoTypes:  overlayNilIfEmpty(d.sig.goTypes),
			RenameArguments:  overlayNilIfEmpty(d.sig.rename),
		})
	}

	return overlay, nil
}

// isAdditionalArgumentsMethod reports whether name is the second method of a mutation with
// additional_arguments_method: the file has the method of the same name without the suffix.
// It takes every argument of the schema by design, so no signature of an existing method is
// derived for it.
func isAdditionalArgumentsMethod(f *parsedAPIFile, name string) bool {
	base, ok := strings.CutSuffix(name, config.AdditionalArgumentsSuffix)

	return ok && f.funcs[base] != nil
}

func overlayNilIfEmpty(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}

	return m
}

// MergeOperationOverlay returns pkg with the overlay laid under its own settings: the
// package config wins wherever it sets something for an argument. An operation that sets
// update_existing or keep_existing gets nothing. pkg is not changed.
func MergeOperationOverlay(pkg config.PackageConfig, overlay OperationOverlay) config.PackageConfig {
	out := pkg
	out.Mutations = append([]config.MutationConfig(nil), pkg.Mutations...)
	out.Queries = make([]config.Query, len(pkg.Queries))

	for i, q := range pkg.Queries {
		out.Queries[i] = q
		out.Queries[i].Endpoints = append([]config.EndpointConfig(nil), q.Endpoints...)
	}

	for _, o := range overlay.Mutations {
		for i := range out.Mutations {
			m := &out.Mutations[i]
			if m.Name != o.Name || m.KeepExisting || m.UpdateExisting {
				continue
			}

			m.ExcludeArguments, m.ArgumentGoTypes, m.RenameArguments = mergeArgumentSettings(
				argumentSettings{m.ExcludeArguments, m.ArgumentGoTypes, m.RenameArguments, nil},
				argumentSettings{o.ExcludeArguments, o.ArgumentGoTypes, o.RenameArguments, nil})
		}
	}

	for _, o := range overlay.Endpoints {
		for qi := range out.Queries {
			if !overlayEqualStrings(out.Queries[qi].Path, o.Path) {
				continue
			}

			for i := range out.Queries[qi].Endpoints {
				e := &out.Queries[qi].Endpoints[i]
				if e.Name != o.Endpoint.Name || e.MethodName != o.Endpoint.MethodName || e.KeepExisting || e.UpdateExisting {
					continue
				}

				e.ExcludeArguments, e.ArgumentGoTypes, e.RenameArguments = mergeArgumentSettings(
					argumentSettings{e.ExcludeArguments, e.ArgumentGoTypes, e.RenameArguments, e.IncludeArguments},
					argumentSettings{o.Endpoint.ExcludeArguments, o.Endpoint.ArgumentGoTypes, o.Endpoint.RenameArguments, nil})
			}
		}
	}

	return out
}

type argumentSettings struct {
	exclude []string
	goTypes map[string]string
	rename  map[string]string
	// include lists arguments the explicit config says are sent.
	include []string
}

// mergeArgumentSettings lays the derived settings under the explicit ones. A derived
// exclusion is not added for an argument the explicit config uses (renames, types or
// sends), and a derived rename or type is not added for an argument it excludes.
func mergeArgumentSettings(explicit, derived argumentSettings) ([]string, map[string]string, map[string]string) {
	excluded := map[string]bool{}
	exclude := append([]string(nil), explicit.exclude...)

	for _, a := range exclude {
		excluded[a] = true
	}

	used := func(a string) bool {
		if _, ok := explicit.goTypes[a]; ok {
			return true
		}

		if _, ok := explicit.rename[a]; ok {
			return true
		}

		for _, i := range explicit.include {
			if i == a {
				return true
			}
		}

		return false
	}

	for _, a := range derived.exclude {
		if !excluded[a] && !used(a) {
			exclude = append(exclude, a)
			excluded[a] = true
		}
	}

	merge := func(explicit, derived map[string]string) map[string]string {
		if len(explicit) == 0 && len(derived) == 0 {
			return explicit
		}

		out := make(map[string]string, len(explicit)+len(derived))

		for k, v := range derived {
			if !excluded[k] {
				out[k] = v
			}
		}

		for k, v := range explicit {
			out[k] = v
		}

		if len(out) == 0 {
			return nil
		}

		return out
	}

	return exclude, merge(explicit.goTypes, derived.goTypes), merge(explicit.rename, derived.rename)
}

func overlayEqualStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}

// UpdateExistingMethods names the declarations of the existing client file whose signature a
// change is wanted for: the methods of each mutation and endpoint of pkg that sets
// update_existing, and the second methods of additional_arguments_method that are generated
// again, as "Receiver.Method" with their WithContext variants, and the constants
// that hold their documents. It is the updateExisting argument of ReviewExisting, and the
// names that are not kept as hand edits, since the whole operation is generated again.
func UpdateExistingMethods(existingAPIGo []byte, pkg config.PackageConfig) (map[string]bool, error) {
	out := map[string]bool{}

	var wanted []string

	for _, m := range pkg.Mutations {
		if m.UpdateExisting {
			wanted = append(wanted, "mutation:"+m.Name)
		}

		// The second method of additional_arguments_method that is generated again: the
		// declaration the key asks for, not a change to an existing one.
		if m.AdditionalMethod != nil {
			for _, f := range m.AdditionalMethod.Regenerated {
				wanted = append(wanted, "mutation:"+regexp.QuoteMeta(f+config.AdditionalArgumentsSuffix))
			}
		}
	}

	for _, q := range pkg.Queries {
		for _, e := range q.Endpoints {
			if e.UpdateExisting {
				method, ctxMethod := endpointMethodNames(e)
				wanted = append(wanted, "method:"+method, "method:"+ctxMethod)
			}
		}
	}

	if len(wanted) == 0 {
		return out, nil
	}

	existing, err := parseAPIFile(existingAPIGo)
	if err != nil {
		return nil, fmt.Errorf("existing client file: %w", err)
	}

	for name, fn := range existing.funcs {
		recv := receiverName(fn.Recv.List[0].Type)
		base := strings.TrimSuffix(name, "WithContext")

		for _, w := range wanted {
			kind, pattern, _ := strings.Cut(w, ":")

			if (kind == "method" && pattern == name) || (kind == "mutation" && matchesMutation(pattern, base)) {
				out[recv+"."+name] = true

				// The document goes with the method: it has to declare what the method sends.
				if c := existing.queryConstName(base, base+"WithContext"); c != "" {
					out[c] = true
				}
			}
		}
	}

	return out, nil
}

// MethodDeclarations returns the names to keep an existing client file's method, its
// WithContext variant and the constant holding its query as they are, in the form
// MergeHandWritten takes: "Receiver.Method" and the constant's name. ok is false when
// the file has neither method. The names are matched ignoring case.
func MethodDeclarations(existingAPIGo []byte, method, ctxMethod string) (names []string, ok bool, err error) {
	existing, err := parseAPIFile(existingAPIGo)
	if err != nil {
		return nil, false, fmt.Errorf("existing client file: %w", err)
	}

	method, ctxMethod = existing.resolve(method), existing.resolve(ctxMethod)

	for _, name := range []string{method, ctxMethod} {
		if fn, has := existing.funcs[name]; has {
			names = append(names, receiverName(fn.Recv.List[0].Type)+"."+name)
			ok = true
		}
	}

	if c := existing.queryConstName(method, ctxMethod); c != "" {
		names = append(names, c)
	}

	return names, ok, nil
}

// HasMutationMethod reports whether the client source declares a method whose name a
// mutation config entry, a pattern, generates.
func HasMutationMethod(existingAPIGo []byte, pattern string) bool {
	p, err := parseAPIFile(existingAPIGo)
	if err != nil {
		return false
	}

	for name := range p.funcs {
		if matchesMutation(pattern, name) {
			return true
		}
	}

	return false
}

// PositionalLiteral is a composite literal of a struct type, written without field
// names, in code nobody generates.
type PositionalLiteral struct {
	// Type is the name of the struct type.
	Type string
	// File and Line say where the literal is.
	File string
	Line int
}

// PositionalLiterals finds the literals without keys of the struct types in types, in
// the hand-written files, by file name to source: `T{a, b}`, `&T{a, b}`, and the elements of
// `[]T{{a, b}}`, `[]*T{{a, b}}`, `[N]T{{a, b}}` and `map[K]T{k: {a, b}}`, where the type is
// left out. A file marked "Code generated ... DO NOT EDIT" is not hand-written, and a file
// that does not parse is skipped. In a test file of the external package pkgName_test the type
// is written `pkgName.T`. The result is sorted by file, line and type.
//
// A literal of no fields, `T{}`, has no positions and is not one.
func PositionalLiterals(files map[string][]byte, pkgName string, types map[string]bool) []PositionalLiteral {
	var out []PositionalLiteral

	for _, name := range slices.Sorted(keysOf(files)) {
		fset := token.NewFileSet()

		f, err := parser.ParseFile(fset, name, files[name], parser.SkipObjectResolution|parser.ParseComments)
		if err != nil || isGenerated(f) {
			continue
		}

		external := strings.HasSuffix(f.Name.Name, "_test")

		// typeName is the struct type a type expression names, or empty.
		typeName := func(e ast.Expr) string {
			if star, ok := e.(*ast.StarExpr); ok {
				e = star.X
			}

			switch x := e.(type) {
			case *ast.Ident:
				if !external && types[x.Name] {
					return x.Name
				}
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && external && id.Name == pkgName && types[x.Sel.Name] {
					return x.Sel.Name
				}
			}

			return ""
		}

		var visit func(lit *ast.CompositeLit, elided string)

		visit = func(lit *ast.CompositeLit, elided string) {
			t := elided
			if lit.Type != nil {
				t = typeName(lit.Type)
			}

			if t != "" && len(lit.Elts) > 0 && !hasKeys(lit) {
				out = append(out, PositionalLiteral{Type: t, File: name, Line: fset.Position(lit.Pos()).Line})
			}

			// What an element of this literal is, when it does not say.
			elem := ""

			if lit.Type != nil {
				switch x := lit.Type.(type) {
				case *ast.ArrayType:
					elem = typeName(x.Elt)
				case *ast.MapType:
					elem = typeName(x.Value)
				}
			}

			for _, e := range lit.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok {
					// A key can hold a literal too.
					ast.Inspect(kv.Key, func(n ast.Node) bool { return descend(n, "", visit) })

					e = kv.Value
				}

				// An element without a type is of the element type; & may precede one.
				if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
					e = u.X
				}

				if inner, ok := e.(*ast.CompositeLit); ok {
					visit(inner, elem)

					continue
				}

				ast.Inspect(e, func(n ast.Node) bool { return descend(n, "", visit) })
			}
		}

		// Only the outermost literals: visit looks at what is inside each.
		ast.Inspect(f, func(n ast.Node) bool { return descend(n, "", visit) })
	}

	slices.SortStableFunc(out, func(a, b PositionalLiteral) int {
		if c := strings.Compare(a.File, b.File); c != 0 {
			return c
		}

		if a.Line != b.Line {
			return a.Line - b.Line
		}

		return strings.Compare(a.Type, b.Type)
	})

	return out
}

// descend visits n if it is a composite literal and reports whether the walk goes on
// into n, which it does not when visit has handled it.
func descend(n ast.Node, elided string, visit func(*ast.CompositeLit, string)) bool {
	lit, ok := n.(*ast.CompositeLit)
	if !ok {
		return true
	}

	visit(lit, elided)

	return false
}

// hasKeys reports whether the literal's elements are `key: value`.
func hasKeys(lit *ast.CompositeLit) bool {
	for _, e := range lit.Elts {
		if _, ok := e.(*ast.KeyValueExpr); ok {
			return true
		}
	}

	return false
}

func keysOf[V any](m map[string]V) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// StructTypes lists the names of the struct types the sources declare at the top level.
func StructTypes(files map[string][]byte) map[string]bool {
	out := map[string]bool{}

	for name := range structShapes(files) {
		out[name] = true
	}

	return out
}

// StructFieldsDiffer reports whether the struct type name has other fields in generated
// than in existing: other names, types or order, or other tags. Both must declare it as
// a struct, or it reports false.
func StructFieldsDiffer(existing, generated map[string][]byte, name string) bool {
	e, ok := structShapes(existing)[name]
	if !ok {
		return false
	}

	g, ok := structShapes(generated)[name]
	if !ok {
		return false
	}

	return !slices.Equal(e, g)
}

// StructJSONNames maps each struct type of the sources, by its Go name, to the json names of
// its fields.
func StructJSONNames(files map[string][]byte) map[string]map[string]bool {
	out := map[string]map[string]bool{}

	for _, file := range slices.Sorted(keysOf(files)) {
		f, err := parser.ParseFile(token.NewFileSet(), file, files[file], parser.SkipObjectResolution)
		if err != nil {
			continue
		}

		for name, st := range structTypes(f) {
			names := map[string]bool{}

			for _, sh := range fieldShapes(st) {
				names[sh.json] = true
			}

			out[name] = names
		}
	}

	return out
}

// structShapes maps each struct type of the sources to its fields, one entry each, as
// "names type tag".
func structShapes(files map[string][]byte) map[string][]string {
	out := map[string][]string{}

	for _, file := range slices.Sorted(keysOf(files)) {
		fset := token.NewFileSet()

		f, err := parser.ParseFile(fset, file, files[file], parser.SkipObjectResolution)
		if err != nil {
			continue
		}

		text := func(n ast.Node) string {
			return strings.Join(strings.Fields(string(files[file][fset.Position(n.Pos()).Offset:fset.Position(n.End()).Offset])), " ")
		}

		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}

			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}

				st, ok := ts.Type.(*ast.StructType)
				if !ok {
					continue
				}

				fields := []string{}

				for _, fld := range st.Fields.List {
					var names []string
					for _, n := range fld.Names {
						names = append(names, n.Name)
					}

					entry := fmt.Sprintf("%s %s", strings.Join(names, ","), text(fld.Type))
					if fld.Tag != nil {
						entry += " " + fld.Tag.Value
					}

					fields = append(fields, entry)
				}

				out[ts.Name.Name] = fields
			}
		}
	}

	return out
}
