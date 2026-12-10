// Package scaffold writes what adds Iridium's admin panels to a Laravel for Go
// application: the panels and their wiring (Install), and a resource for a
// model (MakeResource), as Iridium's own CLI does for an Iridium app.
package scaffold

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"unicode"
)

// PluginImport is the plugin's import path.
const PluginImport = "github.com/goiridium/iridium-laravel"

// Project is a Laravel for Go application: the module at Dir.
type Project struct {
	Dir    string
	Module string
	Out    io.Writer
	// Force overwrites files the scaffold would otherwise keep.
	Force bool
}

// Open returns the application whose go.mod is in dir.
func Open(dir string, out io.Writer) (*Project, error) {
	content, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, fmt.Errorf("iridium: %s is not a Go module's directory: %w", dir, err)
	}
	for _, line := range strings.Split(string(content), "\n") {
		line, _, _ = strings.Cut(line, "//")
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module"); ok && rest != strings.TrimLeft(rest, " \t") {
			module := strings.TrimSpace(rest)
			if unquoted, err := strconv.Unquote(module); err == nil {
				module = unquoted
			}
			return &Project{Dir: dir, Module: module, Out: out}, nil
		}
	}
	return nil, fmt.Errorf("iridium: %s has no module line", filepath.Join(dir, "go.mod"))
}

func (p *Project) path(rel string) string { return filepath.Join(p.Dir, filepath.FromSlash(rel)) }

func (p *Project) printf(format string, args ...any) {
	if p.Out != nil {
		fmt.Fprintf(p.Out, format, args...)
	}
}

func exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// write writes a file the scaffold makes, unless it is there and Force is
// off. It reports whether it wrote it.
func (p *Project) write(rel string, content []byte) (bool, error) {
	path := p.path(rel)
	if there, err := exists(path); err != nil || (there && !p.Force) {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, content, 0o644)
}

// render executes a Go source template and formats the result.
func render(name, tpl string, data any) ([]byte, error) {
	t, err := template.New(name).Parse(tpl)
	if err != nil {
		return nil, err
	}
	var source bytes.Buffer
	if err := t.Execute(&source, data); err != nil {
		return nil, err
	}
	formatted, err := format.Source(source.Bytes())
	if err != nil {
		return nil, fmt.Errorf("iridium: formatting %s: %w", name, err)
	}
	return formatted, nil
}

// findStruct returns the file of package dir (relative to the module) that
// declares the struct type name, and the package's name.
func (p *Project) findStruct(dir, name string) (file, pkg string, err error) {
	matches, err := filepath.Glob(filepath.Join(p.path(dir), "*.go"))
	if err != nil {
		return "", "", err
	}
	slices.Sort(matches)
	for _, path := range matches {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return "", "", err
		}
		if declaresStruct(parsed, name) {
			rel, err := filepath.Rel(p.Dir, path)
			return filepath.ToSlash(rel), parsed.Name.Name, err
		}
	}
	return "", "", fs.ErrNotExist
}

// declaresMethod reports whether package dir declares method on the value
// of type typeName.
func (p *Project) declaresMethod(dir, typeName, method string) (bool, error) {
	matches, err := filepath.Glob(filepath.Join(p.path(dir), "*.go"))
	if err != nil {
		return false, err
	}
	for _, path := range matches {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return false, err
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 || fn.Name.Name != method {
				continue
			}
			if id, ok := fn.Recv.List[0].Type.(*ast.Ident); ok && id.Name == typeName {
				return true, nil
			}
		}
	}
	return false, nil
}

func declaresStruct(file *ast.File, name string) bool {
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			if typeSpec, ok := spec.(*ast.TypeSpec); ok && typeSpec.Name.Name == name {
				_, isStruct := typeSpec.Type.(*ast.StructType)
				return isStruct
			}
		}
	}
	return false
}

// snake is name in snake case: BlogPost is blog_post.
func snake(name string) string {
	var b strings.Builder
	runes := []rune(name)
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(runes[i-1]) || (i+1 < len(runes) && unicode.IsLower(runes[i+1]))) {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// edit is a change to a Go source file: text inserted at an offset.
type edit struct {
	at   int
	text string
}

// apply makes edits to src, then formats it.
func apply(src []byte, edits []edit) ([]byte, error) {
	slices.SortFunc(edits, func(a, b edit) int { return b.at - a.at })
	out := slices.Clone(src)
	for _, e := range edits {
		out = slices.Insert(out, e.at, []byte(e.text)...)
	}
	return format.Source(out)
}

// importName is the name file refers to the package at path by, or "" when
// it doesn't import it.
func importName(file *ast.File, path string) string {
	for _, spec := range file.Imports {
		if unquoted, _ := strconv.Unquote(spec.Path.Value); unquoted == path {
			if spec.Name != nil {
				return spec.Name.Name
			}
			return path[strings.LastIndex(path, "/")+1:]
		}
	}
	return ""
}

// importEdits are the edits that add the imports file lacks, each an import
// spec such as `name "path"`, to its first import block.
func importEdits(fset *token.FileSet, file *ast.File, specs ...string) []edit {
	var missing []string
	for _, spec := range specs {
		path := spec
		if _, quoted, ok := strings.Cut(spec, " "); ok {
			path = quoted
		}
		unquoted, _ := strconv.Unquote(path)
		if importName(file, unquoted) == "" {
			missing = append(missing, spec)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if ok && gen.Tok == token.IMPORT && gen.Rparen.IsValid() {
			return []edit{{at: fset.Position(gen.Rparen).Offset, text: "\n" + strings.Join(missing, "\n") + "\n"}}
		}
	}
	return []edit{{at: fset.Position(file.Name.End()).Offset, text: "\n\nimport (\n" + strings.Join(missing, "\n") + "\n)"}}
}

// appendEdit is the edit that adds item as the last element of the
// composite literal or call that ends at end, whose last element is last
// (nil when it has none).
func appendEdit(src []byte, fset *token.FileSet, last ast.Node, end token.Pos, item string) edit {
	at := fset.Position(end).Offset
	if last == nil {
		return edit{at: at, text: item}
	}
	between := string(src[fset.Position(last.End()).Offset:at])
	if strings.Contains(between, "\n") {
		// One element a line, the last with its comma: add a line.
		return edit{at: at, text: item + ",\n"}
	}
	if strings.Contains(between, ",") {
		return edit{at: at, text: " " + item}
	}
	return edit{at: at, text: ", " + item}
}

var identifier = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// run runs a command in the project, its output going to Out.
func (p *Project) run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = p.Dir
	if p.Out != nil {
		cmd.Stdout, cmd.Stderr = p.Out, p.Out
	}
	return cmd.Run()
}
