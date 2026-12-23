package netfetch

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/egresslog"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/safefetch"
)

const (
	// journalTimeout bounds a write to the journal and the budget: it is made whatever becomes of the
	// request it is about.
	journalTimeout = 10 * time.Second
	// placeRetry is when a request without a free place is worth another try: nobody knows how long
	// those on their way take.
	placeRetry = time.Second
	day        = 24 * time.Hour
)

// Journal is where the requests are written down and the day's budget is kept (egresslog.Store).
type Journal interface {
	Reserve(ctx context.Context, c egresslog.Claim) (egresslog.Reservation, bool, error)
	Settle(ctx context.Context, r egresslog.Reservation, f egresslog.Fetch) error
	RecordFetch(ctx context.Context, iid string, f egresslog.Fetch) error
}

// Options are what a Runner is built with.
type Options struct {
	// Policy is the policy of egress for a request of the installation iid, nil while there is none:
	// nobody goes out then. It may wait for one that is being made.
	Policy func(ctx context.Context, iid string) *egress.Policy
	// Local knows the addresses that are this server's own.
	Local *egress.Local
	// Names makes the connections of all installations.
	Names   *egress.Names
	Journal Journal
	Client  Client
	Log     *slog.Logger
	Now     func() time.Time
}

// Runner carries out net/fetch for all installations: within the limits of requests at once and the
// budget of the day, by the policy the egress proxy goes by too, with a row of the journal for each.
type Runner struct {
	o       Options
	flights flights
}

func NewRunner(o Options) *Runner { return &Runner{o: o} }

// Fetch makes the request req of the installation iid, with the secrets it names out of secrets, and
// gives the host's answer without them. It refuses as Prepare and Client.Do do, and besides with the
// *Error of a limit, a used-up budget or a suspension that came meanwhile. No transaction and no
// connection to the database is held while the request is on its way: the caller holds none either.
func (r *Runner) Fetch(ctx context.Context, iid string, req *Request, secrets Secrets) (*Answer, error) {
	ctx, leave, ok := r.flights.enter(ctx, iid)
	if !ok {
		return nil, &Error{Code: addonauth.CodeRateLimited, Value: egress.FetchLimit, Wait: placeRetry}
	}
	defer leave()
	answer, err := r.fetch(ctx, iid, req, secrets)
	if ctx.Err() != nil {
		return nil, context.Cause(ctx) // and not what a cancelled query of the database says, nor an answer that came too late
	}
	return answer, err
}

func (r *Runner) fetch(ctx context.Context, iid string, req *Request, secrets Secrets) (*Answer, error) {
	// The policy is read once the request has its place: Cancel sees the request, or the policy has
	// dropped the installation already.
	policy := r.o.Policy(ctx, iid)
	w := &installWay{iid: iid, policy: policy, names: r.o.Names, addrs: egress.AddrPolicy(policy, r.o.Local)}
	call, err := Prepare(ctx, req, w, secrets, r.o.Now())
	if err != nil {
		r.recordRefusal(ctx, iid, w, err)
		return nil, err
	}
	reserved, err := r.reserve(ctx, iid, policy, call)
	if err != nil {
		r.recordRefusal(ctx, iid, w, err)
		return nil, err
	}
	answer, traffic, err := r.o.Client.Do(ctx, iid, call)
	r.settle(ctx, reserved, egresslog.Fetch{Host: call.Host, Mask: w.to.Mask, Port: int(call.Port), Result: resultOf(err),
		WithSecret: call.WithSecret, Up: traffic.Up, Down: traffic.Down})
	return answer, err
}

// reserve takes the most call may cost from the day's budget of iid.
func (r *Runner) reserve(ctx context.Context, iid string, policy *egress.Policy, call *Call) (egresslog.Reservation, error) {
	ctx, cancel := journalContext(ctx) // one that is cut short may have taken the budget all the same
	defer cancel()
	reserved, ok, err := r.o.Journal.Reserve(ctx, egresslog.Claim{IID: iid, Limit: dayLimit(policy, iid), Bytes: call.Size() + egress.FetchResponseMaxBytes})
	if err != nil {
		return egresslog.Reservation{}, err
	}
	if !ok {
		now := r.o.Now()
		return egresslog.Reservation{}, &Error{Code: addonauth.CodeBudgetExhausted, Value: spec.BudgetEgress, Result: egress.CodeBudget,
			Host: call.Host, Port: call.Port, Wait: now.UTC().Truncate(day).Add(day).Sub(now)}
	}
	return reserved, nil
}

// dayLimit is what iid may send and get a day, 0 for an installation the policy does not have.
func dayLimit(policy *egress.Policy, iid string) int64 {
	installs := policy.Installs()
	i := slices.IndexFunc(installs, func(in egress.Installation) bool { return in.IID == iid })
	if i < 0 {
		return 0
	}
	return installs[i].Budget.Limit
}

// settle ends a request that has gone out. The host has it whatever the database says, so a failure
// here does not become the addon's: it would send the request again.
func (r *Runner) settle(ctx context.Context, reserved egresslog.Reservation, f egresslog.Fetch) {
	ctx, cancel := journalContext(ctx)
	defer cancel()
	if err := r.o.Journal.Settle(ctx, reserved, f); err != nil {
		r.o.Log.Error("net/fetch: a request is not in the journal, and its budget stays reserved", "err", err)
	}
}

// recordRefusal writes a request that did not go out into the journal, when err is a refusal the
// journal has a word for.
func (r *Runner) recordRefusal(ctx context.Context, iid string, w *installWay, err error) {
	var refused *Error
	if !errors.As(err, &refused) || refused.Result == "" {
		return
	}
	ctx, cancel := journalContext(ctx)
	defer cancel()
	f := egresslog.Fetch{Host: refused.Host, Mask: w.to.Mask, Port: int(refused.Port), Result: refused.Result}
	if err := r.o.Journal.RecordFetch(ctx, iid, f); err != nil {
		r.o.Log.Error("net/fetch: a refusal is not in the journal", "err", err)
	}
}

func journalContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), journalTimeout)
}

// resultOf is the journal's word for how a request that went out ended, "" for an answer and for one
// that was given up.
func resultOf(err error) egress.Code {
	var failed *Error
	if errors.As(err, &failed) {
		return failed.Result
	}
	return ""
}

// installWay is the way out of one request of an installation.
type installWay struct {
	iid    string
	policy *egress.Policy
	names  *egress.Names
	addrs  safefetch.Policy
	to     egress.Verdict // what let the host through, once Allow is asked
}

func (w *installWay) Allow(host string, port uint16) egress.Code {
	to, code := w.policy.Allow(w.iid, host, int(port))
	w.to = to
	return code
}

func (w *installWay) Dial(ctx context.Context, _ string, port uint16) (net.Conn, error) {
	return w.names.Dial(ctx, w.iid, w.to, int(port), w.addrs)
}
