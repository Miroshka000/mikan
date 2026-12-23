package session

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
)

const (
	// hostDir is where the host puts the files of an installation into its container.
	hostDir              = "/run/mikan"
	defaultBootstrapFile = hostDir + "/bootstrap"
	bootstrapPrefix      = "mab_"
	// botTokenFile is beside the bootstrap wherever the host writes the two.
	botTokenFile = "bot_token"
	botTokenMark = ":mbt_" // after the number a framework wants before the colon
	// credentialFileMax is far over the length of a credential.
	credentialFileMax = 4 << 10

	modulePath = "github.com/Miroshka000/mikan/sdk/addon-go"
)

// PanelAddress is the address of the addon listener, which the host gives in MIKAN_API.
func PanelAddress() string { return os.Getenv("MIKAN_API") }

// BootstrapFile is the file with the bootstrap: the host's, or the one of MIKAN_BOOTSTRAP_FILE,
// where a process outside a container has it from mikan addon credentials.
func BootstrapFile() string {
	if file := os.Getenv("MIKAN_BOOTSTRAP_FILE"); file != "" {
		return file
	}
	return defaultBootstrapFile
}

// Contained tells whether file is the host's, and so the process one of its containers, which
// Docker starts again when it exits by itself.
func Contained(file string) bool { return path.Dir(filepath.ToSlash(file)) == hostDir }

// GoSDK is what this module says of itself in the handshake, such as go/1.0.0.
func GoSDK() string { return "go/" + ModuleVersion() }

// RelaySDK is GoSDK for the relay. Its image names the version, "" for that of the module.
func RelaySDK(version string) string {
	if version == "" {
		version = ModuleVersion()
	}
	return "relay/" + version
}

// ModuleVersion is the version of this module in the program, such as 1.0.0, or devel for none.
func ModuleVersion() string {
	const unknown = "devel"
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return unknown
	}
	version := ""
	for _, m := range append(info.Deps, &info.Main) {
		if m.Path == modulePath {
			version = strings.TrimPrefix(m.Version, "v")
		}
	}
	if version == "" || version == "(devel)" {
		return unknown
	}
	return version
}

// readBootstrap reads the bootstrap anew for each handshake: mikan addon rotate writes another
// one into the file of a running process. The errors name the file and never what is in it.
func readBootstrap(file string) (redact.Secret, error) {
	value, err := readCredential(file)
	if err != nil {
		return redact.Secret{}, fmt.Errorf("the bootstrap file %s: %w", file, err)
	}
	if !strings.HasPrefix(value, bootstrapPrefix) {
		return redact.Secret{}, fmt.Errorf("the bootstrap file %s has no %s… in it", file, bootstrapPrefix)
	}
	return redact.NewSecret(value), nil
}

// ReadBotToken reads the token of the bot's holder, which the host writes beside the bootstrap;
// MIKAN_BOT_TOKEN_FILE names another place.
func ReadBotToken(bootstrapFile string) (redact.Secret, error) {
	file := os.Getenv("MIKAN_BOT_TOKEN_FILE")
	if file == "" {
		file = filepath.Join(filepath.Dir(bootstrapFile), botTokenFile)
	}
	value, err := readCredential(file)
	if err != nil {
		return redact.Secret{}, fmt.Errorf("the bot token file %s: %w", file, err)
	}
	if !strings.Contains(value, botTokenMark) {
		return redact.Secret{}, fmt.Errorf("the bot token file %s has no <n>%s… in it", file, botTokenMark)
	}
	return redact.NewSecret(value), nil
}

// readCredential is the one word in file.
func readCredential(file string) (string, error) {
	f, err := os.Open(file) //nolint:gosec // G703: whoever runs the addon names the file in its environment
	if err != nil {
		return "", reasonOf(err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, credentialFileMax))
	if err != nil {
		return "", reasonOf(err)
	}
	value := strings.TrimSpace(string(raw))
	if strings.ContainsAny(value, " \t\r\n") {
		return "", errors.New("it has more than one word in it")
	}
	return value, nil
}

// reasonOf is err of os without the operation and the path it repeats.
func reasonOf(err error) error {
	var p *fs.PathError
	if errors.As(err, &p) {
		return p.Err
	}
	return err
}
