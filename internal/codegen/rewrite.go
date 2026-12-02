package codegen

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// SetPackageName rewrites the name on the package clause of src to name. Only the
// clause is parsed, so src may be incomplete.
func SetPackageName(src []byte, name string) ([]byte, error) {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "src.go", src, parser.PackageClauseOnly)
	if err != nil {
		return nil, err
	}

	if f.Name.Name == name {
		return src, nil
	}

	edit := textEdit{fset.Position(f.Name.Pos()).Offset, fset.Position(f.Name.End()).Offset, name}

	return applyEdits(src, []textEdit{edit}), nil
}

// RenameReceivers rewrites the type of method receivers in src. renames maps the
// name a receiver has to the name it gets. Nothing else changes: a parameter, field
// or declaration with the same name keeps it.
func RenameReceivers(src []byte, renames map[string]string) ([]byte, error) {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "src.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}

	var edits []textEdit

	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv == nil {
			continue
		}

		for _, r := range fn.Recv.List {
			id := receiverIdent(r.Type)
			if id == nil {
				continue
			}

			if to, ok := renames[id.Name]; ok && to != id.Name {
				edits = append(edits, textEdit{fset.Position(id.Pos()).Offset, fset.Position(id.End()).Offset, to})
			}
		}
	}

	if len(edits) == 0 {
		return src, nil
	}

	return applyEdits(src, edits), nil
}

// TypeStandIn is an identifier that a template printed for a Go type it cannot print as
// one, such as `[]string` or `nrtime.EpochSeconds`, and what to put there instead.
type TypeStandIn struct {
	// Ident is the identifier in the rendered source.
	Ident string
	// Type is the type that replaces Ident where it is used as a type: the type of a
	// field, parameter or result.
	Type string
	// Name replaces Ident everywhere else, such as the name of a field or the field a
	// selector reads.
	Name string
}

// ReplaceTypeStandIns puts the type of each stand-in where the source uses its identifier
// as a type, and its name where it uses it for anything else.
func ReplaceTypeStandIns(src []byte, standIns []TypeStandIn) ([]byte, error) {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "src.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}

	byIdent := make(map[string]TypeStandIn, len(standIns))
	for _, standIn := range standIns {
		byIdent[standIn.Ident] = standIn
	}

	inType := map[*ast.Ident]bool{}

	ast.Inspect(f, func(n ast.Node) bool {
		if field, ok := n.(*ast.Field); ok {
			ast.Inspect(field.Type, func(t ast.Node) bool {
				if id, ok := t.(*ast.Ident); ok {
					inType[id] = true
				}

				return true
			})
		}

		return true
	})

	var edits []textEdit

	ast.Inspect(f, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}

		standIn, ok := byIdent[id.Name]
		if !ok {
			return true
		}

		text := standIn.Name
		if inType[id] {
			text = standIn.Type
		}

		edits = append(edits, textEdit{fset.Position(id.Pos()).Offset, fset.Position(id.End()).Offset, text})

		return true
	})

	if len(edits) == 0 {
		return src, nil
	}

	return applyEdits(src, edits), nil
}

// UnsetArguments lists the parameters of a generated function that are left out of the
// request when the caller leaves them unset.
type UnsetArguments struct {
	// Funcs are the names of the functions that build the request: the method and, for
	// a template that has one, its context.Context variant. A name the source does
	// not declare is skipped.
	Funcs []string
	// Params are the parameters, in the order the checks are written.
	Params []UnsetParam
}

// UnsetParam is an optional parameter and the variable it fills.
type UnsetParam struct {
	// Param is the name of the parameter in the source.
	Param string
	// Key is the key of the variable in the request's variables.
	Key string
	// Unset is the Go expression that is true when the parameter is unset, with %s
	// where the parameter goes. Empty means "%s == nil".
	Unset string
}

// OmitUnsetArguments makes a generated method leave a variable out of the request
// when its parameter is unset. Sending a nil as null would override the default the API
// has for the argument, and a zero value such as an empty cursor or a page size of 0
// is not the absence of one.
//
// For each function that declares `vars := map[string]interface{}{...}`, a check is
// written right after that statement for every listed parameter the literal fills:
//
//	if param == nil {
//		delete(vars, "key")
//	}
//
// where `param == nil` is the parameter's Unset expression.
//
// The names of the functions in specs that none of their Funcs found a `vars` map in
// are returned as unmatched, so the caller can report that the arguments are still sent.
func OmitUnsetArguments(src []byte, specs []UnsetArguments) ([]byte, []string, error) {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "src.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, nil, err
	}

	funcs := map[string]*ast.FuncDecl{}

	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
			funcs[funcKey(fn)] = fn
		}
	}

	var (
		edits     []textEdit
		unmatched []string
	)

	for _, spec := range specs {
		matched := false

		for _, name := range spec.Funcs {
			fn, ok := funcs["func:"+name]
			if !ok {
				fn, ok = methodNamed(funcs, name)
			}

			if !ok {
				continue
			}

			stmt, lit := varsMap(fn)
			if stmt == nil {
				continue
			}

			matched = true

			var checks strings.Builder

			for _, p := range spec.Params {
				if !fills(lit, p) {
					continue
				}

				unset := p.Unset
				if unset == "" {
					unset = "%s == nil"
				}

				fmt.Fprintf(&checks, "\n\tif %s {\n\t\tdelete(vars, %q)\n\t}", fmt.Sprintf(unset, p.Param), p.Key)
			}

			if checks.Len() > 0 {
				// A blank line first, so the checks stand apart from the literal.
				at := fset.Position(stmt.End()).Offset
				edits = append(edits, textEdit{at, at, "\n" + checks.String()})
			}
		}

		if !matched && len(spec.Funcs) > 0 {
			unmatched = append(unmatched, spec.Funcs[0])
		}
	}

	if len(edits) == 0 {
		return src, unmatched, nil
	}

	return applyEdits(src, edits), unmatched, nil
}

// methodNamed finds a method by its name alone, whatever its receiver.
func methodNamed(funcs map[string]*ast.FuncDecl, name string) (*ast.FuncDecl, bool) {
	var found *ast.FuncDecl

	for _, fn := range funcs {
		if fn.Recv != nil && fn.Name.Name == name {
			if found != nil {
				return nil, false
			}

			found = fn
		}
	}

	return found, found != nil
}

// varsMap finds the statement `vars := map[...]...{...}` among the top-level statements
// of fn and its literal.
func varsMap(fn *ast.FuncDecl) (*ast.AssignStmt, *ast.CompositeLit) {
	for _, s := range fn.Body.List {
		assign, ok := s.(*ast.AssignStmt)
		if !ok || assign.Tok != token.DEFINE || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
			continue
		}

		id, ok := assign.Lhs[0].(*ast.Ident)
		if !ok || id.Name != "vars" {
			continue
		}

		lit, ok := assign.Rhs[0].(*ast.CompositeLit)
		if !ok {
			continue
		}

		if _, isMap := lit.Type.(*ast.MapType); isMap {
			return assign, lit
		}
	}

	return nil, nil
}

// fills reports whether the literal sets the key to the parameter.
func fills(lit *ast.CompositeLit, p UnsetParam) bool {
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			continue
		}

		key, ok := kv.Key.(*ast.BasicLit)
		if !ok || key.Kind != token.STRING || key.Value != strconv.Quote(p.Key) {
			continue
		}

		if id, ok := kv.Value.(*ast.Ident); ok && id.Name == p.Param {
			return true
		}
	}

	return false
}

// DecodeUnlistedImplementations makes the decoder of each named interface return what it
// cannot match to a listed implementation as the interface's own struct, instead of an
// error. It is for an interface a package narrows to some implementations: the API still
// sends the others, as the fields of the interface give them, and an error here would
// fail a call that has already taken effect.
//
// names are the Go names of the interfaces. For each, the source must declare
// `type <Name> struct` and `func (x *<Name>) Implements<Name>()`, and end
// `Unmarshal<Name>Interface` with the template's "was not matched against all
// PossibleTypes" error; a decoder that does not is left as it is. The branch for a
// response with no __typename is not touched.
func DecodeUnlistedImplementations(src []byte, names []string) ([]byte, error) {
	if len(names) == 0 {
		return src, nil
	}

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "src.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}

	structs := structTypes(f)
	decoders := map[string]*ast.FuncDecl{}
	marked := map[string]bool{}

	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}

		if fn.Recv == nil {
			decoders[fn.Name.Name] = fn
		} else if id := receiverIdent(fn.Recv.List[0].Type); id != nil {
			marked[id.Name+"."+fn.Name.Name] = true
		}
	}

	var edits []textEdit

	for _, name := range names {
		if _, ok := structs[name]; !ok || !marked[name+".Implements"+name] {
			continue
		}

		fn := decoders["Unmarshal"+name+"Interface"]
		if fn == nil || fn.Body == nil || len(fn.Body.List) == 0 {
			continue
		}

		last := fn.Body.List[len(fn.Body.List)-1]
		if !isNotMatchedReturn(last) {
			continue
		}

		fallback := fmt.Sprintf(`// Not an implementation this package lists: decode the fields they all share.
	var interfaceType %[1]s
	err = json.Unmarshal(b, &interfaceType)
	if err != nil {
		return nil, err
	}

	var xxx %[1]sInterface = &interfaceType

	return &xxx, nil`, name)

		edits = append(edits, textEdit{fset.Position(last.Pos()).Offset, fset.Position(last.End()).Offset, fallback})
	}

	if len(edits) == 0 {
		return src, nil
	}

	return applyEdits(src, edits), nil
}

// isNotMatchedReturn reports whether stmt is the `return nil, fmt.Errorf("interface X was
// not matched against all PossibleTypes: %s", typeName)` that the typegen template ends
// an interface's decoder with.
func isNotMatchedReturn(stmt ast.Stmt) bool {
	ret, ok := stmt.(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 2 {
		return false
	}

	if id, ok := ret.Results[0].(*ast.Ident); !ok || id.Name != "nil" {
		return false
	}

	call, ok := ret.Results[1].(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return false
	}

	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Errorf" {
		return false
	}

	msg, ok := call.Args[0].(*ast.BasicLit)

	return ok && msg.Kind == token.STRING && strings.Contains(msg.Value, "was not matched against all PossibleTypes")
}

// MethodRename is the names a query method of the client file should have, for a
// template that writes the same names for every endpoint of one name ("Get" + the name
// of the field), such as the endpoint under two query paths.
type MethodRename struct {
	// Response is the type of the response the method decodes into. It is the one thing
	// of the method that the config names uniquely, so it finds the method's code.
	Response string
	// Method, ContextMethod and Const are the names the method, its WithContext variant
	// and the constant with its query get.
	Method        string
	ContextMethod string
	Const         string
}

// RenameQueryMethods renames the functions of each rename found in src: the one that
// decodes into rename.Response and sends the query, the one that calls it with
// context.Background(), and the constant that holds the query, which is the next
// declaration of that name after the sending function. A name that is already right is
// left alone. A rename whose response type src does not use is returned as unmatched.
func RenameQueryMethods(src []byte, renames []MethodRename) ([]byte, []MethodRename, error) {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "src.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, nil, err
	}

	var (
		edits     []textEdit
		unmatched []MethodRename
	)

	edit := func(id *ast.Ident, to string) {
		if id != nil && to != "" && id.Name != to {
			edits = append(edits, textEdit{fset.Position(id.Pos()).Offset, fset.Position(id.End()).Offset, to})
		}
	}

	for _, r := range renames {
		send := sendingFunc(f, r.Response)
		if send == nil {
			unmatched = append(unmatched, r)

			continue
		}

		sendName := send.Name.Name

		// The caller: the method that passes on to the sending one. A template writes it
		// right before, and the same name for each endpoint of one name, so it is the
		// nearest one above.
		var (
			caller  *ast.FuncDecl
			callSel *ast.Ident
		)

		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn == send || fn.Recv == nil || fn.Body == nil || fn.End() > send.Pos() {
				continue
			}

			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == sendName && calledWithBackground(call) {
						caller, callSel = fn, sel.Sel
					}
				}

				return true
			})
		}

		// A template with no context variant has the one method, which is the method.
		sendTo := r.ContextMethod
		if caller != nil {
			edit(caller.Name, r.Method)
			edit(callSel, r.ContextMethod)
		} else {
			sendTo = r.Method
		}

		constName := queryConstOf(send)

		edit(send.Name, sendTo)

		if constName == "" || r.Const == "" {
			continue
		}

		// Its uses in the sending function, and its declaration, the first one after it.
		ast.Inspect(send.Body, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id.Name == constName {
				edit(id, r.Const)
			}

			return true
		})

		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST || gd.Pos() < send.End() {
				continue
			}

			done := false

			for _, spec := range gd.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok && len(vs.Names) == 1 && vs.Names[0].Name == constName {
					edit(vs.Names[0], r.Const)

					done = true
				}
			}

			if done {
				break
			}
		}
	}

	if len(edits) == 0 {
		return src, unmatched, nil
	}

	return applyEdits(src, edits), unmatched, nil
}

// sendingFunc is the method of f whose body builds a value of the type response.
func sendingFunc(f *ast.File, response string) *ast.FuncDecl {
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Body == nil {
			continue
		}

		found := false

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if lit, ok := n.(*ast.CompositeLit); ok {
				if id, ok := lit.Type.(*ast.Ident); ok && id.Name == response {
					found = true
				}
			}

			return !found
		})

		if found {
			return fn
		}
	}

	return nil
}

// queryConstOf is the identifier passed to the call that sends the request, the argument
// before `vars`.
func queryConstOf(fn *ast.FuncDecl) string {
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

// calledWithBackground reports whether the first argument of call is context.Background().
func calledWithBackground(call *ast.CallExpr) bool {
	if len(call.Args) == 0 {
		return false
	}

	arg, ok := call.Args[0].(*ast.CallExpr)
	if !ok {
		return false
	}

	sel, ok := arg.Fun.(*ast.SelectorExpr)

	return ok && sel.Sel.Name == "Background"
}

// This file holds a small GraphQL executable-document parser and a structural
// comparison of two documents. It exists for ReviewExisting, which has to tell a
// hand-edited query from one the schema merely changed, and a text diff cannot: a
// field added to a selection set changes the text of every query that selects it.
//
// The parser covers what operations written for a client use: operations, variable
// definitions, selection sets, aliases, arguments, directives, inline fragments and
// named fragments. Commas are whitespace, as in GraphQL. Schema definitions are not
// executable documents and are rejected.

// gqlDoc is a parsed executable document.
type gqlDoc struct {
	ops   []*gqlOperation
	frags []*gqlFragmentDef
}

type gqlOperation struct {
	kind       string // query, mutation or subscription
	name       string
	vars       []gqlVariable
	directives []string
	sel        []*gqlSelection
}

type gqlVariable struct {
	name       string
	typ        string
	def        string
	directives []string
}

type gqlFragmentDef struct {
	name string
	cond string
	sel  []*gqlSelection
}

type gqlSelectionKind int

const (
	selField gqlSelectionKind = iota
	selInline
	selSpread
)

type gqlSelection struct {
	kind  gqlSelectionKind
	alias string
	// name is the field name, the type condition of an inline fragment (possibly
	// empty) or the name of the fragment a spread refers to.
	name       string
	args       []gqlArgument
	directives []string
	sel        []*gqlSelection
}

type gqlArgument struct {
	name  string
	value string
}

// parseGraphQL parses src as an executable document. It fails on anything else,
// which includes text that is not GraphQL at all.
func parseGraphQL(src string) (*gqlDoc, error) {
	toks, err := lexGraphQL(src)
	if err != nil {
		return nil, err
	}

	p := &gqlParser{toks: toks}
	doc := &gqlDoc{}

	for !p.eof() {
		switch {
		case p.peekPunct("{"):
			sel, err := p.selectionSet()
			if err != nil {
				return nil, err
			}

			doc.ops = append(doc.ops, &gqlOperation{kind: "query", sel: sel})
		case p.peekName("query"), p.peekName("mutation"), p.peekName("subscription"):
			op, err := p.operation()
			if err != nil {
				return nil, err
			}

			doc.ops = append(doc.ops, op)
		case p.peekName("fragment"):
			fd, err := p.fragmentDef()
			if err != nil {
				return nil, err
			}

			doc.frags = append(doc.frags, fd)
		default:
			return nil, fmt.Errorf("unexpected %q, expected an operation or a fragment", p.cur().text)
		}
	}

	if len(doc.ops) == 0 {
		return nil, fmt.Errorf("no operation")
	}

	return doc, nil
}

type gqlToken struct {
	kind string // punct, name, number, string
	text string
}

func lexGraphQL(src string) ([]gqlToken, error) {
	var toks []gqlToken

	rs := []rune(src)

	for i := 0; i < len(rs); {
		c := rs[i]

		switch {
		case unicode.IsSpace(c) || c == ',' || c == '\uFEFF':
			i++
		case c == '#':
			for i < len(rs) && rs[i] != '\n' && rs[i] != '\r' {
				i++
			}
		case c == '.':
			if i+2 < len(rs) && rs[i+1] == '.' && rs[i+2] == '.' {
				toks = append(toks, gqlToken{"punct", "..."})
				i += 3

				continue
			}

			return nil, fmt.Errorf("unexpected '.'")
		case strings.ContainsRune("!$&()=:@[]{|}", c):
			toks = append(toks, gqlToken{"punct", string(c)})
			i++
		case c == '_' || unicode.IsLetter(c):
			j := i
			for j < len(rs) && (rs[j] == '_' || unicode.IsLetter(rs[j]) || unicode.IsDigit(rs[j])) {
				j++
			}

			toks = append(toks, gqlToken{"name", string(rs[i:j])})
			i = j
		case c == '-' || unicode.IsDigit(c):
			j := i + 1
			for j < len(rs) && (unicode.IsDigit(rs[j]) || strings.ContainsRune(".eE+-", rs[j])) {
				j++
			}

			toks = append(toks, gqlToken{"number", string(rs[i:j])})
			i = j
		case c == '"':
			if i+2 < len(rs) && rs[i+1] == '"' && rs[i+2] == '"' {
				j := i + 3
				for j+2 < len(rs) && !(rs[j] == '"' && rs[j+1] == '"' && rs[j+2] == '"' && rs[j-1] != '\\') {
					j++
				}

				if j+2 >= len(rs) {
					return nil, fmt.Errorf("unterminated block string")
				}

				toks = append(toks, gqlToken{"string", strings.TrimSpace(string(rs[i+3 : j]))})
				i = j + 3

				continue
			}

			j := i + 1
			for j < len(rs) && rs[j] != '"' && rs[j] != '\n' {
				if rs[j] == '\\' {
					j++
				}

				j++
			}

			if j >= len(rs) || rs[j] != '"' {
				return nil, fmt.Errorf("unterminated string")
			}

			toks = append(toks, gqlToken{"string", string(rs[i : j+1])})
			i = j + 1
		default:
			return nil, fmt.Errorf("unexpected character %q", c)
		}
	}

	return toks, nil
}

type gqlParser struct {
	toks []gqlToken
	pos  int
}

func (p *gqlParser) eof() bool { return p.pos >= len(p.toks) }

func (p *gqlParser) cur() gqlToken {
	if p.eof() {
		return gqlToken{"eof", "end of document"}
	}

	return p.toks[p.pos]
}

func (p *gqlParser) peekPunct(s string) bool {
	t := p.cur()

	return t.kind == "punct" && t.text == s
}

func (p *gqlParser) peekName(s string) bool {
	t := p.cur()

	return t.kind == "name" && t.text == s
}

func (p *gqlParser) accept(s string) bool {
	if p.peekPunct(s) {
		p.pos++

		return true
	}

	return false
}

func (p *gqlParser) expect(s string) error {
	if !p.accept(s) {
		return fmt.Errorf("expected %q, found %q", s, p.cur().text)
	}

	return nil
}

func (p *gqlParser) name() (string, error) {
	t := p.cur()
	if t.kind != "name" {
		return "", fmt.Errorf("expected a name, found %q", t.text)
	}

	p.pos++

	return t.text, nil
}

func (p *gqlParser) operation() (*gqlOperation, error) {
	op := &gqlOperation{kind: p.cur().text}
	p.pos++

	if p.cur().kind == "name" {
		op.name = p.cur().text
		p.pos++
	}

	if p.accept("(") {
		for !p.accept(")") {
			if err := p.expect("$"); err != nil {
				return nil, err
			}

			n, err := p.name()
			if err != nil {
				return nil, err
			}

			if err := p.expect(":"); err != nil {
				return nil, err
			}

			typ, err := p.typeRef()
			if err != nil {
				return nil, err
			}

			v := gqlVariable{name: n, typ: typ}

			if p.accept("=") {
				if v.def, err = p.value(); err != nil {
					return nil, err
				}
			}

			if v.directives, err = p.directives(); err != nil {
				return nil, err
			}

			op.vars = append(op.vars, v)
		}
	}

	var err error

	if op.directives, err = p.directives(); err != nil {
		return nil, err
	}

	op.sel, err = p.selectionSet()

	return op, err
}

func (p *gqlParser) fragmentDef() (*gqlFragmentDef, error) {
	p.pos++ // fragment

	n, err := p.name()
	if err != nil {
		return nil, err
	}

	if !p.peekName("on") {
		return nil, fmt.Errorf("expected \"on\" after fragment %s", n)
	}

	p.pos++

	cond, err := p.name()
	if err != nil {
		return nil, err
	}

	if _, err := p.directives(); err != nil {
		return nil, err
	}

	sel, err := p.selectionSet()

	return &gqlFragmentDef{name: n, cond: cond, sel: sel}, err
}

func (p *gqlParser) typeRef() (string, error) {
	var s string

	if p.accept("[") {
		inner, err := p.typeRef()
		if err != nil {
			return "", err
		}

		if err := p.expect("]"); err != nil {
			return "", err
		}

		s = "[" + inner + "]"
	} else {
		n, err := p.name()
		if err != nil {
			return "", err
		}

		s = n
	}

	if p.accept("!") {
		s += "!"
	}

	return s, nil
}

func (p *gqlParser) directives() ([]string, error) {
	var out []string

	for p.accept("@") {
		n, err := p.name()
		if err != nil {
			return nil, err
		}

		args, err := p.arguments()
		if err != nil {
			return nil, err
		}

		out = append(out, "@"+n+formatArguments(args))
	}

	return out, nil
}

func (p *gqlParser) arguments() ([]gqlArgument, error) {
	var args []gqlArgument

	if !p.accept("(") {
		return nil, nil
	}

	for !p.accept(")") {
		n, err := p.name()
		if err != nil {
			return nil, err
		}

		if err := p.expect(":"); err != nil {
			return nil, err
		}

		v, err := p.value()
		if err != nil {
			return nil, err
		}

		args = append(args, gqlArgument{n, v})
	}

	return args, nil
}

func formatArguments(args []gqlArgument) string {
	if len(args) == 0 {
		return ""
	}

	parts := make([]string, 0, len(args))
	for _, a := range args {
		parts = append(parts, a.name+": "+a.value)
	}

	sort.Strings(parts)

	return "(" + strings.Join(parts, ", ") + ")"
}

// value parses a value and returns it in a canonical text form: the object fields
// are sorted, the rest is as written.
func (p *gqlParser) value() (string, error) {
	t := p.cur()

	switch {
	case p.accept("$"):
		n, err := p.name()

		return "$" + n, err
	case p.accept("["):
		var items []string

		for !p.accept("]") {
			v, err := p.value()
			if err != nil {
				return "", err
			}

			items = append(items, v)
		}

		return "[" + strings.Join(items, ", ") + "]", nil
	case p.accept("{"):
		var fields []string

		for !p.accept("}") {
			n, err := p.name()
			if err != nil {
				return "", err
			}

			if err := p.expect(":"); err != nil {
				return "", err
			}

			v, err := p.value()
			if err != nil {
				return "", err
			}

			fields = append(fields, n+": "+v)
		}

		sort.Strings(fields)

		return "{" + strings.Join(fields, ", ") + "}", nil
	case t.kind == "name", t.kind == "number", t.kind == "string":
		p.pos++

		return t.text, nil
	}

	return "", fmt.Errorf("expected a value, found %q", t.text)
}

func (p *gqlParser) selectionSet() ([]*gqlSelection, error) {
	if err := p.expect("{"); err != nil {
		return nil, err
	}

	var out []*gqlSelection

	for !p.accept("}") {
		if p.eof() {
			return nil, fmt.Errorf("unterminated selection set")
		}

		s, err := p.selection()
		if err != nil {
			return nil, err
		}

		out = append(out, s)
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("empty selection set")
	}

	return out, nil
}

func (p *gqlParser) selection() (*gqlSelection, error) {
	if p.accept("...") {
		if p.cur().kind == "name" && !p.peekName("on") {
			n, _ := p.name()
			s := &gqlSelection{kind: selSpread, name: n}

			var err error

			s.directives, err = p.directives()

			return s, err
		}

		s := &gqlSelection{kind: selInline}

		if p.peekName("on") {
			p.pos++

			n, err := p.name()
			if err != nil {
				return nil, err
			}

			s.name = n
		}

		var err error

		if s.directives, err = p.directives(); err != nil {
			return nil, err
		}

		s.sel, err = p.selectionSet()

		return s, err
	}

	n, err := p.name()
	if err != nil {
		return nil, err
	}

	s := &gqlSelection{kind: selField, name: n}

	if p.accept(":") {
		s.alias = n

		if s.name, err = p.name(); err != nil {
			return nil, err
		}
	}

	if s.args, err = p.arguments(); err != nil {
		return nil, err
	}

	if s.directives, err = p.directives(); err != nil {
		return nil, err
	}

	if p.peekPunct("{") {
		s.sel, err = p.selectionSet()
	}

	return s, err
}

// DocumentAlias is a field the documents of existing code select under an alias,
// "<Alias>: <Field>", inside the selection of a type.
type DocumentAlias struct {
	// Type is the type condition of the inline fragment or named fragment the selection
	// is in, or empty when the selection is not directly in one.
	Type  string
	Alias string
	Field string
}

// DocumentAliases lists the aliases the GraphQL documents in the Go sources select fields
// under, in the order the files are given by name and the documents appear. The aliases of
// an operation's own root field (a mutation selected under another name) are not among
// them, since they are not a field of a type.
func DocumentAliases(files map[string][]byte) []DocumentAlias {
	var out []DocumentAlias

	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}

	sort.Strings(names)

	for _, name := range names {
		f, err := parser.ParseFile(token.NewFileSet(), name, files[name], 0)
		if err != nil {
			continue
		}

		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}

			s, err := strconv.Unquote(lit.Value)
			if err != nil || !looksLikeGraphQL(s) || !strings.ContainsAny(s, "{}") {
				return true
			}

			doc, err := parseGraphQL(s)
			if err != nil {
				return true
			}

			for _, op := range doc.ops {
				out = collectAliases(out, op.sel, "", 0)
			}

			for _, fr := range doc.frags {
				out = collectAliases(out, fr.sel, fr.cond, 1)
			}

			return true
		})
	}

	return out
}

// collectAliases appends the aliased fields of a selection set and of those it contains.
// cond is the type condition of the fragment the set is directly in, and depth the number
// of fields the set is below.
func collectAliases(out []DocumentAlias, sel []*gqlSelection, cond string, depth int) []DocumentAlias {
	for _, s := range sel {
		switch s.kind {
		case selInline:
			c := s.name
			if c == "" {
				c = cond
			}

			out = collectAliases(out, s.sel, c, depth)
		case selField:
			if s.alias != "" && depth > 0 {
				out = append(out, DocumentAlias{Type: cond, Alias: s.alias, Field: s.name})
			}

			out = collectAliases(out, s.sel, "", depth+1)
		}
	}

	return out
}

// looksLikeGraphQL reports whether s begins like an executable document, which is
// how a Go string is told apart from a query before parsing it.
func looksLikeGraphQL(s string) bool {
	t := strings.TrimSpace(s)
	for strings.HasPrefix(t, "#") {
		nl := strings.IndexByte(t, '\n')
		if nl < 0 {
			return false
		}

		t = strings.TrimSpace(t[nl:])
	}

	for _, kw := range []string{"query", "mutation", "subscription", "fragment"} {
		if strings.HasPrefix(t, kw) && (len(t) == len(kw) || !isNameRune(rune(t[len(kw)]))) {
			return true
		}
	}

	return strings.HasPrefix(t, "{")
}

func isNameRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// graphQLHandEdits compares an existing document with the one the generator writes
// now and describes what the existing one has that the generator would not write.
// What is only a field added to or removed from a selection set, or a difference in
// the variables or arguments the generator has and the existing document lacks, is
// the schema moving and is not reported. The result is empty when there is none.
func graphQLHandEdits(existing, generated *gqlDoc) []string {
	return graphQLHandEditsKnown(existing, generated, nil)
}

// fieldSets are, for each struct type a package declares, the field names in its json tags.
type fieldSets []map[string]bool

// leftOut returns the fields generated selects, and existing does not, that a struct of the
// package already declares next to every field existing selects. Such a field was known to
// the code when the document was written and was left out of it by hand, where a field no
// struct has is one the schema added since. __typename is the generator's, never a choice.
func (k fieldSets) leftOut(existing, generated []*gqlSelection) []string {
	if len(k) == 0 {
		return nil
	}

	have := map[string]bool{}

	for _, s := range existing {
		if s.kind == selField {
			have[s.name] = true
		}
	}

	if len(have) == 0 {
		return nil
	}

	var missing []string

	for _, s := range generated {
		if s.kind == selField && s.name != "__typename" && !have[s.name] {
			missing = append(missing, s.name)
		}
	}

	if len(missing) == 0 {
		return nil
	}

	var best []string

	for _, fields := range k {
		covers := true

		for name := range have {
			if name != "__typename" && !fields[name] {
				covers = false

				break
			}
		}

		if !covers {
			continue
		}

		var known []string

		for _, name := range missing {
			if fields[name] {
				known = append(known, name)
			}
		}

		if len(known) > len(best) {
			best = known
		}
	}

	return best
}

// graphQLHandEditsKnown is graphQLHandEdits that also reports, given the struct fields of
// the existing package, the fields a selection leaves out by hand.
func graphQLHandEditsKnown(existing, generated *gqlDoc, known fieldSets) []string {
	var out []string

	frags := map[string]*gqlFragmentDef{}
	for _, f := range generated.frags {
		frags[f.name] = f
	}

	for _, f := range existing.frags {
		g, ok := frags[f.name]
		if !ok {
			out = append(out, "named fragment "+f.name)

			continue
		}

		out = append(out, diffSelections("fragment "+f.name, f.sel, g.sel, known)...)
	}

	for _, eop := range existing.ops {
		gop := matchOperation(eop, generated.ops)
		if gop == nil {
			out = append(out, fmt.Sprintf("%s operation the generator does not write", eop.kind))

			continue
		}

		out = append(out, diffOperation(eop, gop, known)...)
	}

	return out
}

func matchOperation(e *gqlOperation, gs []*gqlOperation) *gqlOperation {
	for _, g := range gs {
		if g.kind == e.kind && g.name == e.name {
			return g
		}
	}

	// The generator writes an unnamed operation; a hand-edited one may be named.
	for _, g := range gs {
		if g.kind == e.kind {
			return g
		}
	}

	return nil
}

func diffOperation(e, g *gqlOperation, known fieldSets) []string {
	var out []string

	gvars := map[string]gqlVariable{}
	for _, v := range g.vars {
		gvars[v.name] = v
	}

	for _, v := range e.vars {
		gv, ok := gvars[v.name]

		switch {
		case !ok:
			out = append(out, "variable $"+v.name+" the generator does not declare")
		case strings.ReplaceAll(gv.typ, "!", "") != strings.ReplaceAll(v.typ, "!", ""):
			out = append(out, fmt.Sprintf("variable $%s is %s, the generator writes %s", v.name, v.typ, gv.typ))
		case strictlyRequired(v.typ, gv.typ):
			// The existing document requires what the schema leaves optional, as a hand
			// edit does to make the call stricter. The reverse, the schema making a
			// variable required, is the schema moving and is not reported.
			out = append(out, fmt.Sprintf("variable $%s is %s, the generator writes %s", v.name, v.typ, gv.typ))
		case gv.def != v.def:
			out = append(out, fmt.Sprintf("variable $%s has a different default value", v.name))
		}
	}

	out = append(out, diffDirectives("operation", e.directives, g.directives)...)

	return append(out, diffSelections(e.kind, e.sel, g.sel, known)...)
}

func diffDirectives(where string, e, g []string) []string {
	have := map[string]bool{}
	for _, d := range g {
		have[d] = true
	}

	var out []string

	for _, d := range e {
		if !have[d] {
			out = append(out, where+" directive "+d+" the generator does not write")
		}
	}

	return out
}

func diffSelections(path string, e, g []*gqlSelection, known fieldSets) []string {
	var out []string

	if left := known.leftOut(e, g); len(left) > 0 {
		out = append(out, fmt.Sprintf("%s: leaves out %s, which the package's types declare", path, strings.Join(left, ", ")))
	}

	gInlineCount := 0

	for _, s := range g {
		if s.kind == selInline {
			gInlineCount++
		}
	}

	for _, es := range e {
		switch es.kind {
		case selSpread:
			if findSelection(g, es) == nil {
				out = append(out, fmt.Sprintf("%s: fragment spread ...%s", path, es.name))
			}
		case selInline:
			gs := findSelection(g, es)

			switch {
			case gs != nil:
				out = append(out, diffDirectives(path+" ... on "+es.name, es.directives, gs.directives)...)
				out = append(out, diffSelections(path+" ... on "+es.name, es.sel, gs.sel, known)...)
			case gInlineCount == 0:
				// The generator selects this position without any inline fragment, so the
				// fragment was written by hand rather than added or dropped by the schema.
				out = append(out, fmt.Sprintf("%s: inline fragment on %s the generator does not write", path, es.name))
			}
		case selField:
			gs := findSelection(g, es)
			if gs == nil {
				// The field is no longer selected: the schema dropped it, or the generator
				// leaves it out. Either way there is nothing of the existing one to compare.
				continue
			}

			here := path + "." + es.name

			if es.alias != "" && gs.alias != es.alias {
				out = append(out, fmt.Sprintf("%s: alias %s", here, es.alias))

				continue
			}

			out = append(out, diffArguments(here, es.args, gs.args)...)
			out = append(out, diffDirectives(here, es.directives, gs.directives)...)
			out = append(out, diffSelections(here, es.sel, gs.sel, known)...)
		}
	}

	return out
}

// findSelection returns the selection of g that is the counterpart of e: the field
// of the same name, the inline fragment on the same type or the spread of the same
// fragment. An aliased field matches the same field under any alias, so that a
// different alias is reported as one.
func findSelection(g []*gqlSelection, e *gqlSelection) *gqlSelection {
	var fallback *gqlSelection

	for _, s := range g {
		if s.kind != e.kind || s.name != e.name {
			continue
		}

		if s.alias == e.alias {
			return s
		}

		if fallback == nil {
			fallback = s
		}
	}

	if e.kind == selField && e.alias != "" {
		return fallback
	}

	return nil
}

func diffArguments(where string, e, g []gqlArgument) []string {
	gm := map[string]string{}
	for _, a := range g {
		gm[a.name] = a.value
	}

	var out []string

	for _, a := range e {
		v, ok := gm[a.name]

		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s: argument %s the generator does not pass", where, a.name))
		case v != a.value:
			out = append(out, fmt.Sprintf("%s: argument %s is %s, the generator writes %s", where, a.name, a.value, v))
		}
	}

	return out
}

// strictlyRequired reports whether the existing type of a variable is non-null at a
// level where the generated one, of the same shape otherwise, is nullable.
func strictlyRequired(existing, generated string) bool {
	have := nonNullLevels(generated)

	for level := range nonNullLevels(existing) {
		if !have[level] {
			return true
		}
	}

	return false
}

// nonNullLevels returns where a type has a `!`: the number of characters of the type
// without any `!` that come before it, so two types of the same shape can be compared.
func nonNullLevels(typ string) map[int]bool {
	levels := map[int]bool{}
	n := 0

	for _, r := range typ {
		switch {
		case r == '!':
			levels[n] = true
		case unicode.IsSpace(r):
		default:
			n++
		}
	}

	return levels
}
