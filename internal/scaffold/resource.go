package scaffold

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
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
	data := map[string]string{
		"Package":     resource,
		"ModelName":   name,
		"Model":       pkg + "." + name,
		"ModelImport": p.Module + "/models",
		"Source":      source,
		"TitleName":   title(snake(name)),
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
	p.printf("\nAdd columns and fields in %s/resource.go, and gate it with iridiumlaravel.Page and a policy.\n", dir)
	return nil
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

var driver = laraveldriver.New[{{.Model}}]()

// Driver is the driver every table, form and page of this resource uses: it
// reads and writes {{.Model}} through Laravel's database, in each request's
// context. Narrow what a user finds with WithQueryContext.
func Driver() *laraveldriver.Driver[{{.Model}}] {
	return driver
}
`

const resourceTemplate = `//go:generate go run github.com/goiridium/iridium/cmd/alias -type={{.ModelName}} -source={{.Source}}
package {{.Package}}

import (
	"github.com/goiridium/iridium/core/context/ctxpanel"

	"{{.ModelImport}}"
)

// go generate writes typed helpers for {{.Model}} into this package
// (Table, Form, TextColumn("Name"), FormInput("Name"), ListPage, ...); run
// iridium prune:aliases once the code compiles. Don't declare those names
// here.

// ListTable lists the records. Add a column for each field to show, for
// example TextColumn("Name").
func ListTable() *{{.ModelName}}Table {
	return Table(Driver()).
		Columns()
}

// RecordForm is used by the create and edit pages. Add a field for each
// model field to edit, for example FormInput("Name").
func RecordForm() *{{.ModelName}}Form {
	return Form(Driver()).
		Schema()
}

// Details is what the view page shows. Add a display field for each value to
// show, for example DisplayText("Name").
func Details() *{{.ModelName}}Form {
	return Form(Driver()).
		Schema()
}

// New is the {{.TitleName}} resource: a table of the records, and pages to
// view, create and edit one.
func New() {{.ModelName}}Resource {
	edit := EditPage(RecordForm())
	view := ViewPage(Details()).
		HeaderActions(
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
		Pages(
			ListPage(ListTable().ClickRecordPage(view)),
			CreatePage(RecordForm()),
			view,
			edit,
		)
}
`
