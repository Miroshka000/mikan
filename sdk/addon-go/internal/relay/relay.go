package relay

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/bundle"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/runner"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	// appWait is how long the first handshake waits for the application: the host gives a container
	// a minute for it.
	appWait = 45 * time.Second
	// stopTime is what a stop takes at most: docker stop -t 10 kills after ten seconds.
	stopTime = 9500 * time.Millisecond

	headerTimeout = 10 * time.Second

	exitFailed = 1
	exitUsage  = 2
)

// Args are the arguments of the relay, for the help of a command.
const Args = "[--app URL] [--api HOST:PORT] [--manifest FILE] [-- COMMAND ARG…]"

// Options are what the command line and the environment say.
type Options struct {
	App      string // the address of the application
	API      string // where the relay listens for the calls of the application
	Manifest string // the file; the archive of the pages is beside it
	Command  []string
	Version  string // of the program or its image, "" for that of the module

	Panel, Bootstrap string
	Log              *slog.Logger
}

// exitError is the end of the application, whose exit code the relay takes for its own.
type exitError struct{ code int }

func (e *exitError) Error() string { return fmt.Sprintf("the application exited with %d", e.code) }

// Main runs the relay by the arguments of a command line and gives the exit code of the process.
// The reason of a failure goes to stderr, where the admin finds it.
func Main(ctx context.Context, args []string, version string, stderr io.Writer) int {
	o := Options{Version: version, Panel: session.PanelAddress(), Bootstrap: session.BootstrapFile(), Log: slog.New(slog.NewTextHandler(stderr, nil))}
	flags := flag.NewFlagSet("relay", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "Usage: relay %s\n", Args)
		flags.PrintDefaults()
	}
	flags.StringVar(&o.App, "app", "http://127.0.0.1:8080", "the `address` of the application, on the loopback")
	flags.StringVar(&o.API, "api", "127.0.0.1:8081", "the `address` the application calls the panel by, on the loopback")
	flags.StringVar(&o.Manifest, "manifest", bundle.ManifestFile, "the manifest `file`, with "+bundle.ArchiveFile+" of the pages beside it")
	switch err := flags.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return 0
	case err != nil:
		return exitUsage
	}
	o.Command = flags.Args()

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := Run(ctx, o)
	if err == nil {
		return 0
	}
	line := redact.Text(err.Error())
	if fatal := (*session.Fatal)(nil); !errors.As(err, &fatal) {
		line = "mikan: " + line // which a Fatal has already
	}
	_, _ = fmt.Fprintln(stderr, line)
	if ended := (*exitError)(nil); errors.As(err, &ended) {
		return ended.code
	}
	return exitFailed
}

// Run works until ctx ends, the panel asks the addon to stop, the session ends for good or the
// application exits. The application ends with it.
func Run(ctx context.Context, o Options) error {
	if !session.Contained(o.Bootstrap) {
		return fmt.Errorf("the relay works in a container of the host alone, and the bootstrap file is %s: any user of this machine could call the panel as the addon", o.Bootstrap)
	}
	return o.run(ctx, nil)
}

// run is Run by the network given, nil for the real one.
func (o *Options) run(ctx context.Context, network http.RoundTripper) error {
	r, err := o.assemble(network)
	if err != nil {
		return err
	}
	api, err := listen(ctx, o.API)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: r.out, ReadHeaderTimeout: headerTimeout, ErrorLog: slog.NewLogLogger(o.Log.Handler(), slog.LevelWarn)}
	go func() { _ = server.Serve(api) }()
	defer func() { _ = server.Close() }()

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go r.app.probe(ctx)
	if len(o.Command) == 0 {
		r.app.awaitStart(ctx, o.Log)
		return r.runner.Run(ctx)
	}
	app, err := startChild(o.Command)
	if err != nil {
		return fmt.Errorf("the application does not start: %w", err)
	}
	overtime := make(chan struct{})
	context.AfterFunc(ctx, func() { time.AfterFunc(stopTime, func() { close(overtime) }) })
	go func() {
		<-app.done
		close(r.app.gone)
		stop()
	}()
	r.app.awaitStart(ctx, o.Log)
	err = r.runner.Run(ctx)
	select {
	case <-app.done:
		if err == nil {
			err = &exitError{app.code}
		}
	default:
		stop()
		app.end(overtime)
	}
	return err
}

// relay is a relay put together and not running yet.
type relay struct {
	app    *application
	out    *outgoing
	runner *runner.Runner
}

func (o *Options) assemble(network http.RoundTripper) (*relay, error) {
	base, err := appAddress(o.App)
	if err != nil {
		return nil, err
	}
	dir := os.DirFS(filepath.Dir(o.Manifest))
	m, err := bundle.ReadManifestFile(dir, filepath.Base(o.Manifest))
	if err != nil {
		return nil, fmt.Errorf("--manifest: %w", err)
	}
	pages, err := bundle.Read(dir, m)
	if err != nil {
		return nil, err
	}
	h, err := transport.NewHTTP(o.Panel, network)
	if err != nil {
		return nil, err
	}
	config := session.Config{SDK: session.RelaySDK(o.Version), Ref: m.Ref, Version: m.Version, BootstrapFile: o.Bootstrap, Log: o.Log,
		Features: append(append([]string{}, contract.PanelFeatures...), contract.SDKFeatures...)}
	if pages != nil {
		config.UIBundle = pages.SHA256
	}
	s := session.New(h, config)
	t := transport.New(h, s)
	r := &relay{app: newApplication(base)}
	known := newItems()
	r.out = &outgoing{panel: t, session: s, items: known, called: r.app.sign, log: o.Log}
	r.runner, err = runner.New(s, t, (&incoming{app: r.app, items: known, log: o.Log}).handlers(), runner.Options{Log: o.Log, Bundle: pages, Contained: true})
	return r, err
}

// appAddress is --app, a plain address of a server on the loopback.
func appAddress(address string) (*url.URL, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("--app is not http://HOST:PORT")
	}
	if err := onLoopback(u.Host); err != nil {
		return nil, fmt.Errorf("--app: %w", err)
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

func listen(ctx context.Context, address string) (net.Listener, error) {
	if err := onLoopback(address); err != nil {
		return nil, fmt.Errorf("--api: %w", err)
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("--api: %w", err)
	}
	return l, nil
}

// onLoopback refuses an address others than this container reach. A name is refused too: what it
// stands for is up to a file the application may write.
func onLoopback(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port == "" {
		return fmt.Errorf("%q is not HOST:PORT", address)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%s is not an address of the loopback: take 127.0.0.1", host)
	}
	return nil
}
