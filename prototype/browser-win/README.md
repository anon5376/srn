# SRN Browser for Windows

## Open the browser

1. Open **Settings → System → About** and look at **System type**. For an **x64-based processor**, pick `SRN-Browser-windows-x64.zip`. For an **ARM-based processor** running 64-bit Windows, pick `SRN-Browser-windows-arm64.zip`.
2. Right-click the zip, choose **Extract All**, and open the extracted **SRN Browser** folder. Double-click **SRN Browser.exe**. Keep the other files in that folder.
3. If the browser reports that Microsoft Edge WebView2 is missing, download the Evergreen Bootstrapper, install it, and reopen SRN Browser. [Microsoft Evergreen Bootstrapper](https://go.microsoft.com/fwlink/p/?LinkId=2124703)

Enter `srn://post/` to visit the project site. Hover over **SRN verified** to see the server ID. The browser starts its own private bridge using the bundled `srn.exe` and `testnet.conf`. For an ordinary website, enter its HTTPS address. The browser upgrades typed HTTP addresses to HTTPS. The [loopback protocol](../../spec/bridge-auth.md) defines how the browser authenticates its bridge and verifies response bodies.

## Build the Windows archives on macOS

With Git, Go and the .NET 8 SDK installed, run `./prototype/browser-win/build.sh [revision]` from the repository root. The revision defaults to HEAD. Commit the complete Windows browser source first. The script runs the selected revision’s packaging recipe in a clean detached worktree. Both the Go bridge and WinForms app, the start page, icon, config, and packaged README come from that checkout.

The worktree’s `packaging/package.sh` builds both architectures. It extracts each zip, verifies the payload against its inner SHA256SUMS, scans every extracted file for local build paths, and checks that the browser contains the matching native WebView2 loader. Both verified archives go in `dist/`. Run `prototype/friend-kit/build-kit.sh` with HEAD at the same commit to build the friend kits. It requires both Windows archives and verifies their embedded REVISION and checksums before replacing kit output. Run the [Windows first-run checks](WINDOWS-TEST.md) on each target architecture before distributing.
