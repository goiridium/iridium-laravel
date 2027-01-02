package scaffold

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goiridium/iridium"
)

const goMod = "module app\n\ngo 1.27\n"

const laravelUser = `package models

import "strconv"

type User struct {
	ID       int64
	Password string
}

func (u User) AuthIdentifier() string    { return strconv.FormatInt(u.ID, 10) }
func (u User) AuthPassword() string      { return u.Password }
func (u User) AuthRememberToken() string { return "" }
`

const bootstrapApp = `package bootstrap

import (
	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"

	"app/models"
)

func Options() laravel.Options {
	return laravel.Options{
		Routes: laravel.Routes{
			Health: "/up",
		},
		Middleware: func(m *laravel.Middleware, cfg *config.Config) {
			m.Web.Append(auth.Session[models.User]{})
		},

		Drivers: []db.Driver{sqlite.Driver},
	}
}
`

const agentsGuide = "# Guide\n\n## Skills\n\nLoad the relevant skill under `.agents/skills/` when working on these areas:\n\n- `a` — first.\n- `b` — second.\n\n## Testing\n\nRun the tests.\n"

// newApp writes files into a new application's directory.
func newApp(t *testing.T, files map[string]string) (*Project, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	if _, ok := files["go.mod"]; !ok {
		files["go.mod"] = goMod
	}
	for rel, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	project, err := Open(dir, &out)
	if err != nil {
		t.Fatal(err)
	}
	return project, &out
}

func read(t *testing.T, p *Project, rel string) string {
	t.Helper()
	content, err := os.ReadFile(p.path(rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func parses(t *testing.T, p *Project, rel string) {
	t.Helper()
	if _, err := parser.ParseFile(token.NewFileSet(), rel, read(t, p, rel), 0); err != nil {
		t.Fatalf("%s doesn't parse: %v", rel, err)
	}
}

func TestInstallAddsThePanelsToAnApp(t *testing.T) {
	p, out := newApp(t, map[string]string{
		"models/user.go":   laravelUser,
		"bootstrap/app.go": bootstrapApp,
		"AGENTS.md":        agentsGuide,
	})
	if err := p.Install(); err != nil {
		t.Fatal(err)
	}

	for _, rel := range []string{"iridium/panels/app.go", "iridium/panels/admin_panel.go", "bootstrap/app.go"} {
		parses(t, p, rel)
	}
	if panel := read(t, p, "iridium/panels/admin_panel.go"); !strings.Contains(panel, "ctx.LogoutUser()") {
		t.Errorf("the admin panel has no way to log out:\n%s", panel)
	}
	wired := read(t, p, "bootstrap/app.go")
	for _, want := range []string{
		"\t\tPackages: []laravel.Package{admin},\n\t}\n",
		"var admin = iridiumlaravel.New(panels.NewAdminApp).SignInWithLaravel[models.User]()\n",
		"\tiridiumlaravel \"github.com/goiridium/iridium-laravel\"\n",
		"\t\"app/iridium/panels\"\n",
	} {
		if !strings.Contains(wired, want) {
			t.Errorf("bootstrap/app.go lacks %q:\n%s", want, wired)
		}
	}
	if strings.Count(wired, `"app/models"`) != 1 {
		t.Errorf("bootstrap/app.go imports app/models other than once:\n%s", wired)
	}

	instructions := read(t, p, "AGENTS.md")
	if !strings.Contains(instructions, "- `b` — second.\n"+skillBullet+"\n\n## Testing") {
		t.Errorf("AGENTS.md doesn't list the skill last under Skills:\n%s", instructions)
	}
	if !strings.HasSuffix(instructions, "Run the tests.\n\n"+guideNote) {
		t.Errorf("AGENTS.md doesn't end by naming the guide:\n%s", instructions)
	}
	if got := read(t, p, guideFile); got != string(guide) {
		t.Errorf("%s isn't the plugin's guide:\n%.200s", guideFile, got)
	}
	if got := read(t, p, skillDir+"/SKILL.md"); got != string(skill) || !strings.HasPrefix(got, "---\nname: "+skillName+"\n") {
		t.Errorf("SKILL.md isn't the plugin's skill:\n%.200s", got)
	}
	if got := read(t, p, skillDir+"/iridium.md"); got != iridium.AgentsGuide {
		t.Error("iridium.md isn't Iridium's guide")
	}
	if !strings.Contains(out.String(), "iridium:make-resource") {
		t.Errorf("Install doesn't say what's next:\n%s", out)
	}
	if !strings.Contains(out.String(), "iridiumlaravel.Only(ability)") {
		t.Errorf("Install doesn't say that every user can open the panel:\n%s", out)
	}

	// Again: it keeps what is there.
	panel := filepath.Join(p.Dir, "iridium/panels/admin_panel.go")
	if err := os.WriteFile(panel, []byte("package panels // mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := p.Install(); err != nil {
		t.Fatal(err)
	}
	if read(t, p, "bootstrap/app.go") != wired || read(t, p, "AGENTS.md") != instructions {
		t.Error("a second install changed bootstrap/app.go or AGENTS.md")
	}
	if read(t, p, "iridium/panels/admin_panel.go") != "package panels // mine\n" {
		t.Error("a second install replaced the admin panel")
	}
	if !strings.Contains(out.String(), "kept     iridium/panels/admin_panel.go") {
		t.Errorf("a second install doesn't say it kept the panel:\n%s", out)
	}

	// --force writes the panel again.
	p.Force = true
	if err := p.Install(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(t, p, "iridium/panels/admin_panel.go"), "mine") {
		t.Error("--force kept the admin panel")
	}
}

func TestInstallAddsThePluginToTheAppsPackages(t *testing.T) {
	for name, tc := range map[string]struct{ options, want string }{
		"one line": {
			"Packages: []laravel.Package{inspire.New()},",
			"Packages: []laravel.Package{inspire.New(), admin},",
		},
		"one line, trailing comma": {
			"Packages: []laravel.Package{inspire.New(), quotes.New(),},",
			"Packages: []laravel.Package{inspire.New(), quotes.New(), admin},",
		},
		"a line each": {
			"Packages: []laravel.Package{\n\t\t\tinspire.New(),\n\t\t},",
			"Packages: []laravel.Package{\n\t\t\tinspire.New(),\n\t\t\tadmin,\n\t\t},",
		},
		"empty": {
			"Packages: []laravel.Package{},",
			"Packages: []laravel.Package{admin},",
		},
	} {
		t.Run(name, func(t *testing.T) {
			src := strings.Replace(bootstrapApp, "\t\tRoutes: laravel.Routes{", "\t\t"+tc.options+"\n\t\tRoutes: laravel.Routes{", 1)
			src = strings.Replace(src, "\"app/models\"\n", "\"app/models\"\n\t\"example.com/inspire\"\n\t\"example.com/quotes\"\n", 1)
			p, _ := newApp(t, map[string]string{"bootstrap/app.go": src})
			if err := p.Install(); err != nil {
				t.Fatal(err)
			}
			if got := read(t, p, "bootstrap/app.go"); !strings.Contains(got, tc.want) {
				t.Fatalf("bootstrap/app.go lacks %q:\n%s", tc.want, got)
			}
		})
	}
}

func TestInstallWithoutAUserLaravelSignsIn(t *testing.T) {
	for name, models := range map[string]map[string]string{
		"no models":       {},
		"no auth methods": {"models/user.go": "package models\n\ntype User struct{ ID int64 }\n"},
		"pointer methods": {"models/user.go": strings.ReplaceAll(laravelUser, "(u User)", "(u *User)")},
	} {
		t.Run(name, func(t *testing.T) {
			models["bootstrap/app.go"] = strings.Replace(bootstrapApp, "m.Web.Append(auth.Session[models.User]{})", "", 1)
			models["bootstrap/app.go"] = strings.Replace(models["bootstrap/app.go"], "\t\"go.laravel.com/auth\"\n", "", 1)
			models["bootstrap/app.go"] = strings.Replace(models["bootstrap/app.go"], "\n\t\"app/models\"\n", "\n", 1)
			p, out := newApp(t, models)
			if err := p.Install(); err != nil {
				t.Fatal(err)
			}
			wired := read(t, p, "bootstrap/app.go")
			if !strings.Contains(wired, "var admin = iridiumlaravel.New(panels.NewAdminApp)\n") || strings.Contains(wired, "app/models") {
				t.Errorf("bootstrap/app.go signs in a user it shouldn't:\n%s", wired)
			}
			if !strings.Contains(out.String(), "SignInWithLaravel[YourUser]()") {
				t.Errorf("Install doesn't say how users sign in:\n%s", out)
			}
		})
	}
}

func TestInstallLeavesWiringItCantDoToYou(t *testing.T) {
	p, _ := newApp(t, map[string]string{"bootstrap/app.go": "package bootstrap\n\nfunc Options() {}\n"})
	err := p.Install()
	if err == nil || !strings.Contains(err.Error(), "add iridiumlaravel.New(panels.NewAdminApp) to Options.Packages yourself") {
		t.Fatalf("Install = %v, want it to say what to add", err)
	}

	p, _ = newApp(t, map[string]string{
		"bootstrap/app.go": strings.Replace(bootstrapApp, "laravel.Options{", "laravel.Options{\n\t\tPackages: packages(),", 1),
	})
	if err := p.Install(); err == nil || !strings.Contains(err.Error(), "add admin to it yourself") {
		t.Fatalf("Install = %v, want it to say to add admin to Packages", err)
	}

	p, _ = newApp(t, map[string]string{
		"bootstrap/app.go": strings.Replace(bootstrapApp, "laravel.Options{", "laravel.Options{\n\t\tPackages: []laravel.Package{iridiumlaravel.New(panels.NewAdminApp)},", 1),
	})
	before := read(t, p, "bootstrap/app.go")
	if err := p.Install(); err != nil {
		t.Fatal(err)
	}
	if read(t, p, "bootstrap/app.go") != before {
		t.Error("Install wired an app that serves Iridium already")
	}
}

func TestMakeResourceAddsAResourceToThePanel(t *testing.T) {
	p, out := newApp(t, map[string]string{
		"models/user.go":      laravelUser,
		"models/blog_post.go": "package models\n\nimport (\n\t\"time\"\n\n\t\"go.laravel.com/model\"\n)\n\ntype BlogPost struct {\n\tmodel.Model\n\n\tID       int64\n\tAuthorID int64\n\tTitle    string\n\tDraft    bool\n\tAPIToken string\n\tTags     []string\n\tAuthor   *User\n\tPostedAt time.Time\n\thidden   string\n}\n",
		"bootstrap/app.go":    bootstrapApp,
	})
	if err := p.Install(); err != nil {
		t.Fatal(err)
	}
	if err := p.MakeResource("BlogPost", false); err != nil {
		t.Fatal(err)
	}

	dir := "iridium/resources/blog_post_resource/"
	resource := read(t, p, dir+"resource.go")
	for _, want := range []string{
		"//go:generate go run github.com/goiridium/iridium/cmd/alias -type=BlogPost -source=models/blog_post.go\npackage blog_post_resource\n",
		`return Resource("Blog Post").`,
		"func ListTable() *BlogPostTable {",
		// The fields it can show, in order; model.Model, secrets, slices,
		// relations and unexported fields are left out, and keys and times
		// aren't edited.
		"Columns(\n\t\t\tTextColumn(\"ID\"),\n\t\t\tTextColumn(\"AuthorID\"),\n\t\t\tTextColumn(\"Title\"),\n\t\t\tTextColumn(\"Draft\"),\n\t\t\tTextColumn(\"PostedAt\"),\n\t\t)",
		"Schema(\n\t\t\tFormInput(\"Title\"),\n\t\t\tFormSwitch(\"Draft\"),\n\t\t)",
		"Schema(\n\t\t\tDisplayText(\"ID\"),",
		// Saving goes on to another page.
		"create := CreatePage(RecordForm().AfterAction(redirect(",
		"edit := EditPage(RecordForm().AfterAction(redirect(",
	} {
		if !strings.Contains(resource, want) {
			t.Errorf("resource.go lacks %q:\n%s", want, resource)
		}
	}
	// A variable called driver would keep the package from importing
	// Iridium's driver, which DefaultSort("CreatedAt", driver.Descending) needs.
	if driver := read(t, p, dir+"driver.go"); !strings.Contains(driver, "var records = laraveldriver.New[models.BlogPost]()") {
		t.Errorf("driver.go isn't on laraveldriver:\n%s", driver)
	}
	panel := read(t, p, "iridium/panels/admin_panel.go")
	if !strings.Contains(panel, "\t\t\texample.GetDefaultDashboard(),\n\t\t\tblog_post_resource.New(),\n\t\t).") ||
		!strings.Contains(panel, "\t\"app/iridium/resources/blog_post_resource\"\n") {
		t.Errorf("the admin panel doesn't list the resource:\n%s", panel)
	}
	parses(t, p, "iridium/panels/admin_panel.go")
	if !strings.Contains(out.String(), "Run go generate ./"+strings.TrimSuffix(dir, "/")) {
		t.Errorf("MakeResource doesn't say to run go generate:\n%s", out)
	}

	if err := p.MakeResource("BlogPost", false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("a second MakeResource = %v, want it to refuse without --force", err)
	}
	p.Force = true
	if err := p.MakeResource("BlogPost", false); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p, "iridium/panels/admin_panel.go"); got != panel {
		t.Errorf("MakeResource --force listed the resource again:\n%s", got)
	}
}

func TestMakeResourceRefusesWhatItCantMake(t *testing.T) {
	p, _ := newApp(t, map[string]string{"models/post.go": "package models\n\ntype Post struct{ ID int64 }\n"})
	for name, want := range map[string]string{
		"post":    "isn't a model type's name",
		"Comment": "no struct Comment in models/",
	} {
		if err := p.MakeResource(name, false); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("MakeResource(%q) = %v, want %q", name, err, want)
		}
	}
	// Without a panel to add it to, it says so.
	var out bytes.Buffer
	p.Out = &out
	if err := p.MakeResource("Post", false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "add post_resource.New() to a panel's PanelItems yourself") {
		t.Errorf("MakeResource doesn't say to add the resource:\n%s", out.String())
	}
}

func TestNames(t *testing.T) {
	for name, want := range map[string]string{"Post": "post", "BlogPost": "blog_post", "HTTPLog": "http_log", "URLShortener": "url_shortener", "Post2": "post2"} {
		if got := snake(name); got != want {
			t.Errorf("snake(%q) = %q, want %q", name, got, want)
		}
	}
	if got := title("blog_post"); got != "Blog Post" {
		t.Errorf("title(blog_post) = %q", got)
	}
}

// After an upgrade, UpdateSkill writes the skill and the guide again and
// nothing else.
func TestUpdateSkillTouchesOnlyTheSkillAndTheGuide(t *testing.T) {
	p, _ := newApp(t, map[string]string{
		"models/user.go":   laravelUser,
		"bootstrap/app.go": bootstrapApp,
		"AGENTS.md":        agentsGuide,
	})
	if err := p.Install(); err != nil {
		t.Fatal(err)
	}
	for rel, content := range map[string]string{
		"iridium/panels/admin_panel.go": "package panels // mine\n",
		skillDir + "/SKILL.md":          "an old skill\n",
		guideFile:                       "an old guide\n",
	} {
		if err := os.WriteFile(filepath.Join(p.Dir, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wired, instructions := read(t, p, "bootstrap/app.go"), read(t, p, "AGENTS.md")

	if err := p.UpdateSkill(); err != nil {
		t.Fatal(err)
	}
	if read(t, p, skillDir+"/SKILL.md") != string(skill) || read(t, p, guideFile) != string(guide) {
		t.Error("UpdateSkill kept the old skill or guide")
	}
	if read(t, p, "iridium/panels/admin_panel.go") != "package panels // mine\n" || read(t, p, "bootstrap/app.go") != wired || read(t, p, "AGENTS.md") != instructions {
		t.Error("UpdateSkill changed more than the skill and the guide")
	}
	if p.Force {
		t.Error("UpdateSkill left Force on")
	}
}

// An app whose AGENTS.md lists the skill, from a plugin without the guide,
// gets the guide named there too, and the skill isn't listed twice.
func TestUpdateSkillNamesTheGuideInAnOlderApp(t *testing.T) {
	older := string(listSkill([]byte(agentsGuide)))
	p, _ := newApp(t, map[string]string{"AGENTS.md": older + "\n\n"})
	if err := p.UpdateSkill(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p, "AGENTS.md"); got != strings.TrimRight(older, "\n")+"\n\n"+guideNote {
		t.Errorf("AGENTS.md:\n%s", got)
	}
}

// The guide and the skill are in the repository more than once: the guide as
// its AGENTS.md, and both in the demo, as the commands write them into an app.
func TestTheRepositorysCopiesAreCurrent(t *testing.T) {
	for file, want := range map[string]string{
		"AGENTS.md":                        string(guide),
		"demo/" + guideFile:                string(guide),
		"demo/" + skillDir + "/SKILL.md":   string(skill),
		"demo/" + skillDir + "/iridium.md": iridium.AgentsGuide,
	} {
		got, err := os.ReadFile(filepath.Join("../..", file))
		if err != nil {
			t.Error(err)
		} else if string(got) != want {
			t.Errorf("%s isn't the copy this version has: run go generate ./internal/scaffold, then go run . iridium:install --skill in demo/", file)
		}
	}
}
