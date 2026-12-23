package egress

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

const (
	// spoolLineMax bounds a line: a row with the longest name and mask is under a kibibyte.
	spoolLineMax = 4 << 10
	// spoolListMax bounds the entries of the spool SpoolFiles looks at: the journal keeps to
	// spoolMaxFiles, and what comes over it is not the journal's.
	spoolListMax = 4 * spoolMaxFiles
	// clockSlack is how far ahead of the panel's clock a time of the spool may be: both run on
	// one server, but the clock may be set back between the two.
	clockSlack = hourSeconds
)

// spoolFile is the name of a finished file (spoolName).
var spoolFile = regexp.MustCompile(`^[0-9]{13}-[0-9a-f]{16}-[0-9]{8}` + regexp.QuoteMeta(spoolExt) + `$`)

// SpoolFiles are the names of the finished files of the spool, the oldest first.
func SpoolFiles(dir string) ([]string, error) {
	d, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	entries, err := d.ReadDir(spoolListMax)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && spoolFile.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// Batch is what a file of the spool holds. No two rows are of one key (installation, hour, host,
// port and result) and no two readings of one installation and day, so one statement of a
// database takes them all.
type Batch struct {
	Rows     []Row
	Readings []Reading
	// Closed are the names that led to an address no addon may know (Names), none twice: the admin
	// hears of them.
	Closed []ClosedName
	// Lost is how many records the proxy had no room for since the file before.
	Lost int64
	// Bad is how many lines were none of the journal's.
	Bad int
}

// ReadSpool reads one file of the spool, a name of SpoolFiles. The proxy reads what addons send,
// so the panel takes nothing on its word: the file is a regular one of the directory, read up to
// the size the journal writes, and a line that is not right in every field, the one cut at that
// size among them, is counted and passed over. An error is a file that could not be read, and
// none of what it holds.
func ReadSpool(dir, name string, now time.Time) (Batch, error) {
	raw, err := readSpoolFile(dir, name)
	if err != nil {
		return Batch{}, fmt.Errorf("egress: spool %s: %w", dir, err)
	}
	return parseSpool(raw, now), nil
}

func parseSpool(raw []byte, now time.Time) Batch {
	b := batcher{rows: map[rowKey]int{}, readings: map[meterKey]int{}}
	for line := range bytes.Lines(raw) {
		l, err := parseSpoolLine(bytes.TrimSuffix(line, []byte{'\n'}), now)
		if err != nil {
			b.Bad++
			continue
		}
		b.add(l)
	}
	return b.Batch
}

// readSpoolFile reads what a file may have and one byte more: in a file over the limit that byte
// is a line cut short, so what is left out does not go unnoticed. A link does not lead out of
// dir, and a pipe is not waited for.
func readSpoolFile(dir, name string) ([]byte, error) {
	if !spoolFile.MatchString(name) {
		return nil, fmt.Errorf("%q is no file of it", name)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is no regular file", name)
	}
	return io.ReadAll(io.LimitReader(f, spoolFileMax+1))
}

// batcher sums a file's lines up to a Batch, in the order they come.
type batcher struct {
	Batch
	rows     map[rowKey]int
	readings map[meterKey]int
}

func (b *batcher) add(l spoolLine) {
	switch {
	case l.Log != nil:
		k := l.Log.key()
		if i, ok := b.rows[k]; ok {
			b.Rows[i] = b.Rows[i].plus(*l.Log)
			return
		}
		b.rows[k] = len(b.Rows)
		b.Rows = append(b.Rows, *l.Log)
	case l.Meter != nil:
		k := meterKey{l.Meter.IID, l.Meter.Day}
		if i, ok := b.readings[k]; ok {
			b.Readings[i].Bytes = max(b.Readings[i].Bytes, l.Meter.Bytes)
			return
		}
		b.readings[k] = len(b.Readings)
		b.Readings = append(b.Readings, *l.Meter)
	case l.Closed != nil:
		if !slices.Contains(b.Closed, *l.Closed) {
			b.Closed = append(b.Closed, *l.Closed)
		}
	default:
		b.Lost = capped(b.Lost, l.Lost)
	}
}

var errSpoolLine = errors.New("not a line of the journal")

func parseSpoolLine(raw []byte, now time.Time) (spoolLine, error) {
	var l spoolLine
	if err := addontrust.DecodeStrict(raw, spoolLineMax, &l); err != nil {
		return spoolLine{}, err
	}
	var ok bool
	switch {
	case l.Log != nil:
		ok = l.Meter == nil && l.Closed == nil && l.Lost == 0 && l.Log.valid(now)
	case l.Meter != nil:
		ok = l.Closed == nil && l.Lost == 0 && l.Meter.valid(now)
	case l.Closed != nil:
		ok = l.Lost == 0 && l.Closed.valid()
	default:
		ok = l.Lost > 0 && l.Lost <= maxBytes
	}
	if !ok {
		return spoolLine{}, errSpoolLine
	}
	return l, nil
}

func (r Row) valid(now time.Time) bool {
	for _, n := range []int64{r.Conns, r.Up, r.Down} {
		if n < 0 || n > maxBytes {
			return false
		}
	}
	return validIID.MatchString(r.IID) && startsWithin(r.Hour, hourSeconds, now) && r.Port >= 0 && r.Port <= 65535 &&
		(r.Host == JournalOther || normalized(strings.TrimPrefix(r.Host, MaskPrefix))) &&
		(r.Mask == "" || strings.HasPrefix(r.Mask, MaskPrefix) && normalized(r.Mask[len(MaskPrefix):])) && journaled(r.Result)
}

func (c ClosedName) valid() bool {
	return validIID.MatchString(c.IID) && normalized(strings.TrimPrefix(c.Host, MaskPrefix))
}

func (r Reading) valid(now time.Time) bool {
	return validIID.MatchString(r.IID) && startsWithin(r.Day, daySeconds, now) && r.Bytes >= 0 && r.Bytes <= maxBytes
}

// startsWithin: at is the start of a window of the given length, not older than the journal
// keeps and not of the time to come.
func startsWithin(at, seconds int64, now time.Time) bool {
	return at%seconds == 0 && at <= now.Unix()+clockSlack && at >= now.Unix()-JournalKeepDays*daySeconds
}

func normalized(host string) bool {
	n, err := manifest.NormalizeHost(host)
	return err == nil && n == host
}

// journaled are the results the proxy writes; net/fetch has a few of its own, which come to the
// journal by another way.
func journaled(c Code) bool {
	switch c {
	case CodeOK, CodeDNS, CodeConnect, CodeTimeout,
		CodeSNIMissing, CodeSNIMismatch, CodeECH, CodeNotTLS, CodeHelloInvalid, CodeHelloTimeout, CodeHelloTooLarge:
		return true
	}
	return slices.Contains(Refusals, c)
}
