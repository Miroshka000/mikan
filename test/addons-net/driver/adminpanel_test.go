//go:build linux && addonsnet

package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3host"
	"mikan/test/addons-net/panelapi"
)

// startWait is how long an installation may take from its approval to its handshake: the host waits a
// minute for that alone.
const startWait = 90 * time.Second

// applyWait is how long the host may take to apply a want.json: it pulls the images of all it starts, and
// waits for the handshake of each.
const applyWait = 3 * time.Minute

// adminPanel is the panel itself, which runs on this server: the checks ask it as its admin does. The
// addons shake hands by themselves (probe listen -session).
type adminPanel struct {
	images *images
	api    *panelapi.Client
	asked  sync.WaitGroup // the stops on their way

	mu       sync.Mutex
	problems error           // of the stops, for the next who asks
	stopped  map[string]bool // asked to stop since
}

func newAdminPanel(site panelapi.Site, from *images) (*adminPanel, error) {
	api, err := panelapi.Login(context.Background(), site)
	return &adminPanel{images: from, api: api, stopped: map[string]bool{}}, err
}

// close waits for the stops on their way, and tells what went wrong with those nobody has asked about since.
func (p *adminPanel) close() error {
	p.asked.Wait()
	return p.takeProblems()
}

// takeProblems is what went wrong with the stops so far, told once.
func (p *adminPanel) takeProblems() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	err := p.problems
	p.problems = nil
	return err
}

func (p *adminPanel) install(addons ...addon) error {
	p.asked.Wait()
	marks, err := p.stopsDone()
	if err != nil {
		return err
	}
	for i := range addons {
		addons[i].lift = marks[addons[i].iid].ID
	}
	if err := p.want(addons...); err != nil {
		return err
	}
	var last error
	if _, ok := until(here.slack*startWait, func() bool { last = p.running(addons); return last == nil }); !ok {
		state, _ := os.ReadFile(here.panelFile(v3host.StateFile)) // for the error alone
		return fmt.Errorf("not all of %v run: %w: %s", addons, last, state)
	}
	return p.awaitPolicy(addons)
}

// stopsDone waits until the host is done with the stops of the checks before, or it would stop what is
// started now.
func (p *adminPanel) stopsDone() (map[string]v3host.Stop, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var marks map[string]v3host.Stop
	var err error
	_, ok := until(here.slack*stopWait, func() bool {
		marks, err = here.stops()
		for iid := range p.stopped {
			if !marks[iid].Container {
				return false
			}
		}
		return err == nil
	})
	if !ok {
		return nil, fmt.Errorf("the host is not done with the stops, it tells of %v: %v", marks, err)
	}
	clear(p.stopped)
	err, p.problems = p.problems, nil
	return marks, err
}

func (p *adminPanel) want(addons ...addon) error {
	p.asked.Wait() // what the host is to apply says what they have come to
	// A restart of Docker has been one of the panel's as well.
	if err := p.awaitAnswer(); err != nil {
		return err
	}
	ctx := context.Background()
	cards, err := p.api.Cards(ctx)
	if err != nil {
		return err
	}
	there := map[string]panelapi.Card{}
	for _, card := range cards {
		there[card.IID] = card
		if !slices.ContainsFunc(addons, func(a addon) bool { return a.iid == card.IID }) {
			if err := p.api.Act(ctx, card.IID, "remove", nil); err != nil {
				return err
			}
		}
	}
	for _, a := range addons {
		card, installed := there[a.iid]
		if err := p.start(ctx, a, card, installed); err != nil {
			return err
		}
	}
	return p.applied()
}

// applied waits until the host has applied the want.json there is, by which the panel has woken it: the
// checks run no mikan addon apply here, or nobody would see that the panel's word does not reach the host.
func (p *adminPanel) applied() error {
	var want v3host.Want
	var state v3host.StateV3
	var err error
	if _, ok := until(here.slack*applyWait, func() bool {
		var raw []byte
		if raw, err = os.ReadFile(here.panelFile(v3host.WantFile)); err != nil {
			return false
		}
		if err = json.Unmarshal(raw, &want); err != nil {
			return false
		}
		state, err = here.state()
		return err == nil && state.WantGen >= want.Gen
	}); !ok {
		return fmt.Errorf("the host has applied want.json %d and not %d, by which the panel wakes it: %v", state.WantGen, want.Gen, err)
	}
	return nil
}

// start installs a, or starts it again when a says to take off the stop that holds it.
func (p *adminPanel) start(ctx context.Context, a addon, card panelapi.Card, installed bool) error {
	switch {
	case !installed:
		manifest, _ := p.images.manifest(a)
		_, err := p.api.InstallLocal(ctx, string(manifest), "")
		return err
	case a.lift == "":
		return nil
	}
	p.forget(a.iid)
	switch {
	case card.State == "suspended":
		return p.api.Act(ctx, a.iid, "resume", map[string]string{"password": p.api.Password})
	case card.State == "stopped" || card.State == "crashloop":
		return p.api.Act(ctx, a.iid, "start", nil)
	}
	return nil
}

// forget: nobody waits for the stop of iid any more.
func (p *adminPanel) forget(iid string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.stopped, iid)
}

// running: each of addons runs and has shaken hands, by the word of the host and by the panel's.
func (p *adminPanel) running(addons []addon) error {
	cards, err := p.api.Cards(context.Background())
	if err != nil {
		return err
	}
	if len(cards) != len(addons) {
		return fmt.Errorf("the panel has %d installations", len(cards))
	}
	for _, card := range cards {
		if !card.Runs() {
			return fmt.Errorf("%s is %s (%s)", card.IID, card.State, card.StateReason)
		}
		if in, err := here.install(card.IID); err != nil || in.Status != v3host.StatusRunning || !isRunning(containerOf(card.IID)) {
			return fmt.Errorf("the host does not run %s: %w", card.IID, errors.Join(err, errors.New(string(in.Status))))
		}
	}
	return nil
}

// awaitPolicy waits until the proxy goes by a policy with the address of each.
func (p *adminPanel) awaitPolicy(addons []addon) error {
	var last error
	if _, ok := until(here.slack*policyWait, func() bool { last = policyNames(addons); return last == nil }); !ok {
		return fmt.Errorf("the proxy does not go by the policy: %w", last)
	}
	return nil
}

func policyNames(addons []addon) error {
	path, there := policyFile()
	if !there {
		return errors.New("the egress proxy does not run")
	}
	policy, err := egress.Load(path, here.subnet)
	if err != nil {
		return err
	}
	for _, a := range addons {
		in, err := here.install(a.iid)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(policy.Installs(), func(i egress.Installation) bool { return i.IID == a.iid && i.Addr == in.Addr }) {
			return fmt.Errorf("the policy does not name %s at %s", a.iid, in.Addr)
		}
	}
	status, err := proxyStatus()
	if err == nil && status.Seq != policy.Seq() {
		err = fmt.Errorf("the proxy is at %d, and the policy is %d", status.Seq, policy.Seq())
	}
	return err
}

func (p *adminPanel) stop(iid string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopped[iid] = true
	p.asked.Go(func() {
		// The panel answers once the host has told of the stop.
		err := p.api.Act(context.Background(), iid, "suspend", map[string]string{"reason": "emergency_stop"})
		p.mu.Lock()
		defer p.mu.Unlock()
		p.problems = errors.Join(p.problems, err)
	})
	return nil
}

// restart restarts the panel's container and waits until the panel answers its admin.
func (p *adminPanel) restart() error {
	if _, err := command("docker", "compose", "--project-directory", here.root, "restart", "panel"); err != nil {
		return err
	}
	return p.awaitAnswer()
}

func (p *adminPanel) awaitAnswer() error {
	var last error
	if _, ok := until(here.slack*startWait, func() bool {
		_, last = p.api.Cards(context.Background())
		return last == nil
	}); !ok {
		return fmt.Errorf("the panel does not answer: %w", last)
	}
	return nil
}

// newKey makes a key of the panel's API.
func (p *adminPanel) newKey() (string, error) {
	var made struct {
		Key string `json:"key"`
	}
	err := p.api.Call(context.Background(), http.MethodPost, "/api/v1/api-keys",
		map[string]string{"name": "netstand", "scope": "full", "password": p.api.Password}, &made)
	return made.Key, err
}

// session is what the panel answers a handshake with, as much of it as the checks look at.
type session struct {
	Token string `json:"token"`
	Addon struct {
		IID   string `json:"iid"`
		Epoch int64  `json:"epoch"`
	} `json:"addon"`
}

// refusal of the panel's: its code, and what stands beside it.
type panelRefusal struct {
	Detail string `json:"detail"`
	Errors []struct {
		Value any `json:"value"`
	} `json:"errors"`
}

func readRefusal(body string) (code, value string) {
	var r panelRefusal
	if json.Unmarshal([]byte(body), &r) != nil {
		return strings.TrimSpace(body), ""
	}
	if len(r.Errors) > 0 && r.Errors[0].Value != nil {
		value = fmt.Sprint(r.Errors[0].Value)
	}
	return r.Detail, value
}
