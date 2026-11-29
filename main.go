package main

import (
	"embed"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/lugvitc/amazingwhats/cmd"
	"github.com/lugvitc/amazingwhats/internal/applog"
)

//go:embed all:frontend/dist
var assets embed.FS

// these variable are set at build time
var (
	version   = "0.0.0"
	commit    string
	date      string
	buildType = "unclassified"
)

func main() {
	// The production Windows build is a GUI-subsystem exe with no console, so
	// its stderr would otherwise be invisible. There are two ways to opt into a
	// log file: an explicit AMAZINGWHATS_LOG_FILE (set by tools/app-run.ps1,
	// which tools/app-with-logs.ps1 launches) always wins, otherwise the persisted
	// "Enable app log file" setting uses applog.DefaultPath(). With neither,
	// file logging stays off and the streams are left alone.
	//
	// applog.AutoLoggingEnabled reads app_settings.json directly: this runs
	// before store.LoadSettings (cmd/run.go / API startup), so initialising the
	// settings store here would double-initialise it. Once a path is resolved,
	// both std streams and the standard log package go to that file;
	// ServiceStartup later builds the slog handler from os.Stderr, so it
	// inherits the same destination. applog.OpenSession truncates the file and
	// writes a UTC session header, so each start gets a fresh log with no lines
	// from earlier runs. If opening the file fails, no caller stream is touched.
	path := os.Getenv("AMAZINGWHATS_LOG_FILE")
	if strings.TrimSpace(path) == "" {
		if applog.AutoLoggingEnabled() {
			path = applog.DefaultPath()
		} else {
			path = ""
		}
	}
	if path != "" {
		if f, err := applog.OpenSession(path); err == nil {
			os.Stdout = f
			os.Stderr = f
			log.SetOutput(f)
			log.Printf("amazingwhats logging to %s", path)
		}
	}
	os.Exit(runMain(os.Args, run))
}

func run(args []string) error {
	return cmd.Execute(args, assets, cmd.BuildArgs{
		Version:   version,
		Commit:    commit,
		Date:      date,
		BuildType: buildType,
	})
}

func runMain(args []string, runFunc func([]string) error) int {
	if err := runFunc(args); err != nil {
		fmt.Printf("%s: %s\n", cmd.AppName, err.Error())
		return 1
	}
	return 0
}
