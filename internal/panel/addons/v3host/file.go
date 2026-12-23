package v3host

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

// hostFile is one of the files the host writes, as the panel read it last.
type hostFile[T any] struct {
	path  string
	limit int
	parse func(data []byte) (T, []fault, error)
	// value is what the file said when it was last read, the zero value where there was none.
	value T
	// known: the file was read once, or found not to be there. One that never read says nothing.
	known bool
	// seen is what was at path at the last look, the hash of its bytes or why there were none: the
	// same is neither read nor told of in the log again.
	seen string
}

// fault is an entry of a file that is not used as it is, and why.
type fault struct {
	entry string
	err   error
}

// read looks at the file and tells whether it says something new. One that does not read changes
// nothing, and the log says why, once.
func (f *hostFile[T]) read(log *slog.Logger) bool {
	data, err := readFile(f.path, f.limit)
	seen := sight(data, err)
	if seen == f.seen {
		return false
	}
	f.seen = seen
	var value T
	var faults []fault
	if err == nil {
		value, faults, err = f.parse(data)
	}
	name := filepath.Base(f.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Warn("addons v3: a file of the host does not read, what it said before holds", "file", name, "err", err)
		return false
	}
	for _, x := range faults {
		log.Warn("addons v3: an entry of a file of the host is not sound", "file", name, "entry", x.entry, "err", x.err)
	}
	f.value, f.known = value, true
	return true
}

// sight tells one content of a file from another, and from none.
func sight(data []byte, err error) string {
	if err != nil {
		return err.Error()
	}
	sum := sha256.Sum256(data)
	return string(sum[:])
}

// readFile is the file at path, up to a byte past limit: decode refuses one that long.
func readFile(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, int64(limit)+1))
}

// decode reads data, a file of the host of limit bytes at most, into form. The JSON is held to the
// rules every document of trust is read by, no key twice above all, but for one: a field form does
// not have is passed over, as the host may be newer than the panel (host.yaml).
//
//nolint:unparam // host.yaml gives every file a limit of its own; they are only equal for now
func decode(data []byte, limit int, form any) error {
	var whole json.RawMessage
	if err := addontrust.DecodeStrict(data, limit, &whole); err != nil {
		return err
	}
	return json.Unmarshal(whole, form)
}

// checkFormat refuses a file of a form this panel does not know (host.yaml, file_format).
func checkFormat(format int) error {
	if format != FileFormat {
		return fmt.Errorf("its format is %d, and this panel reads %d", format, FileFormat)
	}
	return nil
}
