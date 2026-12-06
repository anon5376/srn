SRN Browser for Windows

1. Open Settings > System > About and read System type. For an x64-based
   processor, use SRN-Browser-windows-x64.zip. For an ARM-based processor
   running 64-bit Windows, use SRN-Browser-windows-arm64.zip.
2. Right-click the zip and choose Extract All. Open the extracted SRN Browser
   folder and double-click SRN Browser.exe. Keep the folder contents together.
3. If Windows says Microsoft Edge WebView2 is missing, download Microsoft's
   Evergreen Bootstrapper, install it, and reopen SRN Browser.
   https://go.microsoft.com/fwlink/p/?LinkId=2124703

If SmartScreen warns that the app is unsigned, compare the zip's SHA-256 with
the checksum your sender supplied. For the expected download, choose More info
> Run anyway. If Microsoft Defender quarantines srn.exe, check the detection
with the sender. For a confirmed false positive, open Windows Security > Virus
& threat protection > Protection history, select the quarantined srn.exe from
this folder, choose Restore, and reopen SRN Browser.

Type srn://post/ to visit the project site. After the page opens, hover over
“SRN verified” to see its server ID. Ctrl+L lets you enter another address.
