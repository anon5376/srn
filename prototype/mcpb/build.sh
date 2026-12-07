#!/usr/bin/env bash
# Build the read-only SRN MCP bundle (srn-mcp.mcpb) and its MCP Registry
# entry (server.json) from release binaries.
#
#   prototype/mcpb/build.sh VERSION RELEASE_DIR OUT_DIR
#
# RELEASE_DIR holds srn-darwin-{arm64,amd64}, srn-linux-{amd64,arm64} and
# srn-windows-amd64.exe. Needs macOS (lipo, codesign) and npx (@anthropic-ai/mcpb).
# One bundle serves every platform: a universal macOS binary, both Linux binaries
# behind srn-linux.sh, and the x64 Windows binary (Windows on Arm runs x64).
# Publish the entry with: mcp-publisher login github && mcp-publisher publish (in OUT_DIR).
set -euo pipefail
[[ $# -eq 3 ]] || { echo "usage: $0 VERSION RELEASE_DIR OUT_DIR" >&2; exit 2; }
version=$1 rel=$(cd "$2" && pwd) out=$3
here=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$out"; out=$(cd "$out" && pwd)
stage=$(mktemp -d); trap 'rm -rf "$stage"' EXIT
mkdir "$stage/server"
sed "s/\"version\": \"VERSION\"/\"version\": \"$version\"/" "$here/manifest.json" > "$stage/manifest.json"
if [[ -f "$here/../../LICENSE" ]]; then cp "$here/../../LICENSE" "$stage/LICENSE"; fi # present in the public repository
cp "$here/srn-linux.sh" "$rel/srn-linux-amd64" "$rel/srn-linux-arm64" "$stage/server/"
cp "$rel/srn-windows-amd64.exe" "$stage/server/srn.exe"
lipo -create -output "$stage/server/srn-darwin" "$rel/srn-darwin-arm64" "$rel/srn-darwin-amd64"
codesign --force --sign - "$stage/server/srn-darwin" # lipo drops the slices' ad-hoc signatures; Apple silicon refuses unsigned code
chmod 755 "$stage/server/"*
bundle="srn-mcp.mcpb"
npx --yes @anthropic-ai/mcpb validate "$stage/manifest.json"
npx --yes @anthropic-ai/mcpb pack "$stage" "$out/$bundle" >/dev/null
sum=$(shasum -a 256 "$out/$bundle" | cut -d' ' -f1)
cat > "$out/server.json" <<EOF
{
  "\$schema": "https://static.modelcontextprotocol.io/schemas/2025-12-11/server.schema.json",
  "name": "io.github.anon5376/srn",
  "title": "SRN",
  "description": "Browse, search and verify srn:// sites on a post-quantum network for AI agents (testnet)",
  "repository": { "url": "https://github.com/anon5376/srn", "source": "github" },
  "version": "$version",
  "packages": [
    {
      "registryType": "mcpb",
      "identifier": "https://github.com/anon5376/srn/releases/download/v$version/$bundle",
      "fileSha256": "$sum",
      "transport": { "type": "stdio" }
    }
  ]
}
EOF
echo "built $out/$bundle ($sum) and $out/server.json"
