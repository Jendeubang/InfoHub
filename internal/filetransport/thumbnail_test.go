package filetransport

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type errReadCloser struct {
	err error
}

func (e errReadCloser) Read([]byte) (int, error) { return 0, e.err }
func (e errReadCloser) Close() error             { return nil }

func makeTestJPEG(t *testing.T, w, h int, quality int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{
				R: uint8((x * 7) % 255),
				G: uint8((y * 11) % 255),
				B: uint8(((x + y) * 5) % 255),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func injectExifOrientation(t *testing.T, jpegData []byte, orientation uint16) []byte {
	t.Helper()
	if len(jpegData) < 2 || jpegData[0] != 0xFF || jpegData[1] != 0xD8 {
		t.Fatal("invalid jpeg header")
	}
	// 构造小端 TIFF IFD0，包含 Orientation(0x0112) 一条记录。
	var tiff bytes.Buffer
	tiff.WriteString("II")
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x002A))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(1))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x0112))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(3))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(1))
	_ = binary.Write(&tiff, binary.LittleEndian, orientation)
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0))

	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	segLen := uint16(len(payload) + 2)

	var out bytes.Buffer
	out.Write(jpegData[:2])
	out.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&out, binary.BigEndian, segLen)
	out.Write(payload)
	out.Write(jpegData[2:])
	return out.Bytes()
}

func TestClampThumbWidth(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", DefaultThumbMaxDim},
		{"  ", DefaultThumbMaxDim},
		{"abc", DefaultThumbMaxDim},
		{"0", DefaultThumbMaxDim},
		{"-100", DefaultThumbMaxDim},
		{"16", MinThumbMaxDim},
		{"480", 480},
		{"320", 320},
		{"4000", MaxThumbMaxDim},
	}
	for _, tc := range cases {
		if got := ClampThumbWidth(tc.in); got != tc.want {
			t.Errorf("ClampThumbWidth(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestServeThumbnailResizesAndSetsHeaders(t *testing.T) {
	raw := makeTestJPEG(t, 1600, 1200, 92)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/files?thumb=1&w=480", nil)
	opts := Options{
		Filename:     "photo.jpg",
		CacheControl: "private, max-age=3600",
		CacheKey:     "test-resize:10000:photo.jpg",
	}

	if err := ServeThumbnail(rec, req, io.NopCloser(bytes.NewReader(raw)), opts, 480); err != nil {
		t.Fatalf("ServeThumbnail: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("Content-Type = %q, want image/jpeg", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=3600" {
		t.Fatalf("Cache-Control = %q, want private, max-age=3600", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("ETag must be set")
	}

	decoded, err := jpeg.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode thumbnail: %v", err)
	}
	b := decoded.Bounds()
	if b.Dx() != 480 || b.Dy() != 360 {
		t.Fatalf("thumb dimensions = %dx%d, want 480x360", b.Dx(), b.Dy())
	}
	if len(rec.Body.Bytes()) >= len(raw) {
		t.Fatalf("thumb size %d should be smaller than source %d", len(rec.Body.Bytes()), len(raw))
	}

	// 验证 If-None-Match 命中 304。
	rec304 := httptest.NewRecorder()
	req304 := httptest.NewRequest(http.MethodGet, "/files?thumb=1&w=480", nil)
	req304.Header.Set("If-None-Match", etag)
	if err := ServeThumbnail(rec304, req304, errReadCloser{err: io.ErrUnexpectedEOF}, opts, 480); err != nil {
		t.Fatalf("ServeThumbnail 304: %v", err)
	}
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304", rec304.Code)
	}
	if rec304.Body.Len() != 0 {
		t.Fatalf("304 body length = %d, want 0", rec304.Body.Len())
	}

	// 验证命中缓存时不再读取 reader。
	recCached := httptest.NewRecorder()
	reqCached := httptest.NewRequest(http.MethodGet, "/files?thumb=1&w=480", nil)
	if err := ServeThumbnail(recCached, reqCached, errReadCloser{err: io.ErrUnexpectedEOF}, opts, 480); err != nil {
		t.Fatalf("ServeThumbnail cached: %v", err)
	}
	if recCached.Code != http.StatusOK || !bytes.Equal(recCached.Body.Bytes(), rec.Body.Bytes()) {
		t.Fatalf("cached response mismatch: status=%d len=%d", recCached.Code, recCached.Body.Len())
	}
}

func TestServeThumbnailAppliesExifOrientation6(t *testing.T) {
	base := makeTestJPEG(t, 400, 200, 90)
	oriented := injectExifOrientation(t, base, 6)
	if got := readJPEGOrientation(oriented); got != 6 {
		t.Fatalf("readJPEGOrientation = %d, want 6", got)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/files?thumb=1&w=480", nil)
	opts := Options{Filename: "portrait.jpg", CacheControl: "private, max-age=3600"}
	if err := ServeThumbnail(rec, req, io.NopCloser(bytes.NewReader(oriented)), opts, 480); err != nil {
		t.Fatalf("ServeThumbnail: %v", err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode oriented thumbnail: %v", err)
	}
	b := decoded.Bounds()
	if b.Dx() != 200 || b.Dy() != 400 {
		t.Fatalf("oriented dimensions = %dx%d, want 200x400", b.Dx(), b.Dy())
	}
}

func TestServeThumbnailFallsBackForNonImage(t *testing.T) {
	payload := "<svg xmlns='http://www.w3.org/2000/svg'></svg>"
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/files?thumb=1", nil)
	opts := Options{Filename: "icon.svg", CacheControl: "private, max-age=3600"}

	if err := ServeThumbnail(rec, req, io.NopCloser(strings.NewReader(payload)), opts, 480); err != nil {
		t.Fatalf("ServeThumbnail fallback: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != payload {
		t.Fatalf("body = %q, want %q", rec.Body.String(), payload)
	}
}
