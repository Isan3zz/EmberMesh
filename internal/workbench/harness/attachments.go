package harness

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// MaxAttachmentBytes caps any single attached file or image at 20 MiB.
	MaxAttachmentBytes = 20 << 20
	// MaxInlineTextAttachmentBytes caps UTF-8 text files inlined into prompts at 256 KiB.
	MaxInlineTextAttachmentBytes = 256 << 10
	// MaxAttachmentsPerMessage caps attachments attached to a single user turn.
	MaxAttachmentsPerMessage = 10
)

// IsSupportedImageMIME reports whether mime is a natively supported vision image format.
func IsSupportedImageMIME(mime string) bool {
	switch strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0])) {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func imageMIMEByExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return ""
	}
}

func textMIMEByExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".md", ".markdown":
		return "text/markdown"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "application/yaml"
	case ".xml", ".svg":
		return "application/xml"
	case ".html", ".htm":
		return "text/html"
	case ".css":
		return "text/css"
	case ".csv":
		return "text/csv"
	default:
		return "text/plain"
	}
}

func isValidUTF8Header(header []byte, truncated bool) bool {
	if len(header) == 0 || bytes.IndexByte(header, 0) >= 0 {
		return false
	}
	if utf8.Valid(header) {
		return true
	}
	if !truncated {
		return false
	}
	// When a 512-byte probe cuts across a multi-byte UTF-8 rune (e.g. CJK), trim up to 3 trailing bytes.
	for trim := 1; trim < utf8.UTFMax && trim < len(header); trim++ {
		if utf8.Valid(header[:len(header)-trim]) {
			return true
		}
	}
	return false
}

func detectFileMIME(path string, header []byte, truncated bool) string {
	sniffed := ""
	if len(header) > 0 {
		sniffed = strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(header), ";")[0]))
	}
	if IsSupportedImageMIME(sniffed) {
		return sniffed
	}
	if extMIME := imageMIMEByExt(filepath.Ext(path)); extMIME != "" {
		return extMIME
	}
	if sniffed != "" && sniffed != "application/octet-stream" && sniffed != "text/plain" {
		return sniffed
	}
	if isValidUTF8Header(header, truncated) {
		return textMIMEByExt(filepath.Ext(path))
	}
	if sniffed != "" {
		return sniffed
	}
	return "application/octet-stream"
}

// InspectAttachment validates a local file path and returns a normalized Attachment descriptor.
func InspectAttachment(rawPath string) (Attachment, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return Attachment{}, fmt.Errorf("empty attachment path")
	}
	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return Attachment{}, fmt.Errorf("resolve attachment path: %w", err)
	}
	absPath = filepath.Clean(absPath)
	info, err := os.Stat(absPath)
	if err != nil {
		return Attachment{}, fmt.Errorf("stat attachment: %w", err)
	}
	if info.IsDir() {
		return Attachment{}, fmt.Errorf("attachment is a directory")
	}
	if info.Size() > MaxAttachmentBytes {
		return Attachment{}, fmt.Errorf("attachment exceeds 20 MiB limit")
	}

	var head [512]byte
	var n int
	if f, openErr := os.Open(absPath); openErr == nil {
		n, _ = io.ReadFull(f, head[:])
		_ = f.Close()
	}
	mimeType := detectFileMIME(absPath, head[:n], info.Size() > int64(n))
	kind := "file"
	if IsSupportedImageMIME(mimeType) {
		kind = "image"
	}
	return Attachment{
		Kind:      kind,
		Path:      absPath,
		Name:      filepath.Base(absPath),
		MimeType:  mimeType,
		SizeBytes: info.Size(),
	}, nil
}

type preparedAttachment struct {
	Attachment
	IsImage       bool
	HasInlineText bool
	InlineText    string
	ImageBase64   string
}

func readCappedBytes(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("attachment %q exceeds %d byte limit", filepath.Base(path), maxBytes)
	}
	return data, nil
}

func prepareAttachments(atts []Attachment, includeImageBase64 bool) ([]preparedAttachment, error) {
	if len(atts) == 0 {
		return nil, nil
	}
	out := make([]preparedAttachment, 0, len(atts))
	for _, raw := range atts {
		meta, err := InspectAttachment(raw.Path)
		if err != nil {
			return nil, fmt.Errorf("attachment %q: %w", raw.Name, err)
		}
		if strings.TrimSpace(raw.Name) != "" {
			meta.Name = strings.TrimSpace(raw.Name)
		}
		item := preparedAttachment{
			Attachment: meta,
			IsImage:    IsSupportedImageMIME(meta.MimeType),
		}
		if item.IsImage {
			if includeImageBase64 {
				data, rErr := readCappedBytes(meta.Path, MaxAttachmentBytes)
				if rErr != nil {
					return nil, rErr
				}
				item.ImageBase64 = base64.StdEncoding.EncodeToString(data)
			}
		} else if meta.SizeBytes <= MaxInlineTextAttachmentBytes {
			data, rErr := readCappedBytes(meta.Path, MaxInlineTextAttachmentBytes)
			if rErr == nil && bytes.IndexByte(data, 0) < 0 && utf8.Valid(data) {
				item.HasInlineText = true
				item.InlineText = string(data)
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func escapeXMLAttr(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		`"`, "&quot;",
		"<", "&lt;",
		">", "&gt;",
	)
	return r.Replace(s)
}

func formatNonImageAttachmentsText(baseText string, items []preparedAttachment) string {
	var blocks []string
	for _, item := range items {
		if item.IsImage {
			continue
		}
		name := escapeXMLAttr(item.Name)
		path := escapeXMLAttr(item.Path)
		if item.HasInlineText {
			blocks = append(blocks, fmt.Sprintf(`<attached_file name="%s" path="%s">`+"\n%s\n</attached_file>", name, path, item.InlineText))
		} else {
			mime := escapeXMLAttr(item.MimeType)
			size := strconv.FormatInt(item.SizeBytes, 10)
			blocks = append(blocks, fmt.Sprintf(`<attached_file name="%s" path="%s" mime="%s" size="%s" />`, name, path, mime, size))
		}
	}
	if len(blocks) == 0 {
		return baseText
	}
	joined := strings.Join(blocks, "\n\n")
	if strings.TrimSpace(baseText) == "" {
		return joined
	}
	return baseText + "\n\n" + joined
}

func filePathToURI(p string) string {
	slashed := filepath.ToSlash(filepath.Clean(p))
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	parts := strings.Split(slashed, "/")
	for i, seg := range parts {
		if i == 1 && len(seg) == 2 && seg[1] == ':' {
			continue // Preserve Windows drive letter C:
		}
		parts[i] = url.PathEscape(seg)
	}
	return "file://" + strings.Join(parts, "/")
}
