package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/kfet/zulip-acp/internal/config"
	"github.com/kfet/zulip-acp/internal/reload"
	"github.com/kfet/zulip-acp/internal/sysprompt"
)

// Config subcommands. They exist because an agent that edits the relay
// config needs two things it could not get before (incident
// 2026-11-09): a way to check a file before it reloads the relay, and
// the list of keys, without `strings` on the binary.
const (
	checkConfigCmd  = "check-config"
	configSchemaCmd = "config-schema"
)

// usageText is the top of `zulip-acp -h`. Go's flag package lists only
// flags, so without it the subcommands are not discoverable: a
// `zulip-acp --check` that printed this help verified nothing.
const usageText = `usage: zulip-acp [flags]                 run the relay
       zulip-acp check-config [-config F]  check a config file; exit 1 if invalid (run before every reload)
       zulip-acp config-schema [prefix]    print every config key with its type and doc
       zulip-acp status | update [...]     show / update installed relays on this host
       zulip-acp import-states [...] F     stage a topic state import

flags:
`

// usage writes the top-level help.
func usage(w io.Writer, fs *flag.FlagSet) {
	io.WriteString(w, usageText)
	fs.SetOutput(w)
	fs.PrintDefaults()
}

// runCheckConfig is `zulip-acp check-config [-config F]`. It runs
// config.CheckFile, the same validation a start and a reload use.
func runCheckConfig(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(checkConfigCmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", config.DefaultConfigPath(), "config file to check")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "usage: zulip-acp %s [-config F]\n", checkConfigCmd)
		return 2
	}
	if err := checkFile(*path, getenv); err != nil {
		fmt.Fprintf(stderr, invalidPrefix+"%s: %v\nDo not reload: fix the file and check again.\n", *path, err)
		return 1
	}
	fmt.Fprintf(stdout, "OK %s\n(The server-side checks — login, channel names, the delete bot's login — run at start.)\n", *path)
	return 0
}

// runConfigSchema is `zulip-acp config-schema [prefix]`.
func runConfigSchema(args []string, stdout, stderr io.Writer) int {
	if len(args) > 1 {
		fmt.Fprintf(stderr, "usage: zulip-acp %s [key-prefix]\n", configSchemaCmd)
		return 2
	}
	prefix := ""
	if len(args) == 1 {
		prefix = strings.TrimSpace(args[0])
	}
	if config.WriteSchema(stdout, prefix) == 0 {
		fmt.Fprintf(stderr, "no config key starts with %q\n", prefix)
		return 1
	}
	return 0
}

// checkFile is config.CheckFile plus the system_prompt_file template.
// It is not part of the start check: at start a bad prompt file is
// logged and the built-in prompt is used, so it never stops a relay.
func checkFile(path string, getenv func(string) string) error {
	c, err := config.CheckFile(path, getenv)
	if err != nil {
		return err
	}
	if _, err := sysprompt.Load(promptFile(path, c.SystemPromptFile)); err != nil {
		return fmt.Errorf("system_prompt_file: %w", err)
	}
	return nil
}

// gatedReload returns a reload that first checks the config file at
// path and refuses an invalid one, so the relay keeps running on the
// config it has instead of re-execing into a crash. With no config
// file there is nothing to check.
func gatedReload(path string, getenv func(string) string, recycle func() error) func() error {
	return func() error {
		if err := checkForReload(path, getenv); err != nil {
			return err
		}
		return recycle()
	}
}

// invalidPrefix starts the check-config report of an invalid file.
// checkOnDisk recognises that report by it.
const invalidPrefix = "INVALID "

// diskCheckTimeout bounds the check-config run of the reload gate.
const diskCheckTimeout = 10 * time.Second

// selfPath is a seam: in a test, reload.SelfPath is the test binary.
var selfPath = reload.SelfPath

// checkForReload is the reload gate. Its error is the text the caller
// shows the user.
//
// The binary on disk makes the decision, because the reload execs that
// one. After an update it can know keys that this image does not know,
// and the reverse after a downgrade.
func checkForReload(path string, getenv func(string) string) error {
	if path == "" {
		return nil
	}
	ran, err := checkOnDisk(path)
	if !ran {
		err = checkFile(path, getenv)
	}
	if err != nil {
		return fmt.Errorf("reload refused: config %s is invalid: %v. The relay keeps running on its current config. Fix the file, run `zulip-acp check-config -config %s`, then reload again", path, err, path)
	}
	return nil
}

// checkOnDisk runs `check-config` of the binary on disk. ran is false
// when that gave no verdict: no binary, a timeout, or another failure.
func checkOnDisk(path string) (ran bool, invalid error) {
	bin, err := selfPath()
	if err != nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), diskCheckTimeout)
	defer cancel()
	var stderr strings.Builder
	cmd := exec.CommandContext(ctx, bin, checkConfigCmd, "-config", path)
	cmd.Stderr = &stderr
	if cmd.Run() == nil {
		return true, nil
	}
	// "INVALID <path>: <reason>\nDo not reload: ..."
	report, ok := strings.CutPrefix(stderr.String(), invalidPrefix+path+": ")
	if !ok {
		return false, nil
	}
	report, _, _ = strings.Cut(report, "\nDo not reload")
	return true, errors.New(report)
}

// fallbackNotice is the text of a start on the last good config.
func fallbackNotice(path string, why error) string {
	return fmt.Sprintf("⚠️ zulip-acp started on the LAST GOOD copy of its config (%s), because %s is invalid: %v\n"+
		"Fix the file, check it with `zulip-acp check-config -config %s`, then reload. Until then, edits to the file have no effect.",
		config.LastGoodPath(path), path, why, path)
}

// reportFallback makes a start on the last good config loud: it logs
// the notice and sends it as a DM to the update owners, if any.
func reportFallback(ctx context.Context, send func(context.Context, []int64, string) (int64, error), owners []int64, notice string, logf func(string, ...any)) {
	logf("config: ERROR %s", notice)
	dmOwners(ctx, send, owners, notice, logf)
}

// dmOwners sends notice as a DM to the update owners, if any. A send
// that fails is logged: the log line is the alert of last resort.
func dmOwners(ctx context.Context, send func(context.Context, []int64, string) (int64, error), owners []int64, notice string, logf func(string, ...any)) {
	if len(owners) == 0 {
		return
	}
	if _, err := send(ctx, owners, notice); err != nil {
		logf("config: cannot DM the owners about the config problem: %v", err)
	}
}

// degradedLines renders each degraded entry as one line.
func degradedLines(d []config.Degraded) []string {
	out := make([]string, 0, len(d))
	for _, x := range d {
		out = append(out, x.String())
	}
	return out
}

// logDegraded logs one loud line per degraded entry.
func logDegraded(d []config.Degraded, logf func(string, ...any)) {
	for _, l := range degradedLines(d) {
		logf("config: DEGRADED %s", l)
	}
}

// degradedNotice is the owner DM of a start with entries turned off.
func degradedNotice(path string, d []config.Degraded) string {
	var b strings.Builder
	fmt.Fprintf(&b, "⚠️ zulip-acp started DEGRADED: %d entries of %s are OFF, most often because they name a channel that Zulip does not have (renamed or deleted). Everything else works.\n", len(d), path)
	for _, l := range degradedLines(d) {
		fmt.Fprintf(&b, "- %s\n", l)
	}
	fmt.Fprintf(&b, "Fix the names in %s and reload (`check-config` checks only the file, not the channel names on the server). `!status` lists this until then.", path)
	return b.String()
}

// servesSomething is the one fatal outcome of missing channels: a
// relay with no channel left to serve and DMs off does nothing at all,
// and running it would only hide that.
func servesSomething(explicit map[int64]string, follow, dms bool, d []config.Degraded) error {
	if len(explicit) > 0 || follow || dms {
		return nil
	}
	lines := degradedLines(d)
	return fmt.Errorf("nothing to serve: no configured channel is visible to the bot, and \"dms\" is off. Fix \"channels\" or set \"dms\": true.\n  %s", strings.Join(lines, "\n  "))
}

// readyToApply is the auto-update idle gate. An invalid config file
// holds the apply back, as a running turn does: the apply's reload
// would be refused, and acp-kit/autoupdate treats a failed reload as a
// bad release (it restores .prev and blocks the version). The cause is
// logged each time it holds an apply.
func readyToApply(path string, getenv func(string) string, idle func() bool, logf func(string, ...any)) func() bool {
	return func() bool {
		if !idle() {
			return false
		}
		if err := checkForReload(path, getenv); err != nil {
			logf("autoupdate: apply held: %v", err)
			return false
		}
		return true
	}
}
