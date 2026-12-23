package v3store

import (
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/model"
)

// OpenUsers are the arguments of open_users, the subscriptions a list may show an addon
// (queries/addons_v3_lists.sql), as each query with it takes them. No list is nil: a NULL array
// has no cardinality 0.
type OpenUsers struct {
	All                        bool
	OwnIID                     string // "" opens none by own
	ContactsIID                string // "" opens none by contacts
	ContactsSince              int64
	BySegment                  bool
	Tariffs, Groups, Folders   []int64
	Tags, States               []string
	Annotations                []string // carriedOf
	Now, ExpiringWithinSeconds int64
}

// OpenUsersOf is what f opens at now.
func OpenUsersOf(f v3auth.ListFilter, now time.Time) OpenUsers {
	o := OpenUsers{All: f.All, OwnIID: f.OwnIID, ContactsIID: f.ContactsIID, ContactsSince: f.ContactsSince.Unix(), BySegment: f.Segment != nil,
		Now: now.Unix(), ExpiringWithinSeconds: int64(model.ExpiringWindow / time.Second)}
	var seg v3auth.Segment
	if f.Segment != nil {
		seg = *f.Segment
	}
	o.Tariffs, o.Groups, o.Folders, o.Tags, o.States = orEmpty(seg.Tariffs), orEmpty(seg.Groups), orEmpty(seg.Folders), orEmpty(seg.Tags), orEmpty(seg.States)
	o.Annotations = carriedOf(f.SegmentIID, seg)
	return o
}
