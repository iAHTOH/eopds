// Package bookformat describes readable source files and extracts metadata
// and covers from formats other than FictionBook.
package bookformat

import (
	"slices"
	"strings"
)

var extensions = []string{".fb2", ".epub", ".pdf", ".djvu", ".djv", ".doc", ".docx", ".mobi", ".azw", ".azw3", ".azw8", ".kfx", ".txt", ".rtf", ".md", ".markdown"}

func Extensions() []string { return slices.Clone(extensions) }

func MIME(format string) string {
	switch strings.ToLower(strings.TrimPrefix(format, ".")) {
	case "fb2":
		return "application/x-fictionbook+xml"
	case "epub":
		return "application/epub+zip"
	case "mobi", "azw", "azw3", "azw8", "kfx":
		return "application/x-mobipocket-ebook"
	case "pdf":
		return "application/pdf"
	case "djvu", "djv":
		return "image/vnd.djvu"
	case "doc":
		return "application/msword"
	case "docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case "rtf":
		return "application/rtf"
	case "txt":
		return "text/plain"
	case "md", "markdown":
		return "text/markdown"
	case "zip":
		return "application/zip"
	default:
		return "application/octet-stream"
	}
}

func HasMetadata(format string) bool {
	switch strings.ToLower(strings.TrimPrefix(format, ".")) {
	case "epub", "docx", "pdf", "djvu", "djv":
		return true
	default:
		return false
	}
}

func HasCover(format string) bool { return HasMetadata(format) }
