package v3install

import (
	"context"
	"time"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// autoInstallTime bounds the transaction of an AutoInstall.
const autoInstallTime = 10 * time.Second

// AutoInstall installs the official bot a without the admin: with what the ceiling gives it or, short of what it
// needs, waiting for him (Adopt). a names no iid, and still refuses in the transaction what has come to be
// otherwise since a was made. waits: it has no grant, and the host is asked for nothing. What the host does not
// take is undone.
//
// The bot stays where it is: the updates are the installation's once it runs (holder.Take). It is refused with
// holder_taken while another installation has the bot, but for one the admin stopped (freeBot), and with an
// *v3store.InstalledError when the bot is installed or was removed within the last 30 days.
func (s *Service) AutoInstall(ctx context.Context, a Adoption, still func(ctx context.Context, q *db.Queries) error) (iid string, waits bool, err error) {
	if err := s.ready(); err != nil {
		return "", false, err
	}
	hostIDs, err := s.hostIDs()
	if err != nil {
		return "", false, err
	}
	var w written
	inTime, cancel := context.WithTimeout(ctx, autoInstallTime)
	defer cancel()
	err = s.d.Store.Tx(inTime, func(q *db.Queries) error {
		w = written{added: true, slot: v3auth.SlotCurrent, manifest: a.Version.ManifestSHA256}
		if err := lockInstalls(inTime, q, ""); err != nil {
			return err
		}
		if err := still(inTime, q); err != nil {
			return err
		}
		return s.autoInstall(inTime, q, a, hostIDs, &w)
	})
	if err != nil {
		return "", false, err
	}
	if w.apply == nil {
		return w.iid, true, nil
	}
	refused := s.d.Host.Apply(ctx, *w.apply)
	if refused == nil || ctx.Err() != nil { // a panel that stops here writes want.json as it starts
		return w.iid, false, nil
	}
	return w.iid, false, s.compensate(ctx, w, 0, refused)
}

func (s *Service) autoInstall(ctx context.Context, q *db.Queries, a Adoption, hostIDs []string, w *written) error {
	v := a.Version
	pick, err := v3store.PickIID(ctx, q, v3store.IIDRequest{Ref: v.Ref, PublisherFP: v.PublisherFP, SourceKind: v.Kind, Given: v.IID, HostIDs: hostIDs}, s.d.Now)
	if err != nil {
		return err
	}
	if pick.Removed { // the admin removed it: his to bring back
		return &v3store.InstalledError{IID: pick.IID}
	}
	w.iid, a.IID = pick.IID, pick.IID
	if !a.Waits {
		if w.lost, err = s.freeBot(ctx, q, w.iid); err != nil {
			return err
		}
	}
	approved, err := s.adopt(ctx, q, a)
	if err != nil || approved == nil {
		return err
	}
	w.rev, w.apply = approved.Rev, approved.Apply
	return nil
}

// freeBot takes the scopes of the bot, for iid, from another installation the admin stopped: with that he let the
// bot go, told that the official one answers then (holder.OfficialReturns). nil: none has them. Any other
// loses the bot by his word alone (Р37), and so does one that keeps the updates while it is stopped.
func (s *Service) freeBot(ctx context.Context, q *db.Queries, iid string) (*v3store.LostHolder, error) {
	held, err := v3store.BotHolderBesides(ctx, q, iid)
	if err != nil || held == "" {
		return nil, err
	}
	slot, err := holder.Slot(ctx, settings.New(q))
	if err != nil {
		return nil, err
	}
	card, err := s.d.Grants.Card(ctx, q, held)
	if err != nil {
		return nil, err
	}
	if slot == held || card.Install.State != v3auth.InstallStopped || card.Install.StateReason != string(v3auth.StopAdmin) {
		return nil, v3store.HolderTaken(held)
	}
	return s.d.Grants.DropHolder(ctx, q, iid, 0)
}
