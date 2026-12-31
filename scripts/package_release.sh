#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C
umask 022

fail() { printf 'Paketerstellung: %s\n' "$*" >&2; exit 1; }
[[ $# == 2 && -n $2 ]] || fail "Aufruf: $0 vMAJOR.MINOR.PATCH AUSGABEVERZEICHNIS"
[[ $1 =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || fail 'Nur Versionstags der Form vMAJOR.MINOR.PATCH ohne führende Nullen sind zulässig.'
version=${1#v}
package=ffw-einsatzbericht-server
artifact=${package}_${version}_amd64.deb

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)
mkdir -p -- "$2"
output=$(cd -- "$2" && pwd -P)
cd -- "$root"

if [[ ! -v SOURCE_DATE_EPOCH ]]; then
  SOURCE_DATE_EPOCH=$(git show -s --format=%ct HEAD) || fail 'Git-Commit-Zeit fehlt; bei einem Quellarchiv SOURCE_DATE_EPOCH explizit setzen.'
fi
[[ $SOURCE_DATE_EPOCH =~ ^[0-9]+$ ]] || fail 'SOURCE_DATE_EPOCH muss ein nichtnegativer Unix-Zeitstempel sein.'
export SOURCE_DATE_EPOCH

work=$(mktemp -d -- "$output/.${package}.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
stage=$work/root
assets=$root/packaging/debian
doc=$stage/usr/share/doc/$package
share=$stage/usr/share/$package
unit_dir=$stage/usr/lib/systemd/system
install -d -m 0755 -- "$stage/DEBIAN" "$stage/usr/bin" "$doc" "$share" "$unit_dir"

export GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=0 GOFLAGS= GOENV=off GOWORK=off
entry=./cmd/$package
go build -mod=readonly -trimpath -buildvcs=false -o "$stage/usr/bin/$package" "$entry"
chmod 0755 -- "$stage/usr/bin/$package"
install -m 0644 -- LICENSE "$doc/copyright"
install -m 0644 -- internal/ffwt/LICENSE.app "$doc/LICENSE.app"
install -m 0644 -- "$assets/$package.service" "$unit_dir/"
install -m 0644 -- "$assets/server.env.example" "$share/"
install -m 0755 -- "$assets/postinst" "$assets/prerm" "$assets/postrm" "$stage/DEBIAN/"

# Carry the notices for the code linked into the standalone executable.
goroot=$(go env GOROOT)
install -m 0644 -- "$goroot/LICENSE" "$doc/LICENSE.go"
go list -mod=readonly -deps -f '{{with .Module}}{{if not .Main}}{{printf "%s\t%s" .Path .Dir}}{{end}}{{end}}' "$entry" | sort -u > "$work/modules"
go list -mod=readonly -deps -f '{{if .Standard}}{{.ImportPath}}{{end}}' "$entry" \
  | awk -F/ '$1 == "vendor" && $2 == "golang.org" && $3 == "x" { print $2 "/" $3 "/" $4 }' \
  | sort -u > "$work/go-vendor"
{
  while IFS=$'\t' read -r module dir; do
    [[ -n $module ]] || continue
    printf '%s\n\n' "$module"
    cat -- "$dir/LICENSE" || fail "Lizenzdatei fehlt für $module."
    printf '\n\n'
  done < "$work/modules"
  while IFS= read -r module; do
    printf '%s (Go-Standardbibliothek)\n\n' "$module"
    cat -- "$goroot/src/vendor/$module/LICENSE" || fail "Lizenzdatei fehlt für $module."
    printf '\n\n'
  done < "$work/go-vendor"
} > "$doc/THIRD-PARTY-NOTICES"

installed_size=$(find "$stage/usr" -printf '%y %s\n' |
  awk '{ total += ($1 == "d" ? 1 : int(($2 + 1023) / 1024)) } END { print total }')
cat > "$stage/DEBIAN/control" <<EOF
Package: $package
Version: $version
Architecture: amd64
Maintainer: aiAgentTseiman <ai-agent.tseiman@tseiman.de>
Section: web
Priority: optional
Depends: systemd (>= 252), init-system-helpers, ca-certificates
Installed-Size: $installed_size
Homepage: https://github.com/FFW-AHB/FFW-Einsatzbericht-Server
Description: Server für FFW-Einsatzbericht
 Verwaltet Mannschaft, Fahrzeuge und Berichtsvorlagen über eine Weboberfläche.
 Eine separat eingerichtete PostgreSQL-Datenbank ist erforderlich.
EOF

find "$stage" -exec touch -h -d "@$SOURCE_DATE_EPOCH" -- {} +
dpkg-deb --root-owner-group --threads-max=1 -Zxz --uniform-compression --build "$stage" "$work/$artifact"
(cd -- "$work" && sha256sum -- "$artifact" > "$artifact.sha256")
mv -fT -- "$work/$artifact" "$output/$artifact"
mv -fT -- "$work/$artifact.sha256" "$output/$artifact.sha256"
printf '%s\n' "Erstellt: $output/$artifact" "Prüfsumme: $output/$artifact.sha256"
