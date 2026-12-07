// Navigation decisions shared by ordinary navigations and new-window requests.
import WebKit

struct NavigationRequest {
    let url: URL?
    let navigationType: WKNavigationType
    let isMainFrame: Bool
    let isUserInitiated: Bool
    let kind: TabKind
    var walletEntryAllowed = false
    var httpAllowed = false
    var upgradeFailed = false
}

enum NavigationDecision: Equatable {
    case allow, block(String), openWebTab(URL), switchToSRN(URL), upgradeToHTTPS(URL), httpWarning(URL), confirmExternal(URL)
}

func decideNavigation(_ r: NavigationRequest) -> NavigationDecision {
    guard let url = r.url, let scheme = url.scheme?.lowercased() else {
        return .block("The address has no scheme.")
    }
    let click = r.navigationType == .linkActivated && r.isUserInitiated
    switch scheme {
    case "srn":
        if Wallet.page(url) && (!r.isMainFrame || !r.walletEntryAllowed) {
            return .block("Open the wallet from the toolbar or address bar.")
        }
        if r.kind == .srn { return .allow }
        guard r.isMainFrame, click, let host = url.host?.lowercased(), (Wallet.page(url) || classifyHost(host) != nil) else {
            return .block("Opening an SRN site requires a valid address and a user click.")
        }
        return .switchToSRN(url)
    case "blob": return .allow
    case "about" where ["about:blank", "about:srcdoc"].contains(url.absoluteString.lowercased()): return .allow
    case "data" where !r.isMainFrame: return .allow
    case "http", "https":
        guard url.host?.isEmpty == false else { return .block("The web address has no host.") }
        if r.kind == .srn {
            return r.isMainFrame && click ? .openWebTab(url) : .block("Opening a website requires a main-frame user click.")
        }
        if scheme == "https" || r.httpAllowed { return .allow }
        // HTTPS-only covers frames too: a plain-http frame loads only on an endpoint the user approved in this tab.
        if !r.isMainFrame { return .block("Plain http frames are not loaded (https-only).") }
        if r.upgradeFailed { return .httpWarning(url) }
        guard var parts = URLComponents(url: url, resolvingAgainstBaseURL: true) else { return .block("Invalid web address.") }
        parts.scheme = "https"
        if parts.port == 80 { parts.port = nil }
        guard let secure = parts.url else { return .block("Invalid web address.") }
        return .upgradeToHTTPS(secure)
    case "mailto", "tel":
        if r.kind == .web && click { return .confirmExternal(url) }
        return .block("Opening an external application requires a user click in a web tab.")
    default: return .block("SRN Browser blocked this \(scheme): navigation.")
    }
}

func isUserInitiated(_ action: WKNavigationAction) -> Bool {
    let selector = NSSelectorFromString("_isUserInitiated")
    guard action.responds(to: selector), let implementation = action.method(for: selector) else { return false }
    // The SPI returns a scalar BOOL. perform(_:), which expects an object result, is unsafe here.
    typealias Getter = @convention(c) (AnyObject, Selector) -> ObjCBool
    return unsafeBitCast(implementation, to: Getter.self)(action, selector).boolValue
}
