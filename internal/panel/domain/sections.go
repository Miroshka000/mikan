package domain

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	submodel "mikan/internal/sub/model"
)

// Sections of servers (#347): named blocks the admin puts the subscriptions' servers in, in an
// order of their own, so that the clients see their servers under headings. In Clash and
// sing-box a section is a group of its own, named as the section; in the formats without groups
// (share links, Xray JSON) its prefix goes before the names of its servers. A server, an address
// for clients, is in one section at most (Host.Section); the ones in none go before the
// sections. A section that is deleted lets its servers go back to none.

const (
	// SectionsMax keeps the sections a list of groups an app can still show.
	SectionsMax = 50
	// SectionPrefixMax bounds a prefix, in letters: it goes before every name of its servers.
	SectionPrefixMax = 16
)

// ErrSectionLimit: the panel has SectionsMax sections already.
var ErrSectionLimit = errors.New("section_limit")

// errSectionNameTaken: two sections may not differ by case alone, as the apps compare the
// names of groups so.
var errSectionNameTaken = fieldErr("name", "section_name_taken")

// SectionInput is a new section as the admin sets it.
type SectionInput struct {
	Name string
	// Prefix goes before the names of its servers where there are no groups; "": none. It is
	// kept as typed, a space at its end included.
	Prefix string
}

// SectionPatch changes what it sets of a section; nil keeps it.
type SectionPatch struct {
	Name, Prefix *string
}

// CreateSection adds a section after the others. groups are the profile's groups (with their
// defaults), whose names no section takes.
func CreateSection(ctx context.Context, st *store.Store, groups submodel.GroupNames, in SectionInput, now time.Time) (db.ServerSection, error) {
	in.Name = strings.TrimSpace(in.Name)
	if err := checkSectionName(groups, in.Name); err != nil {
		return db.ServerSection{}, err
	}
	if err := checkSectionPrefix(in.Prefix); err != nil {
		return db.ServerSection{}, err
	}
	var row db.ServerSection
	err := st.Tx(ctx, func(q *db.Queries) error {
		all, err := q.ListServerSections(ctx)
		if err != nil {
			return err
		}
		if len(all) >= SectionsMax {
			return ErrSectionLimit
		}
		if sectionNameTaken(all, in.Name, 0) {
			return errSectionNameTaken
		}
		row, err = q.CreateServerSection(ctx, db.CreateServerSectionParams{Name: in.Name, Prefix: in.Prefix, CreatedAt: now.Unix()})
		return err
	})
	return row, sectionWriteError(err)
}

// UpdateSection renames section id or changes its prefix; what p leaves out stays, unchecked.
func UpdateSection(ctx context.Context, st *store.Store, groups submodel.GroupNames, id int64, p SectionPatch) (db.ServerSection, error) {
	p, err := checkSectionPatch(groups, p)
	if err != nil {
		return db.ServerSection{}, err
	}
	var row db.ServerSection
	err = st.Tx(ctx, func(q *db.Queries) error {
		cur, err := q.GetServerSection(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if p.Name != nil {
			all, err := q.ListServerSections(ctx)
			if err != nil {
				return err
			}
			if sectionNameTaken(all, *p.Name, id) {
				return errSectionNameTaken
			}
			cur.Name = *p.Name
		}
		if p.Prefix != nil {
			cur.Prefix = *p.Prefix
		}
		row, err = q.UpdateServerSection(ctx, db.UpdateServerSectionParams{Name: cur.Name, Prefix: cur.Prefix, ID: id})
		return err
	})
	return row, sectionWriteError(err)
}

// checkSectionPatch checks what p sets as a new section's would be, the name trimmed.
func checkSectionPatch(groups submodel.GroupNames, p SectionPatch) (SectionPatch, error) {
	if p.Name != nil {
		name := strings.TrimSpace(*p.Name)
		if err := checkSectionName(groups, name); err != nil {
			return p, err
		}
		p.Name = &name
	}
	if p.Prefix != nil {
		if err := checkSectionPrefix(*p.Prefix); err != nil {
			return p, err
		}
	}
	return p, nil
}

// DeleteSection deletes section id; its servers go back to none. It says how many there were.
func DeleteSection(ctx context.Context, st *store.Store, id int64) (int64, error) {
	var freed int64
	err := st.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.LockServerSectionForDelete(ctx, id); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		var err error
		if freed, err = q.CountSectionHosts(ctx, id); err != nil {
			return err
		}
		_, err = q.DeleteServerSection(ctx, id)
		return err
	})
	return freed, err
}

// LockSections keeps the sections ids names (0: none) from being deleted until the transaction
// ends, and refuses one that is not there at field: a server given a section never meets one
// that is gone.
func LockSections(ctx context.Context, q *db.Queries, field string, ids ...int64) error {
	seen := make(map[int64]bool, len(ids))
	var want []int64
	for _, id := range ids {
		if id != 0 && !seen[id] {
			seen[id] = true
			want = append(want, id)
		}
	}
	if len(want) == 0 {
		return nil
	}
	got, err := q.LockServerSections(ctx, want)
	if err != nil {
		return err
	}
	if len(got) != len(want) {
		return fieldErr(field, "section_not_found")
	}
	return nil
}

// SetHostSections puts the hosts ids in the sections side by side with them (0: none) on q's
// transaction, in one statement; the two lists are of one length, or field is refused.
func SetHostSections(ctx context.Context, q *db.Queries, field string, ids, sections []int64) error {
	if len(sections) != len(ids) {
		return fieldErr(field, "host_order_mismatch")
	}
	if err := LockSections(ctx, q, field, sections...); err != nil {
		return err
	}
	return q.SetHostSections(ctx, db.SetHostSectionsParams{Ids: ids, SectionIds: sections})
}

// checkSectionName refuses a name no section may have: one ValidName refuses or one of the
// profile's groups (GroupNames.CheckName).
func checkSectionName(groups submodel.GroupNames, name string) error {
	if err := groups.CheckName(name); err != nil {
		return fieldErr("name", err.Error())
	}
	return nil
}

// checkSectionPrefix refuses a prefix of more than SectionPrefixMax letters, or with a mark no
// name may have (submodel.NameBadChars, control characters): it becomes a part of the names.
func checkSectionPrefix(prefix string) error {
	switch {
	case utf8.RuneCountInString(prefix) > SectionPrefixMax:
		return fieldErr("prefix", "section_prefix_too_long")
	case strings.ContainsAny(prefix, submodel.NameBadChars) || strings.ContainsFunc(prefix, unicode.IsControl):
		return fieldErr("prefix", "name_bad_char")
	}
	return nil
}

// sectionNameTaken: the name is another section's than self's, in any case.
func sectionNameTaken(all []db.ServerSection, name string, self int64) bool {
	return slices.ContainsFunc(all, func(s db.ServerSection) bool { return s.ID != self && strings.EqualFold(s.Name, name) })
}

// sectionWriteError is err of a section's write, the database's refusal of a name taken in
// another case (which the check before it did not see yet) told as the check tells it.
func sectionWriteError(err error) error {
	if store.IsUnique(err) {
		return errSectionNameTaken
	}
	return err
}
