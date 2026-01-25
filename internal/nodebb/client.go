package nodebb

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"time"
)

type Client struct {
	BaseURL   *url.URL
	HTTP      *http.Client
	UserAgent string

	csrfToken string
}

func NewClient(base string, jar http.CookieJar, timeout time.Duration, userAgent string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("nodebb base url must include scheme and host")
	}

	if jar == nil {
		jar, _ = cookiejar.New(nil)
	}

	return &Client{
		BaseURL: u,
		HTTP: &http.Client{
			Timeout: timeout,
			Jar:     jar,
		},
		UserAgent: userAgent,
	}, nil
}

func (c *Client) SetCSRF(token string) {
	c.csrfToken = token
}

// FetchCSRF verifies connectivity by fetching /api/config and reading csrf_token.
func (c *Client) FetchCSRF(ctx context.Context) (string, error) {
	u := c.BaseURL.ResolveReference(&url.URL{Path: "/api/config"})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := ioReadAllLimit(resp, 2<<20)
		return "", fmt.Errorf("GET /api/config status %d: %s", resp.StatusCode, string(body))
	}

	var cfg struct {
		CSRF string `json:"csrf_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&cfg); err != nil {
		return "", err
	}
	if cfg.CSRF == "" {
		return "", fmt.Errorf("csrf_token missing in /api/config response")
	}

	c.csrfToken = cfg.CSRF
	return cfg.CSRF, nil
}

type MeResponse struct {
	UID      int    `json:"uid"`
	Username string `json:"username"`
}

// FetchMe tries to call /api/v3/users/me to confirm authentication.
// If cookies are not valid, it will likely return a non-2xx or empty payload.
func (c *Client) FetchMe(ctx context.Context) (MeResponse, error) {
	u := c.BaseURL.ResolveReference(&url.URL{Path: "/api/v3/users/me"})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return MeResponse{}, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/json")

	// Some instances may require CSRF for API calls; if we have it, include it.
	if c.csrfToken != "" {
		req.Header.Set("x-csrf-token", c.csrfToken)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return MeResponse{}, err
	}
	defer resp.Body.Close()

	body, _ := ioReadAllLimit(resp, 2<<20)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return MeResponse{}, fmt.Errorf("GET /api/v3/users/me status %d: %s", resp.StatusCode, string(body))
	}

	var out MeResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return MeResponse{}, err
	}
	return out, nil
}

// (Optional helper you can keep for future API work)
func (c *Client) postJSON(ctx context.Context, urlStr string, payload any) ([]byte, error) {
	if c.csrfToken == "" {
		return nil, fmt.Errorf("csrf token not set; call FetchCSRF first")
	}

	buf, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-csrf-token", c.csrfToken)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := ioReadAllLimit(resp, 2<<20)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("POST %s status %d: %s", urlStr, resp.StatusCode, string(body))
	}
	return body, nil
}
