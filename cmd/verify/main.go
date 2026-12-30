// Command verify runs the bot's production image against a fake world and
// checks what members of a Discord server would see. It needs Docker, and no
// token, no person and no internet.
//
//	go run ./cmd/verify all
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

const usage = `usage: go run ./cmd/verify <command> [-run name] [arguments]

  all [-image ref]        launch, run every journey, clean up; exit 1 on a failure
  launch [-image ref]     build the image from the working tree and start it with an empty database
  doctor                  check that the run is ours, healthy, the right build, and sealed off
  slash <discord-user-id> <command> [option=value ...]
                          use a slash command and print what that member sees;
                          quote a subcommand, as in "channels show"
  digest                  make the scheduled digest fire once and print what was posted, and where
  links                   print the account links in Postgres
  messages                print everything the bot said in the server
  delete-channel <name>   delete a channel of the server, such as stats
  fault <name> on|off     gateway, database or lost-reply
  logs                    save and print the bot's log
  cleanup                 remove everything this run started; keep the evidence

-run names the run (default "local"). State and evidence go to .verify/<run>/.
-image tests an image that is already in Docker instead of building one.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:], os.Stdout)
	if errors.Is(err, errUsage) {
		fmt.Fprintf(os.Stderr, "%v\n\n%s", err, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify:", err)
		os.Exit(1)
	}
}

var errUsage = errors.New("bad usage")

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: no command", errUsage)
	}
	command := args[0]
	if command == "world" { // the fake side, inside its container
		return serveWorld(ctx)
	}

	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	runName := fs.String("run", "local", "")
	image := fs.String("image", "", "")
	rest, err := parseMixed(fs, args[1:])
	if err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if *image != "" && command != "all" && command != "launch" {
		return fmt.Errorf("%w: -image is for all and launch", errUsage)
	}
	s, err := newStack(ctx, *runName)
	if err != nil {
		return err
	}

	want := func(n int, what string) error {
		if len(rest) != n {
			return fmt.Errorf("%w: %s takes %s", errUsage, command, what)
		}
		return nil
	}
	switch command {
	case "slash":
		if len(rest) < 2 {
			return fmt.Errorf("%w: slash takes a Discord user ID, a command, and its options", errUsage)
		}
		return s.slashCommand(ctx, out, rest[0], strings.TrimPrefix(rest[1], "/"), rest[2:])
	case "delete-channel":
		if err := want(1, "a channel name"); err != nil {
			return err
		}
		return s.deleteChannelCommand(ctx, out, rest[0])
	case "fault":
		if err := want(2, "a fault name and on or off"); err != nil {
			return err
		}
		if rest[1] != "on" && rest[1] != "off" {
			return fmt.Errorf("%w: a fault is on or off, not %q", errUsage, rest[1])
		}
		return s.faultCommand(ctx, out, rest[0], rest[1] == "on")
	}

	simple := map[string]func(context.Context, io.Writer) error{
		"all":      func(ctx context.Context, out io.Writer) error { return runAll(ctx, out, s, *image) },
		"launch":   func(ctx context.Context, out io.Writer) error { return s.launchCommand(ctx, out, *image) },
		"doctor":   s.doctorCommand,
		"digest":   s.digestCommand,
		"links":    s.linksCommand,
		"messages": s.messagesCommand,
		"logs":     s.logsCommand,
		"cleanup":  s.cleanupCommand,
	}[command]
	if simple == nil {
		return fmt.Errorf("%w: unknown command %q", errUsage, command)
	}
	if err := want(0, "no arguments"); err != nil {
		return err
	}
	return simple(ctx, out)
}

// parseMixed parses flags wherever they stand among the arguments.
func parseMixed(fs *flag.FlagSet, args []string) (positional []string, err error) {
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}
