package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

var errYouTubePending = errors.New("YouTube upload is progressing")
var errYouTubeReview = errors.New("YouTube publishing needs review")

const youtubeChunkBytes int64 = 8 << 20

type youtubeDeliveryProgress struct {
	Phase    string `json:"phase"`
	Uploaded int64  `json:"uploaded"`
	Total    int64  `json:"total"`
}

func youtubeDeliveryResult(u YouTubeUpload) DeliveryResult {
	payload, _ := json.Marshal(youtubeDeliveryProgress{Phase: u.State, Uploaded: u.Offset, Total: u.Bytes})
	return DeliveryResult{ExternalID: u.VideoID, Payload: payload}
}

func (d *Delivery) YouTubeProgress() string {
	if d.Destination != DestinationYouTube || (d.Status != DeliveryPending && d.Status != DeliveryProcessing) {
		return ""
	}
	var progress youtubeDeliveryProgress
	if json.Unmarshal(d.Payload, &progress) != nil {
		return ""
	}
	switch progress.Phase {
	case "uploading":
		if progress.Total > 0 {
			return fmt.Sprintf("Uploading · %.0f%%", min(100.0, max(0.0, 100*float64(progress.Uploaded)/float64(progress.Total))))
		}
	case "processing":
		return "YouTube is processing the video"
	case "publishing":
		return "Confirming public visibility"
	}
	return ""
}

func youtubeTitle(value string) string {
	var out strings.Builder
	count := 0
	for _, r := range strings.Join(strings.Fields(value), " ") {
		n := len(utf16.Encode([]rune{r}))
		if count+n > 100 {
			break
		}
		out.WriteRune(r)
		count += n
	}
	return out.String()
}
func (y *YouTubePublisher) request(ctx context.Context, method, target, token, contentType string, body io.Reader) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	response, err := y.httpClient().Do(r)
	if err != nil {
		return nil, errors.New("YouTube request interrupted; the saved upload will be checked before retrying")
	}
	return response, nil
}
func (y *YouTubePublisher) validSession(raw string) bool {
	target, err := url.Parse(raw)
	base, _ := url.Parse(y.api())
	return err == nil && target.User == nil && target.Fragment == "" && target.Scheme == base.Scheme && target.Host == base.Host && target.Path == "/upload/youtube/v3/videos"
}
func youtubeProgress(response *http.Response, total int64) (int64, string, error) {
	defer response.Body.Close()
	if response.StatusCode == 308 {
		if response.Header.Get("Range") == "" {
			return 0, "", nil
		}
		var last int64
		if _, err := fmt.Sscanf(response.Header.Get("Range"), "bytes=0-%d", &last); err != nil || last < 0 || last >= total {
			return 0, "", fmt.Errorf("%w: invalid upload offset", errYouTubeReview)
		}
		return last + 1, "", nil
	}
	if response.StatusCode == 200 || response.StatusCode == 201 {
		var video struct {
			ID string `json:"id"`
		}
		if json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&video) != nil || !youtubeVideoID.MatchString(video.ID) {
			return 0, "", fmt.Errorf("%w: missing uploaded video ID", errYouTubeReview)
		}
		return total, video.ID, nil
	}
	if response.StatusCode == 404 || response.StatusCode == 410 {
		return 0, "", fmt.Errorf("%w: upload session expired; verify the channel before starting another upload", errYouTubeReview)
	}
	return 0, "", fmt.Errorf("YouTube upload returned HTTP %d", response.StatusCode)
}

func (y *YouTubePublisher) Deliver(ctx context.Context, p *Publication, d *Delivery, canonical string) (DeliveryResult, error) {
	if y == nil || !y.Config.Enabled() || y.Store == nil {
		return DeliveryResult{}, ErrDestinationNotConfigured
	}
	if p.Kind != KindVideo || p.Media == nil || p.Media.Bytes <= 0 || !strings.HasPrefix(p.Media.MIMEType, "video/") || p.EffectiveAccess(time.Now()) != AccessPublic || p.Status != StatusPublished {
		return DeliveryResult{}, fmt.Errorf("%w: only published public videos can go to YouTube", errYouTubeReview)
	}
	ctx, cancel := context.WithTimeout(ctx, 85*time.Second)
	defer cancel()
	c, err := y.Store.YouTubeConnection(ctx)
	if errors.Is(err, ErrNotFound) {
		return DeliveryResult{}, ErrDestinationNotConfigured
	}
	if err != nil {
		return DeliveryResult{}, err
	}
	if c.ChannelID != y.Config.ChannelID {
		return DeliveryResult{}, fmt.Errorf("%w: channel connection changed", errYouTubeReview)
	}
	token, err := y.access(ctx, c)
	if err != nil {
		return DeliveryResult{}, err
	}
	description := compactSocialText(p.Dek, 2000) + "\n\nRead on bitcoin++ Insider Edition:\n" + canonical
	u, err := y.Store.YouTubeUpload(ctx, d, YouTubeUpload{Key: d.IdempotencyKey, ChannelID: c.ChannelID, Title: youtubeTitle(p.Title), Description: description, MediaURL: p.Media.URL, MIMEType: p.Media.MIMEType, Bytes: p.Media.Bytes, State: "uploading", CreatedAt: time.Now().UTC()})
	if err != nil {
		return DeliveryResult{}, err
	}
	if u.ChannelID != c.ChannelID || u.MediaURL != p.Media.URL || u.Bytes != p.Media.Bytes || u.MIMEType != p.Media.MIMEType {
		return DeliveryResult{}, fmt.Errorf("%w: source video or channel changed after uploading started", errYouTubeReview)
	}
	result := youtubeDeliveryResult(u)
	if u.State == "published" {
		return result, nil
	}
	if time.Since(u.CreatedAt) > 24*time.Hour {
		return result, fmt.Errorf("%w: upload or processing has exceeded 24 hours", errYouTubeReview)
	}
	if u.VideoID != "" {
		return y.finishVideo(ctx, p, d, &u, token)
	}
	var chunk []byte
	if u.SessionURL == "" {
		if _, _, err = y.channel(ctx, token); err != nil {
			return result, err
		}
		chunk, u.SourceETag, err = y.ReadChunk(ctx, u, 0, min(youtubeChunkBytes, u.Bytes))
		if err != nil {
			return result, err
		}
		if err = y.Store.SaveYouTubeUpload(ctx, d, u); err != nil {
			return result, err
		}
		payload, _ := json.Marshal(map[string]any{"snippet": map[string]any{"title": u.Title, "description": u.Description}, "status": map[string]any{"privacyStatus": "private", "embeddable": true}})
		r, _ := http.NewRequestWithContext(ctx, "POST", y.api()+"/upload/youtube/v3/videos?uploadType=resumable&part=snippet,status", bytes.NewReader(payload))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json; charset=UTF-8")
		r.Header.Set("X-Upload-Content-Length", strconv.FormatInt(u.Bytes, 10))
		r.Header.Set("X-Upload-Content-Type", u.MIMEType)
		response, err := y.httpClient().Do(r)
		if err != nil {
			return result, errors.New("could not start YouTube upload")
		}
		response.Body.Close()
		if response.StatusCode != 200 && response.StatusCode != 201 {
			return result, fmt.Errorf("YouTube could not start upload (HTTP %d)", response.StatusCode)
		}
		u.SessionURL = response.Header.Get("Location")
		if !y.validSession(u.SessionURL) {
			return result, fmt.Errorf("%w: invalid upload session", errYouTubeReview)
		}
		// Persist the resumable session before sending any video bytes.
		if err = y.Store.SaveYouTubeUpload(ctx, d, u); err != nil {
			return result, err
		}
	} else {
		if !y.validSession(u.SessionURL) {
			return result, fmt.Errorf("%w: invalid saved session", errYouTubeReview)
		}
		r, _ := http.NewRequestWithContext(ctx, "PUT", u.SessionURL, http.NoBody)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", u.Bytes))
		r.ContentLength = 0
		response, err := y.httpClient().Do(r)
		if err != nil {
			return result, errors.New("could not check the saved YouTube upload")
		}
		u.Offset, u.VideoID, err = youtubeProgress(response, u.Bytes)
		if err != nil {
			return result, err
		}
		if u.VideoID != "" {
			u.State = "processing"
			result.ExternalID = u.VideoID
			if err = y.Store.SaveYouTubeUpload(ctx, d, u); err != nil {
				return result, err
			}
			return youtubeDeliveryResult(u), errYouTubePending
		}
		if u.Offset >= u.Bytes {
			return youtubeDeliveryResult(u), errYouTubePending
		}
		chunk, _, err = y.ReadChunk(ctx, u, u.Offset, min(youtubeChunkBytes, u.Bytes-u.Offset))
		if err != nil {
			return result, err
		}
	}
	if len(chunk) == 0 {
		return result, errors.New("video source returned no bytes")
	}
	// Recheck the worker lease immediately before each external mutation.
	if err = y.Store.SaveYouTubeUpload(ctx, d, u); err != nil {
		return result, err
	}
	r, _ := http.NewRequestWithContext(ctx, "PUT", u.SessionURL, bytes.NewReader(chunk))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", u.MIMEType)
	r.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", u.Offset, u.Offset+int64(len(chunk))-1, u.Bytes))
	response, err := y.httpClient().Do(r)
	if err != nil {
		return result, errors.New("YouTube upload interrupted; the next attempt will resume the saved session")
	}
	previous := u.Offset
	u.Offset, u.VideoID, err = youtubeProgress(response, u.Bytes)
	if err != nil {
		return result, err
	}
	if u.Offset <= previous {
		return result, errors.New("YouTube did not acknowledge upload progress")
	}
	if u.VideoID != "" {
		u.State = "processing"
		result.ExternalID = u.VideoID
	}
	if err = y.Store.SaveYouTubeUpload(ctx, d, u); err != nil {
		return result, err
	}
	return youtubeDeliveryResult(u), errYouTubePending
}

func (y *YouTubePublisher) finishVideo(ctx context.Context, p *Publication, d *Delivery, u *YouTubeUpload, token string) (DeliveryResult, error) {
	result := youtubeDeliveryResult(*u)
	response, err := y.request(ctx, "GET", y.api()+"/youtube/v3/videos?part=status,processingDetails&id="+url.QueryEscape(u.VideoID), token, "", nil)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	var status struct {
		Items []struct {
			Status struct {
				PrivacyStatus string `json:"privacyStatus"`
				UploadStatus  string `json:"uploadStatus"`
			} `json:"status"`
			Processing struct {
				State string `json:"processingStatus"`
			} `json:"processingDetails"`
		} `json:"items"`
	}
	if response.StatusCode != 200 || json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&status) != nil {
		return result, errors.New("could not check YouTube processing")
	}
	if len(status.Items) != 1 {
		return result, fmt.Errorf("%w: uploaded video is no longer available", errYouTubeReview)
	}
	video := status.Items[0]
	if video.Status.UploadStatus == "failed" || video.Status.UploadStatus == "rejected" || video.Processing.State == "failed" || video.Processing.State == "terminated" {
		return result, fmt.Errorf("%w: YouTube could not process this video", errYouTubeReview)
	}
	if video.Status.PrivacyStatus == "public" {
		u.State = "published"
		if err = y.Store.SaveYouTubeUpload(ctx, d, *u); err != nil {
			return result, err
		}
		return result, nil
	}
	if video.Status.UploadStatus != "processed" && video.Processing.State != "succeeded" {
		return result, errYouTubePending
	}
	if u.State == "publishing" {
		return result, fmt.Errorf("%w: YouTube kept the video private; check the channel's publishing settings", errYouTubeReview)
	}
	// Verify the separate channel again before making a completed video public.
	connection, err := y.Store.YouTubeConnection(ctx)
	if err != nil || connection.ChannelID != u.ChannelID {
		return result, ErrDestinationNotConfigured
	}
	if _, _, err = y.channel(ctx, token); err != nil {
		return result, err
	}
	u.State = "publishing"
	if err = y.Store.SaveYouTubeUpload(ctx, d, *u); err != nil {
		return result, err
	}
	payload, _ := json.Marshal(map[string]any{"id": u.VideoID, "status": map[string]any{"privacyStatus": "public", "embeddable": true}})
	response, err = y.request(ctx, "PUT", y.api()+"/youtube/v3/videos?part=status", token, "application/json", bytes.NewReader(payload))
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		u.State = "processing"
		if err = y.Store.SaveYouTubeUpload(ctx, d, *u); err != nil {
			return result, err
		}
		return result, fmt.Errorf("YouTube publication returned HTTP %d", response.StatusCode)
	}
	return youtubeDeliveryResult(*u), errYouTubePending
}

func (server *Server) youtubeSourceChunk(ctx context.Context, u YouTubeUpload, offset, length int64) ([]byte, string, error) {
	if offset < 0 || length < 1 || length > youtubeChunkBytes || offset+length > u.Bytes {
		return nil, "", errors.New("invalid video source range")
	}
	base, err := url.Parse(server.config.BaseURL)
	if err != nil {
		return nil, "", err
	}
	target, err := url.Parse(u.MediaURL)
	if err != nil {
		return nil, "", err
	}
	target = base.ResolveReference(target)
	if local, ok := server.assets.(*LocalAssetStorage); ok && target.Scheme == base.Scheme && target.Host == base.Host && strings.HasPrefix(target.Path, "/media/") {
		root, err := os.OpenRoot(local.root)
		if err != nil {
			return nil, "", err
		}
		defer root.Close()
		file, err := root.Open(strings.TrimPrefix(target.Path, "/media/"))
		if err != nil {
			return nil, "", err
		}
		defer file.Close()
		stat, err := file.Stat()
		if err != nil {
			return nil, "", err
		}
		etag := fmt.Sprintf(`"%d-%d"`, stat.Size(), stat.ModTime().UnixNano())
		if stat.Size() != u.Bytes || (u.SourceETag != "" && u.SourceETag != etag) {
			return nil, "", fmt.Errorf("%w: source video changed", errYouTubeReview)
		}
		data, err := io.ReadAll(io.NewSectionReader(file, offset, length))
		if err == nil && int64(len(data)) != length {
			err = io.ErrUnexpectedEOF
		}
		return data, etag, err
	}
	if !validSocialImageURL(target) {
		return nil, "", errors.New("invalid video source URL")
	}
	client := newSocialImageClient()
	client.Timeout = 45 * time.Second
	r, _ := http.NewRequestWithContext(ctx, "GET", target.String(), nil)
	r.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+length-1))
	r.Header.Set("Accept-Encoding", "identity")
	if u.SourceETag != "" {
		r.Header.Set("If-Match", u.SourceETag)
	}
	response, err := client.Do(r)
	if err != nil {
		return nil, "", errors.New("video source is unavailable")
	}
	defer response.Body.Close()
	defer client.CloseIdleConnections()
	if response.StatusCode == 412 {
		return nil, "", fmt.Errorf("%w: source video changed", errYouTubeReview)
	}
	var start, end, total int64
	if response.StatusCode == 206 {
		if _, err := fmt.Sscanf(response.Header.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &total); err != nil || start != offset || end != offset+length-1 || total != u.Bytes {
			return nil, "", errors.New("video source returned the wrong byte range")
		}
	} else if response.StatusCode != 200 || offset != 0 || length != u.Bytes || response.ContentLength != u.Bytes {
		return nil, "", errors.New("video source must support HTTP byte ranges")
	}
	etag := response.Header.Get("ETag")
	if etag == "" || strings.HasPrefix(etag, "W/") || (u.SourceETag != "" && u.SourceETag != etag) {
		return nil, "", errors.New("video source needs a stable ETag")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, length+1))
	if err == nil && int64(len(data)) != length {
		err = io.ErrUnexpectedEOF
	}
	return data, etag, err
}
