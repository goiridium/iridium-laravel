package scaffold

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const (
	adminPanel   = panelsDir + "/admin_panel.go"
	resourcesDir = "iridium/resources"
)

// MakeResource writes a resource for the model type name, declared in the
// models package, under iridium/resources: a table, forms and pages that
// read and write it through laraveldriver. It adds the resource to the
// admin panel's items, and with generate runs go generate to write the
// typed helpers the resource uses.
func (p *Project) MakeResource(name string, generate bool) error {
	if !identifier.MatchString(name) {
		return fmt.Errorf("iridium: %q isn't a model type's name, such as Post", name)
	}
	source, pkg, err := p.findStruct("models", name)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("iridium: no struct %s in models/: write the model first", name)
	}
	if err != nil {
		return err
	}
	resource := snake(name) + "_resource"
	dir := resourcesDir + "/" + resource
	if !p.Force {
		for _, file := range []string{"driver.go", "resource.go"} {
			if there, err := exists(p.path(dir + "/" + file)); err != nil || there {
				if err == nil {
					err = fmt.Errorf("iridium: %s/%s already exists: pass --force to write the resource again", dir, file)
				}
				return err
			}
		}
	}
	fields, err := p.modelFields(source, name)
	if err != nil {
		return err
	}
	data := map[string]any{
		"Package":     resource,
		"ModelName":   name,
		"Model":       pkg + "." + name,
		"ModelImport": p.Module + "/models",
		"Source":      source,
		"TitleName":   title(snake(name)),
		"Columns":     helpers(fields, func(f modelField) string { return f.column() }),
		"Inputs":      helpers(fields, func(f modelField) string { return f.input() }),
		"Displays":    helpers(fields, func(f modelField) string { return f.display() }),
	}
	for _, file := range []struct{ name, tpl string }{
		{"driver.go", driverTemplate},
		{"resource.go", resourceTemplate},
	} {
		content, err := render(file.name, file.tpl, data)
		if err != nil {
			return err
		}
		rel := dir + "/" + file.name
		if err := os.MkdirAll(p.path(dir), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p.path(rel), content, 0o644); err != nil {
			return err
		}
		p.printf("  created  %s\n", rel)
	}
	if err := p.addToPanel(resource); err != nil {
		return err
	}
	if generate {
		p.printf("  running  go generate ./%s\n", dir)
		if err := p.run("go", "generate", "./"+dir); err != nil {
			return fmt.Errorf("iridium: go generate ./%s: %w", dir, err)
		}
	} else {
		p.printf("\nRun go generate ./%s to write the helpers the resource uses.\n", dir)
	}
	p.printf("\nAdjust its columns and fields in %s/resource.go, and gate it with iridiumlaravel.Page and a policy.\n", dir)
	return nil
}

// modelField is a field of the model a resource shows, and how.
type modelField struct {
	name string
	kind fieldKind
}

type fieldKind int

const (
	textField   fieldKind = iota // a string or number: an input
	switchField                  // a bool: a switch
	shownField                   // a time, a key or a pointer: shown, not edited
)

func (f modelField) column() string { return "TextColumn(" + strconv.Quote(f.name) + ")" }

func (f modelField) display() string { return "DisplayText(" + strconv.Quote(f.name) + ")" }

func (f modelField) input() string {
	switch f.kind {
	case textField:
		return "FormInput(" + strconv.Quote(f.name) + ")"
	case switchField:
		return "FormSwitch(" + strconv.Quote(f.name) + ")"
	}
	return ""
}

// helpers is the helper calls for fields, one per line of an argument list.
func helpers(fields []modelField, call func(modelField) string) string {
	var lines []string
	for _, f := range fields {
		if c := call(f); c != "" {
			lines = append(lines, "\n\t\t\t"+c+",")
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "") + "\n\t\t"
}

// secret matches the names of fields a resource never shows, such as a
// user's password.
var secret = regexp.MustCompile(`(?i)password|token|secret`)

// modelFields is what the resource shows of the model name, declared in
// source: its exported fields of a type the generated helpers handle, in
// order. The table, the form and the view page start from them: Laravel's
// timestamps and the keys are shown but not edited, and secrets, relations
// and other structs are left out.
func (p *Project) modelFields(source, name string) ([]modelField, error) {
	file, err := parser.ParseFile(token.NewFileSet(), p.path(source), nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var fields []modelField
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Name.Name != name {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			for _, field := range st.Fields.List {
				if field.Tag != nil && strings.Contains(field.Tag.Value, `json:"-"`) {
					continue
				}
				kind, ok := kindOf(field.Type)
				if !ok {
					continue
				}
				for _, id := range field.Names {
					n := id.Name
					if !id.IsExported() || secret.MatchString(n) {
						continue
					}
					k := kind
					if k != switchField && (n == "ID" || strings.HasSuffix(n, "ID")) {
						k = shownField
					}
					fields = append(fields, modelField{name: n, kind: k})
				}
			}
		}
	}
	return fields, nil
}

// kindOf is how a field of type expr is shown, and false for a type the
// resource leaves out.
func kindOf(expr ast.Expr) (fieldKind, bool) {
	switch t := expr.(type) {
	case *ast.Ident:
		switch t.Name {
		case "string", "int", "int8", "int16", "int32", "int64",
			"uint", "uint8", "uint16", "uint32", "uint64", "float32", "float64":
			return textField, true
		case "bool":
			return switchField, true
		}
	case *ast.SelectorExpr:
		if x, ok := t.X.(*ast.Ident); ok && x.Name == "time" && t.Sel.Name == "Time" {
			return shownField, true
		}
	case *ast.StarExpr:
		if kind, ok := kindOf(t.X); ok && kind != switchField {
			return shownField, true
		}
	}
	return 0, false
}

// title is a snake-case name as words: blog_post is Blog Post.
func title(snake string) string {
	words := strings.Split(snake, "_")
	for i, w := range words {
		if w != "" {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// addToPanel adds the resource's New() to the admin panel's PanelItems.
func (p *Project) addToPanel(resource string) error {
	path := p.path(adminPanel)
	src, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		p.printf("\nThere is no %s: add %s.New() to a panel's PanelItems yourself.\n", adminPanel, resource)
		return nil
	}
	if err != nil {
		return err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return fmt.Errorf("iridium: reading %s: %w", adminPanel, err)
	}
	importPath := p.Module + "/" + resourcesDir + "/" + resource
	if importName(file, importPath) != "" {
		p.printf("  kept     %s (it has the resource)\n", adminPanel)
		return nil
	}
	items := callOf(file, "PanelItems")
	if items == nil {
		p.printf("\n%s has no PanelItems: add %s.New() to the panel's items yourself.\n", adminPanel, resource)
		return nil
	}
	edits := importEdits(fset, file, `"`+importPath+`"`)
	edits = append(edits, appendEdit(src, fset, lastOf(items.Args), items.Rparen, resource+".New()"))
	out, err := apply(src, edits)
	if err != nil {
		return fmt.Errorf("iridium: editing %s: %w", adminPanel, err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return err
	}
	p.printf("  updated  %s\n", adminPanel)
	return nil
}

// callOf is the first call of a method named method in file.
func callOf(file *ast.File, method string) *ast.CallExpr {
	var found *ast.CallExpr
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if found != nil {
			return false
		}
		if ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == method {
				found = call
				return false
			}
		}
		return true
	})
	return found
}

const driverTemplate = `package {{.Package}}

import (
	"github.com/goiridium/iridium-laravel/laraveldriver"

	"{{.ModelImport}}"
)

var records = laraveldriver.New[{{.Model}}]()

// Driver is the driver every table, form and page of this resource uses: it
// reads and writes {{.Model}} through Laravel's database, in each request's
// context. Narrow what a user finds with WithQueryContext.
func Driver() *laraveldriver.Driver[{{.Model}}] {
	return records
}
`

const resourceTemplate = `//go:generate go run github.com/goiridium/iridium/cmd/alias -type={{.ModelName}} -source={{.Source}}
package {{.Package}}

import (
	"github.com/goiridium/iridium/core/context/ctxform"
	"github.com/goiridium/iridium/core/context/ctxpanel"

	"{{.ModelImport}}"
)

// go generate writes typed helpers for {{.Model}} into this package
// (Table, Form, TextColumn("Name"), FormInput("Name"), ListPage, ...); run
// iridium prune:aliases once the code compiles. Don't declare those names
// here.

// ListTable lists the records, a column for each of {{.Model}}'s fields
// make-resource found. Take out what the table needn't show.
func ListTable() *{{.ModelName}}Table {
	return Table(Driver()).
		Columns({{.Columns}})
}

// RecordForm is used by the create and edit pages: a field for each of
// {{.Model}}'s fields that people edit. Fields such as FormTextArea,
// FormSelect and FormFileUpload suit some better than FormInput.
func RecordForm() *{{.ModelName}}Form {
	return Form(Driver()).
		Schema({{.Inputs}})
}

// Details is what the view page shows.
func Details() *{{.ModelName}}Form {
	return Form(Driver()).
		Schema({{.Displays}})
}

// New is the {{.TitleName}} resource: a table of the records, and pages to
// view, create and edit one. Creating a record goes back to the table, and
// editing one to its view page.
func New() {{.ModelName}}Resource {
	view := ViewPage(Details())
	list := ListPage(ListTable().ClickRecordPage(view))
	create := CreatePage(RecordForm().AfterAction(redirect(func(ctx *ctxform.FormSubmit[{{.Model}}]) (string, error) {
		return list.URL(ctx.Request)
	})))
	edit := EditPage(RecordForm().AfterAction(redirect(func(ctx *ctxform.FormSubmit[{{.Model}}]) (string, error) {
		return view.URL(ctx.Request)
	})))
	view.HeaderActions(
		RecordAction("Edit").Callback(func(ctx *ctxpanel.PanelPageRecord[{{.Model}}]) error {
			url, err := edit.URL(ctx.Request)
			if err != nil {
				return err
			}
			ctx.Redirect(url)
			return nil
		}),
	)

	return Resource("{{.TitleName}}").
		Pages(list, create, view, edit)
}

// redirect sends the browser on to the page at url once a form has saved.
func redirect(url func(ctx *ctxform.FormSubmit[{{.Model}}]) (string, error)) func(ctx *ctxform.FormSubmit[{{.Model}}]) error {
	return func(ctx *ctxform.FormSubmit[{{.Model}}]) error {
		to, err := url(ctx)
		if err != nil {
			return err
		}
		ctx.Redirect(to)
		return nil
	}
}
`
