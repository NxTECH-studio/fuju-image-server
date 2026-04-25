// Package image decodes input images, validates icon profiles, and generates
// post variants. Output is normalised to a single format (WebP today).
package image

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"io"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // register WebP decoder

	nativewebp "github.com/HugoSmits86/nativewebp"

	"github.com/fuju/image/internal/config"
)

// Format is the on-the-wire encoded format detected on decode / used for encode.
type Format string

const (
	FormatWebP Format = "webp"
	FormatAVIF Format = "avif"
)

var (
	ErrUnsupportedFormat = errors.New("image: unsupported format")
	ErrTooLarge          = errors.New("image: payload exceeds limit")
	ErrIconViolation     = errors.New("image: icon profile violation")
)

// Decoded is the result of decoding an uploaded image.
type Decoded struct {
	Image  image.Image
	Format Format
	Width  int
	Height int
	Bytes  int64
}

// defaultMaxDecodeBytes caps decode reads when the caller passes <=0. Tuned
// for typical SNS images; bump per profile when wiring AVIF posts.
const defaultMaxDecodeBytes int64 = 32 << 20

// Decode reads at most maxBytes from r and decodes it. The detected format
// is returned alongside dimensions.
func Decode(r io.Reader, maxBytes int64) (Decoded, []byte, error) {
	if maxBytes <= 0 {
		maxBytes = defaultMaxDecodeBytes
	}
	buf, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return Decoded{}, nil, err
	}
	if int64(len(buf)) > maxBytes {
		return Decoded{}, nil, ErrTooLarge
	}

	img, formatName, err := image.Decode(bytes.NewReader(buf))
	if err != nil {
		return Decoded{}, nil, fmt.Errorf("%w: %v", ErrUnsupportedFormat, err)
	}
	f, err := normaliseFormat(formatName)
	if err != nil {
		return Decoded{}, nil, err
	}
	b := img.Bounds()
	return Decoded{
		Image:  img,
		Format: f,
		Width:  b.Dx(),
		Height: b.Dy(),
		Bytes:  int64(len(buf)),
	}, buf, nil
}

func normaliseFormat(s string) (Format, error) {
	switch s {
	case "webp":
		return FormatWebP, nil
	case "avif":
		return FormatAVIF, nil
	default:
		return "", fmt.Errorf("%w: %s", ErrUnsupportedFormat, s)
	}
}

// ValidateIcon enforces the icon profile and returns nil iff the upload
// matches every constraint.
func ValidateIcon(d Decoded, p config.IconProfile) error {
	if d.Bytes > p.MaxBytes {
		return fmt.Errorf("%w: %d > max %d", ErrIconViolation, d.Bytes, p.MaxBytes)
	}
	if !containsString(p.AllowedFormats, string(d.Format)) {
		return fmt.Errorf("%w: format %s not allowed", ErrIconViolation, d.Format)
	}
	if !containsInt(p.AllowedDims, d.Width) || !containsInt(p.AllowedDims, d.Height) {
		return fmt.Errorf("%w: dims %dx%d not allowed", ErrIconViolation, d.Width, d.Height)
	}
	if d.Width != d.Height {
		// the only supported aspect ratio for icons today
		return fmt.Errorf("%w: aspect %dx%d (need 1:1)", ErrIconViolation, d.Width, d.Height)
	}
	return nil
}

// VariantOutput is one generated post variant.
type VariantOutput struct {
	Name   string
	Format Format
	Width  int
	Height int
	Body   []byte
}

// GeneratePostVariants resizes the source image into all variants defined by
// the post profile and encodes each into the configured output format.
func GeneratePostVariants(src image.Image, p config.PostProfile) ([]VariantOutput, error) {
	out := make([]VariantOutput, 0, len(p.Variants))
	for _, v := range p.Variants {
		resized := resizeLongEdge(src, v.MaxLongEdge)
		body, format, err := encode(resized, p.OutputFormat)
		if err != nil {
			return nil, fmt.Errorf("encode variant %s: %w", v.Name, err)
		}
		b := resized.Bounds()
		out = append(out, VariantOutput{
			Name:   v.Name,
			Format: format,
			Width:  b.Dx(),
			Height: b.Dy(),
			Body:   body,
		})
	}
	return out, nil
}

// resizeLongEdge scales the image so its long edge equals maxLongEdge while
// preserving aspect ratio. Smaller images are returned untouched.
func resizeLongEdge(src image.Image, maxLongEdge int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxLongEdge && h <= maxLongEdge {
		return src
	}
	var nw, nh int
	if w >= h {
		nw = maxLongEdge
		nh = int(float64(h) * float64(maxLongEdge) / float64(w))
	} else {
		nh = maxLongEdge
		nw = int(float64(w) * float64(maxLongEdge) / float64(h))
	}
	// Float→int truncation can produce 0 for extreme aspect ratios; clamp to
	// 1px so image.NewRGBA never panics on a degenerate Rect.
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	return dst
}

func encode(img image.Image, format string) ([]byte, Format, error) {
	switch format {
	case "webp":
		var buf bytes.Buffer
		if err := nativewebp.Encode(&buf, img, &nativewebp.Options{}); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), FormatWebP, nil
	case "avif":
		// AVIF encode requires CGo; not yet wired in. Reject explicitly so the
		// failure mode is loud during config rollout.
		return nil, "", fmt.Errorf("%w: avif encode not enabled", ErrUnsupportedFormat)
	default:
		return nil, "", fmt.Errorf("%w: %s", ErrUnsupportedFormat, format)
	}
}

// ContentType returns the canonical content-type for an encoded format.
func ContentType(f Format) string {
	switch f {
	case FormatWebP:
		return "image/webp"
	case FormatAVIF:
		return "image/avif"
	}
	return "application/octet-stream"
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

func containsInt(haystack []int, needle int) bool {
	for _, n := range haystack {
		if n == needle {
			return true
		}
	}
	return false
}
