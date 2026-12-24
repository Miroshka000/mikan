//go:build linux && addonsnet

package driver

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"time"
)

// The names of the images. Both hold the probe and nothing else, so what a container has beside it
// is the host's; the second one asks for a volume, as many images do.
const (
	probeImage  = "probe"
	volumeImage = "volume"
	// volumePath is its VOLUME.
	volumePath = "/data"
)

// Docker's names for the parts of an image.
const (
	manifestType = "application/vnd.oci.image.manifest.v1+json"
	configType   = "application/vnd.oci.image.config.v1+json"
	layerType    = "application/vnd.oci.image.layer.v1.tar+gzip"
)

// images are the images of the stand and the registry that has them: the host installs an addon by
// the digest of its image from a registry, and this is the way it takes here as well.
type images struct {
	host    string            // 127.0.0.1:PORT
	server  *httptest.Server  // docker manifest inspect asks nobody without TLS
	digests map[string]string // by the image's name
}

func (i *images) name(image string) string { return i.host + "/" + image }

// manifest is that of an addon of the admin's own (§2.5) in its container, and the digest of its image.
func (i *images) manifest(a addon) (text []byte, digest string) {
	image := cmp.Or(a.image, probeImage)
	hosts := make([]map[string]any, len(openNames))
	for n, name := range openNames {
		hosts[n] = map[string]any{"host": inZone(name)}
	}
	return localManifest(a.iid, hosts, map[string]any{
		"type": "container", "image": i.name(image), "digest": i.digests[image], "mem_mb": 64, "cpus": 0.5,
	}), i.digests[image]
}

func localManifest(iid string, egress []map[string]any, runtime map[string]any) []byte {
	text, err := json.Marshal(map[string]any{
		"manifest": 3, "ref": "local/" + iid, "version": "1.0.0", "name": map[string]string{"en": iid},
		"description": map[string]string{"en": "The probe of the network stand"}, "engines": map[string]string{"addon-api": ">=3.0 <4"},
		"egress": egress, "runtime": runtime,
	})
	if err != nil {
		panic(err) // strings and numbers
	}
	return text
}

// ref is the image by its digest, as docker run takes it.
func (i *images) ref(image string) string { return i.name(image) + "@" + i.digests[image] }

// serveImages builds the images of the probe's binary and serves them for as long as the driver runs.
// withSession has the addons shake hands with the panel that runs here: the driver's own does that for them.
func serveImages(withSession bool) (*images, error) {
	probe, err := os.ReadFile(filepath.Join(here.programs, "probe"))
	if err != nil {
		return nil, err
	}
	layer, diff, err := layerOf(probe)
	if err != nil {
		return nil, err
	}
	arguments := []string{"listen"}
	if withSession {
		arguments = append(arguments, "-session")
	}
	blobs := map[string][]byte{digestOf(layer): layer}
	found := &images{digests: map[string]string{}}
	for image, settings := range map[string]map[string]any{
		probeImage:  {"Entrypoint": []string{"/probe"}, "Cmd": arguments},
		volumeImage: {"Entrypoint": []string{"/probe"}, "Cmd": append(slices.Clone(arguments), "-stubborn"), "Volumes": map[string]any{volumePath: struct{}{}}},
	} {
		config, err := json.Marshal(map[string]any{
			"architecture": runtime.GOARCH, "os": "linux", "config": settings,
			"rootfs": map[string]any{"type": "layers", "diff_ids": []string{diff}},
		})
		if err != nil {
			return nil, err
		}
		manifest, err := json.Marshal(map[string]any{
			"schemaVersion": 2, "mediaType": manifestType,
			"config": descriptor(configType, config), "layers": []any{descriptor(layerType, layer)},
		})
		if err != nil {
			return nil, err
		}
		blobs[digestOf(config)], blobs[digestOf(manifest)] = config, manifest
		found.digests[image] = digestOf(manifest)
	}
	found.server = httptest.NewTLSServer(registry(blobs))
	found.host = found.server.Listener.Addr().String()
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: found.server.Certificate().Raw})
	if err := os.MkdirAll(found.trust(), 0o755); err != nil {
		return nil, err
	}
	return found, os.WriteFile(filepath.Join(found.trust(), "ca.crt"), certificate, 0o644)
}

// trust is where Docker looks for whom to believe about this registry.
func (i *images) trust() string { return filepath.Join("/etc/docker/certs.d", i.host) }

func (i *images) close() error {
	i.server.Close()
	return os.RemoveAll(i.trust())
}

// registry answers what docker asks to pull an image by its digest: a manifest and a blob have one
// name each, the hash of their bytes.
func registry(blobs map[string][]byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			return
		}
		digest := path.Base(r.URL.Path)
		blob, ok := blobs[digest]
		if !ok {
			http.NotFound(w, r)
			return
		}
		kind := "application/octet-stream"
		if path.Base(path.Dir(r.URL.Path)) == "manifests" {
			kind = manifestType
		}
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Docker-Content-Digest", digest)
		w.Header().Set("Content-Length", strconv.Itoa(len(blob)))
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(blob))
	})
}

func descriptor(kind string, blob []byte) map[string]any {
	return map[string]any{"mediaType": kind, "digest": digestOf(blob), "size": len(blob)}
}

func digestOf(blob []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(blob)) }

// layerOf packs the probe as the only file of an image, and gives the digest of the layer unpacked.
func layerOf(probe []byte) (layer []byte, diff string, err error) {
	var plain, packed bytes.Buffer
	files := tar.NewWriter(&plain)
	if err := files.WriteHeader(&tar.Header{Name: "probe", Mode: 0o755, Size: int64(len(probe))}); err != nil {
		return nil, "", err
	}
	if _, err := files.Write(probe); err != nil {
		return nil, "", err
	}
	if err := files.Close(); err != nil {
		return nil, "", err
	}
	zipped := gzip.NewWriter(&packed)
	if _, err := zipped.Write(plain.Bytes()); err != nil {
		return nil, "", err
	}
	if err := zipped.Close(); err != nil {
		return nil, "", err
	}
	return packed.Bytes(), digestOf(plain.Bytes()), nil
}

const (
	controlName    = "netstand-control"
	controlNetwork = "netstand-plain"
	// controlPort is where the control's own port is published, as a site beside the panel has it:
	// Docker leads there by a rule of its own, past the server's listeners.
	controlPort = 18081
)

// startControls starts two containers as Docker makes them, on a network of their own. Their questions
// go to the zone's server alone: of those a server has for itself, Docker asks whichever comes first.
func startControls(from *images) error {
	stopControls()
	if _, err := command("docker", "network", "create", controlNetwork); err != nil {
		return err
	}
	for name, publish := range map[string]string{controlName: strconv.Itoa(controlPort) + ":7353", controlName + "2": "127.0.0.1::7353"} {
		if _, err := command("docker", "run", "-d", "--name", name, "--restart", "unless-stopped", "--network", controlNetwork,
			"--dns", here.dns.String(), "-p", publish, from.ref(probeImage)); err != nil {
			return err
		}
	}
	return nil
}

func stopControls() {
	// They are not there at the first start, and nobody cares at the end.
	_, _ = command("docker", "rm", "-f", controlName, controlName+"2")
	_, _ = command("docker", "network", "rm", controlNetwork)
}

// tearDown leaves the installation to stand.sh, which takes it off with the switch. false: something went
// wrong that no test has told of.
func tearDown() (ok bool) {
	stopControls()
	decoys.close()
	ok = true
	if ours != nil {
		if err := ours.close(); err != nil {
			fmt.Fprintln(os.Stderr, "the panel, after the last test:", err)
			ok = false
		}
	}
	if registered != nil {
		if err := registered.close(); err != nil {
			fmt.Fprintln(os.Stderr, "the stand:", err)
		}
	}
	return ok
}
