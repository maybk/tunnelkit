#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -lt 2 ]; then
  echo "Usage: bash scripts/verify_macos_bundle.sh <bundle_path> <arch> [arch...]" >&2
  exit 64
fi

bundle_path="$1"
shift
expected_archs=("$@")

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
taskfile="$repo_root/Taskfile.yml"

macos_min_version="$(awk '
  { sub(/\015$/, "") }
  /^[^[:space:]#]/ { in_vars = ($1 == "vars:") }
  in_vars && /^[[:space:]]+MACOS_MIN_VERSION:[[:space:]]*"/ {
    sub(/^[^"]*"/, "")
    sub(/".*$/, "")
    print
    exit
  }
' "$taskfile")"

if [[ ! "$macos_min_version" =~ ^[0-9]+\.[0-9]+(\.[0-9]+)?$ ]]; then
  echo "Invalid MACOS_MIN_VERSION in Taskfile.yml: ${macos_min_version:-<missing>}" >&2
  exit 1
fi

if [[ "$macos_min_version" =~ ^[0-9]+\.[0-9]+$ ]]; then
  expected_plist_min="${macos_min_version}.0"
else
  expected_plist_min="$macos_min_version"
fi

version_le() {
  awk -v a="$1" -v b="$2" 'BEGIN {
    na = split(a, pa, ".")
    nb = split(b, pb, ".")
    n = (na > nb ? na : nb)
    for (i = 1; i <= n; i++) {
      va = (i <= na ? pa[i] + 0 : 0)
      vb = (i <= nb ? pb[i] + 0 : 0)
      if (va < vb) exit 0
      if (va > vb) exit 1
    }
    exit 0
  }'
}

plist_path="$bundle_path/Contents/Info.plist"
if [ ! -f "$plist_path" ]; then
  echo "Missing Info.plist: $plist_path" >&2
  exit 1
fi
plist_min="$(/usr/libexec/PlistBuddy -c "Print :LSMinimumSystemVersion" "$plist_path")"
if [ "$plist_min" != "$expected_plist_min" ]; then
  echo "$plist_path unexpected LSMinimumSystemVersion: ${plist_min:-<missing>} (want: $expected_plist_min)" >&2
  exit 1
fi

expected_arch_set="$(printf '%s\n' "${expected_archs[@]}" | sort -u)"

for bin_name in tunnelkit tunnelkit-helper; do
  bin_path="$bundle_path/Contents/MacOS/$bin_name"
  if [ ! -x "$bin_path" ]; then
    echo "Missing executable binary: $bin_path" >&2
    exit 1
  fi
  actual_archs="$(lipo -archs "$bin_path")"
  actual_arch_set="$(tr ' ' '\n' <<<"$actual_archs" | sed '/^$/d' | sort -u)"
  if [ "$actual_arch_set" != "$expected_arch_set" ]; then
    echo "$bin_path unexpected architectures: $actual_archs (want: ${expected_archs[*]})" >&2
    exit 1
  fi

  for expected_arch in "${expected_archs[@]}"; do
    minos="$(vtool -arch "$expected_arch" -show-build "$bin_path" | awk '$1 == "minos" { print $2; exit }')"
    if [[ ! "$minos" =~ ^[0-9]+\.[0-9]+(\.[0-9]+)?$ ]]; then
      echo "$bin_path ($expected_arch) missing or invalid Mach-O minos: ${minos:-<missing>}" >&2
      exit 1
    fi
    if [ "$bin_name" = "tunnelkit" ]; then
      if [ "$minos" != "$macos_min_version" ]; then
        echo "$bin_path ($expected_arch) unexpected Mach-O minos: $minos (want: $macos_min_version)" >&2
        exit 1
      fi
    else
      # 纯 Go CGO_ENABLED=0 内部链接器会写入 Go 运行时最低版本，仅要求不高于声明的最低 macOS 版本。
      if ! version_le "$minos" "$macos_min_version"; then
        echo "$bin_path ($expected_arch) Mach-O minos $minos exceeds MACOS_MIN_VERSION $macos_min_version" >&2
        exit 1
      fi
    fi
  done
done
