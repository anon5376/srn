/* This Source Code Form is subject to the terms of the Mozilla Public
 * License, v. 2.0. If a copy of the MPL was not distributed with this
 * file, You can obtain one at http://mozilla.org/MPL/2.0/. */

#include "nsSrnProtocolHandler.h"

#include <string.h>

#include "mozilla/ClearOnShutdown.h"
#include "mozilla/Preferences.h"
#include "mozilla/Services.h"
#include "mozilla/StaticPrefs_network.h"
#include "mozilla/StaticPtr.h"
#include "nsCOMPtr.h"
#include "nsIChannel.h"
#include "nsIHttpChannel.h"
#include "nsIHttpChannelInternal.h"
#include "nsIHttpProtocolHandler.h"  // NS_HTTP_ON_*_TOPIC
#include "nsILoadInfo.h"
#include "nsIObserverService.h"
#include "nsIProxiedChannel.h"
#include "nsIProxyInfo.h"
#include "nsIURI.h"
#include "nsNetUtil.h"
#include "nsReadableUtils.h"
#include "nsThreadUtils.h"
#include "nsXULAppAPI.h"

namespace mozilla::net {

namespace {

constexpr size_t kHostIdLength = 52;  // base32 of a 32-byte id, no padding

// SRN Names v0.1 (prototype/NAMES-CONTRACT.md in the SRN repository).
constexpr size_t kMaxNameLength = 200;
constexpr size_t kMaxNameLabelLength = 63;
constexpr size_t kMaxNameLabels = 4;

constexpr auto kTokenHeader = "Srn-Bridge-Token"_ns;
constexpr auto kVerifiedPeerHeader = "Srn-Verified-Peer"_ns;
constexpr auto kVerifiedNameHeader = "Srn-Verified-Name"_ns;

// Load flags every bridge channel carries.
//  LOAD_ANONYMOUS: no cookies, no HTTP auth, no client certs. Every srn site
//    is served from the same loopback host, so ambient credentials would be
//    shared across all srn sites.
//  INHIBIT_CACHING | LOAD_BYPASS_CACHE: the HTTP cache keys on the bridge
//    URL, not the srn URL, and is not reachable by the response check below
//    in a uniform way. Keep srn responses out of it (prototype: correctness
//    and a simple security argument over speed).
//  LOAD_BYPASS_SERVICE_WORKER: interception is keyed on the bridge URL.
constexpr nsLoadFlags kBridgeLoadFlags =
    nsIRequest::LOAD_ANONYMOUS | nsIRequest::INHIBIT_CACHING |
    nsIRequest::LOAD_BYPASS_CACHE | nsIChannel::LOAD_BYPASS_SERVICE_WORKER;

bool IsBase32LowerChar(char aChar) {
  return (aChar >= 'a' && aChar <= 'z') || (aChar >= '2' && aChar <= '7');
}

bool IsNameChar(char aChar) {
  return (aChar >= 'a' && aChar <= 'z') || (aChar >= '0' && aChar <= '9') ||
         aChar == '-';
}

bool IsValidNameLabel(const nsACString& aLabel) {
  if (aLabel.IsEmpty() || aLabel.Length() > kMaxNameLabelLength ||
      aLabel.First() == '-' || aLabel.Last() == '-') {
    return false;
  }
  // "xn--" labels are IDNA (punycode): the address bar would show them as
  // Unicode, which allows look-alike names. Not addressable here.
  if (StringBeginsWith(aLabel, "xn--"_ns)) {
    return false;
  }
  for (char c : aLabel.View()) {
    if (!IsNameChar(c)) {
      return false;
    }
  }
  return true;
}

// The URL parser treats a host whose last label is a number (decimal, or
// hex "0x...") as IPv4 and rewrites it ("0" -> "0.0.0.0"), so such a name
// could silently become another name. WHATWG "ends in a number".
bool IsNumericLabel(const nsACString& aLabel) {
  nsDependentCSubstring digits(aLabel);
  if (StringBeginsWith(aLabel, "0x"_ns)) {
    digits.Rebind(aLabel, 2);
    for (char c : digits.View()) {
      if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) {
        return false;
      }
    }
    return true;
  }
  for (char c : digits.View()) {
    if (c < '0' || c > '9') {
      return false;
    }
  }
  return true;
}

}  // namespace

////////////////////////////////////////////////////////////////////////////////
// nsSrnProtocolHandler

NS_IMPL_ISUPPORTS(nsSrnProtocolHandler, nsIProtocolHandler)

// static
bool nsSrnProtocolHandler::IsValidHostId(const nsACString& aHost) {
  if (aHost.Length() != kHostIdLength) {
    return false;
  }
  for (char c : aHost.View()) {
    if (!IsBase32LowerChar(c)) {
      return false;
    }
  }
  return true;
}

// static
bool nsSrnProtocolHandler::IsValidName(const nsACString& aHost) {
  if (aHost.IsEmpty() || aHost.Length() > kMaxNameLength ||
      IsValidHostId(aHost)) {
    return false;
  }
  size_t labels = 0;
  size_t start = 0;
  while (true) {
    int32_t dot = aHost.FindChar('.', start);
    size_t end = dot == kNotFound ? aHost.Length() : size_t(dot);
    if (++labels > kMaxNameLabels ||
        !IsValidNameLabel(Substring(aHost, start, end - start))) {
      return false;
    }
    if (dot == kNotFound) {
      return !IsNumericLabel(Substring(aHost, start));
    }
    start = end + 1;
  }
}

// static
nsresult nsSrnProtocolHandler::NewBridgeURI(nsIURI* aSrnURI, uint32_t aPort,
                                            nsACString& aHost,
                                            nsIURI** aResult) {
  NS_ENSURE_ARG_POINTER(aSrnURI);
  NS_ENSURE_ARG_POINTER(aResult);
  *aResult = nullptr;

  if (!aSrnURI->SchemeIs("srn")) {
    return NS_ERROR_UNKNOWN_PROTOCOL;
  }

  // nsStandardURL lower-cases and percent-decodes the host, so this is the
  // canonical form. Anything but a bare 52-char id or an SRN name is refused.
  nsAutoCString host;
  nsresult rv = aSrnURI->GetAsciiHost(host);
  NS_ENSURE_SUCCESS(rv, rv);
  if (!IsValidHostId(host) && !IsValidName(host)) {
    return NS_ERROR_MALFORMED_URI;
  }

  // srn://<id>:<port>/ would be a different origin for the same server, and
  // srn://user:pass@<id>/ has no meaning (there is no HTTP auth over SRN).
  int32_t port = -1;
  rv = aSrnURI->GetPort(&port);
  NS_ENSURE_SUCCESS(rv, rv);
  if (port != -1) {
    return NS_ERROR_MALFORMED_URI;
  }
  bool hasUserPass = false;
  rv = aSrnURI->GetHasUserPass(&hasUserPass);
  NS_ENSURE_SUCCESS(rv, rv);
  if (hasUserPass) {
    return NS_ERROR_MALFORMED_URI;
  }

  if (aPort == 0 || aPort > 65535) {
    return NS_ERROR_NOT_AVAILABLE;
  }

  // Path and query, already percent-encoded by nsStandardURL. The ref never
  // goes on the wire.
  nsAutoCString pathQuery;
  rv = aSrnURI->GetPathQueryRef(pathQuery);
  NS_ENSURE_SUCCESS(rv, rv);
  int32_t hash = pathQuery.FindChar('#');
  if (hash != kNotFound) {
    pathQuery.Truncate(hash);
  }
  if (pathQuery.IsEmpty() || pathQuery.First() != '/') {
    pathQuery.Insert('/', 0);
  }

  nsAutoCString spec("http://127.0.0.1:"_ns);
  spec.AppendInt(aPort);
  spec.Append('/');
  spec.Append(host);
  spec.Append(pathQuery);

  nsCOMPtr<nsIURI> bridgeURI;
  rv = NS_NewURI(getter_AddRefs(bridgeURI), spec);
  NS_ENSURE_SUCCESS(rv, rv);

  // http:// parsing normalises the path again (dot segments, %2e%2e). It
  // must not be able to climb out of /<host>/ and address another server id
  // through the bridge.
  nsAutoCString bridgeHost;
  int32_t bridgePort = -1;
  nsAutoCString bridgePath;
  if (NS_FAILED(bridgeURI->GetAsciiHost(bridgeHost)) ||
      NS_FAILED(bridgeURI->GetPort(&bridgePort)) ||
      NS_FAILED(bridgeURI->GetPathQueryRef(bridgePath))) {
    return NS_ERROR_MALFORMED_URI;
  }
  nsAutoCString prefix("/"_ns);
  prefix.Append(host);
  prefix.Append('/');
  if (!bridgeHost.EqualsLiteral("127.0.0.1") ||
      bridgePort != static_cast<int32_t>(aPort) ||
      !StringBeginsWith(bridgePath, prefix)) {
    return NS_ERROR_MALFORMED_URI;
  }

  aHost = host;
  bridgeURI.forget(aResult);
  return NS_OK;
}

NS_IMETHODIMP
nsSrnProtocolHandler::GetScheme(nsACString& aScheme) {
  aScheme.AssignLiteral("srn");
  return NS_OK;
}

NS_IMETHODIMP
nsSrnProtocolHandler::NewChannel(nsIURI* aURI, nsILoadInfo* aLoadInfo,
                                 nsIChannel** aResult) {
  NS_ENSURE_ARG_POINTER(aURI);
  NS_ENSURE_ARG_POINTER(aLoadInfo);
  NS_ENSURE_ARG_POINTER(aResult);
  *aResult = nullptr;

  if (!StaticPrefs::network_srn_enabled()) {
    return NS_ERROR_UNKNOWN_PROTOCOL;
  }

  // The token observer must be live before any bridge channel opens in the
  // parent. Normally the profile-after-change category entry starts it; this
  // covers xpcshell and any load before that point.
  if (XRE_IsParentProcess()) {
    if (NS_IsMainThread()) {
      SrnBridgeObserver::EnsureRegistered();
    } else {
      (void)NS_DispatchToMainThread(NS_NewRunnableFunction(
          "SrnBridgeObserver::EnsureRegistered",
          [] { SrnBridgeObserver::EnsureRegistered(); }));
    }
  }

  nsAutoCString host;
  nsCOMPtr<nsIURI> bridgeURI;
  nsresult rv = NewBridgeURI(aURI, StaticPrefs::network_srn_bridge_port(), host,
                             getter_AddRefs(bridgeURI));
  if (NS_FAILED(rv)) {
    return rv;
  }

  // Same loadInfo: the security checks (CheckLoadURI, CORS, mixed content,
  // CSP) all use NS_GetFinalChannelURI, which is the srn URI set below.
  nsCOMPtr<nsIChannel> channel;
  rv = NS_NewChannelInternal(getter_AddRefs(channel), bridgeURI, aLoadInfo);
  NS_ENSURE_SUCCESS(rv, rv);

  nsCOMPtr<nsIHttpChannel> httpChannel = do_QueryInterface(channel);
  if (!httpChannel) {
    return NS_ERROR_UNEXPECTED;
  }

  // The document URL, the origin and the parent-side match in
  // SrnBridgeObserver all key on these two.
  rv = channel->SetOriginalURI(aURI);
  NS_ENSURE_SUCCESS(rv, rv);
  rv = aLoadInfo->SetResultPrincipalURI(aURI);
  NS_ENSURE_SUCCESS(rv, rv);

  // Callers such as NS_NewChannelInternal(..., aLoadFlags) and the docshell
  // may replace the load flags after this returns; SrnBridgeObserver
  // re-applies them in the parent before cookies and the cache are touched.
  nsLoadFlags loadFlags = nsIRequest::LOAD_NORMAL;
  rv = channel->GetLoadFlags(&loadFlags);
  NS_ENSURE_SUCCESS(rv, rv);
  rv = channel->SetLoadFlags(loadFlags | kBridgeLoadFlags);
  NS_ENSURE_SUCCESS(rv, rv);

  // A redirect from a site is resolved against the bridge URL, so even a
  // relative Location ("/x") would leave /<host>/ and an absolute one could
  // leave SRN for plain http. Do not follow any.
  rv = httpChannel->SetRedirectionLimit(0);
  NS_ENSURE_SUCCESS(rv, rv);

  // A site must not be able to install an Alt-Svc mapping for the bridge's
  // origin (127.0.0.1:<port>) and so re-route later bridge traffic.
  if (nsCOMPtr<nsIHttpChannelInternal> internal = do_QueryInterface(channel)) {
    rv = internal->SetAllowAltSvc(false);
    NS_ENSURE_SUCCESS(rv, rv);
  }

  channel.forget(aResult);
  return NS_OK;
}

NS_IMETHODIMP
nsSrnProtocolHandler::AllowPort(int32_t aPort, const char* aScheme,
                                bool* aResult) {
  // srn URLs carry no port; never override the port blocklist.
  *aResult = false;
  return NS_OK;
}

////////////////////////////////////////////////////////////////////////////////
// SrnBridgeObserver

static StaticRefPtr<SrnBridgeObserver> sBridgeObserver;

NS_IMPL_ISUPPORTS(SrnBridgeObserver, nsIObserver)

// static
already_AddRefed<SrnBridgeObserver> SrnBridgeObserver::GetSingleton() {
  if (!XRE_IsParentProcess() || !NS_IsMainThread()) {
    return nullptr;
  }
  if (!sBridgeObserver) {
    if (PastShutdownPhase(ShutdownPhase::XPCOMShutdown)) {
      return nullptr;
    }
    sBridgeObserver = new SrnBridgeObserver();
    ClearOnShutdown(&sBridgeObserver);
  }
  return do_AddRef(sBridgeObserver);
}

// static
void SrnBridgeObserver::EnsureRegistered() {
  RefPtr<SrnBridgeObserver> observer = GetSingleton();
  if (observer) {
    observer->Register();
  }
}

void SrnBridgeObserver::Register() {
  MOZ_ASSERT(NS_IsMainThread());
  if (mRegistered) {
    return;
  }
  nsCOMPtr<nsIObserverService> obs = services::GetObserverService();
  if (!obs) {
    return;
  }
  mRegistered = true;
  (void)obs->AddObserver(this, NS_HTTP_ON_OPENING_REQUEST_TOPIC, false);
  (void)obs->AddObserver(this, NS_HTTP_ON_MODIFY_REQUEST_TOPIC, false);
  (void)obs->AddObserver(this, NS_HTTP_ON_EXAMINE_RESPONSE_TOPIC, false);
  (void)obs->AddObserver(this, NS_HTTP_ON_EXAMINE_CACHED_RESPONSE_TOPIC, false);
  (void)obs->AddObserver(this, NS_HTTP_ON_EXAMINE_MERGED_RESPONSE_TOPIC, false);
  (void)obs->AddObserver(this, kTokenTopic, false);
  (void)obs->AddObserver(this, "xpcom-shutdown", false);
}

void SrnBridgeObserver::Unregister() {
  if (!mRegistered) {
    return;
  }
  mRegistered = false;
  nsCOMPtr<nsIObserverService> obs = services::GetObserverService();
  if (!obs) {
    return;
  }
  (void)obs->RemoveObserver(this, NS_HTTP_ON_OPENING_REQUEST_TOPIC);
  (void)obs->RemoveObserver(this, NS_HTTP_ON_MODIFY_REQUEST_TOPIC);
  (void)obs->RemoveObserver(this, NS_HTTP_ON_EXAMINE_RESPONSE_TOPIC);
  (void)obs->RemoveObserver(this, NS_HTTP_ON_EXAMINE_CACHED_RESPONSE_TOPIC);
  (void)obs->RemoveObserver(this, NS_HTTP_ON_EXAMINE_MERGED_RESPONSE_TOPIC);
  (void)obs->RemoveObserver(this, kTokenTopic);
  (void)obs->RemoveObserver(this, "xpcom-shutdown");
}

// static
bool SrnBridgeObserver::MatchBridgeChannel(nsIHttpChannel* aChannel,
                                           nsACString& aHost) {
  // Only nsSrnProtocolHandler (or a redirect from one of its channels, which
  // the redirection limit prevents) produces a channel whose original URI is
  // srn. On top of that, the channel URI must be exactly the bridge URI that
  // NewChannel derives from that srn URI: an http(s) page that fetches
  // http://127.0.0.1:<port>/ directly has an http original URI and never
  // matches, and neither does a channel redirected elsewhere.
  nsCOMPtr<nsIURI> originalURI;
  if (NS_FAILED(aChannel->GetOriginalURI(getter_AddRefs(originalURI))) ||
      !originalURI || !originalURI->SchemeIs("srn")) {
    return false;
  }
  nsCOMPtr<nsIURI> uri;
  if (NS_FAILED(aChannel->GetURI(getter_AddRefs(uri))) || !uri) {
    return false;
  }
  nsAutoCString host;
  nsCOMPtr<nsIURI> expected;
  if (NS_FAILED(nsSrnProtocolHandler::NewBridgeURI(
          originalURI, StaticPrefs::network_srn_bridge_port(), host,
          getter_AddRefs(expected)))) {
    return false;
  }
  bool equal = false;
  if (NS_FAILED(uri->EqualsExceptRef(expected, &equal)) || !equal) {
    return false;
  }
  aHost = host;
  return true;
}

// static
void SrnBridgeObserver::EnforceChannelPolicy(nsIHttpChannel* aChannel) {
  nsLoadFlags flags = nsIRequest::LOAD_NORMAL;
  if (NS_SUCCEEDED(aChannel->GetLoadFlags(&flags)) &&
      (flags & kBridgeLoadFlags) != kBridgeLoadFlags) {
    (void)aChannel->SetLoadFlags(flags | kBridgeLoadFlags);
  }
  uint32_t limit = 0;
  if (NS_SUCCEEDED(aChannel->GetRedirectionLimit(&limit)) && limit != 0) {
    (void)aChannel->SetRedirectionLimit(0);
  }
  if (nsCOMPtr<nsIHttpChannelInternal> internal = do_QueryInterface(aChannel)) {
    bool allowAltSvc = false;
    if (NS_SUCCEEDED(internal->GetAllowAltSvc(&allowAltSvc)) && allowAltSvc) {
      (void)internal->SetAllowAltSvc(false);
    }
  }
}

void SrnBridgeObserver::GetToken(nsACString& aToken) const {
  aToken.Truncate();
  // The token arrives only on the in-process "srn-bridge-token" topic, never
  // through a pref (prefs reach content processes), and only once the bridge
  // has bound its port (SrnBridge publishes it on "ready").
  if (mHasTokenFromTopic) {
    aToken = mTokenFromTopic;
  }
}

void SrnBridgeObserver::OnModifyRequest(nsIHttpChannel* aChannel) {
  nsAutoCString host;
  if (!MatchBridgeChannel(aChannel, host)) {
    return;
  }

  // In case a load-flag change after http-on-opening-request dropped them.
  EnforceChannelPolicy(aChannel);

  // Belt and braces for LOAD_ANONYMOUS: nothing ambient goes to the bridge.
  // An empty value with merge=false removes the header.
  (void)aChannel->SetRequestHeader("Cookie"_ns, ""_ns, false);
  (void)aChannel->SetRequestHeader("Authorization"_ns, ""_ns, false);

  // The token must only reach the bridge itself. Loopback is never proxied
  // unless network.proxy.allow_hijacking_localhost is set; if a proxy was
  // chosen anyway, fail rather than hand it the token.
  nsCOMPtr<nsIProxiedChannel> proxied = do_QueryInterface(aChannel);
  if (proxied) {
    nsCOMPtr<nsIProxyInfo> proxyInfo;
    if (NS_SUCCEEDED(proxied->GetProxyInfo(getter_AddRefs(proxyInfo))) &&
        proxyInfo) {
      nsAutoCString type;
      if (NS_FAILED(proxyInfo->GetType(type)) ||
          !type.EqualsLiteral("direct")) {
        (void)aChannel->Cancel(NS_ERROR_PROXY_CONNECTION_REFUSED);
        return;
      }
    }
  }

  nsAutoCString token;
  GetToken(token);
  if (token.IsEmpty()) {
    // Bridge not started (or stopped). Without a token it answers 403.
    (void)aChannel->Cancel(NS_ERROR_CONNECTION_REFUSED);
    return;
  }
  // merge=false replaces any value a page set on its own request.
  (void)aChannel->SetRequestHeader(kTokenHeader, token, false);
}

// static
void SrnBridgeObserver::OnResponse(nsIHttpChannel* aChannel) {
  nsAutoCString host;
  if (!MatchBridgeChannel(aChannel, host)) {
    return;
  }
  // The bridge removes any Srn-Verified-Peer / Srn-Verified-Name the site
  // sends and adds its own only after success: Srn-Verified-Peer after the
  // SRN handshake authenticated that server id, Srn-Verified-Name only when
  // the request named a name, its record verified, and the handshake
  // authenticated exactly the id that record names. Accept a response for
  // host H iff H is an id and Srn-Verified-Peer == H, or H is a name and
  // Srn-Verified-Name == H (with a well-formed Srn-Verified-Peer, which the
  // identity panel shows). Whole-value match: a merged "a, b" value fails.
  nsAutoCString peer;
  bool hasPeer =
      NS_SUCCEEDED(aChannel->GetResponseHeader(kVerifiedPeerHeader, peer));
  ToLowerCase(peer);
  bool verified = false;
  if (nsSrnProtocolHandler::IsValidHostId(host)) {
    verified = hasPeer && peer.Equals(host);
  } else {
    nsAutoCString name;
    verified =
        hasPeer && nsSrnProtocolHandler::IsValidHostId(peer) &&
        NS_SUCCEEDED(aChannel->GetResponseHeader(kVerifiedNameHeader, name)) &&
        name.Equals(host, nsCaseInsensitiveCStringComparator);
  }
  if (verified) {
    // For the front end's identity panel (which server id a name reached).
    // Parent process only, never observable by content.
    if (nsCOMPtr<nsIObserverService> obs = services::GetObserverService()) {
      (void)obs->NotifyObservers(aChannel, kVerifiedTopic,
                                 NS_ConvertUTF8toUTF16(peer).get());
    }
    return;
  }

  // Unverified: never let the body reach a consumer. Map the bridge's own
  // error statuses to the closest network error page.
  uint32_t status = 0;
  (void)aChannel->GetResponseStatus(&status);
  nsresult reason = NS_ERROR_NET_INADEQUATE_SECURITY;
  if (status == 502) {
    reason = NS_ERROR_UNKNOWN_HOST;  // no DHT endpoint or handshake failed
  } else if (status == 403) {
    reason = NS_ERROR_CONNECTION_REFUSED;  // token rejected: not our bridge
  }
  (void)aChannel->Cancel(reason);
}

NS_IMETHODIMP
SrnBridgeObserver::Observe(nsISupports* aSubject, const char* aTopic,
                           const char16_t* aData) {
  MOZ_ASSERT(NS_IsMainThread());

  if (!strcmp(aTopic, "profile-after-change")) {
    Register();
    return NS_OK;
  }
  if (!strcmp(aTopic, "xpcom-shutdown")) {
    Unregister();
    mTokenFromTopic.Truncate();
    return NS_OK;
  }
  if (!strcmp(aTopic, kTokenTopic)) {
    mHasTokenFromTopic = true;
    if (aData) {
      CopyUTF16toUTF8(MakeStringSpan(aData), mTokenFromTopic);
    } else {
      mTokenFromTopic.Truncate();
    }
    return NS_OK;
  }

  nsCOMPtr<nsIHttpChannel> httpChannel = do_QueryInterface(aSubject);
  if (!httpChannel) {
    return NS_OK;
  }

  if (!strcmp(aTopic, NS_HTTP_ON_OPENING_REQUEST_TOPIC)) {
    // Synchronous inside nsHttpChannel::AsyncOpen: before cookies are added
    // and before the cache is opened.
    nsAutoCString host;
    if (MatchBridgeChannel(httpChannel, host)) {
      EnforceChannelPolicy(httpChannel);
    }
  } else if (!strcmp(aTopic, NS_HTTP_ON_MODIFY_REQUEST_TOPIC)) {
    OnModifyRequest(httpChannel);
  } else if (!strcmp(aTopic, NS_HTTP_ON_EXAMINE_RESPONSE_TOPIC) ||
             !strcmp(aTopic, NS_HTTP_ON_EXAMINE_CACHED_RESPONSE_TOPIC) ||
             !strcmp(aTopic, NS_HTTP_ON_EXAMINE_MERGED_RESPONSE_TOPIC)) {
    OnResponse(httpChannel);
  }
  return NS_OK;
}

}  // namespace mozilla::net
