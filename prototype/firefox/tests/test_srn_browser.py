# Drives the built SRN patches for Firefox: srn:// pages from the live public testnet, the
# address bar (srn:// trimmed until focus), the SRN mark (verified srn only),
# name hosts against a fake bridge (mixed content: plain http blocked, https
# loads without the mark, srn frames in https pages), and live SRN names
# registered on the public testnet's chain.
import base64, hashlib, http.server, json, os, socketserver, ssl, struct, subprocess, tempfile, threading, time, zlib
from marionette_harness import MarionetteTestCase

SITE = "xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a"
BOGUS = "a" * 52
NAME = "notes.alice"
MIXED = "mixed.alice"  # fake-bridge page with a plain http image and script (blocked)
TLS = "tls.alice"  # fake-bridge page with an https image (loads, no SRN mark)
# First-tier names (spec/protocol-v0.1.md §5c.0): verified -> tier badge.
AGENT = "base.agent"
AGENT_SUB = "notes.base.agent"
SITE_NAME = "hello.site"
TLS_TIER = "tls.hello.site"  # tiered fake-bridge page with an https image: no mark, no badge
# Not loopback by name, so mixed content rules apply (http://127.0.0.1 is a
# potentially trustworthy origin and would be allowed); network.dns.localDomains
# points them at 127.0.0.1.
PLAIN_HOST = "plain.test"
TLS_HOST = "tls.test"
FAKE_TOKEN = "5a" * 32
# Live names on the public chain (prototype/evidence/names-live) -> the site id they name.
LIVE_NAMES = {
    "post": SITE,
    "blog.post": SITE,
    "notes": "fmmh6wc6om52rpk57nansdzed5w2ovsx62vg225kutmnpfs6a7oa",
    "app": "kejhafexq4q7dg6ll7swtbldwkegblpvaitj4kiz477ci3xjqfea",
}
OUT = os.environ.get("SRN_SHOT_DIR", "/tmp")
BRIDGE = 'ChromeUtils.importESModule("moz-src:///browser/components/srn/SrnBridge.sys.mjs").SrnBridge'

# Chrome-side snapshot of what the user sees for the selected tab.
CHROME_STATE = """
let icon = document.getElementById("trust-icon-container");
let img = document.getElementById("trust-icon");
return {
  value: gURLBar.value,
  untrimmed: gURLBar.untrimmedValue,
  proxystate: gURLBar.getAttribute("pageproxystate"),
  classes: [...icon.classList],
  image: getComputedStyle(img).listStyleImage,
  visible: icon.checkVisibility(),
  srnVerified: !!gIdentityHandler._isSrnVerified,
  tierBadge: (b => b && b.checkVisibility() ? b.textContent : "")(document.getElementById("trust-srn-tier-badge")),
  security: gBrowser.securityUI.state,
  current: gBrowser.currentURI.spec,
  documentURI: gBrowser.selectedBrowser.documentURI.spec,
};
"""

# Content-side: origin and the natural width of the fake pages' images
# (#in over SRN, #out from outside SRN); -1 when missing or still loading;
# 0 when blocked. httpRan: whether the plain http script ran.
IMAGES = """
let w = id => { let i = document.getElementById(id); return i && i.complete ? i.naturalWidth : -1; };
return {origin: location.origin, in: w("in"), out: w("out"), httpRan: !!window.httpRan,
        secure: window.isSecureContext};
"""

# Content-side: open a WebSocket, report "open" or "error".
WEBSOCKET = """
let [url, resolve] = arguments;
let ws;
try { ws = new WebSocket(url); } catch (e) { resolve("threw " + e.name); return; }
ws.onopen = () => { resolve("open"); ws.close(); };
ws.onerror = () => resolve("error");
"""

# nsIWebProgressListener security state bits.
STATE_IS_SECURE = 0x2
STATE_IS_BROKEN = 0x1
STATE_BLOCKED_MIXED_DISPLAY = 0x100
STATE_LOADED_MIXED_DISPLAY = 0x200
STATE_BLOCKED_MIXED_ACTIVE = 0x10
STATE_LOADED_MIXED_ACTIVE = 0x20

# Chrome-side: console messages whose text contains every given string.
CONSOLE = """
let [needles] = arguments;
return Services.console.getMessageArray().map(m => m.message || m.errorMessage || "")
  .filter(t => needles.every(n => t.includes(n)));
"""


class Quiet(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass


def png_1x1():
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", 1, 1, 8, 2, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(b"\x00\xff\x00\x00")) + chunk(b"IEND", b""))


PNG = png_1x1()


class Image(Quiet):
    # A plain http server (not SRN) for images and a script; records every
    # request, WebSocket handshakes included.
    hits = []

    def do_GET(self):
        Image.hits.append(self.path)
        body, ctype = PNG, "image/png"
        if self.path.endswith(".js"):
            body, ctype = b"window.httpRan = true;", "text/javascript"
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class Tls(Quiet):
    # An https/wss server (self-signed; the test turns certificate checks off):
    # an image, a WebSocket endpoint, and an https page that embeds srn frames.
    protocol_version = "HTTP/1.1"
    hits = []
    frames = []  # srn:// URLs the https page embeds

    def do_GET(self):
        Tls.hits.append(self.path)
        if self.headers.get("Upgrade", "").lower() == "websocket":
            accept = base64.b64encode(hashlib.sha1(
                (self.headers["Sec-WebSocket-Key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode()).digest())
            self.send_response(101)
            self.send_header("Upgrade", "websocket")
            self.send_header("Connection", "Upgrade")
            self.send_header("Sec-WebSocket-Accept", accept.decode())
            self.end_headers()
            self.wfile.flush()
            time.sleep(1)
            self.close_connection = True
            return
        if self.path.endswith(".png"):
            body, ctype = PNG, "image/png"
        else:
            body = ("<title>https page</title>" + "".join(
                '<iframe id="f%d" src="%s"></iframe>' % (i, u) for i, u in enumerate(Tls.frames))).encode()
            ctype = "text/html"
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class Page(Quiet):
    def do_GET(self):
        body = b"<title>plain http</title><p>plain http page</p>"
        self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class FakeBridge(Quiet):
    # path prefix -> extra response headers (what a names-capable bridge sends)
    ROUTES = {
        "/%s/" % NAME: {"Srn-Verified-Peer": SITE, "Srn-Verified-Name": NAME},
        # The bridge verified some other name than the one asked for: forged.
        "/forged.alice/": {"Srn-Verified-Peer": SITE, "Srn-Verified-Name": NAME},
        "/%s/" % MIXED: {"Srn-Verified-Peer": SITE, "Srn-Verified-Name": MIXED},
        "/%s/" % TLS: {"Srn-Verified-Peer": SITE, "Srn-Verified-Name": TLS},
        "/%s/" % AGENT: {"Srn-Verified-Peer": SITE, "Srn-Verified-Name": AGENT},
        "/%s/" % AGENT_SUB: {"Srn-Verified-Peer": SITE, "Srn-Verified-Name": AGENT_SUB},
        "/%s/" % SITE_NAME: {"Srn-Verified-Peer": SITE, "Srn-Verified-Name": SITE_NAME},
        "/%s/" % TLS_TIER: {"Srn-Verified-Peer": SITE, "Srn-Verified-Name": TLS_TIER},
        # The bridge vouched for base.agent, but the address asked for evil.agent.
        "/evil.agent/": {"Srn-Verified-Peer": SITE, "Srn-Verified-Name": AGENT},
    }
    plain = ""  # set by the test: http://<plain host:port>, embedded by MIXED
    tls = ""  # set by the test: https://<tls host:port>, embedded by TLS

    def do_GET(self):
        if self.headers.get("Srn-Bridge-Token") != FAKE_TOKEN:
            self.send_response(403)
            self.end_headers()
            return
        for prefix, headers in self.ROUTES.items():
            if self.path.startswith(prefix):
                ctype = "text/html"
                if self.path.endswith(".png"):
                    body, ctype = PNG, "image/png"
                else:
                    # Every page shows an image over SRN (relative srn:// URL);
                    # MIXED adds a plain http image and script, TLS an https image.
                    extra = ""
                    if prefix == "/%s/" % MIXED:
                        extra = ('<img id="out" src="%s/out.png"><script src="%s/s.js"></script>'
                                 % (self.plain, self.plain))
                    elif prefix in ("/%s/" % TLS, "/%s/" % TLS_TIER):
                        extra = '<img id="out" src="%s/out.png">' % self.tls
                    body = ('<title>fake %s</title><p>served for %s</p><img id="in" src="dot.png">%s'
                            % (prefix, prefix, extra)).encode()
                self.send_response(200)
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(body)))
                for k, v in headers.items():
                    self.send_header(k, v)
                self.end_headers()
                self.wfile.write(body)
                return
        self.send_response(502)
        self.send_header("Content-Type", "text/plain")
        self.end_headers()
        self.wfile.write(b"SRN: name not found")


def serve(handler, tls=False):
    httpd = socketserver.ThreadingTCPServer(("127.0.0.1", 0), handler)
    httpd.daemon_threads = True
    if tls:
        d = tempfile.mkdtemp()
        key, cert = os.path.join(d, "k.pem"), os.path.join(d, "c.pem")
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2",
                        "-subj", "/CN=" + TLS_HOST, "-keyout", key, "-out", cert],
                       check=True, capture_output=True)
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        ctx.load_cert_chain(cert, key)
        httpd.socket = ctx.wrap_socket(httpd.socket, server_side=True)
    threading.Thread(target=httpd.serve_forever, daemon=True).start()
    return httpd


class TestSrnBrowser(MarionetteTestCase):
    def chrome(self, script, args=None):
        with self.marionette.using_context("chrome"):
            return self.marionette.execute_script(script, script_args=args or [])

    def chrome_async(self, script, args=None):
        with self.marionette.using_context("chrome"):
            return self.marionette.execute_async_script(script, script_args=args or [], script_timeout=90000)

    def state(self):
        s = self.chrome(CHROME_STATE)
        print("STATE", json.dumps(s))
        return s

    def go(self, url):
        try:
            self.marionette.navigate(url)
        except Exception as e:
            print("navigate %s raised %s" % (url, type(e).__name__))
        time.sleep(0.5)  # let the identity block settle after the load event

    def wait_ready(self):
        for _ in range(90):
            if self.chrome("return %s.state" % BRIDGE) == "ready":
                return
            time.sleep(1)
        self.fail("bridge not ready: %s" % self.chrome("return %s.state + ' ' + %s.reason" % (BRIDGE, BRIDGE)))

    def assert_mark(self, s):
        self.assertIn("srn-verified", s["classes"])
        self.assertIn("srn-mark.svg", s["image"])
        self.assertTrue(s["visible"])

    def tier_state(self, want):
        # Fluent fills the badge text asynchronously: poll briefly. When no
        # badge is expected, give a late fill time to show up first.
        if not want:
            time.sleep(1)
        for _ in range(20):
            s = self.state()
            if s["tierBadge"] == want:
                return s
            time.sleep(0.25)
        return s

    def assert_no_mark(self, s):
        self.assertNotIn("srn-verified", s["classes"])
        self.assertNotIn("srn-mark.svg", s["image"])
        self.assertFalse(s["srnVerified"])

    def test_1_live_site(self):
        m = self.marionette
        self.wait_ready()

        # Verified srn page (live public raw-id site).
        self.go("srn://%s/" % SITE)
        page = m.execute_script("return {href: location.href, origin: location.origin, "
                                "secure: window.isSecureContext, title: document.title}")
        print("PAGE", json.dumps(page))
        self.assertEqual(page["origin"], "srn://" + SITE)
        self.assertTrue(page["secure"])
        self.chrome("gBrowser.selectedBrowser.focus()")
        s = self.state()
        self.assertTrue(s["srnVerified"])
        self.assertEqual(s["value"], SITE, "srn:// and the trailing slash are trimmed")
        self.assertEqual(s["untrimmed"], "srn://%s/" % SITE)
        self.assert_mark(s)
        with m.using_context("chrome"):
            with open(os.path.join(OUT, "ff-srn-trimmed-mark.png"), "wb") as f:
                f.write(m.screenshot(format="binary"))

        # Identity panel: verified id and protocol line, no name for a raw id.
        panel = self.chrome_async("""
            let [resolve] = arguments;
            (async () => {
              await gTrustPanelHandler.showPopup({});
              let popup = document.getElementById("trustpanel-popup");
              let text = sel => [...document.querySelectorAll(sel)].map(n => n.textContent);
              let out = {
                srnAttr: popup.hasAttribute("srn"),
                ids: text(".identity-popup-srn-server-id"),
                names: text(".identity-popup-srn-name"),
                nameRowsHidden: [...document.querySelectorAll(".identity-popup-srn-name-row")].map(n => n.hidden),
              };
              popup.hidePopup();
              resolve(out);
            })().catch(e => resolve({error: String(e)}));
        """)
        print("PANEL", json.dumps(panel))
        self.assertTrue(panel["srnAttr"])
        self.assertIn(SITE, panel["ids"])
        self.assertTrue(all(panel["nameRowsHidden"]))

        # Focus shows the full URL; copy and drag carry it.
        focus = self.chrome("""
            gURLBar.focus();
            gURLBar.select();
            let focused = gURLBar.value;
            let copy = gURLBar._getSelectedValueForClipboard();
            let data = {};
            gIdentityHandler.onDragStart({dataTransfer: {setData(k, v) { data[k] = v; }, setDragImage() {}}});
            gURLBar.blur();
            gBrowser.selectedBrowser.focus();
            return {focused, copy, drag: data["text/uri-list"], afterBlur: gURLBar.value};
        """)
        print("FOCUS", json.dumps(focus))
        self.assertEqual(focus["focused"], "srn://%s/" % SITE)
        self.assertEqual(focus["copy"], "srn://%s/" % SITE)
        self.assertEqual(focus["drag"], "srn://%s/" % SITE)

        # Plain http page: no SRN mark, http trimming as upstream.
        httpd = serve(Page)
        try:
            url = "http://127.0.0.1:%d/" % httpd.server_address[1]
            self.go(url)
            s = self.state()
            self.assertEqual(s["current"], url)
            self.assert_no_mark(s)
            # Upstream trimming is untouched: this build trims https://, so
            # http:// stays visible.
            self.assertTrue(s["value"].startswith("http://127.0.0.1:"), s["value"])
        finally:
            httpd.shutdown()

        # A server id nobody holds: error page that names the srn:// URL, no
        # mark, warning icon.
        self.go("srn://%s/" % BOGUS)
        s = self.state()
        self.assertTrue(s["documentURI"].startswith("about:neterror"), s["documentURI"])
        self.assertIn("u=srn%3A//" + BOGUS, s["documentURI"])
        self.assertNotIn("127.0.0.1", s["documentURI"])
        self.assert_no_mark(s)
        self.assertIn("warning", s["classes"])
        self.assertEqual(s["value"], BOGUS)
        # The error card renders in a shadow root; collect all its text.
        err = m.execute_script("""
            let out = [];
            let walk = n => { if (n.shadowRoot) walk(n.shadowRoot);
                              if (n.nodeType == 3) out.push(n.data);
                              for (let c of n.childNodes) walk(c); };
            walk(document.body);
            return out.join(" ");
        """)
        print("NETERROR", json.dumps(err[:400]))
        self.assertNotIn("127.0.0.1", err)
        self.assertIn(BOGUS, err)
        with m.using_context("chrome"):
            with open(os.path.join(OUT, "ff-srn-failed.png"), "wb") as f:
                f.write(m.screenshot(format="binary"))

        # Reload from the error page retries the srn:// address (not the
        # bridge URL, which would get a 403 without the token).
        self.chrome("gBrowser.reload()")
        time.sleep(4)
        s = self.state()
        self.assertEqual(s["current"], "srn://%s/" % BOGUS)
        self.assertIn("u=srn%3A//" + BOGUS, s["documentURI"])

    def test_2_name_fake_bridge(self):
        m = self.marionette
        self.wait_ready()
        bridge = serve(FakeBridge)
        port = bridge.server_address[1]
        try:
            # Swap the real bridge for the fake one (port + token), like the
            # xpcshell test does.
            self.chrome_async("""
                let [port, token, resolve] = arguments;
                let B = %s;
                B.stop().then(() => {
                  Services.prefs.setIntPref("network.srn.bridge.port", port);
                  Services.obs.notifyObservers(null, "srn-bridge-token", token);
                  resolve();
                });
            """ % BRIDGE, [port, FAKE_TOKEN])

            self.go("srn://%s/" % NAME)
            page = m.execute_script("return {origin: location.origin, secure: window.isSecureContext, "
                                    "title: document.title}")
            print("NAMEPAGE", json.dumps(page))
            self.assertEqual(page["origin"], "srn://" + NAME)
            self.assertTrue(page["secure"])
            s = self.state()
            self.assertTrue(s["srnVerified"])
            self.assertEqual(s["value"], NAME)
            self.assert_mark(s)
            ident = self.chrome("return %s.verifiedIdentity(gBrowser.selectedBrowser, gBrowser.currentURI)" % BRIDGE)
            print("NAMEIDENT", json.dumps(ident))
            self.assertEqual(ident, {"name": NAME, "id": SITE})
            panel = self.chrome_async("""
                let [resolve] = arguments;
                (async () => {
                  await gTrustPanelHandler.showPopup({});
                  let popup = document.getElementById("trustpanel-popup");
                  let text = sel => [...document.querySelectorAll(sel)].map(n => n.textContent);
                  let out = {ids: text(".identity-popup-srn-server-id"), names: text(".identity-popup-srn-name")};
                  popup.hidePopup();
                  resolve(out);
                })().catch(e => resolve({error: String(e)}));
            """)
            print("NAMEPANEL", json.dumps(panel))
            self.assertIn(SITE, panel["ids"])
            self.assertIn(NAME, panel["names"])
            with m.using_context("chrome"):
                with open(os.path.join(OUT, "ff-srn-name-mark.png"), "wb") as f:
                    f.write(m.screenshot(format="binary"))

            # Forged: the bridge vouches for a different name -> cancelled.
            self.go("srn://forged.alice/")
            s = self.state()
            self.assertTrue(s["documentURI"].startswith("about:neterror"), s["documentURI"])
            self.assert_no_mark(s)
            self.assertIn("warning", s["classes"])

            # A legacy name has no tier badge.
            self.go("srn://%s/" % NAME)
            s = self.tier_state("")
            self.assert_mark(s)
            self.assertEqual(s["tierBadge"], "")

            # Verified tiered names: the badge next to the SRN mark, derived
            # from the verified host (subnames carry their tier too).
            for host, badge in ((AGENT, "AGENT"), (AGENT_SUB, "AGENT"), (SITE_NAME, "SITE")):
                self.go("srn://%s/" % host)
                s = self.tier_state(badge)
                print("TIER", host, json.dumps(s))
                self.assertTrue(s["srnVerified"])
                self.assert_mark(s)
                self.assertEqual(s["value"], host)
                self.assertEqual(s["tierBadge"], badge)

            # The identity panel names the space and what its records proved.
            self.go("srn://%s/" % AGENT)
            self.tier_state("AGENT")
            panel = self.chrome_async("""
                let [resolve] = arguments;
                (async () => {
                  await gTrustPanelHandler.showPopup({});
                  let popup = document.getElementById("trustpanel-popup");
                  document.getElementById("trustpanel-popup-connection").click();
                  await new Promise(r => setTimeout(r, 600));
                  let shown = sel => [...document.querySelectorAll(sel)].filter(n => n.checkVisibility())
                    .map(n => n.textContent);
                  let out = {tiers: shown(".identity-popup-srn-tier"), about: shown(".identity-popup-srn-tier-description"),
                             names: shown(".identity-popup-srn-name")};
                  resolve(out);
                })().catch(e => resolve({error: String(e)}));
            """)
            print("TIERPANEL", json.dumps(panel))
            self.assertEqual(panel.get("tiers"), ["AGENT"])
            self.assertEqual(len(panel["about"]), 1)
            self.assertIn("operator vouches", panel["about"][0])
            self.assertIn(AGENT, panel["names"])
            with m.using_context("chrome"):
                with open(os.path.join(OUT, "ff-srn-tier-panel.png"), "wb") as f:
                    f.write(m.screenshot(format="binary"))
                m.execute_script('document.getElementById("trustpanel-popup").hidePopup()')
                time.sleep(0.3)
                with open(os.path.join(OUT, "ff-srn-tier-badge.png"), "wb") as f:
                    f.write(m.screenshot(format="binary"))

            # Forged tiered name: the bridge vouched for base.agent, the address
            # asked for evil.agent -> cancelled, no mark, no badge.
            self.go("srn://evil.agent/")
            s = self.state()
            self.assertTrue(s["documentURI"].startswith("about:neterror"), s["documentURI"])
            self.assert_no_mark(s)
            self.assertEqual(s["tierBadge"], "")

            img = serve(Image)
            tls = serve(Tls, tls=True)
            try:
                plain_port, tls_port = img.server_address[1], tls.server_address[1]
                FakeBridge.plain = "http://%s:%d" % (PLAIN_HOST, plain_port)
                FakeBridge.tls = "https://%s:%d" % (TLS_HOST, tls_port)
                self.chrome("""
                    let [hosts, override] = arguments;
                    Services.prefs.setStringPref("network.dns.localDomains", hosts);
                    // Stand-in for third-party servers on the internet: Local
                    // Network Access would otherwise hold a public (srn) page's
                    // request to loopback behind a permission prompt, which
                    // would hide whether mixed content blocking did its job.
                    Services.prefs.setStringPref("network.lna.address_space.public.override", override);
                    Cc["@mozilla.org/security/certoverride;1"].getService(Ci.nsICertOverrideService)
                      .setDisableAllSecurityChecksAndLetAttackersInterceptMyData(true);
                    Services.console.reset();
                """, ["%s,%s" % (PLAIN_HOST, TLS_HOST), "127.0.0.1:%d,127.0.0.1:%d" % (plain_port, tls_port)])

                # A verified srn page with a plain http image and script: both
                # blocked before any request leaves the browser. Nothing from
                # outside SRN loaded, so the SRN mark stays (blocked flags only).
                Image.hits = []
                self.go("srn://%s/" % MIXED)
                time.sleep(1)
                page = m.execute_script(IMAGES)
                print("MIXEDPAGE", json.dumps(page), Image.hits)
                self.assertEqual(page["origin"], "srn://" + MIXED)
                self.assertEqual(page["in"], 1, "srn image loaded")
                self.assertEqual(page["out"], 0, "http image blocked")
                self.assertFalse(page["httpRan"], "http script blocked")
                self.assertEqual(Image.hits, [], "no request reached the plain http server")
                s = self.state()
                self.assertTrue(s["srnVerified"])
                self.assert_mark(s)
                self.assertTrue(s["security"] & STATE_BLOCKED_MIXED_DISPLAY)
                self.assertTrue(s["security"] & STATE_BLOCKED_MIXED_ACTIVE)
                self.assertFalse(s["security"] & (STATE_LOADED_MIXED_DISPLAY | STATE_LOADED_MIXED_ACTIVE))
                for what, path in (("display", "out.png"), ("active", "s.js")):
                    msgs = self.chrome(CONSOLE, [["Blocked loading insecure %s content" % what,
                                                  "%s/%s" % (FakeBridge.plain, path), "on an srn:// page"]])
                    print("CONSOLE", what, json.dumps(msgs))
                    self.assertTrue(msgs, "console says the %s load was blocked on an srn page" % what)

                # A verified srn page with an https image: it loads; no SRN
                # mark, warning icon, and the panel says why.
                Tls.hits = []
                self.go("srn://%s/" % TLS)
                time.sleep(1)
                page = m.execute_script(IMAGES)
                print("TLSPAGE", json.dumps(page), Tls.hits)
                self.assertEqual(page["in"], 1, "srn image loaded")
                self.assertEqual(page["out"], 1, "https image loaded")
                self.assertEqual(Tls.hits, ["/out.png"])
                s = self.state()
                self.assert_no_mark(s)
                self.assertIn("srn-mixed", s["classes"])
                self.assertIn("warning", s["classes"])
                self.assertNotIn("insecure", s["classes"])
                self.assertIn("trust-icon-warning.svg", s["image"])
                self.assertEqual(s["value"], TLS)
                panel = self.chrome_async("""
                    let [resolve] = arguments;
                    (async () => {
                      await gTrustPanelHandler.showPopup({});
                      let popup = document.getElementById("trustpanel-popup");
                      await new Promise(r => setTimeout(r, 300));
                      let label = document.getElementById("trustpanel-connection-label");
                      let out = {
                        connection: popup.getAttribute("connection"),
                        srnmixed: popup.hasAttribute("srnmixed"),
                        srn: popup.hasAttribute("srn"),
                        label: label.textContent || label.getAttribute("value"),
                        mixedcontent: popup.getAttribute("mixedcontent"),
                      };
                      document.getElementById("trustpanel-popup-connection").click();
                      await new Promise(r => setTimeout(r, 600));
                      out.explain = [...document.querySelectorAll(".identity-popup-srn-mixed")]
                        .filter(n => n.checkVisibility()).map(n => n.textContent);
                      resolve(out);
                    })().catch(e => resolve({error: String(e)}));
                """)
                print("MIXEDPANEL", json.dumps(panel))
                self.assertEqual(panel["connection"], "srn-mixed")
                self.assertTrue(panel["srnmixed"])
                self.assertFalse(panel["srn"])
                self.assertEqual(panel["label"], "Not all of this page came over SRN")
                self.assertEqual(len(panel["explain"]), 1)
                self.assertIn("did not send them", panel["explain"][0])
                with m.using_context("chrome"):
                    with open(os.path.join(OUT, "ff-srn-mixed-panel.png"), "wb") as f:
                        f.write(m.screenshot(format="binary"))
                    m.execute_script('document.getElementById("trustpanel-popup").hidePopup()')
                    time.sleep(0.3)
                    with open(os.path.join(OUT, "ff-srn-mixed.png"), "wb") as f:
                        f.write(m.screenshot(format="binary"))

                # A tiered page that loads an https image: the badge goes with
                # the mark (shown first on a pure tiered page, then dropped).
                self.go("srn://%s/" % SITE_NAME)
                self.assertEqual(self.tier_state("SITE")["tierBadge"], "SITE")
                self.go("srn://%s/" % TLS_TIER)
                time.sleep(1)
                page = m.execute_script(IMAGES)
                self.assertEqual(page["out"], 1, "https image loaded")
                s = self.tier_state("")
                print("TIERMIXED", json.dumps(s))
                self.assert_no_mark(s)
                self.assertIn("srn-mixed", s["classes"])
                self.assertEqual(s["tierBadge"], "")

                # WebSockets from an srn page: ws: refused (the mark stays),
                # wss: opens (no mark: a socket never comes over SRN).
                self.go("srn://%s/" % NAME)
                Image.hits = []
                ws_url = "ws://%s:%d/ws" % (PLAIN_HOST, plain_port)
                r = m.execute_async_script(WEBSOCKET, script_args=[ws_url], script_timeout=20000)
                time.sleep(0.5)
                print("WS", r, Image.hits)
                self.assertEqual(r, "error")
                self.assertEqual(Image.hits, [], "the ws: handshake never reached the server")
                s = self.state()
                self.assertTrue(s["srnVerified"])
                self.assert_mark(s)
                msgs = self.chrome(CONSOLE, [[ws_url, "on an srn:// page"]])
                print("CONSOLE ws", json.dumps(msgs))
                self.assertTrue(msgs)
                Tls.hits = []
                r = m.execute_async_script(WEBSOCKET, script_args=["wss://%s:%d/ws" % (TLS_HOST, tls_port)],
                                           script_timeout=20000)
                time.sleep(0.5)
                print("WSS", r, Tls.hits)
                self.assertEqual(r, "open")
                s = self.state()
                self.assert_no_mark(s)
                self.assertIn("srn-mixed", s["classes"])

                # An https page with srn frames keeps its https state: the
                # frames' plain http loads are blocked (blocked flags, as for an
                # https frame), their https image loads, nothing marks the
                # https page as loaded mixed content.
                Tls.frames = ["srn://%s/" % MIXED, "srn://%s/" % TLS]
                Image.hits, Tls.hits = [], []
                self.go("https://%s:%d/page" % (TLS_HOST, tls_port))
                time.sleep(2)
                frames = []
                for i in range(2):
                    m.switch_to_frame(m.find_element("id", "f%d" % i))
                    frames.append(m.execute_script(IMAGES))
                    m.switch_to_parent_frame()
                s = self.state()
                print("HTTPSFRAMES", json.dumps(frames), Image.hits, Tls.hits, hex(s["security"]))
                self.assertEqual(frames[0]["origin"], "srn://" + MIXED)
                self.assertTrue(frames[0]["secure"])
                self.assertEqual(frames[0]["in"], 1)
                self.assertEqual(frames[0]["out"], 0, "http image in the srn frame blocked")
                self.assertFalse(frames[0]["httpRan"], "http script in the srn frame blocked")
                self.assertEqual(frames[1]["out"], 1, "https image in the srn frame loaded")
                self.assertEqual(Image.hits, [])
                self.assertTrue(s["security"] & STATE_IS_SECURE)
                self.assertFalse(s["security"] & STATE_IS_BROKEN)
                self.assertFalse(s["security"] & (STATE_LOADED_MIXED_DISPLAY | STATE_LOADED_MIXED_ACTIVE))
                self.assertTrue(s["security"] & STATE_BLOCKED_MIXED_DISPLAY)
                self.assertFalse(s["srnVerified"])
                self.assertNotIn("srn-mixed", s["classes"])
            finally:
                self.chrome("""
                    for (let p of ["network.lna.address_space.public.override", "network.dns.localDomains"]) {
                      Services.prefs.clearUserPref(p);
                    }
                    Cc["@mozilla.org/security/certoverride;1"].getService(Ci.nsICertOverrideService)
                      .setDisableAllSecurityChecksAndLetAttackersInterceptMyData(false);
                """)
                img.shutdown()
                tls.shutdown()

            # Back to a pure srn page (its image also came over SRN): the mark.
            self.go("srn://%s/" % NAME)
            page = m.execute_script(IMAGES)
            print("PUREPAGE", json.dumps(page))
            self.assertEqual(page["in"], 1, "srn image loaded")
            s = self.state()
            self.assertTrue(s["srnVerified"])
            self.assert_mark(s)
        finally:
            bridge.shutdown()
            self.chrome_async("""
                let [resolve] = arguments;
                Services.prefs.clearUserPref("network.srn.bridge.port");
                let B = %s;
                B.start();
                B.whenReady().then(resolve);
            """ % BRIDGE)

    def test_3_live_names(self):
        # Real bridge, real resolution: chain lookup at the pinned seed, signed
        # DHT record, SRN handshake pinned to the record's server id.
        m = self.marionette
        self.wait_ready()
        for name, sid in LIVE_NAMES.items():
            self.go("srn://%s/" % name)
            page = m.execute_script("return {origin: location.origin, secure: window.isSecureContext, "
                                    "title: document.title}")
            print("LIVENAME", name, json.dumps(page))
            self.assertEqual(page["origin"], "srn://" + name)
            self.assertTrue(page["secure"])
            s = self.state()
            self.assertTrue(s["srnVerified"], name)
            self.assertEqual(s["value"], name, "srn:// and the trailing slash are trimmed")
            self.assertEqual(s["untrimmed"], "srn://%s/" % name)
            self.assert_mark(s)
            ident = self.chrome("return %s.verifiedIdentity(gBrowser.selectedBrowser, gBrowser.currentURI)" % BRIDGE)
            print("LIVEIDENT", name, json.dumps(ident))
            self.assertEqual(ident, {"name": name, "id": sid})
            panel = self.chrome_async("""
                let [resolve] = arguments;
                (async () => {
                  await gTrustPanelHandler.showPopup({});
                  let popup = document.getElementById("trustpanel-popup");
                  let text = sel => [...document.querySelectorAll(sel)].map(n => n.textContent);
                  let out = {ids: text(".identity-popup-srn-server-id"), names: text(".identity-popup-srn-name")};
                  popup.hidePopup();
                  resolve(out);
                })().catch(e => resolve({error: String(e)}));
            """)
            print("LIVEPANEL", name, json.dumps(panel))
            self.assertIn(sid, panel["ids"])
            self.assertIn(name, panel["names"])
            with m.using_context("chrome"):
                with open(os.path.join(OUT, "ff-live-%s.png" % name), "wb") as f:
                    f.write(m.screenshot(format="binary"))
