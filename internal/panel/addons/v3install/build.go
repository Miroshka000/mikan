package v3install

import (
	"errors"
	"slices"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3trust"
)

// ConsentBuild is a record of the host as the window of consent shows it.
func ConsentBuild(b v3host.Build) v3consent.ConsentBuild {
	return v3consent.ConsentBuild{ImageID: b.ImageID, ContextSHA256: b.ContextSHA256, From: slices.Clone(b.From),
		External: append([]string{}, b.External...), BuiltAt: time.UnixMilli(b.BuiltAt).UTC()}
}

// buildOf is what the image of the admin's own addon was made of, nil for an image that mikan addon
// build did not make here, whatever its name says (§2.8).
func (s *Service) buildOf(v v3trust.Verified) *v3consent.ConsentBuild {
	if s.d.Build == nil || !spec.NamedHostBuilt(v.Manifest.Runtime) {
		return nil
	}
	b, ok := s.d.Build(v.Digest)
	if !ok {
		return nil
	}
	shown := ConsentBuild(b)
	return &shown
}

// buildGone: the window is refused with err for the lack of the host's record of the image, which goes
// by the image's name was there as the admin looked. He is to look anew, and that window tells him why.
func buildGone(in v3consent.WindowInput, err error) bool {
	var refused *spec.InstallError
	return errors.As(err, &refused) && refused.Code == spec.CodeTierDenied && in.Build == nil && !in.DevUntil.IsZero() &&
		spec.NamedHostBuilt(in.Version.Manifest.Runtime)
}
