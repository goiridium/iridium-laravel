package iridiumlaravel_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"

	iridiumlaravel "github.com/goiridium/iridium-laravel"
)

// The plugin's commands scaffold the application they run in:
// iridium:install adds the panels, the skill and the guide, and
// iridium:make-resource a model's resource in the admin panel.
func TestTheCommandsScaffoldTheApp(t *testing.T) {
	dir := t.TempDir()
	for rel, content := range map[string]string{
		"go.mod":           "module app\n\ngo 1.27\n",
		"models/post.go":   "package models\n\ntype Post struct{ ID int64 }\n",
		"bootstrap/app.go": "package bootstrap\n\nimport laravel \"go.laravel.com\"\n\nfunc Options() laravel.Options {\n\treturn laravel.Options{}\n}\n",
	} {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(rel string) string {
		content, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	client, _ := serve(t, iridiumlaravel.Web, laravel.Options{}, laraveltest.Env(map[string]string{"APP_BASE_PATH": dir}))

	client.Command("iridium:install").AssertSuccessful().
		AssertOutputContains("created  iridium/panels/admin_panel.go").
		AssertOutputContains("updated  bootstrap/app.go")
	if got := read("bootstrap/app.go"); !strings.Contains(got, "Packages: []laravel.Package{admin}") {
		t.Fatalf("iridium:install didn't list the plugin:\n%s", got)
	}

	client.Command("iridium:make-resource --no-generate Post").AssertSuccessful().
		AssertOutputContains("created  iridium/resources/post_resource/resource.go")
	if got := read("iridium/panels/admin_panel.go"); !strings.Contains(got, "post_resource.New(),") {
		t.Fatalf("iridium:make-resource didn't add the resource to the panel:\n%s", got)
	}
	client.Command("iridium:make-resource --no-generate Post").AssertFailed().AssertErrorOutputContains("--force")
	client.Command("iridium:make-resource").AssertExitCode(2)

	client.Command("iridium:install --skill").AssertSuccessful().
		AssertOutputContains("created  .agents/skills/iridium-admin-panels/SKILL.md").
		AssertOutputContains("created  iridium-laravel-agents.md").
		AssertOutputMissing("iridium/panels")
}
