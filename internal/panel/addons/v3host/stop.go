package v3host

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"

	"mikan/internal/panel/model"
)

// stagedStops is where a request to stop is written before it moves to StopDir, whole: a unit of the
// host's wakes up on any file there, and half a request would be taken for one.
const stagedStops = StopDir + ".tmp"

// stopIDHalf is half of the id of a request to stop, in bytes: the first half is the panel process's own,
// the second the request's.
const stopIDHalf = 8

// Stop implements v3auth.Host. The host takes the request (StopDir) by a unit of its own, not behind an
// update of mikan that may hold its lock for hours: it marks the installation, cuts it off and stops
// the container. want.json says the same for later. It waits until the host tells of that in its marks
// or has applied that want.json; at the end of ctx it is an error, and the request stands.
func (h *Host) Stop(ctx context.Context, iid string) error {
	if !model.ValidAddonID(iid) {
		return fmt.Errorf("v3host: stop %q: this is no id of an installation", iid)
	}
	request := StopRequest{Format: FileFormat, ID: h.newStopID(), At: h.stamp()}
	err := h.putStop(iid, request)
	want := h.ask()
	if err != nil {
		return err
	}
	for !h.stopDone(iid, request, want) {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("v3host: the host does not tell that %s is stopped: %w", iid, err)
		}
		h.reader.Refresh() // a second after the last look at the earliest
	}
	return nil
}

// putStop hands the host the request to stop iid, whole or not at all. One that waits there already
// gives way to it: it is of an earlier time, so the host has done it with this one.
func (h *Host) putStop(iid string, request StopRequest) error {
	if err := h.put(request, StopMaxBytes, stagedStops, request.ID); err != nil {
		return err
	}
	staged := h.at(stagedStops, request.ID)
	err := os.MkdirAll(h.at(StopDir), hostDirMode)
	if err == nil {
		err = os.Rename(staged, h.at(StopDir, iid))
	}
	if err != nil {
		return errors.Join(fmt.Errorf("v3host: ask the host to stop %s: %w", iid, err), os.Remove(staged))
	}
	return nil
}

// stopDone: the host has done what request asks of iid. Its mark tells of the request, or of a later
// one, and iid is cut off. Or the host has applied want, the want.json asked for with the request, or a
// later one when that could not be written: of a removed installation it takes the mark away with all the
// rest, maybe between two looks at it.
func (h *Host) stopDone(iid string, request StopRequest, want *writing) bool {
	mark, marked := h.reader.Stops()[iid]
	if marked && (mark.Req == request.ID || mark.ReqAt >= request.At) && h.cutOff(iid, mark) {
		return true
	}
	select {
	case <-want.over:
		applied := h.reader.WantGen()
		return want.err == nil && applied >= want.gen || applied > request.At
	default:
		return false
	}
}

// cutOff: the stop of mark is in effect. A container's traffic is dropped, or it has stopped: without
// nftables the host marks it first and then takes ten seconds and more for the rest. The process of an
// admin's, which is not the host's to stop, and an installation that runs nothing are stopped by the
// mark: no credential of theirs opens anything.
func (h *Host) cutOff(iid string, mark Stop) bool {
	runtime, _ := h.reader.table.Runtime(iid)
	return mark.NFT || mark.Container || !runtime.Addr.IsValid() || runtime.Addr.IsLoopback()
}

// newStopID is a random id in the form of the host's own (stops.json), by whose first half this process
// knows its requests again in the marks.
func (h *Host) newStopID() string { return h.requests + randomHex(stopIDHalf) }

// randomHex is n random bytes in hex.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails since Go 1.24
	return hex.EncodeToString(b)
}
