/* Any copyright is dedicated to the Public Domain.
 * http://creativecommons.org/publicdomain/zero/1.0/ */

/*
 * srn:// (netwerk/protocol/srn): URI parsing, origin, the bridge channel that
 * NewChannel builds, and the parent-process bridge observer (token header on
 * srn bridge channels only, unverified responses cancelled, no redirects),
 * against an httpd.js server standing in for the SRN bridge.
 */

"use strict";

// NetUtil comes from head_cookies.js (listed in xpcshell.toml [DEFAULT]).
const { HttpServer } = ChromeUtils.importESModule(
  "resource://testing-common/httpd.sys.mjs"
);

// 52-char lower-case base32 server ids (the real SRN home and Notes sites).
const ID = "xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a";
const OTHER = "fmmh6wc6om52rpk57nansdzed5w2ovsx62vg225kutmnpfs6a7oa";
// SRN names (NAMES-CONTRACT.md): srn://<name>/ is verified by
// Srn-Verified-Name == host.
const NAME = "notes.alice";
const OTHER_NAME = "notes.mallory";
const TOKEN = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff";

const PORT_PREF = "network.srn.bridge.port";
const TOKEN_TOPIC = "srn-bridge-token";
// Not exported on Cr in xpcshell; FAILURE(82) in the NETWORK module (ErrorList.py).
const NS_ERROR_NET_INADEQUATE_SECURITY =
  Cr.NS_ERROR_NET_INADEQUATE_SECURITY ?? 0x804b0052;

function newChannel(spec) {
  return NetUtil.newChannel({
    uri: spec,
    loadUsingSystemPrincipal: true,
  });
}

// Opens a channel and resolves with { status, body, httpStatus }, whatever
// the outcome (head_channels.js's ChannelListener is too strict about
// cancelled channels).
function openChannel(chan) {
  return new Promise(resolve => {
    let body = "";
    chan.asyncOpen({
      QueryInterface: ChromeUtils.generateQI([
        "nsIStreamListener",
        "nsIRequestObserver",
      ]),
      onStartRequest() {},
      onDataAvailable(request, stream, offset, count) {
        body += NetUtil.readInputStreamToString(stream, count);
      },
      onStopRequest(request, status) {
        let httpStatus = 0;
        try {
          httpStatus = request.QueryInterface(Ci.nsIHttpChannel).responseStatus;
        } catch (e) {}
        resolve({ status, body, httpStatus });
      },
    });
  });
}

add_task(function test_uri_parsing() {
  let uri = Services.io.newURI(`srn://${ID.toUpperCase()}/a/b/../c?q=1#frag`);
  Assert.equal(uri.scheme, "srn");
  Assert.equal(uri.host, ID, "host is lower-cased");
  Assert.equal(uri.asciiHost, ID);
  Assert.equal(uri.port, -1, "no default port");
  Assert.equal(uri.filePath, "/a/c", "dot segments resolved");
  Assert.equal(uri.query, "q=1");
  Assert.equal(uri.ref, "frag");
  Assert.equal(uri.spec, `srn://${ID}/a/c?q=1#frag`);
  Assert.ok(
    uri instanceof Ci.nsIStandardURL,
    "srn parses as nsStandardURL, not DefaultURI"
  );

  // An empty path becomes "/".
  Assert.equal(Services.io.newURI(`srn://${ID}`).spec, `srn://${ID}/`);

  // Relative resolution.
  let base = Services.io.newURI(`srn://${ID}/dir/page.html?x`);
  Assert.equal(
    Services.io.newURI("img/a.png", null, base).spec,
    `srn://${ID}/dir/img/a.png`
  );
  Assert.equal(
    Services.io.newURI("/root", null, base).spec,
    `srn://${ID}/root`
  );
  Assert.equal(
    Services.io.newURI("../../../up", null, base).spec,
    `srn://${ID}/up`
  );
  Assert.equal(
    Services.io.newURI(`//${OTHER}/x`, null, base).spec,
    `srn://${OTHER}/x`
  );
  Assert.equal(
    Services.io.newURI("?y", null, base).spec,
    `srn://${ID}/dir/page.html?y`
  );
});

add_task(function test_protocol_flags() {
  let flags = Services.io.getProtocolFlags("srn");
  const P = Ci.nsIProtocolHandler;
  Assert.ok(flags & P.URI_LOADABLE_BY_ANYONE, "loadable by anyone");
  Assert.ok(flags & P.URI_IS_POTENTIALLY_TRUSTWORTHY, "secure context");
  Assert.ok(flags & P.URI_HAS_WEB_EXPOSED_ORIGIN, "web-exposed origin");
  Assert.ok(!(flags & P.URI_NORELATIVE), "relative URLs allowed");
  Assert.ok(!(flags & P.URI_INHERITS_SECURITY_CONTEXT), "own origin");
  Assert.ok(!(flags & P.URI_IS_LOCAL_RESOURCE), "not a local resource");
  Assert.ok(!(flags & P.URI_DANGEROUS_TO_LOAD), "not privileged-only");
  Assert.equal(Services.io.getDefaultPort("srn"), -1);
});

add_task(function test_origin() {
  let ssm = Services.scriptSecurityManager;
  let a = ssm.createContentPrincipal(
    Services.io.newURI(`srn://${ID}/one?x#y`),
    {}
  );
  let a2 = ssm.createContentPrincipal(
    Services.io.newURI(`srn://${ID}/two`),
    {}
  );
  let b = ssm.createContentPrincipal(
    Services.io.newURI(`srn://${OTHER}/one`),
    {}
  );
  Assert.ok(a.isContentPrincipal);
  Assert.equal(a.origin, `srn://${ID}`);
  Assert.equal(b.origin, `srn://${OTHER}`);
  Assert.ok(a.equals(a2), "same id, same origin");
  Assert.ok(!a.equals(b), "different ids, different origins");
  Assert.ok(!a.subsumes(b) && !b.subsumes(a));
  Assert.ok(a.isOriginPotentiallyTrustworthy, "srn origin is trustworthy");
  Assert.equal(new URL(`srn://${ID}/p?q`).origin, `srn://${ID}`);
});

add_task(function test_new_channel() {
  let port = Services.prefs.getIntPref(PORT_PREF);
  Assert.equal(port, 47180, "default bridge port");

  let srn = `srn://${ID}/dir/page.html?q=1&r=%20#frag`;
  let chan = newChannel(srn);
  Assert.ok(chan instanceof Ci.nsIHttpChannel, "bridge channel is HTTP");
  Assert.equal(
    chan.URI.spec,
    `http://127.0.0.1:${port}/${ID}/dir/page.html?q=1&r=%20`,
    "URI is the loopback bridge URL, without the ref"
  );
  Assert.equal(chan.originalURI.spec, srn, "originalURI is the srn URI");
  Assert.equal(
    chan.loadInfo.resultPrincipalURI.spec,
    srn,
    "result principal URI is the srn URI"
  );
  Assert.ok(chan.loadFlags & Ci.nsIRequest.LOAD_ANONYMOUS, "anonymous");
  Assert.ok(chan.loadFlags & Ci.nsIRequest.INHIBIT_CACHING, "not cached");
  Assert.equal(
    chan.QueryInterface(Ci.nsIHttpChannel).redirectionLimit,
    0,
    "redirects are not followed"
  );
  Assert.ok(
    !chan.QueryInterface(Ci.nsIHttpChannelInternal).allowAltSvc,
    "no Alt-Svc on bridge channels"
  );

  // The document principal derived from the channel is the srn origin, not
  // http://127.0.0.1:<port> (srn does not inherit, so even a system-principal
  // load gets the URI's content principal).
  let principal = Services.scriptSecurityManager.getChannelResultPrincipal(
    newChannel(`srn://${ID}/x`)
  );
  Assert.ok(principal.isContentPrincipal);
  Assert.equal(principal.origin, `srn://${ID}`);

  // Root path.
  Assert.equal(
    newChannel(`srn://${ID}`).URI.spec,
    `http://127.0.0.1:${port}/${ID}/`
  );
});

add_task(function test_name_hosts() {
  let port = Services.prefs.getIntPref(PORT_PREF);
  let uri = Services.io.newURI(`srn://Notes.Alice/a/../b?q#r`);
  Assert.equal(uri.host, NAME, "name host is lower-cased");
  Assert.equal(uri.spec, `srn://${NAME}/b?q#r`);
  let principal = Services.scriptSecurityManager.createContentPrincipal(
    uri,
    {}
  );
  Assert.equal(principal.origin, `srn://${NAME}`, "origin is srn://<name>");
  Assert.ok(principal.isOriginPotentiallyTrustworthy);
  Assert.ok(
    !principal.equals(
      Services.scriptSecurityManager.createContentPrincipal(
        Services.io.newURI(`srn://${OTHER_NAME}/`),
        {}
      )
    ),
    "different names, different origins"
  );

  let chan = newChannel(`srn://${NAME}/b?q#r`);
  Assert.equal(chan.URI.spec, `http://127.0.0.1:${port}/${NAME}/b?q`);
  Assert.equal(chan.originalURI.spec, `srn://${NAME}/b?q#r`);
  Assert.equal(chan.loadInfo.resultPrincipalURI.spec, `srn://${NAME}/b?q#r`);
  Assert.ok(chan.loadFlags & Ci.nsIRequest.LOAD_ANONYMOUS, "anonymous");
  Assert.equal(chan.QueryInterface(Ci.nsIHttpChannel).redirectionLimit, 0);
  Assert.equal(
    Services.scriptSecurityManager.getChannelResultPrincipal(chan).origin,
    `srn://${NAME}`
  );

  // Valid names at the limits of the syntax.
  for (let name of [
    "alice",
    "a",
    "a0",
    "0a",
    "1-2",
    "0.a",
    "0xg",
    "a-b",
    "a.b.c.d",
    "x".repeat(63),
    // 52 chars, but not all base32 (has '1' and '-'): a name, not an id.
    "1" + "a".repeat(49) + "-z",
    ["a".repeat(63), "b".repeat(63), "c".repeat(63), "d".repeat(8)].join("."),
  ]) {
    Assert.equal(
      newChannel(`srn://${name}/`).URI.spec,
      `http://127.0.0.1:${port}/${name}/`,
      `name ${name} accepted`
    );
  }
});

add_task(function test_invalid_names() {
  let bad = [
    "-alice",
    "alice-",
    "a.-b",
    "a..b",
    "a.b.c.d.e", // 5 labels
    "x".repeat(64), // label too long
    ["a".repeat(63), "b".repeat(63), "c".repeat(63), "d".repeat(9)].join("."), // 201 chars
    "xn--80ak6aa92e", // IDNA label
    "notes.xn--80ak6aa92e",
    "a_b",
    "a+b",
    "alice.",
    // A numeric last label is IPv4 to the URL parser ("0" -> "0.0.0.0").
    "0",
    "a.1",
    "1.2.3.4",
    "0x1f",
    "a.0x",
  ];
  for (let name of bad) {
    let uri;
    try {
      uri = Services.io.newURI(`srn://${name}/`);
    } catch (e) {
      continue; // refused at parse time
    }
    Assert.throws(
      () => newChannel(uri),
      /NS_ERROR_MALFORMED_URI/,
      `no channel for srn://${name}/ (host ${uri.asciiHost})`
    );
  }
  // A Unicode name becomes an xn-- host and is refused.
  Assert.throws(
    () => newChannel(Services.io.newURI("srn://аlice/")),
    /NS_ERROR_MALFORMED_URI/,
    "IDN name refused"
  );
});

add_task(function test_invalid_hosts() {
  // Not ids, but valid SRN names (one label of [a-z0-9-]): accepted as names.
  let port = Services.prefs.getIntPref(PORT_PREF);
  for (let host of ["short", `${ID}x`, `${ID.slice(0, 51)}1`]) {
    Assert.equal(
      newChannel(`srn://${host}/`).URI.spec,
      `http://127.0.0.1:${port}/${host}/`,
      `${host} is a name`
    );
  }
  let bad = [
    `srn://${ID.slice(0, 51)}-/`, // trailing '-': neither id nor name
    `srn://${ID}:8080/`, // port
    `srn://${NAME}:8080/`,
    `srn://user@${NAME}/`,
    `srn://user@${ID}/`, // user info
    `srn://user:pw@${ID}/`,
  ];
  for (let spec of bad) {
    let uri;
    try {
      uri = Services.io.newURI(spec);
    } catch (e) {
      // Refused at parse time: fine too.
      continue;
    }
    Assert.throws(
      () => newChannel(uri),
      /NS_ERROR_MALFORMED_URI/,
      `no channel for ${spec}`
    );
  }
});

add_task(function test_cannot_escape_host_prefix() {
  // Whatever the URL parsers make of dot segments, the bridge path must stay
  // under /<id>/.
  let port = Services.prefs.getIntPref(PORT_PREF);
  // srn is not a "special" scheme, so its parser keeps backslashes, while the
  // http:// parser turns them into slashes before collapsing dot segments.
  for (let path of [
    "/%2e%2e/" + OTHER + "/x",
    "/./../" + OTHER,
    "/..%2f..",
    "/a\\..\\..\\" + OTHER + "\\x",
    "/%5c..%5c" + OTHER,
  ]) {
    let chan;
    try {
      chan = newChannel(Services.io.newURI(`srn://${ID}${path}`));
    } catch (e) {
      continue;
    }
    Assert.ok(
      chan.URI.spec.startsWith(`http://127.0.0.1:${port}/${ID}/`),
      `bridge URL for ${path} stays under /${ID}/: ${chan.URI.spec}`
    );
  }
});

add_task(async function test_bridge_observer() {
  let server = new HttpServer();
  let seen = {}; // path -> { token, cookie }
  function record(request) {
    seen[request.path] = {
      token: request.hasHeader("Srn-Bridge-Token")
        ? request.getHeader("Srn-Bridge-Token")
        : null,
      cookie: request.hasHeader("Cookie") ? request.getHeader("Cookie") : null,
    };
  }
  function reply(response, status, headers, body) {
    response.setStatusLine("1.1", status, status == 200 ? "OK" : "X");
    for (let [k, v] of Object.entries(headers)) {
      response.setHeader(k, v, false);
    }
    response.bodyOutputStream.write(body, body.length);
  }
  // The fake bridge: 403 without the right token, like the real one.
  function bridge(handler) {
    return (request, response) => {
      record(request);
      let token = request.hasHeader("Srn-Bridge-Token")
        ? request.getHeader("Srn-Bridge-Token")
        : "";
      if (token != expectedToken) {
        reply(response, 403, {}, "");
        return;
      }
      handler(request, response);
    };
  }
  let expectedToken = TOKEN;
  server.registerPathHandler(
    `/${ID}/ok`,
    bridge((req, resp) =>
      reply(resp, 200, { "Srn-Verified-Peer": ID.toUpperCase() }, "hello")
    )
  );
  server.registerPathHandler(
    `/${ID}/unverified`,
    bridge((req, resp) => reply(resp, 200, {}, "secret"))
  );
  server.registerPathHandler(
    `/${ID}/wrongpeer`,
    bridge((req, resp) =>
      reply(resp, 200, { "Srn-Verified-Peer": OTHER }, "secret")
    )
  );
  server.registerPathHandler(
    `/${ID}/badgateway`,
    bridge((req, resp) => reply(resp, 502, {}, "no endpoint"))
  );
  server.registerPathHandler(
    `/${ID}/redirect`,
    bridge((req, resp) =>
      reply(
        resp,
        302,
        { "Srn-Verified-Peer": ID, Location: `/${ID}/target` },
        "moved"
      )
    )
  );
  server.registerPathHandler(
    `/${ID}/target`,
    bridge((req, resp) =>
      reply(resp, 200, { "Srn-Verified-Peer": ID }, "target")
    )
  );
  // Names: the bridge adds Srn-Verified-Name only when the name record
  // verified and the handshake reached the id it names.
  let nameCases = {
    ok: { "Srn-Verified-Peer": ID, "Srn-Verified-Name": NAME },
    okcase: { "Srn-Verified-Peer": ID.toUpperCase(), "Srn-Verified-Name": "Notes.Alice" },
    forged: { "Srn-Verified-Peer": ID, "Srn-Verified-Name": OTHER_NAME },
    peeronly: { "Srn-Verified-Peer": ID },
    nameonly: { "Srn-Verified-Name": NAME },
    peerisname: { "Srn-Verified-Peer": NAME, "Srn-Verified-Name": NAME },
    badpeer: { "Srn-Verified-Peer": "notanid", "Srn-Verified-Name": NAME },
    merged: { "Srn-Verified-Peer": ID, "Srn-Verified-Name": `${NAME}, ${NAME}` },
    suffix: { "Srn-Verified-Peer": ID, "Srn-Verified-Name": `${NAME}.srn` },
    none: {},
  };
  for (let [path, headers] of Object.entries(nameCases)) {
    server.registerPathHandler(
      `/${NAME}/${path}`,
      bridge((req, resp) => reply(resp, 200, headers, "named"))
    );
  }
  // An id host does not accept a name header in place of the peer.
  server.registerPathHandler(
    `/${ID}/nameforid`,
    bridge((req, resp) =>
      reply(resp, 200, { "Srn-Verified-Name": ID }, "secret")
    )
  );
  server.registerPathHandler(
    `/${NAME}/notfound`,
    bridge((req, resp) => reply(resp, 502, {}, "SRN: name not found"))
  );
  server.start(-1);
  let port = server.identity.primaryPort;
  Services.prefs.setIntPref(PORT_PREF, port);
  Services.obs.notifyObservers(null, TOKEN_TOPIC, TOKEN);
  registerCleanupFunction(async () => {
    Services.prefs.clearUserPref(PORT_PREF);
    Services.obs.notifyObservers(null, TOKEN_TOPIC, "");
    await new Promise(resolve => server.stop(resolve));
  });

  // Verified response: delivered, token sent, no cookie.
  let r = await openChannel(newChannel(`srn://${ID}/ok`));
  Assert.equal(r.status, Cr.NS_OK, "verified response loads");
  Assert.equal(r.body, "hello");
  Assert.equal(seen[`/${ID}/ok`].token, TOKEN, "token sent to the bridge");
  Assert.equal(seen[`/${ID}/ok`].cookie, null, "no cookie sent");

  // No Srn-Verified-Peer: cancelled, body never delivered.
  r = await openChannel(newChannel(`srn://${ID}/unverified`));
  Assert.ok(!Components.isSuccessCode(r.status), "unverified is cancelled");
  Assert.equal(r.status, NS_ERROR_NET_INADEQUATE_SECURITY);
  Assert.equal(r.body, "", "no body from an unverified response");

  // Verified for another id: cancelled.
  r = await openChannel(newChannel(`srn://${ID}/wrongpeer`));
  Assert.equal(r.status, NS_ERROR_NET_INADEQUATE_SECURITY);
  Assert.equal(r.body, "");

  // Bridge error page: cancelled with a network error.
  r = await openChannel(newChannel(`srn://${ID}/badgateway`));
  Assert.equal(r.status, Cr.NS_ERROR_UNKNOWN_HOST);
  Assert.equal(r.body, "");

  // Redirect: not followed.
  r = await openChannel(newChannel(`srn://${ID}/redirect`));
  Assert.ok(!Components.isSuccessCode(r.status), "redirect is not followed");
  Assert.ok(!(`/${ID}/target` in seen), "redirect target never requested");

  // A plain http channel to the bridge (what an https page fetching
  // 127.0.0.1 gets): no token, the bridge says 403, nothing is cancelled.
  r = await openChannel(newChannel(`http://127.0.0.1:${port}/${ID}/ok`));
  Assert.equal(seen[`/${ID}/ok`].token, null, "no token on a non-srn channel");
  Assert.equal(r.httpStatus, 403);

  // Name hosts. The verified topic reports the authenticated id.
  let verifiedSeen = [];
  let verifiedObserver = (subject, topic, data) => {
    verifiedSeen.push({
      spec: subject.QueryInterface(Ci.nsIChannel).originalURI.spec,
      id: data,
    });
  };
  Services.obs.addObserver(verifiedObserver, "srn-response-verified");
  for (let path of ["ok", "okcase"]) {
    r = await openChannel(newChannel(`srn://${NAME}/${path}`));
    Assert.equal(r.status, Cr.NS_OK, `name response ${path} loads`);
    Assert.equal(r.body, "named");
    Assert.equal(seen[`/${NAME}/${path}`].token, TOKEN, "token sent");
  }
  Assert.deepEqual(
    verifiedSeen,
    [
      { spec: `srn://${NAME}/ok`, id: ID },
      { spec: `srn://${NAME}/okcase`, id: ID },
    ],
    "verified topic carries the lower-case server id"
  );
  for (let path of [
    "forged",
    "peeronly",
    "nameonly",
    "peerisname",
    "badpeer",
    "merged",
    "suffix",
    "none",
  ]) {
    r = await openChannel(newChannel(`srn://${NAME}/${path}`));
    Assert.equal(
      r.status,
      NS_ERROR_NET_INADEQUATE_SECURITY,
      `name response ${path} is cancelled`
    );
    Assert.equal(r.body, "", `no body for ${path}`);
  }
  r = await openChannel(newChannel(`srn://${ID}/nameforid`));
  Assert.equal(r.status, NS_ERROR_NET_INADEQUATE_SECURITY);
  Assert.equal(r.body, "");
  r = await openChannel(newChannel(`srn://${NAME}/notfound`));
  Assert.equal(r.status, Cr.NS_ERROR_UNKNOWN_HOST, "unknown name");
  Assert.equal(r.body, "");
  Assert.equal(verifiedSeen.length, 2, "no verified topic for rejects");
  Services.obs.removeObserver(verifiedObserver, "srn-response-verified");

  // Token handed over in memory via the observer topic wins over the pref.
  const TOKEN2 = "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100";
  expectedToken = TOKEN2;
  Services.obs.notifyObservers(null, "srn-bridge-token", TOKEN2);
  r = await openChannel(newChannel(`srn://${ID}/ok`));
  Assert.equal(r.status, Cr.NS_OK, "loads with the topic token");
  Assert.equal(seen[`/${ID}/ok`].token, TOKEN2);

  // Token cleared: refused before anything is sent.
  Services.obs.notifyObservers(null, "srn-bridge-token", "");
  delete seen[`/${ID}/ok`];
  r = await openChannel(newChannel(`srn://${ID}/ok`));
  Assert.equal(r.status, Cr.NS_ERROR_CONNECTION_REFUSED);
  Assert.ok(!(`/${ID}/ok` in seen), "no request without a token");
});

// nsContentSecurityManager::CheckForIncoherentResultPrincipal (patch 17): a
// document channel to the bridge may carry an srn:// result principal only
// when the srn identity (original URI host), the result principal host and
// the bridge path /<host>/ all agree. Anything else is the principal confusion
// the check exists to stop.
add_task(async function test_document_result_principal() {
  let server = new HttpServer();
  let requested = [];
  for (let host of [ID, OTHER, NAME]) {
    server.registerPrefixHandler(`/${host}/`, (request, response) => {
      requested.push(request.path);
      response.setStatusLine("1.1", 200, "OK");
      response.setHeader("Content-Type", "text/html", false);
      response.setHeader("Srn-Verified-Peer", host == NAME ? ID : host, false);
      if (host == NAME) {
        response.setHeader("Srn-Verified-Name", NAME, false);
      }
      response.write(`doc ${host}`);
    });
  }
  server.start(-1);
  let port = server.identity.primaryPort;
  Services.prefs.setIntPref(PORT_PREF, port);
  Services.obs.notifyObservers(null, TOKEN_TOPIC, TOKEN);

  function documentChannel(spec) {
    return NetUtil.newChannel({
      uri: spec,
      loadUsingSystemPrincipal: true,
      contentPolicyType: Ci.nsIContentPolicy.TYPE_DOCUMENT,
    });
  }
  // asyncOpen throws when the content security check fails.
  async function openDocument(chan) {
    try {
      return await openChannel(chan);
    } catch (e) {
      return { status: e.result, body: "", httpStatus: 0 };
    }
  }
  const srn = spec => Services.io.newURI(spec);

  try {
    // Matching: srn identity, result principal and bridge path agree.
    let r = await openDocument(documentChannel(`srn://${ID}/doc`));
    Assert.equal(r.status, Cr.NS_OK, "matching id document loads");
    Assert.equal(r.body, `doc ${ID}`);
    r = await openDocument(documentChannel(`srn://${NAME}/doc`));
    Assert.equal(r.status, Cr.NS_OK, "matching name document loads");
    Assert.equal(r.body, `doc ${NAME}`);

    let mismatched = {
      // The result principal names another site than the srn identity and
      // the bridge target.
      "result principal != srn identity": () => {
        let chan = documentChannel(`srn://${ID}/doc`);
        chan.loadInfo.resultPrincipalURI = srn(`srn://${OTHER}/doc`);
        return chan;
      },
      // srn identity and result principal agree, but the bridge request goes
      // to another site.
      "bridge path != srn identity": () => {
        let chan = documentChannel(`srn://${ID}/doc`);
        chan.originalURI = srn(`srn://${OTHER}/doc`);
        chan.loadInfo.resultPrincipalURI = srn(`srn://${OTHER}/doc`);
        return chan;
      },
      // A plain bridge channel dressed up as srn://<ID> but aimed at a name.
      "bridge path is another host": () => {
        let chan = NetUtil.newChannel({
          uri: `http://127.0.0.1:${port}/${NAME}/doc`,
          loadUsingSystemPrincipal: true,
          contentPolicyType: Ci.nsIContentPolicy.TYPE_DOCUMENT,
        });
        chan.originalURI = srn(`srn://${ID}/doc`);
        chan.loadInfo.resultPrincipalURI = srn(`srn://${ID}/doc`);
        return chan;
      },
    };
    for (let [what, make] of Object.entries(mismatched)) {
      requested = [];
      r = await openDocument(make());
      Assert.equal(r.status, Cr.NS_ERROR_CONTENT_BLOCKED, `${what}: blocked`);
      Assert.equal(r.body, "", `${what}: no body`);
      Assert.deepEqual(requested, [], `${what}: nothing requested`);
    }
  } finally {
    Services.prefs.clearUserPref(PORT_PREF);
    Services.obs.notifyObservers(null, TOKEN_TOPIC, "");
    await new Promise(resolve => server.stop(resolve));
  }
});
