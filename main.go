package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

type app struct {
	api            apiClient
	store          configStore
	credentials    credentialStore
	stdin          io.Reader
	isTerminal     func() bool
	stdout, stderr io.Writer
	getenv         func(string) string
	now            func() time.Time
	listen         func() (net.Listener, error)
	openBrowser    func(context.Context, string) error
	callbackWait   time.Duration
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	dir, err := os.UserConfigDir()
	if err == nil {
		dir = filepath.Join(dir, "debatecross")
	}
	a := app{
		api: newAPIClient(productionURL), store: configStore{dir: dir},
		credentials: newCredentials(dir, os.Stderr),
		stdin:       os.Stdin, stdout: os.Stdout, stderr: os.Stderr,
		getenv: os.Getenv, now: time.Now, openBrowser: openBrowser,
		listen:       func() (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") },
		callbackWait: 3 * time.Minute,
	}
	code := a.run(ctx, os.Args[1:])
	cancel()
	os.Exit(int(code))
}

func (a app) run(ctx context.Context, args []string) exitCode {
	if len(args) == 0 {
		return a.printHelp()
	}
	command, flags := args[0], args[1:]
	if len(flags) == 1 && (flags[0] == "--help" || flags[0] == "-h") {
		if help, ok := commandHelp[command]; ok {
			fmt.Fprint(a.stdout, help)
			return exitOK
		}
	}
	switch command {
	case "--help", "-h", "help":
		if len(flags) == 0 {
			return a.printHelp()
		}
	case "--version":
		if len(flags) == 0 {
			fmt.Fprintln(a.stdout, "dcx "+version)
			return exitOK
		}
	case "guide":
		return printIfFailed(a, false, a.guide(flags))
	case "ask", "result", "cancel", "balance", "usage", "models", "history":
		return a.runDebateCommand(ctx, command, flags)
	case "login", "logout", "whoami":
		return a.runAccountCommand(ctx, command, flags)
	default:
		name := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, command)
		name = validTokenInText.ReplaceAllString(name, "[伏せ字]")
		fmt.Fprintf(a.stderr, "`dcx %s` というコマンドはありません。`dcx --help` で使い方を表示します。\n", name)
		return exitInput
	}
	return printIfFailed(a, false, commandFailure{exitInput, "使い方は `dcx --help` で確認できます。"})
}

func (a app) runAccountCommand(ctx context.Context, command string, flags []string) exitCode {
	pasteMode := command == "login" && len(flags) == 1 && flags[0] == "--paste"
	jsonMode := command == "whoami" && len(flags) == 1 && flags[0] == "--json"
	if len(flags) != 0 && !pasteMode && !jsonMode {
		return printIfFailed(a, false, commandFailure{exitInput, "コマンドのオプションを確認してください。"})
	}
	if a.store.dir == "" {
		return printIfFailed(a, jsonMode, commandFailure{exitUnexpected, "設定ディレクトリを特定できませんでした。"})
	}

	var err error
	switch command {
	case "login":
		err = a.login(ctx, pasteMode)
	case "logout":
		err = a.logout(ctx)
	case "whoami":
		err = a.whoami(ctx, jsonMode)
	}
	if ctx.Err() == nil {
		info := checkVersion(ctx, a.api, a.store, a.now, a.getenv("DCX_NO_UPDATE_CHECK") == "1")
		info.announce(version, a.stderr)
	}
	return printIfFailed(a, jsonMode, err)
}

func printIfFailed(a app, jsonMode bool, err error) exitCode {
	if err != nil {
		if reported, ok := err.(reportedExit); ok {
			return exitCode(reported)
		}
		return printFailure(a.stdout, a.stderr, jsonMode, err)
	}
	return exitOK
}

func (a app) token() (string, error) {
	token, err := a.credentials.get()
	switch {
	case errors.Is(err, errNoCredential):
		return "", commandFailure{exitLogin, loginRequiredMessage}
	case err != nil || !validToken.MatchString(token):
		return "", errCredential
	default:
		return token, nil
	}
}
