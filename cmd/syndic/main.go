package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/boldfield/syndic/internal/sandbox"
)

func main() {
	// The hidden subcommands the sandbox starts from a copy of this binary
	// when a local server is listed (see listLocalServer).
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case sandbox.SupervisorArg:
			os.Exit(sandbox.Supervise(os.Stderr))
		case sandbox.SelfTestHelperArg:
			os.Exit(sandbox.SelfTestHelper(os.Args[2:], os.Stdout))
		}
	}
	subcommand, args, ok := routeArgs(os.Args[1:])
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", os.Args[1])
		os.Exit(2)
	}

	switch subcommand {
	case "tui":
		tuiCmd := flag.NewFlagSet("tui", flag.ContinueOnError)
		tuiCmd.Usage = func() {
			fmt.Fprintf(os.Stderr, "usage: syndic tui [options]\n")
			tuiCmd.PrintDefaults()
		}
		exitCode := cmdTUI(tuiCmd, args)
		os.Exit(exitCode)
	case "probe":
		probeCmd := flag.NewFlagSet("probe", flag.ContinueOnError)
		probeCmd.Usage = func() {
			fmt.Fprintf(os.Stderr, "usage: syndic probe [options]\n")
			probeCmd.PrintDefaults()
		}
		exitCode := cmdProbe(probeCmd, args)
		os.Exit(exitCode)
	case "conversations":
		convCmd := flag.NewFlagSet("conversations", flag.ContinueOnError)
		convCmd.Usage = func() {
			fmt.Fprintf(os.Stderr, "usage: syndic conversations [options]\n")
			convCmd.PrintDefaults()
		}
		exitCode := cmdConversations(convCmd, args)
		os.Exit(exitCode)
	case "workspaces":
		wsCmd := flag.NewFlagSet("workspaces", flag.ContinueOnError)
		wsCmd.Usage = func() {
			fmt.Fprintf(os.Stderr, "usage: syndic workspaces\n")
			wsCmd.PrintDefaults()
		}
		os.Exit(cmdWorkspaces(wsCmd, args))
	case "hide", "unhide":
		hideCmd := flag.NewFlagSet(subcommand, flag.ContinueOnError)
		hideCmd.Usage = func() {
			fmt.Fprintf(os.Stderr, "usage: syndic %s <selector>\n       syndic %s --workspace <dir>\n       syndic %s --no-workspace\n", subcommand, subcommand, subcommand)
			hideCmd.PrintDefaults()
		}
		if subcommand == "hide" {
			os.Exit(cmdHide(hideCmd, args))
		}
		os.Exit(cmdUnhide(hideCmd, args))
	case "run":
		runCmd := flag.NewFlagSet("run", flag.ContinueOnError)
		runCmd.Usage = func() {
			fmt.Fprintf(os.Stderr, "usage: syndic run [options] <prompt>...\n       syndic run [options] -    (the prompt is read from standard input)\n")
			runCmd.PrintDefaults()
		}
		os.Exit(cmdRun(runCmd, args))
	case "reload":
		reloadCmd := flag.NewFlagSet("reload", flag.ContinueOnError)
		reloadCmd.Usage = func() {
			fmt.Fprintf(os.Stderr, "usage: syndic reload [-force] [-wait <duration>]\n")
			reloadCmd.PrintDefaults()
		}
		os.Exit(cmdReload(reloadCmd, args))
	case "mcp":
		os.Exit(cmdMCP(args))
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", subcommand)
		os.Exit(2)
	}
}

// routeArgs picks the subcommand. No arguments, or arguments that start with
// a flag, run the interactive command, which is also named tui. Any other
// first argument that is not a subcommand is unknown.
func routeArgs(args []string) (subcommand string, rest []string, ok bool) {
	if len(args) == 0 {
		return "tui", nil, true
	}
	switch first := args[0]; {
	case first == "tui" || first == "probe" || first == "conversations" || first == "workspaces" || first == "hide" || first == "unhide" || first == "run" || first == "reload" || first == "mcp":
		return first, args[1:], true
	case strings.HasPrefix(first, "-"):
		return "tui", args, true
	}
	return "", nil, false
}
