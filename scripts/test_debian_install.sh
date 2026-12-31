#!/usr/bin/env bash
set -euo pipefail

fail() { printf 'Pakettest: %s\n' "$*" >&2; exit 1; }
[[ $# == 2 ]] || fail "Aufruf: $0 ALTES_DEB NEUES_DEB (nur in einer frischen Debian-Testumgebung als root)"
[[ $EUID == 0 ]] || fail 'Der Test muss als root in einer frischen Debian-Testumgebung laufen.'

package=ffw-einsatzbericht-server
binary=/usr/bin/$package
unit=$package.service
unit_path=/usr/lib/systemd/system/$unit
config_dir=/etc/$package
sample=/usr/share/$package/server.env.example
state_dir=/var/lib/$package
if [[ -e $config_dir || -L $config_dir || -e $state_dir || -L $state_dir ]] || dpkg-query -W "$package" >/dev/null 2>&1; then
  fail 'Die Testumgebung muss frei von einer bestehenden Serverinstallation sein.'
fi

old_deb=$(realpath -- "$1")
new_deb=$(realpath -- "$2")
check_archive() {
  local deb=$1 contents payload
  [[ $(dpkg-deb -f "$deb" Package) == "$package" ]]
  [[ $(dpkg-deb -f "$deb" Architecture) == amd64 ]]
  [[ -f $deb.sha256 ]] || fail "Prüfsumme fehlt für $deb"
  (cd -- "$(dirname -- "$deb")" && sha256sum --check --strict -- "$(basename -- "$deb").sha256")
  contents=$(dpkg-deb --contents "$deb")
  if ! awk '$2 != "root/root" { exit 1 }' <<< "$contents"; then
    fail "Archiv enthält Einträge, die nicht root gehören: $deb"
  fi
  payload=$(awk '$1 ~ /^-/ { print $6 }' <<< "$contents")
  for file in "$binary" "$unit_path" "$sample" "/usr/share/doc/$package/copyright"; do
    grep -Fxq ".$file" <<< "$payload" || fail "Datei fehlt im Paket: $file"
  done
  if grep -Eq '^\./(etc|var)(/|$)' <<< "$(awk '{ print $6 }' <<< "$contents")"; then
    fail 'Das Paket darf keine Konfiguration, Schlüssel oder Betriebsdaten unter /etc oder /var ausliefern.'
  fi
}
check_archive "$old_deb"
check_archive "$new_deb"
old_version=$(dpkg-deb -f "$old_deb" Version)
new_version=$(dpkg-deb -f "$new_deb" Version)
dpkg --compare-versions "$old_version" lt "$new_version" || fail 'Die beiden Pakete müssen unterschiedliche, aufsteigende Versionen haben.'

export DEBIAN_FRONTEND=noninteractive
if ! command -v systemd-analyze >/dev/null || [[ ! -s /etc/ssl/certs/ca-certificates.crt ]]; then
  apt-get update -qq
  apt-get install -y -qq --no-install-recommends systemd ca-certificates
fi

assert_installed() {
  local verification
  [[ $(dpkg-query -W -f='${db:Status-Status} ${Version}' "$package") == "installed $1" ]]
  [[ $(stat -c '%u:%g:%a' "$binary") == 0:0:755 ]]
  [[ $(stat -c '%u:%g:%a' "$unit_path") == 0:0:644 ]]
  [[ $(stat -c '%u:%g:%a' "$sample") == 0:0:644 ]]
  "$binary" --help >/dev/null
  if ! verification=$(systemd-analyze verify "$unit_path" 2>&1) || grep -Fq "$unit_path:" <<< "$verification"; then
    fail "Ungültige Dienstdatei: $verification"
  fi
  if systemctl is-enabled --quiet "$unit"; then fail 'Der Dienst wurde ungefragt aktiviert.'; fi
  if [[ -d /run/systemd/system ]] && systemctl is-active --quiet "$unit"; then fail 'Der Dienst wurde ungefragt gestartet.'; fi
}

dpkg -i "$old_deb"
assert_installed "$old_version"
[[ ! -e $config_dir/totp.key && ! -e $config_dir/server.env ]]

scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
install -d -m 0700 -- "$config_dir" "$state_dir"
printf '%s\n' 'FFW_ORIGIN=https://berichte.example.invalid' 'FFW_DATABASE_URL=postgres://test@127.0.0.1/test' > "$scratch/server.env"
"$binary" keygen > "$scratch/totp.key"
printf '%s\n' 'Testdatei: Betriebsdaten bleiben erhalten.' > "$scratch/operator-state"
mapfile -t conditions < <(grep '^Condition' "$unit_path")
[[ ${#conditions[@]} -eq 2 ]] || fail 'Die Dienstdatei muss Konfiguration und Schlüssel voraussetzen.'
install -m 0600 -- "$scratch/server.env" "$config_dir/"
if systemd-analyze condition "${conditions[@]}"; then fail 'Die Startbedingungen akzeptieren einen fehlenden Schlüssel.'; fi
install -m 0600 -- "$scratch/totp.key" "$config_dir/"
systemd-analyze condition "${conditions[@]}"
install -m 0600 -- "$scratch/operator-state" "$state_dir/"

assert_preserved() {
  local file
  for file in "$config_dir/server.env" "$config_dir/totp.key" "$state_dir/operator-state"; do
    cmp "$scratch/${file##*/}" "$file"
    [[ $(stat -c '%u:%g:%a' "$file") == 0:0:600 ]]
  done
}

dpkg -i "$new_deb"
assert_installed "$new_version"
assert_preserved

dpkg --remove "$package"
[[ ! -e $binary && ! -e $unit_path ]]
assert_preserved

dpkg -i "$new_deb"
assert_installed "$new_version"
assert_preserved

dpkg --purge "$package"
[[ ! -e $binary && ! -e $unit_path ]]
assert_preserved

printf 'Paketprüfung auf %s bestanden: %s → %s, Entfernen, Neuinstallation und Purge.\n' "$(. /etc/os-release; printf '%s' "$PRETTY_NAME")" "$old_version" "$new_version"
