package insider

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

var cardInk = color.RGBA{5, 5, 5, 255}
var cardPaper = color.RGBA{245, 241, 232, 255}
var cardOrange = color.RGBA{255, 103, 25, 255}
var cardMuted = color.RGBA{159, 155, 147, 255}
var cardRule = color.RGBA{53, 52, 48, 255}

type socialFonts struct {
	bold, regular, mono *opentype.Font
	logo                image.Image
}

var loadSocialFonts = sync.OnceValues(func() (*socialFonts, error) {
	result := &socialFonts{}
	for path, target := range map[string]**opentype.Font{"montserrat-bold.ttf": &result.bold, "montserrat-regular.ttf": &result.regular, "ibm-plex-mono.ttf": &result.mono} {
		data, err := webFiles.ReadFile("web/static/fonts/" + path)
		if err != nil {
			return nil, err
		}
		*target, err = opentype.Parse(data)
		if err != nil {
			return nil, err
		}
	}
	data, err := webFiles.ReadFile("web/static/insider_white.png")
	if err != nil {
		return nil, err
	}
	logo, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	// Crop the existing wordmark's padding and make its black background
	// transparent. The brand artwork itself is unchanged.
	crop := image.Rect(34, 219, 616, 427)
	mark := image.NewNRGBA(image.Rect(0, 0, crop.Dx(), crop.Dy()))
	for y := 0; y < crop.Dy(); y++ {
		for x := 0; x < crop.Dx(); x++ {
			r, g, b, _ := logo.At(crop.Min.X+x, crop.Min.Y+y).RGBA()
			mark.SetNRGBA(x, y, color.NRGBA{245, 241, 232, uint8((r + g + b) / 3 >> 8)})
		}
	}
	result.logo = mark
	return result, nil
})

type socialCanvas struct {
	*image.RGBA
	fonts *socialFonts
}

func socialKindLabel(kind ContentKind) string {
	switch kind {
	case KindArticle:
		return "Article"
	case KindVideo:
		return "Video"
	case KindPodcast:
		return "Podcast"
	case KindPost:
		return "Dispatch"
	default:
		return "Insider"
	}
}

func renderSocialCard(data socialCardData, cover image.Image) ([]byte, error) {
	fonts, err := loadSocialFonts()
	if err != nil {
		return nil, err
	}
	c := &socialCanvas{image.NewRGBA(image.Rect(0, 0, socialCardWidth, socialCardHeight)), fonts}
	c.rect(0, 0, 1200, 630, cardInk)
	c.rect(0, 0, 1200, 7, cardOrange)
	xdraw.CatmullRom.Scale(c.RGBA, image.Rect(52, 33, 276, 113), fonts.logo, fonts.logo.Bounds(), draw.Over, nil)
	c.text("THE INSIDE SCOOP FROM BITCOIN++", fonts.mono, 16, 330, 81, cardMuted)
	label := strings.ToUpper(socialKindLabel(data.Kind))
	c.rect(988, 49, 160, 40, cardOrange)
	c.center(label, fonts.mono, 19, 1068, 77, cardInk)
	c.rect(52, 138, 1096, 1, cardRule)

	// A common reading area keeps headlines legible at feed size. The right
	// panel supplies a distinct visual language for each publication format.
	switch data.Kind {
	case KindPodcast:
		c.podcastArt(data, cover)
	case KindVideo:
		c.videoArt(data, cover)
	default:
		c.editorialArt(data, cover)
	}
	kicker := strings.ToUpper(data.Series)
	if data.Kind == KindPost {
		kicker = "QUICK TAKE / " + kicker
	}
	c.fitLine(kicker, fonts.mono, 17, 52, 185, 670, cardOrange)
	titleSize, lines := c.headline(data.Title, 655, 277)
	face := c.face(fonts.bold, titleSize)
	lineHeight := int(math.Ceil(titleSize * 1.09))
	baseline := 215 + face.Metrics().Ascent.Ceil()
	for _, line := range lines {
		c.drawText(line, face, 52, baseline, cardPaper)
		baseline += lineHeight
	}
	face.Close()
	bottom := baseline - lineHeight + 14
	if bottom < 463 && data.Description != "" {
		face := c.face(fonts.regular, 22)
		for _, line := range socialLines(face, data.Description, 640, 2) {
			bottom += 29
			if bottom > 529 {
				break
			}
			c.drawText(line, face, 52, bottom, cardMuted)
		}
		face.Close()
	}
	c.rect(52, 562, 1096, 1, cardRule)
	byline := data.Byline
	if byline != "" {
		byline = "By " + byline
	} else {
		byline = "bitcoin++ Insider Edition"
	}
	c.fitLine(byline, fonts.regular, 19, 52, 603, 650, cardPaper)
	c.right(strings.ToUpper(data.Host), fonts.mono, 16, 1148, 603, cardMuted)
	var output bytes.Buffer
	err = jpeg.Encode(&output, c.RGBA, &jpeg.Options{Quality: 92})
	return output.Bytes(), err
}

func (c *socialCanvas) editorialArt(data socialCardData, cover image.Image) {
	c.rect(794, 181, 354, 354, cardOrange)
	box := image.Rect(782, 169, 1136, 523)
	if cover != nil {
		c.cover(cover, box)
	} else {
		c.rect(box.Min.X, box.Min.Y, box.Dx(), box.Dy(), color.RGBA{19, 18, 17, 255})
		for x := box.Min.X; x < box.Max.X; x += 28 {
			c.rect(x, box.Min.Y, 1, box.Dy(), cardRule)
		}
		for y := box.Min.Y; y < box.Max.Y; y += 28 {
			c.rect(box.Min.X, y, box.Dx(), 1, cardRule)
		}
		c.circle(959, 346, 139, cardOrange)
		c.circle(959, 346, 111, cardInk)
		c.center("++", c.fonts.bold, 132, 959, 391, cardPaper)
		seed := sha256.Sum256([]byte(data.Title))
		for i := 0; i < 7; i++ {
			x := 810 + i*43
			h := 8 + int(seed[i]%30)
			c.rect(x, 495-h, 20, h, cardOrange)
		}
	}
	if data.Date != "" {
		c.rect(800, 185, 156, 29, cardInk)
		c.text(data.Date, c.fonts.mono, 13, 811, 205, cardPaper)
	}
}

func (c *socialCanvas) podcastArt(data socialCardData, cover image.Image) {
	c.rect(762, 155, 386, 389, cardOrange)
	if cover != nil {
		c.cover(cover, image.Rect(811, 183, 1099, 429))
	} else {
		c.circle(955, 319, 138, cardInk)
		for radius := 128; radius > 64; radius -= 11 {
			c.circle(955, 319, radius, cardRule)
			c.circle(955, 319, radius-1, cardInk)
		}
		c.circle(955, 319, 59, cardPaper)
		c.circle(955, 319, 10, cardOrange)
		c.text("SIDE", c.fonts.mono, 12, 926, 293, cardInk)
		c.text("++", c.fonts.bold, 29, 933, 359, cardInk)
	}
	seed := sha256.Sum256([]byte(data.Title))
	for i := 0; i < 35; i++ {
		h := 8 + int(seed[i%32]%40)
		c.rect(789+i*10, 474-h/2, 4, h, cardInk)
	}
	caption := "LISTEN TO THE EPISODE"
	if data.Duration != "" {
		caption = "LISTEN / " + data.Duration
	}
	c.center(caption, c.fonts.mono, 15, 955, 525, cardInk)
}

func (c *socialCanvas) videoArt(data socialCardData, cover image.Image) {
	box := image.Rect(762, 155, 1148, 544)
	if cover != nil {
		c.cover(cover, box)
	} else {
		c.rect(762, 155, 386, 389, color.RGBA{34, 25, 20, 255})
		for i := 0; i < 7; i++ {
			c.rect(780+i*52, 155, 22, 389, color.RGBA{uint8(48 + i*17), uint8(29 + i*5), 18, 255})
		}
	}
	// A subtle shade preserves the play mark against light cover artwork.
	draw.Draw(c.RGBA, box, image.NewUniform(color.RGBA{0, 0, 0, 65}), image.Point{}, draw.Over)
	c.circle(955, 344, 63, cardOrange)
	c.polygon([]image.Point{{940, 313}, {940, 375}, {986, 344}}, cardInk)
	c.rect(785, 489, 339, 33, cardInk)
	caption := "WATCH THE STORY"
	if data.Duration != "" {
		caption = "WATCH / " + data.Duration
	}
	c.center(caption, c.fonts.mono, 15, 955, 512, cardPaper)
	// Film-edge marks are decorative, with no false live indicator.
	for x := 776; x < 1140; x += 32 {
		c.rect(x, 160, 15, 4, cardPaper)
		c.rect(x, 535, 15, 4, cardPaper)
	}
}

func (c *socialCanvas) face(face *opentype.Font, size float64) font.Face {
	result, err := opentype.NewFace(face, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		panic(fmt.Sprintf("embedded social font: %v", err))
	}
	return result
}
func (c *socialCanvas) drawText(text string, face font.Face, x, y int, ink color.Color) {
	(&font.Drawer{Dst: c.RGBA, Src: image.NewUniform(ink), Face: face, Dot: fixed.P(x, y)}).DrawString(text)
}
func (c *socialCanvas) text(text string, face *opentype.Font, size float64, x, y int, ink color.Color) {
	f := c.face(face, size)
	defer f.Close()
	c.drawText(text, f, x, y, ink)
}
func (c *socialCanvas) center(text string, face *opentype.Font, size float64, x, y int, ink color.Color) {
	f := c.face(face, size)
	defer f.Close()
	c.drawText(text, f, x-font.MeasureString(f, text).Ceil()/2, y, ink)
}
func (c *socialCanvas) right(text string, face *opentype.Font, size float64, x, y int, ink color.Color) {
	f := c.face(face, size)
	defer f.Close()
	line := socialLines(f, text, 400, 1)[0]
	c.drawText(line, f, x-font.MeasureString(f, line).Ceil(), y, ink)
}
func (c *socialCanvas) fitLine(text string, face *opentype.Font, size float64, x, y, width int, ink color.Color) {
	f := c.face(face, size)
	defer f.Close()
	c.drawText(socialLines(f, text, width, 1)[0], f, x, y, ink)
}
func (c *socialCanvas) rect(x, y, w, h int, ink color.Color) {
	draw.Draw(c.RGBA, image.Rect(x, y, x+w, y+h), image.NewUniform(ink), image.Point{}, draw.Src)
}
func (c *socialCanvas) polygon(points []image.Point, ink color.Color) {
	r := vector.NewRasterizer(1200, 630)
	r.MoveTo(float32(points[0].X), float32(points[0].Y))
	for _, p := range points[1:] {
		r.LineTo(float32(p.X), float32(p.Y))
	}
	r.ClosePath()
	r.Draw(c.RGBA, c.Bounds(), image.NewUniform(ink), image.Point{})
}
func (c *socialCanvas) circle(cx, cy, radius int, ink color.RGBA) {
	for y := cy - radius - 1; y <= cy+radius+1; y++ {
		for x := cx - radius - 1; x <= cx+radius+1; x++ {
			a := math.Min(1, math.Max(0, float64(radius)+.5-math.Hypot(float64(x-cx), float64(y-cy))))
			if a == 0 || !image.Pt(x, y).In(c.Bounds()) {
				continue
			}
			old := c.RGBAAt(x, y)
			c.SetRGBA(x, y, color.RGBA{uint8(float64(ink.R)*a + float64(old.R)*(1-a)), uint8(float64(ink.G)*a + float64(old.G)*(1-a)), uint8(float64(ink.B)*a + float64(old.B)*(1-a)), 255})
		}
	}
}
func (c *socialCanvas) cover(source image.Image, box image.Rectangle) {
	bounds := source.Bounds()
	sourceRatio := float64(bounds.Dx()) / float64(bounds.Dy())
	ratio := float64(box.Dx()) / float64(box.Dy())
	if sourceRatio > ratio {
		width := int(float64(bounds.Dy()) * ratio)
		bounds.Min.X += (bounds.Dx() - width) / 2
		bounds.Max.X = bounds.Min.X + width
	} else {
		height := int(float64(bounds.Dx()) / ratio)
		bounds.Min.Y += (bounds.Dy() - height) / 2
		bounds.Max.Y = bounds.Min.Y + height
	}
	xdraw.CatmullRom.Scale(c.RGBA, box, source, bounds, draw.Over, nil)
}

func (c *socialCanvas) headline(title string, width, height int) (float64, []string) {
	for size := 64.; size >= 38; size -= 2 {
		face := c.face(c.fonts.bold, size)
		lines := socialLines(face, title, width, 0)
		face.Close()
		if len(lines)*int(math.Ceil(size*1.09)) <= height {
			return size, lines
		}
	}
	face := c.face(c.fonts.bold, 38)
	defer face.Close()
	return 38, socialLines(face, title, width, height/42)
}

// Wrap at word boundaries; split long URLs/words by rune, and truncate only
// when the title cannot fit at the minimum readable type size.
func socialLines(face font.Face, text string, width, maxLines int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		candidate := word
		if line != "" {
			candidate = line + " " + word
		}
		if font.MeasureString(face, candidate).Ceil() <= width {
			line = candidate
			continue
		}
		if line != "" {
			lines = append(lines, line)
			line = ""
		}
		for _, r := range word {
			candidate = line + string(r)
			if line != "" && font.MeasureString(face, candidate).Ceil() > width {
				lines = append(lines, line)
				line = string(r)
			} else {
				line = candidate
			}
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return []string{""}
	}
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[:maxLines]
		last := []rune(lines[maxLines-1])
		for len(last) > 0 && font.MeasureString(face, string(last)+"…").Ceil() > width {
			last = last[:len(last)-1]
		}
		lines[maxLines-1] = strings.TrimSpace(string(last)) + "…"
	}
	return lines
}
