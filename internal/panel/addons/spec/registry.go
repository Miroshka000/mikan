package spec

import (
	"net"
	"strings"

	"mikan/internal/netaddr"
)

// PublicRegistry says whether the registry an image names, Docker Hub when it names none, is a
// public host. The root host pulls the image of an addon on its author's word, and that must not
// reach a loopback or a LAN endpoint. A name that is public may still lead to a private address:
// whoever has the image pulled looks it up right before.
func PublicRegistry(image string) bool {
	host := RegistryHost(image)
	return host == "" || netaddr.PublicHost(host)
}

// RegistryHost is the host of the registry an image names, as docker reads it: the first part
// when it looks like a host; "" for none, which is Docker Hub.
func RegistryHost(image string) string {
	first, _, ok := strings.Cut(image, "/")
	if !ok || !strings.ContainsAny(first, ".:") && first != "localhost" {
		return ""
	}
	if h, _, err := net.SplitHostPort(first); err == nil {
		return h
	}
	return first
}
