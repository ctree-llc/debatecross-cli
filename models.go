package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
)

func (a app) listModels(ctx context.Context, token string, reply any) error {
	return a.debateAPIError(a.api.json(ctx, http.MethodGet, apiListModelsPath, token, nil, reply))
}

func (a app) models(ctx context.Context, token string, jsonMode bool) error {
	if jsonMode {
		var raw json.RawMessage
		if err := a.listModels(ctx, token, &raw); err != nil {
			return err
		}
		_, err := a.stdout.Write(append(raw, '\n'))
		return err
	}
	var reply APIModels
	if err := a.listModels(ctx, token, &reply); err != nil {
		return err
	}
	if reply.Models == nil || reply.Defaults == nil {
		return errResponse
	}
	prices := make([]float64, len(reply.Models))
	cheapest := math.Inf(1)
	for i, model := range reply.Models {
		if model.Pricing != nil {
			prices[i] = effectiveModelPrice(model.Pricing.InputJPYPer1m, model.Pricing.OutputJPYPer1m)
			if prices[i] > 0 {
				cheapest = min(cheapest, prices[i])
			}
		}
	}
	fmt.Fprintln(a.stdout, "ID\t会社\t既定\tコスト目安（最安モデル比）")
	for i, model := range reply.Models {
		if model.ID == nil || model.Available == nil || !*model.Available {
			continue
		}
		var provider string
		if model.Provider != nil {
			provider = *model.Provider
		}
		participant := slices.Contains(reply.Defaults.Models, *model.ID)
		synthesizer := reply.Defaults.Synthesizer != nil && *reply.Defaults.Synthesizer == *model.ID
		role := "—"
		switch {
		case participant && synthesizer:
			role = "参加・統合役"
		case participant:
			role = "参加"
		case synthesizer:
			role = "統合役"
		}
		ratio := "—"
		if prices[i] > 0 {
			ratio = fmt.Sprintf("×%.1f", math.Round(10*prices[i]/cheapest)/10)
		}
		if _, err := fmt.Fprintf(a.stdout, "%s\t%s\t%s\t%s\n", *model.ID, provider, role, ratio); err != nil {
			return err
		}
	}
	return nil
}

func effectiveModelPrice(input, output *json.Number) float64 {
	if input == nil || output == nil {
		return 0
	}
	in, inErr := input.Float64()
	out, outErr := output.Float64()
	// Match the Web model selector's input + 3 × output weighting.
	price := in + 3*out
	if inErr != nil || outErr != nil || in < 0 || out < 0 || math.IsInf(price, 0) {
		return 0
	}
	return price
}
