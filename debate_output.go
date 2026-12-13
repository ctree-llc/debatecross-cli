package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"time"
)

type reportedExit exitCode

func (reportedExit) Error() string { return "command result already written" }

type debateResponseOutput struct {
	Round   *int    `json:"round"`
	Model   *string `json:"model"`
	Status  *string `json:"status"`
	Content *string `json:"content"`
}

type summaryOutput struct {
	Round1 *roundSummaryOutput `json:"round1"`
	Round2 *roundSummaryOutput `json:"round2"`
}

// The API schema describes rounds as open objects. Keep the public fields
// explicit down to their nested objects so additions cannot leak into stdout.
type roundSummaryOutput struct {
	Type            string      `json:"type,omitempty"`
	Summary         string      `json:"summary,omitempty"`
	SmallDiff       *bool       `json:"small_diff,omitempty"`
	CommonPoints    []string    `json:"common_points,omitempty"`
	Differences     []string    `json:"differences,omitempty"`
	NextRoundFocus  []string    `json:"next_round_focus,omitempty"`
	Unresolved      []string    `json:"unresolved,omitempty"`
	Weakened        []string    `json:"weakened,omitempty"`
	Strengthened    []string    `json:"strengthened,omitempty"`
	StanceLabels    *modelSlots `json:"stance_labels,omitempty"`
	ComparisonTable []struct {
		Topic string `json:"topic"`
		modelSlots
	} `json:"comparison_table,omitempty"`
	ContestedPoints []struct {
		Topic    string `json:"topic"`
		Dynamics string `json:"dynamics"`
	} `json:"contested_points,omitempty"`
	CritiqueMap []struct {
		From        string `json:"from"`
		To          string `json:"to"`
		Type        string `json:"type"`
		Description string `json:"description"`
	} `json:"critique_map,omitempty"`
	Stats *struct {
		IdeaCount  int         `json:"idea_count"`
		GroupCount int         `json:"group_count"`
		Agreement  map[int]int `json:"agreement"`
	} `json:"stats,omitempty"`
	Groups []struct {
		Name  string `json:"name"`
		Ideas []struct {
			Label           string   `json:"label"`
			By              []string `json:"by"`
			PerspectiveNote string   `json:"perspective_note"`
			Unique          bool     `json:"unique"`
		} `json:"ideas"`
	} `json:"groups,omitempty"`
	Lineage []struct {
		Origin   string `json:"origin"`
		OriginBy string `json:"origin_by"`
		Multi    bool   `json:"multi"`
		Branches []struct {
			By   string `json:"by"`
			Text string `json:"text"`
		} `json:"branches"`
	} `json:"lineage,omitempty"`
	Crossovers []struct {
		By      string   `json:"by"`
		Parts   []string `json:"parts"`
		PartsBy []string `json:"parts_by"`
		Result  string   `json:"result"`
	} `json:"crossovers,omitempty"`
	Premises []struct {
		Premise         string   `json:"premise"`
		By              []string `json:"by"`
		Consensus       bool     `json:"consensus"`
		ConsensusReason string   `json:"consensus_reason"`
		Alternative     string   `json:"alternative"`
	} `json:"premises,omitempty"`
}

type modelSlots struct {
	ModelA string `json:"model_a"`
	ModelB string `json:"model_b"`
	ModelC string `json:"model_c"`
}

func readRoundSummary(raw json.RawMessage) *roundSummaryOutput {
	var summary *roundSummaryOutput
	if json.Unmarshal(raw, &summary) != nil {
		return nil
	}
	return summary
}

func (a app) debateWebURL(id string, supplied *string) string {
	if supplied != nil {
		u, err := url.Parse(*supplied)
		if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil {
			return u.String()
		}
	}
	return a.api.baseURL + "/sessions/new-arch/" + id
}

func (a app) showAccepted(reply APIDebateAccepted, jsonMode bool) error {
	if jsonMode {
		return json.NewEncoder(a.stdout).Encode(struct {
			ID               string          `json:"id"`
			Status           APIDebateStatus `json:"status"`
			CreatedAt        time.Time       `json:"created_at"`
			PollAfterSeconds *int            `json:"poll_after_seconds"`
			WebURL           string          `json:"web_url"`
			CLIVersion       string          `json:"cli_version"`
		}{reply.ID, reply.Status, reply.CreatedAt, reply.PollAfterSeconds, a.debateWebURL(reply.ID, nil), version})
	}
	_, err := fmt.Fprintf(a.stdout, "討論 ID %s\n", reply.ID)
	return err
}

func (a app) showDebate(reply APIDebate, opts debateOptions) error {
	webURL := a.debateWebURL(reply.ID, reply.WebURL)
	var summary *summaryOutput
	if opts.output != "final" && reply.Summary != nil {
		summary = &summaryOutput{readRoundSummary(reply.Summary.Round1), readRoundSummary(reply.Summary.Round2)}
	}
	if opts.json {
		if err := a.showDebateJSON(reply, opts.output, webURL, summary); err != nil {
			return err
		}
	} else if reply.Status == APIDebateStatusCompleted {
		if opts.output == "full" && len(reply.Responses) > 0 {
			for _, response := range reply.Responses {
				if response.Round != nil && response.Model != nil && response.Content != nil {
					fmt.Fprintf(a.stdout, "ラウンド %d・%s\n", *response.Round, displayText(*response.Model))
					fmt.Fprintln(a.stdout, displayText(*response.Content))
				}
			}
		} else if reply.FinalAnswer != nil {
			fmt.Fprintln(a.stdout, displayText(*reply.FinalAnswer))
		}
		if summary != nil {
			writeRoundSummary(a.stdout, 1, summary.Round1)
			writeRoundSummary(a.stdout, 2, summary.Round2)
		}
		fmt.Fprintf(a.stdout, "完了%s・画面: %s\n", debateDuration(reply), webURL)
	} else if activeDebate(reply.Status) {
		fmt.Fprintf(a.stdout, "%s（ID: %s）・画面: %s\n", debateStatusLabel(reply.Status), reply.ID, webURL)
	}

	switch reply.Status {
	case APIDebateStatusFailed:
		if reply.Failure != nil && reply.Failure.Code == string(APIErrorCodeStartFailed) {
			fmt.Fprintln(a.stderr, failedStart(reply.ID).Error())
		} else {
			fmt.Fprintf(a.stderr, "討論に失敗しました（ID: %s）。\n", reply.ID)
		}
		return reportedExit(exitDebateFailed)
	case APIDebateStatusCancelled:
		fmt.Fprintf(a.stderr, "討論はキャンセルされました（ID: %s）。\n", reply.ID)
		return reportedExit(exitCancelled)
	}
	return nil
}

func (a app) showDebateJSON(reply APIDebate, format, webURL string, summary *summaryOutput) error {
	// Project each level of the wire response onto the CLI's allowlist.
	var responses *[]debateResponseOutput
	if format == "full" {
		items := make([]debateResponseOutput, 0, len(reply.Responses))
		for _, response := range reply.Responses {
			items = append(items, debateResponseOutput{response.Round, response.Model, response.Status, response.Content})
		}
		responses = &items
	}
	return json.NewEncoder(a.stdout).Encode(struct {
		ID          string          `json:"id"`
		Status      APIDebateStatus `json:"status"`
		Mode        string          `json:"mode"`
		Models      []string        `json:"models"`
		Synthesizer string          `json:"synthesizer"`
		CreatedAt   time.Time       `json:"created_at"`
		StartedAt   *time.Time      `json:"started_at"`
		CompletedAt *time.Time      `json:"completed_at"`
		Progress    *struct {
			CurrentRound *int `json:"current_round,omitempty"`
		} `json:"progress"`
		PollAfterSeconds *int    `json:"poll_after_seconds"`
		FinalAnswer      *string `json:"final_answer"`
		Failure          *struct {
			Code      string `json:"code"`
			Retryable bool   `json:"retryable"`
		} `json:"failure"`
		WebURL     string                  `json:"web_url"`
		Summary    *summaryOutput          `json:"summary,omitempty"`
		Responses  *[]debateResponseOutput `json:"responses,omitempty"`
		CLIVersion string                  `json:"cli_version"`
	}{
		ID: reply.ID, Status: reply.Status, Mode: reply.Mode, Models: reply.Models,
		Synthesizer: reply.Synthesizer, CreatedAt: reply.CreatedAt, StartedAt: reply.StartedAt,
		CompletedAt: reply.CompletedAt, Progress: reply.Progress, PollAfterSeconds: reply.PollAfterSeconds,
		FinalAnswer: reply.FinalAnswer, Failure: reply.Failure, WebURL: webURL,
		Summary: summary, Responses: responses, CLIVersion: version,
	})
}

func debateStatusLabel(status APIDebateStatus) string {
	if status == APIDebateStatusRunning {
		return "実行中"
	}
	return "開始待ち"
}

func debateDuration(reply APIDebate) string {
	start := reply.CreatedAt
	if reply.StartedAt != nil {
		start = *reply.StartedAt
	}
	if reply.CompletedAt == nil || start.IsZero() || reply.CompletedAt.Before(start) {
		return ""
	}
	seconds := int(reply.CompletedAt.Sub(start) / time.Second)
	if seconds >= 60 {
		return fmt.Sprintf("（%d 分 %d 秒）", seconds/60, seconds%60)
	}
	return fmt.Sprintf("（%d 秒）", seconds)
}

func writeRoundSummary(out io.Writer, round int, summary *roundSummaryOutput) {
	if summary == nil {
		return
	}
	fmt.Fprintf(out, "ラウンド %d のまとめ\n", round)
	if summary.Summary != "" {
		fmt.Fprintln(out, displayText(summary.Summary))
	}
	points := make([]string, 0, len(summary.ContestedPoints))
	for _, point := range summary.ContestedPoints {
		if point.Dynamics == "" {
			points = append(points, point.Topic)
		} else {
			points = append(points, point.Topic+" — "+point.Dynamics)
		}
	}
	for _, section := range []struct {
		label string
		items []string
	}{
		{"共通点", summary.CommonPoints}, {"相違点", summary.Differences},
		{"争点", points}, {"未解決", summary.Unresolved},
	} {
		if len(section.items) > 0 {
			fmt.Fprintln(out, section.label)
			for _, item := range section.items {
				fmt.Fprintln(out, "- "+displayText(item))
			}
		}
	}
}
