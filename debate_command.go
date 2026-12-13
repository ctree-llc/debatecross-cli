package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/term"
)

const (
	defaultWait = 20 * time.Minute
	debateHelp  = `dcx ask [オプション] "<お題>"
  --estimate                    無料の見積もり
  --models ID,ID --synthesizer ID
  --mode converge|hybrid|diverge
  --yes --max-cost <円>          非対話での開始に必要
  --output final|summary|full --json
  --wait <時間>                 例 30s、20m（既定 20m）
  --no-wait                     開始後に討論 ID を返す
  --file <テキスト>              ファイルからお題を読む

dcx result <討論 ID> [--wait] [--output final|summary|full] [--json]
dcx cancel <討論 ID> [--json]
dcx balance [--json]
dcx usage <討論 ID>|--last [--json]
  台帳の現在の請求額を表示します。金額は後から変わることがあります。

Windows PowerShell 5.1 で日本語のお題を渡すときは、対話入力、
UTF-8 のファイル（--file）、または UTF-8 の標準入力を使えます。
`
)

var debateIDPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type debateOptions struct {
	json, help, yes, estimate, noWait, waitForResult, last, fromStart bool
	file, output, mode, modelList, synthesizer, maxCostText           string
	wait                                                              time.Duration
	maxCost                                                           *json.Number
}

func parseDebateOptions(command string, args []string) (debateOptions, []string, error) {
	var opts debateOptions
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&opts.json, "json", false, "")
	flags.BoolVar(&opts.help, "help", false, "")
	flags.BoolVar(&opts.help, "h", false, "")
	if command == "ask" || command == "result" {
		flags.StringVar(&opts.output, "output", "final", "")
	}
	opts.wait = defaultWait
	switch command {
	case "ask":
		flags.BoolVar(&opts.yes, "yes", false, "")
		flags.BoolVar(&opts.estimate, "estimate", false, "")
		flags.BoolVar(&opts.noWait, "no-wait", false, "")
		flags.DurationVar(&opts.wait, "wait", defaultWait, "")
		flags.StringVar(&opts.file, "file", "", "")
		flags.StringVar(&opts.mode, "mode", string(APIModeConverge), "")
		flags.StringVar(&opts.modelList, "models", "", "")
		flags.StringVar(&opts.synthesizer, "synthesizer", "", "")
		flags.StringVar(&opts.maxCostText, "max-cost", "", "")
	case "result":
		flags.BoolVar(&opts.waitForResult, "wait", false, "")
	case "usage":
		flags.BoolVar(&opts.last, "last", false, "")
	}
	positional, err := parseInterspersed(flags, args)
	if err != nil {
		return opts, nil, err
	}
	if opts.wait <= 0 || (opts.output != "" && opts.output != "final" && opts.output != "summary" && opts.output != "full") {
		return opts, nil, commandFailure{exitInput, "--wait と --output の指定を確認してください。"}
	}
	var invalid string
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "file", "models", "synthesizer", "max-cost", "output":
			if strings.TrimSpace(f.Value.String()) == "" {
				invalid = f.Name
			}
		}
	})
	if invalid != "" {
		return opts, nil, commandFailure{exitInput, "--" + invalid + " に値を指定してください。"}
	}
	if opts.maxCostText != "" {
		var value json.Number
		amount, parseErr := strconv.ParseFloat(opts.maxCostText, 64)
		if parseErr != nil || amount < apiMinMaxCostJPY || json.Unmarshal([]byte(opts.maxCostText), &value) != nil || value == "" {
			return opts, nil, commandFailure{exitInput, fmt.Sprintf("--max-cost は %g 円以上の数で指定してください。", apiMinMaxCostJPY)}
		}
		opts.maxCost = &value
	}
	return opts, positional, nil
}

// flag.FlagSet normally stops at the first positional argument.
func parseInterspersed(flags *flag.FlagSet, args []string) (positional []string, err error) {
	var options []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}
		options = append(options, arg)
		name, _, inline := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		f := flags.Lookup(name)
		if f == nil {
			continue
		}
		_, isBool := f.Value.(interface{ IsBoolFlag() bool })
		if !inline && !isBool {
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
				return nil, commandFailure{exitInput, "コマンドのオプションに値を指定してください。"}
			}
			i++
			options = append(options, args[i])
		}
	}
	if flags.Parse(options) != nil {
		return nil, commandFailure{exitInput, "コマンドのオプションを確認してください。"}
	}
	return positional, nil
}

func (a app) runDebateCommand(ctx context.Context, command string, args []string) exitCode {
	opts, positional, err := parseDebateOptions(command, args)
	if err != nil {
		return printIfFailed(a, opts.json, err)
	}
	if opts.help {
		fmt.Fprint(a.stdout, debateHelp)
		return exitOK
	}
	if a.store.dir == "" {
		return printIfFailed(a, opts.json, commandFailure{exitUnexpected, "設定ディレクトリを特定できませんでした。"})
	}
	err = a.debateCommand(ctx, command, opts, positional)
	if ctx.Err() == nil {
		checkVersion(ctx, a.api, a.store, a.now, a.getenv("DCX_NO_UPDATE_CHECK") == "1").announce(version, a.stderr)
	}
	return printIfFailed(a, opts.json, err)
}

func (a app) debateCommand(ctx context.Context, command string, opts debateOptions, args []string) error {
	if command == "ask" {
		return a.ask(ctx, opts, args)
	}
	var id string
	switch {
	case command == "balance" && len(args) == 0:
	case command == "usage" && opts.last && len(args) == 0:
		config, err := a.store.load()
		if err != nil || config.LastDebateID == "" {
			return commandFailure{exitInput, "この端末で最後に始めた討論の ID がありません。討論 ID を指定してください。"}
		}
		id = config.LastDebateID
	case command != "balance" && !opts.last && len(args) == 1:
		id = args[0]
	default:
		return commandFailure{exitInput, "コマンドの引数を確認してください。"}
	}
	if command != "balance" && !debateIDPattern.MatchString(id) {
		return commandFailure{exitUnexpected, wrongDebateMessage}
	}
	token, err := a.token()
	if err != nil {
		return err
	}
	defer a.noticeKeyExpiry(ctx, token)
	switch command {
	case "result":
		return a.result(ctx, token, id, opts, 0, a.isInteractive(), bufio.NewReader(a.stdin))
	case "cancel":
		reply, err := a.cancelDebate(ctx, token, id)
		if err != nil {
			return err
		}
		if opts.json {
			return json.NewEncoder(a.stdout).Encode(struct {
				ID               string           `json:"id"`
				Status           *APIDebateStatus `json:"status"`
				CancelRequested  bool             `json:"cancel_requested"`
				PollAfterSeconds *int             `json:"poll_after_seconds"`
			}{*reply.ID, reply.Status, *reply.CancelRequested, reply.PollAfterSeconds})
		}
		fmt.Fprintf(a.stdout, "キャンセルの依頼を受け付けました。`dcx result %s` で状態を確認できます。\n", id)
	case "balance":
		return a.balance(ctx, token, opts.json)
	case "usage":
		return a.usage(ctx, token, id, opts.json)
	}
	return nil
}

func (a app) isInteractive() bool {
	if a.isTerminal != nil {
		return a.isTerminal()
	}
	file, ok := a.stdin.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

func (a app) noticeKeyExpiry(ctx context.Context, token string) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if ctx.Err() == nil {
		if me, err := a.readAccount(ctx, token); err == nil {
			keyExpiryNotice(a.now(), me.Key.ExpiresAt).write(a.stderr)
		}
	}
}

func (a app) ask(ctx context.Context, opts debateOptions, args []string) error {
	tty := a.isInteractive()
	interactiveStart := tty && !opts.yes
	if !opts.estimate && !interactiveStart && (!opts.yes || opts.maxCost == nil) {
		return commandFailure{exitConfirmation, "非対話で討論を始めるには --yes と --max-cost の両方を指定してください。"}
	}
	in := bufio.NewReader(a.stdin)
	prompt, err := a.readPrompt(ctx, in, tty, opts.file, args)
	if err != nil {
		return err
	}
	mode := opts.mode
	switch APIMode(mode) {
	case APIModeConverge, APIModeHybrid, APIModeDiverge:
	default:
		return commandFailure{exitInput, "--mode は converge、hybrid、diverge のいずれかを指定してください。"}
	}
	var models []string
	if opts.modelList != "" {
		models = strings.Split(opts.modelList, ",")
		for i := range models {
			models[i] = strings.TrimSpace(models[i])
			if models[i] == "" {
				return commandFailure{exitInput, "--models はモデル ID をカンマ区切りで指定してください。"}
			}
		}
	}
	token, err := a.token()
	if err != nil {
		return err
	}
	defer a.noticeKeyExpiry(ctx, token)
	models, synth, err := a.resolveModels(ctx, token, models, strings.TrimSpace(opts.synthesizer))
	if err != nil {
		return err
	}
	if opts.estimate {
		return a.estimate(ctx, token, APICreateEstimate{
			Prompt: prompt, Models: models, Synthesizer: synth, Mode: &mode,
		}, opts.json)
	}
	info := checkVersion(ctx, a.api, a.store, a.now, a.getenv("DCX_NO_UPDATE_CHECK") == "1")
	if err := info.requireSupported(version); err != nil {
		return err
	}
	if interactiveStart && !a.confirm(ctx, in, "討論を始めます（料金がかかります。見積もりは `dcx ask --estimate` で確かめられます）。開始しますか？ [y/N] ") {
		return commandFailure{exitConfirmation, "討論の開始を見送りました。"}
	}
	if ctx.Err() != nil {
		return commandFailure{exitConfirmation, "討論の開始を見送りました。"}
	}
	reply, err := a.submitDebate(ctx, token, APICreateDebate{
		Prompt: prompt, Models: models, Synthesizer: synth, Mode: &mode, MaxCostJPY: opts.maxCost,
	})
	if err != nil {
		var failure debateFailure
		if errors.As(err, &failure) && failure.id != "" {
			a.rememberDebate(failure.id)
		}
		return a.debateAPIError(err)
	}
	a.rememberDebate(reply.ID)
	if opts.noWait {
		if !validDebateStatus(reply.Status) {
			return detachedDebate(reply.ID)
		}
		return a.showAccepted(reply, opts.json)
	}
	fmt.Fprintf(a.stderr, "討論を受け付けました（ID: %s）。\n", reply.ID)
	opts.waitForResult = true
	opts.fromStart = true
	delay := time.Duration(0)
	if activeDebate(reply.Status) {
		delay = pollDelay(reply.PollAfterSeconds, 30)
	}
	return a.result(ctx, token, reply.ID, opts, delay, interactiveStart, in)
}

func (a app) rememberDebate(id string) {
	if err := a.store.save(config{LastDebateID: id}); err != nil {
		fmt.Fprintf(a.stderr, "最後の討論 ID を保存できませんでした。討論 ID は %s です。\n", id)
	}
}

func (a app) resolveModels(ctx context.Context, token string, models []string, synth string) ([]string, string, error) {
	if len(models) > 0 && synth != "" {
		return models, synth, nil
	}
	var reply APIModels
	if err := a.api.json(ctx, http.MethodGet, "/api/v1/models", token, nil, &reply); err != nil {
		return nil, "", a.debateAPIError(err)
	}
	if reply.Defaults == nil {
		return nil, "", errResponse
	}
	if len(models) == 0 {
		models = reply.Defaults.Models
	}
	if synth == "" && reply.Defaults.Synthesizer != nil {
		synth = *reply.Defaults.Synthesizer
	}
	if len(models) == 0 || synth == "" {
		return nil, "", commandFailure{exitInput, "既定のモデルを選べませんでした。--models と --synthesizer にモデル ID を指定してください。"}
	}
	return models, synth, nil
}

func readLine(ctx context.Context, in *bufio.Reader) (string, error) {
	type lineResult struct {
		value string
		err   error
	}
	line := make(chan lineResult, 1)
	go func() {
		value, err := in.ReadString('\n')
		line <- lineResult{value, err}
	}()
	select {
	case result := <-line:
		return result.value, result.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (a app) confirm(ctx context.Context, in *bufio.Reader, message string) bool {
	fmt.Fprint(a.stderr, message)
	answer, _ := readLine(ctx, in)
	return ctx.Err() == nil && strings.EqualFold(strings.TrimSpace(answer), "y")
}

func (a app) readPrompt(ctx context.Context, in *bufio.Reader, tty bool, filename string, args []string) (string, error) {
	var prompt string
	switch {
	case len(args) == 1 && filename == "":
		prompt = args[0]
	case len(args) > 0:
		return "", commandFailure{exitInput, "お題を引数または --file で 1 つ指定してください。"}
	case filename != "":
		file, err := os.Open(filename)
		if err != nil {
			return "", commandFailure{exitInput, "お題のファイルを開けませんでした。"}
		}
		defer file.Close()
		return checkedPrompt(file)
	case tty:
		fmt.Fprint(a.stderr, "お題を入力してください。 ")
		line, err := readLine(ctx, in)
		if err != nil && !errors.Is(err, io.EOF) {
			return "", commandFailure{exitInput, "お題を読み取れませんでした。"}
		}
		prompt = line
	default:
		return checkedPrompt(in)
	}
	return checkedPrompt(strings.NewReader(prompt))
}

func checkedPrompt(in io.Reader) (string, error) {
	const byteLimit = apiMaxPromptChars*utf8.UTFMax + len("\xEF\xBB\xBF")
	raw, err := io.ReadAll(io.LimitReader(in, int64(byteLimit)+1))
	if err != nil {
		return "", commandFailure{exitInput, "お題を読み取れませんでした。"}
	}
	if len(raw) > byteLimit {
		return "", promptTooLong()
	}
	if !utf8.Valid(raw) {
		return "", commandFailure{exitInput, "お題は UTF-8 で入力してください。"}
	}
	prompt := strings.TrimSpace(strings.TrimPrefix(string(raw), "\uFEFF"))
	if prompt == "" {
		return "", commandFailure{exitInput, "お題を入力してください。"}
	}
	// The API measures JavaScript string length (UTF-16 code units).
	if len(utf16.Encode([]rune(prompt))) > apiMaxPromptChars {
		return "", promptTooLong()
	}
	return prompt, nil
}

func promptTooLong() error {
	return commandFailure{exitInput, fmt.Sprintf("お題は %d 文字以内で入力してください。", apiMaxPromptChars)}
}
