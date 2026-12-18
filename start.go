package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

const startDeadline = 60 * time.Second

type debateFailure struct {
	commandFailure
	id         string
	historyURL string
}

func unknownStart(historyURL string) debateFailure {
	return debateFailure{
		commandFailure: commandFailure{exitUnknown, "開始されたかどうか分かりません。同じ質問をもう一度送る前に、画面の履歴で確かめてください。もう一度送ると別の討論として請求されることがあります。 " + historyURL},
		historyURL:     historyURL,
	}
}

func detachedDebate(id string) debateFailure {
	return debateFailure{
		commandFailure: commandFailure{exitUnknown, fmt.Sprintf("討論はそのまま続き、料金がかかります。`dcx result %s` で受け取れます。", id)},
		id:             id,
	}
}

func failedStart(id string) debateFailure {
	return debateFailure{
		commandFailure: commandFailure{exitDebateFailed, fmt.Sprintf("開始に失敗しました（ID: %s）。請求はありません。もう一度実行するときは、同じコマンドを打ち直してください。", id)},
		id:             id,
	}
}

// Only the first response can prove the logical operation was never accepted.
func (e *apiFailure) provesNotAccepted() bool {
	switch e.status {
	case http.StatusBadRequest:
		switch APIErrorCode(e.code) {
		case APIErrorCodeInvalidRequest, APIErrorCodeIdempotencyKeyRequired,
			APIErrorCodeUnknownModel, APIErrorCodeModelNotAvailable, APIErrorCodePromptTooLong,
			APIErrorCodeContextBudgetExceeded, APIErrorCodeCLIUpgradeRequired,
			APIErrorCodeBudgetExceeded, APIErrorCodeCLIPerRunCap:
			return true
		}
	case http.StatusUnauthorized:
		return APIErrorCode(e.code) == APIErrorCodeUnauthorized
	case http.StatusPaymentRequired:
		return APIErrorCode(e.code) == APIErrorCodeInsufficientCredits || APIErrorCode(e.code) == APIErrorCodeCLIMonthlyCap
	case http.StatusForbidden:
		return APIErrorCode(e.code) == APIErrorCodeCLINotEligible || APIErrorCode(e.code) == APIErrorCodeNotAvailableForPersonalKey
	case http.StatusTooManyRequests:
		switch APIErrorCode(e.code) {
		case APIErrorCodeRateLimited, APIErrorCodeDailyTruncationLimitExceeded, APIErrorCodeCLIFreeDailyCap:
			return true
		}
	case http.StatusServiceUnavailable:
		switch e.reason {
		case "suspended", "global_hourly_cap", "free_global_hourly_cap", "eligibility_unavailable":
			return APIErrorCode(e.code) == APIErrorCodeTemporarilyUnavailable
		}
	}
	return false
}

func (a app) submitDebate(ctx context.Context, token string, input APICreateDebate) (APIDebateAccepted, error) {
	key, err := randomAuthValue()
	if err != nil {
		return APIDebateAccepted{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return APIDebateAccepted{}, err
	}
	return a.sendDebateUntil(ctx, token, key, body, startDeadline)
}

func (a app) sendDebateUntil(ctx context.Context, token, key string, body []byte, limit time.Duration) (APIDebateAccepted, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	deadline, _ := ctx.Deadline()
	unknown := unknownStart(a.api.baseURL + "/")
	for first := true; ctx.Err() == nil; first = false {
		var reply APIDebateAccepted
		err := a.api.startDebate(ctx, token, key, body, &reply)
		if err == nil && debateIDPattern.MatchString(reply.ID) {
			return reply, nil
		}
		delay := time.Second
		var failure *apiFailure
		if errors.As(err, &failure) {
			switch {
			case failure.debateID != "" && failure.status == http.StatusConflict && APIErrorCode(failure.code) == APIErrorCodeStartFailed:
				return APIDebateAccepted{}, failedStart(failure.debateID)
			case failure.debateID != "":
				return APIDebateAccepted{}, detachedDebate(failure.debateID)
			case first && failure.provesNotAccepted():
				return APIDebateAccepted{}, failure
			case failure.status < 500 || (!first && failure.status == http.StatusServiceUnavailable):
				return APIDebateAccepted{}, unknown
			}
			if failure.retryAfterSeconds > 0 {
				if float64(failure.retryAfterSeconds) >= time.Until(deadline).Seconds() {
					break
				}
				delay = time.Duration(failure.retryAfterSeconds) * time.Second
			}
		}
		if delay >= time.Until(deadline) || !waitFor(ctx, delay) {
			break
		}
	}
	return APIDebateAccepted{}, unknown
}

func waitFor(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}
