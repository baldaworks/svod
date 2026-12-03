package semantic

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Adapted from Knowl, commit 36f6c835, store/internal/hybrid/text.go.
// PrepareQuery prepares bounded overlapping query windows in normalized Unicode.
func PrepareQuery(ctx context.Context, text, prefix string) ([]string, error) {
	const maxChunks = 4
	const chunkOverlap = 64
	if ctx == nil {
		return nil, errInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !utf8.ValidString(text) || !utf8.ValidString(prefix) {
		return nil, errInvalidInput
	}
	if len(text) > MaxSemanticBytes || len(prefix) > 256 {
		return nil, errInputLimit
	}
	text = norm.NFC.String(strings.ReplaceAll(text, "\r\n", "\n"))
	text = strings.TrimSpace(text)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	runes := []rune(text)
	result := make([]string, 0, maxChunks)
	for start := 0; start < len(runes); {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := min(start+ChunkRunes, len(runes))
		if end < len(runes) {
			for i := end - 1; i >= end-chunkOverlap; i-- {
				if unicode.IsSpace(runes[i]) {
					end = i + 1
					break
				}
			}
		}
		if chunk := strings.TrimSpace(string(runes[start:end])); chunk != "" {
			result = append(result, prefix+chunk)
			if len(result) == maxChunks {
				break
			}
		}
		if end == len(runes) {
			break
		}
		start = max(start+1, end-chunkOverlap)
	}
	if len(result) == 0 {
		return nil, errInvalidInput
	}
	return result, nil
}
