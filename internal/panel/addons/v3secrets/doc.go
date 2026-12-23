// Package v3secrets keeps the secrets an admin enters for an addon of protocol v3 (spec §9.3): a
// partner's token, a provider's key, an address that is a secret itself.
//
// A value lives in two places: in the form while the admin types it, and here. The database has it
// encrypted (addon_secrets), under the panel's master key, a file of the server the installer
// makes once and gives the panel's container alone (secrets/addon_master_key). So a dump of the
// database and the copy of it in Telegram hold ciphertext; the installer's own backup holds the
// key beside it, as it holds every other secret of the server.
//
//	key         32 bytes, 64 hex digits in the file; key_id is the first 8 bytes of
//	            sha256("mikan addon master key id\n" + key) in hex
//	encryption  AES-256-GCM, a random nonce of 12 bytes for each value, the additional data
//	            iid|name: a value opens for the installation and the name it was entered for alone
//
// The version of the addon is not in the additional data, or an update would lose every secret.
// What is done with a value, its hosts, its place in a request and whether the addon may read
// it, is not kept with it either: the manifest of the build that runs says so, and an update's
// says otherwise from its handshake on.
//
// A panel with another key, one restored from its copy in Telegram or moved without the secrets
// directory, or with none, cannot read what is there. The secret is then in the state reenter:
// the admin enters it again, and what was kept stays until then, as the key may come back.
//
// What an admin enters is Changes until it is saved: checked by the manifest and credscan,
// offered to the addon as a draft it uses by reference alone (Service.Offer), and written in the
// transaction of the settings it came with (v3settings).
//
// What an addon does with its secrets is Uses: a request of net/fetch, a check of a signature, and a
// value or a signature for the secrets its manifest lets it read. Checks that fail are bounded, or a
// secret would be guessed by them; those of a payment's notification are bounded by the notification.
//
// A value leaves the package by Service.Values, Service.ByReference and Uses alone. It is in no error,
// no line of a log and no line of the journal, whose lines name the secret.
package v3secrets
