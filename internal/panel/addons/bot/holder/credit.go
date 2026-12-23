package holder

import (
	"slices"
	"sync"
	"time"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/secure"
)

// creditSweepEvery is how often what has ended is dropped, as new ones come.
const creditSweepEvery = time.Minute

// Credits are the calls the updates and the notices give the holder (§8.2): rules.Limits.
// CallsPerInteraction each, which neither its rate nor messages_per_day counts. A call of the API names
// its interaction; one of the Bot API is told by its chat or by the press it answers, as a framework
// knows nothing of interactions. They are in memory: after a restart of the panel what was given before
// it goes by the usual rate.
type Credits struct {
	now func() time.Time

	mu      sync.Mutex
	byHash  map[string]*credit // by the sha256 of the interaction
	byChat  map[creditChat][]*credit
	byPress map[creditPress]*credit
	swept   time.Time
}

type creditChat struct {
	iid  string
	chat int64
}

type creditPress struct{ iid, press string }

// credit is what is left of the calls of one update or notice.
type credit struct {
	chat   creditChat
	press  string
	source v3auth.InteractionSource
	left   int
	ends   time.Time
}

func newCredits(now func() time.Time) *Credits {
	return &Credits{now: now, byHash: map[string]*credit{}, byChat: map[creditChat][]*credit{}, byPress: map[creditPress]*credit{}}
}

// give opens the calls of s until ends; itx is its interaction, or a name of its own when it has none.
// One given again gets no new ones.
func (c *Credits) give(iid, itx string, source v3auth.InteractionSource, s Seed, ends time.Time) {
	now, hash := c.now(), secure.SHA256Hex(itx)
	if !ends.After(now) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweep(now)
	if old := c.byHash[hash]; old != nil {
		if ends.After(old.ends) {
			old.ends = ends
			// A call to the chat drops from there what has ended.
			if old.live(now) && !slices.Contains(c.byChat[old.chat], old) {
				c.byChat[old.chat] = append(c.byChat[old.chat], old)
			}
		}
		return
	}
	k := &credit{chat: creditChat{iid, s.TgID}, press: s.Press, source: source, left: rules.Limits.CallsPerInteraction, ends: ends}
	c.byHash[hash] = k
	c.byChat[k.chat] = append(c.byChat[k.chat], k)
	if s.Press != "" {
		c.byPress[creditPress{iid, s.Press}] = k
	}
}

// TakeByInteraction implements api.GivenCalls.
func (c *Credits) TakeByInteraction(iid, itx string) (to string) {
	hash := secure.SHA256Hex(itx)
	c.mu.Lock()
	defer c.mu.Unlock()
	k := c.byHash[hash]
	if k == nil || iid != "" && iid != k.chat.iid || !k.take(c.now()) {
		return ""
	}
	return k.chat.iid
}

// TakeByChat takes a call of iid to chat, 0 for none, or in answer to press, "" for none, and tells what
// gave it; false: nothing did. The updates of the chat go before its notices: the subscriber waits.
func (c *Credits) TakeByChat(iid string, chat int64, press string) (v3auth.InteractionSource, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if press != "" {
		k := c.byPress[creditPress{iid, press}]
		return v3auth.InteractionBot, k != nil && k.take(now)
	}
	if chat == 0 {
		return "", false
	}
	key := creditChat{iid, chat}
	live := slices.DeleteFunc(c.byChat[key], func(k *credit) bool { return !k.live(now) })
	if len(live) == 0 {
		delete(c.byChat, key)
		return "", false
	}
	c.byChat[key] = live
	from := live[0]
	if i := slices.IndexFunc(live, func(k *credit) bool { return k.source == v3auth.InteractionBot }); i >= 0 {
		from = live[i]
	}
	return from.source, from.take(now)
}

func (k *credit) live(now time.Time) bool { return k.left > 0 && k.ends.After(now) }

func (k *credit) take(now time.Time) bool {
	if !k.live(now) {
		return false
	}
	k.left--
	return true
}

// sweep drops what has ended. What is only used up stays: given again, it must get no new calls. Under
// c.mu.
func (c *Credits) sweep(now time.Time) {
	if now.Sub(c.swept) < creditSweepEvery {
		return
	}
	c.swept = now
	clear(c.byChat)
	for hash, k := range c.byHash {
		switch {
		case k.live(now):
			c.byChat[k.chat] = append(c.byChat[k.chat], k)
			continue
		case k.ends.After(now):
			continue
		}
		delete(c.byHash, hash)
		if k.press != "" {
			delete(c.byPress, creditPress{k.chat.iid, k.press})
		}
	}
}
