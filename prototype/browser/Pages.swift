// HTML pages the browser generates itself. Self-contained: no external resources, light and dark.
import Foundation

private let pageCSS = """
:root{color-scheme:light dark;--bg:#f9f9fb;--fg:#15141a;--dim:#5b5b66;--card:#fff;--line:rgba(0,0,0,.09);
--accent:#0b6bcb;--ok:#14804a;--bad:#b42318;--warn:#b54708;--chip:rgba(11,107,203,.08)}
@media(prefers-color-scheme:dark){:root{--bg:#1c1b22;--fg:#fbfbfe;--dim:#a8a8b3;--card:#2b2a33;--line:rgba(255,255,255,.08);
--accent:#6cb4ff;--ok:#4ade80;--bad:#ff7a70;--warn:#fdb022;--chip:rgba(108,180,255,.10)}}
*{box-sizing:border-box}html,body{margin:0;background:var(--bg);color:var(--fg)}
body{font:14px/1.5 -apple-system,BlinkMacSystemFont,"SF Pro Text",sans-serif;-webkit-font-smoothing:antialiased}
a{color:var(--accent);text-decoration:none}code,.mono{font:12px/1.45 ui-monospace,"SF Mono",Menlo,monospace}
"""

/// A server id as 4-character groups (spacing by CSS, so a copy gives the unspaced id).
private func groupedID(_ id: String) -> String {
    var out = "", i = id.startIndex
    while i < id.endIndex {
        let j = id.index(i, offsetBy: 4, limitedBy: id.endIndex) ?? id.endIndex
        out += "<span>\(htmlEscape(String(id[i..<j])))</span>"
        i = j
    }
    return "<code class=\"gid\">\(out)</code>"
}

private let factsCSS = """
.facts{margin:22px 0;border:1px solid var(--line);border-radius:12px;background:var(--card);overflow:hidden}
.row{padding:11px 16px;display:grid;grid-template-columns:132px 1fr;gap:12px;align-items:baseline}
.row+.row{border-top:1px solid var(--line)}.k{font-size:13px;color:var(--dim)}
.row code{word-break:break-all;font-size:13px}
.gid{user-select:all;-webkit-user-select:all;font-size:13px;line-height:1.7}.gid span{margin-right:.45em}
.acts{display:flex;gap:12px;align-items:center;margin-top:24px;flex-wrap:wrap}
button{font:inherit;font-weight:600;height:36px;padding:0 18px;border-radius:9px;border:0;cursor:pointer}
.primary{background:var(--accent);color:#fff}@media(prefers-color-scheme:dark){.primary{color:#0b1b2e}}
.quiet{background:transparent;color:var(--accent);padding:0 6px}
"""

func errorPage(_ url: URL?, _ why: String, code: String? = nil, offline: Bool = false) -> String {
    let (title, lead, neutral): (String, String, Bool)
    if offline {
        (title, lead, neutral) = ("The SRN bridge is unavailable", "Check the bridge in Settings and try again.", true)
    } else {
        switch code {
        case "site_private_address":
            (title, lead, neutral) = ("This site isn’t reachable from the Internet", "Its address is on a private network.", true)
        case "name_not_found_chain":
            (title, lead, neutral) = ("Name not found", "The chain has no active registration for this name.", true)
        case "name_no_record":
            (title, lead, neutral) = ("Name not found", "The name is registered, but the directory has no site record for it.", true)
        case "name_lookup_failed":
            (title, lead, neutral) = ("Directory unavailable", "The directory couldn't be reached. Try again.", true)
        case "name_lookup_disabled":
            (title, lead, neutral) = ("Name not found", "This bridge started without name lookup. Use the server ID or enable name lookup.", true)
        case "name_unverified":
            (title, lead, neutral) = ("This name could not be verified", "The bridge could not verify the site record.", false)
        case "site_unreachable":
            (title, lead, neutral) = ("This site is unreachable", "A verified connection to the server could not be opened.", true)
        case "site_offline":
            (title, lead, neutral) = ("This site is offline", "The computer hosting it isn’t connected to its relay right now.", true)
        case "relay_busy":
            (title, lead, neutral) = ("The relay is busy", "Too many visitors are using its free web circuits. Try again in a moment.", true)
        case "relay_unsupported":
            (title, lead, neutral) = ("This site’s relay is out of date", "The relay can’t carry free web visits yet.", true)
        case "upstream_error":
            (title, lead, neutral) = ("The site returned an invalid response", "Try again later.", true)
        case "timeout":
            (title, lead, neutral) = ("The request timed out", "Try again later.", true)
        case "invalid_address":
            (title, lead, neutral) = ("Invalid SRN address", "Enter a site name or a server ID.", true)
        case "redirect_blocked":
            (title, lead, neutral) = ("This site tried to leave SRN", "Its redirect was blocked.", false)
        default:
            (title, lead, neutral) = ("SRN request failed", "The page could not be loaded.", false)
        }
    }
    let icon = neutral
        ? #"<svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg>"#
        : #"<svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3 2.5 20h19L12 3Z"/><path d="M12 10v4.5M12 17.5v.01"/></svg>"#
    return """
    <!doctype html><html data-srn-error="1"><head><meta charset="utf-8"><title>\(htmlEscape(title))</title><style>\(pageCSS)\(factsCSS)
    main{max-width:620px;margin:14vh auto 0;padding:0 28px}
    .ic{width:44px;height:44px;border-radius:12px;display:grid;place-items:center}
    .ic.bad{background:color-mix(in srgb,var(--bad) 12%,transparent);color:var(--bad)}
    .ic.neutral{background:color-mix(in srgb,var(--fg) 7%,transparent);color:var(--dim)}
    h1{font-size:24px;line-height:1.25;margin:20px 0 8px;letter-spacing:-.01em}p{margin:0 0 14px;color:var(--dim);max-width:52ch}
    </style></head><body><main>
    <div class="ic \(neutral ? "neutral" : "bad")">\(icon)</div>
    <h1>\(htmlEscape(title))</h1>
    <p>\(htmlEscape(lead))</p>
    <div class="facts">
      <div class="row"><span class="k">Address</span><code>\(htmlEscape(url?.absoluteString ?? ""))</code></div>
      <div class="row"><span class="k">Bridge reported</span><code>\(htmlEscape(why))</code></div>
    </div>
    <div class="acts"><button class="primary" id="srn-edit">Edit address</button><button class="quiet" onclick="location.reload()">Try again</button></div>
    </main></body></html>
    """
}

/// Shown instead of the site when a name now points at a different server key than the one remembered.
/// The two buttons are wired by an isolated-world script in Tab.swift that checks event.isTrusted and the nonce.
func keyChangePage(url: URL, name: String, previousID: String, newID: String, firstSeen: Date, nonce: String) -> String {
    let df = DateFormatter()
    df.dateStyle = .long
    df.timeStyle = .short
    return """
    <!doctype html><html data-srn-interstitial="\(htmlEscape(nonce))"><head><meta charset="utf-8"><title>Warning: \(htmlEscape(name)) changed its key</title><style>\(pageCSS)\(factsCSS)
    html,body{background:color-mix(in srgb,var(--bad) 6%,var(--bg));min-height:100%}
    main{max-width:660px;margin:10vh auto 0;padding:0 28px 48px}
    .ic{width:48px;height:48px;border-radius:13px;display:grid;place-items:center;background:var(--bad);color:#fff}
    @media(prefers-color-scheme:dark){.ic{color:#2a0d0a}}
    h1{font-size:26px;line-height:1.2;margin:22px 0 10px;letter-spacing:-.015em}
    p{margin:0 0 14px;color:var(--dim);max-width:56ch}p strong{color:var(--fg)}
    .was .gid{color:var(--dim)}.now .gid{color:var(--bad);font-weight:600}
    details{margin-top:20px;color:var(--dim)}summary{cursor:pointer;font-weight:600;color:var(--fg);list-style:none}
    summary::before{content:"›";display:inline-block;width:14px;transition:transform .15s}details[open] summary::before{transform:rotate(90deg)}
    details p{margin-top:10px}#srn-accept{background:transparent;color:var(--bad);border:1px solid color-mix(in srgb,var(--bad) 45%,transparent)}
    </style></head><body><main>
    <div class="ic"><svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><circle cx="7.5" cy="15.5" r="4"/><path d="m10.5 12.5 9-9M16 7l2.5 2.5M3 3l18 18"/></svg></div>
    <h1>\(htmlEscape(name)) now answers with a different server key</h1>
    <p>Every earlier visit to <strong>\(htmlEscape(name))</strong> reached the same server key. This time the name's record points at a <strong>new key</strong>. The new server passed the post-quantum handshake, but SRN Browser stopped before loading anything so you can decide.</p>
    <p>This is expected if the owner moved the site to a new server. It is also what a stolen or hijacked name would look like.</p>
    <div class="facts">
      <div class="row was"><span class="k">Was</span>\(groupedID(previousID))</div>
      <div class="row now"><span class="k">Now</span>\(groupedID(newID))</div>
      <div class="row"><span class="k">Old key first seen</span><span>\(htmlEscape(df.string(from: firstSeen)))</span></div>
    </div>
    <div class="acts"><button class="primary" id="srn-back">Go back</button></div>
    <details><summary>I know the owner changed servers</summary>
      <p>Only continue if you confirmed the new key with the owner through another channel (for example, they published it). SRN Browser will remember the new key for \(htmlEscape(name)) from now on.</p>
      <button id="srn-accept">Trust the new key and open \(htmlEscape(name))</button>
    </details>
    </main></body></html>
    """
}

/// The built-in start page: browser/start.html (the owner-approved "fingerprint" design), bundled in Resources.
/// Private windows get a short note under the header. A missing resource falls back to a minimal page.
func startPage(isPrivate: Bool) -> String {
    let note = isPrivate ? """
    <p class="small" style="border-left:3px solid var(--rule);padding-left:.8em">This is a private window. History, downloads and newly \
    learned server keys stay in memory and are gone when you close it. Bookmarks you add are kept. Downloads ask where to save.</p>
    """ : ""
    guard let u = Bundle.main.url(forResource: "start", withExtension: "html"),
          let html = try? String(contentsOf: u, encoding: .utf8) else {
        return "<!doctype html><meta charset=utf-8><title>SRN Browser</title><body style=\"font:17px Georgia,serif;max-width:40rem;margin:40px auto;padding:0 16px\">"
            + "<h1>SRN Browser</h1>\(note)<p>Type a site name such as <code>post.site</code>, a server key, or a web address into the address bar.</p>"
    }
    return html.replacingOccurrences(of: "<!--SRN-PRIVATE-NOTE-->", with: note)
}

/// Shown instead of a plain-http page (HTTPS-only mode) when the site did not answer over https.
/// The buttons are wired by the isolated-world script in Tab.swift (event.isTrusted + nonce).
func httpWarningPage(url: URL, reason: String, nonce: String) -> String {
    let host = url.host ?? url.absoluteString
    return """
    <!doctype html><html data-srn-interstitial="\(htmlEscape(nonce))"><head><meta charset="utf-8"><title>Not secure: \(htmlEscape(host))</title><style>\(pageCSS)\(factsCSS)
    main{max-width:640px;margin:12vh auto 0;padding:0 28px 48px}
    .ic{width:44px;height:44px;border-radius:12px;display:grid;place-items:center;background:color-mix(in srgb,var(--warn) 14%,transparent);color:var(--warn)}
    h1{font-size:24px;line-height:1.25;margin:20px 0 8px;letter-spacing:-.01em}p{margin:0 0 14px;color:var(--dim);max-width:56ch}p strong{color:var(--fg)}
    #srn-continue{background:transparent;color:var(--warn);border:1px solid color-mix(in srgb,var(--warn) 45%,transparent)}
    </style></head><body><main>
    <div class="ic"><svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="10" width="16" height="11" rx="2"/><path d="M8 10V7a4 4 0 0 1 7.5-2"/><path d="M3 3l18 18"/></svg></div>
    <h1>\(htmlEscape(host)) does not offer a secure connection</h1>
    <p>SRN Browser opens web sites over <strong>https</strong> only. It tried https first and the site did not answer, so nothing was loaded.</p>
    <p>Over plain http, anyone on the network path can read and change what you send and see. Do not enter passwords or personal details on such a page.</p>
    <div class="facts">
      <div class="row"><span class="k">Address</span><code>\(htmlEscape(url.absoluteString))</code></div>
      <div class="row"><span class="k">https attempt</span><code>\(htmlEscape(reason))</code></div>
    </div>
    <div class="acts"><button class="primary" id="srn-back">Go back</button><button id="srn-continue">Continue over http (not secure)</button></div>
    </main></body></html>
    """
}

/// Shown when a web (https) page could not be loaded: no network, unknown host, or a certificate WebKit refused.
func webErrorPage(url: URL, error: Error) -> String {
    let ns = error as NSError
    let cert = ns.domain == NSURLErrorDomain && (NSURLErrorClientCertificateRequired...NSURLErrorServerCertificateHasBadDate).contains(ns.code)
        || ns.code == NSURLErrorSecureConnectionFailed
    let (title, lead) = cert
        ? ("This site's certificate was not accepted", "The connection could not be made secure, so nothing was loaded. SRN Browser does not let you bypass certificate errors.")
        : ("Can't open this page", "The site could not be reached. Check the address and your network connection.")
    return """
    <!doctype html><html data-srn-error="1"><head><meta charset="utf-8"><title>\(htmlEscape(title))</title><style>\(pageCSS)\(factsCSS)
    main{max-width:620px;margin:14vh auto 0;padding:0 28px}
    h1{font-size:24px;line-height:1.25;margin:20px 0 8px;letter-spacing:-.01em}p{margin:0 0 14px;color:var(--dim);max-width:52ch}
    </style></head><body><main>
    <h1>\(htmlEscape(title))</h1>
    <p>\(htmlEscape(lead))</p>
    <div class="facts">
      <div class="row"><span class="k">Address</span><code>\(htmlEscape(url.absoluteString))</code></div>
      <div class="row"><span class="k">macOS reported</span><code>\(htmlEscape(ns.localizedDescription))</code></div>
    </div>
    <div class="acts"><button class="primary" id="srn-edit">Edit address</button><button class="quiet" onclick="location.reload()">Try again</button></div>
    </main></body></html>
    """
}
