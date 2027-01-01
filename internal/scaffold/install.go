package scaffold

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/goiridium/iridium"
)

//go:embed skill/SKILL.md
var skill []byte

// guide is the repository's AGENTS.md, how to build a Laravel for Go app with
// Iridium. Embedding can't reach it there, so go generate copies it here.
//
//go:generate cp ../../AGENTS.md iridium-laravel-agents.md
//go:embed iridium-laravel-agents.md
var guide []byte

const (
	panelsDir   = "iridium/panels"
	bootstrap   = "bootstrap/app.go"
	skillDir    = ".agents/skills/iridium-admin-panels"
	skillName   = "iridium-admin-panels"
	skillBullet = "- `iridium-admin-panels` — Iridium admin panels served by the iridiumlaravel plugin: resources on laraveldriver, sign-in, policies, live updates, validation, files, notifications, and testing them."
	guideFile   = "iridium-laravel-agents.md"
	guideNote   = "## Iridium Admin Panels\n\n`iridium/` holds the app's admin panels, which the iridiumlaravel plugin serves at `/admin`. Read `" + guideFile + "` before you build or change them: the order to work in, from a model to a tested resource, and what in Iridium's own guide works differently in a Laravel app.\n"
)

// Install adds Iridium's admin panels to the application: an admin panel at
// /admin in iridium/panels, the plugin serving it in bootstrap/app.go, and
// the agent skill and guide. It keeps what is already there.
func (p *Project) Install() error {
	user, err := p.laravelUser()
	if err != nil {
		return err
	}
	for _, file := range []struct{ name, tpl string }{
		{"app.go", appTemplate},
		{"admin_panel.go", adminPanelTemplate},
	} {
		content, err := render(file.name, file.tpl, nil)
		if err != nil {
			return err
		}
		rel := panelsDir + "/" + file.name
		wrote, err := p.write(rel, content)
		if err != nil {
			return err
		}
		p.report(wrote, rel)
	}
	if err := p.wire(user); err != nil {
		return err
	}
	if err := p.installSkill(); err != nil {
		return err
	}
	p.printf("\nNext:\n")
	p.printf("  go mod tidy\n")
	p.printf("  laravel iridium:make-resource Post    a model's table and forms in the admin panel\n")
	p.printf("  laravel serve                         then open /admin\n")
	if user == "" {
		p.printf("\nThere is no models.User that Laravel signs in (with an AuthIdentifier method), so\n")
		p.printf("nobody can sign in to the panel yet: give the plugin your user type with\n")
		p.printf("SignInWithLaravel[YourUser]() in bootstrap/app.go.\n")
	} else {
		p.printf("\nEvery user who can sign in to the app can open the panel. To let in only some, give\n")
		p.printf("SignInWithLaravel the option iridiumlaravel.Only(ability) in bootstrap/app.go.\n")
	}
	return nil
}

// laravelUser is models.User when Laravel signs it in: it is a struct with
// the auth.Authenticatable methods on its value.
func (p *Project) laravelUser() (string, error) {
	_, pkg, err := p.findStruct("models", "User")
	if errors.Is(err, fs.ErrNotExist) || (err == nil && pkg != "models") {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, method := range []string{"AuthIdentifier", "AuthPassword", "AuthRememberToken"} {
		has, err := p.declaresMethod("models", "User", method)
		if err != nil || !has {
			return "", err
		}
	}
	return "models.User", nil
}

func (p *Project) report(wrote bool, rel string) {
	if wrote {
		p.printf("  created  %s\n", rel)
	} else {
		p.printf("  kept     %s\n", rel)
	}
}

// wire has bootstrap/app.go serve the panels: the plugin, signing users in
// with Laravel's session when there is a user type, in Options.Packages.
func (p *Project) wire(user string) error {
	path := p.path(bootstrap)
	src, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("iridium: reading %s: %w", bootstrap, err)
	}
	if bytes.Contains(src, []byte("iridiumlaravel.New(")) {
		p.printf("  kept     %s (it serves Iridium already)\n", bootstrap)
		return nil
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return fmt.Errorf("iridium: reading %s: %w", bootstrap, err)
	}
	laravel := importName(file, "go.laravel.com")
	options := optionsLiteral(file, laravel)
	if options == nil {
		return fmt.Errorf("iridium: %s has no %s.Options literal to add the plugin to: add iridiumlaravel.New(panels.NewAdminApp) to Options.Packages yourself", bootstrap, laravel)
	}
	edits := importEdits(fset, file,
		`iridiumlaravel "`+PluginImport+`"`,
		`"`+p.Module+`/iridium/panels"`)
	signIn := ""
	if user != "" {
		edits = append(edits, importEdits(fset, file, `"`+p.Module+`/models"`)...)
		signIn = ".SignInWithLaravel[" + user + "]()"
	}
	if packages := keyed(options, "Packages"); packages != nil {
		list, ok := packages.Value.(*ast.CompositeLit)
		if !ok {
			return fmt.Errorf("iridium: %s's Options.Packages isn't a list to add the plugin to: add admin to it yourself", bootstrap)
		}
		edits = append(edits, appendEdit(src, fset, lastOf(list.Elts), list.Rbrace, "admin"))
	} else {
		edits = append(edits, appendEdit(src, fset, lastOf(options.Elts), options.Rbrace, "Packages: []"+laravel+".Package{admin}"))
	}
	edits = append(edits, edit{at: len(src), text: "\n// admin serves the Iridium admin panels in iridium/panels, at /admin" +
		map[bool]string{true: ", to the\n// users Laravel's session signs in.", false: "."}[user != ""] +
		"\nvar admin = iridiumlaravel.New(panels.NewAdminApp)" + signIn + "\n"})
	out, err := apply(src, edits)
	if err != nil {
		return fmt.Errorf("iridium: editing %s: %w", bootstrap, err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return err
	}
	p.printf("  updated  %s\n", bootstrap)
	return nil
}

// optionsLiteral is the first laravel.Options{...} in file.
func optionsLiteral(file *ast.File, laravel string) *ast.CompositeLit {
	var found *ast.CompositeLit
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok || found != nil {
			return found == nil
		}
		if sel, ok := lit.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Options" {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == laravel {
				found = lit
				return false
			}
		}
		return true
	})
	return found
}

func keyed(lit *ast.CompositeLit, key string) *ast.KeyValueExpr {
	for _, elt := range lit.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == key {
				return kv
			}
		}
	}
	return nil
}

func lastOf[T ast.Node](nodes []T) ast.Node {
	if len(nodes) == 0 {
		return nil
	}
	return nodes[len(nodes)-1]
}

// UpdateSkill writes the agent skill and guide again, the ones this version
// of the plugin carries, and names them in AGENTS.md if it doesn't. It
// changes nothing else: run it after upgrading the plugin.
func (p *Project) UpdateSkill() error {
	force := p.Force
	p.Force = true
	defer func() { p.Force = force }()
	return p.installSkill()
}

// installSkill writes the agent skill, with Iridium's own guide beside it,
// and the guide to building the app, and names both in AGENTS.md.
func (p *Project) installSkill() error {
	for _, file := range []struct {
		rel     string
		content []byte
	}{
		{skillDir + "/SKILL.md", skill},
		{skillDir + "/iridium.md", []byte(iridium.AgentsGuide)},
		{guideFile, guide},
	} {
		wrote, err := p.write(file.rel, file.content)
		if err != nil {
			return err
		}
		p.report(wrote, file.rel)
	}
	path := p.path("AGENTS.md")
	before, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	after := before
	if !bytes.Contains(after, []byte(skillName)) {
		after = listSkill(after)
	}
	if !bytes.Contains(after, []byte(guideFile)) {
		after = slices.Concat(bytes.TrimRight(after, "\n"), []byte("\n\n"+guideNote))
	}
	if bytes.Equal(after, before) {
		return nil
	}
	if err := os.WriteFile(path, after, 0o644); err != nil {
		return err
	}
	p.printf("  updated  AGENTS.md\n")
	return nil
}

// listSkill adds the skill's bullet to the list under AGENTS.md's Skills
// heading, or a Skills section at the end.
func listSkill(guide []byte) []byte {
	lines := strings.Split(string(guide), "\n")
	heading := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "## Skills" {
			heading = i
			break
		}
	}
	if heading < 0 {
		out := strings.TrimRight(string(guide), "\n") + "\n\n## Skills\n\nLoad the relevant skill under `.agents/skills/` when working on these areas:\n\n" + skillBullet + "\n"
		return []byte(out)
	}
	last := -1
	for i := heading + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "## ") {
			break
		}
		if strings.HasPrefix(lines[i], "- ") {
			last = i
		}
	}
	at := heading + 1
	if last >= 0 {
		at = last + 1
	}
	lines = append(lines[:at], append([]string{skillBullet}, lines[at:]...)...)
	return []byte(strings.Join(lines, "\n"))
}

const appTemplate = `package panels

import (
	"net/http"

	"github.com/goiridium/iridium/config"
	"github.com/goiridium/iridium/core/iridium"
)

// NewAdminApp is the Iridium app the iridiumlaravel plugin serves
// (bootstrap/app.go).
func NewAdminApp(mux *http.ServeMux, cfg *config.IridiumConfig) (*iridium.IridiumApp, error) {
	app, err := iridium.NewApp(cfg)
	if err != nil {
		return nil, err
	}
	return app.RegisterPanels(NewAdminPanel(mux)), nil
}
`

const adminPanelTemplate = `package panels

import (
	"net/http"

	"github.com/goiridium/iridium-icons/icon/icons"
	"github.com/goiridium/iridium/core/context/ctxpanel"
	"github.com/goiridium/iridium/core/page/example"
	"github.com/goiridium/iridium/core/panel"
	"github.com/goiridium/iridium/network/middleware"
)

// NewAdminPanel is the admin panel, at /admin. laravel
// iridium:make-resource adds a model's resource to its items.
func NewAdminPanel(mux *http.ServeMux) *panel.Panel {
	p := panel.New(mux).
		ID("admin").
		Path("admin").
		PanelItems(
			example.GetDefaultDashboard(),
		).
		// Every route of the panel: recovery from panics, the security
		// headers and CSRF protection. Iridium mounts no middleware on its
		// own.
		Middleware(
			middleware.Recovery,
			middleware.SecurityHeaders,
			middleware.CSRF,
		).
		PanelMiddleware(
			middleware.Compression,
			middleware.Spa,
			middleware.ErrorPages,
		)

	// Everyone signs in: with Laravel's session under SignInWithLaravel
	// (bootstrap/app.go), on the plugin's page at /admin/login. Under
	// Users, RequireUserAccount also renews a signed-in user's session
	// while they work (sessionguard's Refresh).
	p.AuthMiddleware(middleware.RequireUserAccount)

	// The user menu logs out: Iridium clears its own cookies, and under
	// SignInWithLaravel sends the browser on to end the Laravel session too.
	p.UserMenu(panel.NewUserMenu().
		Actions(
			panel.NewMenuAction("logout").Label("Log out").Icon(icons.LogOut).
				Callback(func(ctx *ctxpanel.PanelMenu) error { return ctx.LogoutUser() }),
		))

	return p
}
`
