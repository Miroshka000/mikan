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
	// bootstrapFileMax is far over the 47 characters of a bootstrap.
	bootstrapFileMax = 4 << 10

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
func GoSDK() string {
	const name = "go/"
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return name + "devel"
	}
	version := ""
	for _, m := range append(info.Deps, &info.Main) {
		if m.Path == modulePath {
			version = strings.TrimPrefix(m.Version, "v")
		}
	}
	if version == "" || version == "(devel)" {
		return name + "devel"
	}
	return name + version
}

// readBootstrap reads the bootstrap anew for each handshake: mikan addon rotate writes another
// one into the file of a running process. The errors name the file and never what is in it.
func readBootstrap(file string) (redact.Secret, error) {
	f, err := os.Open(file)
	if err != nil {
		return redact.Secret{}, fmt.Errorf("the bootstrap file %s: %w", file, reasonOf(err))
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, bootstrapFileMax))
	if err != nil {
		return redact.Secret{}, fmt.Errorf("the bootstrap file %s: %w", file, reasonOf(err))
	}
	value := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(value, bootstrapPrefix) || strings.ContainsAny(value, " \t\r\n") {
		return redact.Secret{}, fmt.Errorf("the bootstrap file %s has no %s… in it", file, bootstrapPrefix)
	}
	return redact.NewSecret(value), nil
}

// reasonOf is err of os without the operation and the path it repeats.
func reasonOf(err error) error {
	var p *fs.PathError
	if errors.As(err, &p) {
		return p.Err
	}
	return err
}
