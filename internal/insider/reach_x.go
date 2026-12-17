package insider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// X Articles publish a post_id. Its public impressions are appearances of that
// post, not unique people or evidence that the Article body was opened/read.
func (s *Server) fetchXReach(ctx context.Context, postID string) (*XReachMetrics, string) {
	if !xPostID.MatchString(postID) {
		return nil, "unavailable"
	}
	token := s.config.XUserAccessToken
	if s.xAuthorization != nil {
		var err error
		token, err = s.xAuthorization.access(ctx, false)
		if err != nil {
			return nil, "not_connected"
		}
	}
	if token == "" {
		return nil, "not_connected"
	}
	endpoint := "https://api.x.com/2/tweets/" + postID + "?tweet.fields=public_metrics"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "unavailable"
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	client := *s.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return nil, "unavailable"
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return nil, "permission_denied"
	}
	if res.StatusCode == 429 {
		return nil, "rate_limited"
	}
	if res.StatusCode != 200 {
		return nil, "unavailable"
	}
	var payload struct {
		Data struct {
			ID            string `json:"id"`
			PublicMetrics struct {
				Impressions *int64 `json:"impression_count"`
				Likes       int64  `json:"like_count"`
				Reposts     int64  `json:"retweet_count"`
				Replies     int64  `json:"reply_count"`
				Quotes      int64  `json:"quote_count"`
			} `json:"public_metrics"`
		} `json:"data"`
	}
	d := json.NewDecoder(io.LimitReader(res.Body, 1<<20))
	if d.Decode(&payload) != nil || ensureJSONEnd(d) != nil || payload.Data.ID != postID {
		return nil, "unavailable"
	}
	m := payload.Data.PublicMetrics
	if m.Impressions == nil {
		return nil, "missing_metrics"
	}
	if *m.Impressions < 0 || m.Likes < 0 || m.Reposts < 0 || m.Replies < 0 || m.Quotes < 0 {
		return nil, "unavailable"
	}
	return &XReachMetrics{Impressions: *m.Impressions, Likes: m.Likes, Reposts: m.Reposts, Replies: m.Replies, Quotes: m.Quotes}, ""
}

func xReachProblem(problem string) string {
	switch strings.TrimSpace(problem) {
	case "not_connected":
		return "Connect the publication’s X account to retrieve impressions."
	case "permission_denied":
		return "X did not grant access to these metrics. Check the app’s API access and account connection."
	case "rate_limited":
		return "X rate limit reached. Try again after the refresh interval."
	case "missing_metrics":
		return "X returned this post without an impression count."
	case "":
		return ""
	default:
		return "X metrics are temporarily unavailable."
	}
}
