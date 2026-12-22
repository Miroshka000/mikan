package v3host

import (
	"cmp"
	"encoding/json"

	"mikan/internal/panel/addons/v3auth"
)

// Handshaken implements v3auth.HandshakeObserver: it tells the host that the build of inst's epoch is
// up, which the host waits for after a start (§11.5). It says so once an epoch: the file tells which
// epoch it was last, so a session renewed in it, after a restart of the panel as well, is no news. A
// handshake of an epoch the host has left by now is not told of: it would take the place of the one
// the host waits for. The handshake stands when the file cannot be written: the log says so, and the
// next session of the epoch tries again.
func (h *Host) Handshaken(inst v3auth.Install) {
	h.signals.Lock()
	defer h.signals.Unlock()
	if runtime, ok := h.reader.table.Runtime(inst.IID); !ok || runtime.Epoch != inst.Epoch {
		return
	}
	signal := Handshake{Format: FileFormat, Epoch: inst.Epoch, Digest: inst.RunningDigest,
		ManifestSHA256: cmp.Or(inst.RunningManifestSHA256, inst.Grant.ManifestSHA256)}
	var told Handshake
	if data, err := readFile(h.at(HandshakeDir, inst.IID+HandshakeExt), HandshakeMaxBytes); err == nil && json.Unmarshal(data, &told) == nil {
		told.At = 0
	}
	if told == signal {
		return
	}
	signal.At = h.now().UnixMilli()
	if err := h.put(signal, HandshakeMaxBytes, HandshakeDir, inst.IID+HandshakeExt); err != nil {
		h.log.Error("addons v3: the host is not told of a handshake, it may take the build for one that did not start", "addon", inst.IID, "err", err)
	}
}
