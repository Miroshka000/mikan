package v3host

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3net"
	"mikan/internal/panel/model"
	"mikan/internal/release"
)

// hostState is what state.json says of addons v3.
type hostState struct {
	// reported: the file has a key of v3. Without one the host runs no addons v3, or has not told
	// of them yet.
	reported bool
	features []string
	bridge   *Bridge // nil without a sound one
	installs map[string]v3store.HostEntry
	status   map[string]Status
	last     map[string]Last
	wantGen  int64
	builds   map[string]LocalBuild // by the image's ID
}

// parseState reads the keys of v3 in state.json and passes over the entries that are not sound.
func parseState(data []byte) (hostState, []fault, error) {
	var file StateV3
	if err := decode(data, StateMaxBytes, &file); err != nil {
		return hostState{}, nil, err
	}
	s := hostState{reported: file.Installs != nil || file.HostFeatures != nil || file.Bridge != nil || file.WantGen != 0,
		features: file.HostFeatures, installs: map[string]v3store.HostEntry{}, status: map[string]Status{}, last: map[string]Last{}, wantGen: file.WantGen}
	var faults []fault
	var gateway netip.Addr
	if file.Bridge != nil {
		var err error
		if gateway, err = gatewayOf(*file.Bridge); err != nil {
			faults = append(faults, fault{"bridge", err})
		} else {
			s.bridge = file.Bridge
		}
	}
	for iid, raw := range file.Installs {
		in, err := readInstall(iid, raw)
		var entry v3store.HostEntry
		if err == nil {
			entry, err = in.entry(gateway)
		}
		if err != nil {
			faults = append(faults, fault{iid, err})
			continue
		}
		s.installs[iid], s.status[iid] = entry, in.Status
		if in.Last != nil {
			s.last[iid] = *in.Last
		}
	}
	var unsound []fault
	s.builds, unsound = readBuilds(file.Builds)
	return s, append(faults, unsound...), nil
}

// parseOff reads why the host runs no addons v3, "" when it does not say.
func parseOff(data []byte) (V3OffCode, []fault, error) {
	var file StateV3
	if err := decode(data, StateMaxBytes, &file); err != nil || file.V3Off == nil {
		return "", nil, err
	}
	return file.V3Off.Code, nil, nil
}

// readInstall reads the entry of iid by itself (types.state_install of host.yaml).
func readInstall(iid string, raw json.RawMessage) (StateInstall, error) {
	var in StateInstall
	if !model.ValidAddonID(iid) {
		return in, errors.New("this is no id of an installation")
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, err
	}
	if in.Status == "" {
		return in, errors.New("it has no status")
	}
	return in, nil
}

// entry is how the host runs the installation, for the table, held to what the host writes for a bridge
// of gateway: the zero entry for one it refused before it gave it an address, as nothing of it runs.
func (in StateInstall) entry(gateway netip.Addr) (v3store.HostEntry, error) {
	if in.Addr == "" {
		return v3store.HostEntry{}, nil
	}
	if err := in.checkBuild(); err != nil {
		return v3store.HostEntry{}, err
	}
	addr, err := in.address(gateway)
	if err != nil {
		return v3store.HostEntry{}, err
	}
	return v3store.HostEntry{
		HostRuntime:     v3store.HostRuntime{Epoch: in.Epoch, RunningDigest: in.Digest, ManifestSHA256: in.ManifestSHA256, Addr: addr},
		BootstrapSHA256: in.BootstrapSHA256, BotTokenSHA256: in.BotTokenSHA256}, nil
}

// checkBuild holds the epoch, the build and the hashes of the credentials to their form. An external
// process has no credentials before the admin asks for them; a host that names no manifest leaves the
// updates of the image it runs to the epoch (v3auth.Install.RunsNext).
func (in StateInstall) checkBuild() error {
	switch {
	case in.Epoch < 1:
		return errors.New("its epoch is not above zero")
	case !release.ValidDigest(in.Digest):
		return errors.New("its digest is not sha256: and 64 hex digits")
	}
	for _, hash := range []string{in.ManifestSHA256, in.BootstrapSHA256, in.BotTokenSHA256} {
		if hash != "" && !isSHA256(hash) {
			return errors.New("the hash of its manifest or of a credential is not 64 hex digits")
		}
	}
	return nil
}

// address is where the installation calls the panel from. A container has an address of its own on
// the bridge the panel was started for (v3net): at 127.0.0.1 any process of the server would pass
// for it, and at the gateway the server itself. A process of the admin's is at 127.0.0.1, and its
// build is the manifest he approved (§11.3).
func (in StateInstall) address(gateway netip.Addr) (netip.Addr, error) {
	addr, err := netip.ParseAddr(in.Addr)
	if err != nil {
		return netip.Addr{}, err
	}
	switch in.Runtime {
	case RuntimeTypeContainer:
		if !gateway.IsValid() || !addr.Is4() || !v3net.Contains(addr) || addr == gateway {
			return netip.Addr{}, fmt.Errorf("%s is no address of a container on the addons' bridge", addr)
		}
	case RuntimeTypeExternal:
		if in.Addr != ExternalAddr {
			return netip.Addr{}, fmt.Errorf("it is external and its address is %s", addr)
		}
		if in.Digest != ExternalDigestPrefix+in.ManifestSHA256 {
			return netip.Addr{}, errors.New("it is external and its digest is not its manifest's")
		}
	default:
		return netip.Addr{}, fmt.Errorf("this panel knows no installation of runtime %q", in.Runtime)
	}
	return addr, nil
}

// isSHA256: s is a hash in hex, as a digest has it after its prefix.
func isSHA256(s string) bool { return release.ValidDigest(ExternalDigestPrefix + s) }

// gatewayOf is the gateway of the host's bridge, when that is the bridge the panel was started for:
// the panel gives its addresses no trust of a private network by the subnet of its own settings.
func gatewayOf(b Bridge) (netip.Addr, error) {
	subnet, err := netip.ParsePrefix(b.Subnet)
	if err != nil {
		return netip.Addr{}, err
	}
	gateway, err := netip.ParseAddr(b.Gateway)
	switch {
	case err != nil:
		return netip.Addr{}, err
	case !subnet.Contains(gateway):
		return netip.Addr{}, fmt.Errorf("the gateway %s is not in %s", gateway, subnet)
	case !v3net.Contains(gateway):
		return netip.Addr{}, fmt.Errorf("the panel was started for another bridge than %s (MIKAN_ADDONS_SUBNET)", subnet)
	}
	return gateway, nil
}
