package insider

import (
	"bytes"
	"image"
	"image/draw"
	"image/jpeg"
	"net/http"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"
)

// An opaque RGB JPEG built from the existing brand assets, at Apple's minimum
// RSS artwork size. No browser font substitution or SVG support is required.
var podcastArtwork = sync.OnceValues(func() ([]byte, error) {
	fonts, err := loadSocialFonts()
	if err != nil {
		return nil, err
	}
	c := &socialCanvas{image.NewRGBA(image.Rect(0, 0, 1400, 1400)), fonts}
	c.rect(0, 0, 1400, 1400, cardInk)
	c.rect(0, 0, 1400, 18, cardOrange)
	xdraw.CatmullRom.Scale(c.RGBA, image.Rect(180, 130, 1220, 502), fonts.logo, fonts.logo.Bounds(), draw.Over, nil)
	c.circle(700, 880, 260, cardOrange)
	c.circle(700, 880, 210, cardInk)
	for r := 200; r > 100; r -= 18 {
		c.circle(700, 880, r, cardRule)
		c.circle(700, 880, r-2, cardInk)
	}
	c.center("++", fonts.bold, 150, 700, 932, cardPaper)
	c.center("PODCAST", fonts.mono, 40, 700, 1270, cardPaper)
	var buf bytes.Buffer
	err = jpeg.Encode(&buf, c.RGBA, &jpeg.Options{Quality: 94})
	return buf.Bytes(), err
})

func (s *Server) podcastArtwork(w http.ResponseWriter, r *http.Request) {
	data, err := podcastArtwork()
	if err != nil {
		s.internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeContent(w, r, "podcast-artwork.jpg", time.Time{}, bytes.NewReader(data))
}
