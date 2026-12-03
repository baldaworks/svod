// Package semantic prepares Knowl-style embedding inputs and evidence spans.
package semantic

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"golang.org/x/text/unicode/norm"
)

// Adapted from Knowl, commit 36f6c835, store/internal/hybrid/structured.go.
const (
	ChunkRunes       = 384
	MaxChunks        = 8192
	MaxSemanticBytes = 4 << 20
)

var (
	errInvalidInput       = errors.New("invalid semantic input")
	errInputLimit         = errors.New("semantic input exceeds its limit")
	ErrProjectionCapacity = errors.New("semantic projection exceeds its passage limit")
)

// Page holds the original OKF fields used to prepare passages.
type Page struct {
	Title, Type, Description, Body, Prefix string
	Tags                                   []string
}

// PreparedText contains model inputs and their source windows.
type PreparedText struct {
	Inputs   []string
	Windows  []TextWindow
	Evidence []string
}

// TextWindow identifies byte offsets in a page or rune offsets in a query.
type TextWindow struct{ Start, End int }

// Empty page spans cite semantic metadata.
type sourceBlock struct{ start, end int }
type sourceSection struct {
	path     string
	heading  sourceBlock
	ancestry []sourceBlock
	blocks   []sourceBlock
}

// PreparePage returns passages and evidence spans in source order.
func PreparePage(ctx context.Context, page Page) (PreparedText, error) {
	var result PreparedText
	err := emitPageFields(ctx, page, func(input string, span TextWindow, evidence string) error {
		result.Inputs = append(result.Inputs, input)
		result.Windows = append(result.Windows, span)
		result.Evidence = append(result.Evidence, evidence)
		return nil
	})
	if err != nil {
		return PreparedText{}, err
	}
	return result, nil
}

// emitPageFields emits model inputs in ordinal order together with source byte spans.
// A callback error stops the traversal immediately.
func emitPageFields(ctx context.Context, page Page, yield func(string, TextWindow, string) error) error {
	if ctx == nil || yield == nil || !utf8.ValidString(page.Prefix) {
		return errInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(page.Prefix) > 256 {
		return errInputLimit
	}
	// Git snapshots expose ordinary OKF pages. Title, type, tags, description,
	// and Markdown heading ancestry supply the same page-local context as Knowl.
	fields := []string{page.Title, page.Type, strings.Join(page.Tags, "\n"), page.Description, page.Body}
	total := 0
	for _, field := range fields {
		if !utf8.ValidString(field) {
			return errInvalidInput
		}
		total += len(field)
		if total > MaxSemanticBytes {
			return errInputLimit
		}
	}
	contextText := normalizeSection(strings.Join(fields[:len(fields)-1], "\n"))
	sections := parseSections(page.Body)
	count := 0
	emit := func(input string, window TextWindow, evidence string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if count >= MaxChunks {
			return ErrProjectionCapacity
		}
		count++
		return yield(input, window, evidence)
	}
	for _, section := range sections {
		if err := ctx.Err(); err != nil {
			return err
		}
		prefix := pageContext(page.Prefix, page.Title, section, contextText)
		evidence := pageEvidence(page, section)
		if len(section.blocks) == 0 {
			if prefix != page.Prefix || section.heading.end > section.heading.start {
				window := TextWindow{Start: section.heading.start, End: section.heading.end}
				if err := emit(prefix, window, evidence(window)); err != nil {
					return err
				}
			}
			continue
		}
		var pending string
		window := TextWindow{}
		flush := func() error {
			if pending == "" {
				return nil
			}
			if err := emit(prefix+"\n"+pending, window, evidence(window)); err != nil {
				return err
			}
			pending = ""
			return nil
		}
		for _, block := range section.blocks {
			part := block
			value := normalizeSection(page.Body[part.start:part.end])
			if value == "" {
				continue
			}
			remaining := ChunkRunes - utf8.RuneCountInString(prefix) - 1
			if remaining < 1 {
				return errInputLimit
			}
			if utf8.RuneCountInString(value) > remaining {
				if err := flush(); err != nil {
					return err
				}
				for part.start < part.end {
					sub := nextSourceBlock(page.Body, part, remaining)
					part.start = sub.end
					span := TextWindow{Start: sub.start, End: sub.end}
					if err := emit(prefix+"\n"+normalizeSection(page.Body[sub.start:sub.end]), span, evidence(span)); err != nil {
						return err
					}
				}
				continue
			}
			separator := ""
			if pending != "" {
				separator = "\n"
			}
			if utf8.RuneCountInString(pending+separator+value) > remaining {
				if err := flush(); err != nil {
					return err
				}
				separator = ""
			}
			if pending == "" {
				window.Start = part.start
			}
			pending += separator + value
			window.End = part.end
		}
		if err := flush(); err != nil {
			return err
		}
	}
	return nil
}

// Keep short context intact. For verbose pages give priority to the title
// and nearest heading, then use any remaining budget for additional metadata.
func pageContext(model, title string, section sourceSection, contextText string) string {
	const contextRunes = 96
	full := strings.TrimRight(contextText+"\n"+normalizeSection(section.path), "\n")
	budget := max(contextRunes/2, contextRunes-utf8.RuneCountInString(model))
	if utf8.RuneCountInString(full) <= budget {
		return model + full
	}
	heading := section.path
	if i := strings.LastIndex(heading, " / "); i >= 0 {
		heading = heading[i+3:]
	}
	title = normalizeSection(title)
	heading = normalizeSection(heading)
	if heading != "" && title != "" {
		title = firstRunes(title, (budget-1)/2)
	}
	parts := make([]string, 0, 3)
	for _, part := range []string{title, heading, contextText} {
		if part == "" || budget < 1 {
			continue
		}
		if len(parts) > 0 {
			budget--
		}
		part = firstRunes(part, budget)
		if part != "" {
			parts = append(parts, part)
			budget -= utf8.RuneCountInString(part)
		}
	}
	return model + strings.Join(parts, "\n")
}

func firstRunes(s string, limit int) string {
	for i := range s {
		if limit <= 0 {
			return s[:i]
		}
		limit--
	}
	return s
}

func normalizeSection(text string) string {
	return norm.NFC.String(strings.ReplaceAll(text, "\r\n", "\n"))
}

func parseSections(body string) []sourceSection {
	root := parser.New().Parse([]byte(body))
	sections := []sourceSection{{}}
	var headings []string
	var levels []int
	var headingSpans []sourceBlock
	for node := root.FirstChild(); node != nil; node = node.NextSibling() {
		start := node.Pos()
		if start < 0 || start >= len(body) {
			continue
		}
		start = strings.LastIndexByte(body[:start], '\n') + 1
		end := len(body)
		if next := node.NextSibling(); next != nil && next.Pos() > start {
			end = strings.LastIndexByte(body[:next.Pos()], '\n') + 1
		}
		if heading, ok := node.(*ast.Heading); ok {
			for len(levels) > 0 && levels[len(levels)-1] >= heading.Level {
				levels, headings = levels[:len(levels)-1], headings[:len(headings)-1]
				headingSpans = headingSpans[:len(headingSpans)-1]
			}
			lineEnd := strings.IndexByte(body[start:end], '\n')
			if lineEnd < 0 {
				lineEnd = end - start
			}
			if lineEnd > 0 && body[start+lineEnd-1] == '\r' {
				lineEnd--
			}
			name := strings.TrimSpace(strings.Trim(body[start:start+lineEnd], "# \r\t"))
			levels = append(levels, heading.Level)
			headings = append(headings, name)
			span := sourceBlock{start, start + lineEnd}
			headingSpans = append(headingSpans, span)
			sections = append(sections, sourceSection{path: strings.Join(headings, " / "), heading: span, ancestry: append([]sourceBlock(nil), headingSpans...)})
			continue
		}
		end = trimBlockEnd(body, start, end)
		if end > start {
			sections[len(sections)-1].blocks = append(sections[len(sections)-1].blocks, sourceBlock{start, end})
		}
	}
	if len(sections) > 1 && len(sections[0].blocks) == 0 {
		sections = sections[1:]
	}
	return sections
}

func trimBlockEnd(body string, start, end int) int {
	for end > start && (body[end-1] == '\n' || body[end-1] == '\r') {
		end--
	}
	return end
}

func nextSourceBlock(body string, block sourceBlock, limit int) sourceBlock {
	text := firstRunes(body[block.start:block.end], limit)
	for utf8.RuneCountInString(normalizeSection(text)) > limit {
		_, n := utf8.DecodeLastRuneInString(text)
		text = text[:len(text)-n]
	}
	if block.start+len(text) < block.end {
		if line := strings.LastIndexByte(text, '\n'); line >= 0 {
			text = text[:line+1]
		}
	}
	return sourceBlock{block.start, block.start + len(text)}
}

// pageEvidence adapts Knowl's OriginalEvidence for passages materialized with
// their original page in the same transaction. Svod bounds MCP snippets to 600 runes.
func pageEvidence(page Page, section sourceSection) func(TextWindow) string {
	const maxRunes = 600
	parts := make([]string, 0, len(section.ancestry)+1)
	if page.Title != "" {
		parts = append(parts, page.Title)
	}
	for _, heading := range section.ancestry {
		parts = append(parts, page.Body[heading.start:heading.end])
	}
	prefix := strings.Join(parts, "\n\n")
	return func(span TextWindow) string {
		passage := page.Body[span.Start:span.End]
		if span.Start == section.heading.start && span.End == section.heading.end && passage != "" {
			if utf8.RuneCountInString(prefix) > maxRunes {
				return firstRunes(passage, maxRunes)
			}
			return prefix
		}
		if passage == "" {
			metadata := []string{page.Title, page.Type, strings.Join(page.Tags, "\n"), page.Description}
			return firstRunes(strings.Join(slices.DeleteFunc(metadata, func(part string) bool { return part == "" }), "\n\n"), maxRunes)
		}
		if prefix == "" || utf8.RuneCountInString(prefix)+2+utf8.RuneCountInString(passage) > maxRunes {
			return firstRunes(passage, maxRunes)
		}
		return prefix + "\n\n" + passage
	}
}
