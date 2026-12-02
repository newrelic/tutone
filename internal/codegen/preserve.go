package codegen

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Markers that pin a declaration in a generated file. A declaration whose text
// contains either one, in any case, is kept exactly as it is in the existing file,
// and the generator's own version of it, if any, is dropped.
const (
	MarkerDoNotDelete     = "DO NOT DELETE"
	MarkerDoNotRegenerate = "DO NOT REGENERATE"
)

var markers = []string{MarkerDoNotDelete, MarkerDoNotRegenerate}

// decl is one top-level declaration located in a source file.
type decl struct {
	// names are the identifiers it declares, namespaced so a func, a method and a
	// package-level identifier cannot be confused.
	names      []string
	start, end int
	text       string
	// upper is text in upper case, so a marker is found whatever its case.
	upper string
	// receiver is the type name of a method's receiver, empty for anything else.
	receiver string
}

// has reports whether the declaration's text, doc comment included, contains marker.
func (d decl) has(marker string) bool {
	return strings.Contains(d.upper, marker)
}

// keepSet is the declarations config pins without a marker. A name pins the type,
// const, var or function of that name and every method of a type of that name. A
// name of the form Type.Method pins that one method.
type keepSet struct {
	keys      map[string]bool
	receivers map[string]bool
}

func newKeepSet(names []string) keepSet {
	k := keepSet{keys: map[string]bool{}, receivers: map[string]bool{}}

	for _, n := range names {
		if n == "" {
			continue
		}

		if strings.Contains(n, ".") {
			k.keys["method:"+n] = true

			continue
		}

		k.keys["id:"+n] = true
		k.keys["func:"+n] = true
		k.receivers[n] = true
	}

	return k
}

// has reports whether d is one of the declarations the set pins.
func (k keepSet) has(d decl) bool {
	if d.receiver != "" && k.receivers[d.receiver] {
		return true
	}

	for _, n := range d.names {
		if k.keys[n] {
			return true
		}
	}

	return false
}

// pinned reports whether the existing declaration d is kept as written: keep pins
// it, or its text carries a marker that twin, the generator's declaration of the
// same name, does not. A schema description can hold the same words, which must
// not pin the declaration it is generated into.
func (d decl) pinned(twin *decl, keep keepSet) bool {
	if keep.has(d) {
		return true
	}

	for _, m := range markers {
		if d.has(m) && (twin == nil || !twin.has(m)) {
			return true
		}
	}

	return false
}

// MergeHandWritten carries hand-written top-level declarations from the existing
// version of a generated file into the freshly generated one.
//
// A declaration from the existing file is kept when
//   - the generator does not produce any identifier it declares, or
//   - it is pinned: its text, doc comment and body included, contains DO NOT DELETE
//     or DO NOT REGENERATE and the generator's declaration of the same name does
//     not, or keep names it. A keep name stands in for a marker on the type, const,
//     var or function of that name and on every method of a type of that name; Type.Method
//     stands for that one method. A pinned declaration also replaces the generator's declaration of the same
//     name, in place.
//
// Anything else is the generator's own output and is replaced by the new version.
// Imports the kept code needs are carried over; the caller runs goimports after,
// which drops any that turn out to be unused.
//
// Both inputs must be valid Go. The names of what was carried over are returned.
func MergeHandWritten(generated, existing []byte, keep ...string) ([]byte, []string, error) {
	fset := token.NewFileSet()

	newFile, err := parser.ParseFile(fset, "generated.go", generated, parser.ParseComments)
	if err != nil {
		return nil, nil, fmt.Errorf("parsing generated source: %w", err)
	}

	oldFile, err := parser.ParseFile(fset, "existing.go", existing, parser.ParseComments)
	if err != nil {
		return nil, nil, fmt.Errorf("existing file does not parse, refusing to overwrite it: %w", err)
	}

	newDecls := collectDecls(fset, newFile, generated)
	oldDecls := collectDecls(fset, oldFile, existing)

	generatedNames := map[string]int{}

	for i, d := range newDecls {
		for _, n := range d.names {
			generatedNames[n] = i
		}
	}

	pins := newKeepSet(keep)

	var (
		edits    []textEdit
		appended []string
		kept     []string
		consumed = map[int]bool{}
	)

	for _, od := range oldDecls {
		twin, hasTwin := -1, false

		for _, n := range od.names {
			if i, ok := generatedNames[n]; ok {
				twin, hasTwin = i, true
				break
			}
		}

		var generatedTwin *decl
		if hasTwin {
			generatedTwin = &newDecls[twin]
		}

		pinned := od.pinned(generatedTwin, pins)

		switch {
		case pinned && hasTwin && !consumed[twin]:
			// Pinned: the existing text wins, in the generator's position.
			consumed[twin] = true
			edits = append(edits, textEdit{newDecls[twin].start, newDecls[twin].end, od.text})
			kept = append(kept, od.names...)
		case pinned, !hasTwin:
			// Pinned with nothing to replace, or not something the generator makes.
			appended = append(appended, od.text)
			kept = append(kept, od.names...)
		}
	}

	out := applyEdits(generated, edits)

	if len(appended) > 0 || len(edits) > 0 {
		out = addMissingImports(out, oldFile)
	}

	if len(appended) > 0 {
		out = append(out, []byte("\n\n"+strings.Join(appended, "\n\n")+"\n")...)
	}

	sort.Strings(kept)

	return out, displayNames(kept), nil
}

type textEdit struct {
	start, end int
	text       string
}

// applyEdits applies non-overlapping edits to src, last first so offsets hold.
func applyEdits(src []byte, edits []textEdit) []byte {
	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })

	out := append([]byte(nil), src...)

	for _, e := range edits {
		out = append(out[:e.start:e.start], append([]byte(e.text), out[e.end:]...)...)
	}

	return out
}

// collectDecls lists the top-level declarations of file, other than imports.
func collectDecls(fset *token.FileSet, file *ast.File, src []byte) []decl {
	var decls []decl

	for _, d := range file.Decls {
		var (
			names    []string
			doc      *ast.CommentGroup
			receiver string
		)

		switch v := d.(type) {
		case *ast.FuncDecl:
			doc = v.Doc
			names = []string{funcKey(v)}

			if v.Recv != nil && len(v.Recv.List) > 0 {
				receiver = receiverName(v.Recv.List[0].Type)
			}
		case *ast.GenDecl:
			if v.Tok == token.IMPORT {
				continue
			}

			doc = v.Doc

			for _, spec := range v.Specs {
				names = append(names, specNames(spec)...)
			}
		default:
			continue
		}

		start := fset.Position(d.Pos()).Offset
		if doc != nil {
			start = fset.Position(doc.Pos()).Offset
		}

		end := fset.Position(d.End()).Offset
		text := string(src[start:end])

		decls = append(decls, decl{
			names: names,
			start: start,
			end:   end,
			text:  text,
			upper: strings.ToUpper(text),

			receiver: receiver,
		})
	}

	return decls
}

// funcKey names a function or method. Methods are keyed by receiver type, so
// (*T).Get and (*U).Get are different declarations.
func funcKey(f *ast.FuncDecl) string {
	if f.Recv == nil || len(f.Recv.List) == 0 {
		return "func:" + f.Name.Name
	}

	return "method:" + receiverName(f.Recv.List[0].Type) + "." + f.Name.Name
}

func receiverName(e ast.Expr) string {
	if id := receiverIdent(e); id != nil {
		return id.Name
	}

	return "?"
}

// receiverIdent finds the type name in a receiver's type, through a pointer, type
// parameters and parentheses, or returns nil.
func receiverIdent(e ast.Expr) *ast.Ident {
	switch v := e.(type) {
	case *ast.StarExpr:
		return receiverIdent(v.X)
	case *ast.ParenExpr:
		return receiverIdent(v.X)
	case *ast.IndexExpr:
		return receiverIdent(v.X)
	case *ast.IndexListExpr:
		return receiverIdent(v.X)
	case *ast.Ident:
		return v
	}

	return nil
}

// specNames returns the package-level identifiers a spec declares. Types,
// consts and vars share one namespace in Go, so they share one key space here.
func specNames(spec ast.Spec) []string {
	var names []string

	switch s := spec.(type) {
	case *ast.TypeSpec:
		names = append(names, "id:"+s.Name.Name)
	case *ast.ValueSpec:
		for _, n := range s.Names {
			if n.Name != "_" {
				names = append(names, "id:"+n.Name)
			}
		}
	}

	return names
}

func displayNames(keys []string) []string {
	out := make([]string, 0, len(keys))

	for _, k := range keys {
		out = append(out, k[strings.Index(k, ":")+1:])
	}

	return out
}

// addMissingImports adds, to src, the imports of old that src lacks. src gets a
// second import declaration right after its package clause, which is legal Go,
// and goimports later merges and prunes it.
func addMissingImports(src []byte, old *ast.File) []byte {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "src.go", src, parser.ImportsOnly)
	if err != nil {
		return src
	}

	have := map[string]bool{}

	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		have[p] = true
	}

	var lines []string

	for _, imp := range old.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		if have[p] {
			continue
		}

		line := "\t" + imp.Path.Value
		if imp.Name != nil {
			line = "\t" + imp.Name.Name + " " + imp.Path.Value
		}

		lines = append(lines, line)
	}

	if len(lines) == 0 {
		return src
	}

	insertAt := fset.Position(f.Name.End()).Offset
	block := "\n\nimport (\n" + strings.Join(lines, "\n") + "\n)\n"

	return append(append(append([]byte(nil), src[:insertAt]...), []byte(block)...), src[insertAt:]...)
}

// ChangedDecl is an exported declaration of the existing code that the generated
// code declares differently.
type ChangedDecl struct {
	// Name is the declaration: a type, function, const or var by its name, a method
	// as "Receiver.Method", a struct field as "Type.Field" and an enum member as
	// "Var.Member".
	Name string `json:"name"`
	// Before and After describe the declaration in the existing and in the generated
	// code. After is empty when the generated code no longer declares it.
	Before string `json:"before"`
	After  string `json:"after"`
}

// Review is what ReviewExisting found.
type Review struct {
	// Keep names the declarations to keep as they are in the existing code, in the
	// form MergeHandWritten takes: a type, function, const or var by its name and a
	// method as "Receiver.Method". They are sorted.
	Keep []string
	// Reasons says, for each name in Keep, what the existing code has that the
	// generator would not write.
	Reasons map[string][]string
	// ChangedExisting lists the exported declarations whose signature, struct field
	// types or json tags differ in the generated code, sorted by name.
	ChangedExisting []ChangedDecl
	// AcceptedChanges lists the declarations of ChangedExisting that Accept moved: changes
	// the package accepted, see config.PackageConfig.AcceptTypeChanges. They are sorted by name.
	AcceptedChanges []ChangedDecl
}

// Accept moves the entries of ChangedExisting named in accepted to AcceptedChanges.
func (r *Review) Accept(accepted map[string]bool) {
	var kept []ChangedDecl

	for _, c := range r.ChangedExisting {
		if accepted[c.Name] {
			r.AcceptedChanges = append(r.AcceptedChanges, c)
		} else {
			kept = append(kept, c)
		}
	}

	r.ChangedExisting = kept
}

// ReviewExisting compares the existing source of a package with the source the
// generator produced for it, both as file name to contents, and reports two things.
//
// Keep is the hand-written code a generator cannot reproduce from the schema: a
// declaration that exists in both, whose
//   - body, outside any GraphQL document string, differs, or
//   - GraphQL document has what the generator would not write: an alias, a fragment,
//     an argument or operation variable, a directive. Documents are compared by
//     structure. Fields added to or removed from a selection set, and anything the
//     generator writes that the existing document lacks, are the schema moving or a
//     different generator setting, and are not reported.
//
// Run it on the first output of a generation, the one made without the names it
// returns, and pass them to MergeHandWritten on the second.
//
// ChangedExisting is the safety net: exported declarations of the existing code that
// are declared differently now, or no longer. Names in updateExisting, a change that
// is wanted, are left out; a type name there also covers its fields, and a var's name
// its enum members.
//
// Files are matched by declaration, not by file name. Test files are ignored. Both
// inputs must be valid Go.
func ReviewExisting(existing, final map[string][]byte, updateExisting map[string]bool) (Review, error) {
	old, err := parseReviewSet(existing, "existing")
	if err != nil {
		return Review{}, err
	}

	gen, err := parseReviewSet(final, "generated")
	if err != nil {
		return Review{}, err
	}

	r := Review{Reasons: map[string][]string{}}

	for _, key := range sortedKeys(old.decls) {
		od := old.decls[key]

		gd, ok := gen.decls[key]
		if !ok {
			continue
		}

		if reasons := od.handEdits(gd); len(reasons) > 0 {
			r.Reasons[od.display] = append(r.Reasons[od.display], reasons...)
		}
	}

	for name := range r.Reasons {
		r.Keep = append(r.Keep, name)
	}

	sort.Strings(r.Keep)

	r.ChangedExisting = changedExisting(old.api(), gen.api(), updateExisting)

	return r, nil
}

// reviewSet is the parsed source of one side of the comparison.
type reviewSet struct {
	files []*reviewFile
	decls map[string]reviewDecl
	// known holds, for each struct type the side declares, the names in its json tags. A
	// document that leaves out a field its package's types already have was narrowed by
	// hand, where one that lacks a field no type has yet only predates the schema adding it.
	known fieldSets
}

type reviewFile struct {
	fset *token.FileSet
	file *ast.File
}

// reviewDecl is a function, method, const or var, the declarations a hand edit
// can change without changing what the generator would produce for the schema.
type reviewDecl struct {
	file    *reviewFile
	set     *reviewSet
	display string
	fn      *ast.FuncDecl
	// value is the const or var spec and name the identifier of it this is.
	value *ast.ValueSpec
	index int
}

func parseReviewSet(src map[string][]byte, what string) (*reviewSet, error) {
	set := &reviewSet{decls: map[string]reviewDecl{}}

	names := make([]string, 0, len(src))
	for n := range src {
		if !strings.HasSuffix(n, "_test.go") {
			names = append(names, n)
		}
	}

	sort.Strings(names)

	for _, name := range names {
		fset := token.NewFileSet()

		f, err := parser.ParseFile(fset, name, src[name], 0)
		if err != nil {
			return nil, fmt.Errorf("%s file %s does not parse: %w", what, name, err)
		}

		rf := &reviewFile{fset: fset, file: f}
		set.files = append(set.files, rf)

		for _, d := range f.Decls {
			switch v := d.(type) {
			case *ast.FuncDecl:
				if v.Body == nil {
					continue
				}

				display := v.Name.Name
				if v.Recv != nil && len(v.Recv.List) > 0 {
					display = receiverName(v.Recv.List[0].Type) + "." + v.Name.Name
				}

				set.decls[funcKey(v)] = reviewDecl{file: rf, set: set, display: display, fn: v}
			case *ast.GenDecl:
				if v.Tok == token.TYPE {
					set.known = append(set.known, structJSONFields(v)...)

					continue
				}

				if v.Tok != token.CONST && v.Tok != token.VAR {
					continue
				}

				for _, spec := range v.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}

					for i, n := range vs.Names {
						if n.Name == "_" {
							continue
						}

						set.decls["id:"+n.Name] = reviewDecl{file: rf, set: set, display: n.Name, value: vs, index: i}
					}
				}
			}
		}
	}

	return set, nil
}

// handEdits returns what d, an existing declaration, has that the generated
// declaration of the same name, g, does not.
func (d reviewDecl) handEdits(g reviewDecl) []string {
	switch {
	case d.fn != nil && g.fn != nil:
		return d.bodyHandEdits(g)
	case d.value != nil && g.value != nil:
		return d.documentHandEdits(g)
	}

	return nil
}

// stringValue returns the string the declaration is a literal of, if it is one.
func (d reviewDecl) stringValue() (string, bool) {
	if d.index >= len(d.value.Values) {
		return "", false
	}

	return unquoteLiteral(d.value.Values[d.index])
}

func unquoteLiteral(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}

	s, err := strconv.Unquote(lit.Value)

	return s, err == nil
}

func (d reviewDecl) documentHandEdits(g reviewDecl) []string {
	es, ok := d.stringValue()
	if !ok || !looksLikeGraphQL(es) {
		return nil
	}

	gs, ok := g.stringValue()
	if !ok {
		return nil
	}

	if !looksLikeGraphQL(gs) {
		return []string{"the generator writes no document"}
	}

	return compareDocumentsKnown(es, gs, d.known())
}

// known is the struct fields of the side d was read from, nil when there is none.
func (d reviewDecl) known() fieldSets {
	if d.set == nil {
		return nil
	}

	return d.set.known
}

// structJSONFields returns the json field names of each struct type the declaration declares.
func structJSONFields(d *ast.GenDecl) fieldSets {
	var out fieldSets

	for _, spec := range d.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok {
			continue
		}

		st, ok := ts.Type.(*ast.StructType)
		if !ok || st.Fields == nil {
			continue
		}

		names := map[string]bool{}

		for _, f := range st.Fields.List {
			if f.Tag == nil {
				continue
			}

			tag, err := strconv.Unquote(f.Tag.Value)
			if err != nil {
				continue
			}

			name, _, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ",")
			if name != "" && name != "-" {
				names[name] = true
			}
		}

		if len(names) > 0 {
			out = append(out, names)
		}
	}

	return out
}

// compareDocuments returns what the existing document has that the generated one
// would not. A document that does not parse cannot be compared, and is reported
// unless it is the generator's text to the letter.
func compareDocuments(existing, generated string) []string {
	return compareDocumentsKnown(existing, generated, nil)
}

// compareDocumentsKnown is compareDocuments that also reports, given the struct fields of
// the existing package, the fields a selection leaves out by hand. See fieldSets.
func compareDocumentsKnown(existing, generated string, known fieldSets) []string {
	ed, err := parseGraphQL(existing)
	if err != nil {
		if strings.TrimSpace(existing) == strings.TrimSpace(generated) {
			return nil
		}

		return []string{"document does not parse: " + err.Error()}
	}

	gd, err := parseGraphQL(generated)
	if err != nil {
		// The generator's own document does not parse, so no hand edit can be told from
		// it; keep the existing one that does.
		return []string{"the generator's document does not parse"}
	}

	return graphQLHandEditsKnown(ed, gd, known)
}

// bodyHandEdits compares function bodies outside their GraphQL documents. A
// document written inline is compared by structure like a document constant.
//
// What follows from the signature or from the schema is not a hand edit, and the
// comparison leaves it aside, see bodyShape.
func (d reviewDecl) bodyHandEdits(g reviewDecl) []string {
	e, gen := d.shape(), g.shape()

	var out []string

	if e.text != gen.text {
		out = append(out, "body differs from what the generator writes")
	}

	for name := range e.deletes {
		if !gen.deletes[name] {
			out = append(out, "body leaves "+name+" out of the variables where the generator does not")
		}
	}

	for i, ec := range e.clauses {
		if i >= len(gen.clauses) {
			break
		}

		for key, text := range ec {
			if gt, ok := gen.clauses[i][key]; ok && gt != text {
				out = append(out, "body handles "+key+" differently from what the generator writes")
			}
		}

		if _, ok := ec["default"]; ok != hasKey(gen.clauses[i], "default") {
			out = append(out, "body has a default case the generator does not write, or lacks one it writes")
		}
	}

	if e.text == gen.text {
		for i := range e.docs {
			out = append(out, compareDocumentsKnown(e.docs[i], gen.docs[i], d.known())...)
		}
	}

	return out
}

func hasKey(m map[string]string, k string) bool {
	_, ok := m[k]

	return ok
}

// bodyShape is a function body reduced to what a hand edit can change.
type bodyShape struct {
	// text is the body printed, comments and layout aside, without the parts below.
	text string
	// docs are the GraphQL documents written inline, in source order. Each is
	// replaced in text by a stand-in, so that two bodies of equal text pair their
	// documents up.
	docs []string
	// deletes are the variables the body drops from its request when they are unset,
	// as in `if cursor == "" { delete(vars, "cursor") }`. Which optional arguments the
	// generator omits when unset is a setting of the generator, not code, so only a
	// variable the existing body drops and the generated one does not is a difference.
	deletes map[string]bool
	// clauses are, for each switch of the body in source order, the text of each of its
	// clauses by the cases it is for. The generated unmarshalers have one clause per
	// field or implementation of a type, which the schema adds and removes, so a
	// clause is compared only where both bodies have it.
	clauses []map[string]string
}

// shape reduces the body of d. It works on, and changes, the parsed tree.
func (d reviewDecl) shape() bodyShape {
	sh := bodyShape{deletes: map[string]bool{}}

	params := map[string]bool{}

	if d.fn.Type.Params != nil {
		for _, f := range d.fn.Type.Params.List {
			for _, n := range f.Names {
				params[n.Name] = true
			}
		}
	}

	isParam := func(e ast.Expr) bool {
		id, ok := e.(*ast.Ident)

		return ok && params[id.Name]
	}

	wrapped := d.fn.Name.Name + "WithContext"

	ast.Inspect(d.fn.Body, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.BasicLit:
			if v.Kind != token.STRING {
				return true
			}

			s, err := strconv.Unquote(v.Value)
			if err != nil || !looksLikeGraphQL(s) || !strings.ContainsAny(s, "{}") {
				return true
			}

			sh.docs = append(sh.docs, s)
			v.Value = strconv.Quote("<graphql>")
		case *ast.BlockStmt:
			v.List = dropDeleteIfs(v.List, sh.deletes)
		case *ast.CaseClause:
			v.Body = dropDeleteIfs(v.Body, sh.deletes)
		case *ast.ReturnStmt:
			// Where the result is in the response follows from the response type, which
			// is generated from the schema and the query path.
			for i, r := range v.Results {
				if responsePath(r) {
					v.Results[i] = ast.NewIdent("response")
				}
			}
		case *ast.CompositeLit:
			// The request variables: an entry that passes a parameter on follows from the
			// parameters the method takes, which are the signature's business.
			if isRequestVariables(v) {
				v.Elts = filterExprs(v.Elts, func(e ast.Expr) bool {
					kv, ok := e.(*ast.KeyValueExpr)

					return !(ok && isParam(kv.Value))
				})
			}
		case *ast.CallExpr:
			// The method that takes no context passes its parameters on to the one that does.
			if callee(v) == wrapped {
				v.Args = filterExprs(v.Args, func(e ast.Expr) bool { return !isParam(e) })
			}
		case *ast.SwitchStmt:
			sh.clauses = append(sh.clauses, d.takeClauses(v.Body))
		case *ast.TypeSwitchStmt:
			sh.clauses = append(sh.clauses, d.takeClauses(v.Body))
		}

		return true
	})

	var b bytes.Buffer

	_ = printer.Fprint(&b, d.file.fset, d.fn.Body)

	sh.text = strings.Join(strings.Fields(b.String()), " ")

	return sh
}

// takeClauses returns the text of the clauses of a switch, by case, and empties it.
func (d reviewDecl) takeClauses(body *ast.BlockStmt) map[string]string {
	out := map[string]string{}

	for _, s := range body.List {
		cc, ok := s.(*ast.CaseClause)
		if !ok {
			continue
		}

		key := "default"

		if cc.List != nil {
			parts := make([]string, 0, len(cc.List))
			for _, e := range cc.List {
				parts = append(parts, nodeText(d.file.fset, e))
			}

			key = strings.Join(parts, ", ")
		}

		out[key] = nodeText(d.file.fset, cc)
	}

	body.List = nil

	return out
}

// responsePath reports whether e is a path into the response, as in
// &resp.Actor.Account.Field.
func responsePath(e ast.Expr) bool {
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		e = u.X
	}

	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}

	for {
		switch x := sel.X.(type) {
		case *ast.SelectorExpr:
			sel = x
		case *ast.Ident:
			return x.Name == "resp"
		default:
			return false
		}
	}
}

func filterExprs(list []ast.Expr, keep func(ast.Expr) bool) []ast.Expr {
	out := list[:0:0]

	for _, e := range list {
		if keep(e) {
			out = append(out, e)
		}
	}

	return out
}

// callee is the name of the function or method a call is to.
func callee(c *ast.CallExpr) string {
	switch f := c.Fun.(type) {
	case *ast.SelectorExpr:
		return f.Sel.Name
	case *ast.Ident:
		return f.Name
	}

	return ""
}

// isRequestVariables reports whether lit is a map[string]interface{} or map[string]any.
func isRequestVariables(lit *ast.CompositeLit) bool {
	m, ok := lit.Type.(*ast.MapType)
	if !ok {
		return false
	}

	k, ok := m.Key.(*ast.Ident)

	return ok && k.Name == "string"
}

// dropDeleteIfs removes the statements of the form
//
//	if <condition> { delete(<map>, "<name>") }
//
// from list and records the names. A statement with an else, or with anything else
// in its body, is not of that form and stays.
func dropDeleteIfs(list []ast.Stmt, names map[string]bool) []ast.Stmt {
	out := list[:0:0]

	for _, s := range list {
		if name, ok := deleteIf(s); ok {
			names[name] = true

			continue
		}

		out = append(out, s)
	}

	return out
}

func deleteIf(s ast.Stmt) (string, bool) {
	ifs, ok := s.(*ast.IfStmt)
	if !ok || ifs.Else != nil || ifs.Init != nil || len(ifs.Body.List) != 1 {
		return "", false
	}

	es, ok := ifs.Body.List[0].(*ast.ExprStmt)
	if !ok {
		return "", false
	}

	call, ok := es.X.(*ast.CallExpr)
	if !ok || callee(call) != "delete" || len(call.Args) != 2 {
		return "", false
	}

	lit, ok := call.Args[1].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}

	name, err := strconv.Unquote(lit.Value)

	return name, err == nil
}

// apiDecl is one exported declaration, for the comparison of the exported API.
type apiDecl struct {
	kind, name, value string
}

type apiSet map[string]apiDecl

func (s *reviewSet) api() apiSet {
	out := apiSet{}

	for _, rf := range s.files {
		collectAPI(rf, out)
	}

	return out
}

func nodeText(fset *token.FileSet, n ast.Node) string {
	if n == nil {
		return ""
	}

	var b bytes.Buffer

	_ = printer.Fprint(&b, fset, n)

	return strings.Join(strings.Fields(b.String()), " ")
}

// typeList prints the types of a parameter or result list, one per name.
func typeList(fset *token.FileSet, fl *ast.FieldList) string {
	if fl == nil {
		return ""
	}

	var parts []string

	for _, f := range fl.List {
		t := nodeText(fset, f.Type)

		n := len(f.Names)
		if n == 0 {
			n = 1
		}

		for i := 0; i < n; i++ {
			parts = append(parts, t)
		}
	}

	return strings.Join(parts, ", ")
}

func collectAPI(rf *reviewFile, out apiSet) {
	fset := rf.fset

	add := func(kind, name, value string) { out[kind+" "+name] = apiDecl{kind: kind, name: name, value: value} }

	for _, d := range rf.file.Decls {
		switch v := d.(type) {
		case *ast.FuncDecl:
			if !v.Name.IsExported() {
				continue
			}

			sig := "(" + typeList(fset, v.Type.Params) + ") (" + typeList(fset, v.Type.Results) + ")"

			if v.Recv != nil && len(v.Recv.List) > 0 {
				recv := receiverName(v.Recv.List[0].Type)
				if !ast.IsExported(recv) {
					continue
				}

				add("method", recv+"."+v.Name.Name, "func ("+nodeText(fset, v.Recv.List[0].Type)+") "+sig)

				continue
			}

			add("func", v.Name.Name, "func "+sig)
		case *ast.GenDecl:
			for _, s := range v.Specs {
				switch sp := s.(type) {
				case *ast.TypeSpec:
					collectTypeAPI(fset, sp, add)
				case *ast.ValueSpec:
					collectValueAPI(fset, v.Tok, sp, add)
				}
			}
		}
	}
}

func collectTypeAPI(fset *token.FileSet, sp *ast.TypeSpec, add func(kind, name, value string)) {
	if !sp.Name.IsExported() {
		return
	}

	st, ok := sp.Type.(*ast.StructType)
	if !ok {
		add("type", sp.Name.Name, nodeText(fset, sp.Type))

		return
	}

	add("type", sp.Name.Name, "struct")

	for _, fl := range st.Fields.List {
		tag := ""
		if fl.Tag != nil {
			tag = fl.Tag.Value
		}

		t := nodeText(fset, fl.Type)

		if len(fl.Names) == 0 {
			add("field", sp.Name.Name+"."+t, strings.TrimSpace(t+" "+tag))

			continue
		}

		for _, n := range fl.Names {
			if n.IsExported() {
				add("field", sp.Name.Name+"."+n.Name, strings.TrimSpace(t+" "+tag))
			}
		}
	}
}

func collectValueAPI(fset *token.FileSet, tok token.Token, sp *ast.ValueSpec, add func(kind, name, value string)) {
	for i, n := range sp.Names {
		if !n.IsExported() {
			continue
		}

		val := ""

		if i < len(sp.Values) {
			val = nodeText(fset, sp.Values[i])

			// A GraphQL document is compared by its structure, not here.
			if s, ok := unquoteLiteral(sp.Values[i]); ok && looksLikeGraphQL(s) {
				val = "<graphql>"
			}

			// An enum's <Name>Types value: members may be added by the schema, none may change.
			if cl, ok := sp.Values[i].(*ast.CompositeLit); ok {
				if _, isStruct := cl.Type.(*ast.StructType); isStruct {
					add(tok.String(), n.Name, "enum values")

					for _, el := range cl.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok {
							add("enumvalue", n.Name+"."+nodeText(fset, kv.Key), nodeText(fset, kv.Value))
						}
					}

					continue
				}
			}
		}

		add(tok.String(), n.Name, strings.TrimSpace(nodeText(fset, sp.Type)+" = "+val))
	}
}

// changedExisting lists the declarations of old that gen declares differently or
// not at all, leaving out the ones in updateExisting.
func changedExisting(old, gen apiSet, updateExisting map[string]bool) []ChangedDecl {
	var out []ChangedDecl

	for _, key := range sortedKeys(old) {
		o := old[key]

		if updateExisting[o.name] || ((o.kind == "field" || o.kind == "enumvalue") && updateExisting[owner(o.name)]) {
			continue
		}

		g, ok := gen[key]

		switch {
		case !ok:
			out = append(out, ChangedDecl{Name: o.name, Before: o.value})
		case g.value != o.value:
			out = append(out, ChangedDecl{Name: o.name, Before: o.value, After: g.value})
		}
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// owner is the type a "Type.Member" name belongs to, or empty.
func owner(name string) string {
	if i := strings.Index(name, "."); i > 0 {
		return name[:i]
	}

	return ""
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}

// guardCommentRe finds the comment lines people write by hand to protect a change
// from the generator: a DO NOT, a NOTE:, a WARNING, a mention of Tutone, of a breaking
// change, of a manual edit. Schema descriptions are generated into doc comments too, but a
// line the generator wrote again is never carried, only lines it did not write.
//
// DO NOT, WARNING and IMPORTANT count in upper case only, as schema descriptions use the
// lower-case words ("do not use", "warning threshold") all the time; the others count in any case.
var guardCommentRe = regexp.MustCompile(`\b(DO NOT|WARNING|IMPORTANT)\b|^Deprecated:|(?i:\bnote:|\b(breaking change|manually|by hand|tutone)\b)`)

// generatedHeaderRe is the `Code generated ... DO NOT EDIT.` line, which is not a guard.
var generatedHeaderRe = regexp.MustCompile(`(?i)code generated .*do not edit`)

// isGuardLine reports whether one comment line, without its `//`, is a guard.
func isGuardLine(line string) bool {
	return guardCommentRe.MatchString(line) && !generatedHeaderRe.MatchString(line)
}

// CarriedComment is a guard comment CarryGuardComments put into the generated file.
type CarriedComment struct {
	// Where names the declaration, "Type.jsonName" for a struct field, "Type" for a type or
	// a const or var, "(Recv).Method" for a method, "Func" for a function.
	Where string
	// Text is the carried comment lines, as the existing file has them, one per line.
	Text string
	// Detached is true when the comment stood apart from the doc comment, with a blank line
	// between, and so is placed apart again.
	Detached bool
	// Reason is set when the carried text is more than a guard comment: the hand-written
	// doc comment of a declaration, which was kept in place of the generated one.
	Reason string
}

// LostComment is a guard comment the existing file has and CarryGuardComments could not
// put into the generated one, for the caller to report.
type LostComment struct {
	Where  string
	Text   string
	Reason string
}

// CarryGuardComments puts into generated the guard comments the existing file has on its
// declarations, struct fields and methods, because regenerating writes every comment from
// the schema and so drops what people added by hand next to code the generator now
// preserves.
//
// Declarations are matched by name (a method by receiver and name, a struct field by the
// name in its json tag, in the struct type of the same name). Of the doc comment of an
// existing declaration, the carried lines are each run of consecutive lines the generated
// comment does not have, that holds a guard line: one of DO NOT, WARNING or IMPORTANT in
// upper case, or NOTE:, breaking change, manually, by hand or Tutone in any case. A run that starts at the first
// line of the comment is the old schema description, which the generated one replaces, so
// the carried part starts at its first guard line (or, when that line is the generated first
// line continued by hand, at the words added to it). The lines are appended to the generated
// doc comment (or make it, if there is none), in their order. A guard comment that stood
// apart from the doc comment, with a blank line between, is put back apart, above it. A line
// the generated comment has already is never carried a second time, so running this on its
// own output changes nothing.
//
// What cannot be placed reliably is returned as lost: a guard comment inside a function
// body that the generated function lacks, a `#` comment inside a GraphQL string constant
// that the generated constant lacks, a trailing comment, and one on a declaration or field
// the generated file no longer has.
//
// Both inputs must be valid Go. The carried and lost comments are returned in file order.
func CarryGuardComments(generated, existing []byte) ([]byte, []CarriedComment, []LostComment, error) {
	fset := token.NewFileSet()

	newFile, err := parser.ParseFile(fset, "generated.go", generated, parser.ParseComments)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parsing generated source: %w", err)
	}

	oldFile, err := parser.ParseFile(fset, "existing.go", existing, parser.ParseComments)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("existing file does not parse, refusing to overwrite it: %w", err)
	}

	gen := scanComments(fset, newFile, generated)
	old := scanComments(fset, oldFile, existing)

	var (
		edits   []textEdit
		carried []CarriedComment
		lost    []LostComment
	)

	for _, key := range old.order {
		oldSite := old.sites[key]

		gs, ok := gen.sites[key]
		if !ok {
			// The generated file has nothing to put it on.
			for _, b := range append(oldSite.detachedGuards(), oldSite.docGuards(nil, "")...) {
				lost = append(lost, LostComment{Where: oldSite.where, Text: strings.Join(b, "\n"), Reason: "the generated file does not declare it"})
			}

			continue
		}

		have := gs.lineSet()
		detached, inDoc := oldSite.detachedGuards(), oldSite.docGuards(have, gs.firstLine())

		// A doc comment written by hand is kept whole, and carries its guard lines with it.
		handDoc, handLines := oldSite.handWrittenDoc(gs)
		if handDoc {
			inDoc = nil
		}

		var (
			text         string
			lead         []string
			docLines     []string
			carriedBlock []CarriedComment
		)

		for _, b := range detached {
			if allIn(b, have) {
				continue
			}

			lead = append(lead, b...)
			carriedBlock = append(carriedBlock, CarriedComment{Where: oldSite.where, Text: strings.Join(b, "\n"), Detached: true})
		}

		for _, b := range inDoc {
			if strings.HasPrefix(normalizeComment(b[0]), "Deprecated:") && (gs.doc != nil || len(docLines) > 0) {
				// Go tools read a deprecation notice only as a paragraph of its own.
				docLines = append(docLines, "//")
			}

			docLines = append(docLines, b...)
			carriedBlock = append(carriedBlock, CarriedComment{Where: oldSite.where, Text: strings.Join(b, "\n")})
		}

		if len(lead) == 0 && len(docLines) == 0 && !handDoc {
			continue
		}

		ind := gs.indent

		switch {
		case handDoc:
			// It replaces the generated doc comment; a detached comment goes above it.
			end := gs.start
			if gs.doc != nil {
				end = fset.Position(gs.doc.End()).Offset
			}

			text = joinLines(handLines, ind)
			if gs.doc == nil {
				text += "\n" + ind
			}

			if len(lead) > 0 {
				text = joinLines(lead, ind) + "\n\n" + ind + text
			}

			edits = append(edits, textEdit{gs.start, end, text})
			carriedBlock = append(carriedBlock, CarriedComment{Where: oldSite.where, Text: strings.Join(handLines, "\n"), Reason: "hand-written doc comment"})
		case gs.doc != nil && len(docLines) > 0:
			// Appended to the doc comment, the detached comment goes above it.
			if len(lead) > 0 {
				edits = append(edits, textEdit{gs.start, gs.start, joinLines(lead, ind) + "\n\n" + ind})
			}

			end := fset.Position(gs.doc.End()).Offset
			edits = append(edits, textEdit{end, end, "\n" + ind + joinLines(docLines, ind)})
		default:
			text = joinLines(lead, ind)
			if len(lead) > 0 {
				text += "\n\n" + ind
			}

			if len(docLines) > 0 {
				text += joinLines(docLines, ind) + "\n" + ind
			}

			edits = append(edits, textEdit{gs.start, gs.start, text})
		}

		carried = append(carried, carriedBlock...)
	}

	lost = append(lost, old.unplaced(gen)...)
	lost = append(lost, old.bodiesAndLiterals(gen)...)

	return applyEdits(generated, edits), carried, lost, nil
}

// joinLines joins comment lines so each, after the first, starts on its own indented line.
func joinLines(lines []string, indent string) string {
	return strings.Join(lines, "\n"+indent)
}

func allIn(lines []string, set map[string]bool) bool {
	for _, l := range lines {
		if !set[normalizeComment(l)] {
			return false
		}
	}

	return true
}

// normalizeComment is a comment line without its `//` and surrounding space.
func normalizeComment(line string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "//"))
}

// commentSite is a place a comment can be carried to or from: a declaration or a struct field.
type commentSite struct {
	key, where string
	// name is the declared name of a function, method, type, const or var, empty for
	// anything else.
	name string
	// start is the offset of the doc comment, or of the declaration when it has none.
	start  int
	end    int
	doc    *ast.CommentGroup
	indent string
	// detached are the comment groups between the previous member and this one, other than
	// the doc comment, and trailing those on the line the previous member ends on.
	detached []*ast.CommentGroup
	trailing []*ast.CommentGroup
}

// handWrittenDoc reports whether the doc comment of an existing declaration was written by
// hand, so it is kept in place of the generated one, and returns its lines. It is when the
// two differ and either
//
//   - it starts with the declaration's own name and a space, as Go doc comments do, where
//     the generated one does not: the templates write a method's bare schema description,
//     and a type's "Name - description", which is the schema's to change, or
//   - it has every line of the generated one and more: the description with lines added.
//
// A doc that only differs from the generated one in the description is the schema moving,
// and the generated one wins.
func (site *commentSite) handWrittenDoc(gen *commentSite) (bool, []string) {
	if site.doc == nil || site.name == "" {
		return false, nil
	}

	lines, ok := groupLines(site.doc)
	if !ok {
		return false, nil
	}

	var genLines []string

	if gen.doc != nil {
		if genLines, ok = groupLines(gen.doc); !ok {
			return false, nil
		}
	}

	if normalizeLines(lines) == normalizeLines(genLines) {
		return false, nil
	}

	own := site.name + " "

	if strings.HasPrefix(normalizeComment(lines[0]), own) && (len(genLines) == 0 || !strings.HasPrefix(normalizeComment(genLines[0]), own)) {
		return true, lines
	}

	have := map[string]bool{}
	for _, l := range lines {
		have[normalizeComment(l)] = true
	}

	genSet := map[string]bool{}

	for _, l := range genLines {
		if n := normalizeComment(l); n != "" {
			genSet[n] = true
		}
	}

	if len(genSet) == 0 {
		return false, nil
	}

	for n := range genSet {
		if !have[n] {
			return false, nil
		}
	}

	for _, l := range lines {
		if n := normalizeComment(l); n != "" && !genSet[n] {
			return true, lines
		}
	}

	return false, nil
}

// normalizeLines is comment lines joined, each normalized, for comparing two comments.
func normalizeLines(lines []string) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = normalizeComment(l)
	}

	return strings.Join(out, "\n")
}

// firstLine is the first line of the site's doc comment, without its `//`.
func (s *commentSite) firstLine() string {
	if s.doc == nil || len(s.doc.List) == 0 {
		return ""
	}

	return normalizeComment(s.doc.List[0].Text)
}

// lineSet is every normalized comment line the site's doc and detached comments have.
func (s *commentSite) lineSet() map[string]bool {
	set := map[string]bool{}

	groups := append([]*ast.CommentGroup{}, s.detached...)
	if s.doc != nil {
		groups = append(groups, s.doc)
	}

	for _, g := range groups {
		for _, c := range g.List {
			set[normalizeComment(c.Text)] = true
		}
	}

	return set
}

type commentScan struct {
	fset  *token.FileSet
	src   []byte
	file  *ast.File
	sites map[string]*commentSite
	order []string
	// all is every site, with or without a key.
	all []*commentSite
	// handled are the comment groups a site accounts for.
	handled map[*ast.CommentGroup]bool
	// orphans are the groups after the last member of a container, with the container's name.
	orphans []orphanGroup
	funcs   map[string]*ast.FuncDecl
	// literals maps a const or var name to the raw string literal it holds.
	literals map[string]string
}

type orphanGroup struct {
	group *ast.CommentGroup
	where string
}

// slot is one entry of a container, in source order.
type slot struct {
	start, end int
	site       *commentSite
}

func scanComments(fset *token.FileSet, file *ast.File, src []byte) *commentScan {
	s := &commentScan{
		fset:     fset,
		src:      src,
		file:     file,
		sites:    map[string]*commentSite{},
		handled:  map[*ast.CommentGroup]bool{},
		funcs:    map[string]*ast.FuncDecl{},
		literals: map[string]string{},
	}

	var top []slot

	for _, d := range file.Decls {
		switch v := d.(type) {
		case *ast.FuncDecl:
			key := funcKey(v)
			s.funcs[key] = v

			site := s.add(key, funcWhere(v), v.Doc, v.Pos(), v.End(), true)
			site.name = v.Name.Name
			top = append(top, slot{site.start, site.end, site})
		case *ast.GenDecl:
			top = append(top, s.scanGenDecl(v))
		}
	}

	s.assign(top, file.Name.End(), token.Pos(file.End()), "the file")

	// The comment above the package clause: the generated header, and any note added below it.
	if file.Doc != nil {
		s.add("#file", "the file header", file.Doc, file.Package, file.Name.End(), true)
	}

	return s
}

func (s *commentScan) off(p token.Pos) int { return s.fset.Position(p).Offset }

// add registers a site. A key already taken (a repeated name) is left to the first one.
func (s *commentScan) add(key, where string, doc *ast.CommentGroup, pos, end token.Pos, register bool) *commentSite {
	start := s.off(pos)
	if doc != nil {
		start = s.off(doc.Pos())
	}

	site := &commentSite{key: key, where: where, start: start, end: s.off(end), doc: doc, indent: s.indentAt(s.off(pos))}

	if doc != nil {
		s.handled[doc] = true
	}

	s.all = append(s.all, site)

	if register && key != "" {
		if _, taken := s.sites[key]; !taken {
			s.sites[key] = site
			s.order = append(s.order, key)
		}
	}

	return site
}

// indentAt is the whitespace the line holding offset starts with.
func (s *commentScan) indentAt(offset int) string {
	line := offset
	for line > 0 && s.src[line-1] != '\n' {
		line--
	}

	end := line
	for end < len(s.src) && (s.src[end] == '\t' || s.src[end] == ' ') {
		end++
	}

	return string(s.src[line:end])
}

func funcWhere(f *ast.FuncDecl) string {
	if f.Recv == nil || len(f.Recv.List) == 0 {
		return f.Name.Name
	}

	return "(" + receiverName(f.Recv.List[0].Type) + ")." + f.Name.Name
}

// scanGenDecl registers a type, const or var declaration, and the members inside it,
// and returns it as a member of the file.
func (s *commentScan) scanGenDecl(g *ast.GenDecl) slot {
	if g.Tok == token.IMPORT {
		return slot{s.off(g.Pos()), s.off(g.End()), &commentSite{}}
	}

	first := ""
	if len(g.Specs) > 0 {
		if names := specNames(g.Specs[0]); len(names) > 0 {
			first = strings.TrimPrefix(names[0], "id:")
		}
	}

	paren := g.Lparen.IsValid()

	// The doc of a declaration with one spec is on the declaration.
	key, where := "id:"+first, first
	if paren {
		key, where = "block:"+first, "the block starting at "+first
	}

	if first == "" {
		key = ""
	}

	site := s.add(key, where, g.Doc, g.Pos(), g.End(), true)
	if !paren {
		site.name = first
	}

	var inner []slot

	for _, spec := range g.Specs {
		names := specNames(spec)
		name := ""

		if len(names) > 0 {
			name = strings.TrimPrefix(names[0], "id:")
		}

		if vs, ok := spec.(*ast.ValueSpec); ok {
			for i, n := range vs.Names {
				if i < len(vs.Values) {
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.HasPrefix(lit.Value, "`") {
						s.literals[n.Name] = lit.Value
					}
				}
			}
		}

		if paren {
			doc := (*ast.CommentGroup)(nil)

			switch sp := spec.(type) {
			case *ast.TypeSpec:
				doc = sp.Doc
			case *ast.ValueSpec:
				doc = sp.Doc
			}

			specSite := s.add("id:"+name, name, doc, spec.Pos(), spec.End(), name != "")
			specSite.name = name
			inner = append(inner, slot{specSite.start, specSite.end, specSite})
		}

		if ts, ok := spec.(*ast.TypeSpec); ok {
			if st, ok := ts.Type.(*ast.StructType); ok {
				s.scanStruct(ts.Name.Name, st)
			}
		}
	}

	if paren {
		s.assign(inner, g.Lparen, g.Rparen, where)
	}

	return slot{site.start, site.end, site}
}

// scanStruct registers the fields of a struct type that have a json name.
func (s *commentScan) scanStruct(typeName string, st *ast.StructType) {
	var fields []slot

	for _, f := range st.Fields.List {
		key, where := "", typeName+"."+fieldLabel(f)

		if name := jsonName(f); name != "" {
			key, where = "field:"+typeName+"."+name, typeName+"."+name
		}

		site := s.add(key, where, f.Doc, f.Pos(), f.End(), key != "")
		fields = append(fields, slot{site.start, site.end, site})
	}

	s.assign(fields, st.Fields.Opening, st.Fields.Closing, typeName)
}

func fieldLabel(f *ast.Field) string {
	if len(f.Names) > 0 {
		return f.Names[0].Name
	}

	return "(embedded)"
}

// assign gives each comment group between the members of a container, other than a
// member's doc comment, to the member that follows it, or as trailing to the one it
// follows on the same line, and keeps the rest as orphans.
func (s *commentScan) assign(members []slot, open, close token.Pos, where string) {
	if len(members) == 0 {
		return
	}

	groups := s.file.Comments

	from := sort.Search(len(groups), func(i int) bool { return groups[i].Pos() > open })

	for i := from; i < len(groups) && groups[i].Pos() < close; i++ {
		g := groups[i]

		if s.handled[g] {
			continue
		}

		gStart, gEnd := s.off(g.Pos()), s.off(g.End())

		// Inside a member (a function body, a value): not between members.
		next := sort.Search(len(members), func(j int) bool { return members[j].start >= gEnd })
		if next > 0 && members[next-1].end > gStart {
			continue
		}

		if next > 0 && s.sameLine(members[next-1].end, gStart) {
			members[next-1].site.trailing = append(members[next-1].site.trailing, g)
			s.handled[g] = true

			continue
		}

		if next < len(members) {
			members[next].site.detached = append(members[next].site.detached, g)
		} else {
			s.orphans = append(s.orphans, orphanGroup{g, where})
		}

		s.handled[g] = true
	}
}

func (s *commentScan) sameLine(a, b int) bool {
	if a > b || b > len(s.src) {
		return false
	}

	return !strings.Contains(string(s.src[a:b]), "\n")
}

// groupLines is the comment lines of a group, as written. A group with a block comment
// has none: it is not carried.
func groupLines(g *ast.CommentGroup) ([]string, bool) {
	lines := make([]string, 0, len(g.List))

	for _, c := range g.List {
		if !strings.HasPrefix(c.Text, "//") {
			return nil, false
		}

		lines = append(lines, c.Text)
	}

	return lines, true
}

func hasGuard(lines []string) bool {
	for _, l := range lines {
		if isGuardLine(normalizeComment(l)) {
			return true
		}
	}

	return false
}

// detachedGuards are the comment groups that stand apart from a site's doc comment. The
// generator writes none, so each was written by hand, guard or not: a rationale, or an
// earlier version of the code commented out next to the one that replaced it.
func (site *commentSite) detachedGuards() [][]string {
	var out [][]string

	for _, g := range site.detached {
		if lines, ok := groupLines(g); ok && !allGeneratedHeader(lines) {
			out = append(out, lines)
		}
	}

	return out
}

// allGeneratedHeader reports whether every non-blank line is the `Code generated` header.
func allGeneratedHeader(lines []string) bool {
	for _, l := range lines {
		if n := normalizeComment(l); n != "" && !generatedHeaderRe.MatchString(n) {
			return false
		}
	}

	return true
}

// docGuards are the runs of the site's doc comment that hold a guard line and that have
// is lacking.
func (site *commentSite) docGuards(have map[string]bool, genFirst string) [][]string {
	if site.doc == nil {
		return nil
	}

	lines, ok := groupLines(site.doc)
	if !ok {
		return nil
	}

	return runsNotIn(lines, have, genFirst)
}

// runsNotIn returns each run of consecutive lines that is not in have and holds a guard
// line. A blank comment line is part of a run only between two lines of it. A run at the
// start of the comment begins at its first guard line: before that it is the old description.
// If its first line is genFirst, the generated first line, with more written after it by
// hand, the run is carried whole and that first line only from the added words.
//
// With have, the generated comment, a run also needs no guard line when it follows the
// description: lines the generated comment has, or ones close to them (the schema rewording
// its description a little), and then lines like none of them, which were added by hand.
// When the old first line is like no generated line, the description was rewritten, and its
// other lines cannot be told from hand-written ones, so only guard lines are carried.
func runsNotIn(lines []string, have map[string]bool, genFirst string) [][]string {
	var (
		runs [][]string
		cur  []string
		from int
	)

	flush := func() {
		// Trailing blank lines are not part of a run.
		for len(cur) > 0 && normalizeComment(cur[len(cur)-1]) == "" {
			cur = cur[:len(cur)-1]
		}

		var handAdded bool

		cur, handAdded = trimRun(cur, from == 0, have, genFirst)

		if len(cur) > 0 && (hasGuard(cur) || handAdded) {
			runs = append(runs, cur)
		}

		cur = nil
	}

	for i, l := range lines {
		n := normalizeComment(l)

		switch {
		case n == "" && len(cur) > 0:
			// Blank: part of the run only if a line not in have follows.
			if nextNonBlankNotIn(lines[i+1:], have) {
				cur = append(cur, l)
			} else {
				flush()
			}
		case n == "" || have[n]:
			if len(cur) > 0 {
				flush()
			}
		default:
			if len(cur) == 0 {
				from = i
			}

			cur = append(cur, l)
		}
	}

	if len(cur) > 0 {
		flush()
	}

	return runs
}

// trimRun drops the lines of a run that are the old description rather than hand-written, and
// reports whether what is left was added by hand after the description (and so is carried
// without a guard line). atStart is whether the run begins the comment. See runsNotIn.
func trimRun(cur []string, atStart bool, have map[string]bool, genFirst string) ([]string, bool) {
	if !atStart {
		if len(have) == 0 {
			return cur, false
		}

		// After a line the generated comment has: lines unlike any of it are by hand.
		for len(cur) > 0 && !isGuardLine(normalizeComment(cur[0])) && likeAny(normalizeComment(cur[0]), have) {
			cur = cur[1:]
		}

		return cur, true
	}

	first := normalizeComment(cur[0])

	if rest, ok := strings.CutPrefix(first, genFirst); ok && genFirst != "" && strings.HasPrefix(rest, " ") {
		// The description was continued by hand on its first line: carry the continuation.
		cur[0] = "// " + strings.TrimSpace(rest)

		return cur, false
	}

	if len(have) > 0 && !isGuardLine(first) && likeAny(first, have) {
		// The old description, reworded: what follows it unlike any generated line is by hand.
		cur = cur[1:]
		for len(cur) > 0 && (normalizeComment(cur[0]) == "" || likeAny(normalizeComment(cur[0]), have)) {
			cur = cur[1:]
		}

		return cur, true
	}

	// The first line is the old description: start at the first guard line.
	for len(cur) > 0 && !isGuardLine(normalizeComment(cur[0])) {
		cur = cur[1:]
	}

	return cur, false
}

// likeAny reports whether line reads as a wording of one of the lines in have: one holds
// the other, or most of their words are shared.
func likeAny(line string, have map[string]bool) bool {
	words := commentWords(line)
	if len(words) == 0 {
		return false
	}

	for h := range have {
		if h == "" {
			continue
		}

		if strings.Contains(h, line) || strings.Contains(line, h) {
			return true
		}

		hw := commentWords(h)
		shared := 0

		for w := range words {
			if hw[w] {
				shared++
			}
		}

		union := len(words) + len(hw) - shared
		if union > 0 && shared*2 >= union {
			return true
		}
	}

	return false
}

func commentWords(s string) map[string]bool {
	out := map[string]bool{}

	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		out[w] = true
	}

	return out
}

func nextNonBlankNotIn(lines []string, have map[string]bool) bool {
	for _, l := range lines {
		n := normalizeComment(l)
		if n == "" {
			continue
		}

		return !have[n]
	}

	return false
}

// unplaced lists the guard comments of the existing file that no site carries: trailing
// comments, ones after the last member of a type, and ones inside a declaration's value.
// A function body is left to bodiesAndLiterals.
func (s *commentScan) unplaced(gen *commentScan) []LostComment {
	var lost []LostComment

	for _, site := range s.all {
		for _, g := range site.trailing {
			if lines, ok := groupLines(g); ok && hasGuard(lines) {
				lost = append(lost, LostComment{Where: site.where, Text: strings.Join(lines, "\n"), Reason: "trailing comment on a line of code"})
			}
		}

		if site.key == "" {
			for _, b := range append(site.detachedGuards(), site.docGuards(nil, "")...) {
				lost = append(lost, LostComment{Where: site.where, Text: strings.Join(b, "\n"), Reason: "it has no name to match it by"})
			}
		}
	}

	for _, o := range s.orphans {
		if lines, ok := groupLines(o.group); ok && hasGuard(lines) {
			lost = append(lost, LostComment{Where: o.where, Text: strings.Join(lines, "\n"), Reason: "not attached to a declaration or field"})
		}
	}

	return lost
}

// bodiesAndLiterals reports the guard comments inside function bodies and GraphQL string
// constants that the generated file does not have.
func (s *commentScan) bodiesAndLiterals(gen *commentScan) []LostComment {
	var lost []LostComment

	keys := make([]string, 0, len(s.funcs))
	for k := range s.funcs {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	for _, k := range keys {
		fn := s.funcs[k]
		if fn.Body == nil {
			continue
		}

		have := map[string]bool{}

		if gf, ok := gen.funcs[k]; ok && gf.Body != nil {
			for _, g := range gen.file.Comments {
				if g.Pos() > gf.Body.Lbrace && g.End() < gf.Body.Rbrace {
					for _, c := range g.List {
						have[normalizeComment(c.Text)] = true
					}
				}
			}
		}

		for _, g := range s.file.Comments {
			if g.Pos() <= fn.Body.Lbrace || g.End() >= fn.Body.Rbrace {
				continue
			}

			lines, ok := groupLines(g)
			if !ok || !hasGuard(lines) || allIn(lines, have) {
				continue
			}

			reason := "inside a function body"
			if _, ok := gen.funcs[k]; !ok {
				reason = "inside a function body, and the generated file does not declare the function"
			}

			lost = append(lost, LostComment{Where: funcWhere(fn), Text: strings.Join(lines, "\n"), Reason: reason})
		}
	}

	names := make([]string, 0, len(s.literals))
	for n := range s.literals {
		names = append(names, n)
	}

	sort.Strings(names)

	for _, n := range names {
		have := map[string]bool{}

		for _, l := range strings.Split(gen.literals[n], "\n") {
			have[strings.TrimSpace(l)] = true
		}

		for _, l := range strings.Split(s.literals[n], "\n") {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "#") && isGuardLine(strings.TrimPrefix(l, "#")) && !have[l] {
				lost = append(lost, LostComment{Where: n, Text: l, Reason: "inside a GraphQL string constant"})
			}
		}
	}

	return lost
}
