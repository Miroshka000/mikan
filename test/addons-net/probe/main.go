//go:build linux

//go:debug netdns=cgo

// Command probe looks at the addons' network from inside a container. It is the addon the stand
// (test/addons-net) installs, and the same program in a container of an ordinary Docker network
// or on the server itself is the control: what is closed to the addon must be open there.
//
//	probe tcp     [-device IF] [-timeout D] [-conns N] [-every D] [-hold D] HOST:PORT…
//	probe tcp     [-device IF] [-timeout D] -for D [-every D] HOST:PORT…
//	probe udp     [-device IF] [-timeout D] [-for D] [-every D] IP:PORT…
//	probe ping    [-device IF] [-timeout D] [-for D] [-every D] IP…
//	probe dns     [-device IF] [-timeout D] [-server IP:PORT]… NAME…
//	probe connect [-device IF] [-proxy HOST:PORT] [flags of the hello and the exchange] HOST:PORT
//	probe http    [-method M] [-bootstrap FILE] [-header H]… [-body JSON] [-timeout D] URL
//	probe spoof   [-source IP -to IP:PORT]
//	probe fork    [-max N]
//	probe system
//	probe stat    PATH…
//	probe listen  [-tcp ADDR]… [-udp ADDR]… [-group IP]… [-stubborn] [-silent] [-session]
//
// With -device a socket is bound to the interface and goes that way where no route leads: on the
// addons' network, which has none out, it is the way to the server's other addresses. So what is to
// be closed is tried both ways. The resolvers of dns take no device, only the questions by hand.
//
// probe CHECK -h names a check's flags. What a check prints and the status it ends with are
// package report's; listen runs until SIGTERM, with -stubborn until it is killed, and the rest until
// they have their answer.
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
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"mikan/test/addons-net/command"
	"mikan/test/addons-net/report"
)

func main() { command.Main("probe", run) }

func run(ctx context.Context, args []string, stdout io.Writer) error {
	checks := map[string]func(context.Context, []string, *printer) error{
		"tcp": tcpCheck, "udp": udpCheck, "ping": pingCheck, "dns": dnsCheck, "connect": connectCheck,
		"http": httpCheck, "spoof": spoofCheck, "fork": forkCheck, "system": systemCheck, "stat": statCheck, "listen": listen,
	}
	if len(args) == 0 || checks[args[0]] == nil {
		names := make([]string, 0, len(checks))
		for name := range checks {
			names = append(names, name)
		}
		slices.Sort(names)
		return command.Usage(fmt.Errorf("the first argument is one of %s", strings.Join(names, ", ")))
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false) // Go's errors have arrows in them, and people read the lines too
	return checks[args[0]](ctx, args[1:], &printer{enc: enc})
}

// parseFlags reads a check's flags and gives back the arguments after them. There must be from
// least to most of them, any number from least on when most is negative.
func parseFlags(fs *flag.FlagSet, args []string, least, most int) ([]string, error) {
	if err := fs.Parse(args); err != nil {
		return nil, command.Usage(err)
	}
	rest := fs.Args()
	if len(rest) < least || most >= 0 && len(rest) > most {
		return nil, command.Usage(fmt.Errorf("%s: %d arguments after the flags", fs.Name(), len(rest)))
	}
	// The flag package stops at the first argument that is no flag, so one after it would be
	// taken for a target that does not answer.
	for _, arg := range rest {
		if strings.HasPrefix(arg, "-") {
			return nil, command.Usage(fmt.Errorf("%s: the flag %s comes after the arguments", fs.Name(), arg))
		}
	}
	return rest, nil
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
