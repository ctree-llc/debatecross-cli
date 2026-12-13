package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
)

type exitCode int

const (
	exitOK           exitCode = 0
	exitUnexpected   exitCode = 1
	exitInput        exitCode = 2
	exitLogin        exitCode = 3
	exitBalance      exitCode = 4
	exitConfirmation exitCode = 5
	exitRateLimit    exitCode = 6
	exitDebateFailed exitCode = 7
	exitCancelled    exitCode = 8
	exitUnknown      exitCode = 9
	exitUnavailable  exitCode = 10
	exitUpgrade      exitCode = 11
)

const (
	loginRequiredMessage = "この端末で `dcx login` を実行してください。"
	unexpectedMessage    = "予期しないエラーが発生しました。"
	upgradeMessage       = "新しい版の dcx が必要です。更新してからもう一度お試しください。"
)

type commandFailure struct {
	code    exitCode
	message string
}

func (e commandFailure) Error() string { return e.message }

func (e *apiFailure) codeForCLI() exitCode {
	switch {
	case e.status == http.StatusUnauthorized:
		return exitLogin
	case e.status == http.StatusTooManyRequests:
		return exitRateLimit
	case e.status == http.StatusBadRequest && e.code == "CLI_UPGRADE_REQUIRED":
		return exitUpgrade
	case e.code == "START_FAILED" && e.status == http.StatusConflict:
		return exitDebateFailed
	case e.code == "BUDGET_EXCEEDED" || e.code == "CLI_PER_RUN_CAP":
		return exitConfirmation
	case e.status == http.StatusPaymentRequired || e.code == "CLI_MONTHLY_CAP" || e.code == "CLI_NOT_ELIGIBLE":
		return exitBalance
	case e.status == http.StatusBadRequest:
		return exitInput
	case e.status == http.StatusServiceUnavailable:
		return exitUnavailable
	default:
		return exitUnexpected
	}
}

func (e *apiFailure) Error() string {
	if strings.ContainsFunc(e.message, func(r rune) bool { return r > unicode.MaxASCII }) {
		return displayText(e.message)
	}
	switch e.codeForCLI() {
	case exitInput:
		return "入力を確認してください。"
	case exitLogin:
		return loginRequiredMessage
	case exitBalance:
		return "残高・上限・CLI の利用条件をご確認ください。"
	case exitConfirmation:
		return "予算と確認の指定をご確認ください。"
	case exitRateLimit:
		return "利用が制限されています。時間をおいてお試しください。"
	case exitDebateFailed:
		return "討論の開始に失敗しました。請求はありません。"
	case exitUnavailable:
		return "現在、サービスを一時的に利用できません。"
	case exitUpgrade:
		return upgradeMessage
	default:
		return unexpectedMessage
	}
}

func redact(message string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[伏せ字]")
		}
	}
	return message
}

func displayText(message string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, message)
}

func printFailure(stdout, stderr io.Writer, jsonMode bool, err error) exitCode {
	code, message, retry := exitUnexpected, unexpectedMessage, 0
	var apiErr *apiFailure
	var cliErr commandFailure
	var debateErr debateFailure
	var id, historyURL, outcome string
	switch {
	case errors.As(err, &apiErr):
		code, message, retry = apiErr.codeForCLI(), apiErr.Error(), apiErr.retryAfterSeconds
	case errors.As(err, &debateErr):
		code, message, id, historyURL = debateErr.code, debateErr.Error(), debateErr.id, debateErr.historyURL
		if historyURL != "" {
			outcome = "unknown"
		}
	case errors.As(err, &cliErr):
		code, message = cliErr.code, cliErr.Error()
	case errors.Is(err, errNetwork), errors.Is(err, errResponse), errors.Is(err, errCredential):
		message = err.Error()
	}

	if jsonMode {
		_ = json.NewEncoder(stdout).Encode(struct {
			Message           string `json:"message"`
			RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
			ID                string `json:"id,omitempty"`
			Outcome           string `json:"outcome,omitempty"`
			HistoryURL        string `json:"history_url,omitempty"`
		}{Message: message, RetryAfterSeconds: retry, ID: id, Outcome: outcome, HistoryURL: historyURL})
	}
	if !jsonMode || id != "" {
		fmt.Fprintln(stderr, message)
	}
	return code
}

type expiryNotice struct {
	Days *int `json:"key_expires_in_days,omitempty"`
}

func keyExpiryNotice(now, expiry time.Time) expiryNotice {
	const day = 24 * time.Hour
	left := expiry.Sub(now)
	if left <= 0 || left > 10*day {
		return expiryNotice{}
	}
	days := int((left-1)/day + 1)
	return expiryNotice{Days: &days}
}

func (n expiryNotice) write(stderr io.Writer) {
	if n.Days != nil {
		fmt.Fprintf(stderr, "この端末のログインはあと %d 日で切れます。`dcx login` で更新してください。\n", *n.Days)
	}
}
