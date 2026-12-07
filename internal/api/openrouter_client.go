package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"time"
)

// Custom errors for OpenRouter API failures.
var (
	ErrOpenRouterUnauthorized          = errors.New("openrouter: unauthorized - invalid API key")
	ErrOpenRouterRateLimited           = errors.New("openrouter: rate limited")
	ErrOpenRouterServerError           = errors.New("openrouter: server error")
	ErrOpenRouterNetworkError          = errors.New("openrouter: network error")
	ErrOpenRouterInvalidResponse       = errors.New("openrouter: invalid response")
	ErrOpenRouterManagementKeyRequired = errors.New("openrouter: management key required")
)

// OpenRouterClient is an HTTP client for the OpenRouter API.
type OpenRouterClient struct {
	httpClient    *http.Client
	apiKey        string
	managementKey string
	baseURL       string
	logger        *slog.Logger
}

// OpenRouterOption configures an OpenRouterClient.
type OpenRouterOption func(*OpenRouterClient)

// WithOpenRouterBaseURL sets a custom base URL (for testing).
func WithOpenRouterBaseURL(url string) OpenRouterOption {
	return func(c *OpenRouterClient) {
		c.baseURL = url
	}
}

// WithOpenRouterManagementKey configures the separate account credits credential.
func WithOpenRouterManagementKey(key string) OpenRouterOption {
	return func(c *OpenRouterClient) { c.managementKey = key }
}

// OpenRouterAccountCredits is the account-wide purchased and consumed credit total.
type OpenRouterAccountCredits struct {
	TotalCredits float64
	TotalUsage   float64
}

// FetchCredits reads account-wide credits using either the management key or primary API key.
func (c *OpenRouterClient) FetchCredits(ctx context.Context) (*OpenRouterAccountCredits, error) {
	key := c.managementKey
	if key == "" {
		key = c.apiKey
	}
	if key == "" {
		return nil, ErrOpenRouterManagementKeyRequired
	}
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.baseURL+"/api/v1/credits", nil)
	if err != nil {
		return nil, fmt.Errorf("openrouter: creating credits request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("User-Agent", "onwatch/1.0")
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrOpenRouterNetworkError, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrOpenRouterUnauthorized
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, ErrOpenRouterRateLimited
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: status %d", ErrOpenRouterServerError, resp.StatusCode)
	default:
		return nil, fmt.Errorf("openrouter: unexpected credits status %d", resp.StatusCode)
	}
	var payload struct {
		Data *struct {
			TotalCredits *float64 `json:"total_credits"`
			TotalUsage   *float64 `json:"total_usage"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&payload); err != nil || payload.Data == nil || payload.Data.TotalCredits == nil || payload.Data.TotalUsage == nil {
		return nil, ErrOpenRouterInvalidResponse
	}
	credits, usage := *payload.Data.TotalCredits, *payload.Data.TotalUsage
	if credits < 0 || usage < 0 || math.IsNaN(credits) || math.IsInf(credits, 0) || math.IsNaN(usage) || math.IsInf(usage, 0) {
		return nil, ErrOpenRouterInvalidResponse
	}
	return &OpenRouterAccountCredits{TotalCredits: credits, TotalUsage: usage}, nil
}

// FetchModels returns the full OpenRouter model catalog from /api/v1/models.
func (c *OpenRouterClient) FetchModels(ctx context.Context) ([]ProviderModel, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.baseURL+"/api/v1/models", nil)
	if err != nil {
		return nil, fmt.Errorf("openrouter: creating models request: %w", err)
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	req.Header.Set("User-Agent", "onwatch/1.0")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrOpenRouterNetworkError, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrOpenRouterUnauthorized
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, ErrOpenRouterRateLimited
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: status %d", ErrOpenRouterServerError, resp.StatusCode)
	default:
		return nil, fmt.Errorf("openrouter: unexpected models status %d", resp.StatusCode)
	}

	var payload struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			Description   string `json:"description"`
			ContextLength int    `json:"context_length"`
			Pricing       *struct {
				Prompt     string `json:"prompt"`
				Completion string `json:"completion"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&payload); err != nil {
		return nil, ErrOpenRouterInvalidResponse
	}
	out := make([]ProviderModel, 0, len(payload.Data))
	for _, m := range payload.Data {
		if m.ID == "" {
			continue
		}
		isFree := m.Pricing != nil && m.Pricing.Prompt == "0" && m.Pricing.Completion == "0"
		out = append(out, ProviderModel{
			ID:            m.ID,
			Name:          m.Name,
			Provider:      "openrouter",
			Description:   m.Description,
			ContextWindow: m.ContextLength,
			Free:          isFree,
		})
	}
	return out, nil
}

// WithOpenRouterTimeout sets a custom timeout (for testing).
func WithOpenRouterTimeout(timeout time.Duration) OpenRouterOption {
	return func(c *OpenRouterClient) {
		c.httpClient.Timeout = timeout
	}
}

// NewOpenRouterClient creates a new OpenRouter API client.
func NewOpenRouterClient(apiKey string, logger *slog.Logger, opts ...OpenRouterOption) *OpenRouterClient {
	if logger == nil {
		logger = slog.Default()
	}

	client := &OpenRouterClient{
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:          1,
				MaxIdleConnsPerHost:   1,
				ResponseHeaderTimeout: 30 * time.Second,
				IdleConnTimeout:       30 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ForceAttemptHTTP2:     true,
			},
		},
		apiKey:  apiKey,
		baseURL: "https://openrouter.ai",
		logger:  logger,
	}

	for _, opt := range opts {
		opt(client)
	}

	return client
}

// FetchUsage retrieves the current usage information from the OpenRouter API.
func (c *OpenRouterClient) FetchUsage(ctx context.Context) (*OpenRouterAuthKeyResponse, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	url := c.baseURL + "/api/v1/key"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("openrouter: creating request: %w", err)
	}

	// Set headers - OpenRouter uses Bearer token authentication
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("User-Agent", "onwatch/1.0")
	req.Header.Set("Accept", "application/json")

	// Log request (with redacted API key)
	c.logger.Debug("fetching OpenRouter usage",
		"url", url,
		"api_key", redactOpenRouterAPIKey(c.apiKey),
	)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// Check for context cancellation
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrOpenRouterNetworkError, err)
	}
	defer resp.Body.Close()

	// Log response status
	c.logger.Debug("OpenRouter usage response received",
		"status", resp.StatusCode,
	)

	// Read response body (bounded to 64KB)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return nil, fmt.Errorf("%w: reading body: %v", ErrOpenRouterInvalidResponse, err)
	}

	// Handle HTTP status codes
	switch {
	case resp.StatusCode == http.StatusOK:
		// continue
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, ErrOpenRouterUnauthorized
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, ErrOpenRouterRateLimited
	case resp.StatusCode >= 500:
		return nil, fmt.Errorf("%w: status %d", ErrOpenRouterServerError, resp.StatusCode)
	default:
		return nil, fmt.Errorf("openrouter: unexpected status code %d", resp.StatusCode)
	}

	if len(body) == 0 {
		return nil, fmt.Errorf("%w: empty response body", ErrOpenRouterInvalidResponse)
	}

	authKeyResp, err := ParseOpenRouterResponse(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOpenRouterInvalidResponse, err)
	}

	// Log usage info
	c.logger.Debug("OpenRouter usage fetched successfully",
		"usage", authKeyResp.Data.Usage,
		"usage_daily", authKeyResp.Data.UsageDaily,
		"limit", authKeyResp.Data.Limit,
		"is_free_tier", authKeyResp.Data.IsFreeTier,
	)

	return authKeyResp, nil
}

// redactOpenRouterAPIKey masks the API key for logging.
func redactOpenRouterAPIKey(key string) string {
	if key == "" {
		return "(empty)"
	}

	if len(key) < 8 {
		return "***...***"
	}

	// Show first 4 chars and last 3 chars
	return key[:4] + "***...***" + key[len(key)-3:]
}
