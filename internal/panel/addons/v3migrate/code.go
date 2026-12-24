package v3migrate

import (
	"errors"
	"io/fs"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/addons/v3trust"
)

// The codes of what the move alone is refused for. The rest are those of errors.yaml.
const (
	// CodeInternal: the database, or this code. The next try may go through.
	CodeInternal = "internal"
	// CodeSecretsUnavailable: the panel has no master key to seal the provider's keys with.
	CodeSecretsUnavailable = "secrets_unavailable"
	// CodeSecretNotDeclared: *SecretNotDeclaredError.
	CodeSecretNotDeclared = "secret_not_declared"
	// CodeNotCovered: a payment adapter asks for what nobody approved.
	CodeNotCovered = "not_covered"
	// CodeNotOfficial: the plan brings an addon mikan does not build.
	CodeNotOfficial = "not_official"
	// CodeIIDTaken: the addon is installed under another id already, or another one has its id.
	CodeIIDTaken = "iid_taken"
	// CodeVersionSwapped: the panel has another manifest signed as this version.
	CodeVersionSwapped = "version_swapped"
	// CodePlanMismatch: the documents are of another build than the plan names.
	CodePlanMismatch = "plan_mismatch"
	// CodeDocumentInvalid: a document of the plan does not hold, by its signature, its hash or its form.
	CodeDocumentInvalid = "document_invalid"
)

// Code tells in one word why an addon did not go over, or why a plan is of no use (Status.Code): for the
// page, the journal and the host. Of what a new plan alone can mend, and what the next try may, it is for
// the caller to tell apart.
func Code(err error) string {
	var undeclared *SecretNotDeclaredError
	var refused *spec.InstallError
	var document *v3trust.DocumentError
	switch {
	case errors.As(err, &undeclared): // it is an InstallError too
		return CodeSecretNotDeclared
	case errors.Is(err, v3install.ErrVersionSwapped):
		return CodeVersionSwapped
	case errors.Is(err, v3secrets.ErrUnavailable):
		return CodeSecretsUnavailable
	case errors.Is(err, errNotOfficial):
		return CodeNotOfficial
	case errors.Is(err, errNotCovered):
		return CodeNotCovered
	case errors.Is(err, errOtherBuild):
		return CodePlanMismatch
	case errors.Is(err, v3store.ErrIIDTaken), installedAs(err) != "":
		return CodeIIDTaken
	case errors.As(err, &refused):
		return refused.Code
	case errors.Is(err, v3trust.ErrSignature):
		return manifest.CodeSignature
	case errors.As(err, &document), errors.Is(err, v3trust.ErrNotListed), errors.Is(err, errOtherBytes), errors.Is(err, fs.ErrNotExist):
		return CodeDocumentInvalid
	}
	return CodeInternal
}

// installedAs is the installation an *v3store.InstalledError names, "" for another error.
func installedAs(err error) string {
	var installed *v3store.InstalledError
	if errors.As(err, &installed) {
		return installed.IID
	}
	return ""
}
