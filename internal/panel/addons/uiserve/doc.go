// Package uiserve serves the pages of the addons in the admin panel (spec §8.6): the files of
// the bundles the addons uploaded (v3store.UIBundles), to the frames the admin panel opens them
// in. A page never comes from the addon's container, and never changes without a manifest that
// names another bundle.
//
// # Where
//
// A file has one address on each of two origins:
//
//	https://<the addons' domain>/ui/<iid>/<sha256>/<file>
//	https://<the panel>/_a/<k>/<iid>/<sha256>/<file>
//
// The first is the pages' own (ServeDomain), once the addons have a domain with a certificate
// browsers trust (Origins). The second is the fallback on the panel's origin (ServeFallback),
// for the admin panel alone: on its own listener, never on the subscriptions' port or domain.
// Its <k> is an HMAC of the installation and the bundle by a key of the panel's own: the sha256
// of a published addon and its iid are known to anyone, and without <k> a scanner would tell a
// panel by them. FrameURL is the address a frame of the admin panel opens.
//
// # What is served
//
// The files of the bundle the running build's manifest names, while that build acts by its
// grant (v3auth.Install.Live): a suspension, a stop, a revocation or an update takes them away
// with the next request. Each comes under the policy of §8.6: a sandbox that gives the page an
// origin of its own, so that nothing of the panel's opens to it, and no way out but the
// bridge. On the panel's origin a page goes to a frame of the panel's alone and any other file to
// what an addon's page loads, by Sec-Fetch-Dest and Sec-Fetch-Site: never to a tab, nor to a page
// of the panel's as a script of its own, nor a page to another that goes there by itself. Whatever is not served meets the answer of an unknown path
// there. Nothing here redirects.
package uiserve
