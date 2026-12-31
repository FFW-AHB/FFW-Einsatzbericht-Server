#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

package=ffw-einsatzbericht-server
stable_tag='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
tag=${TAG_NAME:?TAG_NAME fehlt}
repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY fehlt}

fail() { printf '::error::%s\n' "$*" >&2; exit 1; }
notice() { printf '::notice::%s\n' "$*"; }

[[ $tag =~ $stable_tag ]] || fail "Ungültiger Release-Tag: $tag (erwartet: vMAJOR.MINOR.PATCH)."
version=${tag#v}
deb="${package}_${version}_amd64.deb"
ref="refs/tags/$tag"
checkout=$(git rev-parse --show-toplevel)
commit=$(git rev-parse --verify "${GITHUB_SHA:?GITHUB_SHA fehlt}^{commit}")
[[ $(git rev-parse HEAD) == "$commit" && $(git rev-parse --verify "$ref^{commit}") == "$commit" ]] \
    || fail 'Checkout, Tag und Push-Commit stimmen nicht überein.'

api() { gh api "repos/$repo/$1" "${@:2}"; }
releases() { api 'releases?per_page=100' --paginate --slurp | jq -ce 'add // []'; }

verify_package() (
    cd -- "$1"
    local file=$2 expected_version=$3
    [[ -f $file && ! -L $file && -f $file.sha256 && ! -L $file.sha256 ]] \
        || fail "Paket oder Prüfsummendatei fehlt: $file"
    cmp -s -- <(sha256sum -- "$file") "$file.sha256" || fail "Falsche Prüfsumme: $file"
    [[ $(dpkg-deb -f "$file" Package) == "$package" \
       && $(dpkg-deb -f "$file" Version) == "$expected_version" \
       && $(dpkg-deb -f "$file" Architecture) == amd64 ]] \
        || fail "Debian-Paketmetadaten stimmen nicht: $file"
)

previous() {
    local dest=$1 rows names older candidate fallback
    mkdir -p -- "$dest"
    rows=$(releases)
    names=$(jq -r '.[] | select(.draft == false and .prerelease == false) | .tag_name' <<<"$rows")
    older=''
    while IFS= read -r candidate; do
        [[ $candidate =~ $stable_tag ]] || continue
        dpkg --compare-versions "${candidate#v}" lt "$version" || continue
        if [[ -z $older ]] || dpkg --compare-versions "${candidate#v}" gt "${older#v}"; then
            older=$candidate
        fi
    done <<<"$names"
    if [[ -n $older ]]; then
        candidate="${package}_${older#v}_amd64.deb"
        # Never silently replace a broken/missing earlier release with a synthetic one.
        gh release download "$older" --repo "$repo" --dir "$dest" --pattern "$candidate" --pattern "$candidate.sha256"
        verify_package "$dest" "$candidate" "${older#v}"
        notice "Upgrade-Test mit veröffentlichtem Paket aus $older."
    else
        fallback=v0.0.0
        candidate="${package}_${fallback#v}_amd64.deb"
        bash scripts/package_release.sh "$fallback" "$dest"
        if [[ $tag == "$fallback" ]]; then
            # No lower stable SemVer exists. Use a Debian-only, earlier test revision.
            dpkg-deb --raw-extract "$dest/$candidate" "$dest/test-fixture"
            sed -i 's/^Version: 0\.0\.0$/Version: 0.0.0~upgrade-test/' "$dest/test-fixture/DEBIAN/control"
            candidate="${package}_0.0.0~upgrade-test_amd64.deb"
            dpkg-deb --root-owner-group --build "$dest/test-fixture" "$dest/$candidate"
            (cd -- "$dest" && sha256sum -- "$candidate" >"$candidate.sha256")
            verify_package "$dest" "$candidate" '0.0.0~upgrade-test'
            rm -r -- "$dest/test-fixture"
        else
            verify_package "$dest" "$candidate" "${fallback#v}"
        fi
        notice 'Kein älteres Server-Release vorhanden: Upgrade-Test mit synthetischem Paket aus demselben Quellstand.'
    fi
    dpkg --compare-versions "$(dpkg-deb -f "$dest/$candidate" Version)" lt "$version" \
        || fail 'Das Upgrade-Testpaket muss eine niedrigere Debian-Version haben.'
    printf '%s\n' "$candidate" >"$dest/old-package.txt"
}

manifest() {
    local checksum
    checksum=$(sha256sum -- "$deb")
    printf 'commit=%s\nversion=%s\npackage_sha256=%s\n' "$commit" "$version" "${checksum%% *}"
}

verify_remote_tag() {
    local rows actual
    rows=$(git -C "$checkout" ls-remote --exit-code origin "$ref" "$ref^{}") \
        || fail 'Der Release-Tag ist auf origin nicht erreichbar.'
    actual=$(awk -v ref="$ref" '$2 == ref {raw=$1} $2 == ref "^{}" {peeled=$1} END {print (peeled ? peeled : raw)}' <<<"$rows")
    [[ $actual == "$commit" ]] || fail 'Der Remote-Tag zeigt nicht mehr auf den getesteten Commit.'
}

verify_version_order() {
    local rows=$1 tags candidate
    tags=$(jq -r '.[] | select(.draft == false and .prerelease == false) | .tag_name' <<<"$rows")
    while IFS= read -r candidate; do
        [[ $candidate =~ $stable_tag ]] || continue
        if dpkg --compare-versions "${candidate#v}" gt "$version"; then
            fail "Das neuere Release $candidate ist bereits veröffentlicht; $tag wird nicht als neuestes Release gesetzt."
        fi
    done <<<"$tags"
}

verify_release() {
    local id=$1 draft=$2 metadata assets
    metadata=$(api "releases/$id")
    jq -e --arg tag "$tag" --argjson draft "$draft" \
        '.tag_name == $tag and .draft == $draft and .prerelease == false' <<<"$metadata" >/dev/null \
        || fail "Release $id hat den falschen Tag oder Status."
    assets=$(api "releases/$id/assets?per_page=100" --paginate --slurp | jq -ce 'add // []')
    jq -e --arg deb "$deb" --arg sha "$deb.sha256" \
        '([.[].name] | sort) == ([$deb, $sha] | sort) and all(.[]; .state == "uploaded")' <<<"$assets" >/dev/null \
        || fail "Release $id enthält nicht genau die beiden hochgeladenen Paketdateien."
    printf '%s\n' "$assets"
}

publish() (
    cd -- "$1"
    local rows matches published drafts id url assets filename asset_id workdir
    local marker="<!-- ffw-server-release:$commit -->"
    [[ $(find . -mindepth 1 -maxdepth 1 -printf '%f\n' | sort) \
        == "$(printf '%s\n' "$deb" "$deb.sha256" release-manifest.txt | sort)" ]] \
        || fail 'Der Release-Artefaktordner hat nicht die erwarteten Dateien.'
    verify_package . "$deb" "$version"
    if [[ ! -f release-manifest.txt || -L release-manifest.txt ]] || ! cmp -s release-manifest.txt <(manifest); then
        fail 'Das Manifest passt nicht zum getesteten Paket und Commit.'
    fi
    verify_remote_tag

    rows=$(releases)
    verify_version_order "$rows"
    matches=$(jq -ce --arg tag "$tag" '[.[] | select(.tag_name == $tag)]' <<<"$rows")
    published=$(jq -ce '[.[] | select(.draft == false)]' <<<"$matches")
    id=$(jq -r 'if length == 1 then .[0].id else empty end' <<<"$published")
    [[ $(jq 'length' <<<"$published") -le 1 ]] || fail "Mehrere veröffentlichte Releases für $tag."

    workdir=$(mktemp -d)
    trap 'rm -r -- "$workdir"' EXIT
    if [[ -z $id ]]; then
        # Replace incomplete drafts made for this exact commit, not operator drafts.
        drafts=$(jq -r --arg marker "$marker" '.[] | select(.draft == true) | if (.body // "" | startswith($marker)) then .id else "external" end' <<<"$matches")
        if [[ $drafts == *external* ]]; then
            fail "Ein nicht von diesem Workflow angelegter Release-Entwurf für $tag existiert bereits."
        fi
        while IFS= read -r id; do
            [[ -n $id ]] || continue
            api "releases/$id" --method DELETE >/dev/null
        done <<<"$drafts"
        # Use the create response, not a second list request that may not see
        # the new draft yet. The remote tag was independently verified above.
        matches=$(api releases --method POST -f "tag_name=$tag" -f "target_commitish=$commit" \
            -f "name=$tag" -f "body=$marker" -F draft=true -F prerelease=false) \
            || fail "GitHub konnte den Release-Entwurf für $tag nicht anlegen."
        id=$(jq -er --arg tag "$tag" --arg marker "$marker" \
            'select(.tag_name == $tag and .draft == true and .prerelease == false and .body == $marker) | .id | numbers' <<<"$matches") \
            || fail 'GitHub hat keine gültige ID für den angelegten Release-Entwurf geliefert.'
        url=$(jq -er '.upload_url | strings | split("{")[0]' <<<"$matches") \
            || fail 'GitHub hat keine Upload-Adresse für den Entwurf geliefert.'
        notice "Release-Entwurf $id für $tag angelegt; Paketdateien werden hochgeladen."
        [[ $url == "https://uploads.github.com/repos/$repo/releases/$id/assets" ]] \
            || fail 'GitHub hat keine passende Upload-Adresse für den Entwurf geliefert.'
        for filename in "$deb" "$deb.sha256"; do
            gh api "$url?name=$filename" --method POST -H 'Content-Type: application/octet-stream' --input "$filename" >/dev/null
        done
        assets=$(verify_release "$id" true)
        mkdir -- "$workdir/draft"
        for filename in "$deb" "$deb.sha256"; do
            asset_id=$(jq -er --arg file "$filename" '.[] | select(.name == $file) | .id' <<<"$assets")
            api "releases/assets/$asset_id" -H 'Accept: application/octet-stream' >"$workdir/draft/$filename"
            cmp -- "$filename" "$workdir/draft/$filename"
        done
        verify_package "$workdir/draft" "$deb" "$version"
        notice "Entwurf $id anhand der heruntergeladenen Paketdateien geprüft."
        rows=$(releases)
        verify_version_order "$rows"
        jq -e --arg tag "$tag" --argjson id "$id" \
            '[.[] | select(.tag_name == $tag)] | length == 1 and .[0].id == $id and .[0].draft == true' \
            <<<"$rows" >/dev/null || fail 'Der Release-Status hat sich vor der Veröffentlichung geändert.'
        verify_remote_tag
        api "releases/$id" --method PATCH -F draft=false -f make_latest=true >/dev/null
    else
        notice "Release $id ist bereits veröffentlicht und bleibt unverändert."
    fi

    verify_release "$id" false >/dev/null
    mkdir -- "$workdir/public"
    for filename in "$deb" "$deb.sha256"; do
        # Deliberately anonymous: verify the same public download used by APT.
        curl --fail --silent --show-error --location --retry 4 --retry-all-errors --max-time 60 \
            --output "$workdir/public/$filename" "https://github.com/$repo/releases/download/$tag/$filename"
        cmp -- "$filename" "$workdir/public/$filename"
    done
    verify_package "$workdir/public" "$deb" "$version"
    verify_remote_tag
    [[ $(api 'releases/latest' --jq '.id') == "$id" ]] \
        || fail 'Das geprüfte Release ist nicht das neueste öffentliche Release für den APT-Import.'
    notice "Öffentliches Release $tag als neuestes Release samt Paket und SHA-256-Datei geprüft."
)

case "${1:-}" in
    identity)
        [[ ${GITHUB_REF:?GITHUB_REF fehlt} == "$ref" ]] || fail 'Der Workflow muss für den exakten Tag-Push laufen.'
        printf 'deb=%s\n' "$deb" >>"${GITHUB_OUTPUT:?GITHUB_OUTPUT fehlt}"
        ;;
    previous) previous "${2:?Zielordner fehlt}" ;;
    record)
        verify_package "${2:?Artefaktordner fehlt}" "$deb" "$version"
        (cd -- "$2" && manifest >release-manifest.txt)
        ;;
    publish) publish "${2:?Artefaktordner fehlt}" ;;
    *) fail 'Unbekannter Release-Schritt.' ;;
esac
