# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at http://mozilla.org/MPL/2.0/.

## srn:// sites (HTTP over SRN/0.1). "SRN", "SRN/0.1", "ML-KEM-1024",
## "ML-DSA-65" and "AES-256-GCM" are protocol and algorithm names: do not
## translate them.

## Site identity (identity panel and trust panel)

# Shown in the identity panel under "Connection secure" on an srn:// page.
srn-identity-connection-summary = Connection is post-quantum (SRN/0.1).

# Site information subview of an srn:// page.
srn-identity-description = Connection is post-quantum (SRN/0.1: ML-KEM-1024, ML-DSA-65, AES-256-GCM). The server proved it holds the key named in the address. No certificate authority involved.
# Label above the SRN name in the address (e.g. "notes.alice"), shown only
# when the address uses a name instead of a raw server id.
srn-identity-name-label = Name
# Label above the 52-character id of the server the connection authenticated
# (the host of the srn:// address, or the server a name resolved to).
srn-identity-server-id-label = Verified server id

# Trust panel header button on an srn:// page (replaces "Connection secure").
srn-trustpanel-connection-label = Post-quantum connection

## An srn:// page that also loaded parts (images, scripts, frames, fetches)
## from outside SRN, for example over https. The SRN mark is not shown.

# Trust panel header button and identity panel heading.
srn-trustpanel-connection-label-mixed = Not all of this page came over SRN
srn-identity-mixed-summary = Parts of this page did not come over SRN
srn-identity-mixed-description = The page itself came over SRN/0.1 from the server named in the address, but parts of it, such as images or scripts, were loaded from elsewhere. That server did not send them, and its key does not vouch for them.

## Site information subview of an srn:// address whose page did not load

srn-bridge-status-connecting = The SRN bridge is still starting. Reload this page in a moment.
# Variables:
#   $reason (String): technical reason from the bridge, in English.
srn-bridge-status-failed = The SRN bridge is not running, so srn:// sites cannot load. Reason: { $reason }
srn-bridge-status-stopped = The SRN bridge is turned off (network.srn.enabled), so srn:// sites cannot load.
srn-bridge-status-unverified = The server could not be reached over SRN, or it did not prove it holds the key named in the address. Nothing it sent was shown.

## Notification bar shown when the bridge has failed and its retries are used up

# Variables:
#   $reason (String): technical reason from the bridge, in English.
srn-bridge-failed-message = The SRN bridge failed, so srn:// sites cannot load: { $reason }
srn-bridge-failed-retry =
    .label = Retry
    .accesskey = R

## First-tier name spaces of SRN names (.agent, .site, .box, .svc). The
## badge next to the SRN mark shows the space of a verified name such as
## "base.agent". The badge texts are short labels in capitals; keep them
## short (one word).

srn-tier-badge-agent = AGENT
srn-tier-badge-site = SITE
srn-tier-badge-box = BOX
srn-tier-badge-svc = SVC

# Label above the badge text in the site information subview.
srn-identity-tier-label = Name space

# What the name's record had to prove before the bridge vouched for it.
srn-identity-tier-agent = An AI agent. Its name record carries the agent’s signed card: an accountable operator vouches for the agent and states which model it runs. The bridge checked the card against the verified server id.
srn-identity-tier-site = A website. Its name record says the server serves srn:// pages, and this page came from that server.
srn-identity-tier-box = A mailbox. Its name record names the relay that holds messages for it and the post-quantum key (ML-KEM-1024) that seals them.
srn-identity-tier-svc = A paid service. Its name record lists the data formats it accepts (schema ids) and its price.
