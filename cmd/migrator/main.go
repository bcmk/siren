// This program migrates a bot's database to the latest version
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/pflag"

	"github.com/bcmk/siren/v7/internal/adminconfig"
	"github.com/bcmk/siren/v7/internal/db"
	"github.com/bcmk/siren/v7/lib/cmdlib"
)

func main() {
	prebuild := pflag.Bool("prebuild", false, "apply the next prebuild migrations instead, with the bot running")
	cfgPath := pflag.String("config", "", "path to admin.json (overrides the default search)")
	botCfgPath := pflag.String("bot-config", "", "read the database from this bot config instead of admin.json")
	workMem := pflag.String("work-mem", "", "sort and index-build memory for a prebuild migration, e.g. 128MB")
	sets := pflag.StringArray(
		"set",
		nil,
		"a session setting for a prebuild migration as name=value, e.g. vacuum_cost_delay=0; repeatable")
	pflag.Usage = func() {
		fmt.Fprintf(
			os.Stderr,
			"usage: %s [options] <bot>\n"+
				"       %s [options] --bot-config <path>\n\n"+
				"The first form reads the bot's database and owning role from admin.json in\n"+
				"%s.\n"+
				"Override the path with --config.\n"+
				"The second reads the database from a bot config and needs no role.\n\n",
			os.Args[0],
			os.Args[0],
			strings.Join(cmdlib.ConfigDirs(), " or "),
		)
		pflag.PrintDefaults()
	}
	pflag.Parse()

	var database db.Database
	if *botCfgPath != "" {
		if pflag.NArg() != 0 || *cfgPath != "" {
			fmt.Fprintln(os.Stderr, "--bot-config takes neither <bot> nor --config")
			pflag.Usage()
			os.Exit(2)
		}
		// The bot's own login owns its tables, so it needs no role.
		dsn, err := readBotDSN(*botCfgPath)
		cmdlib.CheckErr(err)
		database = db.NewDatabase(dsn, false, 0)
	} else {
		if pflag.NArg() != 1 {
			pflag.Usage()
			os.Exit(2)
		}
		cfg, err := adminconfig.Read(*cfgPath)
		cmdlib.CheckErr(err)
		bot, err := cfg.Bot(pflag.Arg(0))
		cmdlib.CheckErr(err)
		if *workMem == "" {
			*workMem = cfg.WorkMem
		}
		// The flags come last, so they win over the config
		*sets = append(cfg.Settings, *sets...)
		database = db.NewDatabase(bot.DSN, false, 0)
		database.SetRole(bot.Role)
	}

	if !*prebuild {
		database.ApplyMigrations()
		return
	}
	database.Throttle()
	if *workMem != "" {
		database.SetWorkMem(*workMem)
	}
	for _, s := range *sets {
		name, value, ok := strings.Cut(s, "=")
		if !ok || name == "" {
			cmdlib.CheckErr(fmt.Errorf("a setting is name=value, not %q", s))
		}
		database.SetSetting(name, value)
		cmdlib.Linf("prebuild setting: %s = %s", name, value)
	}
	database.ApplyNextPrebuildMigrations()
}
