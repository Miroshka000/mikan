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
	CodeSecretsUnavailable = "secrets_unavailable" //nolint:gosec // G101 takes the code for a credential.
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
	// CodeDocumentInvalid: the plan, or a document of it, does not hold by its signature, its hash or its form.
	CodeDocumentInvalid = "document_invalid"
)

// CodeTexts say what each of these codes means, for the admin. The rest have theirs in spec.Errors.
var CodeTexts = map[string]spec.Text{
	CodeInternal: {Ru: "Внутренняя ошибка панели, подробности в её журнале", En: "An internal error of the panel, its log has the details"},
	CodeSecretsUnavailable: {Ru: "У панели нет ключа, которым она шифрует секреты: файла secrets/addon_master_key на сервере",
		En: "The panel has no key to encrypt secrets with: the file secrets/addon_master_key on the server"},
	CodeSecretNotDeclared: {Ru: "Версия v3 не объявляет секретом ключ провайдера, который был в прежней", En: "The version of v3 does not declare the provider's key of the one before as a secret"},
	CodeNotCovered:        {Ru: "Версия v3 просит больше, чем было у прежней", En: "The version of v3 asks for more than the one before had"},
	CodeNotOfficial:       {Ru: "Это не официальный аддон mikan", En: "It is not an official addon of mikan"},
	CodeIIDTaken:          {Ru: "Этот аддон уже установлен под другим id, или его id занят", En: "The addon is installed under another id already, or its id is taken"},
	CodeVersionSwapped:    {Ru: "Под номером этой версии панель уже видела другой манифест", En: "The panel has seen another manifest under the number of this version"},
	CodePlanMismatch:      {Ru: "План сервера называет не ту сборку, что каталог", En: "The server's plan names another build than the catalog"},
	CodeDocumentInvalid:   {Ru: "Документ каталога повреждён или подделан", En: "A document of the catalog is damaged or forged"},
}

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
	case errors.As(err, &document), errors.Is(err, v3trust.ErrNotListed), errors.Is(err, errOtherBytes), errors.Is(err, errPlanForm), errors.Is(err, fs.ErrNotExist):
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
