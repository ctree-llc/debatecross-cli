package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"
)

const wrongDebateMessage = "この端末で始めた討論ではありません。画面で確認してください。"

func activeDebate(status APIDebateStatus) bool {
	return status == APIDebateStatusQueued || status == APIDebateStatusRunning
}

func validDebateStatus(status APIDebateStatus) bool {
	return activeDebate(status) || status == APIDebateStatusCompleted ||
		status == APIDebateStatusFailed || status == APIDebateStatusCancelled
}

func pollDelay(seconds *int, fallback int) time.Duration {
	if seconds != nil && *seconds > 0 {
		// A hint longer than the wait budget goes through the same timeout path.
		return time.Duration(min(int64(*seconds), int64((1<<63-1)/time.Second))) * time.Second
	}
	return time.Duration(fallback) * time.Second
}

func (a app) fetchDebate(ctx context.Context, token, id, format string) (APIDebate, error) {
	path := "/api/v1/debates/" + id
	switch format {
	case "summary":
		path += "?include=summary"
	case "full":
		path += "?include=responses,summary"
	}
	var reply APIDebate
	if err := a.api.json(ctx, http.MethodGet, path, token, nil, &reply); err != nil {
		return APIDebate{}, err
	}
	if !strings.EqualFold(reply.ID, id) || !validDebateStatus(reply.Status) {
		return APIDebate{}, errResponse
	}
	return reply, nil
}

func (a app) result(ctx context.Context, token, id string, opts debateOptions, delay time.Duration, tty bool, in *bufio.Reader) error {
	pollCtx := ctx
	tty = tty && opts.waitForResult
	if opts.waitForResult {
		var cancel context.CancelFunc
		pollCtx, cancel = context.WithTimeout(ctx, opts.wait)
		defer cancel()
	}
	for {
		if delay > 0 && !waitFor(pollCtx, delay) {
			return a.finishWaiting(ctx, token, id, tty, in)
		}
		reply, err := a.fetchDebate(pollCtx, token, id, opts.output)
		if err != nil {
			if pollCtx.Err() != nil {
				return a.finishWaiting(ctx, token, id, tty, in)
			}
			var failure *apiFailure
			if errors.As(err, &failure) {
				switch failure.status {
				case http.StatusTooManyRequests, http.StatusServiceUnavailable:
					if opts.waitForResult {
						delay = pollDelay(&failure.retryAfterSeconds, 15)
						continue
					}
				case http.StatusNotFound:
					if opts.fromStart {
						return detachedDebate(id)
					}
				}
			}
			if opts.waitForResult && (errors.Is(err, errNetwork) || errors.Is(err, errResponse)) {
				return detachedDebate(id)
			}
			return a.debateAPIError(err)
		}
		if !opts.waitForResult || !activeDebate(reply.Status) {
			return a.showDebate(reply, opts)
		}
		fmt.Fprintf(a.stderr, "%s（ID: %s）\n", debateStatusLabel(reply.Status), id)
		delay = pollDelay(reply.PollAfterSeconds, 15)
	}
}

func (a app) finishWaiting(ctx context.Context, token, id string, tty bool, in *bufio.Reader) error {
	if ctx.Err() == nil || !tty {
		return detachedDebate(id)
	}
	promptCtx, stop := signal.NotifyContext(context.WithoutCancel(ctx), os.Interrupt)
	defer stop()
	if !a.confirm(promptCtx, in, "キャンセルしますか？ [y/N] ") {
		return detachedDebate(id)
	}
	if _, err := a.cancelDebate(promptCtx, token, id); err != nil {
		fmt.Fprintln(a.stderr, "キャンセルの受付を確認できませんでした。")
		return detachedDebate(id)
	}
	return debateFailure{
		commandFailure: commandFailure{exitUnknown, fmt.Sprintf("キャンセルの依頼を受け付けました。`dcx result %s` で状態を確認できます。", id)},
		id:             id,
	}
}

func (a app) cancelDebate(ctx context.Context, token, id string) (APICancel, error) {
	var reply APICancel
	if err := a.api.json(ctx, http.MethodPost, "/api/v1/debates/"+id+"/cancel", token, nil, &reply); err != nil {
		return APICancel{}, a.debateAPIError(err)
	}
	if reply.ID == nil || !strings.EqualFold(*reply.ID, id) || reply.CancelRequested == nil || !*reply.CancelRequested {
		return APICancel{}, errResponse
	}
	return reply, nil
}

func (a app) estimate(ctx context.Context, token string, input APICreateEstimate, jsonMode bool) error {
	var reply APIEstimateResponse
	if err := a.api.json(ctx, http.MethodPost, "/api/v1/estimates", token, input, &reply); err != nil {
		return a.debateAPIError(err)
	}
	if reply.Estimate == nil || reply.Estimate.TotalJPY == "" {
		return errResponse
	}
	if jsonMode {
		return json.NewEncoder(a.stdout).Encode(struct {
			EstimateJPY json.Number `json:"estimate_jpy"`
		}{reply.Estimate.TotalJPY})
	}
	_, err := fmt.Fprintf(a.stdout, "¥%s\n", reply.Estimate.TotalJPY)
	return err
}

func (a app) balance(ctx context.Context, token string, jsonMode bool) error {
	var reply APIBalance
	if err := a.api.json(ctx, http.MethodGet, "/api/v1/balance", token, nil, &reply); err != nil {
		return a.debateAPIError(err)
	}
	if reply.AvailableJPY == nil {
		return errResponse
	}
	me, err := a.readAccount(ctx, token)
	if err != nil {
		return a.debateAPIError(err)
	}
	keyExpiryNotice(a.now(), me.Key.ExpiresAt).write(a.stderr)
	if me.Spend == nil || me.Spend.MonthToDateJPY == "" {
		return errResponse
	}
	type balanceLimits struct {
		PerRunCapJPY        *json.Number `json:"per_run_cap_jpy"`
		MonthlyCapJPY       *json.Number `json:"monthly_cap_jpy"`
		MonthToDateJPY      json.Number  `json:"month_to_date_jpy"`
		MonthlyRemainingJPY *json.Number `json:"monthly_remaining_jpy"`
	}
	limits := balanceLimits{me.Spend.PerRunCapJPY, me.Spend.MonthlyCapJPY, me.Spend.MonthToDateJPY, me.Spend.MonthlyRemainingJPY}
	if jsonMode {
		return json.NewEncoder(a.stdout).Encode(struct {
			AvailableJPY json.Number   `json:"available_jpy"`
			Limits       balanceLimits `json:"limits"`
		}{*reply.AvailableJPY, limits})
	}
	_, err = fmt.Fprintf(a.stdout, "使える残高 ¥%s\n1 回の上限 %s\n月の上限 %s\n今月の利用額（受付額） ¥%s\n月の残り %s\n",
		*reply.AvailableJPY, formatLimit(limits.PerRunCapJPY), formatLimit(limits.MonthlyCapJPY),
		limits.MonthToDateJPY, formatLimit(limits.MonthlyRemainingJPY))
	return err
}

func formatLimit(amount *json.Number) string {
	if amount == nil {
		return "上限なし"
	}
	return "¥" + amount.String()
}

func (a app) usage(ctx context.Context, token, id string, jsonMode bool) error {
	reply, err := a.fetchDebate(ctx, token, id, "final")
	if err != nil {
		return a.debateAPIError(err)
	}
	cost := reply.Cost
	if cost.TotalJPY == "" || cost.SystemFeeJPY == "" || cost.AITokenJPY == "" {
		return errResponse
	}
	if jsonMode {
		return json.NewEncoder(a.stdout).Encode(struct {
			TotalJPY     json.Number `json:"total_jpy"`
			SystemFeeJPY json.Number `json:"system_fee_jpy"`
			AITokenJPY   json.Number `json:"ai_token_jpy"`
			Final        bool        `json:"final"`
		}{cost.TotalJPY, cost.SystemFeeJPY, cost.AITokenJPY, cost.Final})
	}
	if !cost.Final {
		fmt.Fprintln(a.stdout, "精算中（金額は変わることがあります）")
	}
	_, err = fmt.Fprintf(a.stdout, "現在の請求額 ¥%s（システム利用料 ¥%s・AIトークン料 ¥%s）\n",
		cost.TotalJPY, cost.SystemFeeJPY, cost.AITokenJPY)
	return err
}

func (a app) debateAPIError(err error) error {
	var failure *apiFailure
	if !errors.As(err, &failure) {
		return err
	}
	if failure.status == http.StatusNotFound {
		return commandFailure{exitUnexpected, wrongDebateMessage}
	}
	if failure.status == http.StatusUnauthorized {
		return commandFailure{exitLogin, "この端末のログインを確認できませんでした。" + loginRequiredMessage}
	}
	switch APIErrorCode(failure.code) {
	case APIErrorCodeModelNotAvailable:
		if len(failure.models) > 0 {
			return failure
		}
		fallthrough
	case APIErrorCodeUnknownModel:
		failure.message = "指定されたモデルは利用できません。`dcx models` で使えるモデルの ID を確かめてください。"
	case APIErrorCodeInsufficientCredits:
		return commandFailure{exitBalance, "残高が不足しています。設定画面からチャージしてください。 " + a.api.baseURL + "/settings"}
	case APIErrorCodeBudgetExceeded:
		if failure.estimateJPY != nil && failure.maxCostJPY != nil {
			return commandFailure{exitConfirmation, fmt.Sprintf("見積もり（¥%s）が指定した予算（¥%s）を超えています。", *failure.estimateJPY, *failure.maxCostJPY)}
		}
	case APIErrorCodeCLIPerRunCap:
		if failure.estimateJPY != nil && failure.capJPY != nil {
			return commandFailure{exitConfirmation, fmt.Sprintf("この質問の見積もり（¥%s）が CLI の 1 回の上限（¥%s）を超えています。モデルの数を減らすか、安いモデルを選ぶか、お題を短くしてください。上限はマイページで変更できます。", *failure.estimateJPY, *failure.capJPY)}
		}
	case APIErrorCodeCLIMonthlyCap:
		if failure.capJPY != nil {
			return commandFailure{exitBalance, fmt.Sprintf("今月の CLI の受付額が月の上限（¥%s）に達しました。翌月 1 日（日本時間）から再び受け付けます。実行中・精算待ちの討論の予約分は、解放まで翌月の受付額にも含まれます。上限はマイページで変更できます。", *failure.capJPY)}
		}
	}
	return failure
}
