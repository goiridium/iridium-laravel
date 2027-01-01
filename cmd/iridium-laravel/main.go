// Command iridium-laravel adds Iridium's admin panels to a Laravel for Go
// application. Run it in the application's directory, after go get
// github.com/goiridium/iridium-laravel:
//
//	go run github.com/goiridium/iridium-laravel/cmd/iridium-laravel install
//	go run github.com/goiridium/iridium-laravel/cmd/iridium-laravel make-resource Post
//
// Once the plugin is installed, laravel iridium:install and
// laravel iridium:make-resource do the same.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/goiridium/iridium-laravel/internal/scaffold"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	usage := fmt.Errorf("usage: iridium-laravel install [--force | --skill] | make-resource [--force] [--no-generate] MODEL")
	if len(args) == 0 {
		return usage
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	force := flags.Bool("force", false, "overwrite the files when they are there")
	noGenerate := flags.Bool("no-generate", false, "leave go generate to you")
	skill := flags.Bool("skill", false, "only write the agent skill and guide again")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	project, err := scaffold.Open(".", os.Stdout)
	if err != nil {
		return err
	}
	project.Force = *force
	switch {
	case args[0] == "install" && flags.NArg() == 0 && *skill:
		return project.UpdateSkill()
	case args[0] == "install" && flags.NArg() == 0:
		return project.Install()
	case args[0] == "make-resource" && flags.NArg() == 1:
		return project.MakeResource(flags.Arg(0), !*noGenerate)
	}
	return usage
}
