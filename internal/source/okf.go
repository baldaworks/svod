package source

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Page is an OKF document and its searchable fields at a pinned revision.
type Page struct {
	Path        string
	Type        string
	Title       string
	Description string
	Tags        []string
	Body        string
	Markdown    string
}

func parsePage(name string, raw []byte) (Page, bool) {
	if !utf8.Valid(raw) {
		return Page{}, false
	}
	line, rest, ok := bytes.Cut(raw, []byte("\n"))
	if !ok || string(bytes.TrimSuffix(line, []byte("\r"))) != "---" {
		return Page{}, false
	}
	frontmatter := rest
	for len(rest) > 0 {
		line, tail, more := bytes.Cut(rest, []byte("\n"))
		if string(bytes.TrimSuffix(line, []byte("\r"))) == "---" {
			end := len(frontmatter) - len(rest)
			var attrs struct {
				Type        yaml.Node
				Title       yaml.Node
				Description yaml.Node
				Tags        yaml.Node
			}
			if err := yaml.Unmarshal(frontmatter[:end], &attrs); err != nil ||
				strings.TrimSpace(yamlText(attrs.Type)) == "" {
				return Page{}, false
			}
			title := strings.TrimSpace(yamlText(attrs.Title))
			if title == "" {
				title = name
			}
			var tags []string
			if attrs.Tags.Kind == yaml.SequenceNode {
				for _, tag := range attrs.Tags.Content {
					if value := yamlText(*tag); value != "" {
						tags = append(tags, value)
					}
				}
			}
			return Page{
				Path: name, Type: strings.TrimSpace(yamlText(attrs.Type)), Title: title, Description: yamlText(attrs.Description),
				Tags: tags, Body: string(tail), Markdown: string(raw),
			}, true
		}
		if !more {
			break
		}
		rest = tail
	}
	return Page{}, false
}

func yamlText(n yaml.Node) string {
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!str" {
		return n.Value
	}
	return ""
}
