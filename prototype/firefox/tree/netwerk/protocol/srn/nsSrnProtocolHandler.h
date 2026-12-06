/* This Source Code Form is subject to the terms of the Mozilla Public
 * License, v. 2.0. If a copy of the MPL was not distributed with this
 * file, You can obtain one at http://mozilla.org/MPL/2.0/. */

#ifndef netwerk_protocol_srn_nsSrnProtocolHandler_h
#define netwerk_protocol_srn_nsSrnProtocolHandler_h

// srn://<52-char base32 server id>/<path?query>
// srn://<SRN name>/<path?query>   (SRN Names v0.1, e.g. srn://notes.alice/)
//
// HTTP over SRN/0.1. The SRN transport (ML-KEM-1024, ML-DSA-65, AES-256-GCM,
// pinned to the server id in the host) lives in the `srn` binary, which the
// browser starts as a loopback bridge (browser/components/srn/SrnBridge).
// This file maps srn:// loads onto ordinary HTTP channels to that bridge:
//
//   srn://<id>/<p>  ->  http://127.0.0.1:<network.srn.bridge.port>/<id>/<p>
//
// The channel keeps srn://<id>/<p> as its original URI and as the load's
// result principal URI, so the document URL and the origin are srn://<id>.
//
// Two classes:
//  - nsSrnProtocolHandler: the protocol handler. All processes.
//  - SrnBridgeObserver: parent-process only. Adds the bridge token to bridge
//    channels created for srn URIs, and cancels any response that the bridge
//    did not verify for the srn host: Srn-Verified-Peer must be the host (id
//    hosts) or Srn-Verified-Name must be the host (name hosts).
//
// See prototype/firefox/CPP-NOTES.md in the SRN repository for the design.

#include "nsIObserver.h"
#include "nsIProtocolHandler.h"
#include "nsString.h"

class nsIChannel;
class nsIHttpChannel;
class nsIURI;

namespace mozilla::net {

class nsSrnProtocolHandler final : public nsIProtocolHandler {
 public:
  NS_DECL_ISUPPORTS
  NS_DECL_NSIPROTOCOLHANDLER

  nsSrnProtocolHandler() = default;

  // True if aHost is a 52-character lower-case base32 label (a-z, 2-7).
  static bool IsValidHostId(const nsACString& aHost);

  // True if aHost is an SRN name: 1 to 4 labels of [a-z0-9-]{1,63}, no
  // leading or trailing '-', joined by '.', at most 200 characters, not a
  // server id. Labels starting with "xn--" (IDNA) are refused, and so is a
  // numeric last label ("0", "a.1", "0x1f"), which URL parsing turns into
  // an IPv4 address.
  static bool IsValidName(const nsACString& aHost);

  // Builds the bridge URI for an srn URI: validates the srn URI (scheme srn,
  // host a valid server id or name, no port, no user info), then parses
  // "http://127.0.0.1:<aPort>/<host><path?query>" (the ref is dropped) and
  // checks that the parsed path still starts with "/<host>/" (so URL
  // normalisation cannot move the request to another server id).
  // On success aHost holds the srn host and aResult the bridge URI.
  static nsresult NewBridgeURI(nsIURI* aSrnURI, uint32_t aPort,
                               nsACString& aHost, nsIURI** aResult);

 private:
  ~nsSrnProtocolHandler() = default;
};

class SrnBridgeObserver final : public nsIObserver {
 public:
  NS_DECL_ISUPPORTS
  NS_DECL_NSIOBSERVER

  // Singleton, parent process only (returns null elsewhere). Used as the
  // XPCOM constructor, so the "profile-after-change" category entry and the
  // protocol handler share one instance.
  static already_AddRefed<SrnBridgeObserver> GetSingleton();

  // Registers the http-on-* observers if not done yet. Parent process, main
  // thread. Called at profile-after-change and, as a fallback (xpcshell has no
  // profile-after-change category startup), from NewChannel in the parent.
  static void EnsureRegistered();

  // Observer topic the front end may use instead of the pref to hand over the
  // token in memory (data = token, empty data clears it). Once this topic has
  // been seen, the pref is ignored.
  static constexpr const char* kTokenTopic = "srn-bridge-token";

  // Notified (parent process) for every bridge response that passed the
  // check: subject = the channel, data = the server id the bridge
  // authenticated (Srn-Verified-Peer, lower case).
  static constexpr const char* kVerifiedTopic = "srn-response-verified";

 private:
  SrnBridgeObserver() = default;
  ~SrnBridgeObserver() = default;

  void Register();
  void Unregister();

  // If aChannel is a bridge channel created for an srn URI (original URI is
  // srn://<host>/..., URI is exactly the bridge URI derived from it), returns
  // true and sets aHost.
  static bool MatchBridgeChannel(nsIHttpChannel* aChannel, nsACString& aHost);

  static void EnforceChannelPolicy(nsIHttpChannel* aChannel);
  void OnModifyRequest(nsIHttpChannel* aChannel);
  static void OnResponse(nsIHttpChannel* aChannel);
  void GetToken(nsACString& aToken) const;

  bool mRegistered = false;
  bool mHasTokenFromTopic = false;
  nsCString mTokenFromTopic;
};

}  // namespace mozilla::net

#endif  // netwerk_protocol_srn_nsSrnProtocolHandler_h
