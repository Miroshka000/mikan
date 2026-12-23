package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/tgtext"
)

const contentBinary = "application/octet-stream"

// The calls with files that are in progress at once: of one installation and of them all. Each takes
// up to rules.Limits.UploadBytes of the disk until it is over.
const (
	maxUploads     = 4
	maxUploadsEach = 2
)

const (
	// maxWorks are the calls of an installation that work with the database at once, as many as the API
	// takes (api.addonCallsAtOnce): with those it leaves the other addons connections of their pool
	// (store.ForAddon). A wait for an update, for the turn of a chat or for Telegram is no such work.
	maxWorks = 3
	// maxDirects are the calls of an installation that are at Telegram past the outbox at once: answers to
	// presses for the most part, a tenth of a second each.
	maxDirects = 32
	// slotWait is how long a call waits to be one of maxWorks or of maxDirects, and a large body to be decoded
	// (Parser.large). worksLimit and largeLimit name them in a refusal, as the API does.
	slotWait   = 5 * time.Second
	worksLimit = "calls_at_once"
	largeLimit = "large_bodies"
)

// upload is a file of a call.
type upload struct {
	// name and contentType are written anew: Telegram shows the one and looks past the other.
	name, contentType string
	// as is the part it goes to Telegram in, "" while no parameter names it.
	as      string
	content *io.SectionReader
}

// picture is a file of the panel's own: a QR code it drew.
func picture(png []byte) *upload {
	return &upload{name: "qr.png", contentType: "image/png", content: section(png)}
}

func section(b []byte) *io.SectionReader {
	return io.NewSectionReader(bytes.NewReader(b), 0, int64(len(b)))
}

// maxFileName bounds the name of a file, in characters, its extension kept.
const maxFileName = 128

// fileName is the name of a file as a person may see it: the last of its path, without what is
// invisible or turns a text around.
func fileName(given string) string {
	given = strings.ToValidUTF8(given, "")
	given = given[strings.LastIndexAny(given, `/\`)+1:]
	name := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, tgtext.Clean(given)))
	if n := utf8.RuneCountInString(name); n > maxFileName {
		ext := []rune(path.Ext(name))
		ext = ext[:min(len(ext), maxFileName/2)]
		name = string([]rune(name)[:maxFileName-len(ext)]) + string(ext)
	}
	if strings.Trim(name, ".") == "" {
		return "file"
	}
	return name
}

// spool keeps the files of a call in one file on the disk, one after another. That file is there from
// the first of them to close.
type spool struct {
	dir  string
	file *os.File
	size int64
}

func (s *spool) add(from io.Reader) (*io.SectionReader, error) {
	if s.file == nil {
		file, err := os.CreateTemp(s.dir, "call-*")
		if err != nil {
			return nil, err
		}
		s.file = file
	}
	n, err := io.Copy(s.file, from)
	if err != nil {
		return nil, err
	}
	s.size += n
	return io.NewSectionReader(s.file, s.size-n, n), nil
}

func (s *spool) close() error {
	if s.file == nil {
		return nil
	}
	file := s.file
	s.file = nil
	return errors.Join(file.Close(), os.Remove(file.Name())) //nolint:gosec // G703: the name is os.CreateTemp's
}

// slots lets in so many calls at once: of one installation and of them all.
type slots struct {
	all  chan struct{}
	each int
	mu   sync.Mutex
	of   map[string]*lane // by installation, while it has a call here
}

// lane are the slots of one installation; calls are those that have one or wait for it.
type lane struct {
	free  chan struct{}
	calls int
}

func newSlots(all, each int) *slots {
	return &slots{all: make(chan struct{}, all), each: each, of: map[string]*lane{}}
}

// within is take for no longer than slotWait: then the refusal is 429 with the name of the limit.
func (s *slots) within(ctx context.Context, iid, limit string) (release func(), err error) {
	ctx, cancel := context.WithTimeoutCause(ctx, slotWait, refusalOf(v3auth.RateLimitedProblem(limit, spec.LangEn), time.Second))
	defer cancel()
	return s.take(ctx, iid)
}

// take waits for a slot of the installation iid. The error is the cause ctx ended with.
func (s *slots) take(ctx context.Context, iid string) (release func(), err error) {
	l := s.enter(iid)
	// First its own: waiting here it takes no slot from the others.
	select {
	case l.free <- struct{}{}:
	case <-ctx.Done():
		s.leave(iid, l)
		return nil, context.Cause(ctx)
	}
	select {
	case s.all <- struct{}{}:
	case <-ctx.Done():
		<-l.free
		s.leave(iid, l)
		return nil, context.Cause(ctx)
	}
	return func() {
		<-s.all
		<-l.free
		s.leave(iid, l)
	}, nil
}

func (s *slots) enter(iid string) *lane {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.of[iid]
	if l == nil {
		l = &lane{free: make(chan struct{}, s.each)}
		s.of[iid] = l
	}
	l.calls++
	return l
}

func (s *slots) leave(iid string, l *lane) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.calls--; l.calls == 0 {
		delete(s.of, iid)
	}
}

// emptied makes dir, which only a Parser writes to, and drops what a panel that did not stop in order
// has left there.
func emptied(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("proxy: empty the folder of uploads: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("proxy: make the folder of uploads: %w", err)
	}
	return nil
}
