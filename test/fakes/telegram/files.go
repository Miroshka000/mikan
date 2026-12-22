package telegram

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// file is a file as one file_id names it. Telegram gives a file a new id with every message it
// is in; what stays is its file_unique_id, and what is in it.
type file struct {
	id, unique string
	path       string
	name, mime string
	data       []byte
}

// keep stores a file under a new id; dir is its folder at Telegram (photos, documents).
func (s *Server) keep(up Upload, dir string) *file {
	sum := sha256.Sum256(up.Data)
	s.lastFile++
	n := strconv.Itoa(s.lastFile)
	f := &file{id: "file-" + n, unique: hex.EncodeToString(sum[:8]), path: dir + "/file_" + n, name: up.Name, mime: up.ContentType, data: up.Data}
	s.files[f.id] = f
	return f
}

// photo is a picture as a message has it: a small size and the whole, each a file of its own.
func (s *Server) photo(whole *file) []any {
	s.lastFile++
	small := *whole
	small.id, small.unique = "file-"+strconv.Itoa(s.lastFile), whole.unique+"s"
	s.files[small.id] = &small
	return []any{photoSize(&small, 90), photoSize(whole, 800)}
}

func photoSize(f *file, side int64) map[string]any {
	return map[string]any{"file_id": f.id, "file_unique_id": f.unique, "width": side, "height": side, "file_size": int64(len(f.data))}
}

func document(f *file) map[string]any {
	return map[string]any{"file_id": f.id, "file_unique_id": f.unique, "file_name": f.name, "mime_type": f.mime, "file_size": int64(len(f.data))}
}

// media is the file a call sends: ref is a file_id the bot has, or attach://<part>; without one
// the file is the part named after the parameter. The fake downloads nothing from an address.
func (s *Server) media(call Call, param, ref, dir string) (*file, *Refusal) {
	part := param
	if name, ok := strings.CutPrefix(ref, "attach://"); ok {
		part = name
	} else if ref != "" {
		known := s.files[ref]
		if known == nil {
			return nil, badRequest("wrong file identifier/HTTP URL specified")
		}
		return s.keep(Upload{Name: known.name, ContentType: known.mime, Data: known.data}, dir), nil
	}
	up, ok := call.Files[part]
	if !ok {
		return nil, badRequest("there is no " + param + " in the request")
	}
	return s.keep(up, dir), nil
}

// attached puts the file of a call into a message: kind is photo or document.
func (s *Server) attached(call Call, m map[string]any, kind, ref string) *Refusal {
	switch kind {
	case "photo":
		f, refused := s.media(call, kind, ref, "photos")
		if refused != nil {
			return refused
		}
		m[kind] = s.photo(f)
	case "document":
		f, refused := s.media(call, kind, ref, "documents")
		if refused != nil {
			return refused
		}
		m[kind] = document(f)
	default:
		return badRequest("the fake Telegram takes photos and documents, not " + kind)
	}
	return nil
}

func getFile(s *Server, call Call) (any, *Refusal) {
	f := s.files[call.Str("file_id")]
	if f == nil {
		return nil, badRequest("invalid file_id")
	}
	return map[string]any{"file_id": f.id, "file_unique_id": f.unique, "file_size": len(f.data), "file_path": f.path}, nil
}
