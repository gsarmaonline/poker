// Command poker runs an isolated Docker environment per git worktree.
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/gsarmaonline/poker/internal/env"
)

const usage = `poker: git worktree, for Docker

usage:
  poker init                 write a poker.yaml based on your compose file
  poker up                   start the environment for the current worktree
  poker add <branch> [--db <database>=<shared|fork>]...
                             create a worktree for <branch> and start it
  poker ls                   list environments
  poker rm [--force] <name>  remove an environment (and its worktree, if poker created it)
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "poker:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	m, err := env.New(os.Stdout)
	if err != nil {
		return err
	}
	cmd, rest := args[0], args[1:]
	force := false
	if cmd == "rm" && len(rest) > 0 && rest[0] == "--force" {
		force, rest = true, rest[1:]
	}
	dbModes := map[string]string{}
	if cmd == "add" {
		var pos []string
		for i := 0; i < len(rest); i++ {
			if rest[i] != "--db" {
				pos = append(pos, rest[i])
				continue
			}
			if i+1 == len(rest) {
				return fmt.Errorf("--db needs a value like app=shared")
			}
			i++
			k, v, ok := strings.Cut(rest[i], "=")
			if !ok || k == "" || v == "" {
				return fmt.Errorf("--db %s: want <database>=<shared|fork>", rest[i])
			}
			dbModes[k] = v
		}
		rest = pos
	}
	switch {
	case cmd == "init" && len(rest) == 0:
		return m.Init()
	case cmd == "up" && len(rest) == 0:
		return m.Up()
	case cmd == "ls" && len(rest) == 0:
		return m.List()
	case cmd == "add" && len(rest) == 1:
		return m.Add(rest[0], dbModes)
	case cmd == "rm" && len(rest) == 1:
		return m.Remove(rest[0], force)
	}
	return fmt.Errorf("invalid arguments\n\n%s", usage)
}
