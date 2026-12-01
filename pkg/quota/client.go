package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/alirezaopmc/promux/pkg/config"
	"github.com/alirezaopmc/promux/pkg/models"
)

const maxQuotaResponseBytes = 4 << 20 // 4 MiB

type QuotaClient struct {
	Token      string
	BaseURL    string
	Timeout    time.Duration
	HTTPClient *http.Client
}

func NewClient(token string, baseURL string, timeout time.Duration) *QuotaClient {
	if baseURL == "" {
		baseURL = config.DetectCodeAssistURL("")
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if timeout <= 0 {
		timeout = config.GetHTTPTimeout()
	}

	return &QuotaClient{
		Token:      token,
		BaseURL:    baseURL,
		Timeout:    timeout,
		HTTPClient: &http.Client{Timeout: timeout},
	}
}

func getCandidateURLsWithDefaults(baseURL, endpoint, prodURL, dailyURL string) []string {
	primary := strings.TrimRight(baseURL, "/")
	prod := strings.TrimRight(prodURL, "/")
	daily := strings.TrimRight(dailyURL, "/")
	var candidates []string

	candidates = append(candidates, primary+endpoint)

	var peer string
	if primary == daily {
		peer = prod
	} else if primary == prod {
		peer = daily
	} else {
		// Custom primary URL: try both daily and prod as secondary fallbacks
		peer = daily
	}

	if peer != "" && peer != primary {
		candidates = append(candidates, peer+endpoint)
	}
	if primary != prod && peer != prod {
		candidates = append(candidates, prod+endpoint)
	}

	// De-duplicate preserving order
	seen := make(map[string]bool)
	var unique []string
	for _, u := range candidates {
		if !seen[u] {
			seen[u] = true
			unique = append(unique, u)
		}
	}
	return unique
}

func getCandidateURLs(baseURL, endpoint string) []string {
	return getCandidateURLsWithDefaults(baseURL, endpoint, config.CodeAssistBaseURL, config.FallbackCodeAssistBaseURL)
}

func (c *QuotaClient) candidateURLs(endpoint string) []string {
	return getCandidateURLs(c.BaseURL, endpoint)
}

func (c *QuotaClient) post(ctx context.Context, endpoint string, payload any) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	urlsToTry := c.candidateURLs(endpoint)

	var lastErr error
	for _, u := range urlsToTry {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(bodyBytes))
		if err != nil {
			lastErr = err
			continue
		}

		req.Header.Set("Authorization", "Bearer "+c.Token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", config.UserAgent)

		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			lastErr = err
			continue
		}

		respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxQuotaResponseBytes))
		_ = resp.Body.Close()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			lastErr = err
			continue
		}

		if resp.StatusCode == http.StatusOK {
			var result map[string]any
			if err := json.Unmarshal(respBytes, &result); err != nil {
				return nil, err
			}
			return result, nil
		}

		lastErr = ParseAPIError(resp.StatusCode, u, respBytes)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			break
		}
	}

	return nil, lastErr
}

type MetadataResponse struct {
	ProjectID string
}

func (c *QuotaClient) LoadMetadata() (*MetadataResponse, error) {
	return c.LoadMetadataWithContext(context.Background())
}

func (c *QuotaClient) LoadMetadataWithContext(ctx context.Context) (*MetadataResponse, error) {
	payload := map[string]any{
		"metadata": map[string]any{
			"ideType":    "ANTIGRAVITY",
			"platform":   "PLATFORM_UNSPECIFIED",
			"pluginType": "GEMINI",
		},
	}

	resp, err := c.post(ctx, config.LoadEndpoint, payload)
	if err != nil {
		return nil, err
	}

	res := &MetadataResponse{}

	if proj, ok := resp["cloudaicompanionProject"].(map[string]any); ok {
		if id, ok := proj["id"].(string); ok {
			res.ProjectID = id
		}
	} else if projStr, ok := resp["cloudaicompanionProject"].(string); ok {
		res.ProjectID = projStr
	}

	return res, nil
}

func parseRemainingFraction(m map[string]any) (float64, bool) {
	rem, exists := m["remainingFraction"]
	if !exists {
		return 0, false
	}
	switch v := rem.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		if f, err := v.Float64(); err == nil {
			return f, true
		}
	}
	return 0, false
}

func parseSummaryGroups(resp map[string]any, qs *models.QuotaSummary) {
	groups, _ := resp["groups"].([]any)
	for _, g := range groups {
		groupMap, ok := g.(map[string]any)
		if !ok {
			continue
		}
		displayName, _ := groupMap["displayName"].(string)
		if !strings.Contains(strings.ToLower(displayName), "gemini") {
			continue
		}

		buckets, _ := groupMap["buckets"].([]any)
		for _, b := range buckets {
			bucketMap, ok := b.(map[string]any)
			if !ok {
				continue
			}

			window, _ := bucketMap["window"].(string)
			windowLower := strings.ToLower(window)

			remVal, ok := parseRemainingFraction(bucketMap)
			if !ok {
				remVal = 1.0
			}

			var resetStr *string
			if reset, ok := bucketMap["resetTime"].(string); ok && reset != "" {
				resetStr = &reset
			}

			isShort := windowLower == "5h" || strings.Contains(windowLower, "short")
			isWeekly := strings.Contains(windowLower, "weekly")

			if isShort {
				qs.Gemini5hRemaining = remVal
				qs.Gemini5hReset = resetStr
			} else if isWeekly {
				qs.GeminiWeeklyRemaining = remVal
				qs.GeminiWeeklyReset = resetStr
			}
		}
	}
}

func enrichFromUserQuota(uqResp map[string]any, qs *models.QuotaSummary, now time.Time) {
	buckets, ok := uqResp["buckets"].([]any)
	if !ok {
		return
	}
	for _, b := range buckets {
		bMap, ok := b.(map[string]any)
		if !ok {
			continue
		}
		modelID, _ := bMap["modelId"].(string)
		if !strings.Contains(strings.ToLower(modelID), "gemini") {
			continue
		}

		remVal, ok := parseRemainingFraction(bMap)
		if !ok {
			continue
		}

		var resetStr *string
		var diff time.Duration
		hasDiff := false
		if rst, ok := bMap["resetTime"].(string); ok && rst != "" {
			resetStr = &rst
			if t, ok := ParseResetTimestamp(rst); ok {
				diff = t.Sub(now)
				hasDiff = true
			}
		}

		// Resets within 24 hours reflect the 5-hour rolling limit or daily exhaustion cooldown
		if !hasDiff || diff <= 24*time.Hour {
			if remVal < qs.Gemini5hRemaining || qs.Gemini5hReset == nil {
				qs.Gemini5hRemaining = remVal
				if resetStr != nil {
					qs.Gemini5hReset = resetStr
				}
			}
		} else {
			// Multi-day reset (> 24 hours) indicates weekly window
			if remVal < qs.GeminiWeeklyRemaining || qs.GeminiWeeklyReset == nil {
				qs.GeminiWeeklyRemaining = remVal
				if resetStr != nil {
					qs.GeminiWeeklyReset = resetStr
				}
			}
		}
	}
}

func (c *QuotaClient) GetQuota(projectID string) (*models.QuotaSummary, error) {
	return c.GetQuotaWithContext(context.Background(), projectID)
}

func (c *QuotaClient) GetQuotaWithContext(ctx context.Context, projectID string) (*models.QuotaSummary, error) {
	resp, err := c.post(ctx, config.QuotaEndpoint, map[string]any{"project": projectID})
	if err != nil {
		return nil, err
	}

	qs := models.NewQuotaSummary()
	parseSummaryGroups(resp, qs)

	// Query retrieveUserQuota for real-time per-model consumption
	uqResp, err := c.post(ctx, config.UserQuotaEndpoint, map[string]any{"project": projectID})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
	} else if uqResp != nil {
		enrichFromUserQuota(uqResp, qs, time.Now().UTC())
	}

	return qs, nil
}
