package iridiumlaravel

import (
	"context"
	"flag"

	laravel "go.laravel.com"
	"go.laravel.com/console"

	"github.com/goiridium/iridium-laravel/internal/scaffold"
)

// installCommand is iridium:install. It needs the plugin listed already, so
// an application's first install is go run
// github.com/goiridium/iridium-laravel/cmd/iridium-laravel install; run
// iridium:install --skill after an upgrade to bring the agent skill and guide
// up to date.
type installCommand struct {
	base  string
	force bool
	skill bool
}

func (*installCommand) Name() string { return "iridium:install" }
func (*installCommand) Description() string {
	return "Add Iridium's admin panels: a panel at /admin, the plugin in bootstrap/app.go, and the agent skill and guide"
}

func (c *installCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&c.force, "force", false, "Overwrite the panels, the skill and the guide when they are there")
	flags.BoolVar(&c.skill, "skill", false, "Only write the agent skill and guide again, as this version of the plugin has them")
}

func (c *installCommand) Run(_ context.Context, out *console.Console) error {
	project, err := scaffold.Open(c.base, out.Stdout())
	if err != nil {
		return err
	}
	if c.skill {
		return project.UpdateSkill()
	}
	project.Force = c.force
	return project.Install()
}

// makeResourceCommand is iridium:make-resource.
type makeResourceCommand struct {
	base       string
	force      bool
	noGenerate bool
}

func (*makeResourceCommand) Name() string { return "iridium:make-resource" }
func (*makeResourceCommand) Description() string {
	return "Create an Iridium resource for a model, in the admin panel"
}

func (*makeResourceCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "MODEL", Description: "The model's type in models/, such as Post", Required: true}}
}

func (c *makeResourceCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&c.force, "force", false, "Overwrite the resource's files when they are there")
	flags.BoolVar(&c.noGenerate, "no-generate", false, "Leave go generate, which writes the resource's typed helpers, to you")
}

func (c *makeResourceCommand) Run(_ context.Context, out *console.Console) error {
	project, err := scaffold.Open(c.base, out.Stdout())
	if err != nil {
		return err
	}
	project.Force = c.force
	return project.MakeResource(out.Args[0], !c.noGenerate)
}

// commands are the plugin's commands, run in the application at base.
func commands(base string) []laravel.Command {
	if base == "" {
		base = "."
	}
	return []laravel.Command{&installCommand{base: base}, &makeResourceCommand{base: base}}
}
