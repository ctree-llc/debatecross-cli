package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type accountInfo struct {
	Tier   *APIAccountTier `json:"tier"`
	Limits struct {
		FreeDailyDebates *APIFreeDailyDebates `json:"free_daily_debates"`
	} `json:"limits"`
	Spend *APISpend `json:"spend"`
	Owner struct {
		Kind        string `json:"kind"`
		EmailMasked string `json:"email_masked"`
	} `json:"owner"`
	Key struct {
		ExpiresAt time.Time `json:"expires_at"`
	} `json:"key"`
}

// The server is authoritative for key validity, including expiry.
func (a app) readAccount(ctx context.Context, token string) (accountInfo, error) {
	var me accountInfo
	if err := a.api.json(ctx, http.MethodGet, "/api/v1/me", token, nil, &me); err != nil {
		var failure *apiFailure
		if errors.As(err, &failure) && failure.status == http.StatusUnauthorized && !strings.Contains(failure.Error(), "dcx login") {
			failure.message = failure.Error() + " " + loginRequiredMessage
		}
		return accountInfo{}, err
	}
	if me.Owner.Kind != "person" || me.Key.ExpiresAt.IsZero() || maskedEmail(me.Owner.EmailMasked) == "" {
		return accountInfo{}, errResponse
	}
	return me, nil
}

func (me accountInfo) tierSummary() (string, *int) {
	if me.Tier != nil {
		switch *me.Tier {
		case APIAccountTierPaid:
			return "チャージ済み", nil
		case APIAccountTierFree:
			if daily := me.Limits.FreeDailyDebates; daily != nil {
				remaining := max(0, daily.Limit-daily.Used)
				return fmt.Sprintf("チャージ前: 本日 %d 件中 %d 件受付済み（残り %d 件）", daily.Limit, daily.Used, remaining), &remaining
			}
			return "チャージ前: 本日の残り件数は確認できません", nil
		case APIAccountTierIneligible:
			return "チャージ前の方の CLI の受付は現在止まっています", nil
		}
	}
	return "利用区分を確認できません", nil
}

func (a app) whoami(ctx context.Context, jsonMode bool) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	me, err := a.readAccount(ctx, token)
	if err != nil {
		return err
	}
	notice := keyExpiryNotice(a.now(), me.Key.ExpiresAt)
	tierMessage, remaining := me.tierSummary()
	if jsonMode {
		if err := json.NewEncoder(a.stdout).Encode(struct {
			EmailMasked        string          `json:"email_masked"`
			ExpiresAt          time.Time       `json:"expires_at"`
			Tier               *APIAccountTier `json:"tier"`
			FreeDailyRemaining *int            `json:"free_daily_remaining"`
			expiryNotice
		}{me.Owner.EmailMasked, me.Key.ExpiresAt, me.Tier, remaining, notice}); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(a.stdout, "ログイン中: %s\n期限: %s\n", me.Owner.EmailMasked, me.Key.ExpiresAt.Local().Format(time.DateOnly))
		fmt.Fprintln(a.stdout, tierMessage)
		notice.write(a.stderr)
	}
	return nil
}

func (a app) logout(ctx context.Context) error {
	unlock, err := a.store.lock(ctx, "credentials")
	if err != nil {
		return errCredential
	}
	defer unlock()

	token, tokenErr := a.token()
	var revokeErr error
	if tokenErr == nil {
		revokeErr = a.api.revoke(ctx, token)
	}
	if err := a.credentials.remove(); err != nil {
		return commandFailure{exitUnexpected, "端末キーを資格情報ストアから削除できませんでした。" + revokeInSettings}
	}
	clearedAt := a.now().UTC()
	if err := a.store.save(config{HistoryClearedAt: &clearedAt}); err != nil {
		return commandFailure{exitUnexpected, "この端末の討論履歴を削除できませんでした。"}
	}
	if errors.Is(tokenErr, errCredential) || revokeErr != nil {
		message := "この端末からキーを削除しました。サーバーでの取り消しを確認できませんでした。" + revokeInSettings
		var failure *apiFailure
		if errors.As(revokeErr, &failure) {
			failure.message = message
			return failure
		}
		return commandFailure{exitUnexpected, message}
	}
	fmt.Fprintln(a.stdout, "ログアウトしました。")
	return nil
}
