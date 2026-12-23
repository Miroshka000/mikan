package addon

import (
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/bundle"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// Option is something New does otherwise than by the environment the host gives.
type Option func(*options)

type options struct {
	manifest  []byte
	panel     string
	bootstrap string
	log       *slog.Logger
	// dirs are where the manifest and the archive of the pages are looked for, in this order.
	dirs []fs.FS
	// network is the way to the panel, nil for the real one.
	network http.RoundTripper
}

// WithManifest takes mikan.addon.json from the program itself instead of the file beside it.
func WithManifest(raw []byte) Option { return func(o *options) { o.manifest = raw } }

// WithPanel is the address of the panel for addons, host:port or a URL, instead of MIKAN_API. The
// proxy of the bot is taken to be there too when MIKAN_BOT_API does not say otherwise.
func WithPanel(address string) Option { return func(o *options) { o.panel = address } }

// WithBootstrapFile is the file with the bootstrap instead of the host's. The token of the bot is
// beside it.
func WithBootstrapFile(path string) Option { return func(o *options) { o.bootstrap = path } }

// WithLogger is the journal, instead of one of text on stderr. The credentials of the addon are cut
// out of what goes into it.
func WithLogger(log *slog.Logger) Option { return func(o *options) { o.log = log } }

func optionsOf(opts []Option) options {
	o := options{panel: session.PanelAddress(), bootstrap: session.BootstrapFile(), dirs: besideProgram()}
	for _, set := range opts {
		set(&o)
	}
	if o.log == nil {
		o.log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	o.log = slog.New(redacting{o.log.Handler()})
	return o
}

// besideProgram is the folder of the program and the working one, as go run builds the program
// into a folder of its own.
func besideProgram() []fs.FS {
	dirs := []fs.FS{os.DirFS(".")}
	if program, err := os.Executable(); err == nil {
		dirs = append([]fs.FS{os.DirFS(filepath.Dir(program))}, dirs...)
	}
	return dirs
}

func (o *options) readManifest() (*manifest.Manifest, error) {
	if o.manifest != nil {
		return manifest.Parse(o.manifest)
	}
	return fromFirst(o.dirs, bundle.ReadManifest)
}

func (o *options) readBundle(m *manifest.Manifest) (*bundle.Bundle, error) {
	return fromFirst(o.dirs, func(dir fs.FS) (*bundle.Bundle, error) { return bundle.Read(dir, m) })
}

// fromFirst is what read gives in the first of dirs that has the file.
func fromFirst[T any](dirs []fs.FS, read func(fs.FS) (*T, error)) (*T, error) {
	var missing error
	for _, dir := range dirs {
		found, err := read(dir)
		if !errors.Is(err, fs.ErrNotExist) {
			return found, err
		}
		missing = err
	}
	return nil, missing
}
