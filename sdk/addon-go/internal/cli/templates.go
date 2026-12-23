package cli

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"text/template"
)

// templates are the files of new projects by layers. A file whose name ends in .tmpl is filled in,
// between [[ and ]], as the workflow has {{ }} of its own; the others are written as they are. The
// suffix also keeps Go from taking go.mod and the .go files for its own. dot- at the start of a name
// stands for the dot, so that the files do nothing in this repository.
//
//go:embed templates
var templates embed.FS

const (
	templateSuffix = ".tmpl"
	dotPrefix      = "dot-"
)

// layers are the folders of templates a project is made of; no two have the same file.
func (b *blueprint) layers() []string {
	layers := []string{"common", path.Join(b.Lang, "common"), path.Join(b.Lang, b.Template)}
	if b.Page() {
		layers = append(layers, "ui")
	}
	if !b.Local {
		layers = append(layers, "release")
	}
	return layers
}

// files are those of the project by their paths.
func (b *blueprint) files() (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, layer := range b.layers() {
		root := path.Join("templates", layer)
		err := fs.WalkDir(templates, root, func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			text, err := templates.ReadFile(name)
			if err != nil {
				return err
			}
			target, isTemplate := strings.CutSuffix(strings.TrimPrefix(name, root+"/"), templateSuffix)
			if isTemplate {
				if text, err = b.fill(name, text); err != nil {
					return err
				}
			}
			target = undotted(target)
			if files[target] != nil {
				return fmt.Errorf("two templates make %s", target)
			}
			files[target] = text
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func (b *blueprint) fill(name string, text []byte) ([]byte, error) {
	t, err := template.New(name).Delims("[[", "]]").Parse(string(text))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := t.Execute(&out, b); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// undotted is the path a template is written to: dot-github/x is .github/x.
func undotted(name string) string {
	parts := strings.Split(name, "/")
	for i, part := range parts {
		if rest, ok := strings.CutPrefix(part, dotPrefix); ok {
			parts[i] = "." + rest
		}
	}
	return strings.Join(parts, "/")
}
