package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"time"

	"golang.org/x/image/draw"
)

// Bump when the shared header treatment changes. This replaces X previews and
// changes Nostr image URLs; migrations must hold affected schedules for approval.
const xCoverDesign = "insider-watermark-2"

// Cover uploads are private and may safely retry. A failed upload must never
// silently create or publish an Article without the selected artwork.
func (x *XPublisher) prepareArticleCover(ctx context.Context, token string, payload []byte) ([]byte, error) {
	var source xArticleSource
	if err := json.Unmarshal(payload, &source); err != nil {
		return nil, errors.New("could not read the saved X Article")
	}
	if source.CoverURL != "" {
		if x.CoverImage == nil {
			return nil, errors.New("X cover uploads are unavailable")
		}
		cover, err := x.CoverImage(ctx, source.CoverURL)
		if err != nil || cover == nil {
			return nil, errors.New("could not load the X cover; upload a JPG, PNG, GIF, or WebP in Artwork & media")
		}
		data, err := xCoverJPEG(cover, source.CoverPosition)
		if err != nil {
			return nil, err
		}
		id, err := x.uploadArticleCover(ctx, token, data)
		if err != nil {
			return nil, err
		}
		source.Cover = &xArticleCover{Category: "tweet_image", ID: id}
	}
	// Only the documented X request fields leave Insider.
	return json.Marshal(source.xArticleDraft)
}

func validXCoverPosition(position string) bool {
	switch position {
	case "", "center", "top", "bottom", "left", "right":
		return true
	}
	return false
}

func xCoverJPEG(source image.Image, position string) ([]byte, error) {
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width < 1 || height < 1 || width > 8192 || height > 8192 || int64(width)*int64(height) > 16_000_000 {
		return nil, errors.New("X cover dimensions are too large; upload an image no larger than 16 megapixels")
	}
	if !validXCoverPosition(position) {
		return nil, errors.New("invalid X header crop position")
	}
	// Match the 5:2 Article header before adding the watermark. Otherwise X's
	// center crop can discard a logo placed at the bottom of a square source.
	crop := bounds
	if width*2 > height*5 {
		crop.Min.X += (width - max(1, height*5/2)) / 2
		crop.Max.X = crop.Min.X + max(1, height*5/2)
	} else {
		crop.Min.Y += (height - max(1, width*2/5)) / 2
		crop.Max.Y = crop.Min.Y + max(1, width*2/5)
	}
	switch position {
	case "top":
		crop = crop.Add(image.Pt(0, bounds.Min.Y-crop.Min.Y))
	case "bottom":
		crop = crop.Add(image.Pt(0, bounds.Max.Y-crop.Max.Y))
	case "left":
		crop = crop.Add(image.Pt(bounds.Min.X-crop.Min.X, 0))
	case "right":
		crop = crop.Add(image.Pt(bounds.Max.X-crop.Max.X, 0))
	}
	// Use exact 5:2 dimensions, at most 2000×800, and flatten transparency.
	width = max(5, min(2000, crop.Dx()/5*5))
	height = width * 2 / 5
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(canvas, canvas.Bounds(), source, crop, draw.Over, nil)
	if err := xCoverWatermark(canvas); err != nil {
		return nil, err
	}
	var result bytes.Buffer
	if err := jpeg.Encode(&result, canvas, &jpeg.Options{Quality: 90}); err != nil {
		return nil, err
	}
	if result.Len() > 5_000_000 {
		return nil, errors.New("X cover exceeds 5 MB; upload a smaller image")
	}
	return result.Bytes(), nil
}

func xCoverWatermark(canvas *image.RGBA) error {
	fonts, err := loadSocialFonts()
	if err != nil {
		return errors.New("could not load the Insider logo for the X cover")
	}
	logo := fonts.logo
	bounds := canvas.Bounds()
	// Position within the finished header, with enough inset for edge cropping.
	inset := bounds.Dx() * 3 / 100
	width := max(1, min(bounds.Dx()*22/100, bounds.Dy()*16/100*logo.Bounds().Dx()/logo.Bounds().Dy()))
	height := max(1, width*logo.Bounds().Dy()/logo.Bounds().Dx())
	mark := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(mark, mark.Bounds(), logo, logo.Bounds(), draw.Src, nil)
	box := image.Rect(bounds.Max.X-inset-width, bounds.Max.Y-inset-height, bounds.Max.X-inset, bounds.Max.Y-inset)
	draw.DrawMask(canvas, box, mark, image.Point{}, image.NewUniform(color.Alpha{A: 230}), image.Point{}, draw.Over)
	return nil
}

func (x *XPublisher) uploadArticleCover(ctx context.Context, token string, data []byte) (string, error) {
	body, err := json.Marshal(struct {
		Media    []byte `json:"media"`
		Category string `json:"media_category"`
	}{data, "tweet_image"})
	if err != nil {
		return "", err
	}
	endpoint := x.mediaEndpoint
	if endpoint == "" {
		endpoint = "https://api.x.com/2/media/upload"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", errors.New("could not prepare the X cover upload")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 30 * time.Second}
	if x.HTTP != nil {
		client = *x.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return "", errors.New("could not upload the X cover; Insider will retry")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return "", errors.New("X could not authorize the cover upload. Open Studio → X, reconnect to allow media uploads, then enable publishing")
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("X rejected the cover upload (HTTP %d); Insider will retry", response.StatusCode)
	}
	var result struct {
		Data struct {
			ID         string `json:"id"`
			Processing struct {
				State string `json:"state"`
			} `json:"processing_info"`
		} `json:"data"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if decoder.Decode(&result) != nil || ensureJSONEnd(decoder) != nil || !xPostID.MatchString(result.Data.ID) {
		return "", errors.New("X did not confirm the cover upload; Insider will retry")
	}
	if result.Data.Processing.State != "" && result.Data.Processing.State != "succeeded" {
		return "", errors.New("X has not finished processing the cover; Insider will retry")
	}
	return result.Data.ID, nil
}
