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

func (c *Client) fetchUsersPage(ctx context.Context, page int) ([]User, int, error) {
	u := c.BaseURL.ResolveReference(&url.URL{Path: "/api/users"})

	q := u.Query()
	q.Set("page", fmt.Sprintf("%d", page))
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/json")
	if c.csrfToken != "" {
		req.Header.Set("x-csrf-token", c.csrfToken)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	body, _ := ioReadAllLimit(resp, 2<<20)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("GET /api/users?page=%d status %d: %s", page, resp.StatusCode, string(body))
	}

	// NodeBB commonly returns: { "users": [ ... ] }
	var wrapper struct {
		Users []User `json:"users"`
	}
	if err := json.Unmarshal(body, &wrapper); err == nil {
		return wrapper.Users, resp.StatusCode, nil
	}

	// Fallback: in case older/custom APIs return a raw array
	var arr []User
	if err := json.Unmarshal(body, &arr); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("decode /api/users page %d: %w (body=%s)", page, err, string(body))
	}
	return arr, resp.StatusCode, nil
}

// FetchUsers calls /api/users and returns the users list.
func (c *Client) FetchUsers(ctx context.Context) ([]User, error) {
	var (
		page       = 1
		allUsers   []User
		seenUIDs   = make(map[int]struct{})
		gotAnyPage = false
	)

	for {
		users, status, err := c.fetchUsersPage(ctx, page)
		if err != nil {
			// NodeBB returns 404 when the page parameter exceeds available pages.
			// If we've already successfully grabbed previous pages, treat 404 as "done".
			if status == http.StatusNotFound && gotAnyPage {
				break
			}
			return nil, err
		}
		gotAnyPage = true

		// If the page is empty, we've reached the end
		if len(users) == 0 {
			break
		}

		// Append new users, deduplicating by UID in case NodeBB overlaps pages
		addedThisPage := 0
		for _, u := range users {
			if u.UID <= 0 {
				continue
			}
			if _, ok := seenUIDs[u.UID]; ok {
				continue
			}
			seenUIDs[u.UID] = struct{}{}
			allUsers = append(allUsers, u)
			addedThisPage++
		}

		// If we didn't add anything new on this iteration, break to prevent infinite loops
		if addedThisPage == 0 {
			break
		}

		page++
	}

	return allUsers, nil
}

// ChangePostsOwner calls the v3 write API endpoint to reassign post owners.
func (c *Client) ChangePostsOwner(ctx context.Context, pids []int, uid int) error {
	if len(pids) == 0 {
		return nil
	}
	if uid <= 0 {
		return fmt.Errorf("uid must be > 0")
	}
	if c.csrfToken == "" {
		return fmt.Errorf("csrf token not set; call FetchCSRF first")
	}

	u := c.BaseURL.ResolveReference(&url.URL{Path: "/api/v3/posts/owner"})

	payload := map[string]any{
		"pids": pids,
		"uid":  uid,
	}

	buf, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-csrf-token", c.csrfToken)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, _ := ioReadAllLimit(resp, 2<<20)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("POST /api/v3/posts/owner status %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

func (c *Client) FetchPostRaw(ctx context.Context, pid int) (string, error) {
	u := c.BaseURL.ResolveReference(&url.URL{Path: fmt.Sprintf("/api/v3/posts/%d", pid)})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/json")
	if c.csrfToken != "" {
		req.Header.Set("x-csrf-token", c.csrfToken)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, _ := ioReadAllLimit(resp, 2<<20)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("GET /api/v3/posts/%d status %d: %s", pid, resp.StatusCode, string(body))
	}

	// Common shapes:
	// { "response": { "pid": ..., "content": "..." } }
	// { "response": { "post": { "content": "..." } } }
	// { "content": "..." }
	var a struct {
		Content  string `json:"content"`
		Response struct {
			Content string `json:"content"`
			Post    struct {
				Content string `json:"content"`
			} `json:"post"`
		} `json:"response"`
	}
	if err := json.Unmarshal(body, &a); err != nil {
		return "", fmt.Errorf("decode post %d: %w", pid, err)
	}

	if a.Content != "" {
		return a.Content, nil
	}
	if a.Response.Content != "" {
		return a.Response.Content, nil
	}
	if a.Response.Post.Content != "" {
		return a.Response.Post.Content, nil
	}
	return "", fmt.Errorf("post %d: could not find content in response", pid)
}

func (c *Client) EditPostContent(ctx context.Context, pid int, content string) error {
	if c.csrfToken == "" {
		return fmt.Errorf("csrf token not set; call FetchCSRF first")
	}

	u := c.BaseURL.ResolveReference(&url.URL{Path: fmt.Sprintf("/api/v3/posts/%d", pid)})
	payload := map[string]any{
		"content": content,
	}

	buf, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-csrf-token", c.csrfToken)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, _ := ioReadAllLimit(resp, 2<<20)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("PUT /api/v3/posts/%d status %d: %s", pid, resp.StatusCode, string(body))
	}
	return nil
}

// FetchTopicAll fetches a topic and paginates through all posts via ?page=N (20 posts/page typically).
func (c *Client) FetchTopicAll(ctx context.Context, tid int) (Topic, error) {
	var (
		page       = 1
		out        Topic
		seenPIDs   = make(map[int]struct{})
		gotAnyPage = false
	)

	for {
		t, status, err := c.fetchTopicPage(ctx, tid, page)
		if err != nil {
			// Many NodeBB setups return 404 when page is out of range; treat that as "done"
			if status == http.StatusNotFound && gotAnyPage {
				break
			}
			return Topic{}, err
		}
		gotAnyPage = true

		// Initialize title/tid from first page
		if out.TID == 0 {
			out.TID = t.TID
			out.Title = t.Title
		}

		if len(t.Posts) == 0 {
			break
		}

		// Append new posts, dedupe by pid in case NodeBB overlaps pages
		addedThisPage := 0
		for _, p := range t.Posts {
			if p.PID <= 0 {
				continue
			}
			if _, ok := seenPIDs[p.PID]; ok {
				continue
			}
			seenPIDs[p.PID] = struct{}{}
			out.Posts = append(out.Posts, p)
			addedThisPage++
		}

		// If we didn't add anything new, we're done (prevents infinite loops)
		if addedThisPage == 0 {
			break
		}

		page++
	}

	return out, nil
}

// fetchTopicPage fetches a single page of topic posts using ?page=N.
func (c *Client) fetchTopicPage(ctx context.Context, tid int, page int) (Topic, int, error) {
	u := c.BaseURL.ResolveReference(&url.URL{Path: fmt.Sprintf("/api/topic/%d", tid)})

	q := u.Query()
	q.Set("page", fmt.Sprintf("%d", page))
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Topic{}, 0, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/json")
	if c.csrfToken != "" {
		req.Header.Set("x-csrf-token", c.csrfToken)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Topic{}, 0, err
	}
	defer resp.Body.Close()

	body, _ := ioReadAllLimit(resp, 8<<20)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Topic{}, resp.StatusCode, fmt.Errorf("GET /api/topic/%d?page=%d status %d: %s", tid, page, resp.StatusCode, string(body))
	}

	var t Topic
	if err := json.Unmarshal(body, &t); err != nil {
		return Topic{}, resp.StatusCode, fmt.Errorf("decode topic %d page %d: %w", tid, page, err)
	}
	return t, resp.StatusCode, nil
}
