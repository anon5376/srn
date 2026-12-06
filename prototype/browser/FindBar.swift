// Find in page: a bar under the toolbar with a search field, match count, previous/next and done.
import Cocoa

final class FindBar: FillView, NSSearchFieldDelegate {
    let field = NSSearchField()
    let count = label("", size: 11.5, color: Theme.dim)
    var onFind: ((String, Bool) -> Void)?
    var onClose: (() -> Void)?

    init() {
        super.init(Theme.toolbar)
        bottomLine = Theme.separator
        field.placeholderString = "Find in page"
        field.delegate = self
        field.sendsSearchStringImmediately = true
        field.target = self
        field.action = #selector(next)
        field.translatesAutoresizingMaskIntoConstraints = false
        field.widthAnchor.constraint(equalToConstant: 260).isActive = true
        let prev = ChromeButton(symbolName: "chevron.up", tip: "Previous (⇧⌘G)", target: self, action: #selector(previous), size: 12)
        let nxt = ChromeButton(symbolName: "chevron.down", tip: "Next (⌘G)", target: self, action: #selector(next), size: 12)
        let done = NSButton(title: "Done", target: self, action: #selector(close))
        done.bezelStyle = .rounded
        done.controlSize = .small
        let row = hstack([field, prev, nxt, count, NSView(), done], spacing: 6)
        addSubview(row)
        NSLayoutConstraint.activate([
            row.leadingAnchor.constraint(equalTo: leadingAnchor, constant: 10),
            row.trailingAnchor.constraint(equalTo: trailingAnchor, constant: -10),
            row.centerYAnchor.constraint(equalTo: centerYAnchor),
            heightAnchor.constraint(equalToConstant: 38),
        ])
    }
    required init?(coder: NSCoder) { fatalError() }

    func controlTextDidChange(_ n: Notification) { onFind?(field.stringValue, false) }
    func control(_ c: NSControl, textView: NSTextView, doCommandBy sel: Selector) -> Bool {
        if sel == #selector(NSResponder.cancelOperation(_:)) { close(); return true }
        if sel == #selector(NSResponder.insertNewline(_:)) {
            onFind?(field.stringValue, NSApp.currentEvent?.modifierFlags.contains(.shift) == true)
            return true
        }
        return false
    }

    func show(found: Bool, matches: Int) {
        if field.stringValue.isEmpty { count.stringValue = ""; return }
        count.stringValue = found ? "\(matches) match\(matches == 1 ? "" : "es")" : "Not found"
        count.textColor = found ? Theme.dim : Theme.warning
    }

    @objc func next() { onFind?(field.stringValue, false) }
    @objc func previous() { onFind?(field.stringValue, true) }
    @objc func close() { onClose?() }
}
