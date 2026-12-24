// Command telegram is the fake Telegram of test/fakes/telegram as a server, for the stands and for
// work on a bot. It takes any token as its one bot's, holds the bot to Telegram's limits and prints
// what the bot calls, a line a call: the method, the chat and the refusal, never a text or the token.
//
//	go run ./test/fakes/cmd/telegram                        # on 127.0.0.1:18081
//	MIKAN_TG_API=http://127.0.0.1:18081 bin/mikan serve
//
// With -cert and -key it speaks HTTPS, for a stand where api.telegram.org leads here. What people do
// in this Telegram is told it over HTTP too, at /_/: see control.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"mikan/test/addons-net/command"
	"mikan/test/fakes/telegram"
)

func main() { command.Main("telegram", run) }

const (
	// pollWait is as long as Telegram holds a getUpdates.
	pollWait = 50 * time.Second
	// stopWait bounds what is left of the calls when the program is told to stop.
	stopWait = 2 * time.Second
)

func run(ctx context.Context, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("telegram", flag.ContinueOnError)
	addr := fs.String("listen", "127.0.0.1:18081", "the address to listen on")
	cert := fs.String("cert", "", "the certificate to speak HTTPS with, a PEM file")
	key := fs.String("key", "", "its key, a PEM file")
	limited := fs.Bool("limits", true, "hold the bot to Telegram's limits on messages")
	if err := fs.Parse(args); err != nil {
		return command.Usage(err)
	}
	if fs.NArg() > 0 || (*cert == "") != (*key == "") {
		return command.Usage(errors.New("-cert and -key go together, and there are flags alone"))
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", *addr)
	if err != nil {
		return err
	}
	fake := telegram.New(telegram.Config{PollWait: pollWait, Limited: *limited})
	// The requests end with ctx, a waiting getUpdates too, so that a stop waits for none.
	srv := &http.Server{Handler: newHandler(fake), ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	fmt.Fprintf(stdout, "listening on %s\n", ln.Addr())
	served := make(chan error, 1)
	go func() {
		if *cert != "" {
			served <- srv.ServeTLS(ln, *cert, *key)
			return
		}
		served <- srv.Serve(ln)
	}()
	printed := make(chan struct{})
	watching, watched := context.WithCancel(context.WithoutCancel(ctx)) // past ctx: the last calls are printed too
	defer watched()
	go func() {
		defer close(printed)
		report(watching, fake, stdout)
	}()
	select {
	case err = <-served:
	case <-ctx.Done():
		err = shutdown(ctx, srv)
	}
	watched()
	<-printed
	return err
}

// shutdown lets the calls that are being answered end. A connection a client opened ahead and sent
// nothing on counts as one of them, and is closed.
func shutdown(ctx context.Context, srv *http.Server) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopWait)
	defer cancel()
	if err := srv.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return srv.Close()
}

// reportEvery is how often report looks whether it is to end.
const reportEvery = 200 * time.Millisecond

// report prints the calls as they come, and once ctx ended those that are left.
func report(ctx context.Context, fake *telegram.Server, out io.Writer) {
	for n := 0; ; {
		last := ctx.Err() != nil
		calls, _ := fake.Until(n, reportEvery, func(calls []telegram.Call) bool { return len(calls) > 0 })
		for _, call := range calls {
			fmt.Fprintln(out, line(call))
		}
		n += len(calls)
		if last {
			return
		}
	}
}

// line is a call without what is in it: a text of the bot may carry a subscription's link. What the
// caller wrote is quoted, so that it makes no lines of its own.
func line(call telegram.Call) string {
	s := fmt.Sprintf("%q", call.Method)
	if chat, ok := call.Body["chat_id"]; ok {
		s += fmt.Sprintf(" to %q", chatName(call, chat))
	}
	if call.Refused != nil {
		s += fmt.Sprintf(": %d %s", call.Refused.Code, call.Refused.Description)
	}
	return s
}

func chatName(call telegram.Call, chat any) string {
	if id := call.Int("chat_id"); id != 0 {
		return fmt.Sprint(id)
	}
	return fmt.Sprint(chat)
}
