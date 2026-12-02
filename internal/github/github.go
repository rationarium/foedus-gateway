// Package github speaks the parts of GitHub's OAuth and REST API the gateway
// needs to learn who a request is: the web flow, the device flow relay, and
// GET /user. GitHub tokens pass through here and are never stored.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const deviceGrant = "urn:ietf:params:oauth:grant-type:device_code"

// Client talks to GitHub. BaseURL and APIURL are GITHUB_URL and GITHUB_API_URL.
type Client struct {
	BaseURL      string
	APIURL       string
	ClientID     string
	ClientSecret string
	HTTP         *http.Client
}

// New returns a Client with a bounded request timeout.
func New(baseURL, apiURL, clientID, clientSecret string) *Client {
	return &Client{
		BaseURL:      strings.TrimRight(baseURL, "/"),
		APIURL:       strings.TrimRight(apiURL, "/"),
		ClientID:     clientID,
		ClientSecret: clientSecret,
		HTTP:         &http.Client{Timeout: 15 * time.Second},
	}
}

// User is the public profile fields the gateway keeps.
type User struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

// DeviceCode is GitHub's answer to a device-flow start.
type DeviceCode struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

// OAuthError is an error code GitHub's token endpoint returned with a 200:
// authorization_pending, slow_down, expired_token, access_denied, and so on.
type OAuthError struct {
	Code        string
	Description string
}

func (e *OAuthError) Error() string {
	if e.Description != "" {
		return e.Code + ": " + e.Description
	}
	return e.Code
}

// AuthorizeURL is where the browser goes to sign in; state comes back on the
// callback. Only the public profile is requested (no scope).
func (c *Client) AuthorizeURL(state, redirectURI string) string {
	q := url.Values{}
	q.Set("client_id", c.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	return c.BaseURL + "/login/oauth/authorize?" + q.Encode()
}

// ExchangeCode trades a web-flow code for a GitHub access token.
func (c *Client) ExchangeCode(ctx context.Context, code, redirectURI string) (string, error) {
	form := url.Values{}
	form.Set("client_id", c.ClientID)
	form.Set("client_secret", c.ClientSecret)
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	return c.accessToken(ctx, form)
}

// StartDevice begins a device flow with the gateway's client id.
func (c *Client) StartDevice(ctx context.Context) (DeviceCode, error) {
	form := url.Values{}
	form.Set("client_id", c.ClientID)
	var dc DeviceCode
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	body, err := c.post(ctx, c.BaseURL+"/login/device/code", form)
	if err != nil {
		return dc, err
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return dc, &OAuthError{Code: e.Error, Description: e.Description}
	}
	if err := json.Unmarshal(body, &dc); err != nil {
		return dc, fmt.Errorf("github device code: %w", err)
	}
	if dc.DeviceCode == "" || dc.UserCode == "" {
		return dc, errors.New("github device code: incomplete response")
	}
	return dc, nil
}

// PollDevice asks GitHub whether the device has been authorized. While it has
// not, the error is an *OAuthError carrying GitHub's code.
func (c *Client) PollDevice(ctx context.Context, deviceCode string) (string, error) {
	form := url.Values{}
	form.Set("client_id", c.ClientID)
	form.Set("device_code", deviceCode)
	form.Set("grant_type", deviceGrant)
	return c.accessToken(ctx, form)
}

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
	if resp.StatusCode != http.StatusOK {
		return u, fmt.Errorf("github /user: status %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, &u); err != nil {
		return u, fmt.Errorf("github /user: %w", err)
	}
	if u.ID == 0 || u.Login == "" {
		return u, errors.New("github /user: incomplete profile")
	}
	return u, nil
}

func (c *Client) accessToken(ctx context.Context, form url.Values) (string, error) {
	body, err := c.post(ctx, c.BaseURL+"/login/oauth/access_token", form)
	if err != nil {
		return "", err
	}
	var r struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", fmt.Errorf("github access token: %w", err)
	}
	if r.Error != "" {
		return "", &OAuthError{Code: r.Error, Description: r.Description}
	}
	if r.AccessToken == "" {
		return "", errors.New("github access token: empty response")
	}
	return r.AccessToken, nil
}

func (c *Client) post(ctx context.Context, endpoint string, form url.Values) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github %s: status %d", endpoint, resp.StatusCode)
	}
	return body, nil
}
