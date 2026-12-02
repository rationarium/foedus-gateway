// Package github makes the gateway's one GitHub call, GET /user, to learn whose
// token a request carries and which GitHub app issued it. GitHub tokens pass
// through here and are never stored.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client talks to GitHub. BaseURL and APIURL are GITHUB_URL and GITHUB_API_URL.
type Client struct {
	BaseURL  string
	APIURL   string
	ClientID string
	HTTP     *http.Client
}

// New returns a Client with a bounded request timeout.
func New(baseURL, apiURL, clientID string) *Client {
	return &Client{
		BaseURL:  strings.TrimRight(baseURL, "/"),
		APIURL:   strings.TrimRight(apiURL, "/"),
		ClientID: clientID,
		HTTP:     &http.Client{Timeout: 15 * time.Second},
	}
}

// User is the public profile fields the gateway keeps, and the id of the app
// the token was issued to, read from GitHub's x-oauth-client-id header.
type User struct {
	ID       int64  `json:"id"`
	Login    string `json:"login"`
	ClientID string `json:"-"`
}

// ErrTokenRefused is returned by User when GitHub answers 401 or 403 for the token.
var ErrTokenRefused = errors.New("github /user: token refused")

// User reads the public profile the token belongs to.
func (c *Client) User(ctx context.Context, token string) (User, error) {
	var u User
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.APIURL+"/user", nil)
	if err != nil {
		return u, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return u, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return u, ErrTokenRefused
	}
	if resp.StatusCode != http.StatusOK {
		return u, fmt.Errorf("github /user: status %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, &u); err != nil {
		return u, fmt.Errorf("github /user: %w", err)
	}
	if u.ID == 0 || u.Login == "" {
		return u, errors.New("github /user: incomplete profile")
	}
	u.ClientID = resp.Header.Get("X-OAuth-Client-Id")
	return u, nil
}
