package scaffold

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const postModel = `package models

import (
	"time"

	"go.laravel.com/model"
)

type Post struct {
	model.Model

	ID        int64     ` + "`json:\"id\"`" + `
	UserID    *int64    ` + "`json:\"user_id\"`" + `
	Title     string    ` + "`json:\"title\"`" + `
	Body      string    ` + "`json:\"body\"`" + `
	Views     int       ` + "`json:\"views\"`" + `
	Published bool      ` + "`json:\"published\"`" + `
	Secret    string    ` + "`json:\"-\"`" + `
	CreatedAt time.Time ` + "`json:\"created_at\"`" + `
}
`

// An application the scaffold installs into and makes a resource in builds:
// the generated code compiles against Iridium, the plugin and the helpers
// Iridium's alias generator writes. It builds with the plugin's own modules,
// offline, so it needs the modules the demo uses in the module cache.
func TestTheScaffoldBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("builds an application")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	module := func(name string) string {
		content, err := os.ReadFile(filepath.Join(root, "demo", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	// The demo's go.mod replaces the plugin with its parent directory.
	goMod := strings.Replace(module("go.mod"), "iridium-laravel => ../\n", "iridium-laravel => "+root+"\n", 1)
	if !strings.Contains(goMod, "iridium-laravel => "+root) {
		t.Fatal("the demo's go.mod doesn't replace the plugin with ../")
	}
	p, out := newApp(t, map[string]string{
		"go.mod":           goMod,
		"go.sum":           module("go.sum"),
		"models/user.go":   laravelUser,
		"models/post.go":   postModel,
		"bootstrap/app.go": bootstrapApp,
	})
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", "")
	workspace(t, root, p.Dir)

	if err := p.Install(); err != nil {
		t.Fatal(err)
	}
	if err := p.MakeResource("Post", true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(p.Dir, "iridium/resources/post_resource/resource_iridium.go")); err != nil {
		t.Fatalf("go generate wrote no helpers: %v\n%s", err, out)
	}
	for _, args := range [][]string{{"build", "./..."}, {"vet", "./..."}} {
		cmd := exec.Command("go", args...)
		cmd.Dir = p.Dir
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, output)
		}
	}
}

// workspace has the application at dir build in the plugin's workspace,
// less its demo, with the workspace's replacements, when the plugin has one;
// its go.mod replaces the plugin either way.
func workspace(t *testing.T, root, dir string) {
	t.Helper()
	cmd := exec.Command("go", "env", "GOWORK")
	cmd.Dir = root
	gowork, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	work := strings.TrimSpace(string(gowork))
	if work == "" || work == "off" {
		t.Setenv("GOWORK", "off")
		return
	}
	cmd = exec.Command("go", "work", "edit", "-json", work)
	listed, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Go      string
		Use     []struct{ DiskPath string }
		Replace []struct {
			Old struct{ Path, Version string }
			New struct{ Path, Version string }
		}
	}
	if err := json.Unmarshal(listed, &parsed); err != nil {
		t.Fatal(err)
	}
	uses := []string{"."}
	for _, use := range parsed.Use {
		path := use.DiskPath
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(work), path)
		}
		if filepath.Clean(path) != filepath.Join(root, "demo") {
			uses = append(uses, path)
		}
	}
	content := "go " + parsed.Go + "\n\nuse (\n\t" + strings.Join(uses, "\n\t") + "\n)\n"
	for _, r := range parsed.Replace {
		old, replacement := r.Old.Path, r.New.Path
		if r.Old.Version != "" {
			old += " " + r.Old.Version
		}
		if r.New.Version != "" {
			replacement += " " + r.New.Version
		} else if !filepath.IsAbs(replacement) {
			replacement = filepath.Join(filepath.Dir(work), replacement)
		}
		content += "\nreplace " + old + " => " + replacement + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "go.work"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if sums, err := os.ReadFile(work + ".sum"); err == nil {
		if err := os.WriteFile(filepath.Join(dir, "go.work.sum"), sums, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GOWORK", filepath.Join(dir, "go.work"))
}
