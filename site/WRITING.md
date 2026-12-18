# Writing for the site

How the landing page and the docs talk, so that new pages sound like the rest.

## Who we write for

Someone who runs a VPN for other people: family and friends, a community or paying
customers. They can rent a server and paste a command, and they know words like VLESS or
Happ. They are tired of hand-made configs, blocked ports and "it does not work" messages.
mikan exists to make that simple, so every text should leave the reader with less to do.

## Voice

- **Start with what the reader gets**, then how it works. "The panel moves a blocked
  protocol to a free port" comes before "the node embeds Citrus as a library".
- **Calm and exact.** No "best", "revolutionary" or exclamation marks. A number or a
  concrete case says more: "about 14 MB of memory", "two different networks".
- **Plain words, short sentences.** One idea per sentence. Address the reader as «вы» /
  "you". Prefer a verb to a chain of nouns.
- **Honest about limits.** Say what is not there yet (see start/compare) instead of
  hiding it.
- **The panel and its core are one piece of work.** Citrus is our core, not a dependency:
  talk about it with the same care as the panel.

## One fact, one home

The main thing that made the old texts tiring: the same facts in every section and on
every page. Now each fact has one home, and other places link to it.

| Fact | Its home |
| --- | --- |
| What mikan promises, in one breath | the landing hero |
| What the panel does on its own | the landing cards, start/overview |
| What Citrus is and gives | the landing core block, start/citrus |
| Which app gets which protocol | the landing table, protocols/presets |
| Lists of apps, protocols, other panels | the page about them (subscriptions/compatible-apps, protocols/presets, operations/import) |
| How mikan differs from other panels | start/compare |

So on any other page, do not re-introduce mikan or re-list features: link to the home.
Long lists of names ("Happ, v2RayTun, Koala Clash, Clash Verge, Hiddify…") belong on
the one page that is about them; elsewhere say "the apps" and link there.

## Docs pages

- Open with one or two sentences: what this page helps you do and when you need it. Then
  the steps or the reference.
- "Since 0.5.3.0" goes in a note or in brackets, not in the opening sentence.
- Keep the Russian and English pages saying the same things; each should read as if
  written in its own language, not translated.
- Russian: a no-break space before an em dash (`\u00a0—` in `landing.ts`), «ёлочки» for
  quotes.

## Donations

The site is about the panel. Support links stay quiet: the header button and the footer
link. Funding goals live on the support page only, not on the landing.
