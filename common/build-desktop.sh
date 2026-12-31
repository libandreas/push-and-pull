#!/usr/bin/env bash
# Run on x86_64 Linux or Ubuntu in WSL 2 with systemd.
# Install Go, Snapcraft with core24 support, and initialize LXD.
# The build user must be able to run lxc info and create containers.
# From Bash: bash ./common/build-desktop.sh
# From Windows PowerShell: wsl.exe --cd "$PWD" --exec bash ./common/build-desktop.sh

set -euo pipefail

for tool in go snapcraft lxc sed dirname uname date mkdir mktemp install cp rm; do
    type -P "$tool" >/dev/null && continue
    case "$tool" in
        go) hint='Install Go 1.27.1 or newer from https://go.dev/doc/install and add its bin directory to PATH.' ;;
        snapcraft) hint='Run sudo snap install snapcraft --classic in Linux or your WSL distribution.' ;;
        lxc) hint='Run sudo snap install lxd in Linux or your WSL distribution.' ;;
        sed) hint='On Ubuntu or Debian, run sudo apt install sed.' ;;
        *) hint='On Ubuntu or Debian, run sudo apt install coreutils.' ;;
    esac
    printf 'command not found: %s\n%s\n' "$tool" "$hint" >&2
    exit 127
done
project=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
if (( $# )) && ! [[ $# == 1 && $1 == --snapcraft || $# == 2 && $1 == --packager && $2 == snapcraft ]]; then
    echo "Usage: bash common/build-desktop.sh [--snapcraft | --packager snapcraft]" >&2
    exit 2
fi
[[ "$(uname -s)" == Linux && "$(uname -m)" == x86_64 ]] || { echo "Run this script on x86_64 Linux or WSL." >&2; exit 1; }
SECONDS=0
staging=
finish_build() {
    local status=$?
    if [[ -n $staging ]]; then
        echo "Removing temporary files | path=$staging"
        rm -rf -- "$staging" || { (( status != 0 )) || status=1; }
    fi
    echo "Total elapsed | ${SECONDS}s | exit=$status"
    exit "$status"
}
trap finish_build EXIT
if ! lxc info; then
    echo "LXD is not accessible. Initialize LXD and grant this Linux user access before building." >&2
    exit 1
fi

cd "$project"
slug=$(sed -n 's/^name: //p' snap/snapcraft.yaml.in)
[[ "$slug" =~ ^[a-z0-9]+(-[a-z0-9]+)*$ ]]
icon=$(sed -n 's/^icon: //p' snap/snapcraft.yaml.in)
stamp=$(TZ=Europe/Athens date '+%y %m')
read -r year month <<< "$stamp"
year=$((10#$year))
month=$((10#$month))
counter=0
state_path=.build-version.json
if [[ -f $state_path ]]; then
    # Both desktop scripts write the same three numeric JSON fields.
    state=$(<"$state_path")
    field='"(year|month|counter)"[[:space:]]*:[[:space:]]*(0|[1-9][0-9]*)'
    pattern="^[[:space:]]*[{][[:space:]]*$field[[:space:]]*,[[:space:]]*$field[[:space:]]*,[[:space:]]*$field[[:space:]]*[}][[:space:]]*$"
    if [[ ! $state =~ $pattern ]]; then
        echo "Invalid build counter in $state_path." >&2
        exit 1
    fi
    declare -A previous
    for index in 1 3 5; do
        previous[${BASH_REMATCH[index]}]=${BASH_REMATCH[index+1]}
    done
    if (( ${#previous[@]} != 3 )); then
        echo "Invalid build counter in $state_path." >&2
        exit 1
    fi
    if [[ ${previous[year]} == "$year" && ${previous[month]} == "$month" ]]; then
        if (( ${#previous[counter]} > 5 || previous[counter] >= 65535 )); then
            echo "The monthly build counter exceeds the MSIX limit of 65535." >&2
            exit 1
        fi
        counter=$((previous[counter] + 1))
    fi
fi
version="$year.$month.$counter"
printf '{\n  "year": %d,\n  "month": %d,\n  "counter": %d\n}\n' "$year" "$month" "$counter" > "$state_path"
echo "Build | version=$version | snap=$version"
mkdir -p dist/linux-amd64
echo "[1/4] go mod download -x | elapsed=${SECONDS}s"
go mod download -x
echo "[2/4] go build -x | architecture=amd64 | elapsed=${SECONDS}s"
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -x -mod=mod -trimpath -ldflags "-s -w -X main.buildVersion=$version" -o "dist/linux-amd64/$slug" ./desktop 2>&1 | {
    # Suppress only the generated embedcfg heredoc, preserving incomplete dumps.
    dump=()
    while IFS= read -r line || [[ -n $line ]]; do
        if (( ${#dump[@]} )); then
            case "$line" in
                '}EOF'|'EOF') dump=(); continue ;;
                '{'|'}'|[[:space:]]*) dump+=("$line"); continue ;;
                *) printf '%s\n' "${dump[@]}"; dump=() ;;
            esac
        fi
        if [[ $line == "cat >"*"/embedcfg << 'EOF' # internal" ]]; then
            dump+=("$line")
        else
            printf '%s\n' "$line"
        fi
    done
    if (( ${#dump[@]} )); then printf '%s\n' "${dump[@]}"; fi
} >&2
echo "Built $project/dist/linux-amd64/$slug"

# Build the snap on the Linux filesystem.
echo "[3/4] Preparing Snap | elapsed=${SECONDS}s"
staging=$(mktemp -d "${HOME}/.${slug}-snap.XXXXXXXX")
echo "Snap build directory: $staging"
mkdir -p dist/snap/gui
sed -e "s/@BUILD_VERSION@/$version/g" -e 's|^icon: .*|icon: snap/gui/icon.png|' snap/snapcraft.yaml.in > dist/snap/snapcraft.yaml
install -m 644 "snap/gui/${slug}.desktop.in" "dist/snap/gui/${slug}.desktop"

mkdir -p "$staging/payload/bin" "$staging/payload/snap/gui"
install -m 644 "$icon" dist/snap/gui/icon.png
mkdir -p "$staging/snap/gui"
cp dist/snap/snapcraft.yaml "$staging/snap/"
cp "dist/snap/gui/${slug}.desktop" dist/snap/gui/icon.png "$staging/snap/gui/"
cp "$staging/snap/gui/"* "$staging/payload/snap/gui/"
install -m 755 "dist/linux-amd64/$slug" "$staging/payload/bin/${slug}"
cd "$staging"
package="${slug}_${version}_amd64.snap"
echo "[4/4] snapcraft pack --use-lxd | output=$package | elapsed=${SECONDS}s"
snapcraft pack --verbose --use-lxd --output "$staging/$package"
echo "Copying Snap | output=$project/dist/$package"
cp "$package" "$project/dist/"
echo "snapcraft clean --use-lxd | elapsed=${SECONDS}s"
snapcraft clean --verbose --use-lxd
cd "$project"
echo "Built $project/dist/${slug}_${version}_amd64.snap"


pattern="^${slug}_([0-9]{1,2})[.]([0-9]{1,2})[.]([0-9]{1,5})_amd64[.]snap$"
for package in "$project/dist/${slug}_"*_amd64.snap; do
    [[ -f $package && ${package##*/} =~ $pattern ]] || continue
    old_year=$((10#${BASH_REMATCH[1]}))
    old_month=$((10#${BASH_REMATCH[2]}))
    old_counter=$((10#${BASH_REMATCH[3]}))
    if (( old_year < year ||
          (old_year == year && old_month < month) ||
          (old_year == year && old_month == month && old_counter < counter) )); then
        echo "Removing older Snap | path=$package"
        rm -- "$package"
    fi
done

