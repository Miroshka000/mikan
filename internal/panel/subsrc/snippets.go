package subsrc

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"mikan/internal/panel/store/db"
	submodel "mikan/internal/sub/model"
)

var snippetRefRe = regexp.MustCompile(`\{\{snippet:([a-z0-9][a-z0-9_-]{0,63})\}\}`)

// MaxSnippetDepth is how deep snippets may include snippets that include more. No snippet is
// blank (the API refuses one), so every reference adds at least a byte to an output capped
// at MaxTemplateSize and the fan-out of a level is bounded by the size; each level copies
// what the ones below it made, so the depth bounds the work.
const MaxSnippetDepth = 8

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

// FilterSnippetsByCore returns slug -> body for all snippets visible to core (exact core or "all").
func FilterSnippetsByCore(rows []db.SubSnippet, core string) map[string]string {
	return filterSnippetsByCore(rows, core)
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
		if len(src) > MaxTemplateSize {
			return "", submodel.TemplateErr("template_size", "")
		}
		return src, nil
	}
	return expandRec(src, snippets, map[string]bool{}, MaxTemplateSize)
}

func expandRec(src string, snippets map[string]string, stack map[string]bool, limit int) (string, error) {
	var out strings.Builder
	lines := strings.SplitAfter(src, "\n")
	for _, line := range lines {
		rem := limit - out.Len()
		if rem < 0 {
			return "", submodel.TemplateErr("template_size", "")
		}
		expanded, err := expandLine(line, snippets, stack, rem)
		if err != nil {
			return "", err
		}
		if out.Len()+len(expanded) > limit {
			return "", submodel.TemplateErr("template_size", "")
		}
		out.WriteString(expanded)
	}
	return out.String(), nil
}

func expandLine(line string, snippets map[string]string, stack map[string]bool, limit int) (string, error) {
	if !strings.Contains(line, "{{snippet:") {
		if len(line) > limit {
			return "", submodel.TemplateErr("template_size", "")
		}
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
	trimmedLeft := strings.TrimLeft(coreLine, " \t")
	indent := coreLine[:len(coreLine)-len(trimmedLeft)]
	trimmedRight := strings.TrimRight(coreLine, " \t")

	matches := snippetRefRe.FindAllStringSubmatchIndex(coreLine, -1)
	if len(matches) == 0 {
		if len(line) > limit {
			return "", submodel.TemplateErr("template_size", "")
		}
		return line, nil
	}
	// Standalone placeholder on its own indented line -> indent every non-empty line of the snippet body.
	if len(matches) == 1 && matches[0][0] == len(indent) && matches[0][1] == len(trimmedRight) {
		slug := coreLine[matches[0][2]:matches[0][3]]
		body, err := resolveSnippet(slug, snippets, stack, MaxTemplateSize)
		if err != nil {
			return "", err
		}
		body = strings.TrimRight(body, "\r\n")
		if body == "" {
			if len(nl) > limit {
				return "", submodel.TemplateErr("template_size", "")
			}
			return nl, nil
		}
		if indent == "" {
			if len(body)+len(nl) > limit {
				return "", submodel.TemplateErr("template_size", "")
			}
			return body + nl, nil
		}
		bLines := strings.Split(body, "\n")
		total := len(body) + len(nl)
		for _, bl := range bLines {
			if strings.TrimSpace(bl) != "" {
				total += len(indent)
			}
		}
		if total > limit {
			return "", submodel.TemplateErr("template_size", "")
		}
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
		literal := coreLine[last:m[0]]
		if b.Len()+len(literal) > limit {
			return "", submodel.TemplateErr("template_size", "")
		}
		b.WriteString(literal)
		slug := coreLine[m[2]:m[3]]
		body, err := resolveSnippet(slug, snippets, stack, MaxTemplateSize)
		if err != nil {
			return "", err
		}
		trimmedBody := strings.TrimRight(body, "\r\n")
		if b.Len()+len(trimmedBody) > limit {
			return "", submodel.TemplateErr("template_size", "")
		}
		b.WriteString(trimmedBody)
		last = m[1]
	}
	tail := coreLine[last:]
	if b.Len()+len(tail)+len(nl) > limit {
		return "", submodel.TemplateErr("template_size", "")
	}
	b.WriteString(tail)
	b.WriteString(nl)
	return b.String(), nil
}

func resolveSnippet(slug string, snippets map[string]string, stack map[string]bool, limit int) (string, error) {
	body, ok := snippets[slug]
	if !ok {
		return "", submodel.TemplateErr("template_snippet_unknown", slug)
	}
	if stack[slug] {
		return "", submodel.TemplateErr("template_snippet_cycle", slug)
	}
	if !strings.Contains(body, "{{snippet:") {
		if len(body) > limit {
			return "", submodel.TemplateErr("template_size", "")
		}
		return body, nil
	}
	if len(stack) >= MaxSnippetDepth {
		return "", submodel.TemplateErr("template_snippet_depth", strconv.Itoa(MaxSnippetDepth))
	}
	stack[slug] = true
	defer delete(stack, slug)
	return expandRec(body, snippets, stack, limit)
}
