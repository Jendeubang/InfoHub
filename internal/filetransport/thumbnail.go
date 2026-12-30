package filetransport

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// DefaultThumbMaxDim 画廊缩略图默认最长边像素。
	DefaultThumbMaxDim = 480
	// MinThumbMaxDim 允许请求的最小缩略图最长边像素。
	MinThumbMaxDim = 64
	// MaxThumbMaxDim 允许请求的最大缩略图最长边像素。
	MaxThumbMaxDim = 1200

	maxThumbSourceBytes      = 20 << 20
	thumbJPEGQuality         = 78
	thumbPassthroughMaxBytes = 80 * 1024
	thumbCacheMaxBytes       = 12 << 20
	thumbCacheMaxEntries     = 256
	thumbCacheMaxItemBytes   = 1 << 20
	defaultThumbCacheControl = "private, max-age=3600"
)

type cachedThumb struct {
	key         string
	data        []byte
	contentType string
	etag        string
}

type thumbLRUCache struct {
	mu         sync.Mutex
	ll         *list.List
	items      map[string]*list.Element
	totalBytes int
	maxBytes   int
	maxEntries int
}

func newThumbLRUCache(maxBytes, maxEntries int) *thumbLRUCache {
	return &thumbLRUCache{
		ll:         list.New(),
		items:      make(map[string]*list.Element),
		maxBytes:   maxBytes,
		maxEntries: maxEntries,
	}
}

func (c *thumbLRUCache) get(key string) (*cachedThumb, bool) {
	if key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.ll.MoveToFront(elem)
	return elem.Value.(*cachedThumb), true
}

func (c *thumbLRUCache) put(entry *cachedThumb) {
	if entry == nil || entry.key == "" || len(entry.data) == 0 || len(entry.data) > thumbCacheMaxItemBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[entry.key]; ok {
		old := elem.Value.(*cachedThumb)
		c.totalBytes -= len(old.data)
		elem.Value = entry
		c.totalBytes += len(entry.data)
		c.ll.MoveToFront(elem)
	} else {
		elem := c.ll.PushFront(entry)
		c.items[entry.key] = elem
		c.totalBytes += len(entry.data)
	}
	for c.ll.Len() > c.maxEntries || c.totalBytes > c.maxBytes {
		back := c.ll.Back()
		if back == nil {
			break
		}
		old := back.Value.(*cachedThumb)
		c.ll.Remove(back)
		delete(c.items, old.key)
		c.totalBytes -= len(old.data)
	}
}

var defaultThumbCache = newThumbLRUCache(thumbCacheMaxBytes, thumbCacheMaxEntries)

// ClampThumbWidth 将前端传入的缩略图尺寸参数规范化并夹紧到安全范围。
func ClampThumbWidth(raw string) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultThumbMaxDim
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n <= 0 {
		return DefaultThumbMaxDim
	}
	if n < MinThumbMaxDim {
		return MinThumbMaxDim
	}
	if n > MaxThumbMaxDim {
		return MaxThumbMaxDim
	}
	return n
}

func clampThumbDim(maxDim int) int {
	if maxDim <= 0 {
		return DefaultThumbMaxDim
	}
	if maxDim < MinThumbMaxDim {
		return MinThumbMaxDim
	}
	if maxDim > MaxThumbMaxDim {
		return MaxThumbMaxDim
	}
	return maxDim
}

type multiReadCloser struct {
	io.Reader
	closer io.Closer
}

func (m multiReadCloser) Close() error {
	if m.closer == nil {
		return nil
	}
	return m.closer.Close()
}

// ServeThumbnail 生成并流式返回缩放后的缩略图；支持 EXIF 方向矫正、有界 LRU 内存缓存、
// 私有浏览器缓存与 ETag/304。若图片超过大小上限或无法解码，则优雅回退至原样 Serve。
func ServeThumbnail(w http.ResponseWriter, r *http.Request, reader io.ReadCloser, options Options, maxDim int) error {
	maxDim = clampThumbDim(maxDim)
	cacheKey := ""
	if options.CacheKey != "" {
		cacheKey = options.CacheKey + ":" + strconv.Itoa(maxDim)
		if entry, ok := defaultThumbCache.get(cacheKey); ok {
			_ = reader.Close()
			return writeThumbnailResponse(w, r, entry, options)
		}
	}

	raw, err := io.ReadAll(io.LimitReader(reader, maxThumbSourceBytes+1))
	if err != nil {
		_ = reader.Close()
		return err
	}
	if len(raw) > maxThumbSourceBytes {
		combined := multiReadCloser{
			Reader: io.MultiReader(bytes.NewReader(raw), reader),
			closer: reader,
		}
		return Serve(w, r, combined, options)
	}
	_ = reader.Close()

	thumbBytes, contentType, ok := encodeThumbnail(raw, maxDim)
	if !ok {
		return Serve(w, r, io.NopCloser(bytes.NewReader(raw)), options)
	}

	entry := &cachedThumb{
		key:         cacheKey,
		data:        thumbBytes,
		contentType: contentType,
		etag:        computeThumbETag(thumbBytes),
	}
	if cacheKey != "" {
		defaultThumbCache.put(entry)
	}
	return writeThumbnailResponse(w, r, entry, options)
}

func encodeThumbnail(raw []byte, maxDim int) ([]byte, string, bool) {
	orientation := readJPEGOrientation(raw)
	src, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", false
	}
	bounds := src.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, "", false
	}

	maxSide := srcW
	if srcH > maxSide {
		maxSide = srcH
	}
	if maxSide <= maxDim && len(raw) <= thumbPassthroughMaxBytes && orientation == 1 && format == "jpeg" {
		return raw, "image/jpeg", true
	}

	oriented := applyOrientation(src, orientation)
	ob := oriented.Bounds()
	ow, oh := ob.Dx(), ob.Dy()
	dstW, dstH := fitWithin(ow, oh, maxDim)

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	// 预先铺白底，防止带透明通道的 PNG/WebP 转为 JPEG 后背景发黑。
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	if dstW == ow && dstH == oh {
		xdraw.Draw(dst, dst.Bounds(), oriented, ob.Min, xdraw.Over)
	} else {
		xdraw.BiLinear.Scale(dst, dst.Bounds(), oriented, ob, xdraw.Over, nil)
	}

	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: thumbJPEGQuality}); err != nil {
		return nil, "", false
	}
	return out.Bytes(), "image/jpeg", true
}

func fitWithin(w, h, maxDim int) (int, int) {
	if w <= 0 || h <= 0 {
		return 1, 1
	}
	if w <= maxDim && h <= maxDim {
		return w, h
	}
	if w >= h {
		nh := h * maxDim / w
		if nh < 1 {
			nh = 1
		}
		return maxDim, nh
	}
	nw := w * maxDim / h
	if nw < 1 {
		nw = 1
	}
	return nw, maxDim
}

func computeThumbETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `W/"thumb-` + hex.EncodeToString(sum[:8]) + `"`
}

func matchETag(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" || etag == "" {
		return false
	}
	target := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, part := range strings.Split(ifNoneMatch, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" {
			return true
		}
		if strings.TrimPrefix(cand, "W/") == target {
			return true
		}
	}
	return false
}

func writeThumbnailResponse(w http.ResponseWriter, r *http.Request, entry *cachedThumb, options Options) error {
	cacheControl := options.CacheControl
	if cacheControl == "" {
		cacheControl = defaultThumbCacheControl
	}
	contentType := entry.contentType
	if contentType == "" {
		contentType = "image/jpeg"
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("ETag", entry.etag)
	if options.Filename != "" {
		w.Header().Set("Content-Disposition",
			mime.FormatMediaType("inline", map[string]string{"filename": filepath.Base(options.Filename)}))
	} else {
		w.Header().Set("Content-Disposition", "inline")
	}

	if matchETag(r.Header.Get("If-None-Match"), entry.etag) {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}

	w.Header().Set("Content-Length", strconv.Itoa(len(entry.data)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return nil
	}
	_, err := w.Write(entry.data)
	return err
}

// readJPEGOrientation 解析 JPEG APP1 EXIF IFD0 中的 Orientation 标签 (0x0112)。
// 非 JPEG、缺失或损坏时返回 1（不旋转）。
func readJPEGOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	pos := 2
	for pos < len(data) {
		for pos < len(data) && data[pos] != 0xFF {
			pos++
		}
		for pos < len(data) && data[pos] == 0xFF {
			pos++
		}
		if pos >= len(data) {
			return 1
		}
		marker := data[pos]
		pos++
		// EOI 或 SOS 之后是图像压缩流，不再有元数据段。
		if marker == 0xD9 || marker == 0xDA {
			return 1
		}
		// 无长度字段的独立标记。
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			continue
		}
		if pos+2 > len(data) {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(data) {
			return 1
		}
		payload := data[pos+2 : pos+segLen]
		if marker == 0xE1 && len(payload) > 6 && string(payload[:6]) == "Exif\x00\x00" {
			return parseTIFFOrientation(payload[6:])
		}
		pos += segLen
	}
	return 1
}

func parseTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch {
	case tiff[0] == 'I' && tiff[1] == 'I' && tiff[2] == 0x2A && tiff[3] == 0x00:
		order = binary.LittleEndian
	case tiff[0] == 'M' && tiff[1] == 'M' && tiff[2] == 0x00 && tiff[3] == 0x2A:
		order = binary.BigEndian
	default:
		return 1
	}
	ifdOffset := int(order.Uint32(tiff[4:8]))
	if ifdOffset < 0 || ifdOffset+2 > len(tiff) {
		return 1
	}
	count := int(order.Uint16(tiff[ifdOffset : ifdOffset+2]))
	entryPos := ifdOffset + 2
	for i := 0; i < count; i++ {
		if entryPos+12 > len(tiff) {
			return 1
		}
		tag := order.Uint16(tiff[entryPos : entryPos+2])
		typ := order.Uint16(tiff[entryPos+2 : entryPos+4])
		valCount := order.Uint32(tiff[entryPos+4 : entryPos+8])
		if tag == 0x0112 && typ == 3 && valCount >= 1 {
			v := int(order.Uint16(tiff[entryPos+8 : entryPos+10]))
			if v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
		entryPos += 12
	}
	return 1
}

func applyOrientation(src image.Image, orientation int) image.Image {
	if orientation <= 1 || orientation > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	var dst *image.NRGBA
	if orientation >= 5 {
		dst = image.NewNRGBA(image.Rect(0, 0, h, w))
	} else {
		dst = image.NewNRGBA(image.Rect(0, 0, w, h))
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.At(b.Min.X+x, b.Min.Y+y)
			switch orientation {
			case 2: // 水平翻转
				dst.Set(w-1-x, y, c)
			case 3: // 旋转 180°
				dst.Set(w-1-x, h-1-y, c)
			case 4: // 垂直翻转
				dst.Set(x, h-1-y, c)
			case 5: // 转置
				dst.Set(y, x, c)
			case 6: // 顺时针旋转 90°
				dst.Set(h-1-y, x, c)
			case 7: // 反对角转置
				dst.Set(h-1-y, w-1-x, c)
			case 8: // 逆时针旋转 90°
				dst.Set(y, w-1-x, c)
			}
		}
	}
	return dst
}
