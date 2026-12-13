// This program turns a streamer's polling or images on or off
package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	"github.com/bcmk/siren/v8/internal/adminconfig"
	"github.com/bcmk/siren/v8/internal/checkers"
	"github.com/bcmk/siren/v8/internal/db"
	"github.com/bcmk/siren/v8/lib/cmdlib"
)

var cfgPath = pflag.String("config", "", "path to admin.json (overrides the default search)")

func main() {
	os.Exit(run())
}

// run makes a change or lists the streamers with poll on or images off, and returns the exit status
func run() int {
	pflag.Usage = usage
	// A nickname may begin with a dash
	pflag.CommandLine.SetInterspersed(false)
	pflag.Parse()
	if n := pflag.NArg(); n != 1 && n != 4 {
		usage()
		return 2
	}
	site := pflag.Arg(0)
	cfg, err := adminconfig.Read(*cfgPath)
	if err != nil {
		return fail(err)
	}
	bot, err := cfg.Bot(site)
	if err != nil {
		return fail(err)
	}
	var apply change
	if pflag.NArg() == 4 {
		if apply, err = parseChange(site, pflag.Arg(1), pflag.Arg(2), pflag.Arg(3)); err != nil {
			return fail(err)
		}
	}
	d := db.NewDatabase(bot.DSN, false, 0)
	d.SetRole(bot.Role)
	if apply == nil {
		printList("poll on", d.StreamersToPoll())
		printList("images off", d.StreamersWithImagesOff())
		return 0
	}
	if !apply(&d) {
		return fail(errors.New("no such streamer"))
	}
	fmt.Println("OK")
	return 0
}

func usage() {
	fmt.Fprintf(
		os.Stderr,
		"usage: %s [options] <site> poll <nickname> <on|off>\n"+
			"       %s [options] <site> images <nickname> <on|off>\n"+
			"       %s [options] <site>\n\n"+
			"The first form turns polling on or off for a streamer the online list leaves out.\n"+
			"The second turns a streamer's images on or off.\n"+
			"The third lists the streamers with poll on or images off.\n\n"+
			"It reads the database and role of the bot <site> from admin.json in\n"+
			"%s.\n"+
			"Override the path with --config.\n\n",
		os.Args[0],
		os.Args[0],
		os.Args[0],
		strings.Join(cmdlib.ConfigDirs(), " or "),
	)
	pflag.PrintDefaults()
}

func fail(err error) int {
	fmt.Fprintf(os.Stderr, "%v\n", err)
	return 1
}

type database interface {
	SetHideImages(nickname string, hide bool) bool
	SetPoll(nickname string, on bool) bool
}

// change sets one of a streamer's flags; false means no such streamer
type change func(d database) bool

// parseChange reads the change that the arguments ask for
func parseChange(site, command, nickname, value string) (change, error) {
	checker, err := checkers.New(site)
	if err != nil {
		return nil, err
	}
	nickname = checker.NicknamePreprocessing(nickname)
	if !checker.NicknameRegexp().MatchString(nickname) {
		return nil, errors.New("invalid nickname")
	}
	if value != "on" && value != "off" {
		return nil, errors.New("the last argument must be on or off")
	}
	on := value == "on"
	switch command {
	case "poll":
		caps := checker.Capabilities()
		if caps.UsesFixedListOnline() || !caps.SupportsQueryReliableStatuses {
			return nil, errors.New("checker does not support per-streamer polling")
		}
		return func(d database) bool { return d.SetPoll(nickname, on) }, nil
	case "images":
		return func(d database) bool { return d.SetHideImages(nickname, !on) }, nil
	}
	return nil, fmt.Errorf("unknown command %q", command)
}

func printList(title string, nicknames []string) {
	slices.Sort(nicknames)
	fmt.Printf("%s: %s\n", title, strings.Join(nicknames, " "))
}
