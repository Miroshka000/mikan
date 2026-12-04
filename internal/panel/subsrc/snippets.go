package subsrc

import (
	"context"
	"regexp"
	"strings"

	"mikan/internal/panel/store/db"
	submodel "mikan/internal/sub/model"
)

var snippetRefRe = regexp.MustCompile(`\{\{snippet:([a-z0-9][a-z0-9_-]{0,63})\}\}`)

// SnippetPlaceholder formats the canonical reference token inserted into sub templates.
func SnippetPlaceholder(slug string) string {
	return "{{snippet:" + slug + "}}"
}

// SnippetRefUsed reports whether template body references slug via {{snippet:slug}}.
func SnippetRefUsed(body, slug string) bool {
	return strings.Contains(body, SnippetPlaceholder(slug))
}

// LoadSnippetMap returns slug -> body for all snippets visible to core (exact core or "all").
func LoadSnippetMap(ctx context.Context, q *db.Queries, core submodel.Core) (map[string]string, error) {
	rows, err := q.ListSubSnippets(ctx)
	if err != nil {
		return nil, err
	}
	return filterSnippetsByCore(rows, string(core)), nil
}

func filterSnippetsByCore(rows []db.SubSnippet, core string) map[string]string {
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		if r.Core == "all" || r.Core == core {
			out[r.Slug] = r.Body
		}
	}
	return out
}

// ExpandSnippets substitutes {{snippet:<slug>}} references in src using snippets.
// Multi-line snippets inherit the indentation of the line containing a standalone placeholder.
func ExpandSnippets(src string, snippets map[string]string) (string, error) {
	if !strings.Contains(src, "{{snippet:") {
		return src, nil
	}
	return expandRec(src, snippets, map[string]bool{})
}

func expandRec(src string, snippets map[string]string, stack map[string]bool) (string, error) {
	var firstErr error
	var out strings.Builder
	lines := strings.SplitAfter(src, "\n")
	for _, line := range lines {
		expanded, err := expandLine(line, snippets, stack)
		if err != nil {
			firstErr = err
			break
		}
		out.WriteString(expanded)
		if out.Len() > MaxTemplateSize {
			return "", submodel.TemplateErr("template_size", "")
		}
	}
	if firstErr != nil {
		return "", firstErr
	}
	return out.String(), nil
}

func expandLine(line string, snippets map[string]string, stack map[string]bool) (string, error) {
	if !strings.Contains(line, "{{snippet:") {
		return line, nil
	}
	nl := ""
	coreLine := line
	if strings.HasSuffix(coreLine, "\r\n") {
		nl = "\r\n"
		coreLine = strings.TrimSuffix(coreLine, "\r\n")
	} else if strings.HasSuffix(coreLine, "\n") {
		nl = "\n"
		coreLine = strings.TrimSuffix(coreLine, "\n")
	}
	trimmed := strings.TrimLeft(coreLine, " \t")
	indent := coreLine[:len(coreLine)-len(trimmed)]

	matches := snippetRefRe.FindAllStringSubmatchIndex(coreLine, -1)
	if len(matches) == 0 {
		return line, nil
	}
	// Standalone placeholder on its own indented line -> indent every line of the snippet body.
	if len(matches) == 1 && matches[0][0] == len(indent) && matches[0][1] == len(coreLine) {
		slug := coreLine[matches[0][2]:matches[0][3]]
		body, err := resolveSnippet(slug, snippets, stack)
		if err != nil {
			return "", err
		}
		body = strings.TrimRight(body, "\r\n")
		if body == "" {
			return nl, nil
		}
		if indent == "" {
			return body + nl, nil
		}
		bLines := strings.Split(body, "\n")
		for i, bl := range bLines {
			if strings.TrimSpace(bl) != "" {
				bLines[i] = indent + bl
			}
		}
		return strings.Join(bLines, "\n") + nl, nil
	}

	var b strings.Builder
	last := 0
	for _, m := range matches {
		b.WriteString(coreLine[last:m[0]])
		slug := coreLine[m[2]:m[3]]
		body, err := resolveSnippet(slug, snippets, stack)
		if err != nil {
			return "", err
		}
		b.WriteString(strings.TrimRight(body, "\r\n"))
		last = m[1]
	}
	b.WriteString(coreLine[last:])
	b.WriteString(nl)
	return b.String(), nil
}

func resolveSnippet(slug string, snippets map[string]string, stack map[string]bool) (string, error) {
	body, ok := snippets[slug]
	if !ok {
		return "", submodel.TemplateErr("template_snippet_unknown", slug)
	}
	if stack[slug] {
		return "", submodel.TemplateErr("template_snippet_cycle", slug)
	}
	if !strings.Contains(body, "{{snippet:") {
		return body, nil
	}
	stack[slug] = true
	defer delete(stack, slug)
	return expandRec(body, snippets, stack)
}
