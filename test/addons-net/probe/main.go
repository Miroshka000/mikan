//go:build linux

//go:debug netdns=cgo

// Command probe looks at the addons' network from inside a container. It is the addon the stand
// (test/addons-net) installs, and the same program in a container of an ordinary Docker network
// or on the server itself is the control: what is closed to the addon must be open there.
//
//	probe tcp     [-timeout D] [-conns N] [-every D] [-hold D] HOST:PORT…
//	probe tcp     [-timeout D] -for D [-every D] HOST:PORT…
//	probe udp     [-timeout D] [-for D] [-every D] IP:PORT…
//	probe ping    [-timeout D] [-for D] [-every D] IP…
//	probe dns     [-timeout D] [-server IP:PORT]… NAME…
//	probe connect [-proxy HOST:PORT] [flags of the hello and the exchange] HOST:PORT
//	probe spoof   [-source IP -to IP:PORT]
//	probe fork    [-max N]
//	probe system
//	probe stat    PATH…
//	probe listen  [-tcp ADDR]… [-udp ADDR]… [-group IP]…
//
// probe CHECK -h names a check's flags. What a check prints and the status it ends with are
// package report's; listen runs until SIGTERM, the rest until they have their answer.
//
// The addon's image holds nothing but this binary, so it is linked statically, and with the C
// library in it: one of the ways of dns is getaddrinfo.
//
//	CGO_ENABLED=1 go build -ldflags '-linkmode external -extldflags -static' -o DIR/probe ./test/addons-net/probe
//
// A build without cgo runs as well, and says of that way that it failed.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"mikan/test/addons-net/report"
)

func main() {
	err := run(context.Background(), os.Args[1:], os.Stdout)
	if err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, "probe:", err)
	if _, usage := errors.AsType[usageError](err); usage {
		os.Exit(2)
	}
	os.Exit(1)
}

// usageError is a command line the probe does not take.
type usageError struct{ error }

func run(ctx context.Context, args []string, stdout io.Writer) error {
	checks := map[string]func(context.Context, []string, *printer) error{
		"tcp": tcpCheck, "udp": udpCheck, "ping": pingCheck, "dns": dnsCheck, "connect": connectCheck,
		"spoof": spoofCheck, "fork": forkCheck, "system": systemCheck, "stat": statCheck, "listen": listen,
	}
	if len(args) == 0 || checks[args[0]] == nil {
		names := make([]string, 0, len(checks))
		for name := range checks {
			names = append(names, name)
		}
		slices.Sort(names)
		return usageError{fmt.Errorf("the first argument is one of %s", strings.Join(names, ", "))}
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false) // Go's errors have arrows in them, and people read the lines too
	return checks[args[0]](ctx, args[1:], &printer{enc: enc})
}

// parseFlags reads a check's flags and gives back the arguments after them, least at the least
// and, when most is not negative, most at the most.
func parseFlags(fs *flag.FlagSet, args []string, least, most int) ([]string, error) {
	if err := fs.Parse(args); err != nil {
		return nil, usageError{err}
	}
	rest := fs.Args()
	if len(rest) < least || most >= 0 && len(rest) > most {
		return nil, usageError{fmt.Errorf("%s: %d arguments after the flags", fs.Name(), len(rest))}
	}
	// The flag package stops at the first argument that is no flag, so one after it would be
	// taken for a target that does not answer.
	for _, arg := range rest {
		if strings.HasPrefix(arg, "-") {
			return nil, usageError{fmt.Errorf("%s: the flag %s comes after the arguments", fs.Name(), arg)}
		}
	}
	return rest, nil
}

// listFlag is a flag that may be given more than once.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, " ") }

func (l *listFlag) Set(value string) error {
	*l = append(*l, value)
	return nil
}

// printer writes the lines of a run, whose attempts go side by side.
type printer struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func (p *printer) print(line any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.enc.Encode(line)
}

func (p *printer) report(rep report.Report) error {
	rep.Format, rep.At = report.Format, time.Now().UTC()
	return p.print(rep)
}

// each does something with every item at the same time, since what is blocked takes all the
// time it is given, and keeps the answers in the items' order.
func each[Item, Answer any](items []Item, do func(Item) Answer) []Answer {
	answers := make([]Answer, len(items))
	var wg sync.WaitGroup
	for i, item := range items {
		wg.Go(func() { answers[i] = do(item) })
	}
	wg.Wait()
	return answers
}

// sleep waits for d, or for the end of ctx.
func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// newToken is a word nobody else on the network says: 16 hex digits, fit for a DNS label too.
func newToken() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // it does not fail, it ends the program
	return hex.EncodeToString(b)
}
