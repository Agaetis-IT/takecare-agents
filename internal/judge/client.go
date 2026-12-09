// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
)

// Client calls the judge's model on its own gateway route (ADR 0004,
// ADR 0024 §5): an OpenAI-compatible chat completion. It sends no key:
// the gateway holds the provider's, so a URL that is not a gateway route
// is refused by the provider, never served.
type Client struct {
	// URL is the route's base; /chat/completions is appended.
	URL  string
	HTTP *http.Client
	// Provider and Judge are the judge's entry of models.yaml; Models
	// tells the family of the model that answered.
	Provider string
	Judge    *Model
	Models   *Models
}

// Usage is what the judge's calls cost: the bench's, not the skill's
// (spec 15 §6.3).
type Usage struct {
	Calls        int     `json:"calls"`
	InputTokens  int     `json:"inputTokens"`
	OutputTokens int     `json:"outputTokens"`
	Cost         float64 `json:"cost"`
	Currency     string  `json:"currency"`
}

const maxResponse = 1 << 20

// errRoute is a call answered by another model than the judge's family:
// the route is wrong, asking again would not help.
var errRoute = errors.New("the judge's route")

// complete makes one call and returns the answer's text.
func (c *Client) complete(ctx context.Context, system, user string, u *Usage) (string, error) {
	req := map[string]any{
		"model": c.Judge.Model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
		"response_format": map[string]string{"type": "json_object"},
	}
	if t := c.Judge.Judge.Temperature; t != nil {
		req["temperature"] = *t
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("encode the judge's request: %w", err)
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(c.URL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("the judge's request: %w", err)
	}
	hr.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(hr)
	if err != nil {
		return "", fmt.Errorf("call the judge: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse))
	if err != nil {
		return "", fmt.Errorf("read the judge's answer: %w", err)
	}
	u.Calls++
	if res.StatusCode != http.StatusOK {
		// The status only: a provider's error body may echo the request.
		return "", fmt.Errorf("the judge's route answered HTTP %d", res.StatusCode)
	}
	var out struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("the judge's route answered no completion: %w", err)
	}
	u.InputTokens += out.Usage.PromptTokens
	u.OutputTokens += out.Usage.CompletionTokens
	p := c.Judge.Judge.Pricing
	u.Currency = p.Currency
	u.Cost = math.Round((u.Cost+perMTok(out.Usage.PromptTokens, p.InputPerMTok)+perMTok(out.Usage.CompletionTokens, p.OutputPerMTok))*1e6) / 1e6
	// The gateway's route fixes the model (agentgateway overrides the
	// request's): check what answered, so that a route pointed at the
	// judged model is caught (spike 004 §7).
	if out.Model != "" && !strings.HasPrefix(out.Model, c.Judge.Model) && c.Models.family(c.Provider, out.Model) != c.Judge.Family {
		return "", fmt.Errorf("%w answered with the model %s, not of the judge's family %s", errRoute, out.Model, c.Judge.Family)
	}
	if len(out.Choices) == 0 {
		return "", errors.New("the judge's route answered no choice")
	}
	return out.Choices[0].Message.Content, nil
}

func perMTok(tokens int, price string) float64 {
	p, err := strconv.ParseFloat(price, 64)
	if err != nil {
		return 0
	}
	return float64(tokens) * p / 1e6
}
