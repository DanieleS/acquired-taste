#!/bin/sh
# Builds the Playnite exporter in a throwaway .NET SDK container and packs it as a .pext (a zip of
# the extension folder, which Playnite installs on double-click). No .NET needed on the host.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
proj=playnite-exporter/src/AcquiredTaste.Exporter
docker run --rm -v "$root":/src -w /src mcr.microsoft.com/dotnet/sdk:8.0 \
  dotnet build "$proj/AcquiredTaste.Exporter.csproj" -c Release -nologo -v quiet
version=$(sed -n 's/^Version:[[:space:]]*//p' "$root/$proj/extension.yaml" | tr -d '\r')
mkdir -p "$root/dist"
out="$root/dist/AcquiredTasteExporter_$version.pext"
rm -f "$out"
(cd "$root/$proj/bin/Release" && zip -q -X "$out" AcquiredTaste.Exporter.dll extension.yaml)
echo "$out"
