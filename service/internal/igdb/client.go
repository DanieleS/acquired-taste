// Package igdb talks to the IGDB API: a Twitch app token, fetched and renewed on its own, and
// requests paced under IGDB's limit of four a second.
package igdb

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	apiBase  = "https://api.igdb.com/v4/"
	tokenURL = "https://id.twitch.tv/oauth2/token"
	// IGDB allows 4 requests a second; a little under it leaves room for clock jitter.
	pace = 260 * time.Millisecond
)

type Client struct {
	id, secret string
	http       *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time

	slot chan struct{}
}

func New(clientID, clientSecret string) *Client {
	c := &Client{
		id:     clientID,
		secret: clientSecret,
		http:   &http.Client{Timeout: 30 * time.Second},
		slot:   make(chan struct{}),
	}
	go func() {
		t := time.NewTicker(pace)
		for range t.C {
			c.slot <- struct{}{}
		}
	}()
	return c
}

// Query POSTs an Apicalypse body to an endpoint (games, external_games…) and decodes the JSON
// answer into out. It waits for its turn, renews the token when IGDB refuses it, and backs off
// when IGDB says too many requests.
func (c *Client) Query(ctx context.Context, endpoint, body string, out any) error {
	renewed := false
	for attempt := 0; ; attempt++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.slot:
		}
		token, err := c.accessToken(ctx)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+endpoint, strings.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Client-ID", c.id)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		resp, err := c.http.Do(req)
		if err != nil {
			if attempt < 3 {
				time.Sleep(time.Duration(attempt+1) * time.Second)
				continue
			}
			return err
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return err
		}
		switch {
		case resp.StatusCode == http.StatusUnauthorized && !renewed:
			c.forgetToken()
			renewed = true
			continue
		case resp.StatusCode == http.StatusTooManyRequests && attempt < 5:
			time.Sleep(time.Duration(attempt+1) * time.Second)
			continue
		case resp.StatusCode >= 500 && attempt < 3:
			time.Sleep(time.Duration(attempt+1) * time.Second)
			continue
		case resp.StatusCode != http.StatusOK:
			return fmt.Errorf("igdb %s: HTTP %d: %s", endpoint, resp.StatusCode, truncate(string(data), 300))
		}
		return json.Unmarshal(data, out)
	}
}

func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.expires) {
		return c.token, nil
	}
	form := url.Values{
		"client_id":     {c.id},
		"client_secret": {c.secret},
		"grant_type":    {"client_credentials"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("twitch token: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("twitch token: HTTP %d: %s", resp.StatusCode, truncate(string(data), 200))
	}
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		return "", fmt.Errorf("twitch token: %w", err)
	}
	c.token = t.AccessToken
	// Renew a day early: a token lasts about two months.
	c.expires = time.Now().Add(time.Duration(t.ExpiresIn)*time.Second - 24*time.Hour)
	return c.token, nil
}

func (c *Client) forgetToken() {
	c.mu.Lock()
	c.token = ""
	c.mu.Unlock()
}

// Quote makes a string safe inside an Apicalypse double-quoted literal. IGDB has no escape for a
// double quote, so it and the backslash go.
func Quote(s string) string {
	s = strings.NewReplacer(`"`, " ", `\`, " ").Replace(s)
	return `"` + strings.Join(strings.Fields(s), " ") + `"`
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
