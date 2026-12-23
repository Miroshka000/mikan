package tglink

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"mikan/internal/panel/panelimport"
)

// nativeToken is the panel's own subscription token: 24 letters and digits.
var nativeToken = regexp.MustCompile(`^[A-Za-z0-9]{24}$`)

// UserOfAddress is the subscription the path of an address leads to, the panel's own or one of the
// panel the users came from; false: to none. The own token is a path segment of 24 letters and
// digits. An old panel's address is taken as the panel serves it (panelimport.LinkToken), and only
// while old links are set up; the signature of a token Marzban or PasarGuard signed is checked as
// there (Verifier.User).
func (s *Service) UserOfAddress(ctx context.Context, urlPath string) (int64, bool, error) {
	for seg := range strings.SplitSeq(urlPath, "/") {
		if !nativeToken.MatchString(seg) {
			continue
		}
		u, err := s.d.Store.Q.GetUserBySubToken(ctx, seg)
		if err == nil {
			return u.ID, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, false, fmt.Errorf("tglink: the subscription of an address: %w", err)
		}
	}
	legacyPath, verifier, err := panelimport.LoadLegacy(ctx, s.d.Settings)
	if err != nil {
		return 0, false, fmt.Errorf("tglink: the old panel's links: %w", err)
	}
	token, _, ok := panelimport.LinkToken(urlPath, legacyPath)
	if !ok {
		return 0, false, nil
	}
	u, ok := verifier.User(ctx, s.d.Store.Q, token)
	return u.ID, ok, nil
}
