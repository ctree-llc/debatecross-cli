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
	"time"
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

const welcome = `DebateCross CLI — はじめての方へ

1. ターミナルで dcx login を実行します。
2. ブラウザで DebateCross にログインし、「この端末を許可」を選びます。
3. dcx whoami でログイン中のアカウントを確認できます。

別の端末のブラウザを使うときは dcx login --paste を実行してください。
討論を始めるには dcx ask "<お題>" を実行してください。
ログアウトは dcx logout、AI エージェント向けの説明は dcx guide です。
`

func (a app) run(ctx context.Context, args []string) exitCode {
	if len(args) == 0 {
		fmt.Fprint(a.stdout, welcome)
		return exitOK
	}
	command, flags := args[0], args[1:]
	switch command {
	case "--help", "-h":
		if len(flags) == 0 {
			fmt.Fprint(a.stdout, welcome)
			fmt.Fprint(a.stdout, debateHelp)
			return exitOK
		}
	case "--version":
		if len(flags) == 0 {
			fmt.Fprintln(a.stdout, "dcx "+version)
			return exitOK
		}
	case "guide":
		return printIfFailed(a, false, a.guide(flags))
	case "ask", "result", "cancel", "balance", "usage":
		return a.runDebateCommand(ctx, command, flags)
	case "login", "logout", "whoami":
		return a.runAccountCommand(ctx, command, flags)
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
