// SRN Browser: a macOS browser for srn:// addresses (HTTP over SRN/0.1).
//
// srn:// is a real URL scheme here (WKURLSchemeHandler), so each site is its own
// origin, srn://<id>/. Every request goes to a private `srn proxy` child process
// that runs the post-quantum handshake pinned to the id in the URL. Plain
// http(s) and ws(s) loads are blocked inside pages, so a page cannot fall back
// to classical TLS or leak requests to the web.
//
// Build: ./build.sh (compiles browser/*.swift)   Self-test: "SRN Browser.app/Contents/MacOS/SRNBrowser" --selftest srn://<id or name>/ out.png
//                     Acceptance-rule check (no network): ... --selftest-headers   Stores (temp dir): ... --selftest-stores
//                     UI screenshots: ... --selftest-ui <dir> [--dark]
import Cocoa

if CommandLine.arguments.contains("--selftest-headers") { exit(headerSelfTest()) }
if CommandLine.arguments.contains("--selftest-stores") { exit(storeSelfTest()) }

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.regular)
app.run()
