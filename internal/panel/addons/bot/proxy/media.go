package proxy

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/bot/rules"
)

// attached begins the name of a part of the request in the place of a file.
const attached = "attach://"

// fileID is what an id of a file is made of. Anything else in its place Telegram reads as an address,
// with a scheme or without one.
var fileID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,512}$`)

// ownFiles gives a file that came in a part with the name of a parameter to that parameter.
func (r *reader) ownFiles(params map[string]any) error {
	for name := range r.files {
		if rule, ok := r.call.method.Params[name]; ok && rule.Kind == rules.KindMedia {
			params[name] = attached + name
		}
	}
	return nil
}

// allNamed refuses a file no parameter names: Telegram would not say what became of it.
func (r *reader) allNamed() error {
	for _, name := range slices.Sorted(maps.Keys(r.files)) {
		if r.files[name].as == "" {
			return r.deny(shown(name), "the file is in no parameter, name it "+attached+"<part>")
		}
	}
	return nil
}

// media reads a file in one of the ways the rule takes: a part of the request, the id of a file
// Telegram has, an address it fetches, or a placeholder of a picture the panel draws.
func (r *reader) media(path string, rule rules.Param, v any, set func(any)) (any, error) {
	s, ok := v.(string)
	if !ok {
		return nil, wrongType(path, "a string")
	}
	if name, ok := strings.CutPrefix(s, attached); ok {
		return r.part(path, rule, name)
	}
	if fileID.MatchString(s) {
		if !slices.Contains(rule.Accepts, rules.MediaFileID) {
			return nil, r.deny(path, "it takes no file_id")
		}
		return r.file(path, s)
	}
	return r.address(path, rule, s, links.UseMedia, set)
}

func (r *reader) part(path string, rule rules.Param, name string) (any, error) {
	file, ok := r.files[name]
	if !ok || !slices.Contains(rule.Accepts, rules.MediaUpload) {
		return nil, r.deny(path, "the request has no file "+shown(name)+" for it")
	}
	if file.as != "" {
		return attached + file.as, nil
	}
	return r.call.attach(file), nil
}

// file reads the id of a file.
func (r *reader) file(path string, v any) (any, error) {
	id, ok := v.(string)
	if !ok || !fileID.MatchString(id) {
		return nil, badRequest("invalid file_id in %s", path)
	}
	r.call.FileIDs = append(r.call.FileIDs, id)
	return id, nil
}

// attach takes the file along to Telegram and gives what stands for it in a parameter.
func (c *Call) attach(file *upload) string {
	file.as = "f" + strconv.Itoa(len(c.uploads))
	c.uploads = append(c.uploads, file)
	return attached + file.as
}
