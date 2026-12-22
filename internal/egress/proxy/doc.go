// Package proxy is mikan-egress, the way out of an addon in a container (spec §10.4). It listens
// on the gateway of the addons' bridge and takes CONNECT alone: a tunnel to a host its
// installation may reach, with TLS in it that asks for that same host.
package proxy
